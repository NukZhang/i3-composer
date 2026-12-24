<script setup>
// PBC AD 全功能视图（Gitee #IL4HNO）：PBC 下钻默认呈现的 8 个分区。
//
// 分区：PBC 架构 / 领域模型 / 物理模型 / 南北向接口 / 东西向接口 / 事件清单 /
// 域内时序 / 设计检查。数据全部来自 GET /api/artifacts/ad-design（沿用既有服务端
// 视图与关系推导），页面只做摆图与抽屉；新增/编辑/删除走 PUT /api/artifacts/ad-structure
// 的 action=update（块级补丁 / 条目级 $delete），每次保存落一版未确认草稿，
// 授权清除与确认保护由服务端处理。
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue';
import { S, refresh, toast } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import ADSequenceDiagram from './ADSequenceDiagram.vue';
import PBCArchGraph from './PBCArchGraph.vue';
import { pbcSequenceModel } from '../adSequence.js';
import { routeErEdges } from '../adErRouter.js';
import {
  authorizationSummary,
  coverageRows,
  grantRows,
  sourceNote,
} from '../adDesign.js';
import {
  activePBCGroup,
  aggregateTrace,
  apiDetailRows,
  apiList,
  checkSeverityText,
  designCheckRows,
  domainModel,
  eventDetailRows,
  eventList,
  filterDomainEdges,
  listOf,
  pbcArchitecture,
  pbcGroupsOf,
  physicalModel,
  sequenceList,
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
];

const view = ref(null);
const error = ref('');
const busy = ref(false);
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
const selApiId = ref('');
const selEventId = ref('');
const selSeqId = ref('');
const openPhysical = ref({});
const domainDetail = ref(null);
const editDrawer = ref(null);
const editError = ref('');
const editBusy = ref(false);
const editJSON = reactive({});

const groups = computed(() => pbcGroupsOf(view.value));
const activeGroup = computed(() => activePBCGroup(view.value, pbcId.value));
const currentPBC = computed(() => (activeGroup.value && activeGroup.value.pbc) || {});
const currentPbcID = computed(() => currentPBC.value.id || pbcId.value || '');
const arch = computed(() => pbcArchitecture(view.value, pbcId.value));
const domainGraph = computed(() => domainModel(view.value, pbcId.value));
const filteredDomainEdges = computed(() => filterDomainEdges(domainGraph.value.edges, relationFilter.value));
const board = computed(() => buildDomainBoard(domainGraph.value.groups, filteredDomainEdges.value));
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
const selectedApi = computed(() => {
  const list = tab.value === 'api-ew' ? ewApis.value.items : nsApis.value.items;
  return list.find((a) => apiKey(a) === selApiId.value) || list[0] || null;
});
const selectedEvent = computed(() => {
  const all = [...evs.value.published, ...evs.value.subscribed, ...evs.value.unlabeled];
  return all.find((e) => eventKey(e) === selEventId.value) || all[0] || null;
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
  return a.id || `${a.method || ''} ${a.path || ''}`;
}
function eventKey(e) {
  if (!e) return '';
  return e.id || `${e.topic || ''}|${e.direction || ''}`;
}
function itemKey(o, i) {
  return (o && (o.id || o.name)) || `item-${i}`;
}

async function load() {
  const preview = props.previewSource;
  if (preview && preview.project && preview.pbcId) {
    try {
      const out = await api.adOverviewCandidate(preview.project, preview.pbcId, preview.runId);
      view.value = out;
      error.value = '';
      const gs = pbcGroupsOf(out);
      pbcId.value = gs.length ? ((gs[0].pbc || {}).id || '') : (preview.pbcId || '');
      const open = {};
      for (const g of out.pbcGroups || []) open[(g.pbc || {}).id || ''] = true;
      if (!Object.keys(openPhysical.value).length) openPhysical.value = open;
      if (!selSeqId.value && (out.sequences && out.sequences.pbc || []).length) selSeqId.value = out.sequences.pbc[0].id || '';
    } catch (e) {
      view.value = null;
      error.value = e.message;
    }
    return;
  }
  if (!props.unit) {
    view.value = null;
    error.value = '';
    return;
  }
  try {
    const out = await api.adDesign(props.unit);
    view.value = out;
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
    view.value = null;
    error.value = e.message;
  }
}

watch(() => [props.unit, S.tick, props.previewSource && props.previewSource.project, props.previewSource && props.previewSource.pbcId, props.previewSource && props.previewSource.runId], () => { load(); }, { immediate: true });
watch(selApiId, () => {});
watch(() => [tab.value, nsApis.value.items.length, ewApis.value.items.length], () => {
  const list = tab.value === 'api-ew' ? ewApis.value.items : nsApis.value.items;
  if (list.length && !list.some((a) => apiKey(a) === selApiId.value)) {
    selApiId.value = apiKey(list[0]);
  }
});
watch(domainGraph, () => {
  if (domainDetail.value) {
    const found = domainGraph.value.groups.find((g) => g.key === domainDetail.value.aggregateKey);
    if (!found) domainDetail.value = null;
  }
});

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

// ---------- 写操作（沿用既有授权/回退入口） ----------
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
  tab.value = key;
  archReturn.value = false;
  externalApiDetail.value = null;
  externalEventDetail.value = null;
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
    selApiId.value = apiKey(hit);
    tab.value = hit.direction === 'east_west' ? 'api-ew' : 'api-ns';
    externalApiDetail.value = null;
    externalEventDetail.value = null;
    archReturn.value = true;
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
    selEventId.value = eventKey(hit);
    externalEventDetail.value = null;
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
function openAggregateDetail(group, item, kind) {
  if (!group) return;
  domainDetail.value = {
    aggregateKey: group.key,
    kind: kind || 'aggregate',
    item: item || group.aggregate,
    aggregate: group.aggregate,
  };
}
function openDomainDetail(edge) {
  if (!edge || !edge.record) return;
  const rec = edge.record;
  if (rec.aggregate) {
    domainDetail.value = {
      aggregateKey: rec.aggregate.id || '', kind: rec.kind || 'object',
      item: rec.item || null, aggregate: rec.aggregate,
    };
  }
}
function selectNode(node) {
  if (!node) return;
  const g = domainGraph.value.groups.find((x) => x.key === node.aggregateKey)
    || domainGraph.value.groups.find((x) => x.objects.some((o) => o.key === node.key));
  if (!g) return;
  if (node.type === 'root') {
    domainDetail.value = { aggregateKey: g.key, kind: 'aggregate', item: g.aggregate, aggregate: g.aggregate };
    return;
  }
  domainDetail.value = { aggregateKey: g.key, kind: node.type, item: node.record, aggregate: g.aggregate };
}
const detailTrace = computed(() => {
  if (!domainDetail.value) return { tables: [], apis: [], events: [], at: [], missing: [] };
  return aggregateTrace(view.value, pbcId.value, domainDetail.value.aggregate);
});
const detailAggregate = computed(() => domainDetail.value && domainDetail.value.aggregate);
function closeDetail() {
  domainDetail.value = null;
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
  }
});
if (typeof window !== 'undefined') window.addEventListener('resize', onErResize);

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

// Board 布局：聚合分组 + 根/成员节点 + 过滤后的边（实线聚合内 / 虚线跨聚合 / 事件）。
function buildDomainBoard(groups, edges) {
  const width = 960;
  const nodeMap = new Map();
  const boxes = [];
  const nodes = [];
  let y = 12;
  for (const g of groups) {
    const members = g.objects.slice(1);
    const h = 58 + Math.max(1, members.length) * 46 + 8;
    const box = { key: g.key, title: g.label, sub: g.sub, x: 12, y, w: 936, h };
    boxes.push(box);
    const rootNode = {
      ...g.root, x: box.x + 20, y: y + 62, w: 156, h: 36,
      style: { left: box.x + 20 + 'px', top: y + 62 + 'px', width: 156 + 'px', height: 36 + 'px' },
      groupKey: g.key,
    };
    nodes.push(rootNode);
    nodeMap.set(rootNode.key, rootNode);
    members.forEach((o, j) => {
      const n = {
        ...o, x: box.x + 468, y: y + 46 + j * 46, w: 300, h: 36,
        style: { left: box.x + 468 + 'px', top: y + 46 + j * 46 + 'px', width: 300 + 'px', height: 36 + 'px' },
        groupKey: g.key,
      };
      nodes.push(n);
      nodeMap.set(n.key, n);
    });
    y += h + 14;
  }
  const paths = [];
  for (const e of edges) {
    const a = nodeMap.get(e.from);
    let b = nodeMap.get(e.to);
    if (e.kind === 'reference' && b && b.key.endsWith('#root')) {
      // 跨聚合引用从源根节点右侧走一道弧线到目标根节点左侧。
    }
    if (!a || !b) continue;
    const ax = a.x + a.w;
    const ay = a.y + a.h / 2;
    const bx = b.x;
    const by = b.y + b.h / 2;
    let d;
    if (Math.abs(by - ay) < 4) {
      d = `M${ax} ${ay} H${bx}`;
    } else if (e.kind === 'reference') {
      const lane = width - 12;
      d = `M${ax} ${ay} C${lane} ${ay} ${lane} ${by} ${bx + 60} ${by}`;
    } else {
      const cx = ax + 80;
      d = `M${ax} ${ay} C${cx} ${ay} ${bx - 90} ${by} ${bx} ${by}`;
    }
    paths.push({
      ...e, d, dashed: e.kind !== 'internal',
      className: e.kind === 'internal' ? 'solid' : e.kind === 'reference' ? 'dashed' : 'event',
      labelX: (ax + bx) / 2, labelY: (ay + by) / 2 - 5,
    });
  }
  return { width, height: Math.max(y, 80), boxes, nodes, paths };
}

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
      <h3>PBC AD · {{ currentPBC.name || '本单元' }}</h3>
      <span class="spacer" />
      <span class="tag" :class="source.tone" data-testid="ad-pbc-source">{{ source.text }}</span>
      <span class="small muted" data-testid="ad-pbc-version">{{ view ? 'AD ' + view.version : '' }}</span>
    </div>

    <div v-if="view && (view.candidate || view.source === 'design_draft')" class="small ad-candidate-note" data-testid="ad-pbc-candidate-note">
      候选 PBC · 设计草案（只读）：来自完成的设计快照；尚未绑定交付单元，绑定不会自动确认或授权。
    </div>
    <div v-if="error" class="small ad-warn" data-testid="ad-pbc-error">
      判不了：{{ error }}
    </div>
    <template v-else-if="view">
      <div class="row wrap ad-pbc-strip" data-testid="ad-pbc-coverage">
        <span class="tag" :class="coverage.known ? 't-gray' : 't-warn'">{{ coverage.text }}</span>
        <span class="tag" :class="authInfo.tone" data-testid="ad-pbc-auth-state">{{ authInfo.state }}</span>
        <span class="small muted">{{ authInfo.detail }}</span>
        <span class="spacer" style="flex: 1" />
        <span class="small muted">契约级授权 · 未授权契约不进代码生成上下文</span>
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

      <!-- 2. 领域模型 -->
      <section v-else-if="tab === 'aggregate'" class="ad-sec" data-testid="ad-sec-aggregate">
        <div class="row wrap legend4">
          <span class="tone0">时标与凭证</span>
          <span class="tone1">角色</span>
          <span class="tone2">参与方、地点与物品</span>
          <span class="tone3">描述</span>
          <span class="spacer" style="flex: 1" />
          <select v-model="relationFilter" class="ad-select" aria-label="领域关系筛选" data-testid="ad-domain-relation-filter">
            <option value="all">全部关系</option>
            <option value="internal">聚合内关系</option>
            <option value="reference">跨聚合 ID 引用</option>
            <option value="event">领域事件</option>
          </select>
          <button type="button" class="btn tiny" :disabled="readonly" data-testid="ad-add-aggregate" @click="openEdit('aggregate', null)">＋ 新增聚合</button>
        </div>
        <div class="small muted" style="margin-bottom: 4px">
          实线 聚合内对象 · 虚线 ID 引用（非外键） · 橙色 领域事件 · 点击对象查看规则与追溯
        </div>
        <div v-if="!domainGraph.groups.length" class="small muted" data-testid="ad-domain-empty">未登记聚合（判不了）</div>
        <div
          v-else
          class="ad-model-board"
          :style="{ width: board.width + 'px', height: board.height + 'px' }"
          data-testid="ad-domain-board"
        >
          <div v-for="b in board.boxes" :key="'box-' + b.key" class="model-group" :style="{ left: b.x + 'px', top: b.y + 'px', width: b.w + 'px', height: b.h + 'px' }">
            <button type="button" class="group-title" data-testid="ad-domain-aggregate-title" @click="openAggregateDetail(domainGraph.groups.find((g) => g.key === b.key), null, 'aggregate')">
              <strong>{{ b.title }}</strong>　<small>{{ b.sub }}</small>
            </button>
          </div>
          <svg class="ad-model-edges" :viewBox="`0 0 ${board.width} ${board.height}`" :width="board.width" :height="board.height">
            <defs>
              <marker id="ad-tip" markerWidth="6" markerHeight="6" refX="5.8" refY="3" orient="auto">
                <path fill="currentColor" d="M0 0L6 3L0 6Z" />
              </marker>
            </defs>
            <g v-for="(e, i) in board.paths" :key="'edge-' + i" :class="'ad-edge ' + e.className" :data-kind="e.kind">
              <path :d="e.d" fill="none" :stroke-dasharray="e.dashed ? '6 4' : null" marker-end="url(#ad-tip)" />
              <text :x="e.labelX" :y="e.labelY">{{ e.label }}</text>
            </g>
          </svg>
          <button
            v-for="n in board.nodes"
            :key="'node-' + n.key"
            type="button"
            class="ad-node"
            :class="'kind-' + n.type"
            :style="n.style"
            :title="(n.label || '') + ' · ' + (n.sub || '')"
            :data-testid="'ad-domain-node-' + n.type"
            @click="selectNode(n)"
          >
            <b>{{ n.label }}</b>
            <span>{{ n.sub }}</span>
          </button>
        </div>
        <div class="ad-edge-legend small muted">
          <span>实线：聚合内关系</span> · <span>虚线：跨聚合 ID 引用</span> · <span>橙色虚线：领域事件</span>
          · 当前显示 {{ board.paths.length }} / {{ domainGraph.edges.length }} 条边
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
        <div class="ad-catalog">
          <div class="ad-directory" data-testid="ad-api-catalog">
            <template v-for="src in [tab === 'api-ew' ? ewApis : nsApis]" :key="'dir-' + tab">
              <div class="dir-group">
                <strong class="small">{{ currentPBC.name || '本单元' }} <small class="muted">{{ tab === 'api-ns' ? nsApis.items.length : ewApis.items.length }} 条</small></strong>
                <button
                  v-for="(a, i) in src.items"
                  :key="'ai-' + itemKey(a, i)"
                  type="button"
                  class="dir-item"
                  :class="{ on: selectedApi && apiKey(selectedApi) === apiKey(a) }"
                  data-testid="ad-api-item"
                  :data-api="apiKey(a)"
                  @click="selApiId = apiKey(a)"
                >
                  <i class="mono">{{ a.method || 'API' }}</i> {{ a.name || a.path }}
                </button>
                <div v-if="!src.items.length" class="small muted" style="padding: 4px">
                  {{ tab === 'api-ns' ? '没有登记南北向接口' : '没有登记东西向接口（跨 PBC 协作没有登记）' }}
                </div>
                <div v-if="src.unlabeled.length" class="dir-group">
                  <strong class="small" style="color: var(--warn-2)">未标方向（判不了）{{ src.unlabeled.length }}</strong>
                  <div v-for="(a, i) in src.unlabeled" :key="'un-' + itemKey(a, i)" class="small muted">· {{ a.method }} {{ a.path }} {{ a.name || '' }}</div>
                </div>
              </div>
            </template>
          </div>
          <article v-if="selectedApi" class="ad-detail" data-testid="ad-api-detail" :data-api="apiKey(selectedApi)">
            <div class="row wrap" style="gap: 6px">
              <button v-if="archReturn" type="button" class="btn tiny" data-testid="ad-arch-back" @click="backToArch">← 返回 PBC 架构</button>
              <span class="tag t-gray mono" style="font-size: 9px">{{ selectedApi.method || '—' }}</span>
              <b>{{ selectedApi.name || selectedApi.path }}</b>
              <span class="spacer" style="flex: 1" />
              <button type="button" class="btn tiny" :disabled="readonly" data-testid="ad-api-edit" @click="openEdit('api', selectedApi)">编辑</button>
              <button type="button" class="btn tiny danger" :disabled="readonly" data-testid="ad-api-delete" @click="deleteById('api', selectedApi)">删除</button>
            </div>
            <div v-for="row in apiDetailRows(selectedApi, resolveEntityName)" :key="'af-' + row.label" class="ad-field-row">
              <small class="muted">{{ row.label }}</small><span>{{ row.value }}</span>
            </div>
            <div class="contract-governance" data-testid="ad-contract-governance">
              <div class="row wrap" style="gap: 8px">
                <strong class="small">契约 {{ view.version }}</strong>
                <span class="tag" :class="view.authorization && view.authorization.authorized ? 't-ok' : 't-warn'" data-testid="ad-contract-status">
                  {{ view.authorization && view.authorization.authorized ? '已授权' : '未授权' }}
                </span>
                <span class="spacer" style="flex: 1" />
                <button type="button" class="btn tiny primary" :disabled="busy || readonly || !actions.canAuthorize" data-testid="ad-contract-authorize" @click="authorizeContract">授权认可</button>
                <button type="button" class="btn tiny" :disabled="busy || readonly || !actions.canRevokeAuthorization" data-testid="ad-contract-revoke" @click="revokeAuthorization">撤销授权</button>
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
          <div v-else class="ad-detail small muted">尚未登记{{ tab === 'api-ns' ? '南北向' : '东西向' }}接口，可从右上角新增。</div>
        </div>
        </template>
        <article v-else class="ad-detail" data-testid="ad-api-detail" :data-api="externalApiDetail.apiId || externalApiDetail.path">
          <div class="row wrap" style="gap: 6px">
            <button type="button" class="btn tiny" data-testid="ad-arch-back" @click="backToArch">← 返回 PBC 架构</button>
            <span class="tag t-gray mono" style="font-size: 9px">{{ externalApiDetail.method || '—' }}</span>
            <b>{{ externalApiDetail.name || externalApiDetail.path || '未登记接口' }}</b>
            <span class="spacer" style="flex: 1" />
          </div>
          <div class="ad-field-row"><small class="muted">名称</small><span>{{ externalApiDetail.name || '未登记' }}</span></div>
          <div class="ad-field-row"><small class="muted">方法与路径</small><span>{{ (externalApiDetail.method || '—') + ' ' + (externalApiDetail.path || '') }}</span></div>
          <div class="ad-field-row"><small class="muted">方向</small><span>{{ externalApiDetail.direction || '未登记' }}</span></div>
          <div class="ad-field-row"><small class="muted">调用方 → 提供方</small><span>{{ externalApiDetail.fromName || '未登记' }} → {{ externalApiDetail.toName || '未登记' }}</span></div>
          <div class="ad-field-row"><small class="muted">接口 ID</small><span>{{ externalApiDetail.apiId || '未登记' }}</span></div>
          <div class="ad-field-row"><small class="muted">契约来源</small><span>{{ externalApiDetail.sourceText }}</span></div>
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
        <div class="ad-catalog">
          <div class="ad-directory" data-testid="ad-event-catalog">
            <div class="dir-group">
              <strong class="small">发布（{{ evs.published.length }}）</strong>
              <button
                v-for="(e, i) in evs.published"
                :key="'ep-' + itemKey(e, i)"
                type="button"
                class="dir-item"
                :class="{ on: selectedEvent && eventKey(selectedEvent) === eventKey(e) }"
                data-testid="ad-event-item"
                :data-topic="e.topic || ''"
                @click="selEventId = eventKey(e)"
              ><small class="tag t-gray" style="font-size: 9px">发布</small> {{ e.topic || e.name || e.id }}</button>
              <div v-if="!evs.published.length" class="small muted" style="padding: 4px">没有登记发布事件</div>
            </div>
            <div class="dir-group">
              <strong class="small">订阅（{{ evs.subscribed.length }}）</strong>
              <button
                v-for="(e, i) in evs.subscribed"
                :key="'es-' + itemKey(e, i)"
                type="button"
                class="dir-item"
                :class="{ on: selectedEvent && eventKey(selectedEvent) === eventKey(e) }"
                data-testid="ad-event-item"
                :data-topic="e.topic || ''"
                @click="selEventId = eventKey(e)"
              ><small class="tag t-warn" style="font-size: 9px">订阅</small> {{ e.topic || e.name || e.id }}</button>
              <div v-if="!evs.subscribed.length" class="small muted" style="padding: 4px">没有登记订阅事件</div>
            </div>
            <div v-if="evs.unlabeled.length" class="dir-group">
              <strong class="small" style="color: var(--warn-2)">未标方向（判不了）{{ evs.unlabeled.length }}</strong>
              <button
                v-for="(e, i) in evs.unlabeled"
                :key="'eu-' + itemKey(e, i)"
                type="button"
                class="dir-item"
                data-testid="ad-event-item"
                @click="selEventId = eventKey(e)"
              >{{ e.topic || e.name || e.id }}</button>
            </div>
          </div>
          <article v-if="selectedEvent" class="ad-detail" data-testid="ad-event-detail" :data-topic="selectedEvent.topic || ''">
            <div class="row wrap" style="gap: 6px">
              <button v-if="archReturn" type="button" class="btn tiny" data-testid="ad-arch-back" @click="backToArch">← 返回 PBC 架构</button>
              <b>{{ selectedEvent.name || selectedEvent.topic || selectedEvent.id }}</b>
              <span class="spacer" style="flex: 1" />
              <button type="button" class="btn tiny" :disabled="readonly" data-testid="ad-event-edit" @click="openEdit('event', selectedEvent)">编辑</button>
              <button type="button" class="btn tiny danger" :disabled="readonly" data-testid="ad-event-delete" @click="deleteById('event', selectedEvent)">删除</button>
            </div>
            <div v-for="row in eventDetailRows(selectedEvent)" :key="'ef-' + row.label" class="ad-field-row">
              <small class="muted">{{ row.label }}</small><span>{{ row.value }}</span>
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
          <div v-else class="ad-detail small muted">尚未登记事件，可从右上角新增。</div>
        </div>
        </template>
        <article v-else class="ad-detail" data-testid="ad-event-detail" :data-topic="externalEventDetail.topic">
          <div class="row wrap" style="gap: 6px">
            <button type="button" class="btn tiny" data-testid="ad-arch-back" @click="backToArch">← 返回 PBC 架构</button>
            <b>{{ externalEventDetail.name }}</b>
            <span class="spacer" style="flex: 1" />
          </div>
          <div class="ad-field-row"><small class="muted">事件名称</small><span>{{ externalEventDetail.name }}</span></div>
          <div class="ad-field-row"><small class="muted">Topic</small><span>{{ externalEventDetail.topic }}</span></div>
          <div class="ad-field-row"><small class="muted">方向</small><span>{{ externalEventDetail.direction }}</span></div>
          <div class="ad-field-row"><small class="muted">发布方</small><span>{{ externalEventDetail.producer }}</span></div>
          <div class="ad-field-row"><small class="muted">消费方</small><span>{{ externalEventDetail.consumer }}</span></div>
          <div class="ad-field-row"><small class="muted">Payload</small><span>{{ externalEventDetail.payload }}</span></div>
          <div class="ad-field-row"><small class="muted">事件 ID</small><span>{{ externalEventDetail.eventId }}</span></div>
          <div class="small muted" style="margin-top: 8px">{{ externalEventDetail.sourceText }}</div>
        </article>
      </section>

      <!-- 7. 时序：系统层（端 → 服务 → 跨域）+ 域内层（服务 → 存储 / 消息） -->
      <section v-else-if="tab === 'sequence'" class="ad-sec" data-testid="ad-sec-sequence">
        <div v-if="systemSeqs.length" class="ad-box" style="margin-bottom: 8px" data-testid="ad-pbc-system-sequence">
          <div class="ad-box-h">系统层时序（{{ systemSeqs.length }}）· 端 / 外部系统 → 服务 → 跨域消息</div>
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
          <div v-if="selectedSeq" class="ad-box" data-testid="ad-pbc-sequence">
            <div class="ad-box-h">{{ selectedSeq.name || selectedSeq.id }} · {{ listOf(selectedSeq.messages).length }} 条消息</div>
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
    </template>

    <!-- 领域对象详情抽屉 -->
    <div v-if="domainDetail && detailAggregate" class="ad-drawer-mask" data-testid="ad-domain-drawer" @click.self="closeDetail">
      <aside class="ad-drawer" role="dialog" aria-modal="true">
        <div class="row" style="gap: 8px; margin-bottom: 8px">
          <div>
            <small class="muted">{{ currentPBC.name || '本单元' }} / DDD 领域模型</small>
            <h4 style="margin: 2px 0; font-size: 14px">{{ (domainDetail.item && (domainDetail.item.name || domainDetail.item.statement)) || detailAggregate.name || detailAggregate.id }}</h4>
          </div>
          <span class="spacer" style="flex: 1" />
          <button type="button" class="btn tiny" data-testid="ad-domain-drawer-close" @click="closeDetail">关闭 ×</button>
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
        <div v-if="domainDetail.kind !== 'aggregate'" class="drawer-section">
          <h5>领域对象定义</h5>
          <div class="small"><span class="muted">对象类型</span>：{{ domainDetail.kind === 'entity' ? '实体' : domainDetail.kind === 'value' ? '值对象' : domainDetail.kind === 'domainEvent' ? '领域事件' : domainDetail.kind === 'command' ? '命令' : domainDetail.kind }}</div>
          <div class="small"><span class="muted">名称 / 标识</span>：{{ (domainDetail.item && (domainDetail.item.name || domainDetail.item.id)) || '未登记' }}</div>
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
    <div v-if="editDrawer" class="ad-drawer-mask" data-testid="ad-edit-drawer" @click.self="closeEdit">
      <form class="ad-drawer" role="dialog" aria-modal="true" @submit.prevent="saveEdit">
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
        <div class="ad-fields">
          <label v-for="f in editDrawer.form.fields" :key="'ef-' + f.key" class="ad-field">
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
            <div class="ad-field-block">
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
            <div class="ad-field-block">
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
            <div class="ad-field-block">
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
    <div v-if="tableDetail" class="ad-drawer-mask" data-testid="ad-table-detail-drawer" @click.self="closeTableDetail">
      <aside class="ad-drawer" role="dialog" aria-modal="true">
        <div class="row" style="gap: 8px; margin-bottom: 10px">
          <div>
            <small class="muted">物理表 · {{ tableDetail.id || '未登记 ID' }}</small>
            <h4 style="margin: 2px 0; font-size: 16px">{{ tableCnName(tableDetail) || tableDetail.name || tableDetail.id }}</h4>
            <div v-if="tableCnName(tableDetail) && tableDetail.name" class="small mono muted">{{ tableDetail.name }}</div>
          </div>
          <span class="spacer" style="flex: 1" />
          <button type="button" class="btn tiny" @click="closeTableDetail">关闭 ×</button>
        </div>
        <div class="ad-field-block">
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
        <div class="ad-field-block">
          <div class="small muted" style="margin-bottom: 4px">索引（{{ listOf(tableDetail.indexes).length }}）</div>
          <div v-for="(x, i) in listOf(tableDetail.indexes)" :key="'tdi-' + i" class="small mono">
            {{ x.name || '未命名索引' }} ({{ listOf(x.columns).join(', ') }}){{ x.unique ? ' UNIQUE' : '' }}
          </div>
          <div v-if="!listOf(tableDetail.indexes).length" class="small muted">未登记索引</div>
        </div>
        <div class="ad-field-block">
          <div class="small muted" style="margin-bottom: 4px">约束（{{ listOf(tableDetail.constraints).length }}）</div>
          <div v-for="(x, i) in listOf(tableDetail.constraints)" :key="'tdk-' + i" class="small mono">
            {{ x.kind || 'constraint' }} {{ x.name || '' }}
            <template v-if="x.refTable"> → {{ x.refTable }}({{ listOf(x.refColumns).join(',') || 'id' }})</template>
            <template v-if="x.cardinality"> [{{ x.cardinality }}]</template>
          </div>
          <div v-if="!listOf(tableDetail.constraints).length" class="small muted">未登记约束</div>
        </div>
        <div v-if="relationsOfTable(tableDetail).length" class="ad-field-block">
          <div class="small muted" style="margin-bottom: 4px">关联关系（{{ relationsOfTable(tableDetail).length }}）</div>
          <div v-for="(r, i) in relationsOfTable(tableDetail)" :key="'tdr-' + i" class="small mono">
            {{ r.fromTable }}.{{ r.fromColumn }} → {{ r.toTable }}.{{ r.toColumn }} [{{ r.cardinality }}]
          </div>
        </div>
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
.legend4 { gap: 10px; align-items: center; margin: 4px 0 8px; font-size: 12px; }
.legend4 span { border-left: 5px solid var(--tone); padding: 0 9px; }
.legend4 .tone0 { --tone: #dc6797; }
.legend4 .tone1 { --tone: #edab36; }
.legend4 .tone2 { --tone: #40a473; }
.legend4 .tone3 { --tone: #489ada; }
.ad-model-board {
  position: relative;
  margin: 4px 0;
  border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 10px;
  overflow: auto;
  background:
    radial-gradient(var(--ad-canvas-dot, var(--line-e)) .8px, transparent 1px) 0 0 / 16px 16px,
    var(--ad-canvas, var(--bg-inset));
}
.model-group {
  position: absolute;
  border: 1px solid var(--ad-line, var(--line-c));
  border-radius: 9px;
  background: var(--ad-paper, var(--bg-card));
  box-shadow: var(--ad-shadow-sm, none);
  overflow: hidden;
  z-index: 0;
}
.group-title {
  width: 100%; height: 34px; border: 0; border-radius: 0;
  background: var(--ad-ice, var(--bg-inset)); color: var(--ad-blue, var(--info)); text-align: left; padding: 0 10px; cursor: pointer;
  font-size: 12.5px;
}
.group-title strong { font-size: 13.5px; }
.ad-model-edges { position: absolute; inset: 0; pointer-events: none; z-index: 1; color: var(--ad-dim, var(--tx-7)); overflow: visible; }
.ad-model-edges text { font-size: 10.5px; fill: var(--ad-dim, var(--tx-7)); text-anchor: middle; paint-order: stroke; stroke: var(--ad-canvas, var(--bg-inset)); stroke-width: 4px; }
.ad-edge.solid path { stroke: var(--ad-blue, var(--info)); stroke-width: 1.4; }
.ad-edge.dashed path { stroke: var(--ad-blue, var(--info)); stroke-width: 1.4; opacity: 0.85; }
.ad-edge.event path { stroke: var(--ad-accent, #c45120); stroke-width: 1.4; }
.ad-node {
  position: absolute;
  z-index: 2;
  display: flex; flex-direction: column; justify-content: center; align-items: flex-start; gap: 1px;
  border: 1px solid var(--ad-line, var(--line-c)); border-radius: 5px; background: var(--ad-paper, var(--bg-card));
  color: var(--ad-ink, var(--tx-2)); padding: 3px 8px; text-align: left; cursor: pointer; overflow: hidden;
}
.ad-node b { font-size: 12px; white-space: nowrap; }
.ad-node span { font-size: 10.5px; color: var(--ad-dim, var(--tx-7)); white-space: nowrap; }
.ad-node.kind-root { border-left: 3px solid var(--ad-blue, var(--info)); }
.ad-node.kind-event { border-color: var(--ad-accent, #c45120); background: var(--ad-soft, var(--bg-warn-soft2)); color: var(--ad-accent, #c45120); }
.ad-node.kind-event span { color: inherit; opacity: .85; }
.ad-node.kind-value { border-style: dashed; }
.ad-node:hover { outline: 2px solid var(--ad-accent, #c45120); outline-offset: 1px; }
.ad-edge-legend { margin-top: 4px; color: var(--ad-dim, var(--tx-7)); }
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
.ad-catalog {
  display: grid;
  grid-template-columns: 260px minmax(0, 1fr);
  border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 10px;
  overflow: hidden;
  background: var(--ad-paper, var(--bg-card));
}
.ad-directory { background: var(--ad-wash, var(--bg-inset)); padding: 10px; border-right: 1px solid var(--ad-line, var(--line-e)); min-width: 0; }
.dir-group { margin-bottom: 10px; }
.dir-group strong { display: block; padding: 5px 6px; font-size: 12.5px; color: var(--ad-ink, var(--tx-2)); }
.dir-item {
  display: block; width: 100%; text-align: left; border: 0; background: transparent;
  padding: 6px 8px; border-radius: 6px; cursor: pointer; font-size: 13px; color: var(--ad-ink, var(--tx-2));
  overflow-wrap: anywhere;
}
.dir-item.on, .dir-item:hover { background: var(--ad-soft, var(--bg-el)); color: var(--ad-accent, #c45120); }
.dir-item i { font-style: normal; color: var(--ad-blue, var(--info)); font-size: 11px; }
.ad-detail { padding: 22px 24px; min-width: 0; font-size: 13.5px; }
.ad-detail > .row b { font-size: 17px; color: var(--ad-ink, var(--tx-2)); }
.ad-field-row {
  display: grid; grid-template-columns: 145px minmax(0, 1fr); gap: 10px;
  padding: 11px 0; border-top: 1px solid var(--ad-line, var(--line-e)); font-size: 13px; white-space: pre-wrap; align-items: baseline;
}
.ad-field-row small { font-size: 12px; color: var(--ad-dim, var(--tx-7)); }
.contract-governance {
  margin-top: 14px; padding: 12px 14px; border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 8px; background: var(--ad-wash, var(--bg-inset)); font-size: 12.5px;
}
.ad-box { border: 1px solid var(--ad-line, var(--line-e)); border-radius: 10px; padding: 11px 13px; background: var(--ad-wash, var(--bg-inset)); }
.ad-box-h { font-size: 12px; color: var(--ad-dim, var(--tx-6)); margin-bottom: 6px; font-weight: 600; }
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
.ad-drawer-mask {
  position: fixed; inset: 0; background: var(--mask, rgba(0, 0, 0, 0.35));
  z-index: 900; display: flex; justify-content: flex-end;
  backdrop-filter: blur(2px);
}
.ad-drawer {
  width: min(560px, 94vw); height: 100%; overflow: auto;
  background: var(--ad-paper, var(--bg-modal, var(--bg-card))); border-left: 1px solid var(--ad-line, var(--line-i, var(--line-c)));
  padding: 20px 22px 36px; box-shadow: -12px 0 32px rgba(19, 35, 58, .16);
  z-index: 901; color: var(--ad-ink, var(--tx-2));
}
.drawer-section { padding: 12px 0; border-top: 1px solid var(--ad-line, var(--line-e)); }
.drawer-section h5 { margin: 0 0 6px; font-size: 13px; color: var(--ad-ink, var(--tx-2)); }
.drawer-section p { margin: 0 0 6px; line-height: 1.65; }
.ad-fields { display: flex; flex-direction: column; gap: 8px; max-height: 60vh; overflow: auto; }
.ad-field { display: grid; grid-template-columns: 150px minmax(0, 1fr); gap: 8px; align-items: start; }
.ad-field-block { border-top: 1px dashed var(--ad-line, var(--line-a)); padding-top: 8px; }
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
@media (max-width: 820px) {
  .ad-catalog { grid-template-columns: 1fr; }
  .ad-directory { border-right: 0; border-bottom: 1px solid var(--ad-line, var(--line-e)); }
  .ad-detail { padding: 14px; }
  .ad-field { grid-template-columns: 1fr; }
  .ad-field-row { grid-template-columns: 1fr; gap: 3px; }
  .ad-drawer { width: 100vw; max-width: 100vw; border-left: 0; padding: 14px; }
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
</style>
