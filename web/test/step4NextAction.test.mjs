// STEP 4（Implement 测试与评审）评审通过/完成后的全态下一步引导派生单测（#IL29EY）。
// 运行：node --test web/test/step4NextAction.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { deriveStep4NextAction } from '../src/derive.js';

function makeSteps(overrides = {}) {
  const base = [
    { k: 'artifacts', st: 'done' },
    { k: 'converge', st: 'done' },
    { k: 'commit', st: 'done' },
    { k: 'test', st: 'done' },
    { k: 'review', st: 'done' },
    { k: 'build', st: 'done' },
    { k: 'tag', st: 'todo', human: true },
  ];
  return base.map((step) => (overrides[step.k] ? { ...step, ...overrides[step.k] } : step));
}

test('tagged_passed：US-12 已固化 Tag 且评审通过，给出发布编排主 CTA 与验证/STEP 5/需求池次辅动作', () => {
  const res = deriveStep4NextAction({
    item: {
      id: 'US-12',
      run: 'tagged',
      tag: 'v1.0.3',
      version: '1.0.3',
      steps: makeSteps({ tag: { st: 'done' } }),
    },
    reviewVerdict: 'pass',
    hasUnit: true,
    hasProject: true,
  });

  assert.ok(res);
  assert.equal(res.kind, 'tagged_passed');
  assert.equal(res.tone, 'ok');
  assert.equal(
    res.message,
    'AI 代码评审与测试均已通过，当前提交 1.0.3 已包含在版本 v1.0.3 中，可前往项目发布编排纳入批次发布，或回到需求池推进下一条。',
  );
  assert.deepEqual(res.actions, [
    { key: 'orch', label: '前往项目发布编排 →', tone: 'primary' },
    { key: 'verify', label: '前往验证页 →', tone: 'secondary' },
    { key: 'step5', label: '查看 STEP 5 交付闸', tone: 'aux' },
    { key: 'projects', label: '回到需求池继续下一条', tone: 'aux' },
  ]);

  // 缺少 item.version 时回退 latestCommitNo；缺少 reviewVerdict 但 review 步为 done 时同样生效。
  const fallbackRes = deriveStep4NextAction({
    item: {
      id: 'US-12B',
      run: 'published',
      tag: 'v1.0.4',
      steps: makeSteps({ tag: { st: 'done' } }),
    },
    latestCommitNo: '1.0.4',
    hasUnit: true,
    hasProject: false,
  });
  assert.ok(fallbackRes);
  assert.equal(fallbackRes.kind, 'tagged_passed');
  assert.match(fallbackRes.message, /当前提交 1\.0\.4 已包含在版本 v1\.0\.4 中/);
  assert.deepEqual(fallbackRes.actions, [
    { key: 'verify', label: '前往验证页 →', tone: 'primary' },
    { key: 'step5', label: '查看 STEP 5 交付闸', tone: 'aux' },
    { key: 'projects', label: '回到需求池继续下一条', tone: 'aux' },
  ]);
});

test('ready_for_tag：US-08 评审通过且构建完成待打 tag，给出 STEP 5 主 CTA 与直达验证页次高亮', () => {
  const res = deriveStep4NextAction({
    item: {
      id: 'US-08',
      run: 'waiting',
      step: 6,
      steps: makeSteps(),
    },
    waitingForTag: true,
    reviewVerdict: 'pass',
    hasUnit: true,
    hasProject: true,
  });

  assert.ok(res);
  assert.equal(res.kind, 'ready_for_tag');
  assert.equal(res.tone, 'ok');
  assert.equal(
    res.message,
    '测试、AI 代码评审与构建产物均已通过，下一步请前往 STEP 5 验收并打 tag 进发布池。',
  );
  assert.deepEqual(res.actions, [
    { key: 'step5', label: '前往 STEP 5 验收打 tag →', tone: 'primary' },
    { key: 'verify', label: '直接去验证页 →', tone: 'secondary' },
  ]);

  // run === 'verified' 同样进入 ready_for_tag。
  const verifiedRes = deriveStep4NextAction({
    item: { id: 'US-09', run: 'verified', steps: makeSteps() },
    waitingForTag: false,
    reviewVerdict: 'pass',
    hasUnit: false,
  });
  assert.ok(verifiedRes);
  assert.equal(verifiedRes.kind, 'ready_for_tag');
  assert.deepEqual(verifiedRes.actions, [
    { key: 'step5', label: '前往 STEP 5 验收打 tag →', tone: 'primary' },
  ]);
});

test('building_after_review：AI 代码评审已通过且第 6/7 步构建产物执行中，展示蓝色进行中提示条', () => {
  const res = deriveStep4NextAction({
    item: {
      id: 'US-14',
      run: 'running',
      step: 5,
      steps: makeSteps({ build: { st: 'doing' } }),
    },
    reviewVerdict: 'pass',
    hasUnit: true,
    hasProject: true,
  });

  assert.ok(res);
  assert.equal(res.kind, 'building_after_review');
  assert.equal(res.tone, 'info');
  assert.equal(
    res.message,
    'AI 代码评审已通过，正在执行第 6/7 步「构建产物」，完成后将自动开放验收打 tag…',
  );
  assert.deepEqual(res.actions, []);
});

test('needs_verification：AI 评审返回待人工复核且未阻塞未打 tag，展示琥珀色引导条与验收/整改双按钮', () => {
  const res = deriveStep4NextAction({
    item: {
      id: 'US-15',
      run: 'waiting',
      step: 6,
      steps: makeSteps(),
    },
    waitingForTag: true,
    reviewVerdict: 'needs_verification',
    hasUnit: true,
    hasProject: true,
    canAIRework: true,
    canHandBackRework: true,
  });

  assert.ok(res);
  assert.equal(res.kind, 'needs_verification');
  assert.equal(res.tone, 'warn');
  assert.equal(
    res.message,
    'AI 代码评审存在待人工复核项，请结合下方报告决定继续验收或交回整改。',
  );
  assert.deepEqual(res.actions, [
    { key: 'step5', label: '前往 STEP 5 人工验收 →', tone: 'primary' },
    { key: 'ai_rework', label: '交回 AI 整改', tone: 'secondary' },
  ]);

  // 未配置 AI 自动整改权限但允许人工打回时，退回到交回研发整改入口。
  const manualRes = deriveStep4NextAction({
    item: { id: 'US-16', run: 'waiting', step: 6, steps: makeSteps() },
    waitingForTag: true,
    reviewVerdict: 'needs_verification',
    canAIRework: false,
    canHandBackRework: true,
  });
  assert.ok(manualRes);
  assert.equal(manualRes.kind, 'needs_verification');
  assert.deepEqual(manualRes.actions, [
    { key: 'step5', label: '前往 STEP 5 人工验收 →', tone: 'primary' },
    { key: 'hand_back_rework', label: '交回研发整改', tone: 'secondary' },
  ]);
});

test('rework_pending / changes_requested / 执行中阻塞态返回 null，不与原有整改卡片重复渲染', () => {
  const reworkPending = deriveStep4NextAction({
    item: { id: 'US-20', run: 'waiting', step: 6, steps: makeSteps() },
    waitingForTag: true,
    reviewVerdict: 'pass',
    pendingDecisionKind: 'rework_pending',
    hasUnit: true,
    hasProject: true,
  });
  assert.equal(reworkPending, null);

  const changesRequested = deriveStep4NextAction({
    item: { id: 'US-21', run: 'waiting', step: 6, steps: makeSteps({ review: { st: 'blocked' } }) },
    waitingForTag: true,
    reviewVerdict: 'changes_requested',
    hasUnit: true,
    hasProject: true,
  });
  assert.equal(changesRequested, null);

  const reworkRunning = deriveStep4NextAction({
    item: { id: 'US-22', run: 'running', step: 5, steps: makeSteps({ build: { st: 'doing' } }) },
    reviewVerdict: 'pass',
    reworkRunning: true,
  });
  assert.equal(reworkRunning, null);

  const reviewRunning = deriveStep4NextAction({
    item: { id: 'US-23', run: 'running', step: 4, steps: makeSteps({ review: { st: 'doing' }, build: { st: 'todo' } }) },
    reviewRunning: true,
  });
  assert.equal(reviewRunning, null);

  const reviewRecheck = deriveStep4NextAction({
    item: { id: 'US-24', run: 'waiting', step: 6, steps: makeSteps() },
    waitingForTag: true,
    reviewVerdict: 'pass',
    pendingDecisionKind: 'review_recheck',
  });
  assert.equal(reviewRecheck, null);

  const blockedItem = deriveStep4NextAction({
    item: { id: 'US-25', run: 'blocked', step: 4, steps: makeSteps({ review: { st: 'blocked' }, build: { st: 'todo' } }) },
    reviewVerdict: 'changes_requested',
  });
  assert.equal(blockedItem, null);

  // 未运行过 AI 评审的历史已打 tag 项（review=skipped 且无 verdict）返回 tagged_legacy：不伪造「AI 评审已通过」，仍给发布编排主引导（#IL29HO）。
  const legacySkippedTagged = deriveStep4NextAction({
    item: {
      id: 'US-26',
      run: 'tagged',
      tag: 'v1.0.1',
      version: '1.0.1',
      steps: makeSteps({ review: { st: 'skipped' }, tag: { st: 'done' } }),
    },
    reviewVerdict: '',
    hasUnit: true,
    hasProject: true,
  });
  assert.ok(legacySkippedTagged);
  assert.equal(legacySkippedTagged.kind, 'tagged_legacy');
  assert.doesNotMatch(legacySkippedTagged.message, /AI 代码评审与测试均已通过/);
  assert.match(legacySkippedTagged.message, /未执行 AI 代码评审/);
  assert.equal(legacySkippedTagged.actions[0].key, 'orch');
  assert.equal(legacySkippedTagged.actions[0].tone, 'primary');

  // 历史评审结论为 unknown（判不了）的已打 tag 项同样兼容，诚实提示「判不了」并给发布编排主引导。
  const legacyUnknownTagged = deriveStep4NextAction({
    item: {
      id: 'US-27',
      run: 'tagged',
      tag: 'v1.0.2',
      steps: makeSteps({ review: { st: 'done' }, tag: { st: 'done' } }),
    },
    reviewVerdict: 'unknown',
    hasUnit: true,
    hasProject: true,
  });
  assert.ok(legacyUnknownTagged);
  assert.equal(legacyUnknownTagged.kind, 'tagged_legacy');
  assert.match(legacyUnknownTagged.message, /判不了/);
  assert.equal(legacyUnknownTagged.actions[0].key, 'orch');
  assert.equal(legacyUnknownTagged.actions[0].tone, 'primary');

  // 未打 tag 且评审结论为 unknown（判不了）时，归入人工核对引导而非静默断档。
  const untaggedUnknown = deriveStep4NextAction({
    item: { id: 'US-28', run: 'waiting', step: 6, steps: makeSteps() },
    waitingForTag: true,
    reviewVerdict: 'unknown',
    canAIRework: true,
  });
  assert.ok(untaggedUnknown);
  assert.equal(untaggedUnknown.kind, 'needs_verification');
  assert.equal(untaggedUnknown.tone, 'warn');
  assert.match(untaggedUnknown.message, /判不了/);
  assert.equal(untaggedUnknown.actions[0].key, 'step5');
});
