<script setup>
// 整体概念模型关系图（Gitee #IL4IG5）：按限界上下文分区、四色语义、关系名与基数，
// 域间/分区默认折叠可展开；点击概念查看定义、来源与关联对象。
import { computed, reactive, ref, watch } from 'vue';
import {
  CONCEPT_COLORS,
  conceptColorLabel,
  conceptGroupsOf,
  conceptRelationsOf,
  layoutConceptGroup,
  parseRelationKind,
} from '../adConceptGraph.js';

const props = defineProps({
  concepts: { type: Array, default: () => [] },
  relations: { type: Array, default: () => [] },
});

const model = computed(() => conceptGroupsOf(props.concepts, props.relations));
const expanded = reactive({});
const selectedKey = ref('');

function initialize() {
  const total = props.concepts.length;
  const defaultOpen = total <= 12;
  for (const g of model.value.groups) {
    if (expanded[g.key] === undefined) expanded[g.key] = defaultOpen;
  }
}
initialize();
watch(() => [props.concepts.length, model.value.groups.map((g) => g.key).join(',')], initialize);

const layouts = computed(() => {
  const out = {};
  for (const g of model.value.groups) out[g.key] = layoutConceptGroup(g);
  return out;
});
const selectedConcept = computed(() => props.concepts.find((c) => c.key === selectedKey.value) || null);
const selectedGroupKey = computed(() => (selectedConcept.value ? model.value.groupOfConcept.get(selectedConcept.value.key) : ''));
const selectedGroup = computed(() => model.value.groups.find((g) => g.key === selectedGroupKey.value) || null);
const selectedRelated = computed(() => (selectedConcept.value ? conceptRelationsOf(selectedConcept.value.key, props.relations) : []));

function toggle(key) {
  expanded[key] = !expanded[key];
}
function selectConcept(c) {
  selectedKey.value = c.key;
}
function closeDrawer() {
  selectedKey.value = '';
}
function relationLine(r) {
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
</script>

<template>
  <div class="ad-concept-graph" data-testid="ad-concept-graph">
    <div class="row wrap legend4">
      <span v-for="c in CONCEPT_COLORS" :key="c.value" :class="'tone-' + c.value">{{ c.label }}</span>
      <span class="spacer" style="flex: 1" />
      <span class="small muted">{{ model.groups.length }} 个限界上下文分区 · {{ concepts.length }} 个概念 · {{ relations.length }} 条关系</span>
    </div>

    <div class="ad-concept-grid">
      <section
        v-for="g in model.groups"
        :key="'cg-' + g.key"
        class="ad-concept-group"
        :class="{ collapsed: !expanded[g.key] }"
        data-testid="ad-concept-group"
        :data-context-key="g.key"
      >
        <button
          type="button"
          class="ad-concept-group-head"
          data-testid="ad-concept-group-toggle"
          :aria-expanded="expanded[g.key] ? 'true' : 'false'"
          @click="toggle(g.key)"
        >
          <span class="ar">{{ expanded[g.key] ? '▾' : '▸' }}</span>
          <b class="small">{{ g.label }}</b>
          <span class="small muted">{{ g.unitName }}<template v-if="g.domainName && g.domainName !== g.label"> · {{ g.domainName }}</template></span>
          <span class="spacer" style="flex: 1" />
          <span v-for="c in CONCEPT_COLORS" :key="c.value" v-show="g.colorCounts[c.value]" class="tag" :class="'color-' + c.value" style="font-size: 9px">
            {{ c.label }} {{ g.colorCounts[c.value] }}
          </span>
          <span class="small muted">{{ g.concepts.length }} 个概念</span>
        </button>

        <div v-show="expanded[g.key]" class="ad-concept-board-wrap" data-testid="ad-concept-group-body">
          <div
            class="ad-concept-board"
            :style="{ width: layouts[g.key].width + 'px', height: layouts[g.key].height + 'px' }"
          >
            <svg
              class="ad-concept-edges"
              :viewBox="`0 0 ${layouts[g.key].width} ${layouts[g.key].height}`"
              :width="layouts[g.key].width"
              :height="layouts[g.key].height"
            >
              <defs>
                <marker id="ad-concept-tip" markerWidth="6" markerHeight="6" refX="5.6" refY="3" orient="auto">
                  <path fill="currentColor" d="M0 0L6 3L0 6Z" />
                </marker>
              </defs>
              <g
                v-for="e in layouts[g.key].edges"
                :key="'ce-' + e.id"
                class="ad-concept-edge"
                data-testid="ad-concept-edge"
                :data-from="e.relation.fromKey"
                :data-to="e.relation.toKey"
                :data-cardinality="e.cardinality"
                :data-kind="e.name"
              >
                <path :d="e.d" fill="none" marker-end="url(#ad-concept-tip)" />
                <text :x="e.labelX" :y="e.labelY" text-anchor="middle">{{ e.name }} · {{ e.cardinality }}</text>
              </g>
            </svg>
            <button
              v-for="n in layouts[g.key].nodes"
              :key="'cn-' + n.key"
              type="button"
              class="ad-concept-node"
              :class="['color-' + (n.concept.color || 'unknown'), { on: selectedKey === n.key }]"
              :style="{ left: n.x + 'px', top: n.y + 'px', width: n.w + 'px', height: n.h + 'px' }"
              data-testid="ad-overview-concept-item"
              :data-concept-key="n.key"
              :data-color="n.concept.color || ''"
              :title="(n.concept.name || n.concept.id || '') + ' · ' + conceptColorLabel(n.concept.color)"
              @click="selectConcept(n.concept)"
            >
              <b>{{ n.concept.name || n.concept.id }}</b>
              <span>{{ conceptColorLabel(n.concept.color) }}</span>
            </button>
          </div>
        </div>
      </section>
      <div v-if="!model.groups.length" class="small muted">这一版没有登记概念（判不了）</div>
    </div>

    <div class="ad-concept-relations" data-testid="ad-overview-concept-relations">
      <div class="ov-zone-h">概念关系（{{ relations.length }}）</div>
      <div
        v-for="r in relations"
        :key="'rel-' + (r.id || r.fromKey + r.toKey)"
        class="ad-concept-rel-row"
        data-testid="ad-overview-concept-relation"
        :data-cardinality="parseRelationKind(r.kind).cardinality"
      >
        <b class="small">{{ r.fromName || r.fromKey }}</b>
        <span class="ov-arrow">—{{ parseRelationKind(r.kind).name }}·{{ parseRelationKind(r.kind).cardinality }}→</span>
        <b class="small">{{ r.toName || r.toKey }}</b>
        <span class="small muted">{{ r.unit || '系统' }}</span>
      </div>
      <div v-if="!relations.length" class="small muted">未登记概念关系（判不了）</div>
    </div>

    <div v-if="selectedConcept" class="ad-concept-drawer-mask" data-testid="ad-overview-concept-drawer" @click.self="closeDrawer">
      <aside class="ad-concept-drawer" role="dialog" aria-modal="true">
        <div class="row" style="gap: 8px; margin-bottom: 8px">
          <div>
            <small class="muted">{{ selectedGroup ? selectedGroup.label : '概念' }}</small>
            <h4 style="margin: 2px 0; font-size: 14px">{{ selectedConcept.name || selectedConcept.id }}</h4>
          </div>
          <span class="spacer" style="flex: 1" />
          <button type="button" class="btn tiny" data-testid="ad-concept-drawer-close" @click="closeDrawer">关闭 ×</button>
        </div>
        <div class="drawer-section">
          <h5>定义</h5>
          <p class="small">{{ selectedConcept.definition || '契约未登记定义' }}</p>
          <div class="small"><span class="muted">四色语义</span>：{{ conceptColorLabel(selectedConcept.color) }}</div>
          <div class="small"><span class="muted">标识</span>：{{ selectedConcept.id || selectedConcept.key }}</div>
        </div>
        <div class="drawer-section">
          <h5>来源</h5>
          <div class="small"><span class="muted">单元 / 上下文 / 领域</span>：{{ sourceText(selectedConcept) }}</div>
          <div class="small"><span class="muted">来源定位</span>：{{ sourceLocText(selectedConcept) }}</div>
        </div>
        <div class="drawer-section">
          <h5>关联对象（{{ selectedRelated.length }}）</h5>
          <div v-for="(x, i) in selectedRelated" :key="'sr-' + i" class="small">
            {{ x.dir === 'out' ? '→' : '←' }} {{ x.otherName }}
            <span class="muted">（{{ parseRelationKind(x.relation.kind).name }} · {{ parseRelationKind(x.relation.kind).cardinality }}）</span>
          </div>
          <div v-if="!selectedRelated.length" class="small muted">没有登记概念关系</div>
        </div>
      </aside>
    </div>
  </div>
</template>

<style scoped>
.ad-concept-graph { min-width: 0; color: var(--ad-ink, var(--tx-2)); }
.legend4 { gap: 12px; align-items: center; margin: 4px 0 10px; font-size: 12px; color: var(--ad-dim, var(--tx-7)); }
.legend4 span { border-left: 5px solid var(--tone); padding: 0 9px; }
.legend4 .tone-role { --tone: #9c86e0; }
.legend4 .tone-party_place_thing { --tone: #45ab9d; }
.legend4 .tone-description { --tone: #c69148; }
.legend4 .tone-moment_interval { --tone: #5f93d3; }
.ad-concept-grid { display: flex; flex-direction: column; gap: 10px; }
.ad-concept-group {
  border: 1px solid var(--ad-line, var(--line-e)); border-radius: 9px;
  background: var(--ad-paper, var(--bg-inset)); min-width: 0; overflow: hidden;
  box-shadow: var(--ad-shadow-sm, none);
}
.ad-concept-group-head {
  display: flex; align-items: center; gap: 7px; width: 100%; border: 0;
  background: var(--ad-ice, var(--bg-inset)); color: var(--ad-blue, var(--tx-2));
  padding: 8px 10px; cursor: pointer; text-align: left; border-radius: 0; flex-wrap: wrap;
}
.ad-concept-group-head b { font-size: 13.5px; }
.ad-concept-group-head .muted { color: var(--ad-blue, var(--tx-7)); opacity: .86; }
.ad-concept-group-head .ar { color: var(--ad-blue, var(--tx-7)); font-size: 11px; }
.ad-concept-board-wrap { overflow: auto; border-top: 1px solid var(--ad-line, var(--line-e)); padding: 6px; }
.ad-concept-board {
  position: relative; margin: 0 auto; border-radius: 6px;
  background: radial-gradient(var(--ad-canvas-dot, var(--line-e)) .8px, transparent 1px) 0 0 / 16px 16px,
    var(--ad-canvas, var(--bg-inset));
}
.ad-concept-edges { position: absolute; inset: 0; pointer-events: none; color: var(--ad-dim, var(--tx-7)); overflow: visible; }
.ad-concept-edge path { stroke: var(--ad-blue, var(--info)); stroke-width: 1.3; }
.ad-concept-edge text { font-size: 10px; fill: var(--ad-dim, var(--tx-6)); paint-order: stroke; stroke: var(--ad-canvas, var(--bg-inset)); stroke-width: 3px; }
.ad-concept-node {
  position: absolute; display: flex; flex-direction: column; align-items: flex-start; justify-content: center; gap: 1px;
  border: 1px solid var(--ad-line, var(--line-c)); border-left: 4px solid var(--tone, #9c86e0);
  border-radius: 5px; background: var(--ad-paper, var(--bg-card)); color: var(--ad-ink, var(--tx-2));
  padding: 3px 8px; text-align: left; cursor: pointer; overflow: hidden; box-sizing: border-box;
  box-shadow: var(--ad-shadow-sm, none);
}
.ad-concept-node b { font-size: 12px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 100%; }
.ad-concept-node span { font-size: 10px; color: var(--ad-dim, var(--tx-8)); }
.ad-concept-node.color-role { --tone: #9c86e0; }
.ad-concept-node.color-party_place_thing { --tone: #45ab9d; }
.ad-concept-node.color-description { --tone: #c69148; }
.ad-concept-node.color-moment_interval { --tone: #5f93d3; }
.ad-concept-node.color-unknown { --tone: var(--ad-dim, var(--tx-10)); }
.ad-concept-node.on, .ad-concept-node:hover { outline: 2px solid var(--ad-accent, #c45120); outline-offset: 1px; }
.ad-concept-relations {
  margin-top: 12px; border: 1px solid var(--ad-line, var(--line-e)); border-radius: 9px;
  padding: 9px 12px; background: var(--ad-wash, var(--bg-inset));
}
.ad-concept-rel-row { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; padding: 4px 0; border-top: 1px dashed var(--ad-line, var(--line-a)); font-size: 12px; }
.ad-concept-rel-row:first-of-type { border-top: 0; }
.ov-arrow { color: var(--ad-blue, var(--info)); font-size: 11.5px; }
.ad-concept-drawer-mask { position: fixed; inset: 0; background: var(--mask, rgba(0, 0, 0, .35)); z-index: 920; display: flex; justify-content: flex-end; backdrop-filter: blur(2px); }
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
@media (max-width: 820px) {
  .ad-concept-board { margin: 0; }
  .ad-concept-drawer { width: 100vw; border-left: 0; padding: 14px; }
}
</style>
