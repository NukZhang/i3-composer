<script setup>
import { computed, onUnmounted, reactive, ref, watch } from 'vue';
import { api } from '../api.js';
import { S, refresh } from '../store.js';

const props = defineProps({
  projectId: { type: String, required: true },
  unitId: { type: String, required: true },
  generationId: { type: String, required: true },
  storyId: { type: String, required: true },
  snapshotSeq: { type: Number, required: true },
  staleTasks: { type: Array, default: () => [] },
});

const state = ref(null);
const readError = ref('');
const readPending = ref(false);
const submitting = ref('');
const inputs = reactive({});
const errors = reactive({});
const tasks = computed(() => state.value?.tasks.filter(task => task.storyId === props.storyId) || []);
const stale = computed(() => tasks.value.filter(task => props.staleTasks.includes(task.id)));

// 来源段落按生成时锁定的快照回读（#158）。同一时间只展开一条，避免多处原文挤在一起。
const reader = ref(null);
let sourceRequest;
const sourceKey = source => [source.kind, source.version, source.startLine, source.endLine].join('/');

async function readSource(source) {
  const key = sourceKey(source);
  if (reader.value?.key === key) {
    sourceRequest?.abort();
    reader.value = null;
    return;
  }
  sourceRequest?.abort();
  const request = new AbortController();
  sourceRequest = request;
  reader.value = { key, loading: true };
  try {
    const view = await api.backlogRef(props.projectId, props.unitId, {
      generation: props.generationId, snapshotSeq: props.snapshotSeq, ...source,
    }, request.signal);
    if (request.signal.aborted) return;
    reader.value = view.stale
      ? { key, error: '判不了，' + view.reason }
      : { key, text: view.text, stale: false };
  } catch (error) {
    if (!request.signal.aborted) reader.value = { key, error: error.message };
  }
}

const status = {
  ready: ['可开始', 't-ok'],
  blocked: ['等待依赖', 't-warn'],
  completed: ['已完成', 't-ok'],
  unknown: ['判不了', 't-warn'],
};
const responsible = { manual: '人工', agent: 'Agent' };
const issueNames = {
  cycle: '循环依赖',
  missing_dependency: '缺少依赖任务',
  ambiguous_dependency: '依赖任务编号重复',
  implicit_dependency: '依赖目标需用 [id: …] 声明稳定编号',
  duplicate_task: '任务编号重复',
  invalid_task_id: '任务编号无效',
  unassigned_manual_role: '人工任务需指定 BA、PA、DA 或 SA 角色',
};

let activeRead;
let mounted = true;

async function load() {
  activeRead?.abort();
  const controller = new AbortController();
  activeRead = controller;
  readPending.value = true;
  try {
    const view = await api.backlogTasks(props.projectId, props.unitId, props.generationId, controller.signal);
    if (!controller.signal.aborted) {
      state.value = view;
      readError.value = '';
    }
  } catch (error) {
    if (!controller.signal.aborted) readError.value = error.message;
  } finally {
    if (!controller.signal.aborted) readPending.value = false;
  }
}

async function submit(task) {
  const evidence = inputs[task.id]?.trim();
  if (!evidence || !task.canSubmit || submitting.value || S.degraded || readError.value) return;
  submitting.value = task.id;
  delete errors[task.id];
  let saved = false;
  try {
    await api.completeBacklogTask(props.projectId, props.unitId, props.generationId, task.id, evidence);
    delete inputs[task.id];
    saved = true;
  } catch (error) {
    if (mounted) errors[task.id] = error.message;
  } finally {
    // 使用重新读取的证据放行下游。请求超时也重读，避免已经落账却让人重复提交。
    if (mounted) await load();
    if (saved) await refresh();
    submitting.value = '';
  }
}

watch([() => S.tick, () => S.role], load, { immediate: true });
onUnmounted(() => {
  mounted = false;
  activeRead?.abort();
  sourceRequest?.abort();
});
</script>

<template>
  <section class="backlog-tasks" aria-label="Task 拆解与依赖" data-testid="backlog-tasks">
    <div v-if="readError">
      <p class="small task-error" role="alert">{{ readError }}</p>
      <button type="button" class="btn small" :disabled="readPending" data-testid="backlog-task-retry" @click="load">
        重试读取 Task
      </button>
    </div>
    <p v-else-if="!state" class="small muted" role="status">正在读取 Task 状态…</p>
    <template v-if="state">
      <div class="task-validation" data-testid="backlog-task-confirmation">
        <p v-if="!state.latest" class="small muted">历史草稿 · 只读</p>
        <p class="small" :class="state.confirmation.eligible ? 't-ok' : 't-err'">
          {{ state.confirmation.eligible ? 'Task 计划校验通过' : 'Task 计划不可确认' }}
        </p>
        <template v-if="!state.confirmation.eligible">
          <ul>
            <li v-for="(issue, index) in state.confirmation.issues" :key="index" data-testid="backlog-task-plan-issue">
              {{ issueNames[issue.kind] }} · <code>{{ issue.path.map(id => id || '空编号').join(' → ') }}</code>
            </li>
          </ul>
          <p class="small muted">请修正 PRD 中的 Task 声明后重新生成草稿。</p>
        </template>
      </div>

      <div v-if="state.acceptance" class="task-validation" data-testid="backlog-acceptance-confirmation">
        <p class="small" :class="state.acceptance.eligible ? 't-ok' : 't-err'">
          {{ state.acceptance.eligible ? '每条 Story 都有验收映射' : '有 Story 没有验收映射，不能确认' }}
        </p>
        <template v-if="!state.acceptance.eligible">
          <ul>
            <li v-for="id in state.acceptance.unmapped" :key="id" data-testid="backlog-acceptance-unmapped">
              <code>{{ id }}</code> 缺少完整且已关联的验收用例
            </li>
          </ul>
          <p class="small muted">请在 AT 中为这些 Story 补 Given/When/Then 并关联，或修正 PRD 引用后重新生成草稿。</p>
        </template>
      </div>

      <p v-if="!tasks.length" class="small muted">该 Story 下暂无 Task。</p>

      <p v-if="stale.length" class="small t-warn" data-testid="backlog-task-stale" role="status">
        {{ stale.length }} 条 Task 依赖已失效的 Story（{{ stale.map(task => task.id).join('、') }}），已从草稿正列移出；
        已落账的完成依据不受影响，请修复引用或重新生成草稿。
      </p>
      <p v-if="!tasks.length && !stale.length" class="small muted">该 Story 下暂无 Task。</p>
      <article v-for="(task, index) in stale" :key="'stale:' + task.id + ':' + index" class="task-entry task-stale"
        :data-testid="'backlog-task-' + task.id">
        <div class="task-heading">
          <h6><code>{{ task.id }}</code> {{ task.title }}</h6>
          <span class="tag t-warn">判不了</span>
        </div>
      </article>
      <article v-for="(task, index) in tasks" :key="task.id + ':' + index" class="task-entry"
        :aria-labelledby="'backlog-task-title-' + index" :data-testid="'backlog-task-' + task.id">
        <div class="task-heading">
          <h6 :id="'backlog-task-title-' + index"><code>{{ task.id }}</code> {{ task.title }}</h6>
          <span class="tag" :class="status[task.status]?.[1]">
            {{ task.status === 'blocked' && !task.waitingOn.length ? '任务受阻' : status[task.status]?.[0] }}
          </span>
        </div>
        <dl class="task-fields">
          <dt>类型</dt><dd>{{ task.type || '未声明' }}</dd>
          <dt>输出物</dt><dd>{{ task.output || '未声明' }}</dd>
          <dt>依赖</dt><dd>{{ task.dependsOn?.map(id => id || '空编号').join('、') || '未声明' }}</dd>
          <template v-if="task.waitingOn.length">
            <dt>等待</dt><dd>{{ task.waitingOn.map(id => id || '空编号').join('、') }}</dd>
          </template>
          <dt>负责类型</dt><dd>{{ responsible[task.responsibleType] || '未声明' }}</dd>
          <dt>负责人</dt><dd>{{ task.responsibleRole || task.owner || '未指定' }}</dd>
        </dl>
        <details v-if="task.sources?.length" class="task-sources small">
          <summary>查看来源</summary>
          <ul aria-label="Task 来源">
            <li v-for="(source, sourceIndex) in task.sources" :key="sourceIndex">
              <button type="button" class="btn small source-open" :aria-expanded="reader?.key === sourceKey(source)"
                :data-testid="'task-source-' + task.id + '-' + sourceIndex" @click="readSource(source)">
                {{ source.kind.toUpperCase() }} {{ source.version }} · 来源事实 #{{ source.sourceSeq }} ·
                第 {{ source.startLine }}<template v-if="source.endLine !== source.startLine">–{{ source.endLine }}</template> 行
              </button>
              <code>{{ source.digest }}</code>
              <template v-if="reader?.key === sourceKey(source)">
                <p v-if="reader.loading" class="small muted" role="status">正在读取锁定段落…</p>
                <p v-else-if="reader.error" class="small task-error" role="alert">{{ reader.error }}</p>
                <pre v-else aria-label="Task 来源段落" tabindex="0">{{ reader.text }}</pre>
              </template>
            </li>
          </ul>
        </details>
        <div v-if="task.completion" class="task-completed">
          <p class="task-evidence">{{ task.completion.evidence }}</p>
          <p class="small muted">
            {{ task.completion.actor }} · 事实 #{{ task.completion.seq }} ·
            <time :datetime="task.completion.at">{{ task.completion.at }}</time>
          </p>
        </div>
        <p v-if="errors[task.id]" class="small task-error" role="alert">{{ errors[task.id] }}</p>
        <form v-if="task.canSubmit && task.responsibleRole === S.role" class="task-form" @submit.prevent="submit(task)">
          <label :for="'backlog-task-evidence-' + task.id">完成依据</label>
          <textarea :id="'backlog-task-evidence-' + task.id" v-model="inputs[task.id]" rows="2"
            placeholder="可填写文字或 URL" required :disabled="!!submitting || !!S.degraded || !!readError"
            :data-testid="'backlog-task-evidence-' + task.id" />
          <button type="submit" class="btn small"
            :disabled="!inputs[task.id]?.trim() || !!submitting || !!S.degraded || !!readError"
            :data-testid="'backlog-task-submit-' + task.id">提交完成依据</button>
        </form>
      </article>
    </template>
  </section>
</template>

<style scoped>
.backlog-tasks { margin-top: 4px; }
.task-validation p, .task-completed p { margin: 3px 0; }
.task-validation ul { font-size: 12px; }
.task-entry { border-top: 1px solid var(--line-e); margin-top: 8px; padding: 8px 0; overflow-wrap: anywhere; }
.task-heading { display: flex; flex-wrap: wrap; align-items: baseline; justify-content: space-between; gap: 4px 8px; }
.task-heading h6 { margin: 0; font-size: 13px; }
.task-fields { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 2px 8px; margin: 6px 0; }
.task-fields dt { color: var(--tx-4); }
.task-fields dd { margin: 0; }
.task-evidence { white-space: pre-wrap; }
.task-sources { color: var(--tx-4); }
.task-sources summary { cursor: pointer; }
.task-sources code { margin-inline-start: 6px; }
.task-form { display: grid; gap: 4px; justify-items: start; }
.task-form textarea { width: 100%; box-sizing: border-box; }
.task-error { color: var(--err); }
.source-open { text-align: start; white-space: normal; overflow-wrap: anywhere; }
.source-open[aria-expanded="true"] { border-color: var(--accent); }
.task-sources pre { max-height: 12rem; overflow: auto; margin: 4px 0 0; padding: 6px; white-space: pre-wrap; background: var(--bg-panel); }
.task-stale { opacity: .75; }
</style>
