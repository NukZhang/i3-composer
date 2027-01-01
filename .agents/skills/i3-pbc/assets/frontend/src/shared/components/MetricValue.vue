<script setup lang="ts">
defineProps<{ value?: number | null; unit?: string; dataComplete: boolean; emptyText?: string }>()
</script>
<template>
  <span v-if="dataComplete !== true" role="alert" class="metric-error">数据接入异常</span>
  <span v-else-if="value === null || value === undefined || Number.isNaN(value)">{{ emptyText || '-- / 无数据' }}</span>
  <span v-else>{{ value.toLocaleString() }}{{ unit }}</span>
</template>
<style scoped>
.metric-error { padding: 2px 6px; border: 1px solid currentColor; border-radius: 4px; }
</style>
