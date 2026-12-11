<script setup>
import { computed } from 'vue';

// 工作项执行状态（US-019，issue #161）。
//
// 这一块只说「推进到哪儿、卡在哪、下一步做什么」，判据全在服务端：
// 阶段、当前执行节点、负责方、最近更新时间、可执行动作。页面不自己按 run/st 再拼一遍——
// 需求池那一列与这里读的是同一个结论，两边说法不一致就说明服务端投影出了问题，该修投影而不是改显示。
const props = defineProps({
  status: { type: Object, required: true },
  busy: { type: Boolean, default: false },
  canRun: { type: Boolean, default: true },
});
const emit = defineEmits(['action']);

const phaseCls = computed(() => {
  switch (props.status.phase) {
    case 'done': return 't-ok';
    case 'doing': return 't-info';
    case 'stuck': return 't-err';
    default: return 't-gray';
  }
});
const unknown = computed(() => props.status.unknown || []);

// 动作的 reason 非空表示「现在不能点」或「由谁来做」，这里如实显示，不藏按钮。
function actionDisabled(action) {
  if (props.busy) return true;
  if (action.key === 'run' && !props.canRun) return true;
  return !!(action.reason && !action.key.startsWith('readonly'));
}
</script>

<template>
  <div class="card item-status" data-testid="item-status">
    <div class="ch">
      <h3>执行状态</h3>
      <span class="spacer" style="flex: 1" />
      <span v-if="status.readOnly" class="tag t-warn" data-testid="item-status-readonly">历史只读</span>
    </div>
    <div class="row wrap status-head">
      <span class="tag" :class="phaseCls" data-testid="item-status-phase">{{ status.phaseText }}</span>
      <span class="small" data-testid="item-status-node">{{ status.node }}</span>
      <span class="small muted" data-testid="item-status-owner">负责方 {{ status.responsible }}</span>
      <span class="small muted" data-testid="item-status-updated">最近更新 {{ status.updatedAt }}</span>
    </div>
    <p v-if="status.reason" class="small status-reason" data-testid="item-status-reason">{{ status.reason }}</p>
    <p class="small muted" data-testid="item-status-backlog">{{ status.backlog?.text || '判不了' }}</p>
    <p v-if="unknown.length" class="small t-warn" data-testid="item-status-unknown">
      判不了：{{ unknown.join('、') }}
    </p>

    <div v-if="status.actions?.length" class="row wrap status-actions">
      <template v-for="action in status.actions" :key="action.key">
        <button
          type="button"
          class="btn small"
          :class="{ primary: action.key === 'run' && !actionDisabled(action) }"
          :disabled="actionDisabled(action)"
          :data-testid="'item-action-' + action.key"
          @click="emit('action', action.key)"
        >{{ action.label }}</button>
        <span v-if="action.reason" class="small muted" :data-testid="'item-action-reason-' + action.key">{{ action.reason }}</span>
      </template>
    </div>

    <!-- 逐步时间线：哪一步做完、正在做什么、卡在哪一步，一眼对齐。 -->
    <ol class="status-steps" data-testid="item-status-steps">
      <li v-for="step in status.steps || []" :key="step.index"
        :class="['status-step', step.state, { node: step.isNode }]"
        :data-testid="'item-status-step-' + step.index">
        <span class="dot">{{ step.state === 'done' ? '✓' : step.state === 'doing' ? '·' : step.state === 'blocked' ? '!' : step.state === 'stopped' ? '‖' : '' }}</span>
        <span>{{ step.title }}</span>
        <span v-if="step.isNode" class="tag t-gray step-node">当前节点</span>
      </li>
    </ol>
  </div>
</template>

<style scoped>
.item-status { padding: 11px 13px; }
.status-head { gap: 10px; align-items: center; margin-top: 4px; }
.status-reason { color:var(--err-2); margin: 4px 0; overflow-wrap: anywhere; }
.status-actions { gap: 8px; align-items: center; margin: 6px 0; }
.status-steps { list-style: none; margin: 8px 0 0; padding: 0; }
.status-step { display: flex; gap: 8px; align-items: center; padding: 3px 0; font-size: 12px; color: var(--tx-9); }
.status-step .dot { width: 14px; text-align: center; color: var(--tx-11); }
.status-step.done { color:var(--ok-tx); }
.status-step.doing { color: var(--info); }
.status-step.blocked { color:var(--err-2); }
.status-step.stopped { color:var(--warn-2); }
.status-step.node { font-weight: 600; }
.step-node { font-size: 9px; }
</style>
