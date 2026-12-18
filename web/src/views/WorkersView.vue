<script setup>
// Agent 工厂（v3.1 / #IL2BY8）：把「生产 Agent 的人」和「被交付的 Agent」分开。
//
//   平台员工：需求分析 / 原型设计 / 架构设计 / 方案编码 / 独立审码 / 测试验收 / 构建发布，固定 7 名，
//             支持单员工独立配置（模型覆盖、并发上限、补充提示词、岗位专属参数）、
//             实时多任务执行态卡片与消耗统计；不对外交付、不单独打 tag。
//   交付的 Agent：客户拿到手的那一屏工具，随交付单元走四阶段、有评测集、
//             能进发布批次——升级它就是一次交付。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import WorkerConfigModal from '../components/WorkerConfigModal.vue';
import { S, navigateWorkbench, refresh, toast } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import {
  DEFAULT_MAX_CONCURRENCY,
  MAX_SYSTEM_PROMPT_EXTRA,
  activeCountOfWorker,
  activeTasksOfWorker,
  clampWorkerConcurrency,
  effectiveWorkerModel,
  formatDurationMs,
  formatElapsedDuration,
  formatTokenCount,
  formatWorkerStage,
  formatWorkerStats,
  getPlatformWorkerMeta,
  isWorkerApiUnsupportedError,
  mergeWorkerActivity,
  normalizeWorkerHistoryRecord,
  reviewStrictnessMeta,
  sortPlatformWorkers,
  workerStageTone,
  workerStatusMeta,
} from '../workerFactory.js';
import { formatLocalTime } from '../sessionClient.js';
import {
  UNKNOWN_TEXT,
  agentConversationHref,
  canStartAgentConversation,
  currentTaskFields,
  productAgentCurrentTask,
  workerCurrentTask,
} from '../agentFactory.js';

const STAGES = ['方案', '原型', '构建', '验证'];

// ── 平台员工实时运行态与配置弹窗状态 ───────────────────────────────
const activitySnapshot = ref(null);
const activitySupported = ref(true);
const activityRefreshing = ref(false);
const nowMs = ref(Date.now());
const configTargetId = ref('');
const expandedPromptIds = ref({});
const expandedHistoryIds = ref({});
const historyByAgent = ref({});
const expandedHistoryDetailKeys = ref({});

const HISTORY_STATUS_FILTERS = [
  { key: 'all', label: '全部' },
  { key: 'success', label: '成功' },
  { key: 'failed', label: '失败' },
];
const HISTORY_DEFAULT_LIMIT = 30;

const ACTIVE_POLL_INTERVAL_MS = 2500;
const IDLE_POLL_INTERVAL_MS = 5000;

let mounted = false;
let activityAbort = null;
let activityReqSeq = 0;
let activityPollTimer = null;
let clockTimer = null;
const historyAborts = new Map();
const historyReqSeqs = new Map();

const products = computed(() => (Array.isArray(S.agents) ? S.agents : []).filter((a) => a && a.product));
const rawWorkers = computed(() => (Array.isArray(S.agents) ? S.agents : []).filter((a) => a && !a.product));
const mergedWorkers = computed(() => mergeWorkerActivity(rawWorkers.value, activitySnapshot.value));
const workers = computed(() => sortPlatformWorkers(mergedWorkers.value));

const platformDefaultModel = computed(() => {
  const fromActivity = String(activitySnapshot.value?.defaultModel || '').trim();
  if (fromActivity) return fromActivity;
  for (const w of workers.value) {
    const def = String(w?.worker?.defaultModel || '').trim();
    if (def) return def;
  }
  for (const w of workers.value) {
    const m = String(w?.worker?.model || '').trim();
    if (m) return m;
  }
  return '';
});

const enabledWorkerCount = computed(() => workers.value.filter((a) => a.worker?.enabled !== false).length);
const runningWorkerCount = computed(() => workers.value.filter((a) => activeCountOfWorker(a.worker) > 0).length);
const totalActiveTaskCount = computed(() => (
  workers.value.reduce((sum, a) => sum + activeCountOfWorker(a.worker), 0)
));
const hasActiveTasks = computed(() => totalActiveTaskCount.value > 0);

const configTarget = computed(() => (
  workers.value.find((a) => a.id === configTargetId.value) || null
));

function workerDuty(a) {
  return getPlatformWorkerMeta(a?.id)?.duty || a?.spe || '';
}

function workerDisplayName(a) {
  return a?.n || a?.name || getPlatformWorkerMeta(a?.id)?.name || a?.id || '';
}

function workerModel(a) {
  return effectiveWorkerModel(a?.worker, platformDefaultModel.value);
}

function hasCustomModel(a) {
  return Boolean(String(a?.worker?.modelOverride || '').trim());
}

function workerConcurrency(a) {
  return clampWorkerConcurrency(a?.worker?.maxConcurrency, DEFAULT_MAX_CONCURRENCY);
}

function workerStatus(a) {
  return workerStatusMeta(a?.worker, platformDefaultModel.value);
}

function workerTasks(a) {
  return activeTasksOfWorker(a?.worker);
}

function workerStats(a) {
  return formatWorkerStats(a?.worker?.stats);
}

// 「当前在做什么」（Gitee #IL2RJ3）：单元 · 工作项 · 阶段三段各有各的判据，
// 读不到的格子写「判不了」，不拿别的格子顶上，也不把整行藏起来。
function workerCurrentFields(a) {
  return currentTaskFields(workerCurrentTask(a?.worker));
}

function workerCurrentRunning(a) {
  return Boolean(workerCurrentTask(a?.worker).running);
}

// 阶段沿用工卡既有的说法（manual → 手动派发），但「判不了」不拿去查表：
// 那是读不到证据的结论，不是某个阶段名，查不到就原样显示。
function workerCurrentStage(a) {
  const stage = workerCurrentFields(a).stage;
  return stage === UNKNOWN_TEXT ? stage : formatWorkerStage(stage);
}

// 交付 Agent 的当前任务：挂在哪个单元、走到五阶段哪一步；工作项没有可比对的证据，
// 那一格如实写判不了（见 agentFactory.productAgentCurrentTask 的判断依据）。
function productCurrentFields(a) {
  return currentTaskFields(productAgentCurrentTask(a, unitOf(a)));
}

function conversationHrefOf(a) {
  return agentConversationHref(a?.id);
}

function canConverse(a) {
  return canStartAgentConversation(a);
}

function baseWorkerPrompt(a) {
  return String(a?.prompt || '').trim();
}

function extraWorkerPrompt(a) {
  return String(a?.worker?.systemPromptExtra || '').trim();
}

function hasExtraPrompt(a) {
  return Boolean(extraWorkerPrompt(a));
}

function isPromptExpanded(id) {
  return Boolean(id && expandedPromptIds.value[id]);
}

function toggleWorkerPrompt(id) {
  if (!id) return;
  expandedPromptIds.value = {
    ...expandedPromptIds.value,
    [id]: !expandedPromptIds.value[id],
  };
}

function isHistoryExpanded(id) {
  return Boolean(id && expandedHistoryIds.value[id]);
}

function workerHistoryState(id) {
  const cur = id ? historyByAgent.value[id] : null;
  return {
    loading: false,
    unsupported: false,
    error: '',
    statusFilter: 'all',
    total: 0,
    items: [],
    stats: null,
    ...(cur || {}),
  };
}

function setWorkerHistoryState(id, patch) {
  if (!id) return;
  historyByAgent.value = {
    ...historyByAgent.value,
    [id]: {
      ...workerHistoryState(id),
      ...patch,
    },
  };
}

function abortWorkerHistory(id) {
  const ctrl = historyAborts.get(id);
  if (ctrl) {
    ctrl.abort();
    historyAborts.delete(id);
  }
}

async function loadWorkerHistory(id, { silent = false, status } = {}) {
  if (!id) return;
  const prev = workerHistoryState(id);
  const statusFilter = status !== undefined ? status : (prev.statusFilter || 'all');
  abortWorkerHistory(id);
  const seq = (historyReqSeqs.get(id) || 0) + 1;
  historyReqSeqs.set(id, seq);
  const ctrl = new AbortController();
  historyAborts.set(id, ctrl);

  setWorkerHistoryState(id, {
    statusFilter,
    loading: silent ? prev.loading : true,
    error: silent ? prev.error : '',
  });

  try {
    const out = await api.workerHistory(
      id,
      { limit: HISTORY_DEFAULT_LIMIT, status: statusFilter },
      ctrl.signal,
    );
    if (historyReqSeqs.get(id) !== seq || ctrl.signal.aborted) return;
    const rawItems = Array.isArray(out?.items) ? out.items : [];
    const items = rawItems.map(normalizeWorkerHistoryRecord);
    const reportedTotal = Number(out?.total);
    const total = Number.isFinite(reportedTotal) && reportedTotal >= 0
      ? Math.round(reportedTotal)
      : items.length;
    setWorkerHistoryState(id, {
      loading: false,
      unsupported: false,
      error: '',
      statusFilter,
      total,
      items,
      stats: out?.stats || null,
    });
  } catch (e) {
    if (historyReqSeqs.get(id) !== seq || ctrl.signal.aborted) return;
    if (isWorkerApiUnsupportedError(e)) {
      setWorkerHistoryState(id, {
        loading: false,
        unsupported: true,
        error: '',
        statusFilter,
        total: 0,
        items: [],
        stats: null,
      });
    } else {
      setWorkerHistoryState(id, {
        loading: false,
        unsupported: false,
        error: e?.message || '工作记录读取失败',
        statusFilter,
      });
    }
  } finally {
    if (historyReqSeqs.get(id) === seq) {
      historyAborts.delete(id);
    }
  }
}

function toggleWorkerHistory(id) {
  if (!id) return;
  const next = !expandedHistoryIds.value[id];
  expandedHistoryIds.value = {
    ...expandedHistoryIds.value,
    [id]: next,
  };
  if (next) {
    loadWorkerHistory(id);
  } else {
    abortWorkerHistory(id);
  }
}

function setHistoryStatusFilter(id, nextStatus) {
  if (!id) return;
  loadWorkerHistory(id, { status: nextStatus });
}

function refreshOpenWorkerHistories() {
  for (const [id, open] of Object.entries(expandedHistoryIds.value)) {
    if (!open) continue;
    if (workerHistoryState(id).unsupported) continue;
    loadWorkerHistory(id, { silent: true });
  }
}

function historyRecordKey(agentId, rec, idx) {
  return `${agentId}:${rec.runId || `${rec.storyId || 'run'}-${rec.stage || ''}-${idx}`}`;
}

function isHistoryDetailExpanded(key) {
  return Boolean(key && expandedHistoryDetailKeys.value[key]);
}

function toggleHistoryDetail(key) {
  if (!key) return;
  expandedHistoryDetailKeys.value = {
    ...expandedHistoryDetailKeys.value,
    [key]: !expandedHistoryDetailKeys.value[key],
  };
}

function formatHistoryRecordMeta(rec) {
  const parts = [];
  if (rec.durationMs > 0) parts.push(formatDurationMs(rec.durationMs));
  if (rec.tokens > 0) parts.push(`${formatTokenCount(rec.tokens)} tok`);
  const ts = rec.finishedAt || rec.startedAt;
  if (ts) parts.push(formatLocalTime(ts));
  return parts.length ? parts.join(' · ') : '—';
}

function canDispatchManual(a) {
  if (!a?.worker?.canRun) return false;
  if (a.worker?.enabled === false) return false;
  if (!workerModel(a)) return false;
  if (submitting.value) return false;
  const active = activeCountOfWorker(a.worker);
  const limit = workerConcurrency(a);
  if (active >= limit) return false;
  return true;
}

function unitDisplayName(unitId) {
  const id = String(unitId || '').trim();
  if (!id) return '';
  const hit = S.units.find((u) => u.id === id);
  return hit ? hit.name : id;
}

function canJumpToTaskItem(t) {
  return Boolean(String(t?.unit || '').trim() && String(t?.storyId || '').trim());
}

function openTaskItem(t) {
  if (!canJumpToTaskItem(t)) return;
  navigateWorkbench({
    view: 'item',
    unitId: String(t.unit).trim(),
    itemId: String(t.storyId).trim(),
  });
}

function openConfigModal(a) {
  if (!a?.id) return;
  configTargetId.value = a.id;
}

function closeConfigModal() {
  configTargetId.value = '';
}

async function loadWorkerActivity(force = false) {
  if (!activitySupported.value && !force) return;
  if (activityAbort) {
    activityAbort.abort();
    activityAbort = null;
  }
  const seq = ++activityReqSeq;
  const ctrl = new AbortController();
  activityAbort = ctrl;
  activityRefreshing.value = true;
  try {
    const out = await api.workerActivity(ctrl.signal);
    if (seq !== activityReqSeq || ctrl.signal.aborted) return;
    activitySupported.value = true;
    activitySnapshot.value = out || null;
  } catch (e) {
    if (seq !== activityReqSeq || ctrl.signal.aborted) return;
    // 旧后端未实现 /api/workers/activity 时静默降级，沿用 /api/agents 投影不报错。
    if (isWorkerApiUnsupportedError(e)) {
      activitySupported.value = false;
      activitySnapshot.value = null;
    }
  } finally {
    if (seq === activityReqSeq) {
      activityRefreshing.value = false;
      activityAbort = null;
    }
  }
}

async function onWorkerConfigSaved() {
  await refresh();
  await loadWorkerActivity(true);
}

function stopLiveTimers() {
  if (activityPollTimer) {
    clearInterval(activityPollTimer);
    activityPollTimer = null;
  }
  if (clockTimer) {
    clearInterval(clockTimer);
    clockTimer = null;
  }
}

function syncLiveTimers() {
  stopLiveTimers();
  if (!mounted) return;
  if (hasActiveTasks.value) {
    nowMs.value = Date.now();
    clockTimer = setInterval(() => {
      nowMs.value = Date.now();
    }, 1000);
    if (activitySupported.value) {
      activityPollTimer = setInterval(() => {
        loadWorkerActivity();
      }, ACTIVE_POLL_INTERVAL_MS);
    }
    return;
  }
  // 空闲态在页面挂载期间保留 5s 轻量兜底轮询，弥补跨页签或 SSE 抖动带来的首帧延迟。
  if (activitySupported.value) {
    activityPollTimer = setInterval(() => {
      loadWorkerActivity();
    }, IDLE_POLL_INTERVAL_MS);
  }
}

// ── 手动派发任务 ──────────────────────────────────────────────────
const selectedId = ref('');
const selected = computed(() => workers.value.find((a) => a.id === selectedId.value));
const task = ref('');
const unit = ref('');
const submitting = ref(false);
const result = ref(null);
const error = ref('');
const availableUnits = computed(() => S.units.filter((u) => u.proj === S.projId));

function choose(a) {
  if (!canDispatchManual(a)) return;
  selectedId.value = a.id;
  task.value = '';
  unit.value = '';
  result.value = null;
  error.value = '';
}

async function run() {
  const a = selected.value;
  if (!a || !canDispatchManual(a) || !task.value.trim()) return;
  submitting.value = true;
  result.value = null;
  error.value = '';
  try {
    result.value = await api.runWorker(a.id, { task: task.value, unit: unit.value });
  } catch (e) {
    error.value = e.message;
  } finally {
    submitting.value = false;
    await refresh();
    await loadWorkerActivity();
    refreshOpenWorkerHistories();
  }
}

// ── 交付的 Agent ──────────────────────────────────────────────────
function openAgent(id) {
  S.agentId = id;
  S.agTab = '0';
  S.view = 'agent';
}
function unitOf(a) {
  return S.units.find((u) => u.agentId === a.id) || null;
}
function delivered(a) {
  const u = unitOf(a);
  return !!(u && u.headTag) || !!a.published;
}
const ev = computed(() => products.value.reduce((n, x) => n + (x.eval ? x.eval[0] : 0), 0));
const en = computed(() => products.value.reduce((n, x) => n + (x.eval ? x.eval[1] : 0), 0));
const rate = computed(() => (en.value ? Math.round((ev.value / en.value) * 100) + '%' : '—'));
const deliveredCount = computed(() => products.value.filter(delivered).length);

const kpiCards = computed(() => [
  {
    key: 'workers',
    label: '平台员工',
    value: `${workers.value.length} 名`,
    sub: `已启用 ${enabledWorkerCount.value} 名`,
    color: 'var(--tx-2)',
    testId: 'workers-kpi-total',
  },
  {
    key: 'live',
    label: '运行中员工 / 活跃任务',
    value: `${runningWorkerCount.value} 人 / ${totalActiveTaskCount.value} 任务`,
    sub: totalActiveTaskCount.value > 0 ? '实时同步中' : '当前全员空闲',
    color: totalActiveTaskCount.value > 0 ? 'var(--warn)' : 'var(--tx-7)',
    testId: 'workers-live-kpi',
  },
  {
    key: 'products',
    label: '交付的 Agent',
    value: `${products.value.length} 个`,
    sub: '',
    color: 'var(--purple)',
    testId: 'workers-kpi-products',
  },
  {
    key: 'inProgress',
    label: '在产',
    value: `${products.value.filter((a) => !delivered(a)).length} 个`,
    sub: '',
    color: 'var(--warn)',
    testId: 'workers-kpi-wip',
  },
  {
    key: 'delivered',
    label: '已交付',
    value: `${deliveredCount.value} 个`,
    sub: '',
    color: 'var(--ok)',
    testId: 'workers-kpi-delivered',
  },
  {
    key: 'eval',
    label: '评测通过率',
    value: rate.value,
    sub: '',
    color: 'var(--info)',
    testId: 'workers-kpi-eval',
  },
]);

// ── ISS-16 经验规则 ────────────────────────────────────────────────
// 四类规则按固定顺序分组（口径 / 环境约束 / 操作约束 / 反例），与后端
// domain.RuleCategories 一致。页面只读投影：生效规则带版本与出处 dispatch，
// 候选（草稿）单独一组——候选不是规则，不能混进「生效」里。
//
// 写操作只有「提案 / 回滚」两个按钮走 API；生效（activate）需要一条已批准的 L2 拍板，
// 页面不提供一键生效：那会把「人审」降级成一个按钮。经验卡负责让人看见
// 「哪些候选在等拍板、当前生效的是哪版、最近一轮用了哪版」。
const RULE_GROUPS = [
  ['caliber', '口径'],
  ['environment', '环境约束'],
  ['operation', '操作约束'],
  ['counterexample', '反例'],
];
const rules = ref([]);
const rulesError = ref('');
const rulesLoading = ref(false);
const ruleDraft = ref({ id: '', category: 'caliber', text: '', dispatchId: '' });
const ruleSubmitting = ref(false);

const effectiveRules = computed(() => rules.value.filter((r) => r.effective));
const candidateRules = computed(() => rules.value.filter((r) => !r.effective));
// 生效版本记录在 versions 里；经验卡只展示「批准人」这类摘要，正文用规则本身的 text。
function effectiveVersionOf(rule) {
  return (rule.versions || []).find((v) => v.version === rule.effectiveVersion) || null;
}
function rulesOf(list, category) {
  return list.filter((r) => r.category === category);
}
const appliedStamp = ref(null);

async function loadRules() {
  if (!S.projId) {
    rules.value = [];
    appliedStamp.value = null;
    return;
  }
  rulesLoading.value = true;
  rulesError.value = '';
  try {
    const out = await api.rules(S.projId);
    rules.value = out.rules || [];
    appliedStamp.value = out.applied || null;
  } catch (e) {
    // 读不到就如实说「读不到」，不拿上一份投影假装是现在。
    rulesError.value = e.message;
  } finally {
    rulesLoading.value = false;
  }
}

async function proposeRule() {
  const draft = ruleDraft.value;
  if (!S.projId || ruleSubmitting.value) return;
  if (!draft.id.trim() || !draft.text.trim() || !draft.dispatchId.trim()) {
    rulesError.value = '规则标识、正文与出处 dispatch 都不能为空';
    return;
  }
  ruleSubmitting.value = true;
  rulesError.value = '';
  try {
    await api.proposeRule(S.projId, {
      id: draft.id.trim(),
      category: draft.category,
      text: draft.text.trim(),
      dispatchId: draft.dispatchId.trim(),
    });
    ruleDraft.value = { id: '', category: draft.category, text: '', dispatchId: '' };
    toast('规则候选已提交，等待人审拍板');
    await loadRules();
  } catch (e) {
    rulesError.value = e.message;
  } finally {
    ruleSubmitting.value = false;
  }
}

async function rollbackRule(rule) {
  if (!S.projId || ruleSubmitting.value) return;
  const reason = window.prompt('回滚理由（会进账本，事后可复核）', '');
  if (reason === null) return;
  ruleSubmitting.value = true;
  rulesError.value = '';
  try {
    const out = await api.rollbackRule(S.projId, rule.id, { reason });
    toast(out.effectiveVersion ? '已回滚到 v' + out.effectiveVersion : '已回滚，规则回到草稿态');
    await loadRules();
    await refresh();
  } catch (e) {
    rulesError.value = e.message;
  } finally {
    ruleSubmitting.value = false;
  }
}

// 订阅 SSE 直通计数器（worker.activity / worker.config.updated），毫秒级刷新运行态。
watch(() => S.workerActivityTick, () => {
  if (activitySupported.value) loadWorkerActivity();
  refreshOpenWorkerHistories();
});

// 订阅全页投影刷新与活跃任务态，保持实时同步。
watch(() => S.tick, () => {
  if (activitySupported.value) loadWorkerActivity();
});

watch(() => S.projId, () => {
  loadRules();
});

watch([hasActiveTasks, activitySupported], () => {
  syncLiveTimers();
});

onMounted(async () => {
  mounted = true;
  loadRules();
  await loadWorkerActivity();
  if (mounted) syncLiveTimers();
});

onBeforeUnmount(() => {
  mounted = false;
  stopLiveTimers();
  if (activityAbort) {
    activityAbort.abort();
    activityAbort = null;
  }
  for (const ctrl of historyAborts.values()) {
    ctrl.abort();
  }
  historyAborts.clear();
});
</script>

<template>
  <PageHeader
    title="Agent 工厂"
    sub="员工是平台自带的执行者（支持按岗位独立配置模型、并发上限与提示词）；被交付、被评测、被版本化的是他们生产出来的 Agent。"
  />

  <div class="wf-kpi-grid">
    <div
      v-for="x in kpiCards"
      :key="x.key"
      class="card tight wf-kpi-card"
      :data-testid="x.testId"
    >
      <div class="small muted wf-kpi-label">{{ x.label }}</div>
      <div class="wf-kpi-val" :style="{ color: x.color }">{{ x.value }}</div>
      <div v-if="x.sub" class="small muted wf-kpi-sub">{{ x.sub }}</div>
    </div>
  </div>

  <!-- 交付的 Agent：产物，可点开看四阶段与版本 -->
  <div class="card">
    <div class="ch">
      <span v-html="icon('robot')" /><h3>交付的 Agent</h3>
      <span class="spacer" />
      <span class="small muted">点开看四阶段 + 版本</span>
    </div>
    <div v-if="!products.length" class="small muted">这个演示项目里还没有交付的 Agent。</div>
    <div v-for="a in products" :key="a.id" class="agent-row" @click="openAgent(a.id)">
      <div style="min-width: 0; flex: 1">
        <div class="row wrap" style="gap: 7px">
          <span style="font-size: 13px; font-weight: 600; color: var(--tx-1)">{{ a.n }}</span>
          <span class="tag t-purple" style="font-size: 9px">产物</span>
          <span class="mono small" style="color: var(--info)">v{{ a.ver }}</span>
          <span v-if="delivered(a)" class="tag t-ok" style="font-size: 9px">已交付</span>
        </div>
        <div class="small muted" style="margin-top: 3px">
          所属单元 {{ unitOf(a) ? unitOf(a).name : '—' }} · {{ (a.tools || []).length }} 个工具 · {{ a.model }}
        </div>
        <!-- 当前任务（Gitee #IL2RJ3）：交付 Agent 能核对的是所属单元与五阶段进度；
             工作项没有可比对的证据，那一格如实写「判不了」。 -->
        <div class="wf-current-task" :data-testid="'agent-current-task-' + a.id">
          <span class="wf-current-label">当前任务</span>
          <span class="tag t-gray" :title="productCurrentFields(a).unit">{{ productCurrentFields(a).unit }}</span>
          <span class="tag t-warn">工作项 {{ productCurrentFields(a).story }}</span>
          <span class="tag t-info">{{ productCurrentFields(a).stage }}</span>
        </div>
      </div>
      <div class="hide-sm" style="display: inline-flex; gap: 8px; align-items: center">
        <span
          v-for="(s, i) in (a.st || []).slice(0, 4)"
          :key="i"
          style="display: inline-flex; align-items: center; gap: 3px; font-size: 9.5px"
          :style="{ color: s === 'todo' ? 'var(--tx-12)' : 'var(--tx-6)' }"
        >
          <span :style="'width:6px;height:6px;border-radius:50%;background:' + (s === 'done' ? 'var(--ok)' : s === 'doing' ? 'var(--warn)' : 'var(--line-i)')" />{{ STAGES[i] }}
        </span>
      </div>
      <div style="text-align: right; min-width: 88px">
        <div class="small" :style="{ color: a.eval[0] === a.eval[1] ? 'var(--ok)' : 'var(--warn)' }">{{ a.eval[0] }}/{{ a.eval[1] }} 评测</div>
        <div class="small muted">{{ a.cost }}</div>
      </div>
      <!-- 对话入口（Gitee #IL2RJ3）：直接和这位 Agent 说话，不在卡片里展开输入框。
           点击冒泡会被外层 openAgent 抢走，所以这里显式 stop。 -->
      <a
        v-if="canConverse(a)"
        class="btn tiny ghost wf-converse-btn"
        :href="conversationHrefOf(a)"
        :data-testid="'agent-converse-btn-' + a.id"
        :title="'和新开的 ' + (a.n || a.id) + ' 会话说话'"
        @click.stop
      >对话</a>
      <span class="small" style="color: var(--tx-10)" v-html="icon('chev', 13)" />
    </div>
  </div>

  <!-- 平台员工（7 名固定顺序 + 独立配置 + 实时多任务执行态 + 消耗统计） -->
  <div class="card" data-testid="platform-workers-card">
    <div class="ch">
      <span v-html="icon('users')" /><h3>平台员工</h3>
      <span class="tag t-gray" style="font-size: 10px">{{ workers.length }} 名</span>
      <span v-if="totalActiveTaskCount > 0" class="tag t-warn" style="font-size: 10px">
        <span class="wf-pulse-dot" /> 活跃任务 {{ totalActiveTaskCount }}
      </span>
      <span class="spacer" />
      <button
        type="button"
        class="btn tiny ghost"
        :disabled="activityRefreshing"
        data-testid="workers-refresh-activity-btn"
        @click="loadWorkerActivity(true)"
      >
        <span v-html="icon('refresh', 11)" /> {{ activityRefreshing ? '刷新中…' : '刷新运行态' }}
      </button>
    </div>

    <div v-if="!workers.length" class="small muted">
      {{ activityRefreshing ? '正在加载平台员工…' : '暂无已登记的平台员工。' }}
    </div>

    <div class="wf-worker-list">
      <div
        v-for="a in workers"
        :key="a.id"
        class="wf-worker-card"
        :class="{
          running: workerStatus(a).running,
          disabled: a.worker?.enabled === false,
        }"
        :data-worker="a.id"
      >
        <div class="wf-worker-main">
          <div class="wf-worker-info">
            <div class="wf-worker-top">
              <span class="wf-worker-name">{{ workerDisplayName(a) }}</span>
              <span class="mono wf-worker-id">{{ a.id }}</span>
              <span
                class="tag"
                :class="workerStatus(a).tone"
                :data-testid="'worker-status-' + a.id"
              >
                <span v-if="workerStatus(a).running" class="wf-pulse-dot" />
                {{ workerStatus(a).label }}
              </span>
              <span
                v-if="a.worker?.enabled === false && workerStatus(a).running"
                class="tag t-err"
                style="font-size: 9.5px"
              >已停用</span>
              <span
                class="tag t-gray mono"
                style="font-size: 10px"
                :data-testid="'worker-concurrency-' + a.id"
              >并发 {{ workerConcurrency(a) }}</span>
              <span
                v-if="a.id === 'x-fe' && a.worker?.maxReworkRounds"
                class="tag t-gray"
                style="font-size: 10px"
              >修复上限 {{ a.worker.maxReworkRounds }} 轮</span>
              <span
                v-if="a.id === 'x-reviewer' && a.worker?.reviewStrictness"
                class="tag t-purple"
                style="font-size: 10px"
              >评审·{{ reviewStrictnessMeta(a.worker.reviewStrictness).shortLabel }}</span>
              <button
                v-if="hasExtraPrompt(a)"
                type="button"
                class="tag t-info wf-prompt-badge-btn"
                style="font-size: 10px"
                :title="isPromptExpanded(a.id) ? '点击收起提示词' : '点击展开查看提示词'"
                @click="toggleWorkerPrompt(a.id)"
              >含补充提示词</button>
            </div>

            <div class="small muted wf-worker-duty">{{ workerDuty(a) }}</div>

            <!-- 当前任务（Gitee #IL2RJ3）：单元 · 工作项 · 阶段三段分开显示；读不到的格子
                 写「判不了」，不拿别的格子顶上。running 时标「执行中」，否则是「最近一次」。 -->
            <div
              class="wf-current-task"
              :data-testid="'worker-current-task-' + a.id"
            >
              <span class="wf-current-label">{{ workerCurrentRunning(a) ? '当前任务' : '最近一次' }}</span>
              <span class="tag t-gray wf-current-unit" :title="workerCurrentFields(a).unit">{{ workerCurrentFields(a).unit }}</span>
              <span class="tag t-warn wf-current-story">{{ workerCurrentFields(a).story }}</span>
              <span class="tag t-info wf-current-stage">{{ workerCurrentStage(a) }}</span>
              <span v-if="!workerCurrentRunning(a)" class="small muted wf-current-hint">已结束</span>
            </div>

            <div class="wf-worker-meta">
              <span class="wf-model-chip">
                <span class="small muted">生效模型</span>
                <span class="mono wf-model-name" :data-testid="'worker-model-' + a.id">
                  {{ workerModel(a) || '未接入' }}
                </span>
                <span
                  v-if="hasCustomModel(a)"
                  class="tag t-accent"
                  style="font-size: 9.5px"
                  :data-testid="'worker-custom-model-badge-' + a.id"
                >自定义模型</span>
              </span>
              <span
                v-if="workerStats(a)"
                class="small muted wf-stats-text"
                :data-testid="'worker-stats-' + a.id"
              >
                {{ workerStats(a).summary }}
              </span>
            </div>
          </div>

          <div class="wf-worker-actions">
            <button
              type="button"
              class="btn small ghost wf-prompt-toggle"
              :class="{ on: isPromptExpanded(a.id) }"
              :aria-expanded="isPromptExpanded(a.id)"
              :data-testid="'worker-prompt-toggle-' + a.id"
              @click="toggleWorkerPrompt(a.id)"
            >
              <span v-html="icon('doc', 12)" />
              {{ isPromptExpanded(a.id) ? '收起提示词' : '查看提示词' }}
            </button>
            <button
              type="button"
              class="btn small ghost wf-history-toggle"
              :class="{ on: isHistoryExpanded(a.id) }"
              :aria-expanded="isHistoryExpanded(a.id)"
              :data-testid="'worker-history-toggle-' + a.id"
              @click="toggleWorkerHistory(a.id)"
            >
              <span v-html="icon('clock', 12)" />
              {{ isHistoryExpanded(a.id) ? '收起记录' : '工作记录' }}
            </button>
            <!-- 对话入口（Gitee #IL2RJ3）：直接和这一位说话；停用或未登记时不给入口。 -->
            <a
              v-if="canConverse(a)"
              class="btn small ghost wf-converse-btn"
              :href="conversationHrefOf(a)"
              :data-testid="'worker-converse-btn-' + a.id"
              :title="'和新开的 ' + workerDisplayName(a) + ' 会话说话'"
            >对话</a>
            <button
              type="button"
              class="btn small"
              :data-testid="'worker-config-btn-' + a.id"
              @click="openConfigModal(a)"
            >
              配置
            </button>
            <button
              type="button"
              class="btn small"
              :data-testid="'worker-dispatch-btn-' + a.id"
              :disabled="!canDispatchManual(a)"
              @click="choose(a)"
            >
              派发任务
            </button>
          </div>
        </div>

        <!-- 实时活跃任务展开条 -->
        <div
          v-if="workerTasks(a).length"
          class="wf-active-tasks"
          :data-testid="'worker-active-tasks-' + a.id"
        >
          <div class="wf-active-tasks-hd small muted">
            正在执行（{{ workerTasks(a).length }}）
          </div>
          <div class="wf-task-list">
            <component
              :is="canJumpToTaskItem(t) ? 'button' : 'div'"
              v-for="(t, idx) in workerTasks(a)"
              :key="t.taskId || `${a.id}-${t.storyId || idx}`"
              :type="canJumpToTaskItem(t) ? 'button' : undefined"
              class="wf-task-pill"
              :class="{ clickable: canJumpToTaskItem(t) }"
              :data-testid="t.taskId ? 'worker-active-task-' + t.taskId : undefined"
              @click="canJumpToTaskItem(t) && openTaskItem(t)"
            >
              <span v-if="t.unit" class="tag t-gray wf-task-unit">{{ unitDisplayName(t.unit) }}</span>
              <span v-if="t.storyId" class="mono wf-task-story">{{ t.storyId }}</span>
              <span class="tag" :class="workerStageTone(t.stage)" style="font-size: 9.5px">
                {{ formatWorkerStage(t.stage) }}
              </span>
              <span v-if="t.detail" class="small wf-task-detail">{{ t.detail }}</span>
              <span class="spacer" />
              <span v-if="t.startedAt" class="mono small muted wf-task-meta">
                {{ formatElapsedDuration(t.startedAt, nowMs) }}
              </span>
              <span v-if="t.model" class="mono small muted wf-task-meta">{{ t.model }}</span>
              <span v-if="canJumpToTaskItem(t)" class="wf-task-arrow" title="前往工作项详情">→</span>
            </component>
          </div>
        </div>

        <!-- 卡片内一键直览提示词区块（基础职责提示词 + 补充系统提示词） -->
        <div
          v-if="isPromptExpanded(a.id)"
          class="wf-prompt-panel"
          :data-testid="'worker-prompt-panel-' + a.id"
        >
          <div v-if="baseWorkerPrompt(a)" class="wf-prompt-block">
            <div class="wf-prompt-hd">
              <span class="wf-prompt-title">基础职责提示词</span>
              <span class="mono small muted">{{ baseWorkerPrompt(a).length }} 字</span>
            </div>
            <pre class="wf-prompt-pre">{{ baseWorkerPrompt(a) }}</pre>
          </div>

          <div class="wf-prompt-block">
            <div class="wf-prompt-hd">
              <span class="wf-prompt-title">补充系统提示词</span>
              <span class="mono small muted">{{ extraWorkerPrompt(a).length }} / {{ MAX_SYSTEM_PROMPT_EXTRA }} 字</span>
              <span class="spacer" />
              <button
                type="button"
                class="btn tiny ghost"
                :data-testid="'worker-prompt-edit-btn-' + a.id"
                @click="openConfigModal(a)"
              >
                <span v-html="icon('edit', 11)" /> 编辑配置
              </button>
            </div>
            <pre v-if="hasExtraPrompt(a)" class="wf-prompt-pre wf-prompt-pre-extra">{{ extraWorkerPrompt(a) }}</pre>
            <div v-else class="small muted wf-prompt-empty">
              未设置补充系统提示词，点击「编辑配置」可为该员工追加专属约束与上下文指令。
            </div>
          </div>
        </div>

        <!-- 卡片内员工工作记录直查面板（#IL2CKE） -->
        <div
          v-if="isHistoryExpanded(a.id)"
          class="wf-history-panel"
          :data-testid="'worker-history-panel-' + a.id"
        >
          <div class="wf-history-toolbar">
            <div class="wf-history-filters" role="group" aria-label="工作记录状态筛选">
              <button
                v-for="opt in HISTORY_STATUS_FILTERS"
                :key="opt.key"
                type="button"
                class="wf-history-filter-pill"
                :class="{ active: workerHistoryState(a.id).statusFilter === opt.key }"
                :data-testid="'worker-history-filter-' + a.id + '-' + opt.key"
                :disabled="workerHistoryState(a.id).loading"
                @click="setHistoryStatusFilter(a.id, opt.key)"
              >
                {{ opt.label }}
              </button>
            </div>
            <span class="small muted wf-history-count" :data-testid="'worker-history-total-' + a.id">
              总计 {{ workerHistoryState(a.id).total }} 条
            </span>
            <span class="spacer" />
            <button
              type="button"
              class="btn tiny ghost"
              :data-testid="'worker-history-refresh-' + a.id"
              :disabled="workerHistoryState(a.id).loading"
              @click="loadWorkerHistory(a.id)"
            >
              <span v-html="icon('refresh', 11)" />
              {{ workerHistoryState(a.id).loading ? '刷新中…' : '刷新' }}
            </button>
          </div>

          <div
            v-if="workerHistoryState(a.id).unsupported"
            class="small muted wf-history-empty"
            :data-testid="'worker-history-unsupported-' + a.id"
          >
            当前服务暂不支持工作记录查询
          </div>
          <div
            v-else-if="workerHistoryState(a.id).loading && !workerHistoryState(a.id).items.length"
            class="small muted wf-history-empty"
            :data-testid="'worker-history-loading-' + a.id"
          >
            正在加载工作记录…
          </div>
          <div
            v-else-if="workerHistoryState(a.id).error"
            class="wf-history-error small"
            role="alert"
            :data-testid="'worker-history-error-' + a.id"
          >
            <span>{{ workerHistoryState(a.id).error }}</span>
            <button type="button" class="btn tiny" @click="loadWorkerHistory(a.id)">重试</button>
          </div>
          <div
            v-else-if="!workerHistoryState(a.id).items.length"
            class="small muted wf-history-empty"
            :data-testid="'worker-history-empty-' + a.id"
          >
            {{ workerHistoryState(a.id).statusFilter === 'all' ? '该员工暂无历史工作记录' : '该员工暂无符合筛选条件的历史工作记录' }}
          </div>
          <div v-else class="wf-history-list" :data-testid="'worker-history-list-' + a.id">
            <div
              v-for="(rec, idx) in workerHistoryState(a.id).items"
              :key="historyRecordKey(a.id, rec, idx)"
              class="wf-history-row"
              :class="{ failed: !rec.success }"
              :data-testid="'worker-history-row-' + a.id"
            >
              <div class="wf-history-row-main">
                <span
                  class="tag wf-history-status"
                  :class="rec.success ? 't-ok' : 't-err'"
                >{{ rec.success ? '成功' : '失败' }}</span>

                <button
                  v-if="canJumpToTaskItem(rec)"
                  type="button"
                  class="mono wf-history-story-btn"
                  :data-testid="'worker-history-story-' + a.id + '-' + rec.storyId"
                  :title="`跳转到 ${rec.storyId} 工作项详情`"
                  @click="openTaskItem(rec)"
                >
                  {{ rec.storyId }} <span aria-hidden="true">→</span>
                </button>
                <span v-else-if="rec.storyId" class="mono wf-history-story-text">{{ rec.storyId }}</span>

                <span
                  v-if="rec.unitName || rec.unit"
                  class="tag t-gray wf-history-unit"
                  :title="rec.unitName || unitDisplayName(rec.unit)"
                >{{ rec.unitName || unitDisplayName(rec.unit) }}</span>

                <span
                  class="tag wf-history-stage"
                  :class="workerStageTone(rec.stage)"
                >{{ formatWorkerStage(rec.stage) }}</span>

                <span
                  v-if="rec.model"
                  class="mono wf-history-model"
                  :title="rec.model"
                >{{ rec.model }}</span>

                <span class="spacer" />

                <span class="mono small muted wf-history-meta">{{ formatHistoryRecordMeta(rec) }}</span>
              </div>

              <div
                v-if="rec.detail"
                class="small muted wf-history-detail"
                :class="{ expanded: isHistoryDetailExpanded(historyRecordKey(a.id, rec, idx)) }"
                :title="rec.detail"
                @click="toggleHistoryDetail(historyRecordKey(a.id, rec, idx))"
              >
                {{ rec.detail }}
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>

  <!-- 手动派发任务面板 -->
  <div v-if="selected" class="card" data-testid="worker-dispatch-card">
    <div class="ch">
      <h3>{{ workerDisplayName(selected) }} · {{ workerDuty(selected) }}</h3>
      <span class="spacer" />
      <button type="button" class="btn tiny ghost" :disabled="submitting" @click="selectedId = ''">收起</button>
    </div>
    <form class="col" style="gap: 9px" @submit.prevent="run">
      <label for="worker-task" class="small muted">
        任务内容将由当前生效模型（<span class="mono">{{ workerModel(selected) || '未配置' }}</span>）执行
      </label>
      <textarea
        id="worker-task"
        v-model="task"
        class="md-edit"
        rows="5"
        style="min-height: 0; width: 100%"
        :disabled="submitting"
        placeholder="填写任务目标、已有材料和交付要求"
        required
      />
      <label v-if="['x-qa', 'x-ops', 'x-reviewer', 'x-architect'].includes(selected.id)" class="row wrap small" style="gap: 8px">
        附上单元账本证据
        <select v-model="unit" :disabled="submitting" style="width: auto; min-width: 180px">
          <option value="">不附加</option>
          <option v-for="u in availableUnits" :key="u.id" :value="u.id">{{ u.name }}</option>
        </select>
      </label>
      <div>
        <button class="btn small primary" :disabled="!canDispatchManual(selected) || !task.trim()">
          {{ submitting ? '正在生成…' : '执行任务' }}
        </button>
      </div>
    </form>
    <p v-if="error" role="alert">{{ error }}</p>
    <div v-if="result" style="margin-top: 12px" aria-live="polite">
      <div class="small muted">{{ result.model }} · {{ result.ms }} ms · {{ result.tokens ?? '—' }} tokens</div>
      <div class="small muted">请求编号 {{ result.requestId }}</div>
      <pre style="white-space: pre-wrap; overflow-wrap: anywhere; margin-bottom: 0">{{ result.text }}</pre>
    </div>
  </div>

  <!-- ISS-16 经验规则：按四类分组显示生效规则，带出处与版本。
       候选（草稿）单独一组，必须人审拍板后才会进「生效」——页面不提供一键生效。 -->
  <div class="card" data-rules-card>
    <div class="ch">
      <span v-html="icon('list')" /><h3>经验规则</h3>
      <span class="spacer" />
      <span class="small muted">
        <template v-if="rulesLoading">正在读取规则…</template>
        <template v-else-if="appliedStamp">最近一轮 prompt 用了 {{ appliedStamp.stamp.rules.length }} 版规则</template>
        <template v-else>规则按项目生效，人审后写入账本</template>
      </span>
    </div>
    <p v-if="rulesError" role="alert" class="small">{{ rulesError }}</p>
    <div v-if="!S.projId" class="small muted">先选择一个项目，再看它的经验规则。</div>
    <template v-else>
      <div v-for="[key, label] in RULE_GROUPS" :key="key" class="col" style="gap: 6px; margin-bottom: 10px">
        <div class="small muted">{{ label }}</div>
        <div v-if="!rulesOf(effectiveRules, key).length" class="small" style="color: var(--tx-12)">暂无生效规则</div>
        <div
          v-for="r in rulesOf(effectiveRules, key)"
          :key="r.id"
          class="trow"
          :data-rule="r.id"
          style="cursor: default; align-items: flex-start; gap: 8px"
        >
          <span class="tag t-ok" style="font-size: 9px">v{{ r.effectiveVersion }}</span>
          <div style="min-width: 0; flex: 1">
            <div class="small" style="color: var(--tx-2)">{{ r.text }}</div>
            <div class="small muted" style="margin-top: 2px">
              出处 <span class="mono">{{ r.dispatchId }}</span>
              <template v-if="effectiveVersionOf(r)?.activatedBy"> · 批准人 {{ effectiveVersionOf(r).activatedBy }}</template>
            </div>
          </div>
          <button class="btn tiny" :disabled="ruleSubmitting" @click="rollbackRule(r)">回滚</button>
        </div>
      </div>

      <div v-if="candidateRules.length" class="col" style="gap: 6px; margin-bottom: 10px">
        <div class="small muted">待拍板的候选（不是规则）</div>
        <div v-for="r in candidateRules" :key="r.id" class="trow" data-rule-candidate style="cursor: default; align-items: flex-start; gap: 8px">
          <span class="tag t-gray" style="font-size: 9px">{{ r.versions.length }} 版</span>
          <div style="min-width: 0; flex: 1">
            <div class="small" style="color: var(--tx-2)">{{ r.text }}</div>
            <div class="small muted" style="margin-top: 2px">
              出处 <span class="mono">{{ r.dispatchId }}</span> · 生效需 L2 拍板
            </div>
          </div>
        </div>
      </div>

      <form class="col" style="gap: 8px; margin-top: 4px" @submit.prevent="proposeRule">
        <div class="small muted">提出规则候选（必须带出处 dispatch；人审后才生效）</div>
        <div class="row wrap" style="gap: 8px">
          <input v-model="ruleDraft.id" class="small" style="flex: 1; min-width: 120px" placeholder="规则标识" :disabled="ruleSubmitting" />
          <select v-model="ruleDraft.category" class="small" style="width: auto; min-width: 110px" :disabled="ruleSubmitting">
            <option v-for="[key, label] in RULE_GROUPS" :key="key" :value="key">{{ label }}</option>
          </select>
          <input v-model="ruleDraft.dispatchId" class="small" style="flex: 1; min-width: 140px" placeholder="出处 dispatch" :disabled="ruleSubmitting" />
        </div>
        <textarea v-model="ruleDraft.text" class="md-edit" rows="3" style="min-height: 0; width: 100%" placeholder="规则正文（一句话说清什么算对）" :disabled="ruleSubmitting" />
        <div>
          <button class="btn small primary" type="submit" :disabled="ruleSubmitting">提交候选</button>
        </div>
      </form>
    </template>
  </div>

  <WorkerConfigModal
    :open="Boolean(configTarget)"
    :worker-agent="configTarget"
    :platform-default-model="platformDefaultModel"
    @close="closeConfigModal"
    @saved="onWorkerConfigSaved"
  />
</template>

<style scoped>
.wf-kpi-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(136px, 1fr));
  gap: 8px;
  margin-bottom: 11px;
  min-width: 0;
  max-width: 100%;
}
.wf-kpi-card {
  margin: 0;
  background: var(--bg-panel);
  min-width: 0;
}
.wf-kpi-label {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.wf-kpi-val {
  font-size: 16.5px;
  font-weight: 650;
  line-height: 1.3;
  margin-top: 2px;
  word-break: break-word;
}
.wf-kpi-sub {
  font-size: 10.5px;
  margin-top: 2px;
}
.wf-worker-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}
.wf-worker-card {
  border: 1px solid var(--line-e);
  border-radius: 9px;
  background: var(--bg-panel);
  padding: 10px 12px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
  max-width: 100%;
  transition: border-color .15s ease, background .15s ease;
}
.wf-worker-card.running {
  border-color: var(--line-warn2);
  background: var(--bg-warn-soft2);
}
.wf-worker-card.disabled {
  opacity: .78;
  border-style: dashed;
}
.wf-worker-main {
  display: flex;
  align-items: flex-start;
  flex-wrap: wrap;
  gap: 10px;
  min-width: 0;
}
.wf-worker-info {
  flex: 1 1 280px;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.wf-worker-top {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}
.wf-worker-name {
  font-size: 13px;
  font-weight: 650;
  color: var(--tx-1);
}
.wf-worker-id {
  font-size: 10.5px;
  color: var(--tx-9);
  background: var(--bg-inset);
  border: 1px solid var(--line-f);
  padding: 0 5px;
  border-radius: 4px;
}
.wf-worker-duty {
  line-height: 1.45;
  overflow-wrap: anywhere;
}
/* 当前任务三段（Gitee #IL2RJ3）：与卡片里其他 tag 同一套 token，只把三段收在一行，
   窄屏时允许折行；「判不了」也走 tag 样式，不另起一套灰字。 */
.wf-current-task {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px;
  min-width: 0;
}
.wf-current-label {
  font-size: 10.5px;
  color: var(--tx-8);
}
.wf-current-unit {
  font-size: 9.5px;
  max-width: 170px;
  overflow: hidden;
  text-overflow: ellipsis;
}
.wf-current-story {
  font-size: 9.5px;
  max-width: 150px;
  overflow: hidden;
  text-overflow: ellipsis;
}
.wf-current-stage {
  font-size: 9.5px;
}
.wf-current-hint {
  font-size: 10px;
}
.wf-converse-btn {
  text-decoration: none;
  flex: 0 0 auto;
}
.wf-worker-meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 14px;
  margin-top: 2px;
  min-width: 0;
}
.wf-model-chip {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}
.wf-model-name {
  font-size: 11px;
  color: var(--tx-3);
  overflow-wrap: anywhere;
}
.wf-stats-text {
  font-size: 11px;
  color: var(--tx-6);
  overflow-wrap: anywhere;
}
.wf-worker-actions {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  flex: 0 0 auto;
  margin-left: auto;
}
.wf-pulse-dot {
  display: inline-block;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--warn);
  animation: wf-pulse 1.3s ease-in-out infinite;
  flex: 0 0 auto;
}
@keyframes wf-pulse {
  0%, 100% { opacity: 1; transform: scale(1); }
  50% { opacity: .35; transform: scale(.82); }
}
.wf-active-tasks {
  border-top: 1px dashed var(--line-g);
  padding-top: 8px;
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
}
.wf-active-tasks-hd {
  font-size: 10.5px;
}
.wf-task-list {
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
}
.wf-task-pill {
  width: 100%;
  text-align: left;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  padding: 6px 9px;
  border-radius: 7px;
  border: 1px solid var(--line-f);
  background: var(--bg-card);
  color: var(--tx-2);
  min-width: 0;
  max-width: 100%;
}
.wf-task-pill.clickable {
  cursor: pointer;
  transition: border-color .14s ease, background .14s ease;
}
.wf-task-pill.clickable:hover {
  border-color: var(--line-accent);
  background: var(--bg-accent-soft);
}
.wf-task-unit {
  font-size: 10px;
  max-width: 160px;
  overflow: hidden;
  text-overflow: ellipsis;
}
.wf-task-story {
  font-size: 11px;
  font-weight: 650;
  color: var(--tx-1);
}
.wf-task-detail {
  color: var(--tx-4);
  min-width: 0;
  overflow-wrap: anywhere;
}
.wf-task-meta {
  font-size: 10.5px;
  white-space: nowrap;
}
.wf-task-arrow {
  color: var(--accent-tx2);
  font-weight: 700;
  font-size: 12px;
  flex: 0 0 auto;
}
.wf-prompt-badge-btn {
  cursor: pointer;
  border: 1px solid var(--line-info);
  transition: filter .14s ease, border-color .14s ease;
}
.wf-prompt-badge-btn:hover {
  filter: brightness(1.08);
  border-color: var(--info);
}
.wf-prompt-toggle.on {
  border-color: var(--line-info);
  background: var(--bg-info-soft);
  color: var(--info);
}
.wf-prompt-panel {
  border-top: 1px dashed var(--line-g);
  padding-top: 9px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
  max-width: 100%;
  overflow-x: hidden;
}
.wf-prompt-block {
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
  max-width: 100%;
}
.wf-prompt-hd {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}
.wf-prompt-title {
  font-size: 11.5px;
  font-weight: 650;
  color: var(--tx-2);
}
.wf-prompt-pre {
  margin: 0;
  padding: 8px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-f);
  background: var(--bg-code);
  color: var(--tx-2);
  font-family: "SF Mono", Menlo, Consolas, monospace;
  font-size: 11.5px;
  line-height: 1.55;
  white-space: pre-wrap;
  word-break: break-word;
  overflow-wrap: anywhere;
  min-width: 0;
  max-width: 100%;
  overflow-x: hidden;
  max-height: 240px;
  overflow-y: auto;
}
.wf-prompt-pre-extra {
  border-color: var(--line-info);
  background: var(--bg-info-soft);
  color: var(--tx-1);
}
.wf-prompt-empty {
  padding: 7px 10px;
  border-radius: 7px;
  border: 1px dashed var(--line-g);
  background: var(--bg-inset);
  line-height: 1.45;
  overflow-wrap: anywhere;
}
.tag.t-purple {
  background: var(--bg-purple-soft);
  color: var(--purple);
  border-color: var(--line-purple);
}
.wf-history-toggle.on {
  border-color: var(--line-accent);
  background: var(--bg-accent-soft);
  color: var(--accent-tx2);
}
.wf-history-panel {
  border-top: 1px dashed var(--line-g);
  padding-top: 9px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
  max-width: 100%;
  overflow-x: hidden;
}
.wf-history-toolbar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 8px;
  min-width: 0;
}
.wf-history-filters {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px;
  border-radius: 7px;
  background: var(--bg-inset);
  border: 1px solid var(--line-f);
  flex: 0 0 auto;
}
.wf-history-filter-pill {
  border: 1px solid transparent;
  background: transparent;
  color: var(--tx-6);
  font-size: 11px;
  line-height: 1.3;
  padding: 2px 8px;
  border-radius: 5px;
  cursor: pointer;
  transition: background .14s ease, color .14s ease, border-color .14s ease;
}
.wf-history-filter-pill:hover:not(:disabled) {
  color: var(--tx-2);
  background: var(--bg-hover);
}
.wf-history-filter-pill.active {
  background: var(--bg-accent-soft2);
  color: var(--accent-tx2);
  border-color: var(--line-accent);
  font-weight: 600;
}
.wf-history-count {
  font-size: 11px;
  white-space: nowrap;
}
.wf-history-empty {
  padding: 9px 11px;
  border-radius: 7px;
  border: 1px dashed var(--line-g);
  background: var(--bg-inset);
  line-height: 1.45;
  overflow-wrap: anywhere;
}
.wf-history-error {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  padding: 8px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-err);
  background: var(--bg-err-soft);
  color: var(--err-2);
}
.wf-history-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
  max-width: 100%;
  max-height: 360px;
  padding-right: 2px;
  overflow-y: auto;
  overflow-x: hidden;
}
.wf-history-row {
  flex: 0 0 auto;
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 7px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-f);
  background: var(--bg-card);
  min-width: 0;
  max-width: 100%;
  overflow-x: hidden;
}
.wf-history-row.failed {
  border-color: var(--line-err);
  background: var(--bg-err-soft);
}
.wf-history-row-main {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px 7px;
  min-width: 0;
  max-width: 100%;
}
.wf-history-status {
  font-size: 9.5px;
  flex: 0 0 auto;
}
.wf-history-story-btn {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 1px 7px;
  border-radius: 5px;
  border: 1px solid var(--line-accent);
  background: var(--bg-accent-soft);
  color: var(--accent-tx2);
  font-size: 11px;
  font-weight: 650;
  cursor: pointer;
  white-space: nowrap;
  flex: 0 0 auto;
  transition: background .14s ease, border-color .14s ease;
}
.wf-history-story-btn:hover {
  background: var(--bg-accent-soft2);
  border-color: var(--accent);
}
.wf-history-story-text {
  font-size: 11px;
  font-weight: 650;
  color: var(--tx-1);
  white-space: nowrap;
  flex: 0 0 auto;
}
.wf-history-unit {
  font-size: 9.5px;
  max-width: 150px;
  overflow: hidden;
  text-overflow: ellipsis;
}
.wf-history-stage {
  font-size: 9.5px;
  flex: 0 0 auto;
}
.wf-history-model {
  font-size: 10.5px;
  color: var(--tx-3);
  background: var(--bg-inset);
  border: 1px solid var(--line-f);
  border-radius: 4px;
  padding: 0 5px;
  max-width: 220px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}
.wf-history-meta {
  font-size: 10.5px;
  white-space: nowrap;
  flex: 0 0 auto;
}
.wf-history-detail {
  font-size: 11px;
  line-height: 1.45;
  color: var(--tx-6);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  min-width: 0;
  max-width: 100%;
  cursor: pointer;
}
.wf-history-detail.expanded {
  white-space: normal;
  overflow: visible;
  overflow-wrap: anywhere;
}
</style>
