<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { NodeViewContent, NodeViewWrapper, nodeViewProps } from '@tiptap/vue-3';
import { isMermaidCode, renderMermaidSVG } from '../mermaidRender.js';

const props = defineProps(nodeViewProps);

const codeText = computed(() => props.node?.textContent || '');
const lang = computed(() => props.node?.attrs?.language || '');
const isMermaid = computed(() => isMermaidCode(lang.value, codeText.value));
const isEditable = computed(() => !!props.editor?.isEditable);

// 图表视图模式：默认只展示渲染后的流程图；编辑态可一键切分栏或源码修改。
const viewMode = ref('diagram'); // 'diagram' | 'split' | 'code'
const svgHtml = ref('');
const renderError = ref('');
const rendering = ref(false);
const isLight = ref(typeof document !== 'undefined' ? document.body.classList.contains('light') : true);

let timer = null;
let themeObserver = null;
let latestToken = 0;

async function doRender() {
  if (!isMermaid.value) {
    svgHtml.value = '';
    renderError.value = '';
    return;
  }
  const src = codeText.value.trim();
  if (!src) {
    svgHtml.value = '';
    renderError.value = '';
    return;
  }
  const token = ++latestToken;
  rendering.value = true;
  try {
    const svg = await renderMermaidSVG(src, isLight.value);
    if (token !== latestToken) return;
    svgHtml.value = svg;
    renderError.value = '';
  } catch (err) {
    if (token !== latestToken) return;
    renderError.value = err?.message ? String(err.message).split('\n')[0] : 'Mermaid 语法解析失败';
  } finally {
    if (token === latestToken) rendering.value = false;
  }
}

function scheduleRender(delay = 180) {
  if (timer) clearTimeout(timer);
  timer = setTimeout(doRender, delay);
}

watch([codeText, isMermaid, isLight], () => scheduleRender(160));

onMounted(() => {
  if (isMermaid.value) doRender();
  if (typeof MutationObserver !== 'undefined' && document.body) {
    themeObserver = new MutationObserver(() => {
      const next = document.body.classList.contains('light');
      if (next !== isLight.value) isLight.value = next;
    });
    themeObserver.observe(document.body, { attributes: true, attributeFilter: ['class'] });
  }
});

onBeforeUnmount(() => {
  if (timer) clearTimeout(timer);
  themeObserver?.disconnect();
});
</script>

<template>
  <NodeViewWrapper v-if="isMermaid" class="dm-mermaid-box" data-mermaid="true">
    <div class="dm-mermaid-bar" contenteditable="false">
      <span class="dm-mermaid-badge">Mermaid 流程图</span>
      <span v-if="rendering" class="dm-mermaid-hint">渲染中…</span>
      <span v-else-if="renderError" class="dm-mermaid-err" :title="renderError">语法待修正</span>
      <span class="dm-mermaid-spacer" />
      <div class="dm-mermaid-tabs">
        <button type="button" class="dm-mtab" :class="{ on: viewMode === 'diagram' }" @click="viewMode = 'diagram'">图表</button>
        <button v-if="isEditable" type="button" class="dm-mtab" :class="{ on: viewMode === 'split' }" @click="viewMode = 'split'">分栏</button>
        <button type="button" class="dm-mtab" :class="{ on: viewMode === 'code' }" @click="viewMode = 'code'">源码</button>
      </div>
    </div>

    <div class="dm-mermaid-grid" :class="{ split: viewMode === 'split' }">
      <!-- ProseMirror 代码内容节点始终挂载在 DOM 中，仅通过 v-show 切换，保证编辑与 Markdown 导出无损。 -->
      <pre v-show="viewMode !== 'diagram'" class="dm-mermaid-src"><NodeViewContent as="code" /></pre>

      <div v-show="viewMode !== 'code'" class="dm-mermaid-preview" contenteditable="false">
        <div v-if="renderError" class="dm-mermaid-errbox">
          <div class="dm-mermaid-errtitle">流程图渲染失败：{{ renderError }}</div>
          <button type="button" class="dm-mtab on" @click="viewMode = isEditable ? 'split' : 'code'">查看源码</button>
        </div>
        <div v-else-if="svgHtml" class="dm-mermaid-svg" v-html="svgHtml" />
        <div v-else class="dm-mermaid-empty">正在渲染流程图…</div>
      </div>
    </div>
  </NodeViewWrapper>

  <NodeViewWrapper v-else as="pre" class="dm-code-node">
    <NodeViewContent as="code" />
  </NodeViewWrapper>
</template>

<style scoped>
.dm-mermaid-box {
  margin: 0.7em 0;
  border: 1px solid var(--line-a);
  border-radius: 8px;
  background: var(--bg-inset);
  overflow: hidden;
}

.dm-mermaid-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 5px 10px;
  background: var(--bg-panel);
  border-bottom: 1px solid var(--line-e);
  font-size: 11px;
  user-select: none;
}

.dm-mermaid-badge {
  font-weight: 600;
  color: var(--info);
}

.dm-mermaid-hint {
  color: var(--tx-9);
  font-size: 10.5px;
}

.dm-mermaid-err {
  color:var(--err-2);
  font-size: 10.5px;
}

.dm-mermaid-spacer {
  flex: 1;
}

.dm-mermaid-tabs {
  display: inline-flex;
  gap: 2px;
  padding: 2px;
  border-radius: 5px;
  background: var(--bg-chip);
  border: 1px solid var(--line-a);
}

.dm-mtab {
  border: 0;
  background: transparent;
  color: var(--tx-7);
  font-size: 10.5px;
  padding: 2px 7px;
  border-radius: 4px;
  cursor: pointer;
}

.dm-mtab.on {
  background: var(--bg-el);
  color: var(--tx-1);
  font-weight: 550;
}

.dm-mermaid-grid.split {
  display: grid;
  grid-template-columns: minmax(220px, 1fr) minmax(260px, 1.3fr);
}

.dm-mermaid-src {
  margin: 0 !important;
  border: 0 !important;
  border-radius: 0 !important;
  padding: 12px 14px !important;
  background: var(--bg-code) !important;
  overflow: auto;
  font-size: 12px;
  line-height: 1.55;
}

.dm-mermaid-grid.split .dm-mermaid-src {
  border-right: 1px solid var(--line-e) !important;
}

.dm-mermaid-preview {
  padding: 14px 16px;
  background: var(--bg-scr);
  overflow-x: auto;
  min-height: 80px;
  display: flex;
  align-items: center;
  justify-content: center;
}

.dm-mermaid-svg {
  width: 100%;
  display: flex;
  justify-content: center;
}

.dm-mermaid-svg :deep(svg) {
  max-width: 100%;
  height: auto;
}

.dm-mermaid-empty {
  color: var(--tx-9);
  font-size: 12px;
}

.dm-mermaid-errbox {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 12px;
  border-radius: 6px;
  background: var(--bg-err-soft3, rgba(220, 38, 38, 0.08));
  color:var(--err-2);
  font-size: 11.5px;
}

.dm-mermaid-errtitle {
  word-break: break-word;
}
</style>
