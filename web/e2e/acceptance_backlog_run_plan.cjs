const assert = require('node:assert/strict');
const { withBacklog } = require('./backlog_fixture.cjs');

const prd = [
  '## US-001 登记领料',
  '作为仓管员，我希望登记领料，以便追踪库存。',
  '## US-002 校对领料凭证',
  '作为审计员，我希望校对纸质凭证，以便留存实物证据。',
].join('\n');
const at = [
  '## AC-001 登记成功',
  'Story: US-001',
  'Given 仓库已有有效领料单',
  'When 仓管员登记领料',
  'Then 系统保存领料记录',
  '## AC-002 纸质附件完整',
  'Story: US-002',
  'Given 已打印领料凭证',
  'When 审计员核对凭证上的签字',
  'Then 留存签字记录',
  'Manual: 需要现场核对纸质凭证',
].join('\n');

let passed = 0;
function pass(label) {
  passed++;
  console.log('PASS ' + label);
}

withBacklog({ name: 'run-plan', prd, at }, async ({
  page, panel, request, role, updatePRD, lock, generate, generationURL, waitGeneration, open, openGeneration,
  facts, screenshot, saveFacts,
}) => {
  const snapshot = await lock();
  const job = await waitGeneration((await generate(snapshot)).id);
  assert.equal(job.status, 'generated', job.error);
  const url = generationURL(job.id);
  const selection = { environment: 'test', excludedStoryIds: ['US-001'] };
  const unconfirmed = await request('POST', url + '/run-plan', selection, 409);
  assert.match(unconfirmed.error, /还没有确认/);
  const confirmed = await request('POST', url + '/confirmation');
  assert.equal(confirmed.confirmedCurrent, true, JSON.stringify(confirmed));
  const before = await facts();
  pass('未确认时准入返回 409，确认后才可核对执行范围');

  await role('BA');
  await open();
  await openGeneration(job.id);
  await panel.getByText('自动跑通执行范围', { exact: true }).click();
  await panel.getByLabel('目标环境', { exact: true }).selectOption('test');
  await panel.getByRole('checkbox', { name: /US-001 登记领料/ }).check();
  await panel.getByRole('button', { name: '核对执行范围', exact: true }).click();
  const summary = panel.locator('[aria-label="执行摘要"]');
  await summary.getByText('本次执行不会发布生产', { exact: true }).waitFor();
  await summary.getByText('（已排除）', { exact: true }).waitFor();
  assert.match(await summary.innerText(), /快照 #\d+/);
  assert.match(await summary.innerText(), /PRD 1\.0\.1/);
  assert.match(await summary.innerText(), /AC-002/);
  assert.match(await summary.innerText(), /通过健康及预览检查/);
  const plan = await request('POST', url + '/run-plan', selection);
  assert.deepEqual(plan.inputs, snapshot.pins);
  assert.equal(plan.confirmationSeq, confirmed.draft.confirmationSeq);
  assert.deepEqual(plan.stories.map(({ id, included }) => [id, included]), [['US-001', false], ['US-002', true]]);
  assert.deepEqual(plan.automaticTestIds, []);
  assert.deepEqual(plan.manualTestIds, ['AC-002']);
  assert.deepEqual(await facts(), before);
  await summary.evaluate(el => el.scrollIntoView({ block: 'center' }));
  await screenshot(page, '01-run-plan.png');
  pass('界面显示明确排除范围、测试环境、锁定版本与人工用例，预览无写入');

  await updatePRD(prd.replace('登记领料', '登记新的领料单'));
  const afterUpload = await facts();
  const stale = await request('POST', url + '/run-plan', selection, 409);
  assert.match(stale.error, /输入已变化/);
  assert.deepEqual(await facts(), afterUpload);
  saveFacts({ snapshot, confirmed, plan, unconfirmed, stale, ledger: afterUpload });
  pass('真实上传换版后拒绝原范围预览，同时保留锁定和确认记录');
}).catch(error => {
  console.error('FATAL', error);
  process.exitCode = 1;
}).finally(() => console.log(`SUMMARY ${passed}/3 passed`));
