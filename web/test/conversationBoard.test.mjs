// conversationBoard.js 的推导规则单测：四列归属与卡片标签都只读既有投影字段，
// 这里把「哪一列、凭什么」逐条钉住，避免以后改投影字段时悄悄改掉看板语义。
// 运行：node --test web/test/conversationBoard.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  BOARD_COLUMNS, boardColumn, cardState, badgesOf, itemChecks, itemTest,
  itemTag, executorOf, relativeTime, factLabel, factDetail,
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
  // 准入拒绝理由很长时截断显示，完整理由放在 full 上供 title 使用。
  const rejected = badgesOf({ id: 'US-13', version: 'C1', admit: { st: 'rejected', reasons: ['目标可断言：验收口径里有 1 条不可判定'] } }, { ...state, checks: [] });
  const admitBadge = rejected.find((badge) => badge.text.startsWith('准入未过'));
  assert.ok(admitBadge.text.length <= 23);
  assert.match(admitBadge.full, /目标可断言/);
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
