<script setup>
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import { api } from '../api.js';
import { S } from '../store.js';

const projection = ref(null);
const error = ref('');
const conversationHref = computed(() => '/conversation?' + new URLSearchParams({ project: S.projId }));
let read;
let poll;

async function refresh() {
  if (!S.projId || S.goalProject !== S.projId || !S.roleSigned || read) return;
  const request = new AbortController();
  read = request;
  try {
    const result = await api.projectGoals(S.projId, '', request.signal);
    if (request.signal.aborted) return;
    projection.value = result;
    error.value = '';
  } catch (err) {
    if (request.signal.aborted) return;
    if (err.status === 403 || err.status === 404) projection.value = null;
    error.value = err.message;
  } finally {
    if (read === request) read = null;
  }
}

watch(() => [S.projId, S.goalProject, S.role, S.roleSigned], () => {
  read?.abort();
  read = null;
  projection.value = null;
  error.value = '';
  refresh();
}, { immediate: true });
watch(() => S.tick, refresh);

// 私有作业和拍板事件不进入公开 SSE，定时从源投影读回。
onMounted(() => { poll = setInterval(refresh, 5000); });
onUnmounted(() => { clearInterval(poll); read?.abort(); });
</script>

<template>
  <section v-if="projection" class="card" aria-label="项目 Goal">
    <div class="ch">
      <h3>项目 Goal</h3>
      <span class="spacer"></span>
      <a class="btn small" :href="conversationHref">打开对话工作台</a>
    </div>
    <p v-if="error" class="small muted" role="status">暂时读不到 Goal 进度。{{ error }}</p>
    <p v-else-if="!projection.goals.length" class="small muted">当前没有 Goal。</p>
    <div v-else role="list">
      <div v-for="goal in projection.goals" :key="goal.id" role="listitem">
        <div class="row wrap small">
          <a class="btn ghost small" :href="goal.conversationHref">{{ goal.item?.title || goal.id }}</a>
          <span class="spacer"></span>
          <a v-if="goal.item" class="btn small" :href="goal.item.href">查看需求 {{ goal.item.id }}</a>
        </div>
        <div class="row wrap small muted">
          <span>活跃作业 {{ goal.activeDispatches }}</span>
          <span>待拍板 {{ goal.pendingDecisions }}</span>
          <span v-if="goal.item">{{ goal.item.progress }} · {{ goal.item.node }}</span>
          <span v-else>尚未创建需求</span>
        </div>
      </div>
    </div>
  </section>
</template>
