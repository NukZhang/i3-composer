<script setup>
import { computed, onUnmounted, ref, watch } from 'vue';
import { api } from '../api.js';
import { S, refresh } from '../store.js';

const props = defineProps({
  projectId: { type: String, required: true },
  unitId: { type: String, required: true },
  snapshot: { type: Object, default: null },
});

const status = {
  queued: ['排队中', 't-warn'],
  generated: ['已生成', 't-ok'],
  failed: ['生成失败', 't-err'],
};
const sourceNames = { brd: '项目 BRD', prd: 'PRD', ad: 'AD', at: 'AT', proto: '原型' };
const pollLimit = 8;
const pollInterval = 1500;

const generations = ref(null);
const selectedId = ref('');
const detail = ref(null);
const readError = ref('');
const submitError = ref('');
const submitting = ref(false);
const canGenerate = computed(() => S.acts.includes('generateBacklog'));
const canSubmit = computed(() => canGenerate.value && props.snapshot?.seq > 0 && !!props.snapshot.hash &&
  !submitting.value && !S.degraded);
const selected = computed(() => detail.value?.id === selectedId.value ? detail.value : null);
const draft = computed(() => selected.value?.status === 'generated' ? selected.value.draft : null);

const groups = computed(() => {
  if (!draft.value) return [];
  const fields = (entries, keys) => entries?.map(entry => ({
    ...entry,
    fields: keys.map(([label, key]) => [label, entry[key]]).filter(([, value]) => value?.length),
  })) || [];
  return [
    { title: '用户故事', entries: fields(draft.value.stories, [
      ['角色', 'role'], ['能力', 'capability'], ['价值', 'value'], ['优先级', 'priority'],
      ['状态', 'status'], ['验收用例', 'acceptanceIds'], ['依赖故事', 'dependsOn'],
    ]) },
    { title: '任务', entries: fields(draft.value.tasks, [['用户故事', 'storyId'], ['负责人', 'owner']]) },
    { title: 'AT 验收用例', entries: fields(draft.value.tests, [
      ['Given', 'given'], ['When', 'when'], ['Then', 'then'], ['关联故事', 'storyIds'],
    ]) },
  ].filter(group => group.entries.length);
});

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
    if (!signal.aborted) readError.value = e.message;
  } finally {
    // 挂载时可能错过完成通知。短轮询用于补读，之后由 SSE 或手动刷新继续。
    if (!signal.aborted && pollsLeft > 0 &&
      (readError.value || generations.value?.some(generation => generation.status === 'queued') || selected.value?.status === 'queued')) {
      pollTimer = setTimeout(() => {
        pollsLeft--;
        load();
      }, pollInterval);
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

async function submitGeneration(seq, hash) {
  if (!canGenerate.value || submitting.value || S.degraded) return;
  submitting.value = true;
  submitError.value = '';
  try {
    const result = await api.generateBacklog(props.projectId, props.unitId, seq, hash);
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
      <span v-else class="small muted">由 PA 生成 Backlog 草稿</span>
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
          <tr v-for="generation in generations" :key="generation.id">
            <td>
              <button class="btn small mono generation-id" type="button" :aria-pressed="selectedId === generation.id"
                @click="select(generation.id)">{{ generation.id }}</button>
              <button v-if="canGenerate && generation.status === 'queued'" type="button" class="btn small"
                :disabled="submitting || !!S.degraded" @click="submitGeneration(generation.snapshotSeq, generation.snapshotHash)">重发预约</button>
            </td>
            <td><span class="tag" :class="status[generation.status]?.[1]">{{ status[generation.status]?.[0] || generation.status }}</span></td>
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

    <p v-if="selected?.status === 'failed'" class="generation-error" role="status">{{ selected.error || '草稿生成失败。' }}</p>
    <p v-else-if="selected?.status === 'queued'" class="small muted" role="status">已排队，等待生成草稿…</p>
    <p v-else-if="selectedId && !selected && !readError" class="small muted" role="status">正在读取任务详情…</p>
    <p v-else-if="selected?.status === 'generated' && !draft" class="small muted">草稿内容暂不可用。</p>

    <section v-if="draft" class="generation-draft" aria-labelledby="backlog-draft-heading">
      <h4 id="backlog-draft-heading">Backlog 草稿</h4>
      <p v-if="draft.emptyReason" class="small muted">{{ draft.emptyReason }}</p>
      <div v-for="group in groups" :key="group.title" class="draft-group">
        <h5>{{ group.title }}</h5>
        <article v-for="entry in group.entries" :key="entry.id" class="draft-entry">
          <h6><code>{{ entry.id }}</code> {{ entry.title }}</h6>
          <dl v-if="entry.fields.length" class="draft-fields">
            <template v-for="[label, value] in entry.fields" :key="label">
              <dt>{{ label }}</dt>
              <dd>{{ Array.isArray(value) ? value.join('、') : value }}</dd>
            </template>
          </dl>
          <ul v-if="entry.sources?.length" class="source-refs" aria-label="来源">
            <li v-for="(source, index) in entry.sources" :key="index">
              <span>
                {{ sourceNames[source.kind] || source.kind }}
                {{ source.version }} · 来源事实 #{{ source.sourceSeq }} ·
                第 {{ source.startLine }}<template v-if="source.endLine !== source.startLine">–{{ source.endLine }}</template> 行
              </span>
              <code>{{ source.digest }}</code>
            </li>
          </ul>
        </article>
      </div>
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
.generation-error { color: var(--err); }
.snapshot-hash { display: block; min-width: 14ch; overflow-wrap: anywhere; }
.generation-draft { margin-top: 20px; }
.generation-draft h4 { margin: 0 0 12px; font-size: 14px; }
.draft-group { margin-top: 12px; }
.draft-group h5 { margin: 0; padding: 6px 0; color: var(--tx-7); font-size: 12px; }
.draft-entry { border-top: 1px solid var(--line-e); padding: 8px 0 10px; overflow-wrap: anywhere; }
.draft-entry h6 { margin: 0; font-size: 13px; }
.draft-entry h6 code, .draft-gaps code { margin-inline-end: 6px; }
.draft-fields { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 2px 10px; margin: 6px 0; }
.draft-fields dt { color: var(--tx-7); }
.draft-fields dd { margin: 0; white-space: pre-wrap; }
.source-refs, .draft-gaps { margin: 6px 0 0; padding-inline-start: 18px; overflow-wrap: anywhere; }
.source-refs { color: var(--tx-7); font-size: 11px; }
.source-refs code { margin-inline-start: 8px; }
</style>
