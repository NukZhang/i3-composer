<script setup>
import { computed, useId } from 'vue';

const props = defineProps({ disabled: Boolean, submitting: Boolean });
const reason = defineModel({ type: String, default: '' });
const emit = defineEmits(['resolve']);
const reasonId = useId();
const canSubmit = computed(() => !props.disabled && !props.submitting && !!reason.value.trim());

function submit(resolution) {
  if (canSubmit.value) emit('resolve', resolution, reason.value.trim());
}
</script>

<template>
  <form class="row wrap decision-actions" @submit.prevent="submit('approved')">
    <label class="small" :for="reasonId">拍板理由（必填）</label>
    <input :id="reasonId" v-model="reason" class="decision-reason" type="text" maxlength="200"
      autocomplete="off" placeholder="为什么批准或驳回，事后要能复核" :disabled="disabled || submitting" />
    <button type="submit" class="btn small primary" :disabled="!canSubmit">批准</button>
    <button type="button" class="btn small danger" :disabled="!canSubmit" @click="submit('rejected')">驳回</button>
    <span v-if="submitting" class="small muted" role="status">正在落账…</span>
    <slot />
  </form>
</template>

<style scoped>
.decision-actions { margin-top: 8px; gap: 6px; }
label { color: var(--tx-7); white-space: nowrap; }
.decision-reason { flex: 1 1 220px; min-width: 0; padding: 5px 9px; font-size: 12px; }
:is(button, input):focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
</style>
