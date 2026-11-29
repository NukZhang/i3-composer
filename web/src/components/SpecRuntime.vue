<script setup>
import { ref } from 'vue';
import { api } from '../api.js';

const props = defineProps({
  unit: { type: String, required: true },
  commit: { type: String, required: true },
});

const fields = ref('{}');
const recordId = ref('');
const result = ref(null);
const error = ref('');
const pending = ref(false);

async function execute(action) {
  pending.value = true;
  result.value = null;
  error.value = '';
  try {
    const input = { action, commit: props.commit };
    if (action === 'register') {
      try {
        input.fields = JSON.parse(fields.value);
      } catch {
        throw new Error('请输入 JSON 字段对象，例如 {"name":"访客"}');
      }
    } else {
      input.recordId = recordId.value.trim();
    }
    result.value = await api.specPreview(props.unit, input);
    if (action === 'register' && result.value.status === 201) recordId.value = result.value.result.id;
  } catch (err) {
    error.value = err.message;
  } finally {
    pending.value = false;
  }
}
</script>

<template>
  <details class="card">
    <summary>运行验收实例 · {{ commit }}</summary>
    <div class="spec-test">
      <form @submit.prevent="execute('register')">
        <label for="spec-fixture">登记字段（JSON）</label>
        <textarea id="spec-fixture" v-model="fields" rows="3" class="mono" />
        <button type="submit" class="btn small" :disabled="pending">登记</button>
      </form>
      <form @submit.prevent="execute('lookup')">
        <label for="spec-record">登记编号</label>
        <input id="spec-record" v-model="recordId" />
        <button type="submit" class="btn small" :disabled="pending || !recordId.trim()">查询</button>
      </form>
    </div>
    <p v-if="error" role="alert">{{ error }}</p>
    <div v-if="result" role="status">
      HTTP {{ result.status }}
      <pre>{{ JSON.stringify(result.result, null, 2) }}</pre>
    </div>
  </details>
</template>

<style scoped>
.spec-test { display: flex; flex-wrap: wrap; gap: 12px; margin: 10px 0; }
.spec-test form { display: grid; align-content: start; gap: 6px; flex: 1 1 170px; }
.spec-test button { justify-self: start; }
pre { white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
