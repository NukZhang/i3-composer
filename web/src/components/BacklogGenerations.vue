<script setup>
import { computed, onUnmounted, ref, watch } from 'vue';
import { api } from '../api.js';
import { S, refresh } from '../store.js';
import BacklogConflicts from './BacklogConflicts.vue';
import BacklogCoverage from './BacklogCoverage.vue';
import BacklogEdits from './BacklogEdits.vue';
import BacklogOpinion, { normalizedOpinion } from './BacklogOpinion.vue';
import BacklogRunPlan from './BacklogRunPlan.vue';
import BacklogStories from './BacklogStories.vue';
import BacklogTests from './BacklogTests.vue';

const props = defineProps({
  projectId: { type: String, required: true },
  unitId: { type: String, required: true },
  snapshot: { type: Object, default: null },
  snapshots: { type: Array, default: () => [] },
});

const status = {
  queued: ['排队中', 't-warn'],
  generated: ['已生成', 't-ok'],
  failed: ['生成失败', 't-err'],
};
const stageNames = { plan: '生成 Story 与 Task', checks: '生成验收用例', unknown: '判不了' };
const artifactNames = { stories: '故事', tasks: '任务', tests: '验收用例' };
const pollLimit = 8;
const pollInterval = 1500;
const fallbackInterval = 5000;

const generations = ref(null);
const selectedId = ref('');
const detail = ref(null);
const readError = ref('');
const submitError = ref('');
const submitting = ref(false);
const retryOpinionText = ref('');
const retryOpinion = computed(() => normalizedOpinion(retryOpinionText.value));
const canGenerate = computed(() => S.acts.includes('generateBacklog'));
const canSubmit = computed(() => canGenerate.value && props.snapshot?.seq > 0 && !!props.snapshot.hash &&
  !submitting.value && !S.degraded);
const selected = computed(() => detail.value?.id === selectedId.value ? detail.value : null);
const inputFreshness = computed(() => props.snapshots.find(snapshot =>
  snapshot.seq === selected.value?.snapshotSeq && snapshot.hash === selected.value?.snapshotHash)?.freshness || 'unknown');
const draft = computed(() => selected.value?.status === 'generated' ? selected.value.draft : null);

let activeRead;
let pollTimer;
let pollsLeft = pollLimit;
let mounted = true;

async function load() {
  clearTimeout(pollTimer);
  activeRead?.abort();
  const controller = new AbortController();
  activeRead = controller;
  const { signal } = controller;
  try {
    const result = await api.backlogGenerations(props.projectId, props.unitId, signal);
    if (signal.aborted) return;
    generations.value = result.generations;
    if (!result.generations.some(generation => generation.id === selectedId.value)) {
      selectedId.value = result.generations[0]?.id || '';
    }
    if (selectedId.value) {
      const result = await api.backlogGeneration(props.projectId, props.unitId, selectedId.value, signal);
      if (signal.aborted) return;
      detail.value = result;
    } else {
      detail.value = null;
    }
    readError.value = '';
  } catch (e) {
    if (!signal.aborted) readError.value = e?.message || '暂时无法读取生成记录';
  } finally {
    // 工作流可能在另一个进程执行。详情读取失败时，列表上的终态也不能结束补读。
    const pending = generations.value?.some(generation => generation.status === 'queued');
    if (!signal.aborted && (pending || readError.value)) {
      const interval = pollsLeft > 0 ? pollInterval : fallbackInterval;
      pollTimer = setTimeout(() => {
        if (pollsLeft > 0) pollsLeft--;
        load();
      }, interval);
    }
  }
}

function reload() {
  pollsLeft = pollLimit;
  return load();
}

function select(id) {
  selectedId.value = id;
  reload();
}

watch([() => S.role, () => props.projectId, () => props.unitId, selectedId], () => {
  retryOpinionText.value = '';
});
watch(() => S.tick, load, { immediate: true });
onUnmounted(() => {
  mounted = false;
  activeRead?.abort();
  clearTimeout(pollTimer);
});

function generate() {
  if (!canSubmit.value) return;
  return submitGeneration(props.snapshot.seq, props.snapshot.hash);
}

function submitGeneration(seq, hash) {
  return submit(() => api.generateBacklog(props.projectId, props.unitId, seq, hash));
}

function resend(generation) {
  // 重发已登记的预约会复用原重试及其意见。
  if (generation.retryOf) return submit(() => api.retryBacklogGeneration(props.projectId, props.unitId, generation.retryOf));
  return submitGeneration(generation.snapshotSeq, generation.snapshotHash);
}

function retry(id) {
  const opinion = retryOpinion.value;
  if (!opinion || !selected.value?.canRetry || selected.value.id !== id) return;
  return submit(async () => {
    const result = await api.retryBacklogGeneration(props.projectId, props.unitId, id, opinion);
    retryOpinionText.value = '';
    return result;
  });
}

async function submit(send) {
  if (!canGenerate.value || submitting.value || S.degraded) return;
  submitting.value = true;
  submitError.value = '';
  try {
    const result = await send();
    if (mounted) selectedId.value = result.id;
  } catch (e) {
    if (mounted) submitError.value = e.message;
  } finally {
    await refresh();
    if (mounted) {
      await reload();
      submitting.value = false;
    }
  }
}
</script>

<template>
  <section class="card generation-panel" aria-labelledby="backlog-generation-heading">
    <div class="ch generation-header">
      <h3 id="backlog-generation-heading">Backlog 草稿生成</h3>
      <span class="spacer" />
      <button type="button" class="btn small" @click="reload">刷新生成记录</button>
      <button v-if="canGenerate" type="button" class="btn small primary" :disabled="!canSubmit" @click="generate">
        {{ submitting ? '提交中…' : '生成 Backlog 草稿' }}
      </button>
      <span v-else class="small muted">生成 Backlog 草稿需要工作台会话</span>
    </div>

    <p v-if="canGenerate && !snapshot" class="small muted">锁定当前输入快照后可生成草稿。</p>
    <p v-if="submitError" class="generation-error" role="alert">{{ submitError }}</p>
    <p v-if="readError" class="generation-error" role="alert">{{ readError }}</p>
    <p v-else-if="!generations" class="small muted" role="status">正在读取生成记录…</p>
    <p v-else-if="!generations.length" class="small muted">暂无生成记录。</p>

    <div v-if="generations?.length" class="generation-table">
      <table class="tb" aria-label="生成历史">
        <thead>
          <tr><th scope="col">任务</th><th scope="col">状态</th><th scope="col">锁定快照</th><th scope="col">结果计数</th><th scope="col">提交人及时间</th></tr>
        </thead>
        <tbody>
          <tr v-for="generation in generations" :key="generation.id" :data-generation-id="generation.id">
            <td>
              <button class="btn small mono generation-id" type="button" :aria-pressed="selectedId === generation.id"
                @click="select(generation.id)">{{ generation.id }}</button>
              <button v-if="canGenerate && generation.status === 'queued' && !generation.startedAt" type="button" class="btn small"
                :disabled="submitting || !!S.degraded" @click="resend(generation)">重发预约</button>
            </td>
            <td>
              <span class="tag" :class="status[generation.status]?.[1]">
                {{ generation.status === 'queued' && generation.startedAt ? '生成中' : (status[generation.status]?.[0] || generation.status) }}
              </span>
              <span class="attempt-number small muted">第 {{ generation.attempt }} 次尝试</span>
            </td>
            <td>
              <b>快照 #{{ generation.snapshotSeq }}</b>
              <code class="snapshot-hash">{{ generation.snapshotHash }}</code>
            </td>
            <td v-if="generation.status === 'generated'">
              {{ generation.storyCount }} 故事 · {{ generation.taskCount }} 任务 · {{ generation.testCount }} 用例
            </td>
            <td v-else>—</td>
            <td>{{ generation.by }} <time :datetime="generation.at">{{ generation.at }}</time></td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-if="selected?.progress" class="generation-step" data-testid="backlog-generation-progress" role="status">
      <dl class="draft-fields">
        <dt>最近阶段</dt>
        <dd>{{ stageNames[selected.progress.stage] }}</dd>
        <dt>Agent</dt>
        <dd>{{ selected.progress.agent }}</dd>
        <dt>阶段开始时间</dt>
        <dd><time :datetime="selected.progress.startedAt">{{ selected.progress.startedAt }}</time></dd>
        <dt>已产出</dt>
        <dd>
          <template v-if="selected.progress.artifacts.length">
            {{ selected.progress.artifacts.map(({ kind, count }) => `${count} ${artifactNames[kind]}`).join(' · ') }}
          </template>
          <template v-else>暂无制品</template>
        </dd>
      </dl>
    </div>
    <div v-if="selected?.failure" class="generation-step" data-testid="backlog-generation-failure">
      <dl class="draft-fields" role="status">
        <dt>失败阶段</dt>
        <dd>{{ stageNames[selected.failure.stage] }}</dd>
        <dt>原因</dt>
        <dd class="generation-error">{{ selected.failure.reason }}</dd>
        <dt>执行 ID</dt>
        <dd><code>{{ selected.failure.executionId }}</code></dd>
      </dl>
      <template v-if="canGenerate && selected.canRetry">
        <BacklogOpinion v-model="retryOpinionText" :disabled="submitting || !!S.degraded" />
        <button type="button" class="btn small primary" :disabled="submitting || !!S.degraded || !retryOpinion"
          @click="retry(selected.id)">重试生成</button>
      </template>
    </div>
    <p v-else-if="selected?.status === 'queued' && !selected.progress" class="small muted" role="status">已排队，等待生成草稿…</p>
    <p v-else-if="selectedId && !selected && !readError" class="small muted" role="status">正在读取任务详情…</p>
    <p v-else-if="selected?.status === 'generated' && !draft" class="small muted">草稿内容暂不可用。</p>

    <section v-if="draft" class="generation-draft" aria-labelledby="backlog-draft-heading">
      <h4 id="backlog-draft-heading">Backlog 草稿</h4>
      <section v-if="draft.rejection" data-testid="backlog-draft-rejection" aria-label="最近一次拒绝">
        <dl class="draft-fields">
          <dt>最近一次拒绝</dt>
          <dd>
            {{ draft.rejection.role }}
            <time v-if="draft.rejection.at" :datetime="draft.rejection.at">{{ draft.rejection.at }}</time>
            <span v-if="draft.rejection.seq"> · 账本 #{{ draft.rejection.seq }}</span>
          </dd>
          <dt>操作意见</dt><dd>{{ draft.rejection.opinion }}</dd>
        </dl>
      </section>
      <p v-if="inputFreshness !== 'current'" class="small t-warn" data-testid="backlog-draft-input-status" role="status">
        {{ inputFreshness === 'changed' ? '输入已变化，请重新锁定输入、生成草稿并确认 Backlog' : '判不了，暂时无法核对锁定快照与当前输入' }}
      </p>
      <!-- 条款与原型页码覆盖率报告（PR !331 / #IL7LQF） -->
      <BacklogCoverage :key="selected.id + ':coverage'"
        :project-id="projectId" :unit-id="unitId" :generation-id="selected.id" />
      <!-- 修改并确认（#160）：确认前逐项核对，确认后锁住版本与输入快照。 -->
      <BacklogEdits v-if="selected.id === generations[0]?.id" :key="selected.id + ':edits'"
        :project-id="projectId" :unit-id="unitId" :generation-id="selected.id" :draft="draft"
        :input-freshness="inputFreshness" />
      <BacklogRunPlan :key="selected.id" :project-id="projectId" :unit-id="unitId"
        :generation-id="selected.id" :draft="draft"
        :input-freshness="selected.id === generations[0]?.id ? inputFreshness : 'historical'" />
      <BacklogStories :key="selected.id" :project-id="projectId" :unit-id="unitId"
        :generation-id="selected.id" :snapshot-seq="selected.snapshotSeq" :draft="draft" />
      <!-- Test List 单列成组件：每条用例带关联 Story、AT/PRD 依据与 Given/When/Then（#157）。 -->
      <!-- 待确认项在草稿前面：口径没定的部分，先给人看要裁决什么（#159）。 -->
      <BacklogConflicts v-if="draft.conflicts?.length" :key="selected.id + ':conflicts'"
        :project-id="projectId" :unit-id="unitId" :generation-id="selected.id" :conflicts="draft.conflicts" />
      <BacklogTests :key="selected.id + ':tests'" :project-id="projectId" :unit-id="unitId"
        :generation-id="selected.id" :snapshot-seq="selected.snapshotSeq" :draft="draft" />
      <div v-if="draft.gaps?.length" class="draft-group">
        <h5>验收映射缺口</h5>
        <ul class="draft-gaps">
          <li v-for="(gap, index) in draft.gaps" :key="index">
            <code v-if="gap.storyId">{{ gap.storyId }}</code>
            <code v-if="gap.testId">{{ gap.testId }}</code>
            {{ gap.reason }}
          </li>
        </ul>
      </div>
    </section>
  </section>
</template>

<style scoped>
.generation-panel { margin-top: 16px; }
.generation-header { flex-wrap: wrap; }
.generation-table { overflow-x: auto; }
.generation-id { max-width: 100%; text-align: start; white-space: normal; overflow-wrap: anywhere; }
.generation-id[aria-pressed="true"] { border-color: var(--accent); }
.generation-error { color:var(--err-2); }
.attempt-number { display: block; margin-top: 4px; }
.generation-step { margin-top: 12px; overflow-wrap: anywhere; }
.snapshot-hash { display: block; min-width: 14ch; overflow-wrap: anywhere; }
.generation-draft { margin-top: 20px; }
.generation-draft h4 { margin: 0 0 12px; font-size: 14px; }
.draft-group { margin-top: 12px; }
.draft-group h5 { margin: 0; padding: 6px 0; color: var(--tx-7); font-size: 12px; }
.draft-entry { border-top: 1px solid var(--line-e); padding: 8px 0 10px; overflow-wrap: anywhere; }
.draft-entry h6 { margin: 0; font-size: 13px; }
.draft-entry h6 code, .draft-gaps code { margin-inline-end: 6px; }
.manual-reason { margin: 4px 0 0; }
.draft-fields { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 2px 10px; margin: 6px 0; }
.draft-fields dt { color: var(--tx-7); }
.draft-fields dd { margin: 0; white-space: pre-wrap; }
.source-refs, .draft-gaps { margin: 6px 0 0; padding-inline-start: 18px; overflow-wrap: anywhere; }
.source-refs { color: var(--tx-7); font-size: 11px; }
.source-refs code { margin-inline-start: 8px; }
</style>
