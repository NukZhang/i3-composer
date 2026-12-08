<script setup>
import { ref } from 'vue';

defineProps({
  workers: { type: Array, default: () => [] },
  gitBaseline: { type: String, default: '' },
  canAdjust: Boolean,
});
const emit = defineEmits(['adjust']);
const selected = ref('');
</script>

<template>
  <section class="card">
    <div class="ch">
      <h3>Worker 作业</h3>
      <span class="tag t-gray">只读</span>
    </div>
    <p v-if="!workers.length" class="muted small">Worker 作业尚未接入。</p>
    <div v-for="worker in workers" :key="worker.id" class="worker">
      <button type="button" class="btn ghost worker-row" :aria-expanded="selected === worker.id"
              @click="selected = selected === worker.id ? '' : worker.id">
        <span>{{ worker.name }}</span>
        <span v-if="worker.status" class="tag t-gray">{{ worker.status }}</span>
      </button>
      <div v-if="selected === worker.id" class="worker-detail">
        <h4>只读转录</h4>
        <pre v-if="worker.transcript">{{ worker.transcript }}</pre>
        <p v-else class="muted small">转录不可用。</p>
        <h4>作业证据</h4>
        <pre v-if="worker.evidence">{{ worker.evidence }}</pre>
        <p v-else class="muted small">证据不可用。</p>
        <button type="button" class="btn small" :disabled="!canAdjust" @click="emit('adjust', worker.name)">
          让 SuperAgent 调整
        </button>
      </div>
    </div>
  </section>
  <section v-if="!workers.length" class="card">
    <div class="ch"><h3>作业证据</h3></div>
    <p class="muted small">当前会话没有可查看的 Worker 证据。</p>
  </section>
  <section class="card">
    <div class="ch"><h3>Git 基线</h3></div>
    <pre v-if="gitBaseline">{{ gitBaseline }}</pre>
    <p v-else class="muted small">当前会话未关联 Git 基线。</p>
  </section>
</template>

<style scoped>
p{ margin:0 }
h4{ font-size:inherit; margin:0 0 4px }
pre{ white-space:pre-wrap; overflow-wrap:anywhere; margin:0 }
.worker + .worker{ margin-top:8px }
.worker-row{ width:100%; justify-content:space-between; white-space:normal; text-align:left }
.worker-row[aria-expanded="true"]{ background:var(--bg-sel); border-color:var(--line-accent); color:var(--tx-0) }
.worker-detail{ margin-top:8px; padding:10px; background:var(--bg-inset); border:1px solid var(--line-c); border-radius:7px }
.worker-detail :is(pre,p){ margin-bottom:10px }
</style>
