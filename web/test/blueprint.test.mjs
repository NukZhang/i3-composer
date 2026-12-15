// 蓝图展示层纯函数单测（Gitee #IL2RJ5）。
// 运行：node --test web/test/blueprint.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  contractState,
  edgeKey,
  edgeLabel,
  eventDirectionText,
  kindText,
  planSummary,
  releaseHint,
  sourceLabel,
  unitStatusMeta,
} from '../src/blueprint.js';

const unit = (overrides = {}) => ({
  id: 'fee',
  name: '收费缴费',
  kind: 'pbc',
  status: 'planned',
  contract: { apis: [], events: [], unknown: true, missing: '单元还没有 AD 版本，也没有人工登记接口/事件——判不了' },
  ...overrides,
});

test('单元状态：上线只认部署事实，打了 tag 不写成已上线', () => {
  assert.deepEqual(unitStatusMeta(unit({ status: 'online' })), { text: '已上线', tone: 't-ok' });
  assert.deepEqual(unitStatusMeta(unit({ status: 'tagged' })), { text: '已打 tag · 未上线', tone: 't-warn' });
  assert.deepEqual(unitStatusMeta(unit({ status: 'planned' })), { text: '规划中', tone: 't-info' });
  assert.deepEqual(unitStatusMeta(unit({ status: 'archived' })), { text: '已归档', tone: 't-gray' });
  assert.equal(unitStatusMeta(null).text, '判不了');
});

test('类型文案与侧栏同一口径', () => {
  assert.equal(kindText('pbc'), 'PBC');
  assert.equal(kindText('agent'), 'Agent');
  assert.equal(kindText('hybrid'), 'PBC + Agent');
});

test('接口/事件三态：判不了 / 空表 / 有条目（抽自 AD 的标未确认）', () => {
  const unknown = contractState(unit());
  assert.equal(unknown.state, 'unknown');
  assert.match(unknown.text, /判不了/);

  const empty = contractState(unit({ contract: { apis: [], events: [] } }));
  assert.equal(empty.state, 'empty');
  assert.match(empty.text, /没有对外接口/);

  const mixed = contractState(unit({
    contract: {
      apis: [{ name: '列表', method: 'GET', path: '/api/fees', source: '手工登记', confirmed: true }],
      events: [{ name: '账单', topic: 'fee.bill.created', direction: 'pub', source: '抽自 AD', confirmed: false }],
    },
  }));
  assert.equal(mixed.state, 'has');
  assert.equal(mixed.tone, 't-warn');
  assert.match(mixed.text, /其中 1 条未确认/);
});

test('来源标注：抽自 AD 的一律写「未确认」，并带版本', () => {
  assert.equal(sourceLabel({ source: '手工登记', confirmed: true }), '手工登记');
  assert.equal(sourceLabel({ source: '抽自 AD', confirmed: false, adVersion: '1.0.1' }), '未确认 / 抽自 AD AD 1.0.1');
  assert.equal(sourceLabel(null), '判不了');
  assert.equal(eventDirectionText('pub'), '发布');
  assert.equal(eventDirectionText('sub'), '订阅');
});

test('排序结论：有环 / 没登记依赖判不了 / 正常给顺序', () => {
  const cyclic = planSummary({ order: [], cycles: [['a', 'b', 'a']], edges: 2 });
  assert.equal(cyclic.tone, 't-err');
  assert.match(cyclic.text, /a → b → a/);

  // 一条依赖都没登记时，order 里即便有按 ID 排的字母序也不能说成依赖顺序。
  const none = planSummary({ order: ['a', 'b'], cycles: [], edges: 0 });
  assert.equal(none.unknown, true);
  assert.match(none.text, /判不了/);

  const ok = planSummary({ order: ['fee', 'web'], cycles: [], edges: 1 });
  assert.equal(ok.tone, 't-ok');
  assert.equal(ok.text, '先发：fee → web');
});

test('编排页提示：blockers 阻止发布，缺证据只写判不了', () => {
  const blocked = releaseHint({
    known: true,
    blockers: [{ unit: 'web', text: '单元 门户 依赖 收费缴费，而 收费缴费 还没上线' }],
    order: [],
  });
  assert.equal(blocked.tone, 'err');
  assert.equal(blocked.lines.length, 1);

  const unknown = releaseHint({ known: false, blockers: [], notes: ['蓝图里还没有登记依赖'], order: [] });
  assert.equal(unknown.tone, 'warn');
  assert.equal(unknown.unknown, true);
  assert.equal(unknown.title, '发布顺序判不了');

  const ok = releaseHint({ known: true, blockers: [], order: ['fee', 'web'], notes: [] });
  assert.equal(ok.tone, 'ok');
  assert.match(ok.lines[0], /fee → web/);

  assert.equal(releaseHint(null), null);
});

test('依赖边文案与去重 key', () => {
  const rows = { fee: { id: 'fee', name: '收费缴费' }, web: { id: 'web', name: '门户' } };
  assert.equal(edgeLabel({ from: 'web', to: 'fee', via: 'GET /api/fees' }, rows), '门户（web） 调 收费缴费（fee） · 经 GET /api/fees');
  assert.equal(edgeLabel({ from: 'web', to: 'fee' }, rows), '门户（web） 调 收费缴费（fee）');
  assert.equal(edgeKey({ from: 'a', to: 'b', via: '' }), 'a|b|');
  assert.notEqual(edgeKey({ from: 'a', to: 'b', via: 'x' }), edgeKey({ from: 'a', to: 'b', via: '' }));
});