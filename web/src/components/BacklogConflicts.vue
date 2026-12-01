<script setup>
import { computed, ref } from 'vue';
import { api } from '../api.js';
import { S, refresh } from '../store.js';

// 待确认项（US-017，issue #159）：PRD 与 AT 对同一条规则写了两套口径。
// 阻塞项没答复就不许发起执行；建议项只记录，不拦。答复落成一条事实，
// 原上传文件不改写——所以这里只提交裁决文字，不回写 PRD 或 AT。
const props = defineProps({
  projectId: { type: String, required: true },
  unitId: { type: String, required: true },
  generationId: { type: String, required: true },
  conflicts: { type: Array, default: () => [] },
});

const canAnswer = computed(() => S.acts.includes('answerBacklogConflict'));
const open = computed(() => props.conflicts.filter(conflict => conflict.status !== 'closed'));
const closed = computed(() => props.conflicts.filter(conflict => conflict.status === 'closed'));
const blocking = computed(() => open.value.filter(conflict => conflict.blocking));
const drafts = ref({});
const answering = ref('');
const error = ref('');

const partyName = { prd: 'PRD', at: 'AT' };

async function answer(conflict) {
  const text = (drafts.value[conflict.id] || '').trim();
  if (!canAnswer.value || answering.value || !text) return;
  answering.value = conflict.id;
  error.value = '';
  try {
    await api.answerBacklogConflict(props.projectId, props.unitId, props.generationId, conflict.id, text);
    drafts.value = { ...drafts.value, [conflict.id]: '' };
    await refresh();
  } catch (e) {
    error.value = e.message;
  } finally {
    answering.value = '';
  }
}
</script>

<template>
  <section class="backlog-conflicts" aria-labelledby="backlog-conflicts-heading" data-testid="backlog-conflicts">
    <h5 id="backlog-conflicts-heading">待确认项</h5>
    <p v-if="blocking.length" class="conflict-blocking" role="status" data-testid="backlog-conflicts-blocking">
      还有 {{ blocking.length }} 条阻塞待确认项没有答复，发起执行会被拦下。
    </p>
    <p v-else-if="!open.length" class="small muted" data-testid="backlog-conflicts-clear">没有待答复的口径冲突。</p>
    <p v-if="error" class="conflict-error" role="alert">{{ error }}</p>

    <article v-for="conflict in open" :key="conflict.id" class="conflict-entry"
      :data-testid="'backlog-conflict-' + conflict.id">
      <h6>
        <code>{{ conflict.id }}</code> {{ conflict.rule }}
        <span class="tag" :class="conflict.blocking ? 't-err' : 't-warn'">{{ conflict.blocking ? '阻塞' : '建议' }}</span>
      </h6>
      <p class="small conflict-reason">{{ conflict.reason }}</p>
      <dl class="conflict-sides">
        <dt>{{ partyName[conflict.prd.kind] || conflict.prd.kind }} 第 {{ conflict.prd.line }} 行</dt>
        <dd><pre>{{ conflict.prd.text }}</pre></dd>
        <dt>{{ partyName[conflict.at.kind] || conflict.at.kind }} 第 {{ conflict.at.line }} 行</dt>
        <dd><pre>{{ conflict.at.text }}</pre></dd>
        <dt>受影响 Story</dt>
        <dd>{{ conflict.storyIds?.join('、') || '—' }}</dd>
      </dl>
      <div v-if="canAnswer" class="conflict-answer">
        <label :for="'conflict-answer-' + conflict.id">答复（写清按哪边执行）</label>
        <textarea :id="'conflict-answer-' + conflict.id" v-model="drafts[conflict.id]" rows="2"
          :data-testid="'conflict-answer-input-' + conflict.id" />
        <button type="button" class="btn small primary" :disabled="answering === conflict.id || !(drafts[conflict.id] || '').trim()"
          :data-testid="'conflict-answer-save-' + conflict.id" @click="answer(conflict)">
          {{ answering === conflict.id ? '保存中…' : '保存答复' }}
        </button>
      </div>
      <p v-else class="small muted">由 BA 或 PA 裁决后在页面集中答复。</p>
    </article>

    <div v-if="closed.length" class="conflict-closed">
      <h6>已答复</h6>
      <ul>
        <li v-for="conflict in closed" :key="conflict.id" :data-testid="'backlog-conflict-closed-' + conflict.id">
          <code>{{ conflict.id }}</code> {{ conflict.rule }}
          <p class="small muted">{{ conflict.reason }}</p>
        </li>
      </ul>
    </div>
  </section>
</template>

<style scoped>
.backlog-conflicts { margin-top: 12px; }
.backlog-conflicts h5 { margin: 0; padding: 6px 0; color: var(--tx-7); font-size: 12px; }
.conflict-blocking { color: var(--err); }
.conflict-error { color: var(--err); }
.conflict-entry { border-top: 1px solid var(--line-e); padding: 8px 0 10px; overflow-wrap: anywhere; }
.conflict-entry h6 { margin: 0; font-size: 13px; }
.conflict-entry h6 code { margin-inline-end: 6px; }
.conflict-reason { margin: 4px 0; white-space: pre-wrap; }
.conflict-sides { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 2px 10px; margin: 6px 0; }
.conflict-sides dt { color: var(--tx-7); }
.conflict-sides dd { margin: 0; white-space: pre-wrap; }
.conflict-sides pre { margin: 0; padding: 4px 6px; white-space: pre-wrap; background: var(--bg-panel); color: var(--tx-1); }
.conflict-answer { display: flex; flex-wrap: wrap; gap: 6px; align-items: end; }
.conflict-answer label { flex-basis: 100%; color: var(--tx-7); font-size: 11px; }
.conflict-answer textarea { flex: 1 1 16rem; min-width: 0; padding: 4px 6px; font: inherit; }
.conflict-closed { margin-top: 8px; }
.conflict-closed h6 { margin: 0; font-size: 12px; color: var(--tx-7); }
.conflict-closed ul { margin: 4px 0 0; padding-inline-start: 18px; }
.conflict-closed p { margin: 2px 0 6px; white-space: pre-wrap; }
</style>
