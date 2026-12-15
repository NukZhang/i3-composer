// BRD 评审展示层纯函数单测（Gitee #IL2RJ8）。
// 运行：node --test web/test/brdReview.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  BRD_KB_NOTICE,
  brdConfirmNeedsReason,
  brdConfirmReasonError,
  brdKnowledgeNotice,
  brdReviewCanRun,
  brdReviewHeadline,
  brdReviewScopeText,
  brdVerdictMeta,
  groupBRDReviewItems,
} from '../src/brdReview.js';

test('分级徽标：通过 / 有建议 / 有阻断项各有自己的色调，认不出的按未评审', () => {
  assert.deepEqual(brdVerdictMeta('pass'), { text: '通过', tone: 't-ok' });
  assert.deepEqual(brdVerdictMeta('suggest'), { text: '有建议', tone: 't-warn' });
  assert.deepEqual(brdVerdictMeta('block'), { text: '有阻断项', tone: 't-err' });
  assert.deepEqual(brdVerdictMeta(''), { text: '未评审', tone: 't-gray' });
});

test('条目按三类分组，认不出的类别进「其他」而不是丢掉', () => {
  const groups = groupBRDReviewItems([
    { category: 'conflict', locator: '## 4', advice: 'a' },
    { category: 'completeness', locator: '## 2', advice: 'b' },
    { category: 'completeness', locator: '## 3', advice: 'c' },
    { category: 'weird', locator: '## 5', advice: 'd' },
  ]);
  assert.deepEqual(groups.map((g) => g.label), ['完备性缺项', '与现有系统的事实冲突', '其他']);
  assert.equal(groups[0].items.length, 2);
  assert.equal(groups[2].items[0].locator, '## 5');
  assert.deepEqual(groupBRDReviewItems([]), []);
  assert.deepEqual(groupBRDReviewItems(null), []);
});

test('结论抬头：已评审的版本说清结论与条目数，未评审就说未评审', () => {
  const none = brdReviewHeadline({ review: null, stale: false, current: 'v0.2' });
  assert.equal(none.text, '这一版还没有评审');
  assert.equal(none.tone, 't-gray');

  const reviewed = brdReviewHeadline({
    review: { v: 'v0.2', verdict: 'block', items: [{}, {}] }, stale: false, current: 'v0.2',
  });
  assert.equal(reviewed.text, '已评审 v0.2：有阻断项（2 条意见）');
  assert.equal(reviewed.tone, 't-err');
  assert.equal(reviewed.stale, false);
});

test('失效提示只读服务端的 stale：旧版的结论原样展示，但写明需重评、当前是哪一版', () => {
  const stale = brdReviewHeadline({
    review: { v: 'v0.1', verdict: 'pass', items: [] }, stale: true, current: 'v0.2',
  });
  assert.equal(stale.stale, true);
  assert.match(stale.text, /需重评：上次评审的是 v0\.1，当前最新版本是 v0\.2/);
  assert.equal(stale.verdictText, '通过');
});

test('知识库口径：没接就写「未接知识库，未做跨系统比对」，不假装比过', () => {
  const off = brdKnowledgeNotice({ knowledgeBase: false, knowledgeNote: '' });
  assert.equal(off.integrated, false);
  assert.equal(off.text, BRD_KB_NOTICE);
  assert.match(off.text, /未做跨系统比对/);
  // 服务端给了完整说明就原样用，但仍然必须包含「未做跨系统比对」。
  const noted = brdKnowledgeNotice({ knowledgeBase: false, knowledgeNote: 'WorkBuddy 知识库未接入，本轮只做文档内检查；未做跨系统比对。' });
  assert.match(noted.text, /未做跨系统比对/);
  // 声称接了但说明里没这句，按没接处理：宁可说没做，不跟着错写。
  const lying = brdKnowledgeNotice({ knowledgeBase: false, knowledgeNote: '已比对全部系统' });
  assert.equal(lying.text, BRD_KB_NOTICE);
  const on = brdKnowledgeNotice({ knowledgeBase: true, knowledgeNote: '已比对 3 个系统' });
  assert.equal(on.integrated, true);
  assert.equal(on.text, '已比对 3 个系统');
});

test('评审范围翻成人话：没接知识库时写明只做了文档内与仓库文档比对', () => {
  assert.match(brdReviewScopeText('document+repo'), /文档内完备性检查 \+ 仓库内已有 AD\/Backlog 口径比对（未做跨系统比对）/);
  assert.match(brdReviewScopeText('document+repo+kb'), /知识库跨系统比对/);
  assert.equal(brdReviewScopeText(''), '');
});

test('有阻断项才要求确认理由；未评审/通过/有建议都不拦，失效的评审也不拦', () => {
  assert.equal(brdConfirmNeedsReason(null), false);
  assert.equal(brdConfirmNeedsReason({ verdict: 'pass' }), false);
  assert.equal(brdConfirmNeedsReason({ verdict: 'suggest' }), false);
  assert.equal(brdConfirmNeedsReason({ verdict: 'block' }), true);
  assert.equal(brdConfirmNeedsReason({ verdict: 'block', stale: true }), false);
});

test('确认理由校验与服务端同句：需要理由而空着就拦，超 1000 字也拦', () => {
  const block = { verdict: 'block' };
  assert.match(brdConfirmReasonError(block, ''), /请填写确认理由/);
  assert.match(brdConfirmReasonError(block, '   '), /请填写确认理由/);
  assert.equal(brdConfirmReasonError(block, '阻断项已与业务确认'), '');
  assert.match(brdConfirmReasonError(block, '理'.repeat(1001)), /不能超过 1000 字/);
  assert.equal(brdConfirmReasonError({ verdict: 'pass' }, ''), '');
});

test('只有当前最新、未改动、正文非空且没在跑的时候才能发起评审', () => {
  const base = { canEdit: true, dirty: false, running: false, version: 'v0.2', current: 'v0.2', hasText: true };
  assert.equal(brdReviewCanRun(base), true);
  assert.equal(brdReviewCanRun({ ...base, version: 'v0.1' }), false);
  assert.equal(brdReviewCanRun({ ...base, dirty: true }), false);
  assert.equal(brdReviewCanRun({ ...base, running: true }), false);
  assert.equal(brdReviewCanRun({ ...base, hasText: false }), false);
  assert.equal(brdReviewCanRun({ ...base, canEdit: false }), false);
});
