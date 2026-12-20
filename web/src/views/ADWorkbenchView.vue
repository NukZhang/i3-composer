<script setup>
// 项目级整体 AD（Gitee #IL4HNO / #IL4IG5）：系统上下文 · AD。
//
// 与 BRD 总览同级挂在项目下（见 Sidebar 的导航模型，不新开顶层菜单）。
// 数据全部来自 GET /api/projects/{id}/ad-overview：单元结构 / 草稿 / 分阶段设计快照，
// 页面只按返回里的 PBC、依赖、概念、时序、检查展示；未登记就写「未登记 / 判不了」。
import { computed, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import ADSystemGraph from '../components/ADSystemGraph.vue';
import ADConceptGraph from '../components/ADConceptGraph.vue';
import ADSequenceDiagram from '../components/ADSequenceDiagram.vue';
import { S, refresh, currentProject, currentWorkspace } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import {
  checkSeverityText,
  overviewChecks,
  overviewConceptRelations,
  overviewConcepts,
  overviewGraph,
  overviewSequences,
  overviewSources,
  overviewSummary,
  sourceText,
} from '../adWorkbench.js';
import { overviewSequenceModel } from '../adSequence.js';

const proj = computed(() => currentProject());
const ws = computed(() => currentWorkspace());
const overview = ref(null);
const error = ref('');
const loading = ref(false);
const tab = ref('arch');
const seqKey = ref('');

const TABS = [
  { key: 'arch', label: 'PBC 架构' },
  { key: 'concept', label: '概念模型' },
  { key: 'sequence', label: '跨域时序' },
  { key: 'check', label: '设计检查' },
];

const title = computed(() => {
  const p = proj.value;
  if (!p) return '系统上下文 · AD';
  return '系统上下文 · AD · ' + (ws.value ? ws.value.name + ' / ' : '') + p.name;
});
const stats = computed(() => overviewSummary(overview.value));
const graph = computed(() => overviewGraph(overview.value));
const sources = computed(() => overviewSources(overview.value));
const checks = computed(() => overviewChecks(overview.value));
const concepts = computed(() => overviewConcepts(overview.value));
const relations = computed(() => overviewConceptRelations(overview.value));
const sequences = computed(() => overviewSequences(overview.value));
const diagnostics = computed(() => (overview.value && overview.value.diagnostics) || []);
const subscriptions = computed(() => (overview.value && overview.value.eventSubscriptions) || []);
const apiDeps = computed(() => graph.value.deps.filter((d) => d.kind !== 'event'));
const activeSeq = computed(() => {
  const list = sequences.value;
  if (!list.length) return null;
  return list.find((s) => s.key === seqKey.value) || list[0];
});
const activeSeqModel = computed(() => (activeSeq.value ? overviewSequenceModel(activeSeq.value) : null));
const blockingChecks = computed(() => checks.value.filter((c) => c.severity === 'block'));

async function load() {
  if (!S.projId) {
    overview.value = null;
    error.value = '';
    return;
  }
  loading.value = true;
  try {
    const out = await api.adOverview(S.projId);
    overview.value = out && out.overview ? out.overview : out;
    error.value = '';
  } catch (e) {
    overview.value = null;
    error.value = e.message;
  } finally {
    loading.value = false;
  }
}

watch(() => [S.projId, S.tick], () => { load(); }, { immediate: true });
watch(sequences, (list) => {
  if (!list.length) {
    seqKey.value = '';
    return;
  }
  if (!list.some((s) => s.key === seqKey.value)) seqKey.value = list[0].key;
}, { immediate: true });

// 下钻到 PBC 的单元 AD：先压入当前整体 AD 的 URL 快照，浏览器后退可回到原视图；
// 再设置当前项目/单元并进入方案 · AD（默认 PBC AD 视图）。
function enterPBC(card) {
  if (!card || !card.unit) return;
  if (typeof window !== 'undefined' && window.history) {
    window.history.pushState(window.history.state, '', window.location.href);
  }
  S.pbcId = card.unit;
  const u = S.units.find((x) => x.id === card.unit);
  if (u && u.proj) {
    S.projId = u.proj;
    const p = S.projects.find((x) => x.id === u.proj);
    S.wsId = (p && p.ws) || '';
  }
  S.editArt = 'ad';
  S.planTab = 'edit';
  S.view = 'plan';
  refresh();
}

function kindLabel(kind) {
  return { api: '接口调用', event: '事件流向', depends_on: '声明依赖' }[kind] || kind || '依赖';
}
</script>

<template>
  <PageHeader :title="title" :sub="stats.text + (proj ? ' · 汇总项目内 PBC 的结构化 AD、契约与设计检查' : '')">
    <button class="btn small" data-testid="ad-overview-back-projects" @click="S.view = 'projects'"><span v-html="icon('box', 12)" /> 返回项目</button>
    <button class="btn small" :disabled="loading" @click="load"><span v-html="icon('refresh', 12)" /> 刷新</button>
  </PageHeader>

  <div class="card ad-overview" data-testid="ad-overview">
    <div class="ch">
      <span v-html="icon('layers')" />
      <h3>系统上下文 · AD</h3>
      <span class="spacer" />
      <span v-for="s in sources" :key="'src-' + (s.unit || s.version)" class="tag t-gray" :title="s.reason || ''" data-testid="ad-overview-source">
        {{ s.unitName || s.unit || '系统' }} · {{ sourceText(s.source) }} · {{ s.version || '—' }}
      </span>
    </div>

    <div v-if="error" class="small ov-warn" data-testid="ad-overview-error">
      判不了：{{ error }}
    </div>
    <div v-else-if="!overview" class="small muted" data-testid="ad-overview-loading">
      {{ loading ? '正在读取项目 AD…' : '还没有选中项目' }}
    </div>
    <template v-else>
      <div v-if="!overview.available" class="ov-empty" data-testid="ad-overview-empty">
        <b>判不了 / 未登记</b>
        <div class="small muted">{{ overview.reason || '这个项目还没有可汇总的结构化 AD 契约' }}</div>
        <div class="small muted">先在单元的「方案 · AD」里确认一版结构化契约，或完成一次分阶段设计运行。</div>
      </div>
      <template v-else>
        <div class="small muted ov-stats" data-testid="ad-overview-summary">{{ stats.text }}</div>

        <nav class="ov-tabs" role="tablist">
          <button
            v-for="t in TABS"
            :key="t.key"
            type="button"
            class="ov-tab"
            :class="{ on: tab === t.key }"
            role="tab"
            :data-testid="'ad-overview-tab-' + t.key"
            @click="tab = t.key"
          >{{ t.label }}<small v-if="t.key === 'check'"> {{ checks.length }}</small></button>
        </nav>

        <!-- 系统上下文：首屏是可缩放系统关系图；入口接口明细与依赖明细在展开/选择后查看 -->
        <section v-if="tab === 'arch'" class="ov-sec" data-testid="ad-overview-arch">
          <ADSystemGraph
            :graph="graph"
            :endpoints="overview.endpoints || []"
            @enter-pbc="enterPBC"
          />

          <div v-if="diagnostics.length" class="ov-zone ov-diag" data-testid="ad-overview-diagnostics">
            <div class="ov-zone-h">跨单元解析诊断（{{ diagnostics.length }}）</div>
            <div v-for="(d, i) in diagnostics" :key="'diag-' + i" class="ov-dep" data-testid="ad-overview-diagnostic" :data-code="d.code">
              <span class="tag t-warn" style="font-size: 9px">{{ d.code }}</span>
              <span class="small" style="flex: 1">{{ d.text }}</span>
              <span v-if="d.topic" class="mono small muted">{{ d.topic }}</span>
            </div>
          </div>

          <div class="ov-zone" style="margin-top: 8px" data-testid="ad-overview-dependencies">
            <div class="ov-zone-h">PBC 之间的关系（有向 · 调用方 → 提供方）</div>
            <div v-for="(d, i) in apiDeps" :key="'dep-' + i" class="ov-dep" data-testid="ad-overview-dependency" :data-kind="d.kind" :data-from="d.fromKey" :data-to="d.toKey">
              <span class="tag t-gray" style="font-size: 9px">{{ kindLabel(d.kind) }}</span>
              <b class="small">{{ d.fromName }}</b>
              <span class="ov-arrow">→</span>
              <b class="small">{{ d.toName }}</b>
              <span class="mono small muted">{{ d.label }}</span>
            </div>
            <div v-if="!apiDeps.length" class="small muted">
              尚未登记 PBC 间调用依赖（东西向接口或 dependsOn）——判不了
            </div>
          </div>

          <div class="ov-zone" style="margin-top: 8px" data-testid="ad-overview-event-flows">
            <div class="ov-zone-h">跨域事件流向（{{ graph.flows.length }} 条有向事件流）</div>
            <div v-for="(f, i) in graph.flows" :key="'flow-' + i" class="ov-dep" data-testid="ad-overview-dependency" :data-kind="'event'" :data-from="f.producerKey" :data-to="f.consumerKey" :data-event-flow="'1'">
              <span class="tag t-warn" style="font-size: 9px">事件流向</span>
              <b class="small">{{ f.producerName }}</b>
              <span class="ov-arrow">→</span>
              <b class="small">{{ f.consumerName }}</b>
              <span class="mono small muted">{{ f.topic }}</span>
              <span v-if="f.version" class="tag t-gray" style="font-size: 9px">v{{ f.version }}</span>
            </div>
            <div v-if="!graph.flows.length" class="small muted">尚未登记跨 PBC 事件订阅（判不了）</div>
            <details v-if="subscriptions.length" class="ov-sub-details" data-testid="ad-overview-subscriptions">
              <summary class="small muted">订阅依赖（{{ subscriptions.length }}：消费者 ← 生产者）</summary>
              <div v-for="(s, i) in subscriptions" :key="'sub-' + i" class="ov-dep" data-testid="ad-overview-subscription" :data-topic="s.topic">
                <span class="tag t-gray" style="font-size: 9px">订阅依赖</span>
                <b class="small">{{ s.consumerName || s.consumerKey || '未解析消费方' }}</b>
                <span class="ov-arrow">←</span>
                <b class="small">{{ s.producerName || '未解析生产者' }}</b>
                <span class="mono small muted">{{ s.topic }}</span>
                <span v-if="!s.resolved" class="tag t-warn" style="font-size: 9px">{{ s.diagnostic || '未解析' }}</span>
              </div>
            </details>
          </div>
        </section>

        <!-- 顶层概念模型：可点选关系图 -->
        <section v-else-if="tab === 'concept'" class="ov-sec" data-testid="ad-overview-concept">
          <ADConceptGraph :concepts="concepts" :relations="relations" />
        </section>

        <!-- 跨域业务时序 -->
        <section v-else-if="tab === 'sequence'" class="ov-sec" data-testid="ad-overview-sequence">
          <div v-if="!sequences.length" class="small muted" data-testid="ad-overview-sequence-empty">
            未登记跨域系统时序（判不了）
          </div>
          <template v-else>
            <div class="row wrap" style="gap: 6px; margin-bottom: 6px">
              <button
                v-for="s in sequences"
                :key="'seq-btn-' + s.key"
                type="button"
                class="btn small"
                :class="{ primary: activeSeq && activeSeq.key === s.key }"
                data-testid="ad-overview-sequence-tab"
                @click="seqKey = s.key"
              >{{ s.name || s.id }}</button>
            </div>
            <div v-if="activeSeq" class="ov-zone" data-testid="ad-overview-sequence-body">
              <div class="ov-zone-h">
                {{ activeSeq.name || activeSeq.id }} · {{ activeSeq.unitName || activeSeq.unit || '系统' }}
                · {{ (activeSeq.messages || []).length }} 条消息
              </div>
              <ADSequenceDiagram :model="activeSeqModel" />
            </div>
          </template>
        </section>

        <!-- 设计检查 -->
        <section v-else-if="tab === 'check'" class="ov-sec" data-testid="ad-overview-check">
          <div class="small muted" style="margin-bottom: 6px">
            检查归属、必填项、索引字段、契约结构、订阅对应事件与未登记块；缺失项如实列出。
            <span v-if="blockingChecks.length" class="tag t-err" style="margin-left: 6px">{{ blockingChecks.length }} 项阻断</span>
          </div>
          <div v-if="!checks.length" class="small muted" data-testid="ad-overview-check-empty">
            没有发现设计缺口（服务端校验与覆盖报告均为空）
          </div>
          <div v-for="(c, i) in checks" :key="'chk-' + i" class="ov-check" data-testid="ad-overview-check-item">
            <span class="tag" :class="c.severity === 'block' ? 't-err' : c.severity === 'confirm' ? 't-warn' : 't-gray'" style="font-size: 9px">
              {{ checkSeverityText(c.severity) }}
            </span>
            <span class="mono small">{{ c.code }}</span>
            <span class="small" style="flex: 1">{{ c.text }}</span>
            <span class="small muted">{{ c.unitName || c.unit || '系统' }} {{ c.path || '' }}</span>
          </div>
        </section>
      </template>
    </template>
  </div>
</template>

<style scoped>
.ad-overview { min-width: 0; }
.ov-stats { margin-bottom: 6px; }
.ov-warn {
  border: 1px solid var(--line-warn2);
  background: var(--bg-warn-soft2);
  border-radius: 8px;
  padding: 7px 10px;
  color: var(--warn-2);
}
.ov-empty {
  border: 1px dashed var(--line-c);
  border-radius: 8px;
  padding: 14px;
  background: var(--bg-inset);
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.ov-tabs {
  display: flex;
  flex-wrap: wrap;
  gap: 3px;
  padding: 3px;
  border-radius: 8px;
  background: var(--bg-chip);
  border: 1px solid var(--line-a);
  margin-bottom: 8px;
}
.ov-tab {
  border: 0;
  background: transparent;
  color: var(--tx-7);
  font-size: 11.5px;
  padding: 4px 9px;
  border-radius: 6px;
  cursor: pointer;
}
.ov-tab.on {
  background: var(--bg-el);
  color: var(--tx-1);
  font-weight: 600;
}
.ov-sec { min-width: 0; }
.ov-zone {
  border: 1px solid var(--line-e);
  border-radius: 8px;
  padding: 9px 10px;
  background: var(--bg-inset);
  min-width: 0;
}
.ov-diag { margin-top: 8px; }
.ov-zone-h {
  font-size: 11px;
  color: var(--tx-6);
  margin-bottom: 5px;
  font-weight: 600;
}
.ov-dep, .ov-check {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  padding: 3px 0;
  border-top: 1px dashed var(--line-a);
  min-width: 0;
}
.ov-dep:first-child { border-top: 0; }
.ov-arrow { color: var(--blue, var(--info)); font-size: 11.5px; }
.ov-sub-details { margin-top: 6px; }
.ov-sub-details summary { cursor: pointer; }
.ov-check { align-items: baseline; }
@media (max-width: 820px) {
  .ad-overview { padding: 8px; }
  .ov-zone { padding: 7px; }
}
</style>
