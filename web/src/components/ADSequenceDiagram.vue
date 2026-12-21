<script setup>
// 时序图（Gitee #IL4IG5）：系统层 / 域内层都用同一套 SVG 时序呈现。
// 同步实线、异步虚线、失败分支标记；每条消息标注契约引用与可追溯 AT，缺映射明确提示。
import { computed } from 'vue';

const props = defineProps({
  model: { type: Object, default: () => null },
});
const model = computed(() => props.model || { participants: [], messages: [], width: 560, height: 120, missingCount: 0 });
const kinds = {
  actor: '端 / 参与者',
  service: '服务',
  datastore: '存储',
  middleware: '消息 / 中间件',
  pbc: 'PBC',
  aggregate: '聚合',
  participant: '参与者',
};
function kindText(k) { return kinds[k] || k || '参与者'; }
function markerFor(m) {
  if (m.kind === 'async') return 'url(#ad-seq-arrow-async)';
  if (m.failureBranch) return 'url(#ad-seq-arrow-fail)';
  return 'url(#ad-seq-arrow-sync)';
}
</script>

<template>
  <div class="ad-seq" data-testid="ad-seq-diagram">
    <div class="row wrap seq-legend">
      <span class="small muted">同步（实线）</span>
      <span class="small muted">异步（虚线）</span>
      <span class="small muted">失败 / 保护分支（红色）</span>
      <span class="spacer" style="flex: 1" />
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
        <g v-for="p in model.participants" :key="'pt-' + p.id" data-testid="ad-seq-participant" :data-participant="p.id" :data-kind="p.kind">
          <line :x1="p.cx" :y1="p.y + p.h" :x2="p.cx" :y2="model.lifelineBottom" stroke="var(--ad-line, #e1e6ee)" stroke-dasharray="4 5" />
          <rect :x="p.x" :y="p.y" :width="p.w" :height="p.h" rx="6" class="pt-box" :class="'kind-' + p.kind" />
          <text :x="p.cx" :y="p.y + 14" text-anchor="middle" class="pt-name">{{ p.name }}</text>
          <text :x="p.cx" :y="p.y + 27" text-anchor="middle" class="pt-kind">{{ kindText(p.kind) }}</text>
        </g>
        <g
          v-for="m in model.messages"
          :key="'msg-' + m.id"
          class="seq-msg"
          :class="[m.kind, { fail: m.failureBranch, missing: m.missing }]"
          data-testid="ad-seq-message"
          :data-kind="m.kind"
          :data-ref="m.ref"
          :data-from="m.from"
          :data-to="m.to"
          :data-missing="m.missing ? '1' : '0'"
        >
          <line v-if="!m.self" :x1="m.x1" :y1="m.y" :x2="m.x2" :y2="m.y"
            class="seq-line" :stroke-dasharray="m.kind === 'async' ? '7 4' : null"
            :marker-end="markerFor(m)" />
          <path v-else :d="`M ${m.x1} ${m.y} h 34 v 18 h -34`" fill="none" class="seq-line"
            :stroke-dasharray="m.kind === 'async' ? '7 4' : null" :marker-end="markerFor(m)" />
          <text :x="(m.x1 + m.x2) / 2" :y="m.y - 13" text-anchor="middle" class="seq-ref">
            {{ m.kind === 'async' ? '⇠⇢ ' : '→ ' }}{{ m.ref || '未登记契约引用' }}
          </text>
          <text v-if="m.branch" :x="(m.x1 + m.x2) / 2" :y="m.y + 14" text-anchor="middle" class="seq-branch" :class="{ fail: m.failureBranch }">
            {{ m.failureBranch ? '失败分支' : '分支' }} · {{ m.branch }}
          </text>
          <text v-if="m.objectName || m.missing" :x="(m.x1 + m.x2) / 2" :y="m.y + (m.branch ? 27 : 14)" text-anchor="middle" class="seq-map">
            {{ m.missing ? '映射待补：' + m.missingReason : (m.objectType === 'api' ? '接口 ' : '事件 ') + m.objectName }}
          </text>
          <text v-if="m.ats && m.ats.length" :x="(m.x1 + m.x2) / 2" :y="m.y + (m.branch ? 40 : 27)" text-anchor="middle" class="seq-at">
            AT：{{ m.ats.map((a) => a.id).join('、') }}
          </text>
        </g>
      </svg>
    </div>
    <div class="seq-details">
      <div
        v-for="m in model.messages"
        :key="'msgr-' + m.id"
        class="seq-row"
        data-testid="ad-pbc-sequence-row"
        :data-kind="m.kind"
        :data-missing="m.missing ? '1' : '0'"
      >
        <span class="mono small muted">{{ m.index + 1 }}</span>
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
.ad-seq { min-width: 0; color: var(--ad-ink, var(--tx-2)); }
.seq-legend { gap: 10px; margin-bottom: 6px; align-items: center; font-size: 11.5px; color: var(--ad-dim, var(--tx-6)); }
.ad-seq-scroll {
  overflow: auto; border: 1px solid var(--ad-line, var(--line-e)); border-radius: 8px;
  background: var(--ad-wash, var(--bg-inset)); max-width: 100%;
}
.ad-seq-svg { display: block; }
.pt-box { fill: var(--ad-paper, var(--bg-card)); stroke: var(--ad-blue, #236da8); stroke-width: 1.2; }
.pt-box.kind-actor { stroke: var(--ad-accent, #d96738); }
.pt-name { font-size: 11.5px; fill: var(--ad-ink, var(--tx-1)); font-weight: 600; }
.pt-kind { font-size: 9.5px; fill: var(--ad-dim, var(--tx-8)); }
.seq-line { stroke: var(--ad-blue, var(--info)); stroke-width: 1.5; }
.seq-msg.async .seq-line { stroke: var(--ad-accent, var(--warn)); }
.seq-msg.fail .seq-line { stroke: var(--err); }
.seq-arrow-fill.sync { fill: var(--ad-blue, #236da8); }
.seq-arrow-fill.async { fill: var(--ad-accent, #c45120); }
.seq-arrow-fill.fail { fill: var(--err, #cf3b4c); }
.seq-ref { font-size: 10.5px; fill: var(--ad-ink, var(--tx-5)); font-family: "SF Mono", Menlo, monospace; paint-order: stroke; stroke: var(--ad-wash, var(--bg-inset)); stroke-width: 3px; }
.seq-branch { font-size: 10px; fill: var(--ad-dim, var(--tx-6)); paint-order: stroke; stroke: var(--ad-wash, var(--bg-inset)); stroke-width: 3px; }
.seq-branch.fail { fill: var(--err); }
.seq-map { font-size: 10px; fill: var(--ad-blue, var(--info)); paint-order: stroke; stroke: var(--ad-wash, var(--bg-inset)); stroke-width: 3px; }
.seq-msg.missing .seq-map { fill: var(--warn); }
.seq-at { font-size: 9.5px; fill: var(--ok); paint-order: stroke; stroke: var(--ad-wash, var(--bg-inset)); stroke-width: 3px; }
.seq-details {
  margin-top: 8px; border: 1px solid var(--ad-line, var(--line-e)); border-radius: 8px;
  padding: 8px 10px; background: var(--ad-paper, var(--bg-inset)); font-size: 12px;
}
.seq-row { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; padding: 5px 0; border-top: 1px dashed var(--ad-line, var(--line-a)); }
.seq-row:first-child { border-top: 0; }
.seq-arrow { color: var(--ad-blue, var(--info)); font-size: 11px; }
.seq-arrow.async { color: var(--ad-accent, var(--warn)); }
</style>
