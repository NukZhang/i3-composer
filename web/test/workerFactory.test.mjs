// Agent 工厂前端（#IL2BY8）：7 名平台员工元数据/排序、阶段映射、Token 格式化、
// 活跃任务合并、配置表单归一化及 WorkerConfigModal 防挤压回归单测。
// 运行：node --test web/test/workerFactory.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { WORKER_NAME } from '../src/derive.js';
import {
  DEFAULT_MAX_CONCURRENCY,
  DEFAULT_MAX_REWORK_ROUNDS,
  DEFAULT_REVIEW_STRICTNESS,
  MAX_SYSTEM_PROMPT_EXTRA,
  PLATFORM_WORKER_META,
  PLATFORM_WORKER_ORDER,
  REVIEW_STRICTNESS_OPTIONS,
  WORKER_ACTIVITY_SSE_TYPES,
  activeCountOfWorker,
  activeTasksOfWorker,
  clampMaxReworkRounds,
  clampWorkerConcurrency,
  createWorkerConfigForm,
  effectiveWorkerModel,
  formatDurationMs,
  formatElapsedDuration,
  formatTokenCount,
  formatWorkerStage,
  formatWorkerStats,
  getPlatformWorkerMeta,
  isWorkerActivityEvent,
  isWorkerApiUnsupportedError,
  mergeWorkerActivity,
  normalizeReviewStrictness,
  normalizeWorkerConfigPayload,
  normalizeWorkerHistoryRecord,
  resolveStageWorkerAttribution,
  reviewStrictnessMeta,
  sortPlatformWorkers,
  workerStageTone,
  workerStatusMeta,
} from '../src/workerFactory.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('7 名平台员工固定顺序、精准职责元数据与 derive.js 姓名映射一致', () => {
  assert.deepEqual(PLATFORM_WORKER_ORDER, ['x-ba', 'x-ui', 'x-architect', 'x-fe', 'x-reviewer', 'x-qa', 'x-ops']);
  assert.equal(Object.keys(PLATFORM_WORKER_META).length, 7);

  assert.equal(WORKER_NAME['x-reviewer'], 'X-代码评审官');
  assert.equal(WORKER_NAME['x-ui'], 'X-原型工程师');
  assert.equal(WORKER_NAME['x-architect'], 'X-系统架构师');
  assert.equal(WORKER_NAME['x-ba'], 'X-业务分析工程师');
  assert.equal(WORKER_NAME['x-fe'], 'X-全栈工程师');
  assert.equal(WORKER_NAME['x-qa'], 'X-测试工程师');
  assert.equal(WORKER_NAME['x-ops'], 'X-运维工程师');

  assert.equal(getPlatformWorkerMeta('x-ba')?.duty, '需求规格与澄清 · Specify / Clarify / Backlog');
  assert.equal(getPlatformWorkerMeta('x-ui')?.duty, '页面与交互原型 · HTML 原型与样式规范');
  assert.equal(getPlatformWorkerMeta('x-architect')?.duty, 'PBC / DDD 架构设计 · AD 契约推导');
  assert.equal(getPlatformWorkerMeta('x-fe')?.duty, '方案与编码实现 · Plan / 生成源码 / 自动修复 / 解冲突');
  assert.equal(getPlatformWorkerMeta('x-reviewer')?.duty, '独立代码评审 · 架构合规与数据持久化红线把关');
  assert.equal(getPlatformWorkerMeta('x-qa')?.duty, '测试与验收验证 · BDD / 单测执行 / 验证页预审');
  assert.equal(getPlatformWorkerMeta('x-ops')?.duty, '构建合并与部署 · 产物构建 / Worktree PR 合入 / SIT 发布');
  assert.equal(getPlatformWorkerMeta('unknown-id'), null);
});

test('sortPlatformWorkers：按固定 7 人顺序排序且不修改原数组，未知员工排在末尾保序', () => {
  const input = [
    { id: 'x-ops' },
    { id: 'x-custom-b' },
    { id: 'x-qa' },
    { id: 'x-reviewer' },
    { id: 'x-fe' },
    { id: 'x-architect' },
    { id: 'x-custom-a' },
    { id: 'x-ui' },
    { id: 'x-ba' },
  ];
  const snapshot = input.map((x) => x.id);
  const sorted = sortPlatformWorkers(input);

  assert.deepEqual(
    sorted.map((x) => x.id),
    ['x-ba', 'x-ui', 'x-architect', 'x-fe', 'x-reviewer', 'x-qa', 'x-ops', 'x-custom-b', 'x-custom-a'],
  );
  // 确认未原地修改输入数组
  assert.deepEqual(input.map((x) => x.id), snapshot);
  assert.deepEqual(sortPlatformWorkers(null), []);
});

test('formatWorkerStage 与 workerStageTone：完整覆盖全部 12 类执行阶段与降级语义', () => {
  const cases = [
    ['specify', '需求规格'],
    ['clarify', '业务澄清'],
    ['plan', '方案规划'],
    ['codegen', '编码实现'],
    ['ai_rework', 'AI 自动修复'],
    ['ai_review', 'AI 代码评审'],
    ['test', '测试执行'],
    ['verify_ai', '验收预审'],
    ['build', '产物构建'],
    ['merge_queue', '合入队列'],
    ['deploy', '环境发布'],
    ['manual', '手动派发'],
  ];
  for (const [stage, expected] of cases) {
    assert.equal(formatWorkerStage(stage), expected, `stage=${stage}`);
    assert.match(workerStageTone(stage), /^t-(info|warn|purple|accent|ok|gray)$/);
  }
  // 大小写兼容、空值与未知阶段降级
  assert.equal(formatWorkerStage('AI_REWORK'), 'AI 自动修复');
  assert.equal(formatWorkerStage(''), '执行中');
  assert.equal(formatWorkerStage('custom_stage'), 'custom_stage');
});

test('formatTokenCount、formatWorkerStats 与 formatElapsedDuration：友好格式化数值与耗时', () => {
  assert.equal(formatTokenCount(0), '0');
  assert.equal(formatTokenCount(-10), '0');
  assert.equal(formatTokenCount(null), '0');
  assert.equal(formatTokenCount(512), '512');
  assert.equal(formatTokenCount(12500), '12.5k');
  assert.equal(formatTokenCount(84200), '84.2k');
  assert.equal(formatTokenCount(999950), '1.0M');
  assert.equal(formatTokenCount(1200000), '1.2M');

  assert.equal(formatWorkerStats(null), null);
  assert.equal(formatWorkerStats({ totalRuns: 0, successRuns: 0, totalTokens: 0 }), null);
  const stats = formatWorkerStats({
    totalRuns: 5,
    successRuns: 4,
    failedRuns: 1,
    totalTokens: 84200,
    lastRunAt: '2026-12-12T10:01:00Z',
  });
  assert.equal(stats.successRate, 80);
  assert.equal(stats.summary, '调用 5 次 · 成功率 80% · 84.2k tok');

  const now = Date.parse('2026-12-12T10:05:30Z');
  assert.equal(formatElapsedDuration('2026-12-12T10:05:12Z', now), '18s');
  assert.equal(formatElapsedDuration('2026-12-12T10:02:15Z', now), '3m 15s');
  assert.equal(formatElapsedDuration('2026-12-12T08:50:30Z', now), '1h 15m');
  assert.equal(formatElapsedDuration('invalid', now), '');
});

test('normalizeWorkerConfigPayload 与边界辅助函数：并发 1~10、修复轮次 1~5、严格度枚举与提示词截断', () => {
  assert.equal(DEFAULT_MAX_CONCURRENCY, 3);
  assert.equal(DEFAULT_MAX_REWORK_ROUNDS, 3);
  assert.equal(DEFAULT_REVIEW_STRICTNESS, 'standard');
  assert.equal(REVIEW_STRICTNESS_OPTIONS.length, 3);

  assert.equal(clampWorkerConcurrency(0), 1);
  assert.equal(clampWorkerConcurrency(99), 10);
  assert.equal(clampWorkerConcurrency(6), 6);
  assert.equal(clampWorkerConcurrency('abc'), 3);

  assert.equal(clampMaxReworkRounds(0), 1);
  assert.equal(clampMaxReworkRounds(9), 5);
  assert.equal(clampMaxReworkRounds(4), 4);
  assert.equal(clampMaxReworkRounds(undefined), 3);

  assert.equal(normalizeReviewStrictness('STRICT'), 'strict');
  assert.equal(normalizeReviewStrictness('relaxed'), 'relaxed');
  assert.equal(normalizeReviewStrictness('invalid'), 'standard');
  assert.equal(reviewStrictnessMeta('strict').label, '严格阻断');

  const overPrompt = 'A'.repeat(MAX_SYSTEM_PROMPT_EXTRA + 250);
  const fePayload = normalizeWorkerConfigPayload('x-fe', {
    modelOverride: '  deepseek-reasoner  ',
    systemPromptExtra: `  ${overPrompt}  `,
    maxConcurrency: 15,
    enabled: false,
    maxReworkRounds: 8,
    reviewStrictness: 'strict',
  });
  assert.deepEqual(fePayload, {
    modelOverride: 'deepseek-reasoner',
    systemPromptExtra: 'A'.repeat(MAX_SYSTEM_PROMPT_EXTRA),
    maxConcurrency: 10,
    enabled: false,
    maxReworkRounds: 5,
  });
  assert.equal('reviewStrictness' in fePayload, false, 'x-fe 载荷不得携带 reviewStrictness');

  const revPayload = normalizeWorkerConfigPayload('x-reviewer', {
    modelOverride: '   ',
    systemPromptExtra: ' 严查 SQL 拼接 ',
    maxConcurrency: -2,
    maxReworkRounds: 4,
    reviewStrictness: 'strict',
  });
  assert.deepEqual(revPayload, {
    modelOverride: '',
    systemPromptExtra: '严查 SQL 拼接',
    maxConcurrency: 1,
    enabled: true,
    reviewStrictness: 'strict',
  });
  assert.equal('maxReworkRounds' in revPayload, false, 'x-reviewer 载荷不得携带 maxReworkRounds');

  for (const otherId of ['x-ba', 'x-ui', 'x-qa', 'x-ops']) {
    const otherPayload = normalizeWorkerConfigPayload(otherId, {
      modelOverride: 'gpt-5',
      systemPromptExtra: '严格遵循规范',
      maxConcurrency: 4,
      enabled: true,
      maxReworkRounds: 5,
      reviewStrictness: 'strict',
    });
    assert.deepEqual(otherPayload, {
      modelOverride: 'gpt-5',
      systemPromptExtra: '严格遵循规范',
      maxConcurrency: 4,
      enabled: true,
    }, `${otherId} 仅提交通用字段`);
    assert.equal('maxReworkRounds' in otherPayload, false, `${otherId} 不得携带 maxReworkRounds`);
    assert.equal('reviewStrictness' in otherPayload, false, `${otherId} 不得携带 reviewStrictness`);
  }

  const form = createWorkerConfigForm({
    enabled: false,
    modelOverride: 'claude-sonnet',
    maxConcurrency: 5,
    maxReworkRounds: 4,
    reviewStrictness: 'relaxed',
    systemPromptExtra: 'custom rule',
  });
  assert.deepEqual(form, {
    enabled: false,
    modelOverride: 'claude-sonnet',
    maxConcurrency: 5,
    maxReworkRounds: 4,
    reviewStrictness: 'relaxed',
    systemPromptExtra: 'custom rule',
  });
});

test('workerStatusMeta、effectiveWorkerModel 与 mergeWorkerActivity：实时状态派生及 404 降级判断', () => {
  assert.equal(
    effectiveWorkerModel({ model: 'deepseek-v4.1-flash', defaultModel: 'deepseek-v4.1-flash', modelOverride: 'gpt-5' }),
    'gpt-5',
  );
  assert.equal(
    effectiveWorkerModel({ model: 'deepseek-v4.1-flash', defaultModel: 'deepseek-v4.1-flash', modelOverride: '' }),
    'deepseek-v4.1-flash',
  );

  assert.deepEqual(
    workerStatusMeta({
      model: 'deepseek-v4.1-flash',
      running: true,
      activeCount: 2,
      activeTasks: [{ taskId: 'wt-1' }, { taskId: 'wt-2' }],
    }),
    { key: 'running', label: '执行中 · 2 个任务', tone: 't-warn', running: true },
  );
  assert.equal(workerStatusMeta({ enabled: false, model: 'deepseek-v4.1-flash' }).label, '已停用');
  assert.equal(workerStatusMeta({ enabled: true, model: 'deepseek-v4.1-flash' }).label, '空闲');
  assert.equal(workerStatusMeta({ enabled: true, model: '' }).label, '模型未接入');

  // 合并 /api/workers/activity（聚合形态）
  const baseAgents = [
    { id: 'x-fe', n: 'X-全栈工程师', worker: { model: 'deepseek-v4.1-flash', running: false, activeCount: 0, activeTasks: [] } },
    { id: 'x-reviewer', n: 'X-代码评审官', worker: { model: 'deepseek-v4.1-flash', running: false, activeCount: 0, activeTasks: [] } },
  ];
  const mergedSummary = mergeWorkerActivity(baseAgents, {
    defaultModel: 'deepseek-v4.1-flash',
    items: [
      {
        agentId: 'x-fe',
        running: true,
        activeCount: 1,
        activeTasks: [
          { taskId: 'wt-1', agentId: 'x-fe', unit: 'pbc02', storyId: 'US-18', stage: 'ai_rework', detail: 'AI 自动修复第 1/3 轮' },
        ],
        stats: { totalRuns: 5, successRuns: 5, failedRuns: 0, totalTokens: 84200 },
      },
    ],
  });
  assert.equal(activeCountOfWorker(mergedSummary[0].worker), 1);
  assert.equal(activeTasksOfWorker(mergedSummary[0].worker)[0].storyId, 'US-18');
  assert.equal(mergedSummary[0].worker.stats.totalTokens, 84200);
  assert.equal(mergedSummary[1].worker.defaultModel, 'deepseek-v4.1-flash');

  // 合并 /api/workers/activity（扁平任务列表形态，未出现在列表里的员工自动清零）
  const mergedFlat = mergeWorkerActivity(mergedSummary, {
    defaultModel: 'deepseek-v4.1-flash',
    items: [
      { taskId: 'wt-2', agentId: 'x-reviewer', unit: 'pbc02', storyId: 'US-19', stage: 'ai_review', detail: '审码中' },
    ],
  });
  assert.equal(activeCountOfWorker(mergedFlat[0].worker), 0);
  assert.equal(activeCountOfWorker(mergedFlat[1].worker), 1);
  assert.equal(activeTasksOfWorker(mergedFlat[1].worker)[0].stage, 'ai_review');

  // 404/405/501 降级识别
  assert.equal(isWorkerApiUnsupportedError({ status: 404 }), true);
  assert.equal(isWorkerApiUnsupportedError({ status: 405 }), true);
  assert.equal(isWorkerApiUnsupportedError({ httpStatus: 501 }), true);
  assert.equal(isWorkerApiUnsupportedError({ status: 400 }), false);
  assert.equal(isWorkerApiUnsupportedError({ status: 500 }), false);
});

test('mergeWorkerActivity（洁净环境 #IL2DAR）：空 workers 合成 7 名内置平台员工且不重复、保留已有字段', () => {
  const activityResp = {
    defaultModel: 'deepseek-v4.1-flash',
    items: [
      // 故意打乱顺序，验证自动按固定 7 岗顺序输出
      {
        agentId: 'x-ops',
        name: 'X-运维工程师',
        spe: '镜像构建 / 部署 / 健康检查',
        role: '交付_worker',
        prompt: '负责构建制品与批次部署。',
        effectiveModel: 'deepseek-v4.1-flash',
        canRun: true,
        running: false,
        activeCount: 0,
        activeTasks: [],
        stats: { totalRuns: 0, successRuns: 0, failedRuns: 0, totalTokens: 0 },
        config: { agentId: 'x-ops', maxConcurrency: 3, enabled: true },
      },
      {
        agentId: 'x-fe',
        name: 'X-全栈工程师',
        spe: '代码生成 / 修 bug / 单元测试',
        role: '开发_worker',
        prompt: '严格遵循 Spec Kit 实现前后端代码。',
        effectiveModel: 'claude-sonnet-4',
        canRun: true,
        running: true,
        activeCount: 1,
        activeTasks: [
          { taskId: 'wt-fe-1', agentId: 'x-fe', unit: 'pbc01', storyId: 'US-01', stage: 'codegen', detail: '实现订单接口' },
        ],
        stats: { totalRuns: 6, successRuns: 5, failedRuns: 1, totalTokens: 42000, lastRunAt: '2026-12-13T01:00:00Z' },
        config: {
          agentId: 'x-fe',
          modelOverride: 'claude-sonnet-4',
          systemPromptExtra: '优先复用仓储层',
          maxConcurrency: 5,
          enabled: true,
          maxReworkRounds: 4,
        },
      },
      {
        agentId: 'x-ba',
        name: 'X-业务分析工程师',
        spe: 'BRD 续写 / backlog 拆解建议',
        role: '业务_worker',
        prompt: '负责 BRD 续写与 Backlog 拆解。',
        effectiveModel: 'deepseek-v4.1-flash',
        canRun: true,
        running: false,
        activeCount: 0,
        activeTasks: [],
        stats: { totalRuns: 2, successRuns: 2, failedRuns: 0, totalTokens: 3600 },
        config: { agentId: 'x-ba', maxConcurrency: 3, enabled: true },
      },
      {
        agentId: 'x-reviewer',
        name: 'X-代码评审官',
        spe: '独立审码、架构合规与数据持久化红线把关',
        role: '评审_worker',
        prompt: '只读审查提交源码与变更 diff。',
        effectiveModel: 'deepseek-r1',
        canRun: true,
        running: false,
        activeCount: 0,
        activeTasks: [],
        stats: { totalRuns: 3, successRuns: 3, failedRuns: 0, totalTokens: 18500 },
        config: {
          agentId: 'x-reviewer',
          modelOverride: 'deepseek-r1',
          maxConcurrency: 2,
          enabled: false,
          reviewStrictness: 'strict',
        },
      },
      {
        agentId: 'x-qa',
        name: 'X-测试工程师',
        spe: 'BDD 验收 / 测试报告 / 还原对比',
        role: '测试_worker',
        prompt: '执行 Spec Kit 全链路质量验证。',
        effectiveModel: 'deepseek-v4.1-flash',
        canRun: true,
        running: false,
        activeCount: 0,
        activeTasks: [],
        stats: { totalRuns: 1, successRuns: 1, failedRuns: 0, totalTokens: 1200 },
        config: { agentId: 'x-qa', maxConcurrency: 3, enabled: true },
      },
      {
        agentId: 'x-architect',
        name: 'X-系统架构师',
        spe: 'PBC / DDD 架构设计 · AD 契约推导',
        role: '架构_worker',
        prompt: '从已确认 BRD 推导 PBC 与 DDD 架构设计。',
        effectiveModel: 'deepseek-v4.1-flash',
        canRun: true,
        running: false,
        activeCount: 0,
        activeTasks: [],
        stats: { totalRuns: 1, successRuns: 1, failedRuns: 0, totalTokens: 2600 },
        config: { agentId: 'x-architect', maxConcurrency: 2, enabled: true },
      },
      {
        agentId: 'x-ui',
        name: 'X-原型工程师',
        spe: '原型生成 / 按批注重生成',
        role: '原型_worker',
        prompt: '按 PRD 与批注产出高保真原型草稿。',
        effectiveModel: 'deepseek-v4.1-flash',
        canRun: true,
        running: false,
        activeCount: 0,
        activeTasks: [],
        stats: { totalRuns: 0, successRuns: 0, failedRuns: 0, totalTokens: 0 },
        config: { agentId: 'x-ui', maxConcurrency: 3, enabled: true },
      },
    ],
  };

  // 1. 洁净环境 workers=[]：合成全部 7 名平台员工，顺序对齐 PLATFORM_WORKER_ORDER，字段完整
  const synthesized = sortPlatformWorkers(mergeWorkerActivity([], activityResp));
  assert.deepEqual(
    synthesized.map((w) => w.id),
    ['x-ba', 'x-ui', 'x-architect', 'x-fe', 'x-reviewer', 'x-qa', 'x-ops'],
  );
  assert.equal(new Set(synthesized.map((w) => w.id)).size, 7, '不应产生重复员工条目');

  for (const w of synthesized) {
    assert.ok(w.n && w.name && w.n === w.name, `${w.id} 应具备展示名称`);
    assert.ok(w.spe, `${w.id} 应具备职责摘要`);
    assert.ok(w.prompt, `${w.id} 应具备基础职责提示词`);
    assert.ok(w.role, `${w.id} 应具备角色标识`);
    assert.equal(w.product, false, `${w.id} 不应被标记为交付产物`);
    assert.equal(w.worker.defaultModel, 'deepseek-v4.1-flash');
    assert.equal(w.worker.canRun, true);
  }

  const fe = synthesized.find((w) => w.id === 'x-fe');
  assert.equal(fe.worker.model, 'claude-sonnet-4');
  assert.equal(fe.worker.modelOverride, 'claude-sonnet-4');
  assert.equal(fe.worker.systemPromptExtra, '优先复用仓储层');
  assert.equal(fe.worker.maxConcurrency, 5);
  assert.equal(fe.worker.maxReworkRounds, 4);
  assert.equal(fe.worker.enabled, true);
  assert.equal(fe.worker.running, true);
  assert.equal(activeCountOfWorker(fe.worker), 1);
  assert.equal(effectiveWorkerModel(fe.worker), 'claude-sonnet-4');
  assert.equal(formatWorkerStats(fe.worker.stats)?.totalRuns, 6);
  assert.equal(formatWorkerStats(fe.worker.stats)?.tokensText, '42.0k');
  assert.deepEqual(createWorkerConfigForm(fe.worker), {
    enabled: true,
    modelOverride: 'claude-sonnet-4',
    maxConcurrency: 5,
    maxReworkRounds: 4,
    reviewStrictness: 'standard',
    systemPromptExtra: '优先复用仓储层',
  });

  const architect = synthesized.find((w) => w.id === 'x-architect');
  assert.equal(architect.name, 'X-系统架构师');
  assert.equal(architect.role, '架构_worker');
  assert.equal(architect.worker.maxConcurrency, 2);
  assert.equal(architect.worker.enabled, true);

  const reviewer = synthesized.find((w) => w.id === 'x-reviewer');
  assert.equal(reviewer.worker.modelOverride, 'deepseek-r1');
  assert.equal(reviewer.worker.reviewStrictness, 'strict');
  assert.equal(reviewer.worker.enabled, false);
  assert.equal(workerStatusMeta(reviewer.worker).key, 'disabled');

  // 2. 部分已登记 + activityResp 含全部 7 名：不重复卡片、保留既有字段、并同步最新 config/stats
  const partialWorkers = [
    {
      id: 'x-fe',
      n: '自定义全栈名',
      spe: '账本原职责',
      prompt: '账本原提示词',
      ver: '2.0.0',
      customFlag: 'keep-me',
      worker: {
        model: 'old-model',
        defaultModel: 'deepseek-v4.1-flash',
        modelOverride: 'old-override',
        maxConcurrency: 3,
        enabled: true,
      },
    },
    {
      id: 'x-ba',
      n: 'X-业务分析工程师',
      prompt: '账本 BA 提示词',
      worker: {
        model: 'old-ba-override',
        defaultModel: 'deepseek-v4.1-flash',
        modelOverride: 'old-ba-override',
        maxConcurrency: 3,
        enabled: true,
      },
    },
  ];
  const mixed = sortPlatformWorkers(mergeWorkerActivity(partialWorkers, activityResp));
  assert.equal(mixed.length, 7, '部分合并后应正好为 7 名员工，无重复卡片');
  assert.deepEqual(
    mixed.map((w) => w.id),
    ['x-ba', 'x-ui', 'x-architect', 'x-fe', 'x-reviewer', 'x-qa', 'x-ops'],
  );
  const mixedFe = mixed.find((w) => w.id === 'x-fe');
  assert.equal(mixedFe.n, '自定义全栈名', '已有名称不被覆盖');
  assert.equal(mixedFe.prompt, '账本原提示词', '已有提示词不被覆盖');
  assert.equal(mixedFe.ver, '2.0.0', '原有附加字段不丢失');
  assert.equal(mixedFe.customFlag, 'keep-me', '原有自定义字段不丢失');
  assert.equal(mixedFe.worker.modelOverride, 'claude-sonnet-4', '最新 config.modelOverride 应合并生效');
  assert.equal(mixedFe.worker.maxConcurrency, 5, '最新 config.maxConcurrency 应合并生效');
  assert.equal(mixedFe.worker.stats.totalTokens, 42000, '最新 stats 应合并生效');

  // x-ba 的 activityResp.config 中省略了 modelOverride（后端 omitempty 语义），应清掉旧 override
  const mixedBa = mixed.find((w) => w.id === 'x-ba');
  assert.equal(mixedBa.worker.modelOverride, '', '配置清空 modelOverride 后不应残留旧覆盖值');
  assert.equal(effectiveWorkerModel(mixedBa.worker), 'deepseek-v4.1-flash');

  // 3. 扁平任务形态下空 workers 不误合成为员工卡片
  const emptyFlat = mergeWorkerActivity([], {
    defaultModel: 'deepseek-v4.1-flash',
    items: [
      { taskId: 'wt-99', agentId: 'x-fe', unit: 'pbc01', stage: 'codegen' },
    ],
  });
  assert.deepEqual(emptyFlat, []);
});

test('isWorkerActivityEvent：精准识别 worker.activity 与 worker.config.updated SSE 帧（#IL2C9X）', () => {
  assert.deepEqual(WORKER_ACTIVITY_SSE_TYPES, ['worker.activity', 'worker.config.updated']);
  assert.equal(isWorkerActivityEvent({ type: 'worker.activity', data: { agentId: 'x-fe' } }), true);
  assert.equal(isWorkerActivityEvent({ type: 'worker.config.updated', data: { agentId: 'x-reviewer' } }), true);
  assert.equal(isWorkerActivityEvent({ type: 'worker.started', data: { id: 'x-fe' } }), false);
  assert.equal(isWorkerActivityEvent({ type: 'item.step.done', pbc: 'fee' }), false);
  assert.equal(isWorkerActivityEvent({ pbc: 'sessions', type: 'session.turn' }), false);
  assert.equal(isWorkerActivityEvent(null), false);
  assert.equal(isWorkerActivityEvent(undefined), false);
  assert.equal(isWorkerActivityEvent({}), false);
});

test('API 契约、SSE 直通刷新、提示词预览防溢出与 WorkerConfigModal 样式不变量', () => {
  const apiJs = readSrc('api.js');
  const storeJs = readSrc('store.js');
  const workersVue = readSrc('views/WorkersView.vue');
  const configModal = readSrc('components/WorkerConfigModal.vue');

  // 1. 严格对齐后端 Wave 1 API 契约
  assert.match(apiJs, /workerActivity\s*:.*\/api\/workers\/activity/);
  assert.match(apiJs, /updateWorkerConfig\s*:[\s\S]*\/api\/workers\/'\s*\+\s*encodeURIComponent\(agentId\)\s*\+\s*'\/config'[\s\S]*method:\s*'PATCH'/);

  // 2. store.js SSE 毫秒级直通刷新（#IL2C9X）
  assert.match(storeJs, /workerActivityTick:\s*0/);
  assert.match(storeJs, /isWorkerActivityEvent\(msg\)[\s\S]*S\.workerActivityTick\+\+/);

  // 3. WorkersView 关键锚点、直通刷新监听、活跃/空闲双频轮询与卡片内提示词折叠直览
  assert.match(workersVue, /workers-live-kpi/);
  assert.match(workersVue, /data-testid="'worker-config-btn-' \+ a\.id"/);
  assert.match(workersVue, /data-testid="'worker-dispatch-btn-' \+ a\.id"/);
  assert.match(workersVue, /data-testid="'worker-custom-model-badge-' \+ a\.id"/);
  assert.match(workersVue, /data-testid="'worker-stats-' \+ a\.id"/);
  assert.match(workersVue, /data-testid="'worker-active-tasks-' \+ a\.id"/);
  assert.match(workersVue, /data-testid="'worker-prompt-toggle-' \+ a\.id"/);
  assert.match(workersVue, /data-testid="'worker-prompt-panel-' \+ a\.id"/);
  assert.match(workersVue, /基础职责提示词/);
  assert.match(workersVue, /补充系统提示词/);
  assert.match(workersVue, /编辑配置/);
  assert.match(workersVue, /watch\(\(\)\s*=>\s*S\.workerActivityTick,[\s\S]*loadWorkerActivity\(\)/);
  assert.match(workersVue, /ACTIVE_POLL_INTERVAL_MS\s*=\s*2500/);
  assert.match(workersVue, /IDLE_POLL_INTERVAL_MS\s*=\s*5000/);
  assert.match(workersVue, /onBeforeUnmount\([\s\S]*stopLiveTimers\(\)/);
  assert.match(workersVue, /navigateWorkbench\(\{\s*view:\s*'item',\s*unitId:/s);
  assert.match(workersVue, /<WorkerConfigModal/);
  assert.match(workersVue, /sortPlatformWorkers/);
  assert.doesNotMatch(workersVue, /background:\s*#(?:fff|ffffff|000|000000)\b/i);

  // 3b. 防回归：卡片内提示词折叠区块强制自动换行与零横向溢出
  assert.match(
    workersVue,
    /\.wf-prompt-panel\s*\{[^}]*min-width:\s*0;[^}]*max-width:\s*100%;[^}]*overflow-x:\s*hidden;/s,
  );
  assert.match(
    workersVue,
    /\.wf-prompt-pre\s*\{[^}]*white-space:\s*pre-wrap;[^}]*word-break:\s*break-word;[^}]*overflow-wrap:\s*anywhere;[^}]*min-width:\s*0;[^}]*max-width:\s*100%;[^}]*overflow-x:\s*hidden;/s,
  );

  // 4. WorkerConfigModal 关键字段、岗位专属区、字数统计与无硬编码反色
  assert.match(configModal, /data-testid="worker-config-modal"/);
  assert.match(configModal, /data-testid="worker-config-enabled"/);
  assert.match(configModal, /data-testid="worker-config-model-override"/);
  assert.match(configModal, /data-testid="worker-config-reset-model"/);
  assert.match(configModal, /data-testid="worker-config-role-fe"/);
  assert.match(configModal, /data-testid="worker-config-role-reviewer"/);
  assert.match(configModal, /data-testid="worker-config-prompt-extra"/);
  assert.match(configModal, /data-testid="worker-config-save-btn"/);
  assert.match(configModal, /自动附加到该员工全部流水线任务的系统提示词中/);
  assert.match(configModal, /overflow-x:\s*hidden/);
  assert.doesNotMatch(configModal, /background:\s*#(?:fff|ffffff|000|000000)\b/i);

  // 4. 防回归：WorkerConfigModal 的复选框与单选框显式覆盖全局 input width:100%，防止挤压右侧文案
  assert.match(
    configModal,
    /\.wc-check-card input\[type="checkbox"\]\s*\{[^}]*width:\s*auto;[^}]*min-width:\s*14px;[^}]*height:\s*14px;[^}]*padding:\s*0;[^}]*flex:\s*0 0 auto;/s,
  );
  assert.match(
    configModal,
    /\.wc-radio-card input\[type="radio"\]\s*\{[^}]*width:\s*auto;[^}]*min-width:\s*14px;[^}]*height:\s*14px;[^}]*padding:\s*0;[^}]*flex:\s*0 0 auto;/s,
  );
  assert.match(
    configModal,
    /\.wc-check-body\s*\{[^}]*flex:\s*1;[^}]*min-width:\s*0;[^}]*white-space:\s*normal;[^}]*word-break:\s*break-word;/s,
  );
});

test('formatDurationMs：毫秒、秒、分秒、时分与空值/零值格式化（#IL2CKE）', () => {
  assert.equal(formatDurationMs(36800), '36.8s');
  assert.equal(formatDurationMs(850), '850ms');
  assert.equal(formatDurationMs(125000), '2m 5s');
  assert.equal(formatDurationMs(60000), '1m');
  assert.equal(formatDurationMs(3660000), '1h 1m');
  assert.equal(formatDurationMs(3600000), '1h');
  assert.equal(formatDurationMs(0), '—');
  assert.equal(formatDurationMs(-50), '—');
  assert.equal(formatDurationMs(''), '—');
  assert.equal(formatDurationMs(null), '—');
  assert.equal(formatDurationMs(undefined), '—');
  assert.equal(formatDurationMs(Number.NaN), '—');
});

test('normalizeWorkerHistoryRecord：规范化完整记录、字段别名与容错边界（#IL2CKE）', () => {
  const canonical = normalizeWorkerHistoryRecord({
    runId: ' run-101 ',
    agentId: 'X-REVIEWER',
    unit: 'pbc02',
    unitName: '缴费核心',
    storyId: 'US-30',
    stage: 'ai_review',
    detail: '  架构分层与事务边界核查通过  ',
    model: 'glm-5-4-261123',
    success: true,
    tokens: 113167,
    durationMs: 36300,
    startedAt: '2026-12-12T11:56:20Z',
    finishedAt: '2026-12-12T11:57:00Z',
    source: 'ledger',
  });
  assert.deepEqual(canonical, {
    runId: 'run-101',
    agentId: 'x-reviewer',
    unit: 'pbc02',
    unitName: '缴费核心',
    storyId: 'US-30',
    stage: 'ai_review',
    detail: '架构分层与事务边界核查通过',
    model: 'glm-5-4-261123',
    success: true,
    tokens: 113167,
    durationMs: 36300,
    startedAt: '2026-12-12T11:56:20Z',
    finishedAt: '2026-12-12T11:57:00Z',
    source: 'ledger',
  });

  // 别名字段与失败状态推断
  const failedAlias = normalizeWorkerHistoryRecord({
    taskId: 'wt-99',
    workerId: 'X-FE',
    pbc: 'fee',
    itemId: 'US-12',
    action: 'ai_rework_patched',
    status: 'failed',
    error: 'go test 编译失败',
    ms: 14200,
    tokens: -10,
    at: '2026-12-12T11:59:00Z',
  });
  assert.equal(failedAlias.runId, 'wt-99');
  assert.equal(failedAlias.agentId, 'x-fe');
  assert.equal(failedAlias.unit, 'fee');
  assert.equal(failedAlias.storyId, 'US-12');
  assert.equal(failedAlias.stage, 'ai_rework_patched');
  assert.equal(failedAlias.detail, 'go test 编译失败');
  assert.equal(failedAlias.success, false);
  assert.equal(failedAlias.durationMs, 14200);
  assert.equal(failedAlias.tokens, 0);
  assert.equal(failedAlias.finishedAt, '2026-12-12T11:59:00Z');

  // 空值容错不抛错
  const emptyRec = normalizeWorkerHistoryRecord(null);
  assert.equal(emptyRec.runId, '');
  assert.equal(emptyRec.success, true);
  assert.equal(emptyRec.tokens, 0);
  assert.equal(emptyRec.durationMs, 0);
});

test('resolveStageWorkerAttribution：白名单员工映射、workerId 优先级与模型降级语义（#IL2CKE）', () => {
  const matrix = [
    ['specify', 'x-ba', 'X-业务分析工程师', 'X-业务分析'],
    ['ai_specify', 'x-ba', 'X-业务分析工程师', 'X-业务分析'],
    ['clarify', 'x-ba', 'X-业务分析工程师', 'X-业务分析'],
    ['clarify_auto_resolved', 'x-ba', 'X-业务分析工程师', 'X-业务分析'],
    ['proto', 'x-ui', 'X-原型工程师', 'X-原型'],
    ['prototype', 'x-ui', 'X-原型工程师', 'X-原型'],
    ['plan', 'x-fe', 'X-全栈工程师', 'X-全栈'],
    ['ai_plan', 'x-fe', 'X-全栈工程师', 'X-全栈'],
    ['artifacts', 'x-fe', 'X-全栈工程师', 'X-全栈'],
    ['converge', 'x-fe', 'X-全栈工程师', 'X-全栈'],
    ['commit', 'x-fe', 'X-全栈工程师', 'X-全栈'],
    ['rework', 'x-fe', 'X-全栈工程师', 'X-全栈'],
    ['ai_rework_patched', 'x-fe', 'X-全栈工程师', 'X-全栈'],
    ['review', 'x-reviewer', 'X-代码评审官', 'X-评审官'],
    ['ai_review', 'x-reviewer', 'X-代码评审官', 'X-评审官'],
    ['test', 'x-qa', 'X-测试工程师', 'X-测试'],
    ['verify', 'x-qa', 'X-测试工程师', 'X-测试'],
    ['qa', 'x-qa', 'X-测试工程师', 'X-测试'],
    ['build', 'x-ops', 'X-运维工程师', 'X-运维'],
    ['merge', 'x-ops', 'X-运维工程师', 'X-运维'],
    ['deploy', 'x-ops', 'X-运维工程师', 'X-运维'],
    ['ops', 'x-ops', 'X-运维工程师', 'X-运维'],
  ];
  for (const [stageKey, agentId, name, shortName] of matrix) {
    const res = resolveStageWorkerAttribution(stageKey, { model: 'kimi-k3-1-pro-261024' });
    assert.deepEqual(res, {
      agentId,
      name,
      shortName,
      model: 'kimi-k3-1-pro-261024',
      label: `${name} (${agentId}) · kimi-k3-1-pro-261024`,
    }, `stageKey=${stageKey}`);
  }

  // 自定义 workerId 在 7 名白名单内时优先级高于 stageKey 默认映射
  const overridden = resolveStageWorkerAttribution('plan', {
    workerId: 'X-QA',
    model: 'glm-5-4-261123',
    configuredModel: 'fallback-model',
  });
  assert.equal(overridden.agentId, 'x-qa');
  assert.equal(overridden.name, 'X-测试工程师');
  assert.equal(overridden.model, 'glm-5-4-261123');

  // 非白名单 workerId 自动回退到阶段映射；空 model 回退到 configuredModel
  const configuredFallback = resolveStageWorkerAttribution('ai_review', {
    workerId: 'external-bot',
    model: '',
    configuredModel: 'deepseek-v4-pro',
  });
  assert.equal(configuredFallback.agentId, 'x-reviewer');
  assert.equal(configuredFallback.model, 'deepseek-v4-pro');
  assert.equal(configuredFallback.label, 'X-代码评审官 (x-reviewer) · deepseek-v4-pro');

  // 历史基线无模型时降级仅标注平台员工，不伪造模型名
  const noModel = resolveStageWorkerAttribution('specify', { model: '', configuredModel: '' });
  assert.deepEqual(noModel, {
    agentId: 'x-ba',
    name: 'X-业务分析工程师',
    shortName: 'X-业务分析',
    model: '',
    label: 'X-业务分析工程师 (x-ba)',
  });

  // 人工门禁/未知阶段无白名单 workerId 时返回 null
  assert.equal(resolveStageWorkerAttribution('tag'), null);
  assert.equal(resolveStageWorkerAttribution('unknown_stage'), null);
});

test('工作记录 API / WorkersView 直查面板 / ItemView 全阶段员工与模型标注不变量（#IL2CKE）', () => {
  const apiJs = readSrc('api.js');
  const workersVue = readSrc('views/WorkersView.vue');
  const itemVue = readSrc('views/ItemView.vue');

  // 1. api.js 契约：GET /api/workers/{id}/history 支持 limit / status / signal / no-store
  assert.match(
    apiJs,
    /workerHistory\s*:\s*\(agentId,\s*opts,\s*signal\)\s*=>[\s\S]*\/api\/workers\/'\s*\+\s*encodeURIComponent\(agentId\)\s*\+\s*'\/history'/,
  );

  // 2. WorkersView.vue：工作记录按钮顺序（查看提示词 | 工作记录 | 配置 | 派发任务）、面板锚点、降级提示、Story 跳转与防溢出
  const promptToggleIdx = workersVue.indexOf("data-testid=\"'worker-prompt-toggle-' + a.id\"");
  const historyToggleIdx = workersVue.indexOf("data-testid=\"'worker-history-toggle-' + a.id\"");
  const configBtnIdx = workersVue.indexOf("data-testid=\"'worker-config-btn-' + a.id\"");
  assert.ok(promptToggleIdx > 0 && historyToggleIdx > promptToggleIdx && configBtnIdx > historyToggleIdx, '工作记录按钮须排在查看提示词与配置之间');
  assert.match(workersVue, /data-testid="'worker-history-panel-' \+ a\.id"/);
  assert.match(workersVue, /data-testid="'worker-history-filter-' \+ a\.id \+ '-' \+ opt\.key"/);
  assert.match(workersVue, /当前服务暂不支持工作记录查询/);
  assert.match(workersVue, /该员工暂无历史工作记录/);
  assert.match(workersVue, /收起记录/);
  assert.match(workersVue, /@click="openTaskItem\(rec\)"/);
  assert.match(
    workersVue,
    /\.wf-history-panel\s*\{[^}]*min-width:\s*0;[^}]*max-width:\s*100%;[^}]*overflow-x:\s*hidden;/s,
  );
  assert.match(
    workersVue,
    /\.wf-history-list\s*\{[^}]*max-height:\s*360px;[^}]*padding-right:\s*2px;/s,
  );
  assert.match(
    workersVue,
    /\.wf-history-row\s*\{[^}]*(?:flex:\s*0 0 auto|flex-shrink:\s*0);/s,
  );
  assert.match(
    workersVue,
    /\.wf-history-detail\s*\{[^}]*white-space:\s*nowrap;[^}]*overflow:\s*hidden;[^}]*text-overflow:\s*ellipsis;/s,
  );

  // 3. ItemView.vue：全阶段平台员工 + 模型标注锚点与防 TDZ 顺序
  assert.match(itemVue, /resolveStageWorkerAttribution/);
  assert.match(itemVue, /data-testid="'step-tab-worker-' \+ st\.key"/);
  assert.match(itemVue, /data-testid="step1-worker-attribution"/);
  assert.match(itemVue, /data-testid="step2-worker-attribution"/);
  assert.match(itemVue, /data-testid="step3-worker-attribution"/);
  assert.match(itemVue, /data-testid="'step4-pipe-worker-' \+ st\.k"/);
  assert.match(itemVue, /data-testid="step4-review-worker-attribution"/);

  const attrDeclIdx = itemVue.indexOf('const step1WorkerAttribution = computed(');
  const reworkWatchIdx = itemVue.indexOf('watch(reworkRunning,');
  assert.ok(attrDeclIdx > 0 && reworkWatchIdx > attrDeclIdx, '员工归属 computed 必须在 immediate watch 之前声明以防 TDZ');
  assert.doesNotMatch(itemVue, /background:\s*#(?:fff|ffffff|000|000000)\b/i);
});
