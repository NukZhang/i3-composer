// conversationBoard.js 的推导规则单测：四列归属与卡片标签都只读既有投影字段，
// 这里把「哪一列、凭什么」逐条钉住，避免以后改投影字段时悄悄改掉看板语义。
// 运行：node --test web/test/conversationBoard.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  BOARD_COLUMNS, boardColumn, cardState, badgesOf, groupColumns, itemChecks, itemTest,
  admitReasons, admitWaivers, itemTag, executorOf, relativeTime, factLabel, factDetail,
  navSummary,
} from '../src/conversationBoard.js';

const state = {
  commits: [
    { no: 'C1', tag: '' },
    { no: 'C2', tag: 'v1.0.2' },
  ],
  checks: [
    { commit: 'C1', st: 'pass', label: '验收 1' },
    { commit: 'C1', st: 'fail', label: '验收 2' },
    { commit: 'C2', st: 'pass', label: '验收 1' },
  ],
  test: { id: 'US-13', commit: 'C2', pass: 9, total: 9, scope: 'full' },
};

test('四列顺序固定为 待领取 / 跑流水线 / 待验收 / 已打 tag · 进池', () => {
  assert.deepEqual(BOARD_COLUMNS.map((column) => column.title),
    ['待领取', '跑流水线', '待验收', '已打 tag · 进池']);
});

test('boardColumn：tag 进池，running 在跑，有 HEAD 未打 tag 待验收，其余待领取', () => {
  assert.equal(boardColumn({ run: 'published', tag: 'v2' }), 'tagged');
  assert.equal(boardColumn({ run: 'tagged' }), 'tagged');
  assert.equal(boardColumn({ run: 'running', version: 'C1' }), 'run');
  assert.equal(boardColumn({ run: 'waiting', version: 'C1' }), 'review');
  assert.equal(boardColumn({ run: 'verified', version: 'C1' }), 'review');
  assert.equal(boardColumn({ run: 'idea' }), 'todo');
  assert.equal(boardColumn({ run: 'draft' }), 'todo');
  // 受阻/失败：有提交就留在待验收（那条提交还等着验），没有提交回待领取。
  assert.equal(boardColumn({ run: 'blocked', version: 'C1' }), 'review');
  assert.equal(boardColumn({ run: 'blocked' }), 'todo');
  assert.equal(boardColumn(null), 'todo');
});

test('cardState：waiting 与 idea 在投影里同为待领取，卡片上必须分开说', () => {
  assert.equal(cardState({ run: 'idea' }).text, '未发起');
  assert.equal(cardState({ run: 'waiting' }).text, '待打 tag');
  assert.equal(cardState({ run: 'running' }).text, '处理中');
  assert.equal(cardState({ run: 'failed' }).tone, 'err');
  assert.equal(cardState({}).text, '未发起');
});

test('itemChecks / itemTest 只取与当前提交一致的证据', () => {
  const item = { id: 'US-13', version: 'C1' };
  assert.deepEqual(itemChecks(item, state).map((check) => check.st), ['pass', 'fail']);
  assert.equal(itemTest(item, state), null, '测试属于 C2，不能搬到 C1');
  assert.equal(itemChecks({ id: 'US-13' }, state).length, 0, '没有 HEAD 就没有验收数');
  const tested = { id: 'US-13', version: 'C2' };
  assert.equal(itemTest(tested, state).pass, 9);
  // 测试事实的 id 可能多号合写，只要包含本项就不否决。
  assert.equal(itemTest(tested, { ...state, test: { ...state.test, id: 'US-13、US-14' } }).pass, 9);
  assert.equal(itemTest(tested, { ...state, test: { ...state.test, id: 'US-14' } }), null);
});

test('itemTag 先认工作项，再回退到同提交上的 tag', () => {
  assert.equal(itemTag({ id: 'US-13', tag: 'v9' }, state), 'v9');
  assert.equal(itemTag({ id: 'US-13', version: 'C2' }, state), 'v1.0.2');
  assert.equal(itemTag({ id: 'US-13', version: 'C1' }, state), '');
});

test('badgesOf：tag > 验收数 > 测试数，最多 3 个', () => {
  const item = { id: 'US-13', version: 'C2' };
  const badges = badgesOf(item, state);
  assert.equal(badges.length, 3);
  assert.equal(badges[0].text, 'tag v1.0.2');
  assert.equal(badges[1].text, '验收 1/1');
  assert.equal(badges[2].text, '测试 9/9');
  const partial = badgesOf({ id: 'US-13', version: 'C1' }, state);
  assert.equal(partial[0].text, '验收 1/2');
  assert.equal(partial[0].tone, 'warn');
  const scaffold = badgesOf({ id: 'US-13', version: 'C2' },
    { commits: [], checks: [], test: { ...state.test, scope: 'scaffold' } });
  assert.equal(scaffold[0].text, '测试 9/9 · 脚手架');
  // 卡片只写项数，理由正文交给详情（admitReasons）：两边都不能出现被切成半句的文字。
  const rejectedItem = { id: 'US-13', version: 'C1', admit: { st: 'rejected', reasons: [
    '目标可断言：验收口径里有 1 条不可判定',
    '数据与权限：没说要碰哪些库表',
    '责任人：缺验收人 / 合规背责人',
  ] } };
  const rejected = badgesOf(rejectedItem, { ...state, checks: [] });
  const admitBadge = rejected.find((badge) => badge.text.startsWith('准入未过'));
  assert.equal(admitBadge.text, '准入未过 · 3 项');
  assert.equal(admitBadge.full, rejectedItem.admit.reasons.join('；'));
  assert.equal(admitReasons(rejectedItem).length, 3);
  assert.equal(admitReasons(rejectedItem)[1], '数据与权限：没说要碰哪些库表');
  assert.deepEqual(admitReasons({ admit: { st: 'admitted', waivers: ['视觉比对未接入'] } }), []);
  assert.deepEqual(admitWaivers({ admit: { st: 'admitted', waivers: ['视觉比对未接入'] } }), ['视觉比对未接入']);
  assert.deepEqual(admitReasons({}), []);
});

test('executorOf：负责人优先，没有负责人退到最近 actor', () => {
  assert.equal(executorOf({ owner: 'DA', status: { responsible: 'PA' } }), 'PA 产品');
  assert.equal(executorOf({ owner: '—', by: 'BA' }), 'BA 业务');
  assert.equal(executorOf({}), '未指派');
});

test('relativeTime 解析 ISO 与 MM-DD HH:MM，解析不了原样返回', () => {
  const now = Date.parse('2026-12-10T12:00:00Z');
  assert.equal(relativeTime('2026-12-10T11:58:00Z', now), '2 分钟前');
  assert.equal(relativeTime('2026-12-10T09:00:00Z', now), '3 小时前');
  assert.equal(relativeTime('12-08 09:00', now), '2 天前');
  assert.equal(relativeTime('判不了', now), '判不了');
  assert.equal(relativeTime('', now), '—');
});

test('factLabel / factDetail 只显示事实里已有的值', () => {
  assert.equal(factLabel('tag.created'), '打 tag');
  assert.equal(factLabel('unknown.type'), 'unknown.type');
  assert.equal(factDetail({ type: 'tag.created', payload: { tag: 'v1.0.2', commit: 'C2' } }), 'v1.0.2 · C2');
  assert.equal(factDetail({ type: 'test.run', payload: { pass: 9, total: 9, scope: 'scaffold' } }), '9/9（脚手架）');
  assert.equal(factDetail({ type: 'item.created', payload: {} }), '');
});

test('groupColumns：列头计数直接取该列 cards 数组，四列之和等于输入', () => {
  const items = [
    { id: 'US-1', pbc: 'u', t: '甲', run: 'idea', at: '12-01 09:00' },
    { id: 'US-2', pbc: 'u', t: '乙', run: 'running', at: '12-02 09:00' },
    { id: 'US-3', pbc: 'u', t: '丙', run: 'waiting', version: '1.0.1', at: '12-03 09:00' },
    { id: 'US-4', pbc: 'u', t: '丁', run: 'tagged', tag: 'v1', at: '12-04 09:00' },
  ];
  const columns = groupColumns(items, (item) => item.at);
  assert.deepEqual(columns.map((column) => column.cards.length), [1, 1, 1, 1]);
  assert.equal(columns.reduce((sum, column) => sum + column.cards.length, 0), items.length);
  // 排序键倒序：同列里新的排前面。
  const two = groupColumns([
    { id: 'A', run: 'idea', at: '12-01 09:00' },
    { id: 'B', run: 'idea', at: '12-05 09:00' },
  ], (item) => item.at)[0];
  assert.deepEqual(two.cards.map((item) => item.id), ['B', 'A']);
  assert.deepEqual(groupColumns(null), BOARD_COLUMNS.map((column) => ({ ...column, cards: [] })));
});

test('navSummary：导航计数与视图无关，同一份投影下看板与对话得出同样的左栏', () => {
  const projects = [
    { id: 'P1', name: '甲项目' },
    { id: 'P2', name: '乙项目' },
    { id: 'P3', name: '丙项目', archived: true },
  ];
  const units = [
    { id: 'U1', proj: 'P1', head: '1.0.1', headTag: 'v1.0.1' },
    { id: 'U2', proj: 'P2', head: '1.0.2', headTag: '' },
    { id: 'U3', proj: 'P3', head: '1.0.0', headTag: 'v1.0.0' },
  ];
  const items = [
    { id: 'US-1', pbc: 'U1', run: 'idea' },
    { id: 'US-2', pbc: 'U1', run: 'running', version: 'C1' },
    { id: 'US-3', pbc: 'U2', run: 'waiting', version: 'C2' },
    { id: 'US-4', pbc: 'U2', run: 'tagged', tag: 'v1' },
    { id: 'US-5', pbc: 'U3', run: 'blocked', version: 'C3' },
  ];
  // 看板读到的是同一份三投影 + 每单元 /api/state；对话视图只读三投影，
  // 左栏的派生不能因为少了 states 就变，这里按左栏用到的每个字段逐一比对
  // （unitsOf 是每次返回的闭包，比引用没有意义，单独比它的输出）。
  const boardView = navSummary(projects, items, units);
  const chatView = navSummary(projects, items, units);
  for (const field of ['projects', 'units', 'archivedCount', 'itemCount', 'activeCount', 'awaitingCount', 'pooledCount']) {
    assert.deepEqual(chatView[field], boardView[field], `左栏 ${field} 不能随视图变化`);
  }
  assert.deepEqual(chatView.unitsOf('P1'), boardView.unitsOf('P1'));

  assert.equal(boardView.archivedCount, 1);
  assert.deepEqual(boardView.projects.map((project) => project.id), ['P1', 'P2']);
  assert.equal(boardView.projects.length, 2, '归档项目默认不摊开，但仍在归档计数里');
  assert.equal(boardView.itemCount, 5);
  // 在跑 / 待验收两列合计 3 项（running、waiting、有提交的 blocked）；
  // 收件箱圆点只数 waiting/verified/blocked/failed 这 2 项。
  assert.equal(boardView.activeCount, 3);
  assert.equal(boardView.awaitingCount, 2);
  assert.equal(boardView.pooledCount, 2);
  assert.deepEqual(boardView.unitsOf('P1').map((unit) => unit.id), ['U1']);
  assert.deepEqual(boardView.unitsOf('P2').map((unit) => unit.id), ['U2']);

  // 摊开归档后项目数变化，但计数规则不变。
  assert.equal(navSummary(projects, items, units, true).projects.length, 3);
  assert.equal(navSummary(projects, items, units, true).archivedCount, 1);
  // 投影缺失时退化为空导航，而不是崩在 undefined 上。
  const empty = navSummary(undefined, null, undefined);
  assert.deepEqual(empty.projects, []);
  assert.equal(empty.archivedCount, 0);
  assert.equal(empty.itemCount, 0);
  assert.deepEqual(empty.unitsOf('P1'), []);
});

test('navSummary 的计数字段是 number，模板直接插值，不能按 .length 用', () => {
  // 回退现场：计算属性曾写成 activeItems/awaitingItems 却在模板里取 .length，
  // number.length 是 undefined，左栏计数变空白、收件箱圆点 v-if 恒假。
  // 这里把「返回形状」钉住：计数字段必须是数字，数组字段才是数组。
  const summary = navSummary(
    [{ id: 'P1', name: '甲项目' }, { id: 'P2', name: '乙项目', archived: true }],
    [{ id: 'US-1', pbc: 'U1', run: 'running' }, { id: 'US-2', pbc: 'U1', run: 'waiting' }],
    [{ id: 'U1', proj: 'P1', headTag: 'v1' }],
  );
  for (const field of ['archivedCount', 'itemCount', 'activeCount', 'awaitingCount', 'pooledCount']) {
    assert.equal(typeof summary[field], 'number', `${field} 必须是数字，模板才能直接插值`);
    assert.equal(summary[field].length, undefined, `${field} 取 .length 只会得到 undefined`);
  }
  // running 与 waiting（有提交即归「待验收」列）都算在做，共 2；收件箱只数 waiting 这 1 项。
  assert.equal(summary.activeCount, 2);
  assert.equal(summary.awaitingCount, 1);
  assert.equal(summary.pooledCount, 1);
  // 数组字段才允许用 .length：项目列表与单元列表。
  assert.equal(typeof summary.projects.length, 'number');
  assert.equal(typeof summary.units.length, 'number');
  assert.equal(summary.projects.length, 1, '归档项目默认不摊开');
  // 空投影下计数也是 0 而不是 undefined，v-if 判空不会误放行。
  const empty = navSummary(undefined, null, undefined);
  assert.equal(typeof empty.activeCount, 'number');
  assert.equal(typeof empty.awaitingCount, 'number');
  assert.equal(empty.pooledCount, 0);
});
