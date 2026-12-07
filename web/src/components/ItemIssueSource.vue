<script setup>
defineProps({ source: Object });

function isIssueWebURL(url) {
  return /^https?:\/\//i.test(url || '');
}
</script>

<template>
  <template v-if="source?.kind === 'issue'">
    <a v-if="isIssueWebURL(source.url)" :href="source.url" target="_blank" rel="noopener noreferrer"
      style="color: var(--info)" @click.stop>{{ source.number ? '#' + source.number : '仓库 Issue' }}</a>
    <span v-else>{{ source.number ? '#' + source.number : '仓库 Issue' }}</span>
    <div v-if="source.state === 'closed'"><span class="tag t-gray">来源已关闭</span></div>
    <div v-if="source.reason"><span class="tag t-warn">{{ source.reason }}</span></div>
  </template>
  <span v-else class="muted">i3 内创建</span>
</template>
