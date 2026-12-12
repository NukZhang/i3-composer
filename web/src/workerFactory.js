// Agent 工厂平台员工元数据、排序、运行态格式化与配置校验纯函数模块（#IL2BY8）。
//
// 严格对齐后端 Wave 1（#IL2BY7）契约：
//   - 6 名平台员工固定展示顺序与 ID：x-ba → x-ui → x-fe → x-reviewer → x-qa → x-ops；
//   - 所有展示派生均为纯函数，不持有第二份状态真相，便于 Node 单测独立验证。

export const PLATFORM_WORKER_ORDER = ['x-ba', 'x-ui', 'x-fe', 'x-reviewer', 'x-qa', 'x-ops'];

export const PLATFORM_WORKER_META = Object.freeze({
  'x-ba': Object.freeze({
    id: 'x-ba',
    name: 'X-业务分析工程师',
    duty: '需求规格与澄清 · Specify / Clarify / Backlog',
  }),
  'x-ui': Object.freeze({
    id: 'x-ui',
    name: 'X-原型工程师',
    duty: '页面与交互原型 · HTML 原型与样式规范',
  }),
  'x-fe': Object.freeze({
    id: 'x-fe',
    name: 'X-全栈工程师',
    duty: '方案与编码实现 · Plan / 生成源码 / 自动修复 / 解冲突',
  }),
  'x-reviewer': Object.freeze({
    id: 'x-reviewer',
    name: 'X-代码评审官',
    duty: '独立代码评审 · 架构合规与数据持久化红线把关',
  }),
  'x-qa': Object.freeze({
    id: 'x-qa',
    name: 'X-测试工程师',
    duty: '测试与验收验证 · BDD / 单测执行 / 验证页预审',
  }),
  'x-ops': Object.freeze({
    id: 'x-ops',
    name: 'X-运维工程师',
    duty: '构建合并与部署 · 产物构建 / Worktree PR 合入 / SIT 发布',
  }),
});

export const WORKER_STAGE_LABELS = Object.freeze({
  specify: '需求规格',
  clarify: '业务澄清',
  plan: '方案规划',
  codegen: '编码实现',
  ai_rework: 'AI 自动修复',
  ai_review: 'AI 代码评审',
  test: '测试执行',
  verify_ai: '验收预审',
  build: '产物构建',
  merge_queue: '合入队列',
  deploy: '环境发布',
  manual: '手动派发',
});

const WORKER_STAGE_TONES = Object.freeze({
  specify: 't-info',
  clarify: 't-info',
  plan: 't-info',
  codegen: 't-accent',
  ai_rework: 't-warn',
  ai_review: 't-purple',
  test: 't-info',
  verify_ai: 't-purple',
  build: 't-ok',
  merge_queue: 't-accent',
  deploy: 't-ok',
  manual: 't-gray',
});

export const REVIEW_STRICTNESS_OPTIONS = Object.freeze([
  Object.freeze({
    value: 'strict',
    label: '严格阻断',
    shortLabel: '严格',
    desc: '高/中危架构合规与数据持久化红线全部阻断，需修复并复审通过后放行',
  }),
  Object.freeze({
    value: 'standard',
    label: '标准把关',
    shortLabel: '标准',
    desc: '高危架构违规与数据持久化红线阻断，中低危输出整改建议（推荐默认）',
  }),
  Object.freeze({
    value: 'relaxed',
    label: '宽松建议',
    shortLabel: '宽松',
    desc: '仅致命安全或数据损坏风险阻断，其余问题以评审建议形式记录',
  }),
]);

export const DEFAULT_MAX_CONCURRENCY = 3;
export const MIN_MAX_CONCURRENCY = 1;
export const MAX_MAX_CONCURRENCY = 10;

export const DEFAULT_MAX_REWORK_ROUNDS = 3;
export const MIN_MAX_REWORK_ROUNDS = 1;
export const MAX_MAX_REWORK_ROUNDS = 5;

export const DEFAULT_REVIEW_STRICTNESS = 'standard';
export const MAX_SYSTEM_PROMPT_EXTRA = 4000;

export const WORKER_ACTIVITY_SSE_TYPES = Object.freeze([
  'worker.activity',
  'worker.config.updated',
]);

// 判断 SSE 帧是否属于平台员工运行态或配置直通刷新事件（#IL2C9X）。
// 命中后 store.js 立即递增 S.workerActivityTick，无需等待全页重型 refresh() 完成。
export function isWorkerActivityEvent(msg) {
  if (!msg || typeof msg !== 'object') return false;
  return WORKER_ACTIVITY_SSE_TYPES.includes(msg.type);
}

const VALID_REVIEW_STRICTNESS = new Set(REVIEW_STRICTNESS_OPTIONS.map((o) => o.value));

export function getPlatformWorkerMeta(agentId) {
  const key = String(agentId || '').trim().toLowerCase();
  return PLATFORM_WORKER_META[key] || null;
}

export function sortPlatformWorkers(list) {
  if (!Array.isArray(list)) return [];
  const orderIndex = new Map(PLATFORM_WORKER_ORDER.map((id, idx) => [id, idx]));
  return list
    .map((item, idx) => ({ item, idx }))
    .sort((a, b) => {
      const idA = String(a.item?.id || a.item?.agentId || '').trim().toLowerCase();
      const idB = String(b.item?.id || b.item?.agentId || '').trim().toLowerCase();
      const rankA = orderIndex.has(idA) ? orderIndex.get(idA) : PLATFORM_WORKER_ORDER.length;
      const rankB = orderIndex.has(idB) ? orderIndex.get(idB) : PLATFORM_WORKER_ORDER.length;
      if (rankA !== rankB) return rankA - rankB;
      return a.idx - b.idx;
    })
    .map((entry) => entry.item);
}

export function formatWorkerStage(stage) {
  const raw = String(stage || '').trim();
  if (!raw) return '执行中';
  const key = raw.toLowerCase();
  return WORKER_STAGE_LABELS[key] || raw;
}

export function workerStageTone(stage) {
  const key = String(stage || '').trim().toLowerCase();
  return WORKER_STAGE_TONES[key] || 't-info';
}

export function formatTokenCount(tokens) {
  const n = Number(tokens);
  if (!Number.isFinite(n) || n <= 0) return '0';
  if (n >= 999950) {
    return (n / 1000000).toFixed(1) + 'M';
  }
  if (n >= 1000) {
    return (n / 1000).toFixed(1) + 'k';
  }
  return String(Math.round(n));
}

export function clampWorkerConcurrency(value, fallback = DEFAULT_MAX_CONCURRENCY) {
  const n = Number(value);
  if (!Number.isFinite(n)) return fallback;
  return Math.min(MAX_MAX_CONCURRENCY, Math.max(MIN_MAX_CONCURRENCY, Math.round(n)));
}

export function clampMaxReworkRounds(value, fallback = DEFAULT_MAX_REWORK_ROUNDS) {
  const n = Number(value);
  if (!Number.isFinite(n)) return fallback;
  return Math.min(MAX_MAX_REWORK_ROUNDS, Math.max(MIN_MAX_REWORK_ROUNDS, Math.round(n)));
}

export function normalizeReviewStrictness(value, fallback = DEFAULT_REVIEW_STRICTNESS) {
  const s = String(value || '').trim().toLowerCase();
  if (VALID_REVIEW_STRICTNESS.has(s)) return s;
  return fallback;
}

export function reviewStrictnessMeta(value) {
  const norm = normalizeReviewStrictness(value);
  return REVIEW_STRICTNESS_OPTIONS.find((o) => o.value === norm) || REVIEW_STRICTNESS_OPTIONS[1];
}

// 规范化单员工配置 PATCH 载荷，按岗位严格隔离专属字段，并校验/收敛并发、修复轮次、严格度与提示词边界（#IL2C9X）。
export function normalizeWorkerConfigPayload(agentId, form = {}) {
  const id = String(agentId || '').trim().toLowerCase();
  const src = form && typeof form === 'object' ? form : {};
  const modelOverride = String(src.modelOverride ?? '').trim();
  const rawPrompt = String(src.systemPromptExtra ?? '').trim();
  const systemPromptExtra = rawPrompt.length > MAX_SYSTEM_PROMPT_EXTRA
    ? rawPrompt.slice(0, MAX_SYSTEM_PROMPT_EXTRA)
    : rawPrompt;

  const payload = {
    modelOverride,
    systemPromptExtra,
    maxConcurrency: clampWorkerConcurrency(src.maxConcurrency, DEFAULT_MAX_CONCURRENCY),
    enabled: src.enabled !== false,
  };

  // 岗位专属字段严格隔离：后端 PATCH 按指针字段局部更新，仅对对应岗位发送专属参数。
  if (id === 'x-fe') {
    payload.maxReworkRounds = clampMaxReworkRounds(src.maxReworkRounds, DEFAULT_MAX_REWORK_ROUNDS);
  }
  if (id === 'x-reviewer') {
    payload.reviewStrictness = normalizeReviewStrictness(src.reviewStrictness, DEFAULT_REVIEW_STRICTNESS);
  }
  return payload;
}

export function createWorkerConfigForm(worker = null) {
  const w = worker && typeof worker === 'object' ? worker : {};
  return {
    enabled: w.enabled !== false,
    modelOverride: String(w.modelOverride || '').trim(),
    maxConcurrency: clampWorkerConcurrency(w.maxConcurrency, DEFAULT_MAX_CONCURRENCY),
    maxReworkRounds: clampMaxReworkRounds(w.maxReworkRounds, DEFAULT_MAX_REWORK_ROUNDS),
    reviewStrictness: normalizeReviewStrictness(w.reviewStrictness, DEFAULT_REVIEW_STRICTNESS),
    systemPromptExtra: String(w.systemPromptExtra || ''),
  };
}

export function effectiveWorkerModel(worker, fallbackDefaultModel = '') {
  if (!worker || typeof worker !== 'object') return String(fallbackDefaultModel || '').trim();
  const override = String(worker.modelOverride || '').trim();
  if (override) return override;
  const active = String(worker.model || '').trim();
  if (active) return active;
  const def = String(worker.defaultModel || fallbackDefaultModel || '').trim();
  return def;
}

export function activeTasksOfWorker(worker) {
  if (!worker || !Array.isArray(worker.activeTasks)) return [];
  return worker.activeTasks.filter((t) => t && typeof t === 'object');
}

export function activeCountOfWorker(worker) {
  if (!worker || typeof worker !== 'object') return 0;
  const tasks = activeTasksOfWorker(worker);
  const reported = Number(worker.activeCount);
  if (Number.isFinite(reported) && reported > 0) {
    return Math.max(Math.round(reported), tasks.length);
  }
  if (tasks.length > 0) return tasks.length;
  return worker.running ? 1 : 0;
}

export function workerStatusMeta(worker, fallbackDefaultModel = '') {
  const activeCount = activeCountOfWorker(worker);
  if (activeCount > 0 || worker?.running) {
    return {
      key: 'running',
      label: `执行中 · ${Math.max(1, activeCount)} 个任务`,
      tone: 't-warn',
      running: true,
    };
  }
  if (worker?.enabled === false) {
    return {
      key: 'disabled',
      label: '已停用',
      tone: 't-err',
      running: false,
    };
  }
  const model = effectiveWorkerModel(worker, fallbackDefaultModel);
  if (!model) {
    return {
      key: 'unconfigured',
      label: '模型未接入',
      tone: 't-gray',
      running: false,
    };
  }
  return {
    key: 'idle',
    label: '空闲',
    tone: 't-ok',
    running: false,
  };
}

export function formatWorkerStats(stats) {
  if (!stats || typeof stats !== 'object') return null;
  const totalRuns = Math.max(0, Math.round(Number(stats.totalRuns) || 0));
  if (totalRuns <= 0) return null;
  const successRuns = Math.min(totalRuns, Math.max(0, Math.round(Number(stats.successRuns) || 0)));
  const failedRuns = Math.max(0, Math.round(Number(stats.failedRuns) || 0));
  const successRate = Math.round((successRuns / totalRuns) * 100);
  const tokensText = formatTokenCount(stats.totalTokens || 0);
  return {
    totalRuns,
    successRuns,
    failedRuns,
    successRate,
    tokensText,
    summary: `调用 ${totalRuns} 次 · 成功率 ${successRate}% · ${tokensText} tok`,
  };
}

export function formatElapsedDuration(startedAt, nowMs = Date.now()) {
  if (!startedAt) return '';
  const ts = Date.parse(String(startedAt));
  if (!Number.isFinite(ts)) return '';
  const sec = Math.max(0, Math.floor((nowMs - ts) / 1000));
  if (sec < 60) return `${sec}s`;
  if (sec < 3600) {
    const m = Math.floor(sec / 60);
    const s = sec % 60;
    return s > 0 ? `${m}m ${s}s` : `${m}m`;
  }
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  return m > 0 ? `${h}h ${m}m` : `${h}h`;
}

// 将 GET /api/workers/activity 响应合并到平台员工列表投影（无副作用，返回新数组）。
// 同时兼容两种 items 结构：
//   1. 按员工聚合项（含 agentId/id 与 activeTasks/stats/running 等）；
//   2. 扁平任务列表（含 taskId + agentId + stage）。
export function mergeWorkerActivity(workers, activityResp) {
  if (!Array.isArray(workers)) return [];
  if (!activityResp || typeof activityResp !== 'object') return workers;

  const defaultModel = String(activityResp.defaultModel || '').trim();
  const items = Array.isArray(activityResp.items) ? activityResp.items : [];

  const summaryByAgent = new Map();
  const flatTasksByAgent = new Map();

  for (const item of items) {
    if (!item || typeof item !== 'object') continue;
    const id = String(item.agentId || item.id || '').trim().toLowerCase();
    if (!id) continue;
    const isSummary = Array.isArray(item.activeTasks)
      || (item.stats && typeof item.stats === 'object')
      || typeof item.running === 'boolean'
      || typeof item.activeCount === 'number'
      || typeof item.maxConcurrency === 'number';
    if (isSummary) {
      summaryByAgent.set(id, item);
    } else if (item.taskId || item.stage || item.storyId || item.unit) {
      const bucket = flatTasksByAgent.get(id) || [];
      bucket.push(item);
      flatTasksByAgent.set(id, bucket);
    }
  }

  const isSummaryResponse = summaryByAgent.size > 0;
  const isFlatTaskResponse = !isSummaryResponse && Array.isArray(activityResp.items);

  return workers.map((agent) => {
    if (!agent || typeof agent !== 'object') return agent;
    const id = String(agent.id || '').trim().toLowerCase();
    const baseWorker = agent.worker && typeof agent.worker === 'object' ? agent.worker : {};
    const summary = summaryByAgent.get(id);
    const flatTasks = flatTasksByAgent.get(id);

    const nextWorker = {
      ...baseWorker,
      defaultModel: baseWorker.defaultModel || defaultModel || baseWorker.model || '',
    };

    if (summary) {
      if (summary.model !== undefined) nextWorker.model = summary.model;
      if (summary.defaultModel) nextWorker.defaultModel = summary.defaultModel;
      if (summary.modelOverride !== undefined) nextWorker.modelOverride = summary.modelOverride;
      if (summary.systemPromptExtra !== undefined) nextWorker.systemPromptExtra = summary.systemPromptExtra;
      if (summary.maxConcurrency !== undefined) nextWorker.maxConcurrency = summary.maxConcurrency;
      if (summary.enabled !== undefined) nextWorker.enabled = summary.enabled;
      if (summary.maxReworkRounds !== undefined) nextWorker.maxReworkRounds = summary.maxReworkRounds;
      if (summary.reviewStrictness !== undefined) nextWorker.reviewStrictness = summary.reviewStrictness;
      if (summary.canRun !== undefined) nextWorker.canRun = summary.canRun;
      if (Array.isArray(summary.activeTasks)) nextWorker.activeTasks = summary.activeTasks;
      if (typeof summary.activeCount === 'number') nextWorker.activeCount = summary.activeCount;
      if (typeof summary.running === 'boolean') nextWorker.running = summary.running;
      if (summary.stats && typeof summary.stats === 'object') nextWorker.stats = summary.stats;
    } else if (isFlatTaskResponse) {
      const list = flatTasks || [];
      nextWorker.activeTasks = list;
      nextWorker.activeCount = list.length;
      nextWorker.running = list.length > 0;
    }

    return {
      ...agent,
      worker: nextWorker,
    };
  });
}

// 兼容尚未升级 Wave 1 后端的旧部署：404 / 405 / 501 视为接口未启用，静默降级。
export function isWorkerApiUnsupportedError(err) {
  const code = Number(err?.status || err?.httpStatus || 0);
  return code === 404 || code === 405 || code === 501;
}
