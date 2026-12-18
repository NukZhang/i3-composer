// Agent 工厂平台员工元数据、排序、运行态格式化与配置校验纯函数模块（#IL2BY8）。
//
// 严格对齐后端 Wave 1（#IL2BY7）契约：
//   - 7 名平台员工固定展示顺序与 ID：x-ba → x-ui → x-architect → x-fe → x-reviewer → x-qa → x-ops；
//     顺序与后端 domain.PlatformWorkerIDs 一致（IL48ZS 新增 x-architect）；
//   - 所有展示派生均为纯函数，不持有第二份状态真相，便于 Node 单测独立验证。

export const PLATFORM_WORKER_ORDER = [
  'x-ba',
  'x-ui',
  'x-architect',
  'x-fe',
  'x-reviewer',
  'x-qa',
  'x-ops',
];

export const PLATFORM_WORKER_META = Object.freeze({
  'x-ba': Object.freeze({
    id: 'x-ba',
    name: 'X-业务分析工程师',
    shortName: 'X-业务分析',
    duty: '需求规格与澄清 · Specify / Clarify / Backlog',
  }),
  'x-ui': Object.freeze({
    id: 'x-ui',
    name: 'X-原型工程师',
    shortName: 'X-原型',
    duty: '页面与交互原型 · HTML 原型与样式规范',
  }),
  'x-architect': Object.freeze({
    id: 'x-architect',
    name: 'X-系统架构师',
    shortName: 'X-架构师',
    duty: 'PBC / DDD 架构设计 · AD 契约推导',
  }),
  'x-fe': Object.freeze({
    id: 'x-fe',
    name: 'X-全栈工程师',
    shortName: 'X-全栈',
    duty: '方案与编码实现 · Plan / 生成源码 / 自动修复 / 解冲突',
  }),
  'x-reviewer': Object.freeze({
    id: 'x-reviewer',
    name: 'X-代码评审官',
    shortName: 'X-评审官',
    duty: '独立代码评审 · 架构合规与数据持久化红线把关',
  }),
  'x-qa': Object.freeze({
    id: 'x-qa',
    name: 'X-测试工程师',
    shortName: 'X-测试',
    duty: '测试与验收验证 · BDD / 单测执行 / 验证页预审',
  }),
  'x-ops': Object.freeze({
    id: 'x-ops',
    name: 'X-运维工程师',
    shortName: 'X-运维',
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

const WORKER_STAGE_ALIAS_LABELS = Object.freeze({
  ai_specify: 'Specify 规格生成',
  ai_plan: 'Plan 方案规划',
  clarify_auto_resolved: '业务澄清',
  clarify_check: '业务澄清',
  proto: '原型设计',
  prototype: '原型设计',
  artifacts: '生成源码',
  converge: '收敛过期',
  commit: '原子提交',
  rework: 'AI 自动修复',
  ai_rework_patched: 'AI 自动修复',
  review: 'AI 代码评审',
  verify: '验收验证',
  qa: '测试执行',
  merge: 'Merge Queue 合入',
  ops: '运维发布',
});

const WORKER_STAGE_ALIAS_TONES = Object.freeze({
  ai_specify: 't-info',
  ai_plan: 't-info',
  clarify_auto_resolved: 't-info',
  clarify_check: 't-info',
  proto: 't-info',
  prototype: 't-info',
  artifacts: 't-accent',
  converge: 't-accent',
  commit: 't-accent',
  rework: 't-warn',
  ai_rework_patched: 't-warn',
  review: 't-purple',
  verify: 't-purple',
  qa: 't-info',
  merge: 't-accent',
  ops: 't-ok',
});

// 阶段/动作 → 权威平台员工归属映射（#IL2CKE）。
const STAGE_WORKER_MAP = Object.freeze({
  specify: 'x-ba',
  ai_specify: 'x-ba',
  clarify: 'x-ba',
  clarify_auto_resolved: 'x-ba',
  clarify_check: 'x-ba',
  proto: 'x-ui',
  prototype: 'x-ui',
  plan: 'x-fe',
  ai_plan: 'x-fe',
  artifacts: 'x-fe',
  converge: 'x-fe',
  commit: 'x-fe',
  rework: 'x-fe',
  ai_rework: 'x-fe',
  ai_rework_patched: 'x-fe',
  codegen: 'x-fe',
  review: 'x-reviewer',
  ai_review: 'x-reviewer',
  test: 'x-qa',
  verify: 'x-qa',
  verify_ai: 'x-qa',
  qa: 'x-qa',
  build: 'x-ops',
  merge: 'x-ops',
  merge_queue: 'x-ops',
  deploy: 'x-ops',
  ops: 'x-ops',
});

export function formatWorkerStage(stage) {
  const raw = String(stage || '').trim();
  if (!raw) return '执行中';
  const key = raw.toLowerCase();
  return WORKER_STAGE_LABELS[key] || WORKER_STAGE_ALIAS_LABELS[key] || raw;
}

export function workerStageTone(stage) {
  const key = String(stage || '').trim().toLowerCase();
  return WORKER_STAGE_TONES[key] || WORKER_STAGE_ALIAS_TONES[key] || 't-info';
}

// 将毫秒时长格式化为人类易读摘要（#IL2CKE）：36800 → 36.8s，850 → 850ms，125000 → 2m 5s，0/空 → —。
export function formatDurationMs(ms) {
  if (ms === null || ms === undefined || ms === '') return '—';
  const n = Number(ms);
  if (!Number.isFinite(n) || n <= 0) return '—';
  const rounded = Math.round(n);
  if (rounded <= 0) return '—';
  if (rounded < 1000) return `${rounded}ms`;
  if (rounded < 60000) return `${(rounded / 1000).toFixed(1)}s`;
  const totalSec = Math.round(rounded / 1000);
  if (totalSec < 3600) {
    const m = Math.floor(totalSec / 60);
    const s = totalSec % 60;
    return s > 0 ? `${m}m ${s}s` : `${m}m`;
  }
  const h = Math.floor(totalSec / 3600);
  const m = Math.floor((totalSec % 3600) / 60);
  return m > 0 ? `${h}h ${m}m` : `${h}h`;
}

// 容错规范化 GET /api/workers/{id}/history 单条工作记录（#IL2CKE）。
export function normalizeWorkerHistoryRecord(rec) {
  const r = rec && typeof rec === 'object' ? rec : {};
  const str = (v) => String(v ?? '').trim();
  const nonNegInt = (v) => {
    const n = Number(v);
    return Number.isFinite(n) && n > 0 ? Math.round(n) : 0;
  };
  let success = true;
  if (typeof r.success === 'boolean') {
    success = r.success;
  } else if (typeof r.status === 'string') {
    const st = r.status.trim().toLowerCase();
    if (['failed', 'fail', 'error', 'blocked', 'rejected'].includes(st)) {
      success = false;
    }
  }
  const startedAt = str(r.startedAt || r.at);
  const finishedAt = str(r.finishedAt || r.at || r.startedAt);
  return {
    runId: str(r.runId || r.id || r.taskId),
    agentId: str(r.agentId || r.workerId).toLowerCase(),
    unit: str(r.unit || r.pbc || r.unitId),
    unitName: str(r.unitName),
    storyId: str(r.storyId || r.itemId),
    stage: str(r.stage || r.action),
    detail: str(r.detail || r.summary || r.error),
    model: str(r.model),
    success,
    tokens: nonNegInt(r.tokens),
    durationMs: nonNegInt(r.durationMs ?? r.ms ?? r.elapsedMs),
    startedAt,
    finishedAt,
    source: str(r.source),
  };
}

// 统一按阶段/动作返回权威平台员工与模型标注对象（#IL2CKE）。
// 若 opts.workerId 属于 7 名平台员工白名单，优先采用；模型优先取实际执行记录中的 opts.model，缺失时退回 opts.configuredModel。
export function resolveStageWorkerAttribution(stageKey, opts = {}) {
  const options = opts && typeof opts === 'object' ? opts : {};
  const explicitId = String(options.workerId || '').trim().toLowerCase();
  const stageNorm = String(stageKey || '').trim().toLowerCase();
  const resolvedId = PLATFORM_WORKER_META[explicitId]
    ? explicitId
    : (STAGE_WORKER_MAP[stageNorm] || '');
  const meta = resolvedId ? PLATFORM_WORKER_META[resolvedId] : null;
  if (!meta) return null;
  const actualModel = String(options.model || '').trim();
  const configuredModel = String(options.configuredModel || '').trim();
  const model = actualModel || configuredModel;
  const identity = `${meta.name} (${meta.id})`;
  return {
    agentId: meta.id,
    name: meta.name,
    shortName: meta.shortName,
    model,
    label: model ? `${identity} · ${model}` : identity,
  };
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

function buildWorkerStatusFromSummary(id, baseWorker, summary, defaultModel, isSynthesized = false) {
  const base = baseWorker && typeof baseWorker === 'object' ? baseWorker : {};
  const cfg = summary?.config && typeof summary.config === 'object' ? summary.config : null;
  const nextWorker = {
    ...base,
    defaultModel: base.defaultModel || defaultModel || base.model || '',
  };

  if (summary) {
    if (summary.defaultModel) {
      nextWorker.defaultModel = summary.defaultModel;
    } else if (!nextWorker.defaultModel && defaultModel) {
      nextWorker.defaultModel = defaultModel;
    }

    if (summary.model !== undefined) {
      nextWorker.model = summary.model;
    } else if (summary.effectiveModel !== undefined) {
      nextWorker.model = summary.effectiveModel;
    }

    if (summary.modelOverride !== undefined) {
      nextWorker.modelOverride = summary.modelOverride;
    } else if (cfg) {
      nextWorker.modelOverride = cfg.modelOverride ?? '';
    }

    if (summary.systemPromptExtra !== undefined) {
      nextWorker.systemPromptExtra = summary.systemPromptExtra;
    } else if (cfg) {
      nextWorker.systemPromptExtra = cfg.systemPromptExtra ?? '';
    }

    if (summary.maxConcurrency !== undefined) {
      nextWorker.maxConcurrency = summary.maxConcurrency;
    } else if (cfg && typeof cfg.maxConcurrency === 'number') {
      nextWorker.maxConcurrency = cfg.maxConcurrency;
    }

    if (summary.enabled !== undefined) {
      nextWorker.enabled = summary.enabled;
    } else if (cfg && typeof cfg.enabled === 'boolean') {
      nextWorker.enabled = cfg.enabled;
    }

    if (summary.maxReworkRounds !== undefined) {
      nextWorker.maxReworkRounds = summary.maxReworkRounds;
    } else if (cfg && cfg.maxReworkRounds !== undefined) {
      nextWorker.maxReworkRounds = cfg.maxReworkRounds;
    }

    if (summary.reviewStrictness !== undefined) {
      nextWorker.reviewStrictness = summary.reviewStrictness;
    } else if (cfg && cfg.reviewStrictness !== undefined) {
      nextWorker.reviewStrictness = cfg.reviewStrictness;
    }

    if (summary.canRun !== undefined) {
      nextWorker.canRun = summary.canRun;
    } else if (isSynthesized) {
      nextWorker.canRun = Boolean(getPlatformWorkerMeta(id));
    }

    if (Array.isArray(summary.activeTasks)) {
      nextWorker.activeTasks = summary.activeTasks;
    } else if (isSynthesized && !Array.isArray(nextWorker.activeTasks)) {
      nextWorker.activeTasks = [];
    }

    if (typeof summary.activeCount === 'number') {
      nextWorker.activeCount = summary.activeCount;
    } else if (isSynthesized) {
      nextWorker.activeCount = Array.isArray(nextWorker.activeTasks) ? nextWorker.activeTasks.length : 0;
    }

    if (typeof summary.running === 'boolean') {
      nextWorker.running = summary.running;
    } else if (isSynthesized) {
      nextWorker.running = nextWorker.activeCount > 0;
    }

    if (summary.stats && typeof summary.stats === 'object') {
      nextWorker.stats = summary.stats;
    } else if (isSynthesized && !nextWorker.stats) {
      nextWorker.stats = { totalRuns: 0, successRuns: 0, failedRuns: 0, totalTokens: 0 };
    }

    // 当前任务（Gitee #IL2RJ3）：由服务端一次性算好「在哪个单元·工作项·阶段」。
    // 旧部署没有这个字段时保持 undefined，页面据此显示「判不了」，而不是当成空闲。
    if (summary.currentTask && typeof summary.currentTask === 'object') {
      nextWorker.currentTask = summary.currentTask;
    }
  }

  if (isSynthesized) {
    if (nextWorker.model === undefined) {
      nextWorker.model = nextWorker.modelOverride || nextWorker.defaultModel || '';
    }
    if (nextWorker.modelOverride === undefined) nextWorker.modelOverride = '';
    if (nextWorker.systemPromptExtra === undefined) nextWorker.systemPromptExtra = '';
    if (nextWorker.maxConcurrency === undefined) nextWorker.maxConcurrency = DEFAULT_MAX_CONCURRENCY;
    if (nextWorker.enabled === undefined) nextWorker.enabled = true;
    if (id === 'x-fe' && !nextWorker.maxReworkRounds) {
      nextWorker.maxReworkRounds = DEFAULT_MAX_REWORK_ROUNDS;
    }
    if (id === 'x-reviewer' && !nextWorker.reviewStrictness) {
      nextWorker.reviewStrictness = DEFAULT_REVIEW_STRICTNESS;
    }
  }

  return nextWorker;
}

// 将 GET /api/workers/activity 响应合并到平台员工列表投影（无副作用，返回新数组）。
// 同时兼容两种 items 结构：
//   1. 按员工聚合项（含 agentId/id 与 activeTasks/stats/config/running 等）；
//      当 workers 缺少某内置平台员工（如无演示种子数据的洁净环境 GET /api/agents 返回 []）时，
//      自动按摘要合成完整平台员工对象，避免 Agent 工厂显示「平台员工 0 名」。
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
      || (item.config && typeof item.config === 'object')
      || typeof item.running === 'boolean'
      || typeof item.activeCount === 'number'
      || typeof item.maxConcurrency === 'number'
      // 只带 currentTask 的条目也是按员工聚合的摘要（Gitee #IL2RJ3），别当成扁平任务漏掉。
      || (item.currentTask && typeof item.currentTask === 'object');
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
  const seenIds = new Set();

  const mergedExisting = workers.map((agent) => {
    if (!agent || typeof agent !== 'object') return agent;
    const id = String(agent.id || '').trim().toLowerCase();
    if (id) seenIds.add(id);
    const baseWorker = agent.worker && typeof agent.worker === 'object' ? agent.worker : {};
    const summary = summaryByAgent.get(id);
    const flatTasks = flatTasksByAgent.get(id);

    let nextWorker;
    if (summary) {
      nextWorker = buildWorkerStatusFromSummary(id, baseWorker, summary, defaultModel, false);
    } else {
      nextWorker = {
        ...baseWorker,
        defaultModel: baseWorker.defaultModel || defaultModel || baseWorker.model || '',
      };
      if (isFlatTaskResponse) {
        const list = flatTasks || [];
        nextWorker.activeTasks = list;
        nextWorker.activeCount = list.length;
        nextWorker.running = list.length > 0;
      }
    }

    const merged = {
      ...agent,
      worker: nextWorker,
    };
    if (summary) {
      const summaryName = String(summary.name || summary.n || '').trim();
      const summarySpe = String(summary.spe || '').trim();
      const summaryPrompt = String(summary.prompt || '').trim();
      const summaryRole = String(summary.role || '').trim();
      if (!merged.n && summaryName) merged.n = summaryName;
      if (!merged.spe && summarySpe) merged.spe = summarySpe;
      if (!merged.prompt && summaryPrompt) merged.prompt = summaryPrompt;
      if (!merged.role && summaryRole) merged.role = summaryRole;
    }
    return merged;
  });

  if (!isSummaryResponse) {
    return mergedExisting;
  }

  const synthesized = [];
  for (const [id, summary] of summaryByAgent.entries()) {
    if (seenIds.has(id)) continue;
    const meta = getPlatformWorkerMeta(id);
    const displayName = String(summary.name || summary.n || meta?.name || id).trim();
    const spe = String(summary.spe || meta?.duty || '').trim();
    const prompt = String(summary.prompt || '').trim();
    const role = String(summary.role || '').trim();
    synthesized.push({
      id,
      n: displayName,
      name: displayName,
      spe,
      prompt,
      role,
      product: false,
      worker: buildWorkerStatusFromSummary(id, {}, summary, defaultModel, true),
    });
  }

  if (!synthesized.length) {
    return mergedExisting;
  }
  return [...mergedExisting, ...sortPlatformWorkers(synthesized)];
}

// 兼容尚未升级 Wave 1 后端的旧部署：404 / 405 / 501 视为接口未启用，静默降级。
export function isWorkerApiUnsupportedError(err) {
  const code = Number(err?.status || err?.httpStatus || 0);
  return code === 404 || code === 405 || code === 501;
}
