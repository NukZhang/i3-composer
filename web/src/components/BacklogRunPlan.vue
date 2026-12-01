<script setup>
import { ref, watch } from 'vue';
import { api } from '../api.js';

const props = defineProps({
  projectId: { type: String, required: true },
  unitId: { type: String, required: true },
  generationId: { type: String, required: true },
  stories: { type: Array, required: true },
});

const environments = { dev: '开发', test: '测试' };
const inputNames = { brd: 'BRD', prd: 'PRD', ad: 'AD', at: 'AT', proto: '原型' };
const environment = ref('dev');
const excluded = ref([]);
const plan = ref(null);
const reading = ref(false);
const error = ref('');

watch([environment, excluded], () => {
  plan.value = null;
  error.value = '';
});

async function preview() {
  if (reading.value) return;
  reading.value = true;
  error.value = '';
  plan.value = null;
  try {
    plan.value = await api.backlogRunPlan(props.projectId, props.unitId, props.generationId, {
      environment: environment.value,
      excludedStoryIds: excluded.value,
    });
  } catch (e) {
    error.value = e.message;
  } finally {
    reading.value = false;
  }
}
</script>

<template>
  <details class="run-plan">
    <summary>自动跑通执行范围</summary>
    <form @submit.prevent="preview">
      <fieldset :disabled="reading">
        <label for="backlog-run-environment">目标环境</label>
        <select id="backlog-run-environment" v-model="environment">
          <option v-for="(label, value) in environments" :key="value" :value="value">{{ label }}</option>
        </select>
      </fieldset>
      <fieldset :disabled="reading">
        <legend>本轮排除的 Story</legend>
        <label v-for="story in stories" :key="story.id" class="story-option">
          <input v-model="excluded" type="checkbox" :value="story.id">
          <span><code>{{ story.id }}</code> {{ story.title }}</span>
        </label>
      </fieldset>
      <button class="btn small" type="submit" :disabled="reading">
        {{ reading ? '正在核对…' : '核对执行范围' }}
      </button>
    </form>
    <p v-if="error" class="small t-err" role="alert">{{ error }}</p>
    <dl v-if="plan" class="run-summary" aria-label="执行摘要">
      <dt>目标环境</dt><dd>{{ environments[plan.environment] }}</dd>
      <dt>Backlog 版本</dt><dd>确认 #{{ plan.confirmationSeq }}，快照 #{{ plan.snapshotSeq }}</dd>
      <dt>输入制品</dt>
      <dd>
        <ul>
          <li v-for="input in plan.inputs" :key="input.kind">{{ inputNames[input.kind] }} {{ input.version }}</li>
        </ul>
      </dd>
      <dt>本轮 Story</dt>
      <dd>
        <ul>
          <li v-for="story in plan.stories" :key="story.id">
            <code>{{ story.id }}</code> {{ story.title }} <span v-if="!story.included" class="muted">（已排除）</span>
          </li>
        </ul>
      </dd>
      <dt>自动测试</dt><dd>{{ plan.automaticTestIds.join('、') || '无' }}</dd>
      <dt>人工验证</dt><dd>{{ plan.manualTestIds.join('、') || '无' }}</dd>
      <dt>自动通过判据</dt>
      <dd>
        <ol>
          <li v-for="criterion in plan.successCriteria" :key="criterion">{{ criterion }}</li>
        </ol>
      </dd>
      <dt>执行边界</dt><dd>{{ plan.boundary }}</dd>
    </dl>
  </details>
</template>

<style scoped>
.run-plan { margin: 12px 0; border-block: 1px solid var(--line-e); padding: 8px 0; }
.run-plan summary { cursor: pointer; }
.run-plan form { display: grid; gap: 10px; justify-items: start; margin: 10px 0; }
.run-plan fieldset { min-width: 0; margin: 0; padding: 0; border: 0; }
.run-plan select { margin-inline-start: 8px; }
.story-option { display: flex; align-items: baseline; gap: 8px; overflow-wrap: anywhere; }
.story-option input { flex: none; width: auto; margin: 0; }
.run-summary { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 5px 12px; }
.run-summary dd { margin: 0; overflow-wrap: anywhere; }
.run-summary :is(ul, ol) { padding-inline-start: 16px; margin: 0; }
</style>
