<script setup>
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { S } from '../store.js';

const props = defineProps({ unitOnly: Boolean });
const projection = shallowRef(null);
const error = ref('');
let activeRead;
let poll;

const jobs = computed(() => {
  const rows = projection.value?.jobs ?? [];
  return props.unitOnly
    ? rows.filter(job => job.projectId === S.projId && job.unitId === S.pbcId)
    : rows;
});
const readError = computed(() => error.value || (!S.loading && !S.roleSigned ? '在跑作业需要签名会话。' : ''));

async function refreshJobs() {
  if (!S.roleSigned || activeRead) return;
  const read = new AbortController();
  activeRead = read;
  try {
    const result = await api.live(S.projId, read.signal);
    if (activeRead !== read) return;
    if (!Array.isArray(result?.jobs)) throw new Error('接口未返回作业列表。');
    projection.value = result;
    error.value = '';
  } catch (e) {
    if (activeRead !== read) return;
    projection.value = null;
    error.value = '在跑作业读取失败。' + (e.message || '');
  } finally {
    if (activeRead === read) activeRead = null;
  }
}

watch(() => [S.roleSigned, S.role, S.projId], () => {
  activeRead?.abort();
  activeRead = null;
  projection.value = null;
  error.value = '';
  refreshJobs();
}, { immediate: true });
watch(() => S.tick, refreshJobs);

// 工作台的 SSE 只订阅一本单元账。定时重读覆盖其他单元的变化，耗时也沿用接口取样值。
onMounted(() => { poll = setInterval(refreshJobs, 10000); });
onUnmounted(() => {
  clearInterval(poll);
  activeRead?.abort();
  activeRead = null;
});

const kindName = { backlog_generation: 'Backlog 生成', backlog_run: 'Backlog 执行', dispatch: '协同作业' };

function elapsed(ms) {
  if (!Number.isFinite(ms) || ms < 0) return '判不了';
  if (ms < 1000) return `${ms} 毫秒`;
  const seconds = Math.floor(ms / 1000);
  const minutes = Math.floor(seconds / 60);
  const hours = Math.floor(minutes / 60);
  if (hours) return `${hours} 小时 ${minutes % 60} 分`;
  return minutes ? `${minutes} 分 ${seconds % 60} 秒` : `${seconds} 秒`;
}

function canOpenUnit(job) {
  return S.projects.some(project => project.id === job.projectId && !project.archived) &&
    S.units.some(unit => unit.id === job.unitId && unit.proj === job.projectId);
}

function openUnit(job) {
  const project = S.projects.find(project => project.id === job.projectId);
  S.projId = job.projectId;
  S.wsId = project.ws || '';
  S.pbcId = job.unitId;
  S.view = 'build';
}
</script>

<template>
  <div v-if="unitOnly && readError" class="perm-note" role="status">{{ readError }}</div>
  <section v-else-if="!unitOnly || jobs.length" class="card" data-testid="live-jobs-panel">
    <div class="ch">
      <span v-html="icon('cpu', 12)" aria-hidden="true" />
      <h3>{{ unitOnly ? '本阶段作业' : '在跑' }}</h3>
    </div>
    <div v-if="readError" class="small muted" role="status">{{ readError }}</div>
    <div v-else-if="!projection" class="small muted" role="status">正在读取在跑作业…</div>
    <div v-else-if="!jobs.length" class="small muted">当前没有在跑作业。</div>
    <ul v-else class="live-jobs">
      <li v-for="job in jobs" :key="`${job.projectId}/${job.unitId}/${job.kind}/${job.id}/${job.conversationHref || ''}`" class="live-job">
        <div class="row wrap small">
          <strong v-if="!unitOnly && job.unitId">{{ job.unitName || job.unitId }}</strong>
          <span v-if="!unitOnly && job.projectId" class="muted">{{ job.projectName || job.projectId }}</span>
          <span>{{ kindName[job.kind] || job.kind }}</span>
          <span class="mono muted">{{ job.id }}</span>
          <span class="spacer" />
          <button v-if="!unitOnly && canOpenUnit(job)" type="button" class="btn small"
            :aria-label="`打开构建 · ${job.unitName || job.unitId}`" @click="openUnit(job)">打开构建</button>
          <!-- 核验页需要完整的执行定位参数。生成作业从所属单元进入。 -->
          <a v-else-if="job.kind === 'backlog_run' && job.href" class="btn small" :href="job.href"
            :aria-label="`查看作业 · ${job.id}`">查看作业</a>
          <a v-if="job.conversationHref" class="btn small" :href="job.conversationHref"
            :aria-label="`在对话台继续 · ${job.id}`">在对话台继续</a>
        </div>
        <div class="row wrap small muted">
          <span>当前阶段 {{ job.stageLabel || job.stage || '判不了' }}</span>
          <span>{{ job.stage ? '执行者' : '最近执行者' }} {{ job.executorKnown && job.executor ? job.executor : '判不了' }}</span>
          <span>已耗时 {{ elapsed(job.elapsedMs) }}</span>
          <span v-if="job.waiting" class="tag" :class="job.waiting.human ? 't-warn' : 't-gray'">{{ job.waiting.label }}</span>
        </div>
      </li>
    </ul>
  </section>
</template>

<style scoped>
.live-jobs{list-style:none;padding:0;margin:0}
.live-job{overflow-wrap:anywhere;padding:7px 0}
.live-job + .live-job{border-top:1px solid var(--line-e)}
.live-job a{text-decoration:none}
</style>
