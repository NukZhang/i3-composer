<script setup>
defineProps({
  actions: { type: Array, required: true },
});

const labels = {
  'draft.edited': '修改草稿',
  'draft.confirmed': '确认草稿',
  'draft.rejected': '驳回草稿',
  'generation.retried': '重试生成草稿',
  'run.retried': '重试失败节点',
  'runtime.retried': '重试启动实例',
  'run.dispatch-retried': '重试调度',
  'contract.confirmed': '确认执行契约',
  'manual.recorded': '保存人工验收结果',
};
const clock = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'medium' });
function formatTime(value) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? '判不了' : clock.format(date);
}
</script>

<template>
  <section aria-label="人工操作">
    <h3>人工操作</h3>
    <p v-if="!actions.length" class="small muted">暂无可核对的人工操作。</p>
    <ol v-else class="audit-actions">
      <li v-for="action in actions" :key="action.seq" :data-fact-seq="action.seq">
        <div class="row wrap action-heading">
          <strong>{{ labels[action.kind] || action.kind }}</strong>
          <span class="small muted">账本 #{{ action.seq }}</span>
        </div>
        <dl>
          <dt>操作角色</dt><dd>{{ action.role || '判不了' }}</dd>
          <dt>操作时间</dt><dd><time :datetime="action.at">{{ formatTime(action.at) }}</time></dd>
          <dt>操作前</dt><dd><code>{{ action.before || '判不了' }}</code></dd>
          <dt>操作后</dt><dd><code>{{ action.after || '判不了' }}</code></dd>
          <dt>操作意见</dt><dd>{{ action.opinion || '判不了' }}</dd>
        </dl>
      </li>
    </ol>
  </section>
</template>

<style scoped>
h3 { font-size: 14px; margin: 12px 0 6px; }
.audit-actions { list-style: none; margin: 0; padding: 0; }
.audit-actions li { border-inline-start: 2px solid var(--line-e); padding: 8px; }
.audit-actions li + li { border-block-start: 1px solid var(--line-e); }
.action-heading { gap: 4px 10px; }
dl { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 4px 10px; margin: 6px 0 0; }
dd { margin: 0; overflow-wrap: anywhere; white-space: pre-wrap; }
</style>
