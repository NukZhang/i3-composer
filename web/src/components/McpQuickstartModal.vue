<script setup>
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import { icon } from '../icons.js';
import { toast } from '../store.js';
import {
  MCP_QUICKSTART_FILENAME,
  fetchMcpQuickstart,
  mcpQuickstartDownloadUrl,
  renderQuickstartMarkdown,
} from '../mcpAccess.js';

const props = defineProps({
  open: { type: Boolean, default: false },
});

const emit = defineEmits(['close']);

const markdown = ref('');
const loading = ref(false);
const error = ref('');
const copied = ref(false);

let abortCtrl = null;
let copyTimer = null;

const downloadUrl = mcpQuickstartDownloadUrl();
const renderedHtml = computed(() => (markdown.value ? renderQuickstartMarkdown(markdown.value) : ''));

function close() {
  emit('close');
}

function onKeydown(ev) {
  if (ev.key === 'Escape' && props.open) {
    ev.preventDefault();
    close();
  }
}

async function load(force = false) {
  if (!force && markdown.value) return;
  if (abortCtrl) abortCtrl.abort();
  abortCtrl = new AbortController();
  loading.value = true;
  error.value = '';
  try {
    markdown.value = await fetchMcpQuickstart({ signal: abortCtrl.signal });
  } catch (e) {
    if (e && e.name === 'AbortError') return;
    error.value = (e && e.message) || '读取快速开始指南失败';
  } finally {
    loading.value = false;
  }
}

async function copyMarkdown() {
  if (!markdown.value) return;
  try {
    await navigator.clipboard.writeText(markdown.value);
    copied.value = true;
    clearTimeout(copyTimer);
    copyTimer = setTimeout(() => { copied.value = false; }, 2000);
    toast('已复制指南全文', 'ok');
  } catch {
    toast('复制失败，请手动选中复制或直接下载文档', 'err');
  }
}

watch(
  () => props.open,
  (isOpen) => {
    if (typeof window !== 'undefined') {
      if (isOpen) {
        window.addEventListener('keydown', onKeydown);
      } else {
        window.removeEventListener('keydown', onKeydown);
      }
    }
    if (isOpen) {
      load(false);
    }
  },
  { immediate: true },
);

onBeforeUnmount(() => {
  if (typeof window !== 'undefined') {
    window.removeEventListener('keydown', onKeydown);
  }
  if (abortCtrl) abortCtrl.abort();
  clearTimeout(copyTimer);
});
</script>

<template>
  <Teleport to="body">
    <div
      v-if="open"
      class="qs-mask"
      role="dialog"
      aria-modal="true"
      aria-labelledby="mcp-quickstart-title"
      data-mcp-quickstart-modal
      @click.self="close"
    >
      <div class="qs-panel">
        <header class="qs-head">
          <div class="qs-title-wrap">
            <span class="qs-icon" v-html="icon('doc', 15)" />
            <h2 id="mcp-quickstart-title" class="qs-title">WorkBuddy × Ginloop · 快速开始指南</h2>
          </div>
          <div class="qs-actions">
            <button
              type="button"
              class="btn small"
              :disabled="!markdown"
              data-mcp-quickstart-copy
              @click="copyMarkdown"
            >
              <span v-html="icon(copied ? 'check' : 'list', 11)" />
              {{ copied ? '已复制' : '复制全文' }}
            </button>
            <a
              class="btn small primary"
              :href="downloadUrl"
              :download="MCP_QUICKSTART_FILENAME"
              data-mcp-quickstart-download
            >
              <span v-html="icon('doc', 11)" />
              下载文档 (.md)
            </a>
            <button
              type="button"
              class="btn small ghost qs-close"
              aria-label="关闭快速开始指南"
              data-mcp-quickstart-close
              @click="close"
            >×</button>
          </div>
        </header>

        <div class="qs-scroll">
          <p v-if="loading && !markdown" class="small muted qs-state" data-mcp-quickstart-loading>
            正在加载快速开始指南…
          </p>
          <div v-else-if="error" class="honest qs-state" role="alert" data-mcp-quickstart-error>
            <b>读不到快速开始指南。</b>{{ error }}
            <button type="button" class="btn small" style="margin-left: 8px" @click="load(true)">重试</button>
          </div>
          <article
            v-else
            class="pv qs-md"
            data-mcp-quickstart-body
            v-html="renderedHtml"
          />
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.qs-mask {
  position: fixed;
  inset: 0;
  z-index: 220;
  background: var(--mask);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 20px 16px;
}

.qs-panel {
  width: min(920px, 100%);
  max-height: min(88vh, 880px);
  display: flex;
  flex-direction: column;
  background: var(--bg-modal);
  border: 1px solid var(--line-g);
  border-radius: 12px;
  box-shadow: 0 22px 60px var(--shadow-1);
  overflow: hidden;
  min-width: 0;
}

.qs-head {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding: 12px 18px;
  background: var(--bg-top);
  border-bottom: 1px solid var(--line-b);
}

.qs-title-wrap {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.qs-icon {
  color: var(--accent);
  display: inline-flex;
  align-items: center;
}

.qs-title {
  margin: 0;
  font-size: 14.5px;
  font-weight: 650;
  color: var(--tx-1);
  line-height: 1.35;
}

.qs-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.qs-actions a.btn {
  text-decoration: none;
}

.qs-close {
  width: 28px;
  height: 26px;
  padding: 0;
  justify-content: center;
  font-size: 16px;
  line-height: 1;
}

.qs-scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
  background: var(--bg-panel);
}

.qs-state {
  margin: 22px 24px;
}

.qs-md {
  border-left: 0;
  background: transparent;
  padding: 22px 28px 34px;
  font-size: 13.5px;
  line-height: 1.78;
  color: var(--tx-3);
}

.qs-md :deep(h1) {
  font-size: 20px;
  line-height: 1.35;
  margin: 0 0 12px;
  padding-bottom: 10px;
  border-bottom: 1px solid var(--line-b);
  color: var(--tx-1);
}

.qs-md :deep(h2) {
  font-size: 16px;
  line-height: 1.4;
  margin: 22px 0 10px;
  padding-bottom: 5px;
  border-bottom: 1px solid var(--line-e);
  color: var(--tx-1b);
}

.qs-md :deep(h3) {
  font-size: 14px;
  line-height: 1.45;
  margin: 16px 0 8px;
  color: var(--tx-2);
}

.qs-md :deep(p) {
  margin: 8px 0;
  color: var(--tx-3);
}

.qs-md :deep(b),
.qs-md :deep(strong) {
  color: var(--tx-1);
  font-weight: 600;
}

.qs-md :deep(hr) {
  border: 0;
  border-top: 1px solid var(--line-b);
  margin: 18px 0;
}

.qs-md :deep(ol),
.qs-md :deep(ul) {
  margin: 8px 0;
  padding-left: 22px;
  color: var(--tx-3);
}

.qs-md :deep(li) {
  margin: 4px 0;
}

.qs-md :deep(li > ul) {
  margin: 4px 0 6px;
}

.qs-md :deep(code) {
  background: var(--bg-inline);
  border: 1px solid var(--line-e);
  padding: 1px 5px;
  border-radius: 4px;
  color: var(--accent-tx2);
  font-size: 12px;
}

.qs-md :deep(pre) {
  margin: 10px 0 14px;
  padding: 12px 14px;
  background: var(--bg-code);
  border: 1px solid var(--line-f);
  border-radius: 8px;
  overflow-x: auto;
  max-width: 100%;
  line-height: 1.55;
}

.qs-md :deep(pre code) {
  border: 0;
  background: transparent;
  padding: 0;
  color: var(--ok-code);
  font-size: 12px;
  white-space: pre;
}

.qs-md :deep(.md-table-wrap) {
  width: 100%;
  max-width: 100%;
  overflow-x: auto;
  margin: 12px 0 16px;
  border: 1px solid var(--line-b);
  border-radius: 8px;
}

.qs-md :deep(.md-table-wrap table) {
  display: table;
  width: 100%;
  min-width: 520px;
  margin: 0;
  border-collapse: collapse;
  font-size: 12.5px;
  line-height: 1.6;
}

.qs-md :deep(th),
.qs-md :deep(td) {
  border: 0;
  border-bottom: 1px solid var(--line-e);
  border-right: 1px solid var(--line-e);
  padding: 8px 10px;
  text-align: left;
  vertical-align: top;
}

.qs-md :deep(th:last-child),
.qs-md :deep(td:last-child) {
  border-right: 0;
}

.qs-md :deep(tr:last-child td) {
  border-bottom: 0;
}

.qs-md :deep(th) {
  background: var(--bg-th);
  color: var(--tx-2);
  font-weight: 600;
  white-space: nowrap;
}

.qs-md :deep(tr:nth-child(even) td) {
  background: var(--bg-inset);
}

.qs-md :deep(blockquote) {
  margin: 12px 0 14px;
  padding: 10px 14px;
  border-left: 3px solid var(--accent);
  border-radius: 0 8px 8px 0;
  background: var(--bg-inset);
  color: var(--tx-4);
}

.qs-md :deep(blockquote p:first-child),
.qs-md :deep(blockquote ul:first-child) {
  margin-top: 0;
}

.qs-md :deep(blockquote p:last-child),
.qs-md :deep(blockquote ul:last-child) {
  margin-bottom: 0;
}

.qs-md :deep(.md-callout-title) {
  font-size: 12px;
  font-weight: 700;
  margin-bottom: 4px;
  letter-spacing: 0.02em;
}

.qs-md :deep(.md-callout-tip) {
  border-left-color: var(--ok);
  background: var(--bg-ok-soft);
}

.qs-md :deep(.md-callout-tip .md-callout-title) {
  color: var(--ok-tx);
}

.qs-md :deep(.md-callout-important),
.qs-md :deep(.md-callout-warning) {
  border-left-color: var(--warn);
  background: var(--bg-warn-soft);
}

.qs-md :deep(.md-callout-important .md-callout-title),
.qs-md :deep(.md-callout-warning .md-callout-title) {
  color: var(--warn-2);
}

.qs-md :deep(.md-callout-note) {
  border-left-color: var(--info);
  background: var(--bg-info-soft);
}

.qs-md :deep(.md-callout-note .md-callout-title) {
  color: var(--info);
}

@media (max-width: 640px) {
  .qs-mask {
    padding: 8px;
  }
  .qs-panel {
    max-height: 94vh;
    border-radius: 10px;
  }
  .qs-head {
    padding: 10px 12px;
  }
  .qs-md {
    padding: 14px 14px 24px;
    font-size: 13px;
  }
}
</style>
