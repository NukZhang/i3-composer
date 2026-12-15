// 五步（Prepare/Clarify/Plan/Build/Verify）全链路引导、默认落点、只读返回、过期方案与运行加载派生单测（#IL29HO）。
// 运行：node --test web/test/specFlowGuidance.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  computeDefaultStep,
  deriveAdmitChecklist,
  derivePrimaryAction,
  deriveReadOnlyReturnAction,
  deriveRunningStepProgress,
  deriveStep0NextAction,
  isAIPlanStaleFromNotes,
  normalizeDeliveryStep,
  splitAdmitDataTokens,
  stepDisplayDesc,
  stepDisplayName,
} from '../src/derive.js';

test('G-01 computeDefaultStep：已通过评审的待打 tag / 已打 tag 项默认落点 STEP 5，不再被 review.md 锁死在 STEP 4', () => {
  // 待打 tag 且已有 review.md（无阻塞） -> STEP 5
  assert.equal(computeDefaultStep({
    item: { id: 'US-08', run: 'waiting' },
    waitingForTag: true,
    latestAISpec: true,
    latestAIPlan: true,
  }), 'verify');

  // 已打 tag 且已有 review.md -> STEP 5
  assert.equal(computeDefaultStep({
    item: { id: 'US-12', run: 'tagged', tag: 'v1.0.3' },
    latestAISpec: true,
    latestAIPlan: true,
  }), 'verify');

  // 活跃阻塞态优先级高于 STEP 5：评审需修改 / 自动整改中 / 评审中 / 待复审 -> STEP 4
  assert.equal(computeDefaultStep({
    item: { id: 'US-21', run: 'waiting' },
    waitingForTag: true,
    reviewNeedsRework: true,
    pendingDecisionKind: 'review_rework',
  }), 'build');

  assert.equal(computeDefaultStep({
    item: { id: 'US-22', run: 'waiting' },
    waitingForTag: true,
    reworkRunning: true,
  }), 'build');

  assert.equal(computeDefaultStep({
    item: { id: 'US-23', run: 'waiting' },
    waitingForTag: true,
    reviewStepDoing: true,
  }), 'build');

  assert.equal(computeDefaultStep({
    item: { id: 'US-24', run: 'waiting' },
    waitingForTag: true,
    pendingDecisionKind: 'review_recheck',
  }), 'build');

  // 前置阻塞态：ai_clarify -> clarify，admit -> admit，ai_plan_stale -> plan，running -> implement
  assert.equal(computeDefaultStep({
    item: { id: 'US-02', run: 'idea' },
    pendingDecisionKind: 'ai_clarify',
  }), 'clarify');

  assert.equal(computeDefaultStep({
    item: { id: 'US-01', run: 'idea' },
    needsInputs: true,
  }), 'prepare');

  assert.equal(computeDefaultStep({
    item: { id: 'US-03', run: 'idea' },
    latestAISpec: true,
    latestAIPlan: true,
    aiPlanStale: true,
  }), 'plan');

  assert.equal(computeDefaultStep({
    item: { id: 'US-04', run: 'running' },
    needsInputs: true,
  }), 'build');
});

test('D0-1 deriveStep0NextAction：准入通过后无论是否已有 spec.md/plan.md 均给出唯一清晰的下一步主按钮', () => {
  // 无 Spec -> STEP 1
  const noSpec = deriveStep0NextAction({ admitted: true, hasSpec: false, hasPlan: false });
  assert.equal(noSpec?.targetStep, 'prepare');
  assert.equal(noSpec?.label, '前往 STEP 1 生成 Spec →');

  // 待澄清 -> STEP 2
  const clarify = deriveStep0NextAction({
    admitted: true,
    hasSpec: true,
    pendingDecisionKind: 'ai_clarify',
  });
  assert.equal(clarify?.targetStep, 'clarify');
  assert.equal(clarify?.label, '前往 STEP 2 回答澄清 →');

  // 已有 Spec 无 Plan -> STEP 3 生成方案
  const noPlan = deriveStep0NextAction({ admitted: true, hasSpec: true, hasPlan: false });
  assert.equal(noPlan?.targetStep, 'plan');
  assert.equal(noPlan?.label, '前往 STEP 3 生成方案 →');

  // 已有 Spec 与 Plan 且过期 -> STEP 3 重新生成方案
  const stalePlan = deriveStep0NextAction({ admitted: true, hasSpec: true, hasPlan: true, aiPlanStale: true });
  assert.equal(stalePlan?.targetStep, 'plan');
  assert.equal(stalePlan?.label, '前往 STEP 3 重新生成方案 →');

  // 已有 Spec 与 Plan 就绪 -> STEP 3 确认方案并执行
  const planReady = deriveStep0NextAction({ admitted: true, hasSpec: true, hasPlan: true });
  assert.equal(planReady?.targetStep, 'plan');
  assert.equal(planReady?.label, '前往 STEP 3 确认方案并执行 →');

  // 锁定态或准入未通过返回 null
  assert.equal(deriveStep0NextAction({ aiSpecLocked: true, admitted: true }), null);
  assert.equal(deriveStep0NextAction({ admitted: true, needsInputs: true }), null);
});

test('D0-2 & D0-6 splitAdmitDataTokens 兼容中英文分号；admitChecklist 尊重后端 data=unknown 不伪造绿勾', () => {
  assert.deepEqual(
    splitAdmitDataTokens('fee.bill.amount; fee.bill.status；dm8.fg_01, dm8.fg_02，dm8.fg_03、dm8.fg_04\ndm8.fg_05'),
    ['fee.bill.amount', 'fee.bill.status', 'dm8.fg_01', 'dm8.fg_02', 'dm8.fg_03', 'dm8.fg_04', 'dm8.fg_05'],
  );

  const list = deriveAdmitChecklist({
    admitChecks: [
      { k: 'target', n: '目标可断言', hard: true, st: 'pass', d: '工作项写了 1 条可断言的验收口径' },
      { k: 'data', n: '数据与权限', hard: true, st: 'unknown', d: '声明了 1 项数据范围；权限开没开本系统查不到——判不了' },
      { k: 'owner', n: '责任人', hard: true, st: 'pass', d: '验收人 BA 业务 · 合规背责人 SA 系统' },
      { k: 'scope', n: '范围边界', hard: false, st: 'fail', missing: '没拆到 task' },
      { k: 'context', n: '上下文齐备', hard: false, st: 'pass', d: 'Backlog 1.0.1' },
    ],
    inputs: { accept: ['当……则……'], data: ['fee.bill.amount'], acceptBy: 'BA 业务', complyBy: 'SA 系统' },
    admitted: true,
    waivers: ['范围边界：没拆到 task'],
    backlogDoc: { key: 'backlog', ready: true, version: '1.0.1' },
  });

  const dataItem = list.find((x) => x.key === 'data');
  assert.equal(dataItem?.state, 'unknown');
  assert.match(dataItem?.detail || '', /判不了/);
  assert.equal(list.find((x) => x.key === 'target')?.state, 'pass');
  assert.equal(list.find((x) => x.key === 'scope')?.state, 'warn');
});

test('D2 isAIPlanStaleFromNotes：重澄清晚于旧 Plan 时检出过期，重新生成 Plan 或重生成 Spec 后复位', () => {
  const staleNotes = [
    { seq: 10, kind: 'ai', action: 'ai_specify', text: '# spec' },
    { seq: 11, kind: 'user', action: 'clarify_answer', text: '1. 方案A' },
    { seq: 12, kind: 'ai', action: 'ai_plan', text: '# plan v1' },
    { seq: 15, kind: 'user', action: 'clarify_answer', text: '补充：改为方案B' },
  ];
  assert.equal(isAIPlanStaleFromNotes(staleNotes), true);

  const refreshedNotes = [
    ...staleNotes,
    { seq: 18, kind: 'ai', action: 'ai_plan', text: '# plan v2' },
  ];
  assert.equal(isAIPlanStaleFromNotes(refreshedNotes), false);

  // 新一轮 ai_specify 后尚未生成 plan，不应误报旧 plan 过期
  const respecified = [
    ...staleNotes,
    { seq: 20, kind: 'ai', action: 'ai_specify', text: '# spec v2' },
  ];
  assert.equal(isAIPlanStaleFromNotes(respecified), false);
});

test('G-05 deriveReadOnlyReturnAction：Prepare~Plan 只读横幅统一返回当前活跃阶段', () => {
  assert.deepEqual(deriveReadOnlyReturnAction({ item: { run: 'running' } }), {
    action: 'step4',
    label: '查看 STEP 4 执行进度 →',
  });
  assert.deepEqual(deriveReadOnlyReturnAction({ item: { run: 'waiting' }, reviewNeedsRework: true }), {
    action: 'step4',
    label: '前往 STEP 4 整改复审 →',
  });
  assert.deepEqual(deriveReadOnlyReturnAction({ item: { run: 'waiting' }, waitingForTag: true }), {
    action: 'step5',
    label: '前往 STEP 5 验收打 tag →',
  });
  assert.deepEqual(deriveReadOnlyReturnAction({ item: { run: 'tagged', tag: 'v1.0.3' }, hasProject: true, hasUnit: true }), {
    action: 'orch',
    label: '前往项目发布编排 →',
  });
});

test('D4-2 deriveRunningStepProgress：步骤 1~4 运行时给通用进度条，第 5 步 review 时让位给专属评审加载卡', () => {
  const step3Running = deriveRunningStepProgress({
    run: 'running',
    step: 2,
    steps: [
      { k: 'artifacts', n: '生成源码', st: 'done' },
      { k: 'converge', n: '收敛', st: 'done' },
      { k: 'commit', n: '原子提交', st: 'doing', d: '正在落账提交' },
      { k: 'test', n: '真跑测试', st: 'todo' },
      { k: 'review', n: 'AI 代码评审', st: 'todo' },
      { k: 'build', n: '构建产物', st: 'todo' },
      { k: 'tag', n: '打 tag 进池', st: 'todo', human: true },
    ],
  });
  assert.ok(step3Running);
  assert.equal(step3Running.stepNumber, 3);
  assert.equal(step3Running.total, 7);
  assert.match(step3Running.title, /第 3\/7 步/);

  const reviewDoing = deriveRunningStepProgress({
    run: 'running',
    step: 4,
    steps: [
      { k: 'artifacts', n: '生成源码', st: 'done' },
      { k: 'converge', n: '收敛', st: 'done' },
      { k: 'commit', n: '原子提交', st: 'done' },
      { k: 'test', n: '真跑测试', st: 'done' },
      { k: 'review', n: 'AI 代码评审', st: 'doing' },
      { k: 'build', n: '构建产物', st: 'todo' },
      { k: 'tag', n: '打 tag 进池', st: 'todo', human: true },
    ],
  });
  assert.equal(reviewDoing, null);
});

test('G-03 derivePrimaryAction：补全已打 tag / 运行中 / Plan 就绪 / 重澄清过期的主操作', () => {
  const taggedAct = derivePrimaryAction({
    hasWorkflow: true,
    item: { id: 'US-12', run: 'tagged', tag: 'v1.0.3' },
    hasProject: true,
    hasUnit: true,
  });
  assert.deepEqual(taggedAct, { key: 'orch', label: '前往项目发布编排 →', disabled: false });

  const runningAct = derivePrimaryAction({
    hasWorkflow: true,
    item: { id: 'US-14', run: 'running' },
  });
  assert.deepEqual(runningAct, { key: 'focus_implement', label: '执行中 · 查看 STEP 4 进度', disabled: false });

  const planReadyAct = derivePrimaryAction({
    hasWorkflow: true,
    item: { id: 'US-05', run: 'idea' },
    hasPlan: true,
    canStart: true,
  });
  assert.deepEqual(planReadyAct, { key: 'run', label: '确认方案并发起执行', disabled: false });

  const stalePlanAct = derivePrimaryAction({
    hasWorkflow: true,
    item: { id: 'US-06', run: 'idea' },
    hasPlan: true,
    aiPlanStale: true,
    modelConfigured: true,
    canBacklog: true,
  });
  assert.deepEqual(stalePlanAct, { key: 'ai_plan', label: '重新生成 plan.md', disabled: false });
});

test('IL2BTA 历史账本步骤 1（k=artifacts, n=生成制品）兼容映射为「生成源码」', () => {
  const legacyStep = {
    k: 'artifacts',
    n: '生成制品',
    d: 'X 团队按变更类型产出 PRD / 原型 / AD / AT / Backlog',
    st: 'doing',
  };
  const normalized = normalizeDeliveryStep(legacyStep);
  assert.equal(normalized.k, 'artifacts');
  assert.equal(normalized.n, '生成源码');
  assert.equal(normalized.d, '按变更更新业务源码与配套工程文档');
  assert.equal(stepDisplayName(legacyStep), '生成源码');
  assert.equal(stepDisplayDesc(legacyStep), '按变更更新业务源码与配套工程文档');

  const running = deriveRunningStepProgress({
    run: 'running',
    step: 0,
    steps: [
      legacyStep,
      { k: 'converge', n: '收敛过期', st: 'todo' },
    ],
  });
  assert.ok(running);
  assert.equal(running.key, 'artifacts');
  assert.equal(running.name, '生成源码');
  assert.equal(running.title, '正在执行第 1/2 步「生成源码」…');
  assert.equal(running.subtitle, '按变更更新业务源码与配套工程文档');
});
