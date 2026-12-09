const assert = require('node:assert/strict');
const { createHash, randomUUID } = require('node:crypto');
const { readFileSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { withBacklog, readJSON } = require('/workspace/web/e2e/backlog_fixture.cjs');

const prd = '## US-001 登记领料\n作为仓管员，我希望登记领料，以便追踪库存。';
const at = '## AC-001 登记成功\nStory: US-001\nGiven 仓库已有有效领料单\nWhen 仓管员登记领料\nThen 系统保存领料记录';
const prototype = '<!doctype html><h1>领料登记</h1><form><label>领料单号 <input name="reference"></label><button>登记</button></form>';
const digest = body => 'sha256:' + createHash('sha256').update(body).digest('hex');
const logs = process.env.LOGS;
const save = (name, value) => writeFileSync(join(logs, name + '.json'), JSON.stringify(value, null, 2) + '\n');

async function verifyRun(fixture, failTest, pilot) {
  const label = failTest ? "pilot-failed" : (pilot ? "pilot-run" : "ordinary-run");
  const { base, page, request, lock, generate, generationURL, waitGeneration, facts, screenshot } = fixture;
  const contract = {
    spec: {
      entity: '领料单',
      fields: [{ name: 'reference', label: '领料单号', kind: 'text', required: true }],
      scenarios: [{ id: 'AC-001', action: 'register', input: { reference: failTest ? '<'.repeat(180000) : 'LL-001' }, expectedStatus: 201 }],
    },
    stories: [{ storyId: 'US-001', actions: ['register'] }],
  };
  const uploadedAD = '# 领料设计\n\n~~~backlog-run-contract\n' + JSON.stringify(contract) + '\n~~~\n';
  await readJSON(await page.request.post(new URL('/api/artifacts/upload?artifact=ad&pbc=' + request.unit, base).href, {
    multipart: { file: { name: 'contract.md', mimeType: 'text/markdown', buffer: Buffer.from(uploadedAD) } },
  }), 201);
  const snapshot = await lock();
  const generation = await waitGeneration((await generate(snapshot)).id);
  assert.equal(generation.status, 'generated', JSON.stringify(generation));
  const generationPath = generationURL(generation.id);
  const confirmed = await request('POST', generationPath + '/confirmation', { expectedRevision: 0, opinion: '核对 ISS-06 证据联验夹具' });
  assert.equal(confirmed.confirmedCurrent, true, JSON.stringify(confirmed));
  const initial = await request('POST', generationPath + '/runs', {
    confirmationSeq: confirmed.draft.confirmationSeq, environment: 'test', excludedStoryIds: [], requestId: randomUUID(),
  }, 202);
  assert.equal(initial.status, 'queued', JSON.stringify(initial));
  const path = `${generationPath}/runs/${initial.id}`;
  const deadline = Date.now() + 180000;
  let detail;
  do {
    detail = await request('GET', path);
    if (['passed', 'failed'].includes(detail.status)) break;
    assert.ok(['queued', 'running'].includes(detail.status), JSON.stringify(detail));
    await delay(900);
  } while (Date.now() < deadline);
  const audit = await request('GET', path + '/audit');
  const unitFacts = (await facts()).filter(fact => fact.payload?.id === initial.id);
  const testLogResponse = await page.request.get(new URL(path + '/test-log', base).href);
  if (process.env.MODE === 'legacy-write') {
    assert.equal(detail.testReport.passed, 2);
    assert.equal(detail.commitEvidence.evidenceVersion, undefined);
    assert.ok(detail.commitEvidence.artifact.commands?.length);
    assert.equal(detail.commitEvidence.artifact.worktreeBaseSha, undefined);
    assert.equal(detail.commitEvidence.artifact.testLogDigest, detail.testReport.logDigest);
    const params = { backlogProject: request.project, backlogUnit: request.unit,
      backlogGeneration: generation.id, backlogRun: initial.id };
    save('legacy-before', { path, params, detail, audit, unitFacts });
    console.log('PASS prior main wrote an unversioned evidence commit', initial.id);
    return;
  }
  save(label, { path, detail, audit, unitFacts, logStatus: testLogResponse.status() });
  if (testLogResponse.ok()) writeFileSync(join(logs, label + '.jsonl'), await testLogResponse.body());
  assert.equal(testLogResponse.status(), 200);
  const testLog = await testLogResponse.body();
  assert.equal(digest(testLog), detail.testReport.logDigest);
  const expectedAction = failTest ? 'fail' : 'pass';
  const events = testLog.toString().trim().split('\n').map(line => JSON.parse(line));
  assert.ok(events.some(event => event.Action === expectedAction && event.Test));
  assert.equal(unitFacts.find(f => f.type === 'backlog.run.tests.completed')?.payload.logDigest, detail.testReport.logDigest);
  assert.equal(detail.testReport.workspaceDigest, detail.workspace.digest);
  assert.equal(detail.sourceCheck.workspaceDigest, detail.workspace.digest);
  assert.ok(detail.testReport.testCommand.includes('go test -json -count=1 -mod=readonly -p=2 -timeout=90s ./...'));

  const params = new URLSearchParams({ backlogProject: request.project, backlogUnit: request.unit,
    backlogGeneration: generation.id, backlogRun: initial.id });
  await page.evaluate(() => localStorage.setItem('i3-theme', 'light'));
  await page.goto(new URL('/?' + params, base).href);
  const article = page.getByRole('article', { name: '运行详情 ' + initial.id });
  await article.waitFor();
  const testRegion = article.getByRole('region', { name: '自动测试报告' });
  await testRegion.getByTestId('test-report-command').waitFor();
  await screenshot(testRegion, label + '-test.png');
  if (failTest) {
    assert.equal(detail.status, 'failed');
    assert.equal(detail.result.stage, 'tests');
    assert.equal(detail.testReport.failed, 1);
    assert.equal(detail.testReport.testCommandOutcome, 'failed');
    assert.equal(detail.commitEvidence, undefined);
    assert.equal(detail.evidenceGates, null);
    assert.equal(audit.evidenceGates, undefined);
    assert.equal(unitFacts.some(f => f.type === 'backlog.run.committed'), false);
    assert.equal(await article.getByTestId('backlog-evidence-gates').count(), 0);
    console.log('PASS actual sandbox test failure, log digest intact, no commit or green gates', initial.id);
    return;
  }

  const { commitEvidence: commit, evidenceGates: gates } = detail;
  assert.ok(commit, JSON.stringify(detail));
  if (pilot) assert.match(commit.artifact.worktreeBaseSha, /^[0-9a-f]{40}$/);
  else assert.equal(commit.artifact.worktreeBaseSha, undefined);
  assert.ok(commit.artifact.files.some(file => file.path === 'go.mod'));
  assert.ok(commit.changes.some(file => file.name === 'go.mod' && file.change === 'added'));
  assert.equal(commit.changeStatus, 'initial');
  assert.deepEqual(commit.artifact.commands, [...detail.sourceCheck.commands, { stage: 'test', command: detail.testReport.testCommand, outcome: 'passed' }]);
  assert.deepEqual(commit.artifact.commands.map(command => command.stage), ['list', 'vet', 'build', 'build', 'test']);
  assert.equal(commit.artifact.testLogDigest, detail.testReport.logDigest);
  assert.equal(audit.commit, commit.number);
  assert.deepEqual(audit.evidenceGates, gates);
  assert.deepEqual(gates.map(gate => [gate.key, gate.ok, Boolean(gate.unknown)]), [
    ['diff', true, false], ['commands', true, false], ['worktree', pilot, !pilot], ['tests', true, false],
  ]);
  const [fact] = unitFacts.filter(fact => fact.type === 'backlog.run.committed');
  assert.equal(fact.payload.number, commit.number);
  assert.equal(fact.payload.workspaceDigest, detail.workspace.digest);
  assert.equal(fact.payload.artifact, undefined);
  assert.equal(fact.payload.changes, undefined);
  const gatesRegion = article.getByTestId('backlog-evidence-gates');
  await gatesRegion.getByText(pilot ? /4\/4 通过/ : /3\/4 通过.*1 判不了/).waitFor();
  await screenshot(gatesRegion, label + '-gates.png');
  const commitRegion = article.getByTestId('backlog-commit-evidence');
  await commitRegion.getByText('查看完整提交树与变更', { exact: true }).click();
  await commitRegion.getByTestId('commit-command-list').waitFor();
  await screenshot(commitRegion, label + '-commit.png');
  await screenshot(article.getByRole('region', { name: '源码检查报告' }), label + '-source.png');
  await page.getByRole('button', { name: '执行审计', exact: true }).click();
  await page.locator('#audit-project').selectOption(request.project);
  await page.locator('#audit-run').fill(initial.id);
  await page.getByRole('button', { name: '查询', exact: true }).click();
  const auditRegion = page.getByRole('region', { name: '执行审计 ' + initial.id, exact: true });
  if (!(await auditRegion.isVisible())) {
    await page.getByRole('region', { name: '执行记录', exact: true }).getByRole('button', { name: new RegExp(initial.id) }).click();
  }
  const auditWorktree = auditRegion.locator('#audit-evidence-gates').getByText(pilot ? 'worktree 基线 · 通过' : 'worktree 基线 · 判不了', { exact: true });
  await auditWorktree.waitFor();
  if (pilot) assert.equal(await auditWorktree.getAttribute('title'), commit.artifact.worktreeBaseSha);
  else assert.match(await auditWorktree.getAttribute('title'), /作业没有回传 worktree 基线提交/);
  await screenshot(auditRegion, label + '-audit.png');

  const unsigned = await page.context().browser().newContext();
  const boundary = {};
  try {
    for (const suffix of ['', '/audit', '/test-log', '/workspace']) {
      const response = await unsigned.request.get(new URL(path + suffix, base).href);
      boundary['anonymous' + suffix] = response.status();
    }
  } finally {
    await unsigned.close();
  }
  const { id: otherProject } = await request('POST', '/api/projects', { name: 'ISS-06 访问边界对照' }, 201);
  for (const suffix of ['', '/audit', '/test-log', '/workspace']) {
    const outOfScope = path.replace(`/projects/${request.project}/`, `/projects/${otherProject}/`) + suffix;
    boundary['otherProject' + suffix] = (await page.request.get(new URL(outOfScope, base).href)).status();
  }
  save(label + '-access', boundary);
  assert.deepEqual(Object.values(boundary), [200, 403, 403, 200, 404, 404, 404, 404]);
  console.log('PASS real Backlog evidence in facts, detail and audit; guest read scope preserved and other project denied', initial.id);
}

async function verifyLegacyReplay(fixture) {
  const { base, page, request, screenshot } = fixture;
  const before = JSON.parse(readFileSync(join(logs, 'legacy-before.json'), 'utf8'));
  const detail = await request('GET', before.path);
  const audit = await request('GET', before.path + '/audit');
  const unitFacts = (await request('GET', '/api/facts?pbc=' + before.params.backlogUnit)).facts
    .filter(fact => fact.payload?.id === before.params.backlogRun);
  assert.deepEqual(unitFacts, before.unitFacts);
  assert.deepEqual(detail.commitEvidence, before.detail.commitEvidence);
  assert.equal(detail.testReport.logDigest, before.detail.testReport.logDigest);
  assert.deepEqual(detail.evidenceGates.map(gate => [gate.key, gate.ok, Boolean(gate.unknown)]), [
    ['diff', true, false], ['commands', true, false], ['worktree', false, true], ['tests', true, false],
  ]);
  assert.deepEqual(audit.evidenceGates, detail.evidenceGates);
  save('legacy-after', { detail, audit, unitFacts });
  await page.goto(new URL('/?' + new URLSearchParams(before.params), base).href);
  const gates = page.getByTestId('backlog-evidence-gates');
  await gates.getByText(/3\/4 通过.*1 判不了/).waitFor();
  await screenshot(gates, 'il1byh-07-legacy.png');
  console.log('PASS follow-up replay kept old facts, commands, test and commit, worktree remains Unknown', before.params.backlogRun);
}

(async () => {
  if (process.env.MODE === 'legacy-write') {
    await withBacklog({ name: 'legacy-write', prd, at, prototype }, fixture => verifyRun(fixture, false));
    return;
  }
  if (process.env.MODE === 'legacy-replay') {
    await withBacklog({ name: 'legacy-replay', prd, at, prototype }, verifyLegacyReplay);
    return;
  }
  for (const [name, fail, pilot] of [['iss06-pilot-pass', false, true], ['iss06-ordinary', false, false], ['iss06-pilot-fail', true, true]]) {
    await withBacklog({ name, prd, at, prototype }, fixture => verifyRun(fixture, fail, pilot));
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
