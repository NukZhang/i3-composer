<script setup>
// 项目级整体 AD 系统关系图（Gitee #IL4IG5 / #IL5685）：
// 紧凑布局 + 交互式连线筛选 + 悬停聚焦高亮 + 流动方向动效 + 平移缩放与下钻。
// 纯布局在 adOverviewGraph.js，这里只做 SVG/HTML 渲染、动效、聚焦与下钻。
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import { buildSystemGraph, GRAPH_KIND_LABEL } from '../adOverviewGraph.js';

const props = defineProps({
  graph: { type: Object, default: () => ({ pbcs: [], entryEdges: [], deps: [], flows: [] }) },
  endpoints: { type: Array, default: () => [] },
  actorCount: { type: Number, default: 0 },
  conceptCount: { type: Number, default: 0 },
});
const emit = defineEmits(['enter-pbc', 'goto-bind']);

const layout = computed(() => buildSystemGraph(props.graph, { endpoints: props.endpoints }));
const selectedNode = ref(null); // { type: 'pbc'|'endpoint'|'external', key }
const selectedEdge = ref(''); // edge id
const hoveredNode = ref(null); // { type: 'pbc'|'endpoint'|'external', key }
const hoveredEdge = ref(''); // edge id
const animateFlow = ref(true);
const visibleKinds = reactive({ entry: true, api: true, event: true, depends_on: true });
const viewport = ref(null);
const scale = ref(1);
const pan = ref({ x: 0, y: 0 });
const viewportH = ref(360);
const dragging = ref(false);
let dragStart = null;

const activeNode = computed(() => selectedNode.value || hoveredNode.value);
const activeEdgeId = computed(() => selectedEdge.value || hoveredEdge.value);

const visibleEdges = computed(() => layout.value.edges.filter((e) => visibleKinds[e.kind] !== false));

const selectedNodeData = computed(() => {
  const n = activeNode.value;
  if (!n) return null;
  if (n.type === 'pbc') {
    return layout.value.pbcNodes.find((x) => x.key === n.key) || null;
  }
  if (n.type === 'external') {
    return (layout.value.externalNodes || []).find((x) => x.key === n.key) || null;
  }
  return layout.value.endpointNodes.find((x) => x.name === n.key) || null;
});
const selectedEdgeData = computed(() => visibleEdges.value.find((e) => e.id === activeEdgeId.value) || null);

const hasFocus = computed(() => !!(activeNode.value || activeEdgeId.value));

function edgeConnected(edge) {
  if (activeEdgeId.value) return edge.id === activeEdgeId.value;
  const n = activeNode.value;
  if (!n) return true;
  if (n.type === 'pbc') return edge.from === n.key || edge.to === n.key;
  if (n.type === 'endpoint' || n.type === 'external') return edge.from === n.key;
  return true;
}
function edgeHighlighted(edge) {
  if (!hasFocus.value) return false;
  return edgeConnected(edge);
}
function nodeActive(node) {
  if (selectedEdgeData.value) {
    return node.key === selectedEdgeData.value.from || node.key === selectedEdgeData.value.to;
  }
  if (!activeNode.value) return false;
  return activeNode.value.key === node.key;
}
function nodeDim(node) {
  if (selectedEdgeData.value) {
    return !(node.key === selectedEdgeData.value.from || node.key === selectedEdgeData.value.to);
  }
  const n = activeNode.value;
  if (!n || n.key === node.key) return false;
  return !visibleEdges.value.some((e) => edgeConnected(e) && (e.from === node.key || e.to === node.key));
}
function toggleKind(kind) {
  visibleKinds[kind] = !visibleKinds[kind];
  if (selectedEdge.value && !visibleEdges.value.some((e) => e.id === selectedEdge.value)) {
    selectedEdge.value = '';
  }
}
function selectNode(node) {
  selectedEdge.value = '';
  if (selectedNode.value && selectedNode.value.key === node.key) {
    selectedNode.value = null;
    return;
  }
  selectedNode.value = { type: node.type, key: node.key };
}
function selectEdge(edge) {
  selectedNode.value = null;
  selectedEdge.value = selectedEdge.value === edge.id ? '' : edge.id;
}
function clearSelection() {
  selectedNode.value = null;
  selectedEdge.value = '';
  hoveredNode.value = null;
  hoveredEdge.value = '';
}
function enterPBC(pbc) {
  emit('enter-pbc', pbc.record || pbc);
}
function gotoBind(pbc) {
  emit('goto-bind', pbc.record || pbc);
}
const hasMacroSkeleton = computed(() => layout.value.pbcNodes.some((n) => n.macroSkeleton || !n.record.unit));
const isMacroView = computed(() => layout.value.endpointNodes.length === 0 && layout.value.pbcNodes.length > 0 && (props.actorCount > 0 || hasMacroSkeleton.value));
function pbcSkeletonBadge(node) {
  if (!node.record || !node.record.unit) return '宏观骨架 · 待绑定';
  return '已绑定 · 待生成详细 AD';
}
function pbcVisibleContexts(node) {
  return (node.contextNames || []).slice(0, 2);
}
function pbcExtraContextCount(node) {
  const list = node.contextNames || [];
  return list.length > 2 ? list.length - 2 : 0;
}
function fit() {
  const el = viewport.value;
  const w = el ? el.clientWidth : 900;
  const next = Math.min(1, Math.max(0.32, (w - 8) / layout.value.width));
  scale.value = Math.round(next * 1000) / 1000;
  const usedW = layout.value.width * scale.value;
  pan.value = { x: usedW < w - 8 ? Math.round((w - usedW) / 2) : 4, y: 2 };
  viewportH.value = Math.max(220, Math.min(520, Math.round(layout.value.height * scale.value + 12)));
}
function zoomBy(factor) {
  const next = Math.min(2, Math.max(0.3, scale.value * factor));
  scale.value = Math.round(next * 1000) / 1000;
}
function onWheel(e) {
  if (!e.ctrlKey && !e.metaKey && !e.shiftKey) return;
  e.preventDefault();
  zoomBy(e.deltaY < 0 ? 1.12 : 0.89);
}
function onPointerDown(e) {
  if (e.button !== 0) return;
  if (e.target && e.target.closest && e.target.closest('[data-graph-node], [data-graph-edge-hit], button')) return;
  dragging.value = true;
  dragStart = { x: e.clientX, y: e.clientY, panX: pan.value.x, panY: pan.value.y, moved: false };
  window.addEventListener('pointermove', onPointerMove);
  window.addEventListener('pointerup', onPointerUp);
}
function onPointerMove(e) {
  if (!dragging.value || !dragStart) return;
  const dx = e.clientX - dragStart.x;
  const dy = e.clientY - dragStart.y;
  if (Math.abs(dx) > 3 || Math.abs(dy) > 3) dragStart.moved = true;
  pan.value = { x: dragStart.panX + dx, y: dragStart.panY + dy };
}
function onPointerUp() {
  if (dragStart && !dragStart.moved) {
    selectedNode.value = null;
    selectedEdge.value = '';
  }
  dragging.value = false;
  dragStart = null;
  window.removeEventListener('pointermove', onPointerMove);
  window.removeEventListener('pointerup', onPointerUp);
}
function onKeyDown(e) {
  if (e.key === 'Escape' && (selectedNode.value || selectedEdge.value)) clearSelection();
}
function kindLabel(kind) {
  return GRAPH_KIND_LABEL[kind] || kind;
}
function pbcSourceText(record) {
  const source = record && record.source;
  if (source === 'structure') return '已确认结构';
  if (source === 'draft') return '结构草稿';
  if (source === 'design_draft') return '设计快照';
  return '限界上下文';
}
function entryItemsOfEndpoint(name, direction = '') {
  return (props.graph.entryEdges || []).filter((e) => {
    if (e.endpoint !== name) return false;
    if (direction === 'east_west') return e.direction === 'east_west';
    if (direction === 'north_south') return e.direction !== 'east_west';
    return true;
  });
}
function edgeCountByKind(kind) {
  return layout.value.edges.filter((e) => e.kind === kind).length;
}

let ro = null;
onMounted(() => {
  fit();
  window.addEventListener('keydown', onKeyDown);
  if (typeof ResizeObserver !== 'undefined' && viewport.value) {
    ro = new ResizeObserver(() => { fit(); });
    ro.observe(viewport.value);
  }
});
onBeforeUnmount(() => {
  if (ro) ro.disconnect();
  window.removeEventListener('keydown', onKeyDown);
  window.removeEventListener('pointermove', onPointerMove);
  window.removeEventListener('pointerup', onPointerUp);
});
watch(() => [props.graph && props.graph.pbcs && props.graph.pbcs.length, props.graph && props.graph.entryEdges && props.graph.entryEdges.length, props.graph && props.graph.deps && props.graph.deps.length, props.graph && props.graph.flows && props.graph.flows.length], () => {
  selectedEdge.value = '';
  if (selectedNode.value) {
    const still = selectedNode.value.type === 'pbc'
      ? layout.value.pbcNodes.some((n) => n.key === selectedNode.value.key)
      : selectedNode.value.type === 'external'
        ? (layout.value.externalNodes || []).some((n) => n.key === selectedNode.value.key)
        : layout.value.endpointNodes.some((n) => n.name === selectedNode.value.key);
    if (!still) selectedNode.value = null;
  }
  fit();
});
</script>

<template>
  <div class="ad-sysgraph" data-testid="ad-system-graph">
    <div v-if="isMacroView" class="ad-macro-stage-bar" data-testid="ad-graph-macro-banner">
      <span class="ad-macro-pill">阶段一 · 宏观战略视图</span>
      <span class="small">
        已识别 <b>{{ layout.pbcNodes.length }}</b> 个 PBC<template v-if="actorCount > 0">、<b>{{ actorCount }}</b> 个业务参与方</template><template v-if="conceptCount > 0">、<b>{{ conceptCount }}</b> 个概念</template>；端入口、域内服务/存储与接口连线将在绑定交付单元并生成各 PBC 详细 AD（C–F）后自动汇聚。
      </span>
    </div>
    <div class="ad-graph-bar">
      <div class="ad-graph-legend">
        <button
          type="button"
          class="lg-btn entry"
          :class="{ off: !visibleKinds.entry }"
          :aria-pressed="visibleKinds.entry"
          data-testid="ad-graph-filter-entry"
          title="点击切换显示/隐藏南北向入口调用连线"
          @click="toggleKind('entry')"
        ><i /> 南北向入口 <b>{{ edgeCountByKind('entry') }}</b></button>
        <button
          type="button"
          class="lg-btn api"
          :class="{ off: !visibleKinds.api }"
          :aria-pressed="visibleKinds.api"
          data-testid="ad-graph-filter-api"
          title="点击切换显示/隐藏东西向（PBC 间及外部系统集成）调用连线"
          @click="toggleKind('api')"
        ><i /> 东西向调用 <b>{{ edgeCountByKind('api') }}</b></button>
        <button
          type="button"
          class="lg-btn event"
          :class="{ off: !visibleKinds.event }"
          :aria-pressed="visibleKinds.event"
          data-testid="ad-graph-filter-event"
          title="点击切换显示/隐藏异步事件连线"
          @click="toggleKind('event')"
        ><i /> 异步事件 <b>{{ edgeCountByKind('event') }}</b></button>
        <button
          v-if="edgeCountByKind('depends_on') > 0"
          type="button"
          class="lg-btn depends_on"
          :class="{ off: !visibleKinds.depends_on }"
          :aria-pressed="visibleKinds.depends_on"
          data-testid="ad-graph-filter-depends_on"
          title="点击切换显示/隐藏跨 PBC 战略依赖（宏观上下文映射 / 声明依赖）连线"
          @click="toggleKind('depends_on')"
        ><i /> 战略依赖 <b>{{ edgeCountByKind('depends_on') }}</b></button>
      </div>
      <span class="spacer" />
      <button
        type="button"
        class="btn tiny"
        :class="{ 'btn-flow-on': animateFlow }"
        :aria-pressed="animateFlow"
        data-testid="ad-graph-flow-toggle"
        title="切换连线流向动效"
        @click="animateFlow = !animateFlow"
      >{{ animateFlow ? '✦ 动效开' : '✧ 动效关' }}</button>
      <button type="button" class="btn tiny" data-testid="ad-graph-zoom-out" title="缩小" @click="zoomBy(0.84)">－</button>
      <span class="small mono muted" data-testid="ad-graph-zoom">{{ Math.round(scale * 100) }}%</span>
      <button type="button" class="btn tiny" data-testid="ad-graph-zoom-in" title="放大" @click="zoomBy(1.18)">＋</button>
      <button type="button" class="btn tiny" data-testid="ad-graph-fit" title="适配视图" @click="fit">适配</button>
      <button v-if="selectedNode || selectedEdge" type="button" class="btn tiny" data-testid="ad-graph-clear-select" @click="clearSelection">取消定位</button>
    </div>

    <div
      ref="viewport"
      class="ad-sys-viewport"
      :class="{ dragging, 'flow-on': animateFlow }"
      :style="{ height: viewportH + 'px' }"
      data-testid="ad-graph-viewport"
      @pointerdown="onPointerDown"
      @wheel="onWheel"
    >
      <div
        class="ad-sys-canvas"
        :style="{
          width: layout.width + 'px',
          height: layout.height + 'px',
          transform: `translate(${pan.x}px, ${pan.y}px) scale(${scale})`,
        }"
      >
        <svg
          class="ad-sys-edges"
          :viewBox="`0 0 ${layout.width} ${layout.height}`"
          :width="layout.width"
          :height="layout.height"
          data-testid="ad-graph-svg"
        >
          <defs>
            <marker id="ad-arrow-entry" markerWidth="7" markerHeight="7" refX="6" refY="3.5" orient="auto">
              <path class="arrow-fill entry" d="M0 0L7 3.5L0 7Z" />
            </marker>
            <marker id="ad-arrow-api" markerWidth="7" markerHeight="7" refX="6" refY="3.5" orient="auto">
              <path class="arrow-fill api" d="M0 0L7 3.5L0 7Z" />
            </marker>
            <marker id="ad-arrow-event" markerWidth="7" markerHeight="7" refX="6" refY="3.5" orient="auto">
              <path class="arrow-fill event" d="M0 0L7 3.5L0 7Z" />
            </marker>
            <marker id="ad-arrow-depends_on" markerWidth="7" markerHeight="7" refX="6" refY="3.5" orient="auto">
              <path class="arrow-fill depends_on" d="M0 0L7 3.5L0 7Z" />
            </marker>
          </defs>
          <g
            v-for="e in visibleEdges"
            :key="e.id"
            class="ad-sys-edge"
            :class="[e.kind, { selected: activeEdgeId === e.id, highlighted: edgeHighlighted(e), dim: hasFocus && !edgeConnected(e) }]"
            :data-testid="'ad-graph-edge'"
            :data-kind="e.kind"
            :data-from="e.from"
            :data-to="e.to"
            :data-direction="e.from + '→' + e.to"
            :data-count="e.count"
            :data-label="e.labels.join('；')"
            :data-x1="e.x1"
            :data-y1="e.y1"
            :data-x2="e.x2"
            :data-y2="e.y2"
          >
            <path
              class="ad-sys-edge-line"
              :d="e.d"
              fill="none"
              :stroke-dasharray="e.kind === 'event' ? '6 4' : (e.kind === 'depends_on' ? '5 3' : null)"
              :marker-end="`url(#ad-arrow-${e.kind})`"
            />
            <!-- 流动光点/虚线叠层：聚焦或开启异步/战略依赖动效时直观展示调用与依赖流向 -->
            <path
              v-if="animateFlow && (edgeHighlighted(e) || e.kind === 'event' || e.kind === 'depends_on')"
              class="ad-sys-edge-flow"
              :class="[e.kind, { strong: edgeHighlighted(e) }]"
              :d="e.d"
              fill="none"
            />
            <circle
              v-if="animateFlow && edgeHighlighted(e)"
              r="3"
              class="ad-sys-pulse"
              :class="e.kind"
            >
              <animateMotion dur="1.6s" repeatCount="indefinite" :path="e.d" />
            </circle>
            <path
              class="ad-sys-edge-hit"
              :d="e.d"
              fill="none"
              data-graph-edge-hit
              @mouseenter="hoveredEdge = e.id"
              @mouseleave="hoveredEdge === e.id && (hoveredEdge = '')"
              @click.stop="selectEdge(e)"
            >
              <title>{{ kindLabel(e.kind) }}：{{ e.fromName }} → {{ e.toName }}（{{ e.labels.join('、') }}）</title>
            </path>
            <text
              v-if="activeEdgeId === e.id"
              class="ad-sys-edge-label"
              :x="e.labelX"
              :y="e.labelY"
              text-anchor="middle"
            >{{ e.kind === 'entry' ? `入口 × ${e.count}` : e.label }}</text>
          </g>
        </svg>

        <!-- 端节点（北：南北向端 / 角色） -->
        <button
          v-for="n in layout.endpointNodes"
          :key="n.id"
          type="button"
          class="ad-graph-node endpoint"
          :class="{ selected: nodeActive(n), dim: nodeDim(n) }"
          :style="{ left: n.x + 'px', top: n.y + 'px', width: n.w + 'px', height: n.h + 'px' }"
          data-testid="ad-graph-endpoint"
          :data-endpoint="n.key"
          data-graph-node
          @mouseenter="hoveredNode = { type: 'endpoint', key: n.key }"
          @mouseleave="hoveredNode && hoveredNode.key === n.key && (hoveredNode = null)"
          @click.stop="selectNode(n)"
        >
          <b>{{ n.name }}</b>
        </button>

        <!-- 外部后端系统节点（西：东西向系统集成，如主数据同步/网关上报） -->
        <button
          v-for="n in layout.externalNodes || []"
          :key="n.id"
          type="button"
          class="ad-graph-node ext-sys"
          :class="{ selected: nodeActive(n), dim: nodeDim(n) }"
          :style="{ left: n.x + 'px', top: n.y + 'px', width: n.w + 'px', height: n.h + 'px' }"
          data-testid="ad-graph-external"
          :data-external="n.name"
          data-graph-node
          :title="n.name + '（外部系统 · 东西向集成）'"
          @mouseenter="hoveredNode = { type: 'external', key: n.key }"
          @mouseleave="hoveredNode && hoveredNode.key === n.key && (hoveredNode = null)"
          @click.stop="selectNode(n)"
        >
          <b>{{ n.name }}</b>
          <small>外部系统 · 东西向</small>
        </button>

        <!-- PBC 域卡片（南），域内服务与数据/中间件是独立节点 -->
        <div
          v-for="n in layout.pbcNodes"
          :key="n.id"
          class="ad-graph-node pbc"
          :class="{ selected: nodeActive(n), dim: nodeDim(n), 'pbc-macro-skeleton': n.macroSkeleton }"
          :style="{ left: n.x + 'px', top: n.y + 'px', width: n.w + 'px', height: n.h + 'px' }"
          data-testid="ad-overview-pbc"
          :data-pbc-key="n.key"
          :data-unit="n.record.unit || ''"
          :data-macro-skeleton="n.macroSkeleton ? '1' : '0'"
          :data-graph-node="'pbc:' + n.key"
          :title="(n.name || '') + (n.record.responsibility ? ' · ' + n.record.responsibility : '')"
          @mouseenter="hoveredNode = { type: 'pbc', key: n.key }"
          @mouseleave="hoveredNode && hoveredNode.key === n.key && (hoveredNode = null)"
          @click.stop="selectNode(n)"
          @dblclick.stop="n.record.unit ? enterPBC(n) : gotoBind(n)"
        >
          <div class="pbc-head">
            <div class="pbc-title">
              <span class="pbc-sub">PBC {{ String(n.index || 1).padStart(2, '0') }} · {{ pbcSourceText(n.record) }}</span>
              <b>{{ n.name }}</b>
            </div>
          </div>
          <div v-if="n.macroSkeleton" class="pbc-macro-body" data-testid="ad-graph-macro-body">
            <span class="pbc-macro-badge" :class="n.record.unit ? 'bound' : 'unbound'">{{ pbcSkeletonBadge(n) }}</span>
            <p class="pbc-macro-resp" data-testid="ad-graph-macro-resp">{{ n.record.responsibility || '未登记职责' }}</p>
            <div v-if="pbcVisibleContexts(n).length" class="pbc-macro-ctxs" data-testid="ad-graph-macro-ctxs">
              <span v-for="ctx in pbcVisibleContexts(n)" :key="ctx" class="pbc-ctx-chip" :title="ctx">{{ ctx }}</span>
              <span v-if="pbcExtraContextCount(n) > 0" class="pbc-ctx-chip more">+{{ pbcExtraContextCount(n) }}</span>
            </div>
          </div>
          <div
            v-for="s in n.services"
            :key="s.id"
            class="svc-node"
            :style="{ left: s.x + 'px', top: s.y + 'px', width: s.w + 'px', height: s.h + 'px' }"
            data-testid="ad-graph-service"
            :data-service-id="s.key"
            :title="(s.name || '') + (s.record && s.record.responsibility ? ' · ' + s.record.responsibility : '')"
          >{{ s.name }}</div>
          <div
            v-for="r in n.resources"
            :key="r.id"
            class="res-node"
            :class="['res-' + r.resKind, { 'res-top': r === n.resources[0], 'res-bottom': r === n.resources[n.resources.length - 1] }]"
            :style="{ left: r.x + 'px', top: r.y + 'px', width: r.w + 'px', height: r.h + 'px' }"
            data-testid="ad-graph-resource"
            :data-resource-id="r.key"
            :title="r.name"
          >{{ r.resKind === 'middleware' ? '⇢' : '▱' }} {{ r.name }}</div>
          <button
            v-if="n.record.unit"
            type="button"
            class="pbc-enter"
            title="打开该 PBC 的 PBC AD"
            data-testid="ad-overview-enter-pbc"
            @click.stop="enterPBC(n)"
          >进入 PBC AD ↘</button>
          <button
            v-else
            type="button"
            class="pbc-enter pbc-bind-guide"
            title="跳转到下方候选 PBC 绑定区完成显式绑定"
            data-testid="ad-overview-goto-bind"
            @click.stop="gotoBind(n)"
          >前往下方绑定 ↓</button>
        </div>
      </div>
    </div>

    <div class="ad-graph-foot">
      <div class="ad-graph-inspector" data-testid="ad-graph-inspector">
        <template v-if="selectedEdgeData">
          <div class="row wrap" style="gap: 6px">
            <span class="tag" :class="selectedEdgeData.kind === 'event' ? 't-warn' : selectedEdgeData.kind === 'depends_on' ? 't-strategic' : 't-info'" style="font-size: 9px">{{ kindLabel(selectedEdgeData.kind) }}</span>
            <b class="small">{{ selectedEdgeData.fromName }} → {{ selectedEdgeData.toName }}</b>
            <span class="small muted">{{ selectedEdgeData.kind === 'depends_on' ? '依赖关系' : selectedEdgeData.count + ' 条' }}</span>
          </div>
          <div v-for="(lb, i) in selectedEdgeData.labels" :key="'el-' + i" class="small mono" data-testid="ad-graph-edge-detail">{{ lb }}</div>
        </template>
        <template v-else-if="selectedNodeData && selectedNodeData.type === 'pbc'">
          <div class="row wrap" style="gap: 6px">
            <b class="small">{{ selectedNodeData.name }}</b>
            <span class="tag t-gray" style="font-size: 9px">{{ selectedNodeData.record.source === 'structure' ? '已确认结构' : selectedNodeData.record.source === 'draft' ? '结构草稿' : '设计快照' }}</span>
            <span class="small muted">聚合 {{ selectedNodeData.record.aggregateCount || 0 }} · 表 {{ selectedNodeData.record.tableCount || 0 }} · 接口 {{ selectedNodeData.record.apiCount || 0 }} · 事件 {{ selectedNodeData.record.eventCount || 0 }}</span>
          </div>
          <div class="small muted">{{ selectedNodeData.record.responsibility || '未登记职责' }}</div>
          <div v-if="selectedNodeData.record.unit" class="small muted">单元 {{ selectedNodeData.record.unitName || selectedNodeData.record.unit }} · {{ selectedNodeData.record.version || '—' }}（双击卡片或点「进入 PBC AD」下钻）</div>
        </template>
        <template v-else-if="selectedNodeData && selectedNodeData.type === 'endpoint'">
          <div class="row wrap" style="gap: 6px">
            <b class="small">端（南北向）：{{ selectedNodeData.name }}</b>
            <span class="small muted">{{ entryItemsOfEndpoint(selectedNodeData.name, 'north_south').length }} 条南北向接口</span>
          </div>
          <div v-for="(e, i) in entryItemsOfEndpoint(selectedNodeData.name, 'north_south')" :key="'epd-' + i" class="small mono">
            {{ e.method }} {{ e.path }} → {{ e.providerName }}
            <span v-if="e.unregisteredConsumer" class="tag t-warn" style="font-size: 9px">未登记消费方</span>
          </div>
        </template>
        <template v-else-if="selectedNodeData && selectedNodeData.type === 'external'">
          <div class="row wrap" style="gap: 6px">
            <b class="small">外部系统（东西向集成）：{{ selectedNodeData.name }}</b>
            <span class="small muted">{{ entryItemsOfEndpoint(selectedNodeData.name, 'east_west').length }} 条东西向集成接口</span>
          </div>
          <div v-for="(e, i) in entryItemsOfEndpoint(selectedNodeData.name, 'east_west')" :key="'exd-' + i" class="small mono">
            {{ e.method }} {{ e.path }} → {{ e.providerName }}
          </div>
        </template>
        <template v-else>
          <span class="small muted">悬停或点击任意端 / PBC / 连线即可聚焦流向与详情；点上方图例可筛选连线类型；拖动空白处平移，Ctrl/⌘ + 滚轮缩放。</span>
        </template>
      </div>

      <details class="ad-graph-details" data-testid="ad-overview-entries-details">
        <summary class="small">入口接口明细（{{ (graph.entryEdges || []).length }}）</summary>
        <div class="ad-entry-list">
          <div v-for="(e, i) in graph.entryEdges || []" :key="'entry-' + i" class="ov-entry" data-testid="ad-overview-entry-edge">
            <span class="tag" :class="e.direction === 'east_west' ? 't-info' : 't-warn'" style="font-size: 9px">{{ e.direction === 'east_west' ? '东西向集成' : '南北向' }}</span>
            <span class="ov-end small" :class="{ 'ov-end-unregistered': e.unregisteredConsumer }">{{ e.endpoint }}</span>
            <span v-if="e.unregisteredConsumer" class="tag t-warn" style="font-size: 9px">未登记消费方</span>
            <span class="ov-arrow">→</span>
            <b class="small">{{ e.providerName }}</b>
            <span class="mono small muted">{{ e.method }} {{ e.path }}</span>
          </div>
          <div v-if="!(graph.entryEdges || []).length" class="small muted">未登记入口关系（南北向接口的消费方）</div>
        </div>
      </details>
    </div>
  </div>
</template>

<style scoped>
@keyframes ad-dash-flow {
  from { stroke-dashoffset: 24; }
  to { stroke-dashoffset: 0; }
}
.ad-sysgraph { min-width: 0; border: 0; border-radius: 0; background: transparent; padding: 0; }
.ad-macro-stage-bar {
  display: flex; align-items: center; gap: 8px; flex-wrap: wrap;
  padding: 6px 10px; margin-bottom: 6px; border-radius: 8px;
  border: 1px solid color-mix(in srgb, var(--ad-strategic, #6d4ec7) 30%, var(--ad-line, #e1e6ee));
  background: var(--ad-strategic-soft, #f3effe);
  color: var(--ad-ink, #232a35); font-size: 11.5px; line-height: 1.45;
}
.ad-macro-pill {
  display: inline-flex; align-items: center; padding: 1px 7px; border-radius: 999px;
  background: color-mix(in srgb, var(--ad-strategic, #6d4ec7) 16%, transparent);
  color: var(--ad-strategic, #6d4ec7); font-size: 10.5px; font-weight: 600; white-space: nowrap;
}
.ad-graph-bar { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; margin-bottom: 6px; }
.ad-graph-legend { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; font-size: 11px; }
.lg-btn {
  display: inline-flex; align-items: center; gap: 5px; padding: 2px 8px; height: 24px;
  border: 1px solid var(--ad-line, #e1e6ee); border-radius: 999px;
  background: var(--ad-paper, #fff); color: var(--ad-ink, var(--tx-3));
  font: inherit; font-size: 11px; cursor: pointer; transition: opacity .15s ease, border-color .15s ease, background .15s ease;
}
.lg-btn:hover { border-color: var(--ad-accent, #c45120); }
.lg-btn.off { opacity: 0.42; background: transparent; text-decoration: line-through; }
.lg-btn b { font-weight: 600; color: var(--ad-dim, #647082); font-size: 10.5px; }
.lg-btn i { display: inline-block; width: 16px; height: 0; border-top: 2px solid var(--ad-accent, #c45120); }
.lg-btn.api i { border-top-color: var(--ad-blue, #236da8); }
.lg-btn.event i { border-top: 2px dashed var(--ad-event, #5b8fc4); }
.lg-btn.depends_on i { border-top: 2px dashed var(--ad-strategic, #6d4ec7); }
.btn-flow-on { border-color: color-mix(in srgb, var(--ad-accent, #c45120) 45%, var(--ad-line, #e1e6ee)); color: var(--ad-accent, #c45120); }
.ad-sys-viewport {
  position: relative; overflow: hidden; border: 1px solid var(--ad-line, #e1e6ee); border-radius: 10px;
  background: radial-gradient(var(--ad-canvas-dot, #e1e6ee) .8px, transparent 1px) 0 0 / 16px 16px, var(--ad-canvas, #fafafa);
  cursor: grab; touch-action: none;
}
.ad-sys-viewport.dragging { cursor: grabbing; }
.ad-sys-canvas { position: relative; transform-origin: top left; transition: transform .08s ease-out; }
.ad-sys-viewport.dragging .ad-sys-canvas { transition: none; }
.ad-sys-edges { position: absolute; left: 0; top: 0; overflow: visible; pointer-events: none; }
.ad-sys-edge { transition: opacity .18s ease; }
.ad-sys-edge-line { stroke-width: 1.5; opacity: .76; transition: stroke-width .16s ease, opacity .16s ease; }
.ad-sys-edge.entry .ad-sys-edge-line { stroke: var(--ad-accent, #d96738); }
.ad-sys-edge.api .ad-sys-edge-line { stroke: var(--ad-blue, #236da8); }
.ad-sys-edge.event .ad-sys-edge-line { stroke: var(--ad-event, #5b8fc4); stroke-dasharray: 6 4; }
.ad-sys-edge.depends_on .ad-sys-edge-line { stroke: var(--ad-strategic, #6d4ec7); stroke-dasharray: 5 3; opacity: .88; }
.ad-sys-edge-flow {
  stroke-width: 1.8; stroke-dasharray: 5 7; opacity: .55; pointer-events: none;
  animation: ad-dash-flow 1.2s linear infinite;
}
.ad-sys-edge-flow.strong { stroke-width: 2.4; opacity: .92; animation-duration: .85s; }
.ad-sys-edge-flow.entry { stroke: var(--ad-accent, #d96738); }
.ad-sys-edge-flow.api { stroke: var(--ad-blue, #236da8); }
.ad-sys-edge-flow.event { stroke: var(--ad-event, #5b8fc4); }
.ad-sys-edge-flow.depends_on { stroke: var(--ad-strategic, #6d4ec7); opacity: .45; }
.ad-sys-pulse { pointer-events: none; filter: drop-shadow(0 0 3px currentColor); }
.ad-sys-pulse.entry { fill: var(--ad-accent, #d96738); color: var(--ad-accent, #d96738); }
.ad-sys-pulse.api { fill: var(--ad-blue, #236da8); color: var(--ad-blue, #236da8); }
.ad-sys-pulse.event { fill: var(--ad-event, #5b8fc4); color: var(--ad-event, #5b8fc4); }
.ad-sys-pulse.depends_on { fill: var(--ad-strategic, #6d4ec7); color: var(--ad-strategic, #6d4ec7); }
.arrow-fill.entry { fill: var(--ad-accent, #d96738); }
.arrow-fill.api { fill: var(--ad-blue, #236da8); }
.arrow-fill.event { fill: var(--ad-event, #5b8fc4); }
.arrow-fill.depends_on { fill: var(--ad-strategic, #6d4ec7); }
.t-strategic {
  background: var(--ad-strategic-soft, #f3effe);
  color: var(--ad-strategic, #6d4ec7);
  border-color: color-mix(in srgb, var(--ad-strategic, #6d4ec7) 35%, transparent);
}
.ad-sys-edge.dim { opacity: 0.12; }
.ad-sys-edge.highlighted .ad-sys-edge-line,
.ad-sys-edge.selected .ad-sys-edge-line { stroke-width: 2.4; opacity: 1; }
.ad-sys-edge.selected .ad-sys-edge-line { filter: drop-shadow(0 0 3px currentColor); }
.ad-sys-edge:hover .ad-sys-edge-line { stroke-width: 2.3; opacity: 1; }
.ad-sys-edge-hit { stroke: transparent; stroke-width: 14; pointer-events: stroke; cursor: pointer; }
.ad-sys-edge-label { font-size: 11px; font-weight: 600; fill: var(--ad-blue, #236da8); pointer-events: none; paint-order: stroke; stroke: var(--ad-paper, #fff); stroke-width: 4px; }
.ad-graph-node {
  position: absolute; box-sizing: border-box; font-family: inherit; color: var(--ad-ink, var(--tx-2));
  transition: transform .16s ease, opacity .18s ease, border-color .16s ease, box-shadow .16s ease;
}
.ad-graph-node.endpoint {
  display: flex; align-items: center; justify-content: center; padding: 0 9px;
  border: 1px solid var(--ad-line, #e1e6ee); border-radius: 8px; background: var(--ad-paper, #fff);
  box-shadow: 0 1px 3px rgba(25, 40, 62, .04);
  cursor: pointer; text-align: center;
}
.ad-graph-node.endpoint:last-of-type { border-style: dashed; }
.ad-graph-node.endpoint b { font-size: 12px; font-weight: 600; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.ad-graph-node.endpoint:hover { border-color: var(--ad-accent, #c45120); color: var(--ad-accent, #c45120); transform: translateY(-2px); box-shadow: 0 4px 10px rgba(217, 103, 56, .14); }
.ad-graph-node.ext-sys {
  display: flex; flex-direction: column; align-items: flex-start; justify-content: center; gap: 1px; padding: 4px 10px;
  border: 1px solid var(--ad-line, #e1e6ee); border-left: 3px solid var(--ad-blue, #236da8); border-radius: 8px;
  background: color-mix(in srgb, var(--ad-paper, #fff) 93%, var(--ad-ice, #edf5fc));
  box-shadow: 0 1px 4px rgba(25, 40, 62, .05); cursor: pointer; text-align: left; overflow: hidden;
}
.ad-graph-node.ext-sys b { font-size: 12px; font-weight: 600; max-width: 100%; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.ad-graph-node.ext-sys small { font-size: 9.5px; color: var(--ad-blue, #236da8); white-space: nowrap; }
.ad-graph-node.ext-sys:hover { border-color: var(--ad-blue, #236da8); transform: translateY(-2px); box-shadow: 0 4px 10px rgba(35, 109, 168, .15); }
.ad-graph-node.pbc {
  border: 1px solid var(--ad-line, #e1e6ee); border-top: 3px solid var(--ad-accent, #d96738);
  border-radius: 9px; background: var(--ad-paper, #fff);
  box-shadow: 0 2px 6px rgba(25, 40, 62, .04);
  cursor: pointer; overflow: hidden;
}
.ad-graph-node.pbc:hover { border-color: var(--ad-accent, #c45120); transform: translateY(-2px); box-shadow: 0 6px 16px rgba(25, 40, 62, .09); z-index: 2; }
.ad-graph-node.selected { outline: 2px solid var(--ad-accent, #c45120); outline-offset: 1px; z-index: 3; box-shadow: 0 6px 18px rgba(217, 103, 56, .16); }
.ad-graph-node.dim { opacity: 0.24; }
.pbc-head { position: absolute; left: 0; top: 0; right: 0; padding: 7px 10px 0; box-sizing: border-box; }
.pbc-macro-body {
  position: absolute; left: 10px; right: 10px; top: 46px; bottom: 28px;
  display: flex; flex-direction: column; gap: 5px; overflow: hidden;
}
.pbc-macro-badge {
  align-self: flex-start; font-size: 9.5px; font-weight: 600; line-height: 1.3;
  padding: 1px 6px; border-radius: 999px; white-space: nowrap;
}
.pbc-macro-badge.unbound {
  background: var(--ad-strategic-soft, #f3effe);
  color: var(--ad-strategic, #6d4ec7);
  border: 1px solid color-mix(in srgb, var(--ad-strategic, #6d4ec7) 32%, transparent);
}
.pbc-macro-badge.bound {
  background: var(--ad-ice, #edf5fc);
  color: var(--ad-blue, #236da8);
  border: 1px solid color-mix(in srgb, var(--ad-blue, #236da8) 30%, transparent);
}
.pbc-macro-resp {
  margin: 0; font-size: 11px; line-height: 1.42; color: var(--ad-dim, #647082);
  display: -webkit-box; -webkit-line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden;
  word-break: break-word;
}
.pbc-macro-ctxs {
  display: flex; flex-wrap: wrap; gap: 4px; margin-top: auto;
}
.pbc-ctx-chip {
  display: inline-block; max-width: 100%; padding: 1px 6px; border-radius: 4px;
  background: var(--ad-wash, #f7f8fa); border: 1px solid var(--ad-line, #e1e6ee);
  color: var(--ad-ink, #232a35); font-size: 10px; line-height: 1.4;
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
}
.pbc-ctx-chip.more { color: var(--ad-dim, #647082); font-weight: 600; }
.pbc-bind-guide { color: var(--ad-strategic, #6d4ec7); }
.pbc-title { display: flex; flex-direction: column; gap: 1px; min-width: 0; }
.pbc-title b { font-size: 14.5px; font-weight: 650; line-height: 1.3; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; color: var(--ad-ink, #232a35); }
.pbc-sub { font-size: 10.5px; line-height: 1.3; color: var(--ad-dim, #647082); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.svc-node {
  position: absolute; box-sizing: border-box; display: flex; align-items: center; padding: 0 8px;
  border: 1px solid transparent; border-radius: 5px; background: var(--ad-wash, #f7f8fa);
  color: var(--ad-ink, #232a35); font-size: 11.5px; line-height: 1;
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis; transition: border-color .14s ease, color .14s ease;
}
.svc-node:hover { border-color: var(--ad-accent, #c45120); color: var(--ad-accent, #c45120); }
.res-node {
  position: absolute; box-sizing: border-box; display: flex; align-items: center; padding: 0 8px;
  border-radius: 0; background: var(--ad-ice, #edf5fc); color: var(--ad-blue, #236da8);
  font-size: 11px; line-height: 1; white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
}
.res-node.res-top { border-radius: 5px 5px 0 0; }
.res-node.res-bottom { border-radius: 0 0 5px 5px; }
.res-node.res-top.res-bottom { border-radius: 5px; }
.res-node.res-middleware { font-size: 10.5px; }
.pbc-enter {
  position: absolute; left: 10px; bottom: 4px; height: 22px; padding: 0;
  border: 0; background: transparent; color: var(--ad-accent, #c45120);
  font-size: 11px; font-weight: 500; cursor: pointer; text-align: left;
}
.pbc-enter:hover:not(:disabled) { text-decoration: underline; }
.pbc-enter:disabled { color: var(--ad-dim, #647082); cursor: not-allowed; opacity: .65; }
.ad-graph-foot { display: flex; flex-wrap: wrap; align-items: flex-start; gap: 6px 10px; margin-top: 6px; }
.ad-graph-inspector {
  flex: 1 1 460px; border: 1px solid var(--ad-line, #e1e6ee); border-radius: 6px; padding: 5px 8px;
  background: var(--ad-paper, #fff); min-height: 28px; display: flex; flex-direction: column; gap: 2px; box-sizing: border-box;
  font-size: 11.5px;
}
.ad-graph-details { flex: 0 1 auto; min-width: 0; }
.ad-graph-details summary { cursor: pointer; color: var(--ad-dim, #647082); font-size: 11.5px; line-height: 28px; white-space: nowrap; }
.ad-entry-list { display: flex; flex-direction: column; gap: 3px; margin-top: 4px; max-height: 180px; overflow: auto; min-width: 420px; }
.ov-entry { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; padding: 3px 0; border-top: 1px dashed var(--ad-line, #e1e6ee); min-width: 0; }
.ov-arrow { color: var(--ad-blue, #236da8); font-size: 11.5px; }
.ov-end { border: 1px dashed var(--ad-line, #e1e6ee); border-radius: 6px; padding: 1px 6px; background: var(--ad-paper, #fff); }
.ov-end-unregistered { border-style: dotted; color: var(--warn-2); }
@media (prefers-reduced-motion: reduce) {
  .ad-sys-edge-flow { animation: none; }
  .ad-sys-pulse { display: none; }
}
</style>
