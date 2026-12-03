<script setup>
import { computed, onUnmounted, ref, watch } from 'vue';
import { api } from '../api.js';
import BacklogRunDetail, { isActiveBacklogRun } from '../components/BacklogRunDetail.vue';
import { S } from '../store.js';

const props = defineProps({
  target: { type: Array, required: true },
});

const detail = ref(null);
const error = ref('');
const loading = ref(false);
const comparisonRevision = ref(0);
const canBuild = computed(() => S.acts.includes('build'));
const readFailure = computed(() => error.value ? { reason: error.value, active: isActiveBacklogRun(detail.value) } : null);
let read;
let pollTimer;
let reloadPending = false;

async function reload() {
  clearTimeout(pollTimer);
  read?.abort();
  reloadPending = false;
  if (props.target.some(part => !part)) {
    error.value = '链接缺少运行定位参数，请从对应的运行预览重新打开。';
    return;
  }
  read = new AbortController();
  const { signal } = read;
  loading.value = true;
  let retryRead = false;
  try {
    const run = await api.backlogRun(...props.target, signal);
    if (signal.aborted) return;
    if (run?.id !== props.target[3]) throw new Error('未找到该 Backlog 执行。');
    detail.value = run;
    error.value = '';
  } catch (e) {
    if (signal.aborted) return;
    // 暂时读不到账本时保留原执行，权限和范围错误仍隐藏详情。
    retryRead = e.retryable || e instanceof TypeError || e.status === 408 || e.status === 429 || e.status >= 500;
    if (!retryRead) detail.value = null;
    error.value = e.message;
  } finally {
    if (!signal.aborted) {
      read = null;
      loading.value = false;
      if (reloadPending) reload();
      else if (retryRead || isActiveBacklogRun(detail.value)) {
        pollTimer = setTimeout(reload, retryRead ? 5000 : 2000);
      }
    }
  }
}

function refreshRun() {
  comparisonRevision.value++;
  return reload();
}

function reloadDetail(reason) {
  if (reason) error.value = reason;
  return reload();
}

watch(() => S.role, reload, { immediate: true });
watch(() => S.tick, () => {
  if (read) reloadPending = true;
  else reload();
});
onUnmounted(() => {
  clearTimeout(pollTimer);
  read?.abort();
});
</script>

<template>
  <section aria-labelledby="backlog-verification-heading">
    <header class="verification-header">
      <h2 id="backlog-verification-heading">Backlog 人工验证</h2>
      <button type="button" class="btn small" @click="refreshRun">刷新运行记录</button>
    </header>
    <p v-if="error && !readFailure?.active" class="small t-err" role="alert">{{ error }}</p>
    <p v-else-if="loading && !detail" class="small muted" role="status">正在读取运行详情…</p>
    <BacklogRunDetail v-if="detail" :key="detail.id" :run="detail" :project-id="target[0]"
      :unit-id="target[1]" :generation-id="target[2]" :can-build="canBuild" :reload="reloadDetail"
      :read-failure="readFailure" :comparison-revision="comparisonRevision" focus-manual />
  </section>
</template>

<style scoped>
.verification-header { display: flex; flex-wrap: wrap; align-items: baseline; gap: 8px 14px; margin-bottom: 12px; }
.verification-header h2 { margin: 0; }
</style>
