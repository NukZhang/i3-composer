// Agent 工厂前端（#IL2BY8）：6 名平台员工元数据/排序、阶段映射、Token 格式化、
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
  reviewStrictnessMeta,
  sortPlatformWorkers,
  workerStageTone,
  workerStatusMeta,
} from '../src/workerFactory.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('6 名平台员工固定顺序、精准职责元数据与 derive.js 姓名映射一致', () => {
  assert.deepEqual(PLATFORM_WORKER_ORDER, ['x-ba', 'x-ui', 'x-fe', 'x-reviewer', 'x-qa', 'x-ops']);
  assert.equal(Object.keys(PLATFORM_WORKER_META).length, 6);

  assert.equal(WORKER_NAME['x-reviewer'], 'X-代码评审官');
  assert.equal(WORKER_NAME['x-ui'], 'X-原型工程师');
  assert.equal(WORKER_NAME['x-ba'], 'X-业务分析工程师');
  assert.equal(WORKER_NAME['x-fe'], 'X-全栈工程师');
  assert.equal(WORKER_NAME['x-qa'], 'X-测试工程师');
  assert.equal(WORKER_NAME['x-ops'], 'X-运维工程师');

  assert.equal(getPlatformWorkerMeta('x-ba')?.duty, '需求规格与澄清 · Specify / Clarify / Backlog');
  assert.equal(getPlatformWorkerMeta('x-ui')?.duty, '页面与交互原型 · HTML 原型与样式规范');
  assert.equal(getPlatformWorkerMeta('x-fe')?.duty, '方案与编码实现 · Plan / 生成源码 / 自动修复 / 解冲突');
  assert.equal(getPlatformWorkerMeta('x-reviewer')?.duty, '独立代码评审 · 架构合规与数据持久化红线把关');
  assert.equal(getPlatformWorkerMeta('x-qa')?.duty, '测试与验收验证 · BDD / 单测执行 / 验证页预审');
  assert.equal(getPlatformWorkerMeta('x-ops')?.duty, '构建合并与部署 · 产物构建 / Worktree PR 合入 / SIT 发布');
  assert.equal(getPlatformWorkerMeta('unknown-id'), null);
});

test('sortPlatformWorkers：按固定 6 人顺序排序且不修改原数组，未知员工排在末尾保序', () => {
  const input = [
    { id: 'x-ops' },
    { id: 'x-custom-b' },
    { id: 'x-qa' },
    { id: 'x-reviewer' },
    { id: 'x-fe' },
    { id: 'x-custom-a' },
    { id: 'x-ui' },
    { id: 'x-ba' },
  ];
  const snapshot = input.map((x) => x.id);
  const sorted = sortPlatformWorkers(input);

  assert.deepEqual(
    sorted.map((x) => x.id),
    ['x-ba', 'x-ui', 'x-fe', 'x-reviewer', 'x-qa', 'x-ops', 'x-custom-b', 'x-custom-a'],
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
