<script>
export function normalizedOpinion(value) {
  const text = value.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, '');
  if ([...text].length > 1000 || /[\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F-\u009F\uD800-\uDFFF]/u.test(text)) return '';
  return text;
}
</script>

<script setup>
import { useId } from 'vue';

defineProps({ disabled: { type: Boolean, default: false } });
const opinion = defineModel({ type: String, required: true });
const id = useId();
</script>

<template>
  <div class="backlog-opinion">
    <label :for="id">操作意见</label>
    <textarea :id="id" v-model="opinion" rows="2" required :disabled="disabled"
      :aria-describedby="id + '-hint'" :aria-invalid="opinion && !normalizedOpinion(opinion) ? 'true' : undefined" />
    <p :id="id + '-hint'" class="small" :class="opinion && !normalizedOpinion(opinion) ? 't-warn' : 'muted'">
      必填，1 至 1000 字。
    </p>
  </div>
</template>

<style scoped>
.backlog-opinion { display: grid; gap: 4px; max-width: 68ch; margin-block: 8px; }
.backlog-opinion textarea { width: 100%; box-sizing: border-box; resize: vertical; }
.backlog-opinion p { margin: 0; }
</style>
