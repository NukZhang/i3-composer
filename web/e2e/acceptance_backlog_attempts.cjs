// 专项使用真实解析失败和 Dapr 尝试，不注入工作流结果。
const assert = require('node:assert/strict');
const { withBacklog, readJSON } = require('./backlog_fixture.cjs');

const validPRD = [
  '# 领料需求',
  '## US-001 登记领料',
  '作为仓管员，我希望登记领料，以便追踪库存。',
  '- Acceptance: AC-001',
  '- Task: 校验领料单',
].join('\n');
const invalidPRD = validPRD + '\n\n## US-001 重复编号\n作为库管主管，我希望校验领料，以便阻止重复出库。';
const at = [
  '# 领料验收',
  '## AC-001 登记成功',
  'Story: US-001',
  'Given 仓库已有领料单',
  'When 仓管员登记领料',
  'Then 系统保存领料记录',
].join('\n');
let passed = 0;
function pass(label) {
  passed++;
  console.log('PASS ' + label);
}

withBacklog({ name: 'attempts', prd: invalidPRD, at }, async ({
  page, panel, role, updatePRD, request, lock, generate, generationURL, generations, waitGeneration,
  readGeneration, open, openGeneration, facts, screenshot, saveFacts,
}) => {
  const snapshot = await lock();
  await open();
  const isPost = (path) => (res) => new URL(res.url()).pathname === path && res.request().method() === 'POST';
  const generateButton = panel.getByRole('button', { name: '生成 Backlog 草稿', exact: true });
  const history = panel.getByRole('table', { name: '生成历史', exact: true });
  const row = (id) => history.getByRole('row').filter({
    has: page.getByRole('button', { name: id, exact: true }),
  });
  const retryButton = panel.getByRole('button', { name: /^重试/ });
  const progressView = panel.getByTestId('backlog-generation-progress');
  const failureView = panel.getByTestId('backlog-generation-failure');
  const [firstResponse] = await Promise.all([
    page.waitForResponse(isPost(generations)),
    generateButton.click(),
  ]);
  const first = await readJSON(firstResponse, [200, 202]);
  const original = await waitGeneration(first.id);
  assert.equal(original.status, 'failed');
  assert.equal(original.snapshotSeq, snapshot.seq);
  assert.equal(original.snapshotHash, snapshot.hash);
  assert.equal(original.draft, undefined);
  assert.equal(original.rootId, first.id);
  assert.equal(original.attempt, 1);
  assert.equal(original.failure.stage, 'plan');
  assert.equal(original.failure.executionId, first.id);
  assert.equal(original.progress.stage, 'plan');
  assert.equal(original.progress.agent, 'PA');
  assert(Number.isFinite(Date.parse(original.progress.startedAt)));
  assert.deepEqual(original.progress.artifacts, []);
  assert.match(original.error, /PA|Story|重复/);
  await row(first.id).getByText('生成失败', { exact: true }).waitFor();
  await failureView.getByText(first.id, { exact: true }).waitFor();
  await failureView.getByText(original.failure.reason, { exact: true }).waitFor();
  await progressView.getByText('PA', { exact: true }).waitFor();
  await progressView.locator('time').getAttribute('datetime').then((value) => {
    assert.equal(value, original.progress.startedAt);
  });
  await retryButton.waitFor();
  await screenshot(panel, '01-failed-generation.png');
  pass('真实 PRD 重复 Story 编号触发 PA 阶段失败，页面自动显示失败原因和执行 ID');

  const retryURL = generationURL(first.id) + '/retry';
  await role('BA');
  const beforeRejected = await facts();
  await retryButton.waitFor();
  const denied = await fetch(new URL(retryURL, page.url()), {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ role: 'PA' }),
  });
  assert.equal(denied.status, 403);
  assert.deepEqual(await facts(), beforeRejected);
  pass('BA 可重试，匿名重试返回 403 且未写事实');

  await role('PA');
  await panel.getByTestId('backlog-generation-failure').getByLabel('操作意见', { exact: true }).fill('核对失败的生成记录后重试');
  const [retryResponse, repeatedClick] = await Promise.all([
    page.waitForResponse(isPost(retryURL)),
    page.waitForRequest((req) => new URL(req.url()).pathname === retryURL && req.method() === 'POST')
      .then(() => request('POST', retryURL, {}, [200, 201, 202])),
    retryButton.click(),
  ]);
  const next = await readJSON(retryResponse, [200, 201, 202]);
  assert.notEqual(next.id, first.id);
  assert.equal(repeatedClick.id, next.id);
  assert.equal(next.rootId, first.id);
  assert.equal(next.retryOf, first.id);
  assert.equal(next.attempt, 2);
  assert.equal(next.snapshotSeq, snapshot.seq);
  assert.equal(next.snapshotHash, snapshot.hash);
  assert.equal((await generate(snapshot)).id, first.id);
  const repeatedFailure = await waitGeneration(next.id);
  assert.equal(repeatedFailure.status, 'failed');
  assert.equal(repeatedFailure.draft, undefined);
  assert.equal(repeatedFailure.failure.executionId, next.id);
  await row(next.id).getByText('生成失败', { exact: true }).waitFor();
  const historicalFailure = await readGeneration(first.id);
  assert.deepEqual(historicalFailure.failure, original.failure);
  assert.equal(historicalFailure.error, original.error);
  assert.equal(historicalFailure.canRetry, false);
  await screenshot(panel, '02-retry-history.png');
  pass('同一快照从头重试并生成新执行 ID，重复请求去重，原失败详情完整保留');

  await updatePRD(validPRD);
  const fixedSnapshot = await lock();
  assert.notEqual(fixedSnapshot.seq, snapshot.seq);
  assert.notEqual(fixedSnapshot.hash, snapshot.hash);
  const fixed = await generate(fixedSnapshot);
  const success = await waitGeneration(fixed.id);
  assert.equal(success.status, 'generated', success.error);
  assert.equal(success.snapshotSeq, fixedSnapshot.seq);
  assert.equal(success.draft.stories.length, 1);
  assert.equal(success.draft.tasks.length, 1);
  assert.equal(success.draft.tests.length, 1);
  assert.equal(success.progress.stage, 'checks');
  assert.equal(success.progress.agent, 'DA');
  assert.deepEqual(success.progress.artifacts, [
    { kind: 'stories', count: 1 }, { kind: 'tasks', count: 1 }, { kind: 'tests', count: 1 },
  ]);
  await openGeneration(fixed.id);
  await panel.getByRole('table', { name: 'Story 列表', exact: true }).waitFor();
  await progressView.getByText('DA', { exact: true }).waitFor();
  await progressView.getByText('1 故事 · 1 任务 · 1 验收用例', { exact: true }).waitFor();
  await screenshot(panel, '03-completed-generation.png');
  pass('改正 PRD 后重新锁定并创建独立生成，真实 Story、Task 和测试均可读取');

  const ledger = await facts();
  const attempts = [first.id, next.id, fixed.id];
  const generationFacts = ledger.filter((fact) => attempts.includes(fact.payload?.id)).sort((left, right) => left.seq - right.seq);
  const reservations = generationFacts.filter(({ type }) => type === 'backlog.generation.requested');
  const terminal = generationFacts.filter(({ type }) => type === 'backlog.generation.finished');
  const progress = generationFacts.filter(({ type }) => type === 'backlog.generation.progressed');
  assert.deepEqual(reservations.map(({ payload }) => payload.id), attempts);
  assert.deepEqual(terminal.map(({ payload }) => payload.id), attempts);
  assert.match(terminal[0].payload.error, /PA|Story|重复/);
  assert.match(terminal[1].payload.error, /PA|Story|重复/);
  assert.equal(terminal[2].payload.error, undefined);
  assert.deepEqual(progress.filter(({ payload }) => payload.id === fixed.id).map(({ payload }) => payload.stage), ['plan', 'plan', 'checks', 'checks']);
  for (const id of attempts) {
    const started = progress.find(({ payload }) => payload.id === id);
    const finished = terminal.find(({ payload }) => payload.id === id);
    assert(started && started.seq < finished.seq, '真实活动开始事件需先于终态');
    assert.equal(started.payload.stage, 'plan');
  }
  saveFacts({ snapshot, fixedSnapshot, original, repeatedFailure, success, generationFacts });
  pass('三个执行与预约、失败结果和完成产物逐条对账');
}).then(() => console.log(`SUMMARY ${passed}/${passed} passed`)).catch((error) => {
  console.error('FATAL', error);
  process.exitCode = 1;
});
