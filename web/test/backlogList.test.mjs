// Backlog 清单 → 明细的展示层纯函数单测（Gitee #IL2RJ9）。
// 运行：node --test web/test/backlogList.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  autoOpenDetailId,
  backlogCurrentLabel,
  backlogDetailNotice,
  backlogExecutionGate,
  backlogRowCounts,
  backlogRowVersionLabel,
  backlogStatusMeta,
  filterBacklogRows,
} from '../src/backlogList.js';

const row = (overrides = {}) => ({
  id: 'backlog_fee_1',
  edition: 1,
  status: 'generated',
  hasDraft: true,
  current: false,
  historical: false,
  storyCount: 2,
  taskCount: 3,
  testCount: 4,
  ...overrides,
});

test('生成状态：排队未开始说排队，已开始说生成中', () => {
  assert.deepEqual(backlogStatusMeta(row({ status: 'queued' })), { text: '排队中', tone: 't-warn' });
  assert.deepEqual(backlogStatusMeta(row({ status: 'queued', startedAt: '12-15 10:00' })), { text: '生成中', tone: 't-warn' });
  assert.deepEqual(backlogStatusMeta(row({ status: 'generated' })), { text: '已生成', tone: 't-ok' });
  assert.deepEqual(backlogStatusMeta(row({ status: 'failed' })), { text: '生成失败', tone: 't-err' });
  assert.deepEqual(backlogStatusMeta(row({ status: 'weird' })), { text: 'weird', tone: 't-gray' });
});

test('当前版本文案区分「人显式设定」与「按旧口径推出」', () => {
  assert.equal(backlogCurrentLabel(null), '还没有可用的当前版本');
  assert.match(backlogCurrentLabel({ generationId: 'g2', edition: 2, explicit: false }),
    /当前版本：第 2 版（尚未显式设定，按最新一版有草稿的记录）/);
  assert.match(backlogCurrentLabel({ generationId: 'g1', edition: 1, explicit: true, by: 'BA', at: '12-15 10:00' }),
    /当前版本：第 1 版（BA · 12-15 10:00 设定）/);
});

test('明细顶部写明是哪一版、是不是当前版本，并把不能执行的理由原样带出', () => {
  const current = backlogDetailNotice({ id: 'g2', edition: 2, current: true });
  assert.equal(current.isCurrent, true);
  assert.match(current.text, /你正在看 第 2 版（g2），它是当前版本。/);

  const historical = backlogDetailNotice({
    id: 'g1', edition: 1, current: false,
    notExecutableReason: '这一版已被取代，不是当前版本；执行按当前版本校验',
  });
  assert.equal(historical.isCurrent, false);
  assert.equal(historical.tone, 't-warn');
  assert.match(historical.text, /它不是当前版本：这一版已被取代/);
});

test('只看当前：有当前版本时只留当前那一行；没有当前版本时不隐藏任何行', () => {
  const rows = [row({ id: 'g2' }), row({ id: 'g1', edition: 1, current: true, historical: false })];
  assert.equal(filterBacklogRows(rows, false).length, 2);
  assert.deepEqual(filterBacklogRows(rows, true).map((r) => r.id), ['g1']);
  const none = [row({ id: 'g2' }), row({ id: 'g1', edition: 1 })];
  assert.equal(filterBacklogRows(none, true).length, 2);
  assert.deepEqual(filterBacklogRows(null, true), []);
});

test('只有一个版本时自动进明细，返回清单后不再自动拉回', () => {
  assert.equal(autoOpenDetailId([row({ id: 'only' })], false), 'only');
  assert.equal(autoOpenDetailId([row({ id: 'only' })], true), '');
  assert.equal(autoOpenDetailId([row({ id: 'a' }), row({ id: 'b', edition: 2 })], false), '');
  assert.equal(autoOpenDetailId([], false), '');
});

test('行内版本说明与计数：未产出草稿时不编计数', () => {
  assert.equal(backlogRowVersionLabel(row({ edition: 2, current: true })), '第 2 版 · 当前');
  assert.equal(backlogRowVersionLabel(row({ edition: 1, historical: true })), '第 1 版 · 已被取代');
  assert.equal(backlogRowVersionLabel(null), '—');
  assert.equal(backlogRowCounts(row()), '2 Story · 3 Task · 4 用例');
  assert.equal(backlogRowCounts(row({ hasDraft: false })), '未产出草稿');
});

test('执行按钮的禁用与理由只取服务端字段，不自己按「最新」判', () => {
  // 能执行：服务端说 canExecute，页面就不拦。
  assert.deepEqual(backlogExecutionGate({ id: 'g1', current: true, canExecute: true }), { disabled: false, reason: '' });
  // 非当前版本：理由原样用服务端那句，按钮与接口同一句话。
  const blocked = backlogExecutionGate({
    id: 'g2', current: false, canExecute: false,
    notExecutableReason: '这一版不是当前版本；执行按当前版本校验，先「设为当前版本」再发起',
  });
  assert.equal(blocked.disabled, true);
  assert.equal(blocked.reason, '这一版不是当前版本；执行按当前版本校验，先「设为当前版本」再发起');
  // 服务端没给理由也要拦住，不因为缺字段就放行。
  assert.equal(backlogExecutionGate({ id: 'g2', canExecute: false }).disabled, true);
  assert.match(backlogExecutionGate({ id: 'g2', canExecute: false }).reason, /不是当前版本/);
  // 还没读到明细：一律禁用，理由说明正在读取。
  assert.equal(backlogExecutionGate(null).disabled, true);
  assert.match(backlogExecutionGate(null).reason, /正在读取/);
});