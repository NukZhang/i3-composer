<script setup>
// 项目级整体 AD（Gitee #IL4HNO）：系统上下文 · AD。
//
// 与 BRD 总览同级挂在项目下（见 Sidebar 的导航模型，不新开顶层菜单）。
// 数据全部来自 GET /api/projects/{id}/ad-overview：单元结构 / 草稿 / 分阶段设计快照，
// 页面只按返回里的 PBC、依赖、概念、时序、检查展示；未登记就写「未登记 / 判不了」。
import { computed, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import { S, refresh, currentProject, currentWorkspace } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { conceptColorText } from '../adDesign.js';
import {
  checkSeverityText,
  listOf,
  overviewChecks,
  overviewConceptRelations,
  overviewConcepts,
  overviewGraph,
  overviewSequences,
  overviewSources,
  overviewSummary,
  sourceText,
} from '../adWorkbench.js';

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
const activeSeq = computed(() => {
  const list = sequences.value;
  if (!list.length) return null;
  return list.find((s) => s.key === seqKey.value) || list[0];
});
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

// 下钻到 PBC 的单元 AD：设置当前项目/单元并进入方案 · AD（默认 PBC AD 视图）。
function enterPBC(card) {
  if (!card || !card.unit) return;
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
  return { api: '接口调用', event: '事件', depends_on: '声明依赖' }[kind] || kind || '依赖';
}

function seqName(seq, id) {
  return (seq && seq.names && seq.names[id]) || id || '—';
}
</script>

<template>
  <PageHeader :title="title" :sub="stats.text + (proj ? ' · 汇总项目内 PBC 的结构化 AD、契约与设计检查' : '')">
    <button class="btn small" @click="S.view = 'projects'"><span v-html="icon('box', 12)" /> 返回项目</button>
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

        <!-- 系统上下文：端 / 外部系统 → PBC → 服务与资源 → PBC 间依赖 -->
        <section v-if="tab === 'arch'" class="ov-sec" data-testid="ad-overview-arch">
          <div class="ov-zone" data-testid="ad-overview-endpoints">
            <div class="ov-zone-h">端 / 外部系统（PBC 边界外）</div>
            <div class="ov-ends">
              <span v-for="ep in overview.endpoints || []" :key="'ep-' + ep" class="ov-end">{{ ep }}</span>
              <span v-if="!(overview.endpoints || []).length" class="small muted">尚未登记端或外部系统</span>
            </div>
            <div class="ov-entry-list">
              <div v-for="(e, i) in graph.entryEdges" :key="'entry-' + i" class="ov-entry" data-testid="ad-overview-entry-edge">
                <span class="ov-end small" :class="{ 'ov-end-unregistered': e.unregisteredConsumer }">{{ e.endpoint }}</span>
                <span v-if="e.unregisteredConsumer" class="tag t-warn" style="font-size: 9px">未登记消费方</span>
                <span class="ov-arrow">→</span>
                <b class="small">{{ e.providerName }}</b>
                <span class="mono small muted">{{ e.method }} {{ e.path }}</span>
              </div>
              <div v-if="!graph.entryEdges.length" class="small muted">未登记入口关系（南北向接口的消费方）</div>
            </div>
          </div>

          <div class="ov-pbc-grid" data-testid="ad-overview-pbcs">
            <article
              v-for="p in graph.pbcs"
              :key="'pbc-' + p.key"
              class="ov-pbc"
              data-testid="ad-overview-pbc"
              :data-pbc-key="p.key"
              :data-unit="p.unit || ''"
            >
              <div class="row wrap" style="gap: 6px">
                <b>{{ p.name || p.id || '未命名 PBC' }}</b>
                <span class="tag t-gray" style="font-size: 9px">{{ sourceText(p.source) }}</span>
                <span class="tag" :class="p.authorized ? 't-ok' : p.confirmed ? 't-info' : 't-warn'" style="font-size: 9px">
                  {{ p.authorized ? '已授权' : p.confirmed ? '已确认未授权' : '草稿' }}
                </span>
              </div>
              <div class="small muted" style="margin-top: 3px">{{ p.responsibility || '未登记职责' }}</div>
              <div class="ov-unit-line small muted">
                单元 {{ p.unitName || p.unit || '未绑定' }} · {{ p.version || '—' }}
              </div>
              <div class="ov-svc-list">
                <span v-for="c in p.components || []" :key="'svc-' + (c.id || c.name)" class="ov-svc">
                  ◇ {{ c.name || c.id }}
                </span>
                <span v-if="!(p.components || []).length" class="small muted">未登记服务组件</span>
              </div>
              <div class="ov-res-list">
                <span v-for="d in p.datastores || []" :key="'ds-' + (d.id || d.name)" class="ov-res">▱ {{ d.name || d.id }}</span>
                <span v-for="m in p.middleware || []" :key="'mw-' + (m.id || m.name)" class="ov-res">⇢ {{ m.name || m.id }}</span>
                <span v-if="!(p.datastores || []).length && !(p.middleware || []).length" class="small muted">未登记数据与中间件</span>
              </div>
              <div class="small muted" style="margin-top: 4px">
                聚合 {{ p.aggregateCount || 0 }} · 表 {{ p.tableCount || 0 }} · 接口 {{ p.apiCount || 0 }} · 事件 {{ p.eventCount || 0 }}
              </div>
              <button
                type="button"
                class="btn small"
                style="margin-top: 6px"
                :disabled="!p.unit"
                :title="p.unit ? '打开该 PB C 的 PBC AD' : '没有对应交付单元，无法下钻'"
                data-testid="ad-overview-enter-pbc"
                @click="enterPBC(p)"
              >进入 PBC AD ↘</button>
              <div v-if="!p.unit" class="small muted">没有对应交付单元（判不了下钻目标）</div>
            </article>
            <div v-if="!graph.pbcs.length" class="small muted">未登记任何 PBC（判不了）</div>
          </div>

          <div class="ov-zone" style="margin-top: 8px" data-testid="ad-overview-dependencies">
            <div class="ov-zone-h">PBC 之间的关系（有向依赖）</div>
            <div v-for="(d, i) in graph.deps" :key="'dep-' + i" class="ov-dep" data-testid="ad-overview-dependency" :data-kind="d.kind">
              <span class="tag t-gray" style="font-size: 9px">{{ kindLabel(d.kind) }}</span>
              <b class="small">{{ d.fromName }}</b>
              <span class="ov-arrow">→</span>
              <b class="small">{{ d.toName }}</b>
              <span class="mono small muted">{{ d.label }}</span>
            </div>
            <div v-if="!graph.deps.length" class="small muted">
              尚未登记 PBC 间依赖（东西向接口、跨 PBC 事件或 dependsOn）——判不了
            </div>
          </div>

          <div class="ov-zone" style="margin-top: 8px" data-testid="ad-overview-event-flows">
            <div class="ov-zone-h">跨域事件流向（{{ graph.flows.length }}）</div>
            <div v-for="(f, i) in graph.flows" :key="'flow-' + i" class="ov-dep">
              <span class="tag t-warn" style="font-size: 9px">事件</span>
              <b class="small">{{ f.producerName }}</b>
              <span class="ov-arrow">→</span>
              <b class="small">{{ f.consumerName }}</b>
              <span class="mono small muted">{{ f.topic }}</span>
            </div>
            <div v-if="!graph.flows.length" class="small muted">尚未登记跨 PBC 事件订阅（判不了）</div>
          </div>
        </section>

        <!-- 顶层概念模型 -->
        <section v-else-if="tab === 'concept'" class="ov-sec" data-testid="ad-overview-concept">
          <div class="ov-zone">
            <div class="ov-zone-h">领域概念（{{ concepts.length }}）</div>
            <div class="ov-concept-grid">
              <div v-for="c in concepts" :key="'con-' + c.key" class="ov-concept" data-testid="ad-overview-concept-item">
                <b class="small">{{ c.name || c.id }}</b>
                <span class="tag" :class="c.color ? 't-info' : 't-gray'" style="font-size: 9px">{{ conceptColorText(c.color) }}</span>
                <span class="small muted">{{ c.definition || '未登记定义' }}</span>
                <span class="small muted">{{ c.unitName || c.unit || '系统' }}</span>
              </div>
              <div v-if="!concepts.length" class="small muted">这一版没有登记概念（判不了）</div>
            </div>
          </div>
          <div class="ov-zone" style="margin-top: 8px" data-testid="ad-overview-concept-relations">
            <div class="ov-zone-h">概念关系（{{ relations.length }}）</div>
            <div v-for="r in relations" :key="'rel-' + (r.id || r.fromKey + r.toKey)" class="ov-dep">
              <b class="small">{{ r.fromName || r.fromKey }}</b>
              <span class="ov-arrow">—{{ r.kind || '关系' }}→</span>
              <b class="small">{{ r.toName || r.toKey }}</b>
              <span class="small muted">{{ r.unit || '系统' }}</span>
            </div>
            <div v-if="!relations.length" class="small muted">未登记概念关系（判不了）</div>
          </div>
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
                @click="seqKey = s.key"
              >{{ s.name || s.id }}</button>
            </div>
            <div v-if="activeSeq" class="ov-zone" data-testid="ad-overview-sequence-body">
              <div class="ov-zone-h">
                {{ activeSeq.name || activeSeq.id }} · {{ activeSeq.unitName || activeSeq.unit || '系统' }}
                · {{ (activeSeq.messages || []).length }} 条消息
              </div>
              <div v-for="(m, i) in activeSeq.messages || []" :key="'msg-' + (m.id || i)" class="ov-seq-row">
                <span class="mono small muted">{{ i + 1 }}</span>
                <b class="small">{{ seqName(activeSeq, m.from) }}</b>
                <span class="ov-arrow">{{ m.kind === 'async' ? '⇠⇢ 异步' : '→ 同步' }}</span>
                <b class="small">{{ seqName(activeSeq, m.to) }}</b>
                <span class="mono small muted">{{ m.ref || '未登记契约引用' }}</span>
                <span v-if="m.branch" class="tag t-gray" style="font-size: 9px">{{ m.branch }}</span>
              </div>
              <div v-if="!(activeSeq.messages || []).length" class="small muted">这条时序没有消息（判不了）</div>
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
.ov-zone-h {
  font-size: 11px;
  color: var(--tx-6);
  margin-bottom: 5px;
  font-weight: 600;
}
.ov-ends { display: flex; flex-wrap: wrap; gap: 6px; margin-bottom: 6px; }
.ov-end {
  border: 1px dashed var(--line-c);
  border-radius: 6px;
  padding: 3px 8px;
  background: var(--bg-card);
  font-size: 11.5px;
}
.ov-end-unregistered { border-style: dotted; color: var(--warn-2); }
.ov-entry-list { display: flex; flex-direction: column; gap: 3px; }
.ov-entry, .ov-dep, .ov-seq-row, .ov-check {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  padding: 3px 0;
  border-top: 1px dashed var(--line-a);
  min-width: 0;
}
.ov-entry:first-child, .ov-dep:first-child { border-top: 0; }
.ov-arrow { color: var(--blue, var(--info)); font-size: 11.5px; }
.ov-pbc-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(260px, 1fr));
  gap: 8px;
  margin-top: 8px;
}
.ov-pbc {
  border: 1px solid var(--line-c);
  border-top: 3px solid var(--accent, #c45120);
  border-radius: 8px;
  padding: 9px 10px;
  background: var(--bg-card);
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.ov-unit-line { margin-top: 2px; }
.ov-svc-list, .ov-res-list { display: flex; flex-wrap: wrap; gap: 4px; margin-top: 5px; }
.ov-svc {
  font-size: 11px;
  padding: 2px 6px;
  border-radius: 5px;
  border: 1px solid var(--line-e);
  background: var(--bg-inset);
}
.ov-res {
  font-size: 11px;
  padding: 2px 6px;
  border-radius: 5px;
  background: var(--bg-ok-soft3, var(--bg-inset));
  color: var(--tx-4);
}
.ov-concept-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: 6px;
}
.ov-concept {
  border: 1px solid var(--line-e);
  border-radius: 6px;
  padding: 6px 8px;
  display: flex;
  flex-direction: column;
  gap: 3px;
  background: var(--bg-card);
  min-width: 0;
}
.ov-check { align-items: baseline; }
</style>
