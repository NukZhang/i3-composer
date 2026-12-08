// #162 / #148：在隔离账本上核对执行、锁定输入回读和容器人工预览。
const assert = require('node:assert/strict');
const { createHash, randomUUID } = require('node:crypto');
const { on, once } = require('node:events');
const { existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } = require('node:fs');
const { createServer, get } = require('node:http');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { readJSON, withBacklog } = require('./backlog_fixture.cjs');

const prd = [
  '## US-001 登记领料',
  '作为仓管员，我希望登记领料，以便追踪库存。',
  '## US-002 校对领料凭证',
  '作为审计员，我希望校对纸质凭证，以便留存实物证据。',
].join('\n');
const checks = [
  {
    id: 'AC-001', title: '登记成功', storyIds: ['US-001'],
    given: '仓库已有有效领料单', when: '仓管员登记领料', then: '系统保存领料记录',
  },
  {
    id: 'AC-002', title: '纸质附件完整', storyIds: ['US-002'],
    given: '已打印领料凭证', when: '审计员核对凭证上的签字', then: '留存签字记录',
    manualReason: '需要现场核对纸质凭证',
  },
];
const at = checks.map(check => [
  '## ' + check.id + ' ' + check.title,
  'Story: ' + check.storyIds[0],
  'Given ' + check.given,
  'When ' + check.when,
  'Then ' + check.then,
  ...(check.manualReason ? ['Manual: ' + check.manualReason] : []),
].join('\n')).join('\n');
const devAT = at.replace('Then ' + checks[0].then,
  'Then ' + checks[0].then + '\nData: {"reference":"LL-001"}\nExpected: HTTP 201');
const contract = {
  spec: {
    entity: '领料单',
    fields: [{ name: 'reference', label: '领料单号', kind: 'text', required: true }],
    scenarios: [{ id: 'AC-001', action: 'register', input: { reference: 'LL-001' }, expectedStatus: 201 }],
  },
  stories: [
    { storyId: 'US-001', actions: ['register'] },
    { storyId: 'US-002', actions: ['lookup'] },
  ],
};
const contractJSON = JSON.stringify(contract, null, 2);
const registerUI = '<form><label>领料单号 <input name="reference"></label><button>登记</button></form>';
const differingPrototype = '<!doctype html><h1>锁定的领料原型</h1>' + registerUI +
  '<form><label>仓库 <input name="warehouse"></label><button>扫描</button></form>';
const matchingPrototype = '<!doctype html><h1>领料登记</h1>' + registerUI +
  '<form><label>记录编号 <input name="recordId"></label><button>查询</button></form>';
const browserTimeout = 30_000;
const readyTimeout = 240_000;

let passed = 0;
let firstProjectRun;
function pass(label) {
  passed++;
  console.log('PASS ' + label);
}

async function postFromUI(page, path, button) {
  const [response] = await Promise.all([
    page.waitForResponse(response => response.request().method() === 'POST' && new URL(response.url()).pathname === path),
    button.click(),
  ]);
  return response;
}

async function uploadMarkdown({ page, request }, artifact, name, markdown) {
  const query = new URLSearchParams({ pbc: request.unit, artifact });
  const url = new URL('/api/artifacts/upload?' + query, page.url());
  const uploaded = await readJSON(await page.request.post(url.href, {
    multipart: { file: { name, mimeType: 'text/markdown', buffer: Buffer.from(markdown) } },
  }), 201);
  assert.equal(uploaded.artifact, artifact);
  assert.equal(uploaded.pbc, request.unit);
  assert.equal(uploaded.by, 'PA');
  assert.equal(uploaded.file, name);
  assert.equal(uploaded.source, '手动上传');
  return uploaded;
}

function inputsURL(request) {
  return '/api/projects/' + request.project + '/units/' + request.unit + '/backlog-inputs';
}

const draftOpinions = {
  rejected: '初稿的交接价值需要明确',
  edited: '补齐交接价值与追溯口径',
  confirmed: '核对修订与输入快照后确认',
};
const contractOpinion = '核对领料字段、自动用例和执行契约后确认';

function fillOpinion(scope, opinion) {
  return scope.getByLabel('操作意见', { exact: true }).fill(opinion);
}

async function confirmGeneration(fixture, verifyDecisions = false) {
  const { page, panel, lock, generate, generationURL, waitGeneration, open, openGeneration, facts } = fixture;
  const snapshot = await lock();
  const generation = await waitGeneration((await generate(snapshot)).id);
  assert.equal(generation.status, 'generated', JSON.stringify(generation));
  assert.deepEqual(generation.draft.stories.map(({ id }) => id), ['US-001', 'US-002']);
  const url = generationURL(generation.id);

  await open();
  await openGeneration(generation.id);
  const edits = panel.getByTestId('backlog-edits');
  const confirm = edits.getByTestId('backlog-edits-confirm');
  if (verifyDecisions) {
    const { request } = fixture;
    const reject = edits.getByTestId('backlog-edits-reject');
    assert.ok(await reject.isDisabled());
    assert.ok(await confirm.isDisabled());
    await fillOpinion(edits, draftOpinions.rejected);
    const rejected = await readJSON(await postFromUI(page, url + '/rejection', reject), 200);
    const rejection = rejected.draft.rejection;
    assert.equal(rejection.revision, 0);
    await edits.getByText('当前版本已拒绝，请先保存新的修订。', { exact: true }).waitFor();
    const draftAudit = await request('GET', url + '/audit');
    const [action] = draftAudit.actions;
    assert.deepEqual([action.kind, action.seq, action.role, action.opinion], ['draft.rejected', rejection.seq, 'PA', draftOpinions.rejected]);
    assert.match(action.before, /^#\d+$/);
    assert.equal(action.before, action.after);
    assert.deepEqual((await request('GET', url + '/runs')).runs, []);
    await edits.getByTestId('backlog-edit-story-value-US-002').fill('交接记录可追溯');
    await fillOpinion(edits, draftOpinions.edited);
    await readJSON(await postFromUI(page, url + '/edits', edits.getByTestId('backlog-edits-save')), 200);
    await edits.getByText('当前版本已拒绝，请先保存新的修订。', { exact: true }).waitFor({ state: 'hidden' });
    assert.ok(await confirm.isDisabled());
    pass('意见未填时不能确认或拒绝，拒绝后仅能经实际修订产生新版本，草稿尚无执行也可追溯');
  }
  await fillOpinion(edits, draftOpinions.confirmed);
  const response = await postFromUI(page, url + '/confirmation', confirm);
  const confirmation = await readJSON(response, 200);
  assert.equal(confirmation.confirmedCurrent, true, JSON.stringify(confirmation));
  assert.deepEqual(confirmation.draft.confirmedSnapshot, { seq: snapshot.seq, hash: snapshot.hash });
  const confirmationSeq = confirmation.draft.confirmationSeq;
  assert.deepEqual((await facts()).filter(({ type }) => type === 'backlog.generation.confirmed')
    .map(({ seq, actor, payload }) => [seq, actor, payload.id]), [[confirmationSeq, 'PA', generation.id]]);
  await panel.getByTestId('backlog-edits-confirmed').filter({ hasText: /已确认：PA/ }).waitFor();
  return { snapshot, generationId: generation.id, confirmationSeq, runsPath: url + '/runs' };
}

function assertPinnedRun(run, confirmed, environment) {
  assert.equal(run.generationId, confirmed.generationId);
  assert.equal(run.environment, environment);
  assert.equal(run.confirmationSeq, confirmed.confirmationSeq);
  assert.equal(run.snapshotSeq, confirmed.snapshot.seq);
  assert.equal(run.snapshotHash, confirmed.snapshot.hash);
  assert.deepEqual(run.inputs, confirmed.snapshot.pins);
  assert.deepEqual(run.includedStoryIds, ['US-001', 'US-002']);
  assert.deepEqual(run.excludedStoryIds ?? [], []);
  assert.deepEqual(run.automaticTestIds, ['AC-001']);
  assert.deepEqual(run.manualTestIds, ['AC-002']);
}

function assertTaskContract(task, type, riskLevel, executionStrategy) {
  assert.ok(task, '预约必须带任务契约');
  assert.equal(task.type, type);
  assert.equal(task.riskLevel, riskLevel);
  assert.equal(task.executionStrategy, executionStrategy);
  assert.ok(typeof task.goal === 'string' && task.goal.trim(), '任务必须有明确目标');
  assert.ok(Array.isArray(task.successCriteria) && task.successCriteria.length &&
    task.successCriteria.every(criterion => typeof criterion === 'string' && criterion.trim()), '任务必须有非空成功判据');
}

function assertTaskFields(actual, expected, label) {
  for (const [field, value] of Object.entries(expected)) {
    assert.deepEqual(actual[field], value, label + '：' + field);
  }
}

function assertPinnedChecks(run) {
  assert.deepEqual(run.checks.map(({ id, title, storyIds, given, when, then, manual, manualReason }) => ({
    id, title, storyIds, given, when, then, manual: manual === true, manualReason: manualReason ?? '',
  })), checks.map(check => ({
    ...check, manual: !!check.manualReason, manualReason: check.manualReason ?? '',
  })));
}

function runDetail(panel, id) {
  return panel.getByRole('article', { name: '运行详情 ' + id, exact: true });
}

function runStatus(detail, label) {
  return detail.getByRole('status').filter({ hasText: new RegExp('^' + label + '$') });
}

async function capture(fixture, anchor, file) {
  await anchor.evaluate(element => element.scrollIntoView({ block: 'center' }));
  await fixture.screenshot(fixture.page, file);
}

async function waitReady(request, runPath) {
  const deadline = Date.now() + readyTimeout;
  let run;
  do {
    run = await request('GET', runPath);
    if (run.status === 'passed') return run;
    assert(['queued', 'running'].includes(run.status), '执行未完成：' + JSON.stringify(run));
    if (Date.now() < deadline) await delay(1_000);
  } while (Date.now() < deadline);
  assert.fail('等待执行终态超时：' + JSON.stringify(run));
}

async function verifyReady(fixture, confirmed, runPath, runId, environment, { saveReportEvidence = false } = {}) {
  const ready = await waitReady(fixture.request, runPath);
  assert.equal(ready.id, runId);
  assertPinnedRun(ready, confirmed, environment);
  assertPinnedChecks(ready);
  assert.equal(ready.result.stage, 'ready');
  assert.deepEqual(ready.result.passedTestIds, ['AC-001']);
  assert.match(ready.result.imageDigest, /^sha256:[0-9a-f]{64}$/);
  assert.match(ready.result.containerId, /^[0-9a-f]{64}$/);
  assert.equal(ready.result.previewReady, true);
  assert.deepEqual(ready.manual, {});

  const detail = runDetail(fixture.panel, runId);
  assert.equal(ready.validity.status, 'current');
  await runStatus(detail, '自动步骤通过').waitFor();
  await detail.getByText('待人工验证 1 项', { exact: true }).waitFor();
  assert.equal(await detail.getByText('业务验收完成', { exact: true }).count(), 0);
  await detail.getByText('ready', { exact: true }).waitFor();
  await detail.getByLabel('锁定输入', { exact: true }).getByText(ready.result.imageDigest, { exact: true }).waitFor();
  await detail.getByText(ready.result.containerId, { exact: true }).waitFor();
  const workspace = detail.getByRole('region', { name: '代码工作区' });
  await workspace.getByText(ready.workspace.digest, { exact: true }).waitFor();
  await workspace.getByText(ready.workspace.generator, { exact: true }).waitFor();
  for (const kind of ['ad', 'at', 'proto']) {
    const input = ready.inputs.find(input => input.kind === kind);
    assert.ok(input?.version && input.sourceSeq, '缺少锁定输入 ' + kind);
    await workspace.getByText(input.version + ' · 账本 #' + input.sourceSeq, { exact: true })
      .filter({ visible: true }).first().waitFor();
  }
  const workspaceLink = workspace.getByRole('link', { name: '下载代码工作区' });
  const workspaceURL = new URL(await workspaceLink.getAttribute('href'), fixture.page.url());
  assert.equal(workspaceURL.pathname, runPath + '/workspace');
  const workspaceResponse = await fixture.page.request.get(workspaceURL.href);
  assert.equal(workspaceResponse.status(), 200);
  const otherGeneration = workspaceURL.href.replace('/' + ready.generationId + '/', '/unknown-generation/');
  assert.notEqual(otherGeneration, workspaceURL.href);
  assert.equal((await fixture.page.request.get(otherGeneration)).status(), 404);
  assert.match(workspaceResponse.headers()['content-disposition'], /^attachment/);
  const archive = await workspaceResponse.body();
  assert.equal('sha256:' + createHash('sha256').update(archive).digest('hex'), ready.workspace.digest);
  for (const name of ['cmd/service/main.go', 'internal/httpapi/scenarios_test.go', 'api/openapi.yaml', 'Dockerfile']) {
    assert.ok(archive.includes(name), '工作区缺少 ' + name);
  }
  const commands = ['list', 'vet', 'build'];
  // ISS-06：报告同时回传真实命令串，一条对一步；命令串里不能有本机临时目录。
  assert.equal(ready.sourceCheck.workspaceDigest, ready.workspace.digest);
  assert.deepEqual(ready.sourceCheck.steps, commands.map(command => ({ command })));
  assert.deepEqual(ready.sourceCheck.commands.map(row => row.stage), commands);
  for (const row of ready.sourceCheck.commands) {
    // 工具链可能是绝对路径（builder.GoTool），只要求命令能对上子命令。
    assert.match(row.command, /(^|\/)go (list|vet|build) /);
    assert.doesNotMatch(row.command, /\/tmp|\/var/);
  }
  const testCommand = ready.testReport.testCommand;
  assert.equal(typeof testCommand, 'string');
  // 沙箱里跑的那条 go test 命令；只断言关键参数，工具链前缀由执行镜像决定。
  assert.match(testCommand, /go test -json -count=1 -mod=readonly/);
  assert.deepEqual(ready.commitEvidence.artifact.commands.map(row => row.stage).sort(),
    [...commands, 'test'].sort());
  assert.equal(ready.commitEvidence.artifact.testLogDigest, ready.testReport.logDigest);
  const report = detail.getByRole('region', { name: '源码检查报告' });
  await report.getByText(ready.workspace.digest, { exact: true }).waitFor();
  for (const command of commands) {
    await report.getByText('go ' + command, { exact: true }).waitFor();
  }
  assert.equal(await report.getByText('通过', { exact: true }).count(), commands.length);
  // 页面可查看「跑了哪些命令」（ISS-06），不是只看步骤名。
  for (const row of ready.sourceCheck.commands) {
    await report.getByText(row.command.split(' ').slice(0, 2).join(' '), { exact: false }).first().waitFor();
  }
  const testReport = detail.getByRole('region', { name: '自动测试报告' });
  await testReport.getByText('通过 2 · 失败 0 · 未执行 0 · 人工验证项 1', { exact: true }).waitFor();
  assert.equal(ready.testReport.workspaceDigest, ready.workspace.digest);
  assert.equal(ready.testReport.generationId, ready.generationId);
  assert.equal(ready.testReport.confirmationSeq, ready.confirmationSeq);
  assert.match(ready.testReport.testCodeDigest, /^sha256:[0-9a-f]{64}$/);
  assert.ok(!Number.isNaN(Date.parse(ready.testReport.executedAt)));
  await testReport.getByText(testCommand, { exact: true }).waitFor();
  // 证据闸要出现在运行详情里：三条有证据的判过，worktree 基线如实判不了（ISS-06）。
  const evidenceGates = detail.getByTestId('backlog-evidence-gates');
  await evidenceGates.waitFor();
  await evidenceGates.getByText('证据闸 · 3/4 通过 · 1 判不了', { exact: true }).waitFor();
  for (const label of ['改动清单', '命令清单', '测试结果']) {
    await evidenceGates.getByText(label, { exact: false }).first().waitFor();
  }
  await evidenceGates.getByText('worktree 基线', { exact: false }).first().waitFor();
  assert.deepEqual(ready.testReport.cases.filter(row => row.testId).map(row => [row.testId, row.status, row.expectedHttp]),
    [['AC-001', 'passed', 201]]);
  const history = await fixture.request('GET', runPath.slice(0, runPath.lastIndexOf('/')));
  assert.equal(history.runs.find(run => run.id === ready.id).testReport.cases, undefined);
  const log = await fixture.page.request.get(new URL(runPath + '/test-log', fixture.page.url()).href);
  assert.equal(log.status(), 200);
  assert.equal('sha256:' + createHash('sha256').update(await log.body()).digest('hex'), ready.testReport.logDigest);
  const wrongLog = runPath.replace('/' + ready.generationId + '/', '/unknown-generation/') + '/test-log';
  assert.equal((await fixture.page.request.get(new URL(wrongLog, fixture.page.url()).href)).status(), 404);
  if (saveReportEvidence) {
    if (process.env.SHOTS) {
      mkdirSync(process.env.SHOTS, { recursive: true });
      writeFileSync(join(process.env.SHOTS, 'code-workspace.zip'), archive);
    }
    await capture(fixture, workspaceLink, '03a-code-workspace.png');
    pass('下载生成工作区，核对 ZIP 版本、模板文件、生成器及确认输入');
    await capture(fixture, report, '03b-source-check.png');
    pass('检查报告登记依赖解析、静态检查和编译，绑定当前代码摘要');
    await capture(fixture, testReport, '03c-test-report.png');
    pass('自动测试汇总、人工项、锁定版本和可回读日志一致');
  }
  const autoCheck = detail.locator('.run-check').filter({ has: fixture.page.getByText('AC-001', { exact: true }) });
  await autoCheck.getByText('自动测试通过', { exact: true }).waitFor();
  const manualCheck = detail.locator('.run-check').filter({ has: fixture.page.getByText('AC-002', { exact: true }) });
  await manualCheck.getByText('暂无人工结果', { exact: true }).waitFor();
  const link = detail.getByRole('link', { name: '打开交互预览（新标签页）', exact: true });
  await link.waitFor();
  assert.equal(new URL(await link.getAttribute('href'), fixture.page.url()).pathname, runPath + '/preview');
  return { ready, detail, manualCheck, link };
}

function runFacts(ledger, id) {
  return ledger.filter(({ type, payload }) => type.startsWith('backlog.run.') && payload.id === id).reverse();
}

function assertFinishedFact(ledger, ready) {
  const finished = runFacts(ledger, ready.id).filter(({ type }) => type === 'backlog.run.finished');
  assert.equal(finished.length, 1);
  const { previewTarget, ...result } = finished[0].payload;
  assert.deepEqual(result, ready.result);
  const workspace = runFacts(ledger, ready.id).filter(({ type }) => type === 'backlog.run.workspace.generated');
  assert.equal(workspace.length, 1);
  assert.deepEqual(workspace[0].payload, { id: ready.id, ...ready.workspace });
  const checks = runFacts(ledger, ready.id).filter(({ type }) => type === 'backlog.run.source.checked');
  assert.equal(checks.length, 1);
  // 事实列表只返回摘要，报告步骤通过对应的运行详情核对。
  assert.deepEqual(checks[0].payload, { id: ready.id, workspaceDigest: ready.sourceCheck.workspaceDigest });
  const tests = runFacts(ledger, ready.id).filter(({ type }) => type === 'backlog.run.tests.completed');
  assert.equal(tests.length, 1);
  const { cases, ...testSummary } = ready.testReport;
  assert.deepEqual(tests[0].payload, { id: ready.id, ...testSummary });
  assert.ok(workspace[0].seq < checks[0].seq && checks[0].seq < tests[0].seq && tests[0].seq < finished[0].seq,
    '源码检查先于测试报告，执行结束前登记报告');
  assert.match(previewTarget, /^http:\/\//);
}

function saveFacts(request, environment, evidence) {
  const shots = process.env.SHOTS;
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  writeFileSync(join(shots, 'facts-' + environment + '.json'), JSON.stringify({
    project: request.project, unit: request.unit, ...evidence,
  }, null, 2) + '\n');
}

async function exercisePreview(page, link, runPath, run, screenshot) {
  const context = page.context();
  const previewPath = runPath + '/preview';
  const [preview, opened] = await Promise.all([
    context.waitForEvent('page', { timeout: browserTimeout }),
    context.waitForEvent('response', {
      timeout: browserTimeout,
      predicate: response => response.request().isNavigationRequest() &&
        response.request().method() === 'GET' && new URL(response.url()).pathname === previewPath,
    }),
    link.click(),
  ]);
  try {
    preview.setDefaultTimeout(browserTimeout);
    assert.equal(opened.status(), 200, opened.ok() ? undefined : await opened.text());
    await preview.getByRole('heading', { name: 'Backlog 人工预览', exact: true }).waitFor();
    assert.equal(new URL(preview.url()).pathname, previewPath);
    await preview.getByText('执行 ' + run.id + '，目标环境 test', { exact: true }).waitFor();
    await preview.getByText('健康检查通过', { exact: true }).waitFor();
    for (const evidence of [run.result.containerId, run.workspace.digest, run.result.commit, run.result.imageDigest]) {
      await preview.getByText(evidence, { exact: true }).waitFor();
    }
    await preview.getByText(/待人工验证 1 项，尚未业务验收完成/).waitFor();
    assert.equal(await preview.getByText('版本已过期', { exact: true }).count(), 0);
    await screenshot(preview, '12-live-preview-evidence.png');
    await preview.getByRole('link', { name: '打开人工验证用例', exact: true }).click();
    await preview.getByRole('heading', { name: 'Backlog 人工验证', exact: true }).waitFor();
    const manual = preview.getByRole('article', { name: '运行详情 ' + run.id, exact: true });
    await manual.getByText('AC-002', { exact: true }).waitFor();
    await manual.getByRole('combobox', { name: '人工判定', exact: true }).waitFor();
    await screenshot(preview, '13-manual-verification-entry.png');
    await preview.goBack();
    const reference = 'LL-' + randomUUID();
    await preview.locator('input[name="field_reference"]').fill(reference);
    const response = await postFromUI(preview, previewPath,
      preview.getByRole('button', { name: '登记', exact: true }));
    assert.equal(response.status(), 200, response.ok() ? undefined : await response.text());
    await preview.getByRole('heading', { name: '服务返回 HTTP 201', exact: true }).waitFor();
    const record = JSON.parse(await preview.locator('pre').innerText());
    assert.match(record.id, /^[a-zA-Z0-9_-]+$/);
    assert.deepEqual(record.fields, { reference });
    await screenshot(preview, '04-preview-register.png');
    return record;
  } finally {
    await preview.close();
  }
}

function manualOpinion(passed) {
  return passed ? '复核通过，关闭本次手工验收' : '暂缓通过，等待凭证补签';
}

async function recordManual(page, request, runPath, check, passed, evidence) {
  await check.getByLabel('人工判定', { exact: true }).selectOption(passed ? 'passed' : 'failed');
  await check.getByLabel('人工证据', { exact: true }).fill(evidence);
  const opinion = manualOpinion(passed);
  const button = check.getByRole('button', { name: '保存人工结果', exact: true });
  assert.ok(await button.isDisabled());
  await fillOpinion(check, opinion);
  const response = await postFromUI(page, runPath + '/manual', button);
  assert.deepEqual(response.request().postDataJSON(), { testId: 'AC-002', passed, evidence, opinion });
  const saved = await readJSON(response, 200);
  const run = await request('GET', runPath);
  assert.equal(run.status, 'passed');
  const manual = run.manual['AC-002'];
  assert.deepEqual(manual, saved.manual['AC-002']);
  assert.deepEqual({ testId: manual.testId, passed: manual.passed, evidence: manual.evidence, by: manual.by },
    { testId: 'AC-002', passed, evidence, by: 'DA' });
  assert.ok(manual.at);
  await check.getByText(passed ? '人工通过' : '人工未通过', { exact: true }).waitFor();
  await check.getByText(evidence, { exact: true }).waitFor();
  return manual;
}

async function checkComparison(fixture, detail, runPath, ready, differing) {
  const { page, facts, screenshot } = fixture;
  const before = await facts();
  const quality = detail.getByRole('region', { name: '原型与运行态对比', exact: true });
  const result = differing ? '发现结构差异（4 项）' : '已检查的表单结构一致';
  await quality.getByText(result, { exact: true }).waitFor();
  if (differing) {
    await quality.getByText('查看差异', { exact: true }).click();
    await quality.getByText('运行态缺少：仓库').waitFor();
  }
  const link = quality.getByRole('link', { name: '打开还原对比（新标签页）', exact: true });
  await link.waitFor();
  const [comparison] = await Promise.all([page.waitForEvent('popup'), link.click()]);
  try {
    await comparison.waitForLoadState();
    assert.equal(new URL(comparison.url()).pathname, runPath + '/comparison');
    await comparison.getByText('静态 HTML 表单结构检查 · 未覆盖像素级还原', { exact: true }).waitFor();
    await comparison.getByText(ready.result.commit, { exact: true }).waitFor();
    const prototype = comparison.frameLocator('iframe[title="锁定原型"]');
    const actual = comparison.frameLocator('iframe[title="实际运行预览"]');
    await prototype.locator('body').getByText(differing ? '锁定的领料原型' : '领料登记', { exact: true }).waitFor({ state: 'attached' });
    await actual.locator('h1').getByText('领料单运行界面', { exact: true }).waitFor({ state: 'attached' });
    await actual.locator('input[name="field_reference"]').waitFor({ state: 'attached' });
    const heading = comparison.locator('#comparison-result');
    assert.equal(await heading.innerText(), result);
    if (differing) {
      assert.match(await comparison.locator('li').filter({ hasText: '运行态缺少：仓库' }).locator('code').innerText(), /原型位置 .*form:nth-of-type/);
      assert.match(await comparison.locator('li').filter({ hasText: '运行态新增：记录编号' }).locator('code').innerText(), /运行态位置 .*form:nth-of-type/);
      await screenshot(comparison, '09-comparison-differences.png');
    } else {
      assert.equal(await comparison.locator('li').count(), 0);
      await screenshot(comparison, '10-comparison-matched.png');
    }
    assert.deepEqual(await facts(), before);
    return { runId: ready.id, result: await heading.textContent(), commit: ready.result.commit, differences: await comparison.locator('li').allTextContents() };
  } finally {
    await comparison.close();
  }
}

// 另一会话保持在通知中心，验证无需切回 Backlog 或手动刷新就能收到终态。
async function openNotifications(page, base) {
  const source = page.context();
  const context = await source.browser().newContext({ storageState: await source.storageState(),
    viewport: { width: 1440, height: 1024 } });
  const notifications = await context.newPage();
  notifications.setDefaultTimeout(browserTimeout);
  await notifications.goto(base);
  await notifications.locator('.sidebar .trow').filter({ hasText: '通知中心' }).click();
  await notifications.getByRole('heading', { name: '通知中心', exact: true }).waitFor();
  return notifications;
}

function receiptCard(page, id) {
  return page.getByRole('article', { name: 'Backlog 执行回执 ' + id, exact: true });
}

async function readRunReceipt(page, id) {
  const response = await page.request.get(new URL('/api/notifications', page.url()).href);
  const { notifications } = await readJSON(response, 200);
  const matches = notifications.filter(note => note.receipt?.runId === id);
  assert.equal(matches.length, 1, '同一执行只有一条回执');
  return matches[0];
}

async function verifyReceipt(page, ready, runPath, screenshot) {
  const card = receiptCard(page, ready.id);
  await card.getByText('待人工验证 1 项', { exact: true }).waitFor();
  assert.equal(await card.getByText('业务验收完成', { exact: true }).count(), 0);
  for (const value of [ready.id, ready.generationId, ready.workspace.digest, ready.result.commit,
    ready.result.imageDigest, ready.result.containerId]) {
    await card.getByText(value, { exact: true }).waitFor();
  }
  const { passed, failed, notRun, incomplete = 0 } = ready.testReport;
  const testSummary = `通过 ${passed} · 失败 ${failed} · 未执行 ${notRun} · 未完成 ${incomplete}`;
  await card.getByText(testSummary, { exact: true }).waitFor();
  const preview = card.getByRole('link', { name: /打开交互预览/ });
  assert.equal(await preview.getAttribute('href'), runPath + '/preview');
  const note = await readRunReceipt(page, ready.id);
  assert.equal(note.receipt.confirmationSeq, ready.confirmationSeq);
  assert.equal(note.receipt.environment, ready.environment);
  assert.deepEqual(note.receipt.validity, ready.validity);
  assert.deepEqual(note.receipt.tests, { passed, failed, notRun, incomplete });
  assert.equal(note.receipt.previewURL, runPath + '/preview');
  assert.deepEqual(note.receipt.manual, { total: 1, pending: 1, failed: 0 });
  const response = await page.request.get(new URL(note.receipt.previewURL, page.url()).href);
  assert.equal(response.status(), 200);
  await screenshot(page, '16-receipt-pending.png');
  return note;
}

function readDeliveryMetrics(request) {
  return request('GET', '/api/delivery-metrics?project=' + encodeURIComponent(request.project));
}

function assertDeliveryRunSample(samples, request, run) {
  assert.equal(samples.length, 1);
  const [sample] = samples;
  const { projectId, unitId, generationId, runId, status, href } = sample;
  assert.deepEqual({ projectId, unitId, generationId, runId, status }, {
    projectId: request.project, unitId: request.unit, generationId: run.generationId, runId: run.id, status: run.status,
  });
  const query = new URLSearchParams({
    backlogGeneration: run.generationId, backlogProject: request.project, backlogRun: run.id, backlogUnit: request.unit,
  });
  assert.equal(href, '/?' + query);
  return sample;
}

async function verifyDeliveryDashboard({ page, request, screenshot }, sample, run) {
  await page.getByRole('button', { name: '交付指标', exact: true }).click();
  await page.getByRole('heading', { name: '交付指标', exact: true }).waitFor();
  await page.getByLabel('项目', { exact: true }).selectOption(request.project);
  const automatic = page.getByRole('region', { name: '自动执行', exact: true });
  await automatic.getByText('1 / 1', { exact: true }).waitFor();
  await page.getByRole('region', { name: '人工验证', exact: true }).getByText('1 / 1', { exact: true }).waitFor();
  await screenshot(page, '17-delivery-metrics.png');

  await automatic.getByRole('button', { name: '查看自动执行样本', exact: true }).click();
  const table = page.getByRole('table', { name: '自动执行样本表', exact: true });
  const row = table.getByRole('row').filter({ has: page.getByText(run.id, { exact: true }) });
  const link = row.getByRole('link', { name: '查看证据（新标签页）', exact: true });
  assert.equal(await link.getAttribute('href'), sample.href);
  const [evidence] = await Promise.all([page.waitForEvent('popup'), link.click()]);
  try {
    const detail = runDetail(evidence, run.id);
    await detail.getByLabel('锁定输入', { exact: true }).getByText(run.result.imageDigest, { exact: true }).waitFor();
    await detail.getByText('业务验收完成', { exact: true }).waitFor();
    const opened = new URL(evidence.url());
    assert.equal(opened.href, new URL(sample.href, page.url()).href);
    return opened.pathname + opened.search;
  } finally {
    await evidence.close();
  }
}

async function testRun(fixture) {
  const { page, panel, request, role, open, openGeneration, facts, screenshot } = fixture;
  const confirmed = await confirmGeneration(fixture, true);
  const { runsPath, confirmationSeq, generationId } = confirmed;
  await panel.getByText('自动跑通执行范围', { exact: true }).click();
  await panel.getByLabel('目标环境', { exact: true }).selectOption('test');
  const plan = await readJSON(await postFromUI(page, runsPath.replace(/\/runs$/, '/run-plan'),
    panel.getByRole('button', { name: '核对执行范围', exact: true })), 200);
  assert.deepEqual(plan.stories.map(({ id, included }) => [id, included]), [['US-001', true], ['US-002', true]]);
  const response = await postFromUI(page, runsPath, panel.getByRole('button', { name: '启动自动跑通', exact: true }));
  const start = response.request().postDataJSON();
  assert.match(start.requestId, /^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/);
  assert.deepEqual(start, { confirmationSeq, environment: 'test', excludedStoryIds: [], requestId: start.requestId });
  const initial = await readJSON(response, 202);
  assert.equal(initial.status, 'clarification');
  assertPinnedRun(initial, confirmed, 'test');
  assert(initial.gaps.some(({ storyId, testId, detail }) =>
    storyId === 'US-001' && testId === 'AC-001' && detail.includes('backlog-run-contract')), JSON.stringify(initial.gaps));

  const runPath = runsPath + '/' + encodeURIComponent(initial.id);
  const readRun = () => request('GET', runPath);
  const pinned = await readRun();
  assert.equal(pinned.status, 'clarification');
  assertPinnedRun(pinned, confirmed, 'test');
  assertPinnedChecks(pinned);
  const blockedGet = await request('GET', runPath + '/preview', undefined, 409);
  assert.match(blockedGet.error, /健康和预览检查通过后/);
  const blockedPost = await readJSON(await page.request.post(new URL(runPath + '/preview', page.url()).href, {
    form: { action: 'register', field_reference: 'LL-before-ready' },
  }), 409);
  assert.deepEqual(blockedPost, blockedGet);
  const detail = runDetail(panel, initial.id);
  const clarification = runStatus(detail, '待补执行契约');
  await clarification.waitFor();
  await detail.getByRole('button', { name: '提交契约并继续', exact: true }).waitFor();
  assert.equal(await detail.getByRole('link', { name: /打开交互预览/ }).count(), 0);
  pass('PA 确认并启动测试环境，缺少 AD 契约时等待澄清，预览返回 409');
  const pendingComparison = await page.request.get(new URL(runPath + '/comparison', page.url()).href);
  assert.equal(pendingComparison.status(), 200);
  assert.match(await pendingComparison.text(), /<h2 id="comparison-result">判不了<\/h2>/);
  assert.match(await pendingComparison.text(), /执行尚无可核对的运行预览/);
  assert.doesNotMatch(await pendingComparison.text(), /title="实际运行预览" srcdoc=/);
  pass('运行容器未就绪时，还原对比返回判不了');

  await role('DA');
  await open();
  await openGeneration(generationId);
  const contractInput = detail.getByLabel('执行契约 JSON', { exact: true });
  await contractInput.fill(contractJSON);
  await capture(fixture, contractInput, '02-da-contract.png');
  const notifications = await openNotifications(page, fixture.base);
  assert.equal(await receiptCard(notifications, initial.id).count(), 0);
  await fillOpinion(detail.getByTestId('backlog-run-contract'), contractOpinion);
  const contractResponse = await postFromUI(page, runPath + '/contract',
    detail.getByRole('button', { name: '提交契约并继续', exact: true }));
  assert.deepEqual(contractResponse.request().postDataJSON(), { ...contract, opinion: contractOpinion });
  const queued = await readJSON(contractResponse, 202);
  assert.equal(queued.id, initial.id);
  assert.equal(queued.status, 'queued');

  const liveTimeline = detail.getByTestId('backlog-run-timeline');
  const runningStep = liveTimeline.locator('[data-state="running"][aria-current="step"]');
  await runningStep.getByText('执行中', { exact: true }).waitFor({ timeout: 30_000 });
  await runningStep.locator('time[datetime]').first().waitFor();
  await capture(fixture, liveTimeline, '20-live-run-timeline.png');
  pass('运行面板自动显示当前执行节点及账本记录的开始时间');

  const { ready, manualCheck, link } = await verifyReady(fixture, confirmed, runPath, initial.id, 'test', { saveReportEvidence: true });
  const pendingMetrics = await readDeliveryMetrics(request);
  assert.equal(pendingMetrics.projectCreated.count, 1);
  assert.deepEqual([pendingMetrics.inputs.ready, pendingMetrics.inputs.total], [5, 5]);
  assert.deepEqual([pendingMetrics.generation.passed, pendingMetrics.generation.total], [1, 1]);
  assert.equal(pendingMetrics.confirmations.count, 1);
  assert.deepEqual([pendingMetrics.automatic.passed, pendingMetrics.automatic.total], [1, 1]);
  assert.deepEqual([pendingMetrics.manual.completed, pendingMetrics.manual.passed, pendingMetrics.manual.total], [0, 0, 1]);
  const automaticSample = assertDeliveryRunSample(pendingMetrics.automatic.samples, request, ready);
  await capture(fixture, detail.getByLabel('锁定输入', { exact: true }).getByText(ready.result.imageDigest, { exact: true }), '03-test-ready.png');
  const pendingReceipt = await verifyReceipt(notifications, ready, runPath, screenshot);
  const record = await exercisePreview(page, link, runPath, ready, screenshot);
  const lookup = await page.request.post(new URL(runPath + '/preview', page.url()).href, {
    form: { action: 'lookup', recordId: record.id },
  });
  assert.equal(lookup.status(), 200);
  assert.match(await lookup.text(), /服务返回 HTTP 200/);
  pass('DA 从 Backlog 补交契约，AC-001 实跑通过，容器预览现场登记返回 201');
  const livePreview = await request('GET', runPath + '/preview/status');
  assert.equal(livePreview.status, 'ready');
  assert.equal(livePreview.freshness, 'current');
  pass('预览核对真实实例、当前版本和待人工验证，验证入口定位同一执行');

  const manualFailed = await recordManual(page, request, runPath, manualCheck, false, '首次核对：纸质凭证缺少经办人签字。');
  await detail.getByText('人工验证未通过', { exact: true }).waitFor();
  assert.equal(await detail.getByText('业务验收完成', { exact: true }).count(), 0);
  await capture(fixture, manualCheck.getByText(manualFailed.evidence, { exact: true }), '05-manual-failed.png');
  const manualPassed = await recordManual(page, request, runPath, manualCheck, true, '复核：纸质凭证已补签，经办人签字清晰。');
  const completedMetrics = await readDeliveryMetrics(request);
  assert.deepEqual(completedMetrics.automatic, pendingMetrics.automatic);
  assert.deepEqual([completedMetrics.manual.completed, completedMetrics.manual.passed, completedMetrics.manual.total], [1, 1, 1]);
  await detail.getByText('业务验收完成', { exact: true }).waitFor();
  const completedCard = receiptCard(notifications, ready.id);
  await completedCard.getByText('业务验收完成', { exact: true }).waitFor();
  assert.equal(await completedCard.count(), 1);
  const completedReceipt = await readRunReceipt(notifications, ready.id);
  assert.equal(completedReceipt.id, pendingReceipt.id);
  assert.equal(completedReceipt.at, pendingReceipt.at);
  assert.deepEqual(completedReceipt.receipt.manual, { total: 1, pending: 0, failed: 0 });
  await completedCard.getByRole('link', { name: '查看运行详情', exact: true }).click();
  await runDetail(notifications, ready.id).getByText('业务验收完成', { exact: true }).waitFor();
  await notifications.context().close();
  pass('通知中心实时收到通过回执，人工结果更新沿用同一回执，详情与预览指向原执行');
  await capture(fixture, manualCheck.getByText(manualPassed.evidence, { exact: true }), '06-manual-passed.png');
  const ledger = await facts();
  const events = runFacts(ledger, initial.id).filter(({ type }) => type !== 'backlog.run.stage.recorded');
  assert.deepEqual(events.map(({ type, actor }) => [type, actor]), [
    ['backlog.run.requested', 'PA'], ['backlog.run.contract.admitted', 'DA'],
    ['backlog.run.started', 'DA'], ['backlog.run.workspace.generated', 'DA'], ['backlog.run.source.checked', 'DA'],
    ['backlog.run.tests.completed', 'DA'], ['backlog.run.committed', 'DA'], ['backlog.run.image.built', 'DA'], ['backlog.run.finished', 'DA'],
    ['backlog.run.manual.recorded', 'DA'], ['backlog.run.manual.recorded', 'DA'],
  ]);
  const manualFacts = events.filter(({ type }) => type === 'backlog.run.manual.recorded').map(({ payload }) => {
    const { versionGuarded, ...verdict } = payload;
    if (versionGuarded !== undefined) assert.equal(versionGuarded, true);
    return verdict;
  });
  assert.deepEqual(manualFacts,
    [manualFailed, manualPassed].map(({ id, testId, passed, evidence }) => ({ id, testId, passed, evidence })));
  assertFinishedFact(ledger, ready);
  const commit = ready.commitEvidence;
  assert.match(commit.number, /^sha256:[0-9a-f]{64}$/);
  assert.equal(commit.treeSha, commit.number);
  assert.equal(commit.workspaceDigest, ready.workspace.digest);
  assert.equal(commit.snapshotSeq, ready.snapshotSeq);
  assert.equal(commit.snapshotHash, ready.snapshotHash);
  assert.equal(commit.confirmationSeq, ready.confirmationSeq);
  assert.equal(commit.artifact.bundleDigest, ready.result.commit);
  assert.match(commit.artifact.commitId, /^[0-9a-f]{40}$/);
  assert.match(commit.artifact.codeTreeSha, /^[0-9a-f]{40}$/);
  const goMod = commit.artifact.files.find(file => file.path === 'go.mod');
  assert.match(goMod?.digest, /^sha256:[0-9a-f]{64}$/);
  assert.deepEqual(commit.inputs, [...ready.inputs].sort((a, b) => a.kind.localeCompare(b.kind)));
  assert.equal(commit.changeStatus, 'initial');
  assert.equal(commit.changes.length, commit.artifact.files.length + commit.inputs.length);
  assert.ok(commit.changes.every(change => change.change === 'added'));
  const committed = events.filter(({ type }) => type === 'backlog.run.committed');
  assert.equal(committed.length, 1);
  const [atomicFact] = committed;
  const { versionGuarded, ...recordedCommit } = atomicFact.payload;
  if (versionGuarded !== undefined) assert.equal(versionGuarded, true);
  // /api/facts 仅公开标量，文件清单和锁定输入通过运行详情核对。
  const { artifact, inputs, changes, versionGuarded: detailGuard, ...commitScalars } = commit;
  if (detailGuard !== undefined) assert.equal(detailGuard, true);
  assert.deepEqual(recordedCommit, commitScalars);
  const commitStep = ready.timeline.steps.find(step => step.id === 'commit');
  assert.equal(commitStep.finishedAt, atomicFact.at);
  assert.deepEqual(commitStep.evidence, [{ kind: 'commit', value: ready.result.commit }]);

  const commitEvidence = detail.getByTestId('backlog-commit-evidence');
  await commitEvidence.getByText('查看完整提交树与变更', { exact: true }).click();
  await commitEvidence.locator('details[open]').waitFor();
  const fileTree = commitEvidence.getByRole('table', { name: '完整文件树', exact: true });
  const fileRow = fileTree.getByRole('row').filter({ has: page.getByText(goMod.path, { exact: true }) });
  await fileRow.getByText(goMod.digest, { exact: true }).waitFor();
  const prdInput = inputs.find(pin => pin.kind === 'prd');
  const inputRefs = commitEvidence.getByRole('table', { name: '锁定输入引用', exact: true });
  const inputRow = inputRefs.getByRole('row').filter({ has: page.getByText(prdInput.kind, { exact: true }) });
  await inputRow.getByText('#' + prdInput.sourceSeq, { exact: true }).waitFor();
  await inputRow.getByText(prdInput.digest, { exact: true }).waitFor();
  // 页面可查看「改了哪些文件、跑了哪些命令」（ISS-06）。命令串里的模板花括号
  // 会让精确文本匹配失败，这里按子命令前缀逐条确认它们真的渲染出来了。
  const commandList = commitEvidence.getByTestId('commit-command-list');
  for (const row of commit.artifact.commands) {
    const probe = row.command.includes('go test') ? 'go test -json' : row.command.split(' ').slice(0, 2).join(' ');
    await commandList.getByText(probe, { exact: false }).first().waitFor();
  }
  await screenshot(commitEvidence, '21-atomic-commit-evidence.png');
  pass('提交号码、锁定制品树、变更清单和通过节点来自同一账本事实');

  const timelineFacts = runFacts(ledger, ready.id).filter(({ type }) => type === 'backlog.run.stage.recorded');
  const stageFact = (stage, state) => timelineFacts.find(({ payload }) =>
    payload.stage === stage && payload.state === state);
  assert.deepEqual(timelineFacts.map(({ payload }) => [payload.stage, payload.state]), [
    ['check', 'running'], ['tests', 'running'], ['commit', 'running'],
    ['build', 'running'], ['runtime', 'running'],
  ]);
  const imageFacts = events.filter(({ type }) => type === 'backlog.run.image.built');
  assert.equal(imageFacts.length, 1);
  const [imageFact] = imageFacts;
  assert.ok(stageFact('commit', 'running').seq < atomicFact.seq && atomicFact.seq < stageFact('build', 'running').seq &&
    stageFact('build', 'running').seq < imageFact.seq && imageFact.seq < stageFact('runtime', 'running').seq,
  '验收通过后提交，生成并记录镜像后才启动');
  const image = ready.buildEvidence;
  assert.equal(image.commitNumber, commit.number);
  assert.equal(image.treeSha, commit.treeSha);
  assert.equal(image.workspaceDigest, ready.workspace.digest);
  assert.equal(image.testLogDigest, ready.testReport.logDigest);
  assert.equal(image.artifact.binaryDigest, ready.result.binaryDigest);
  assert.equal(image.artifact.imageDigest, ready.result.imageDigest);
  assert.equal(image.artifact.imageRef, ready.result.imageDigest);
  assert.equal(ready.result.builtImage, image.artifact.imageDigest);
  assert.equal(imageFact.payload.commitNumber, commit.number);
  const logURL = new URL(runPath + '/build-log', page.url()).href;
  const buildLog = await page.request.get(logURL);
  assert.equal(buildLog.status(), 200);
  assert.match(await buildLog.text(), /FROM scratch|COPY service|Successfully built/i);
  assert.equal('sha256:' + createHash('sha256').update(await buildLog.body()).digest('hex'), image.artifact.logDigest);
  const unsigned = await page.context().browser().newContext();
  try {
    assert.equal((await unsigned.request.get(logURL)).status(), 403);
  } finally {
    await unsigned.close();
  }
  const evidence = detail.getByTestId('backlog-build-evidence');
  await evidence.waitFor();
  assert.equal(new URL(await evidence.getByRole('link', { name: /构建日志/ }).getAttribute('href'), page.url()).href, logURL);
  await capture(fixture, evidence, '22-committed-image-evidence.png');
  pass('真实镜像、同一提交与通过的测试报告一次关联，镜像日志可回读且需要会话');
  assert.deepEqual(ready.timeline.steps.map(({ id, state }) => [id, state]),
    ['request', 'generate', 'check', 'tests', 'commit', 'build', 'runtime'].map(id => [id, 'passed']));
  for (const stage of ['check', 'tests', 'commit', 'build', 'runtime']) {
    const step = ready.timeline.steps.find(({ id }) => id === stage);
    const started = stageFact(stage, 'running');
    assert.equal(step.startedAt, started.at);
    assert.equal(step.actor, started.actor);
  }
  const build = ready.timeline.steps.find(({ id }) => id === 'build');
  assert.equal(build.finishedAt, imageFact.at);
  assert.deepEqual(build.evidence, [
    { kind: 'binary', value: ready.result.binaryDigest }, { kind: 'image-build', value: image.artifact.imageDigest },
    { kind: 'build-log', value: image.artifact.logDigest },
  ]);
  const progress = detail.getByTestId('backlog-run-timeline');
  await progress.locator('[data-step="runtime"]').getByText('已通过', { exact: true }).waitFor();
  await capture(fixture, progress, '18-run-timeline.png');
  pass('执行轨迹的步骤、时间、主体和构建制品与本次账本事实一致');

  const dashboardRunHref = await verifyDeliveryDashboard(fixture, automaticSample, ready);
  pass('交付指标区分自动通过与人工验收，仪表盘样本打开同一轮执行和镜像');
  const historical = await verifyHistoricalRun(fixture, confirmed, runPath, completedReceipt, record);
  saveFacts(request, 'test', {
    confirmed, plan, start, pinned, blockedGet, blockedPost, queued, ready, record, manualFailed, manualPassed,
    livePreview, pendingReceipt, completedReceipt, ledger, historical,
    deliveryMetrics: { pending: pendingMetrics, completed: completedMetrics, dashboardRunHref },
  });
  firstProjectRun = { runPath, requestId: start.requestId, record, ready, sourceLookup: lookup.status() };
  pass('AC-002 在页面先显示人工未通过，再显示人工通过，两次证据均可回放');
  await verifyHistoricalAudit(fixture, runPath, confirmed, ready);
}

async function verifyHistoricalAudit(fixture, runPath, confirmed, ready) {
  const { page, request, facts } = fixture;
  const runsPath = '/api/projects/' + encodeURIComponent(request.project) + '/backlog-audit';
  const before = await Promise.all([facts(), facts('units')]);
  const index = await request('GET', runsPath + '?runId=' + encodeURIComponent(ready.id));
  assert.equal(index.runs.length, 1);
  const [entry] = index.runs;
  assert.deepEqual([entry.runId, entry.unitId, entry.generationId], [ready.id, request.unit, confirmed.generationId]);
  assert.equal(entry.snapshot, undefined, '索引只返回摘要');
  const auditPath = runPath + '/audit';
  const audit = await request('GET', auditPath);
  const accepted = runFacts(before[0], ready.id);
  const auditActions = audit.actions;
  const actionOf = kind => auditActions.find(action => action.kind === kind);
  const rejected = actionOf('draft.rejected');
  const edited = actionOf('draft.edited');
  const confirmedDraft = actionOf('draft.confirmed');
  const contract = actionOf('contract.confirmed');
  assert.deepEqual([rejected.opinion, edited.opinion, confirmedDraft.opinion, contract.opinion],
    [draftOpinions.rejected, draftOpinions.edited, draftOpinions.confirmed, contractOpinion]);
  assert.deepEqual([rejected.role, edited.role, confirmedDraft.role, contract.role], ['PA', 'PA', 'PA', 'DA']);
  assert.ok(rejected.seq < edited.seq && edited.seq < confirmedDraft.seq && confirmedDraft.seq < contract.seq);
  assert.equal(confirmedDraft.seq, confirmed.confirmationSeq);
  assert.equal(edited.before, rejected.after);
  assert.equal(edited.after, '#' + edited.seq);
  assert.equal(confirmedDraft.before, edited.after);
  assert.equal(confirmedDraft.after, edited.after);
  assert.deepEqual(auditActions.filter(action => action.kind === 'manual.recorded').map(action => action.opinion),
    [manualOpinion(false), manualOpinion(true)]);
  for (const { payload } of before[0].filter(fact => fact.type.startsWith('backlog.'))) {
    assert.equal(payload?.opinion, undefined, '普通事实摘要不返回操作意见');
  }
  assert.equal(audit.productionStatus, 'unknown', '测试预览没有生产批次证据');
  const byType = type => accepted.find(fact => fact.type === type);
  assert.deepEqual(audit.snapshot.pins, confirmed.snapshot.pins);
  assert.equal(audit.snapshot.hash, confirmed.snapshot.hash);
  assert.equal(audit.confirmationSeq, confirmed.confirmationSeq);
  assert.equal(audit.tests.passed, byType('backlog.run.tests.completed').payload.passed);
  assert.deepEqual(audit.sourceChecks, ready.sourceCheck.steps.map(({ command }) => ({ command, passed: true })));
  assert.equal(audit.commit, byType('backlog.run.committed').payload.number);
  const built = byType('backlog.run.image.built');
  const buildStep = audit.timeline.steps.find(step => step.id === 'build');
  assert.equal(built.payload.commitNumber, audit.commit);
  assert.equal(buildStep.finishedAt, built.at);
  assert.equal(audit.imageDigest, byType('backlog.run.finished').payload.imageDigest);
  assert.equal(audit.imageDigest, ready.buildEvidence.artifact.imageDigest);
  assert.equal(audit.instance.containerId, byType('backlog.run.finished').payload.containerId);
  assert.equal(audit.instance.healthStatus, 200);
  assert.equal(audit.instance.recordedAt, byType('backlog.run.finished').at);
  const generated = audit.timeline.steps.find(step => step.id === 'generate');
  assert.equal(generated.agent, byType('backlog.run.workspace.generated').payload.generator);
  await request('GET', runsPath.replace(request.project, 'unknown-project') + '?runId=' + encodeURIComponent(ready.id), undefined, 404);
  assert.deepEqual(await Promise.all([facts(), facts('units')]), before, '审计接口不写账本');
  pass('项目和执行 ID 绑定原锁定输入、Agent 版本、提交、测试、镜像和实例证据');

  await page.getByRole('button', { name: '执行审计', exact: true }).click();
  await page.getByLabel('项目', { exact: true }).selectOption(request.project);
  await page.getByLabel('执行 ID', { exact: true }).fill(ready.id);
  await page.getByRole('button', { name: '查询', exact: true }).click();
  const detail = page.getByRole('region', { name: '执行审计 ' + ready.id, exact: true });
  await detail.getByText(audit.instance.containerId, { exact: true }).waitFor();
  // 审计页要能回答「四类证据各自判成什么」。
  // worktree 基线在 ISS-05 落地前没有写入方：那条必须如实判不了，不能判绿。
  assert.deepEqual(audit.evidenceGates.map(gate => [gate.key, gate.ok, gate.unknown === true]),
    [['diff', true, false], ['commands', true, false], ['worktree', false, true], ['tests', true, false]]);
  await detail.getByRole('link', { name: '下载测试日志证据', exact: true }).waitFor();
  const testLog = detail.getByRole('link', { name: '下载测试日志证据', exact: true });
  const log = await page.request.get(new URL(await testLog.getAttribute('href'), page.url()).href);
  assert.equal(log.status(), 200);
  assert.equal('sha256:' + createHash('sha256').update(await log.body()).digest('hex'), ready.testReport.logDigest);
  const prdLink = detail.getByRole('link', { name: /^PRD / });
  const oldSource = await page.request.get(new URL(await prdLink.getAttribute('href'), page.url()).href);
  assert.equal(oldSource.status(), 200);
  assert.doesNotMatch(await oldSource.text(), /登记领料并记录经办人/);
  await capture(fixture, detail.getByRole('heading', { name: '执行证据', exact: true }), '29-historical-audit.png');
  await detail.getByText(contractOpinion, { exact: true }).waitFor();
  await detail.getByText('判不了，缺少本次执行与生产发布的关联记录。', { exact: true }).waitFor();
  await capture(fixture, detail.getByText(draftOpinions.edited, { exact: true }), '30-human-audit.png');
  pass('执行审计显示 PA 和 DA 的意见、前后版本及人工验证，并对普通事实摘要隐藏意见');
  saveFacts(request, 'historical-audit', {
    audit, sourceStatus: oldSource.status(), logStatus: log.status(),
    ledger: accepted.filter(fact => ['backlog.run.workspace.generated', 'backlog.run.tests.completed',
      'backlog.run.committed', 'backlog.run.image.built', 'backlog.run.finished'].includes(fact.type)),
  });
  pass('源码输入换版后仍可从审计界面回读原件和同一执行的测试日志');
}

function assertStaleValidity(validity, inputs) {
  assert.equal(validity.status, 'changed');
  assert.deepEqual(validity.changedInputs, inputs);
  for (const node of ['tests', 'build', 'preview']) {
    assert.ok(validity.rerun.includes(node), '过期结果缺少重跑节点 ' + node);
  }
}

async function verifyHistoricalRun(fixture, confirmed, runPath, currentReceipt, record) {
  const { page, panel, request, role, open, openGeneration, facts, generate, screenshot } = fixture;
  const fresh = await request('GET', runPath);
  assert.equal(fresh.validity.status, 'current');
  assert.equal(fresh.manual['AC-002'].passed, true);
  await role('PA');
  const replacement = await uploadMarkdown(fixture, 'prd', 'historical-prd.md',
    prd.replace('## US-001 登记领料', '## US-001 登记领料并记录经办人'));
  const stalePRD = await request('GET', runPath);
  assertStaleValidity(stalePRD.validity, ['prd']);
  const replay = await generate(confirmed.snapshot);
  assert.equal(replay.id, confirmed.generationId);

  const replacementPrototype = await readJSON(await page.request.post(
    new URL('/api/prototype-deliveries?pbc=' + request.unit, page.url()).href, {
      multipart: { file: { name: 'replacement.html', mimeType: 'text/html', buffer: Buffer.from(matchingPrototype) } },
    }), 201);
  assert.notEqual(replacementPrototype.digest, confirmed.snapshot.pins.find(({ kind }) => kind === 'proto').digest);
  const afterReplacement = await facts();
  const historicalDetail = await request('GET', runPath);
  assert.equal(historicalDetail.status, 'passed');
  assertPinnedRun(historicalDetail, confirmed, 'test');
  assert.deepEqual(historicalDetail.result, fresh.result);
  assert.deepEqual(historicalDetail.testReport, fresh.testReport);
  assert.deepEqual(historicalDetail.manual, fresh.manual);
  assertStaleValidity(historicalDetail.validity, ['prd', 'proto']);

  await role('DA');
  await open();
  await openGeneration(confirmed.generationId);
  const detail = runDetail(panel, fresh.id);
  await runStatus(detail, '历史执行 · 版本已过期').waitFor();
  const validity = detail.getByRole('region', { name: '结果有效性' });
  await validity.getByText(/变更输入：.*PRD.*原型/).waitFor();
  await validity.getByText(/需重跑：.*自动测试.*构建镜像.*预览/).waitFor();
  await detail.getByText('历史人工验证已通过', { exact: true }).waitFor();
  assert.equal(await runStatus(detail, '自动步骤通过').count(), 0);
  assert.equal(await detail.getByText('业务验收完成', { exact: true }).count(), 0);
  await capture(fixture, validity, '13-historical-result.png');

  const previewStatus = await request('GET', runPath + '/preview/status');
  assert.equal(previewStatus.status, 'ready');
  assert.equal(previewStatus.freshness, 'changed');
  const previewLink = detail.getByRole('link', { name: /打开交互预览/ });
  const [preview] = await Promise.all([page.waitForEvent('popup'), previewLink.click()]);
  let historicalLookup;
  try {
    await preview.getByText('版本已过期', { exact: true }).waitFor();
    assert.equal(new URL(preview.url()).pathname, runPath + '/preview');
    await preview.getByText(fresh.result.imageDigest, { exact: true }).waitFor();
    assert.equal(await preview.getByRole('button', { name: '登记', exact: true }).count(), 0);
    await preview.getByLabel('记录编号', { exact: true }).fill(record.id);
    const lookup = await postFromUI(preview, runPath + '/preview',
      preview.getByRole('button', { name: '查询', exact: true }));
    assert.equal(lookup.status(), 200);
    await preview.getByRole('heading', { name: '服务返回 HTTP 200', exact: true }).waitFor();
    historicalLookup = { status: lookup.status(), record: JSON.parse(await preview.locator('pre').innerText()) };
    assert.deepEqual(historicalLookup.record, record);
    await screenshot(preview, '12-historical-preview-evidence.png');
  } finally {
    await preview.close();
  }
  const previewWrite = await readJSON(await page.request.post(new URL(runPath + '/preview', page.url()).href, {
    form: { action: 'register', field_reference: 'LL-stale-fixture' },
  }), 409);
  assert.match(previewWrite.error, /输入.*已变化|版本.*过期/);
  const manualWrite = await request('POST', runPath + '/manual', {
    testId: 'AC-002', passed: false, evidence: '历史执行不得改写原人工判定',
  }, 409);
  assert.match(manualWrite.error, /输入.*已变化|版本.*过期/);
  assert.deepEqual((await request('GET', runPath)).manual, fresh.manual);
  const comparison = await checkComparison(fixture, detail, runPath, fresh, true);
  pass('原型换版后仍按锁定原件并排检查，自动与人工证据仍可定位差异');

  const notifications = await openNotifications(page, fixture.base);
  let historicalReceipt;
  try {
    const card = receiptCard(notifications, fresh.id);
    await card.getByText('历史人工验证已通过', { exact: true }).waitFor();
    assert.equal(await card.getByText('业务验收完成', { exact: true }).count(), 0);
    historicalReceipt = await readRunReceipt(notifications, fresh.id);
    assert.equal(historicalReceipt.id, currentReceipt.id);
    assert.equal(historicalReceipt.at, currentReceipt.at);
    assert.deepEqual(historicalReceipt.receipt.validity, historicalDetail.validity);
    assert.deepEqual(historicalReceipt.receipt.manual, currentReceipt.receipt.manual);
    assert.equal(historicalReceipt.receipt.previewURL, runPath + '/preview');

    const detailURL = new URL(runPath, notifications.url()).href;
    let usedLaggingDetail = false;
    // 用换版前的真实详情模拟迟到的读数，健康和版本仍由实际状态接口核对。
    await notifications.route(detailURL, route => {
      usedLaggingDetail = true;
      return route.fulfill({ json: fresh });
    });
    await card.getByRole('link', { name: '查看运行详情', exact: true }).click();
    const opened = runDetail(notifications, fresh.id);
    await opened.getByText('历史人工验证已通过', { exact: true }).waitFor();
    assert.ok(usedLaggingDetail);
    assert.equal(await opened.getByText('业务验收完成', { exact: true }).count(), 0);
  } finally {
    await notifications.context().close();
  }
  assert.deepEqual(await facts(), afterReplacement, '回看历史证据和拒绝旧写入都不追加事实');
  pass('旧执行预览可查询原记录，登记与人工判定写入都返回 409');
  return { fresh, replacement, stalePRD, replacementPrototype, historicalDetail, replay, previewStatus, previewWrite, manualWrite,
    historicalLookup, historicalReceipt, comparison, ledger: afterReplacement };
}

async function staleClarificationRun(fixture) {
  const { page, panel, request, role, open, openGeneration, facts } = fixture;
  const confirmed = await confirmGeneration(fixture);
  const { runsPath, snapshot, confirmationSeq } = confirmed;
  const start = { confirmationSeq, environment: 'test', excludedStoryIds: [], requestId: randomUUID() };
  const initial = await request('POST', runsPath, start, 202);
  assert.equal(initial.status, 'clarification');
  assertPinnedRun(initial, confirmed, 'test');
  const runPath = runsPath + '/' + encodeURIComponent(initial.id);
  const prdPin = snapshot.pins.find(({ kind }) => kind === 'prd');
  const replacement = await uploadMarkdown(fixture, 'prd', 'stale-clarification-prd.md',
    prd.replace('## US-001 登记领料', '## US-001 登记领料并核对库存'));
  assert.notEqual(replacement.version, prdPin.version);
  const preflight = await request('GET', inputsURL(request));
  const locked = preflight.snapshots.find(({ seq }) => seq === snapshot.seq);
  assert.equal(locked.freshness, 'changed');
  assert.deepEqual(locked.changed, ['prd']);
  assert.equal(locked.hash, snapshot.hash);
  assert.deepEqual(locked.pins, snapshot.pins);
  assert.equal(preflight.inputs.find(({ kind }) => kind === 'prd').version, replacement.version);
  const oldPRD = await request('GET', inputsURL(request) + '/' + snapshot.seq + '/prd');
  assert.deepEqual(oldPRD, { ...prdPin, text: prd });

  const before = await facts();
  const newRequest = await request('POST', runsPath, { ...start, requestId: randomUUID() }, 409);
  assert.match(newRequest.error, /输入已变化/);
  const replay = await request('POST', runsPath, start, 202);
  assert.equal(replay.id, initial.id);
  assert.equal(replay.status, 'clarification');
  await role('DA');
  // 使用成功场景提交过的同一份有效契约，确保 409 来自输入过期。
  const rejected = await request('POST', runPath + '/contract', contract, 409);
  assert.match(rejected.error, /输入.*已变化|版本.*过期/);
  const after = await request('GET', runPath);
  assert.equal(after.status, 'clarification');
  assertPinnedRun(after, confirmed, 'test');
  assertStaleValidity(after.validity, ['prd']);
  assert.equal(after.workspace, undefined);
  assert.equal(after.testReport, undefined);
  assert.equal(after.result, undefined);
  await request('GET', runPath + '/workspace', undefined, 404);
  await request('GET', runPath + '/test-log', undefined, 404);
  await request('GET', runPath + '/preview', undefined, 409);
  const ledger = await facts();
  assert.deepEqual(ledger, before, '拒绝旧契约和重放原预约都不追加事实');
  assert.deepEqual(runFacts(ledger, initial.id).map(({ type }) => type), ['backlog.run.requested']);
  await open();
  await openGeneration(confirmed.generationId);
  const detail = runDetail(panel, initial.id);
  await panel.getByTestId('backlog-draft-input-status').filter({ hasText: '输入已变化' }).waitFor();
  await runStatus(detail, '待补执行契约').waitFor();
  await capture(fixture, detail, '01-stale-clarification.png');
  saveFacts(request, 'stale-clarification', {
    confirmed, initial, replacement, locked, oldPRD, newRequest, replay, rejected, after, ledger,
  });
  pass('PRD 换版后旧待澄清契约返回 409，原预约可回读且没有工作流、工作区、测试或预览产物');
}

async function staleActiveRun(fixture) {
  const { request, facts } = fixture;
  const ad = ['# 领料设计', '', '~~~backlog-run-contract', contractJSON, '~~~'].join('\n');
  await uploadMarkdown(fixture, 'ad', 'stale-running-ad.md', ad);
  const confirmed = await confirmGeneration(fixture);
  const { runsPath, confirmationSeq } = confirmed;
  const start = { confirmationSeq, environment: 'test', excludedStoryIds: [], requestId: randomUUID() };
  const initial = await request('POST', runsPath, start, 202);
  assert.ok(['queued', 'running'].includes(initial.status), JSON.stringify(initial));
  const runPath = runsPath + '/' + encodeURIComponent(initial.id);
  const deadline = Date.now() + readyTimeout;
  const sideEffects = new Set(['commit', 'recover', 'build', 'runtime']);
  let started, replacement;
  do {
    const observed = runFacts(await facts(), initial.id);
    assert.ok(!observed.some(({ type, payload }) => type === 'backlog.run.finished' ||
      (type === 'backlog.run.stage.recorded' && sideEffects.has(payload.stage))),
    '必须在真实执行进入提交、构建或启动之前换版');
    started = observed.find(({ type }) => type === 'backlog.run.started');
    if (started) {
      // 直接保存有效 PRD，缩短观察启动事实与落账之间的窗口。并发写入冲突期间持续核对执行阶段。
      const response = await request('POST', '/api/artifacts?pbc=' + encodeURIComponent(request.unit), {
        artifact: 'prd', text: prd.replace('## US-001 登记领料', '## US-001 登记现场领料'),
      }, [201, 409]);
      if (response.version) {
        replacement = response;
        break;
      }
      assert.match(response.error, /账本已更新|并发|写入没有成功/);
    }
    await delay(35);
  } while (Date.now() < deadline);
  assert.ok(started && replacement, '未能在真实执行开始后、提交前记录 PRD 换版');
  assert.equal(replacement.artifact, 'prd');

  let failed;
  do {
    failed = await request('GET', runPath);
    if (failed.status === 'failed') break;
    assert.equal(failed.status, 'running', '旧输入不能继续跑通：' + JSON.stringify(failed));
    await delay(150);
  } while (Date.now() < deadline);
  assert.equal(failed.status, 'failed');
  assert.ok(['commit', 'build', 'runtime'].includes(failed.result.stage), JSON.stringify(failed.result));
  assert.match(failed.result.error, /输入.*已变化|版本.*过期/);
  assertStaleValidity(failed.validity, ['prd']);
  assertPinnedRun(failed, confirmed, 'test');
  for (const key of ['commit', 'binaryDigest', 'imageDigest', 'containerId']) {
    assert.equal(failed.result[key], undefined, '过期执行不应取得 ' + key);
  }
  assert.equal(failed.commitEvidence, undefined);
  assert.equal(failed.result.previewReady, false);
  const preview = await request('GET', runPath + '/preview/status');
  assert.equal(preview.status, 'blocked');
  assert.equal(preview.freshness, 'changed');
  await request('GET', runPath + '/preview', undefined, 409);
  const ledger = await facts();
  const events = runFacts(ledger, initial.id);
  const changed = ledger.find(({ type, payload }) => type === 'artifact.drafted' &&
    payload.t === 'prd' && payload.v === replacement.version);
  const finished = events.filter(({ type }) => type === 'backlog.run.finished');
  assert.equal(finished.length, 1);
  assert.ok(changed && started.seq < changed.seq && changed.seq < finished[0].seq,
    '单元账本须证明先开始执行、再换版、最后被阻断');
  assert.ok(events.some(({ type }) => type === 'backlog.run.tests.completed'), '保留本轮的节点诊断事实');
  assert.ok(!events.some(({ type, payload }) => type === 'backlog.run.committed' || type === 'backlog.run.image.built' ||
    (type === 'backlog.run.stage.recorded' && sideEffects.has(payload.stage))),
  '旧执行在换版后不得开始提交、构建或启动');
  saveFacts(request, 'stale-active', { confirmed, initial, started, replacement, changed, failed, preview, ledger });
  pass('账本证明执行开始后发生 PRD 换版，保留测试诊断且阻断提交、构建与启动');
}

async function devRun(fixture) {
  const { request, facts, generate, readGeneration } = fixture;
  // 先替换夹具的普通 AD，再锁定快照，让本轮从固定的 Markdown 围栏读取契约。
  const ad = ['# 领料设计', '', '~~~backlog-run-contract',
    JSON.stringify({ ...contract, spec: { ...contract.spec, scenarios: [] } }, null, 2), '~~~'].join('\n');
  const upload = await uploadMarkdown(fixture, 'ad', 'run-contract-ad.md', ad);
  const confirmed = await confirmGeneration(fixture);
  const { snapshot, runsPath, confirmationSeq, generationId } = confirmed;
  const generation = await readGeneration(generationId);
  assertTaskContract(generation.taskContract, 'backlog-generation', 'low', 'locked-inputs-draft');
  assert.ok(Number.isInteger(snapshot.registrySeq) && snapshot.registrySeq > 0);
  assert.ok(Number.isInteger(snapshot.seq) && snapshot.seq > 0);
  assert.match(snapshot.hash, /^sha256:[a-f0-9]{64}$/);
  const scope = {
    projectId: request.project, unitId: request.unit, registrySeq: snapshot.registrySeq,
    snapshotSeq: snapshot.seq, snapshotHash: snapshot.hash,
  };
  const generationTask = { ...scope, id: generationId, taskContract: generation.taskContract };
  assertTaskFields(generation, generationTask, '生成详情');
  const adPin = snapshot.pins.find(({ kind }) => kind === 'ad');
  assert.equal(adPin.version, upload.version);
  const lockedAD = await request('GET', inputsURL(request) + '/' + snapshot.seq + '/ad');
  assert.deepEqual(lockedAD, { ...adPin, text: ad });
  assert.ok(firstProjectRun, '需要先完成测试项目的执行');
  const devStart = {
    confirmationSeq, environment: 'test', excludedStoryIds: [], requestId: firstProjectRun.requestId,
  };
  const executionPlan = await request('POST', runsPath.replace(/\/runs$/, '/run-plan'), {
    environment: devStart.environment, excludedStoryIds: devStart.excludedStoryIds,
  });
  const plannedInputs = {
    generationId, confirmationSeq, environment: devStart.environment,
    snapshotSeq: snapshot.seq, snapshotHash: snapshot.hash, inputs: snapshot.pins,
  };
  assertTaskFields(executionPlan, plannedInputs, '发起前核对执行范围');
  const [initial, duplicate] = await Promise.all([
    request('POST', runsPath, devStart, 202),
    request('POST', runsPath, devStart, 202),
  ]);
  assert.ok(['queued', 'running'].includes(initial.status));
  assertTaskContract(initial.taskContract, 'code-execution', 'medium', 'isolated-nonproduction');
  assert.deepEqual(initial.taskContract.successCriteria, executionPlan.successCriteria);
  assert.equal(duplicate.id, initial.id);
  assert.notEqual(initial.id, firstProjectRun.ready.id);
  const competing = await request('POST', runsPath, { ...devStart, requestId: randomUUID() }, 409);
  assert.equal(competing.runId, initial.id);
  assert.equal(competing.generationId, initial.generationId);
  assert.equal(competing.confirmationSeq, confirmationSeq);
  pass('并发重放相同请求标识返回同一执行，不同请求标识被已存在的执行挡住');
  assert.deepEqual(initial.gaps ?? [], []);
  const runPath = runsPath + '/' + encodeURIComponent(initial.id);
  const deadline = Date.now() + readyTimeout;
  let active;
  do {
    active = await request('GET', runPath);
    if (active.status === 'running') break;
    assert.equal(active.status, 'queued', JSON.stringify(active));
    await delay(100);
  } while (Date.now() < deadline);
  assert.equal(active.status, 'running');
  const replay = await request('POST', runsPath, devStart, 202);
  assert.equal(replay.id, initial.id);
  assertPinnedRun(replay, confirmed, 'test');
  await fixture.panel.getByRole('button', { name: '刷新运行记录', exact: true }).click();
  const { ready, detail, link } = await verifyReady(fixture, confirmed, runPath, initial.id, 'test');
  const preview = await fixture.page.request.get(new URL(runPath + '/preview', fixture.page.url()).href);
  assert.equal(preview.status(), 200, await preview.text());
  assert.match(await preview.text(), /name="field_reference"/);
  await capture(fixture, detail.getByLabel('锁定输入', { exact: true }).getByText(ready.result.imageDigest, { exact: true }), '07-dev-ready.png');
  await checkPreviewRefresh(fixture, detail, runPath);
  const comparison = await checkComparison(fixture, detail, runPath, ready, false);
  pass('同名同类型控件一致时明确显示结构检查结果与像素覆盖范围');
  // 模拟同一已完成执行的容器在上次核对后不可用，验证显式刷新会重新请求质量摘要。
  const summaryURL = new URL(runPath + '/comparison?summary=1', fixture.page.url()).href;
  const unavailable = route => route.fulfill({ json: { status: 'unknown', reason: '锁定的执行容器未返回可核对的 HTML 页面。' } });
  await fixture.page.route(summaryURL, unavailable);
  try {
    await fixture.panel.getByRole('button', { name: '刷新运行记录', exact: true }).click();
    const quality = detail.getByRole('region', { name: '原型与运行态对比', exact: true });
    await quality.getByText(/判不了。锁定的执行容器未返回可核对的 HTML 页面/).waitFor();
    assert.equal(await quality.getByText('已检查的表单结构一致', { exact: true }).count(), 0);
  } finally {
    await fixture.page.unroute(summaryURL, unavailable);
  }
  pass('刷新同一运行时重新核对质量摘要，容器不可用时由一致变为判不了');

  assert.notEqual(ready.result.containerId, firstProjectRun.ready.result.containerId);
  const recovery = await request('POST', runsPath, devStart, 202);
  assert.deepEqual(recovery.result, ready.result);
  assert.equal(recovery.status, 'passed');
  assert.deepEqual((await request('GET', runPath)).buildEvidence, ready.buildEvidence);
  assert.equal(runFacts(await facts(), ready.id).filter(fact => fact.type === 'backlog.run.image.built').length, 1);
  const deliveryMetrics = await readDeliveryMetrics(request);
  assert.equal(deliveryMetrics.automatic.total, 1, '并发发起及完成后重放只计入一次自动执行');
  assertDeliveryRunSample(deliveryMetrics.automatic.samples, request, ready);
  const replayedGeneration = await generate(snapshot);
  assert.equal(replayedGeneration.id, generationId);
  const generationAfterReplay = await readGeneration(generationId);
  assert.equal(generationAfterReplay.status, 'generated');
  assertTaskFields(generationAfterReplay, generationTask, '重放的生成详情');
  assert.deepEqual(generationAfterReplay.draft.stories.map(({ id, title }) => [id, title]),
    generation.draft.stories.map(({ id, title }) => [id, title]), '重放后仍展示原输入生成的 Story');
  const foreign = runsPath + '/' + encodeURIComponent(firstProjectRun.ready.id);
  await request('GET', foreign + '/workspace', undefined, 404);
  await request('GET', foreign + '/preview', undefined, 404);
  const ownURL = new URL(firstProjectRun.runPath + '/preview', fixture.page.url()).href;
  const form = { action: 'lookup', recordId: firstProjectRun.record.id };
  // 首个项目在换版前已经查回记录。换版后只读取旧预览，不提交表单。
  const source = await fixture.page.request.get(ownURL);
  assert.equal(source.status(), 200);
  assert.match(await source.text(), /版本已过期/);
  const [otherPreview] = await Promise.all([fixture.page.waitForEvent('popup'), link.click()]);
  try {
    await otherPreview.waitForLoadState();
    assert.equal(new URL(otherPreview.url()).pathname, runPath + '/preview');
    await otherPreview.getByLabel('记录编号', { exact: true }).fill(form.recordId);
    assert.equal((await postFromUI(otherPreview, runPath + '/preview',
      otherPreview.getByRole('button', { name: '查询', exact: true }))).status(), 200);
    await otherPreview.getByRole('heading', { name: '服务返回 HTTP 404', exact: true }).waitFor();
    await fixture.screenshot(otherPreview, '11-project-isolation.png');
  } finally {
    await otherPreview.close();
  }
  const isolation = { sourceRun: firstProjectRun.ready.id, targetRun: ready.id, recordId: form.recordId,
    sourceLookup: firstProjectRun.sourceLookup, historicalPreview: source.status(), targetLookup: 404,
    crossWorkspace: 404, crossPreview: 404 };
  pass('两个项目复用请求标识仍获得独立执行及容器，账本、工作区入口和运行数据各自归属');

  const ledger = await facts();
  const events = runFacts(ledger, initial.id).filter(({ type }) => type !== 'backlog.run.stage.recorded');
  assert.deepEqual(events.map(({ type }) => type),
    ['backlog.run.requested', 'backlog.run.started', 'backlog.run.workspace.generated', 'backlog.run.source.checked',
      'backlog.run.tests.completed', 'backlog.run.committed', 'backlog.run.image.built', 'backlog.run.finished']);
  const [runReservation, runStart] = events;
  assertFinishedFact(ledger, ready);

  const generationReservations = ledger.filter(({ type, payload }) =>
    type === 'backlog.generation.requested' && payload.snapshotHash === snapshot.hash);
  assert.equal(generationReservations.length, 1, '同一输入快照的生成预约只落一次账');
  const [generationReservation] = generationReservations;
  // 列表只公开事实标量；Go 集成用例直接核对原事实正文，浏览器通过任务详情核对契约。
  assertTaskFields(generationReservation.payload, { ...scope, id: generationId }, '生成预约事实');
  const generationProgress = ledger.filter(({ type, payload }) =>
    type === 'backlog.generation.progressed' && payload.id === generationId);
  assert.ok(generationProgress.length && generationProgress.every(({ seq }) => generationReservation.seq < seq),
    '生成任务契约须先落账，再进入生成节点');

  const executionTask = {
    ...scope, id: initial.id, generationId, confirmationSeq, environment: devStart.environment,
    taskContract: initial.taskContract,
  };
  assertTaskFields(runReservation.payload, {
    ...scope, id: initial.id, generationId, confirmationSeq, environment: devStart.environment,
  }, '代码执行预约事实');
  assert.ok(runReservation.seq < runStart.seq, '代码执行任务契约须先落账，再启动执行');
  for (const [label, run] of [
    ['发起响应', initial], ['并发回执', duplicate], ['运行中详情', active], ['重复请求', replay],
    ['完成详情', ready], ['完成后重放', recovery],
  ]) {
    assertTaskFields(run, { ...executionTask, inputs: snapshot.pins }, label);
  }
  pass('AG-001 生成与代码执行契约先于节点落账，锁定项目、PBC 与输入，重放仍沿用原预约');

  const stoppedPreview = process.env.I3_PREVIEW_STOP_DIR ? await checkStoppedPreview(fixture, detail, runPath, ready) : null;
  saveFacts(request, 'dev', {
    stoppedPreview, upload, lockedAD, confirmed, initial, duplicate, competing, active, replay,
    ready, recovery, comparison, isolation, previewStatus: preview.status(), ledger, executionPlan,
    generationTask, generationAfterReplay, deliveryMetrics,
  });
  pass('第二个项目根据锁定 AD 与 AT 生成契约，当前快照实跑后开放预览');
}

async function checkPreviewRefresh(fixture, detail, runPath) {
  const { page, panel } = fixture;
  const statusURL = new URL(runPath + '/preview/status', page.url()).href;
  const refresh = panel.getByRole('button', { name: '刷新运行记录', exact: true });
  let firstSeen, releaseFirst;
  const reached = new Promise(resolve => { firstSeen = resolve; });
  const held = new Promise(resolve => { releaseFirst = resolve; });
  let checks = 0;
  const delayFirst = async route => {
    checks++;
    if (checks !== 1) return route.continue();
    firstSeen();
    await held;
    await route.abort().catch(() => {});
  };
  await page.route(statusURL, delayFirst);
  try {
    await refresh.click();
    await Promise.race([reached, delay(5000).then(() => assert.fail('首次健康核对未发出'))]);
    const [fresh] = await Promise.all([
      page.waitForResponse(response => response.url() === statusURL && response.status() === 200),
      page.waitForRequest(request => request.url() === statusURL, { timeout: 5000 }),
      refresh.click(),
    ]);
    assert.equal((await fresh.json()).status, 'ready');
    assert.ok(checks >= 2);
    await detail.getByText('预览健康', { exact: true }).waitFor();
  } finally {
    releaseFirst();
    await page.unroute(statusURL, delayFirst);
  }
  pass('手工刷新取消在途的旧健康核对，使用新响应恢复预览状态');
}

async function checkStoppedPreview(fixture, detail, runPath, ready) {
  await fixture.page.bringToFront();
  const exchange = process.env.I3_PREVIEW_STOP_DIR;
  const command = join(exchange, 'stop-preview.json');
  const temporary = command + '.tmp';
  const receipt = join(exchange, 'stop-preview-result.json');
  writeFileSync(temporary, JSON.stringify({ containerId: ready.result.containerId }));
  renameSync(temporary, command);
  const deadline = Date.now() + 20_000;
  while (!existsSync(receipt) && Date.now() < deadline) await delay(100);
  assert.ok(existsSync(receipt), '隔离验收控制端未返回停机结果');
  assert.deepEqual(JSON.parse(readFileSync(receipt, 'utf8')), { stopped: ready.result.containerId });

  const stopped = await fixture.request('GET', runPath + '/preview/status');
  assert.equal(stopped.status, 'unavailable');
  assert.match(stopped.reason, /容器|健康/);
  const before = await fixture.facts();
  await detail.getByText('预览不可用', { exact: true }).waitFor();

  assert.equal(await detail.getByRole('link', { name: /打开交互预览/ }).count(), 0);
  assert.equal(await detail.getByText('自动步骤通过', { exact: true }).count(), 0);
  await capture(fixture, detail.getByRole('region', { name: '预览状态' }), '14-stopped-preview.png');
  const url = new URL(runPath + '/preview', fixture.page.url()).href;
  const response = await fixture.page.request.get(url);
  assert.equal(response.status(), 503);
  assert.doesNotMatch(await response.text(), /<form/);
  const submit = await fixture.page.request.post(url, { form: { action: 'register', field_reference: 'LL-stopped-fixture' } });
  assert.equal(submit.status(), 503);
  assert.deepEqual(await fixture.facts(), before);
  pass('停止专用容器后，当前详情自动更新并隐藏自动通过和预览入口，直接访问与旧表单均返回 503');
  return { responseStatus: response.status(), submitStatus: submit.status(), state: stopped,
    containerId: ready.result.containerId };
}

async function failingRun(fixture) {
  const { page, panel, request, facts, screenshot } = fixture;
  const broken = structuredClone(contract);
  // 字段满足契约；Go 将这些字符编码为转义序列后，请求体超过服务的 1 MiB 上限。
  broken.spec.scenarios[0].input.reference = '<'.repeat(180_000);
  await uploadMarkdown(fixture, 'ad', 'expected-error.md', ['# 领料设计', '', '~~~backlog-run-contract',
    JSON.stringify(broken, null, 2), '~~~'].join('\n'));
  const { runsPath, confirmationSeq } = await confirmGeneration(fixture);
  const notifications = await openNotifications(page, fixture.base);
  const initial = await request('POST', runsPath, { confirmationSeq, environment: 'test', excludedStoryIds: [], requestId: randomUUID() }, 202);
  assert.equal(initial.status, 'queued', JSON.stringify(initial.gaps));
  const runPath = runsPath + '/' + encodeURIComponent(initial.id);
  const deadline = Date.now() + readyTimeout;
  let failed;
  do {
    failed = await request('GET', runPath);
    if (failed.status === 'failed') break;
    assert.ok(['queued', 'running'].includes(failed.status), JSON.stringify(failed));
    await delay(300);
  } while (Date.now() < deadline);
  assert.equal(failed.status, 'failed');
  assert.equal(failed.result.stage, 'tests');
  assert.equal(failed.result.commit, undefined);
  assert.equal(failed.commitEvidence, undefined);
  assert.equal(runFacts(await facts(), failed.id).filter(event =>
    ['backlog.run.committed', 'backlog.run.image.built'].includes(event.type)).length, 0);
  await request('GET', runPath + '/build-log', undefined, 404);
  assert.equal(failed.result.imageDigest, undefined);
  assert.equal(failed.result.previewReady, false);
  const row = failed.testReport.cases.find(item => item.testId === 'AC-001');
  assert.equal(row.status, 'failed');
  assert.equal(row.expectedHttp, 201);
  assert.match(row.actual, /返回 400，预期 201/);
  assert.equal(failed.testReport.failed, 1);
  const deliveryMetrics = await readDeliveryMetrics(request);
  assert.deepEqual([deliveryMetrics.automatic.passed, deliveryMetrics.automatic.total], [0, 1]);
  assert.deepEqual([deliveryMetrics.manual.completed, deliveryMetrics.manual.passed, deliveryMetrics.manual.total], [0, 0, 0]);
  assert.deepEqual(deliveryMetrics.manual.samples, []);
  assert.equal(deliveryMetrics.failures.length, 1);
  const [failure] = deliveryMetrics.failures;
  assert.deepEqual([failure.kind, failure.stage, failure.count], ['automatic', 'tests', 1]);
  assertDeliveryRunSample(deliveryMetrics.automatic.samples, request, failed);
  assertDeliveryRunSample(failure.samples, request, failed);
  pass('真实 HTTP 验收失败计入自动测试失败，失败样本定位原执行，人工验证分母为零');
  await request('GET', runPath + '/preview', undefined, 409);
  const gated = await request('GET', runPath + '/preview/status');
  assert.equal(gated.status, 'blocked');
  const log = await requestTestLog(page, runPath);
  const stage = failed.timeline.steps.find(({ id }) => id === 'tests');
  assert.equal(failed.timeline.currentStep, 'tests');
  assert.equal(stage.error.code, 'AUTOMATIC_TEST_FAILED');
  assert.ok(stage.error.summary);
  assert.deepEqual(stage.evidence.map(({ kind }) => kind), ['test-report', 'test-log']);
  await request('GET', runPath.replace('/projects/' + request.project + '/', '/projects/p1/') + '/test-log', undefined, 404);
  const unsigned = await page.context().browser().newContext();
  try {
    const unsignedLog = await unsigned.request.get(new URL(runPath + '/test-log', page.url()).href);
    assert.equal(unsignedLog.status(), 403);
  } finally {
    await unsigned.close();
  }

  assert.match(JSON.parse(log.split('\n')[row.logLine - 1]).Output, /返回 400，预期 201/);
  // 从已打开的运行面板观察终态，验证 SSE 或运行轮询能自动更新。
  const detail = runDetail(panel, initial.id);
  const progress = detail.getByTestId('backlog-run-timeline');
  const failedStage = progress.locator('[data-step="tests"][aria-current="step"]');
  await failedStage.getByText('AUTOMATIC_TEST_FAILED', { exact: true }).waitFor();
  const links = await failedStage.getByRole('link').evaluateAll(anchors => anchors.map(anchor => new URL(anchor.href).pathname));
  assert.ok(links.includes(runPath + '/test-log'));
  await capture(fixture, progress, '19-run-timeline-failed.png');
  pass('失败节点自动刷新并提供结构化错误、同轮诊断及受会话和项目路径保护的日志');
  const report = detail.getByRole('region', { name: '自动测试报告' });
  await report.getByText('AC-001', { exact: true }).click();
  await report.getByText(/返回 400，预期 201/).waitFor();
  await report.getByText('US-001', { exact: true }).waitFor();
  await report.getByText('第 ' + row.logLine + ' 行', { exact: true }).waitFor();
  await capture(fixture, report, '08-test-failed.png');
  const card = receiptCard(notifications, failed.id);
  await card.getByText('执行失败', { exact: true }).waitFor();
  await card.locator('dd').getByText('自动测试', { exact: true }).waitFor();
  assert.equal(await card.getByRole('link', { name: /打开交互预览/ }).count(), 0);
  const receipt = await readRunReceipt(notifications, failed.id);
  assert.equal(receipt.receipt.failureStage, '自动测试');
  assert.equal(receipt.receipt.tests.failed, 1);
  assert.equal(receipt.receipt.previewURL, undefined);
  assert.deepEqual(await readRunReceipt(notifications, failed.id), receipt);
  await screenshot(notifications, '16-receipt-failed.png');
  await card.getByRole('link', { name: '查看并处理本轮失败', exact: true }).click();
  await runDetail(notifications, failed.id).getByRole('region', { name: '自动测试报告' })
    .getByText('AC-001', { exact: true }).waitFor();
  await notifications.context().close();
  saveFacts(request, 'failed', { ready: failed, receipt, ledger: await facts(), deliveryMetrics });
  pass('失败回执指出自动测试节点，重复读取只返回一条，处理入口定位失败执行');
  pass('真实接口测试失败时显示预期、实际诊断和日志行，并阻断提交与预览');
  await verifyManualTestRecovery(fixture, runPath, failed, detail);
}

async function verifyManualTestRecovery(fixture, runPath, failed, detail) {
  const { page, request, facts } = fixture;
  const handoff = detail.getByTestId('backlog-test-handoff');
  await handoff.getByText('需要人工处理', { exact: true }).waitFor();
  const report = handoff.getByRole('link', { name: '核对失败的测试报告', exact: true });
  await report.click();
  assert.equal(await report.getAttribute('href'), '#' + await detail.getByRole('region', { name: '自动测试报告' }).getAttribute('id'));
  await capture(fixture, handoff, '29-manual-test-recovery.png');

  const before = await facts();
  assert.deepEqual(runFacts(before, failed.id).filter(({ type }) => type === 'backlog.run.retry.requested'), []);
  assert.equal((await request('GET', runPath.slice(0, runPath.lastIndexOf('/')))).runs.length, 1);
  const retry = detail.getByRole('button', { name: '从失败节点重试', exact: true });
  const opinion = '核对失败报告后显式重试测试';
  await fillOpinion(detail.getByTestId('backlog-stage-retry'), opinion);
  const response = await postFromUI(page, runPath + '/retry', retry);
  const child = await readJSON(response, 202);
  assert.notEqual(child.id, failed.id);
  const childPath = runPath.slice(0, runPath.lastIndexOf('/') + 1) + encodeURIComponent(child.id);
  let result;
  const deadline = Date.now() + readyTimeout;
  do {
    result = await request('GET', childPath);
    if (result.status === 'failed') break;
    assert.ok(['queued', 'running'].includes(result.status), JSON.stringify(result));
    await delay(300);
  } while (Date.now() < deadline);
  assert.equal(result.status, 'failed');
  const audit = await request('GET', childPath + '/audit');
  assert.equal(audit.actions.find(action => action.kind === 'run.retried').opinion, opinion);
  assert.equal(result.retryParentId, failed.id);
  assert.equal(result.retryStage, 'tests');
  assert.equal(result.result.stage, 'tests');
  assert.equal(result.workspace.digest, failed.workspace.digest);
  assert.equal(result.testReport.testCodeDigest, failed.testReport.testCodeDigest);
  const runCase = result.testReport.cases.find(row => row.testId === 'AC-001');
  assert.equal(runCase.status, 'failed');
  assert.equal(runCase.expectedHttp, 201);
  const retryOutput = await requestTestLog(page, childPath);
  assert.match(JSON.parse(retryOutput.split('\n')[runCase.logLine - 1]).Output, /返回 400，预期 201/);
  assert.equal((await request('GET', childPath + '/preview/status')).status, 'blocked');
  const ledger = await facts();
  assert.deepEqual(runFacts(ledger, failed.id), runFacts(before, failed.id));
  const childFacts = runFacts(ledger, child.id);
  assert.equal(childFacts.filter(({ type }) => type === 'backlog.run.retry.requested').length, 1);
  assert.ok(!childFacts.some(({ type }) => ['backlog.run.committed', 'backlog.run.image.built'].includes(type)));
  saveFacts(request, 'manual-test-recovery', {
    parent: failed.id, child: child.id, retryStage: result.retryStage, workspaceDigest: result.workspace.digest,
    sourceReport: failed.testReport.logDigest, retryReport: result.testReport.logDigest,
    expectedHTTP: 201, observedHTTP: 400, childFacts: childFacts.map(({ seq, type, actor }) => ({ seq, type, actor })),
  });
  pass('真实测试失败转人工，手动重试复用锁定代码和原用例，仍失败时继续阻断提交、构建和预览');
}

async function requestTestLog(page, runPath) {
  const response = await page.request.get(new URL(runPath + '/test-log', page.url()).href);
  assert.equal(response.status(), 200);
  return response.text();
}

async function overlappingProjects() {
  const ad = ['# 并发执行验收', '', '~~~backlog-run-contract',
    JSON.stringify({ ...contract, spec: { ...contract.spec, scenarios: [] } }), '~~~'].join('\n');
  await withBacklog({ name: 'concurrent-first', prd, at: devAT }, async first => {
    await uploadMarkdown(first, 'ad', 'concurrent-first.md', ad);
    const firstConfirmed = await confirmGeneration(first);
    await withBacklog({ name: 'concurrent-second', prd, at: devAT }, async second => {
      await uploadMarkdown(second, 'ad', 'concurrent-second.md', ad);
      const secondConfirmed = await confirmGeneration(second);
      const requestId = randomUUID();
      const start = async (fixture, plan, environment) => {
        const payload = { confirmationSeq: plan.confirmationSeq, environment, excludedStoryIds: [], requestId };
        // 两次预约可能同时写登记凭据。使用原请求标识重放，保留同一个确认版本和范围。
        for (let attempt = 1; attempt <= 5; attempt++) {
          const response = await fixture.page.request.post(new URL(plan.runsPath, fixture.page.url()).href, { data: payload });
          if (response.status() === 202) return { run: await response.json(), attempt };
          const problem = await readJSON(response, 409);
          assert.equal(problem.runId, undefined);
          assert.match(problem.error, /输入或执行状态已变化|写入没有成功|并发/);
          await delay(100);
        }
        assert.fail('独立项目的预约仍未获得写入凭据');
      };
      const admitted = await Promise.all([start(first, firstConfirmed, 'test'), start(second, secondConfirmed, 'test')]);
      assert.notEqual(admitted[0].run.id, admitted[1].run.id);
      const paths = [firstConfirmed, secondConfirmed].map((plan, i) => plan.runsPath + '/' + admitted[i].run.id);
      const limit = Date.now() + readyTimeout;
      let runningWitness;
      do {
        const a = await first.request('GET', paths[0]);
        const b = await second.request('GET', paths[1]);
        if (a.status === 'running' && b.status === 'running') {
          const stillRunning = await first.request('GET', paths[0]);
          if (stillRunning.status === 'running') {
            // B 的查询响应夹在 A 两次运行态响应之间，即使账本时间戳同秒也能证明重叠。
            runningWitness = [a, b, stillRunning].map(({ id, status }) => ({ id, status }));
          }
          break;
        }
        if (a.result || b.result) break;
        await delay(150);
      } while (Date.now() < limit);
      const ready = await Promise.all([waitReady(first.request, paths[0]), waitReady(second.request, paths[1])]);
      const allFacts = await Promise.all([first.facts(), second.facts()]);
      const evidence = ready.map((run, i) => {
        const events = runFacts(allFacts[i], run.id);
        const start = events.find(({ type }) => type === 'backlog.run.started');
        const finish = events.find(({ type }) => type === 'backlog.run.finished');
        assert.ok(start && finish && start.seq < finish.seq);
        return { requested: admitted[i], projectId: run.projectId, unitId: run.unitId, start, finish };
      });
      const latestStart = Math.max(...evidence.map(run => Date.parse(run.start.at)));
      const earliestFinish = Math.min(...evidence.map(run => Date.parse(run.finish.at)));
      assert.ok(runningWitness || latestStart < earliestFinish, '执行状态查询或账本区间必须证明两条工作流重叠');
      assert.notEqual(ready[0].result.containerId, ready[1].result.containerId);
      assert.notEqual(evidence[0].finish.payload.previewTarget, evidence[1].finish.payload.previewTarget);
      for (const [i, fixture] of [first, second].entries()) {
        const previewStatus = await fixture.request('GET', paths[i] + '/preview/status');
        assert.deepEqual(previewStatus, { status: 'ready', freshness: 'current' });
      }
      assert.equal((await first.request('GET', paths[0])).result.imageDigest, ready[0].result.imageDigest);
      assert.equal((await second.request('GET', paths[1])).result.imageDigest, ready[1].result.imageDigest);
      if (process.env.SHOTS) {
        writeFileSync(join(process.env.SHOTS, 'facts-overlap.json'), JSON.stringify({ requestId, runningWitness, runs: evidence }, null, 2) + '\n');
      }
      pass('两个项目实际同时处于工作流执行态，分别产生专用账本事实、运行容器和预览地址');
    });
  });
}

async function isolatedEnvironments(fixture) {
  const { page, request, facts } = fixture;
  const ad = ['# 领料设计', '', '~~~backlog-run-contract', contractJSON, '~~~'].join('\n');
  await uploadMarkdown(fixture, 'ad', 'isolated-environments-ad.md', ad);
  const confirmed = await confirmGeneration(fixture);
  const { runsPath, confirmationSeq } = confirmed;
  const before = await Promise.all([facts(), facts('units')]);
  const production = await request('POST', runsPath, {
    confirmationSeq, environment: 'production', excludedStoryIds: [], requestId: randomUUID(),
  }, 400);
  assert.match(production.error, /不支持部署到生产环境/);
  assert.deepEqual(await Promise.all([facts(), facts('units')]), before, '生产环境请求不得留下预约或登记凭据');
  pass('直接发起生产环境执行被拒绝，单元与登记账本均无新增事实');

  const runs = [];
  for (const environment of ['dev', 'test']) {
    const initial = await request('POST', runsPath, {
      confirmationSeq, environment, excludedStoryIds: [], requestId: randomUUID(),
    }, 202);
    const path = runsPath + '/' + encodeURIComponent(initial.id);
    const ready = await waitReady(request, path);
    assertPinnedRun(ready, confirmed, environment);
    assert.equal(ready.result.runtimeHealthStatus, 200);
    assert.equal(ready.result.previewReady, true);
    assert.match(ready.result.containerId, /^[0-9a-f]{64}$/);
    assert.match(ready.result.imageDigest, /^sha256:[0-9a-f]{64}$/);
    assert.equal(ready.result.imageDigest, ready.buildEvidence.artifact.imageDigest);
    runs.push({ path, ready });
  }

  const ledger = await facts();
  const verified = await Promise.all(runs.map(async ({ path, ready }) => {
    const detail = await request('GET', path);
    assert.equal(detail.status, 'passed');
    assert.equal(detail.result.containerId, ready.result.containerId);
    const health = await request('GET', path + '/preview/status');
    assert.equal(health.status, 'ready');
    assert.equal(health.freshness, 'current');
    const preview = await page.request.get(new URL(path + '/preview', page.url()).href);
    assert.equal(preview.status(), 200, await preview.text());
    const terminal = runFacts(ledger, ready.id).filter(({ type }) => type === 'backlog.run.finished');
    assert.equal(terminal.length, 1);
    assert.equal(terminal[0].payload.runtimeHealthStatus, 200);
    assert.equal(terminal[0].payload.containerId, ready.result.containerId);
    assert.equal(terminal[0].payload.imageDigest, ready.buildEvidence.artifact.imageDigest);
    return { ready, health, terminal: terminal[0] };
  }));
  const [dev, test] = verified;
  assert.equal(dev.ready.commitEvidence.number, test.ready.commitEvidence.number);
  assert.equal(dev.ready.commitEvidence.treeSha, test.ready.commitEvidence.treeSha);
  assert.deepEqual(dev.ready.buildEvidence.artifact, test.ready.buildEvidence.artifact);
  assert.equal(dev.terminal.payload.imageDigest, test.terminal.payload.imageDigest);
  assert.notEqual(dev.ready.id, test.ready.id);
  assert.notEqual(dev.ready.result.containerId, test.ready.result.containerId);
  assert.notEqual(dev.terminal.payload.previewTarget, test.terminal.payload.previewTarget);
  saveFacts(request, 'isolated-environments', { production, verified, ledger });
  pass('同一 PBC 的开发和测试环境复用同一提交的镜像，独立容器的真实预览同时健康');
}

async function faultControl(exchange, action) {
  const command = join(exchange, 'command.json');
  const response = join(exchange, 'response.json');
  const temporary = command + '.tmp';
  writeFileSync(temporary, JSON.stringify({ action }));
  renameSync(temporary, command);
  const deadline = Date.now() + 60_000;
  do {
    if (existsSync(response)) {
      const receipt = JSON.parse(readFileSync(response, 'utf8'));
      if (receipt.action === action) {
        assert.equal(receipt.ok, true, JSON.stringify(receipt));
        return receipt;
      }
    }
    await delay(100);
  } while (Date.now() < deadline);
  assert.fail('隔离验收控制端未确认操作 ' + action);
}

async function runtimeRetryRun(fixture) {
  const { page, panel, request, role, open, openGeneration, facts } = fixture;
  const confirmed = await confirmGeneration(fixture);
  const { runsPath, confirmationSeq, generationId } = confirmed;
  const initial = await request('POST', runsPath, {
    confirmationSeq, environment: 'test', excludedStoryIds: [], requestId: randomUUID(),
  }, 202);
  assert.equal(initial.status, 'clarification');
  const runPath = runsPath + '/' + encodeURIComponent(initial.id);
  await role('DA');
  await open();
  await openGeneration(generationId);
  await panel.getByRole('button', { name: '刷新运行记录', exact: true }).click();
  const detail = runDetail(panel, initial.id);

  let failed, exhausted, released;
  try {
    exhausted = await faultControl(process.env.I3_RUNTIME_FAIL_DIR, 'exhaust');
    await request('POST', runPath + '/contract', contract, 202);
    const deadline = Date.now() + readyTimeout;
    do {
      failed = await request('GET', runPath);
      if (failed.status === 'failed') break;
      assert.ok(['queued', 'running'].includes(failed.status), JSON.stringify(failed));
      await delay(300);
    } while (Date.now() < deadline);
    assert.equal(failed.status, 'failed', JSON.stringify(failed));
  } finally {
    released = await faultControl(process.env.I3_RUNTIME_FAIL_DIR, 'release');
  }

  assert.equal(failed.id, initial.id);
  assertPinnedRun(failed, confirmed, 'test');
  assert.equal(failed.result.stage, 'runtime');
  assert.match(failed.result.error, /启动|创建|地址|资源|network|available|IP/i);
  assert.equal(failed.result.previewReady, false);
  assert.match(failed.buildEvidence.artifact.imageDigest, /^sha256:[0-9a-f]{64}$/);
  assert.equal(failed.result.builtImage, failed.buildEvidence.artifact.imageDigest);
  assert.equal(failed.buildEvidence.commitNumber, failed.commitEvidence.number);
  assert.equal(failed.buildEvidence.testLogDigest, failed.testReport.logDigest);
  const blockedPreview = await request('GET', runPath + '/preview/status');
  assert.equal(blockedPreview.status, 'blocked');
  await request('GET', runPath + '/preview', undefined, 409);
  const before = runFacts(await facts(), initial.id);
  const terminals = before.filter(({ type }) => type === 'backlog.run.finished');
  assert.equal(terminals.length, 1);
  const [failure] = terminals;
  assert.equal(failure.payload.stage, 'runtime');
  assert.equal(failure.payload.previewReady, false);
  const retryType = 'backlog.run.runtime.retry.requested';
  assert.equal(before.filter(({ type }) => type === retryType).length, 0);

  const retryPath = runPath + '/runtime-retry';
  const payload = { previousFinishedSeq: failure.seq };
  const ledgerBeforeDeniedRetry = await Promise.all([facts(), facts('units')]);
  const anonymous = await fetch(new URL(retryPath, page.url()), {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload),
  });
  assert.equal(anonymous.status, 403);
  assert.deepEqual(await Promise.all([facts(), facts('units')]), ledgerBeforeDeniedRetry);
  await role('DA');
  await open();
  await openGeneration(generationId);
  await panel.getByRole('button', { name: '刷新运行记录', exact: true }).click();
  const retryButton = detail.getByRole('button', { name: '重试启动实例', exact: true });
  await retryButton.waitFor();
  assert.equal(await detail.getByRole('link', { name: /打开交互预览/ }).count(), 0);
  await capture(fixture, retryButton, '23-runtime-launch-failed.png');
  pass('专用网络地址耗尽让真实容器启动失败，保留本轮构建证据且不开放预览');

  const opinion = '释放测试网络地址后重新启动实例';
  await fillOpinion(detail.getByTestId('backlog-run-runtime-retry'), opinion);
  const retry = await postFromUI(page, retryPath, retryButton);
  assert.deepEqual(retry.request().postDataJSON(), { ...payload, opinion });
  assert.equal((await readJSON(retry, 202)).id, initial.id);

  let recovered;
  const deadline = Date.now() + readyTimeout;
  do {
    recovered = await request('GET', runPath);
    if (recovered.status === 'passed') break;
    assert.ok(['queued', 'running', 'failed'].includes(recovered.status), JSON.stringify(recovered));
    if (recovered.status === 'failed') assert.deepEqual(recovered.result, failed.result);
    await delay(300);
  } while (Date.now() < deadline);
  assert.equal(recovered.status, 'passed', JSON.stringify(recovered));
  assert.equal(recovered.id, initial.id);
  assertPinnedRun(recovered, confirmed, 'test');
  assert.equal(recovered.result.stage, 'ready');
  assert.equal(recovered.result.runtimeHealthStatus, 200);
  assert.equal(recovered.result.previewReady, true);
  assert.equal(recovered.result.imageDigest, failed.buildEvidence.artifact.imageDigest);
  assert.match(recovered.result.containerId, /^[0-9a-f]{64}$/);
  assert.deepEqual(recovered.buildEvidence, failed.buildEvidence);
  assert.deepEqual(recovered.commitEvidence, failed.commitEvidence);
  assert.deepEqual(recovered.testReport, failed.testReport);
  assert.deepEqual(recovered.runtimeFailures, [{ seq: failure.seq, at: failure.at, reason: failed.result.error }]);
  assert.equal((await request('GET', runPath + '/preview/status')).status, 'ready');
  await detail.getByTestId('backlog-runtime-health').filter({ hasText: /^HTTP 200$/ }).waitFor();
  await detail.getByRole('link', { name: /打开交互预览/ }).waitFor();
  const failures = detail.getByTestId('backlog-runtime-failures');
  await failures.getByText('历史启动失败（1 次）', { exact: true }).click();
  await failures.getByText(failed.result.error, { exact: true }).waitFor();

  const duplicate = await request('POST', retryPath, payload, 202);
  assert.equal(duplicate.id, initial.id);
  assert.deepEqual(duplicate.result, recovered.result);
  const after = runFacts(await facts(), initial.id);
  const requests = after.filter(({ type }) => type === retryType);
  assert.equal(requests.length, 1, '重复请求不得新增启动尝试');
  const [requested] = requests;
  assert.equal(requested.payload.previousFinishedSeq, failure.seq);
  assert.ok(requested.payload.attemptId, '重试事实须标识本次启动尝试');
  const outcomes = after.filter(({ type }) => type === 'backlog.run.finished');
  assert.equal(outcomes.length, 2);
  assert.deepEqual(outcomes[0], failure, '原启动失败须保留在账本');
  assert.ok(failure.seq < requested.seq && requested.seq < outcomes[1].seq);
  assert.equal(outcomes[1].payload.runtimeAttemptId, requested.payload.attemptId);
  assert.equal(outcomes[1].payload.runtimeHealthStatus, 200);
  assert.equal(outcomes[1].payload.imageDigest, recovered.result.imageDigest);
  assert.equal(outcomes[1].payload.containerId, recovered.result.containerId);
  for (const type of [
    'backlog.run.requested', 'backlog.run.workspace.generated', 'backlog.run.source.checked',
    'backlog.run.tests.completed', 'backlog.run.committed', 'backlog.run.image.built',
  ]) {
    const original = before.filter(fact => fact.type === type);
    assert.equal(original.length, 1, type);
    assert.deepEqual(after.filter(fact => fact.type === type), original, '启动重试不得重做 ' + type);
  }
  assert.equal((await request('GET', runsPath)).runs.length, 1);
  await capture(fixture, detail.getByTestId('backlog-runtime-health'), '24-runtime-launch-retried.png');
  saveFacts(request, 'runtime-retry', { exhausted, released, failed, recovered, blockedPreview, before, after });
  pass('释放地址后从界面重试原运行，复用镜像并取得 HTTP 200，重复请求不新增尝试');
}

async function waitCheckFailure(request, path) {
  const deadline = Date.now() + readyTimeout;
  let failed;
  do {
    failed = await request('GET', path);
    if (failed.status === 'failed') break;
    assert.ok(['queued', 'running'].includes(failed.status), JSON.stringify(failed));
    await delay(300);
  } while (Date.now() < deadline);
  assert.equal(failed.status, 'failed', JSON.stringify(failed));
  assert.equal(failed.result.stage, 'check');
  assert.equal(failed.result.previewReady, false);
  assert.equal(failed.testReport, undefined);
  assert.equal(failed.commitEvidence, undefined);
  assert.equal(failed.buildEvidence, undefined);
  assert.match(failed.workspace.digest, /^sha256:[0-9a-f]{64}$/);
  assert.equal(failed.sourceCheck.workspaceDigest, failed.workspace.digest);
  assert.equal(failed.sourceCheck.steps.length, 1);
  assert.equal(failed.sourceCheck.steps[0].command, 'list');
  assert.match(failed.sourceCheck.steps[0].error, /go list.*失败/i);
  assert.equal(failed.timeline.currentStep, 'check');
  assert.equal(failed.timeline.steps.find(step => step.id === 'check').error.code, 'SOURCE_CHECK_FAILED');
  assert.equal((await request('GET', path + '/preview/status')).status, 'blocked');
  await request('GET', path + '/preview', undefined, 409);
  await request('GET', path + '/test-log', undefined, 404);
  return failed;
}

function oneRunFact(ledger, id, type) {
  const matches = runFacts(ledger, id).filter(fact => fact.type === type);
  assert.equal(matches.length, 1, id + '：' + type);
  return matches[0];
}

function checkRetryPlan(run, ledger) {
  const finished = oneRunFact(ledger, run.id, 'backlog.run.finished');
  const laterTypes = ['backlog.run.tests.completed', 'backlog.run.committed', 'backlog.run.image.built'];
  assert.deepEqual(runFacts(ledger, run.id).filter(fact => laterTypes.includes(fact.type)), [],
    '源码检查失败不得留下测试、提交或构建事实');
  assert.equal(run.retryAfterSeq, finished.seq);
  assert.equal(run.retryPlan?.stage, 'check');
  assert.deepEqual(run.retryPlan.retained, ['generate']);
  return { previousFinishedSeq: finished.seq };
}

function assertCheckRetryChild(child, parent, payload, ledger) {
  assert.notEqual(child.id, parent.id);
  assert.equal(child.retryParentId, parent.id);
  assert.equal(child.retryStage, 'check');
  assert.deepEqual(child.workspace, parent.workspace);
  const requested = oneRunFact(ledger, child.id, 'backlog.run.retry.requested');
  assertTaskFields(requested.payload, {
    id: child.id, parentRunId: parent.id, previousFinishedSeq: payload.previousFinishedSeq, stage: 'check',
  }, '子执行重试证据');
  const started = oneRunFact(ledger, child.id, 'backlog.run.started');
  const check = oneRunFact(ledger, child.id, 'backlog.run.source.checked');
  const finished = oneRunFact(ledger, child.id, 'backlog.run.finished');
  assert.ok(payload.previousFinishedSeq < requested.seq && requested.seq < started.seq &&
    started.seq < check.seq && check.seq < finished.seq, '子执行须独立启动、检查并终结');
  assert.equal(check.payload.workspaceDigest, parent.workspace.digest);
  assert.equal(runFacts(ledger, child.id).filter(fact => fact.type === 'backlog.run.workspace.generated').length, 0,
    '重用工作区不新增生成事实');
  return check;
}

async function checkRetryRun(fixture) {
  const { page, panel, request, role, open, openGeneration, facts } = fixture;
  await uploadMarkdown(fixture, 'ad', 'check-retry.md', ['# 领料设计', '', '~~~backlog-run-contract',
    contractJSON, '~~~'].join('\n'));
  const confirmed = await confirmGeneration(fixture);
  const { runsPath, confirmationSeq, generationId } = confirmed;
  const pathFor = id => runsPath + '/' + encodeURIComponent(id);
  const start = async environment => {
    const run = await request('POST', runsPath, {
      confirmationSeq, environment, excludedStoryIds: [], requestId: randomUUID(),
    }, 202);
    assert.ok(['queued', 'running'].includes(run.status), JSON.stringify(run));
    return pathFor(run.id);
  };
  const ledgers = () => Promise.all([facts(), facts('units')]);
  const refresh = () => panel.getByRole('button', { name: '刷新运行记录', exact: true }).click();
  const history = panel.getByRole('region', { name: '自动跑通记录', exact: true });
  const selectRun = id => history.getByRole('button').filter({ has: page.getByText(id, { exact: true }) }).click();
  const exchange = process.env.I3_RETRY_FAULT_DIR;
  let disabled, restored, original, originalPayload, originalFacts, denied, failedAgain, unchanged, staleCandidate, stalePayload;
  try {
    disabled = await faultControl(exchange, 'disable-go');
    original = await waitCheckFailure(request, await start('test'));
    assertPinnedRun(original, confirmed, 'test');
    const originalLedger = await facts();
    originalPayload = checkRetryPlan(original, originalLedger);
    oneRunFact(originalLedger, original.id, 'backlog.run.workspace.generated');
    originalFacts = runFacts(originalLedger, original.id);
    const retryPath = pathFor(original.id) + '/retry';
    const beforeDenied = await ledgers();
    const anonymous = await fetch(new URL(retryPath, page.url()), {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(originalPayload),
    });
    assert.equal(anonymous.status, 403);
    denied = await anonymous.json();
    assert.deepEqual(await ledgers(), beforeDenied, '无权重试不得改动单元或登记账本');
    await role('DA');
    const retryResponse = await page.request.post(new URL(retryPath, page.url()).href, { data: originalPayload });
    const retried = await readJSON(retryResponse, [202, 409]);
    if (retryResponse.status() === 202) {
      assert.ok(retried.id, JSON.stringify(retried));
      failedAgain = await waitCheckFailure(request, pathFor(retried.id));
      assertPinnedRun(failedAgain, confirmed, 'test');
      assertCheckRetryChild(failedAgain, original, originalPayload, await facts());
      assert.equal((await request('GET', pathFor(original.id))).retryRunId, failedAgain.id);
    } else {
      // 若写入口判定依赖仍不可用，原执行须保持失败且没有子执行预约。
      assert.ok(retried.error, JSON.stringify(retried));
      unchanged = retried;
      assert.equal((await request('GET', runsPath)).runs.length, 1);
      assert.deepEqual(await ledgers(), beforeDenied, '拒绝继续时不得写入子执行或登记凭据');
    }
    await role('PA');
    staleCandidate = await waitCheckFailure(request, await start('dev'));
    stalePayload = checkRetryPlan(staleCandidate, await facts());
  } finally {
    restored = await faultControl(exchange, 'restore-go');
  }
  pass('Go 不可用时源码检查真实失败，测试和预览保持关闭，无权重试不落事实');

  const parent = failedAgain ?? original;
  const payload = checkRetryPlan(parent, await facts());
  const parentFacts = runFacts(await facts(), parent.id);
  await role('DA');
  await open();
  await openGeneration(generationId);
  await refresh();
  await selectRun(parent.id);
  const parentDetail = runDetail(panel, parent.id);
  const retryPlan = parentDetail.getByTestId('backlog-stage-retry');
  const retryButton = retryPlan.getByRole('button', { name: '从失败节点重试', exact: true });
  await parentDetail.getByTestId('backlog-run-timeline').locator('[data-step="check"][data-state="failed"]').waitFor();
  await retryPlan.getByText('生成工作区', { exact: true }).waitFor();
  await capture(fixture, retryButton, '25-source-check-retry.png');
  const opinion = '恢复源文件检查环境后重试';
  await fillOpinion(retryPlan, opinion);
  const response = await postFromUI(page, pathFor(parent.id) + '/retry', retryButton);
  assert.deepEqual(response.request().postDataJSON(), { ...payload, opinion });
  const accepted = await readJSON(response, 202);
  assert.ok(accepted.id);
  const recoveredPath = pathFor(accepted.id);
  const recovered = await waitReady(request, recoveredPath);
  assertPinnedRun(recovered, confirmed, 'test');
  assert.deepEqual(recovered.sourceCheck, {
    workspaceDigest: original.workspace.digest,
    steps: ['list', 'vet', 'build'].map(command => ({ command })),
    // 同一份工作区重跑同一组检查，命令清单的阶段顺序要与原执行一致。
    commands: recovered.sourceCheck.commands,
  });
  assert.deepEqual(recovered.sourceCheck.commands.map(row => row.stage), original.sourceCheck.commands.map(row => row.stage));
  assert.equal(recovered.testReport.workspaceDigest, original.workspace.digest);
  assert.deepEqual(recovered.testReport.cases.filter(row => row.testId).map(row => [row.testId, row.status]),
    [['AC-001', 'passed']]);
  assert.equal(recovered.result.runtimeHealthStatus, 200);
  assert.equal(recovered.result.previewReady, true);
  assert.match(recovered.result.containerId, /^[0-9a-f]{64}$/);
  assert.equal(recovered.buildEvidence.commitNumber, recovered.commitEvidence.number);
  assert.equal(recovered.buildEvidence.testLogDigest, recovered.testReport.logDigest);
  assert.match(recovered.result.imageDigest, /^sha256:[0-9a-f]{64}$/);
  assert.equal(recovered.result.imageDigest, recovered.buildEvidence.artifact.imageDigest);
  assert.equal((await request('GET', recoveredPath + '/preview/status')).status, 'ready');
  const preview = await page.request.get(new URL(recoveredPath + '/preview', page.url()).href);
  assert.equal(preview.status(), 200);
  const archive = await page.request.get(new URL(recoveredPath + '/workspace', page.url()).href);
  assert.equal(archive.status(), 200);
  assert.equal('sha256:' + createHash('sha256').update(await archive.body()).digest('hex'), original.workspace.digest);

  const beforeDuplicate = await ledgers();
  const check = assertCheckRetryChild(recovered, parent, payload, beforeDuplicate[0]);
  const tests = oneRunFact(beforeDuplicate[0], recovered.id, 'backlog.run.tests.completed');
  const commit = oneRunFact(beforeDuplicate[0], recovered.id, 'backlog.run.committed');
  const build = oneRunFact(beforeDuplicate[0], recovered.id, 'backlog.run.image.built');
  const terminal = oneRunFact(beforeDuplicate[0], recovered.id, 'backlog.run.finished');
  assert.ok(check.seq < tests.seq && tests.seq < commit.seq && commit.seq < build.seq && build.seq < terminal.seq);
  assert.equal(tests.payload.logDigest, recovered.testReport.logDigest);
  assert.equal(terminal.payload.imageDigest, recovered.result.imageDigest);
  const duplicate = await request('POST', pathFor(parent.id) + '/retry', payload, 202);
  assert.equal(duplicate.id, recovered.id);
  assert.deepEqual(await ledgers(), beforeDuplicate, '重复重试不得写入第二次子执行或登记凭据');
  const historyRuns = (await request('GET', runsPath)).runs;
  assert.deepEqual(historyRuns.map(run => run.id).sort(),
    [original.id, staleCandidate.id, recovered.id, ...(failedAgain ? [failedAgain.id] : [])].sort());
  const historyDetails = await Promise.all([...new Map([original, parent].map(run => [run.id, run])).values()]
    .map(async old => {
      const detail = await request('GET', pathFor(old.id));
      assert.equal(detail.status, 'failed');
      assert.deepEqual(detail.result, old.result);
      assert.deepEqual(detail.sourceCheck, old.sourceCheck);
      assert.deepEqual(detail.workspace, old.workspace);
      assert.deepEqual(detail.timeline, old.timeline);
      assert.equal(detail.retryRunId, old.id === parent.id ? recovered.id : failedAgain.id);
      return detail;
    }));
  assert.deepEqual(runFacts(beforeDuplicate[0], original.id), originalFacts);
  assert.deepEqual(runFacts(beforeDuplicate[0], parent.id), parentFacts);
  const recoveredDetail = runDetail(panel, recovered.id);
  const timeline = recoveredDetail.getByTestId('backlog-run-timeline');
  const runtime = timeline.locator('[data-step="runtime"][data-state="passed"]');
  await runtime.getByRole('link', { name: /查看预览证据/ }).waitFor();
  for (const stage of ['check', 'tests', 'commit', 'build']) {
    await timeline.locator('[data-step="' + stage + '"][data-state="passed"]').waitFor();
  }
  await fixture.screenshot(timeline, '26-source-check-recovered.png');
  await recoveredDetail.getByRole('link', { name: '查看原执行', exact: true }).click();
  await parentDetail.getByTestId('backlog-run-timeline').locator('[data-step="check"][data-state="failed"]').waitFor();
  if (parent.id !== original.id) await selectRun(original.id);
  await runDetail(panel, original.id).getByTestId('backlog-run-timeline')
    .locator('[data-step="check"][data-state="failed"]').waitFor();
  pass('恢复 Go 后从界面重试最新失败，子执行复用工作区并重新检查、测试和构建，原失败仍可读');

  // 另一个失败尚未重试，确保 409 来自输入已变化，而非请求已被消费。
  await role('PA');
  const replacement = await uploadMarkdown(fixture, 'prd', 'stale-check-retry.md',
    prd.replace('## US-001 登记领料', '## US-001 登记领料并核对库存'));
  await role('DA');
  const stalePath = pathFor(staleCandidate.id);
  const stale = await request('GET', stalePath);
  assertStaleValidity(stale.validity, ['prd']);
  assert.deepEqual(stale.result, staleCandidate.result);
  const beforeStaleRetry = await ledgers();
  const rejected = await request('POST', stalePath + '/retry', stalePayload, 409);
  assert.ok(rejected.error, JSON.stringify(rejected));
  assert.deepEqual(await ledgers(), beforeStaleRetry, '过期输入不得写入重试或登记凭据');
  saveFacts(request, 'source-check-retry', {
    disabled, restored, original, denied, failedAgain, unchanged, recovered, duplicate, historyDetails,
    staleCandidate, replacement, stale, rejected, ledger: beforeStaleRetry[0],
  });
  pass('输入换版后仍可读原检查失败，使用旧输入重试返回 409 且不落事实');
}

async function assertFaultTarget(exchange) {
  assert.ok(process.env.BASE, '故障验收必须设置隔离 Compose 的 BASE');
  const targetPath = join(exchange, 'target.json');
  const deadline = Date.now() + 10_000;
  while (!existsSync(targetPath) && Date.now() < deadline) await delay(100);
  assert.ok(existsSync(targetPath), '隔离控制端未确认专用工作台地址');
  const { base } = JSON.parse(readFileSync(targetPath, 'utf8'));
  assert.equal(new URL(process.env.BASE).origin, new URL(base).origin, '浏览器与故障控制端须指向同一隔离工作台');
}

async function verifySSEReconnect(page, base, reopen) {
  const endpoint = new URL('/api/timeline/stream', base);
  const matchesStream = url => url.origin === endpoint.origin && url.pathname === endpoint.pathname;
  let activeStream;
  const relay = createServer((request, response) => {
    const target = new URL(request.url, endpoint);
    if (request.method !== 'GET' || !matchesStream(target)) {
      response.writeHead(404).end();
      return;
    }
    activeStream = response;
    const upstream = get(target, stream => {
      response.writeHead(stream.statusCode, {
        'Content-Type': stream.headers['content-type'] ?? 'application/octet-stream',
        'Access-Control-Allow-Origin': endpoint.origin,
        'Cache-Control': 'no-cache',
      });
      stream.pipe(response);
    });
    upstream.on('error', () => response.destroy());
    response.once('close', () => upstream.destroy());
  });
  const cdp = await page.context().newCDPSession(page);
  const routeStream = route => {
    const url = new URL(route.request().url());
    url.host = '127.0.0.1:' + relay.address().port;
    return route.continue({ url: url.href });
  };
  // 浏览器能解析真实服务端的 hello，才算工作台连上了事件流。
  const waitForHello = async () => {
    for await (const [event] of on(cdp, 'Network.eventSourceMessageReceived', {
      signal: AbortSignal.timeout(browserTimeout),
    })) {
      if (event.eventName === 'hello') return event.requestId;
    }
  };
  try {
    // 清掉重载前的浏览器连接，避免把普通离线恢复算作专项断流前的 hello。
    await page.goto('about:blank');
    await once(relay.listen(0, '127.0.0.1'), 'listening');
    await cdp.send('Network.enable');
    await page.route(matchesStream, routeStream);
    const [firstStream] = await Promise.all([waitForHello(), reopen()]);
    assert.ok(activeStream && !activeStream.destroyed, '首次 SSE 连接须仍然存活');

    let reconnected = false;
    const [secondStream, refreshed] = await Promise.all([
      waitForHello().then(id => {
        reconnected = true;
        return id;
      }),
      page.waitForRequest(request => reconnected && request.method() === 'GET' &&
        new URL(request.url()).pathname === '/api/inbox'),
      // Chromium 离线不会稳定地终止现有流。这里只切断本页 SSE 的真实 TCP 连接。
      Promise.resolve().then(() => activeStream.destroy()),
    ]);
    assert.notEqual(secondStream, firstStream, '浏览器须打开新的 SSE 请求');
    const response = await refreshed.response();
    assert.equal(response?.status(), 200, '第二次 hello 后须成功刷新全局收件箱');
    return { stream: endpoint.pathname, firstStream, secondStream, refreshStatus: response.status() };
  } finally {
    await page.unroute(matchesStream, routeStream);
    relay.close();
    relay.closeAllConnections();
    await cdp.detach();
  }
}

async function backlogResumeRun(fixture) {
  const { page, panel, request, role, open, openGeneration, facts } = fixture;
  await uploadMarkdown(fixture, 'ad', 'resume-ad.md', ['# 领料设计', '', '~~~backlog-run-contract',
    contractJSON, '~~~'].join('\n'));
  const confirmed = await confirmGeneration(fixture);
  const { runsPath, confirmationSeq, generationId } = confirmed;
  const old = await request('POST', runsPath, {
    confirmationSeq, environment: 'dev', excludedStoryIds: [], requestId: randomUUID(),
  }, 202);
  const oldReady = await waitReady(request, runsPath + '/' + encodeURIComponent(old.id));
  assertPinnedRun(oldReady, confirmed, 'dev');

  const history = panel.getByRole('region', { name: '自动跑通记录', exact: true });
  const row = id => history.getByRole('button').filter({ has: page.getByText(id, { exact: true }) });
  const refresh = () => history.getByRole('button', { name: '刷新运行记录', exact: true }).click();
  const reloadScope = async () => {
    await open();
    await openGeneration(generationId);
  };
  const ledgers = () => Promise.all([facts(), facts('units')]);
  const exchange = process.env.I3_RESUME_CONTROL_DIR;
  let blockedStart, blockedStatus, restored, failedDispatch, start, runId, runPath, queued, reconnect, unreadable, reservation;
  try {
    blockedStart = await faultControl(exchange, 'block-start');
    await panel.getByText('自动跑通执行范围', { exact: true }).click();
    await panel.getByLabel('目标环境', { exact: true }).selectOption('test');
    await panel.getByRole('button', { name: '核对执行范围', exact: true }).click();
    const response = await postFromUI(page, runsPath, panel.getByRole('button', { name: '启动自动跑通', exact: true }));
    start = response.request().postDataJSON();
    assert.ok(start.requestId);
    assert.deepEqual(start, { confirmationSeq, environment: 'test', excludedStoryIds: [], requestId: start.requestId });
    failedDispatch = { status: response.status(), body: await readJSON(response, [500, 503]) };
    const listed = (await request('GET', runsPath)).runs;
    assert.equal(listed.length, 2);
    const reserved = listed.find(run => run.id !== old.id);
    assert.ok(reserved);
    runId = reserved.id;
    runPath = runsPath + '/' + encodeURIComponent(runId);
    queued = await request('GET', runPath);
    assertPinnedRun(queued, confirmed, 'test');
    assert.equal(queued.status, 'queued');
    assert.equal(queued.result, undefined);
    assert.equal(queued.workspace, undefined);
    assert.equal(queued.timeline.currentStep, 'request');
    assertTaskFields(queued.recovery, {
      status: 'intervention', step: 'request', reason: 'dispatch-missing',
    }, '启动失败的恢复提示');
    const queuedLedgers = await ledgers();
    const accepted = runFacts(queuedLedgers[0], runId);
    assert.deepEqual(accepted.map(fact => fact.type), ['backlog.run.requested']);
    [reservation] = accepted;
    assert.equal(reservation.actor, 'PA');
    assert.equal(reservation.payload.confirmationSeq, confirmationSeq);

    await refresh();
    await row(runId).click();
    const detail = runDetail(panel, runId);
    const recovery = detail.getByTestId('backlog-run-recovery');
    const intervention = runStatus(detail, '待介入');
    const dispatch = detail.getByRole('button', { name: '重试启动执行', exact: true });
    const currentStep = detail.getByTestId('backlog-run-timeline')
      .locator('[data-step="request"][data-state="intervention"][aria-current="step"]');
    await intervention.waitFor();
    await currentStep.getByText('预约执行', { exact: true }).waitFor();
    await history.getByTestId('backlog-pause-unsupported')
      .filter({ hasText: /^在线暂停暂不支持$/ }).waitFor();
    assert.equal(await history.getByRole('button', { name: /暂停|挂起/ }).count(), 0);
    await recovery.getByRole('status').filter({ hasText: /未找到此预约对应的工作流/ }).waitFor();
    await capture(fixture, currentStep, '27-backlog-run-intervention.png');
    pass('调度失败后保留排队回执，页面显示待介入与预约阶段，并明确在线暂停不可用');

    // 最新记录是待介入执行。重开工作台后仍选中较旧执行才证明保留了明确的选择。
    await row(old.id).click();
    await runDetail(panel, old.id).waitFor();
    await reloadScope();
    await runDetail(panel, old.id).waitFor();
    await row(old.id).and(history.locator('[aria-pressed="true"]')).waitFor();
    await row(runId).click();
    await intervention.waitFor();
    await reloadScope();
    await intervention.waitFor();

    const context = page.context();
    const offlineSnapshot = recovery.getByText('显示的是上次读取的证据。', { exact: true });
    try {
      await context.setOffline(true);
      await page.waitForFunction(() => !navigator.onLine);
      await offlineSnapshot.waitFor();
      await currentStep.waitFor();
    } finally {
      await context.setOffline(false);
    }
    await page.waitForFunction(() => navigator.onLine);
    await offlineSnapshot.waitFor({ state: 'hidden' });
    await intervention.waitFor();
    reconnect = await verifySSEReconnect(page, fixture.base, async () => {
      await reloadScope();
      await intervention.waitFor();
    });
    await intervention.waitFor();
    await row(runId).and(history.locator('[aria-pressed="true"]')).waitFor();
    assert.deepEqual(await ledgers(), queuedLedgers, '离线与重连不得追加执行事实');
    pass('重载与离线保留选中的执行，真实事件流断开重连后刷新全局收件箱');

    blockedStatus = await faultControl(exchange, 'block-status');
    unreadable = await request('GET', runPath);
    assert.equal(unreadable.id, runId);
    assert.equal(unreadable.status, 'queued');
    assert.deepEqual(unreadable.timeline, queued.timeline);
    assert.equal(unreadable.result, undefined);
    assert.equal(unreadable.workspace, undefined);
    assert.equal(unreadable.testReport, undefined);
    assert.equal(unreadable.buildEvidence, undefined);
    assertTaskFields(unreadable.recovery, {
      status: 'intervention', step: 'request', reason: 'unavailable',
    }, '状态查询失败的恢复提示');
    await refresh();
    await recovery.getByRole('status').filter({ hasText: /暂时无法核对工作流状态/ }).waitFor();
    await intervention.waitFor();
    await currentStep.waitFor();
    await dispatch.waitFor({ state: 'hidden' });
    assert.deepEqual(await ledgers(), queuedLedgers, '状态读失败不能追加任何单元或登记事实');
    pass('只阻断工作流状态读取时显示待介入及可核对阶段，两个账本均无新增事实');
  } finally {
    restored = await faultControl(exchange, 'restore');
  }

  assert.equal((await request('GET', runPath)).status, 'queued', '连接恢复不会自动发起执行');
  const beforeDenied = await ledgers();
  const dispatchPath = runPath + '/dispatch';
  const anonymous = await fetch(new URL(dispatchPath, page.url()), { method: 'POST' });
  assert.equal(anonymous.status, 403);
  const denied = await anonymous.json();
  assert.deepEqual(await ledgers(), beforeDenied, '无权调度不得改动单元或登记账本');
  await role('PA');
  await reloadScope();
  const detail = runDetail(panel, runId);
  const opinion = '确认工作流服务恢复后重新调度';
  await fillOpinion(detail.getByTestId('backlog-run-dispatch-retry'), opinion);
  const response = await postFromUI(page, dispatchPath, detail.getByRole('button', { name: '重试启动执行', exact: true }));
  assert.deepEqual(response.request().postDataJSON(), { opinion, expectedSourceSeq: reservation.seq });
  const audit = await request('GET', runPath + '/audit');
  assert.equal(audit.actions.find(action => action.kind === 'run.dispatch-retried').opinion, opinion);
  const dispatched = await readJSON(response, 202);
  assert.equal(dispatched.id, runId);
  const recovered = await waitReady(request, runPath);
  assert.equal(recovered.id, runId);
  assertPinnedRun(recovered, confirmed, 'test');
  assert.equal(recovered.result.runtimeHealthStatus, 200);
  assert.equal(recovered.result.previewReady, true);
  assert.equal((await request('GET', runPath + '/preview/status')).status, 'ready');
  const after = await ledgers();
  assert.deepEqual(oneRunFact(after[0], runId, 'backlog.run.requested'), reservation);
  const started = oneRunFact(after[0], runId, 'backlog.run.started');
  const finished = oneRunFact(after[0], runId, 'backlog.run.finished');
  assert.ok(reservation.seq < started.seq && started.seq < finished.seq);
  assert.equal(finished.payload.imageDigest, recovered.result.imageDigest);
  assertFinishedFact(after[0], recovered);
  const duplicate = await request('POST', runsPath, start, 202);
  assert.equal(duplicate.id, runId, '原请求标识必须重放为同一执行');
  assert.deepEqual(await ledgers(), after, '重放原请求不得写入新的预约或启动事实');
  const listed = (await request('GET', runsPath)).runs;
  assert.deepEqual(listed.map(run => run.id).sort(), [old.id, runId].sort());
  const timeline = detail.getByTestId('backlog-run-timeline');
  const readyStep = timeline.locator('[data-step="runtime"][data-state="passed"]');
  await readyStep.getByRole('link', { name: /查看预览证据/ }).waitFor();
  await detail.getByTestId('backlog-run-recovery').waitFor({ state: 'hidden' });
  await capture(fixture, readyStep, '28-backlog-run-resumed.png');
  saveFacts(request, 'backlog-resume', {
    blockedStart, blockedStatus, restored, start, failedDispatch, oldReady, queued, reconnect, unreadable,
    denied, dispatched, recovered, duplicate, ledger: after[0],
  });
  pass('恢复后从同一回执授权调度，真实执行到达健康终态，重放旧请求不新增执行');
}

async function main() {
  if (process.env.I3_RETRY_FAULT_DIR) await assertFaultTarget(process.env.I3_RETRY_FAULT_DIR);
  if (process.env.I3_RESUME_CONTROL_DIR) await assertFaultTarget(process.env.I3_RESUME_CONTROL_DIR);
  for (const [name, run] of [
    ['auto-run-test', testRun], ['auto-run-dev', devRun], ['auto-run-fail', failingRun],
    ['auto-stale-contract', staleClarificationRun], ['auto-stale-active', staleActiveRun],
    ['iso-envs', isolatedEnvironments],
  ]) {
    try {
      const options = { name, prd, at: name === 'auto-run-dev' ? devAT : at };
      if (name === 'auto-run-test') options.prototype = differingPrototype;
      if (name === 'auto-run-dev') options.prototype = matchingPrototype;
      await withBacklog(options, run);
    } catch (error) {
      console.error('FAIL ' + name, error);
      process.exitCode = 1;
    }
  }
  try {
    await overlappingProjects();
  } catch (error) {
    console.error('FAIL overlapping-projects', error);
    process.exitCode = 1;
  }
  if (process.env.I3_RUNTIME_FAIL_DIR) {
    try {
      await withBacklog({ name: 'auto-runtime-retry', prd, at, prototype: matchingPrototype }, runtimeRetryRun);
    } catch (error) {
      console.error('FAIL auto-runtime-retry', error);
      process.exitCode = 1;
    }
  }
  if (process.env.I3_RETRY_FAULT_DIR) {
    try {
      await withBacklog({ name: 'retry-check', prd, at, prototype: matchingPrototype }, checkRetryRun);
    } catch (error) {
      console.error('FAIL retry-check', error);
      process.exitCode = 1;
    }
  }
  if (process.env.I3_RESUME_CONTROL_DIR) {
    try {
      await withBacklog({ name: 'run-resume', prd, at, prototype: matchingPrototype }, backlogResumeRun);
    } catch (error) {
      console.error('FAIL run-resume', error);
      process.exitCode = 1;
    }
  }
}

const expected = 37 + (process.env.I3_PREVIEW_STOP_DIR ? 1 : 0) +
  (process.env.I3_RUNTIME_FAIL_DIR ? 2 : 0) + (process.env.I3_RETRY_FAULT_DIR ? 3 : 0) +
  (process.env.I3_RESUME_CONTROL_DIR ? 4 : 0);
main().finally(() => console.log('SUMMARY ' + passed + '/' + expected + ' passed'));
