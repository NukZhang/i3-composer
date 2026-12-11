<script setup>
import { computed, onUnmounted, ref } from 'vue';
import { api } from '../api.js';

// Test List（#157）：每条用例带测试 ID、关联 Story、AT/PRD 依据与 Given/When/Then。
// 依据段落回到生成时锁定的快照（#158），换版后不拿新正文顶替。
const props = defineProps({
  projectId: { type: String, required: true },
  unitId: { type: String, required: true },
  generationId: { type: String, required: true },
  snapshotSeq: { type: Number, required: true },
  draft: { type: Object, required: true },
});

const sourceNames = { brd: '项目 BRD', prd: 'PRD', ad: 'AD', at: 'AT', proto: '原型' };
const list = computed(() => props.draft.tests || []);
const gaps = computed(() => props.draft.gaps || []);
const staleStories = computed(() => props.draft.staleStories || []);
const pendingLabel = computed(() => {
  if (props.draft.confirmable === false) return '判不了：草稿里有引用已失效，Test List 暂不可作为验收依据';
  return '引用可在锁定输入上重新算出';
});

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
    reader.value = view.stale ? { key, error: '判不了，' + view.reason } : { key, text: view.text };
  } catch (error) {
    if (!request.signal.aborted) reader.value = { key, error: error.message };
  }
}

onUnmounted(() => sourceRequest?.abort());
</script>

<template>
  <section class="backlog-tests" aria-labelledby="backlog-tests-heading" data-testid="backlog-tests">
    <h5 id="backlog-tests-heading">AT 验收用例</h5>
    <p class="small" :class="draft.confirmable === false ? 'tests-pending' : 'muted'"
      data-testid="backlog-tests-confirmable" role="status">{{ pendingLabel }}</p>
    <p v-if="!list.length" class="small muted">这份草稿没有可列出的验收用例。</p>
    <article v-for="test in list" :key="test.id" class="test-entry" :data-testid="'backlog-test-' + test.id">
      <h6>
        <code>{{ test.id }}</code> {{ test.title }}
        <!-- #157：只能人工验证的用例明确标出，不伪装成自动通过。 -->
        <span v-if="test.manual" class="tag t-warn" title="这条用例无法自动跑，需人工验证，不算自动通过">人工验证</span>
      </h6>
      <p v-if="test.manual && test.manualReason?.trim()" class="small muted manual-reason">原因：{{ test.manualReason }}</p>
      <p v-else-if="test.manual" class="small tests-pending manual-reason">请补充采用人工验证的原因。</p>
      <dl class="test-fields">
        <template v-if="test.type || test.data || test.expected">
          <dt v-if="test.type">类型</dt><dd v-if="test.type">{{ test.type }}</dd>
          <dt v-if="test.data">数据需求</dt><dd v-if="test.data">{{ test.data }}</dd>
          <dt v-if="test.expected">预期结果</dt><dd v-if="test.expected">{{ test.expected }}</dd>
        </template>
        <dt>Given</dt><dd>{{ test.given || '—' }}</dd>
        <dt>When</dt><dd>{{ test.when || '—' }}</dd>
        <dt>Then</dt><dd>{{ test.then || '—' }}</dd>
        <dt>关联 Story</dt><dd>{{ test.storyIds?.join('、') || '未关联' }}</dd>
      </dl>
      <ul v-if="test.sources?.length" class="source-refs" aria-label="用例依据">
        <li v-for="(source, index) in test.sources" :key="index">
          <button type="button" class="btn small source-open" :aria-expanded="reader?.key === sourceKey(source)"
            :data-testid="'test-source-' + test.id + '-' + index" @click="readSource(source)">
            {{ sourceNames[source.kind] || source.kind }} {{ source.version }} ·
            第 {{ source.startLine }}<template v-if="source.endLine !== source.startLine">–{{ source.endLine }}</template> 行
          </button>
          <template v-if="reader?.key === sourceKey(source)">
            <p v-if="reader.loading" class="small muted" role="status">正在读取锁定段落…</p>
            <p v-else-if="reader.error" class="small test-error" role="alert">{{ reader.error }}</p>
            <pre v-else aria-label="用例依据段落" tabindex="0">{{ reader.text }}</pre>
          </template>
        </li>
      </ul>
    </article>
    <div v-if="gaps.length" class="draft-group">
      <h5>验收映射缺口</h5>
      <ul class="draft-gaps">
        <li v-for="(gap, index) in gaps" :key="index">
          <code v-if="gap.storyId">{{ gap.storyId }}</code>
          <code v-if="gap.testId">{{ gap.testId }}</code>
          {{ gap.reason }}
          <span v-if="staleStories.includes(gap.storyId)" class="small muted">（该 Story 引用失效，见 Story 列表）</span>
        </li>
      </ul>
    </div>
  </section>
</template>

<style scoped>
.backlog-tests { margin-top: 12px; }
.backlog-tests h5 { margin: 0; padding: 6px 0; color: var(--tx-7); font-size: 12px; }
.tests-pending { color:var(--err-2); }
.test-entry { border-top: 1px solid var(--line-e); padding: 8px 0 10px; overflow-wrap: anywhere; }
.test-entry h6 { margin: 0; font-size: 13px; }
.test-entry h6 code { margin-inline-end: 6px; }
.test-fields { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 2px 10px; margin: 6px 0; }
.test-fields dt { color: var(--tx-7); }
.test-fields dd { margin: 0; white-space: pre-wrap; }
.source-refs, .draft-gaps { margin: 6px 0 0; padding-inline-start: 18px; overflow-wrap: anywhere; }
.source-refs { color: var(--tx-7); font-size: 11px; }
.source-open { text-align: start; white-space: normal; overflow-wrap: anywhere; }
.source-open[aria-expanded="true"] { border-color: var(--accent); }
.source-refs pre { max-height: 14rem; overflow: auto; margin: 4px 0 0; padding: 6px; white-space: pre-wrap; background: var(--bg-panel); color: var(--tx-1); font-size: 12px; }
.test-error { color:var(--err-2); }
.manual-reason { margin: 2px 0 4px; }
.draft-gaps code { margin-inline-end: 6px; }
</style>
