<script setup>
import { computed, ref, watch } from 'vue';
import { api } from '../api.js';
import { S, refresh } from '../store.js';
import BacklogOpinion, { normalizedOpinion } from './BacklogOpinion.vue';

// 修改并确认 Backlog（US-018，issue #160）。
//
// 三件事写在一处，因为它们回答的是同一个问题「这一版能不能去执行」：
//   1. 改 Story 的标题/描述/优先级、Task 的标题与负责人、用例关联的 Story；
//      保存落一条修订事实，生成结果本身不改写，页面上是「已保存 · 第 N 版」。
//   2. 确认前逐项核对：结构错误、失效引用、阻塞待确认项、无验收 Story。
//      清单不全绿就不允许确认——服务端同样再核一遍，不认「页面说是绿的」。
//   3. 确认后锁住这一版草稿与输入快照；确认后再改一版，执行要等新版本再确认。
const props = defineProps({
  projectId: { type: String, required: true },
  unitId: { type: String, required: true },
  generationId: { type: String, required: true },
  draft: { type: Object, required: true },
  inputFreshness: { type: String, required: true },
});

const canEdit = computed(() => S.acts.includes('answerBacklogConflict'));
const stories = computed(() => props.draft.stories || []);
const tasks = computed(() => props.draft.tasks || []);
const tests = computed(() => props.draft.tests || []);
const check = computed(() => props.draft.check || { eligible: false, issues: [], blocking: [], staleStories: [] });
const snapshot = computed(() => props.draft.confirmedSnapshot || null);

const categoryNames = {
  structure: '结构错误',
  stale: '失效引用',
  inputs: '锁定输入',
  unmapped: '无验收 Story',
  blocking: '阻塞待确认项',
};
const issueGroups = computed(() => {
  const groups = [];
  for (const [category, label] of Object.entries(categoryNames)) {
    const items = check.value.issues?.filter(issue => issue.category === category) || [];
    if (items.length) groups.push({ category, label, items });
  }
  return groups;
});

// 编辑框只放可以改的列；先用草稿铺一份，改到哪一格就记哪一格（不整表提交空白）。
const draftStories = ref({});
const draftTasks = ref({});
const draftTests = ref({});
const pending = ref('');
const opinionText = ref('');
const opinion = computed(() => normalizedOpinion(opinionText.value));
const canWrite = computed(() => canEdit.value && !pending.value && !S.degraded);
const canReject = computed(() => props.inputFreshness === 'current' && !props.draft.confirmedCurrent && !props.draft.rejection);
const canConfirm = computed(() => canReject.value && check.value.eligible);
const error = ref('');
const notice = ref('');
// 按已确认草稿生成工作项（Gitee #IL46D0）：确认是前置，生成是幂等的、可重跑。
// 这里不自动触发——人对「要不要现在落工作项」有决定权；生成结果逐条摊开，
// failed 的条目要能看到缺什么，不许静默跳过。
const materializing = ref(false);
const materializeReport = ref(null);

watch([() => S.role, () => props.generationId, () => props.draft.revision], () => {
  opinionText.value = '';
});

// 草稿换了（保存成功、切换生成记录）就重铺编辑框；后台轮询重读同一版
// 不能把人正在改的内容冲掉——只有「哪一版」变了才重铺（revision 变化）。
let resetKey = '';
let resetGen = '';
watch(() => props.draft, () => {
  const key = props.generationId + ':' + (props.draft?.revision || 0);
  if (key === resetKey) return;
  const genChanged = resetGen !== props.generationId;
  resetKey = key;
  resetGen = props.generationId;
  const next = {};
  for (const story of stories.value) {
    next[story.id] = { title: story.title || '', capability: story.capability || '', value: story.value || '', priority: story.priority || '' };
  }
  draftStories.value = next;
  const nextTasks = {};
  for (const task of tasks.value) {
    nextTasks[task.id] = { title: task.title || '', responsibleType: task.responsibleType || 'agent', owner: task.owner || '' };
  }
  draftTasks.value = nextTasks;
  const nextTests = {};
  for (const test of tests.value) nextTests[test.id] = [...(test.storyIds || [])];
  draftTests.value = nextTests;
  // 保存后 revision 变化也会走到这里，别顺手抹掉「已保存」提示；换生成记录才清。
  if (genChanged) {
    notice.value = '';
    error.value = '';
    // 换了一条生成记录，上一版的生成结果就不再是本页的结论。
    materializeReport.value = null;
  }
}, { immediate: true, deep: true });

// 只提交真正改过的格子：没改的字段不进修订表，账本里就不会出现「改了但没变」。
function collect() {
  const edit = { stories: {}, tasks: {}, tests: {} };
  for (const story of stories.value) {
    const form = draftStories.value[story.id] || {};
    const fields = {};
    for (const key of ['title', 'capability', 'value', 'priority']) {
      if ((form[key] ?? '') !== (story[key] ?? '')) fields[key] = form[key];
    }
    if (Object.keys(fields).length) edit.stories[story.id] = fields;
  }
  for (const task of tasks.value) {
    const form = draftTasks.value[task.id] || {};
    const fields = {};
    for (const key of ['title', 'owner']) {
      if ((form[key] ?? '') !== (task[key] ?? '')) fields[key] = form[key];
    }
    if ((form.responsibleType || 'agent') !== (task.responsibleType || 'agent')) fields.responsibleType = form.responsibleType;
    if (Object.keys(fields).length) edit.tasks[task.id] = fields;
  }
  for (const test of tests.value) {
    const ids = draftTests.value[test.id] || [];
    if (ids.join('|') !== (test.storyIds || []).join('|')) edit.tests[test.id] = { storyIds: ids };
  }
  return edit;
}

const unsaved = computed(() => {
  const edit = collect();
  return Object.keys(edit.stories).length + Object.keys(edit.tasks).length + Object.keys(edit.tests).length;
});
const saveLabel = computed(() => unsaved.value
  ? `未保存 ${unsaved.value} 处改动`
  : '已保存');
const version = computed(() => `第 ${(props.draft.revision || 0) + 1} 版`);
const confirmedLabel = computed(() => {
  if (!props.draft.confirmed) return '未确认';
  if (!props.draft.confirmedCurrent) return '已确认的版本已被后续修订取代';
  return `已确认：${props.draft.confirmedBy || ''} ${props.draft.confirmedAt || ''}`.trim();
});

function save() {
  if (!unsaved.value) return;
  const edit = collect();
  return decide('save', (target, decision) => api.editBacklogDraft(...target, edit, decision),
    () => '已保存为新一版草稿');
}

function confirm() {
  if (!canConfirm.value) return;
  return decide('confirm', (target, decision) => api.confirmBacklogDraft(...target, decision),
    result => `已确认，锁定快照 #${result.draft?.confirmedSnapshot?.seq ?? ''}`);
}

// 已确认且这一版就是确认的那一版时才可生成：没确认的版本没有固定口径。
const canMaterialize = computed(() => canEdit.value && !!props.draft.confirmedCurrent &&
  props.inputFreshness === 'current' && !materializing.value && !pending.value);

async function materialize() {
  if (!canMaterialize.value) return;
  materializing.value = true;
  error.value = '';
  notice.value = '';
  materializeReport.value = null;
  try {
    const report = await api.materializeBacklogItems(props.projectId, props.unitId, props.generationId);
    materializeReport.value = report;
    const parts = [`新建 ${report.created || 0} 条`, `跳过 ${report.skipped || 0} 条`];
    if (report.failed) parts.push(`失败 ${report.failed} 条`);
    notice.value = `已按本版草稿生成工作项：${parts.join('，')}`;
    await refresh();
  } catch (e) {
    error.value = e.message;
    if (e.status === 409) await refresh();
  } finally {
    materializing.value = false;
  }
}

function reject() {
  if (!canReject.value) return;
  return decide('reject', (target, decision) => api.rejectBacklogDraft(...target, decision),
    () => '已拒绝这一版草稿');
}

async function decide(action, send, successNotice) {
  if (!canWrite.value || !opinion.value) return;
  const target = [props.projectId, props.unitId, props.generationId];
  const decision = { expectedRevision: props.draft.revision ?? 0, opinion: opinion.value };
  pending.value = action;
  error.value = '';
  notice.value = '';
  try {
    const result = await send(target, decision);
    if (result.state === 'blocked') {
      // 核对不过：服务端不落确认事实，这里如实说「还有 N 项」，不改成已确认。
      error.value = result.error || '核对清单还没通过';
    } else {
      notice.value = successNotice(result);
      opinionText.value = '';
    }
    await refresh();
  } catch (e) {
    error.value = e.message;
    if (e.status === 409) await refresh();
  } finally {
    pending.value = '';
  }
}

function toggleStory(testId, storyId) {
  const ids = draftTests.value[testId] || [];
  draftTests.value = {
    ...draftTests.value,
    [testId]: ids.includes(storyId) ? ids.filter(id => id !== storyId) : [...ids, storyId],
  };
}
</script>

<template>
  <section class="backlog-edits" aria-labelledby="backlog-edits-heading" data-testid="backlog-edits">
    <h5 id="backlog-edits-heading">修改并确认</h5>
    <p class="edits-status" role="status">
      <span class="tag" :class="unsaved ? 't-warn' : 't-ok'" data-testid="backlog-edits-saved">
        {{ saveLabel }}
      </span>
      <span class="tag" :class="draft.confirmedCurrent ? 't-ok' : 't-warn'" data-testid="backlog-edits-confirmed">
        {{ confirmedLabel }}
      </span>
      <span class="small muted" data-testid="backlog-edits-version">{{ version }}</span>
      <span v-if="snapshot" class="small muted" data-testid="backlog-edits-snapshot">
        锁定快照 #{{ snapshot.seq }} <code>{{ snapshot.hash }}</code>
      </span>
    </p>
    <p v-if="error" class="edits-error" role="alert" data-testid="backlog-edits-error">{{ error }}</p>
    <p v-else-if="notice" class="small muted" role="status" data-testid="backlog-edits-notice">{{ notice }}</p>

    <BacklogOpinion v-if="canEdit" v-model="opinionText" :disabled="!canWrite" />
    <div class="edits-actions">
      <button type="button" class="btn small primary" :disabled="!canWrite || !unsaved || !opinion"
        data-testid="backlog-edits-save" @click="save">{{ pending === 'save' ? '保存中…' : '保存修订' }}</button>
      <button type="button" class="btn small" :disabled="!canWrite || !canConfirm || !opinion"
        data-testid="backlog-edits-confirm" @click="confirm">{{ pending === 'confirm' ? '确认中…' : '确认这一版' }}</button>
      <button v-if="canEdit && canReject" type="button" class="btn small" :disabled="!canWrite || !opinion"
        data-testid="backlog-edits-reject" @click="reject">{{ pending === 'reject' ? '拒绝中…' : '拒绝这一版' }}</button>
      <button v-if="canMaterialize" type="button" class="btn small"
        data-testid="backlog-materialize" @click="materialize">{{ materializing ? '生成中…' : '按本版生成工作项' }}</button>
      <span v-if="!canEdit" class="small muted">修订与确认需要工作台会话</span>
    </div>

    <!-- 生成结果逐条摊开：新建 / 跳过 / 失败各是哪几条、失败缺什么（Gitee #IL46D0）。 -->
    <div v-if="materializeReport" class="edits-materialize" data-testid="backlog-materialize-report">
      <p class="small muted">
        第 {{ materializeReport.edition || 1 }} 版 · 新建 {{ materializeReport.created || 0 }} ·
        跳过 {{ materializeReport.skipped || 0 }} · 失败 {{ materializeReport.failed || 0 }}
      </p>
      <ul class="small">
        <li v-for="item in materializeReport.items" :key="item.storyId"
          :data-testid="'backlog-materialize-' + item.storyId">
          <code>{{ item.storyId }}</code> {{ item.title }}
          <span class="tag" :class="item.status === 'created' ? 't-ok' : (item.status === 'skipped' ? 't-info' : 't-err')"
            style="font-size: 9.5px">{{ item.status === 'created' ? '新建' : (item.status === 'skipped' ? '跳过' : '失败') }}</span>
          <span v-if="item.itemId" class="mono">{{ item.itemId }}</span>
          <span v-if="item.reason" class="muted">· {{ item.reason }}</span>
        </li>
      </ul>
    </div>

    <!-- 确认前的逐项清单：类别固定，每一项说清哪里不对、要改成什么。 -->
    <div v-if="inputFreshness === 'current' || !check.eligible" class="edits-check" data-testid="backlog-edits-check">
      <p v-if="draft.rejection" class="small t-warn" role="status">当前版本已拒绝，请先保存新的修订。</p>
      <p v-else-if="check.eligible" class="small t-ok" role="status" data-testid="backlog-edits-check-clear">
        核对清单全绿，可以确认。
      </p>
      <template v-else>
        <p v-if="check.eligible" class="small t-ok" role="status" data-testid="backlog-edits-check-pending">
          核对清单全绿，这一版还没有确认：点「确认这一版」才生效。
        </p>
        <p v-else class="small t-warn" role="status" data-testid="backlog-edits-check-pending">
          核对清单还有 {{ check.issues?.length || 0 }} 项没通过，确认前要逐项处理。
        </p>
        <div v-for="group in issueGroups" :key="group.category" :data-testid="'backlog-edits-issues-' + group.category">
          <h6>{{ group.label }}（{{ group.items.length }}）</h6>
          <ul>
            <li v-for="(issue, index) in group.items" :key="index">
              <code v-if="issue.id">{{ issue.id }}</code>{{ issue.reason }}
            </li>
          </ul>
        </div>
      </template>
    </div>

    <div v-if="canEdit" class="edits-forms">
      <details open>
        <summary>Story（{{ stories.length }}）</summary>
        <fieldset v-for="story in stories" :key="story.id" class="edit-story" :data-testid="'backlog-edit-story-' + story.id">
          <legend><code>{{ story.id }}</code> {{ story.title }}</legend>
          <label :for="'edit-story-title-' + story.id">标题</label>
          <input :id="'edit-story-title-' + story.id" v-model="draftStories[story.id].title"
            :data-testid="'backlog-edit-story-title-' + story.id" />
          <label :for="'edit-story-capability-' + story.id">能力</label>
          <input :id="'edit-story-capability-' + story.id" v-model="draftStories[story.id].capability"
            :data-testid="'backlog-edit-story-capability-' + story.id" />
          <label :for="'edit-story-value-' + story.id">价值</label>
          <input :id="'edit-story-value-' + story.id" v-model="draftStories[story.id].value"
            :data-testid="'backlog-edit-story-value-' + story.id" />
          <label :for="'edit-story-priority-' + story.id">优先级</label>
          <input :id="'edit-story-priority-' + story.id" v-model="draftStories[story.id].priority"
            :data-testid="'backlog-edit-story-priority-' + story.id" />
        </fieldset>
      </details>

      <details>
        <summary>Task（{{ tasks.length }}）</summary>
        <fieldset v-for="task in tasks" :key="task.id" class="edit-task" :data-testid="'backlog-edit-task-' + task.id">
          <legend><code>{{ task.id }}</code></legend>
          <label :for="'edit-task-title-' + task.id">标题</label>
          <input :id="'edit-task-title-' + task.id" v-model="draftTasks[task.id].title"
            :data-testid="'backlog-edit-task-title-' + task.id" />
          <label :for="'edit-task-type-' + task.id">负责类型</label>
          <select :id="'edit-task-type-' + task.id" v-model="draftTasks[task.id].responsibleType"
            :data-testid="'backlog-edit-task-type-' + task.id">
            <option value="agent">Agent</option>
            <option value="manual">人工</option>
          </select>
          <label :for="'edit-task-owner-' + task.id">负责人</label>
          <input :id="'edit-task-owner-' + task.id" v-model="draftTasks[task.id].owner"
            :data-testid="'backlog-edit-task-owner-' + task.id" />
        </fieldset>
      </details>

      <details>
        <summary>用例关联（{{ tests.length }}）</summary>
        <div v-for="test in tests" :key="test.id" class="edit-test" :data-testid="'backlog-edit-test-' + test.id">
          <p class="small"><code>{{ test.id }}</code> {{ test.title }}</p>
          <label v-for="story in stories" :key="story.id" class="inline">
            <input type="checkbox" :checked="(draftTests[test.id] || []).includes(story.id)"
              :data-testid="'backlog-edit-test-' + test.id + '-' + story.id" @change="toggleStory(test.id, story.id)" />
            {{ story.id }}
          </label>
        </div>
      </details>
    </div>
  </section>
</template>

<style scoped>
.backlog-edits { margin-top: 12px; }
.backlog-edits h5 { margin: 0; padding: 6px 0; color: var(--tx-7); font-size: 12px; }
.edits-status { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; margin: 4px 0; }
.edits-status code { overflow-wrap: anywhere; }
.edits-error { color:var(--err-2); }
.edits-actions { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; margin: 8px 0; }
.edits-check { margin-top: 6px; overflow-wrap: anywhere; }
.edits-check h6 { margin: 6px 0 2px; font-size: 12px; color: var(--tx-7); }
.edits-check ul { margin: 0; padding-inline-start: 18px; }
.edits-check li code { margin-inline-end: 6px; }
.edits-forms { margin-top: 8px; }
.edits-forms details { margin-top: 6px; }
.edit-story, .edit-task { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 4px 10px; margin: 6px 0; border: 1px solid var(--line-e); padding: 6px 8px; }
.edit-story legend, .edit-task legend { padding: 0 4px; }
.edit-story label, .edit-task label { color: var(--tx-7); font-size: 11px; align-self: center; }
.edit-story input, .edit-task input, .edit-task select { min-width: 0; padding: 3px 6px; font: inherit; }
.edit-test { border-top: 1px solid var(--line-e); padding: 4px 0; }
.edit-test .inline { margin-inline-end: 10px; }
</style>
