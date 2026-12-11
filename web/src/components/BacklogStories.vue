<script setup>
import { computed, nextTick, onUnmounted, ref, watch } from 'vue';
import { api } from '../api.js';
import { ART } from '../derive.js';
import BacklogTasks from './BacklogTasks.vue';

const props = defineProps({
  projectId: { type: String, required: true },
  unitId: { type: String, required: true },
  generationId: { type: String, required: true },
  snapshotSeq: { type: Number, required: true },
  draft: { type: Object, required: true },
});

const stories = computed(() => props.draft.stories || []);
const selectedId = ref('');
const selected = computed(() => stories.value.find(story => story.id === selectedId.value) || stories.value[0]);
const tests = computed(() => props.draft.tests?.filter(test => test.storyIds?.includes(selected.value?.id)) || []);
const pending = computed(() => {
  const story = selected.value;
  if (!story) return [];
  return props.draft.gaps?.filter(gap => gap.storyId === story.id ||
    (!gap.storyId && story.acceptanceIds?.includes(gap.testId))) || [];
});

const reader = ref(null);
const detailHeading = ref(null);
let sourceRequest;
const sourceName = kind => kind === 'brd' ? '项目 BRD' : (ART[kind]?.n || kind);
const sourceKey = source => [source.kind, source.sourceSeq, source.startLine, source.endLine].join('/');
const storyTitle = id => stories.value.find(story => story.id === id)?.title;
// 「判不了」只用于引用失效（#158）：草稿本身还在，但依据已无法在锁定输入上重新算出。
const statusLabel = status => status === 'stale' ? '判不了' : status === 'draft' ? '草稿' : (status || '—');
const acceptance = story => story.acceptanceIds?.join('、') || '未关联';
// 来源 issue（005）：草稿不写这条对照，读取时按标题逐字匹配，
// 没有同名 issue 时后端给空值——页面说「无出处」，不说「未查到」。
const issueOf = story => (props.draft.storyIssues || {})[story.id] || null;
const issueHref = link => link && /^https?:\/\//i.test(link.url || '') ? link.url : '';

async function selectStory(id) {
  selectedId.value = id;
  await nextTick();
  detailHeading.value?.focus();
}

async function readSource(source) {
  sourceRequest?.abort();
  reader.value = null;
  if (!source) return;

  const request = new AbortController();
  sourceRequest = request;
  reader.value = { key: sourceKey(source), loading: true };
  try {
    const pin = await api.backlogSnapshotInput(props.projectId, props.unitId, props.snapshotSeq, source.kind, request.signal);
    if (request.signal.aborted) return;
    const matches = pin.kind === source.kind && pin.version === source.version &&
      pin.sourceSeq === source.sourceSeq && pin.digest === source.digest;
    const lines = typeof pin.text === 'string' ? pin.text.split('\n') : [];
    // 行号来自锁定版本。先核对事实与内容摘要，确保片段属于当前 Story。
    if (!matches || !Number.isInteger(source.startLine) || !Number.isInteger(source.endLine) ||
      source.startLine < 1 || source.endLine < source.startLine || source.endLine > lines.length) {
      throw new Error('判不了，来源与锁定段落对不上。');
    }
    reader.value = { key: sourceKey(source), text: lines.slice(source.startLine - 1, source.endLine).join('\n') };
  } catch (error) {
    if (!request.signal.aborted) reader.value = { key: sourceKey(source), error: error.message };
  }
}

watch(() => selected.value?.id, () => readSource(selected.value?.sources?.[0]), { immediate: true });
onUnmounted(() => sourceRequest?.abort());
</script>

<template>
  <div class="story-workbench">
    <h5>用户故事</h5>
    <p v-if="!selected" role="status" class="small muted">
      {{ draft.emptyReason || '这份草稿没有可拆出的 Story。' }}
    </p>
    <template v-else>
      <div class="story-table">
        <table class="tb" aria-label="Story 列表">
          <thead>
            <tr><th scope="col">编号与标题</th><th scope="col">角色、能力与价值</th><th scope="col">优先级</th><th scope="col">状态</th><th scope="col">验收引用</th><th scope="col">来源 issue</th></tr>
          </thead>
          <tbody>
            <tr v-for="story in stories" :key="story.id">
              <th scope="row">
                <button class="btn small story-select" type="button" :aria-pressed="selected.id === story.id" aria-controls="backlog-story-detail"
                  @click="selectStory(story.id)"><code>{{ story.id }}</code> {{ story.title }}</button>
              </th>
              <td class="story-summary">作为{{ story.role }}，我希望{{ story.capability }}，以便{{ story.value }}</td>
              <td>{{ story.priority || '未标注' }}</td>
              <td :class="{ 't-warn': story.status === 'stale' }">{{ statusLabel(story.status) }}</td>
              <td>{{ acceptance(story) }}</td>
              <td class="small" :data-testid="'story-source-' + story.id">
                <template v-if="issueOf(story)">
                  <a v-if="issueHref(issueOf(story))" :href="issueHref(issueOf(story))" target="_blank" rel="noopener noreferrer">
                    #{{ issueOf(story).number || issueOf(story).id }}
                  </a>
                  <span v-else>#{{ issueOf(story).number || issueOf(story).id }}</span>
                  <span v-if="issueOf(story).state === 'closed'" class="tag t-gray" style="margin-left: 4px">来源已关闭</span>
                </template>
                <span v-else class="muted">无出处</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <article id="backlog-story-detail" class="story-detail" aria-labelledby="backlog-story-title">
        <h6 id="backlog-story-title" ref="detailHeading" tabindex="-1"><code>{{ selected.id }}</code> {{ selected.title }}</h6>
        <dl class="story-fields">
          <dt>角色</dt><dd>{{ selected.role }}</dd>
          <dt>能力</dt><dd>{{ selected.capability }}</dd>
          <dt>价值</dt><dd>{{ selected.value }}</dd>
          <dt>优先级</dt><dd>{{ selected.priority || '未标注' }}</dd>
          <dt>状态</dt><dd :class="{ 't-warn': selected.status === 'stale' }">{{ statusLabel(selected.status) }}</dd>
          <template v-if="selected.staleReason">
            <dt>引用状态</dt><dd class="story-stale-reason" data-testid="backlog-story-stale-reason">{{ selected.staleReason }}</dd>
          </template>
          <dt>验收引用</dt><dd>{{ acceptance(selected) }}</dd>
        </dl>

        <section class="story-source" aria-label="来源段落">
          <div class="story-source-list">
            <button v-for="source in selected.sources" :key="sourceKey(source)" class="btn small" type="button"
              :aria-pressed="reader?.key === sourceKey(source)" @click="readSource(source)">
              查看来源 {{ sourceName(source.kind) }} {{ source.version }} · 第 {{ source.startLine }}<template v-if="source.endLine !== source.startLine">–{{ source.endLine }}</template> 行
            </button>
          </div>
          <p v-if="!selected.sources?.length" class="small muted">该 Story 缺少来源段落。</p>
          <p v-else-if="reader?.loading" class="small muted" role="status">正在读取锁定段落…</p>
          <p v-else-if="reader?.error" class="small story-error" role="alert">{{ reader.error }}</p>
          <pre v-else-if="reader" aria-label="锁定来源段落" tabindex="0">{{ reader.text }}</pre>
        </section>

        <dl class="story-relations">
          <div class="story-tasks">
            <dt>关联任务</dt>
            <dd>
              <BacklogTasks :project-id="projectId" :unit-id="unitId" :generation-id="generationId" :story-id="selected.id"
                :snapshot-seq="snapshotSeq" :stale-tasks="draft.staleTasks || []" />
            </dd>
          </div>
          <div>
            <dt>关联 Test List</dt>
            <dd v-if="tests.length"><ul><li v-for="test in tests" :key="test.id">{{ test.id }} {{ test.title }}</li></ul></dd>
            <dd v-else class="muted">—</dd>
          </div>
          <div>
            <dt>依赖 Story</dt>
            <dd v-if="selected.dependsOn?.length"><ul><li v-for="id in selected.dependsOn" :key="id">
              <button v-if="storyTitle(id)" class="btn small story-dependency" type="button" @click="selectStory(id)">
                <code>{{ id }}</code> {{ storyTitle(id) }}
              </button>
              <code v-else>{{ id }}</code>
            </li></ul></dd>
            <dd v-else class="muted">—</dd>
          </div>
          <div>
            <dt>待确认项</dt>
            <dd v-if="pending.length"><ul><li v-for="(gap, i) in pending" :key="i">
              <code v-if="gap.testId">{{ gap.testId }}</code> {{ gap.reason }}
            </li></ul></dd>
            <dd v-else class="muted">—</dd>
          </div>
        </dl>
      </article>
    </template>
  </div>
</template>

<style scoped>
.story-workbench { min-width: 0; }
.story-workbench h5 { margin: 0; padding: 6px 0; font-size: 12px; color: var(--tx-4); }
.story-table { overflow-x: auto; }
.story-table :deep(tbody th) { text-align: start; }
.story-summary { min-width: 20ch; max-width: 52ch; }
.story-select, .story-dependency { text-align: start; white-space: normal; overflow-wrap: anywhere; }
.story-select[aria-pressed="true"], .story-source button[aria-pressed="true"] { border-color: var(--accent); }
.story-detail { margin-top: 12px; padding: 12px 14px; background: var(--bg-inset); border: 1px solid var(--line-e); border-inline-start: 2px solid var(--accent); overflow-wrap: anywhere; }
.story-detail h6 { margin: 0 0 8px; font-size: 13px; }
.story-fields { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 3px 10px; margin: 0 0 10px; }
.story-fields dt, .story-relations dt { color: var(--tx-4); }
.story-fields dd, .story-relations dd { margin: 0; }
.story-source-list { display: flex; gap: 4px; flex-wrap: wrap; }
.story-source pre { max-height: 16rem; overflow: auto; padding: 8px; white-space: pre-wrap; background: var(--bg-panel); }
.story-error { color:var(--err-2); }
.story-stale-reason { color:var(--err-2); }
.story-relations { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr)); gap: 8px 18px; margin: 10px 0 0; }
.story-relations dt { font-weight: 600; }
.story-tasks { grid-column: 1 / -1; }
.story-relations ul { margin: 4px 0 0; padding-inline-start: 18px; }
</style>
