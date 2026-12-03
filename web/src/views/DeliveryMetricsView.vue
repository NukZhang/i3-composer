<script setup>
import { computed, nextTick, onUnmounted, ref, shallowRef, watch } from 'vue';
import { api } from '../api.js';
import PageHeader from '../components/PageHeader.vue';
import { S, unitsOfProject } from '../store.js';

const projectId = ref('');
const view = shallowRef(null);
const loading = ref(false);
const error = ref('');
const selectedSamples = ref('');
const samplePanel = ref(null);
let activeRead = null;

async function refreshMetrics() {
  activeRead?.abort();
  const read = new AbortController();
  activeRead = read;
  loading.value = true;
  error.value = '';
  try {
    const result = await api.deliveryMetrics(projectId.value, read.signal);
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

watch(projectId, () => {
  view.value = null;
  selectedSamples.value = '';
  refreshMetrics();
}, { immediate: true, flush: 'sync' });
watch(() => S.projects, projects => {
  if (projectId.value && !projects.some(project => project.id === projectId.value)) projectId.value = '';
});
onUnmounted(() => {
  activeRead?.abort();
  activeRead = null;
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
  <PageHeader title="交付指标" sub="项目创建取自项目账本，交付阶段按当前登记的 PBC 汇总。" />
  <div class="card row wrap metrics-toolbar">
    <label for="delivery-metrics-project">项目</label>
    <select id="delivery-metrics-project" v-model="projectId">
      <option value="">全部项目</option>
      <option v-for="project in S.projects" :key="project.id" :value="project.id">{{ project.name }}</option>
    </select>
    <button type="button" class="btn small" @click="refreshMetrics">刷新指标</button>
    <span v-if="loading" class="small muted" role="status">正在读取交付指标…</span>
  </div>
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
</style>
