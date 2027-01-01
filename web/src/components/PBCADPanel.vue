<script setup>
// PBC AD 全功能视图（Gitee #IL4HNO）：PBC 下钻默认呈现的 8 个分区。
//
// 分区：PBC 架构 / 领域模型 / 物理模型 / 南北向接口 / 东西向接口 / 事件清单 /
// 域内时序 / 设计检查。数据全部来自 GET /api/artifacts/ad-design（沿用既有服务端
// 视图与关系推导），页面只做摆图与抽屉；新增/编辑/删除走 PUT /api/artifacts/ad-structure
// 的 action=update（块级补丁 / 条目级 $delete），每次保存落一版未确认草稿，
// 授权清除与确认保护由服务端处理。
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue';
import { S, refresh, refreshUnit, toast } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import ADSequenceDiagram from './ADSequenceDiagram.vue';
import PBCArchGraph from './PBCArchGraph.vue';
import { pbcSequenceModel } from '../adSequence.js';
import { routeErEdges } from '../adErRouter.js';
import {
  authorizationSummary,
  coverageRows,
  evaluationDimensions,
  evaluationReviewForm,
  evaluationRows,
  evaluationSummary,
  grantRows,
  reviewSubmittable,
  sourceNote,
} from '../adDesign.js';
import {
  DOMAIN_FOUR_COLORS,
  buildDomainFlowModel,
  buildNodeDetailStory,
  computeAggregateFlowPaths,
  filterAggregateFlow,
  resolveCausalHighlight,
} from '../adDomainFlow.js';
import {
  activePBCGroup,
  aggregateTrace,
  apiDetailRows,
  apiList,
  apiTrace,
  checkSeverityText,
  designCheckRows,
  eventDetailRows,
  eventList,
  filterCatalogItems,
  findApiSpec,
  findEventSpec,
  listOf,
  pbcArchitecture,
  pbcDesignInputChips,
  pbcDesignStageSteps,
  pbcDetailStartBody,
  pbcGroupsOf,
  pbcRunBannerState,
  physicalModel,
  resolveUnitADLoadAction,
  sequenceList,
  upstreamDriftBanner,
} from '../adWorkbench.js';

const props = defineProps({
  unit: { type: String, default: '' },
  project: { type: String, default: '' },
  readonly: { type: Boolean, default: false },
  // 候选 PBC 只读预览（Gitee #IL4IIE）：{ project, pbcId, runId }。
  // 非空时改为读 /api/projects/{id}/ad-overview/candidate，不读单元 ad-design。
  previewSource: { type: Object, default: null },
  brdVersions: { type: Array, default: () => [] },
  brdVersion: { type: String, default: '' },
  // 从整体 AD 概念模型下钻时指定默认分区（如 aggregate）；普通下钻保持 arch。
  initialTab: { type: String, default: '' },
});
const emit = defineEmits(['tab-applied']);

const TABS = [
  { key: 'arch', label: 'PBC 架构' },
  { key: 'aggregate', label: '领域模型' },
  { key: 'table', label: '物理模型' },
  { key: 'api-ns', label: '南北向接口' },
  { key: 'api-ew', label: '东西向接口' },
  { key: 'event', label: '事件清单' },
  { key: 'sequence', label: '域内时序' },
  { key: 'check', label: '设计检查' },
  { key: 'eval', label: 'AD 评测' },
];

const view = ref(null);
const error = ref('');
const busy = ref(false);
const adLoading = ref(false);
const loadedUnit = ref('');
const pbcId = ref('');
const tab = ref('arch');
// 从「PBC 架构」连线/标签进入接口或事件详情后，详情页展示「返回 PBC 架构」。
const archReturn = ref(false);
const externalApiDetail = ref(null);
const externalEventDetail = ref(null);
if (props.initialTab && TABS.some((t) => t.key === props.initialTab)) {
  tab.value = props.initialTab;
}
watch(() => props.initialTab, (t) => {
  if (!t) return;
  if (TABS.some((x) => x.key === t)) tab.value = t;
  emit('tab-applied');
}, { immediate: true });
const relationFilter = ref('all');
const colorFilter = ref('');
const hoveredDomainFocus = ref(null);
const pinnedDomainFocus = ref(null);
const selApiId = ref('');
const selEventId = ref('');
const selSeqId = ref('');
const apiSearch = ref('');
const eventSearch = ref('');
const apiDirEl = ref(null);
const apiDetailEl = ref(null);
const eventDirEl = ref(null);
const eventDetailEl = ref(null);
const openPhysical = ref({});
const domainDetail = ref(null);
const editDrawer = ref(null);
const editError = ref('');
const editBusy = ref(false);
const editJSON = reactive({});
// 原始 AD Markdown 查看与下载抽屉（#IL7KX4）：与仓库 docs/ad.md 保持同源，严格区分加载态/空态/就绪态。
const rawMdDrawerOpen = ref(false);
const rawMdLoading = ref(false);
const rawMdError = ref('');
const rawMdText = ref('');
const rawMdVersion = ref('');
let rawMdLoadSeq = 0;
const rawMdStats = computed(() => {
  if (!rawMdText.value) return '';
  const lines = rawMdText.value.split('\n').length;
  const bytes = new Blob([rawMdText.value]).size;
  const kb = bytes >= 1024 ? `${(bytes / 1024).toFixed(1)} KB` : `${bytes} B`;
  return `${lines} 行 · ${kb}`;
});
const rawMdFilename = computed(() => {
  const safeUnit = String(props.unit || 'unit').replace(/[^A-Za-z0-9._-]+/g, '-');
  const safeVer = String(rawMdVersion.value || (view.value && view.value.version) || 'latest').replace(/[^A-Za-z0-9._-]+/g, '-');
  return `ad-${safeUnit}-${safeVer}.md`;
});
function closeRawMarkdown() {
  rawMdLoadSeq += 1;
  rawMdDrawerOpen.value = false;
  rawMdLoading.value = false;
  rawMdError.value = '';
}
async function openRawMarkdown() {
  if (!props.unit || props.previewSource) return;
  const seq = ++rawMdLoadSeq;
  const ver = (view.value && view.value.version) || latestUnitADVersion.value || '';
  rawMdVersion.value = ver;
  rawMdDrawerOpen.value = true;
  rawMdLoading.value = true;
  rawMdError.value = '';
  rawMdText.value = '';
  try {
    let md = '';
    if (ver) {
      const res = await api.artifactVersions(props.unit, 'ad', ver);
      if (seq !== rawMdLoadSeq) return;
      const rows = Array.isArray(res && res.versions) ? res.versions : [];
      md = String((rows[0] && rows[0].md) || '');
    }
    if (!md.trim()) {
      const repoRes = await api.unitRepoFiles(props.unit);
      if (seq !== rawMdLoadSeq) return;
      md = String((repoRes && repoRes.repoFiles && repoRes.repoFiles['docs/ad.md']) || '');
    }
    if (seq !== rawMdLoadSeq) return;
    if (!md.trim()) {
      rawMdError.value = '当前 AD 版本暂无可导出的原始 Markdown 正文';
    } else {
      rawMdText.value = md;
    }
  } catch (e) {
    if (seq !== rawMdLoadSeq) return;
    rawMdError.value = (e && e.message) ? `读取原始 Markdown 失败：${e.message}` : '读取原始 Markdown 失败';
  } finally {
    if (seq === rawMdLoadSeq) rawMdLoading.value = false;
  }
}
async function copyRawMarkdown() {
  if (!rawMdText.value) return;
  try {
    if (navigator && navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(rawMdText.value);
      toast('已复制原始 AD Markdown 到剪贴板', 'ok');
    } else {
      toast('当前浏览器不支持一键复制，请直接下载 .md 文件', 'warn');
    }
  } catch (e) {
    toast('复制失败：' + ((e && e.message) || '请重试'), 'err');
  }
}
function downloadRawMarkdown() {
  if (!rawMdText.value) return;
  const filename = rawMdFilename.value;
  const blob = new Blob([rawMdText.value], { type: 'text/markdown;charset=utf-8' });
  const url = URL.createObjectURL(blob);
  try {
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    toast(`已开始下载 ${filename}`, 'ok');
  } finally {
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
}
// 两段式 AD 阶段二（PBC 级详细 AD）触发、轮询与跳过 PRD 开关（#IL5UIB）。
const pbcDetailBusy = ref(false);
const allowSkipPrd = ref(false);
const unitStateMatches = computed(() => !!(S.state && S.state.pbc === props.unit));
const pbcDesign = computed(() => {
  if (props.previewSource) return null;
  return (view.value && view.value.pbcDesign) || (unitStateMatches.value && S.state.pbcDesign) || null;
});
const upstreamDrift = computed(() => {
  if (props.previewSource) return null;
  return (view.value && view.value.upstreamDrift) || (unitStateMatches.value && S.state.upstreamDrift) || null;
});
const isMacroSkeleton = computed(() => (
  !!(pbcDesign.value && pbcDesign.value.isMacroSkeleton)
  || !!(view.value && view.value.stageScope === 'macro_skeleton')
));
const unitLoadAction = computed(() => resolveUnitADLoadAction({
  previewSource: props.previewSource,
  unit: props.unit,
  state: S.state,
  stateStatus: S.stateStatus,
}));
const unitStateLoading = computed(() => unitLoadAction.value === 'wait');
const hasUnitAD = computed(() => {
  if (props.previewSource || !props.unit) return null;
  if (!unitStateMatches.value) return null;
  return Array.isArray(S.state.versions && S.state.versions.ad) && S.state.versions.ad.length > 0;
});
const latestUnitADVersion = computed(() => {
  if (props.previewSource || !unitStateMatches.value) return '';
  const list = listOf(S.state && S.state.versions && S.state.versions.ad);
  if (!list.length) return '';
  const last = list[list.length - 1];
  return (last && last.v) || '';
});
const isLegacyMacroSkeleton = computed(() => !props.previewSource && isMacroSkeleton.value);
// 严格互斥三态（#IL6RAQ）：
//   状态 A（加载中）：单元状态未同步，或已确认存在 AD / 候选预览但 ad-design 仍在拉取且尚无当前单元视图；
//     此期间仅展示轻量骨架屏，严禁误闪现「尚未生成 PBC 详细 AD」卡片与生成按钮。
//   状态 B（待生成 / 存量旧骨架）：单元状态已就绪、未处于加载中，且明确 hasUnitAD===false 或返回 macro_skeleton；
//   状态 C（已加载详细 AD）：已拿到当前单元详细 AD，展示完整 8 页签。
const isAdViewLoading = computed(() => {
  if (unitStateLoading.value) return true;
  if (view.value) return false;
  if (adLoading.value) return true;
  return (unitLoadAction.value === 'load' || unitLoadAction.value === 'preview') && !error.value;
});
// 无 AD 版本或存量 macro_skeleton 骨架态时隐藏半截 coverage/未授权/设计检查与 8 个空白页签，
// 统一呈现清爽的阶段二引导卡；只读候选预览（previewSource）与真实详细 AD 正常展示完整视图。
const showDetailedView = computed(() => !!view.value && !isLegacyMacroSkeleton.value && !isAdViewLoading.value);
const macroBound = computed(() => !!(pbcDesign.value && pbcDesign.value.macroBound));
const showMacroPendingBadge = computed(() => (
  !props.previewSource
  && !isAdViewLoading.value
  && !showDetailedView.value
  && (hasUnitAD.value === false || isLegacyMacroSkeleton.value)
  && (macroBound.value || isMacroSkeleton.value)
));
const macroBoundarySummary = computed(() => {
  const pd = pbcDesign.value;
  if (!pd) return null;
  const resp = String(pd.pbcResponsibility || '').trim();
  const boundary = String(pd.pbcBoundary || '').trim();
  const contextNames = listOf(pd.contextNames).filter(Boolean);
  if (!pd.macroBound && !resp && !boundary && !contextNames.length) return null;
  return {
    pbcId: pd.pbcId || '',
    pbcName: pd.pbcName || '',
    macroRunId: pd.macroRunId || '',
    responsibility: resp,
    boundary,
    contextNames,
  };
});
const pbcInputChips = computed(() => pbcDesignInputChips(pbcDesign.value));
const pbcStageSteps = computed(() => pbcDesignStageSteps(pbcDesign.value));
const driftBanner = computed(() => upstreamDriftBanner(upstreamDrift.value));
const pbcRun = computed(() => (pbcDesign.value && pbcDesign.value.run) || null);
const pbcRunRunning = computed(() => {
  const st = String((pbcRun.value && pbcRun.value.status) || '').trim().toLowerCase();
  return st === 'running' || st === 'queued' || st === 'pending';
});
const pbcRunBanner = computed(() => pbcRunBannerState(pbcRun.value));
const showPbcStage2Card = computed(() => {
  if (props.previewSource || !pbcDesign.value || isAdViewLoading.value) return false;
  if (pbcRunRunning.value || (pbcRun.value && (pbcRun.value.status === 'blocked' || pbcRun.value.status === 'failed'))) {
    return true;
  }
  return !showDetailedView.value && (hasUnitAD.value === false || isLegacyMacroSkeleton.value);
});
const canTriggerPbcDetail = computed(() => {
  const pd = pbcDesign.value;
  if (!pd || pbcDetailBusy.value || props.readonly) return false;
  if (pd.canGenerate) return true;
  return !!(allowSkipPrd.value && pd.canSkipPrd);
});

const groups = computed(() => pbcGroupsOf(view.value));
const activeGroup = computed(() => activePBCGroup(view.value, pbcId.value));
const currentPBC = computed(() => (activeGroup.value && activeGroup.value.pbc) || {});
const currentPbcID = computed(() => currentPBC.value.id || pbcId.value || '');
const arch = computed(() => pbcArchitecture(view.value, pbcId.value));
const domainFlow = computed(() => buildDomainFlowModel(view.value, pbcId.value));
const domainFlowMetrics = reactive({});
const domainStageEls = new Map();
const domainCoreEls = new Map();
const domainCmdEls = new Map();
const domainEvEls = new Map();
let domainResizeObs = null;
let domainMeasureTimer = null;

function setDomainStageRef(aggKey, el) {
  if (!aggKey) return;
  if (el) domainStageEls.set(aggKey, el);
  else domainStageEls.delete(aggKey);
}
function setDomainCoreRef(aggKey, el) {
  if (!aggKey) return;
  if (el) domainCoreEls.set(aggKey, el);
  else domainCoreEls.delete(aggKey);
}
function setDomainCmdRef(aggKey, idx, el) {
  if (!aggKey) return;
  let arr = domainCmdEls.get(aggKey);
  if (!arr) { arr = []; domainCmdEls.set(aggKey, arr); }
  arr[idx] = el || null;
}
function setDomainEvRef(aggKey, idx, el) {
  if (!aggKey) return;
  let arr = domainEvEls.get(aggKey);
  if (!arr) { arr = []; domainEvEls.set(aggKey, arr); }
  arr[idx] = el || null;
}
function measureDomainFlows() {
  if (tab.value !== 'aggregate') return;
  for (const agg of domainFlow.value.aggregates) {
    const stageEl = domainStageEls.get(agg.key);
    const coreEl = domainCoreEls.get(agg.key);
    if (!stageEl) continue;
    const sr = stageEl.getBoundingClientRect();
    const cs = typeof window !== 'undefined' && window.getComputedStyle ? window.getComputedStyle(stageEl) : null;
    const padTop = cs ? (parseFloat(cs.paddingTop) || 0) : 0;
    const padBottom = cs ? (parseFloat(cs.paddingBottom) || 0) : 0;
    const innerTop = sr.top + padTop;
    const innerH = Math.max(80, Math.round(sr.height - padTop - padBottom));
    if (!sr.height) continue;
    const cr = coreEl ? coreEl.getBoundingClientRect() : null;
    const cmdEls = (domainCmdEls.get(agg.key) || []).slice(0, agg.commands.length);
    const evEls = (domainEvEls.get(agg.key) || []).slice(0, agg.events.length);
    const leftCenters = cmdEls.length === agg.commands.length && cmdEls.every(Boolean)
      ? cmdEls.map((el) => {
        const r = el.getBoundingClientRect();
        return Math.round((r.top - innerTop + r.height / 2) * 10) / 10;
      })
      : null;
    const rightCenters = evEls.length === agg.events.length && evEls.every(Boolean)
      ? evEls.map((el) => {
        const r = el.getBoundingClientRect();
        return Math.round((r.top - innerTop + r.height / 2) * 10) / 10;
      })
      : null;
    const next = {
      stageHeight: innerH,
      centerTop: cr ? Math.max(0, Math.round(cr.top - innerTop)) : 12,
      centerHeight: cr && cr.height ? Math.round(cr.height) : Math.max(80, innerH - 24),
      leftCenters,
      rightCenters,
      gutterW: 56,
    };
    const prev = domainFlowMetrics[agg.key];
    if (prev && JSON.stringify(prev) === JSON.stringify(next)) continue;
    domainFlowMetrics[agg.key] = next;
  }
}
function scheduleDomainFlowMeasure() {
  if (domainMeasureTimer) clearTimeout(domainMeasureTimer);
  nextTick(() => {
    measureDomainFlows();
    if (domainResizeObs) {
      domainResizeObs.disconnect();
      for (const el of domainStageEls.values()) {
        if (el) domainResizeObs.observe(el);
      }
    }
    domainMeasureTimer = setTimeout(() => {
      domainMeasureTimer = null;
      measureDomainFlows();
    }, 80);
  });
}
if (typeof ResizeObserver !== 'undefined') {
  domainResizeObs = new ResizeObserver(() => measureDomainFlows());
}
function toggleDomainColorFilter(colorKey) {
  colorFilter.value = colorFilter.value === colorKey ? '' : colorKey;
}
function domainFilterState(agg) {
  return filterAggregateFlow(agg, { relationFilter: relationFilter.value, colorFilter: colorFilter.value });
}
function domainFlowPaths(agg) {
  return computeAggregateFlowPaths(agg, domainFlowMetrics[agg.key] || {});
}
function domainHighlight(agg) {
  const focus = (hoveredDomainFocus.value && hoveredDomainFocus.value.aggKey === agg.key)
    ? hoveredDomainFocus.value
    : (pinnedDomainFocus.value && pinnedDomainFocus.value.aggKey === agg.key ? pinnedDomainFocus.value : null);
  return resolveCausalHighlight(agg, focus ? focus.key : '');
}
function setDomainHover(aggKey, key) {
  hoveredDomainFocus.value = key ? { aggKey, key } : null;
}
function clearDomainHover() {
  hoveredDomainFocus.value = null;
}
function isDomainItemHot(agg, key) {
  const hl = domainHighlight(agg);
  return !!hl.activeKey && hl.highlightedKeys.has(key);
}
function isDomainItemPrimary(agg, key) {
  const hl = domainHighlight(agg);
  return !!hl.activeKey && hl.activeKey === key;
}
function isDomainItemDim(agg, key) {
  const hl = domainHighlight(agg);
  if (hl.activeKey) return !hl.highlightedKeys.has(key);
  const fl = domainFilterState(agg);
  if (fl.colorActive) return !fl.colorMatchedKeys.has(key);
  return false;
}
function isDomainEdgeHot(agg, edgeId) {
  const hl = domainHighlight(agg);
  return !!hl.activeKey && hl.highlightedEdgeIds.has(edgeId);
}
function isDomainEdgeDim(agg, edgeId) {
  const hl = domainHighlight(agg);
  return !!hl.activeKey && !hl.highlightedEdgeIds.has(edgeId);
}
function domainEdgeMarkerId(agg, kind, hot) {
  const safe = String(agg.key || 'agg').replace(/[^A-Za-z0-9_-]/g, '_');
  return `dm-tip-${kind}${hot ? '-hot' : ''}-${safe}`;
}
const visibleDomainEdgeCount = computed(() => {
  let count = 0;
  for (const agg of domainFlow.value.aggregates) {
    const fl = domainFilterState(agg);
    if (fl.showCommands) count += agg.commands.length;
    if (fl.showEvents) count += agg.events.length;
    if (fl.showReferences) count += agg.references.length;
  }
  return count;
});
const totalDomainEdgeCount = computed(() => (
  domainFlow.value.totalCounts.commands
  + domainFlow.value.totalCounts.events
  + domainFlow.value.totalCounts.references
));
const colorMatchedTotal = computed(() => {
  if (!colorFilter.value) return 0;
  return domainFlow.value.colorCounts[colorFilter.value] || 0;
});
const activeColorMeta = computed(() => DOMAIN_FOUR_COLORS.find((c) => c.key === colorFilter.value) || null);
const physical = computed(() => physicalModel(view.value, pbcId.value));
const nsApis = computed(() => apiList(view.value, pbcId.value, 'northSouth'));
const ewApis = computed(() => apiList(view.value, pbcId.value, 'eastWest'));
const evs = computed(() => eventList(view.value, pbcId.value));
const seqs = computed(() => sequenceList(view.value, pbcId.value));
const checks = computed(() => designCheckRows(view.value, pbcId.value));
const source = computed(() => sourceNote(view.value));
const coverage = computed(() => coverageRows(view.value));
const authInfo = computed(() => authorizationSummary(view.value));
const grants = computed(() => grantRows(view.value && view.value.grants));
const rollbackChoices = computed(() => {
  const seen = new Map();
  for (const g of grants.value) {
    if (!g.adVersion || g.adVersion === '—') continue;
    if (!seen.has(g.adVersion)) seen.set(g.adVersion, g);
  }
  return [...seen.values()];
});
const project = computed(() => (view.value && view.value.project) || null);
const localPbcKey = computed(() => {
  const p = project.value;
  if (!p || !p.pbcKeys) return '';
  return p.pbcKeys[currentPbcID.value] || '';
});
const outboundApis = computed(() => (project.value && project.value.outboundApis) || []);
const inboundApis = computed(() => (project.value && project.value.inboundApis) || []);
const projectDiagnostics = computed(() => (project.value && project.value.diagnostics) || []);
const outboundEventFlows = computed(() => {
  const flows = (project.value && project.value.eventFlows) || [];
  const key = localPbcKey.value;
  return key ? flows.filter((f) => f.producerKey === key) : [];
});
const actions = computed(() => (view.value && view.value.actions) || {});
const etag = computed(() => (view.value && view.value.etag) || '');
const actionReasons = computed(() => (actions.value && actions.value.reason) || {});
const canConfirmStructure = computed(() => {
  if (busy.value || props.readonly || !view.value || !view.value.design) return false;
  if (typeof actions.value.canConfirm === 'boolean') return actions.value.canConfirm;
  return !view.value.confirmed;
});
const confirmReason = computed(() => {
  if (props.readonly) return '当前处于只读视图或会话无写权限';
  if (actionReasons.value.confirm) return actionReasons.value.confirm;
  if (view.value && view.value.confirmed) return '这一版结构已确认，可直接授权或继续编辑';
  return '';
});
const authorizeReason = computed(() => {
  if (props.readonly) return '当前处于只读视图或会话无写权限';
  return actionReasons.value.authorize || '';
});
const govPrimaryHint = computed(() => {
  if (!view.value || props.previewSource) return '';
  if (!view.value.confirmed) {
    return canConfirmStructure.value
      ? '请先点击「确认结构」锁定本版契约，确认后即可点击「授权认可」进入构建输入'
      : (confirmReason.value || '当前不能确认结构');
  }
  if (!(view.value.authorization && view.value.authorization.authorized)) {
    return actions.value.canAuthorize
      ? '结构已确认，请点击「授权认可」将本版 AD 契约授权为代码生成输入'
      : (authorizeReason.value || '当前不能授权');
  }
  if (evalView.value && evalView.value.gate && evalView.value.gate.applicable && !evalView.value.gate.passed) {
    return '契约已授权；v2 设计构建前需在「AD 评测」页签完成独立评测通过';
  }
  return '';
});

// 撤销确认使用行内原因条，不依赖 window.prompt 弹窗阻塞交互（#IL7LQF）。
const revokeConfirmOpen = ref(false);
const revokeConfirmReason = ref('');

// AD 独立评测状态（#IL7LQF）：严格区分加载态 / 错误态 / 就绪态，不闪现假空态。
const evalView = ref(null);
const evalLoading = ref(false);
const evalError = ref('');
const evalForm = ref({ rows: [] });
const evalCaseID = ref('');
const evalNote = ref('');
const evalBusy = ref(false);
let evalLoadSeq = 0;

const evalBanner = computed(() => evaluationSummary(evalView.value));
const evalDims = computed(() => evaluationDimensions(evalView.value));
const evalRecordRows = computed(() => evaluationRows(evalView.value && evalView.value.record));
const evalSubmit = computed(() => reviewSubmittable(evalView.value, evalForm.value));

async function loadEvaluation() {
  const seq = ++evalLoadSeq;
  if (!props.unit || props.previewSource || !showDetailedView.value) {
    evalView.value = null;
    evalLoading.value = false;
    evalError.value = '';
    evalForm.value = { rows: [] };
    return;
  }
  evalLoading.value = true;
  evalError.value = '';
  try {
    const out = await api.adEvaluation(props.unit);
    if (seq !== evalLoadSeq) return;
    evalView.value = out;
    evalForm.value = evaluationReviewForm(out);
  } catch (e) {
    if (seq !== evalLoadSeq) return;
    evalView.value = null;
    evalError.value = (e && e.message) || '暂时无法读取评测视图';
    evalForm.value = { rows: [] };
  } finally {
    if (seq === evalLoadSeq) evalLoading.value = false;
  }
}

function evalSetVerdict(row, verdict) {
  row.verdict = verdict;
}

async function submitEvaluation() {
  if (!evalView.value || evalBusy.value) return;
  if (!evalSubmit.value.usable) {
    toast(evalSubmit.value.reason, 'err');
    return;
  }
  const caseID = (evalCaseID.value || '').trim();
  const judgments = (evalForm.value.rows || []).map((r) => ({
    checkId: r.checkId,
    verdict: r.verdict,
    reason: r.reason || '',
    evidence: (r.evidence || '').split(/[；;\n]/).map((s) => s.trim()).filter(Boolean),
    objects: (r.objects || '').split(/[、,，\s]/).map((s) => s.trim()).filter(Boolean),
    blocking: !!r.blocking,
    correction: r.correction || '',
  }));
  evalBusy.value = true;
  try {
    const out = await api.recordADEvaluation(props.unit, evalView.value.etag, caseID, (evalNote.value || '').trim(), judgments, {});
    toast(`AD 评测已记录：${out.total != null ? out.total.toFixed(2) + ' 分' : '判不了'}${out.passed ? '（通过）' : '（未通过）'}`, out.passed ? 'ok' : 'err');
  } catch (e) {
    toast((e && e.message) || '提交 AD 评测失败', 'err');
  } finally {
    evalBusy.value = false;
    await refresh();
    await load();
    await loadEvaluation();
  }
}

function objectIDs() {
  const d = (view.value && view.value.design) || {};
  const out = [];
  for (const block of ['pbcs', 'aggregates', 'tables', 'apis', 'events', 'datastores', 'middleware']) {
    for (const o of d[block] || []) {
      if (o && o.id) out.push(o.id);
    }
  }
  return out;
}
const activeApiSource = computed(() => (tab.value === 'api-ew' ? ewApis.value : nsApis.value));
const filteredApis = computed(() => filterCatalogItems(activeApiSource.value.items, apiSearch.value, 'api'));
const filteredUnlabeledApis = computed(() => filterCatalogItems(activeApiSource.value.unlabeled, apiSearch.value, 'api'));
const totalActiveApis = computed(() => activeApiSource.value.items.length + activeApiSource.value.unlabeled.length);
const selectedApi = computed(() => {
  const all = [...activeApiSource.value.items, ...activeApiSource.value.unlabeled];
  const hit = all.find((a) => apiKey(a) === selApiId.value);
  if (hit) return hit;
  return filteredApis.value[0] || filteredUnlabeledApis.value[0] || all[0] || null;
});
const selectedApiRows = computed(() => {
  if (!selectedApi.value) return [];
  return apiDetailRows(selectedApi.value, resolveEntityName, {
    apiSpec: findApiSpec(view.value, selectedApi.value),
    trace: apiTrace(view.value, pbcId.value, selectedApi.value),
  });
});
const filteredEvents = computed(() => ({
  published: filterCatalogItems(evs.value.published, eventSearch.value, 'event'),
  subscribed: filterCatalogItems(evs.value.subscribed, eventSearch.value, 'event'),
  unlabeled: filterCatalogItems(evs.value.unlabeled, eventSearch.value, 'event'),
}));
const totalEventsCount = computed(() => (
  evs.value.published.length + evs.value.subscribed.length + evs.value.unlabeled.length
));
const selectedEvent = computed(() => {
  const all = [...evs.value.published, ...evs.value.subscribed, ...evs.value.unlabeled];
  const hit = all.find((e) => eventKey(e) === selEventId.value);
  if (hit) return hit;
  const visible = [...filteredEvents.value.published, ...filteredEvents.value.subscribed, ...filteredEvents.value.unlabeled];
  return visible[0] || all[0] || null;
});
const selectedEventRows = computed(() => {
  if (!selectedEvent.value) return [];
  return eventDetailRows(selectedEvent.value, resolveEntityName, {
    eventSpec: findEventSpec(view.value, selectedEvent.value),
  });
});
const selectedSeq = computed(() => {
  const list = seqs.value.items;
  return list.find((s) => s.id === selSeqId.value) || list[0] || null;
});
const selectedSeqModel = computed(() => (selectedSeq.value ? pbcSequenceModel(selectedSeq.value, view.value, { names: seqNameMap() }) : null));
const systemSeqs = computed(() => listOf(view.value && view.value.sequences && view.value.sequences.system));
const selSysSeqId = ref('');
const selectedSysSeq = computed(() => {
  const list = systemSeqs.value;
  return list.find((s) => s.id === selSysSeqId.value) || list[0] || null;
});
const selectedSysSeqModel = computed(() => (selectedSysSeq.value ? pbcSequenceModel(selectedSysSeq.value, view.value, { names: seqNameMap() }) : null));
watch(systemSeqs, (list) => {
  if (!list.length) { selSysSeqId.value = ''; return; }
  if (!list.some((s) => s.id === selSysSeqId.value)) selSysSeqId.value = list[0].id || '';
}, { immediate: true });

function apiKey(a) {
  if (!a) return '';
  return a.id || [a.method || '', a.path || '', a.name || ''].filter(Boolean).join(' ');
}
function eventKey(e) {
  if (!e) return '';
  return e.id || `${e.topic || ''}|${e.direction || ''}`;
}
function httpMethodTone(method) {
  const m = String(method || '').trim().toUpperCase();
  if (m === 'GET') return 'm-get';
  if (m === 'POST') return 'm-post';
  if (m === 'PUT' || m === 'PATCH') return 'm-put';
  if (m === 'DELETE') return 'm-delete';
  return 'm-other';
}
function resetDetailScroll(elRef) {
  nextTick(() => {
    const el = elRef && elRef.value;
    if (el && typeof el.scrollTop === 'number') el.scrollTop = 0;
  });
}
function scrollActiveDirItemIntoView(dirRef) {
  nextTick(() => {
    const dir = dirRef && dirRef.value;
    if (!dir || typeof dir.querySelector !== 'function') return;
    const active = dir.querySelector('.dir-item.on');
    if (active && typeof active.scrollIntoView === 'function') {
      active.scrollIntoView({ block: 'nearest' });
    }
  });
}
function selectApi(a) {
  if (!a) return;
  externalApiDetail.value = null;
  selApiId.value = apiKey(a);
  resetDetailScroll(apiDetailEl);
}
function selectEvent(e) {
  if (!e) return;
  externalEventDetail.value = null;
  selEventId.value = eventKey(e);
  resetDetailScroll(eventDetailEl);
}
function itemKey(o, i) {
  return (o && (o.id || o.name)) || `item-${i}`;
}

let loadSeq = 0;

async function load() {
  const seq = ++loadSeq;
  const action = unitLoadAction.value;
  const preview = props.previewSource;
  if (action === 'preview' && preview && preview.project && preview.pbcId) {
    const previewKey = `preview:${preview.project}:${preview.pbcId}:${preview.runId || ''}`;
    if (loadedUnit.value !== previewKey) {
      view.value = null;
      error.value = '';
      loadedUnit.value = '';
    }
    adLoading.value = true;
    try {
      const out = await api.adOverviewCandidate(preview.project, preview.pbcId, preview.runId);
      if (seq !== loadSeq) return;
      view.value = out;
      loadedUnit.value = previewKey;
      error.value = '';
      const gs = pbcGroupsOf(out);
      pbcId.value = gs.length ? ((gs[0].pbc || {}).id || '') : (preview.pbcId || '');
      const open = {};
      for (const g of out.pbcGroups || []) open[(g.pbc || {}).id || ''] = true;
      if (!Object.keys(openPhysical.value).length) openPhysical.value = open;
      if (!selSeqId.value && (out.sequences && out.sequences.pbc || []).length) selSeqId.value = out.sequences.pbc[0].id || '';
    } catch (e) {
      if (seq !== loadSeq) return;
      view.value = null;
      loadedUnit.value = '';
      error.value = e.message;
    } finally {
      if (seq === loadSeq) adLoading.value = false;
    }
    return;
  }
  if (action === 'clear' || action === 'wait' || action === 'no-ad') {
    // 单元未就绪（等待 /api/state）或已确认尚无 AD 版本时，严禁抢跑发起 GET /api/artifacts/ad-design。
    adLoading.value = false;
    view.value = null;
    loadedUnit.value = '';
    error.value = '';
    return;
  }
  if (action === 'state-error') {
    adLoading.value = false;
    view.value = null;
    loadedUnit.value = '';
    error.value = '单元状态加载失败，请刷新重试';
    return;
  }
  const targetUnit = props.unit;
  // 切换单元时立即清空旧单元视图，回到状态 A 骨架屏，杜绝残留旧单元内容或误闪「尚未生成」空态。
  if (loadedUnit.value !== targetUnit) {
    view.value = null;
    error.value = '';
    loadedUnit.value = '';
  }
  adLoading.value = true;
  try {
    const out = await api.adDesign(targetUnit);
    if (seq !== loadSeq || props.unit !== targetUnit) return;
    view.value = out;
    loadedUnit.value = targetUnit;
    error.value = '';
    const gs = pbcGroupsOf(out);
    if (!gs.some((g) => (g.pbc || {}).id === pbcId.value)) {
      pbcId.value = gs.length ? ((gs[0].pbc || {}).id || '') : '';
    }
    // 默认展开物理模型里的聚合分组。
    const open = {};
    for (const g of out.pbcGroups || []) {
      const agg = g.pbc || {};
      open[agg.id || ''] = true;
    }
    if (!Object.keys(openPhysical.value).length) openPhysical.value = open;
    if (!selSeqId.value && (out.sequences && out.sequences.pbc || []).length) {
      selSeqId.value = out.sequences.pbc[0].id || '';
    }
  } catch (e) {
    if (seq !== loadSeq || props.unit !== targetUnit) return;
    view.value = null;
    loadedUnit.value = '';
    error.value = e.message;
  } finally {
    if (seq === loadSeq && props.unit === targetUnit) adLoading.value = false;
  }
}

watch(
  () => [props.unit, S.tick, unitLoadAction.value, props.previewSource && props.previewSource.project, props.previewSource && props.previewSource.pbcId, props.previewSource && props.previewSource.runId],
  () => { load(); },
  { immediate: true },
);
watch(() => props.unit, () => {
  closeRawMarkdown();
  rawMdText.value = '';
  rawMdVersion.value = '';
});
watch(() => [tab.value, currentPbcID.value], () => {
  apiSearch.value = '';
  eventSearch.value = '';
});
watch(() => [tab.value, currentPbcID.value, nsApis.value.items, nsApis.value.unlabeled, ewApis.value.items, ewApis.value.unlabeled], () => {
  const src = tab.value === 'api-ew' ? ewApis.value : nsApis.value;
  const all = [...src.items, ...src.unlabeled];
  if (!all.length) {
    selApiId.value = '';
    return;
  }
  if (!all.some((a) => apiKey(a) === selApiId.value)) {
    selApiId.value = apiKey(all[0]);
    resetDetailScroll(apiDetailEl);
  }
}, { immediate: true });
watch(() => [tab.value, currentPbcID.value, evs.value.published, evs.value.subscribed, evs.value.unlabeled], () => {
  const all = [...evs.value.published, ...evs.value.subscribed, ...evs.value.unlabeled];
  if (!all.length) {
    selEventId.value = '';
    return;
  }
  if (!all.some((e) => eventKey(e) === selEventId.value)) {
    selEventId.value = eventKey(all[0]);
    resetDetailScroll(eventDetailEl);
  }
}, { immediate: true });
watch(domainFlow, () => {
  if (domainDetail.value) {
    const found = domainFlow.value.aggregates.find((g) => g.key === domainDetail.value.aggregateKey);
    if (!found) domainDetail.value = null;
  }
  if (tab.value === 'aggregate') scheduleDomainFlowMeasure();
});
watch(() => [tab.value, relationFilter.value, colorFilter.value, domainFlow.value.aggregates.length], () => {
  if (tab.value === 'aggregate') scheduleDomainFlowMeasure();
}, { immediate: true });

let erTimer = null;
function scheduleErEdges() {
  if (erTimer) clearTimeout(erTimer);
  nextTick(() => {
    computeErEdges();
    erTimer = setTimeout(() => {
      erTimer = null;
      computeErEdges();
    }, 80);
  });
}
watch(() => [tab.value, physical.value.relations.length, physical.value.tables.length, Object.values(openPhysical.value).join(',')], () => {
  if (tab.value === 'table') scheduleErEdges();
}, { immediate: true });
watch(() => [props.unit, S.tick], () => { nextTick(resetErEls); }, { immediate: true });

let pbcDetailPollTimer = null;
function stopPbcDetailPoll() {
  if (pbcDetailPollTimer) {
    clearInterval(pbcDetailPollTimer);
    pbcDetailPollTimer = null;
  }
}
watch(pbcRunRunning, (running, prev) => {
  stopPbcDetailPoll();
  if (running) {
    pbcDetailPollTimer = setInterval(() => {
      if (!pbcDetailBusy.value) {
        (typeof refreshUnit === 'function' ? refreshUnit() : refresh());
      }
    }, 2000);
  } else if (prev && !running) {
    (typeof refreshUnit === 'function' ? refreshUnit({ syncGlobalBg: true }) : refresh());
  }
}, { immediate: true });
onBeforeUnmount(stopPbcDetailPoll);

function goToPrdTab() {
  S.editArt = 'prd';
  S.planTab = 'edit';
}

async function startPbcDetailDesign(opts = {}) {
  const pd = pbcDesign.value;
  const proj = (pd && pd.projectId) || props.project || S.projId;
  if (!pd || !proj || pbcDetailBusy.value) return;
  pbcDetailBusy.value = true;
  try {
    const body = pbcDetailStartBody(pd, {
      unitId: props.unit,
      allowSkipPrd: !!opts.allowSkipPrd || allowSkipPrd.value,
      resume: !!opts.resume,
      forceRegenerate: !!opts.forceRegenerate,
    });
    const res = await api.startDesignRun(proj, body);
    if (res && res.started) {
      toast(res.resumed ? `已从阶段 ${res.resumeFrom} 继续生成 PBC 详细 AD` : '已发起 PBC 详细 AD 设计（C → D1 → D2 → E → F）', 'ok');
    } else if (res && res.detail) {
      toast(res.detail, '');
    }
    await (typeof refreshUnit === 'function' ? refreshUnit({ syncGlobalBg: true }) : refresh());
    await load();
  } catch (e) {
    toast(e.message || '发起 PBC 详细 AD 失败', 'err');
  } finally {
    pbcDetailBusy.value = false;
  }
}

async function cancelPbcDetailDesign() {
  const pd = pbcDesign.value;
  const proj = (pd && pd.projectId) || props.project || S.projId;
  const runId = pd && pd.run && pd.run.runId;
  if (!proj || !runId || pbcDetailBusy.value) return;
  pbcDetailBusy.value = true;
  try {
    await api.cancelDesignRun(proj, runId, '在 PBC AD 页取消详细设计');
    toast('已取消 PBC 详细 AD 生成', 'ok');
    await (typeof refreshUnit === 'function' ? refreshUnit({ syncGlobalBg: true }) : refresh());
    await load();
  } catch (e) {
    toast(e.message || '取消失败', 'err');
  } finally {
    pbcDetailBusy.value = false;
  }
}

watch(() => [props.unit, showDetailedView.value, view.value && view.value.version, S.role, tab.value === 'eval'], () => {
  if (showDetailedView.value && !props.previewSource) {
    loadEvaluation();
  }
}, { immediate: true });

// ---------- 写操作（结构确认 / 对象级确认 / 授权 / 撤销 / 回退，#IL7LQF） ----------
async function withWrite(label, fn) {
  if (busy.value || props.readonly) return;
  busy.value = true;
  try {
    const out = await fn();
    toast(label + (out && out.version ? '：新版本 ' + out.version : ''), 'ok');
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    busy.value = false;
  }
  await refresh();
  await load();
  await loadEvaluation();
}

function confirmStructure() {
  if (!view.value || !view.value.design) {
    toast('当前没有可确认的结构化契约', 'err');
    return Promise.resolve();
  }
  return withWrite('已确认结构化契约', () =>
    api.confirmADStructure(props.unit, etag.value || view.value.version, view.value.design, '在 PBC AD 确认结构化契约'));
}
function confirmAllObjects() {
  const ids = objectIDs();
  if (!ids.length) {
    toast('这份契约里没有带稳定 ID 的对象可点名确认', 'err');
    return Promise.resolve();
  }
  return withWrite('已完成对象级确认', () =>
    api.confirmADObjects(props.unit, etag.value, ids, '在 PBC AD 对象级确认'));
}
function openRevokeConfirm() {
  revokeConfirmReason.value = '';
  revokeConfirmOpen.value = true;
}
async function submitRevokeConfirm() {
  const reason = (revokeConfirmReason.value || '').trim();
  if (!reason) {
    toast('请填写撤销确认的原因', 'err');
    return;
  }
  await withWrite('已撤销确认', () =>
    api.revokeADConfirm(props.unit, etag.value, [], reason, '在 PBC AD 撤销确认'));
  revokeConfirmOpen.value = false;
  revokeConfirmReason.value = '';
}
function transitionToStrict() {
  return withWrite('已转严格口径（需显式授权）', () =>
    api.transitionADAuthorization(props.unit, etag.value, '在 PBC AD 转严格口径'));
}
function authorizeContract() {
  return withWrite('已授权', () => api.authorizeAD(props.unit, etag.value, view.value ? view.value.version : '', [], '在 PBC AD 授权'));
}
function revokeAuthorization() {
  return withWrite('已撤销授权', () => api.revokeADAuthorization(props.unit, etag.value, '', '在 PBC AD 撤销'));
}
function rollbackTo(version) {
  if (!version) return Promise.resolve();
  return withWrite('已回退为 ' + version + '（新版本，需重新授权）', () =>
    api.rollbackADStructure(props.unit, etag.value, version, '回退到 ' + version));
}

// ---------- 跳转聚焦 ----------
function focusApi(a) {
  if (!a) return;
  selApiId.value = apiKey(a);
  tab.value = a.direction === 'east_west' ? 'api-ew' : 'api-ns';
}
function focusEvent(e) {
  if (!e) return;
  selEventId.value = eventKey(e);
  tab.value = 'event';
}
function backToOverview() {
  S.view = 'ad';
}
function openTab(key) {
  const prev = tab.value;
  tab.value = key;
  archReturn.value = false;
  externalApiDetail.value = null;
  externalEventDetail.value = null;
  if (key !== prev && (key === 'api-ns' || key === 'api-ew')) {
    selApiId.value = '';
    resetDetailScroll(apiDetailEl);
  }
  if (key !== prev && key === 'event') {
    resetDetailScroll(eventDetailEl);
  }
}
function backToArch() {
  tab.value = 'arch';
  archReturn.value = false;
  externalApiDetail.value = null;
  externalEventDetail.value = null;
}
function focusArchApi(payload) {
  const api = (payload && payload.api) || null;
  const edge = (payload && payload.edge) || {};
  const cands = [...nsApis.value.items, ...ewApis.value.items, ...ewApis.value.unlabeled, ...nsApis.value.unlabeled];
  const hit = api && (
    cands.find((a) => apiKey(a) === apiKey(api))
    || cands.find((a) => a.id && a.id === api.id)
    || cands.find((a) => a.method === api.method && a.path === api.path)
  );
  if (hit) {
    apiSearch.value = '';
    selApiId.value = apiKey(hit);
    tab.value = hit.direction === 'east_west' ? 'api-ew' : 'api-ns';
    externalApiDetail.value = null;
    externalEventDetail.value = null;
    archReturn.value = true;
    scrollActiveDirItemIntoView(apiDirEl);
    resetDetailScroll(apiDetailEl);
    return;
  }
  const dep = (payload && payload.edge && payload.edge.dep) || {};
  const src = api || dep || {};
  externalApiDetail.value = {
    name: src.name || edge.label || src.path || '未登记接口',
    apiId: src.id || dep.apiId || edge.apiId || '',
    method: src.method || dep.method || edge.method || '',
    path: src.path || dep.path || edge.path || '',
    fromName: edge.fromName || dep.fromName || currentPBC.value.name || currentPBC.value.id || '',
    toName: edge.toName || dep.toName || '',
    direction: edge.kind === 'outbound' ? '东西向（外部提供方）' : (src.direction === 'north_south' ? '南北向' : src.direction === 'east_west' ? '东西向' : (edge.kind === 'north' ? '南北向' : '东西向')),
    title: edge.title || '',
    sourceText: edge.externalDetail || !edge.local
      ? '外部 PBC / 系统提供；本 PBC 只登记调用依赖摘要，完整契约未在本 PBC 投影中展开（判不了）'
      : '本 PBC 提供；契约详情未在当前投影中展开（判不了）',
  };
  externalEventDetail.value = null;
  tab.value = 'api-ew';
  archReturn.value = true;
}
function focusArchEvent(payload) {
  const row = (payload && payload.row) || null;
  const event = (payload && payload.event) || (row && row.event) || null;
  const flow = (payload && payload.flow) || (row && row.flow) || null;
  const topic = (row && row.topic) || (event && event.topic) || (flow && flow.topic) || '';
  const all = [...evs.value.published, ...evs.value.subscribed, ...evs.value.unlabeled];
  let hit = null;
  if (event && event.id) hit = all.find((x) => x.id === event.id) || null;
  if (!hit && topic) {
    if (row && row.direction === 'in') hit = evs.value.subscribed.find((x) => x.topic === topic) || all.find((x) => x.topic === topic) || null;
    else hit = evs.value.published.find((x) => x.topic === topic) || all.find((x) => x.topic === topic) || null;
  }
  if (hit) {
    eventSearch.value = '';
    selEventId.value = eventKey(hit);
    externalEventDetail.value = null;
    scrollActiveDirItemIntoView(eventDirEl);
    resetDetailScroll(eventDetailEl);
  } else {
    externalEventDetail.value = {
      name: (event && event.name) || (row && row.name) || topic || '未登记事件',
      topic: topic || '未登记',
      direction: row && row.direction === 'out' ? '发布流向（本 PBC → 外部）' : '订阅（外部 → 本 PBC）',
      producer: (row && row.producerName) || (flow && flow.producerName) || '未登记',
      consumer: (row && row.consumerName) || (flow && flow.consumerName) || '未登记',
      payload: (event && event.payload) || (flow && flow.payload) || '未登记',
      eventId: (event && event.id) || (row && row.id) || '未登记',
      sourceText: '该事件未在本 PBC 的发布/订阅条目中展开（判不了）',
    };
  }
  externalApiDetail.value = null;
  tab.value = 'event';
  archReturn.value = true;
}

// ---------- 抽屉：详情 ----------
function openDomainFlowDetail(aggFlow, kind, item, focusKey = '') {
  if (!aggFlow) return;
  const targetKey = focusKey || (kind === 'aggregate' || kind === 'root' ? aggFlow.root.key : '');
  pinnedDomainFocus.value = targetKey ? { aggKey: aggFlow.key, key: targetKey } : null;
  domainDetail.value = {
    aggregateKey: aggFlow.key,
    kind: kind || 'aggregate',
    item: item || aggFlow.raw,
    aggregate: aggFlow.raw,
    aggFlow,
  };
}
const detailTrace = computed(() => {
  if (!domainDetail.value) return { tables: [], apis: [], events: [], at: [], missing: [] };
  return aggregateTrace(view.value, pbcId.value, domainDetail.value.aggregate);
});
const detailAggregate = computed(() => domainDetail.value && domainDetail.value.aggregate);
const detailAggFlow = computed(() => {
  if (!domainDetail.value) return null;
  return domainFlow.value.aggregates.find((a) => a.key === domainDetail.value.aggregateKey) || domainDetail.value.aggFlow || null;
});
const detailStory = computed(() => {
  if (!domainDetail.value || !detailAggFlow.value) return null;
  return buildNodeDetailStory(detailAggFlow.value, domainDetail.value.kind, domainDetail.value.item);
});
function closeDetail() {
  domainDetail.value = null;
  pinnedDomainFocus.value = null;
}

// ---------- 抽屉：新增 / 编辑 ----------
const FORMS = {
  service: {
    block: 'components', label: '服务', ownerField: 'ownerPbcId',
    fields: [
      { key: 'name', label: '名称' },
      { key: 'type', label: '类型' },
      { key: 'responsibility', label: '职责' },
      { key: 'port', label: '端口', type: 'number' },
    ],
  },
  aggregate: {
    block: 'aggregates', label: '聚合', ownerField: 'pbcId',
    fields: [
      { key: 'name', label: '聚合名称' },
      { key: 'root', label: '聚合根' },
      { key: 'contextId', label: '所属上下文 ID（可选）' },
      { key: 'responsibility', label: '业务职责' },
      { key: 'identity', label: '身份标识' },
      { key: 'lifecycle', label: '生命周期' },
      { key: 'entities', label: '实体（JSON 数组）', json: true },
      { key: 'valueObjects', label: '值对象（JSON 数组）', json: true },
      { key: 'commands', label: '命令（JSON 数组）', json: true },
      { key: 'invariants', label: '不变量（JSON 数组）', json: true },
      { key: 'stateMachine', label: '状态机（JSON 数组）', json: true },
      { key: 'domainServices', label: '领域服务（JSON 数组）', json: true },
      { key: 'domainEvents', label: '领域事件（JSON 数组）', json: true },
    ],
  },
  table: {
    block: 'tables', label: '表', ownerField: 'pbcId', special: 'table',
    fields: [
      { key: 'name', label: '英文表名' },
      { key: 'cnName', label: '中文名称' },
      { key: 'aggregateId', label: '所属聚合', select: 'aggregates' },
    ],
  },
  api: {
    block: 'apis', label: '接口', ownerField: 'providerPbcId',
    fields: [
      { key: 'name', label: '名称' },
      { key: 'method', label: '方法' },
      { key: 'path', label: '路径' },
      { key: 'direction', label: '方向', options: [['north_south', '南北向'], ['east_west', '东西向']] },
      { key: 'providerComponentId', label: '实现组件 ID' },
      { key: 'consumers', label: '调用方 / 消费方（逗号分隔）', list: true },
      { key: 'request', label: '请求参数 / Schema 摘要' },
      { key: 'response', label: '响应字段 / Schema 摘要' },
      { key: 'schema', label: '契约 Schema 引用' },
      { key: 'errors', label: '错误码（JSON 数组）', json: true },
    ],
  },
  event: {
    block: 'events', label: '事件', ownerField: 'producerPbcId',
    fields: [
      { key: 'name', label: '事件名称' },
      { key: 'topic', label: 'Topic' },
      { key: 'direction', label: '方向', options: [['pub', '发布'], ['sub', '订阅']] },
      { key: 'producerComponentId', label: '生产组件 ID' },
      { key: 'consumers', label: '消费者 PBC（逗号分隔）', list: true },
      { key: 'payload', label: 'Payload' },
      { key: 'schema', label: '契约 Schema 引用' },
    ],
  },
};

function defaultBody(kind) {
  const form = FORMS[kind];
  const body = {};
  for (const f of form.fields) {
    if (f.list) body[f.key] = '';
    else if (f.json) body[f.key] = [];
    else if (f.key === 'port') body[f.key] = 0;
    else body[f.key] = '';
  }
  if (kind === 'api') {
    body.method = 'GET';
    body.direction = tab.value === 'api-ew' ? 'east_west' : 'north_south';
    body.errors = [];
  }
  if (kind === 'event') body.direction = 'pub';
  if (kind === 'table') {
    body.aggregateId = ((physical.value.aggregates || [])[0] || {}).id || '';
    body.columns = [{ name: 'id', type: 'bigint', primaryKey: true, nullable: false }];
    body.indexes = [];
    body.constraints = [];
  }
  if (kind === 'aggregate') {
    body.entities = [{ name: '', fields: [] }];
  }
  return body;
}

function openEdit(kind, item, opts = {}) {
  if (props.readonly) return;
  const form = FORMS[kind];
  if (!form) return;
  editError.value = '';
  let body;
  if (item) {
    body = {};
    for (const f of form.fields) {
      if (f.list) body[f.key] = listOf(item[f.key]).join('、');
      else if (f.json) body[f.key] = listOf(item[f.key]).map((x) => JSON.parse(JSON.stringify(x)));
      else body[f.key] = item[f.key] == null ? '' : item[f.key];
    }
    if (kind === 'table') {
      body.columns = listOf(item.columns).map((c) => ({ ...c }));
      body.indexes = listOf(item.indexes).map((x) => ({ ...x, columnsText: listOf(x.columns).join(',') }));
      body.constraints = listOf(item.constraints).map((x) => ({
        ...x,
        columnsText: listOf(x.columns).join(','),
        refTable: x.refTable || '',
        refColumnsText: listOf(x.refColumns).join(','),
        cardinality: x.cardinality || '',
      }));
    }
  } else {
    body = defaultBody(kind);
    if (kind === 'event' && opts === 'sub') body.direction = 'sub';
  }
  if (form.ownerField) body[form.ownerField] = body[form.ownerField] || currentPbcID.value;
  const orig = JSON.parse(JSON.stringify(body));
  for (const k of Object.keys(editJSON)) delete editJSON[k];
  for (const f of form.fields) {
    if (f.json) editJSON[f.key] = JSON.stringify(body[f.key] == null ? [] : body[f.key], null, 2);
  }
  if (kind === 'table') {
    editJSON.columns = JSON.stringify(body.columns, null, 2);
  }
  editDrawer.value = {
    kind, block: form.block, form, label: form.label,
    id: item && item.id ? item.id : '',
    isNew: !(item && item.id),
    sourceItem: item || null,
    body, orig, pbcId: currentPbcID.value,
  };
}

function addTableForAggregate(agg) {
  openEdit('table', null);
  if (editDrawer.value && agg && agg.id) editDrawer.value.body.aggregateId = agg.id;
}

function syncJSON(key) {
  try {
    editDrawer.value.body[key] = JSON.parse(editJSON[key] || '[]');
    editError.value = '';
  } catch (e) {
    editError.value = `字段 ${key} 不是合法 JSON：` + e.message;
  }
}

function closeEdit() {
  editDrawer.value = null;
  editError.value = '';
}

function onKey(e) {
  if (e.key !== 'Escape') return;
  if (editDrawer.value) closeEdit();
  else if (tableDetail.value) closeTableDetail();
  else if (domainDetail.value) closeDetail();
  else if (selectedErTableId.value || selectedErEdgeId.value) clearErFocus();
}
if (typeof window !== 'undefined') window.addEventListener('keydown', onKey);
onBeforeUnmount(() => {
  if (typeof window !== 'undefined') {
    window.removeEventListener('keydown', onKey);
    window.removeEventListener('resize', onErResize);
    window.removeEventListener('resize', measureDomainFlows);
  }
  if (domainResizeObs) {
    domainResizeObs.disconnect();
    domainResizeObs = null;
  }
  if (domainMeasureTimer) {
    clearTimeout(domainMeasureTimer);
    domainMeasureTimer = null;
  }
});
if (typeof window !== 'undefined') {
  window.addEventListener('resize', onErResize);
  window.addEventListener('resize', measureDomainFlows);
}

function normalizeBody(kind, body) {
  const form = FORMS[kind];
  const out = {};
  for (const f of form.fields) {
    let v = body[f.key];
    if (f.list) v = String(v || '').split(/[,，、\s]+/).map((s) => s.trim()).filter(Boolean);
    if (f.json) {
      if (typeof v === 'string') {
        try { v = JSON.parse(v); } catch { throw new Error(`字段 ${f.key} 不是合法 JSON`); }
      }
      v = Array.isArray(v) ? v : [];
    }
    if (f.type === 'number') v = Number(v || 0);
    if (v === undefined || v === null) v = '';
    out[f.key] = v;
  }
  if (form.ownerField) out[form.ownerField] = body[form.ownerField] || currentPbcID.value;
  if (kind === 'table') {
    out.columns = listOf(body.columns).map((c) => {
      const col = { name: String(c.name || '').trim(), type: String(c.type || '').trim() };
      if (c.id) col.id = c.id;
      if (c.primaryKey) col.primaryKey = true;
      if (c.nullable) col.nullable = true;
      return col;
    });
    out.indexes = listOf(body.indexes).map((x) => {
      const idx = {
        name: String(x.name || '').trim(),
        columns: String(x.columnsText != null ? x.columnsText : listOf(x.columns).join(','))
          .split(/[,，\s]+/).map((s) => s.trim()).filter(Boolean),
      };
      if (x.id) idx.id = x.id;
      if (x.unique) idx.unique = true;
      return idx;
    });
    out.constraints = listOf(body.constraints).map((x) => {
      const cons = { name: String(x.name || '').trim(), kind: String(x.kind || '').trim() };
      if (x.id) cons.id = x.id;
      const cols = String(x.columnsText != null ? x.columnsText : listOf(x.columns).join(','))
        .split(/[,，\s]+/).map((s) => s.trim()).filter(Boolean);
      const refCols = String(x.refColumnsText != null ? x.refColumnsText : listOf(x.refColumns).join(','))
        .split(/[,，\s]+/).map((s) => s.trim()).filter(Boolean);
      if (cols.length) cons.columns = cols;
      if (String(x.refTable || '').trim()) cons.refTable = String(x.refTable).trim();
      if (refCols.length) cons.refColumns = refCols;
      if (String(x.cardinality || '').trim()) cons.cardinality = String(x.cardinality).trim();
      return cons;
    });
  }
  return out;
}

async function saveEdit() {
  if (!editDrawer.value || editBusy.value) return;
  const { kind, block, id, isNew, body, orig } = editDrawer.value;
  let normalized;
  try {
    normalized = normalizeBody(kind, body);
  } catch (e) {
    editError.value = e.message;
    return;
  }
  const patchItem = {};
  if (!isNew) {
    patchItem.id = id;
    const origNorm = normalizeBody(kind, orig);
    for (const [k, v] of Object.entries(normalized)) {
      if (k === 'id') continue;
      if (JSON.stringify(v) !== JSON.stringify(origNorm[k])) patchItem[k] = v;
    }
    if (Object.keys(patchItem).length === 1) {
      editError.value = '没有改动';
      return;
    }
  } else {
    for (const [k, v] of Object.entries(normalized)) {
      if (v === '' || (Array.isArray(v) && v.length === 0 && k !== 'entities' && k !== 'columns' && k !== 'errors')) continue;
      patchItem[k] = v;
    }
  }
  editBusy.value = true;
  editError.value = '';
  try {
    const out = await api.updateADStructure(props.unit, etag.value, { [block]: [patchItem] },
      (isNew ? '新增' : '编辑') + editDrawer.value.label + (id ? ' ' + id : ''));
    const notes = (out && out.patchIssues) || [];
    // 先把最新视图拉回来再关抽屉：否则用户紧接着再保存会拿着旧 ETag 撞 409。
    await refresh();
    await load();
    closeEdit();
    if (domainDetail.value) closeDetail();
    if (notes.length) {
      toast('已保存为新草稿；' + (notes[0].text || '有字段未采纳'), 'warn');
    } else {
      toast('已保存为新草稿' + (out && out.version ? ' ' + out.version : ''), 'ok');
    }
    if (out && out.revokedGrantId) {
      toast('内容已变，原授权已自动撤销', 'warn');
    }
  } catch (e) {
    editError.value = e.message;
  } finally {
    editBusy.value = false;
  }
}

async function deleteById(kind, item) {
  if (!item || !item.id || props.readonly || busy.value) return;
  const form = FORMS[kind];
  if (!form) return;
  busy.value = true;
  try {
    await api.updateADStructure(props.unit, etag.value, { [form.block]: [{ id: item.id, $delete: true }] },
      '删除' + form.label + ' ' + item.id);
    await refresh();
    await load();
    if (domainDetail.value) closeDetail();
    toast('已删除 ' + item.id + '，落一版新草稿', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    busy.value = false;
  }
}

async function deleteItem() {
  if (!editDrawer.value || editBusy.value || editDrawer.value.isNew) return;
  const { block, id, label } = editDrawer.value;
  editBusy.value = true;
  editError.value = '';
  try {
    await api.updateADStructure(props.unit, etag.value, { [block]: [{ id, $delete: true }] },
      '删除' + label + ' ' + id);
    await refresh();
    await load();
    closeEdit();
    if (domainDetail.value) closeDetail();
    toast('已删除 ' + id + '，落一版新草稿', 'ok');
  } catch (e) {
    editError.value = e.message;
  } finally {
    editBusy.value = false;
  }
}

function editFromCheck(row) {
  if (!row || !row.targetKind) return;
  const kind = row.targetKind;
  const form = FORMS[kind];
  if (!form) return;
  const pool = kind === 'service' ? arch.value.components
    : kind === 'aggregate' ? arch.value.aggregates
      : kind === 'table' ? arch.value.tables
        : kind === 'api' ? [...nsApis.value.items, ...ewApis.value.items]
          : [...evs.value.published, ...evs.value.subscribed, ...evs.value.unlabeled];
  const item = pool.find((x) => x.id === row.targetId) || null;
  if (item) openEdit(kind, item);
}

// 领域模型三段式布局几何与因果联动已抽至 web/src/adDomainFlow.js。

function togglePhysical(id) {
  const cur = openPhysical.value[id] !== false;
  openPhysical.value = { ...openPhysical.value, [id]: !cur };
}
function aggName(id) {
  const a = (physical.value.aggregates || []).find((x) => x.id === id);
  return a ? (a.name || a.id) : (id || '未关联聚合');
}
function svcName(id) {
  const c = (arch.value.components || []).find((x) => x.id === id);
  return c ? c.name : id;
}
function seqNameMap() {
  const names = {};
  const design = (view.value && view.value.design) || {};
  for (const list of [design.components, design.pbcs, design.actors, design.datastores, design.middleware, design.aggregates]) {
    for (const x of listOf(list)) if (x.id) names[x.id] = x.name || x.id;
  }
  return names;
}
function actorName(id) {
  const key = String(id || '').trim();
  if (!key) return '';
  const p = project.value;
  if (p && p.actorNames && p.actorNames[key]) return p.actorNames[key];
  const design = (view.value && view.value.design) || {};
  for (const a of listOf(design.actors)) {
    if (a && a.id === key && a.name) return a.name;
  }
  return key;
}
function resolveEntityName(id) {
  const key = String(id || '').trim();
  if (!key) return '';
  const an = actorName(key);
  if (an && an !== key) return an;
  const names = seqNameMap();
  return names[key] || key;
}
function consumerText(api) {
  const ids = listOf(api && api.consumers).map((x) => String(x || '').trim()).filter(Boolean);
  if (!ids.length) return '未登记';
  return ids.map((id) => {
    const name = actorName(id);
    return name && name !== id ? `${name}（${id}）` : id;
  }).join('、');
}
function subscriptionProducer(ev) {
  const topic = String((ev && ev.topic) || '').trim();
  const p = project.value;
  if (!p) return null;
  const key = localPbcKey.value;
  const subs = listOf(p.subscriptions).filter((x) => x && x.topic === topic);
  const match = subs.find((x) => x.resolved && (!key || !x.consumerKey || x.consumerKey === key))
    || subs.find((x) => x.resolved)
    || null;
  if (match) return match;
  const flow = listOf(p.eventFlows).find((f) => f && f.topic === topic && (!key || f.producerKey !== key));
  if (flow) return { producerName: flow.producerName, producerKey: flow.producerKey, resolved: true };
  return null;
}
function subscriptionProducerText(ev) {
  const hit = subscriptionProducer(ev);
  if (hit && hit.producerName) return hit.producerName;
  return '未登记生产者（项目内无发布方）';
}

// ---------- 物理模型 ER 叠层：按当前渲染出的表卡片位置画边（含 1:1 / 1:N / N:1 鸦脚与基数胶囊） ----------
const erBoard = ref(null);
const erGrid = ref(null);
const erTableEls = new Map();
const erEdgePaths = ref([]);
const erOverlay = reactive({ w: 0, h: 0 });
const hoveredErEdgeId = ref('');
const hoveredErTableId = ref('');
const selectedErEdgeId = ref('');
const selectedErTableId = ref('');
// 默认精简为实体与关系视图，隐藏冗余字段和索引列表；点击卡片聚焦链路，点击「明细 ›」看明细，也可手动展开字段（#IL58PJ / #IL5SRM）。
const erCompact = ref(true);
const tableDetail = ref(null);
let erResizeObs = null;
watch([erBoard, erGrid], ([boardEl, gridEl]) => {
  if (erResizeObs) {
    erResizeObs.disconnect();
    erResizeObs = null;
  }
  if (typeof ResizeObserver !== 'undefined' && (boardEl || gridEl)) {
    erResizeObs = new ResizeObserver(() => computeErEdges());
    if (boardEl) erResizeObs.observe(boardEl);
    if (gridEl) erResizeObs.observe(gridEl);
  }
});
watch(erCompact, () => { nextTick(computeErEdges); });
watch(() => [props.unit, tab.value], () => { clearErFocus(); });
onBeforeUnmount(() => {
  if (erResizeObs) erResizeObs.disconnect();
  if (erTimer) {
    clearTimeout(erTimer);
    erTimer = null;
  }
});

function tableCnName(t) {
  if (!t) return '';
  const map = (physical.value && physical.value.tableCnNames) || {};
  return map[t.id] || map[t.name] || t.cnName || '';
}
function tableCnNameByKey(key) {
  if (!key) return '';
  const map = (physical.value && physical.value.tableCnNames) || {};
  return map[key] || '';
}
function tableDisplayTitle(t) {
  if (!t) return '';
  const cn = tableCnName(t);
  const en = t.name || t.id || '';
  if (cn && en && cn !== en) return `${cn}（${en}）`;
  return cn || en;
}
function clearErFocus() {
  selectedErTableId.value = '';
  selectedErEdgeId.value = '';
}
function toggleErTableFocus(t) {
  const tk = erKey(t);
  if (!tk) return;
  selectedErEdgeId.value = '';
  selectedErTableId.value = selectedErTableId.value === tk ? '' : tk;
}
function toggleErEdgeFocus(e) {
  if (!e || !e.id) return;
  selectedErTableId.value = '';
  selectedErEdgeId.value = selectedErEdgeId.value === e.id ? '' : e.id;
}
function onErBoardClick(ev) {
  if (!selectedErTableId.value && !selectedErEdgeId.value) return;
  const target = ev && ev.target;
  if (target && typeof target.closest === 'function') {
    if (target.closest('.er-table') || target.closest('.er-overlay-edge')) return;
  }
  clearErFocus();
}
const activeErEdgeId = computed(() => hoveredErEdgeId.value || selectedErEdgeId.value);
const activeErTableId = computed(() => {
  if (hoveredErEdgeId.value) return '';
  if (hoveredErTableId.value) return hoveredErTableId.value;
  if (selectedErEdgeId.value) return '';
  return selectedErTableId.value;
});
const hasErFocus = computed(() => !!(activeErEdgeId.value || activeErTableId.value));
const pinnedErTable = computed(() => {
  if (!selectedErTableId.value) return null;
  return listOf(physical.value.tables).find((t) => erKey(t) === selectedErTableId.value) || null;
});
const pinnedErEdge = computed(() => {
  if (!selectedErEdgeId.value) return null;
  return erEdgePaths.value.find((e) => e.id === selectedErEdgeId.value) || null;
});
const orderedErEdgePaths = computed(() => {
  const inactive = [];
  const active = [];
  for (const e of erEdgePaths.value) {
    if (isErEdgeActive(e)) active.push(e);
    else inactive.push(e);
  }
  return [...inactive, ...active];
});

function keyColumnsOf(table) {
  return listOf(table && table.columns).filter((c) => c && (c.primaryKey || fkBadgeFor(table, c.name)));
}
function openTableCard(t) {
  if (!t) return;
  if (!props.readonly) {
    openEdit('table', t);
    return;
  }
  tableDetail.value = t;
}
function closeTableDetail() {
  tableDetail.value = null;
}
function relationsOfTable(t) {
  if (!t) return [];
  const id = t.id || '';
  const name = t.name || '';
  return listOf(physical.value.relations).filter((r) => (id && (r.fromTableId === id || r.toTableId === id))
    || (name && (r.fromTable === name || r.toTable === name)));
}

const fkBadgeByTableCol = computed(() => {
  const m = new Map();
  for (const r of listOf(physical.value.relations)) {
    if (!r || !r.verified || !r.fromColumn) continue;
    const keys = [r.fromTableId, r.fromTable].filter(Boolean);
    for (const tk of keys) {
      m.set(`${tk}::${r.fromColumn}`, {
        toTable: r.toTable || r.toTableId,
        toColumn: r.toColumn || 'id',
        cardinality: r.cardinality || 'N:1',
        kind: r.kind,
      });
    }
  }
  return m;
});
function fkBadgeFor(table, colName) {
  if (!table || !colName) return null;
  return fkBadgeByTableCol.value.get(`${table.id}::${colName}`)
    || fkBadgeByTableCol.value.get(`${table.name}::${colName}`)
    || null;
}
function erCardEnds(cardinality) {
  const raw = String(cardinality || 'N:1').trim().toUpperCase();
  const parts = raw.split(':');
  const left = parts[0] || 'N';
  const right = parts[1] || '1';
  return {
    startMany: /[NM\*]/.test(left),
    endMany: /[NM\*]/.test(right),
    label: raw || 'N:1',
  };
}
function isErEdgeActive(e) {
  if (activeErEdgeId.value) return activeErEdgeId.value === e.id;
  if (activeErTableId.value) {
    return e.fromTableKey === activeErTableId.value || e.toTableKey === activeErTableId.value;
  }
  return false;
}
function isErEdgeDim(e) {
  if (!hasErFocus.value) return false;
  return !isErEdgeActive(e);
}
function isErTablePrimary(t) {
  const tk = erKey(t);
  return !!(tk && activeErTableId.value && activeErTableId.value === tk);
}
function isErTableActive(t) {
  const tk = erKey(t);
  if (!tk) return false;
  if (activeErTableId.value) {
    if (activeErTableId.value === tk) return true;
    return erEdgePaths.value.some((e) => (e.fromTableKey === activeErTableId.value && e.toTableKey === tk)
      || (e.toTableKey === activeErTableId.value && e.fromTableKey === tk));
  }
  if (activeErEdgeId.value) {
    const hit = erEdgePaths.value.find((e) => e.id === activeErEdgeId.value);
    return !!(hit && (hit.fromTableKey === tk || hit.toTableKey === tk));
  }
  return false;
}
function isErTableDim(t) {
  if (!hasErFocus.value) return false;
  return !isErTableActive(t);
}
function isErColumnHot(table, colName) {
  if (!hasErFocus.value || !table || !colName) return false;
  const tk = erKey(table);
  return erEdgePaths.value.some((e) => isErEdgeActive(e)
    && ((e.fromTableKey === tk && e.fromColumn === colName)
      || (e.toTableKey === tk && e.toColumn === colName)));
}
function erFieldPlaceholder(f) {
  if (!editDrawer.value || editDrawer.value.kind !== 'table') return '';
  if (f.key === 'cnName') {
    const autoCn = editDrawer.value.sourceItem ? tableCnName(editDrawer.value.sourceItem) : '';
    return autoCn ? `默认：${autoCn}（可填写自定义中文名称）` : '如：设备台账、空间节点';
  }
  if (f.key === 'name') return '如：device、space_node';
  return '';
}
function erKey(t) { return (t && (t.id || t.name)) || ''; }
function setErTableRef(t, el) {
  const key = erKey(t);
  if (!key) return;
  if (el) erTableEls.set(key, el);
  else erTableEls.delete(key);
}
function resetErEls() { erTableEls.clear(); }
function computeErEdges() {
  const board = erBoard.value;
  if (!board) { erEdgePaths.value = []; return; }
  const br = board.getBoundingClientRect();
  erOverlay.w = board.scrollWidth || br.width || 0;
  erOverlay.h = board.scrollHeight || br.height || 0;
  const allBoxes = [];
  for (const [tk, el] of erTableEls.entries()) {
    if (!el) continue;
    const r = el.getBoundingClientRect();
    allBoxes.push({
      key: tk,
      name: el.getAttribute('data-table-name') || '',
      x: r.left - br.left + (board.scrollLeft || 0),
      y: r.top - br.top + (board.scrollTop || 0),
      w: r.width,
      h: r.height,
    });
  }
  erEdgePaths.value = routeErEdges(allBoxes, physical.value.relations);
}
function onErResize() { nextTick(computeErEdges); }
</script>

<template>
  <div class="ad-pbc" data-testid="ad-pbc-ad">
    <div class="ch ad-pbc-head">
      <button
        v-if="!previewSource"
        type="button"
        class="btn tiny ad-pbc-back"
        data-testid="ad-back-overview"
        title="返回项目级整体 AD 视图"
        @click="backToOverview"
      >← 返回项目 AD</button>
      <span v-html="icon('layers')" />
      <h3>PBC AD · {{ currentPBC.name || (pbcDesign && pbcDesign.pbcName) || '本单元' }}</h3>
      <span
        v-if="isAdViewLoading"
        class="tag t-gray"
        data-testid="ad-pbc-loading-tag"
      >{{ latestUnitADVersion ? `正在加载 AD ${latestUnitADVersion}…` : '正在加载 AD…' }}</span>
      <span
        v-else-if="showMacroPendingBadge"
        class="tag"
        :class="isMacroSkeleton ? 't-warn' : 't-info'"
        data-testid="ad-pbc-macro-skeleton-tag"
      >{{ isMacroSkeleton ? '战略骨架 · 待生成详细 AD' : '已绑定宏观边界 · 待生成详细 AD' }}</span>
      <span class="spacer" />
      <button
        v-if="!previewSource && showDetailedView"
        type="button"
        class="btn tiny"
        title="查看并下载进入代码仓库 docs/ad.md 的完整原始 Markdown"
        data-testid="pbc-ad-raw-md-btn"
        @click="openRawMarkdown"
      >原始 Markdown</button>
      <button
        v-if="!previewSource && showDetailedView && !readonly && pbcDesign && (pbcDesign.canGenerate || pbcDesign.canSkipPrd) && !pbcRunRunning"
        type="button"
        class="btn tiny"
        :disabled="pbcDetailBusy"
        title="按当前最新 PRD / AT / 原型重新执行 C–F 生成 PBC 详细 AD"
        data-testid="pbc-ad-regenerate-btn"
        @click="startPbcDetailDesign({ forceRegenerate: true })"
      >按最新 PRD/AT/原型重算</button>
      <span v-if="showDetailedView" class="tag" :class="source.tone" data-testid="ad-pbc-source">{{ source.text }}</span>
      <span v-if="showDetailedView" class="small muted" data-testid="ad-pbc-version">AD {{ view.version }}</span>
    </div>

    <!-- 上游 PRD / AT 漂移防脑裂提示条（#IL5UIB） -->
    <div v-if="!previewSource && driftBanner.stale" class="pbc-drift-bar" data-testid="pbc-ad-upstream-drift">
      <div class="pbc-drift-main">
        <span class="tag t-warn">上游已更新</span>
        <span class="small"><b>{{ driftBanner.headline }}</b></span>
        <span class="small muted" data-testid="pbc-ad-drift-reasons">{{ driftBanner.reasons.join('；') }}</span>
      </div>
      <button
        type="button"
        class="btn small primary"
        :disabled="pbcDetailBusy || pbcRunRunning || readonly"
        data-testid="pbc-ad-regenerate-drift"
        @click="startPbcDetailDesign({ forceRegenerate: true })"
      >{{ pbcRunRunning ? '重新生成中…' : '按最新上游重新生成 PBC 详细 AD' }}</button>
    </div>

    <!-- 两段式 AD 阶段二入口：上游输入就绪状态条 + 生成 PBC 详细 AD + C→D1→D2→E→F 进度（#IL5UIB） -->
    <div v-if="showPbcStage2Card" class="pbc-stage2-card" data-testid="pbc-ad-two-stage">
      <div class="pbc-stage2-head">
        <div>
          <b class="small">
            <template v-if="pbcRunRunning">正在生成 PBC 详细 AD（C → D1 → D2 → E → F）</template>
            <template v-else-if="macroBound && !showDetailedView">已绑定项目宏观 AD 边界 · 尚未生成 PBC 详细 AD</template>
            <template v-else-if="isMacroSkeleton">当前为项目宏观 AD 绑定的战略骨架 · 尚未生成 PBC 详细 AD</template>
            <template v-else>阶段二 · 基于本 PBC 的 PRD / AT 生成详细 AD</template>
          </b>
          <div class="small muted" style="margin-top: 2px">
            消费项目宏观 AD 边界与本 PBC 最新 PRD / AT（及可选原型），仅在本 PBC 边界内推导领域聚合、物理表、南北/东西向接口、事件时序与 ADR。
          </div>
          <div v-if="macroBoundarySummary && !showDetailedView" class="pbc-macro-summary" data-testid="pbc-ad-macro-boundary">
            <div class="pbc-macro-summary-head">
              <span v-if="macroBoundarySummary.pbcId" class="tag t-gray mono">{{ macroBoundarySummary.pbcId }}</span>
              <b class="small">{{ macroBoundarySummary.pbcName || '本 PBC' }}</b>
              <span v-if="macroBoundarySummary.macroRunId" class="small muted mono">来源 {{ macroBoundarySummary.macroRunId }}</span>
            </div>
            <div v-if="macroBoundarySummary.responsibility" class="small pbc-macro-summary-text" data-testid="pbc-ad-macro-responsibility">
              <span class="muted">职责边界：</span>{{ macroBoundarySummary.responsibility }}
            </div>
            <div v-if="macroBoundarySummary.boundary" class="small muted">
              <span>对外边界：</span>{{ macroBoundarySummary.boundary }}
            </div>
            <div v-if="macroBoundarySummary.contextNames.length" class="pbc-macro-summary-ctxs" data-testid="pbc-ad-macro-contexts">
              <span v-for="ctx in macroBoundarySummary.contextNames" :key="ctx" class="pbc-macro-ctx-chip">{{ ctx }}</span>
            </div>
          </div>
        </div>
        <div class="row wrap" style="gap: 6px; align-items: center">
          <button
            v-if="pbcDesign.canResume"
            type="button"
            class="btn small primary"
            :disabled="pbcDetailBusy"
            data-testid="pbc-ad-resume-detail"
            @click="startPbcDetailDesign({ resume: true })"
          >从阶段 {{ pbcDesign.resumeStage }} 继续</button>
          <button
            v-if="!pbcRunRunning"
            type="button"
            class="btn small primary"
            :disabled="!canTriggerPbcDetail"
            :title="!canTriggerPbcDetail ? (pbcDesign.blockedReason || '请先补齐上游输入') : '基于本 PBC 的 PRD / AT 触发阶段 C–F 详细设计'"
            data-testid="pbc-ad-generate-detail"
            @click="startPbcDetailDesign({})"
          >{{ pbcDetailBusy ? '发起中…' : '基于 PRD / AT 生成 PBC 详细 AD' }}</button>
          <button
            v-if="pbcDesign.canCancel"
            type="button"
            class="btn small"
            :disabled="pbcDetailBusy"
            data-testid="pbc-ad-cancel-detail"
            @click="cancelPbcDetailDesign"
          >取消生成</button>
        </div>
      </div>

      <div class="pbc-stage2-inputs" data-testid="pbc-ad-inputs">
        <span
          v-for="chip in pbcInputChips"
          :key="'in-' + chip.key"
          class="pbc-input-chip"
          :title="chip.detail"
          :data-testid="'pbc-ad-input-' + chip.key"
        >
          <span class="small muted">{{ chip.label }}</span>
          <span class="tag" :class="chip.tone">{{ chip.stateText }}</span>
        </span>
        <template v-if="pbcDesign.needsPrd && !pbcRunRunning">
          <button type="button" class="btn tiny" data-testid="pbc-ad-go-prd" @click="goToPrdTab">去 PRD 页编写 / 导入</button>
          <label class="pbc-skip-prd small muted">
            <input v-model="allowSkipPrd" type="checkbox" data-testid="pbc-ad-skip-prd" />
            <span>跳过 PRD 快速生成</span>
          </label>
        </template>
      </div>

      <div v-if="pbcDesign.blockedReason && !canTriggerPbcDetail && !pbcRunRunning" class="small muted" style="margin-top: 4px" data-testid="pbc-ad-blocked-reason">
        {{ pbcDesign.blockedReason }}
      </div>

      <div v-if="pbcRun && pbcRun.status !== 'not_started'" class="pbc-stage2-progress" data-testid="pbc-ad-stage-progress">
        <span
          v-for="st in pbcStageSteps"
          :key="'pstep-' + st.key"
          class="pbc-stage-pill"
          :class="'st-' + st.state"
          :data-stage="st.key"
          :data-state="st.state"
        >
          <span class="pbc-stage-dot" />
          <span>{{ st.label }}</span>
        </span>
      </div>
      <div v-if="pbcRunBanner.kind === 'recovering'" class="small pbc-run-recovering" style="margin-top: 6px" data-testid="pbc-ad-run-recovering">
        <div>{{ pbcRunBanner.headline }}</div>
        <details v-if="pbcRunBanner.detail" class="pbc-run-recovering-details">
          <summary class="muted">查看当前自动修复详情</summary>
          <div class="muted">{{ pbcRunBanner.detail }}</div>
        </details>
      </div>
      <div v-else-if="pbcRunBanner.kind === 'blocked'" class="small ad-warn" style="margin-top: 6px" data-testid="pbc-ad-run-error">
        <b>{{ pbcRunBanner.headline }}</b>{{ pbcRunBanner.detail }}
      </div>
    </div>

    <div v-if="view && (view.candidate || view.source === 'design_draft')" class="small ad-candidate-note" data-testid="ad-pbc-candidate-note">
      候选 PBC · 设计草案（只读）：来自完成的设计快照；尚未绑定交付单元，绑定不会自动确认或授权。
    </div>
    <div v-if="isAdViewLoading" class="pbc-ad-loading" role="status" aria-live="polite" data-testid="ad-pbc-loading">
      <div class="pbc-ad-loading-head small muted">
        <span class="spin" aria-hidden="true" />
        <span>
          <template v-if="unitStateLoading">正在加载单元状态…</template>
          <template v-else>正在加载 PBC 详细 AD 结构视图{{ latestUnitADVersion ? `（AD ${latestUnitADVersion}）` : '' }}…</template>
        </span>
      </div>
      <div class="pbc-ad-skel-tabs" aria-hidden="true">
        <span v-for="n in 6" :key="'skt-' + n" class="pbc-ad-skel-pill" />
      </div>
      <div class="pbc-ad-skel-grid" aria-hidden="true">
        <div class="pbc-ad-skel-col">
          <span v-for="n in 5" :key="'skl-' + n" class="pbc-ad-skel-line" />
        </div>
        <div class="pbc-ad-skel-main">
          <span class="pbc-ad-skel-title" />
          <span v-for="n in 5" :key="'skr-' + n" class="pbc-ad-skel-line" />
        </div>
      </div>
    </div>
    <div v-else-if="error && !showPbcStage2Card" class="small ad-warn" data-testid="ad-pbc-error">
      判不了：{{ error }}
    </div>
    <template v-else-if="showDetailedView">
      <div class="row wrap ad-pbc-strip" data-testid="ad-pbc-coverage">
        <span class="tag" :class="coverage.known ? 't-gray' : 't-warn'">{{ coverage.text }}</span>
        <span class="tag" :class="authInfo.tone" data-testid="ad-pbc-auth-state">{{ authInfo.state }}</span>
        <span class="small muted">{{ authInfo.detail }}</span>
        <span class="spacer" style="flex: 1" />
        <span class="small muted">契约级授权 · 未授权契约不进代码生成上下文</span>
      </div>

      <!-- AD 治理操作条（#IL7LQF）：打通结构确认 / 对象级确认 / 契约授权 / AD 评测，禁用态透出服务端原因 -->
      <div v-if="!previewSource" class="arch-gov-bar" data-testid="ad-pbc-governance">
        <div class="arch-gov-actions">
          <button
            type="button"
            class="btn small primary"
            :disabled="!canConfirmStructure"
            :title="confirmReason || '确认本版 AD 结构化契约并生成已确认版本'"
            data-testid="ad-structure-confirm"
            @click="confirmStructure"
          >{{ busy ? '处理中…' : '确认结构' }}</button>
          <button
            type="button"
            class="btn small primary"
            :disabled="busy || readonly || !actions.canAuthorize"
            :title="authorizeReason || '将已确认的 AD 契约授权为代码生成与构建输入'"
            data-testid="ad-pbc-authorize"
            @click="authorizeContract"
          >授权认可</button>
          <button
            type="button"
            class="btn small"
            :disabled="busy || readonly || !actions.canRevokeAuthorization"
            :title="actionReasons.revoke || '撤销当前有效授权'"
            data-testid="ad-pbc-revoke"
            @click="revokeAuthorization"
          >撤销授权</button>
          <button
            type="button"
            class="btn small"
            :disabled="busy || readonly || !actions.canConfirmObjects"
            :title="actionReasons.confirmObjects || '对当前契约中带稳定 ID 的对象落对象级确认'"
            data-testid="ad-confirm-objects"
            @click="confirmAllObjects"
          >对象级确认</button>
          <button
            type="button"
            class="btn small"
            :disabled="busy || readonly || !actions.canRevokeConfirm"
            :title="actionReasons.revokeConfirm || '撤销整份确认或对象级确认'"
            data-testid="ad-revoke-confirm"
            @click="openRevokeConfirm"
          >撤销确认</button>
          <button
            v-if="actions.canTransitionToStrict"
            type="button"
            class="btn small"
            :disabled="busy || readonly"
            title="从迁移口径切换为严格授权口径"
            data-testid="ad-transition-strict"
            @click="transitionToStrict"
          >转严格口径</button>
          <button
            type="button"
            class="btn small"
            data-testid="ad-open-eval"
            @click="openTab('eval')"
          >
            AD 评测
            <span v-if="evalView && !evalLoading" class="tag" :class="evalBanner.tone" style="margin-left: 4px; font-size: 9px">{{ evalBanner.state }}</span>
          </button>
        </div>
        <div v-if="govPrimaryHint" class="small muted arch-gov-reason" data-testid="ad-pbc-gov-reason">
          {{ govPrimaryHint }}
        </div>
        <div v-if="revokeConfirmOpen" class="arch-revoke-bar" data-testid="ad-revoke-confirm-bar">
          <input
            v-model="revokeConfirmReason"
            type="text"
            class="arch-input"
            placeholder="填写撤销确认原因（必填）"
            data-testid="ad-revoke-confirm-reason"
          />
          <button type="button" class="btn tiny danger" :disabled="busy || !revokeConfirmReason.trim()" data-testid="ad-revoke-confirm-submit" @click="submitRevokeConfirm">确认撤销</button>
          <button type="button" class="btn tiny" :disabled="busy" @click="revokeConfirmOpen = false">取消</button>
        </div>
      </div>

      <div v-if="groups.length > 1" class="row wrap" style="gap: 6px; margin-bottom: 6px">
        <button
          v-for="g in groups"
          :key="'pbcsel-' + ((g.pbc || {}).id || '')"
          type="button"
          class="btn small"
          :class="{ primary: ((g.pbc || {}).id || '') === currentPbcID }"
          data-testid="ad-pbc-select"
          @click="pbcId = (g.pbc || {}).id || ''"
        >{{ (g.pbc || {}).name || (g.pbc || {}).id || '未登记 PBC' }}</button>
      </div>

      <nav class="ad-pbc-tabs" role="tablist">
        <button
          v-for="t in TABS"
          :key="t.key"
          type="button"
          class="ad-pbc-tab"
          :class="{ on: tab === t.key }"
          role="tab"
          :data-testid="'ad-pbc-tab-' + t.key"
          @click="openTab(t.key)"
        >{{ t.label }}<small v-if="t.key === 'check'"> {{ checks.rows.length }}</small></button>
      </nav>

      <!-- 1. PBC 架构：边界系统图（服务与资源在边界内，调用端/外部系统/东西向依赖在边界外） -->
      <section v-if="tab === 'arch'" class="ad-sec" data-testid="ad-sec-arch">
        <PBCArchGraph
          :view="view"
          :pbc-id="currentPbcID"
          :actor-name="actorName"
          :readonly="readonly"
          @focus-api="focusArchApi"
          @focus-event="focusArchEvent"
          @edit-service="openEdit('service', $event)"
          @add-service="openEdit('service', null)"
        />
        <div v-if="(view.unowned && ((view.unowned.datastores || []).length || (view.unowned.middleware || []).length))" class="ad-warn" data-testid="ad-pbc-unowned">
          无主资源（不属于任何 PBC）：
          {{ (view.unowned.datastores || []).map((d) => d.name || d.id).join('、') }}
          {{ (view.unowned.middleware || []).map((m) => m.name || m.id).join('、') }}
        </div>
      </section>

      <!-- 2. 领域模型：人类直觉三段式过程化视图（输入动作 → 聚合核心与中间过程 → 输出事件） -->
      <section v-else-if="tab === 'aggregate'" class="ad-sec" data-testid="ad-sec-aggregate">
        <div class="row wrap dm-toolbar">
          <div class="row wrap legend4 dm-color-filters" role="group" aria-label="四色模型筛选">
            <button
              v-for="c in DOMAIN_FOUR_COLORS"
              :key="c.key"
              type="button"
              class="dm-color-btn"
              :class="[c.toneClass, { on: colorFilter === c.key, zero: !domainFlow.colorCounts[c.key] }]"
              :aria-pressed="colorFilter === c.key"
              data-testid="ad-domain-color-filter"
              :data-color="c.key"
              @click="toggleDomainColorFilter(c.key)"
            >
              <i class="dm-color-bar" />
              <span>{{ c.label }}</span>
              <small class="dm-color-cnt">{{ domainFlow.colorCounts[c.key] || 0 }}</small>
            </button>
            <button
              v-if="colorFilter"
              type="button"
              class="btn tiny dm-color-clear"
              data-testid="ad-domain-color-clear"
              @click="colorFilter = ''"
            >清除筛选（命中 {{ colorMatchedTotal }}）</button>
          </div>
          <span class="spacer" style="flex: 1" />
          <select v-model="relationFilter" class="ad-select" aria-label="领域关系筛选" data-testid="ad-domain-relation-filter">
            <option value="all">全部关系</option>
            <option value="internal">聚合内关系</option>
            <option value="reference">跨聚合 ID 引用</option>
            <option value="event">领域事件</option>
          </select>
          <button type="button" class="btn tiny" :disabled="readonly" data-testid="ad-add-aggregate" @click="openEdit('aggregate', null)">＋ 新增聚合</button>
        </div>

        <div class="dm-guide small muted" data-testid="ad-domain-guide">
          <span class="dm-guide-step"><i class="dm-dot cmd" />左：输入动作（命令 ──▶）</span>
          <span class="dm-guide-sep">·</span>
          <span class="dm-guide-step"><i class="dm-dot core" />中：聚合核心（聚合根 / 状态流转 / 核心规则 / 内部对象）</span>
          <span class="dm-guide-sep">·</span>
          <span class="dm-guide-step"><i class="dm-dot ev" />右：输出结果（--▶ 领域事件）</span>
          <span class="dm-guide-sep">·</span>
          <span class="dm-guide-step"><i class="dm-dot ref" />虚线：跨聚合 ID 引用（非外键）</span>
        </div>

        <div v-if="!domainFlow.aggregates.length" class="small muted" data-testid="ad-domain-empty">未登记聚合（判不了）</div>
        <div
          v-else
          class="dm-board"
          data-testid="ad-domain-board"
          @mouseleave="clearDomainHover"
        >
          <article
            v-for="agg in domainFlow.aggregates"
            :key="'agg-' + agg.key"
            class="dm-agg-card"
            :class="[agg.root.toneClass, {
              'color-dim': !domainFilterState(agg).aggregateMatchesColor,
              'has-causal': !!domainHighlight(agg).activeKey,
              'ref-focus': domainFilterState(agg).emphasizeReferences,
            }]"
            data-testid="ad-domain-agg-card"
            :data-agg="agg.id || agg.key"
          >
            <!-- 聚合头部：一句话看懂聚合是干什么的 -->
            <header class="dm-agg-head">
              <div class="dm-agg-head-main">
                <button
                  type="button"
                  class="dm-agg-title-btn"
                  data-testid="ad-domain-aggregate-title"
                  @click="openDomainFlowDetail(agg, 'aggregate', agg.raw, agg.root.key)"
                >
                  <strong>{{ agg.name }}</strong>
                  <span class="dm-root-pill">核心：{{ agg.rootName }}</span>
                  <span v-if="agg.root.colorLabel" class="dm-color-tag" :class="agg.root.toneClass">{{ agg.root.colorLabel }}</span>
                </button>
                <div class="dm-agg-counts small muted">
                  <span>{{ agg.counts.commands }} 个动作</span>
                  <span v-if="agg.counts.internalObjects">· {{ agg.counts.internalObjects }} 内部对象</span>
                  <span v-if="agg.counts.invariants">· {{ agg.counts.invariants }} 条规则</span>
                  <span>· {{ agg.counts.events }} 个事件</span>
                </div>
              </div>
              <div v-if="agg.responsibility || agg.lifecycle" class="dm-agg-sub small">
                <span v-if="agg.responsibility" class="dm-agg-resp">{{ agg.responsibility }}</span>
                <span v-if="agg.lifecycle" class="dm-agg-life">生命周期：{{ agg.lifecycle }}</span>
              </div>
            </header>

            <!-- 三段式主流程区：左（输入动作） → 中（聚合核心与中间过程） → 右（输出结果） -->
            <div
              :ref="(el) => setDomainStageRef(agg.key, el)"
              class="dm-flow-stage"
            >
              <!-- 左栏：输入动作（命令） -->
              <div class="dm-col dm-col-left" :class="{ dim: domainFilterState(agg).dimLeftColumn }">
                <div class="dm-col-head">
                  <span class="dm-step-num">1</span>
                  <b>输入动作（命令）</b>
                  <small>{{ agg.commands.length }}</small>
                </div>
                <div class="dm-col-list">
                  <button
                    v-for="(cmd, ci) in agg.commands"
                    :key="'cmd-' + cmd.key"
                    :ref="(el) => setDomainCmdRef(agg.key, ci, el)"
                    type="button"
                    class="dm-card dm-cmd-card"
                    :class="{
                      hot: isDomainItemHot(agg, cmd.key),
                      primary: isDomainItemPrimary(agg, cmd.key),
                      dim: isDomainItemDim(agg, cmd.key),
                    }"
                    data-testid="ad-domain-node-command"
                    :data-node-key="cmd.key"
                    :title="cmd.label + (cmd.actors.length ? ' · 调用方：' + cmd.actors.join('、') : '') + ' · 点击查看中间处理过程与规则'"
                    @mouseenter="setDomainHover(agg.key, cmd.key)"
                    @mouseleave="clearDomainHover"
                    @click="openDomainFlowDetail(agg, 'command', cmd.record, cmd.key)"
                  >
                    <span class="dm-cmd-seq">{{ cmd.seq }}</span>
                    <span class="dm-cmd-body">
                      <b class="dm-cmd-name">{{ cmd.label }}</b>
                      <span v-if="cmd.actors.length || cmd.linkedTransitions.length || cmd.linkedInvariants.length" class="dm-cmd-meta">
                        <em v-if="cmd.actors.length" class="dm-meta-actor">{{ cmd.actors[0] }}</em>
                        <em v-if="cmd.linkedTransitions.length" class="dm-meta-tr">{{ cmd.linkedTransitions[0].label }}</em>
                        <em v-else-if="cmd.linkedInvariants.length" class="dm-meta-rule">守 {{ cmd.linkedInvariants.length }} 条规则</em>
                      </span>
                    </span>
                  </button>
                  <div v-if="!agg.commands.length" class="dm-empty-slot small muted">未登记输入动作</div>
                </div>
              </div>

              <!-- 左连接槽 SVG：命令 ──▶ 聚合核心（箭头明确向右指入聚合） -->
              <div class="dm-gutter-wrap">
                <svg
                  class="dm-gutter dm-gutter-left"
                  data-testid="ad-domain-gutter-left"
                  :viewBox="`0 0 ${domainFlowPaths(agg).width} ${domainFlowPaths(agg).height}`"
                  preserveAspectRatio="none"
                  aria-hidden="true"
                >
                  <defs>
                    <marker :id="domainEdgeMarkerId(agg, 'cmd', false)" markerWidth="7" markerHeight="7" refX="6" refY="3.5" orient="auto">
                      <path class="dm-tip-cmd" d="M0 0.5 L6.5 3.5 L0 6.5 Z" />
                    </marker>
                    <marker :id="domainEdgeMarkerId(agg, 'cmd', true)" markerWidth="8" markerHeight="8" refX="6.5" refY="4" orient="auto">
                      <path class="dm-tip-hot" d="M0 0.5 L7.5 4 L0 7.5 Z" />
                    </marker>
                  </defs>
                  <template v-if="domainFilterState(agg).showCommands">
                    <g
                      v-for="e in domainFlowPaths(agg).leftEdges"
                      :key="e.id"
                      class="ad-edge solid command"
                      :class="{ hot: isDomainEdgeHot(agg, e.id), dim: isDomainEdgeDim(agg, e.id) }"
                      data-kind="internal"
                      :data-direction="'left-to-center'"
                      :data-from-x="e.fromX"
                      :data-to-x="e.toX"
                    >
                      <path
                        :d="e.d"
                        fill="none"
                        :marker-end="`url(#${domainEdgeMarkerId(agg, 'cmd', isDomainEdgeHot(agg, e.id))})`"
                      />
                    </g>
                  </template>
                </svg>
              </div>

              <!-- 中栏：聚合核心与中间过程 -->
              <div class="dm-col dm-col-center">
                <div class="dm-col-head">
                  <span class="dm-step-num">2</span>
                  <b>聚合核心与中间过程</b>
                  <small>管什么 &amp; 守什么规则</small>
                </div>
                <div
                  :ref="(el) => setDomainCoreRef(agg.key, el)"
                  class="dm-core-box"
                  :class="[agg.root.toneClass, { 'color-hit': domainFilterState(agg).colorActive && domainFilterState(agg).colorMatchedKeys.has(agg.root.key) }]"
                >
                  <!-- 聚合根主体 -->
                  <button
                    type="button"
                    class="dm-root-card"
                    :class="[agg.root.toneClass, {
                      hot: isDomainItemHot(agg, agg.root.key),
                      primary: isDomainItemPrimary(agg, agg.root.key),
                      dim: isDomainItemDim(agg, agg.root.key),
                      'color-hit': domainFilterState(agg).colorActive && domainFilterState(agg).colorMatchedKeys.has(agg.root.key),
                    }]"
                    data-testid="ad-domain-node-root"
                    :data-node-key="agg.root.key"
                    @mouseenter="setDomainHover(agg.key, agg.root.key)"
                    @mouseleave="clearDomainHover"
                    @click="openDomainFlowDetail(agg, 'root', agg.raw, agg.root.key)"
                  >
                    <div class="dm-root-top">
                      <b>{{ agg.root.label }}</b>
                      <span class="dm-kind-badge root">聚合根</span>
                      <span v-if="agg.identity" class="dm-id-chip">标识：{{ agg.identity }}</span>
                      <span class="spacer" style="flex: 1" />
                      <span v-if="agg.root.fields.length" class="small muted">{{ agg.root.fields.length }} 字段</span>
                    </div>
                    <div v-if="agg.root.entityRecord && agg.root.entityRecord.responsibility" class="dm-root-desc small muted">
                      {{ agg.root.entityRecord.responsibility }}
                    </div>
                  </button>

                  <!-- 中间过程 A：状态流转 -->
                  <div v-if="agg.stateTransitions.length || agg.lifecycleSteps.length" class="dm-core-section">
                    <div class="dm-sec-label">状态流转（中间怎么变）</div>
                    <div v-if="agg.stateTransitions.length" class="dm-sm-list">
                      <button
                        v-for="sm in agg.stateTransitions"
                        :key="'sm-' + sm.key"
                        type="button"
                        class="dm-sm-pill"
                        :class="{
                          hot: isDomainItemHot(agg, sm.key),
                          primary: isDomainItemPrimary(agg, sm.key),
                          dim: isDomainItemDim(agg, sm.key),
                        }"
                        data-testid="ad-domain-state-step"
                        :title="sm.from + ' → ' + sm.to + (sm.event ? '（触发：' + sm.event + '）' : '')"
                        @mouseenter="setDomainHover(agg.key, sm.key)"
                        @mouseleave="clearDomainHover"
                        @click="openDomainFlowDetail(agg, 'stateTransition', sm.record, sm.key)"
                      >
                        <span class="dm-st-node">{{ sm.from }}</span>
                        <span class="dm-st-arrow">{{ sm.event ? '─ ' + sm.event + ' →' : '→' }}</span>
                        <span class="dm-st-node to">{{ sm.to }}</span>
                      </button>
                    </div>
                    <div v-else class="dm-life-steps">
                      <template v-for="(step, si) in agg.lifecycleSteps" :key="'ls-' + si">
                        <span class="dm-st-node">{{ step }}</span>
                        <span v-if="si < agg.lifecycleSteps.length - 1" class="dm-st-sep">›</span>
                      </template>
                    </div>
                  </div>

                  <!-- 中间过程 B：核心规则 / 不变量 -->
                  <div v-if="agg.invariants.length" class="dm-core-section">
                    <div class="dm-sec-label">核心规则与约束（守什么规矩）</div>
                    <div class="dm-inv-list">
                      <button
                        v-for="inv in agg.invariants"
                        :key="'inv-' + inv.key"
                        type="button"
                        class="dm-inv-item"
                        :class="{
                          hot: isDomainItemHot(agg, inv.key),
                          primary: isDomainItemPrimary(agg, inv.key),
                          dim: isDomainItemDim(agg, inv.key),
                        }"
                        data-testid="ad-domain-invariant"
                        :title="(inv.rules[0] && inv.rules[0].statement) || inv.statement"
                        @mouseenter="setDomainHover(agg.key, inv.key)"
                        @mouseleave="clearDomainHover"
                        @click="openDomainFlowDetail(agg, 'invariant', inv.record, inv.key)"
                      >
                        <span class="dm-inv-mark">✓</span>
                        <span class="dm-inv-text">{{ inv.statement }}</span>
                        <span v-if="inv.ruleIds.length" class="dm-inv-rid mono">{{ inv.ruleIds[0] }}</span>
                      </button>
                    </div>
                  </div>

                  <!-- 若模型未登记状态机与不变量，诚实说明核心处理职责 -->
                  <div v-if="!agg.stateTransitions.length && !agg.lifecycleSteps.length && !agg.invariants.length" class="dm-core-section dm-process-fallback small muted">
                    聚合核心接收输入动作，统一校验一致性并更新内部对象 → 产生领域事件（契约暂未登记细化不变量与状态机）
                  </div>

                  <!-- 中间过程 C：聚合内数据对象（实体 / 值对象） -->
                  <div v-if="agg.entities.length || agg.valueObjects.length" class="dm-core-section">
                    <div class="dm-sec-label">内部数据对象（聚合边界内管什么）</div>
                    <div class="dm-obj-grid">
                      <button
                        v-for="ent in agg.entities"
                        :key="'ent-' + ent.key"
                        type="button"
                        class="dm-obj-card kind-entity"
                        :class="[ent.toneClass, {
                          hot: isDomainItemHot(agg, ent.key),
                          primary: isDomainItemPrimary(agg, ent.key),
                          dim: isDomainItemDim(agg, ent.key),
                          'color-hit': domainFilterState(agg).colorActive && domainFilterState(agg).colorMatchedKeys.has(ent.key),
                        }]"
                        data-testid="ad-domain-node-entity"
                        :data-node-key="ent.key"
                        :title="ent.label + ' · 聚合内实体（包含）'"
                        @mouseenter="setDomainHover(agg.key, ent.key)"
                        @mouseleave="clearDomainHover"
                        @click="openDomainFlowDetail(agg, 'entity', ent.record, ent.key)"
                      >
                        <div class="dm-obj-top">
                          <b>{{ ent.label }}</b>
                          <span class="dm-kind-badge entity">包含 · 实体</span>
                        </div>
                        <div class="dm-obj-meta small muted">
                          <span v-if="ent.colorLabel" class="dm-obj-color" :class="ent.toneClass">{{ ent.colorLabel }}</span>
                          <span v-else-if="ent.responsibility" class="dm-obj-resp">{{ ent.responsibility }}</span>
                          <span v-if="ent.fields.length" class="dm-obj-fcount">{{ ent.fields.length }} 字段</span>
                        </div>
                      </button>
                      <button
                        v-for="vo in agg.valueObjects"
                        :key="'vo-' + vo.key"
                        type="button"
                        class="dm-obj-card kind-value"
                        :class="[vo.toneClass, {
                          hot: isDomainItemHot(agg, vo.key),
                          primary: isDomainItemPrimary(agg, vo.key),
                          dim: isDomainItemDim(agg, vo.key),
                          'color-hit': domainFilterState(agg).colorActive && domainFilterState(agg).colorMatchedKeys.has(vo.key),
                        }]"
                        data-testid="ad-domain-node-value"
                        :data-node-key="vo.key"
                        :title="vo.label + ' · 值对象（持有）'"
                        @mouseenter="setDomainHover(agg.key, vo.key)"
                        @mouseleave="clearDomainHover"
                        @click="openDomainFlowDetail(agg, 'value', vo.record, vo.key)"
                      >
                        <div class="dm-obj-top">
                          <b>{{ vo.label }}</b>
                          <span class="dm-kind-badge value">持有 · 值对象</span>
                        </div>
                        <div class="dm-obj-meta small muted">
                          <span v-if="vo.colorLabel" class="dm-obj-color" :class="vo.toneClass">{{ vo.colorLabel }}</span>
                          <span v-else-if="vo.responsibility" class="dm-obj-resp">{{ vo.responsibility }}</span>
                          <span v-if="vo.fields.length" class="dm-obj-fcount">{{ vo.fields.length }} 字段</span>
                        </div>
                      </button>
                    </div>
                  </div>

                  <!-- 协同领域服务 -->
                  <div v-if="agg.domainServices.length" class="dm-core-section dm-svc-strip">
                    <span class="dm-sec-inline-label">协同服务</span>
                    <button
                      v-for="dsv in agg.domainServices"
                      :key="'dsv-' + dsv.key"
                      type="button"
                      class="dm-svc-chip"
                      :class="{
                        hot: isDomainItemHot(agg, dsv.key),
                        primary: isDomainItemPrimary(agg, dsv.key),
                        dim: isDomainItemDim(agg, dsv.key),
                      }"
                      data-testid="ad-domain-service"
                      @mouseenter="setDomainHover(agg.key, dsv.key)"
                      @mouseleave="clearDomainHover"
                      @click="openDomainFlowDetail(agg, 'domainService', dsv.record, dsv.key)"
                    >{{ dsv.label }}</button>
                  </div>

                  <!-- 跨聚合 ID 引用（非外键，与内部实体清晰区隔） -->
                  <div v-if="agg.references.length" class="dm-core-section dm-ref-strip" :class="{ focus: domainFilterState(agg).emphasizeReferences }">
                    <span class="dm-sec-inline-label">外部 ID 引用（非外键）</span>
                    <div class="dm-ref-list">
                      <span
                        v-for="r in agg.references"
                        :key="r.id"
                        class="dm-ref-chip"
                        data-testid="ad-domain-ref"
                      >
                        <code class="mono">{{ r.field }}</code>
                        <svg v-if="domainFilterState(agg).showReferences" class="dm-ref-svg" viewBox="0 0 28 12" width="28" height="12" aria-hidden="true">
                          <defs>
                            <marker :id="domainEdgeMarkerId(agg, 'ref-' + r.id, false)" markerWidth="6" markerHeight="6" refX="5" refY="3" orient="auto">
                              <path class="dm-tip-ref" d="M0 0.5 L5.5 3 L0 5.5 Z" />
                            </marker>
                          </defs>
                          <g class="ad-edge dashed reference" data-kind="reference">
                            <path
                              d="M 1 6 L 24 6"
                              fill="none"
                              stroke-dasharray="4 3"
                              :marker-end="`url(#${domainEdgeMarkerId(agg, 'ref-' + r.id, false)})`"
                            />
                          </g>
                        </svg>
                        <span v-else class="dm-ref-arrow-txt">⇢</span>
                        <b>{{ r.toLabel }}</b>
                        <small v-if="r.external && r.targetPbcName" class="muted">（{{ r.targetPbcName }}）</small>
                      </span>
                    </div>
                  </div>
                </div>
              </div>

              <!-- 右连接槽 SVG：聚合核心 ──发布──▶ 领域事件（橙色虚线箭头向右） -->
              <div class="dm-gutter-wrap">
                <svg
                  class="dm-gutter dm-gutter-right"
                  data-testid="ad-domain-gutter-right"
                  :viewBox="`0 0 ${domainFlowPaths(agg).width} ${domainFlowPaths(agg).height}`"
                  preserveAspectRatio="none"
                  aria-hidden="true"
                >
                  <defs>
                    <marker :id="domainEdgeMarkerId(agg, 'ev', false)" markerWidth="7" markerHeight="7" refX="6" refY="3.5" orient="auto">
                      <path class="dm-tip-ev" d="M0 0.5 L6.5 3.5 L0 6.5 Z" />
                    </marker>
                    <marker :id="domainEdgeMarkerId(agg, 'ev', true)" markerWidth="8" markerHeight="8" refX="6.5" refY="4" orient="auto">
                      <path class="dm-tip-hot" d="M0 0.5 L7.5 4 L0 7.5 Z" />
                    </marker>
                  </defs>
                  <template v-if="domainFilterState(agg).showEvents">
                    <g
                      v-for="e in domainFlowPaths(agg).rightEdges"
                      :key="e.id"
                      class="ad-edge event"
                      :class="{ hot: isDomainEdgeHot(agg, e.id), dim: isDomainEdgeDim(agg, e.id) }"
                      data-kind="event"
                      :data-direction="'center-to-right'"
                      :data-from-x="e.fromX"
                      :data-to-x="e.toX"
                    >
                      <path
                        :d="e.d"
                        fill="none"
                        stroke-dasharray="5 4"
                        :marker-end="`url(#${domainEdgeMarkerId(agg, 'ev', isDomainEdgeHot(agg, e.id))})`"
                      />
                    </g>
                  </template>
                </svg>
              </div>

              <!-- 右栏：输出结果（领域事件） -->
              <div class="dm-col dm-col-right" :class="{ dim: domainFilterState(agg).dimRightColumn }">
                <div class="dm-col-head">
                  <span class="dm-step-num ev">3</span>
                  <b>输出结果（领域事件）</b>
                  <small>{{ agg.events.length }}</small>
                </div>
                <div class="dm-col-list">
                  <button
                    v-for="(ev, ei) in agg.events"
                    :key="'ev-' + ev.key"
                    :ref="(el) => setDomainEvRef(agg.key, ei, el)"
                    type="button"
                    class="dm-card dm-ev-card"
                    :class="{
                      hot: isDomainItemHot(agg, ev.key),
                      primary: isDomainItemPrimary(agg, ev.key),
                      dim: isDomainItemDim(agg, ev.key),
                    }"
                    data-testid="ad-domain-node-event"
                    :data-node-key="ev.key"
                    :title="ev.label + (ev.topic ? ' · ' + ev.topic : '') + ' · 点击查看触发来源与订阅方'"
                    @mouseenter="setDomainHover(agg.key, ev.key)"
                    @mouseleave="clearDomainHover"
                    @click="openDomainFlowDetail(agg, 'domainEvent', ev.record, ev.key)"
                  >
                    <b class="dm-ev-name">{{ ev.label }}</b>
                    <span v-if="ev.topic" class="dm-ev-topic mono">{{ ev.topic }}</span>
                    <span v-if="ev.consumers.length" class="dm-ev-sub">→ 通知 {{ ev.consumers.join('、') }}</span>
                  </button>
                  <div v-if="!agg.events.length" class="dm-empty-slot small muted">无对外发布事件</div>
                </div>
              </div>
            </div>

            <!-- 底部实时因果解读栏 -->
            <footer class="dm-agg-foot small" :class="{ hot: !!domainHighlight(agg).narrative }" data-testid="ad-domain-narrative">
              <template v-if="domainHighlight(agg).narrative">
                <span class="dm-foot-dot" />
                <span>{{ domainHighlight(agg).narrative }}</span>
              </template>
              <template v-else>
                <span class="muted">悬停或点击左侧动作、中间状态/规则/对象或右侧事件，高亮端到端因果链路；点击查看完整规则与追溯</span>
              </template>
            </footer>
          </article>
        </div>

        <div class="ad-edge-legend small muted">
          <span>左栏实线箭头：输入动作 ──▶ 聚合核心</span> · <span>橙色虚线箭头：聚合核心 --▶ 领域事件</span> · <span>蓝色虚线：跨聚合 ID 引用（非外键）</span>
          · 当前显示 {{ visibleDomainEdgeCount }} / {{ totalDomainEdgeCount }} 条链路
          <template v-if="activeColorMeta"> · 四色筛选「{{ activeColorMeta.label }}」命中 {{ colorMatchedTotal }} 个对象</template>
        </div>
      </section>

      <!-- 3. 物理模型 -->
      <section v-else-if="tab === 'table'" class="ad-sec" data-testid="ad-sec-table">
        <div class="row wrap" style="gap: 6px; margin-bottom: 6px; align-items: center">
          <b class="small">物理模型 ER 图 · {{ physical.tables.length }} 张表 · {{ physical.relations.length }} 条关系</b>
          <span class="er-legend-note small muted">
            <i class="er-leg-line solid" /> 外键
            <i class="er-leg-line dash" /> 逻辑引用 · <b>1:1</b> / <b>N:1</b> / <b>1:N</b>
          </span>
          <span class="spacer" style="flex: 1" />
          <span class="small muted">悬停或点击表卡片聚焦上下游连线 · 点击「明细 ›」查看/编辑字段</span>
          <button
            type="button"
            class="btn tiny"
            data-testid="ad-er-density-toggle"
            @click="erCompact = !erCompact"
          >{{ erCompact ? '展开字段明细' : '精简实体视图' }}</button>
          <button type="button" class="btn tiny" :disabled="readonly" data-testid="ad-add-table" @click="openEdit('table', null)">＋ 新增表</button>
        </div>
        <div v-if="pinnedErTable || pinnedErEdge" class="er-focus-bar" data-testid="ad-er-focus-bar">
          <template v-if="pinnedErTable">
            <span class="er-focus-dot" />
            <b class="small">已聚焦：{{ tableDisplayTitle(pinnedErTable) }}</b>
            <span class="small muted">关联 {{ relationsOfTable(pinnedErTable).length }} 条关系</span>
            <span class="spacer" style="flex: 1" />
            <button type="button" class="btn tiny" @click="openTableCard(pinnedErTable)">查看明细 ›</button>
            <button type="button" class="btn tiny" data-testid="ad-er-clear-focus" @click="clearErFocus">取消聚焦</button>
          </template>
          <template v-else-if="pinnedErEdge">
            <span class="er-focus-dot" />
            <b class="small">已聚焦关系：{{ tableCnNameByKey(pinnedErEdge.fromTableKey) || pinnedErEdge.fromTable }} ({{ pinnedErEdge.fromTable }}.{{ pinnedErEdge.fromColumn }}) → {{ tableCnNameByKey(pinnedErEdge.toTableKey) || pinnedErEdge.toTable }} ({{ pinnedErEdge.toTable }}.{{ pinnedErEdge.toColumn }})</b>
            <span class="tag er-card-chip" style="font-size: 9.5px">{{ pinnedErEdge.cardinality }}</span>
            <span class="spacer" style="flex: 1" />
            <button type="button" class="btn tiny" data-testid="ad-er-clear-focus" @click="clearErFocus">取消聚焦</button>
          </template>
        </div>
        <div v-if="!physical.tables.length" class="small muted" data-testid="ad-physical-empty">未登记物理表（判不了）</div>
        <div ref="erBoard" class="er-board" :class="{ compact: erCompact, 'has-focus': hasErFocus }" data-testid="ad-physical-board" @click="onErBoardClick">
          <svg v-if="orderedErEdgePaths.length" class="er-overlay" :width="erOverlay.w" :height="erOverlay.h">
            <defs>
              <marker id="ad-er-one-start" markerWidth="10" markerHeight="10" refX="3" refY="5" orient="auto">
                <path fill="none" stroke="currentColor" stroke-width="1.6" d="M4 1 L4 9 M7 1 L7 9" />
              </marker>
              <marker id="ad-er-one-end" markerWidth="10" markerHeight="10" refX="7" refY="5" orient="auto">
                <path fill="none" stroke="currentColor" stroke-width="1.6" d="M3 1 L3 9 M6 1 L6 9" />
              </marker>
              <marker id="ad-er-many-start" markerWidth="12" markerHeight="12" refX="2" refY="6" orient="auto">
                <path fill="none" stroke="currentColor" stroke-width="1.5" d="M10 6 L1 1.5 M10 6 L1 6 M10 6 L1 10.5" />
              </marker>
              <marker id="ad-er-many-end" markerWidth="12" markerHeight="12" refX="10" refY="6" orient="auto">
                <path fill="none" stroke="currentColor" stroke-width="1.5" d="M2 6 L11 1.5 M2 6 L11 6 M2 6 L11 10.5" />
              </marker>
            </defs>
            <g
              v-for="e in orderedErEdgePaths"
              :key="'erp-' + e.id"
              class="er-overlay-edge"
              :class="[e.kind, { self: e.self, hot: isErEdgeActive(e), dim: isErEdgeDim(e) }]"
              data-testid="ad-er-edge-path"
              :data-from-table="e.fromTable"
              :data-from-column="e.fromColumn"
              :data-to-table="e.toTable"
              :data-to-column="e.toColumn"
              :data-kind="e.kind"
              :data-self="e.self ? '1' : '0'"
              :data-cardinality="e.cardinality"
              @mouseenter="hoveredErEdgeId = e.id"
              @mouseleave="hoveredErEdgeId = ''"
              @click.stop="toggleErEdgeFocus(e)"
            >
              <title>{{ tableCnNameByKey(e.fromTableKey) ? tableCnNameByKey(e.fromTableKey) + ' ' : '' }}{{ e.fromTable }}.{{ e.fromColumn }} → {{ tableCnNameByKey(e.toTableKey) ? tableCnNameByKey(e.toTableKey) + ' ' : '' }}{{ e.toTable }}.{{ e.toColumn }}（{{ e.cardinality }} · {{ e.kind === 'logical' ? '逻辑引用' : e.self ? '自关联外键' : '外键' }}）</title>
              <path class="er-halo" :d="e.d" fill="none" />
              <path class="er-hit" :d="e.d" fill="none" />
              <path
                class="er-line"
                :d="e.d"
                fill="none"
                :stroke-dasharray="e.kind === 'logical' ? '5 4' : null"
                :marker-start="e.startMany ? 'url(#ad-er-many-start)' : 'url(#ad-er-one-start)'"
                :marker-end="e.endMany ? 'url(#ad-er-many-end)' : 'url(#ad-er-one-end)'"
              />
              <circle v-if="isErEdgeActive(e)" r="3" class="er-pulse">
                <animateMotion dur="1.2s" repeatCount="indefinite" :path="e.d" />
              </circle>
              <rect
                class="er-badge-bg"
                data-testid="ad-er-badge-bg"
                :x="e.labelX - e.pillW / 2"
                :y="e.labelY - 9"
                :width="e.pillW"
                height="18"
                rx="9"
              />
              <text class="er-badge-tx" :x="e.labelX" :y="e.labelY + 3.5" text-anchor="middle">{{ e.pillText || e.cardinality }}</text>
            </g>
          </svg>
          <div ref="erGrid" class="er-grid" data-testid="ad-physical-er">
            <div
              v-for="grp in physical.byAggregate"
              :key="'er-' + ((grp.aggregate || {}).id || '')"
              class="er-group"
              data-testid="ad-physical-aggregate"
              :data-agg="(grp.aggregate || {}).id || ''"
            >
              <button
                type="button"
                class="er-group-title"
                :data-testid="'ad-physical-toggle-' + ((grp.aggregate || {}).id || '')"
                @click="togglePhysical((grp.aggregate || {}).id || '')"
              >
                <strong>{{ (grp.aggregate || {}).name || (grp.aggregate || {}).id || '未命名聚合' }}</strong>
                <small>{{ openPhysical[(grp.aggregate || {}).id || ''] === false ? '展开' : '收起' }} · {{ grp.tables.length }} 表</small>
              </button>
              <template v-if="openPhysical[(grp.aggregate || {}).id || ''] !== false">
                <div
                  v-for="(t, ti) in grp.tables"
                  :key="'tbl-' + (t.id || t.name)"
                  :ref="(el) => setErTableRef(t, el)"
                  role="button"
                  tabindex="0"
                  class="er-table"
                  :class="{ hot: isErTablePrimary(t), 'rel-hot': !isErTablePrimary(t) && isErTableActive(t), dim: isErTableDim(t), compact: erCompact, first: ti === 0 }"
                  data-testid="ad-physical-table"
                  :data-table="t.id || ''"
                  :data-table-name="t.name || ''"
                  :data-table-cn="tableCnName(t)"
                  :title="tableDisplayTitle(t) + ' · 点击聚焦关联外键，点击「明细 ›」查看/编辑字段与约束'"
                  @mouseenter="hoveredErTableId = erKey(t)"
                  @mouseleave="hoveredErTableId = ''"
                  @click.stop="toggleErTableFocus(t)"
                  @dblclick.stop="openTableCard(t)"
                  @keydown.enter.self="toggleErTableFocus(t)"
                >
                  <div class="er-table-h">
                    <div class="er-table-title">
                      <b v-if="tableCnName(t)" class="er-table-cn" data-testid="ad-physical-table-cn">{{ tableCnName(t) }}</b>
                      <span class="er-table-en mono" :class="{ primary: !tableCnName(t) }" data-testid="ad-physical-table-en">{{ t.name || t.id }}</span>
                    </div>
                    <small class="mono er-table-id">{{ t.id }}</small>
                  </div>
                  <template v-if="erCompact">
                    <div v-if="keyColumnsOf(t).length" class="er-key-strip mono">
                      <span
                        v-for="c in keyColumnsOf(t)"
                        :key="'kc-' + (c.id || c.name)"
                        class="er-key-chip"
                        :class="{ hot: isErColumnHot(t, c.name) }"
                      >
                        <em v-if="c.primaryKey" class="er-col-tag pk">PK</em>
                        <em v-if="fkBadgeFor(t, c.name)" class="er-col-tag fk">FK</em>
                        <span>{{ c.name }}</span>
                      </span>
                    </div>
                    <div class="er-table-foot">
                      <span>{{ listOf(t.columns).length }} 字段 · {{ listOf(t.indexes).length }} 索引 · {{ listOf(t.constraints).length }} 约束</span>
                      <button
                        type="button"
                        class="er-detail-cue"
                        data-testid="ad-physical-table-detail"
                        @click.stop="openTableCard(t)"
                      >明细 ›</button>
                    </div>
                  </template>
                  <template v-else>
                    <div
                      v-for="c in listOf(t.columns)"
                      :key="'c-' + (c.id || c.name)"
                      class="er-col mono"
                      :class="{ hot: isErColumnHot(t, c.name) }"
                    >
                      <span class="er-col-name">
                        {{ c.name }}
                        <em v-if="c.primaryKey" class="er-col-tag pk">PK</em>
                        <em
                          v-if="fkBadgeFor(t, c.name)"
                          class="er-col-tag fk"
                          :title="'外键 → ' + fkBadgeFor(t, c.name).toTable + '.' + fkBadgeFor(t, c.name).toColumn + ' (' + fkBadgeFor(t, c.name).cardinality + ')'"
                        >FK {{ fkBadgeFor(t, c.name).cardinality }}</em>
                      </span>
                      <span class="er-col-type">{{ c.type || '—' }}{{ c.nullable ? ' NULL' : '' }}</span>
                    </div>
                    <div v-if="!listOf(t.columns).length" class="small muted">未登记字段</div>
                    <div v-if="listOf(t.indexes).length" class="small muted er-meta-line">索引：{{ listOf(t.indexes).map((x) => (x.name || '') + '(' + listOf(x.columns).join(',') + ')' + (x.unique ? ' UNIQUE' : '')).join('、') }}</div>
                    <div v-if="listOf(t.constraints).length" class="small muted er-meta-line">约束：{{ listOf(t.constraints).map((x) => (x.kind || '') + ' ' + (x.name || '') + (x.cardinality ? ' [' + x.cardinality + ']' : '')).join('、') }}</div>
                    <div class="er-table-foot">
                      <span>{{ listOf(t.columns).length }} 字段 · {{ listOf(t.indexes).length }} 索引 · {{ listOf(t.constraints).length }} 约束</span>
                      <button
                        type="button"
                        class="er-detail-cue"
                        data-testid="ad-physical-table-detail"
                        @click.stop="openTableCard(t)"
                      >明细 ›</button>
                    </div>
                  </template>
                </div>
                <div v-if="!grp.tables.length" class="small muted" style="padding: 4px">该聚合尚未映射表（点击新增表）</div>
                <button v-if="!readonly" type="button" class="btn tiny" style="margin: 10px 4px 2px" @click="addTableForAggregate(grp.aggregate)">＋ 为此聚合新增表</button>
              </template>
            </div>
            <div v-if="physical.orphan.length" class="er-group" data-testid="ad-physical-orphan">
              <div class="er-group-title"><strong>未关联聚合的表</strong><small>{{ physical.orphan.length }} 张</small></div>
              <div
                v-for="(t, ti) in physical.orphan"
                :key="'ot-' + (t.id || t.name)"
                :ref="(el) => setErTableRef(t, el)"
                role="button"
                tabindex="0"
                class="er-table"
                :class="{ hot: isErTablePrimary(t), 'rel-hot': !isErTablePrimary(t) && isErTableActive(t), dim: isErTableDim(t), compact: erCompact, first: ti === 0 }"
                data-testid="ad-physical-table"
                :data-table="t.id || ''"
                :data-table-name="t.name || ''"
                :data-table-cn="tableCnName(t)"
                @mouseenter="hoveredErTableId = erKey(t)"
                @mouseleave="hoveredErTableId = ''"
                @click.stop="toggleErTableFocus(t)"
                @dblclick.stop="openTableCard(t)"
                @keydown.enter.self="toggleErTableFocus(t)"
              >
                <div class="er-table-h">
                  <div class="er-table-title">
                    <b v-if="tableCnName(t)" class="er-table-cn" data-testid="ad-physical-table-cn">{{ tableCnName(t) }}</b>
                    <span class="er-table-en mono" :class="{ primary: !tableCnName(t) }" data-testid="ad-physical-table-en">{{ t.name || t.id }}</span>
                  </div>
                  <small class="mono er-table-id">{{ t.id }}</small>
                </div>
                <div class="er-table-foot">
                  <span>{{ listOf(t.columns).length }} 字段 · {{ listOf(t.indexes).length }} 索引</span>
                  <button
                    type="button"
                    class="er-detail-cue"
                    data-testid="ad-physical-table-detail"
                    @click.stop="openTableCard(t)"
                  >明细 ›</button>
                </div>
              </div>
            </div>
          </div>
        </div>
        <details class="er-relations" data-testid="ad-er-relations">
          <summary class="small muted">ER 关系清单（{{ physical.relations.length }} 条）· 点击展开核对源/目标列与基数</summary>
          <div style="margin-top: 6px">
            <div
              v-for="r in physical.relations"
              :key="'er-rel-' + (r.constraintId || r.id || r.constraintName)"
              class="er-rel-row"
              :class="{ hot: activeErEdgeId === r.id }"
              data-testid="ad-er-edge"
              :data-kind="r.kind"
              :data-verified="r.verified ? '1' : '0'"
              :data-cardinality="r.cardinality"
              :data-from-table="r.fromTable"
              :data-from-column="r.fromColumn"
              :data-to-table="r.toTable"
              :data-to-column="r.toColumn"
              @mouseenter="hoveredErEdgeId = r.id"
              @mouseleave="hoveredErEdgeId = ''"
              @click="toggleErEdgeFocus(r)"
            >
              <b class="small">{{ tableCnNameByKey(r.fromTableId || r.fromTable) ? tableCnNameByKey(r.fromTableId || r.fromTable) + ' ' : '' }}{{ r.fromTable || '待补' }}</b>
              <span class="mono small">{{ r.fromColumn || '待补' }}</span>
              <span class="ov-arrow">→</span>
              <b class="small">{{ tableCnNameByKey(r.toTableId || r.toTable) ? tableCnNameByKey(r.toTableId || r.toTable) + ' ' : '' }}{{ r.toTable || '待补' }}</b>
              <span class="mono small">{{ r.toColumn || '待补' }}</span>
              <span class="tag" :class="r.kind === 'foreign' ? 't-ok' : r.kind === 'logical' ? 't-info' : 't-warn'" style="font-size: 9px">
                {{ r.kind === 'foreign' ? '外键' : r.kind === 'logical' ? '逻辑引用' : '待补' }}
              </span>
              <span class="tag er-card-chip" style="font-size: 9.5px" data-testid="ad-er-cardinality">{{ r.cardinality }}</span>
              <span v-if="r.missing && r.missing.length" class="small muted">待补：{{ r.missing.join('；') }}</span>
            </div>
            <div v-if="!physical.relations.length" class="small muted">未登记外键约束或关系证据不足（待补）</div>
          </div>
        </details>
      </section>

      <!-- 4/5. 南北向 / 东西向接口 -->
      <section v-else-if="tab === 'api-ns' || tab === 'api-ew'" class="ad-sec" data-testid="ad-sec-api">
        <div class="row wrap" style="gap: 6px; margin-bottom: 6px">
          <b class="small">{{ tab === 'api-ns' ? '南北向 · 端 / 角色 → PBC 服务' : '东西向 · PBC 服务间及外部系统集成' }}</b>
          <span class="small muted">目录按本 PBC 实现方 / 协作方分组</span>
          <span class="spacer" style="flex: 1" />
          <button
            type="button"
            class="btn tiny primary"
            :disabled="readonly"
            data-testid="ad-add-api"
            @click="openEdit('api', null)"
          >＋ 新增接口</button>
        </div>
        <template v-if="!externalApiDetail">
        <div class="arch-catalog" data-testid="ad-api-split">
          <div ref="apiDirEl" class="arch-directory" data-testid="ad-api-catalog">
            <div v-if="totalActiveApis > 6" class="dir-search-wrap">
              <input
                :value="apiSearch"
                type="search"
                class="ad-input dir-search-input"
                :placeholder="`筛选${tab === 'api-ns' ? '南北向' : '东西向'}接口（名称 / 路径 / 方法）`"
                data-testid="ad-api-search"
                @input="apiSearch = $event && $event.target ? $event.target.value : ''"
              />
              <button
                v-if="apiSearch"
                type="button"
                class="dir-search-clear"
                title="清空筛选"
                @click="apiSearch = ''"
              >×</button>
            </div>
            <div class="dir-group">
              <strong class="small dir-group-head">
                <span>{{ currentPBC.name || '本单元' }}</span>
                <small class="muted">
                  <template v-if="apiSearch.trim()">{{ filteredApis.length }} / {{ activeApiSource.items.length }} 条</template>
                  <template v-else>{{ activeApiSource.items.length }} 条</template>
                </small>
              </strong>
              <button
                v-for="(a, i) in filteredApis"
                :key="'ai-' + tab + '-' + itemKey(a, i)"
                type="button"
                class="dir-item"
                :class="{ on: selectedApi && apiKey(selectedApi) === apiKey(a) }"
                :aria-current="selectedApi && apiKey(selectedApi) === apiKey(a) ? 'true' : undefined"
                data-testid="ad-api-item"
                :data-api="apiKey(a)"
                @click="selectApi(a)"
              >
                <span class="dir-item-line">
                  <i class="mono api-method-pill" :class="httpMethodTone(a.method)">{{ a.method || 'API' }}</i>
                  <span class="dir-item-title">{{ a.name || a.path }}</span>
                </span>
                <span v-if="a.path && a.name" class="dir-item-sub mono">{{ a.path }}</span>
              </button>
              <div v-if="!activeApiSource.items.length" class="small muted" style="padding: 4px">
                {{ tab === 'api-ns' ? '没有登记南北向接口' : '没有登记东西向接口（跨 PBC 协作没有登记）' }}
              </div>
              <div v-else-if="!filteredApis.length && !filteredUnlabeledApis.length" class="small muted" style="padding: 6px 4px">
                未匹配到包含「{{ apiSearch }}」的接口
              </div>
              <div v-if="filteredUnlabeledApis.length" class="dir-group" style="margin-top: 8px">
                <strong class="small" style="color: var(--warn-2)">未标方向（判不了）{{ filteredUnlabeledApis.length }}</strong>
                <button
                  v-for="(a, i) in filteredUnlabeledApis"
                  :key="'un-' + tab + '-' + itemKey(a, i)"
                  type="button"
                  class="dir-item"
                  :class="{ on: selectedApi && apiKey(selectedApi) === apiKey(a) }"
                  :aria-current="selectedApi && apiKey(selectedApi) === apiKey(a) ? 'true' : undefined"
                  data-testid="ad-api-item"
                  :data-api="apiKey(a)"
                  @click="selectApi(a)"
                >
                  <span class="dir-item-line">
                    <i class="mono api-method-pill" :class="httpMethodTone(a.method)">{{ a.method || 'API' }}</i>
                    <span class="dir-item-title">{{ a.name || a.path }}</span>
                  </span>
                </button>
              </div>
            </div>
          </div>
          <article ref="apiDetailEl" v-if="selectedApi" class="arch-detail" data-testid="ad-api-detail" :data-api="apiKey(selectedApi)">
            <div class="arch-detail-head">
              <div class="row wrap" style="gap: 8px; align-items: center">
                <button v-if="archReturn" type="button" class="btn tiny" data-testid="ad-arch-back" @click="backToArch">← 返回 PBC 架构</button>
                <span class="api-method-badge mono" :class="httpMethodTone(selectedApi.method)">{{ selectedApi.method || '—' }}</span>
                <b class="arch-detail-title">{{ selectedApi.name || selectedApi.path }}</b>
                <span v-if="selectedApi.id" class="tag t-gray mono" style="font-size: 10px">{{ selectedApi.id }}</span>
                <span class="spacer" style="flex: 1" />
                <button type="button" class="btn tiny" :disabled="readonly" data-testid="ad-api-edit" @click="openEdit('api', selectedApi)">编辑</button>
                <button type="button" class="btn tiny danger" :disabled="readonly" data-testid="ad-api-delete" @click="deleteById('api', selectedApi)">删除</button>
              </div>
              <div v-if="selectedApi.path" class="arch-detail-endpoint mono">{{ (selectedApi.method || '—') + ' ' + selectedApi.path }}</div>
            </div>
            <div v-for="row in selectedApiRows" :key="'af-' + row.label" class="arch-field-row">
              <small class="muted">{{ row.label }}</small><span :class="{ mono: row.mono }">{{ row.value }}</span>
            </div>
            <div class="contract-governance" data-testid="ad-contract-governance">
              <div class="row wrap" style="gap: 8px">
                <strong class="small">契约 {{ view.version }}</strong>
                <span class="tag" :class="view.authorization && view.authorization.authorized ? 't-ok' : 't-warn'" data-testid="ad-contract-status">
                  {{ view.authorization && view.authorization.authorized ? '已授权' : '未授权' }}
                </span>
                <span class="spacer" style="flex: 1" />
                <button
                  v-if="!view.confirmed"
                  type="button"
                  class="btn tiny primary"
                  :disabled="!canConfirmStructure"
                  :title="confirmReason || '先确认本版 AD 结构化契约'"
                  data-testid="ad-contract-confirm"
                  @click="confirmStructure"
                >确认结构</button>
                <button
                  type="button"
                  class="btn tiny primary"
                  :disabled="busy || readonly || !actions.canAuthorize"
                  :title="authorizeReason || '将已确认契约授权为代码生成输入'"
                  data-testid="ad-contract-authorize"
                  @click="authorizeContract"
                >授权认可</button>
                <button
                  type="button"
                  class="btn tiny"
                  :disabled="busy || readonly || !actions.canRevokeAuthorization"
                  :title="actionReasons.revoke || '撤销当前有效授权'"
                  data-testid="ad-contract-revoke"
                  @click="revokeAuthorization"
                >撤销授权</button>
              </div>
              <div v-if="authorizeReason && !actions.canAuthorize" class="small muted" style="margin-top: 4px" data-testid="ad-contract-auth-reason">
                {{ authorizeReason }}
              </div>
              <div class="small muted" style="margin-top: 4px">
                未授权契约不进入代码生成上下文；编辑后自动撤销当前授权并生成新草稿版本。
              </div>
              <div class="row wrap" style="gap: 6px; margin-top: 6px">
                <span class="small muted">版本历史 / 回退：</span>
                <button
                  v-for="g in rollbackChoices"
                  :key="'rb-' + g.grantId"
                  type="button"
                  class="btn tiny"
                  :disabled="busy || readonly || !actions.canRollback"
                  :data-testid="'ad-contract-rollback-' + g.adVersion"
                  @click="rollbackTo(g.adVersion)"
                >回退到 AD {{ g.adVersion }}</button>
                <span v-if="!rollbackChoices.length" class="small muted">还没有授权历史版本可回退</span>
              </div>
            </div>
          </article>
          <div v-else class="arch-detail small muted">尚未登记{{ tab === 'api-ns' ? '南北向' : '东西向' }}接口，可从右上角新增。</div>
        </div>
        </template>
        <article v-else class="arch-detail" data-testid="ad-api-detail" :data-api="externalApiDetail.apiId || externalApiDetail.path">
          <div class="row wrap" style="gap: 6px">
            <button type="button" class="btn tiny" data-testid="ad-arch-back" @click="backToArch">← 返回 PBC 架构</button>
            <span class="tag t-gray mono" style="font-size: 9px">{{ externalApiDetail.method || '—' }}</span>
            <b>{{ externalApiDetail.name || externalApiDetail.path || '未登记接口' }}</b>
            <span class="spacer" style="flex: 1" />
          </div>
          <div class="arch-field-row"><small class="muted">名称</small><span>{{ externalApiDetail.name || '未登记' }}</span></div>
          <div class="arch-field-row"><small class="muted">方法与路径</small><span>{{ (externalApiDetail.method || '—') + ' ' + (externalApiDetail.path || '') }}</span></div>
          <div class="arch-field-row"><small class="muted">方向</small><span>{{ externalApiDetail.direction || '未登记' }}</span></div>
          <div class="arch-field-row"><small class="muted">调用方 → 提供方</small><span>{{ externalApiDetail.fromName || '未登记' }} → {{ externalApiDetail.toName || '未登记' }}</span></div>
          <div class="arch-field-row"><small class="muted">接口 ID</small><span>{{ externalApiDetail.apiId || '未登记' }}</span></div>
          <div class="arch-field-row"><small class="muted">契约来源</small><span>{{ externalApiDetail.sourceText }}</span></div>
          <div class="small muted" style="margin-top: 8px">未在本 PBC 投影里登记的字段不补造，保持「未登记 / 判不了」。</div>
        </article>
      </section>

      <!-- 6. 事件清单 -->
      <section v-else-if="tab === 'event'" class="ad-sec" data-testid="ad-sec-event">
        <div class="row wrap" style="gap: 6px; margin-bottom: 6px">
          <b class="small">事件清单 · 发布 / 订阅</b>
          <span class="spacer" style="flex: 1" />
          <button type="button" class="btn tiny primary" :disabled="readonly" data-testid="ad-add-event" @click="openEdit('event', null)">＋ 新增事件</button>
          <button type="button" class="btn tiny" :disabled="readonly" data-testid="ad-add-sub" @click="openEdit('event', null, 'sub')">＋ 订阅</button>
        </div>
        <template v-if="!externalEventDetail">
        <div class="arch-catalog" data-testid="ad-event-split">
          <div ref="eventDirEl" class="arch-directory" data-testid="ad-event-catalog">
            <div v-if="totalEventsCount > 6" class="dir-search-wrap">
              <input
                :value="eventSearch"
                type="search"
                class="ad-input dir-search-input"
                placeholder="筛选事件（名称 / Topic / Payload）"
                data-testid="ad-event-search"
                @input="eventSearch = $event && $event.target ? $event.target.value : ''"
              />
              <button
                v-if="eventSearch"
                type="button"
                class="dir-search-clear"
                title="清空筛选"
                @click="eventSearch = ''"
              >×</button>
            </div>
            <div class="dir-group">
              <strong class="small dir-group-head">
                <span>发布</span>
                <small class="muted">
                  <template v-if="eventSearch.trim()">{{ filteredEvents.published.length }} / {{ evs.published.length }}</template>
                  <template v-else>{{ evs.published.length }}</template>
                </small>
              </strong>
              <button
                v-for="(e, i) in filteredEvents.published"
                :key="'ep-' + itemKey(e, i)"
                type="button"
                class="dir-item"
                :class="{ on: selectedEvent && eventKey(selectedEvent) === eventKey(e) }"
                :aria-current="selectedEvent && eventKey(selectedEvent) === eventKey(e) ? 'true' : undefined"
                data-testid="ad-event-item"
                :data-topic="e.topic || ''"
                @click="selectEvent(e)"
              >
                <span class="dir-item-line">
                  <small class="tag t-gray" style="font-size: 9px">发布</small>
                  <span class="dir-item-title">{{ e.name || e.topic || e.id }}</span>
                </span>
                <span v-if="e.topic && e.name" class="dir-item-sub mono">{{ e.topic }}</span>
              </button>
              <div v-if="!evs.published.length" class="small muted" style="padding: 4px">没有登记发布事件</div>
            </div>
            <div class="dir-group">
              <strong class="small dir-group-head">
                <span>订阅</span>
                <small class="muted">
                  <template v-if="eventSearch.trim()">{{ filteredEvents.subscribed.length }} / {{ evs.subscribed.length }}</template>
                  <template v-else>{{ evs.subscribed.length }}</template>
                </small>
              </strong>
              <button
                v-for="(e, i) in filteredEvents.subscribed"
                :key="'es-' + itemKey(e, i)"
                type="button"
                class="dir-item"
                :class="{ on: selectedEvent && eventKey(selectedEvent) === eventKey(e) }"
                :aria-current="selectedEvent && eventKey(selectedEvent) === eventKey(e) ? 'true' : undefined"
                data-testid="ad-event-item"
                :data-topic="e.topic || ''"
                @click="selectEvent(e)"
              >
                <span class="dir-item-line">
                  <small class="tag t-warn" style="font-size: 9px">订阅</small>
                  <span class="dir-item-title">{{ e.name || e.topic || e.id }}</span>
                </span>
                <span v-if="e.topic && e.name" class="dir-item-sub mono">{{ e.topic }}</span>
              </button>
              <div v-if="!evs.subscribed.length" class="small muted" style="padding: 4px">没有登记订阅事件</div>
            </div>
            <div v-if="filteredEvents.unlabeled.length" class="dir-group">
              <strong class="small" style="color: var(--warn-2)">未标方向（判不了）{{ filteredEvents.unlabeled.length }}</strong>
              <button
                v-for="(e, i) in filteredEvents.unlabeled"
                :key="'eu-' + itemKey(e, i)"
                type="button"
                class="dir-item"
                :class="{ on: selectedEvent && eventKey(selectedEvent) === eventKey(e) }"
                :aria-current="selectedEvent && eventKey(selectedEvent) === eventKey(e) ? 'true' : undefined"
                data-testid="ad-event-item"
                :data-topic="e.topic || ''"
                @click="selectEvent(e)"
              >{{ e.topic || e.name || e.id }}</button>
            </div>
            <div
              v-if="eventSearch.trim() && !filteredEvents.published.length && !filteredEvents.subscribed.length && !filteredEvents.unlabeled.length"
              class="small muted"
              style="padding: 6px 4px"
            >
              未匹配到包含「{{ eventSearch }}」的事件
            </div>
          </div>
          <article ref="eventDetailEl" v-if="selectedEvent" class="arch-detail" data-testid="ad-event-detail" :data-topic="selectedEvent.topic || ''">
            <div class="arch-detail-head">
              <div class="row wrap" style="gap: 8px; align-items: center">
                <button v-if="archReturn" type="button" class="btn tiny" data-testid="ad-arch-back" @click="backToArch">← 返回 PBC 架构</button>
                <span class="tag" :class="selectedEvent.direction === 'sub' || selectedEvent.direction === 'subscribe' ? 't-warn' : 't-info'" style="font-size: 10px">
                  {{ selectedEvent.direction === 'sub' || selectedEvent.direction === 'subscribe' ? '订阅' : selectedEvent.direction ? '发布' : '未标方向' }}
                </span>
                <b class="arch-detail-title">{{ selectedEvent.name || selectedEvent.topic || selectedEvent.id }}</b>
                <span v-if="selectedEvent.id" class="tag t-gray mono" style="font-size: 10px">{{ selectedEvent.id }}</span>
                <span class="spacer" style="flex: 1" />
                <button type="button" class="btn tiny" :disabled="readonly" data-testid="ad-event-edit" @click="openEdit('event', selectedEvent)">编辑</button>
                <button type="button" class="btn tiny danger" :disabled="readonly" data-testid="ad-event-delete" @click="deleteById('event', selectedEvent)">删除</button>
              </div>
              <div v-if="selectedEvent.topic" class="arch-detail-endpoint mono">{{ selectedEvent.topic }}</div>
            </div>
            <div v-for="row in selectedEventRows" :key="'ef-' + row.label" class="arch-field-row">
              <small class="muted">{{ row.label }}</small><span :class="{ mono: row.mono }">{{ row.value }}</span>
            </div>
            <div class="contract-governance" data-testid="ad-event-governance">
              <div class="row wrap" style="gap: 8px">
                <strong class="small">契约 {{ view.version }}</strong>
                <span class="tag" :class="view.authorization && view.authorization.authorized ? 't-ok' : 't-warn'">
                  {{ view.authorization && view.authorization.authorized ? '已授权' : '未授权' }}
                </span>
                <span class="small muted">未授权契约不进入代码生成上下文</span>
              </div>
              <div v-if="rollbackChoices.length" class="row wrap" style="gap: 6px; margin-top: 6px">
                <span class="small muted">回退：</span>
                <button
                  v-for="g in rollbackChoices"
                  :key="'evrb-' + g.grantId"
                  type="button"
                  class="btn tiny"
                  :disabled="busy || readonly || !actions.canRollback"
                  @click="rollbackTo(g.adVersion)"
                >AD {{ g.adVersion }}</button>
              </div>
            </div>
          </article>
          <div v-else class="arch-detail small muted">尚未登记事件，可从右上角新增。</div>
        </div>
        </template>
        <article v-else class="arch-detail" data-testid="ad-event-detail" :data-topic="externalEventDetail.topic">
          <div class="row wrap" style="gap: 6px">
            <button type="button" class="btn tiny" data-testid="ad-arch-back" @click="backToArch">← 返回 PBC 架构</button>
            <b>{{ externalEventDetail.name }}</b>
            <span class="spacer" style="flex: 1" />
          </div>
          <div class="arch-field-row"><small class="muted">事件名称</small><span>{{ externalEventDetail.name }}</span></div>
          <div class="arch-field-row"><small class="muted">Topic</small><span>{{ externalEventDetail.topic }}</span></div>
          <div class="arch-field-row"><small class="muted">方向</small><span>{{ externalEventDetail.direction }}</span></div>
          <div class="arch-field-row"><small class="muted">发布方</small><span>{{ externalEventDetail.producer }}</span></div>
          <div class="arch-field-row"><small class="muted">消费方</small><span>{{ externalEventDetail.consumer }}</span></div>
          <div class="arch-field-row"><small class="muted">Payload</small><span>{{ externalEventDetail.payload }}</span></div>
          <div class="arch-field-row"><small class="muted">事件 ID</small><span>{{ externalEventDetail.eventId }}</span></div>
          <div class="small muted" style="margin-top: 8px">{{ externalEventDetail.sourceText }}</div>
        </article>
      </section>

      <!-- 7. 时序：系统层（端 → 服务 → 跨域）+ 域内层（服务 → 存储 / 消息） -->
      <section v-else-if="tab === 'sequence'" class="ad-sec" data-testid="ad-sec-sequence">
        <div v-if="systemSeqs.length" class="arch-box" style="margin-bottom: 8px" data-testid="ad-pbc-system-sequence">
          <div class="arch-box-h">系统层时序（{{ systemSeqs.length }}）· 端 / 外部系统 → 服务 → 跨域消息</div>
          <div v-if="systemSeqs.length > 1" class="row wrap" style="gap: 6px; margin-bottom: 6px">
            <button
              v-for="s in systemSeqs"
              :key="'sysseq-' + (s.id || s.name)"
              type="button"
              class="btn small"
              :class="{ primary: selectedSysSeq && selectedSysSeq.id === s.id }"
              data-testid="ad-pbc-system-sequence-tab"
              @click="selSysSeqId = s.id || ''"
            >{{ s.name || s.id }}</button>
          </div>
          <ADSequenceDiagram :model="selectedSysSeqModel" />
        </div>
        <div v-if="!seqs.items.length" class="small muted" data-testid="ad-pbc-sequence-empty">未登记域内时序（判不了）</div>
        <template v-else>
          <div class="row wrap" style="gap: 6px; margin-bottom: 6px">
            <button
              v-for="s in seqs.items"
              :key="'seq-' + (s.id || s.name)"
              type="button"
              class="btn small"
              :class="{ primary: selectedSeq && selectedSeq.id === s.id }"
              data-testid="ad-pbc-sequence-tab"
              @click="selSeqId = s.id || ''"
            >{{ s.name || s.id }}</button>
          </div>
          <div v-if="selectedSeq" class="arch-box" data-testid="ad-pbc-sequence">
            <div class="arch-box-h">{{ selectedSeq.name || selectedSeq.id }} · {{ listOf(selectedSeq.messages).length }} 条消息</div>
            <ADSequenceDiagram :model="selectedSeqModel" />
          </div>
        </template>
      </section>

      <!-- 8. 设计检查 -->
      <section v-else-if="tab === 'check'" class="ad-sec" data-testid="ad-sec-check">
        <div class="small muted" style="margin-bottom: 6px">
          {{ checks.text }} · 检查归属、必填项、索引字段、契约结构、订阅对应事件；缺失项如实列出。
        </div>
        <div v-if="!checks.rows.length" class="small muted" data-testid="ad-pbc-check-empty">没有发现设计缺口</div>
        <button
          v-for="(c, i) in checks.rows"
          :key="'chk-' + i"
          type="button"
          class="ad-check-row"
          data-testid="ad-pbc-check-item"
          :data-code="c.code"
          :disabled="!c.targetKind || readonly"
          @click="editFromCheck(c)"
        >
          <span class="tag" :class="c.severity === 'block' ? 't-err' : c.severity === 'confirm' ? 't-warn' : 't-gray'" style="font-size: 9px">
            {{ checkSeverityText(c.severity) }}
          </span>
          <span class="small" style="width: 105px">{{ c.source }}</span>
          <b class="small">{{ c.code }}</b>
          <span class="small" style="flex: 1">{{ c.text }}</span>
          <span class="small muted" v-if="c.targetKind">修改 ↗</span>
        </button>
      </section>

      <!-- 9. AD 评测（#IL7LQF）：复用服务端独立评测与八维评分，严格使用 .arch-* 类名前缀避免 EasyList 误隐藏 -->
      <section v-else-if="tab === 'eval'" class="ad-sec arch-eval-sec" data-testid="ad-sec-eval">
        <div v-if="evalLoading && !evalView" class="small muted" role="status" data-testid="ad-evaluation-loading">
          正在加载 AD 评测视图…
        </div>
        <div v-else-if="evalError" class="small" style="color: var(--warn-2)" data-testid="ad-evaluation-error">
          判不了：{{ evalError }}
        </div>
        <template v-else-if="evalView">
          <div class="arch-box" data-testid="ad-evaluation-banner">
            <div class="arch-box-h">
              独立评测
              <span class="tag" :class="evalBanner.tone" style="margin-left: 6px">{{ evalBanner.state }}</span>
              <span v-if="evalBanner.total != null" class="mono" style="margin-left: 6px" data-testid="ad-evaluation-total">
                {{ evalBanner.total.toFixed(2) }} 分
              </span>
            </div>
            <div class="small muted" data-testid="ad-evaluation-detail">{{ evalBanner.detail }}</div>
            <div v-if="evalBanner.stale.length" class="small" style="color: var(--warn-2); margin-top: 4px" data-testid="ad-evaluation-stale">
              失效：{{ evalBanner.stale.map((s) => s.code + (s.detail ? '（' + s.detail + '）' : '')).join('；') }}
              — 失效记录不能用于构建，请按当前版本重评。
            </div>
            <div v-if="evalView.record" class="small muted" style="margin-top: 4px">
              记录 {{ evalView.record.id }} · 评审 {{ evalView.record.reviewer.name }}（{{ evalView.record.reviewer.seat }}）· {{ evalView.record.at }}
            </div>
          </div>

          <div class="arch-box" style="margin-top: 8px" data-testid="ad-evaluation-dimensions">
            <div class="arch-box-h">八维得分（{{ evalDims.text }}）</div>
            <div v-if="!evalDims.known" class="small muted">{{ evalDims.text }}</div>
            <div v-for="d in evalDims.rows" :key="'evdim-' + d.key" class="arch-eval-dim" :data-testid="'ad-evaluation-dim-' + d.key">
              <span class="small" style="width: 88px">{{ d.label }}</span>
              <span class="arch-bar"><span class="arch-bar-fill" :class="d.excluded ? 's-gray' : d.score >= d.weight ? 's-ok' : 's-warn'" :style="{ width: (d.ratio * 100).toFixed(1) + '%' }" /></span>
              <span class="mono small" style="width: 92px; text-align: right">
                {{ d.excluded ? '判不了' : d.score.toFixed(2) + ' / ' + d.weight }}
              </span>
              <span class="small muted" style="width: 120px">通过 {{ d.passed }} / 有效 {{ d.effective }}</span>
            </div>
          </div>

          <div v-if="evalRecordRows.known" class="arch-box" style="margin-top: 8px" data-testid="ad-evaluation-items">
            <div class="arch-box-h">逐项结论（{{ evalRecordRows.text }}）</div>
            <table class="arch-table">
              <thead>
                <tr><th>项</th><th>判定</th><th>判据</th><th>证据</th><th>扣分</th></tr>
              </thead>
              <tbody>
                <tr v-for="r in evalRecordRows.rows" :key="'evi-' + r.checkId" :data-testid="'ad-evaluation-item-' + r.checkId">
                  <td class="mono">{{ r.checkId }}</td>
                  <td><span class="tag" :class="r.tone">{{ r.verdictLabel }}</span><span v-if="r.blocking" class="tag t-err" style="margin-left: 4px">阻断</span></td>
                  <td>{{ r.statement }}<div v-if="r.reason" class="small muted">{{ r.reason }}</div></td>
                  <td class="small">{{ r.evidence.join('；') || '—' }}</td>
                  <td class="mono small">{{ r.deduction.toFixed(2) }}</td>
                </tr>
              </tbody>
            </table>
          </div>

          <div class="arch-box" style="margin-top: 8px" data-testid="ad-evaluation-review">
            <div class="arch-box-h">人工评审项（{{ evalForm.rows.length }} 项；程序项由服务端自动执行）</div>
            <div v-if="!evalView.canReview" class="small muted" data-testid="ad-evaluation-review-blocked">
              {{ evalView.reviewBlocked || '当前会话不能落评测记录' }}
            </div>
            <div class="row wrap" style="gap: 6px; margin: 6px 0">
              <input v-model="evalCaseID" class="arch-input" placeholder="案例编号（可选）" data-testid="ad-evaluation-case" />
              <input v-model="evalNote" class="arch-input" style="flex: 1" placeholder="评审备注（可选）" data-testid="ad-evaluation-note" />
            </div>
            <div v-for="(r, n) in evalForm.rows" :key="'evr-' + r.checkId" class="arch-eval-row" :class="{ 's-unjudged': r.unjudged }" :data-testid="'ad-evaluation-review-' + r.checkId">
              <div class="row wrap" style="gap: 6px; align-items: center">
                <span class="mono small">{{ r.checkId }}</span>
                <span v-if="r.statement" class="small" style="flex: 1">{{ r.statement }}</span>
                <button
                  v-for="v in ['pass', 'fail', 'na']"
                  :key="'evv-' + r.checkId + '-' + v"
                  type="button"
                  class="btn tiny"
                  :class="{ primary: r.verdict === v }"
                  :disabled="evalBusy || !evalView.canReview"
                  :data-testid="'ad-eval-verdict-' + r.checkId + '-' + v"
                  @click="evalSetVerdict(evalForm.rows[n], v)"
                >{{ v === 'pass' ? '通过' : v === 'fail' ? '不通过' : '不适用' }}</button>
                <span v-if="r.unjudged" class="tag t-warn" style="font-size: 9px">未核实</span>
              </div>
              <input v-model="r.reason" class="arch-input" style="width: 100%; margin-top: 4px" :placeholder="r.verdict === 'na' ? '不适用理由（必填）' : '判断理由（可选，不通过必填）'" />
            </div>
            <div class="row wrap" style="gap: 8px; margin-top: 8px; align-items: center">
              <button
                type="button"
                class="btn small primary"
                :disabled="evalBusy || !evalSubmit.usable"
                :title="evalSubmit.usable ? '提交评审并由服务端跑完程序项与八维计分' : evalSubmit.reason"
                data-testid="ad-evaluation-submit"
                @click="submitEvaluation"
              >{{ evalBusy ? '提交评测中…' : '提交评审并计分' }}</button>
              <span class="small muted" data-testid="ad-evaluation-submit-reason">
                {{ evalSubmit.usable ? '提交后由服务端现跑程序项并计分' : evalSubmit.reason }}
              </span>
            </div>
          </div>
        </template>
      </section>
    </template>

    <!-- 领域对象详情抽屉 -->
    <div v-if="domainDetail && detailAggregate" class="arch-drawer-mask" data-testid="ad-domain-drawer" @click.self="closeDetail">
      <aside class="arch-drawer" role="dialog" aria-modal="true">
        <div class="row" style="gap: 8px; margin-bottom: 8px">
          <div>
            <small class="muted">{{ currentPBC.name || '本单元' }} / DDD 领域模型</small>
            <h4 style="margin: 2px 0; font-size: 14px">{{ (domainDetail.item && (domainDetail.item.name || domainDetail.item.statement)) || detailAggregate.name || detailAggregate.id }}</h4>
          </div>
          <span class="spacer" style="flex: 1" />
          <button type="button" class="btn tiny" data-testid="ad-domain-drawer-close" @click="closeDetail">关闭 ×</button>
        </div>
        <div v-if="detailStory" class="drawer-section dm-story-section" data-testid="ad-domain-detail-story">
          <div class="dm-story-badge">{{ detailStory.roleBadge }}</div>
          <p class="small dm-story-explain">{{ detailStory.roleExplain }}</p>
          <div class="dm-story-flow">
            <div class="dm-story-row">
              <small class="muted">① 输入 / 上游</small>
              <div class="small">
                <div v-for="(line, i) in detailStory.upstream" :key="'up-' + i">· {{ line }}</div>
              </div>
            </div>
            <div v-if="detailStory.processing.length" class="dm-story-row">
              <small class="muted">② 中间过程与校验</small>
              <div class="small">
                <div v-for="(line, i) in detailStory.processing" :key="'mid-' + i">· {{ line }}</div>
              </div>
            </div>
            <div class="dm-story-row">
              <small class="muted">③ 输出 / 下游</small>
              <div class="small">
                <div v-for="(line, i) in detailStory.downstream" :key="'dn-' + i">· {{ line }}</div>
              </div>
            </div>
          </div>
          <div v-if="detailStory.rules && detailStory.rules.length" class="dm-story-rules">
            <small class="muted">关联业务规则原文</small>
            <div v-for="r in detailStory.rules" :key="'sr-' + r.id" class="small dm-story-rule-item">
              <code class="mono">{{ r.id }}</code> {{ r.statement || '未登记规则正文' }}
            </div>
          </div>
          <div v-if="detailStory.concept" class="dm-story-concept small">
            <span class="muted">四色概念追溯</span>：<b>{{ detailStory.concept.name }}</b>
            <span v-if="detailStory.concept.definition" class="muted"> · {{ detailStory.concept.definition }}</span>
          </div>
        </div>
        <div class="drawer-section">
          <h5>聚合边界</h5>
          <p class="small">
            {{ detailAggregate.name || detailAggregate.id }} 聚合根（{{ detailAggregate.root || '未登记根' }}）
            维护本聚合内状态一致性；跨聚合只通过标识符引用，不由此推断数据库外键。
          </p>
          <button type="button" class="btn tiny" :disabled="readonly" data-testid="ad-domain-edit" @click="openEdit('aggregate', detailAggregate)">编辑聚合定义</button>
          <button type="button" class="btn tiny danger" :disabled="readonly" data-testid="ad-domain-delete" @click="deleteById('aggregate', detailAggregate)">删除聚合</button>
        </div>
        <div v-if="domainDetail.kind !== 'aggregate' && domainDetail.kind !== 'root'" class="drawer-section">
          <h5>领域对象定义</h5>
          <div class="small"><span class="muted">对象类型</span>：{{ domainDetail.kind === 'entity' ? '实体' : domainDetail.kind === 'value' ? '值对象' : domainDetail.kind === 'domainEvent' ? '领域事件' : domainDetail.kind === 'command' ? '命令' : domainDetail.kind === 'invariant' ? '核心规则（不变量）' : domainDetail.kind === 'stateTransition' ? '状态流转' : domainDetail.kind === 'domainService' ? '领域服务' : domainDetail.kind }}</div>
          <div class="small"><span class="muted">名称 / 标识</span>：{{ (domainDetail.item && (domainDetail.item.name || domainDetail.item.statement || (domainDetail.item.from ? domainDetail.item.from + ' → ' + domainDetail.item.to : '') || domainDetail.item.id)) || '未登记' }}</div>
          <div class="small"><span class="muted">领域职责</span>：{{ (domainDetail.item && domainDetail.item.responsibility) || detailAggregate.responsibility || '未登记' }}</div>
          <div class="small"><span class="muted">身份标识</span>：{{ (domainDetail.item && (domainDetail.item.identity || domainDetail.item.id)) || detailAggregate.identity || '未登记' }}</div>
          <div class="small"><span class="muted">生命周期</span>：{{ (domainDetail.item && domainDetail.item.lifecycle) || detailAggregate.lifecycle || '未登记' }}</div>
          <template v-if="listOf(domainDetail.item && domainDetail.item.fields).length">
            <div class="small muted" style="margin-top: 4px">字段</div>
            <pre class="ad-pre">{{ listOf(domainDetail.item.fields).map((f) => (f.name || '') + (f.type ? ' ' + f.type : '') + (f.required ? ' *' : '')).join('\n') }}</pre>
          </template>
          <template v-if="domainDetail.kind === 'domainEvent'">
            <div class="small"><span class="muted">Topic</span>：{{ (domainDetail.item && domainDetail.item.topic) || '未登记' }}</div>
          </template>
          <template v-if="domainDetail.kind === 'command'">
            <div class="small"><span class="muted">回指规则</span>：{{ listOf(domainDetail.item && domainDetail.item.ruleIds).join('、') || '未登记' }}</div>
          </template>
        </div>
        <div class="drawer-section">
          <h5>业务职责与规则</h5>
          <div class="small" data-testid="ad-aggregate-responsibility"><span class="muted">领域职责</span>：{{ detailAggregate.responsibility || '未登记' }}</div>
          <div class="small" data-testid="ad-aggregate-identity"><span class="muted">身份标识</span>：{{ detailAggregate.identity || '未登记' }}</div>
          <div class="small" data-testid="ad-aggregate-lifecycle"><span class="muted">生命周期</span>：{{ detailAggregate.lifecycle || '未登记' }}</div>
          <div class="small"><span class="muted">命令</span>：{{ listOf(detailAggregate.commands).map((c) => c.name || c.id).join('、') || '未登记' }}</div>
          <div class="small"><span class="muted">不变量</span>：{{ listOf(detailAggregate.invariants).map((i) => i.statement || i.id).join('；') || '未登记' }}</div>
          <div class="small"><span class="muted">状态机</span>：{{ listOf(detailAggregate.stateMachine).map((s) => (s.from || '?') + ' → ' + (s.to || '?') + (s.event ? '（' + s.event + '）' : '')).join('、') || '未登记' }}</div>
          <div class="small"><span class="muted">聚合内实体</span>：{{ listOf(detailAggregate.entities).map((e) => e.name || e.id).join('、') || '未登记' }}</div>
          <div class="small"><span class="muted">值对象</span>：{{ listOf(detailAggregate.valueObjects).map((v) => v.name || v.id).join('、') || '未登记' }}</div>
          <div class="small"><span class="muted">领域事件</span>：{{ listOf(detailAggregate.domainEvents).map((e) => e.name || e.topic || e.id).join('、') || '未登记' }}</div>
        </div>
        <div class="drawer-section" data-testid="ad-domain-trace">
          <h5>接口、事件与数据追溯</h5>
          <div v-for="t in detailTrace.tables" :key="'tr-t-' + t.id" class="trace-item small">表 · {{ t.name || t.id }}</div>
          <div v-for="a in detailTrace.apis" :key="'tr-a-' + (a.id || a.path)" class="trace-item small">接口 · {{ a.method }} {{ a.path }}</div>
          <div v-for="e in detailTrace.events" :key="'tr-e-' + (e.id || e.topic)" class="trace-item small">事件 · {{ e.topic }}</div>
          <div v-for="s in detailTrace.at" :key="'tr-at-' + s.id" class="trace-item small">AT · {{ s.id }} {{ s.name }}</div>
          <div v-if="!detailTrace.tables.length && !detailTrace.apis.length && !detailTrace.events.length && !detailTrace.at.length" class="small muted">当前聚合暂无关联契约或表</div>
          <div v-for="m in detailTrace.missing" :key="'tr-m-' + m" class="small muted">· {{ m }}</div>
        </div>
      </aside>
    </div>

    <!-- 新增 / 编辑抽屉 -->
    <div v-if="editDrawer" class="arch-drawer-mask" data-testid="ad-edit-drawer" @click.self="closeEdit">
      <form class="arch-drawer" role="dialog" aria-modal="true" @submit.prevent="saveEdit">
        <div class="row" style="gap: 8px; margin-bottom: 8px">
          <h4 style="margin: 0; font-size: 13px">
            {{ editDrawer.isNew ? '新增' : '编辑' }}{{ editDrawer.label }} {{ editDrawer.id || '' }}
            <template v-if="editDrawer.kind === 'table' && !editDrawer.isNew">
              · {{ editDrawer.body.cnName || (editDrawer.sourceItem && tableCnName(editDrawer.sourceItem)) || editDrawer.body.name }}
              <small v-if="editDrawer.body.name" class="mono muted" style="font-weight: 400">({{ editDrawer.body.name }})</small>
            </template>
          </h4>
          <span class="spacer" style="flex: 1" />
          <button type="button" class="btn tiny" data-testid="ad-edit-close" @click="closeEdit">关闭 ×</button>
        </div>
        <div class="small muted" style="margin-bottom: 6px">
          {{ currentPBC.name || '本单元' }} · {{ editDrawer.isNew ? '新对象（保存时由服务端补稳定 ID）' : '只回传改过的字段，其余保持原值' }} · 保存落一版未确认草稿
        </div>
        <div v-if="editError" class="small ad-warn" role="alert" data-testid="ad-edit-error">{{ editError }}</div>
        <div class="arch-fields">
          <label v-for="f in editDrawer.form.fields" :key="'ef-' + f.key" class="arch-field">
            <span class="small muted">{{ f.label || f.key }}</span>
            <select
              v-if="f.options"
              v-model="editDrawer.body[f.key]"
              class="ad-select"
              :data-testid="'ad-field-' + f.key"
            >
              <option v-for="opt in f.options" :key="opt[0]" :value="opt[0]">{{ opt[1] }}</option>
            </select>
            <select
              v-else-if="f.select === 'aggregates'"
              v-model="editDrawer.body[f.key]"
              class="ad-select"
              :data-testid="'ad-field-' + f.key"
            >
              <option value="">请选择聚合</option>
              <option v-for="a in arch.aggregates" :key="'opt-' + (a.id || a.name)" :value="a.id || ''">{{ a.name || a.id }}（{{ a.id }}）</option>
            </select>
            <textarea
              v-else-if="f.json"
              v-model="editJSON[f.key]"
              class="ad-input ad-textarea"
              :data-testid="'ad-field-' + f.key"
              @input="syncJSON(f.key)"
            />
            <input
              v-else-if="f.type === 'number'"
              v-model.number="editDrawer.body[f.key]"
              type="number"
              class="ad-input"
              :data-testid="'ad-field-' + f.key"
            />
            <input
              v-else
              v-model="editDrawer.body[f.key]"
              class="ad-input"
              :placeholder="erFieldPlaceholder(f)"
              :data-testid="'ad-field-' + f.key"
            />
          </label>

          <!-- 物理模型：结构化字段 / 主键 / 索引 / 约束 -->
          <template v-if="editDrawer.kind === 'table'">
            <div class="arch-field-block">
              <div class="row" style="gap: 6px; margin-bottom: 4px">
                <span class="small muted">字段（列）</span>
                <span class="spacer" style="flex: 1" />
                <button type="button" class="btn tiny" data-testid="ad-table-add-column" @click="editDrawer.body.columns.push({ name: '', type: '', primaryKey: false, nullable: false })">＋ 字段</button>
              </div>
              <div v-for="(c, i) in editDrawer.body.columns" :key="'col-' + i" class="col-row" data-testid="ad-table-column-row">
                <input v-model="c.name" class="ad-input" placeholder="字段名" data-testid="ad-table-col-name" />
                <input v-model="c.type" class="ad-input" placeholder="类型，如 VARCHAR(64)" data-testid="ad-table-col-type" />
                <label class="small muted"><input v-model="c.primaryKey" type="checkbox" data-testid="ad-table-col-pk" /> 主键</label>
                <label class="small muted"><input v-model="c.nullable" type="checkbox" /> 可空</label>
                <button type="button" class="btn tiny danger" data-testid="ad-table-remove-column" @click="editDrawer.body.columns.splice(i, 1)">删除</button>
              </div>
              <div v-if="!editDrawer.body.columns.length" class="small muted">未登记字段</div>
            </div>
            <div class="arch-field-block">
              <div class="row" style="gap: 6px; margin-bottom: 4px">
                <span class="small muted">索引</span>
                <span class="spacer" style="flex: 1" />
                <button type="button" class="btn tiny" @click="editDrawer.body.indexes.push({ name: '', columnsText: '', unique: false })">＋ 索引</button>
              </div>
              <div v-for="(x, i) in editDrawer.body.indexes" :key="'idx-' + i" class="col-row">
                <input v-model="x.name" class="ad-input" placeholder="索引名" />
                <input v-model="x.columnsText" class="ad-input" placeholder="列（逗号分隔）" />
                <label class="small muted"><input v-model="x.unique" type="checkbox" /> 唯一</label>
                <button type="button" class="btn tiny danger" @click="editDrawer.body.indexes.splice(i, 1)">删除</button>
              </div>
              <div v-if="!editDrawer.body.indexes.length" class="small muted">未登记索引</div>
            </div>
            <div class="arch-field-block">
              <div class="row" style="gap: 6px; margin-bottom: 4px">
                <span class="small muted">约束</span>
                <span class="spacer" style="flex: 1" />
                <button type="button" class="btn tiny" @click="editDrawer.body.constraints.push({ name: '', kind: '', columnsText: '', refTable: '', refColumnsText: '', cardinality: '' })">＋ 约束</button>
              </div>
              <div v-for="(x, i) in editDrawer.body.constraints" :key="'cons-' + i" class="col-row">
                <input v-model="x.name" class="ad-input" placeholder="约束名" />
                <input v-model="x.kind" class="ad-input" placeholder="类型，如 primary / unique / fk" />
                <input v-model="x.columnsText" class="ad-input" placeholder="源列（逗号分隔）" data-testid="ad-table-cons-columns" />
                <input v-model="x.refTable" class="ad-input" placeholder="目标表（外键）" data-testid="ad-table-cons-reftable" />
                <input v-model="x.refColumnsText" class="ad-input" placeholder="目标列（逗号分隔）" data-testid="ad-table-cons-refcolumns" />
                <input v-model="x.cardinality" class="ad-input" placeholder="基数，如 N:1" data-testid="ad-table-cons-cardinality" />
                <button type="button" class="btn tiny danger" @click="editDrawer.body.constraints.splice(i, 1)">删除</button>
              </div>
            </div>
          </template>

          <div v-if="editDrawer.form.ownerField" class="small muted">
            归属：{{ currentPBC.name || '本单元' }}（{{ editDrawer.body[editDrawer.form.ownerField] || currentPbcID || '未登记' }}）
          </div>
        </div>
        <div class="row" style="gap: 6px; margin-top: 10px">
          <button type="submit" class="btn small primary" :disabled="editBusy" data-testid="ad-edit-save">保存为新草稿</button>
          <button v-if="!editDrawer.isNew" type="button" class="btn small danger" :disabled="editBusy" data-testid="ad-edit-delete" @click="deleteItem">删除</button>
          <button type="button" class="btn small" :disabled="editBusy" @click="closeEdit">取消</button>
        </div>
      </form>
    </div>

    <!-- 只读物理表详情抽屉（只读模式下点击实体卡片展示字段、索引、约束与关系明细） -->
    <div v-if="tableDetail" class="arch-drawer-mask" data-testid="ad-table-detail-drawer" @click.self="closeTableDetail">
      <aside class="arch-drawer" role="dialog" aria-modal="true">
        <div class="row" style="gap: 8px; margin-bottom: 10px">
          <div>
            <small class="muted">物理表 · {{ tableDetail.id || '未登记 ID' }}</small>
            <h4 style="margin: 2px 0; font-size: 16px">{{ tableCnName(tableDetail) || tableDetail.name || tableDetail.id }}</h4>
            <div v-if="tableCnName(tableDetail) && tableDetail.name" class="small mono muted">{{ tableDetail.name }}</div>
          </div>
          <span class="spacer" style="flex: 1" />
          <button type="button" class="btn tiny" @click="closeTableDetail">关闭 ×</button>
        </div>
        <div class="arch-field-block">
          <div class="small muted" style="margin-bottom: 4px">字段（{{ listOf(tableDetail.columns).length }}）</div>
          <div v-for="c in listOf(tableDetail.columns)" :key="'tdc-' + (c.id || c.name)" class="er-col mono">
            <span class="er-col-name">
              {{ c.name }}
              <em v-if="c.primaryKey" class="er-col-tag pk">PK</em>
              <em v-if="fkBadgeFor(tableDetail, c.name)" class="er-col-tag fk">FK {{ fkBadgeFor(tableDetail, c.name).cardinality }}</em>
            </span>
            <span class="er-col-type">{{ c.type || '—' }}{{ c.nullable ? ' NULL' : '' }}</span>
          </div>
          <div v-if="!listOf(tableDetail.columns).length" class="small muted">未登记字段</div>
        </div>
        <div class="arch-field-block">
          <div class="small muted" style="margin-bottom: 4px">索引（{{ listOf(tableDetail.indexes).length }}）</div>
          <div v-for="(x, i) in listOf(tableDetail.indexes)" :key="'tdi-' + i" class="small mono">
            {{ x.name || '未命名索引' }} ({{ listOf(x.columns).join(', ') }}){{ x.unique ? ' UNIQUE' : '' }}
          </div>
          <div v-if="!listOf(tableDetail.indexes).length" class="small muted">未登记索引</div>
        </div>
        <div class="arch-field-block">
          <div class="small muted" style="margin-bottom: 4px">约束（{{ listOf(tableDetail.constraints).length }}）</div>
          <div v-for="(x, i) in listOf(tableDetail.constraints)" :key="'tdk-' + i" class="small mono">
            {{ x.kind || 'constraint' }} {{ x.name || '' }}
            <template v-if="x.refTable"> → {{ x.refTable }}({{ listOf(x.refColumns).join(',') || 'id' }})</template>
            <template v-if="x.cardinality"> [{{ x.cardinality }}]</template>
          </div>
          <div v-if="!listOf(tableDetail.constraints).length" class="small muted">未登记约束</div>
        </div>
        <div v-if="relationsOfTable(tableDetail).length" class="arch-field-block">
          <div class="small muted" style="margin-bottom: 4px">关联关系（{{ relationsOfTable(tableDetail).length }}）</div>
          <div v-for="(r, i) in relationsOfTable(tableDetail)" :key="'tdr-' + i" class="small mono">
            {{ r.fromTable }}.{{ r.fromColumn }} → {{ r.toTable }}.{{ r.toColumn }} [{{ r.cardinality }}]
          </div>
        </div>
      </aside>
    </div>

    <!-- 原始 AD Markdown 查看与下载抽屉（#IL7KX4）：严格使用 .arch-* 类名前缀避免 EasyList 误隐藏 -->
    <div
      v-if="rawMdDrawerOpen"
      class="arch-drawer-mask"
      data-testid="pbc-ad-raw-md-drawer"
      @click.self="closeRawMarkdown"
    >
      <aside class="arch-drawer arch-md-drawer" role="dialog" aria-modal="true" aria-label="原始 AD Markdown">
        <div class="arch-md-head">
          <div>
            <small class="muted">docs/ad.md · {{ currentPBC.name || (pbcDesign && pbcDesign.pbcName) || props.unit }}</small>
            <h4 class="arch-md-title">
              原始 AD Markdown
              <span v-if="rawMdVersion" class="tag t-gray mono" style="font-size: 10px; margin-left: 6px">AD {{ rawMdVersion }}</span>
            </h4>
            <div v-if="rawMdStats" class="small muted arch-md-meta" data-testid="pbc-ad-raw-md-meta">
              {{ rawMdStats }} · 文件名 {{ rawMdFilename }}
            </div>
          </div>
          <div class="arch-md-actions">
            <button
              type="button"
              class="btn tiny"
              :disabled="rawMdLoading || !rawMdText"
              data-testid="pbc-ad-raw-md-copy"
              @click="copyRawMarkdown"
            >复制</button>
            <button
              type="button"
              class="btn tiny primary"
              :disabled="rawMdLoading || !rawMdText"
              data-testid="pbc-ad-raw-md-download"
              @click="downloadRawMarkdown"
            >下载 .md</button>
            <button
              type="button"
              class="btn tiny"
              data-testid="pbc-ad-raw-md-close"
              @click="closeRawMarkdown"
            >关闭 ×</button>
          </div>
        </div>
        <div
          v-if="rawMdLoading"
          class="arch-md-loading small muted"
          role="status"
          aria-live="polite"
          data-testid="pbc-ad-raw-md-loading"
        >
          正在读取原始 Markdown（docs/ad.md）…
        </div>
        <div
          v-else-if="rawMdError || !rawMdText"
          class="arch-md-empty small muted"
          data-testid="pbc-ad-raw-md-empty"
        >
          {{ rawMdError || '当前 AD 版本暂无可展示的原始 Markdown 内容' }}
        </div>
        <pre
          v-else
          class="arch-md-pre"
          data-testid="pbc-ad-raw-md-content"
        >{{ rawMdText }}</pre>
      </aside>
    </div>
  </div>
</template>

<style scoped>
/* PBC AD：按原型色板与层次呈现，作用域限定在 .ad-pbc 内；
   明亮/深色由 app.css 的 --ad-* 变量切换。 */
.ad-pbc { min-width: 0; color: var(--ad-ink, var(--tx-2)); }
.ad-pbc button { font-family: inherit; }
.ad-pbc-head { display: flex; align-items: center; gap: 8px; margin-bottom: 2px; }
.ad-pbc-head .ad-pbc-back { flex: 0 0 auto; margin-right: 2px; }
.ad-pbc-head h3 { font-size: 19px; color: var(--ad-ink, var(--tx-2)); font-weight: 650; }
.ad-pbc-strip {
  display: flex; align-items: center; gap: 8px; flex-wrap: wrap;
  padding: 2px 0 4px; margin-bottom: 2px; border-bottom: 1px solid var(--ad-line, var(--line-e));
  font-size: 11.5px; line-height: 1.4;
}
.ad-pbc-strip .tag { font-size: 10.5px; }
.ad-pbc-strip .muted { color: var(--ad-dim, var(--tx-7)); }
.ad-warn {
  border: 1px solid var(--line-warn2);
  background: var(--bg-warn-soft2);
  border-radius: 8px;
  padding: 7px 10px;
  color: var(--warn-2);
  margin-bottom: 6px;
}
.ad-pbc-tabs {
  display: flex;
  flex-wrap: wrap;
  gap: 22px;
  padding: 0;
  border-radius: 0;
  background: transparent;
  border: 0;
  border-bottom: 1px solid var(--ad-line, var(--line-e));
  margin-bottom: 10px;
}
.ad-pbc-tab {
  border: 0;
  border-bottom: 2px solid transparent;
  margin-bottom: -1px;
  border-radius: 0;
  background: transparent;
  color: var(--ad-dim, var(--tx-7));
  font-size: 13px;
  padding: 6px 1px;
  cursor: pointer;
}
.ad-pbc-tab:hover { color: var(--ad-ink, var(--tx-2)); }
.ad-pbc-tab.on { background: transparent; color: var(--ad-accent, #c45120); border-bottom-color: var(--ad-accent, #c45120); font-weight: 600; }
.ad-sec { min-width: 0; font-size: 13px; }
.ad-pbc .small { font-size: 12px; }
.legend4 { gap: 8px; align-items: center; margin: 0; font-size: 12px; }
.tone0 { --tone: #dc6797; }
.tone1 { --tone: #edab36; }
.tone2 { --tone: #40a473; }
.tone3 { --tone: #489ada; }

/* 领域模型三段式过程化视图（Gitee #IL5TCT） */
.dm-toolbar { gap: 8px; align-items: center; margin: 4px 0 6px; }
.dm-toolbar .ad-select { width: auto; min-width: 126px; flex: 0 0 auto; }
.dm-toolbar .btn { flex: 0 0 auto; }
.dm-color-filters { gap: 6px; }
.dm-color-btn {
  display: inline-flex; align-items: center; gap: 6px;
  border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 999px;
  background: var(--ad-paper, var(--bg-card));
  color: var(--ad-ink, var(--tx-2));
  padding: 3px 9px 3px 6px;
  font-size: 11.5px; cursor: pointer;
  transition: border-color .15s ease, background .15s ease, opacity .15s ease, box-shadow .15s ease;
}
.dm-color-btn .dm-color-bar {
  display: inline-block; width: 4px; height: 12px; border-radius: 2px;
  background: var(--tone); flex: 0 0 auto;
}
.dm-color-btn .dm-color-cnt {
  font-size: 10.5px; color: var(--ad-dim, var(--tx-7));
  background: var(--ad-wash, var(--bg-inset));
  border-radius: 999px; padding: 0 5px; line-height: 16px;
}
.dm-color-btn.zero { opacity: .62; }
.dm-color-btn:hover { border-color: var(--tone); opacity: 1; }
.dm-color-btn.on {
  opacity: 1;
  border-color: var(--tone);
  background: color-mix(in srgb, var(--tone) 14%, var(--ad-paper, #fff));
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--tone) 36%, transparent);
  font-weight: 600;
}
.dm-color-clear { font-size: 11px; }

.dm-guide {
  display: flex; flex-wrap: wrap; align-items: center; gap: 6px;
  margin-bottom: 8px; padding: 5px 10px;
  border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 8px;
  background: var(--ad-wash, var(--bg-inset));
  font-size: 11.5px;
}
.dm-guide-step { display: inline-flex; align-items: center; gap: 5px; }
.dm-guide-sep { opacity: .45; }
.dm-dot { width: 8px; height: 8px; border-radius: 50%; display: inline-block; flex: 0 0 auto; }
.dm-dot.cmd { background: var(--ad-blue, #236da8); }
.dm-dot.core { background: #40a473; }
.dm-dot.ev { background: var(--ad-accent, #c45120); }
.dm-dot.ref { border: 1.5px dashed var(--ad-blue, #236da8); background: transparent; box-sizing: border-box; }

.dm-board {
  display: flex; flex-direction: column; gap: 14px;
  padding: 12px;
  border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 10px;
  background:
    radial-gradient(var(--ad-canvas-dot, var(--line-e)) .8px, transparent 1px) 0 0 / 16px 16px,
    var(--ad-canvas, var(--bg-inset));
  overflow-x: auto;
}
.dm-agg-card {
  min-width: 760px;
  border: 1px solid var(--ad-line, var(--line-c));
  border-left: 4px solid var(--tone, var(--ad-blue, #236da8));
  border-radius: 10px;
  background: var(--ad-paper, var(--bg-card));
  box-shadow: var(--ad-shadow-sm, 0 2px 6px rgba(15, 23, 42, .05));
  overflow: hidden;
  transition: opacity .16s ease, border-color .16s ease;
}
.dm-agg-card.color-dim { opacity: .42; }
.dm-agg-card.color-dim:hover { opacity: .88; }

.dm-agg-head {
  padding: 9px 14px 8px;
  background: var(--ad-ice, var(--bg-inset));
  border-bottom: 1px solid var(--ad-line, var(--line-e));
}
.dm-agg-head-main {
  display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap;
}
.dm-agg-title-btn {
  display: inline-flex; align-items: center; gap: 8px; flex-wrap: wrap;
  border: 0; background: transparent; padding: 0; cursor: pointer;
  color: var(--ad-ink, var(--tx-2)); text-align: left;
}
.dm-agg-title-btn strong { font-size: 14.5px; color: var(--ad-blue, var(--info)); }
.dm-agg-title-btn:hover strong { text-decoration: underline; }
.dm-root-pill {
  font-size: 11px; font-weight: 600;
  padding: 1px 7px; border-radius: 999px;
  background: color-mix(in srgb, var(--ad-blue, #236da8) 14%, var(--ad-paper, #fff));
  color: var(--ad-blue, var(--info));
  border: 1px solid color-mix(in srgb, var(--ad-blue, #236da8) 32%, transparent);
}
.dm-color-tag {
  font-size: 10.5px; font-weight: 600;
  padding: 1px 7px; border-radius: 999px;
  color: var(--tone);
  background: color-mix(in srgb, var(--tone) 14%, var(--ad-paper, #fff));
  border: 1px solid color-mix(in srgb, var(--tone) 36%, transparent);
}
.dm-agg-counts { display: inline-flex; gap: 5px; align-items: center; font-size: 11.5px; }
.dm-agg-sub {
  display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap;
  margin-top: 4px; color: var(--ad-ink, var(--tx-3)); font-size: 12px;
}
.dm-agg-resp { opacity: .9; }
.dm-agg-life {
  font-size: 11px; color: var(--ad-dim, var(--tx-7));
  padding: 1px 7px; border-radius: 6px;
  background: color-mix(in srgb, var(--ad-paper, #fff) 72%, transparent);
  border: 1px solid var(--ad-line, var(--line-e));
}

.dm-flow-stage {
  display: grid;
  grid-template-columns: minmax(184px, 228px) 56px minmax(310px, 1fr) 56px minmax(184px, 228px);
  align-items: stretch;
  padding: 12px 14px;
  position: relative;
}
.dm-col {
  display: flex; flex-direction: column; min-width: 0;
  transition: opacity .16s ease;
}
.dm-col.dim { opacity: .34; }
.dm-col-head {
  display: flex; align-items: center; gap: 6px;
  margin-bottom: 8px; padding-bottom: 4px;
  border-bottom: 1px dashed var(--ad-line, var(--line-e));
  font-size: 11.5px; color: var(--ad-dim, var(--tx-7));
}
.dm-col-head b { color: var(--ad-ink, var(--tx-2)); font-weight: 600; font-size: 12px; }
.dm-col-head small { margin-left: auto; font-size: 10.5px; color: var(--ad-dim, var(--tx-7)); }
.dm-step-num {
  display: inline-flex; align-items: center; justify-content: center;
  width: 17px; height: 17px; border-radius: 50%;
  font-size: 11px; font-weight: 700; flex: 0 0 auto;
  background: color-mix(in srgb, var(--ad-blue, #236da8) 16%, transparent);
  color: var(--ad-blue, var(--info));
}
.dm-step-num.ev {
  background: color-mix(in srgb, var(--ad-accent, #c45120) 16%, transparent);
  color: var(--ad-accent, #c45120);
}
.dm-col-list {
  display: flex; flex-direction: column; justify-content: center; gap: 7px; flex: 1;
}

.dm-card {
  width: 100%; box-sizing: border-box;
  border: 1px solid var(--ad-line, var(--line-c));
  border-radius: 7px;
  background: var(--ad-wash, var(--bg-inset));
  color: var(--ad-ink, var(--tx-2));
  padding: 6px 9px; text-align: left; cursor: pointer;
  transition: border-color .14s ease, background .14s ease, box-shadow .14s ease, opacity .14s ease;
}
.dm-card.dim { opacity: .34; }
.dm-card:hover, .dm-card.hot {
  opacity: 1;
  border-color: var(--ad-blue, #236da8);
  background: color-mix(in srgb, var(--ad-blue, #236da8) 10%, var(--ad-paper, #fff));
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--ad-blue, #236da8) 32%, transparent);
}
.dm-card.primary {
  border-color: var(--ad-accent, #c45120);
  box-shadow: 0 0 0 1.5px color-mix(in srgb, var(--ad-accent, #c45120) 45%, transparent);
}

.dm-cmd-card {
  display: flex; align-items: flex-start; gap: 7px;
  border-left: 3px solid var(--ad-blue, #236da8);
}
.dm-cmd-seq {
  display: inline-flex; align-items: center; justify-content: center;
  min-width: 18px; height: 18px; border-radius: 5px; margin-top: 1px;
  font-size: 10.5px; font-weight: 700; flex: 0 0 auto;
  background: color-mix(in srgb, var(--ad-blue, #236da8) 16%, var(--ad-paper, #fff));
  color: var(--ad-blue, var(--info));
}
.dm-cmd-body { display: flex; flex-direction: column; gap: 2px; min-width: 0; flex: 1; }
.dm-cmd-name { font-size: 12.5px; line-height: 1.3; overflow-wrap: anywhere; }
.dm-cmd-meta {
  display: flex; flex-wrap: wrap; gap: 4px; font-size: 10.5px; color: var(--ad-dim, var(--tx-7));
}
.dm-cmd-meta em { font-style: normal; }
.dm-meta-actor {
  padding: 0 5px; border-radius: 4px;
  background: color-mix(in srgb, var(--ad-ink, #232a35) 7%, transparent);
}
.dm-meta-tr { color: var(--ad-blue, var(--info)); }
.dm-meta-rule { color: var(--ad-dim, var(--tx-7)); }

.dm-ev-card {
  display: flex; flex-direction: column; gap: 3px;
  border-color: color-mix(in srgb, var(--ad-accent, #c45120) 58%, var(--ad-line, var(--line-c)));
  border-left: 3px solid var(--ad-accent, #c45120);
  background: var(--ad-soft, var(--bg-warn-soft2));
  color: var(--ad-ink, var(--tx-2));
}
.dm-ev-card:hover, .dm-ev-card.hot {
  border-color: var(--ad-accent, #c45120);
  background: color-mix(in srgb, var(--ad-accent, #c45120) 16%, var(--ad-paper, #fff));
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--ad-accent, #c45120) 42%, transparent);
}
.dm-ev-name { font-size: 12.5px; color: var(--ad-accent, #c45120); line-height: 1.3; }
.dm-ev-topic { font-size: 10.5px; color: var(--ad-dim, var(--tx-7)); overflow-wrap: anywhere; }
.dm-ev-sub {
  font-size: 10.5px; font-weight: 600;
  color: var(--ad-blue, var(--info));
  margin-top: 1px;
}

.dm-empty-slot {
  border: 1px dashed var(--ad-line, var(--line-e));
  border-radius: 7px; padding: 12px 10px; text-align: center;
  background: color-mix(in srgb, var(--ad-wash, var(--bg-inset)) 60%, transparent);
}

.dm-gutter-wrap {
  position: relative; width: 56px; align-self: stretch; min-height: 0;
  pointer-events: none;
}
.dm-gutter {
  position: absolute; inset: 0;
  display: block; width: 56px; height: 100%;
  pointer-events: none; overflow: visible;
}
.dm-gutter .dm-tip-cmd { fill: var(--ad-blue, #236da8); }
.dm-gutter .dm-tip-ev { fill: var(--ad-accent, #c45120); }
.dm-gutter .dm-tip-hot { fill: var(--ad-accent, #c45120); }
.dm-gutter .ad-edge path {
  transition: stroke-width .14s ease, opacity .14s ease, stroke .14s ease;
}
.dm-gutter .ad-edge.solid path { stroke: var(--ad-blue, #236da8); stroke-width: 1.5; opacity: .78; }
.dm-gutter .ad-edge.event path { stroke: var(--ad-accent, #c45120); stroke-width: 1.5; opacity: .82; }
.dm-gutter .ad-edge.dim path { opacity: .16; }
.dm-gutter .ad-edge.hot path { stroke: var(--ad-accent, #c45120); stroke-width: 2.4; opacity: 1; }

.dm-core-box {
  display: flex; flex-direction: column; gap: 9px; flex: 1;
  border: 1.5px solid color-mix(in srgb, var(--ad-blue, #236da8) 42%, var(--ad-line, var(--line-c)));
  border-radius: 9px;
  background: var(--ad-wash, var(--bg-inset));
  padding: 10px;
}
.dm-core-box.color-hit {
  border-color: var(--tone, var(--ad-blue, #236da8));
  box-shadow: 0 0 0 1.5px color-mix(in srgb, var(--tone, #236da8) 38%, transparent);
}

.dm-root-card {
  width: 100%; box-sizing: border-box;
  border: 1px solid var(--ad-line, var(--line-c));
  border-left: 4px solid var(--tone, var(--ad-blue, #236da8));
  border-radius: 7px;
  background: var(--ad-paper, var(--bg-card));
  color: var(--ad-ink, var(--tx-2));
  padding: 7px 10px; text-align: left; cursor: pointer;
  transition: border-color .14s ease, box-shadow .14s ease, opacity .14s ease;
}
.dm-root-card.dim { opacity: .45; }
.dm-root-card:hover, .dm-root-card.hot {
  opacity: 1; border-color: var(--ad-blue, #236da8);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--ad-blue, #236da8) 32%, transparent);
}
.dm-root-card.color-hit {
  border-color: var(--tone, var(--ad-blue, #236da8));
  background: color-mix(in srgb, var(--tone, #236da8) 10%, var(--ad-paper, #fff));
}
.dm-root-top { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.dm-root-top b { font-size: 13.5px; }
.dm-root-desc { margin-top: 3px; font-size: 11.5px; }
.dm-kind-badge {
  font-size: 10px; font-weight: 600; padding: 1px 6px; border-radius: 4px; white-space: nowrap;
}
.dm-kind-badge.root {
  background: color-mix(in srgb, var(--ad-blue, #236da8) 16%, transparent);
  color: var(--ad-blue, var(--info));
}
.dm-kind-badge.entity {
  background: color-mix(in srgb, #40a473 16%, transparent);
  color: #40a473;
}
.dm-kind-badge.value {
  background: color-mix(in srgb, #8b5cf6 16%, transparent);
  color: #8b5cf6;
}
.dm-id-chip {
  font-size: 10.5px; color: var(--ad-dim, var(--tx-7));
  padding: 0 5px; border-radius: 4px;
  border: 1px solid var(--ad-line, var(--line-e));
}

.dm-core-section {
  display: flex; flex-direction: column; gap: 5px;
  padding-top: 7px; border-top: 1px dashed var(--ad-line, var(--line-e));
}
.dm-sec-label {
  font-size: 11px; font-weight: 600; color: var(--ad-dim, var(--tx-7));
}
.dm-sec-inline-label {
  font-size: 11px; font-weight: 600; color: var(--ad-dim, var(--tx-7)); flex: 0 0 auto;
}

.dm-sm-list { display: flex; flex-wrap: wrap; gap: 5px; }
.dm-sm-pill {
  display: inline-flex; align-items: center; gap: 4px; flex-wrap: wrap;
  border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 6px;
  background: var(--ad-paper, var(--bg-card));
  color: var(--ad-ink, var(--tx-2));
  padding: 3px 7px; font-size: 11px; cursor: pointer;
  transition: border-color .14s ease, background .14s ease, opacity .14s ease;
}
.dm-sm-pill.dim { opacity: .36; }
.dm-sm-pill:hover, .dm-sm-pill.hot {
  opacity: 1;
  border-color: var(--ad-accent, #c45120);
  background: color-mix(in srgb, var(--ad-accent, #c45120) 11%, var(--ad-paper, #fff));
}
.dm-st-node {
  font-weight: 600; padding: 0 4px; border-radius: 4px;
  background: color-mix(in srgb, var(--ad-ink, #232a35) 7%, transparent);
}
.dm-st-node.to {
  background: color-mix(in srgb, #40a473 16%, transparent);
  color: #40a473;
}
.dm-st-arrow { font-size: 10.5px; color: var(--ad-blue, var(--info)); }
.dm-life-steps { display: flex; align-items: center; flex-wrap: wrap; gap: 5px; font-size: 11.5px; }
.dm-st-sep { color: var(--ad-dim, var(--tx-7)); }

.dm-inv-list { display: flex; flex-direction: column; gap: 4px; }
.dm-inv-item {
  display: flex; align-items: flex-start; gap: 6px; width: 100%; box-sizing: border-box;
  border: 1px solid transparent; border-radius: 6px;
  background: var(--ad-paper, var(--bg-card));
  color: var(--ad-ink, var(--tx-2));
  padding: 4px 7px; font-size: 11.5px; text-align: left; cursor: pointer;
  transition: border-color .14s ease, background .14s ease, opacity .14s ease;
}
.dm-inv-item.dim { opacity: .36; }
.dm-inv-item:hover, .dm-inv-item.hot {
  opacity: 1;
  border-color: var(--ad-accent, #c45120);
  background: color-mix(in srgb, var(--ad-accent, #c45120) 10%, var(--ad-paper, #fff));
}
.dm-inv-mark { color: #40a473; font-weight: 700; flex: 0 0 auto; }
.dm-inv-text { flex: 1; line-height: 1.35; }
.dm-inv-rid {
  font-size: 10px; color: var(--ad-dim, var(--tx-7));
  padding: 0 4px; border-radius: 4px;
  background: var(--ad-wash, var(--bg-inset)); flex: 0 0 auto;
}
.dm-process-fallback { font-size: 11.5px; line-height: 1.45; }

/* 两段式 AD：上游漂移提示条 + PBC 阶段二就绪/进度卡片（#IL5UIB） */
.pbc-drift-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  border: 1px solid color-mix(in srgb, var(--warn, #d97706) 48%, var(--ad-line, var(--line-e)));
  background: color-mix(in srgb, var(--warn, #d97706) 10%, var(--ad-paper, var(--bg-card)));
  border-radius: 9px;
  padding: 8px 12px;
  margin-bottom: 8px;
}
.pbc-drift-main {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  flex: 1;
  min-width: 240px;
}
.pbc-stage2-card {
  border: 1px solid color-mix(in srgb, var(--ad-blue, #236da8) 32%, var(--ad-line, var(--line-e)));
  background: var(--ad-wash, var(--bg-inset));
  border-radius: 10px;
  padding: 10px 12px;
  margin-bottom: 10px;
}
.pbc-stage2-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}
.pbc-macro-summary {
  margin-top: 8px;
  padding: 8px 10px;
  border-radius: 8px;
  border: 1px solid var(--ad-line, var(--line-e));
  background: var(--ad-paper, var(--bg-card));
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.pbc-macro-summary-head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.pbc-macro-summary-text {
  color: var(--ad-ink, var(--tx-2));
  line-height: 1.5;
}
.pbc-macro-summary-ctxs {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
  margin-top: 2px;
}
.pbc-macro-ctx-chip {
  display: inline-flex;
  align-items: center;
  padding: 1px 7px;
  border-radius: 4px;
  font-size: 10.5px;
  border: 1px solid var(--ad-line, var(--line-e));
  background: var(--ad-wash, var(--bg-inset));
  color: var(--ad-ink, var(--tx-3));
}
.pbc-stage2-inputs {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px dashed var(--ad-line, var(--line-e));
}
.pbc-input-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 7px;
  border-radius: 999px;
  border: 1px solid var(--ad-line, var(--line-e));
  background: var(--ad-paper, var(--bg-card));
}
.pbc-skip-prd {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  cursor: pointer;
}
.pbc-stage2-progress {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 8px;
}
.pbc-stage-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 11px;
  padding: 3px 8px;
  border-radius: 999px;
  border: 1px solid var(--ad-line, var(--line-e));
  background: var(--ad-paper, var(--bg-card));
  color: var(--ad-dim, var(--tx-7));
}
.pbc-stage-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
}
.pbc-stage-pill.st-done {
  color: var(--ok, #16a34a);
  border-color: color-mix(in srgb, var(--ok, #16a34a) 40%, var(--ad-line, var(--line-e)));
}
.pbc-stage-pill.st-running {
  color: var(--ad-blue, var(--info, #236da8));
  border-color: color-mix(in srgb, var(--ad-blue, #236da8) 45%, var(--ad-line, var(--line-e)));
  font-weight: 600;
}
.pbc-stage-pill.st-failed {
  color: var(--err, #dc2626);
  border-color: color-mix(in srgb, var(--err, #dc2626) 45%, var(--ad-line, var(--line-e)));
  font-weight: 600;
}

.dm-obj-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(144px, 1fr));
  gap: 6px;
}
.dm-obj-card {
  display: flex; flex-direction: column; gap: 3px;
  border: 1px solid var(--ad-line, var(--line-c));
  border-left: 3.5px solid var(--tone, var(--ad-line, var(--line-c)));
  border-radius: 6px;
  background: var(--ad-paper, var(--bg-card));
  color: var(--ad-ink, var(--tx-2));
  padding: 6px 8px; text-align: left; cursor: pointer;
  transition: border-color .14s ease, background .14s ease, box-shadow .14s ease, opacity .14s ease;
}
.dm-obj-card.kind-value { border-style: dashed; border-left-style: solid; }
.dm-obj-card.dim { opacity: .36; }
.dm-obj-card:hover, .dm-obj-card.hot {
  opacity: 1; border-color: var(--ad-blue, #236da8);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--ad-blue, #236da8) 32%, transparent);
}
.dm-obj-card.color-hit {
  opacity: 1;
  border-color: var(--tone);
  background: color-mix(in srgb, var(--tone) 12%, var(--ad-paper, #fff));
  box-shadow: 0 0 0 1.5px color-mix(in srgb, var(--tone) 42%, transparent);
}
.dm-obj-top { display: flex; align-items: center; justify-content: space-between; gap: 4px; flex-wrap: wrap; }
.dm-obj-top b { font-size: 12px; }
.dm-obj-meta { display: flex; align-items: center; justify-content: space-between; gap: 4px; font-size: 10.5px; }
.dm-obj-color { color: var(--tone); font-weight: 600; }
.dm-obj-resp { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.dm-obj-fcount { flex: 0 0 auto; }

.dm-svc-strip {
  flex-direction: row; align-items: center; flex-wrap: wrap; gap: 5px;
}
.dm-svc-chip {
  border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 999px;
  background: var(--ad-paper, var(--bg-card));
  color: var(--ad-ink, var(--tx-2));
  padding: 2px 8px; font-size: 11px; cursor: pointer;
  transition: border-color .14s ease, background .14s ease, opacity .14s ease;
}
.dm-svc-chip.dim { opacity: .36; }
.dm-svc-chip:hover, .dm-svc-chip.hot {
  opacity: 1;
  border-color: var(--ad-accent, #c45120);
  background: color-mix(in srgb, var(--ad-accent, #c45120) 11%, var(--ad-paper, #fff));
}

.dm-ref-strip {
  gap: 5px;
}
.dm-ref-strip.focus {
  border-radius: 6px; padding: 6px 8px;
  background: color-mix(in srgb, var(--ad-blue, #236da8) 10%, var(--ad-paper, #fff));
  border: 1px dashed var(--ad-blue, #236da8);
}
.dm-ref-list { display: flex; flex-wrap: wrap; gap: 6px; }
.dm-ref-chip {
  display: inline-flex; align-items: center; gap: 4px;
  padding: 2px 7px; border-radius: 6px; font-size: 11px;
  border: 1px dashed color-mix(in srgb, var(--ad-blue, #236da8) 52%, var(--ad-line, var(--line-c)));
  background: var(--ad-paper, var(--bg-card));
  color: var(--ad-ink, var(--tx-2));
}
.dm-ref-svg { flex: 0 0 auto; overflow: visible; }
.dm-ref-svg .dm-tip-ref { fill: var(--ad-blue, #236da8); }
.dm-ref-svg .ad-edge.dashed path { stroke: var(--ad-blue, #236da8); stroke-width: 1.5; }
.dm-ref-arrow-txt { color: var(--ad-blue, #236da8); }

.dm-agg-foot {
  display: flex; align-items: center; gap: 7px;
  padding: 6px 14px; min-height: 28px;
  border-top: 1px solid var(--ad-line, var(--line-e));
  background: color-mix(in srgb, var(--ad-wash, var(--bg-inset)) 72%, var(--ad-paper, #fff));
  font-size: 11.5px; color: var(--ad-ink, var(--tx-2));
  transition: background .14s ease;
}
.dm-agg-foot.hot {
  background: color-mix(in srgb, var(--ad-accent, #c45120) 10%, var(--ad-paper, #fff));
  color: var(--ad-ink, var(--tx-2)); font-weight: 500;
}
.dm-foot-dot {
  width: 7px; height: 7px; border-radius: 50%; flex: 0 0 auto;
  background: var(--ad-accent, #c45120);
}

.dm-story-section {
  background: color-mix(in srgb, var(--ad-blue, #236da8) 6%, var(--ad-paper, #fff));
  border: 1px solid color-mix(in srgb, var(--ad-blue, #236da8) 28%, var(--ad-line, var(--line-e)));
  border-radius: 8px; padding: 10px !important; margin-bottom: 10px;
}
.dm-story-badge {
  display: inline-block; font-size: 11px; font-weight: 700;
  padding: 2px 8px; border-radius: 999px; margin-bottom: 5px;
  background: color-mix(in srgb, var(--ad-accent, #c45120) 14%, var(--ad-paper, #fff));
  color: var(--ad-accent, #c45120);
}
.dm-story-explain { margin: 0 0 8px; line-height: 1.5; }
.dm-story-flow { display: flex; flex-direction: column; gap: 6px; }
.dm-story-row {
  border-top: 1px dashed var(--ad-line, var(--line-e)); padding-top: 5px;
  display: flex; flex-direction: column; gap: 2px;
}
.dm-story-rules {
  margin-top: 7px; padding-top: 6px; border-top: 1px dashed var(--ad-line, var(--line-e));
  display: flex; flex-direction: column; gap: 4px;
}
.dm-story-rule-item { line-height: 1.45; }
.dm-story-concept {
  margin-top: 7px; padding-top: 6px; border-top: 1px dashed var(--ad-line, var(--line-e));
}

.ad-edge-legend { margin-top: 6px; color: var(--ad-dim, var(--tx-7)); }
.er-relations { border: 1px solid var(--ad-line, var(--line-e)); border-radius: 10px; padding: 8px 12px; background: var(--ad-wash, var(--bg-inset)); margin-top: 10px; }
.er-relations summary { cursor: pointer; }
.er-legend-note { display: inline-flex; align-items: center; gap: 6px; }
.er-leg-line { display: inline-block; width: 18px; height: 0; border-top: 2px solid var(--ad-blue, #236da8); vertical-align: middle; }
.er-leg-line.dash { border-top-style: dashed; border-top-color: var(--purple, #7c3aed); margin-left: 4px; }
.er-rel-row { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; padding: 4px 6px; border-top: 1px dashed var(--ad-line, var(--line-a)); border-radius: 6px; font-size: 12px; transition: background .15s ease; }
.er-rel-row:first-of-type { border-top: 0; }
.er-rel-row:hover, .er-rel-row.hot { background: color-mix(in srgb, var(--ad-blue, #236da8) 10%, var(--ad-paper, #fff)); }
.er-card-chip {
  background: color-mix(in srgb, var(--ad-blue, #236da8) 14%, var(--ad-paper, #fff));
  color: var(--ad-blue, var(--info));
  border: 1px solid color-mix(in srgb, var(--ad-blue, #236da8) 38%, transparent);
  font-weight: 700;
}
.er-focus-bar {
  display: flex; align-items: center; flex-wrap: wrap; gap: 8px;
  padding: 6px 10px; margin-bottom: 8px;
  border: 1px solid color-mix(in srgb, var(--ad-accent, #c45120) 42%, var(--ad-line, var(--line-e)));
  border-radius: 8px;
  background: color-mix(in srgb, var(--ad-accent, #c45120) 8%, var(--ad-paper, var(--bg-card)));
}
.er-focus-dot {
  width: 7px; height: 7px; border-radius: 50%;
  background: var(--ad-accent, #c45120); flex: 0 0 auto;
}
.er-board {
  position: relative;
  border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 10px;
  background: radial-gradient(var(--ad-canvas-dot, #e1e6ee) .75px, transparent 1px) 0 0 / 16px 16px,
    var(--ad-wash, var(--bg-inset));
  padding: 52px 92px 60px 92px;
  overflow-x: auto;
}
.er-overlay { position: absolute; left: 0; top: 0; pointer-events: none; overflow: visible; z-index: 3; color: var(--ad-blue, #236da8); }
.er-overlay-edge { pointer-events: visiblePainted; cursor: pointer; transition: opacity .16s ease; opacity: 0.86; }
.er-overlay-edge.dim { opacity: 0.16; }
.er-overlay-edge.hot, .er-overlay-edge:hover { opacity: 1; color: var(--ad-accent, #c45120); }
.er-overlay-edge .er-halo { stroke: var(--ad-wash, #f8fafc); stroke-width: 6; stroke-linecap: round; stroke-linejoin: round; opacity: .9; pointer-events: none; }
.er-overlay-edge.dim .er-halo { opacity: .35; }
.er-overlay-edge .er-hit { pointer-events: stroke; stroke: transparent; stroke-width: 14; }
.er-overlay-edge .er-line { stroke: var(--ad-blue, #236da8); stroke-width: 1.75; stroke-linecap: round; stroke-linejoin: round; transition: stroke .15s ease, stroke-width .15s ease; }
.er-overlay-edge.self .er-line { stroke: var(--ad-event, #5b8fc4); }
.er-overlay-edge.logical { color: var(--purple, #7c3aed); }
.er-overlay-edge.logical .er-line { stroke: var(--purple, #7c3aed); }
.er-overlay-edge.hot .er-line, .er-overlay-edge:hover .er-line { stroke: var(--ad-accent, #c45120); stroke-width: 2.5; }
.er-pulse { pointer-events: none; fill: var(--ad-accent, #c45120); filter: drop-shadow(0 0 3px currentColor); }
.er-badge-bg {
  fill: var(--ad-paper, #fff);
  stroke: currentColor;
  stroke-width: 1.35;
}
.er-overlay-edge.hot .er-badge-bg, .er-overlay-edge:hover .er-badge-bg {
  fill: var(--ad-soft, #fff1e8);
  stroke-width: 1.6;
}
.er-badge-tx {
  font-size: 10px; font-weight: 700; fill: currentColor;
  font-family: "SF Mono", Menlo, monospace; pointer-events: none;
}
.er-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(234px, 1fr));
  gap: 54px 112px;
  align-items: start;
  position: relative;
  z-index: 1;
}
.er-group {
  border: 1px solid var(--ad-line, var(--line-e)); border-radius: 10px; background: var(--ad-paper, var(--bg-card));
  padding: 10px 10px 12px; min-width: 0; box-sizing: border-box;
  box-shadow: var(--ad-shadow-sm, 0 1px 3px rgba(15, 23, 42, .05));
}
.er-group-title {
  display: flex; justify-content: space-between; align-items: center; gap: 8px; width: 100%;
  border: 0; background: transparent; color: var(--ad-blue, var(--info)); cursor: pointer; padding: 3px 4px;
  text-align: left;
}
.er-group-title strong { font-size: 12.5px; }
.er-group-title small { color: var(--ad-dim, var(--tx-7)); white-space: nowrap; }
.er-table {
  display: block; width: 100%; box-sizing: border-box; text-align: left; margin-top: 44px;
  border: 1px solid color-mix(in srgb, var(--ad-blue, var(--line-c)) 65%, var(--ad-line, var(--line-c)));
  border-radius: 7px;
  background: var(--ad-paper, var(--bg-card)); color: var(--ad-ink, var(--tx-2)); padding: 0; cursor: pointer;
  overflow: hidden; box-shadow: var(--ad-shadow-sm, none);
  transition: border-color .15s ease, box-shadow .15s ease, opacity .16s ease;
}
.er-table.first { margin-top: 12px; }
.er-table.dim { opacity: 0.48; }
.er-table:hover, .er-table.hot {
  border-color: var(--ad-accent, #c45120);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--ad-accent, #c45120) 45%, transparent),
    0 4px 14px color-mix(in srgb, var(--ad-accent, #c45120) 20%, transparent);
}
.er-table.rel-hot {
  border-color: var(--ad-blue, #236da8);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--ad-blue, #236da8) 40%, transparent),
    0 3px 10px color-mix(in srgb, var(--ad-blue, #236da8) 16%, transparent);
}
.er-table-h {
  display: flex; justify-content: space-between; align-items: flex-start; gap: 8px;
  padding: 7px 9px 6px;
  background: var(--ad-ice, var(--bg-inset));
  color: var(--ad-blue, var(--info));
}
.er-table-title { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.er-table-cn {
  font-size: 13px; font-weight: 700; line-height: 1.25;
  color: var(--ad-ink, var(--tx-2)); overflow-wrap: anywhere;
}
.er-table-en {
  font-size: 11px; line-height: 1.25; color: var(--ad-blue, var(--info));
  overflow-wrap: anywhere; opacity: .92;
}
.er-table-en.primary { font-size: 12.5px; font-weight: 700; opacity: 1; }
.er-table-id { font-size: 10px; color: var(--ad-dim, var(--tx-7)); flex: 0 0 auto; padding-top: 2px; }
.er-key-strip {
  display: flex; flex-wrap: wrap; gap: 5px 8px; padding: 5px 9px 4px;
  border-top: 1px solid var(--ad-line, var(--line-e)); font-size: 10.5px; color: var(--ad-ink, var(--tx-3));
}
.er-key-chip {
  display: inline-flex; align-items: center; gap: 4px;
  padding: 1px 4px; border-radius: 4px; transition: background .14s ease, color .14s ease;
}
.er-key-chip.hot {
  background: color-mix(in srgb, var(--ad-accent, #c45120) 18%, transparent);
  color: var(--ad-accent, #c45120); font-weight: 600;
}
.er-table-foot {
  display: flex; justify-content: space-between; align-items: center; gap: 6px;
  padding: 4px 9px 6px; border-top: 1px dashed var(--ad-line, var(--line-e));
  font-size: 10.5px; color: var(--ad-dim, var(--tx-7));
}
.er-detail-cue {
  border: 0; background: transparent; padding: 1px 4px; margin: -1px -4px;
  border-radius: 4px; cursor: pointer; font-size: 10.5px;
  color: var(--ad-blue, #236da8); font-weight: 600; white-space: nowrap;
}
.er-detail-cue:hover, .er-table.hot .er-detail-cue {
  color: var(--ad-accent, #c45120);
  background: color-mix(in srgb, var(--ad-accent, #c45120) 10%, transparent);
}
.er-col {
  display: flex; justify-content: space-between; align-items: center; gap: 8px;
  padding: 2px 9px; font-size: 11px; line-height: 19px; color: var(--ad-ink, var(--tx-4));
  border-top: 1px solid var(--ad-line, var(--line-e)); min-width: 0;
}
.er-col.hot {
  background: color-mix(in srgb, var(--ad-accent, #c45120) 12%, transparent);
  color: var(--ad-ink, var(--tx-2));
}
.er-col-name { display: inline-flex; align-items: center; gap: 4px; min-width: 0; overflow-wrap: anywhere; }
.er-col-type { flex: 0 0 auto; color: var(--ad-dim, var(--tx-6)); font-size: 10.5px; }
.er-col-tag {
  font-style: normal; font-size: 9px; font-weight: 700; line-height: 1;
  padding: 2px 4px; border-radius: 3px; white-space: nowrap;
}
.er-col-tag.pk { background: color-mix(in srgb, var(--ok, #16a34a) 16%, transparent); color: var(--ok, #15803d); }
.er-col-tag.fk { background: color-mix(in srgb, var(--ad-blue, #236da8) 16%, transparent); color: var(--ad-blue, #236da8); }
.er-table > .small.muted { padding: 4px 9px; overflow-wrap: anywhere; word-break: break-word; line-height: 1.4; }
/* 主从分栏目录与详情（#IL6RAQ / #IL6X80）：
   1. 禁止使用 .ad-detail / .ad-field / .ad-box / .ad-drawer 等 ad-* 类名：
      主流广告拦截器默认 EasyList 规则含 ##.ad-detail、##.ad-field 等全局元素隐藏规则，
      会对非本机地址注入 display: none !important 导致右侧详情纯白空白；统一改用 arch-* 前缀隔离。
   2. 约束在单视口高度内并双栏独立滚动，避免长接口/事件清单撑高容器导致右侧详情滚出视口上方。 */
.arch-catalog {
  display: flex;
  align-items: stretch;
  max-height: clamp(460px, calc(100vh - 220px), 740px);
  min-height: 420px;
  border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 10px;
  overflow: hidden;
  background: var(--ad-paper, var(--bg-card));
}
.arch-directory {
  flex: 0 0 284px;
  width: 284px;
  min-width: 0;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  background: var(--ad-wash, var(--bg-inset));
  padding: 10px;
  border-right: 1px solid var(--ad-line, var(--line-e));
}
.dir-search-wrap {
  position: sticky;
  top: 0;
  z-index: 2;
  background: var(--ad-wash, var(--bg-inset));
  padding-bottom: 8px;
  margin-bottom: 4px;
  display: flex;
  align-items: center;
}
.dir-search-input {
  width: 100%;
  padding-right: 24px;
  font-size: 11.5px;
}
.dir-search-clear {
  position: absolute;
  right: 5px;
  top: 50%;
  transform: translateY(calc(-50% - 4px));
  border: 0;
  background: transparent;
  color: var(--ad-dim, var(--tx-7));
  cursor: pointer;
  font-size: 14px;
  line-height: 1;
  padding: 2px 4px;
}
.dir-search-clear:hover { color: var(--ad-ink, var(--tx-2)); }
.dir-group { margin-bottom: 10px; }
.dir-group strong { display: block; padding: 5px 6px; font-size: 12.5px; color: var(--ad-ink, var(--tx-2)); }
.dir-group-head { display: flex !important; align-items: center; justify-content: space-between; gap: 6px; }
.dir-item {
  display: flex;
  flex-direction: column;
  gap: 2px;
  width: 100%;
  text-align: left;
  border: 1px solid transparent;
  background: transparent;
  padding: 7px 9px;
  margin-bottom: 2px;
  border-radius: 7px;
  cursor: pointer;
  font-size: 12.5px;
  color: var(--ad-ink, var(--tx-2));
  overflow-wrap: anywhere;
  transition: background .14s ease, border-color .14s ease, color .14s ease;
}
.dir-item:hover {
  background: color-mix(in srgb, var(--ad-accent, #c45120) 7%, var(--ad-paper, var(--bg-el)));
  color: var(--ad-ink, var(--tx-1));
}
.dir-item.on {
  background: var(--ad-soft, var(--bg-el));
  border-color: color-mix(in srgb, var(--ad-accent, #c45120) 35%, transparent);
  box-shadow: inset 3px 0 0 var(--ad-accent, #c45120);
  color: var(--ad-accent, #c45120);
}
.dir-item.on .dir-item-title { font-weight: 600; }
.dir-item-line {
  display: flex;
  align-items: baseline;
  gap: 6px;
  min-width: 0;
}
.dir-item-title { flex: 1; min-width: 0; line-height: 1.35; }
.dir-item-sub {
  font-size: 10.5px;
  color: var(--ad-dim, var(--tx-7));
  padding-left: 2px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.api-method-pill {
  font-style: normal;
  font-size: 10px;
  font-weight: 700;
  flex: 0 0 auto;
  min-width: 34px;
  letter-spacing: 0.02em;
}
.api-method-pill.m-get { color: var(--ad-blue, var(--info)); }
.api-method-pill.m-post { color: var(--ok, #16a34a); }
.api-method-pill.m-put { color: var(--warn, #d97706); }
.api-method-pill.m-delete { color: var(--err, #dc2626); }
.api-method-pill.m-other { color: var(--ad-dim, var(--tx-7)); }
.api-method-badge {
  display: inline-flex;
  align-items: center;
  padding: 2px 7px;
  border-radius: 5px;
  font-size: 11px;
  font-weight: 700;
  border: 1px solid var(--ad-line, var(--line-e));
  background: var(--ad-wash, var(--bg-inset));
}
.api-method-badge.m-get {
  color: var(--ad-blue, var(--info));
  background: color-mix(in srgb, var(--ad-blue, #236da8) 12%, var(--ad-paper, #fff));
  border-color: color-mix(in srgb, var(--ad-blue, #236da8) 34%, transparent);
}
.api-method-badge.m-post {
  color: var(--ok, #16a34a);
  background: color-mix(in srgb, var(--ok, #16a34a) 12%, var(--ad-paper, #fff));
  border-color: color-mix(in srgb, var(--ok, #16a34a) 34%, transparent);
}
.api-method-badge.m-put {
  color: var(--warn, #d97706);
  background: color-mix(in srgb, var(--warn, #d97706) 12%, var(--ad-paper, #fff));
  border-color: color-mix(in srgb, var(--warn, #d97706) 34%, transparent);
}
.api-method-badge.m-delete {
  color: var(--err, #dc2626);
  background: color-mix(in srgb, var(--err, #dc2626) 12%, var(--ad-paper, #fff));
  border-color: color-mix(in srgb, var(--err, #dc2626) 34%, transparent);
}
.arch-detail {
  display: block;
  flex: 1 1 0%;
  min-width: 0;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  padding: 20px 24px;
  font-size: 13.5px;
  background: var(--ad-paper, var(--bg-card));
}
.arch-detail-head {
  padding-bottom: 12px;
  margin-bottom: 2px;
}
.arch-detail-title { font-size: 17px; color: var(--ad-ink, var(--tx-2)); line-height: 1.3; }
.arch-detail-endpoint {
  margin-top: 6px;
  display: inline-block;
  padding: 3px 9px;
  border-radius: 6px;
  font-size: 12px;
  color: var(--ad-blue, var(--info));
  background: var(--ad-wash, var(--bg-inset));
  border: 1px solid var(--ad-line, var(--line-e));
  overflow-wrap: anywhere;
}
.arch-field-row {
  display: grid; grid-template-columns: 140px minmax(0, 1fr); gap: 10px;
  padding: 10px 0; border-top: 1px solid var(--ad-line, var(--line-e)); font-size: 13px; white-space: pre-wrap; align-items: baseline;
  overflow-wrap: anywhere;
}
.arch-field-row small { font-size: 12px; color: var(--ad-dim, var(--tx-7)); }
.contract-governance {
  margin-top: 14px; padding: 12px 14px; border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 8px; background: var(--ad-wash, var(--bg-inset)); font-size: 12.5px;
}
.arch-box { border: 1px solid var(--ad-line, var(--line-e)); border-radius: 10px; padding: 11px 13px; background: var(--ad-wash, var(--bg-inset)); }
.arch-box-h { font-size: 12px; color: var(--ad-dim, var(--tx-6)); margin-bottom: 6px; font-weight: 600; }
.seq-participants { display: flex; flex-wrap: wrap; gap: 6px; margin-bottom: 6px; }
.seq-part {
  padding: 3px 9px; border: 1px solid var(--ad-line, var(--line-c)); border-radius: 6px;
  background: var(--ad-paper, var(--bg-card)); font-size: 12px;
}
.seq-row {
  display: flex; flex-wrap: wrap; align-items: center; gap: 7px;
  padding: 4px 0; border-top: 1px dashed var(--ad-line, var(--line-a));
}
.seq-arrow { color: var(--ad-blue, var(--info)); font-size: 11px; }
.seq-arrow.async { color: var(--ad-accent, #c45120); }
.ad-check-row {
  display: flex; flex-wrap: wrap; align-items: center; gap: 8px; width: 100%;
  text-align: left; border: 0; border-top: 1px solid var(--ad-line, var(--line-e));
  background: transparent; padding: 10px 4px; cursor: pointer; color: var(--ad-ink, var(--tx-2)); font-size: 12.5px;
}
.ad-check-row:disabled { cursor: default; }
.ad-check-row:hover:not(:disabled) { background: var(--ad-wash, var(--bg-inset)); }
.trace-item { padding: 4px 6px; border-top: 1px dashed var(--ad-line, var(--line-a)); }
/* 抽屉层级压过画布、菜单与 toast：mask 900，抽屉 901。 */
.arch-drawer-mask {
  position: fixed; inset: 0; background: var(--mask, rgba(0, 0, 0, 0.35));
  z-index: 900; display: flex; justify-content: flex-end;
  backdrop-filter: blur(2px);
}
.arch-drawer {
  width: min(560px, 94vw); height: 100%; overflow: auto;
  background: var(--ad-paper, var(--bg-modal, var(--bg-card))); border-left: 1px solid var(--ad-line, var(--line-i, var(--line-c)));
  padding: 20px 22px 36px; box-shadow: -12px 0 32px rgba(19, 35, 58, .16);
  z-index: 901; color: var(--ad-ink, var(--tx-2));
}
.drawer-section { padding: 12px 0; border-top: 1px solid var(--ad-line, var(--line-e)); }
.drawer-section h5 { margin: 0 0 6px; font-size: 13px; color: var(--ad-ink, var(--tx-2)); }
.drawer-section p { margin: 0 0 6px; line-height: 1.65; }
.arch-fields { display: flex; flex-direction: column; gap: 8px; max-height: 60vh; overflow: auto; }
.arch-field { display: grid; grid-template-columns: 150px minmax(0, 1fr); gap: 8px; align-items: start; }
.arch-field-block { border-top: 1px dashed var(--ad-line, var(--line-a)); padding-top: 8px; }
.col-row { display: flex; flex-wrap: wrap; align-items: center; gap: 5px; padding: 3px 0; }
.col-row .ad-input { width: auto; flex: 1 1 110px; min-width: 0; }
.ad-select, .ad-input {
  background: var(--ad-paper, var(--bg-btn, var(--bg-card))); border: 1px solid var(--ad-line, var(--line-h, var(--line-c)));
  border-radius: 6px; color: var(--ad-ink, var(--tx-2)); font-size: 12px; padding: 5px 8px; min-width: 0;
}
.ad-textarea { min-height: 64px; font-family: "SF Mono", Menlo, monospace; width: 100%; }
.ad-pre {
  margin: 4px 0 0; max-height: 180px; overflow: auto; background: var(--ad-wash, var(--bg-code, var(--bg-inset)));
  border: 1px solid var(--ad-line, var(--line-f, var(--line-e))); border-radius: 6px; padding: 8px 10px;
  font-family: "SF Mono", Menlo, monospace; font-size: 11px; color: var(--ad-ink, var(--tx-4));
  white-space: pre-wrap;
}
@media (max-width: 1180px) {
  .arch-directory { flex: 0 0 232px; width: 232px; }
  .arch-detail { padding: 16px 18px; }
  .arch-field-row { grid-template-columns: 118px minmax(0, 1fr); }
}
@media (max-width: 820px) {
  .arch-catalog { flex-direction: column; max-height: none; min-height: 0; }
  .arch-directory { flex: 0 0 auto; width: 100%; max-height: 220px; border-right: 0; border-bottom: 1px solid var(--ad-line, var(--line-e)); }
  .arch-detail { flex: 1 1 auto; overflow-y: visible; padding: 14px; }
  .arch-field { grid-template-columns: 1fr; }
  .arch-field-row { grid-template-columns: 1fr; gap: 3px; }
  .arch-drawer { width: 100vw; max-width: 100vw; border-left: 0; padding: 14px; }
  .er-board { overflow-x: auto; }
  .ad-pbc-tabs { gap: 16px; }
}
</style>

<style scoped>
.ad-candidate-note {
  border: 1px solid var(--ad-line, var(--line-warn2, var(--line-c)));
  background: var(--ad-wash, var(--bg-warn-soft2, var(--bg-inset)));
  color: var(--ad-dim, var(--warn-2, var(--tx-4)));
  border-radius: 6px;
  padding: 4px 9px;
  margin-bottom: 6px;
  font-size: 11.5px;
}
.pbc-ad-loading {
  border: 1px solid var(--ad-line, var(--line-e));
  background: var(--ad-wash, var(--bg-inset));
  border-radius: 10px;
  padding: 14px 16px;
  margin: 6px 0 10px;
}
.pbc-ad-loading-head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 12px;
  color: var(--ad-dim, var(--tx-7));
}
.pbc-ad-skel-tabs {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  padding-bottom: 10px;
  margin-bottom: 12px;
  border-bottom: 1px solid var(--ad-line, var(--line-e));
}
.pbc-ad-skel-pill,
.pbc-ad-skel-line,
.pbc-ad-skel-title {
  display: block;
  border-radius: 6px;
  background: color-mix(in srgb, var(--ad-ink, #647082) 10%, var(--ad-paper, var(--bg-card)));
  animation: pbc-ad-skel-pulse 1.4s ease-in-out infinite;
}
.pbc-ad-skel-pill { width: 66px; height: 18px; }
.pbc-ad-skel-grid {
  display: grid;
  grid-template-columns: 220px minmax(0, 1fr);
  gap: 14px;
}
.pbc-ad-skel-col,
.pbc-ad-skel-main {
  display: flex;
  flex-direction: column;
  gap: 9px;
}
.pbc-ad-skel-title { width: 42%; height: 18px; }
.pbc-ad-skel-line { width: 100%; height: 13px; }
.pbc-ad-skel-col .pbc-ad-skel-line:nth-child(even) { width: 82%; }
.pbc-ad-skel-main .pbc-ad-skel-line:nth-child(odd) { width: 86%; }
@keyframes pbc-ad-skel-pulse {
  0%, 100% { opacity: 0.52; }
  50% { opacity: 0.92; }
}
@media (max-width: 820px) {
  .pbc-ad-skel-grid { grid-template-columns: 1fr; }
}
.pbc-run-recovering {
  border: 1px solid color-mix(in srgb, var(--ad-blue, #236da8) 32%, var(--ad-line, var(--line-e)));
  background: color-mix(in srgb, var(--ad-blue, #236da8) 7%, var(--ad-paper, var(--bg-card)));
  color: var(--ad-ink, var(--tx-2));
  border-radius: 6px;
  padding: 6px 10px;
}
.pbc-run-recovering-details {
  margin-top: 4px;
}
.pbc-run-recovering-details summary {
  cursor: pointer;
  font-size: 11px;
}
.pbc-run-recovering-details > div {
  margin-top: 4px;
  font-size: 11px;
  line-height: 1.5;
  overflow-wrap: anywhere;
}
.arch-md-drawer {
  width: min(860px, 95vw);
  display: flex;
  flex-direction: column;
  gap: 10px;
  overflow: hidden;
  padding: 18px 20px 20px;
}
.arch-md-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding-bottom: 10px;
  border-bottom: 1px solid var(--ad-line, var(--line-e));
}
.arch-md-title {
  margin: 2px 0 0;
  font-size: 15px;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  color: var(--ad-ink, var(--tx-2));
}
.arch-md-meta {
  margin-top: 3px;
}
.arch-md-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: 0 0 auto;
}
.arch-md-loading,
.arch-md-empty {
  border: 1px dashed var(--ad-line, var(--line-e));
  background: var(--ad-wash, var(--bg-inset));
  color: var(--ad-dim, var(--tx-7));
  border-radius: 8px;
  padding: 20px 16px;
  text-align: center;
}
.arch-md-pre {
  flex: 1 1 0%;
  min-height: 0;
  margin: 0;
  padding: 14px 16px;
  overflow: auto;
  border-radius: 8px;
  border: 1px solid var(--ad-line, var(--line-e));
  background: var(--ad-wash, var(--bg-code, var(--bg-inset)));
  color: var(--ad-ink, var(--tx-2));
  font-family: "SF Mono", Menlo, Consolas, monospace;
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-word;
  tab-size: 2;
}
.arch-gov-bar {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin: 6px 0 8px;
  padding: 8px 10px;
  border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 8px;
  background: var(--ad-wash, var(--bg-inset));
}
.arch-gov-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  align-items: center;
}
.arch-gov-reason {
  line-height: 1.45;
}
.arch-revoke-bar {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  align-items: center;
  padding-top: 6px;
  border-top: 1px dashed var(--ad-line, var(--line-e));
}
.arch-input {
  padding: 4px 8px;
  border-radius: 6px;
  border: 1px solid var(--ad-line, var(--line-e));
  background: var(--ad-paper, var(--bg-card));
  color: var(--ad-ink, var(--tx-2));
  font-size: 12px;
}
.arch-box {
  border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 8px;
  padding: 10px 12px;
  background: var(--ad-paper, var(--bg-card));
}
.arch-box-h {
  font-size: 12.5px;
  font-weight: 600;
  margin-bottom: 6px;
  color: var(--ad-ink, var(--tx-2));
}
.arch-eval-dim {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 5px;
}
.arch-bar {
  flex: 1;
  height: 8px;
  border-radius: 999px;
  background: var(--ad-wash, var(--bg-inset));
  overflow: hidden;
}
.arch-bar-fill {
  display: block;
  height: 100%;
  border-radius: 999px;
}
.arch-bar-fill.s-ok { background: var(--ok, #2ea043); }
.arch-bar-fill.s-warn { background: var(--warn, #d29922); }
.arch-bar-fill.s-gray { background: var(--tx-11, #7d8590); }
.arch-eval-row {
  padding: 8px;
  border-radius: 6px;
  border: 1px solid var(--ad-line, var(--line-e));
  margin-top: 6px;
  background: var(--ad-wash, var(--bg-inset));
}
.arch-eval-row.s-unjudged {
  border-color: color-mix(in srgb, var(--warn, #d29922) 55%, var(--ad-line, var(--line-e)));
}
.arch-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 12px;
}
.arch-table th,
.arch-table td {
  text-align: left;
  padding: 6px 8px;
  border-bottom: 1px solid var(--ad-line, var(--line-e));
  vertical-align: top;
}
</style>
