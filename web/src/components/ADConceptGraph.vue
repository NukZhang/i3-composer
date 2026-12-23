<script setup>
// 整体概念模型关系图（原型还原）：
// 按 PBC 限界上下文分区全部展开，四色语义、关系语义与基数、跨域事件弧与列表；
// 点击域名下钻 PBC AD 的领域模型，点击概念/关系/跨域事件查看详情。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import {
  CONCEPT_COLORS,
  conceptColorLabel,
  conceptTone,
  layoutConceptBoard,
  parseRelationKind,
  conceptRelationsOf,
} from '../adConceptGraph.js';

const props = defineProps({
  concepts: { type: Array, default: () => [] },
  relations: { type: Array, default: () => [] },
  flows: { type: Array, default: () => [] },
  pbcs: { type: Array, default: () => [] },
  editable: { type: Boolean, default: false },
  savingColor: { type: Boolean, default: false },
});
const emit = defineEmits(['enter-pbc', 'update-concept-color']);

function groupSubtitle(g) {
  // 上下文名只是域名加「上下文」时不重复显示，直接写限界上下文语义。
  if (g.contextName && !g.contextName.startsWith(g.unitName || '') && g.contextName !== g.unitName + '上下文') return g.contextName;
  return '限界上下文';
}
const board = computed(() => layoutConceptBoard(props.concepts, props.relations, { flows: props.flows, pbcs: props.pbcs }));
const canvasEl = ref(null);
const zoom = ref(1);
const selectedKey = ref('');
const selectedRelationKey = ref('');
const selectedFlowKey = ref('');
const activeColorFilter = ref(''); // '' | 'moment_interval' | 'role' | 'party_place_thing' | 'description' | 'unknown'
const hoveredKey = ref('');
const hoveredEdgeId = ref('');
const animateFlow = ref(true);

function fitCanvas() {
  const el = canvasEl.value;
  if (!el || !board.value.width) return;
  const avail = Math.max(320, el.clientWidth - 20);
  const next = Math.min(1, Math.max(0.62, avail / board.value.width));
  zoom.value = Math.round(next * 100) / 100;
}
let ro = null;
onMounted(() => {
  fitCanvas();
  if (typeof ResizeObserver !== 'undefined' && canvasEl.value) {
    ro = new ResizeObserver(() => { fitCanvas(); });
    ro.observe(canvasEl.value);
  }
});
onBeforeUnmount(() => {
  if (ro) ro.disconnect();
});
watch(() => [board.value.width, board.value.height], () => { fitCanvas(); });

const colorCounts = computed(() => {
  const counts = { moment_interval: 0, role: 0, party_place_thing: 0, description: 0, unknown: 0 };
  for (const c of props.concepts || []) {
    if (c && Object.prototype.hasOwnProperty.call(counts, c.color)) counts[c.color]++;
    else counts.unknown++;
  }
  return counts;
});
function toggleColorFilter(val) {
  activeColorFilter.value = activeColorFilter.value === val ? '' : val;
}
function conceptMatchesFilter(c) {
  if (!activeColorFilter.value) return true;
  if (activeColorFilter.value === 'unknown') return conceptTone(c && c.color) === 'tone-unknown';
  return (c && c.color) === activeColorFilter.value;
}
const hoveredNeighbors = computed(() => {
  const k = hoveredKey.value;
  if (!k) return null;
  const set = new Set([k]);
  for (const r of props.relations || []) {
    if (r.fromKey === k) set.add(r.toKey);
    if (r.toKey === k) set.add(r.fromKey);
  }
  return set;
});
const hoveredEdgeObj = computed(() => {
  if (!hoveredEdgeId.value) return null;
  return board.value.crossEdges.find((e) => e.id === hoveredEdgeId.value)
    || board.value.edges.find((e) => e.id === hoveredEdgeId.value)
    || null;
});
function isNodeDimmed(n) {
  if (activeColorFilter.value && !conceptMatchesFilter(n.concept)) return true;
  if (hoveredEdgeObj.value) {
    const r = hoveredEdgeObj.value.relation;
    return n.key !== r.fromKey && n.key !== r.toKey;
  }
  if (hoveredNeighbors.value && !hoveredNeighbors.value.has(n.key)) return true;
  return false;
}
function isNodeHot(n) {
  if (hoveredKey.value === n.key) return true;
  if (hoveredEdgeObj.value) {
    const r = hoveredEdgeObj.value.relation;
    return n.key === r.fromKey || n.key === r.toKey;
  }
  return false;
}
function isEdgeDimmed(e) {
  if (hoveredEdgeId.value) return e.id !== hoveredEdgeId.value;
  if (hoveredKey.value) {
    return e.relation.fromKey !== hoveredKey.value && e.relation.toKey !== hoveredKey.value;
  }
  if (activeColorFilter.value) {
    const a = conceptByKey.value.get(e.relation.fromKey);
    const b = conceptByKey.value.get(e.relation.toKey);
    return !conceptMatchesFilter(a) && !conceptMatchesFilter(b);
  }
  return false;
}
function isEdgeHot(e) {
  if (hoveredEdgeId.value) return e.id === hoveredEdgeId.value;
  return !!hoveredKey.value && (e.relation.fromKey === hoveredKey.value || e.relation.toKey === hoveredKey.value);
}
function pickConceptColor(color) {
  if (!selectedConcept.value || !props.editable || props.savingColor) return;
  if (selectedConcept.value.color === color) return;
  emit('update-concept-color', { concept: selectedConcept.value, color });
}

const conceptByKey = computed(() => {
  const m = new Map();
  for (const c of props.concepts || []) m.set(c.key, c);
  return m;
});
const selectedConcept = computed(() => conceptByKey.value.get(selectedKey.value) || null);
const selectedGroupKey = computed(() => {
  if (!selectedConcept.value) return '';
  const node = board.value.nodeByKey.get(selectedConcept.value.key);
  return node ? node.groupKey : '';
});
const selectedGroup = computed(() => board.value.groupByKey.get(selectedGroupKey.value) || null);
const selectedPbc = computed(() => board.value.groupPbc.get(selectedGroupKey.value) || null);
const selectedRelated = computed(() => (selectedConcept.value ? conceptRelationsOf(selectedConcept.value.key, props.relations) : []));
const selectedRelation = computed(() => {
  if (selectedRelationKey.value) {
    const hit = board.value.edges.find((e) => e.id === selectedRelationKey.value)
      || board.value.crossEdges.find((e) => e.id === selectedRelationKey.value);
    if (hit) return hit;
    const plain = (props.relations || []).find((r) => (r.id || '') === selectedRelationKey.value);
    if (plain) return { id: plain.id, relation: plain, ...parseRelationKind(plain.kind) };
  }
  return null;
});
const selectedFlow = computed(() => (selectedFlowKey.value
  ? (props.flows || []).find((f) => flowKey(f) === selectedFlowKey.value) || null
  : null));

function flowKey(f) {
  return `${f.producerKey || ''}|${f.consumerKey || ''}|${f.topic || ''}`;
}
function groupKeyOfGroup(g) {
  return g ? g.key : '';
}
function pbcOfGroup(g) {
  return board.value.groupPbc.get(groupKeyOfGroup(g)) || null;
}
function enterGroup(g) {
  const pbc = pbcOfGroup(g);
  if (pbc) emit('enter-pbc', pbc);
}
function selectConcept(c) {
  if (!c) return;
  selectedRelationKey.value = '';
  selectedFlowKey.value = '';
  selectedKey.value = c.key;
}
function selectRelation(e) {
  if (!e) return;
  selectedKey.value = '';
  selectedFlowKey.value = '';
  selectedRelationKey.value = e.id;
}
function selectRelationRow(r) {
  if (!r) return;
  selectRelation({ id: r.id || `${r.fromKey}->${r.toKey}`, relation: r, ...parseRelationKind(r.kind) });
}
function selectFlow(f) {
  if (!f) return;
  selectedKey.value = '';
  selectedRelationKey.value = '';
  selectedFlowKey.value = flowKey(f);
}
function closeDrawer() {
  selectedKey.value = '';
  selectedRelationKey.value = '';
  selectedFlowKey.value = '';
}
function zoomBy(factor) {
  const next = Math.min(1.6, Math.max(0.6, zoom.value * factor));
  zoom.value = Math.round(next * 100) / 100;
}
function resetZoom() { zoom.value = 1; }

function edgeLabel(e) {
  const name = e.name || parseRelationKind(e.kind).name;
  const card = e.cardinality || parseRelationKind(e.kind).cardinality;
  return card && card !== '基数未登记' ? `${name} · ${card}` : name;
}
function relationText(r) {
  const m = parseRelationKind(r.kind);
  return `${r.fromName || r.fromKey} —${m.name}${m.cardinality && m.cardinality !== '基数未登记' ? ' ' + m.cardinality : ''}→ ${r.toName || r.toKey}`;
}
function sourceText(c) {
  if (!c) return '';
  const parts = [];
  if (c.unitName || c.unit) parts.push('单元 ' + (c.unitName || c.unit));
  if (c.contextName || c.contextId) parts.push('上下文 ' + (c.contextName || c.contextId));
  if (c.domainName || c.domainId) parts.push('领域 ' + (c.domainName || c.domainId));
  return parts.join(' · ') || '系统';
}
function sourceLocText(c) {
  if (!c || !c.source) return c && c.provenance ? `来源标记 ${c.provenance}（未登记定位）` : '契约未登记来源定位';
  const s = c.source;
  const loc = [s.file, s.section, s.lineStart ? `L${s.lineStart}${s.lineEnd ? '-L' + s.lineEnd : ''}` : ''].filter(Boolean).join(' / ');
  return loc || s.quote || '已登记来源定位（未写文件/章节）';
}
function relationGroupName(key) {
  const node = board.value.nodeByKey.get(key);
  const g = node ? board.value.groupByKey.get(node.groupKey) : null;
  return g ? (g.unitName || g.label) : '';
}

watch(() => [props.concepts.length, props.relations.length], () => {
  if (selectedKey.value && !conceptByKey.value.has(selectedKey.value)) selectedKey.value = '';
  if (selectedRelationKey.value && !selectedRelation.value) selectedRelationKey.value = '';
  if (selectedFlowKey.value && !selectedFlow.value) selectedFlowKey.value = '';
});
</script>

<template>
  <div class="ad-concept-graph" data-testid="ad-concept-graph">
    <div class="row wrap legend4" data-testid="ad-concept-legend4">
      <button
        v-for="c in CONCEPT_COLORS"
        :key="c.value"
        type="button"
        class="tone-pill"
        :class="[c.tone, { on: activeColorFilter === c.value, dim: activeColorFilter && activeColorFilter !== c.value }]"
        :data-testid="'ad-concept-color-filter-' + c.value"
        :title="'点击筛选「' + c.label + '」概念'"
        @click="toggleColorFilter(c.value)"
      >
        <i class="tone-swatch" />
        <span>{{ c.label }}</span>
        <em class="tone-cnt">{{ colorCounts[c.value] }}</em>
      </button>
      <button
        v-if="colorCounts.unknown > 0"
        type="button"
        class="tone-pill tone-unknown"
        :class="{ on: activeColorFilter === 'unknown', dim: activeColorFilter && activeColorFilter !== 'unknown' }"
        data-testid="ad-concept-color-filter-unknown"
        title="点击筛选尚未标注四色语义的概念（点开概念可补标四色）"
        @click="toggleColorFilter('unknown')"
      >
        <i class="tone-swatch" />
        <span>未定色</span>
        <em class="tone-cnt">{{ colorCounts.unknown }}</em>
      </button>
      <span class="spacer" style="flex: 1" />
      <span class="small muted">{{ board.groups.length }} 个限界上下文 · {{ concepts.length }} 个概念 · {{ relations.length }} 条关系</span>
    </div>

    <div class="ad-concept-tools">
      <span class="line-legend"><i class="solid" /> 组内关系</span>
      <span class="line-legend"><i class="cross-solid" /> 跨上下文关系（{{ board.crossEdges.length }}）</span>
      <span class="line-legend"><i class="dash" /> 跨域事件</span>
      <span class="small muted">点击四色筛选 · 悬停概念或关系高亮跨上下文链路</span>
      <span class="spacer" style="flex: 1" />
      <button
        type="button"
        class="btn tiny"
        :class="{ primary: animateFlow }"
        data-testid="ad-concept-animate-toggle"
        title="切换跨上下文流向动效"
        @click="animateFlow = !animateFlow"
      >{{ animateFlow ? '✦ 动效开' : '动效关' }}</button>
      <button type="button" class="btn tiny" data-testid="ad-concept-zoom-out" title="缩小" @click="zoomBy(0.85)">－</button>
      <button type="button" class="btn tiny" data-testid="ad-concept-zoom-reset" title="重置为 100%" @click="resetZoom">{{ Math.round(zoom * 100) }}%</button>
      <button type="button" class="btn tiny" data-testid="ad-concept-zoom-in" title="放大" @click="zoomBy(1.18)">＋</button>
      <button type="button" class="btn tiny" data-testid="ad-concept-zoom-fit" title="适配画布宽度" @click="fitCanvas">适配</button>
    </div>

    <div ref="canvasEl" class="ad-concept-canvas-scroll" data-testid="ad-concept-canvas">
      <div
        class="ad-concept-board"
        :style="{ width: board.width + 'px', height: board.height + 'px', zoom: zoom }"
        data-testid="ad-concept-board"
      >
        <!-- 域分组（限界上下文） -->
        <section
          v-for="g in board.groups"
          :key="'cg-' + g.key"
          class="model-group ad-concept-group"
          :style="{ left: g.x + 'px', top: g.y + 'px', width: g.w + 'px', height: g.h + 'px' }"
          data-testid="ad-concept-group"
          :data-context-key="g.key"
          :data-unit="g.unit"
        >
          <button
            type="button"
            class="group-title context-node"
            data-testid="ad-concept-group-toggle"
            aria-expanded="true"
            :title="pbcOfGroup(g) ? '下钻 ' + (pbcOfGroup(g).name || g.unitName) + ' 的 PBC AD · 领域模型' : '未绑定交付单元，无法下钻'"
            @click="enterGroup(g)"
          >
            <strong>{{ g.unitName || g.label }}</strong>
            <span class="group-sub">{{ groupSubtitle(g) }}</span>
            <span class="group-count">{{ g.concepts.length }} 个概念</span>
            <span class="drill" aria-hidden="true">↘</span>
          </button>
        </section>

        <!-- 关系连线（组内实线 + 跨域虚线） -->
        <svg
          class="ad-concept-edges"
          :viewBox="`0 0 ${board.width} ${board.height}`"
          :width="board.width"
          :height="board.height"
          aria-hidden="true"
        >
          <defs>
            <marker id="ad-concept-tip" markerWidth="6" markerHeight="6" refX="5.6" refY="3" orient="auto">
              <path fill="currentColor" d="M0 0L6 3L0 6Z" />
            </marker>
            <marker id="ad-concept-cross-tip" markerWidth="7" markerHeight="7" refX="6.2" refY="3.5" orient="auto">
              <path class="concept-cross-arrow" d="M0 0L7 3.5L0 7Z" />
            </marker>
            <marker id="ad-concept-flow-tip" markerWidth="6" markerHeight="6" refX="5.6" refY="3" orient="auto">
              <path class="concept-flow-arrow" d="M0 0L6 3L0 6Z" />
            </marker>
          </defs>

          <g
            v-for="a in board.flowArcs"
            :key="'fa-' + a.id"
            class="ad-concept-flow-arc"
            :class="{ flowing: animateFlow }"
            data-testid="ad-concept-flow-arc"
            :data-from="a.fromGroup"
            :data-to="a.toGroup"
          >
            <title>跨域事件：{{ a.fromName }} → {{ a.toName }}（{{ a.flows.length }} 条）</title>
            <path :d="a.d" fill="none" stroke-dasharray="5 4" marker-end="url(#ad-concept-flow-tip)" />
          </g>

          <g
            v-for="e in board.edges"
            :key="'ce-' + e.id"
            class="ad-concept-edge selectable"
            :class="{ selected: selectedRelationKey === e.id, dim: isEdgeDimmed(e), hot: isEdgeHot(e) }"
            data-testid="ad-concept-edge"
            :data-from="e.relation.fromKey"
            :data-to="e.relation.toKey"
            :data-cardinality="e.cardinality"
            :data-kind="e.name"
            @mouseenter="hoveredEdgeId = e.id"
            @mouseleave="hoveredEdgeId === e.id && (hoveredEdgeId = '')"
            @click.stop="selectRelation(e)"
          >
            <title>{{ relationText(e.relation) }}</title>
            <path class="edge-line" :d="e.d" fill="none" marker-end="url(#ad-concept-tip)" />
            <path class="edge-hit" :d="e.d" fill="none" />
          </g>

          <g
            v-for="e in board.crossEdges"
            :key="'cxe-' + e.id"
            class="ad-concept-edge cross selectable"
            :class="{ selected: selectedRelationKey === e.id, dim: isEdgeDimmed(e), hot: isEdgeHot(e), flowing: animateFlow }"
            data-testid="ad-concept-edge"
            data-cross="true"
            :data-from="e.relation.fromKey"
            :data-to="e.relation.toKey"
            :data-cardinality="e.cardinality"
            :data-kind="e.name"
            @mouseenter="hoveredEdgeId = e.id"
            @mouseleave="hoveredEdgeId === e.id && (hoveredEdgeId = '')"
            @click.stop="selectRelation(e)"
          >
            <title>{{ relationText(e.relation) }}</title>
            <path class="edge-halo" :d="e.d" fill="none" />
            <path class="edge-line" :d="e.d" fill="none" marker-end="url(#ad-concept-cross-tip)" />
            <path v-if="animateFlow && !isEdgeDimmed(e)" class="edge-flow-overlay" :d="e.d" fill="none" />
            <circle v-if="animateFlow && isEdgeHot(e)" r="3.2" class="edge-pulse">
              <animateMotion dur="1.2s" repeatCount="indefinite" :path="e.d" />
            </circle>
            <path class="edge-hit" :d="e.d" fill="none" />
          </g>

          <!-- 组内关系标签层 -->
          <g
            v-for="e in board.edges"
            :key="'cl-' + e.id"
            class="ad-concept-edge-label selectable"
            :class="{ selected: selectedRelationKey === e.id, dim: isEdgeDimmed(e), hot: isEdgeHot(e) }"
            data-testid="ad-concept-edge-label"
            :data-from="e.relation.fromKey"
            :data-to="e.relation.toKey"
            :data-cardinality="e.cardinality"
            :data-kind="e.name"
            @mouseenter="hoveredEdgeId = e.id"
            @mouseleave="hoveredEdgeId === e.id && (hoveredEdgeId = '')"
            @click.stop="selectRelation(e)"
          >
            <title>{{ relationText(e.relation) }}</title>
            <text :x="e.labelX" :y="e.labelY" text-anchor="middle">
              <template v-if="e.labelLines && e.labelLines.length > 1">
                <tspan :x="e.labelX" :y="e.labelY">{{ e.labelLines[0] }}</tspan>
                <tspan :x="e.labelX" :dy="12">{{ e.labelLines[1] }}</tspan>
              </template>
              <template v-else>{{ e.labelLines ? e.labelLines[0] : (e.labelText || edgeLabel(e)) }}</template>
            </text>
          </g>
        </svg>

        <!-- 概念节点 -->
        <button
          v-for="n in board.nodes"
          :key="'cn-' + n.key"
          type="button"
          class="object ad-concept-node colored"
          :class="[conceptTone(n.concept.color), { picked: selectedKey === n.key, dim: isNodeDimmed(n), hot: isNodeHot(n), 'long-title': ((n.concept.name || n.concept.id || '').length > 6) }]"
          :style="{ left: n.x + 'px', top: n.y + 'px', width: n.w + 'px', height: n.h + 'px' }"
          data-testid="ad-overview-concept-item"
          :data-concept-key="n.key"
          :data-color="n.concept.color || ''"
          :data-group="n.groupKey"
          :title="(n.concept.name || n.concept.id || '') + ' · ' + conceptColorLabel(n.concept.color)"
          @mouseenter="hoveredKey = n.key"
          @mouseleave="hoveredKey = ''"
          @click.stop="selectConcept(n.concept)"
        >
          <b>{{ n.concept.name || n.concept.id }}</b>
          <span>{{ conceptColorLabel(n.concept.color) }}</span>
        </button>

        <!-- 跨上下文概念关系胶囊徽章（独立最高层，清晰不被卡片遮挡，悬停高亮两端概念与整条链路） -->
        <button
          v-for="e in board.crossEdges"
          :key="'cxl-' + e.id"
          type="button"
          class="ad-cross-rel-pill"
          :class="{ selected: selectedRelationKey === e.id, dim: isEdgeDimmed(e), hot: isEdgeHot(e) }"
          :style="{ left: e.labelX + 'px', top: e.labelY + 'px' }"
          data-testid="ad-concept-edge-label"
          data-cross="true"
          :data-from="e.relation.fromKey"
          :data-to="e.relation.toKey"
          :data-cardinality="e.cardinality"
          :data-kind="e.name"
          :title="relationText(e.relation) + '（点击查看关系语义）'"
          @mouseenter="hoveredEdgeId = e.id"
          @mouseleave="hoveredEdgeId === e.id && (hoveredEdgeId = '')"
          @click.stop="selectRelation(e)"
        >{{ e.labelText || edgeLabel(e) }}</button>

        <!-- 跨域事件面板（原型 map-note；>5 上下文时横铺多列更省空间） -->
        <section
          v-if="board.flowPanel"
          class="map-note ad-concept-flow-note"
          :class="{ wide: board.flowPanel.wide }"
          data-testid="ad-overview-concept-flows"
          :style="{ left: board.flowPanel.x + 'px', top: board.flowPanel.y + 'px', width: board.flowPanel.w + 'px', height: board.flowPanel.h + 'px' }"
        >
          <b>跨域事件（{{ board.flows.length }}）</b>
          <div class="flow-note-grid">
            <button
              v-for="f in board.flows"
              :key="'fl-' + flowKey(f)"
              type="button"
              class="flow-note-item"
              :class="{ on: selectedFlowKey === flowKey(f) }"
              :data-topic="f.topic || ''"
              :data-from="f.producerKey || ''"
              :data-to="f.consumerKey || ''"
              @click.stop="selectFlow(f)"
            >
              <span class="flow-pair">{{ f.producerName || f.producerKey }} → {{ f.consumerName || f.consumerKey }}</span>
              <span class="flow-topic mono">{{ f.topic }}</span>
            </button>
          </div>
          <div v-if="!board.flows.length" class="small muted">未登记跨域事件（判不了）</div>
        </section>
      </div>
    </div>

    <details class="ad-concept-relations" data-testid="ad-overview-concept-relations">
      <summary class="small muted">概念关系清单（{{ relations.length }}）· 点击任一条查看语义</summary>
      <div
        v-for="r in relations"
        :key="'rel-' + (r.id || r.fromKey + r.toKey)"
        class="ad-concept-rel-row"
        data-testid="ad-overview-concept-relation"
        :data-cardinality="parseRelationKind(r.kind).cardinality"
        @click="selectRelationRow(r)"
      >
        <b class="small">{{ r.fromName || r.fromKey }}</b>
        <span class="ov-arrow">—{{ parseRelationKind(r.kind).name }}<template v-if="parseRelationKind(r.kind).cardinality !== '基数未登记'"> · {{ parseRelationKind(r.kind).cardinality }}</template>→</span>
        <b class="small">{{ r.toName || r.toKey }}</b>
        <span class="small muted">{{ r.unit || '系统' }}</span>
      </div>
      <div v-if="!relations.length" class="small muted">未登记概念关系（判不了）</div>
    </details>

    <!-- 概念详情抽屉 -->
    <div v-if="selectedConcept" class="ad-concept-drawer-mask" data-testid="ad-overview-concept-drawer" @click.self="closeDrawer">
      <aside class="ad-concept-drawer" role="dialog" aria-modal="true">
        <div class="row" style="gap: 8px; margin-bottom: 8px">
          <div>
            <small class="muted">{{ selectedGroup ? (selectedGroup.unitName || selectedGroup.label) : '概念' }}<template v-if="selectedGroup && selectedGroup.contextName"> / {{ selectedGroup.contextName }}</template></small>
            <h4 style="margin: 2px 0; font-size: 17px">{{ selectedConcept.name || selectedConcept.id }}</h4>
          </div>
          <span class="spacer" style="flex: 1" />
          <button type="button" class="btn tiny" data-testid="ad-concept-drawer-close" @click="closeDrawer">关闭 ×</button>
        </div>
        <div class="drawer-section">
          <h5>定义</h5>
          <p class="small">{{ selectedConcept.definition || '契约未登记定义' }}</p>
          <div class="small"><span class="muted">四色语义</span>：<span :class="'tone-chip ' + conceptTone(selectedConcept.color)">{{ conceptColorLabel(selectedConcept.color) }}</span></div>
          <div v-if="editable && selectedConcept.unit" class="concept-color-picker" data-testid="ad-concept-color-picker">
            <span class="small muted">补标 / 调整四色：</span>
            <div class="row wrap" style="gap: 6px; margin-top: 6px">
              <button
                v-for="c in CONCEPT_COLORS"
                :key="'pick-' + c.value"
                type="button"
                class="tone-pill"
                :class="[c.tone, { on: selectedConcept.color === c.value }]"
                :disabled="savingColor"
                :data-testid="'ad-concept-color-set-' + c.value"
                @click="pickConceptColor(c.value)"
              >
                <i class="tone-swatch" />
                <span>{{ c.label }}</span>
              </button>
            </div>
          </div>
          <div class="small"><span class="muted">标识</span>：{{ selectedConcept.id || selectedConcept.key }}</div>
        </div>
        <div class="drawer-section">
          <h5>来源</h5>
          <div class="small"><span class="muted">单元 / 上下文 / 领域</span>：{{ sourceText(selectedConcept) }}</div>
          <div class="small"><span class="muted">来源定位</span>：{{ sourceLocText(selectedConcept) }}</div>
          <button
            v-if="selectedPbc"
            type="button"
            class="btn small"
            style="margin-top: 8px"
            data-testid="ad-concept-enter-pbc"
            @click="enterGroup(selectedGroup)"
          >打开 {{ selectedPbc.name || selectedGroup.unitName }} · PBC AD 领域模型 ↘</button>
        </div>
        <div class="drawer-section">
          <h5>关联对象（{{ selectedRelated.length }}）</h5>
          <button
            v-for="(x, i) in selectedRelated"
            :key="'sr-' + i"
            type="button"
            class="concept-related-item"
            @click="selectConcept(conceptByKey.get(x.otherKey))"
          >
            {{ x.dir === 'out' ? '→' : '←' }} {{ x.otherName }}
            <span class="muted">（{{ parseRelationKind(x.relation.kind).name }}<template v-if="parseRelationKind(x.relation.kind).cardinality !== '基数未登记'"> · {{ parseRelationKind(x.relation.kind).cardinality }}</template>）</span>
          </button>
          <div v-if="!selectedRelated.length" class="small muted">没有登记概念关系</div>
        </div>
      </aside>
    </div>

    <!-- 关系详情抽屉 -->
    <div v-if="selectedRelation" class="ad-concept-drawer-mask" data-testid="ad-overview-concept-relation-drawer" @click.self="closeDrawer">
      <aside class="ad-concept-drawer" role="dialog" aria-modal="true">
        <div class="row" style="gap: 8px; margin-bottom: 8px">
          <div>
            <small class="muted">概念关系 · {{ selectedRelation.relation.unit || '系统' }}</small>
            <h4 style="margin: 2px 0; font-size: 17px">{{ selectedRelation.fromName || selectedRelation.relation.fromName || selectedRelation.relation.fromKey }} → {{ selectedRelation.toName || selectedRelation.relation.toName || selectedRelation.relation.toKey }}</h4>
          </div>
          <span class="spacer" style="flex: 1" />
          <button type="button" class="btn tiny" data-testid="ad-concept-relation-drawer-close" @click="closeDrawer">关闭 ×</button>
        </div>
        <div class="drawer-section">
          <h5>关系语义</h5>
          <div class="small"><span class="muted">关系</span>：{{ parseRelationKind(selectedRelation.relation.kind).name }}</div>
          <div class="small"><span class="muted">基数</span>：{{ parseRelationKind(selectedRelation.relation.kind).cardinality }}</div>
          <div class="small"><span class="muted">原始标注</span>：{{ selectedRelation.relation.kind || '未登记' }}</div>
        </div>
        <div class="drawer-section">
          <h5>端点</h5>
          <div class="small"><span class="muted">起点</span>：{{ selectedRelation.relation.fromName || selectedRelation.relation.fromKey || '未登记' }}<template v-if="relationGroupName(selectedRelation.relation.fromKey)"> · {{ relationGroupName(selectedRelation.relation.fromKey) }}</template></div>
          <div class="small"><span class="muted">终点</span>：{{ selectedRelation.relation.toName || selectedRelation.relation.toKey || '未登记' }}<template v-if="relationGroupName(selectedRelation.relation.toKey)"> · {{ relationGroupName(selectedRelation.relation.toKey) }}</template></div>
          <div class="row wrap" style="gap: 6px; margin-top: 8px">
            <button
              v-if="conceptByKey.get(selectedRelation.relation.fromKey)"
              type="button"
              class="btn tiny"
              @click="selectConcept(conceptByKey.get(selectedRelation.relation.fromKey))"
            >查看起点概念</button>
            <button
              v-if="conceptByKey.get(selectedRelation.relation.toKey)"
              type="button"
              class="btn tiny"
              @click="selectConcept(conceptByKey.get(selectedRelation.relation.toKey))"
            >查看终点概念</button>
          </div>
        </div>
      </aside>
    </div>

    <!-- 跨域事件详情抽屉 -->
    <div v-if="selectedFlow" class="ad-concept-drawer-mask" data-testid="ad-overview-concept-flow-drawer" @click.self="closeDrawer">
      <aside class="ad-concept-drawer" role="dialog" aria-modal="true">
        <div class="row" style="gap: 8px; margin-bottom: 8px">
          <div>
            <small class="muted">跨域事件流向</small>
            <h4 style="margin: 2px 0; font-size: 16px">{{ selectedFlow.topic || selectedFlow.eventId || '未登记 topic' }}</h4>
          </div>
          <span class="spacer" style="flex: 1" />
          <button type="button" class="btn tiny" data-testid="ad-concept-flow-drawer-close" @click="closeDrawer">关闭 ×</button>
        </div>
        <div class="drawer-section">
          <h5>方向</h5>
          <div class="small"><span class="muted">发布方</span>：{{ selectedFlow.producerName || selectedFlow.producerKey || '未登记' }}</div>
          <div class="small"><span class="muted">消费方</span>：{{ selectedFlow.consumerName || selectedFlow.consumerKey || '未登记' }}</div>
          <div class="small"><span class="muted">Topic</span>：{{ selectedFlow.topic || '未登记' }}</div>
          <div class="small"><span class="muted">事件 ID</span>：{{ selectedFlow.eventId || '未登记' }}</div>
          <div class="small"><span class="muted">Payload</span>：{{ selectedFlow.payload || '未登记' }}</div>
        </div>
      </aside>
    </div>
  </div>
</template>

<style scoped>
.ad-concept-graph { min-width: 0; color: var(--ad-ink, var(--tx-2)); }
.legend4 { gap: 8px; align-items: center; margin: 2px 0 6px; font-size: 12px; color: var(--ad-dim, var(--tx-7)); }
.tone-pill {
  display: inline-flex; align-items: center; gap: 6px; padding: 3px 9px 3px 7px;
  border-radius: 999px; border: 1px solid color-mix(in srgb, var(--tone) 42%, var(--ad-line, var(--line-e)));
  background: color-mix(in srgb, var(--tone) 12%, var(--ad-paper, var(--bg-card)));
  color: var(--ad-ink, var(--tx-2)); font-size: 11.5px; cursor: pointer;
  transition: transform .15s ease, box-shadow .15s ease, opacity .18s ease, background .15s ease;
}
.tone-pill:hover:not(:disabled) {
  transform: translateY(-1px);
  background: color-mix(in srgb, var(--tone) 22%, var(--ad-paper, var(--bg-card)));
}
.tone-pill.on {
  border-color: var(--tone);
  background: color-mix(in srgb, var(--tone) 26%, var(--ad-paper, var(--bg-card)));
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--tone) 25%, transparent);
  font-weight: 600;
}
.tone-pill.dim { opacity: .45; }
.tone-pill:disabled { opacity: .6; cursor: wait; }
.tone-swatch { display: inline-block; width: 9px; height: 9px; border-radius: 3px; background: var(--tone); flex: 0 0 auto; }
.tone-cnt { font-style: normal; font-size: 10.5px; opacity: .78; font-variant-numeric: tabular-nums; }
.tone-pill.tone0 { --tone: #dc6797; }
.tone-pill.tone1 { --tone: #edab36; }
.tone-pill.tone2 { --tone: #40a473; }
.tone-pill.tone3 { --tone: #489ada; }
.tone-pill.tone-unknown { --tone: #8d99aa; }
.concept-color-picker { margin-top: 8px; padding-top: 8px; border-top: 1px dashed var(--ad-line, var(--line-e)); }
.ad-concept-tools { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; margin: 4px 0 8px; font-size: 11.5px; color: var(--ad-dim, var(--tx-7)); }
.line-legend { display: inline-flex; align-items: center; gap: 5px; color: var(--ad-dim, var(--tx-7)); }
.line-legend i { display: inline-block; width: 20px; height: 0; border-top: 2px solid var(--ad-dim, var(--tx-6)); }
.line-legend i.cross-solid { border-top: 2.5px solid #d95f24; }
.line-legend i.dash { border-top-style: dashed; border-top-color: var(--ad-blue, #236da8); }
.ad-concept-canvas-scroll {
  position: relative; overflow: auto; max-width: 100%;
  border: 1px solid var(--ad-line, var(--line-e)); border-radius: 10px;
  background: radial-gradient(var(--ad-canvas-dot, var(--line-e)) .8px, transparent 1px) 0 0 / 16px 16px,
    var(--ad-canvas, var(--bg-inset));
  padding: 10px;
}
.ad-concept-board { position: relative; margin: 0 auto; }
.model-group {
  position: absolute; z-index: 1; box-sizing: border-box; pointer-events: none;
  border: 1px solid var(--ad-line, var(--line-c)); border-radius: 9px;
  background: var(--ad-paper, var(--bg-card)); overflow: hidden;
  box-shadow: var(--ad-shadow-sm, none);
}
.group-title {
  width: 100%; height: 38px; border: 0; border-bottom: 1px solid var(--ad-line, var(--line-e));
  border-radius: 0; background: var(--ad-ice, var(--bg-inset)); color: var(--ad-blue, var(--info));
  display: flex; align-items: center; gap: 5px; padding: 0 10px; cursor: pointer; text-align: left;
  font-size: 11.5px; pointer-events: auto;
}
.group-title strong { font-size: 13px; color: var(--ad-blue, var(--info)); white-space: nowrap; }
.group-title .group-sub { font-size: 11px; color: var(--ad-dim, var(--tx-7)); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.group-title .group-count { font-size: 10.5px; color: var(--ad-dim, var(--tx-7)); margin-left: auto; white-space: nowrap; }
.group-title .drill { font-size: 12px; color: var(--ad-blue, var(--info)); }
.group-title:hover { border-color: var(--ad-accent, #c45120); color: var(--ad-accent, #c45120); }
.group-title:hover strong, .group-title:hover .drill { color: var(--ad-accent, #c45120); }
.ad-concept-edges { position: absolute; inset: 0; z-index: 2; pointer-events: none; color: var(--ad-dim, var(--tx-6)); overflow: visible; }
.ad-concept-edge { pointer-events: visiblePainted; cursor: pointer; }
.ad-concept-edge .edge-hit { pointer-events: stroke; }
.ad-concept-edge-label { pointer-events: visiblePainted; cursor: pointer; }
.ad-concept-edge-label text { pointer-events: all; }
.ad-concept-flow-arc { pointer-events: none; }
.ad-concept-edge .edge-line { stroke: var(--ad-dim, var(--tx-6)); stroke-width: 1.3; transition: opacity .18s ease, stroke .18s ease, stroke-width .18s ease; }
.ad-concept-edge.cross .edge-halo { stroke: var(--ad-canvas, #f8fafc); stroke-width: 5.5; stroke-linecap: round; stroke-linejoin: round; opacity: .82; pointer-events: none; }
.ad-concept-edge.cross .edge-line { stroke: #d95f24; stroke-width: 2.1; stroke-linecap: round; stroke-linejoin: round; }
.ad-concept-edge.cross .edge-flow-overlay { stroke: #fff4ec; stroke-width: 1.6; stroke-dasharray: 5 11; opacity: .78; pointer-events: none; animation: ad-concept-dash-flow 1.4s linear infinite; }
.ad-concept-edge.cross .edge-pulse { fill: #d95f24; filter: drop-shadow(0 0 3px #d95f24); pointer-events: none; }
.concept-cross-arrow { fill: #d95f24; }
.ad-concept-edge.dim, .ad-concept-edge-label.dim { opacity: .16; }
.ad-concept-edge.hot .edge-line { stroke: #c4440e; stroke-width: 2.8; }
.ad-concept-edge-label.hot text { fill: #c4440e; font-weight: 600; }
.ad-concept-flow-arc.flowing path { animation: ad-concept-dash-flow 1.8s linear infinite; }
@keyframes ad-concept-dash-flow { from { stroke-dashoffset: 32; } to { stroke-dashoffset: 0; } }
.ad-concept-edge .edge-hit { stroke: transparent; stroke-width: 14; }
.ad-concept-edge:hover .edge-line, .ad-concept-edge.selected .edge-line { stroke: #c4440e; stroke-width: 2.8; }
.ad-concept-edge-label text {
  font-size: 10px; fill: var(--ad-dim, var(--tx-7)); text-anchor: middle;
  paint-order: stroke; stroke: var(--ad-canvas, var(--bg-card)); stroke-width: 4px; stroke-linejoin: round;
  transition: opacity .18s ease, fill .18s ease;
}
.ad-concept-edge-label:hover text, .ad-concept-edge-label.selected text { fill: var(--ad-accent, #c45120); font-weight: 600; }
.ad-concept-flow-arc { pointer-events: none; }
.ad-concept-flow-arc path { stroke: var(--ad-blue, #236da8); stroke-width: 1.4; opacity: .48; stroke-linejoin: round; stroke-linecap: round; }
.concept-flow-arrow { fill: var(--ad-blue, #236da8); opacity: .6; }
.ad-cross-rel-pill {
  position: absolute; z-index: 5; transform: translate(-50%, -50%);
  display: inline-flex; align-items: center; justify-content: center;
  height: 20px; padding: 0 8px; border-radius: 999px;
  border: 1.2px solid #e07b47; background: #fff7f2; color: #b54512;
  font-size: 10.5px; font-weight: 600; line-height: 18px; white-space: nowrap;
  cursor: pointer; box-shadow: 0 2px 6px rgba(196, 81, 32, .14);
  transition: transform .15s ease, background .15s ease, border-color .15s ease, opacity .18s ease, box-shadow .15s ease;
}
.ad-cross-rel-pill:hover, .ad-cross-rel-pill.hot, .ad-cross-rel-pill.selected {
  background: #d95f24; border-color: #b54512; color: #fff; z-index: 6;
  transform: translate(-50%, -50%) scale(1.06); box-shadow: 0 4px 12px rgba(196, 81, 32, .28);
}
.ad-cross-rel-pill.dim { opacity: .18; }
.object.ad-concept-node {
  position: absolute; z-index: 3; box-sizing: border-box;
  display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 2px;
  border: 1px solid color-mix(in srgb, var(--tone, var(--ad-line)) 55%, var(--ad-line, var(--line-c)));
  border-left: 4px solid var(--tone, var(--ad-line));
  border-radius: 6px; padding: 2px 4px; cursor: pointer; text-align: center; overflow: hidden;
  background: color-mix(in srgb, var(--tone, var(--ad-line)) 22%, var(--ad-paper, #fff));
  color: var(--ad-ink, var(--tx-2));
  transition: transform .16s ease, box-shadow .16s ease, opacity .18s ease;
}
.object.ad-concept-node b { font-size: 10px; line-height: 1.25; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 100%; }
.object.ad-concept-node.long-title b { font-size: 9px; }
.object.ad-concept-node span {
  font-size: 8.5px; line-height: 1.2; font-weight: 600;
  color: color-mix(in srgb, var(--tone, var(--ad-dim)) 82%, var(--ad-ink, #1c2430));
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 100%;
}
.object.ad-concept-node.tone-unknown {
  background: color-mix(in srgb, var(--tone) 12%, var(--ad-paper, #fff));
}
.object.ad-concept-node.tone-unknown span { color: var(--ad-dim, var(--tx-7)); font-weight: 400; }
.ad-concept-node.tone0 { --tone: #dc6797; }
.ad-concept-node.tone1 { --tone: #edab36; }
.ad-concept-node.tone2 { --tone: #40a473; }
.ad-concept-node.tone3 { --tone: #489ada; }
.ad-concept-node.tone-unknown { --tone: #8d99aa; }
.object.ad-concept-node.dim { opacity: .24; }
.object.ad-concept-node:hover, .object.ad-concept-node.picked, .object.ad-concept-node.hot {
  outline: 2px solid var(--ad-accent, #c45120); outline-offset: 2px;
  transform: translateY(-1px);
  box-shadow: 0 4px 12px color-mix(in srgb, var(--tone, #8d99aa) 24%, transparent);
}
.map-note.ad-concept-flow-note {
  position: absolute; z-index: 4; box-sizing: border-box;
  border: 1px solid var(--ad-line, var(--line-e)); border-radius: 9px;
  background: color-mix(in srgb, var(--ad-paper, #fff) 92%, transparent);
  padding: 8px 12px; overflow: auto; color: var(--ad-dim, var(--tx-7));
}
.map-note > b { display: block; margin-bottom: 4px; font-size: 12px; color: var(--ad-ink, var(--tx-2)); }
.flow-note-grid { display: flex; flex-direction: column; gap: 1px; }
.map-note.wide .flow-note-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 2px 14px; }
.flow-note-item {
  display: flex; align-items: baseline; gap: 5px; width: 100%; height: 22px;
  border: 0; background: transparent; text-align: left; padding: 2px 4px; border-radius: 5px;
  cursor: pointer; font-size: 11px; color: var(--ad-ink, var(--tx-2)); white-space: nowrap; overflow: hidden;
}
.flow-note-item .flow-pair { flex: 0 0 auto; }
.flow-note-item .flow-topic { min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.flow-note-item:hover, .flow-note-item.on { background: var(--ad-soft, var(--bg-el)); color: var(--ad-accent, #c45120); }
.flow-note-item .flow-topic { font-size: 10px; color: var(--ad-blue, #236da8); }
.ad-concept-relations {
  margin-top: 10px; border: 1px solid var(--ad-line, var(--line-e)); border-radius: 9px;
  padding: 8px 12px; background: var(--ad-wash, var(--bg-inset));
}
.ad-concept-relations summary { cursor: pointer; margin-bottom: 4px; }
.ad-concept-rel-row {
  display: flex; align-items: center; gap: 6px; flex-wrap: wrap; padding: 5px 4px; cursor: pointer;
  border-top: 1px dashed var(--ad-line, var(--line-a)); font-size: 12px; border-radius: 4px;
}
.ad-concept-rel-row:hover { background: var(--ad-soft, var(--bg-el)); }
.ov-arrow { color: var(--ad-blue, var(--info)); font-size: 11.5px; }
.ad-concept-drawer-mask {
  position: fixed; inset: 0; background: var(--mask, rgba(0, 0, 0, .35)); z-index: 920;
  display: flex; justify-content: flex-end; backdrop-filter: blur(2px);
}
.ad-concept-drawer {
  width: min(460px, 94vw); height: 100%; overflow: auto;
  background: var(--ad-paper, var(--bg-modal, var(--bg-card)));
  border-left: 1px solid var(--ad-line, var(--line-i, var(--line-c)));
  padding: 20px 22px 36px; box-shadow: -12px 0 32px rgba(19, 35, 58, .16); z-index: 921; box-sizing: border-box;
  color: var(--ad-ink, var(--tx-2));
}
.drawer-section { padding: 12px 0; border-top: 1px solid var(--ad-line, var(--line-e)); }
.drawer-section h5 { margin: 0 0 6px; font-size: 13px; color: var(--ad-ink, var(--tx-2)); }
.drawer-section p { margin: 0 0 6px; line-height: 1.65; }
.concept-related-item {
  display: block; width: 100%; border: 0; background: transparent; text-align: left; cursor: pointer;
  padding: 5px 6px; border-radius: 5px; font-size: 12px; color: var(--ad-ink, var(--tx-2));
}
.concept-related-item:hover { background: var(--ad-soft, var(--bg-el)); color: var(--ad-accent, #c45120); }
.tone-chip { padding: 0 6px; border-left: 4px solid var(--tone); }
.tone-chip.tone0 { --tone: #dc6797; }
.tone-chip.tone1 { --tone: #edab36; }
.tone-chip.tone2 { --tone: #40a473; }
.tone-chip.tone3 { --tone: #489ada; }
.tone-chip.tone-unknown { --tone: #8d99aa; }
@media (max-width: 820px) {
  .ad-concept-board { margin: 0; }
  .ad-concept-drawer { width: 100vw; border-left: 0; padding: 14px; }
}
</style>
