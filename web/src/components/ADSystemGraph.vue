<script setup>
// 项目级整体 AD 系统关系图（Gitee #IL4IG5）：
// 五端在北、五域在南，域内服务独立节点、数据与中间件归本域；自动布局、可平移缩放。
// 纯布局在 adOverviewGraph.js，这里只做 SVG/HTML 渲染、选中高亮与下钻。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { buildSystemGraph, GRAPH_KIND_LABEL } from '../adOverviewGraph.js';

const props = defineProps({
  graph: { type: Object, default: () => ({ pbcs: [], entryEdges: [], deps: [], flows: [] }) },
  endpoints: { type: Array, default: () => [] },
});
const emit = defineEmits(['enter-pbc']);

const layout = computed(() => buildSystemGraph(props.graph, { endpoints: props.endpoints }));
const selectedNode = ref(null); // { type: 'pbc'|'endpoint', key }
const selectedEdge = ref(''); // edge id
const viewport = ref(null);
const scale = ref(1);
const pan = ref({ x: 0, y: 0 });
const viewportH = ref(420);
const dragging = ref(false);
let dragStart = null;

const selectedNodeData = computed(() => {
  if (!selectedNode.value) return null;
  if (selectedNode.value.type === 'pbc') {
    return layout.value.pbcNodes.find((n) => n.key === selectedNode.value.key) || null;
  }
  return layout.value.endpointNodes.find((n) => n.name === selectedNode.value.key) || null;
});
const selectedEdgeData = computed(() => layout.value.edges.find((e) => e.id === selectedEdge.value) || null);

function edgeConnected(edge) {
  if (selectedEdge.value) return edge.id === selectedEdge.value;
  const n = selectedNode.value;
  if (!n) return true;
  if (n.type === 'pbc') return edge.from === n.key || edge.to === n.key;
  if (n.type === 'endpoint') return edge.from === n.key;
  return true;
}
function nodeActive(node) {
  if (selectedEdgeData.value) {
    return node.key === selectedEdgeData.value.from || node.key === selectedEdgeData.value.to;
  }
  if (!selectedNode.value) return false;
  if (selectedNode.value.type === 'pbc') return selectedNode.value.key === node.key;
  return selectedNode.value.key === node.key;
}
function nodeDim(node) {
  if (selectedEdgeData.value) {
    return !(node.key === selectedEdgeData.value.from || node.key === selectedEdgeData.value.to);
  }
  const n = selectedNode.value;
  if (!n || (n.type === 'pbc' && n.key === node.key) || (n.type === 'endpoint' && n.key === node.key)) return false;
  const edges = layout.value.edges.filter((e) => edgeConnected(e));
  return !edges.some((e) => e.from === node.key || e.to === node.key);
}
function selectNode(node) {
  selectedEdge.value = '';
  selectedNode.value = { type: node.type, key: node.key };
}
function selectEdge(edge) {
  selectedNode.value = null;
  selectedEdge.value = edge.id;
}
function clearSelection() {
  selectedNode.value = null;
  selectedEdge.value = '';
}
function enterPBC(pbc) {
  emit('enter-pbc', pbc.record || pbc);
}
function fit() {
  const el = viewport.value;
  const w = el ? el.clientWidth : 900;
  const next = Math.min(1, Math.max(0.25, (w - 4) / layout.value.width));
  scale.value = Math.round(next * 1000) / 1000;
  const usedW = layout.value.width * scale.value;
  pan.value = { x: usedW < w - 4 ? Math.round((w - usedW) / 2) : 0, y: 0 };
  viewportH.value = Math.max(250, Math.min(640, Math.round(layout.value.height * scale.value + 6)));
}
function zoomBy(factor) {
  const next = Math.min(2, Math.max(0.25, scale.value * factor));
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
  dragStart = { x: e.clientX, y: e.clientY, panX: pan.value.x, panY: pan.value.y };
  window.addEventListener('pointermove', onPointerMove);
  window.addEventListener('pointerup', onPointerUp);
}
function onPointerMove(e) {
  if (!dragging.value || !dragStart) return;
  pan.value = { x: dragStart.panX + (e.clientX - dragStart.x), y: dragStart.panY + (e.clientY - dragStart.y) };
}
function onPointerUp() {
  dragging.value = false;
  dragStart = null;
  window.removeEventListener('pointermove', onPointerMove);
  window.removeEventListener('pointerup', onPointerUp);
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
function entryItemsOfEndpoint(name) {
  return (props.graph.entryEdges || []).filter((e) => e.endpoint === name);
}
function edgeConnectedCount(kind) {
  return layout.value.edges.filter((e) => e.kind === kind).length;
}

let ro = null;
onMounted(() => {
  fit();
  if (typeof ResizeObserver !== 'undefined' && viewport.value) {
    ro = new ResizeObserver(() => { fit(); });
    ro.observe(viewport.value);
  }
});
onBeforeUnmount(() => {
  if (ro) ro.disconnect();
  window.removeEventListener('pointermove', onPointerMove);
  window.removeEventListener('pointerup', onPointerUp);
});
watch(() => [props.graph && props.graph.pbcs && props.graph.pbcs.length, props.graph && props.graph.entryEdges && props.graph.entryEdges.length, props.graph && props.graph.deps && props.graph.deps.length, props.graph && props.graph.flows && props.graph.flows.length], () => {
  selectedEdge.value = '';
  if (selectedNode.value) {
    const still = selectedNode.value.type === 'pbc'
      ? layout.value.pbcNodes.some((n) => n.key === selectedNode.value.key)
      : layout.value.endpointNodes.some((n) => n.name === selectedNode.value.key);
    if (!still) selectedNode.value = null;
  }
  fit();
});
</script>

<template>
  <div class="ad-sysgraph" data-testid="ad-system-graph">
    <div class="ad-graph-bar">
      <div class="ad-graph-legend">
        <span class="lg entry"><i /> 入口调用</span>
        <span class="lg api"><i /> PBC 调用</span>
        <span class="lg event"><i /> 异步事件</span>
      </div>
      <span class="spacer" />
      <button type="button" class="btn tiny" data-testid="ad-graph-zoom-out" title="缩小" @click="zoomBy(0.82)">－</button>
      <span class="small mono muted" data-testid="ad-graph-zoom">{{ Math.round(scale * 100) }}%</span>
      <button type="button" class="btn tiny" data-testid="ad-graph-zoom-in" title="放大" @click="zoomBy(1.22)">＋</button>
      <button type="button" class="btn tiny" data-testid="ad-graph-fit" title="适配视图" @click="fit">适配</button>
      <button v-if="selectedNode || selectedEdge" type="button" class="btn tiny" data-testid="ad-graph-clear-select" @click="clearSelection">取消定位</button>
    </div>

    <div
      ref="viewport"
      class="ad-sys-viewport"
      :class="{ dragging }"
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
          </defs>
          <g
            v-for="e in layout.edges"
            :key="e.id"
            class="ad-sys-edge"
            :class="[e.kind, { selected: selectedEdge === e.id, dim: !edgeConnected(e) }]"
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
              :stroke-dasharray="e.kind === 'event' ? '6 4' : null"
              :marker-end="`url(#ad-arrow-${e.kind})`"
            />
            <path
              class="ad-sys-edge-hit"
              :d="e.d"
              fill="none"
              data-graph-edge-hit
              @click.stop="selectEdge(e)"
            >
              <title>{{ kindLabel(e.kind) }}：{{ e.fromName }} → {{ e.toName }}（{{ e.labels.join('、') }}）</title>
            </path>
            <text
              v-if="selectedEdge === e.id"
              class="ad-sys-edge-label"
              :x="e.labelX"
              :y="e.labelY"
              text-anchor="middle"
            >{{ e.kind === 'entry' ? `入口 × ${e.count}` : e.label }}</text>
          </g>
        </svg>

        <!-- 端节点（北） -->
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
          @click.stop="selectNode(n)"
        >
          <b>{{ n.name }}</b>
        </button>

        <!-- PBC 域卡片（南），域内服务与数据/中间件是独立节点 -->
        <div
          v-for="n in layout.pbcNodes"
          :key="n.id"
          class="ad-graph-node pbc"
          :class="{ selected: nodeActive(n), dim: nodeDim(n) }"
          :style="{ left: n.x + 'px', top: n.y + 'px', width: n.w + 'px', height: n.h + 'px' }"
          data-testid="ad-overview-pbc"
          :data-pbc-key="n.key"
          :data-unit="n.record.unit || ''"
          :data-graph-node="'pbc:' + n.key"
          :title="(n.name || '') + (n.record.responsibility ? ' · ' + n.record.responsibility : '')"
          @click.stop="selectNode(n)"
          @dblclick.stop="enterPBC(n)"
        >
          <div class="pbc-head">
            <div class="pbc-title">
              <span class="pbc-sub">PBC 0{{ n.index || 1 }} · {{ pbcSourceText(n.record) }}</span>
              <b>{{ n.name }}</b>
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
            type="button"
            class="pbc-enter"
            :disabled="!n.record.unit"
            :title="n.record.unit ? '打开该 PBC 的 PBC AD' : '没有对应交付单元，无法下钻'"
            data-testid="ad-overview-enter-pbc"
            @click.stop="enterPBC(n)"
          >进入 PBC AD ↘</button>
        </div>
      </div>
    </div>

    <div class="ad-graph-foot">
      <div class="ad-graph-inspector" data-testid="ad-graph-inspector">
        <template v-if="selectedEdgeData">
          <div class="row wrap" style="gap: 6px">
            <span class="tag" :class="selectedEdgeData.kind === 'event' ? 't-warn' : 't-info'" style="font-size: 9px">{{ kindLabel(selectedEdgeData.kind) }}</span>
            <b class="small">{{ selectedEdgeData.fromName }} → {{ selectedEdgeData.toName }}</b>
            <span class="small muted">{{ selectedEdgeData.count }} 条</span>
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
          <div v-if="selectedNodeData.record.unit" class="small muted">单元 {{ selectedNodeData.record.unitName || selectedNodeData.record.unit }} · {{ selectedNodeData.record.version || '—' }}</div>
        </template>
        <template v-else-if="selectedNodeData && selectedNodeData.type === 'endpoint'">
          <div class="row wrap" style="gap: 6px">
            <b class="small">端：{{ selectedNodeData.name }}</b>
            <span class="small muted">{{ entryItemsOfEndpoint(selectedNodeData.name).length }} 条入口接口</span>
          </div>
          <div v-for="(e, i) in entryItemsOfEndpoint(selectedNodeData.name)" :key="'epd-' + i" class="small mono">
            {{ e.method }} {{ e.path }} → {{ e.providerName }}
            <span v-if="e.unregisteredConsumer" class="tag t-warn" style="font-size: 9px">未登记消费方</span>
          </div>
        </template>
        <template v-else>
          <span class="small muted">点击端或 PBC 节点定位高亮；点击连线查看关系明细；拖动空白处平移，Ctrl/⌘ + 滚轮或按钮缩放。</span>
        </template>
      </div>

      <details class="ad-graph-details" data-testid="ad-overview-entries-details">
        <summary class="small">入口接口明细（{{ (graph.entryEdges || []).length }}）</summary>
        <div class="ad-entry-list">
          <div v-for="(e, i) in graph.entryEdges || []" :key="'entry-' + i" class="ov-entry" data-testid="ad-overview-entry-edge">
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
.ad-sysgraph { min-width: 0; border: 0; border-radius: 0; background: transparent; padding: 0; }
.ad-graph-bar { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; margin-bottom: 6px; }
.ad-graph-legend { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; font-size: 11.5px; color: var(--ad-dim, var(--tx-6)); }
.ad-graph-legend .lg { display: inline-flex; align-items: center; gap: 5px; }
.ad-graph-legend .lg i { display: inline-block; width: 20px; height: 0; border-top: 2px solid var(--ad-accent, #c45120); }
.ad-graph-legend .lg.api i { border-top-color: var(--ad-blue, #236da8); }
.ad-graph-legend .lg.event i { border-top: 2px dashed var(--ad-event, #5b8fc4); }
.ad-sys-viewport {
  position: relative; overflow: hidden; border: 1px solid var(--ad-line, #e1e6ee); border-radius: 10px;
  background: radial-gradient(var(--ad-canvas-dot, #e1e6ee) .8px, transparent 1px) 0 0 / 16px 16px, var(--ad-canvas, #fafafa);
  cursor: grab; touch-action: none;
}
.ad-sys-viewport.dragging { cursor: grabbing; }
.ad-sys-canvas { position: relative; transform-origin: top left; }
.ad-sys-edges { position: absolute; left: 0; top: 0; overflow: visible; pointer-events: none; }
.ad-sys-edge-line { stroke-width: 1.5; opacity: .78; }
.ad-sys-edge.entry .ad-sys-edge-line { stroke: var(--ad-accent, #d96738); }
.ad-sys-edge.api .ad-sys-edge-line { stroke: var(--ad-blue, #236da8); }
.ad-sys-edge.event .ad-sys-edge-line { stroke: var(--ad-event, #5b8fc4); stroke-dasharray: 6 4; }
.arrow-fill.entry { fill: var(--ad-accent, #d96738); }
.arrow-fill.api { fill: var(--ad-blue, #236da8); }
.arrow-fill.event { fill: var(--ad-event, #5b8fc4); }
.ad-sys-edge.dim { opacity: 0.14; }
.ad-sys-edge.selected .ad-sys-edge-line { stroke-width: 2.6; opacity: 1; filter: drop-shadow(0 0 3px currentColor); }
.ad-sys-edge:hover .ad-sys-edge-line { stroke-width: 2.2; opacity: 1; }
.ad-sys-edge-hit { stroke: transparent; stroke-width: 14; pointer-events: stroke; cursor: pointer; }
.ad-sys-edge-label { font-size: 11px; fill: var(--ad-blue, #236da8); pointer-events: none; paint-order: stroke; stroke: var(--ad-paper, #fff); stroke-width: 4px; }
.ad-graph-node { position: absolute; box-sizing: border-box; font-family: inherit; color: var(--ad-ink, var(--tx-2)); }
.ad-graph-node.endpoint {
  display: flex; align-items: center; justify-content: center; padding: 0 10px;
  border: 1px solid var(--ad-line, #e1e6ee); border-radius: 9px; background: var(--ad-paper, #fff);
  box-shadow: var(--ad-shadow-sm, 0 2px 5px rgba(25, 40, 62, .03));
  cursor: pointer; text-align: center;
}
.ad-graph-node.endpoint:last-of-type { border-style: dashed; }
.ad-graph-node.endpoint b { font-size: 13px; font-weight: 600; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.ad-graph-node.endpoint:hover { border-color: var(--ad-accent, #c45120); color: var(--ad-accent, #c45120); }
.ad-graph-node.pbc {
  border: 1px solid var(--ad-line, #e1e6ee); border-top: 3px solid var(--ad-accent, #d96738);
  border-radius: 9px; background: var(--ad-paper, #fff);
  box-shadow: var(--ad-shadow, 0 2px 5px rgba(25, 40, 62, .03));
  cursor: pointer; overflow: hidden; transition: border-color .15s ease, box-shadow .15s ease;
}
.ad-graph-node.pbc:hover { border-color: var(--ad-accent, #c45120); border-top-color: var(--ad-accent, #c45120); }
.ad-graph-node.selected { outline: 2px solid var(--ad-accent, #c45120); outline-offset: 1px; z-index: 3; }
.ad-graph-node.dim { opacity: 0.32; }
.pbc-head { position: absolute; left: 0; top: 0; right: 0; padding: 9px 12px 0; box-sizing: border-box; }
.pbc-title { display: flex; flex-direction: column; gap: 1px; min-width: 0; }
.pbc-title b { font-size: 17px; font-weight: 650; line-height: 1.35; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; color: var(--ad-ink, #232a35); }
.pbc-sub { font-size: 12px; line-height: 1.35; color: var(--ad-dim, #647082); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.svc-node {
  position: absolute; box-sizing: border-box; display: flex; align-items: center; padding: 0 9px;
  border: 1px solid transparent; border-radius: 6px; background: var(--ad-wash, #f7f8fa);
  color: var(--ad-ink, #232a35); font-size: 12px; line-height: 1;
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
}
.svc-node:hover { border-color: var(--ad-accent, #c45120); color: var(--ad-accent, #c45120); }
.res-node {
  position: absolute; box-sizing: border-box; display: flex; align-items: center; padding: 0 9px;
  border-radius: 0; background: var(--ad-ice, #edf5fc); color: var(--ad-blue, #236da8);
  font-size: 12px; line-height: 1; white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
}
.res-node.res-top { border-radius: 6px 6px 0 0; }
.res-node.res-bottom { border-radius: 0 0 6px 6px; }
.res-node.res-top.res-bottom { border-radius: 6px; }
.res-node.res-middleware { font-size: 11.5px; }
.pbc-enter {
  position: absolute; left: 12px; bottom: 4px; height: 24px; padding: 0;
  border: 0; background: transparent; color: var(--ad-accent, #c45120);
  font-size: 12px; cursor: pointer; text-align: left;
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
@media (max-width: 820px) {
  .ad-graph-bar { gap: 4px; }
  .ad-graph-legend { gap: 6px; font-size: 10.5px; }
  .ad-entry-list { min-width: 0; }
}
</style>
