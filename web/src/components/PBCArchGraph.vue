<script setup>
// PBC AD「PBC 架构」：边界系统图（#IL5685 紧凑布局 + 交互筛选 + 悬停聚焦 + 流向动效）。
// 本 PBC 边界内：服务组件 + 数据/中间件；边界外上方为南北向调用端/角色，左右为东西向（PBC 服务间及外部系统集成）。
// 每条北向/东西向连线对应具体接口，线上只标接口名，点击连线或标签进入接口详情并可返回。
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import { buildPbcArchModel, layoutPbcArch } from '../adPbcArch.js';

const props = defineProps({
  view: { type: Object, default: null },
  pbcId: { type: String, default: '' },
  actorName: { type: Function, default: null },
  readonly: { type: Boolean, default: false },
});
const emit = defineEmits(['focus-api', 'focus-event', 'edit-service', 'add-service']);

const model = computed(() => buildPbcArchModel(props.view, props.pbcId, props.actorName));
const layout = computed(() => layoutPbcArch(model.value));

const viewport = ref(null);
const scale = ref(1);
const animateFlow = ref(true);
const showKinds = reactive({ north: true, east: true });
const hoveredEdgeId = ref('');
const hoveredNodeKey = ref(''); // 'caller:<k>' | 'ext:<k>' | 'svc:<k>'
const pinnedNodeKey = ref('');

const activeNodeKey = computed(() => pinnedNodeKey.value || hoveredNodeKey.value);
const visibleEdges = computed(() => layout.value.edges.filter((e) => {
  if (e.kind === 'north') return showKinds.north;
  return showKinds.east;
}));
const hasFocus = computed(() => !!(activeNodeKey.value || hoveredEdgeId.value));

function isEvent(e) {
  return e.kind === 'event-in' || e.kind === 'event-out';
}
function edgeTouchesNode(e, key) {
  if (!key) return true;
  const idx = key.indexOf(':');
  const kind = idx >= 0 ? key.slice(0, idx) : key;
  const id = idx >= 0 ? key.slice(idx + 1) : '';
  if (kind === 'caller') return e.kind === 'north' && e.fromKey === id;
  if (kind === 'ext') return e.kind !== 'north' && (e.fromKey === id || e.toKey === id);
  if (kind === 'svc') return (e.toSide === 'service' && e.toKey === id) || (e.serviceKey && e.serviceKey === id);
  return true;
}
function edgeActive(e) {
  if (hoveredEdgeId.value) return e.id === hoveredEdgeId.value;
  if (activeNodeKey.value) return edgeTouchesNode(e, activeNodeKey.value);
  return false;
}
function edgeDim(e) {
  if (!hasFocus.value) return false;
  return !edgeActive(e);
}
function nodeDim(kind, key) {
  if (!hasFocus.value) return false;
  const full = `${kind}:${key}`;
  if (activeNodeKey.value === full) return false;
  return !visibleEdges.value.some((e) => edgeActive(e) && edgeTouchesNode(e, full));
}
function togglePin(kind, key) {
  const full = `${kind}:${key}`;
  pinnedNodeKey.value = pinnedNodeKey.value === full ? '' : full;
}
const activeEdgeData = computed(() => {
  if (hoveredEdgeId.value) return visibleEdges.value.find((e) => e.id === hoveredEdgeId.value) || null;
  return null;
});

function fit() {
  const el = viewport.value;
  const w = el ? el.clientWidth : 900;
  const next = Math.min(1, Math.max(0.52, (w - 8) / Math.max(1, layout.value.width)));
  scale.value = Math.round(next * 1000) / 1000;
}
function zoomBy(f) {
  scale.value = Math.round(Math.min(1.6, Math.max(0.45, scale.value * f)) * 1000) / 1000;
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
});
watch(() => [layout.value.width, layout.value.height], () => { fit(); });

function boxStyle(n) {
  return { left: n.x + 'px', top: n.y + 'px', width: n.w + 'px', height: n.h + 'px' };
}
function relStyle(n) {
  return { left: n.rx + 'px', top: n.ry + 'px', width: n.w + 'px', height: n.h + 'px' };
}
function edgeClass(e) {
  return [
    'pbc-edge', e.kind,
    {
      unknown: e.kind === 'east' && e.fromName && e.fromName.includes('未登记'),
      active: edgeActive(e),
      dim: edgeDim(e),
    },
  ];
}
function edgeTestId(e) {
  if (e.kind === 'event-in') return 'ad-arch-event-in-edge';
  if (e.kind === 'event-out') return 'ad-arch-event-out-edge';
  return e.testid;
}
function edgeLabelClass(e) {
  return [
    'pbc-edge-label', e.kind,
    {
      unknown: e.kind === 'east' && e.fromName && e.fromName.includes('未登记'),
      active: edgeActive(e),
      dim: edgeDim(e),
    },
  ];
}
function clickEdge(e) {
  if (isEvent(e)) emit('focus-event', { event: e.event || null, flow: e.flow || null, row: e.eventRow || null });
  else emit('focus-api', { api: e.api || null, edge: e });
}
function clickRow(row) {
  emit('focus-event', { event: row.event || null, flow: row.flow || null, row });
}
function serviceLabel(s) {
  return [s.type || 'service', s.port ? ':' + s.port : ''].filter(Boolean).join(' ');
}
</script>

<template>
  <div class="pbc-topology pbc-arch" data-testid="ad-pbc-topology">
    <div class="topo-head pbc-arch-head">
      <div>
        <small class="muted">独立部署单元 · {{ model.pbcName }}</small>
        <h4>系统依赖与 PBC 边界</h4>
      </div>
      <small class="muted">上方为南北向（端 / 角色 → 本 PBC 服务）· 左右为东西向（PBC 服务间及外部系统集成）· 边界内为服务与存储</small>
    </div>

    <div class="pbc-arch-legend">
      <button
        type="button"
        class="lg-btn north"
        :class="{ off: !showKinds.north }"
        :aria-pressed="showKinds.north"
        data-testid="pbc-arch-filter-north"
        @click="showKinds.north = !showKinds.north"
      ><i /> 南北向（端 → 服务）</button>
      <button
        type="button"
        class="lg-btn api"
        :class="{ off: !showKinds.east }"
        :aria-pressed="showKinds.east"
        data-testid="pbc-arch-filter-east"
        @click="showKinds.east = !showKinds.east"
      ><i /> 东西向（服务 / 系统集成）</button>
      <span class="lg event"><i /> 跨域事件（见下方清单）</span>
      <span class="spacer" />
      <button
        type="button"
        class="btn tiny"
        :class="{ 'btn-flow-on': animateFlow }"
        data-testid="pbc-arch-flow-toggle"
        @click="animateFlow = !animateFlow"
      >{{ animateFlow ? '✦ 动效开' : '✧ 动效关' }}</button>
      <button type="button" class="btn tiny" title="缩小" @click="zoomBy(0.86)">－</button>
      <span class="small mono muted">{{ Math.round(scale * 100) }}%</span>
      <button type="button" class="btn tiny" title="放大" @click="zoomBy(1.16)">＋</button>
      <button type="button" class="btn tiny" title="适配画布" @click="fit">适配</button>
      <button v-if="pinnedNodeKey" type="button" class="btn tiny" @click="pinnedNodeKey = ''">取消聚焦</button>
    </div>

    <div
      ref="viewport"
      class="pbc-arch-scroll"
      :style="{ minHeight: Math.round(layout.height * scale + 12) + 'px' }"
      @click="pinnedNodeKey = ''"
    >
      <div
        class="pbc-arch-stage"
        :style="{
          width: Math.round(layout.width * scale) + 'px',
          height: Math.round(layout.height * scale) + 'px',
          margin: '0 auto',
        }"
      >
        <div
          class="pbc-arch-canvas"
          :style="{
            width: layout.width + 'px',
            height: layout.height + 'px',
            transform: `scale(${scale})`,
            transformOrigin: 'top left',
          }"
          data-testid="ad-pbc-arch-canvas"
        >
          <!-- 本 PBC 边界 -->
          <section
            class="pbc-boundary"
            :style="boxStyle(layout.boundary)"
            data-testid="ad-arch-boundary"
          >
            <header class="pbc-boundary-head">
              <div class="pbc-boundary-title">
                <span class="boundary-tag">PBC 边界</span>
                <b>{{ model.pbcName }}</b>
                <small>{{ layout.services.length }} 服务 · {{ layout.resources.length }} 存储</small>
              </div>
              <button
                type="button"
                class="btn tiny"
                :disabled="readonly"
                data-testid="ad-add-service"
                @click.stop="$emit('add-service')"
              >＋ 新增服务</button>
            </header>

            <button
              v-for="s in layout.services"
              :key="'svc-' + s.key"
              type="button"
              class="pbc-svc-node"
              :class="{ active: activeNodeKey === 'svc:' + s.key, dim: nodeDim('svc', s.key) }"
              :style="relStyle(s)"
              :disabled="readonly"
              data-testid="ad-arch-service"
              :data-service-id="s.id || s.key"
              :title="(s.name || '') + (s.responsibility ? ' · ' + s.responsibility : '')"
              @mouseenter="hoveredNodeKey = 'svc:' + s.key"
              @mouseleave="hoveredNodeKey === 'svc:' + s.key && (hoveredNodeKey = '')"
              @click.stop="$emit('edit-service', s.record)"
            >
              <div class="svc-row">
                <span class="svc-mark">◇</span>
                <b>{{ s.name }}</b>
              </div>
              <small>{{ serviceLabel(s) }}</small>
            </button>
            <div v-if="!layout.services.length" class="pbc-svc-empty small muted">未登记服务组件</div>

            <template v-if="layout.resources.length">
              <div
                class="pbc-res-heading"
                :style="{ top: (layout.resourcesTopY - layout.boundary.y) + 'px' }"
              >数据与中间件</div>
              <div
                v-for="r in layout.resources"
                :key="'res-' + r.key"
                class="pbc-res-node"
                :class="r.kind"
                :style="relStyle(r)"
                :data-testid="r.kind === 'datastore' ? 'ad-arch-datastore' : 'ad-arch-middleware'"
                :data-resource-id="r.key"
                :title="r.name"
              >
                <span>{{ r.kind === 'middleware' ? '⇢' : '▱' }}</span>
                <b>{{ r.name }}</b>
              </div>
            </template>
            <div v-else class="pbc-res-empty small muted">未登记数据与中间件</div>
          </section>

          <!-- 边界外上方（北）：南北向调用端 / 角色 -->
          <div
            v-for="n in layout.northNodes"
            :key="'n-' + n.key"
            class="pbc-out-node caller north"
            :class="[n.kind, { active: activeNodeKey === 'caller:' + n.key, dim: nodeDim('caller', n.key) }]"
            :style="boxStyle(n)"
            data-testid="ad-arch-caller"
            :data-caller="n.name"
            :title="n.name + '（南北向调用端 · 点击聚焦链路）'"
            @mouseenter="hoveredNodeKey = 'caller:' + n.key"
            @mouseleave="hoveredNodeKey === 'caller:' + n.key && (hoveredNodeKey = '')"
            @click.stop="togglePin('caller', n.key)"
          >
            <b>{{ n.name }}</b>
            <small>{{ n.kind === 'unknown' ? '未登记调用方（判不了）' : '调用端 / 角色（南北向）' }}</small>
          </div>

          <!-- 边界外左侧（西）：东西向入（上游 PBC / 外部后端集成系统 → 本 PBC） -->
          <div
            v-for="n in layout.westNodes"
            :key="'w-' + n.key"
            class="pbc-out-node dep west"
            :class="[n.kind, { active: activeNodeKey === 'ext:' + n.key, dim: nodeDim('ext', n.key) }]"
            :style="boxStyle(n)"
            data-testid="ad-arch-external"
            :data-external="n.name"
            :title="n.name + (n.kind === 'system' ? '（外部系统 · 东西向集成 · 点击聚焦链路）' : '（东西向调用本域 · 点击聚焦链路）')"
            @mouseenter="hoveredNodeKey = 'ext:' + n.key"
            @mouseleave="hoveredNodeKey === 'ext:' + n.key && (hoveredNodeKey = '')"
            @click.stop="togglePin('ext', n.key)"
          >
            <b>{{ n.name }}</b>
            <small>{{ n.kind === 'unknown' ? '未登记（判不了）' : (n.kind === 'system' ? '外部系统（东西向集成）' : '调用方 PBC（东西向入）') }}</small>
          </div>

          <!-- 边界外右侧（东）：东西向出（本 PBC → 下游 PBC / 外部后端集成系统） -->
          <div
            v-for="n in layout.eastNodes"
            :key="'e-' + n.key"
            class="pbc-out-node dep east"
            :class="[n.kind, { active: activeNodeKey === 'ext:' + n.key, dim: nodeDim('ext', n.key) }]"
            :style="boxStyle(n)"
            data-testid="ad-arch-external"
            :data-external="n.name"
            :title="n.name + (n.kind === 'system' ? '（外部系统 · 东西向集成 · 点击聚焦链路）' : '（东西向依赖域 · 点击聚焦链路）')"
            @mouseenter="hoveredNodeKey = 'ext:' + n.key"
            @mouseleave="hoveredNodeKey === 'ext:' + n.key && (hoveredNodeKey = '')"
            @click.stop="togglePin('ext', n.key)"
          >
            <b>{{ n.name }}</b>
            <small>{{ n.kind === 'unknown' ? '未登记（判不了）' : (n.kind === 'system' ? '外部系统（东西向集成）' : '依赖方 PBC（东西向出）') }}</small>
          </div>

          <!-- 连线 -->
          <svg
            class="pbc-arch-edges"
            :viewBox="`0 0 ${layout.width} ${layout.height}`"
            :width="layout.width"
            :height="layout.height"
            aria-hidden="true"
          >
            <defs>
              <marker id="pbc-arrow-north" markerWidth="7" markerHeight="7" refX="6" refY="3.5" orient="auto">
                <path class="pbc-arrow-fill north" d="M0 0L7 3.5L0 7Z" />
              </marker>
              <marker id="pbc-arrow-api" markerWidth="7" markerHeight="7" refX="6" refY="3.5" orient="auto">
                <path class="pbc-arrow-fill api" d="M0 0L7 3.5L0 7Z" />
              </marker>
              <marker id="pbc-arrow-event" markerWidth="7" markerHeight="7" refX="6" refY="3.5" orient="auto">
                <path class="pbc-arrow-fill event" d="M0 0L7 3.5L0 7Z" />
              </marker>
              <marker id="pbc-arrow-unknown" markerWidth="7" markerHeight="7" refX="6" refY="3.5" orient="auto">
                <path class="pbc-arrow-fill unknown" d="M0 0L7 3.5L0 7Z" />
              </marker>
            </defs>
            <g
              v-for="e in visibleEdges"
              :key="'edge-' + e.id"
              :class="edgeClass(e)"
              data-testid="ad-arch-edge"
              :data-kind="e.kind"
              :data-label="e.label"
              :data-direction="e.direction"
              :data-from="e.fromName || ''"
              :data-to="e.toName || ''"
            >
              <path
                class="pbc-edge-line"
                :d="e.d"
                fill="none"
                :stroke-dasharray="isEvent(e) ? '5 4' : (e.unknown ? '2 4' : null)"
                :marker-end="`url(#pbc-arrow-${isEvent(e) ? 'event' : ((e.kind === 'north' || e.kind === 'east') && !e.unknown ? (e.kind === 'north' ? 'north' : 'api') : (e.unknown ? 'unknown' : 'api'))})`"
              />
              <path
                v-if="animateFlow && !edgeDim(e)"
                class="pbc-edge-flow"
                :class="[e.kind, { strong: edgeActive(e) }]"
                :d="e.d"
                fill="none"
              />
              <circle
                v-if="animateFlow && edgeActive(e)"
                r="3"
                class="pbc-edge-pulse"
                :class="e.kind"
              >
                <animateMotion dur="1.3s" repeatCount="indefinite" :path="e.d" />
              </circle>
              <path
                class="pbc-edge-hit"
                :d="e.d"
                fill="none"
                @mouseenter="hoveredEdgeId = e.id"
                @mouseleave="hoveredEdgeId === e.id && (hoveredEdgeId = '')"
                @click.stop="clickEdge(e)"
              />
            </g>
          </svg>

          <!-- 接口 / 事件标签（线上只显示接口名；同一对系统的多个接口各自可点） -->
          <button
            v-for="e in visibleEdges"
            :key="'lbl-' + e.id"
            type="button"
            :class="edgeLabelClass(e)"
            :style="{ left: e.labelX + 'px', top: e.labelY + 'px' }"
            :data-testid="edgeTestId(e)"
            :data-edge-kind="e.kind"
            :data-api-id="e.apiId || ''"
            :data-method="e.method || ''"
            :data-path="e.path || ''"
            :data-topic="e.topic || ''"
            :data-from="e.fromName || ''"
            :data-to="e.toName || ''"
            :data-label="e.label"
            :title="e.title || e.label"
            @mouseenter="hoveredEdgeId = e.id"
            @mouseleave="hoveredEdgeId === e.id && (hoveredEdgeId = '')"
            @click.stop="clickEdge(e)"
          >
            <span class="edge-text">{{ e.label }}</span>
            <span v-if="e.kind === 'north'" class="sr-only" data-testid="ad-arch-north-consumers">调用方：{{ e.fromName }}</span>
            <span v-if="e.api || e.dep || e.path" class="sr-only"> {{ e.method }} {{ e.path }}</span>
          </button>
        </div>
      </div>
    </div>

    <div class="pbc-arch-hint small muted" data-testid="pbc-arch-inspector">
      <template v-if="activeEdgeData">
        <span class="tag" :class="activeEdgeData.kind === 'north' ? 't-warn' : 't-info'" style="font-size: 9px">{{ activeEdgeData.kind === 'north' ? '南北向（端 → 服务）' : '东西向接口' }}</span>
        <b>{{ activeEdgeData.label }}</b>
        <span>{{ activeEdgeData.fromName }} → {{ activeEdgeData.toName }}</span>
        <span v-if="activeEdgeData.method || activeEdgeData.path" class="mono">{{ activeEdgeData.method }} {{ activeEdgeData.path }}</span>
        <span>· 点击进入契约详情</span>
      </template>
      <template v-else>
        悬停或点击上方端节点 / 左右东西向节点聚焦交互链路；点击连线或接口标签进入详情并可返回；点击服务卡片可编辑。
      </template>
    </div>

    <!-- 跨域事件清单：逐条保留真实 topic / 生产方 / 消费方，点击可看事件详情 -->
    <section class="pbc-event-flows" data-testid="ad-arch-event-flows">
      <div class="zone-h">跨域事件流向（订阅 {{ layout.events.inbound.length }} · 发布 {{ layout.events.outbound.length }}）</div>
      <div class="pbc-event-cols">
        <div class="pbc-event-col">
          <div class="zone-sub">外部 → 本 PBC（订阅）</div>
          <button
            v-for="row in layout.events.inbound"
            :key="row.id"
            type="button"
            class="pbc-event-item"
            data-testid="ad-arch-east-sub"
            :data-topic="row.topic"
            :data-producer="row.producerName"
            :title="row.producerName + ' → ' + row.consumerName + ' · ' + row.topic"
            @click="clickRow(row)"
          >
            <span class="ev-tag sub">订阅</span>
            <b>{{ row.name }}</b>
            <small>{{ row.producerName }} → {{ row.consumerName }}</small>
            <span class="mono">{{ row.topic }}</span>
          </button>
          <div v-if="!layout.events.inbound.length" class="small muted">尚未登记跨 PBC 订阅</div>
        </div>
        <div class="pbc-event-col">
          <div class="zone-sub">本 PBC → 外部（发布流向）</div>
          <button
            v-for="row in layout.events.outbound"
            :key="row.id"
            type="button"
            class="pbc-event-item"
            data-testid="ad-arch-event-outbound"
            :data-topic="row.topic"
            :data-consumer="row.consumerName"
            :title="row.producerName + ' → ' + row.consumerName + ' · ' + row.topic"
            @click="clickRow(row)"
          >
            <span class="ev-tag pub">发布</span>
            <b>{{ row.name }}</b>
            <small>{{ row.producerName }} → {{ row.consumerName }}</small>
            <span class="mono">{{ row.topic }}</span>
          </button>
          <div v-if="!layout.events.outbound.length" class="small muted">尚未登记向其他 PBC 发布的事件流向</div>
        </div>
      </div>
    </section>

    <div v-if="layout.diagnostics.length" class="topo-empty" data-testid="ad-arch-project-diagnostics">
      <span class="tag t-warn" style="font-size: 10px">诊断</span>
      <span v-for="(d, i) in layout.diagnostics" :key="'pd-' + i" class="small muted">{{ d.code }}：{{ d.text }}</span>
    </div>
    <div
      v-if="!layout.services.length && !layout.edges.length && !layout.events.inbound.length && !layout.events.outbound.length && !layout.resources.length"
      class="topo-empty"
    >尚未登记服务、接口或跨域事件（判不了）</div>
  </div>
</template>

<style scoped>
@keyframes pbc-dash-flow {
  from { stroke-dashoffset: 22; }
  to { stroke-dashoffset: 0; }
}
.pbc-arch { min-width: 0; }
.pbc-arch-head { align-items: flex-start; margin-bottom: 6px; }
.pbc-arch-legend {
  display: flex; align-items: center; gap: 8px; flex-wrap: wrap;
  margin-bottom: 8px; font-size: 11px; color: var(--ad-dim, var(--tx-7));
}
.pbc-arch-legend .lg { display: inline-flex; align-items: center; gap: 5px; }
.pbc-arch-legend .lg i { display: inline-block; width: 16px; height: 0; border-top: 2px dashed var(--warn-3, #b7791f); }
.lg-btn {
  display: inline-flex; align-items: center; gap: 5px; padding: 2px 8px; height: 24px;
  border: 1px solid var(--ad-line, #e1e6ee); border-radius: 999px;
  background: var(--ad-paper, #fff); color: var(--ad-ink, var(--tx-3));
  font: inherit; font-size: 11px; cursor: pointer; transition: opacity .15s ease, border-color .15s ease;
}
.lg-btn:hover { border-color: var(--ad-accent, #c45120); }
.lg-btn.off { opacity: 0.42; background: transparent; text-decoration: line-through; }
.lg-btn i { display: inline-block; width: 16px; height: 0; border-top: 2px solid var(--ad-blue, #236da8); }
.lg-btn.north i { border-top-color: var(--ad-accent, #c45120); }
.btn-flow-on { border-color: color-mix(in srgb, var(--ad-accent, #c45120) 45%, var(--ad-line, #e1e6ee)); color: var(--ad-accent, #c45120); }
.pbc-arch-scroll {
  overflow-x: auto; max-width: 100%; border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 10px; padding: 6px 0;
  background: radial-gradient(var(--ad-canvas-dot, var(--line-e)) .8px, transparent 1px) 0 0 / 16px 16px,
    var(--ad-canvas, var(--bg-inset));
}
.pbc-arch-stage { position: relative; }
.pbc-arch-canvas { position: relative; }
.pbc-boundary {
  position: absolute; box-sizing: border-box; z-index: 1;
  border: 1.5px solid var(--ad-blue, #236da8); border-radius: 11px;
  background: color-mix(in srgb, var(--ad-paper, #fff) 95%, var(--ad-ice, #edf5fc));
  box-shadow: 0 3px 12px rgba(35, 109, 168, .08);
}
.pbc-boundary-head {
  position: absolute; left: 0; right: 0; top: 0; height: 40px;
  display: flex; align-items: center; justify-content: space-between; gap: 6px;
  padding: 0 12px; border-bottom: 1px dashed var(--ad-line, #e1e6ee); box-sizing: border-box;
}
.pbc-boundary-title { display: flex; align-items: baseline; gap: 6px; min-width: 0; overflow: hidden; }
.pbc-boundary-title .boundary-tag {
  flex: 0 0 auto; font-size: 9.5px; padding: 1px 5px; border-radius: 4px;
  background: var(--ad-ice, #edf5fc); color: var(--ad-blue, #236da8); border: 1px solid color-mix(in srgb, var(--ad-blue, #236da8) 30%, transparent);
}
.pbc-boundary-title b { font-size: 13.5px; color: var(--ad-ink, #232a35); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.pbc-boundary-title small { flex: 0 0 auto; font-size: 10.5px; color: var(--ad-dim, #647082); }
.pbc-svc-node {
  position: absolute; box-sizing: border-box; z-index: 2;
  display: flex; flex-direction: column; align-items: flex-start; justify-content: center; gap: 2px;
  padding: 4px 10px; border: 1px solid var(--ad-line, #e1e6ee); border-top: 2px solid var(--ad-accent, #c45120);
  border-radius: 7px; background: var(--ad-paper, #fff); color: var(--ad-ink, #232a35);
  text-align: left; cursor: pointer; overflow: hidden; box-shadow: 0 1px 4px rgba(25, 40, 62, .04);
  transition: transform .15s ease, border-color .15s ease, box-shadow .15s ease, opacity .18s ease;
}
.pbc-svc-node:disabled { cursor: default; }
.pbc-svc-node:hover:not(:disabled), .pbc-svc-node.active {
  border-color: var(--ad-accent, #c45120); transform: translateY(-1px); box-shadow: 0 4px 12px rgba(217, 103, 56, .14);
}
.pbc-svc-node.dim { opacity: 0.25; }
.svc-row { display: flex; align-items: center; gap: 4px; max-width: 100%; }
.pbc-svc-node .svc-mark { color: var(--ad-accent, #c45120); font-size: 11px; line-height: 1; }
.pbc-svc-node b { font-size: 12px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 100%; }
.pbc-svc-node small { font-size: 10px; color: var(--ad-dim, #647082); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 100%; }
.pbc-svc-empty { position: absolute; left: 14px; top: 56px; }
.pbc-res-heading { position: absolute; left: 14px; font-size: 10.5px; font-weight: 600; color: var(--ad-dim, #647082); line-height: 18px; }
.pbc-res-node {
  position: absolute; box-sizing: border-box; z-index: 2;
  display: flex; align-items: center; gap: 5px; padding: 0 9px;
  background: var(--ad-ice, #edf5fc); color: var(--ad-blue, #236da8);
  border-radius: 6px; font-size: 11px; white-space: nowrap; overflow: hidden;
}
.pbc-res-node span { flex: 0 0 auto; }
.pbc-res-node b { font-weight: 600; overflow: hidden; text-overflow: ellipsis; }
.pbc-res-empty { position: absolute; left: 14px; bottom: 10px; }
.pbc-out-node {
  position: absolute; box-sizing: border-box; z-index: 2;
  display: flex; flex-direction: column; justify-content: center; gap: 2px;
  padding: 4px 10px; border: 1px solid var(--ad-line, #e1e6ee); border-radius: 8px;
  background: var(--ad-paper, #fff); color: var(--ad-ink, #232a35);
  box-shadow: 0 1px 4px rgba(25, 40, 62, .04); overflow: hidden; cursor: pointer;
  transition: transform .15s ease, border-color .15s ease, box-shadow .15s ease, opacity .18s ease;
}
.pbc-out-node:hover, .pbc-out-node.active { transform: translateY(-2px); box-shadow: 0 5px 14px rgba(25, 40, 62, .1); }
.pbc-out-node.caller.active, .pbc-out-node.caller:hover { border-color: var(--ad-accent, #d96738); }
.pbc-out-node.dep.active, .pbc-out-node.dep:hover { border-color: var(--ad-blue, #236da8); }
.pbc-out-node.dim { opacity: 0.22; }
.pbc-out-node b { font-size: 12px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.pbc-out-node small { font-size: 9.5px; color: var(--ad-dim, #647082); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.pbc-out-node.caller { border-top: 3px solid var(--ad-accent, #d96738); text-align: center; align-items: center; }
.pbc-out-node.dep.west { border-left: 3px solid var(--ad-blue, #236da8); }
.pbc-out-node.dep.east { border-right: 3px solid var(--ad-blue, #236da8); }
.pbc-out-node.dep.system { background: color-mix(in srgb, var(--ad-paper, #fff) 93%, var(--ad-ice, #edf5fc)); }
.pbc-out-node.unknown { border-style: dashed; color: var(--ad-dim, #647082); }
.pbc-arch-edges { position: absolute; inset: 0; z-index: 3; pointer-events: none; overflow: visible; }
.pbc-edge { transition: opacity .18s ease; }
.pbc-edge.dim { opacity: 0.14; }
.pbc-edge-line { stroke-width: 1.5; opacity: .82; transition: stroke-width .15s ease, opacity .15s ease; }
.pbc-edge.active .pbc-edge-line { stroke-width: 2.4; opacity: 1; }
.pbc-edge.north .pbc-edge-line { stroke: var(--ad-accent, #c45120); }
.pbc-edge.east .pbc-edge-line, .pbc-edge.outbound .pbc-edge-line, .pbc-edge.inbound .pbc-edge-line { stroke: var(--ad-blue, #236da8); }
.pbc-edge.event-in .pbc-edge-line, .pbc-edge.event-out .pbc-edge-line { stroke: var(--warn-3, #b7791f); stroke-dasharray: 5 4; }
.pbc-edge.unknown .pbc-edge-line { stroke: var(--ad-dim, #8d99aa); stroke-dasharray: 2 4; }
.pbc-edge-flow {
  stroke-width: 1.8; stroke-dasharray: 4 7; opacity: .48; pointer-events: none;
  animation: pbc-dash-flow 1.3s linear infinite;
}
.pbc-edge-flow.strong { stroke-width: 2.3; opacity: .9; animation-duration: .8s; }
.pbc-edge-flow.north { stroke: var(--ad-accent, #c45120); }
.pbc-edge-flow.east, .pbc-edge-flow.outbound, .pbc-edge-flow.inbound { stroke: var(--ad-blue, #236da8); }
.pbc-edge-flow.event-in, .pbc-edge-flow.event-out { stroke: var(--warn-3, #b7791f); }
.pbc-edge-pulse { pointer-events: none; filter: drop-shadow(0 0 3px currentColor); }
.pbc-edge-pulse.north { fill: var(--ad-accent, #c45120); color: var(--ad-accent, #c45120); }
.pbc-edge-pulse.east, .pbc-edge-pulse.outbound, .pbc-edge-pulse.inbound { fill: var(--ad-blue, #236da8); color: var(--ad-blue, #236da8); }
.pbc-edge-hit { stroke: transparent; stroke-width: 13; pointer-events: stroke; cursor: pointer; }
.pbc-edge:hover .pbc-edge-line { stroke-width: 2.3; opacity: 1; }
.pbc-arrow-fill.north { fill: var(--ad-accent, #c45120); }
.pbc-arrow-fill.api { fill: var(--ad-blue, #236da8); }
.pbc-arrow-fill.event { fill: var(--warn-3, #b7791f); }
.pbc-arrow-fill.unknown { fill: var(--ad-dim, #8d99aa); }
.pbc-edge-label {
  position: absolute; z-index: 5; transform: translate(-50%, -50%); box-sizing: border-box;
  display: inline-flex; align-items: center; justify-content: center; height: 20px; max-width: 130px;
  padding: 0 6px; border: 1px solid var(--ad-line, #e1e6ee); border-radius: 5px;
  background: var(--ad-paper, #fff); color: var(--ad-ink, #232a35);
  font-size: 10.5px; line-height: 18px; cursor: pointer; box-shadow: 0 1px 4px rgba(25, 40, 62, .06);
  overflow: hidden; white-space: nowrap; transition: transform .15s ease, border-color .15s ease, opacity .18s ease;
}
.pbc-edge-label .edge-text { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.pbc-edge-label:hover, .pbc-edge-label.active {
  border-color: var(--ad-accent, #c45120); color: var(--ad-accent, #c45120); z-index: 7;
  transform: translate(-50%, -50%) scale(1.04); box-shadow: 0 3px 10px rgba(217, 103, 56, .16);
}
.pbc-edge-label.dim { opacity: 0.22; }
.pbc-edge-label.event-in, .pbc-edge-label.event-out { border-style: dashed; border-color: var(--warn-3, #b7791f); color: var(--warn-3, #8a611a); }
.pbc-edge-label.unknown { border-style: dotted; color: var(--ad-dim, #647082); }
.pbc-edge-label.north { border-left: 2px solid var(--ad-accent, #c45120); }
.pbc-edge-label.east, .pbc-edge-label.outbound, .pbc-edge-label.inbound { border-left: 2px solid var(--ad-blue, #236da8); }
.pbc-arch-hint {
  margin-top: 6px; padding: 5px 9px; border: 1px solid var(--ad-line, #e1e6ee); border-radius: 6px;
  background: var(--ad-paper, #fff); display: flex; align-items: center; gap: 6px; flex-wrap: wrap; min-height: 26px;
}
.sr-only {
  position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px;
  overflow: hidden; clip: rect(0, 0, 0, 0); white-space: nowrap; border: 0;
}
.pbc-event-flows {
  margin-top: 10px; border: 1px solid var(--ad-line, var(--line-e)); border-radius: 10px;
  padding: 9px 12px; background: var(--ad-wash, var(--bg-inset));
}
.zone-h { font-size: 11.5px; font-weight: 600; color: var(--ad-dim, var(--tx-7)); margin-bottom: 6px; }
.zone-sub { font-size: 11px; color: var(--ad-dim, var(--tx-7)); margin-bottom: 4px; }
.pbc-event-cols { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 12px; }
.pbc-event-col { min-width: 0; }
.pbc-event-item {
  display: flex; flex-wrap: nowrap; align-items: center; gap: 6px; width: 100%; height: 24px;
  text-align: left; border: 0; border-top: 1px dashed var(--ad-line, var(--line-a));
  background: transparent; padding: 2px 4px; cursor: pointer; color: var(--ad-ink, var(--tx-2));
  border-radius: 4px; font-size: 11.5px; white-space: nowrap; overflow: hidden;
}
.pbc-event-item:first-of-type { border-top: 0; }
.pbc-event-item:hover { background: var(--ad-soft, var(--bg-el)); }
.pbc-event-item b { font-weight: 600; flex: 0 0 auto; }
.pbc-event-item small { color: var(--ad-dim, var(--tx-7)); font-size: 11px; min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.pbc-event-item .mono { font-size: 10.5px; color: var(--ad-blue, var(--tx-7)); min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.ev-tag { font-size: 9.5px; padding: 0 5px; border-radius: 4px; border: 1px solid var(--ad-line, var(--line-c)); }
.ev-tag.sub { background: var(--ad-ice, var(--bg-info-soft)); color: var(--ad-blue, var(--info)); }
.ev-tag.pub { background: var(--ad-soft, var(--bg-accent-soft)); color: var(--ad-accent, var(--accent-tx)); }
@media (max-width: 820px) {
  .pbc-event-cols { grid-template-columns: 1fr; }
}
@media (prefers-reduced-motion: reduce) {
  .pbc-edge-flow { animation: none; }
  .pbc-edge-pulse { display: none; }
}
</style>
