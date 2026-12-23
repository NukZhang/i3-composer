<script setup>
// 时序图（Gitee #IL4IG5 / #IL5685）：系统层 / 域内层共用 SVG 时序呈现。
// 修复自调用右边缘裁剪与文本叠行，并加入交互聚焦、图表与明细双向联动、以及逐步演示动画。
import { computed, onBeforeUnmount, ref, watch } from 'vue';

const props = defineProps({
  model: { type: Object, default: () => null },
});
const model = computed(() => props.model || { participants: [], messages: [], width: 540, height: 120, missingCount: 0 });
const kinds = {
  actor: '端 / 参与者',
  service: '服务',
  datastore: '存储',
  middleware: '消息 / 中间件',
  pbc: 'PBC',
  aggregate: '聚合',
  participant: '参与者',
};
const activeIdx = ref(-1);
const hoveredIdx = ref(-1);
const playing = ref(false);
let playTimer = null;

const focusIdx = computed(() => (hoveredIdx.value >= 0 ? hoveredIdx.value : activeIdx.value));
const focusMsg = computed(() => {
  const i = focusIdx.value;
  return i >= 0 && i < model.value.messages.length ? model.value.messages[i] : null;
});

function stopPlay() {
  if (playTimer) {
    clearInterval(playTimer);
    playTimer = null;
  }
  playing.value = false;
}
function togglePlay() {
  const total = model.value.messages.length;
  if (!total) return;
  if (playing.value) {
    stopPlay();
    return;
  }
  playing.value = true;
  if (activeIdx.value < 0 || activeIdx.value >= total - 1) activeIdx.value = 0;
  playTimer = setInterval(() => {
    const n = model.value.messages.length;
    if (!n) { stopPlay(); return; }
    if (activeIdx.value >= n - 1) {
      stopPlay();
      return;
    }
    activeIdx.value += 1;
  }, 1350);
}
function stepBy(delta) {
  const n = model.value.messages.length;
  if (!n) return;
  stopPlay();
  if (activeIdx.value < 0) {
    activeIdx.value = delta > 0 ? 0 : n - 1;
    return;
  }
  activeIdx.value = (activeIdx.value + delta + n) % n;
}
function selectIdx(i) {
  stopPlay();
  activeIdx.value = activeIdx.value === i ? -1 : i;
}
function clearFocus() {
  stopPlay();
  activeIdx.value = -1;
  hoveredIdx.value = -1;
}

watch(() => model.value.messages.length, () => {
  stopPlay();
  activeIdx.value = -1;
  hoveredIdx.value = -1;
});
onBeforeUnmount(stopPlay);

function kindText(k) { return kinds[k] || k || '参与者'; }
function markerFor(m) {
  if (m.kind === 'async') return 'url(#ad-seq-arrow-async)';
  if (m.failureBranch) return 'url(#ad-seq-arrow-fail)';
  return 'url(#ad-seq-arrow-sync)';
}
function participantActive(p) {
  const m = focusMsg.value;
  return !!m && (m.from === p.id || m.to === p.id);
}
function msgPath(m) {
  if (m.path) return m.path;
  return m.self
    ? `M ${m.x1} ${m.y} H ${m.x1 + 42} Q ${m.x1 + 48} ${m.y} ${m.x1 + 48} ${m.y + 6} V ${m.y + 14} Q ${m.x1 + 48} ${m.y + 20} ${m.x1 + 42} ${m.y + 20} H ${m.x1 + 3}`
    : `M ${m.x1} ${m.y} L ${m.x2} ${m.y}`;
}
function labelX(m) {
  return m.self ? m.x1 + 56 : (m.x1 + m.x2) / 2;
}
function labelAnchor(m) {
  return m.self ? 'start' : 'middle';
}
</script>

<template>
  <div class="ad-seq" data-testid="ad-seq-diagram">
    <div class="row wrap seq-legend">
      <span class="seq-key sync"><i /> 同步（实线）</span>
      <span class="seq-key async"><i /> 异步（虚线）</span>
      <span class="seq-key fail"><i /> 失败 / 保护分支</span>
      <span class="spacer" style="flex: 1" />
      <template v-if="model.messages.length">
        <button
          type="button"
          class="btn tiny"
          :class="{ 'btn-play-on': playing }"
          data-testid="ad-seq-play"
          @click="togglePlay"
        >{{ playing ? '⏸ 暂停演示' : '▶ 演示流程' }}</button>
        <button type="button" class="btn tiny" data-testid="ad-seq-prev" title="上一步" @click="stepBy(-1)">‹</button>
        <span class="small mono muted" data-testid="ad-seq-step">{{ focusIdx >= 0 ? `${focusIdx + 1}/${model.messages.length}` : `共 ${model.messages.length} 步` }}</span>
        <button type="button" class="btn tiny" data-testid="ad-seq-next" title="下一步" @click="stepBy(1)">›</button>
        <button v-if="activeIdx >= 0" type="button" class="btn tiny" @click="clearFocus">全部</button>
      </template>
      <span v-if="model.missingCount" class="tag t-warn" style="font-size: 9px" data-testid="ad-seq-missing-count">{{ model.missingCount }} 条消息缺契约映射</span>
      <span v-else class="small muted">每条消息均已映射契约引用</span>
    </div>
    <div class="ad-seq-scroll">
      <svg :width="model.width" :height="model.height" :viewBox="`0 0 ${model.width} ${model.height}`" class="ad-seq-svg">
        <defs>
          <marker id="ad-seq-arrow-sync" markerWidth="8" markerHeight="8" refX="7" refY="4" orient="auto">
            <path class="seq-arrow-fill sync" d="M0 0L8 4L0 8Z" />
          </marker>
          <marker id="ad-seq-arrow-async" markerWidth="8" markerHeight="8" refX="7" refY="4" orient="auto">
            <path class="seq-arrow-fill async" d="M0 0L8 4L0 8Z" />
          </marker>
          <marker id="ad-seq-arrow-fail" markerWidth="8" markerHeight="8" refX="7" refY="4" orient="auto">
            <path class="seq-arrow-fill fail" d="M0 0L8 4L0 8Z" />
          </marker>
        </defs>
        <g
          v-for="p in model.participants"
          :key="'pt-' + p.id"
          class="seq-pt"
          :class="{ active: participantActive(p), dim: focusIdx >= 0 && !participantActive(p) }"
          data-testid="ad-seq-participant"
          :data-participant="p.id"
          :data-kind="p.kind"
        >
          <line :x1="p.cx" :y1="p.y + p.h" :x2="p.cx" :y2="model.lifelineBottom" class="pt-lifeline" :class="'kind-' + p.kind" />
          <rect :x="p.x" :y="p.y" :width="p.w" :height="p.h" rx="7" class="pt-box" :class="'kind-' + p.kind" />
          <text :x="p.cx" :y="p.y + 15" text-anchor="middle" class="pt-name">{{ p.name }}</text>
          <text :x="p.cx" :y="p.y + 28" text-anchor="middle" class="pt-kind">{{ kindText(p.kind) }}</text>
        </g>
        <g
          v-for="(m, idx) in model.messages"
          :key="'msg-' + m.id"
          class="seq-msg"
          :class="[m.kind, { fail: m.failureBranch, missing: m.missing, active: focusIdx === idx, dim: focusIdx >= 0 && focusIdx !== idx }]"
          data-testid="ad-seq-message"
          :data-kind="m.kind"
          :data-ref="m.ref"
          :data-from="m.from"
          :data-to="m.to"
          :data-missing="m.missing ? '1' : '0'"
          @mouseenter="hoveredIdx = idx"
          @mouseleave="hoveredIdx === idx && (hoveredIdx = -1)"
          @click="selectIdx(idx)"
        >
          <!-- 透明点击热区 -->
          <path :d="msgPath(m)" fill="none" stroke="transparent" stroke-width="18" class="seq-hit" />
          <path
            :d="msgPath(m)"
            fill="none"
            class="seq-line"
            :stroke-dasharray="m.kind === 'async' ? '6 4' : null"
            :marker-end="markerFor(m)"
          />
          <!-- 聚焦步骤流动光点 -->
          <circle v-if="focusIdx === idx" r="3.5" class="seq-pulse" :class="[m.kind, { fail: m.failureBranch }]">
            <animateMotion dur="1.1s" repeatCount="indefinite" :path="msgPath(m)" />
          </circle>
          <!-- 序号圆标 -->
          <circle :cx="m.self ? m.x1 - 14 : (m.x1 < m.x2 ? m.x1 + 12 : m.x1 - 12)" :cy="m.y" r="8" class="seq-num-bg" />
          <text :x="m.self ? m.x1 - 14 : (m.x1 < m.x2 ? m.x1 + 12 : m.x1 - 12)" :y="m.y + 3.2" text-anchor="middle" class="seq-num-tx">{{ idx + 1 }}</text>

          <text :x="labelX(m)" :y="m.self ? m.y + 2 : m.y - 10" :text-anchor="labelAnchor(m)" class="seq-ref">
            {{ m.kind === 'async' ? '⇠⇢ ' : '→ ' }}{{ m.ref || '未登记契约引用' }}
          </text>
          <text v-if="m.branch" :x="labelX(m)" :y="m.self ? m.y + 16 : m.y + 14" :text-anchor="labelAnchor(m)" class="seq-branch" :class="{ fail: m.failureBranch }">
            {{ m.failureBranch ? '失败分支' : '分支' }} · {{ m.branch }}
          </text>
          <text
            v-if="m.objectName || m.missing"
            :x="labelX(m)"
            :y="m.self ? m.y + (m.branch ? 30 : 16) : m.y + (m.branch ? 27 : 14)"
            :text-anchor="labelAnchor(m)"
            class="seq-map"
          >
            {{ m.missing ? '映射待补：' + m.missingReason : (m.objectType === 'api' ? '接口 ' : '事件 ') + m.objectName }}
          </text>
          <text
            v-if="m.ats && m.ats.length"
            :x="labelX(m)"
            :y="m.self ? m.y + (m.branch ? 43 : 30) : m.y + (m.branch ? 40 : 27)"
            :text-anchor="labelAnchor(m)"
            class="seq-at"
          >
            AT：{{ m.ats.map((a) => a.id).join('、') }}
          </text>
        </g>
      </svg>
    </div>
    <div class="seq-details">
      <div
        v-for="(m, idx) in model.messages"
        :key="'msgr-' + m.id"
        class="seq-row"
        :class="{ active: focusIdx === idx }"
        data-testid="ad-pbc-sequence-row"
        :data-kind="m.kind"
        :data-missing="m.missing ? '1' : '0'"
        @mouseenter="hoveredIdx = idx"
        @mouseleave="hoveredIdx === idx && (hoveredIdx = -1)"
        @click="selectIdx(idx)"
      >
        <span class="seq-idx-pill">{{ m.index + 1 }}</span>
        <b class="small">{{ m.fromName }}</b>
        <span class="seq-arrow" :class="m.kind === 'async' ? 'async' : 'sync'">{{ m.kind === 'async' ? '⇠⇢ 异步' : '→ 同步' }}</span>
        <b class="small">{{ m.toName }}</b>
        <span class="mono small muted">{{ m.ref || '未登记契约引用' }}</span>
        <span v-if="m.branch" class="tag" :class="m.failureBranch ? 't-err' : 't-gray'" style="font-size: 9px" data-testid="ad-seq-branch">{{ m.branch }}</span>
        <span v-if="m.missing" class="tag t-warn" style="font-size: 9px" data-testid="ad-seq-missing">映射待补：{{ m.missingReason }}</span>
        <template v-else>
          <span class="tag t-info" style="font-size: 9px">{{ m.objectType === 'api' ? '接口' : '事件' }} {{ m.objectId || m.objectName }}</span>
          <span v-for="a in m.ats" :key="'at-' + a.id" class="tag t-ok" style="font-size: 9px" data-testid="ad-seq-at" :title="a.name">{{ a.id }} {{ a.name }}</span>
          <span v-if="!(m.ats || []).length" class="tag t-gray" style="font-size: 9px" data-testid="ad-seq-no-at">未映射 AT</span>
        </template>
      </div>
    </div>
  </div>
</template>

<style scoped>
@keyframes seq-dash-flow {
  from { stroke-dashoffset: 20; }
  to { stroke-dashoffset: 0; }
}
.ad-seq { min-width: 0; color: var(--ad-ink, var(--tx-2)); }
.seq-legend { gap: 8px; margin-bottom: 6px; align-items: center; font-size: 11px; color: var(--ad-dim, var(--tx-6)); }
.seq-key { display: inline-flex; align-items: center; gap: 4px; }
.seq-key i { display: inline-block; width: 16px; height: 0; border-top: 2px solid var(--ad-blue, #236da8); }
.seq-key.async i { border-top: 2px dashed var(--ad-accent, #c45120); }
.seq-key.fail i { border-top-color: var(--err, #cf3b4c); }
.btn-play-on { border-color: var(--ad-accent, #c45120); color: var(--ad-accent, #c45120); }
.ad-seq-scroll {
  overflow-x: auto; border: 1px solid var(--ad-line, var(--line-e)); border-radius: 9px;
  background: radial-gradient(var(--ad-canvas-dot, #e1e6ee) .7px, transparent 1px) 0 0 / 16px 16px,
    var(--ad-wash, var(--bg-inset));
  max-width: 100%;
}
.ad-seq-svg { display: block; margin: 0 auto; }
.seq-pt { transition: opacity .16s ease; }
.seq-pt.dim { opacity: 0.42; }
.pt-lifeline {
  stroke: color-mix(in srgb, var(--ad-blue, #236da8) 46%, var(--ad-dim, #647082));
  stroke-width: 1.5;
  stroke-dasharray: 5 4;
  opacity: 0.82;
  transition: stroke .16s ease, stroke-width .16s ease, opacity .16s ease;
}
.pt-lifeline.kind-actor {
  stroke: color-mix(in srgb, var(--ad-accent, #d96738) 54%, var(--ad-dim, #647082));
}
.seq-pt.active .pt-lifeline {
  stroke: var(--ad-blue, #236da8);
  stroke-width: 2.2;
  opacity: 1;
}
.seq-pt.active .pt-lifeline.kind-actor {
  stroke: var(--ad-accent, #c45120);
}
.pt-box { fill: var(--ad-paper, var(--bg-card)); stroke: var(--ad-blue, #236da8); stroke-width: 1.3; transition: stroke-width .16s ease, filter .16s ease; }
.pt-box.kind-actor { stroke: var(--ad-accent, #d96738); }
.seq-pt.active .pt-box { stroke-width: 2; filter: drop-shadow(0 2px 6px rgba(35, 109, 168, .18)); }
.pt-name { font-size: 11.5px; fill: var(--ad-ink, var(--tx-1)); font-weight: 600; }
.pt-kind { font-size: 9.5px; fill: var(--ad-dim, var(--tx-8)); }
.seq-msg { cursor: pointer; transition: opacity .16s ease; }
.seq-msg.dim { opacity: 0.28; }
.seq-hit { cursor: pointer; }
.seq-line { stroke: var(--ad-blue, var(--info)); stroke-width: 1.6; transition: stroke-width .15s ease; }
.seq-msg.active .seq-line, .seq-msg:hover .seq-line { stroke-width: 2.5; }
.seq-msg.async .seq-line { stroke: var(--ad-accent, var(--warn)); animation: seq-dash-flow 1.4s linear infinite; }
.seq-msg.fail .seq-line { stroke: var(--err); }
.seq-pulse { pointer-events: none; fill: var(--ad-blue, #236da8); filter: drop-shadow(0 0 3px currentColor); color: var(--ad-blue, #236da8); }
.seq-pulse.async { fill: var(--ad-accent, #c45120); color: var(--ad-accent, #c45120); }
.seq-pulse.fail { fill: var(--err, #cf3b4c); color: var(--err, #cf3b4c); }
.seq-num-bg { fill: var(--ad-paper, #fff); stroke: var(--ad-line, #cbd5e1); stroke-width: 1; }
.seq-msg.active .seq-num-bg { fill: var(--ad-accent, #c45120); stroke: var(--ad-accent, #c45120); }
.seq-num-tx { font-size: 9px; font-weight: 600; fill: var(--ad-dim, #647082); pointer-events: none; }
.seq-msg.active .seq-num-tx { fill: #fff; }
.seq-arrow-fill.sync { fill: var(--ad-blue, #236da8); }
.seq-arrow-fill.async { fill: var(--ad-accent, #c45120); }
.seq-arrow-fill.fail { fill: var(--err, #cf3b4c); }
.seq-ref { font-size: 10.5px; font-weight: 600; fill: var(--ad-ink, var(--tx-3)); font-family: "SF Mono", Menlo, monospace; paint-order: stroke; stroke: var(--ad-wash, var(--bg-inset)); stroke-width: 3.5px; }
.seq-branch { font-size: 10px; fill: var(--ad-dim, var(--tx-6)); paint-order: stroke; stroke: var(--ad-wash, var(--bg-inset)); stroke-width: 3.5px; }
.seq-branch.fail { fill: var(--err); }
.seq-map { font-size: 10px; fill: var(--ad-blue, var(--info)); paint-order: stroke; stroke: var(--ad-wash, var(--bg-inset)); stroke-width: 3.5px; }
.seq-msg.missing .seq-map { fill: var(--warn); }
.seq-at { font-size: 9.5px; fill: var(--ok); paint-order: stroke; stroke: var(--ad-wash, var(--bg-inset)); stroke-width: 3.5px; }
.seq-details {
  margin-top: 8px; border: 1px solid var(--ad-line, var(--line-e)); border-radius: 8px;
  padding: 6px 8px; background: var(--ad-paper, var(--bg-inset)); font-size: 12px;
}
.seq-row {
  display: flex; flex-wrap: wrap; align-items: center; gap: 6px; padding: 5px 6px;
  border-top: 1px dashed var(--ad-line, var(--line-a)); border-radius: 6px; cursor: pointer;
  transition: background .14s ease;
}
.seq-row:first-child { border-top: 0; }
.seq-row:hover { background: var(--ad-wash, var(--bg-el)); }
.seq-row.active { background: color-mix(in srgb, var(--ad-accent, #c45120) 9%, var(--ad-paper, #fff)); }
.seq-idx-pill {
  display: inline-flex; align-items: center; justify-content: center; width: 18px; height: 18px;
  border-radius: 50%; background: var(--ad-wash, #f1f5f9); color: var(--ad-dim, #647082);
  font-size: 10px; font-weight: 600;
}
.seq-row.active .seq-idx-pill { background: var(--ad-accent, #c45120); color: #fff; }
.seq-arrow { color: var(--ad-blue, var(--info)); font-size: 11px; }
.seq-arrow.async { color: var(--ad-accent, var(--warn)); }
@media (prefers-reduced-motion: reduce) {
  .seq-msg.async .seq-line { animation: none; }
  .seq-pulse { display: none; }
}
</style>
