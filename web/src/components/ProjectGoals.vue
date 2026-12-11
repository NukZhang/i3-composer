<script setup>
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import { api } from '../api.js';
import { S } from '../store.js';

const projection = ref(null);
const error = ref('');
const conversationHref = computed(() => '/conversation?' + new URLSearchParams({ project: S.projId }));
// 试点部署只认单个 goalProject；演示模式下服务端给的是该项目列表，
// 两者合一：当前项目在可读列表里才拉取私有 Goal，避免卡片出现后点进去 404。
const goalReadable = computed(() => S.goalProject === S.projId || S.goalProjects.includes(S.projId));
let read;
let poll;

async function refresh() {
  if (!S.projId || !goalReadable.value || !S.roleSigned || read) return;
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

// 换项目才需要清空并重读：Goal 进度属于那个项目，留着上一个项目的行就是第二份真相。
watch(() => S.projId, () => {
  read?.abort();
  read = null;
  projection.value = null;
  error.value = '';
  refresh();
}, { immediate: true });
// 可读范围与角色变化不清空已有投影：演示模式下 Goal 是否可读与角色无关，
// 试点若换到无权限角色，重读返回 403/404 时再清空，卡片不会先闪没再回来（评审 P2-3）。
watch(() => [goalReadable.value, S.roleSigned], ([readable, signed]) => {
  if (!readable || !signed) {
    read?.abort();
    read = null;
    projection.value = null;
    error.value = '';
    return;
  }
  refresh();
});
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
