// STEP 5（Verify & Tag 验收交付闸）状态、门禁拦截与按钮视觉层级派生单测（#IL28FD / #IL29HO）。
// 运行：node --test web/test/step5Gate.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { deriveStep5Gate, isWaitingForTag } from '../src/derive.js';

test('已打 tag / 已发布态：与 STEP 4 对齐主次层级（主=发布编排，次=验证页，辅=需求池）', () => {
  const tagged = deriveStep5Gate({
    item: { id: 'US-01', tag: 'v1.0.3', run: 'tagged' },
    waitingForTag: false,
    hasUnit: true,
    hasProject: true,
  });
  assert.equal(tagged.phase, 'tagged');
  assert.equal(tagged.showOrch, true);
  assert.equal(tagged.orchLabel, '前往项目发布编排 →');
  assert.equal(tagged.orchTone, 'primary');
  assert.equal(tagged.verifyLabel, '前往验证页 →');
  assert.equal(tagged.verifyTone, 'secondary');
  assert.equal(tagged.showProjects, true);
  assert.equal(tagged.projectsLabel, '回到需求池继续下一条');
  assert.equal(tagged.projectsTone, 'aux');
  assert.equal(tagged.showBackToImplement, false);

  // 无项目关联时，验证页顺位为主 CTA
  const published = deriveStep5Gate({
    item: { id: 'US-02', version: '1.0.4', run: 'published' },
    waitingForTag: false,
    hasUnit: true,
    hasProject: false,
  });
  assert.equal(published.phase, 'tagged');
  assert.equal(published.showOrch, false);
  assert.equal(published.verifyTone, 'primary');
  assert.equal(published.showProjects, true);
});

test('待验收打 tag 态：正常放行使用主色 CTA；AI 评审需修改让位；整改中/评审中/待复审拦截打 tag 主按钮', () => {
  const ready = deriveStep5Gate({
    item: { id: 'US-03', run: 'waiting' },
    waitingForTag: true,
    reviewNeedsRework: false,
    hasUnit: true,
    hasProject: true,
  });
  assert.equal(ready.phase, 'ready');
  assert.equal(ready.gateBlock, null);
  assert.equal(ready.tagIntercepted, false);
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
  assert.equal(reworkBlocked.gateBlock?.kind, 'review_rework');
  assert.equal(reworkBlocked.verifyTone, 'secondary');

  // reworkRunning：完全拦截打 tag 主按钮，门禁条给出唯一返回 STEP 4 主按钮
  const rwRunning = deriveStep5Gate({
    item: { id: 'US-04B', run: 'waiting' },
    waitingForTag: true,
    reworkRunning: true,
    hasUnit: true,
    hasProject: true,
  });
  assert.equal(rwRunning.phase, 'ready');
  assert.equal(rwRunning.tagIntercepted, true);
  assert.equal(rwRunning.verifyTone, 'none');
  assert.equal(rwRunning.gateBlock?.kind, 'rework_running');
  assert.equal(rwRunning.gateBlock?.backStep, 'build');
  assert.equal(rwRunning.showBackToImplement, false);

  // reviewStepDoing：完全拦截打 tag 主按钮
  const revDoing = deriveStep5Gate({
    item: { id: 'US-04C', run: 'waiting' },
    waitingForTag: true,
    reviewStepDoing: true,
    hasUnit: true,
  });
  assert.equal(revDoing.tagIntercepted, true);
  assert.equal(revDoing.verifyTone, 'none');
  assert.equal(revDoing.gateBlock?.kind, 'review_running');
  assert.equal(revDoing.showBackToImplement, false);

  // review_recheck：拦截打 tag 主按钮，主按钮让给「返回 STEP 4 执行复审 →」，验证页降为辅助入口
  const recheck = deriveStep5Gate({
    item: { id: 'US-04D', run: 'waiting' },
    waitingForTag: true,
    pendingDecisionKind: 'review_recheck',
    hasUnit: true,
  });
  assert.equal(recheck.tagIntercepted, true);
  assert.equal(recheck.gateBlock?.kind, 'review_recheck');
  assert.match(recheck.gateBlock?.backLabel, /复审/);
  assert.equal(recheck.verifyTone, 'aux');
  assert.equal(recheck.showBackToImplement, false);
});

test('未进入 STEP 5（pending）：按实际阻塞阶段分流主按钮，并与 reviewBlockedBeforeBuild 去重', () => {
  // 1) 卡在 STEP 1 准入（Prepare）
  const blockedAdmit = deriveStep5Gate({
    item: { id: 'US-05A', run: 'idea' },
    needsInputs: true,
    hasUnit: true,
  });
  assert.equal(blockedAdmit.phase, 'pending');
  assert.equal(blockedAdmit.showBackToImplement, true);
  assert.equal(blockedAdmit.backTargetStep, 'prepare');
  assert.equal(blockedAdmit.backToImplementTone, 'primary');
  assert.match(blockedAdmit.backToImplementLabel, /STEP 1/);

  // 2) 卡在 STEP 2 待澄清
  const blockedClarify = deriveStep5Gate({
    item: { id: 'US-05B', run: 'idea' },
    pendingDecisionKind: 'ai_clarify',
    hasSpec: true,
    hasUnit: true,
  });
  assert.equal(blockedClarify.backTargetStep, 'clarify');
  assert.match(blockedClarify.backToImplementLabel, /STEP 2/);

  // 3) 卡在 STEP 1 未生成 Spec
  const blockedSpec = deriveStep5Gate({
    item: { id: 'US-05C', run: 'idea' },
    hasSpec: false,
    hasUnit: true,
  });
  assert.equal(blockedSpec.backTargetStep, 'prepare');
  assert.match(blockedSpec.backToImplementLabel, /STEP 1/);

  // 4) 卡在 STEP 3 方案就绪待启动
  const blockedPlan = deriveStep5Gate({
    item: { id: 'US-05D', run: 'idea' },
    hasSpec: true,
    hasPlan: true,
    hasUnit: true,
  });
  assert.equal(blockedPlan.backTargetStep, 'plan');
  assert.match(blockedPlan.backToImplementLabel, /STEP 3/);

  // 5) 正在 STEP 4 运行中
  const running = deriveStep5Gate({
    item: { id: 'US-05E', run: 'running' },
    hasUnit: true,
  });
  assert.equal(running.backTargetStep, 'build');
  assert.match(running.backToImplementLabel, /STEP 4/);
  assert.equal(running.verifyTone, 'aux');

  // 6) reviewBlockedBeforeBuild：仅由 gateBlock 展示唯一「返回 STEP 4」按钮，底部 showBackToImplement=false 彻底去重
  const blockedReview = deriveStep5Gate({
    item: { id: 'US-05F', run: 'blocked' },
    reviewBlockedBeforeBuild: true,
    hasUnit: true,
  });
  assert.equal(blockedReview.phase, 'pending');
  assert.equal(blockedReview.gateBlock?.kind, 'review_blocked');
  assert.equal(blockedReview.showBackToImplement, false);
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
