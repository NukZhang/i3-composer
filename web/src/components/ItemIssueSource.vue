<script setup>
// 需求池「来源」列（Gitee #IL2RJ4）：说清这条工作项从哪来——
// i3 本机 / GitLab / GitHub——以及来源现在什么状态。
// 判据只用服务端给的那份来源摘要：没有来源就如实写「Ginloop 内创建」，不猜。
defineProps({ source: Object });

const PROVIDERS = { gitlab: 'GitLab', github: 'GitHub', gitee: 'Gitee' };

function isIssueWebURL(url) {
  return /^https?:\/\//i.test(url || '');
}

function providerName(provider) {
  return PROVIDERS[String(provider || '').toLowerCase()] || String(provider || '');
}
</script>

<template>
  <template v-if="source?.kind === 'issue'">
    <a v-if="isIssueWebURL(source.url)" :href="source.url" target="_blank" rel="noopener noreferrer"
      style="color: var(--info)" @click.stop>{{ source.number ? '#' + source.number : '仓库 Issue' }}</a>
    <span v-else>{{ source.number ? '#' + source.number : '仓库 Issue' }}</span>
    <div v-if="providerName(source.provider)" class="small muted" data-testid="issue-source-provider">
      {{ providerName(source.provider) }}<template v-if="source.repo"> · <span class="mono">{{ source.repo }}</span></template>
    </div>
    <div v-if="source.state === 'closed'"><span class="tag t-gray">来源已关闭</span></div>
    <div v-if="source.reason"><span class="tag t-warn">{{ source.reason }}</span></div>
  </template>
  <span v-else class="muted">Ginloop 内创建</span>
</template>
