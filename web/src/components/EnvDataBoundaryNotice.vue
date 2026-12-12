<script setup>
import { computed } from 'vue';
import { resolveDataBoundary } from '../envDataBoundary.js';

const props = defineProps({
  env: { type: String, default: 'test' },
  boundary: { type: Object, default: null },
  origin: { type: String, default: '' },
  remoteProvider: { type: String, default: '' },
  compact: { type: Boolean, default: false },
});

const info = computed(() => resolveDataBoundary({
  env: props.env,
  boundary: props.boundary,
  origin: props.origin,
  remoteProvider: props.remoteProvider,
}));
</script>

<template>
  <div
    class="env-boundary"
    :class="[`is-${info.tone}`, { 'is-compact': compact }]"
    role="note"
    :aria-label="info.envLabel + '数据隔离边界说明'"
    data-testid="env-data-boundary"
    :data-scope="info.scope"
  >
    <div class="env-boundary-head">
      <span class="tag env-boundary-badge" :class="info.tone === 'test' ? 't-info' : 't-ok'">
        {{ info.badge }}
      </span>
      <span class="tag t-gray env-boundary-iso">{{ info.isolationTag }}</span>
      <span class="env-boundary-storage small muted">{{ info.storageBackend }}</span>
      <span
        v-if="info.origin"
        class="env-boundary-origin mono small"
        data-testid="env-data-boundary-origin"
        title="同单元同环境换版本重启复用此固定预览域，保留浏览器 Cookie 与本地状态"
      >固定预览域 {{ info.origin }}</span>
    </div>
    <div class="env-boundary-summary small">{{ info.summary }}</div>
  </div>
</template>

<style scoped>
.env-boundary {
  width: 100%;
  max-width: 100%;
  min-width: 0;
  box-sizing: border-box;
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 11px;
  border-radius: 7px;
  border: 1px solid var(--line-info);
  background: var(--bg-info-soft);
  color: var(--tx-2);
}
.env-boundary.is-sit {
  border-color: var(--line-ok);
  background: var(--bg-ok-soft);
}
.env-boundary.is-compact {
  padding: 6px 10px;
  gap: 3px;
}
.env-boundary-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 5px 8px;
  min-width: 0;
  max-width: 100%;
}
.env-boundary-badge,
.env-boundary-iso {
  font-size: 9.5px;
  flex: 0 0 auto;
}
.env-boundary-storage {
  min-width: 0;
  overflow-wrap: anywhere;
}
.env-boundary-origin {
  font-size: 10.5px;
  color: var(--info);
  background: var(--bg-panel);
  border: 1px solid var(--line-e);
  border-radius: 5px;
  padding: 1px 6px;
  max-width: 100%;
  min-width: 0;
  overflow-wrap: anywhere;
  word-break: break-all;
}
.env-boundary.is-sit .env-boundary-origin {
  color: var(--ok-tx);
}
.env-boundary-summary {
  line-height: 1.5;
  color: var(--tx-2);
  min-width: 0;
  overflow-wrap: anywhere;
  word-break: break-word;
}
</style>
