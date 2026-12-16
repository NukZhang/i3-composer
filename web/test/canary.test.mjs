// 分批放量的展示层纯函数单测（Gitee #IL2RJ2）。
// 运行：node --test web/test/canary.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  canaryBatchLabel,
  canaryBatchLines,
  canaryBatchStatus,
  canaryPlanFromPercents,
  canarySummary,
  canaryTargetBlocked,
} from '../src/canary.js';

test('每批占比切成单元：向上取整、顺序不变、必须覆盖到 100%', () => {
  const plan = canaryPlanFromPercents([50, 100], ['a', 'b', 'c']);
  assert.equal(plan.ok, true);
  assert.deepEqual(plan.batches, [
    { percent: 50, units: ['a', 'b'] },
    { percent: 100, units: ['c'] },
  ]);
  // 小项目：2 个单元配 10% 也要切出真批次，不切空批。
  assert.deepEqual(canaryPlanFromPercents([10, 100], ['a', 'b']).batches, [
    { percent: 10, units: ['a'] },
    { percent: 100, units: ['b'] },
  ]);
});

test('占比写错时说清是哪一批：递增、范围、覆盖', () => {
  assert.match(canaryPlanFromPercents([50, 40], ['a', 'b', 'c']).error, /第 2 批.*递增/);
  assert.match(canaryPlanFromPercents([0, 100], ['a', 'b']).error, /第 1 批.*1–100/);
  assert.match(canaryPlanFromPercents([101], ['a', 'b']).error, /第 1 批.*1–100/);
  assert.match(canaryPlanFromPercents([50], ['a', 'b', 'c']).error, /没有覆盖全部/);
});

test('远端目标不能分批：理由点名目标与「只支持一个」，并指回全量', () => {
  assert.equal(canaryTargetBlocked('UAT', ''), '');
  const ssh = canaryTargetBlocked('SIT', 'ssh');
  assert.match(ssh, /远端 SSH/);
  assert.match(ssh, /每批只支持一个可执行 PBC/);
  assert.match(ssh, /改用全量/);
  assert.match(canaryTargetBlocked('SIT', 'gitlab'), /GitLab SIT/);
});

test('历史批次的灰度口径三态：真分批 / 判不了 / 早年未分批', () => {
  assert.deepEqual(canarySummary({ mode: 'full' }), { text: '全量', tone: 't-gray', title: '' });

  const real = canarySummary({
    mode: 'gray',
    canaryStatus: { known: true, deployed: 2, total: 4, percent: 50, batches: [] },
  });
  assert.equal(real.text, '分批 · 已放量 2/4（50%）');
  assert.equal(real.tone, 't-warn');

  const done = canarySummary({
    mode: 'gray',
    canaryStatus: { known: true, deployed: 4, total: 4, percent: 100, batches: [] },
  });
  assert.equal(done.tone, 't-ok');

  const unknown = canarySummary({
    mode: 'gray',
    canaryStatus: { known: false, reason: '这一批没有可执行单元，起不了进程，放量比例判不了' },
  });
  assert.equal(unknown.text, '分批 · 判不了');
  assert.match(unknown.title, /没有可执行单元/);

  const legacy = canarySummary({ mode: 'gray' });
  assert.equal(legacy.text, '早年灰度未分批');
  assert.match(legacy.title, /没有真正分批/);
});

test('逐批结果：状态文案与已放量计数', () => {
  const lines = canaryBatchLines({
    canaryStatus: {
      batches: [
        { index: 0, units: ['a'], status: 'deployed', deployed: 1, total: 1 },
        { index: 1, units: ['b', 'c'], status: 'failed', deployed: 0, total: 2 },
        { index: 2, units: ['d'], status: 'pending', deployed: 0, total: 1 },
      ],
    },
  });
  assert.deepEqual(lines.map((l) => l.text), ['已放量', '未通过', '未开始']);
  assert.deepEqual(lines.map((l) => l.detail), ['1/1', '0/2', '0/1']);
  assert.equal(canaryBatchStatus('whatever').text, '判不了');
  assert.equal(canaryBatchLabel(['门户', '收费缴费']), '门户、收费缴费');
  assert.equal(canaryBatchLabel([]), '没有单元');
});
