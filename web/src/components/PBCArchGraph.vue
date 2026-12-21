<script setup>
// PBC AD「PBC 架构」：边界系统图。
// 本 PBC 边界内：服务组件 + 数据/中间件；边界外：北向调用端/外部系统、东西向依赖 PBC/系统。
// 每条北向/东西向连线对应具体接口，线上只标接口名，点击连线或标签进入接口详情并可返回。
import { computed } from 'vue';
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

function boxStyle(n) {
  return { left: n.x + 'px', top: n.y + 'px', width: n.w + 'px', height: n.h + 'px' };
}
function relStyle(n) {
  return { left: n.rx + 'px', top: n.ry + 'px', width: n.w + 'px', height: n.h + 'px' };
}
function isEvent(e) {
  return e.kind === 'event-in' || e.kind === 'event-out';
}
function edgeClass(e) {
  return ['pbc-edge', e.kind, { unknown: e.kind === 'east' && e.fromName && e.fromName.includes('未登记') }];
}
function edgeTestId(e) {
  if (e.kind === 'event-in') return 'ad-arch-event-in-edge';
  if (e.kind === 'event-out') return 'ad-arch-event-out-edge';
  return e.testid;
}
function edgeLabelClass(e) {
  return ['pbc-edge-label', e.kind, { unknown: e.kind === 'east' && e.fromName && e.fromName.includes('未登记') }];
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
      <small class="muted">本 PBC 边界内：服务组件与数据/中间件 · 边界外：调用端、外部系统与东西向依赖 PBC</small>
    </div>

    <div class="pbc-arch-legend">
      <span class="lg north"><i /> 北向调用（实线）</span>
      <span class="lg api"><i /> 东西向接口（实线）</span>
      <span class="lg event"><i /> 跨域事件（见下方清单）</span>
      <span class="lg unknown"><i /> 未登记调用方 / 提供方（判不了）</span>
      <span class="small muted">点击连线或接口名查看接口详情并返回</span>
    </div>

    <div class="pbc-arch-scroll">
      <div
        class="pbc-arch-canvas"
        :style="{ width: layout.width + 'px', height: layout.height + 'px' }"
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
              <small>{{ layout.services.length }} 个服务 · {{ layout.resources.length }} 个数据/中间件</small>
            </div>
            <button
              type="button"
              class="btn tiny"
              :disabled="readonly"
              data-testid="ad-add-service"
              @click="$emit('add-service')"
            >＋ 新增服务</button>
          </header>
          <div class="pbc-boundary-note">服务及其 DB、Redis 等内部组件都在边界内；边界外是调用方与依赖方。</div>

          <button
            v-for="s in layout.services"
            :key="'svc-' + s.key"
            type="button"
            class="pbc-svc-node"
            :style="relStyle(s)"
            :disabled="readonly"
            data-testid="ad-arch-service"
            :data-service-id="s.id || s.key"
            :title="(s.name || '') + (s.responsibility ? ' · ' + s.responsibility : '')"
            @click="$emit('edit-service', s.record)"
          >
            <span class="svc-mark">◇</span>
            <b>{{ s.name }}</b>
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

        <!-- 边界外左侧：北向调用端 / 外部系统 -->
        <div
          v-for="n in layout.leftNodes"
          :key="'l-' + n.key"
          class="pbc-out-node caller"
          :class="n.kind"
          :style="boxStyle(n)"
          data-testid="ad-arch-caller"
          :data-caller="n.name"
          :title="n.name"
        >
          <b>{{ n.name }}</b>
          <small>{{ n.kind === 'unknown' ? '未登记调用方（判不了）' : '端 / 外部系统' }}</small>
        </div>

        <!-- 边界外右侧：东西向依赖 PBC / 系统 -->
        <div
          v-for="n in layout.rightNodes"
          :key="'r-' + n.key"
          class="pbc-out-node dep"
          :class="n.kind"
          :style="boxStyle(n)"
          data-testid="ad-arch-external"
          :data-external="n.name"
          :title="n.name"
        >
          <b>{{ n.name }}</b>
          <small>{{ n.kind === 'unknown' ? '未登记（判不了）' : 'PBC / 外部系统' }}</small>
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
            v-for="e in layout.edges"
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
            <path class="pbc-edge-hit" :d="e.d" fill="none" @click.stop="clickEdge(e)" />
          </g>
        </svg>

        <!-- 接口 / 事件标签（线上只显示接口名；同一对系统的多个接口各自可点） -->
        <button
          v-for="e in layout.edges"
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
          @click.stop="clickEdge(e)"
        >
          <span class="edge-text">{{ e.label }}</span>
          <span v-if="e.kind === 'north'" class="sr-only" data-testid="ad-arch-north-consumers">调用方：{{ e.fromName }}</span>
          <span v-if="e.api || e.dep || e.path" class="sr-only"> {{ e.method }} {{ e.path }}</span>
        </button>
      </div>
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
.pbc-arch { min-width: 0; }
.pbc-arch-head { align-items: flex-start; }
.pbc-arch-legend {
  display: flex; align-items: center; gap: 14px; flex-wrap: wrap;
  margin-bottom: 10px; font-size: 11.5px; color: var(--ad-dim, var(--tx-7));
}
.pbc-arch-legend .lg { display: inline-flex; align-items: center; gap: 5px; }
.pbc-arch-legend .lg i { display: inline-block; width: 20px; height: 0; border-top: 2px solid var(--ad-blue, #236da8); }
.pbc-arch-legend .lg.north i { border-top-color: var(--ad-accent, #c45120); }
.pbc-arch-legend .lg.event i { border-top: 2px dashed var(--warn-3, #b7791f); }
.pbc-arch-legend .lg.unknown i { border-top: 2px dotted var(--ad-dim, #8d99aa); }
.pbc-arch-scroll {
  overflow-x: auto; max-width: 100%; border: 1px solid var(--ad-line, var(--line-e));
  border-radius: 10px;
  background: radial-gradient(var(--ad-canvas-dot, var(--line-e)) .8px, transparent 1px) 0 0 / 16px 16px,
    var(--ad-canvas, var(--bg-inset));
}
.pbc-arch-canvas { position: relative; }
.pbc-boundary {
  position: absolute; box-sizing: border-box; z-index: 1;
  border: 1.5px solid var(--ad-blue, #236da8); border-radius: 12px;
  background: color-mix(in srgb, var(--ad-paper, #fff) 94%, var(--ad-ice, #edf5fc));
  box-shadow: 0 2px 10px rgba(35, 109, 168, .08);
}
.pbc-boundary-head {
  position: absolute; left: 0; right: 0; top: 0; height: 44px;
  display: flex; align-items: center; justify-content: space-between; gap: 8px;
  padding: 0 14px; border-bottom: 1px dashed var(--ad-line, #e1e6ee); box-sizing: border-box;
}
.pbc-boundary-title { display: flex; align-items: baseline; gap: 8px; min-width: 0; flex-wrap: wrap; }
.pbc-boundary-title .boundary-tag {
  font-size: 10px; padding: 1px 6px; border-radius: 4px;
  background: var(--ad-ice, #edf5fc); color: var(--ad-blue, #236da8); border: 1px solid color-mix(in srgb, var(--ad-blue, #236da8) 30%, transparent);
}
.pbc-boundary-title b { font-size: 15px; color: var(--ad-ink, #232a35); }
.pbc-boundary-title small { font-size: 11px; color: var(--ad-dim, #647082); }
.pbc-boundary-note { position: absolute; left: 14px; top: 47px; font-size: 10px; color: var(--ad-dim, var(--tx-7)); }
.pbc-svc-node {
  position: absolute; box-sizing: border-box; z-index: 2;
  display: flex; flex-direction: column; align-items: flex-start; justify-content: center; gap: 2px;
  padding: 4px 10px; border: 1px solid var(--ad-line, #e1e6ee); border-top: 2px solid var(--ad-accent, #c45120);
  border-radius: 7px; background: var(--ad-paper, #fff); color: var(--ad-ink, #232a35);
  text-align: left; cursor: pointer; overflow: hidden; box-shadow: var(--ad-shadow-sm, none);
}
.pbc-svc-node:disabled { cursor: default; }
.pbc-svc-node:hover:not(:disabled) { border-color: var(--ad-accent, #c45120); }
.pbc-svc-node .svc-mark { color: var(--ad-accent, #c45120); font-size: 11px; line-height: 1; }
.pbc-svc-node b { font-size: 12.5px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 100%; }
.pbc-svc-node small { font-size: 10.5px; color: var(--ad-dim, #647082); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 100%; }
.pbc-svc-empty { position: absolute; left: 16px; top: 72px; }
.pbc-res-heading { position: absolute; left: 16px; font-size: 11px; font-weight: 600; color: var(--ad-dim, #647082); line-height: 19px; }
.pbc-res-node {
  position: absolute; box-sizing: border-box; z-index: 2;
  display: flex; align-items: center; gap: 5px; padding: 0 9px;
  background: var(--ad-ice, #edf5fc); color: var(--ad-blue, #236da8);
  border-radius: 6px; font-size: 11.5px; white-space: nowrap; overflow: hidden;
}
.pbc-res-node span { flex: 0 0 auto; }
.pbc-res-node b { font-weight: 600; overflow: hidden; text-overflow: ellipsis; }
.pbc-res-empty { position: absolute; left: 16px; bottom: 12px; }
.pbc-out-node {
  position: absolute; box-sizing: border-box; z-index: 2;
  display: flex; flex-direction: column; justify-content: center; gap: 2px;
  padding: 4px 10px; border: 1px solid var(--ad-line, #e1e6ee); border-radius: 8px;
  background: var(--ad-paper, #fff); color: var(--ad-ink, #232a35);
  box-shadow: var(--ad-shadow-sm, none); overflow: hidden;
}
.pbc-out-node b { font-size: 12.5px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.pbc-out-node small { font-size: 10px; color: var(--ad-dim, #647082); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.pbc-out-node.caller { border-left: 3px solid var(--ad-accent, #d96738); }
.pbc-out-node.dep { border-right: 3px solid var(--ad-blue, #236da8); }
.pbc-out-node.unknown { border-style: dashed; color: var(--ad-dim, #647082); }
.pbc-arch-edges { position: absolute; inset: 0; z-index: 3; pointer-events: none; overflow: visible; }
.pbc-edge-line { stroke-width: 1.5; opacity: .85; }
.pbc-edge.north .pbc-edge-line { stroke: var(--ad-accent, #c45120); }
.pbc-edge.east .pbc-edge-line, .pbc-edge.outbound .pbc-edge-line, .pbc-edge.inbound .pbc-edge-line { stroke: var(--ad-blue, #236da8); }
.pbc-edge.event-in .pbc-edge-line, .pbc-edge.event-out .pbc-edge-line { stroke: var(--warn-3, #b7791f); stroke-dasharray: 5 4; }
.pbc-edge.unknown .pbc-edge-line { stroke: var(--ad-dim, #8d99aa); stroke-dasharray: 2 4; }
.pbc-edge-hit { stroke: transparent; stroke-width: 13; pointer-events: stroke; cursor: pointer; }
.pbc-edge:hover .pbc-edge-line { stroke-width: 2.2; opacity: 1; }
.pbc-arrow-fill.north { fill: var(--ad-accent, #c45120); }
.pbc-arrow-fill.api { fill: var(--ad-blue, #236da8); }
.pbc-arrow-fill.event { fill: var(--warn-3, #b7791f); }
.pbc-arrow-fill.unknown { fill: var(--ad-dim, #8d99aa); }
.pbc-edge-label {
  position: absolute; z-index: 5; transform: translate(-50%, -50%); box-sizing: border-box;
  display: inline-flex; align-items: center; justify-content: center; height: 18px; max-width: 132px;
  padding: 0 5px; border: 1px solid var(--ad-line, #e1e6ee); border-radius: 4px;
  background: var(--ad-paper, #fff); color: var(--ad-ink, #232a35);
  font-size: 10.5px; line-height: 16px; cursor: pointer; box-shadow: var(--ad-shadow-sm, none);
  overflow: hidden; white-space: nowrap;
}
.pbc-edge-label .edge-text { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.pbc-edge-label:hover { border-color: var(--ad-accent, #c45120); color: var(--ad-accent, #c45120); z-index: 6; }
.pbc-edge-label.event-in, .pbc-edge-label.event-out { border-style: dashed; border-color: var(--warn-3, #b7791f); color: var(--warn-3, #8a611a); }
.pbc-edge-label.unknown { border-style: dotted; color: var(--ad-dim, #647082); }
.pbc-edge-label.north { border-left: 2px solid var(--ad-accent, #c45120); }
.pbc-edge-label.east, .pbc-edge-label.outbound, .pbc-edge-label.inbound { border-left: 2px solid var(--ad-blue, #236da8); }
.sr-only {
  position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px;
  overflow: hidden; clip: rect(0, 0, 0, 0); white-space: nowrap; border: 0;
}
.pbc-event-flows {
  margin-top: 12px; border: 1px solid var(--ad-line, var(--line-e)); border-radius: 10px;
  padding: 10px 12px; background: var(--ad-wash, var(--bg-inset));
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
</style>
