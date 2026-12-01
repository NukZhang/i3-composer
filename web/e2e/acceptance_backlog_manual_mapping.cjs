// 用真实 Backlog 生成验证人工证据说明与确认资格。
const assert = require('node:assert/strict');
const { withBacklog } = require('./backlog_fixture.cjs');

const prd = [
  '## US-001 登记领料',
  '作为仓管员，我希望登记领料，以便追踪库存。',
  '## US-002 复核凭条',
  '作为主管，我希望复核凭条，以便确认条码一致。',
].join('\n');
const at = [
  '## AC-001 现场登记',
  'Story: US-001',
  'Given 有效领料单',
  'When 仓管员登记',
  'Then 库存更新',
  '人工：是',
  '## AC-002 扫码复核',
  'Story: US-002',
  'Given 纸质凭条',
  'When 使用相机扫码',
  'Then 条码与库存一致',
  '类型：现场操作',
  '数据需求：领料单 L-107',
  '预期结果：条码对应库存记录',
  'Manual: Check the QR code on site',
].join('\n');

withBacklog({ name: 'mapping', prd, at }, async ({
  panel, request, role, lock, generate, generationURL, waitGeneration, open, facts, screenshot, saveFacts,
}) => {
  const snapshot = await lock();
  const job = await waitGeneration((await generate(snapshot)).id);
  assert.equal(job.status, 'generated', job.error);
  const path = generationURL(job.id);
  const [{ tests }, { acceptance }] = await Promise.all([
    request('GET', path + '/tests'),
    request('GET', path + '/tasks'),
  ]);
  assert.equal(tests.length, 2);
  assert.equal(tests[0].manual, true);
  assert.equal(tests[0].manualReason, undefined);
  assert.deepEqual(acceptance, { eligible: false, unmapped: ['US-001'] });
  console.log('PASS 缺原因的人工用例仍可见，且不能单独满足 Story 的验收映射');

  assert.equal(tests[1].manual, true);
  assert.equal(tests[1].manualReason, 'Check the QR code on site');
  assert.equal(tests[1].type, '现场操作');
  assert.equal(tests[1].data, '领料单 L-107');
  assert.equal(tests[1].expected, '条码对应库存记录');
  assert.deepEqual(tests[1].storyIds, ['US-002']);
  const atPin = snapshot.pins.find((item) => item.kind === 'at');
  assert(tests[1].sources.some(({ kind, version, digest }) =>
    kind === 'at' && version === atPin.version && digest === atPin.digest));
  console.log('PASS 有步骤、预期和原因的人工验证计入映射，保留原文和锁定来源');

  const confirmation = await request('POST', path + '/confirmation');
  assert.equal(confirmation.confirmed, false);
  assert.equal(confirmation.check.eligible, false);
  assert.deepEqual(confirmation.check.issues.filter(({ category }) => category === 'unmapped')
    .map(({ id }) => id), ['US-001']);
  await role('BA');
  await open();
  const list = panel.getByTestId('backlog-tests');
  await list.getByTestId('backlog-test-AC-001').getByText('请补充采用人工验证的原因。', { exact: true }).waitFor();
  await list.getByTestId('backlog-test-AC-002').getByText('原因：Check the QR code on site', { exact: true }).waitFor();
  const readiness = panel.getByTestId('backlog-acceptance-confirmation');
  await readiness.getByText('有 Story 没有验收映射，不能确认', { exact: true }).waitFor();
  await readiness.getByTestId('backlog-acceptance-unmapped').getByText('US-001', { exact: true }).waitFor();
  await screenshot(list, '01-manual-reason.png');
  await screenshot(readiness, '02-mapping-blocked.png');
  const ledger = (await facts()).filter((entry) => entry.payload?.id === job.id);
  assert.equal(ledger.filter(({ type }) => type === 'backlog.generation.finished').length, 1);
  assert(!ledger.some(({ type }) => type === 'backlog.generation.confirmed'));
  saveFacts({ snapshot, generationID: job.id, tests, acceptance, confirmation, ledger });
  console.log('PASS 页面和确认接口均点名受阻 Story，账本无确认事实');
}).then(() => console.log('SUMMARY 3/3 passed')).catch((error) => {
  console.error('FATAL', error);
  process.exitCode = 1;
});
