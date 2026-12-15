<script setup>
import { computed, onUnmounted, ref, watch } from 'vue';
import { api } from '../api.js';
import { S } from '../store.js';
import BacklogRunDetail, { isActiveBacklogRun, runStatus } from './BacklogRunDetail.vue';

const props = defineProps({
  projectId: { type: String, required: true },
  unitId: { type: String, required: true },
  generationId: { type: String, required: true },
  stories: { type: Array, default: undefined },
  draft: { type: Object, default: null },
  inputFreshness: { type: String, default: 'current' },
  canBuild: { type: Boolean, default: true },
  // 非当前版本（Gitee #IL2RJ9）：明细页把服务端给的「为什么不能执行」原样传进来，
  // 预览与启动按钮一并禁用；接口侧用同一句话拒绝，页面说的和接口拦的对得上。
  disabledReason: { type: String, default: '' },
});

const environments = { dev: '开发', test: '测试' };
const inputNames = { brd: 'BRD', prd: 'PRD', ad: 'AD', at: 'AT', proto: '原型' };
const environment = ref('dev');
const excluded = ref([]);
const scope = computed(() => [props.projectId, props.unitId, props.generationId]);
const selectedRunKey = computed(() => 'i3:backlog-run:' + JSON.stringify(scope.value));
const stories = computed(() => props.draft?.stories ?? props.stories ?? []);
const canPlan = computed(() => props.inputFreshness === 'current' &&
  (props.draft ? props.draft.confirmedCurrent === true : props.stories !== undefined));
const canStart = computed(() => S.acts.includes('runBacklog'));
const canBuild = computed(() => props.canBuild && S.acts.includes('build'));
const selection = computed(() => ({ environment: environment.value, excludedStoryIds: [...excluded.value].sort() }));
const plan = ref(null);
const reading = ref(false);
const error = ref('');
const starting = ref(false);
const startError = ref('');
const runs = ref(null);
const selectedId = ref('');
const detail = ref(null);
const comparisonRevision = ref(0);
const historyError = ref('');
const readFailure = computed(() => {
  if (!historyError.value) return null;
  const selected = runs.value?.find(run => run.id === selectedId.value);
  return { reason: historyError.value, active: isActiveBacklogRun(detail.value) || isActiveBacklogRun(selected) };
});
const displayedDetail = computed(() => {
  const run = detail.value;
  if (!run) return null;
  const versions = [run.validity, runs.value?.find(item => item.id === run.id)?.validity];
  const validity = versions.find(item => item?.status === 'changed') ??
    versions.find(item => item?.status === 'unknown') ?? versions[0] ?? versions[1];
  return validity === run.validity ? run : { ...run, validity };
});
function blocksNewRun(run) {
  return run?.status === 'running' || (run?.status === 'queued' && run.validity?.status === 'current');
}
const activeRunExists = computed(() => blocksNewRun(displayedDetail.value) ||
  runs.value?.some(run => run.id !== displayedDetail.value?.id && blocksNewRun(run)));
const startBlocked = computed(() => runs.value === null || !!historyError.value ||
  (!!selectedId.value && !detail.value) || activeRunExists.value);
const history = computed(() => (runs.value ?? []).map(run => {
  const view = displayedDetail.value?.id === run.id ? displayedDetail.value : run;
  const intervention = view.recovery?.status === 'intervention' || (view.id === selectedId.value && readFailure.value?.active);
  return {
    id: run.id,
    environment: environments[run.environment] || run.environment,
    status: runStatus(intervention ? 'intervention' : view.status, false, view.validity),
    validityLabel: view.status === 'passed' ? '' :
      ({ changed: '版本已过期', unknown: '当前版本判不了' }[view.validity?.status] || ''),
  };
}));

let planRead;
let historyRead;
let pollTimer;
let createAttempt;
let restoringId = '';
let choiceRevision = 0;
let mounted = true;

function storedRun() {
  try {
    return sessionStorage.getItem(selectedRunKey.value) || '';
  } catch {
    return '';
  }
}

function rememberRun(id) {
  try {
    if (id) sessionStorage.setItem(selectedRunKey.value, id);
    else sessionStorage.removeItem(selectedRunKey.value);
  } catch {
    // 浏览器禁用存储时，本次页面内的选择仍然可用。
  }
}

function selectRun(id) {
  choiceRevision++;
  restoringId = '';
  rememberRun(id);
  return reload(id);
}

function clearPlan() {
  planRead?.abort();
  reading.value = false;
  plan.value = null;
  error.value = '';
  startError.value = '';
}

watch([selection, () => props.draft?.confirmationSeq], () => {
  createAttempt = null;
  clearPlan();
}, { flush: 'sync' });
watch(canPlan, clearPlan, { flush: 'sync' });

async function preview() {
  if (!canPlan.value || reading.value || starting.value || props.disabledReason) return;
  planRead = new AbortController();
  const { signal } = planRead;
  reading.value = true;
  error.value = '';
  startError.value = '';
  plan.value = null;
  try {
    const result = await api.backlogRunPlan(...scope.value, selection.value, signal);
    if (!signal.aborted) plan.value = result;
  } catch (e) {
    if (!signal.aborted) error.value = e.message;
  } finally {
    if (!signal.aborted) reading.value = false;
  }
}

function newRequestId() {
  if (globalThis.crypto?.randomUUID) return globalThis.crypto.randomUUID();
  // 内网 HTTP 可能没有 randomUUID，仍可用随机字节生成同格式的幂等键。
  const bytes = new Uint8Array(16);
  if (globalThis.crypto?.getRandomValues) {
    globalThis.crypto.getRandomValues(bytes);
  } else {
    for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
  }
  bytes[6] = (bytes[6] & 15) | 64;
  bytes[8] = (bytes[8] & 63) | 128;
  const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

async function start() {
  if (!canStart.value || !canPlan.value || !plan.value || starting.value || startBlocked.value || S.degraded || props.disabledReason) return;
  const target = scope.value;
  const selectedAtStart = choiceRevision;
  const payload = { ...selection.value, confirmationSeq: plan.value.confirmationSeq };
  const key = JSON.stringify(payload);
  // 响应丢失时服务端可能已预约。重发同一份范围必须携带原请求号。
  if (createAttempt?.key !== key) createAttempt = { key, requestId: newRequestId() };
  starting.value = true;
  startError.value = '';
  try {
    const run = await api.createBacklogRun(...target, { ...payload, requestId: createAttempt.requestId });
    if (mounted && target === scope.value) {
      createAttempt = null;
      if (choiceRevision === selectedAtStart) await selectRun(run.id);
      else await reload();
    }
  } catch (e) {
    if (mounted && target === scope.value) {
      startError.value = e.message;
      if (!e.status || e.status === 409 || e.status >= 500) await reload();
    }
  } finally {
    if (mounted && target === scope.value) starting.value = false;
  }
}

async function reload(id = selectedId.value) {
  if (!mounted) return;
  clearTimeout(pollTimer);
  historyRead?.abort();
  historyRead = new AbortController();
  const { signal } = historyRead;
  const target = scope.value;
  if (id !== selectedId.value) {
    selectedId.value = id;
    detail.value = null;
    historyError.value = '';
  }
  let retryRead = false;
  let loadedHistory = false;
  try {
    const result = await api.backlogRuns(...target, signal);
    if (signal.aborted) return;
    runs.value = result.runs || [];
    loadedHistory = true;
    if (restoringId && selectedId.value === restoringId &&
        !runs.value.some(run => run.id === restoringId)) {
      rememberRun('');
      selectedId.value = '';
    }
    restoringId = '';
    selectedId.value ||= runs.value[0]?.id || '';
    const run = selectedId.value ? await api.backlogRun(...target, selectedId.value, signal) : null;
    if (signal.aborted) return;
    if (selectedId.value && run?.id !== selectedId.value) throw new Error('未能核对所选运行。');
    detail.value = run;
    historyError.value = '';
  } catch (e) {
    if (!signal.aborted) {
      historyError.value = e.message;
      retryRead = e.retryable || !e.status || e.status === 429 || e.status >= 500;
      if (e.status === 401 || e.status === 403 || e.status === 404) {
        detail.value = null;
        if (!loadedHistory) runs.value = null;
        if (loadedHistory && e.status === 404 && selectedId.value) {
          if (storedRun() === selectedId.value) rememberRun('');
          runs.value = runs.value.filter(run => run.id !== selectedId.value);
          selectedId.value = '';
        }
      }
    }
  } finally {
    if (!signal.aborted) {
      const pending = isActiveBacklogRun(detail.value) ||
        runs.value?.some(run => run.id !== detail.value?.id && isActiveBacklogRun(run));
      if (retryRead || (pending && !historyError.value)) {
        pollTimer = setTimeout(() => reload(), retryRead ? 5000 : 2000);
      }
    }
  }
}

function refreshRuns() {
  comparisonRevision.value++;
  return reload();
}

function reloadDetail(reason) {
  if (reason) historyError.value = reason;
  return reload();
}

watch(scope, () => {
  excluded.value = [];
  clearPlan();
  starting.value = false;
  createAttempt = null;
  runs.value = null;
  restoringId = storedRun();
  selectedId.value = restoringId;
  detail.value = null;
  historyError.value = '';
  reload();
}, { immediate: true });
// 全局投影同步由 SSE 触发。运行中仍补读，覆盖通知暂时断开的情况。
watch(() => S.tick, () => reload());
onUnmounted(() => {
  mounted = false;
  planRead?.abort();
  historyRead?.abort();
  clearTimeout(pollTimer);
});
</script>

<template>
  <div class="backlog-run">
    <details v-if="canPlan" class="run-plan">
      <summary>自动跑通执行范围</summary>
      <p v-if="disabledReason" class="small t-warn" role="status" data-testid="backlog-run-disabled">
        不能发起执行：{{ disabledReason }}
      </p>
      <form @submit.prevent="preview">
        <fieldset :disabled="reading || starting || !!disabledReason">
          <label for="backlog-run-environment">目标环境</label>
          <select id="backlog-run-environment" v-model="environment">
            <option v-for="(label, value) in environments" :key="value" :value="value">{{ label }}</option>
          </select>
        </fieldset>
        <fieldset :disabled="reading || starting || !!disabledReason">
          <legend>本轮排除的 Story</legend>
          <label v-for="story in stories" :key="story.id" class="story-option">
            <input v-model="excluded" type="checkbox" :value="story.id">
            <span><code>{{ story.id }}</code> {{ story.title }}</span>
          </label>
        </fieldset>
        <button class="btn small" type="submit" :disabled="reading || starting || !!disabledReason">
          {{ reading ? '正在核对…' : '核对执行范围' }}
        </button>
      </form>
      <p v-if="error" class="small t-err" role="alert">{{ error }}</p>
      <dl v-if="plan" class="run-summary" aria-label="执行摘要">
        <dt>目标环境</dt><dd>{{ environments[plan.environment] }}</dd>
        <dt>Backlog 版本</dt><dd>确认 #{{ plan.confirmationSeq }}，快照 #{{ plan.snapshotSeq }}</dd>
        <dt>输入制品</dt>
        <dd>
          <ul>
            <li v-for="input in plan.inputs" :key="input.kind">{{ inputNames[input.kind] }} {{ input.version }}</li>
          </ul>
        </dd>
        <dt>本轮 Story</dt>
        <dd>
          <ul>
            <li v-for="story in plan.stories" :key="story.id">
              <code>{{ story.id }}</code> {{ story.title }} <span v-if="!story.included" class="muted">（已排除）</span>
            </li>
          </ul>
        </dd>
        <dt>自动测试</dt><dd>{{ plan.automaticTestIds.join('、') || '无' }}</dd>
        <dt>人工验证</dt><dd>{{ plan.manualTestIds.join('、') || '无' }}</dd>
        <dt>自动通过判据</dt>
        <dd>
          <ol>
            <li v-for="criterion in plan.successCriteria" :key="criterion">{{ criterion }}</li>
          </ol>
        </dd>
        <dt>执行边界</dt><dd>{{ plan.boundary }}</dd>
      </dl>
      <button v-if="plan && canStart" class="btn small primary" type="button"
        :disabled="starting || startBlocked || !!S.degraded || !!disabledReason" @click="start">
        {{ starting ? '正在启动…' : '启动自动跑通' }}
      </button>
      <p v-if="plan && canStart && startBlocked" class="small muted">
        {{ activeRunExists ? '已有未结束的执行，请查看运行记录。' : '请先刷新运行记录，核对已有执行状态。' }}
      </p>
      <p v-if="startError" class="small t-err" role="alert">{{ startError }}</p>
    </details>
    <p v-else-if="disabledReason" class="small t-warn" role="status" data-testid="backlog-run-disabled">
      不能发起执行：{{ disabledReason }}
    </p>
    <p v-else-if="inputFreshness !== 'current'" class="small muted">
      请使用最新输入锁定快照并确认 Backlog 后发起新执行。
    </p>

    <section class="run-history" aria-label="自动跑通记录">
      <header class="run-history-header">
        <h5>自动跑通记录</h5>
        <button type="button" class="btn small" @click="refreshRuns">刷新运行记录</button>
      </header>
      <p v-if="!displayedDetail" class="small muted" data-testid="backlog-pause-unsupported">在线暂停暂不支持</p>
      <section v-if="readFailure?.active && !displayedDetail" data-testid="backlog-run-recovery" aria-label="运行待介入">
        <p class="small t-warn" role="status">待介入 · {{ readFailure.reason }}</p>
        <button class="btn small" type="button" @click="refreshRuns">重新核对运行状态</button>
      </section>
      <p v-else-if="historyError && !readFailure?.active" class="small t-err" role="alert">{{ historyError }}</p>
      <p v-else-if="!runs" class="small muted" role="status">正在读取运行记录…</p>
      <p v-else-if="!runs.length && !selectedId" class="small muted">暂无运行记录。</p>
      <ul v-if="history.length" class="run-history-list">
        <li v-for="run in history" :key="run.id">
          <button class="btn small run-history-item" type="button" :aria-pressed="selectedId === run.id" @click="selectRun(run.id)">
            <code>{{ run.id }}</code>
            <span class="run-history-environment">{{ run.environment }}</span>
            <span class="tag" :class="run.status[1]">{{ run.status[0] }}</span>
            <span v-if="run.validityLabel" class="tag t-warn">{{ run.validityLabel }}</span>
          </button>
        </li>
      </ul>
      <p v-if="selectedId && !detail && !historyError" class="small muted" role="status">正在读取运行详情…</p>
      <BacklogRunDetail v-if="displayedDetail" :key="displayedDetail.id" :run="displayedDetail" :project-id="projectId"
        :unit-id="unitId" :generation-id="generationId" :can-build="canBuild" :reload="reloadDetail"
        :select-run="selectRun" :read-failure="readFailure" :comparison-revision="comparisonRevision" />
    </section>
  </div>
</template>

<style scoped>
.run-plan { margin: 12px 0; border-block: 1px solid var(--line-e); padding: 8px 0; }
.run-plan summary { cursor: pointer; }
.run-plan form { display: grid; gap: 10px; justify-items: start; margin: 10px 0; }
.run-plan fieldset { min-width: 0; margin: 0; padding: 0; border: 0; }
.run-plan select { margin-inline-start: 8px; }
.story-option { display: flex; align-items: baseline; gap: 8px; overflow-wrap: anywhere; }
.story-option input { flex: none; width: auto; margin: 0; }
.run-summary { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 5px 12px; }
.run-summary dd { margin: 0; overflow-wrap: anywhere; }
.run-summary :is(ul, ol) { padding-inline-start: 16px; margin: 0; }
.run-history { margin: 12px 0; min-width: 0; }
.run-history-header { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 12px; }
.run-history-header h5 { margin: 0; font-size: 13px; }
.run-history-list { display: flex; flex-wrap: wrap; gap: 6px; margin: 8px 0; padding: 0; list-style: none; }
.run-history-list li { min-width: 0; max-width: 100%; }
.run-history-item { max-width: 100%; flex-wrap: wrap; text-align: start; white-space: normal; }
.run-history-item code { overflow-wrap: anywhere; }
.run-history-item[aria-pressed="true"] { border-color: var(--accent); background: var(--bg-sel); }
.run-history-environment { color: var(--tx-7); }
.backlog-run :is(button, summary, select):focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
</style>
