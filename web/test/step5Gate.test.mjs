// STEP 5（Verify & Tag 验收交付闸）状态与按钮视觉层级派生单测（#IL28FD）。
// 运行：node --test web/test/step5Gate.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { deriveStep5Gate, isWaitingForTag } from '../src/derive.js';

test('已打 tag / 已发布态：前往验证页升级为主色 CTA，项目存在时旁置发布编排次级高亮', () => {
  const tagged = deriveStep5Gate({
    item: { id: 'US-01', tag: 'v1.0.3', run: 'tagged' },
    waitingForTag: false,
    hasUnit: true,
    hasProject: true,
  });
  assert.equal(tagged.phase, 'tagged');
  assert.equal(tagged.verifyLabel, '前往验证页 →');
  assert.equal(tagged.verifyTone, 'primary');
  assert.equal(tagged.showOrch, true);
  assert.equal(tagged.orchLabel, '前往项目发布编排 →');
  assert.equal(tagged.orchTone, 'secondary');
  assert.equal(tagged.showBackToImplement, false);

  const published = deriveStep5Gate({
    item: { id: 'US-02', version: '1.0.4', run: 'published' },
    waitingForTag: false,
    hasUnit: true,
    hasProject: false,
  });
  assert.equal(published.phase, 'tagged');
  assert.equal(published.verifyTone, 'primary');
  assert.equal(published.showOrch, false);
});

test('待验收打 tag 态：正常放行使用主色 CTA，AI 评审需修改时退为品牌描边次高亮避免与整改主按钮冲突', () => {
  const ready = deriveStep5Gate({
    item: { id: 'US-03', run: 'waiting' },
    waitingForTag: true,
    reviewNeedsRework: false,
    hasUnit: true,
    hasProject: true,
  });
  assert.equal(ready.phase, 'ready');
  assert.equal(ready.verifyLabel, '前往验证页验收并打 tag →');
  assert.equal(ready.verifyTone, 'primary');
  assert.equal(ready.showOrch, false);
  assert.equal(ready.showBackToImplement, false);

  const reworkBlocked = deriveStep5Gate({
    item: { id: 'US-04', run: 'verified' },
    waitingForTag: false,
    reviewNeedsRework: true,
    hasUnit: true,
    hasProject: true,
  });
  assert.equal(reworkBlocked.phase, 'ready');
  assert.equal(reworkBlocked.verifyLabel, '前往验证页验收并打 tag →');
  assert.equal(reworkBlocked.verifyTone, 'secondary');
  assert.equal(reworkBlocked.showOrch, false);
});

test('未进入 STEP 5 / 等待态：提供返回 STEP 4 弱高亮引导，前往验证页保持低干扰辅助态', () => {
  const pending = deriveStep5Gate({
    item: { id: 'US-05', run: 'running' },
    waitingForTag: false,
    hasUnit: true,
    hasProject: true,
  });
  assert.equal(pending.phase, 'pending');
  assert.equal(pending.showBackToImplement, true);
  assert.equal(pending.backToImplementLabel, '返回 STEP 4 查看执行与评审进度');
  assert.equal(pending.backToImplementTone, 'secondary');
  assert.equal(pending.verifyLabel, '前往验证页');
  assert.equal(pending.verifyTone, 'aux');
  assert.equal(pending.showOrch, false);
});

test('isWaitingForTag 对齐 7 步新顺序（review=4, build=5, tag=6）并拦截评审打回跳过构建态', () => {
  const passedItem = {
    id: 'US-20',
    kind: 'Story',
    run: 'waiting',
    step: 6,
    steps: [
      { k: 'artifacts', st: 'done' },
      { k: 'converge', st: 'done' },
      { k: 'commit', st: 'done' },
      { k: 'test', st: 'done' },
      { k: 'review', st: 'done' },
      { k: 'build', st: 'done' },
      { k: 'tag', st: 'todo', human: true },
    ],
  };
  assert.equal(isWaitingForTag(passedItem), true);

  const legacySkippedItem = {
    ...passedItem,
    steps: passedItem.steps.map((s) => (s.k === 'review' ? { ...s, st: 'skipped' } : s)),
  };
  assert.equal(isWaitingForTag(legacySkippedItem), true);

  // Fail-Fast 评审打回跳过构建：run=blocked, review=blocked, build=todo，绝不能判为 waitingForTag。
  const failFastBlockedItem = {
    id: 'US-21',
    kind: 'Story',
    run: 'blocked',
    step: 4,
    steps: [
      { k: 'artifacts', st: 'done' },
      { k: 'converge', st: 'done' },
      { k: 'commit', st: 'done' },
      { k: 'test', st: 'done' },
      { k: 'review', st: 'blocked' },
      { k: 'build', st: 'todo' },
      { k: 'tag', st: 'todo', human: true },
    ],
  };
  assert.equal(isWaitingForTag(failFastBlockedItem), false);
});
