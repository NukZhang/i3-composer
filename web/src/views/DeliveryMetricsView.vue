<script setup>
// DeliveryMetricsView —— 交付指标（含版本视图，Gitee #IL2RJH）。
//
// 这一页回答两件事，同一个入口：
//   1. 交付过程的可核对记录（项目创建、输入、Backlog、执行、人工验证）；
//   2. 每个版本（1.0 / 2.0 / 3.0）的范围与进度，以及按版本筛选后的交付节奏。
//
// 约定：
//   - 版本数据只来自 GET /api/versions，写入只走显式的「同步版本数据」——
//     不做后台轮询，也不在页面里推算里程碑；
//   - 同步失败把服务端原文照搬显示，不吞成「暂无数据」；
//   - 缺证据写「判不了」：没同步、里程碑没读完、issue 没挂里程碑，三种说法分开；
//   - 不新增一级菜单：版本视图就在这一页里作为一个分区。
import { computed, nextTick, onUnmounted, ref, shallowRef, watch } from 'vue';
import { api } from '../api.js';
import PageHeader from '../components/PageHeader.vue';
import { S, unitsOfProject } from '../store.js';
import {
  filterStateText,
  sampleVersionText,
  syncStateText,
  versionCount,
  versionProgress,
  versionFilterOptions,
  SYNC_NOTE,
} from '../versionView.js';

const projectId = ref('');
const view = shallowRef(null);
const loading = ref(false);
const error = ref('');
const selectedSamples = ref('');
const samplePanel = ref(null);
let activeRead = null;

// 版本视图与交付指标各自一次读取：版本读失败不影响过程指标的显示。
const versionVersion = ref(''); // 筛选的版本（空 = 全部）
const versions = shallowRef(null);
const versionsLoading = ref(false);
const versionsError = ref('');
const syncing = ref(false);
const syncError = ref('');
let activeVersionsRead = null;

const versionSource = computed(() => syncStateText(versions.value));
const versionRows = computed(() => (versions.value?.versions || []).map(version => ({
  ...version, counts: versionCount(version), progress: versionProgress(version),
})));
const versionOptions = computed(() => versionFilterOptions(versions.value));
const unclassified = computed(() => versions.value?.unclassified || []);
const filterNote = computed(() => filterStateText(versionVersion.value, view.value?.version));
const canSync = computed(() => !!versions.value?.repo);

async function refreshVersions() {
  activeVersionsRead?.abort();
  const read = new AbortController();
  activeVersionsRead = read;
  versionsLoading.value = true;
  versionsError.value = '';
  try {
    const result = await api.versions(projectId.value, read.signal);
    if (activeVersionsRead !== read) return;
    if (!result || typeof result !== 'object') throw new Error('接口未返回版本数据。');
    versions.value = result;
    // 已选的版本若不在新数据里（换了项目），回落为全部：筛选条件不能指向不存在的版本。
    if (versionVersion.value && !(result.versions || []).some(v => v.label === versionVersion.value)) {
      versionVersion.value = '';
    }
  } catch (e) {
    if (activeVersionsRead === read) versionsError.value = e.message;
  } finally {
    if (activeVersionsRead === read) {
      activeVersionsRead = null;
      versionsLoading.value = false;
    }
  }
}

async function refreshMetrics() {
  activeRead?.abort();
  const read = new AbortController();
  activeRead = read;
  loading.value = true;
  error.value = '';
  try {
    const result = await api.deliveryMetrics(projectId.value, read.signal, versionVersion.value);
    if (activeRead !== read) return;
    if (!result || typeof result !== 'object') throw new Error('接口未返回交付指标。');
    view.value = result;
  } catch (e) {
    if (activeRead === read) error.value = e.message;
  } finally {
    if (activeRead === read) {
      activeRead = null;
      loading.value = false;
    }
  }
}

async function refreshAll() {
  await Promise.all([refreshVersions(), refreshMetrics()]);
}

// 同步是人的显式动作：成功后才刷新两边的读取（版本与按版本筛选的指标）。
async function syncVersions() {
  if (syncing.value || !canSync.value) return;
  syncing.value = true;
  syncError.value = '';
  try {
    await api.syncVersions(projectId.value);
    await refreshAll();
  } catch (e) {
    // 真实错误原文：token 缺失 / 无权限 / 网络，读的人据此判断，不改成「同步失败」了事。
    syncError.value = e.message;
  } finally {
    syncing.value = false;
  }
}

watch(projectId, () => {
  view.value = null;
  versions.value = null;
  versionVersion.value = '';
  selectedSamples.value = '';
  syncError.value = '';
  versionsError.value = '';
  refreshAll();
}, { immediate: true, flush: 'sync' });
watch(versionVersion, () => {
  selectedSamples.value = '';
  refreshMetrics();
}, { flush: 'sync' });
watch(() => S.projects, projects => {
  if (projectId.value && !projects.some(project => project.id === projectId.value)) projectId.value = '';
});
onUnmounted(() => {
  activeRead?.abort();
  activeRead = null;
  activeVersionsRead?.abort();
  activeVersionsRead = null;
});

function isCount(value) {
  return Number.isSafeInteger(value) && value >= 0;
}

function count(value) {
  return isCount(value) ? value : '判不了';
}

function ratio(part, total) {
  return isCount(part) && isCount(total) && total > 0 ? `${part} / ${total}` : '判不了';
}

function duration(ms) {
  if (!Number.isFinite(ms) || ms < 0) return '判不了';
  if (ms === 0) return '同秒记录';
  return ms < 1000 ? `${Math.round(ms)} 毫秒` : `${Number((ms / 1000).toFixed(1))} 秒`;
}

function average(timing) {
  return timing.count > 0 ? duration(timing.averageMs) : '判不了';
}

const metrics = computed(() => {
  if (!view.value) return [];
  const { projectCreated = {}, inputs = {}, generation = {}, confirmations = {}, automatic = {}, manual = {} } = view.value;
  return [
    { id: 'projects', label: '项目创建', value: count(projectCreated.count), samples: projectCreated.samples },
    { id: 'inputs', label: '输入就绪', value: ratio(inputs.ready, inputs.total), total: inputs.total,
      caption: '已就绪输入 / 输入总数', samples: inputs.samples },
    { id: 'generation', label: 'Backlog 生成', value: ratio(generation.passed, generation.total), total: generation.total,
      caption: '通过 / 生成总数', timing: generation.duration ?? {}, samples: generation.samples },
    { id: 'confirmations', label: 'Backlog 确认', value: count(confirmations.count), samples: confirmations.samples },
    { id: 'automatic', label: '自动执行', value: ratio(automatic.passed, automatic.total), total: automatic.total,
      caption: '账本历史记录中通过 / 执行总数', timing: automatic.duration ?? {}, samples: automatic.samples },
    { id: 'manual', label: '人工验证', value: ratio(manual.completed, manual.total), total: manual.total,
      caption: '已完成 / 需人工验证', passed: count(manual.passed), samples: manual.samples },
  ];
});

const kindNames = { generation: 'Backlog 生成', 'backlog-generation': 'Backlog 生成', automatic: '自动执行', execution: '自动执行', 'code-execution': '自动执行' };
const failures = computed(() => (view.value?.failures ?? []).map(bucket => ({
  ...bucket, id: 'failure:' + bucket.kind + ':' + bucket.stage,
  kindName: kindNames[bucket.kind] || bucket.kind,
})));
const evidence = computed(() => [...metrics.value, ...failures.value].find(item => item.id === selectedSamples.value));
const sampleRows = computed(() => evidence.value?.samples ?? []);
const showSampleTiming = computed(() => !!evidence.value?.timing || sampleRows.value.some(row => row.elapsedMs != null));
const projectsById = computed(() => new Map(S.projects.map(project => [project.id, project])));

async function openSamples(id) {
  if (selectedSamples.value === id) {
    selectedSamples.value = '';
    return;
  }
  selectedSamples.value = id;
  await nextTick();
  samplePanel.value?.focus();
}

function openProject(project) {
  S.projId = project.id;
  S.wsId = project.ws || '';
  S.pbcId = unitsOfProject(project.id)[0]?.id || '';
  S.view = 'projects';
}

function evidenceHref(sample) {
  const value = sample.href || (evidence.value?.id === 'projects' && sample.projectId
    ? '/api/projects/' + encodeURIComponent(sample.projectId) + '/overview' : '');
  if (!value) return '';
  try {
    const url = new URL(value, window.location.href);
    return url.origin === window.location.origin && url.protocol === window.location.protocol ? value : '';
  } catch {
    return '';
  }
}

const statusNames = {
  created: '已创建', ready: '已就绪', generated: '已生成', confirmed: '已确认', passed: '通过',
  failed: '失败', queued: '排队中', running: '执行中', pending: '待处理', completed: '已完成', clarification: '待澄清',
  'reviewed-passed': '人工通过', 'reviewed-failed': '人工未通过', unknown: '判不了', incomplete: '未完成', empty: '未生成 Story',
};

function sampleStatus(sample) {
  if (sample.status === 'pending' && evidence.value?.id === 'manual') return '待人工验证';
  if (sample.status) return statusNames[sample.status] || sample.status;
  if (typeof sample.ready === 'boolean') return sample.ready ? '已就绪' : '未就绪';
  return '—';
}
</script>

<template>
  <PageHeader title="交付指标" sub="项目创建取自项目账本，交付阶段按当前登记的 PBC 汇总；版本分区来自人工触发的里程碑同步。" />
  <div class="card row wrap metrics-toolbar">
    <label for="delivery-metrics-project">项目</label>
    <select id="delivery-metrics-project" v-model="projectId">
      <option value="">全部项目</option>
      <option v-for="project in S.projects" :key="project.id" :value="project.id">{{ project.name }}</option>
    </select>
    <label for="delivery-metrics-version">版本</label>
    <select id="delivery-metrics-version" v-model="versionVersion" data-testid="delivery-version-filter">
      <option value="">全部版本</option>
      <option v-for="option in versionOptions" :key="option.value" :value="option.value">{{ option.label }}</option>
    </select>
    <button type="button" class="btn small" @click="refreshAll">刷新指标</button>
    <span v-if="loading || versionsLoading" class="small muted" role="status">正在读取…</span>
  </div>
  <p class="small muted version-filter-note" data-testid="delivery-version-note">{{ filterNote }}</p>

  <section class="card metric-section version-section" aria-labelledby="delivery-versions-heading">
    <div class="row wrap version-head">
      <h2 id="delivery-versions-heading">版本</h2>
      <button type="button" class="btn small" :disabled="syncing || !canSync" data-testid="versions-sync"
        @click="syncVersions">{{ syncing ? '正在同步…' : '同步版本数据' }}</button>
    </div>
    <p class="small muted" data-testid="versions-source">
      <strong>{{ versionSource.text }}</strong>
      <template v-if="versionSource.detail"> · {{ versionSource.detail }}</template>
    </p>
    <p v-if="!canSync" class="small muted">
      还没有可用仓库绑定，所以这里显示「未接入同步」：版本数据只能来自仓库里程碑，
      页面不会用本地状态推一份出来。
    </p>
    <p v-if="versionsError" class="small t-err" role="alert">读取版本数据失败。{{ versionsError }}</p>
    <p v-if="syncError" class="small t-err" role="alert" data-testid="versions-sync-error">
      同步失败。{{ syncError }}
      <template v-if="versions && versions.synced"> 下方为上次成功读取的结果。</template>
    </p>

    <div v-if="versionRows.length" class="version-grid">
      <article v-for="version in versionRows" :key="version.label" class="card version-card"
        :aria-label="'版本 ' + version.label" :data-testid="'version-card-' + version.label">
        <header class="row wrap version-card-head">
          <h3>{{ version.label }}</h3>
          <span v-if="version.state === 'closed'" class="small muted">里程碑已关闭</span>
          <span v-if="version.dueOn" class="small muted">截止 {{ version.dueOn }}</span>
          <span v-if="version.more" class="small muted">还有未读页 · 计数是下限</span>
        </header>
        <p v-if="!version.counts.known" class="small t-warn" role="note">判不了：{{ version.counts.reason }}</p>
        <template v-else>
          <p v-if="version.description" class="small muted version-desc">{{ version.description }}</p>
          <dl class="version-counts">
            <template v-for="cell in version.counts.cells" :key="cell.id">
              <dt>{{ cell.label }}</dt>
              <dd :aria-label="version.label + cell.label">{{ cell.value }}</dd>
            </template>
          </dl>
          <p class="small muted">完成度 <output :aria-label="version.label + '完成度'">{{ version.progress }}</output></p>
        </template>
        <p v-if="version.issues && version.issues.length" class="small muted version-blockers">
          阻塞项：
          <span v-for="issue in version.issues.filter(i => i.blocked)" :key="issue.number">
            <a v-if="issue.url" :href="issue.url" target="_blank" rel="noopener noreferrer">#{{ issue.number }}</a>
            <span v-else>#{{ issue.number }}</span>
            {{ issue.title }}<template v-if="issue.blockReason">（{{ issue.blockReason }}）</template>；
          </span>
        </p>
      </article>
    </div>
    <p v-if="versions && !versions.versions?.length" class="small muted">没有可展示的版本。</p>

    <p v-if="unclassified.length" class="small muted" data-testid="versions-unclassified">
      标题不归入 1.0/2.0/3.0 的里程碑（按原文列出，不硬归版本）：
      <span v-for="m in unclassified" :key="m.label">{{ m.label }}（{{ m.total }} 条）；</span>
    </p>
    <p v-if="versions && versions.unassigned" class="small muted">
      还有 {{ versions.unassigned }} 条未关闭的 issue 没打里程碑：它们不属于任何一版，等团队定了再同步。
    </p>
    <p class="small muted">{{ SYNC_NOTE }}</p>
  </section>

  <p v-if="error" class="card small t-err" role="alert">
    读取交付指标失败。{{ error }}<template v-if="view"> 下方为上次读取结果。</template>
  </p>

  <template v-if="view">
    <div class="metrics-grid">
      <section v-for="metric in metrics" :key="metric.id" class="card metric-card" :aria-label="metric.label">
        <h2>{{ metric.label }}</h2>
        <output class="metric-value" :aria-label="metric.label + '计数'" aria-live="off">{{ metric.value }}</output>
        <p v-if="metric.caption" class="small muted">
          <span>{{ metric.caption }}</span><template v-if="metric.total === 0"> · 共 0 项</template>
        </p>
        <p v-if="metric.timing" class="small muted">
          平均耗时 <output :aria-label="metric.label + '平均耗时'" aria-live="off">{{ average(metric.timing) }}</output>
          · 耗时样本 {{ count(metric.timing.count) }}
        </p>
        <p v-if="metric.passed !== undefined" class="small muted">
          人工通过 <output aria-label="人工通过数" aria-live="off">{{ metric.passed }}</output> 次执行
        </p>
        <button type="button" class="btn small ghost" :aria-label="'查看' + metric.label + '样本'"
          :aria-expanded="selectedSamples === metric.id" aria-controls="delivery-metric-samples"
          @click="openSamples(metric.id)">查看样本</button>
      </section>
    </div>

    <section class="card metric-section" aria-label="失败阶段">
      <h2>失败阶段</h2>
      <p v-if="!failures.length" class="small muted">暂无失败记录。</p>
      <div v-else class="sample-table">
        <table class="tb" aria-label="失败阶段统计">
          <thead><tr><th scope="col">任务类型</th><th scope="col">阶段</th><th scope="col">失败数</th><th scope="col">样本</th></tr></thead>
          <tbody>
            <tr v-for="bucket in failures" :key="bucket.id">
              <td>{{ bucket.kindName }}</td><td>{{ bucket.label }}</td><td>{{ count(bucket.count) }}</td>
              <td>
                <button type="button" class="btn small ghost" :aria-label="'查看' + bucket.kindName + ' · ' + bucket.label + '失败样本'"
                  :aria-expanded="selectedSamples === bucket.id" aria-controls="delivery-metric-samples"
                  @click="openSamples(bucket.id)">查看样本</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <section v-show="evidence" id="delivery-metric-samples" ref="samplePanel"
      class="card metric-section sample-panel" aria-labelledby="delivery-metric-samples-heading" tabindex="-1">
      <template v-if="evidence">
        <h2 id="delivery-metric-samples-heading">{{ evidence.label }}样本</h2>
        <p v-if="!sampleRows.length" class="small muted">暂无可核对样本。</p>
        <div v-else class="sample-table">
          <table class="tb" :aria-label="evidence.label + '样本表'">
            <thead>
              <tr>
                <th scope="col">项目</th><th scope="col">PBC</th><th scope="col">生成与执行</th><th scope="col">状态</th>
                <th scope="col">版本</th>
                <th v-if="showSampleTiming" scope="col">耗时</th><th scope="col">账本记录</th><th scope="col">证据</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(sample, index) in sampleRows" :key="sample.href + ':' + (sample.seq ?? index)">
                <td>{{ sample.projectName || sample.projectId }}</td>
                <td><code v-if="sample.unitId">{{ sample.unitId }}</code><span v-else class="muted">—</span></td>
                <td>
                  <code v-if="sample.generationId">{{ sample.generationId }}</code>
                  <code v-if="sample.runId">{{ sample.runId }}</code>
                  <span v-if="!sample.generationId && !sample.runId" class="muted">—</span>
                </td>
                <td>
                  <span>{{ sampleStatus(sample) }}</span>
                  <span v-if="isCount(sample.ready)" class="small muted sample-progress">
                    {{ evidence.id === 'manual' ? '已记录 / 需核对' : '已就绪 / 输入总数' }} {{ ratio(sample.ready, sample.total) }}
                  </span>
                </td>
                <td data-testid="sample-version">{{ sampleVersionText(sample) }}</td>
                <td v-if="showSampleTiming">{{ duration(sample.elapsedMs) }}</td>
                <td>
                  <span v-if="sample.seq != null">#{{ sample.seq }}</span>
                  <time v-if="sample.at" :datetime="sample.at">{{ sample.at }}</time>
                  <span v-if="sample.seq == null && !sample.at" class="muted">—</span>
                </td>
                <td>
                  <button v-if="evidence.id === 'projects' && projectsById.has(sample.projectId)" type="button"
                    class="btn small" @click="openProject(projectsById.get(sample.projectId))">打开项目</button>
                  <a v-else-if="evidenceHref(sample)" class="btn small" :href="evidenceHref(sample)"
                    target="_blank" rel="noopener noreferrer">查看证据（新标签页）</a>
                  <span v-else class="muted">判不了</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>
    </section>
  </template>
</template>

<style scoped>
.metrics-toolbar select { max-width: 100%; font: inherit; }
.version-filter-note { margin: 0 0 11px; }
.metrics-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr)); gap: 10px; margin-bottom: 11px; }
.metric-card { display: flex; min-width: 0; flex-direction: column; align-items: flex-start; margin: 0; }
.metric-card h2, .metric-section h2 { margin: 0 0 6px; font-size: 13px; }
.metric-card p { margin: 0 0 4px; }
.metric-value { font-size: 21px; font-weight: 650; font-variant-numeric: tabular-nums; }
.metric-card > button { margin-top: auto; }
.sample-table { overflow-x: auto; }
.sample-table td { overflow-wrap: anywhere; }
.sample-table td code, .sample-table time, .sample-progress { display: block; }
.sample-panel:focus, .metrics-toolbar :is(button, select):focus-visible, .card :is(a, button):focus-visible {
  outline: 2px solid var(--accent); outline-offset: 2px;
}
.version-head { align-items: center; justify-content: space-between; }
.version-head h2 { margin: 0; }
.version-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr)); gap: 10px; margin: 4px 0 8px; }
.version-card { margin: 0; min-width: 0; }
.version-card-head { align-items: baseline; gap: 8px; }
.version-card-head h3 { margin: 0; font-size: 15px; font-variant-numeric: tabular-nums; }
.version-desc { margin: 0 0 6px; }
.version-counts { display: grid; grid-template-columns: auto 1fr; gap: 2px 10px; margin: 0 0 6px; font-size: 12.5px; }
.version-counts dt { color: var(--tx-7); }
.version-counts dd { margin: 0; font-variant-numeric: tabular-nums; }
.version-blockers { margin: 0; overflow-wrap: anywhere; }
</style>