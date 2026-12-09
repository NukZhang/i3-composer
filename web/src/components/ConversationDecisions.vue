<script setup>
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue';
import { api } from '../api.js';
import { decisionChanges, decisionResolutionError } from '../decision.js';
import DecisionActions from './DecisionActions.vue';

const props = defineProps({ dispatchId: { type: String, required: true } });
const projection = ref(null);
const decisions = computed(() => (projection.value?.decisions || [])
  .filter(row => row.level === 'L2')
  .sort((left, right) => Number(right.blocking) - Number(left.blocking)));
const unavailable = computed(() => projection.value?.projectInactive
  ? '项目暂不可用，恢复后才能拍板。' : '当前身份没有拍板动作，只能查看。');
const readError = ref('');
const resolving = ref('');
const errors = reactive(Object.create(null));
const reasons = reactive(Object.create(null));
let read;
let poll;
let closed = false;

async function refresh() {
  if (closed) return;
  read?.abort();
  const request = new AbortController();
  read = request;
  try {
    const result = await api.sessionDecisions(props.dispatchId, request.signal);
    if (request.signal.aborted) return;
    if (result?.dispatchId !== props.dispatchId || !Array.isArray(result.decisions)) {
      throw new Error('未收到当前会话的拍板列表。');
    }
    projection.value = result;
    readError.value = '';
  } catch (error) {
    if (request.signal.aborted) return;
    if (error.status === 403 || error.status === 404) projection.value = null;
    readError.value = error.status === 403
      ? '当前身份没有权限查看会话拍板。'
      : '读取会话拍板失败，请刷新会话后重试。';
  } finally {
    if (read === request) read = null;
  }
}

async function resolve(decision, resolution, reason) {
  if (resolving.value || readError.value || !projection.value?.canResolve || !decision.blocking) return;
  const { id } = decision;
  resolving.value = id;
  delete errors[id];
  try {
    const receipt = await api.resolveDecision(props.dispatchId, id, { resolution, reason });
    if (receipt?.dispatchId !== props.dispatchId || receipt.decision?.id !== id ||
        receipt.decision.state !== 'resolved' || receipt.decision.resolution !== resolution) {
      throw new Error('拍板回执无法核对。');
    }
    delete reasons[id];
    decisionChanges?.postMessage(null);
  } catch (error) {
    errors[id] = decisionResolutionError(error);
  } finally {
    // 写响应可能丢失或另一入口已完成拍板，结论统一以重读的服务端投影为准。
    await refresh();
    resolving.value = '';
  }
}

defineExpose({ refresh });
onMounted(() => {
  refresh();
  decisionChanges?.addEventListener('message', refresh);
  poll = setInterval(() => { if (!read && !resolving.value) refresh(); }, 5000);
});
onUnmounted(() => {
  closed = true;
  clearInterval(poll);
  read?.abort();
  decisionChanges?.removeEventListener('message', refresh);
});
</script>

<template>
  <section v-if="readError || decisions.length" class="session-decisions" aria-labelledby="session-decisions-title">
    <h3 id="session-decisions-title">会话拍板</h3>
    <p v-if="readError" class="small t-warn" role="status">{{ readError }}</p>
    <ul v-if="decisions.length">
      <li v-for="decision in decisions" :key="decision.id" :data-decision="decision.id">
        <div class="row wrap">
          <span v-if="decision.blocking" class="tag t-warn">待拍板</span>
          <span v-else class="tag t-gray">已拍板</span>
          <strong>{{ decision.question }}</strong>
          <code class="small muted">{{ decision.id }}</code>
        </div>
        <template v-if="decision.blocking">
          <DecisionActions v-if="projection.canResolve && !readError" v-model="reasons[decision.id]"
            :disabled="!!resolving && resolving !== decision.id" :submitting="resolving === decision.id"
            @resolve="(resolution, reason) => resolve(decision, resolution, reason)" />
          <p v-else-if="!readError && errors[decision.id] !== unavailable" class="small muted">{{ unavailable }}</p>
        </template>
        <p v-else class="small" role="status">
          {{ decision.resolution === 'approved' ? '批准' : '驳回' }} · {{ decision.by }} · {{ decision.reason }}
        </p>
        <p v-if="errors[decision.id]" class="small t-err" role="alert">{{ errors[decision.id] }}</p>
      </li>
    </ul>
  </section>
</template>

<style scoped>
.session-decisions { padding: 10px 12px; border: 1px solid var(--line-c); border-radius: 10px; overflow-wrap: anywhere; }
.session-decisions h3 { margin: 0; font-size: 13px; }
ul { list-style: none; margin: 6px 0 0; padding: 0; max-height: 36dvh; overflow: auto; }
li { padding: 6px 2px; }
li + li { border-top: 1px solid var(--line-e); }
p { margin: 5px 0 0; }
</style>
