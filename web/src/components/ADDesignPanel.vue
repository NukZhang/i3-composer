<script setup>
// AD 设计工作台（Gitee #IL48ZS 阶段 P8）：接在方案 · AD 页里，不新开菜单。
//
// 十一个分区用页内 tab 分域（系统层 / PBC 下钻 / 概念 / 接口 / 事件 / 时序 / AT / 决策记录 /
// 评测 / 校验，外加分阶段设计与授权入口）。判定全部来自服务端：
//   - 取哪份契约、哪些块判不了、哪些问题拦哪道闸、四类高风险结论、追溯表，
//     都读 GET /api/artifacts/ad-design 的字段；
//   - 按钮能不能点读 actions 与 confirmBlocked，前端不自己判权限；
//   - 图源由纯函数（../adDesign.js）生成，用仓库已有的 mermaid 通道渲染。
//
// 编辑只回传被点的那一块（PBC / 聚合 / 表 / 接口 / 事件），保存走 action=update；
// 成功后重新拉全量，不做本地乐观更新。
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';
import { S, refresh, toast } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { isMermaidCode, renderMermaidSVG } from '../mermaidRender.js';
import { conceptTone, parseRelationKind } from '../adConceptGraph.js';
import {
  apiGroups,
  authorizationSummary,
  conceptColorText,
  conceptDiagram,
  coverageRows,
  diffRows,
  drawerPatch,
  erDiagram,
  eventGroups,
  gateSummary,
  grantRows,
  riskTable,
  runSummary,
  sequenceSource,
  severityText,
  sourceNote,
  stageProgress,
  systemDiagram,
  diagramNodeKey,
  traceTable,
  blockTargets,
  decisionCoverage,
  decisionImpact,
  decisionRows,
  evaluationDimensions,
  evaluationReviewForm,
  evaluationRows,
  evaluationSummary,
  evalCaseBlindText,
  evalCaseRows,
  evalRoundRows,
  evalRoundSummary,
  reviewSubmittable,
  tracebackDimensions,
  tracebackRows,
  tracebackSummary,
} from '../adDesign.js';

const props = defineProps({
  // 当前单元与项目：单元由方案页给出，项目用于分阶段设计运行。
  unit: { type: String, default: '' },
  project: { type: String, default: '' },
  // 是否处在阅读历史版本：阅读态不允许写（写落的是最新版，不是正在读的那一版）。
  readonly: { type: Boolean, default: false },
  // BRD 版本线（分阶段设计的输入快照）。
  brdVersions: { type: Array, default: () => [] },
  brdVersion: { type: String, default: '' },
});

// 十一个分区 + 分阶段设计入口。label 只回答「这一页看什么」，判定不在这里写。
const TABS = [
  { key: 'system', label: '系统层' },
  { key: 'pbc', label: 'PBC 下钻' },
  { key: 'concept', label: '概念模型' },
  { key: 'api', label: '接口' },
  { key: 'event', label: '事件' },
  { key: 'sequence', label: '时序' },
  { key: 'at', label: 'AT' },
  { key: 'decisions', label: '决策记录' },
  { key: 'evaluation', label: '评测' },
  { key: 'rounds', label: '三轮评测' },
  { key: 'traceback', label: '反查' },
  { key: 'check', label: '校验' },
  { key: 'design', label: '分阶段设计 / 授权' },
];

const tab = ref('system');
const view = ref(null);
const error = ref('');
const busy = ref(false);
const selectedPBC = ref('');
const apiSide = ref('northSouth');
const seqKind = ref('system');
const seqID = ref('');
const openGroups = ref({});

// 抽屉：编辑被点的那一块。drawer 为 null 时不显示。
const drawer = ref(null);
const drawerBusy = ref(false);
const drawerError = ref('');
// adJSON 是抽屉里「非标量字段」的编辑缓冲：数组 / 对象用 JSON 文本编辑，
// 提交时按 textarea 的内容解析回来；解析不了就当场说，不发请求。
const adJSON = ref({});

// 分阶段设计：运行列表、当前运行、差异。
const runs = ref([]);
const runsError = ref('');
const runID = ref('');
const diff = ref(null);
const diffError = ref('');
const brdPick = ref('');

// 评测（T11）：视图、评审表单与提交状态。分数与「能不能构建」全部读服务端，
// 这里只保存页面输入；evalError 单独放，取不到视图时也要说清是「判不了」。
const evalView = ref(null);
const evalError = ref('');
const evalForm = ref({ rows: [] });
const evalCaseID = ref('');
const evalNote = ref('');
const evalBusy = ref(false);
// 跨轮字段（T13）：这一评属于第几轮、是不是升级回归。留空就是 T11 的单轮写法。
const evalRound = ref('');
const evalRegressionOf = ref('');

// 三轮评测（T13）：案例登记、轮次表与登记表单。判定全部读服务端：
// 一个案例算不算盲测、是不是已用过、轮次表里的得分与返工次数都不在这里算。
const roundView = ref(null);
const roundError = ref('');
const roundBusy = ref(false);
const caseForm = ref({ id: '', name: '', kind: 'business_brd', source: '', brdVersion: '', brdText: '', assertions: '' });

// 构建后反查（T12）：矩阵、维度与闸结论全部读服务端，页面只保存案例与备注。
// tbError 单独放：取不到视图时页面要显示「判不了」，而不是一张空矩阵。
const tbView = ref(null);
const tbError = ref('');
const tbCaseID = ref('');
const tbNote = ref('');
const tbBusy = ref(false);

const source = computed(() => sourceNote(view.value));
const coverage = computed(() => coverageRows(view.value));
const actions = computed(() => (view.value && view.value.actions) || {});
const authInfo = computed(() => authorizationSummary(view.value));
const grants = computed(() => grantRows(view.value && view.value.grants));
// rollbackChoices 是可回退的历史 AD 版本（按版本去重，最新在前）：回退是「把某一历史
// 版本复制成新版本」，所以点的是版本号，不是某一条授权。
const rollbackChoices = computed(() => {
  const seen = new Map();
  for (const g of grants.value) {
    if (!g.adVersion || g.adVersion === '—') continue;
    if (!seen.has(g.adVersion)) seen.set(g.adVersion, g);
  }
  return [...seen.values()];
});
const gates = computed(() => gateSummary(view.value && view.value.validation));
const risks = computed(() => riskTable(view.value && view.value.at && view.value.at.risks));
// 决策记录分区（T10）：四类覆盖、记录本身、变化牵动的 AT 场景。
const decisions = computed(() => (view.value && view.value.decisions) || null);
const decRows = computed(() => decisionRows(decisions.value && decisions.value.items));
const decCov = computed(() => decisionCoverage(decisions.value));
const decImpact = computed(() => decisionImpact(decisions.value));
const decIssues = computed(() => (decisions.value && decisions.value.validation) || []);
const trace = computed(() => traceTable(view.value));
const apis = computed(() => apiGroups(view.value));
const events = computed(() => eventGroups(view.value));
// 评测分区的展示行（T11）：总分 / 八维 / 逐项 / 评审表全部读服务端视图。
const evalBanner = computed(() => evaluationSummary(evalView.value));
const evalDims = computed(() => evaluationDimensions(evalView.value));
const evalRecordRows = computed(() => evaluationRows(evalView.value && evalView.value.record));
const evalReview = computed(() => evaluationReviewForm(evalView.value));
const evalSubmit = computed(() => reviewSubmittable(evalView.value, evalForm.value));
// 案例行与轮次表：行、盲测口径、封存计数都来自服务端视图（GET /api/artifacts/ad-eval-cases）。
const caseRows = computed(() => evalCaseRows(roundView.value));
// roundRows 是已登记案例逐个展开的轮次表（页面按案例分组）。
const roundTables = computed(() => caseRows.value.rows.map((r) => ({
  id: r.id,
  name: r.name,
  kindLabel: r.kindLabel,
  blind: r.blind,
  blindText: evalCaseBlindText(r),
  summary: evalRoundSummary(r.trace),
  rows: evalRoundRows(r.trace),
})));
// 未登记的案例（历史自由文本 CaseID）：只给轮次表，不当作已登记案例。
const unregisteredRounds = computed(() => ((roundView.value && roundView.value.rounds) || []).map((t) => ({
  id: t.caseId,
  summary: evalRoundSummary(t),
  rows: evalRoundRows(t),
})));
// 反查分区的展示行（T12）：横幅 / 维度 / 按需求分组的证据矩阵。
const tbBanner = computed(() => tracebackSummary(tbView.value));
const tbDims = computed(() => tracebackDimensions(tbView.value));
const tbRows = computed(() => tracebackRows(tbView.value));
const sysDiagram = computed(() => systemDiagram(view.value));
const conceptNameById = computed(() => {
  const m = new Map();
  for (const c of (view.value && view.value.concepts) || []) {
    if (c && c.id) m.set(c.id, c.name || c.id);
  }
  return m;
});
const conceptGraph = computed(() => conceptDiagram(view.value));
const groups = computed(() => (view.value && view.value.pbcGroups) || []);
const activePBC = computed(() => {
  const all = groups.value;
  if (!all.length) return null;
  return all.find((g) => (g.pbc || {}).id === selectedPBC.value) || all[0];
});
const erGraph = computed(() => erDiagram(view.value, (activePBC.value && activePBC.value.pbc || {}).id));
const sequences = computed(() => (view.value && view.value.sequences) || { system: [], pbc: [] });
const seqList = computed(() => (seqKind.value === 'pbc' ? sequences.value.pbc || [] : sequences.value.system || []));
const activeSeq = computed(() => {
  const list = seqList.value;
  return list.find((s) => s.id === seqID.value) || list[0] || null;
});
const seqGraph = computed(() => sequenceSource(activeSeq.value, seqKind.value, view.value));
const diffView = computed(() => diffRows(diff.value && diff.value.diff));
const activeRun = computed(() => {
  const r = runs.value.find((x) => (x.run || {}).runId === runID.value);
  return r || runs.value[0] || null;
});
const runMeta = computed(() => runSummary(activeRun.value));
const stages = computed(() => stageProgress(activeRun.value));

async function load(focusPBC = '') {
  if (!props.unit) {
    view.value = null;
    error.value = '';
    return;
  }
  try {
    view.value = await api.adDesign(props.unit);
    error.value = '';
    if (focusPBC) selectedPBC.value = focusPBC;
    if (!selectedPBC.value) {
      const first = (view.value.pbcGroups || [])[0];
      selectedPBC.value = first ? (first.pbc || {}).id || '' : '';
    }
  } catch (e) {
    view.value = null;
    error.value = e.message;
  }
}

async function loadRuns() {
  if (!props.project) {
    runs.value = [];
    return;
  }
  try {
    const out = await api.designRuns(props.project);
    runs.value = (out && out.runs) || [];
    runsError.value = '';
  } catch (e) {
    runs.value = [];
    runsError.value = e.message;
  }
}

// loadEvaluation 拉评测视图（T11）。取不到时记 evalError，页面显示「判不了」而不是 0 分；
// 拿到后把评审表单重置成服务端给的现状（上一次的判断原样带回）。
async function loadEvaluation() {
  if (!props.unit) {
    evalView.value = null;
    evalError.value = '';
    return;
  }
  try {
    const out = await api.adEvaluation(props.unit);
    evalView.value = out;
    evalError.value = '';
    evalForm.value = evaluationReviewForm(out);
  } catch (e) {
    evalView.value = null;
    evalError.value = e.message;
    evalForm.value = { rows: [] };
  }
}

watch(
  () => [props.unit, S.tick],
  () => { load(); },
  { immediate: true },
);
watch(
  () => props.project,
  () => { loadRuns(); },
  { immediate: true },
);
// 评测与 AD 视图同源（单元 + 服务端 tick）：S.tick 触发刷新后两份都要重拉，
// 否则评测分区的版本号会落后于 AD 视图。
watch(
  () => [props.unit, S.tick],
  () => { loadEvaluation(); },
  { immediate: true },
);
// 案例登记与评测同源：评测落一条之后轮次表就变了，两份一起重拉。
watch(
  () => [props.unit, S.tick],
  () => { loadRoundCases(); },
  { immediate: true },
);

// loadRoundCases 拉案例登记与轮次表（T13）。取不到时记 roundError，页面显示「判不了」
// 而不是一张空表——空表会被读成「一个案例都没有登记过」，那是另一件事。
async function loadRoundCases() {
  if (!props.unit) {
    roundView.value = null;
    roundError.value = '';
    return;
  }
  try {
    roundView.value = await api.adEvalCases(props.unit);
    roundError.value = '';
  } catch (e) {
    roundView.value = null;
    roundError.value = e.message;
  }
}

// loadTraceback 拉反查视图（T12）。取不到时记 tbError，页面显示「判不了」；
// 拿到后把案例编号留在页面里（重查要能对上同一批场景）。
async function loadTraceback() {
  if (!props.unit) {
    tbView.value = null;
    tbError.value = '';
    return;
  }
  try {
    const out = await api.adTraceback(props.unit);
    tbView.value = out;
    tbError.value = '';
  } catch (e) {
    tbView.value = null;
    tbError.value = e.message;
  }
}

watch(
  () => [props.unit, S.tick],
  () => { loadTraceback(); },
  { immediate: true },
);
watch(seqKind, () => {
  const list = seqList.value;
  seqID.value = list.length ? list[0].id : '';
});
watch(seqList, (list) => {
  if (!list.find((s) => s.id === seqID.value)) seqID.value = list.length ? list[0].id : '';
});

// ---------- mermaid 渲染 ----------
//
// 图源是纯函数给的字符串；这里只负责把它画出来。渲染失败回退显示源码，
// 不假装渲染成功（mermaidRender 的 renderMermaidSVG 会抛，这里接住）。
const diagramHosts = new Map();
const diagramState = ref({});

function hostRef(key) {
  return (el) => {
    if (el) diagramHosts.set(key, el);
    else diagramHosts.delete(key);
  };
}

// bindNodeClicks 给渲染出的图挂节点点击（Gitee #IL48ZS P8 复核缺陷 4）。
//
// 为什么不给 mermaid 图源写 `click` 指令：渲染器统一用 securityLevel='strict'，
// `click` 回调会被安全策略掐掉，写了也点不动。这里在 renderMermaidSVG 之后按节点 id
// 做委托绑定：mermaid 渲染后的 `g.node` id 形如 `<renderId>-flowchart-<节点 id>-<序号>`，
// 节点 id 由纯函数生成、图源里能反查（diagramNodeKey），所以映射可逆、不会点到别的对象。
// innerHTML 每次重画都换掉整棵 SVG，旧的监听随旧节点一起丢掉，不需要手动解绑。
function bindNodeClicks(el, spec) {
  const nodes = (spec && spec.nodes) || [];
  if (!nodes.length) return;
  for (const g of el.querySelectorAll('svg g.node')) {
    const biz = diagramNodeKey(g.id, nodes);
    if (!biz) continue;
    g.style.cursor = 'pointer';
    g.setAttribute('role', 'button');
    g.setAttribute('tabindex', '0');
    g.setAttribute('data-ad-pbc', biz);
    g.addEventListener('click', () => focusPBC(biz));
    g.addEventListener('keydown', (ev) => {
      if (ev.key !== 'Enter' && ev.key !== ' ') return;
      ev.preventDefault();
      focusPBC(biz);
    });
  }
}

async function drawDiagram(key, spec) {
  const el = diagramHosts.get(key);
  if (!el) return;
  if (!spec || !spec.ok || !spec.source) {
    el.innerHTML = '';
    diagramState.value = { ...diagramState.value, [key]: { state: 'empty', err: '' } };
    return;
  }
  if (!isMermaidCode('mermaid', spec.source)) {
    diagramState.value = { ...diagramState.value, [key]: { state: 'error', err: '图源首行不是 mermaid 语法' } };
    return;
  }
  try {
    const isLight = document.body.classList.contains('light');
    const svg = await renderMermaidSVG(spec.source, isLight);
    el.innerHTML = svg || '';
    bindNodeClicks(el, spec);
    diagramState.value = { ...diagramState.value, [key]: { state: 'ok', err: '' } };
  } catch (e) {
    el.innerHTML = '';
    diagramState.value = { ...diagramState.value, [key]: { state: 'error', err: (e && e.message) || 'mermaid 渲染失败' } };
  }
}

// redraw 在视图或分区切换后重画当前分区里的图。
async function redraw() {
  await nextTick();
  const jobs = [];
  if (tab.value === 'system') jobs.push(['sys', sysDiagram.value]);
  if (tab.value === 'concept') jobs.push(['concept', conceptGraph.value]);
  if (tab.value === 'pbc') {
    jobs.push(['er', erGraph.value]);
    for (const g of groups.value) {
      if (!openGroups.value[(g.pbc || {}).id]) continue;
      jobs.push([`g:${(g.pbc || {}).id}`, erDiagram(view.value, (g.pbc || {}).id)]);
    }
  }
  if (tab.value === 'sequence') jobs.push(['seq', seqGraph.value]);
  for (const [k, spec] of jobs) await drawDiagram(k, spec);
}

watch([view, tab, selectedPBC, openGroups, activeSeq], redraw, { deep: true });

// ---------- 写操作 ----------
//
// 每一次写都用页面手里那份 ETag 做前置条件；冲突时服务端回 409，这里照原文提示。
function etag() {
  return (view.value && view.value.etag) || '';
}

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
  await loadRuns();
}

function authorize() {
  return withWrite('已授权', () => api.authorizeAD(props.unit, etag(), '', [], '在工作台授权'));
}

function revokeAuthorization() {
  return withWrite('已撤销授权', () => api.revokeADAuthorization(props.unit, etag(), '', '在工作台撤销'));
}

function transitionToStrict() {
  return withWrite('已转严格口径（需重新授权）', () => api.transitionADAuthorization(props.unit, etag(), '在工作台转严格口径'));
}

function rollbackTo(version) {
  if (!version) return;
  return withWrite('已回退为 ' + version + '（新版本，需重新授权）', () =>
    api.rollbackADStructure(props.unit, etag(), version, '回退到 ' + version));
}

function confirmAllObjects() {
  const ids = objectIDs();
  if (!ids.length) {
    toast('这份契约里没有带稳定 ID 的对象可点名确认', 'err');
    return Promise.resolve();
  }
  return withWrite('对象级确认', () => api.confirmADObjects(props.unit, etag(), ids, '在工作台对象级确认'));
}

function revokeConfirm() {
  const reason = window.prompt('撤销确认的原因（必填）');
  if (!reason) return Promise.resolve();
  return withWrite('已撤销确认', () => api.revokeADConfirm(props.unit, etag(), [], reason, '撤销确认'));
}

// ---------- 评测（T11） ----------
//
// 提交的只有**评审人的判断**：verdict / reason / evidence / objects / blocking / correction。
// 分数、摘要、评审人签名与独立性都由服务端算与校验，这里不回传（回传也会被忽略）。
function evalSetVerdict(row, verdict) {
  row.verdict = verdict;
}

function evalRowOf(checkID) {
  return (evalForm.value.rows || []).find((r) => r.checkId === checkID) || null;
}

// submitCase 登记一个案例（T13）。请求体只带「这份案例是什么」：
// 摘要、封存摘要、是否已用过都由服务端按账本内容算，页面回传的值不采信。
// 断言按「一行一条：ID | 类别 | 判据 | 期望」解析，解析不了当场说，不发请求。
function parseAssertions(text) {
  const out = [];
  const bad = [];
  String(text || '').split('\n').forEach((line) => {
    const raw = line.trim();
    if (!raw) return;
    const parts = raw.split('|').map((s) => s.trim());
    if (parts.length < 4 || !parts[0] || !parts[1] || !parts[2] || !parts[3]) {
      bad.push(raw);
      return;
    }
    out.push({ id: parts[0], kind: parts[1], statement: parts[2], expectation: parts[3] });
  });
  return { items: out, bad };
}

function submitEvalCase() {
  if (roundBusy.value) return;
  if (!(roundView.value && roundView.value.canRegister)) {
    toast((roundView.value && roundView.value.registerBlocked) || '当前会话不能登记案例', 'err');
    return;
  }
  const f = caseForm.value;
  if (!String(f.id || '').trim()) {
    toast('案例 ID 必填：轮次表与评测记录都按它引用', 'err');
    return;
  }
  const parsed = parseAssertions(f.assertions);
  if (parsed.bad.length) {
    toast(`封存断言写法不对（要 ID | 类别 | 判据 | 期望）：${parsed.bad[0]}`, 'err');
    return;
  }
  roundBusy.value = true;
  api.registerADEvalCase(props.unit, roundView.value.etag, {
    id: f.id, name: f.name, kind: f.kind, source: f.source,
    brdVersion: f.brdVersion, brdText: f.brdText, assertions: parsed.items,
  })
    .then((out) => {
      toast(`案例已登记：${out.id} · ${out.blind ? '算盲测' : '不算盲测'}${out.tuned ? '（已用过）' : ''}`, 'ok');
      caseForm.value = { id: '', name: '', kind: 'business_brd', source: '', brdVersion: '', brdText: '', assertions: '' };
    })
    .catch((e) => toast(e.message, 'err'))
    .then(async () => {
      roundBusy.value = false;
      await loadRoundCases();
    });
}

function submitEvaluation() {
  if (!evalView.value || evalBusy.value) return;
  if (!evalSubmit.value.usable) {
    toast(evalSubmit.value.reason, 'err');
    return;
  }
  // 案例编号可空（Gitee #IL48ZS T13）：T11 的旧请求没有 caseId，照旧能落；空着只是
  // 「这次评测不算盲测、不参与跨轮比较」，由服务端在回执里说清，页面不替它拦。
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
  const extra = {};
  if (String(evalRound.value || '').trim()) extra.round = Number(evalRound.value);
  if (String(evalRegressionOf.value || '').trim()) extra.regressionOf = String(evalRegressionOf.value).trim();
  api.recordADEvaluation(props.unit, evalView.value.etag, caseID, (evalNote.value || '').trim(), judgments, extra)
    .then((out) => {
      toast(`评测已记录：${out.total != null ? out.total.toFixed(2) + ' 分' : '判不了'}${out.passed ? '（通过）' : '（未通过）'}`, out.passed ? 'ok' : 'err');
    })
    .catch((e) => {
      toast(e.message, 'err');
    })
    .then(async () => {
      evalBusy.value = false;
      await refresh();
      await load();
      await loadRuns();
      await loadEvaluation();
    });
}

// ---------- 反查（T12） ----------
//
// 只提交案例与备注：矩阵、计数与结论服务端重算，请求体里自报的 passed / counts 也会被忽略。
function submitTraceback() {
  if (!tbView.value || tbBusy.value) return;
  if (!tbView.value.canRecord) {
    toast(tbView.value.recordBlocked || '当前会话不能落反查记录', 'err');
    return;
  }
  const caseID = (tbCaseID.value || '').trim();
  if (!caseID) {
    toast('案例编号必填：反查记录要能对上需求与验收的那一批场景', 'err');
    return;
  }
  tbBusy.value = true;
  api.recordADTraceback(props.unit, tbView.value.etag, caseID, (tbNote.value || '').trim())
    .then((out) => {
      const c = out.counts || {};
      toast(`反查已记录：${out.passed ? '通过' : '未通过'}（缺 ${c.missing || 0} / 多 ${c.extra || 0} / 偏 ${c.deviated || 0} / 未验证 ${c.unverified || 0} / 判不了 ${c.unknown || 0}）`, out.passed ? 'ok' : 'err');
    })
    .catch((e) => {
      toast(e.message, 'err');
    })
    .then(async () => {
      tbBusy.value = false;
      await refresh();
      await load();
      await loadTraceback();
    });
}

// objectIDs 列出契约里带稳定 ID 的顶层对象（对象级确认点名用）。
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

// ---------- 抽屉编辑 ----------
//
// 只回传**人真的改过的字段**：drawer.orig 是打开时的原值，保存时按字段比对（drawerPatch），
// 只把变了的字段放进 patch。服务端按字段级合并（见 docs/ad-design-workbench.md
// 「编辑合并语义」），所以没回传的字段会保留原值——整条回传会把没展示过的字段
// 一起送过去，一旦服务端合并规则退化就会悄悄还原或清空。
//
// 确认盖章字段（decisionStatus / confirmedBy / confirmedAt / version）既不展示为可编辑
// 项，也不回传：确认与撤销确认是两条独立动作，编辑不是改它们的入口。

const STAMP_FIELDS = ['decisionStatus', 'confirmedBy', 'confirmedAt', 'version'];

function openDrawer(kind, block, item, pbcId) {
  if (props.readonly) return;
  drawerError.value = '';
  const body = JSON.parse(JSON.stringify(item || {}));
  for (const k of STAMP_FIELDS) delete body[k];
  const orig = JSON.parse(JSON.stringify(body));
  drawer.value = {
    kind,
    block,
    pbcId: pbcId || (item && item.pbcId) || '',
    id: (item && item.id) || '',
    body,
    orig,
  };
  const buf = {};
  for (const [k, v] of Object.entries(body)) {
    if (v !== null && typeof v === 'object') buf[k] = JSON.stringify(v, null, 2);
  }
  adJSON.value = buf;
}

// syncJSON 把 textarea 的内容解析回 body；解析失败时保留原文并提示，不发请求。
function syncJSON(key) {
  try {
    drawer.value.body[key] = JSON.parse(adJSON.value[key] || 'null');
    drawerError.value = '';
  } catch (e) {
    drawerError.value = '字段 ' + key + ' 不是合法 JSON：' + e.message;
  }
}

function closeDrawer() {
  drawer.value = null;
  drawerError.value = '';
}

function onDrawerKey(e) {
  if (e.key === 'Escape' && drawer.value) closeDrawer();
}

if (typeof window !== 'undefined') window.addEventListener('keydown', onDrawerKey);
onBeforeUnmount(() => {
  if (typeof window !== 'undefined') window.removeEventListener('keydown', onDrawerKey);
});

async function saveDrawer() {
  if (!drawer.value || drawerBusy.value) return;
  const { block, body, orig, pbcId, id } = drawer.value;
  // 补上空的归属字段：新增的对象要能被归组，否则会显示成「未归属」。
  if (block === 'pbcs' && !body.id) {
    drawerError.value = 'PBC 需要稳定 ID（例如 PBC-003）';
    return;
  }
  const changed = drawerPatch(body, orig, STAMP_FIELDS);
  // 新增对象（还没有 ID）要把整条送过去；已存在的对象只送改过的字段。
  const item = id ? { id, ...changed } : { ...body };
  // 只有新增对象才补归属：已存在的对象即使没写归属，也不该在「只改名字」时被顺手补上——
  // 那会把「无主」悄悄改成「属于当前 PBC」，接口回 201 而人不知道归属变了。
  if (!id) {
    if (block === 'components' && !item.ownerPbcId) item.ownerPbcId = pbcId;
    if (block === 'datastores' && !item.ownerPbcId) item.ownerPbcId = pbcId;
    if (block === 'middleware' && !item.ownerPbcId) item.ownerPbcId = pbcId;
    if (block === 'aggregates' && !item.pbcId) item.pbcId = pbcId;
    if (block === 'tables' && !item.pbcId) item.pbcId = pbcId;
    if (block === 'apis' && !item.providerPbcId && pbcId) item.providerPbcId = pbcId;
    if (block === 'events' && !item.producerPbcId && pbcId) item.producerPbcId = pbcId;
  }
  if (id && Object.keys(changed).length === 0) {
    drawerError.value = '没有改动';
    return;
  }
  drawerBusy.value = true;
  drawerError.value = '';
  try {
    const out = await api.updateADStructure(props.unit, etag(), { [block]: [item] }, '编辑' + block + (item.id ? ' ' + item.id : ''));
    // 服务端没采纳的诊断（例如盖章字段被忽略）原样转述：不按 code 分支写文案，
    // 也不让人以为 decisionStatus 跟着一起存了。
    const notes = (out && out.patchIssues) || [];
    closeDrawer();
    if (notes.length) {
      const first = notes[0] || {};
      toast('已保存为新草稿；' + (first.text || '有字段未采纳') +
        (notes.length > 1 ? '（另有 ' + (notes.length - 1) + ' 条）' : ''), 'warn');
    } else {
      toast('已保存为新草稿', 'ok');
    }
    await refresh();
    await load();
  } catch (e) {
    drawerError.value = e.message;
  } finally {
    drawerBusy.value = false;
  }
}

// ---------- 分阶段设计 ----------
//
// 只启动 / 读取 / 取消 / 看差异。生成质量要靠真实模型凭据，这里不声称。
async function startRun() {
  if (!props.project) {
    toast('还没有选中项目：分阶段设计按项目运行', 'err');
    return;
  }
  try {
    const out = await api.startDesignRun(props.project, {
      brdVersion: brdPick.value || props.brdVersion || '',
      scope: 'system',
    });
    toast(out && out.started ? '已发起设计运行 ' + (out.runId || '') : (out && out.detail) || '这次运行已经在执行', 'ok');
    await loadRuns();
    runID.value = (out && out.runId) || '';
  } catch (e) {
    toast(e.message, 'err');
  }
}

async function resumeRun() {
  const run = activeRun.value && activeRun.value.run;
  if (!run || !runOffer()) return;
  try {
    const out = await api.startDesignRun(props.project, {
      brdVersion: run.brdVersion,
      scope: run.scope,
      resumeFrom: runOffer().stage,
    });
    toast('已从阶段 ' + runOffer().stage + ' 续跑', 'ok');
    await loadRuns();
  } catch (e) {
    toast(e.message, 'err');
  }
}

function runOffer() {
  const meta = runMeta.value;
  if (!meta || !meta.canResume) return null;
  return { stage: meta.stage };
}

async function cancelRun() {
  const run = activeRun.value && activeRun.value.run;
  if (!run) return;
  try {
    await api.cancelDesignRun(props.project, run.runId, '在工作台取消');
    toast('已取消设计运行', 'ok');
    await loadRuns();
  } catch (e) {
    toast(e.message, 'err');
  }
}

async function loadDiff() {
  const run = activeRun.value && activeRun.value.run;
  if (!run) return;
  diffError.value = '';
  try {
    diff.value = await api.designRunDiff(props.project, run.runId);
  } catch (e) {
    diff.value = null;
    diffError.value = e.message;
  }
}

function pickRun(id) {
  runID.value = id;
  diff.value = null;
  diffError.value = '';
}

// 手工切换 tab 时把图表重画一遍（有些图在切回来时才挂上 DOM）。
function goTab(key) {
  tab.value = key;
}

function focusPBC(id) {
  selectedPBC.value = id;
  tab.value = 'pbc';
}

function toggleGroup(id) {
  openGroups.value = { ...openGroups.value, [id]: !openGroups.value[id] };
}

const methodText = (m) => String(m || '').toUpperCase() || '—';
const myth = (list) => (Array.isArray(list) && list.length ? list.join('、') : '—');
</script>

<template>
  <div class="card ad-design" data-testid="ad-design">
    <div class="ch">
      <span v-html="icon('layers')" />
      <h3>AD 设计视图 · 系统 / PBC / 概念 / 接口 / 事件 / 时序 / AT</h3>
      <span class="spacer" />
      <span class="tag" :class="source.tone" data-testid="ad-design-source">{{ source.text }}</span>
      <span class="small muted" style="margin-left: 6px" data-testid="ad-design-version">
        {{ view ? 'AD ' + view.version : '' }}
      </span>
    </div>

    <div v-if="error" class="small" style="color: var(--warn-2)" data-testid="ad-design-error">
      判不了：{{ error }}
    </div>
    <template v-else-if="view">
      <div class="row wrap" style="gap: 6px; margin-bottom: 6px" data-testid="ad-design-coverage">
        <span class="tag" :class="coverage.known ? 't-gray' : 't-warn'">{{ coverage.text }}</span>
        <span v-if="source.detail" class="small muted">{{ source.detail }}</span>
      </div>

      <nav class="arch-tabs" role="tablist">
        <button
          v-for="t in TABS"
          :key="t.key"
          type="button"
          class="arch-tab"
          :class="{ on: tab === t.key }"
          role="tab"
          :data-testid="'ad-tab-' + t.key"
          @click="goTab(t.key)"
        >{{ t.label }}</button>
      </nav>

      <!-- 1. 系统层 -->
      <section v-if="tab === 'system'" class="ad-sec" data-testid="ad-sec-system">
        <div class="ad-sec-h">系统结构：端在边界外，PBC 服务居中，数据与中间件归在所属 PBC 内；跨 PBC 的东西向协作与事件另画</div>
        <div class="small muted" style="margin-bottom: 6px" data-testid="ad-system-text">{{ sysDiagram.text }}</div>
        <div :ref="hostRef('sys')" class="ad-diagram" data-testid="ad-system-diagram" />
        <div v-if="diagramState.sys && diagramState.sys.state === 'error'" class="small" style="color: var(--warn-2)">
          {{ diagramState.sys.err }}（图源见下）
        </div>
        <details v-if="sysDiagram.ok" class="ad-json">
          <summary class="small muted">看结构图源</summary>
          <pre class="ad-pre">{{ sysDiagram.source }}</pre>
        </details>

        <div class="arch-grid" style="margin-top: 8px">
          <div v-for="g in groups" :key="'pbc-' + (g.pbc || {}).id" class="ad-pbc-card" data-testid="ad-system-pbc">
            <div class="row" style="gap: 6px">
              <button type="button" class="btn small" @click="focusPBC((g.pbc || {}).id)">
                {{ (g.pbc || {}).name || (g.pbc || {}).id || '未命名 PBC' }}
              </button>
              <span class="small muted">
                聚合 {{ (g.pbc || {}).aggregateCount || 0 }} · 表 {{ (g.pbc || {}).tableCount || 0 }} ·
                接口 {{ (g.pbc || {}).apiCount || 0 }} · 事件 {{ (g.pbc || {}).eventCount || 0 }}
              </span>
            </div>
            <div class="small muted">{{ (g.pbc || {}).responsibility || '未写职责' }}</div>
            <div class="small" style="margin-top: 3px">
              服务：{{ (g.components || []).length ? (g.components || []).map((c) => c.name || c.id).join(' / ') : '未登记服务组件' }}
            </div>
            <div class="small muted">
              数据：{{ (g.datastores || []).length ? (g.datastores || []).map((d) => d.name || d.id).join(' / ') : '未登记' }}
              · 中间件：{{ (g.middleware || []).length ? (g.middleware || []).map((m) => m.name || m.id).join(' / ') : '未登记' }}
            </div>
          </div>
        </div>
        <div v-if="(view.unowned.datastores || []).length || (view.unowned.middleware || []).length" class="ad-warn" data-testid="ad-unowned">
          无主资源（不属于任何 PBC）：
          {{ (view.unowned.datastores || []).map((d) => d.name || d.id).join('、') }}
          {{ (view.unowned.middleware || []).map((m) => m.name || m.id).join('、') }}
        </div>
      </section>

      <!-- 2. PBC 下钻 -->
      <section v-else-if="tab === 'pbc'" class="ad-sec" data-testid="ad-sec-pbc">
        <div class="row wrap" style="gap: 6px; margin-bottom: 6px">
          <button
            v-for="g in groups"
            :key="'tab-pbc-' + (g.pbc || {}).id"
            type="button"
            class="btn small"
            :class="{ primary: activePBC && (g.pbc || {}).id === (activePBC.pbc || {}).id }"
            @click="selectedPBC = (g.pbc || {}).id"
          >{{ (g.pbc || {}).name || (g.pbc || {}).id }}</button>
        </div>
        <template v-if="activePBC">
          <div class="ad-sec-h" data-testid="ad-pbc-title">
            {{ (activePBC.pbc || {}).name || (activePBC.pbc || {}).id }} ·
            {{ (activePBC.pbc || {}).responsibility || '未写职责' }}
          </div>
          <div class="arch-grid">
            <div class="arch-box">
              <div class="arch-box-h">服务组件（各自独立节点）</div>
              <div v-for="c in activePBC.components || []" :key="'c-' + (c.id || c.name)" class="arch-row">
                <span class="small" style="font-weight: 550">{{ c.name || c.id }}</span>
                <span class="small muted">{{ c.responsibility || '' }}</span>
                <button class="btn tiny" :disabled="readonly" @click="openDrawer('component', 'components', c, (activePBC.pbc || {}).id)">编辑</button>
              </div>
              <div v-if="!(activePBC.components || []).length" class="small muted">未登记服务组件</div>
            </div>
            <div class="arch-box">
              <div class="arch-box-h">聚合（{{ (activePBC.aggregates || []).length }}）</div>
              <div v-for="a in activePBC.aggregates || []" :key="'a-' + a.id" class="ad-sub">
                <div class="row" style="gap: 6px">
                  <span class="small" style="font-weight: 550">{{ a.name || a.id }}</span>
                  <span class="tag t-gray" style="font-size: 9px">根 {{ a.root || '未写' }}</span>
                  <button class="btn tiny" :disabled="readonly" @click="openDrawer('aggregate', 'aggregates', a, (activePBC.pbc || {}).id)">编辑</button>
                </div>
                <div class="small muted">
                  实体 {{ (a.entities || []).map((e) => e.name || e.id).join('、') || '—' }}
                </div>
                <div class="small muted">
                  值对象 {{ (a.valueObjects || []).map((v) => v.name || v.id).join('、') || '—' }}
                </div>
                <div class="small muted">
                  命令 {{ (a.commands || []).map((c) => c.name || c.id).join('、') || '—' }}
                </div>
                <div class="small muted">
                  不变量 {{ (a.invariants || []).map((i) => i.statement).join('；') || '—' }}
                </div>
                <div class="small muted">
                  状态机 {{ (a.stateMachine || []).map((s) => (s.from || '?') + '→' + (s.to || '?')).join('、') || '—' }}
                </div>
                <div class="small muted">
                  领域事件 {{ (a.domainEvents || []).map((e) => e.topic || e.name || e.id).join('、') || '—' }}
                </div>
              </div>
              <div v-if="!(activePBC.aggregates || []).length" class="small muted">未登记聚合</div>
            </div>
          </div>

          <div class="ad-sec-h" style="margin-top: 8px">物理 ER（只出本 PBC 的表）</div>
          <div class="small muted" style="margin-bottom: 4px">{{ erGraph.text }}</div>
          <div :ref="hostRef('er')" class="ad-diagram" data-testid="ad-er-diagram" />
          <div class="arch-box" style="margin-top: 6px">
            <div class="arch-box-h">表（{{ (activePBC.tables || []).length }}）</div>
            <div v-for="t in activePBC.tables || []" :key="'t-' + t.id" class="arch-row">
              <span class="mono small">{{ t.name || t.id }}</span>
              <span class="small muted">
                列 {{ (t.columns || []).length }} · 索引 {{ (t.indexes || []).length }} · 约束 {{ (t.constraints || []).length }}
              </span>
              <button class="btn tiny" :disabled="readonly" @click="openDrawer('table', 'tables', t, (activePBC.pbc || {}).id)">编辑</button>
            </div>
            <div v-if="!(activePBC.tables || []).length" class="small muted">未登记物理表（判不了）</div>
          </div>

          <div class="arch-grid" style="margin-top: 6px">
            <div class="arch-box">
              <div class="arch-box-h">接口（{{ (activePBC.apis || []).length }}）</div>
              <div v-for="a in activePBC.apis || []" :key="'pa-' + (a.id || a.path)" class="arch-row">
                <span class="tag t-gray mono" style="font-size: 9px">{{ methodText(a.method) }}</span>
                <span class="mono small">{{ a.path }}</span>
                <span class="small muted">{{ a.name || '' }}</span>
                <button class="btn tiny" :disabled="readonly" @click="openDrawer('api', 'apis', a, (activePBC.pbc || {}).id)">编辑</button>
              </div>
              <div v-if="!(activePBC.apis || []).length" class="small muted">未登记接口</div>
            </div>
            <div class="arch-box">
              <div class="arch-box-h">事件（{{ (activePBC.events || []).length }}）</div>
              <div v-for="e in activePBC.events || []" :key="'pe-' + (e.id || e.topic)" class="arch-row">
                <span class="tag t-gray" style="font-size: 9px">{{ e.producerPbcId === (activePBC.pbc || {}).id ? '发布' : '订阅' }}</span>
                <span class="mono small">{{ e.topic }}</span>
                <button class="btn tiny" :disabled="readonly" @click="openDrawer('event', 'events', e, (activePBC.pbc || {}).id)">编辑</button>
              </div>
              <div v-if="!(activePBC.events || []).length" class="small muted">未登记事件</div>
            </div>
          </div>

          <div class="arch-box" style="margin-top: 6px">
            <div class="arch-box-h">域内时序（{{ (activePBC.sequences || []).length }}）</div>
            <div v-for="s in activePBC.sequences || []" :key="'ps-' + s.id" class="arch-row">
              <span class="small" style="font-weight: 550">{{ s.name || s.id }}</span>
              <span class="small muted">{{ (s.messages || []).length }} 条消息</span>
            </div>
            <div v-if="!(activePBC.sequences || []).length" class="small muted">未登记域内时序</div>
          </div>
        </template>
        <div v-else class="small muted">这一版没有登记 PBC（判不了）</div>
      </section>

      <!-- 3. 概念模型 -->
      <section v-else-if="tab === 'concept'" class="ad-sec" data-testid="ad-sec-concept">
        <div class="ad-sec-h">概念与关系（四色：只有写了 color 才上色）</div>
        <div class="small muted" style="margin-bottom: 4px">{{ conceptGraph.text }}</div>
        <div :ref="hostRef('concept')" class="ad-diagram" data-testid="ad-concept-diagram" />
        <div class="arch-box" style="margin-top: 6px">
          <div v-for="c in view.concepts || []" :key="'con-' + (c.id || c.name)" class="arch-row">
            <span class="small" style="font-weight: 550">{{ c.name || c.id }}</span>
            <span class="tag concept-tone-tag" :class="conceptTone(c.color)" style="font-size: 9px">{{ conceptColorText(c.color) }}</span>
            <span class="small muted">{{ c.definition || '' }}</span>
          </div>
          <div v-if="!(view.concepts || []).length" class="small muted">这一版没有登记概念（判不了）</div>
        </div>
        <div class="arch-box" style="margin-top: 6px">
          <div class="arch-box-h">关系（{{ (view.conceptRelations || []).length }}）</div>
          <div v-for="r in view.conceptRelations || []" :key="'rel-' + (r.id || r.fromConceptId + r.toConceptId)" class="small">
            {{ conceptNameById.get(r.fromConceptId) || r.fromConceptId }} —{{ parseRelationKind(r).bilingualLabel }}→ {{ conceptNameById.get(r.toConceptId) || r.toConceptId }}
          </div>
          <div v-if="!(view.conceptRelations || []).length" class="small muted">未登记概念关系</div>
        </div>
      </section>

      <!-- 4. 接口 -->
      <section v-else-if="tab === 'api'" class="ad-sec" data-testid="ad-sec-api">
        <div class="row wrap" style="gap: 6px; margin-bottom: 6px">
          <button type="button" class="btn small" :class="{ primary: apiSide === 'northSouth' }" @click="apiSide = 'northSouth'">
            南北向（{{ apis.northSouth.length }}）
          </button>
          <button type="button" class="btn small" :class="{ primary: apiSide === 'eastWest' }" @click="apiSide = 'eastWest'">
            东西向（{{ apis.eastWest.length }}）
          </button>
          <button type="button" class="btn small" :class="{ primary: apiSide === 'unlabeled' }" @click="apiSide = 'unlabeled'">
            未标方向（{{ apis.unlabeled.length }}）
          </button>
        </div>
        <div v-if="!apis.known" class="small muted">判不了：这一版没有接口块</div>
        <template v-else>
          <div v-for="a in apis[apiSide]" :key="'api-' + (a.id || a.path)" class="arch-box">
            <div class="row" style="gap: 6px">
              <span class="tag t-gray mono" style="font-size: 9px">{{ methodText(a.method) }}</span>
              <span class="mono small">{{ a.path }}</span>
              <span class="small" style="flex: 1">{{ a.name || '' }}</span>
              <button class="btn tiny" :disabled="readonly" @click="openDrawer('api', 'apis', a, a.providerPbcId)">编辑</button>
            </div>
            <div class="small muted">
              提供方：{{ a.providerPbcId || '未写' }}{{ a.providerComponentId ? ' / ' + a.providerComponentId : '' }} ·
              消费方：{{ myth(a.consumers) }}
            </div>
            <div class="small muted">
              入参：{{ a.request || '—' }} · 出参：{{ a.response || '—' }} · Schema：{{ a.schema || '未写' }}
            </div>
            <div class="small muted">
              错误码：{{ (a.errors || []).length ? (a.errors || []).map((e) => e.code + (e.meaning ? ' ' + e.meaning : '')).join('、') : '未写' }}
            </div>
          </div>
          <div v-if="!apis[apiSide].length" class="small muted">
            {{ apiSide === 'unlabeled' ? '所有接口都标了方向' : apiSide === 'eastWest' ? '没有东西向接口（跨 PBC 协作没有登记）' : '没有南北向接口' }}
          </div>
        </template>
      </section>

      <!-- 5. 事件 -->
      <section v-else-if="tab === 'event'" class="ad-sec" data-testid="ad-sec-event">
        <div class="arch-box">
          <div class="arch-box-h">发布（{{ events.published.length }}）</div>
          <div v-for="e in events.published" :key="'ep-' + (e.id || e.topic)" class="arch-row">
            <span class="mono small">{{ e.topic }}</span>
            <span class="small muted">载荷：{{ e.payload || '—' }} · 生产者：{{ e.producerPbcId || '未写' }}</span>
            <span class="small muted">消费者：{{ myth(e.consumers) }}</span>
            <button class="btn tiny" :disabled="readonly" @click="openDrawer('event', 'events', e, e.producerPbcId)">编辑</button>
          </div>
          <div v-if="!events.published.length" class="small muted">没有登记发布事件</div>
        </div>
        <div class="arch-box" style="margin-top: 6px">
          <div class="arch-box-h">订阅（{{ events.subscribed.length }}）</div>
          <div v-for="e in events.subscribed" :key="'es-' + (e.id || e.topic)" class="arch-row">
            <span class="mono small">{{ e.topic }}</span>
            <span class="small muted">载荷：{{ e.payload || '—' }} · 消费者：{{ myth(e.consumers) }}</span>
            <button class="btn tiny" :disabled="readonly" @click="openDrawer('event', 'events', e, e.producerPbcId)">编辑</button>
          </div>
          <div v-if="!events.subscribed.length" class="small muted">没有登记订阅事件</div>
        </div>
        <div v-if="events.unlabeled.length" class="ad-warn" style="margin-top: 6px" data-testid="ad-event-unlabeled">
          未标方向 {{ events.unlabeled.length }} 条（发布还是订阅判不了，不替它猜）：
          {{ events.unlabeled.map((e) => e.topic).join('、') }}
        </div>
      </section>

      <!-- 6. 时序 -->
      <section v-else-if="tab === 'sequence'" class="ad-sec" data-testid="ad-sec-sequence">
        <div class="row wrap" style="gap: 6px; margin-bottom: 6px">
          <button type="button" class="btn small" :class="{ primary: seqKind === 'system' }" @click="seqKind = 'system'">
            系统时序（{{ (sequences.system || []).length }}）
          </button>
          <button type="button" class="btn small" :class="{ primary: seqKind === 'pbc' }" @click="seqKind = 'pbc'">
            域内时序（{{ (sequences.pbc || []).length }}）
          </button>
        </div>
        <div class="row wrap" style="gap: 6px; margin-bottom: 6px">
          <button
            v-for="s in seqList"
            :key="'seq-btn-' + s.id"
            type="button"
            class="btn small"
            :class="{ primary: activeSeq && s.id === activeSeq.id }"
            @click="seqID = s.id"
          >{{ s.name || s.id }}</button>
        </div>
        <div class="small muted" style="margin-bottom: 4px">{{ seqGraph.text }}</div>
        <div :ref="hostRef('seq')" class="ad-diagram" data-testid="ad-seq-diagram" />
        <div class="small muted" style="margin-top: 6px">
          系统时序是端 → 领域服务跨域的一段；域内时序只画本 PBC 内部的服务与资源。两级分开看，
          参与者重复与否由服务端给出的消息端点决定，页面不重排。
        </div>
        <div v-if="activeSeq" class="arch-box" style="margin-top: 6px">
          <div v-for="m in activeSeq.messages || []" :key="'msg-' + m.id" class="small">
            {{ m.from }} → {{ m.to }}（{{ m.kind === 'async' ? '异步' : '同步' }}）{{ m.ref ? ' · ' + m.ref : '' }}{{ m.branch ? ' · 分支 ' + m.branch : '' }}
          </div>
        </div>
      </section>

      <!-- 7. AT -->
      <section v-else-if="tab === 'at'" class="ad-sec" data-testid="ad-sec-at">
        <div class="arch-box">
          <div class="arch-box-h">验收场景（{{ (view.at.scenarios || []).length }}）</div>
          <div v-for="s in view.at.scenarios || []" :key="'at-' + (s.id || s.name)" class="ad-sub">
            <div class="small" style="font-weight: 550">{{ s.id }} {{ s.name }}</div>
            <div class="small muted">Given：{{ s.given || '—' }}</div>
            <div class="small muted">When：{{ s.when || '—' }}</div>
            <div class="small muted">Then：{{ s.then || '—' }}</div>
          </div>
          <div v-if="!(view.at.scenarios || []).length" class="small muted">这一版没有验收场景（判不了）</div>
        </div>
        <div class="arch-box" style="margin-top: 6px" data-testid="ad-at-risks">
          <div class="arch-box-h">四类高风险 · {{ risks.text }}</div>
          <div v-for="r in risks.rows" :key="'risk-' + r.kind" class="arch-row">
            <span class="small" style="font-weight: 550">{{ r.label }}</span>
            <span class="tag" :class="r.tone" style="font-size: 9px">{{ r.verdict }}</span>
            <span class="small muted" style="flex: 1">
              {{ r.reason || (r.evidence.length ? '依据：' + r.evidence.join('、') : '') }}
            </span>
            <span v-if="r.gapCount" class="small" style="color: var(--warn-2)">缺口 {{ r.gapCount }}</span>
          </div>
          <div v-if="!risks.known" class="small muted">{{ risks.text }}</div>
        </div>
        <div class="arch-box" style="margin-top: 6px" data-testid="ad-at-trace">
          <div class="arch-box-h">追溯表 · {{ trace.text }}</div>
          <table v-if="trace.known" class="arch-table">
            <thead><tr><th>需求</th><th>用例</th><th>验收场景</th><th>聚合 / 表 / 接口</th></tr></thead>
            <tbody>
              <tr v-for="(r, i) in trace.rows" :key="'tr-' + i">
                <td>{{ r.requirement }}</td>
                <td :class="{ 'ad-gap': r.gaps.includes('useCases') }">{{ r.useCases }}</td>
                <td :class="{ 'ad-gap': r.gaps.includes('scenarios') }">{{ r.scenarios }}</td>
                <td :class="{ 'ad-gap': r.gaps.includes('resources') }">{{ r.resources }}</td>
              </tr>
            </tbody>
          </table>
          <div v-else class="small muted">{{ trace.text }}</div>
        </div>
      </section>

      <!-- 8. 决策记录（Gitee #IL48ZS T10） -->
      <section v-else-if="tab === 'decisions'" class="ad-sec" data-testid="ad-sec-decisions">
        <div class="ad-sec-h">设计决策记录：四类关键决策、受影响对象与被取代关系</div>
        <div class="small muted" style="margin-bottom: 6px" data-testid="ad-decision-coverage-text">
          {{ decCov.text }}
        </div>
        <!-- 四类覆盖：判不了的写原因，有缺口的列出对象，不替人补。 -->
        <div class="arch-box" data-testid="ad-decision-coverage">
          <div
            v-for="r in decCov.rows"
            :key="'dec-cov-' + r.kind"
            class="arch-row"
            :data-testid="'ad-decision-kind-' + r.kind"
          >
            <span class="tag" :class="r.verdict === '已记录' ? 't-ok' : r.verdict === '判不了' ? 't-gray' : 't-warn'">
              {{ r.verdict }}
            </span>
            <span class="small">{{ r.label }}</span>
            <span class="small muted">记录 {{ r.recorded }} 条</span>
            <span v-if="r.missing.length" class="small muted">缺：{{ r.missing.join('、') }}</span>
            <span v-if="r.unjudged" class="small muted">{{ r.unjudged }}</span>
          </div>
        </div>

        <!-- 变化影响：改了哪些决策、牵动哪些 AT 场景。判不了时显示原因，不给空表。 -->
        <div class="arch-box" style="margin-top: 8px" data-testid="ad-decision-impact">
          <div class="arch-box-h">设计变化 → AT 复核</div>
          <div class="small muted">{{ decImpact.text }}</div>
          <template v-if="decImpact.known">
            <div v-if="decImpact.changed.length" class="small" style="margin-top: 4px">
              变化的决策：<span class="mono">{{ decImpact.changed.join('、') }}</span>
            </div>
            <div v-if="decImpact.scenarios.length" class="small">
              需复核的 AT 场景：<span class="mono" data-testid="ad-decision-scenarios">{{ decImpact.scenarios.join('、') }}</span>
            </div>
          </template>
        </div>

        <!-- 决策本身 -->
        <div v-if="!decRows.length" class="small muted" style="margin-top: 8px">
          这份设计还没有决策记录。缺什么、按什么类别补，见四类覆盖行。
        </div>
        <div
          v-for="d in decRows"
          :key="'dec-' + d.id"
          class="arch-box"
          style="margin-top: 8px"
          data-testid="ad-decision-item"
        >
          <div class="row wrap" style="gap: 6px">
            <span class="mono small">{{ d.id }}</span>
            <span class="tag" :class="d.status === 'rejected' ? 't-err' : d.status === 'accepted' ? 't-ok' : d.status === 'superseded' ? 't-gray' : 't-warn'">
              {{ d.statusLabel }}
            </span>
            <span class="tag t-gray">{{ d.kindLabel }}</span>
            <span class="small">{{ d.title }}</span>
          </div>
          <div v-if="d.choice" class="small" style="margin-top: 4px">选中：{{ d.choice }}</div>
          <div v-if="d.rationale" class="small muted">理由：{{ d.rationale }}</div>
          <div v-if="d.affects.length" class="small muted">
            影响对象：<span class="mono">{{ d.affects.join('、') }}</span>
          </div>
          <div v-if="d.supersededBy" class="small muted">被 {{ d.supersededBy }} 取代</div>
          <div v-if="d.options.length" class="small muted" style="margin-top: 4px">
            候选：{{ d.options.map((o) => o.name + '（利：' + (o.pros.join('、') || '—') + '；弊：' + (o.cons.join('、') || '—') + '）').join('；') }}
          </div>
        </div>

        <!-- 结构诊断：悬空的 affects、取代关系与缺理由。 -->
        <div v-if="decIssues.length" class="ad-warn" style="margin-top: 8px" data-testid="ad-decision-issues">
          <div v-for="(i, n) in decIssues" :key="'dec-issue-' + n" class="small">
            <span class="tag" :class="i.severity === 'block' ? 't-err' : 't-warn'">{{ severityText(i.severity) }}</span>
            <span class="mono small">{{ i.code }}</span>
            <span class="small">{{ i.path }}：{{ i.text }}</span>
          </div>
        </div>
      </section>

      <!-- 9. 评测（T11） -->
      <section v-else-if="tab === 'evaluation'" class="ad-sec" data-testid="ad-sec-evaluation">
        <div v-if="evalError" class="small" style="color: var(--warn-2)" data-testid="ad-evaluation-error">
          判不了：{{ evalError }}
        </div>
        <template v-else>
          <!-- 横幅：总分 / 结论 / 失效原因。三样都读服务端，页面不重算。 -->
          <div class="arch-box" :class="evalBanner.known ? '' : 'ad-warn'" data-testid="ad-evaluation-banner">
            <div class="arch-box-h">
              独立评测
              <span class="tag" :class="evalBanner.tone">{{ evalBanner.state }}</span>
              <span v-if="evalBanner.total != null" class="mono" style="margin-left: 6px" data-testid="ad-evaluation-total">
                {{ evalBanner.total.toFixed(2) }} 分
              </span>
            </div>
            <div class="small muted" data-testid="ad-evaluation-detail">{{ evalBanner.detail }}</div>
            <div v-if="evalBanner.stale.length" class="small" style="color: var(--warn-2); margin-top: 4px" data-testid="ad-evaluation-stale">
              失效：{{ evalBanner.stale.map((s) => s.code + (s.detail ? '（' + s.detail + '）' : '')).join('；') }}
              — 失效的记录不能用来构建，要按当前版本重评。
            </div>
            <div v-if="evalView && evalView.record" class="small muted" style="margin-top: 4px">
              记录 {{ evalView.record.id }} · 案例 {{ evalView.record.caseId || '没有（不算盲测）' }} ·
              评审 {{ evalView.record.reviewer.name }}（{{ evalView.record.reviewer.seat }}）·
              {{ evalView.record.at }}
            </div>
            <div v-if="evalView && evalView.record" class="small muted" style="margin-top: 2px">
              绑定：AD {{ evalView.record.binding.adVersion }} · AT {{ evalView.record.binding.atVersion || '—' }} ·
              BRD {{ evalView.record.binding.brdVersion || '—' }} ·
              运行 {{ evalView.designRunId || '判不了' }} · 模型 {{ evalView.model || '判不了' }} ·
              规范 {{ evalView.specVersion || '判不了' }} · 技能 {{ evalView.skillVersion || '判不了' }}
            </div>
            <!-- T13：属于哪个案例、是不是盲测、是不是回归——与案例视图同一句话。 -->
            <div v-if="evalView" class="small" style="margin-top: 2px" data-testid="ad-evaluation-case-line">
              {{ evalView.case || '还没有评测记录' }}
            </div>
          </div>

          <!-- 八维记分条：score / weight 是服务端算好的，进度条只按这两个数画。 -->
          <div class="arch-box" style="margin-top: 6px" data-testid="ad-evaluation-dimensions">
            <div class="arch-box-h">八维得分（{{ evalDims.text }}）</div>
            <div v-if="!evalDims.known" class="small muted">{{ evalDims.text }}</div>
            <div v-for="d in evalDims.rows" :key="'dim-' + d.key" class="ad-eval-dim" :data-testid="'ad-evaluation-dim-' + d.key">
              <span class="small" style="width: 84px">{{ d.label }}</span>
              <span class="arch-bar"><span class="arch-bar-fill" :class="d.excluded ? 's-gray' : d.score >= d.weight ? 's-ok' : 's-warn'" :style="{ width: (d.ratio * 100).toFixed(1) + '%' }" /></span>
              <span class="mono small" style="width: 92px; text-align: right">
                {{ d.excluded ? '判不了' : d.score.toFixed(2) + ' / ' + d.weight }}
              </span>
              <span class="small muted" style="width: 128px">通过 {{ d.passed }} / 有效 {{ d.effective }}</span>
            </div>
          </div>

          <!-- 逐项表：判定、证据、问题对象、扣分与修正结果。 -->
          <div class="arch-box" style="margin-top: 6px" data-testid="ad-evaluation-items">
            <div class="arch-box-h">逐项结论（{{ evalRecordRows.text }}）</div>
            <div v-if="!evalRecordRows.known" class="small muted">{{ evalRecordRows.text }}</div>
            <table v-else class="arch-table">
              <thead>
                <tr><th>项</th><th>判定</th><th>判据</th><th>证据</th><th>问题对象</th><th>扣分</th></tr>
              </thead>
              <tbody>
                <tr v-for="r in evalRecordRows.rows" :key="'evi-' + r.checkId" :data-testid="'ad-evaluation-item-' + r.checkId">
                  <td class="mono">{{ r.checkId }}</td>
                  <td><span class="tag" :class="r.tone">{{ r.verdictLabel }}</span><span v-if="r.blocking" class="tag t-err" style="margin-left: 4px">阻断</span></td>
                  <td>{{ r.statement }}<div v-if="r.reason" class="small muted">{{ r.reason }}</div></td>
                  <td class="small">{{ r.evidence.join('；') || '—' }}</td>
                  <td class="small">{{ r.objects.join('、') || '—' }}</td>
                  <td class="mono small">{{ r.deduction.toFixed(2) }}</td>
                </tr>
              </tbody>
            </table>
          </div>

          <!-- 评审区：只填 review 项。program 项由服务端现跑，不在这里填。 -->
          <div class="arch-box" style="margin-top: 6px" data-testid="ad-evaluation-review">
            <div class="arch-box-h">人工评审（{{ evalReview.text }}）</div>
            <div v-if="evalView && !evalView.canReview" class="small muted" data-testid="ad-evaluation-review-blocked">
              {{ evalView.reviewBlocked || '当前会话不能落评测记录' }}
            </div>
            <div class="row wrap" style="gap: 6px; margin: 6px 0">
              <input v-model="evalCaseID" class="ad-input" placeholder="案例编号（可空：空则不算盲测）" data-testid="ad-evaluation-case" />
              <input v-model="evalRound" class="ad-input" style="width: 96px" placeholder="第几轮" data-testid="ad-evaluation-round" />
              <input v-model="evalRegressionOf" class="ad-input" style="width: 150px" placeholder="回归指向（旧记录 ID）" data-testid="ad-evaluation-regression" />
              <input v-model="evalNote" class="ad-input" style="flex: 1" placeholder="评审备注（可选）" />
            </div>
            <div v-for="(r, n) in evalForm.rows" :key="'evr-' + r.checkId" class="ad-eval-row" :class="{ 's-unjudged': r.unjudged }" :data-testid="'ad-evaluation-review-' + r.checkId">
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
                  @click="evalSetVerdict(evalForm.rows[n], v)"
                >{{ v === 'pass' ? '通过' : v === 'fail' ? '不通过' : '不适用' }}</button>
                <span v-if="r.unjudged" class="tag t-warn" style="font-size: 9px">未核实（计 0 分）</span>
                <label class="small muted" style="margin-left: auto">
                  <input v-model="r.blocking" type="checkbox" :disabled="evalBusy || !evalView.canReview" /> 标阻断
                </label>
              </div>
              <input v-model="r.reason" class="ad-input" style="width: 100%; margin-top: 4px" :placeholder="r.verdict === 'na' ? '不适用的理由（必填）' : '判断理由（不通过必填）'" />
              <input v-model="r.evidence" class="ad-input" style="width: 100%; margin-top: 4px" placeholder="证据（分号分隔：需求号 / 文档 / 对象）" />
              <input v-model="r.correction" class="ad-input" style="width: 100%; margin-top: 4px" placeholder="修正结果（可选）" />
            </div>
            <div class="row wrap" style="gap: 6px; margin-top: 6px">
              <button class="btn small primary" :disabled="evalBusy || !evalSubmit.usable" data-testid="ad-evaluation-submit" @click="submitEvaluation">
                提交评审
              </button>
              <span class="small muted" data-testid="ad-evaluation-submit-reason">
                {{ evalSubmit.usable ? '提交后由服务端现跑程序项并计分' : evalSubmit.reason }}
              </span>
            </div>
          </div>

          <!-- 只读核对清单：条目、模式、证据来源都来自服务端（并入 GET，不另开接口）。 -->
          <div class="arch-box" style="margin-top: 6px" data-testid="ad-evaluation-checks">
            <div class="arch-box-h">核对清单（{{ (evalView && evalView.checks ? evalView.checks.length : 0) }} 项，只读）</div>
            <div v-for="ch in (evalView && evalView.checks) || []" :key="'evc-' + ch.id" class="ad-eval-check">
              <span class="mono small">{{ ch.id }}</span>
              <span class="tag" :class="ch.mode === 'program' ? 't-gray' : 't-warn'" style="font-size: 9px">{{ ch.mode === 'program' ? '程序' : '评审' }}</span>
              <span class="small" style="flex: 1">{{ ch.statement }}</span>
              <span class="small muted">{{ ch.evidence }}</span>
            </div>
          </div>

          <!-- 历史记录：只读，重评是再追加一条，不改旧记录。 -->
          <div v-if="evalView && evalView.history && evalView.history.length > 1" class="arch-box" style="margin-top: 6px" data-testid="ad-evaluation-history">
            <div class="arch-box-h">评测历史（{{ evalView.history.length }} 条，只追加）</div>
            <div v-for="h in evalView.history" :key="'evh-' + h.id" class="ad-issue">
              <span class="mono small">{{ h.id }}</span>
              <span class="tag" :class="h.passed ? 't-ok' : 't-err'" style="font-size: 9px">{{ h.passed ? '通过' : '未通过' }}</span>
              <span class="mono small">{{ h.total.toFixed(2) }} 分</span>
              <span class="small muted">{{ h.caseId }} · {{ h.reviewer.name }}（{{ h.reviewer.seat }}）· {{ h.at }}</span>
            </div>
          </div>
        </template>
      </section>

      <!-- 9.2 三轮评测（T13）：案例登记 + 每个案例的轮次表。
           盲测口径、是否已用过、首轮 / 修正后 / 回归得分全部读服务端；
           澄清次数判不了就写判不了，不补零。 -->
      <section v-else-if="tab === 'rounds'" class="ad-sec" data-testid="ad-sec-rounds">
        <div v-if="roundError" class="small" style="color: var(--warn-2)" data-testid="ad-rounds-error">
          判不了：{{ roundError }}
        </div>
        <template v-else>
          <div class="arch-box" data-testid="ad-rounds-cases">
            <div class="arch-box-h">
              评测案例（{{ caseRows.text }}）
              <span class="tag t-gray" style="margin-left: 6px">登记 {{ (roundView && roundView.records ? roundView.records.length : 0) }} 条</span>
            </div>
            <div v-if="!caseRows.known" class="small muted">{{ caseRows.text }}</div>
            <table v-else class="arch-table">
              <thead>
                <tr><th>案例</th><th>类别</th><th>版本</th><th>盲测</th><th>封存断言</th><th>已用过</th><th>轮次</th></tr>
              </thead>
              <tbody>
                <tr v-for="c in caseRows.rows" :key="'case-' + c.id" :data-testid="'ad-case-' + c.id">
                  <td class="mono">{{ c.id }}<div class="small muted">{{ c.name }}</div></td>
                  <td>{{ c.kindLabel }}</td>
                  <td class="mono small">v{{ c.version }}</td>
                  <td><span class="tag" :class="c.blind ? 't-ok' : 't-gray'" style="font-size: 9px">{{ c.blindLabel }}</span></td>
                  <td class="small">
                    <template v-if="c.sealed">
                      关键路径 {{ c.sealed.critical }} · 拒绝 {{ c.sealed.rejection }} · 异常 {{ c.sealed.exception }}
                      <span class="tag" :class="c.sealed.complete ? 't-ok' : 't-err'" style="font-size: 9px">{{ c.sealed.complete ? '封存完整' : '封存不完整' }}</span>
                    </template>
                    <span v-else class="muted">没有封存断言</span>
                  </td>
                  <td class="small">
                    <span v-if="c.tuned" class="tag t-warn" style="font-size: 9px">已用过</span>
                    <span v-if="c.tunedReason" class="small muted">{{ c.tunedReason }}</span>
                    <span v-if="!c.tuned" class="muted">未用过</span>
                  </td>
                  <td class="small">{{ c.traceSummary }}</td>
                </tr>
              </tbody>
            </table>
            <div v-if="caseRows.unregistered.length" class="small muted" style="margin-top: 6px" data-testid="ad-rounds-unregistered">
              未登记案例（历史评测带过这些 ID）：{{ caseRows.unregistered.join('、') }}——它们不算盲测，也不参与已登记案例的登记校验。
            </div>
            <div v-for="c in caseRows.rows.filter((x) => x.issues.length)" :key="'casei-' + c.id" class="small" style="margin-top: 4px">
              <span class="mono small">{{ c.id }}</span>
              <span v-for="(i, n) in c.issues" :key="'ci-' + c.id + '-' + n" class="small" style="margin-left: 6px">
                <span class="tag" :class="i.severity === 'block' ? 't-err' : 't-warn'" style="font-size: 9px">{{ i.severity === 'block' ? '阻断' : '提示' }}</span>
                <span class="mono small">{{ i.code }}</span> {{ i.text }}
              </span>
            </div>
          </div>

          <!-- 轮次表：每个案例一张，首轮 / 修正后 / 回归 / 缺陷 / 干预 / 澄清。 -->
          <div class="arch-box" style="margin-top: 6px" data-testid="ad-rounds-tables">
            <div class="arch-box-h">轮次表（{{ roundTables.length }} 个案例）</div>
            <div v-if="!roundTables.length" class="small muted">还没有案例：先登记案例，再按案例落评测记录。</div>
            <div v-for="t in roundTables" :key="'rt-' + t.id" class="ad-issue" :data-testid="'ad-round-' + t.id" style="align-items: flex-start">
              <div style="flex: 1">
                <div class="row wrap" style="gap: 6px; align-items: center">
                  <span class="mono small">{{ t.id }}</span>
                  <span class="tag t-gray" style="font-size: 9px">{{ t.kindLabel }}</span>
                  <span class="tag" :class="t.blind ? 't-ok' : 't-gray'" style="font-size: 9px">{{ t.summary.blindLabel }}</span>
                  <span class="small muted">{{ t.blindText }}</span>
                </div>
                <div v-if="!t.summary.known" class="small muted" :data-testid="'ad-round-summary-' + t.id">
                  {{ t.summary.summary }}
                </div>
                <template v-else>
                  <div class="small" style="margin-top: 2px" :data-testid="'ad-round-summary-' + t.id">
                    首轮 {{ t.summary.firstLabel }} 分 · 修正后
                    <template v-if="t.summary.revised.length"><span v-for="(r, n) in t.summary.revised" :key="'rv-' + t.id + '-' + n">{{ n ? '、' : '' }}{{ r.roundLabel }} {{ r.scoreLabel }} 分</span></template>
                    <span v-else class="muted">没有（还没返工）</span>
                    · 返工 {{ t.summary.rework }} 次 ·
                    <span v-if="t.summary.regression">含升级回归第 {{ t.summary.regressionRounds.join('、') }} 轮</span>
                    <span v-else>没有升级回归</span>
                    · 干预 {{ t.summary.interventions }} 处 · 缺陷 {{ t.summary.defects.length }} 项 ·
                    澄清
                    <span v-if="t.summary.clarifications == null" class="tag t-warn" style="font-size: 9px">判不了</span>
                    <span v-else class="mono">{{ t.summary.clarifications }}</span>
                  </div>
                  <div v-if="t.summary.clarifications == null && t.summary.clarificationNote" class="small muted">
                    {{ t.summary.clarificationNote }}
                  </div>
                </template>
                <table v-if="t.rows.known" class="arch-table" style="margin-top: 4px">
                  <thead>
                    <tr><th>轮</th><th>得分</th><th>结论</th><th>盲测</th><th>回归</th><th>缺陷</th><th>阻断</th><th>干预</th></tr>
                  </thead>
                  <tbody>
                    <tr v-for="(r, n) in t.rows.rows" :key="'rr-' + t.id + '-' + n">
                      <td class="small">{{ r.roundLabel }}<span v-if="r.rework" class="tag t-warn" style="font-size: 9px; margin-left: 4px">返工</span></td>
                      <td class="mono small">{{ r.scoreLabel }}</td>
                      <td><span class="tag" :class="r.passed ? 't-ok' : 't-err'" style="font-size: 9px">{{ r.passed ? '通过' : '未通过' }}</span></td>
                      <td class="small">{{ r.blindLabel }}</td>
                      <td class="small">{{ r.regression ? '回归 ' + r.regressionOf : '—' }}</td>
                      <td class="mono small">{{ r.defects.join('、') || '—' }}</td>
                      <td class="mono small">{{ r.blocking }}</td>
                      <td class="mono small">{{ r.interventions }}</td>
                    </tr>
                  </tbody>
                </table>
                <div v-else class="small muted">{{ t.rows.text }}</div>
              </div>
            </div>
          </div>

          <!-- 未登记案例的轮次表：能算，但不当作已登记案例。 -->
          <div v-if="unregisteredRounds.length" class="arch-box" style="margin-top: 6px" data-testid="ad-rounds-unregistered-tables">
            <div class="arch-box-h">未登记案例的轮次表（{{ unregisteredRounds.length }} 个）</div>
            <div v-for="u in unregisteredRounds" :key="'ur-' + u.id" class="ad-issue">
              <span class="mono small">{{ u.id }}</span>
              <span class="small muted">{{ u.summary.summary }}</span>
            </div>
          </div>

          <!-- 登记案例：只提交「这份案例是什么」。 -->
          <div class="arch-box" style="margin-top: 6px" data-testid="ad-rounds-register">
            <div class="arch-box-h">登记案例</div>
            <div v-if="roundView && !roundView.canRegister" class="small muted" data-testid="ad-rounds-register-blocked">
              {{ roundView.registerBlocked || '当前会话不能登记案例' }}
            </div>
            <div class="row wrap" style="gap: 6px; margin: 6px 0">
              <input v-model="caseForm.id" class="ad-input" placeholder="案例 ID（必填）" data-testid="ad-case-id" />
              <input v-model="caseForm.name" class="ad-input" placeholder="名称" />
              <select v-model="caseForm.kind" class="ad-select" data-testid="ad-case-kind">
                <option value="design_reference">参考原型</option>
                <option value="business_brd">脱敏业务 BRD</option>
                <option value="blind">盲测</option>
              </select>
              <input v-model="caseForm.source" class="ad-input" placeholder="来源（文件 / 提供人 / 时间）" />
            </div>
            <div class="row wrap" style="gap: 6px; margin: 6px 0">
              <input v-model="caseForm.brdVersion" class="ad-input" style="width: 120px" placeholder="BRD 版本" />
              <input v-model="caseForm.brdText" class="ad-input" style="flex: 1" placeholder="BRD 正文（留空则取项目当前 BRD）" />
            </div>
            <textarea
              v-model="caseForm.assertions"
              class="ad-input"
              style="width: 100%; min-height: 64px"
              placeholder="封存断言（每行一条：ID | 类别 | 判据 | 期望；类别 critical_path / rejection / exception）"
              data-testid="ad-case-assertions"
            />
            <div class="row wrap" style="gap: 6px; margin-top: 6px">
              <button class="btn small primary" :disabled="roundBusy || !(roundView && roundView.canRegister)" data-testid="ad-case-submit" @click="submitEvalCase">
                登记案例
              </button>
              <span class="small muted">盲测案例必须封存至少一条关键路径与一条拒绝或异常断言；已用过的案例不能登记成盲测。</span>
            </div>
            <div v-if="roundView && roundView.guidelines && roundView.guidelines.length" class="small muted" style="margin-top: 6px" data-testid="ad-rounds-guidelines">
              <div v-for="(g, n) in roundView.guidelines" :key="'g-' + n">· {{ g }}</div>
            </div>
          </div>
        </template>
      </section>

      <!-- 9.5 反查（T12）：证据矩阵按需求分组，缺失 / 多余 / 偏离 / 未验证 / 判不了各有着色。 -->
      <section v-else-if="tab === 'traceback'" class="ad-sec" data-testid="ad-sec-traceback">
        <div v-if="tbError" class="small" style="color: var(--warn-2)" data-testid="ad-traceback-error">
          判不了：{{ tbError }}
        </div>
        <template v-else>
          <div class="arch-box" :class="tbBanner.known ? '' : 'ad-warn'" data-testid="ad-traceback-banner">
            <div class="arch-box-h">
              构建后反查
              <span class="tag" :class="tbBanner.tone" data-testid="ad-traceback-state">{{ tbBanner.state }}</span>
              <span v-if="tbView && tbView.codeVersion" class="mono small" style="margin-left: 6px">
                代码 {{ tbView.codeVersion }} · 提交 {{ tbView.commitNo || '判不了' }} · 测试 {{ tbView.testCommit || '判不了' }}
              </span>
            </div>
            <div class="small muted" data-testid="ad-traceback-detail">{{ tbBanner.detail }}</div>
            <div v-if="tbBanner.code" class="small" style="margin-top: 4px">
              <span class="mono">{{ tbBanner.code }}</span>
              <span class="small muted" style="margin-left: 6px">{{ tbBanner.gateDetail }}</span>
            </div>
            <div v-if="tbView && tbView.rows && tbView.rows.length" class="small muted" style="margin-top: 4px">
              绑定：AD {{ (tbView.binding || {}).adVersion || '判不了' }} · AT {{ (tbView.binding || {}).atVersion || '—' }} ·
              BRD {{ (tbView.binding || {}).brdVersion || '—' }} ·
              记录 {{ tbView.id || '还没落记录' }}
            </div>
          </div>

          <!-- 维度：判不了的维度单独标灰并给出原因，不并进「通过」。 -->
          <div class="arch-box" style="margin-top: 6px" data-testid="ad-traceback-dimensions">
            <div class="arch-box-h">比对维度（{{ tbDims.text }}）</div>
            <div v-if="!tbDims.known" class="small muted">{{ tbDims.text }}</div>
            <div v-for="d in tbDims.rows" :key="'tbd-' + d.key" class="ad-traceback-dim" :data-testid="'ad-traceback-dim-' + d.key">
              <span class="tag" :class="d.tone" style="font-size: 9px">{{ d.statusLabel }}</span>
              <span class="small" style="width: 96px">{{ d.label }}</span>
              <span class="small muted" style="flex: 1">{{ d.reason || d.note || '比对过 ' + d.compared + ' 个对象' }}</span>
              <span v-if="d.missing.length" class="small mono">缺：{{ d.missing.join('、') }}</span>
              <span v-if="d.extra.length" class="small mono">多：{{ d.extra.join('、') }}</span>
              <span v-if="d.deviated.length" class="small mono">偏：{{ d.deviated.join('、') }}</span>
              <span v-if="d.unverified.length" class="small mono">未验：{{ d.unverified.join('、') }}</span>
            </div>
          </div>

          <!-- 证据矩阵：需求 → 规则 → 聚合 → 接口 / 事件 / 表 → 代码位置 → 运行断言。 -->
          <div class="arch-box" style="margin-top: 6px" data-testid="ad-traceback-matrix">
            <div class="arch-box-h">证据矩阵（{{ tbRows.text }}）</div>
            <div v-if="!tbRows.known" class="small muted">{{ tbRows.text }}</div>
            <template v-else>
              <div v-for="g in tbRows.groups" :key="'tbg-' + (g.requirementId || 'orphan')" class="ad-traceback-group" :data-testid="'ad-traceback-group-' + (g.requirementId || 'orphan')">
                <div class="ad-sec-h">{{ g.title || g.requirementId }}</div>
                <div v-for="(r, n) in g.rows" :key="'tbr-' + (g.requirementId || 'orphan') + '-' + n" class="ad-traceback-row" :data-testid="'ad-traceback-row-' + (g.requirementId || 'orphan') + '-' + n">
                  <div class="row wrap" style="gap: 6px; align-items: center">
                    <span class="tag" :class="r.tone" style="font-size: 9px">{{ r.statusLabel }}</span>
                    <span v-if="r.routeLabel" class="tag" :class="r.route === 'design' ? 't-warn' : 't-gray'" style="font-size: 9px">{{ r.routeLabel }}</span>
                    <span v-if="r.aggregateId" class="mono small">{{ r.aggregateId }}</span>
                    <span v-if="r.businessRuleIds.length" class="small muted">规则 {{ r.businessRuleIds.join('、') }}</span>
                  </div>
                  <div class="small" style="margin-top: 2px">
                    <span v-if="r.apiKeys.length" class="mono">接口 {{ r.apiKeys.join('、') }} </span>
                    <span v-if="r.eventTopics.length" class="mono">事件 {{ r.eventTopics.join('、') }} </span>
                    <span v-if="r.tableIds.length" class="mono">表 {{ r.tableIds.join('、') }}</span>
                  </div>
                  <div v-if="r.codeLocations.length" class="small muted" style="margin-top: 2px">
                    代码位置：{{ r.codeLocations.map((l) => (l.file ? l.file + '#' : '') + (l.symbol || '') + '（' + l.kind + '）').join('；') }}
                  </div>
                  <div v-if="r.runtimeAssertions.length" class="small" style="margin-top: 2px">
                    运行断言：{{ r.runtimeAssertions.join('、') }}
                    <span v-if="r.unverifiedAssertions.length" class="ad-gap">（未验证 / 判不了：{{ r.unverifiedAssertions.join('、') }}）</span>
                  </div>
                  <div v-for="(i, k) in r.issues" :key="'tbi-' + n + '-' + k" class="small" style="margin-top: 2px">
                    <span class="mono small">{{ i.code }}</span>
                    <span class="small">{{ i.path }}：{{ i.text }}</span>
                  </div>
                </div>
              </div>
            </template>
          </div>

          <!-- 落记录：只填案例与备注；矩阵与结论由服务端重算。 -->
          <div class="arch-box" style="margin-top: 6px" data-testid="ad-traceback-record">
            <div class="arch-box-h">落一条反查记录</div>
            <div v-if="tbView && !tbView.canRecord" class="small muted" data-testid="ad-traceback-record-blocked">
              {{ tbView.recordBlocked || '当前会话不能落反查记录' }}
            </div>
            <div class="row wrap" style="gap: 6px; margin: 6px 0">
              <input v-model="tbCaseID" class="ad-input" placeholder="案例编号（必填）" data-testid="ad-traceback-case" />
              <input v-model="tbNote" class="ad-input" style="flex: 1" placeholder="备注（可选）" />
              <button class="btn small primary" :disabled="tbBusy || !(tbView && tbView.canRecord)" data-testid="ad-traceback-submit" @click="submitTraceback">
                记录这次反查
              </button>
            </div>
            <div class="small muted">
              打 tag 前必须有一条「通过且未失效」的反查记录；矩阵里的缺失 / 偏离回开发，多余回设计补契约并重新授权。
              不得为了通过而改低断言。
            </div>
          </div>
        </template>
      </section>

      <!-- 10. 校验 -->
      <section v-else-if="tab === 'check'" class="ad-sec" data-testid="ad-sec-check">
        <div class="small muted" style="margin-bottom: 6px">{{ gates.text }}</div>
        <div class="row wrap" style="gap: 6px; margin-bottom: 6px">
          <span v-for="g in gates.gates" :key="'gate-' + g.key" class="tag" :class="g.count ? 't-warn' : 't-ok'">
            {{ g.label }} {{ g.count }} 处阻断
          </span>
          <span v-if="gates.known" class="tag t-gray">草稿闸 {{ gates.draftBlocking }} 处（只记录不拦）</span>
        </div>
        <div v-if="!gates.known" class="small muted">{{ gates.text }}</div>
        <template v-else>
          <div class="arch-box" data-testid="ad-check-blocking">
            <div class="arch-box-h">阻断 {{ gates.blocking.length }}（在前）</div>
            <div v-for="(i, n) in gates.blocking" :key="'bk-' + n" class="ad-issue">
              <span class="tag t-err" style="font-size: 9px">{{ severityText(i.severity) }}</span>
              <span class="mono small">{{ i.path }}</span>
              <span class="small" style="flex: 1">{{ i.text }}</span>
              <span class="small muted">{{ blockTargets(i.blocks).join(' / ') }}</span>
            </div>
            <div v-if="!gates.blocking.length" class="small muted">没有阻断</div>
          </div>
          <div class="arch-box" style="margin-top: 6px" data-testid="ad-check-warnings">
            <div class="arch-box-h">提示 {{ gates.warnings.length }}（在后）</div>
            <div v-for="(i, n) in gates.warnings" :key="'wn-' + n" class="ad-issue">
              <span class="tag t-warn" style="font-size: 9px">{{ severityText(i.severity) }}</span>
              <span class="mono small">{{ i.path }}</span>
              <span class="small" style="flex: 1">{{ i.text }}</span>
              <span class="small muted">{{ blockTargets(i.blocks).join(' / ') }}</span>
            </div>
            <div v-if="!gates.warnings.length" class="small muted">没有提示</div>
          </div>
        </template>
        <div class="small muted" style="margin-top: 6px">
          判不了的地方：{{ coverage.known ? coverage.missing.map((b) => b.name).join('、') || '无' : '没有覆盖报告' }}。
          未确认的草稿按「草稿」显示，不复用已确认那一版的结论。
        </div>
      </section>

      <!-- 11. 分阶段设计 / 授权 -->
      <section v-else-if="tab === 'design'" class="ad-sec" data-testid="ad-sec-design">
        <div class="arch-box" data-testid="ad-authorization">
          <div class="arch-box-h">授权 · <span class="tag" :class="authInfo.tone">{{ authInfo.state }}</span></div>
          <div class="small muted">{{ authInfo.detail }}</div>
          <div class="row wrap" style="gap: 6px; margin-top: 6px">
            <button class="btn small primary" :disabled="busy || readonly || !actions.canAuthorize" @click="authorize">
              授权这一版
            </button>
            <button class="btn small" :disabled="busy || readonly || !actions.canRevokeAuthorization" @click="revokeAuthorization">
              撤销授权
            </button>
            <button
              v-for="g in rollbackChoices"
              :key="'rb-' + g.grantId"
              class="btn small"
              :disabled="busy || readonly || !actions.canRollback"
              @click="rollbackTo(g.adVersion)"
            >回退到 AD {{ g.adVersion }}</button>
            <button class="btn small" :disabled="busy || readonly || !actions.canTransitionToStrict" @click="transitionToStrict"
              data-testid="ad-transition-strict">
              转严格口径
            </button>
            <button class="btn small" :disabled="busy || readonly || !actions.canConfirmObjects" @click="confirmAllObjects">
              对象级确认
            </button>
            <button class="btn small" :disabled="busy || readonly || !actions.canRevokeConfirm" @click="revokeConfirm">
              撤销确认
            </button>
          </div>
          <div v-if="actions.reason && Object.keys(actions.reason).length" class="small muted" style="margin-top: 4px">
            <div v-for="(why, key) in actions.reason" :key="'why-' + key">{{ key }}：{{ why }}</div>
          </div>
          <div class="arch-box-h" style="margin-top: 8px">授权历史（{{ grants.length }}）</div>
          <div v-for="g in grants" :key="'grant-' + g.grantId" class="arch-row">
            <span class="mono small">{{ g.grantId }}</span>
            <span class="small muted">AD {{ g.adVersion }} · {{ g.by }} · {{ g.at }}</span>
            <span class="tag" :class="g.revoked ? 't-err' : g.superseded ? 't-gray' : 't-ok'" style="font-size: 9px">{{ g.state }}</span>
            <span v-if="g.revokeReason" class="small muted">原因 {{ g.revokeReason }}</span>
            <span v-if="g.supersededBy" class="small muted">被 {{ g.supersededBy }} 取代</span>
          </div>
          <div v-if="!grants.length" class="small muted">还没有授权历史</div>
        </div>

        <div class="arch-box" style="margin-top: 8px" data-testid="ad-design-runs">
          <div class="arch-box-h">系统架构师（分阶段设计 A–F）</div>
          <div class="row wrap" style="gap: 6px">
            <select v-model="brdPick" class="ad-select">
              <option value="">当前 BRD{{ brdVersion ? '（' + brdVersion + '）' : '' }}</option>
              <option v-for="b in brdVersions" :key="'brdv-' + b.v" :value="b.v">BRD {{ b.v }}</option>
            </select>
            <button class="btn small primary" :disabled="!project || busy" @click="startRun">启动设计</button>
            <button v-if="runMeta.known && runMeta.canResume" class="btn small" @click="resumeRun"
              data-testid="ad-run-resume">
              从阶段 {{ runMeta.stage }} 重试
            </button>
            <button v-if="runMeta.known && runMeta.canCancel" class="btn small danger" @click="cancelRun"
              data-testid="ad-run-cancel">
              取消运行
            </button>
            <button class="btn small" :disabled="!activeRun" @click="loadDiff" data-testid="ad-run-diff">看差异</button>
          </div>
          <div v-if="runsError" class="small" style="color: var(--warn-2)">判不了：{{ runsError }}</div>
          <div v-else-if="!project" class="small muted">还没有选中项目：分阶段设计按项目运行</div>
          <template v-else>
            <div class="row wrap" style="gap: 6px; margin-top: 6px">
              <button
                v-for="r in runs"
                :key="'run-' + (r.run || {}).runId"
                type="button"
                class="btn tiny"
                :class="{ primary: activeRun && (r.run || {}).runId === (activeRun.run || {}).runId }"
                @click="pickRun((r.run || {}).runId)"
              >{{ (r.run || {}).runId }} · {{ (r.run || {}).state }}</button>
              <span v-if="!runs.length" class="small muted">这个项目还没有设计运行</span>
            </div>
            <template v-if="activeRun">
              <div class="row wrap" style="gap: 6px; margin-top: 6px" data-testid="ad-run-state">
                <span class="tag" :class="runMeta.tone">{{ runMeta.text }}</span>
                <span class="small muted">当前阶段 {{ runMeta.stage || '—' }} · BRD {{ (activeRun.run || {}).brdVersion || '—' }}</span>
                <span v-if="runMeta.detail" class="small" style="color: var(--warn-2)">{{ runMeta.detail }}</span>
              </div>
              <div class="ad-stages">
                <div v-for="s in stages" :key="'stage-' + s.stage" class="ad-stage" :class="'s-' + s.state">
                  <div class="small" style="font-weight: 600">{{ s.stage }}</div>
                  <div class="small muted">{{ s.state }}</div>
                  <div v-if="s.corrections" class="small muted">修正 {{ s.corrections }} 轮</div>
                </div>
              </div>
            </template>
          </template>
        </div>

        <div class="arch-box" style="margin-top: 8px" data-testid="ad-design-diff">
          <div class="arch-box-h">阶段差异预览 · {{ diffView.text }}</div>
          <div v-if="diffError" class="small" style="color: var(--warn-2)">{{ diffError }}</div>
          <div v-else-if="!diff" class="small muted">点「看差异」读这次运行两个阶段之间的字段变化</div>
          <template v-else-if="diffView.known">
            <div v-for="(r, n) in diffView.rows" :key="'diff-' + n" class="arch-row" :style="{ paddingLeft: 6 + r.depth * 14 + 'px' }">
              <span class="tag" :class="r.kind === 'added' ? 't-ok' : r.kind === 'removed' ? 't-err' : 't-warn'" style="font-size: 9px">{{ r.kind }}</span>
              <span class="mono small">{{ r.path }}</span>
              <span class="small muted">{{ r.changes.map((c) => c.field + '：' + (c.before || '—') + ' → ' + (c.after || '—')).join('；') }}</span>
            </div>
            <div v-if="!diffView.rows.length" class="small muted">两个阶段没有差异</div>
          </template>
          <div v-else class="small muted">{{ diffView.text }}</div>
        </div>

        <div class="small muted" style="margin-top: 6px">
          本机没有真实模型凭据时，分阶段设计只能验接口与页面状态，不能说明生成质量。
        </div>
      </section>
    </template>

    <!-- 编辑抽屉：盖过图与卡片（z-index 高于卡片与图），Esc 关闭。 -->
    <div v-if="drawer" class="arch-drawer-mask" data-testid="ad-drawer" @click.self="closeDrawer">
      <div class="arch-drawer" role="dialog" aria-modal="true">
        <div class="row" style="gap: 8px; margin-bottom: 8px">
          <h4 style="margin: 0; font-size: 12.5px">
            编辑 {{ drawer.kind }} {{ drawer.id || '（新增）' }}
          </h4>
          <span class="spacer" />
          <button class="btn tiny" @click="closeDrawer" data-testid="ad-drawer-close">关闭 ×</button>
        </div>
        <div v-if="drawerError" class="small" style="color: var(--err-2); margin-bottom: 6px">{{ drawerError }}</div>
        <div class="arch-fields">
          <label v-for="(val, key) in drawer.body" :key="'f-' + key" class="arch-field">
            <span class="small muted">{{ key }}</span>
            <input v-if="typeof val === 'string'" v-model="drawer.body[key]" class="ad-input" />
            <input v-else-if="typeof val === 'number'" v-model.number="drawer.body[key]" class="ad-input" type="number" />
            <input v-else-if="typeof val === 'boolean'" v-model="drawer.body[key]" class="ad-input" type="checkbox" />
            <textarea v-else v-model="adJSON[key]" class="ad-input ad-textarea" @input="syncJSON(key)" />
          </label>
        </div>
        <div class="row" style="gap: 6px; margin-top: 8px">
          <button class="btn small primary" :disabled="drawerBusy" @click="saveDrawer" data-testid="ad-drawer-save">
            保存为新草稿
          </button>
          <button class="btn small" :disabled="drawerBusy" @click="closeDrawer">取消</button>
          <span class="small muted">只回传改过的字段，其余保持原值；确认状态只能靠确认 / 撤销确认改变。保存落一版未确认草稿。</span>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* AD 设计视图（Gitee #IL48ZS P8）：只用 app.css 的 token，明暗都由 token 负责。 */
.arch-tabs {
  display: flex;
  flex-wrap: wrap;
  gap: 22px;
  padding: 0;
  border-radius: 0;
  background: transparent;
  border: 0;
  border-bottom: 1px solid var(--ad-line, var(--line-a));
  margin-bottom: 10px;
}
.arch-tab {
  border: 0;
  border-bottom: 2px solid transparent;
  margin-bottom: -1px;
  background: transparent;
  color: var(--ad-dim, var(--tx-7));
  font-size: 12.5px;
  padding: 8px 1px;
  border-radius: 0;
  cursor: pointer;
}
.arch-tab.on {
  background: transparent;
  color: var(--ad-accent, #c45120);
  border-bottom-color: var(--ad-accent, #c45120);
  font-weight: 600;
}
.ad-sec {
  min-width: 0;
  color: var(--ad-ink, var(--tx-2));
}
.ad-sec-h {
  font-size: 12.5px;
  color: var(--ad-ink, var(--tx-2b));
  font-weight: 600;
  margin-bottom: 4px;
}
.arch-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(260px, 1fr));
  gap: 8px;
}
.arch-box {
  border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 9px;
  padding: 10px 12px;
  background: var(--ad-wash, var(--bg-inset));
  min-width: 0;
}
.arch-box-h {
  font-size: 11px;
  color: var(--tx-6);
  margin-bottom: 4px;
}
.ad-pbc-card {
  border: 1px solid var(--ad-line, var(--line-c));
  border-top: 3px solid var(--ad-accent, #d96738);
  border-radius: 9px;
  padding: 10px 12px;
  background: var(--ad-paper, var(--bg-card));
  box-shadow: var(--ad-shadow-sm, none);
}
.arch-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 2px 0;
  min-width: 0;
}
.ad-sub {
  border-top: 1px dashed var(--line-a);
  padding: 4px 0;
}
.ad-diagram {
  min-height: 80px;
  max-height: 460px;
  overflow: auto;
  border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 10px;
  background: var(--ad-canvas, var(--bg-scr));
  padding: 10px;
}
.ad-diagram :deep(svg) {
  max-width: 100%;
  height: auto;
}
.ad-json {
  margin-top: 6px;
}
.ad-pre {
  margin: 6px 0 0;
  max-height: 220px;
  overflow: auto;
  background: var(--bg-code);
  border: 1px solid var(--line-f);
  border-radius: 8px;
  padding: 8px 10px;
  font-family: "SF Mono", Menlo, monospace;
  font-size: 10.5px;
  color: var(--tx-4);
}
.ad-warn {
  border: 1px solid var(--line-warn2);
  background: var(--bg-warn-soft2);
  border-radius: 8px;
  padding: 6px 9px;
  margin-top: 6px;
  font-size: 11.5px;
  color: var(--warn-2);
}
.arch-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 11.5px;
}
.arch-table th,
.arch-table td {
  border-bottom: 1px solid var(--line-e);
  padding: 4px 6px;
  text-align: left;
  vertical-align: top;
}
.arch-table th {
  color: var(--tx-7);
  font-weight: 600;
}
.ad-gap {
  color: var(--warn-2);
}
/* 反查分区（T12）：维度行与矩阵行只按服务端给的状态上色，
   五种状态各有自己的色：ok 绿、missing/deviated 红、extra 琥珀、unverified 橙、unknown 灰。 */
.ad-traceback-dim {
  display: flex;
  align-items: baseline;
  gap: 6px;
  padding: 3px 0;
  border-top: 1px dashed var(--line-a);
}
.ad-traceback-group {
  margin-top: 6px;
}
.ad-traceback-row {
  border-top: 1px dashed var(--line-a);
  padding: 5px 0;
}
/* 评测分区（T11）：记分条只按服务端给的 score/weight 画宽度，
   颜色只区分「拿满」「没拿满」「整维判不了」，不做别的判定。 */
.ad-eval-dim {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 3px 0;
}
.arch-bar {
  flex: 1;
  height: 8px;
  border-radius: 4px;
  background: var(--bg-inset);
  border: 1px solid var(--line-e);
  overflow: hidden;
}
.arch-bar-fill {
  display: block;
  height: 100%;
  background: var(--warn-2);
}
.arch-bar-fill.s-ok {
  background: var(--ok-2, var(--line-ok3));
}
.arch-bar-fill.s-gray {
  background: var(--tx-7);
}
.ad-eval-row {
  border-top: 1px dashed var(--line-a);
  padding: 6px 0;
}
.ad-eval-row.s-unjudged {
  background: var(--bg-warn-soft2);
  border-radius: 8px;
  padding: 6px;
}
.ad-eval-check {
  display: flex;
  align-items: baseline;
  gap: 6px;
  padding: 3px 0;
  border-top: 1px dashed var(--line-a);
}
.ad-issue {
  display: flex;
  align-items: baseline;
  gap: 6px;
  padding: 3px 0;
  border-top: 1px dashed var(--line-a);
}
.ad-stages {
  display: flex;
  gap: 6px;
  margin-top: 6px;
}
.ad-stage {
  flex: 1;
  border: 1px solid var(--line-e);
  border-radius: 8px;
  padding: 6px 8px;
  background: var(--bg-inset);
  text-align: center;
}
.ad-stage.s-done {
  border-color: var(--line-ok3);
  background: var(--bg-ok-soft3);
}
.ad-stage.s-failed {
  border-color: var(--line-err3);
  background: var(--bg-err-soft3);
}
.ad-stage.s-corrected {
  border-color: var(--line-warn2);
  background: var(--bg-warn-soft2);
}
.ad-select,
.ad-input {
  background: var(--bg-btn);
  border: 1px solid var(--line-h);
  border-radius: 6px;
  color: var(--tx-2);
  font-size: 11.5px;
  padding: 4px 7px;
  min-width: 0;
}
.ad-textarea {
  min-height: 60px;
  font-family: "SF Mono", Menlo, monospace;
}
.arch-fields {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 52vh;
  overflow: auto;
}
.arch-field {
  display: grid;
  grid-template-columns: 120px 1fr;
  gap: 8px;
  align-items: start;
}
/* 抽屉必须盖得住图与卡片：mask 110 高于 modal(60) 与 toast(80) 之外的一切；
   抽屉本体在 mask 之上。 */
.arch-drawer-mask {
  position: fixed;
  inset: 0;
  background: var(--mask);
  z-index: 110;
  display: flex;
  justify-content: flex-end;
  backdrop-filter: blur(2px);
}
.arch-drawer {
  width: min(520px, 92vw);
  height: 100%;
  overflow: auto;
  background: var(--bg-modal);
  border-left: 1px solid var(--line-i);
  padding: 14px 16px;
  box-shadow: 0 24px 60px var(--shadow-1);
  z-index: 111;
}
.concept-tone-tag {
  border-left: 3px solid var(--tone, #8d99aa);
  background: color-mix(in srgb, var(--tone, #8d99aa) 16%, var(--bg-card));
  color: color-mix(in srgb, var(--tone, #8d99aa) 82%, var(--tx-2));
}
.concept-tone-tag.tone0 { --tone: #dc6797; }
.concept-tone-tag.tone1 { --tone: #edab36; }
.concept-tone-tag.tone2 { --tone: #40a473; }
.concept-tone-tag.tone3 { --tone: #489ada; }
.concept-tone-tag.tone-unknown { --tone: #8d99aa; color: var(--tx-6); }
</style>
