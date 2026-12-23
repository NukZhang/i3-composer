<script setup>
// 可复用 Vue 3 错误边界（Gitee #IL5F7T）：
// 防止子组件在渲染或生命周期抛出未捕获异常时被 Vue 直接卸载成空白注释节点。
// 捕获异常后保留 console.error 完整堆栈，渲染清晰的中文兜底卡片并提供「重试」与
// 「强制刷新页面」操作；当外部切换项目、单元、页签或路由使 resetKey 变化时自动恢复。
import { onErrorCaptured, ref, watch } from 'vue';

const props = defineProps({
  // 切换项目、单元、交付物页签或视图路由时传入变化键值，自动清除旧错误状态，避免一次异常锁死整页。
  resetKey: { type: [String, Number], default: '' },
  scope: { type: String, default: '页面内容' },
  // 仅用于单测注入刷新回调；生产环境默认调用 window.location.reload()。
  onReload: { type: Function, default: null },
});

const captured = ref(null);

function formatError(err, info) {
  const name = (err && typeof err === 'object' && err.name) ? String(err.name) : 'Error';
  const rawMessage = (err && typeof err === 'object' && err.message)
    ? String(err.message)
    : String(err || '未知渲染异常');
  return {
    name,
    message: rawMessage,
    info: info ? String(info) : '',
  };
}

onErrorCaptured((err, _instance, info) => {
  console.error('[ErrorBoundary]', props.scope, info || '', err);
  captured.value = formatError(err, info);
  return false;
});

watch(() => props.resetKey, () => {
  if (captured.value) captured.value = null;
});

function retry() {
  captured.value = null;
}

function forceReload() {
  if (typeof props.onReload === 'function') {
    props.onReload();
    return;
  }
  if (typeof window !== 'undefined' && window.location && typeof window.location.reload === 'function') {
    window.location.reload();
  }
}
</script>

<template>
  <section
    v-if="captured"
    class="eb-card"
    role="alert"
    aria-live="assertive"
    data-testid="error-boundary"
  >
    <div class="eb-head">
      <span class="eb-badge" aria-hidden="true">!</span>
      <div>
        <h3 class="eb-title">{{ scope }}加载异常</h3>
        <p class="eb-hint">
          页面渲染或组件生命周期发生未捕获异常，可能是版本更新后的前端缓存未及时刷新，或当前视图数据触发了渲染错误。
        </p>
      </div>
    </div>
    <div class="eb-detail" data-testid="error-boundary-message">
      <code>{{ captured.name }}: {{ captured.message }}</code>
      <span v-if="captured.info" class="eb-info">触发阶段：{{ captured.info }}</span>
    </div>
    <div class="eb-actions">
      <button
        type="button"
        class="btn primary small"
        data-testid="error-boundary-reload"
        @click="forceReload"
      >强制刷新页面</button>
      <button
        type="button"
        class="btn small"
        data-testid="error-boundary-retry"
        @click="retry"
      >重试</button>
    </div>
  </section>
  <slot v-else />
</template>

<style scoped>
.eb-card {
  margin: 12px 0;
  padding: 16px 18px;
  border-radius: 10px;
  border: 1px solid var(--line-err);
  background: var(--bg-err-soft);
  color: var(--tx-0);
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.eb-head {
  display: flex;
  align-items: flex-start;
  gap: 10px;
}

.eb-badge {
  flex: 0 0 24px;
  width: 24px;
  height: 24px;
  border-radius: 50%;
  background: var(--bg-err-soft3);
  border: 1px solid var(--line-err3);
  color: var(--err);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-weight: 700;
  font-size: 13px;
  line-height: 1;
  margin-top: 1px;
}

.eb-title {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--tx-1);
}

.eb-hint {
  margin: 4px 0 0;
  font-size: 12px;
  color: var(--tx-5);
  line-height: 1.6;
}

.eb-detail {
  padding: 9px 12px;
  border-radius: 8px;
  border: 1px solid var(--line-f);
  background: var(--bg-code);
  display: flex;
  flex-direction: column;
  gap: 4px;
  overflow-x: auto;
}

.eb-detail code {
  font-size: 12px;
  color: var(--err-2);
  word-break: break-word;
}

.eb-info {
  font-size: 11px;
  color: var(--tx-8);
}

.eb-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
</style>
