// #148：用隔离账本核对 PRD 上传换版后的 Backlog 确认与历史回读。
const assert = require('node:assert/strict');
const { readJSON, withBacklog } = require('./backlog_fixture.cjs');

const prd = [
  '## US-001 登记领料',
  '作为仓管员，我希望登记领料，以便追踪库存。',
  '- Task: 校验领料单',
].join('\n');
const replacement = [
  '## US-001 登记领料并记录经办人',
  '作为仓管员，我希望登记领料时记录经办人，以便追踪库存。',
  '- Task: 校验领料单',
].join('\n');
const given = '仓库已有有效领料单';
const when = '仓管员登记领料';
const then = '系统保存领料记录';
const at = [
  '## AC-001 登记成功',
  'Story: US-001',
  'Given ' + given,
  'When ' + when,
  'Then ' + then,
].join('\n');

let passed = 0;
function pass(label) {
  passed++;
  console.log('PASS ' + label);
}

withBacklog({ name: 'replacement', prd, at }, async ({
  page, panel, request, role, lock, generate, generationURL, waitGeneration, open, openGeneration,
  facts, screenshot, saveFacts,
}) => {
  const inputs = `/api/projects/${request.project}/units/${request.unit}/backlog-inputs`;
  const query = new URLSearchParams({ pbc: request.unit, artifact: 'prd' });
  const versionsURL = '/api/artifacts/versions?' + query;
  const draft = panel.getByRole('region', { name: 'Backlog 草稿', exact: true });
  const confirmationFacts = (ledger) => ledger.filter(({ type }) => type === 'backlog.generation.confirmed');
  const prdPin = (snapshot) => snapshot.pins.find(({ kind }) => kind === 'prd');
  const snapshotRef = ({ seq, hash }) => ({ seq, hash });

  const generateDraft = async (snapshot) => {
    const job = await waitGeneration((await generate(snapshot)).id);
    assert.equal(job.status, 'generated', job.error);
    assert.deepEqual({ seq: job.snapshotSeq, hash: job.snapshotHash }, snapshotRef(snapshot));
    return job;
  };
  const confirm = async (job, snapshot) => {
    const response = await request('POST', generationURL(job.id) + '/confirmation');
    assert.equal(response.id, job.id);
    assert.equal(response.confirmed, true, JSON.stringify(response));
    assert.equal(response.confirmedCurrent, true);
    assert.deepEqual(response.draft.confirmedSnapshot, snapshotRef(snapshot));
    return response;
  };
  const snapshotPRD = (snapshot) => request('GET', `${inputs}/${snapshot.seq}/prd`);

  const oldSnapshot = await lock();
  const oldJob = await generateDraft(oldSnapshot);
  const oldURL = generationURL(oldJob.id);
  const { tests } = await request('GET', oldURL + '/tests');
  assert.deepEqual(oldJob.draft.stories.map(({ id }) => id), ['US-001']);
  assert.deepEqual(tests.map(test => [test.id, test.storyIds, test.given, test.when, test.then]),
    [['AC-001', ['US-001'], given, when, then]]);
  const oldConfirmation = await confirm(oldJob, oldSnapshot);
  const beforeReplacement = confirmationFacts(await facts());
  assert.deepEqual(beforeReplacement.map(({ actor, payload }) => [actor, payload.id]), [['PA', oldJob.id]]);
  pass('旧快照生成一条 Story 和一条关联 GWT 用例，并写入确认事实');

  const { versions: beforeVersions } = await request('GET', versionsURL);
  const file = 'replacement-prd.md';
  const uploadURL = new URL('/api/artifacts/upload?' + query, page.url()).href;
  const uploaded = await readJSON(await page.request.post(uploadURL, {
    multipart: { file: { name: file, mimeType: 'text/markdown', buffer: Buffer.from(replacement) } },
  }), 201);
  assert.equal(uploaded.artifact, 'prd');
  assert.equal(uploaded.pbc, request.unit);
  assert.equal(uploaded.by, 'PA');
  assert.equal(uploaded.file, file);
  assert.equal(uploaded.source, '手动上传');
  assert.notEqual(uploaded.version, prdPin(oldSnapshot).version);
  const readVersion = (version) => request('GET', versionsURL + '&v=' + encodeURIComponent(version));
  const [{ versions }, { versions: [oldVersion] }, { versions: [newVersion] }] = await Promise.all([
    request('GET', versionsURL),
    readVersion(prdPin(oldSnapshot).version),
    readVersion(uploaded.version),
  ]);
  assert.deepEqual(versions.map(({ v }) => v).sort(), [...beforeVersions.map(({ v }) => v), uploaded.version].sort());
  assert.equal(oldVersion.md, prd);
  assert.equal(newVersion.md, replacement);
  const uploadFacts = (await facts()).filter(({ type, payload }) =>
    type === 'artifact.drafted' && payload.t === 'prd' && payload.v === uploaded.version);
  assert.deepEqual(uploadFacts.map(({ actor, payload }) => [actor, payload.source, payload.file]),
    [['PA', '手动上传', file]]);
  pass('PA 上传追加一个 PRD 版本，旧版与新版可按版本号分别回读');

  const preflight = await request('GET', inputs);
  const staleSnapshot = preflight.snapshots.find(({ seq }) => seq === oldSnapshot.seq);
  assert.equal(staleSnapshot.freshness, 'changed');
  assert.deepEqual(staleSnapshot.changed, ['prd']);
  assert.deepEqual(snapshotRef(staleSnapshot), snapshotRef(oldSnapshot));
  assert.deepEqual(staleSnapshot.pins, oldSnapshot.pins);
  assert.equal(preflight.inputs.find(({ kind }) => kind === 'prd').version, uploaded.version);
  // 直接请求确认接口，校验已确认过的草稿也受输入检查约束。
  const blocked = await request('POST', oldURL + '/confirmation');
  assert.equal(blocked.state, 'blocked', JSON.stringify(blocked));
  assert.equal(blocked.check.eligible, false);
  assert(blocked.check.issues.some(({ category, reason }) => category === 'inputs' && reason.includes('输入已变化')),
    JSON.stringify(blocked.check));
  const afterBlocked = confirmationFacts(await facts());
  assert.deepEqual(afterBlocked, beforeReplacement);
  pass('预检标记旧快照的 PRD 已变化，直接确认被拦截且保留原确认事实');

  await role('BA');
  await open();
  await openGeneration(oldJob.id);
  const inputStatus = draft.getByTestId('backlog-draft-input-status');
  await inputStatus.filter({ hasText: '输入已变化' }).waitFor();
  assert.equal(await inputStatus.count(), 1);
  assert(await draft.getByTestId('backlog-edits-confirm').isDisabled());
  assert.equal(await draft.getByTestId('backlog-edits-check-clear').count(), 0);
  const oldSource = await snapshotPRD(oldSnapshot);
  assert.deepEqual(oldSource, { ...prdPin(oldSnapshot), text: prd });
  await inputStatus.evaluate(el => el.scrollIntoView({ block: 'center' }));
  await screenshot(page, '01-stale-draft.png');
  pass('BA 在草稿详情看到「输入已变化」，旧快照仍可读到锁定的 PRD 原文');

  await role('PA');
  const freshSnapshot = await lock();
  assert(freshSnapshot.seq > oldSnapshot.seq);
  assert.notEqual(freshSnapshot.hash, oldSnapshot.hash);
  assert.equal(prdPin(freshSnapshot).version, uploaded.version);
  assert.notEqual(prdPin(freshSnapshot).digest, prdPin(oldSnapshot).digest);
  const freshJob = await generateDraft(freshSnapshot);
  assert.notEqual(freshJob.id, oldJob.id);
  assert.equal(freshJob.draft.stories[0].title, '登记领料并记录经办人');
  const freshConfirmation = await confirm(freshJob, freshSnapshot);
  const finalPreflight = await request('GET', inputs);
  assert.equal(finalPreflight.snapshots.find(({ seq }) => seq === freshSnapshot.seq).freshness, 'current');
  assert.equal(finalPreflight.snapshots.find(({ seq }) => seq === oldSnapshot.seq).freshness, 'changed');
  const freshSource = await snapshotPRD(freshSnapshot);
  assert.deepEqual(freshSource, { ...prdPin(freshSnapshot), text: replacement });
  assert.deepEqual(await snapshotPRD(oldSnapshot), oldSource);

  const ledger = await facts();
  const confirmed = confirmationFacts(ledger);
  assert.deepEqual(confirmed.map(({ actor, payload }) => [actor, payload.id]),
    [['PA', freshJob.id], ['PA', oldJob.id]]);
  assert.deepEqual(confirmed[1], beforeReplacement[0]);
  assert.deepEqual(ledger.filter(({ type }) => type === 'backlog.inputs.locked').map(({ seq }) => seq),
    [freshSnapshot.seq, oldSnapshot.seq]);

  await role('BA');
  await openGeneration(freshJob.id);
  await draft.getByTestId('backlog-edits-confirmed').filter({ hasText: /^\s*已确认：PA/ }).waitFor();
  const confirmedSnapshot = draft.getByTestId('backlog-edits-snapshot').getByText(freshSnapshot.hash, { exact: true });
  await confirmedSnapshot.waitFor();
  await confirmedSnapshot.evaluate(el => el.scrollIntoView({ block: 'center' }));
  await screenshot(page, '02-new-confirmed.png');
  saveFacts({
    old: { snapshot: oldSnapshot, generationID: oldJob.id, tests, confirmation: oldConfirmation, source: oldSource },
    replacement: { upload: uploaded, versions, oldVersion, newVersion, preflight, blocked, afterBlocked },
    fresh: { snapshot: freshSnapshot, generationID: freshJob.id, confirmation: freshConfirmation, source: freshSource },
    finalPreflight,
    ledger,
  });
  pass('重新锁定后生成并确认新草稿，页面与账本均可核对新快照及旧确认');
}).catch((error) => {
  console.error('FATAL', error);
  process.exitCode = 1;
}).finally(() => console.log(`SUMMARY ${passed}/5 passed`));
