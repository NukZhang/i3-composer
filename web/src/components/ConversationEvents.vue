<script setup>
defineProps({ events: { type: Array, required: true } });

const stateLabels = {
  queued: '已入队', claimed: '已开始处理',
  steered: '原轮已消费', completed: '已完成', failed: '失败',
};
</script>

<template>
  <ol class="session-events" aria-label="会话事件">
    <li v-for="event in events" :key="event.id" :data-event-type="event.type" :data-turn-id="event.turnId">
      <article v-if="event.type === 'text' && ['human', 'superagent'].includes(event.data.speaker)"
        class="event-message" :class="{ human: event.data.speaker === 'human' }">
        <div class="row wrap small event-meta">
          <strong>{{ event.data.speaker === 'human' ? '你' : 'SuperAgent' }}</strong>
          <span v-if="event.data.state === 'queued' || event.data.state === 'steered'" class="tag t-info">
            {{ stateLabels[event.data.state] }}
          </span>
        </div>
        <div v-if="event.data.text !== undefined">{{ event.data.text }}</div>
        <div v-else class="muted">当前身份仅可查看消息状态。</div>
      </article>
      <div v-else-if="event.type === 'progress'" class="event-detail small muted">
        SuperAgent {{ stateLabels[event.data.state] || event.data.state }}
      </div>
      <div v-else-if="event.type === 'error'" class="event-detail event-error small">
        {{ event.unknown ? '判不了' : '会话执行失败' }} <code>{{ event.data.code }}</code>
      </div>
      <div v-else-if="event.type === 'tool'" class="event-detail small">
        工具 {{ event.data.name }} · {{ stateLabels[event.data.state] || event.data.state }} <code>{{ event.data.evidenceId }}</code>
      </div>
      <div v-else-if="event.type === 'artifact'" class="event-detail small">
        制品 {{ event.data.kind }} <code>{{ event.data.artifactId }} {{ event.data.digest }}</code>
      </div>
      <div v-else-if="event.type === 'decision'" class="event-detail small">
        决策 {{ event.data.level }} · {{ event.data.state }} <code>{{ event.data.decisionId }}</code>
      </div>
      <div v-else class="event-detail small muted">此类会话事件暂不可显示。</div>
    </li>
  </ol>
</template>

<style scoped>
.session-events{ margin:0; padding:16px; list-style:none; display:grid; gap:12px }
.event-message{ border-left:2px solid var(--accent); padding-left:10px; white-space:pre-wrap; overflow-wrap:anywhere }
.event-message.human{ border-color:var(--info) }
.event-meta{ color:var(--tx-6); margin-bottom:3px }
.event-detail{ background:var(--bg-card); border:1px solid var(--line-c); border-radius:7px; padding:6px 9px; overflow-wrap:anywhere }
.event-error{ background:var(--bg-warn-soft); color:var(--warn-2); border-color:var(--line-warn2) }
</style>
