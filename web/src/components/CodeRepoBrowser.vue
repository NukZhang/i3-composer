<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import { icon } from '../icons.js';
import { buildVisibleTreeRows, detectFileMeta, formatFileSize, highlightSource } from '../codeHighlight.js';
import { md2html } from '../md.js';
import { renderMermaidBlocks } from '../mermaidRender.js';
import { toast } from '../store.js';
import { dddLayerMeta } from '../adStructure.js';

const props = defineProps({
  files: { type: Array, default: () => [] },
  readOnlyPaths: { type: Array, default: () => [] },
  selectedDocMeta: { type: Object, default: null },
  selectedPath: { type: String, default: '' },
  content: { type: String, default: '' },
  codeVersion: { type: String, default: '' },
  codeSource: { type: String, default: '' },
  derivedFrom: { type: Array, default: () => [] },
  // contract 是代码版本的契约引用（Gitee #IL2RJB）：代码 ← 契约 ← AD 的追溯链。
  contract: { type: Object, default: null },
  manualBase: { type: String, default: '' },
  changedCount: { type: Number, default: 0 },
  dirty: { type: Boolean, default: false },
  canEdit: { type: Boolean, default: false },
  disabled: { type: Boolean, default: false },
  headCommit: { type: Object, default: null },
  testResult: { type: Object, default: null },
  codeState: { type: String, default: '' },
  unitRepo: { type: Object, default: null },
});

const emit = defineEmits(['select', 'input', 'remove', 'open-doc']);

// 契约追溯的结论由纯函数给（web/src/adStructure.js），组件只负责显示。
const dddLayer = computed(() => dddLayerMeta(props.contract));

const searchQuery = ref('');
const expandedDirs = reactive({});
const activeLine = ref(0);
const editorEl = ref(null);
const markdownEl = ref(null);
const copiedPath = ref(false);
const copiedCode = ref(false);
const showSource = ref(false);
const isLightTheme = ref(typeof document !== 'undefined' && document.body.classList.contains('light'));

let themeObserver = null;
let mermaidRenderSeq = 0;

const treeData = computed(() => buildVisibleTreeRows(props.files, expandedDirs, searchQuery.value));
const readOnlySet = computed(() => new Set(props.readOnlyPaths || []));
const isReadOnlyDoc = computed(() => !!props.selectedDocMeta || readOnlySet.value.has(props.selectedPath));
const fileMeta = computed(() => detectFileMeta(props.selectedPath));
const isMarkdown = computed(() => fileMeta.value.id === 'markdown');
const showPreview = computed(() => isMarkdown.value && !showSource.value);
const markdownHtml = computed(() => (showPreview.value ? md2html(props.content) : ''));
const fileBaseName = computed(() => String(props.selectedPath || '').split('/').pop() || '');
const fileDirPath = computed(() => {
  const parts = String(props.selectedPath || '').split('/').filter(Boolean);
  return parts.length > 1 ? parts.slice(0, -1).join('/') + '/' : '';
});
const lineCount = computed(() => Math.max(1, String(props.content ?? '').split('\n').length));
const byteSize = computed(() => formatFileSize(props.content));
const highlightedHtml = computed(() => {
  const html = highlightSource(props.content, props.selectedPath);
  // 末尾补一个换行，确保末尾空行与 textarea 高度严格对齐。
  return String(props.content ?? '').endsWith('\n') ? `${html}\n` : html;
});

const allExpanded = computed(() => {
  const dirs = treeData.value.dirPaths;
  if (!dirs.length) return true;
  return dirs.every((d) => expandedDirs[d] !== false);
});

watch(() => props.selectedPath, (p) => {
  activeLine.value = 0;
  showSource.value = false;
  // 切换文件时自动展开其祖先目录，保持当前文件始终在目录树中可见。
  const parts = String(p || '').split('/').filter(Boolean);
  let cur = '';
  for (let i = 0; i < parts.length - 1; i++) {
    cur = cur ? `${cur}/${parts[i]}` : parts[i];
    expandedDirs[cur] = true;
  }
}, { immediate: true });

onMounted(() => {
  if (typeof document === 'undefined') return;
  isLightTheme.value = document.body.classList.contains('light');
  themeObserver = new MutationObserver(() => {
    isLightTheme.value = document.body.classList.contains('light');
  });
  themeObserver.observe(document.body, { attributes: true, attributeFilter: ['class'] });
});

onBeforeUnmount(() => {
  mermaidRenderSeq += 1;
  themeObserver?.disconnect();
  themeObserver = null;
});

watch(
  [showPreview, () => props.selectedPath, markdownHtml, isLightTheme],
  async ([previewOn]) => {
    const seq = ++mermaidRenderSeq;
    if (!previewOn) return;
    await nextTick();
    if (seq !== mermaidRenderSeq || !markdownEl.value) return;
    await renderMermaidBlocks(markdownEl.value, {
      theme: isLightTheme.value ? 'light' : 'dark',
      isStale: () => seq !== mermaidRenderSeq,
    });
  },
  { immediate: true, flush: 'post' },
);

function toggleDir(dirPath) {
  expandedDirs[dirPath] = expandedDirs[dirPath] === false;
}

function toggleAllDirs() {
  const next = !allExpanded.value;
  for (const d of treeData.value.dirPaths) expandedDirs[d] = next;
}

async function focusEditor() {
  if (isReadOnlyDoc.value) return;
  if (showPreview.value) {
    showSource.value = true;
    await nextTick();
  }
  editorEl.value?.focus();
}

function onTextareaInput(event) {
  if (isReadOnlyDoc.value || !props.canEdit || props.disabled) return;
  emit('input', event);
}

async function copyText(text, kind) {
  try {
    await navigator.clipboard.writeText(text);
    if (kind === 'path') {
      copiedPath.value = true;
      setTimeout(() => { copiedPath.value = false; }, 1400);
    } else {
      copiedCode.value = true;
      setTimeout(() => { copiedCode.value = false; }, 1400);
    }
    toast(kind === 'path' ? '已复制文件路径' : (isReadOnlyDoc.value ? '已复制工程文档全文' : '已复制文件全部源码'), 'ok');
  } catch {
    toast('复制失败，请手动选中复制', 'warn');
  }
}

function downloadFile() {
  const blob = new Blob([String(props.content ?? '')], { type: 'text/plain;charset=utf-8' });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = fileBaseName.value || 'source.txt';
  a.click();
  URL.revokeObjectURL(url);
}

const repoSyncSha = computed(() => props.unitRepo?.lastSync?.repoCommit || '');
const repoWebUrl = computed(() => props.unitRepo?.repo?.webUrl || props.unitRepo?.lastSync?.webUrl || '');
const repoBranch = computed(() => props.unitRepo?.repo?.branch || props.unitRepo?.lastSync?.branch || 'main');

const pipelineSteps = computed(() => {
  const head = props.headCommit;
  const test = props.testResult;
  const codeV = props.codeVersion;
  const committed = !!head && head.tree?.code === codeV;
  const tested = !!test && !!head && test.commit === head.no && test.pass === test.total;
  return [
    { n: '1', label: '源码', detail: props.codeSource || '待保存', state: codeV ? 'done' : '' },
    { n: '2', label: '提交', detail: committed ? head.no : '待提交', state: props.codeState === 'draft' ? 'doing' : (committed ? 'done' : '') },
    { n: '3', label: '自测', detail: test && head && test.commit === head.no ? `${test.pass}/${test.total}` : '待测', state: tested ? 'done' : '' },
    { n: '4', label: '镜像', detail: head?.digest ? head.digest.slice(7, 15) : '待构建', state: head?.digest ? 'done' : '' },
    { n: '5', label: '交付', detail: head?.tag || '待打 tag', state: head?.tag ? 'done' : '' },
  ];
});
</script>

<template>
  <div class="gl-browser" data-testid="code-ide">
    <!-- 左侧：GitLab 风格可折叠文件目录树 + 快速搜索 -->
    <aside class="gl-sidebar" data-testid="code-file-tree">
      <div class="gl-side-head">
        <span class="gl-side-title">
          <svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4">
            <rect x="2" y="2.5" width="12" height="11" rx="1.8" />
            <path d="M6 2.5v11" />
          </svg>
          文件
          <span class="gl-count">{{ treeData.matchedCount }}</span>
        </span>
        <button
          type="button"
          class="gl-icon-btn"
          :title="allExpanded ? '全部收起目录' : '全部展开目录'"
          @click="toggleAllDirs"
        >
          <svg width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5">
            <path v-if="allExpanded" d="M4 6l4-3 4 3M4 10l4 3 4-3" />
            <path v-else d="M4 4l4 3 4-3M4 12l4-3 4 3" />
          </svg>
        </button>
      </div>

      <div class="gl-search-wrap">
        <input
          v-model="searchQuery"
          type="text"
          class="gl-search"
          data-testid="code-file-search"
          placeholder="搜索文件 (*.vue, *.java...)"
          aria-label="搜索源码文件"
        />
        <button v-if="searchQuery" type="button" class="gl-search-clear" title="清空搜索" @click="searchQuery = ''">×</button>
      </div>

      <div class="gl-tree-list">
        <div v-if="!treeData.rows.length" class="gl-tree-empty">没有匹配的文件</div>
        <template v-for="row in treeData.rows" :key="row.kind + ':' + row.path">
          <button
            v-if="row.kind === 'dir'"
            type="button"
            class="gl-tree-row gl-tree-dir"
            :style="{ paddingLeft: (10 + row.depth * 14) + 'px' }"
            :title="row.path"
            @click="toggleDir(row.path)"
          >
            <span class="gl-chevron" :class="{ open: row.expanded }">›</span>
            <svg class="gl-folder-ico" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35">
              <path d="M1.8 4.2A1.4 1.4 0 013.2 2.8h3.1l1.4 1.6h5.1a1.4 1.4 0 011.4 1.4v6a1.4 1.4 0 01-1.4 1.4H3.2a1.4 1.4 0 01-1.4-1.4V4.2z" />
            </svg>
            <span class="gl-row-name">{{ row.name }}</span>
          </button>

          <button
            v-else
            type="button"
            class="gl-tree-row gl-tree-file"
            :class="{ on: row.path === selectedPath, readonly: readOnlySet.has(row.path) }"
            :style="{ paddingLeft: (22 + row.depth * 14) + 'px' }"
            :title="readOnlySet.has(row.path) ? row.path + '（工程文档 · 只读）' : row.path"
            @click="emit('select', row.path)"
          >
            <span class="gl-file-badge" :class="'ft-' + row.meta.tone">{{ row.meta.badge }}</span>
            <span class="gl-row-name">{{ row.name }}</span>
            <span v-if="readOnlySet.has(row.path)" class="gl-ro-tag">只读</span>
          </button>
        </template>
      </div>

      <div class="gl-side-foot">
        <span class="mono">CODE {{ codeVersion || '待保存' }}</span>
        <span class="muted">{{ readOnlyPaths.length ? '含 ' + readOnlyPaths.length + ' 份文档' : (codeSource || '手动编辑') }}</span>
      </div>
    </aside>

    <!-- 右侧：一体化紧凑头部（路径 + 元信息 + 操作 + 流水线）+ 最大化源码展示区 -->
    <section class="gl-main">
      <!-- GitLab 代码卡片（将原三层独立顶栏合并为 2 行紧凑页头，释放垂直空间给源码） -->
      <div class="gl-blob-card" data-testid="code-blob-card">
        <!-- 第 1 行：单行紧凑路径（目录自动省略，文件名始终完整）+ 元信息 + 全部文件操作 -->
        <div class="gl-blob-head">
          <div class="gl-head-left">
            <span class="gl-branch-pill mono" :title="'分支 ' + repoBranch + ' · CODE ' + (codeVersion || '草稿')">
              <span v-html="icon('git', 11)" />
              {{ repoBranch }}
            </span>
            <span class="gl-file-badge" :class="'ft-' + fileMeta.tone" :title="fileMeta.label">{{ fileMeta.badge }}</span>
            <nav class="gl-path-inline mono" aria-label="文件路径" :title="selectedPath">
              <span v-if="fileDirPath" class="gl-path-dir">{{ fileDirPath }}</span>
              <span class="gl-path-file">{{ fileBaseName }}</span>
            </nav>
            <button
              type="button"
              class="gl-icon-btn"
              :title="copiedPath ? '已复制路径' : '复制文件路径：' + selectedPath"
              @click="copyText(selectedPath, 'path')"
            >
              <span v-html="icon(copiedPath ? 'check' : 'copy', 12)" />
            </button>
            <span class="gl-blob-meta">{{ byteSize }} · {{ lineCount }} 行</span>
            <span v-if="isReadOnlyDoc" class="tag t-info gl-ro-badge" data-testid="repo-doc-readonly-badge">
              {{ selectedDocMeta?.kind === 'spec' ? 'Spec · 只读' : '文档 · 只读' }}
            </span>
            <span v-else-if="dirty" class="tag t-warn gl-ro-badge">未保存</span>
          </div>

          <div class="gl-blob-actions">
            <div v-if="isMarkdown" class="gl-view-switch" role="group" aria-label="Markdown 显示方式">
              <button type="button" class="gl-action-btn" :aria-pressed="showPreview" @click="showSource = false">预览</button>
              <button type="button" class="gl-action-btn" :aria-pressed="showSource" @click="showSource = true">源码</button>
            </div>
            <button
              v-if="isReadOnlyDoc && selectedDocMeta?.target"
              type="button"
              class="btn small primary"
              data-testid="repo-doc-jump-edit"
              :title="selectedDocMeta.actionTitle || '去对应页面编辑'"
              @click="emit('open-doc', selectedDocMeta)"
            >
              {{ selectedDocMeta.target.startsWith('item/') ? '去工作项详情 →' : '去对应页面编辑 →' }}
            </button>
            <button v-else-if="!isReadOnlyDoc && canEdit" type="button" class="gl-action-btn" :disabled="disabled" @click="focusEditor">编辑源码</button>
            <button type="button" class="gl-action-btn" :title="copiedCode ? '已复制' : '复制全文'" @click="copyText(content, 'code')">
              <span v-html="icon(copiedCode ? 'check' : 'copy', 12)" /> {{ copiedCode ? '已复制' : '复制' }}
            </button>
            <button type="button" class="gl-action-btn" title="下载当前文件" @click="downloadFile">下载</button>
            <button
              v-if="canEdit && !isReadOnlyDoc"
              type="button"
              class="gl-action-btn danger"
              :disabled="disabled"
              @click="emit('remove')"
            >
              删除此文件
            </button>
          </div>
        </div>

        <!-- 第 2 行：单行极简溯源/GitLab + 横向 5 步流水线状态条 -->
        <div class="gl-blob-subbar">
          <div class="gl-sub-left" :title="isReadOnlyDoc ? '与 GitLab 仓库同源 · 不进入代码草稿版本' : (derivedFrom.length ? '衍生自 ' + derivedFrom.map((d) => d.t.toUpperCase() + ' ' + d.v).join(' · ') : 'CODE ' + (codeVersion || '草稿'))">
            <span v-if="isReadOnlyDoc" class="gl-sub-text">
              {{ selectedDocMeta?.label ? selectedDocMeta.label + ' · ' : '' }}与 GitLab 同源 · 只读
            </span>
            <span v-else-if="derivedFrom.length" class="gl-sub-text">
              衍生自 {{ derivedFrom.map((d) => d.t.toUpperCase() + ' ' + d.v).join(' · ') }}
            </span>
            <span v-else-if="manualBase" class="gl-sub-text">
              改自 {{ manualBase }}（{{ changedCount }} 文件）
            </span>
            <span v-else class="gl-sub-text">CODE <b class="mono">{{ codeVersion || '草稿' }}</b></span>
            <!-- 契约追溯（Gitee #IL2RJB）：代码 ← 契约 ← AD，只放在既有溯源行里，不加新区域。 -->
            <span
              v-if="!isReadOnlyDoc"
              class="gl-sub-text"
              :class="'trace-' + dddLayer.tone"
              :title="dddLayer.detail"
              data-testid="code-contract-trace"
            >
              {{ dddLayer.used ? '契约 AD ' + contract.v : dddLayer.text }}
            </span>
            <a v-if="repoSyncSha && repoWebUrl" :href="repoWebUrl" target="_blank" rel="noopener" class="gl-sha-pill mono" title="在 GitLab 查看已同步提交">
              GitLab {{ repoSyncSha.slice(0, 7) }} ↗
            </a>
          </div>
          <div class="gl-pipe-strip" title="Dapr workflow 实时流水线投影">
            <span v-for="s in pipelineSteps" :key="s.n" class="gl-pipe-pill" :class="s.state" :title="s.label + '：' + s.detail">
              <span class="gl-pipe-dot">{{ s.state === 'done' ? '✓' : s.n }}</span>
              <span>{{ s.label }}</span>
              <span class="gl-pipe-det mono">{{ s.detail }}</span>
            </span>
          </div>
        </div>

        <article
          v-if="showPreview"
          :key="selectedPath"
          ref="markdownEl"
          class="pv gl-markdown"
          aria-label="Markdown 预览"
          tabindex="0"
          v-html="markdownHtml"
        />
        <div v-else class="gl-code-scroll">
          <div class="gl-code-grid" :style="{ minHeight: Math.max(460, lineCount * 20 + 24) + 'px' }">
            <div class="gl-gutter" aria-hidden="true">
              <div
                v-for="n in lineCount"
                :key="n"
                class="gl-ln"
                :class="{ active: activeLine === n }"
                @click="activeLine = activeLine === n ? 0 : n"
              >
                {{ n }}
              </div>
            </div>

            <div class="gl-canvas">
              <div
                v-if="activeLine > 0"
                class="gl-active-line-bg"
                :style="{ top: (12 + (activeLine - 1) * 20) + 'px' }"
              />
              <pre class="gl-pre" aria-hidden="true"><code class="hljs" v-html="highlightedHtml" /></pre>
              <textarea
                ref="editorEl"
                class="gl-textarea"
                :class="{ readonly: isReadOnlyDoc || !canEdit || disabled }"
                aria-label="源码内容"
                spellcheck="false"
                wrap="off"
                :value="content"
                :readonly="isReadOnlyDoc || !canEdit || disabled"
                @input="onTextareaInput"
              />
            </div>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.gl-browser {
  display: grid;
  grid-template-columns: clamp(184px, 24%, 242px) minmax(0, 1fr);
  gap: 10px;
  align-items: stretch;
  min-height: 600px;
  min-width: 0;
  max-width: 100%;
}

/* 左侧 GitLab 目录树 */
.gl-sidebar {
  background: var(--bg-card);
  border: 1px solid var(--line-a);
  border-radius: 10px;
  display: flex;
  flex-direction: column;
  min-width: 0;
  height: clamp(560px, calc(100vh - 200px), 840px);
  overflow: hidden;
}

.gl-side-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 10px 10px 8px 12px;
  border-bottom: 1px solid var(--line-e);
}

.gl-side-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  font-weight: 650;
  color: var(--tx-1);
}

.gl-count {
  font-size: 10.5px;
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--bg-inset);
  color: var(--tx-7);
}

.gl-search-wrap {
  position: relative;
  padding: 8px 10px;
  border-bottom: 1px solid var(--line-e);
}

.gl-search {
  width: 100%;
  box-sizing: border-box;
  height: 30px;
  padding: 0 24px 0 9px;
  border-radius: 6px;
  border: 1px solid var(--line-b);
  background: var(--bg-editor);
  color: var(--tx-1);
  font-size: 12px;
  outline: none;
  transition: border-color 0.15s;
}

.gl-search:focus {
  border-color: var(--info);
}

.gl-search-clear {
  position: absolute;
  right: 16px;
  top: 50%;
  transform: translateY(-50%);
  border: none;
  background: transparent;
  color: var(--tx-7);
  cursor: pointer;
  font-size: 14px;
  line-height: 1;
  padding: 2px;
}

.gl-tree-list {
  flex: 1;
  overflow: auto;
  padding: 6px 6px 10px;
}

.gl-tree-empty {
  padding: 18px 10px;
  text-align: center;
  font-size: 12px;
  color: var(--tx-8);
}

.gl-tree-row {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 6px;
  height: 30px;
  padding-right: 8px;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: var(--tx-2);
  font-size: 12.5px;
  text-align: left;
  cursor: pointer;
  transition: background 0.12s;
}

.gl-tree-row:hover {
  background: var(--bg-hover);
}

.gl-tree-file.on {
  background: rgba(59, 130, 246, 0.14);
  color: var(--tx-0);
  font-weight: 600;
}

.gl-chevron {
  display: inline-block;
  width: 10px;
  text-align: center;
  font-size: 13px;
  line-height: 1;
  color: var(--tx-8);
  transition: transform 0.12s;
  flex-shrink: 0;
}

.gl-chevron.open {
  transform: rotate(90deg);
}

.gl-folder-ico {
  color: var(--tx-7);
  flex-shrink: 0;
}

.gl-row-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.gl-ro-tag {
  margin-left: auto;
  flex-shrink: 0;
  font-size: 9px;
  line-height: 1.4;
  padding: 0 4px;
  border-radius: 3px;
  border: 1px solid var(--line-b);
  color: var(--tx-8);
  background: var(--bg-panel);
}

.gl-ro-badge {
  font-size: 10.5px;
}

.gl-side-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 7px 12px;
  border-top: 1px solid var(--line-e);
  background: var(--bg-panel);
  font-size: 11px;
  color: var(--tx-8);
}

/* 文件类型彩色小徽标（GitLab 配色风格） */
.gl-file-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 16px;
  padding: 0 3px;
  border-radius: 4px;
  font-size: 9px;
  font-weight: 700;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  flex-shrink: 0;
  letter-spacing: -0.02em;
}

.gl-file-badge.lg {
  min-width: 28px;
  height: 28px;
  border-radius: 7px;
  font-size: 12px;
}

.ft-xml { background: rgba(34, 197, 94, 0.16); color: #16a34a; }
.ft-html { background: rgba(239, 68, 68, 0.16); color: #dc2626; }
.ft-vue { background: rgba(16, 185, 129, 0.16); color: #059669; }
.ft-java { background: rgba(249, 115, 22, 0.16); color: #ea580c; }
.ft-js { background: rgba(234, 179, 8, 0.22); color: #a16207; }
.ft-ts { background: rgba(59, 130, 246, 0.16); color: #2563eb; }
.ft-json { background: rgba(20, 184, 166, 0.16); color: #0d9488; }
.ft-yml { background: rgba(168, 85, 247, 0.16); color: #7c3aed; }
.ft-go { background: rgba(6, 182, 212, 0.16); color: #0891b2; }
.ft-css { background: rgba(99, 102, 241, 0.16); color: #4f46e5; }
.ft-md { background: rgba(100, 116, 139, 0.18); color: #475569; }
.ft-sql { background: rgba(236, 72, 153, 0.16); color: #db2777; }
.ft-sh { background: rgba(34, 197, 94, 0.16); color: #15803d; }
.ft-plain { background: var(--bg-inset); color: var(--tx-7); }

/* 右侧主区域（与左侧目录树同高，空间全部交给源码展示） */
.gl-main {
  display: flex;
  flex-direction: column;
  min-width: 0;
  max-width: 100%;
  height: clamp(560px, calc(100vh - 200px), 840px);
}

.gl-branch-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 7px;
  border-radius: 5px;
  border: 1px solid var(--line-b);
  background: var(--bg-card);
  font-size: 11px;
  font-weight: 600;
  color: var(--tx-1);
  flex-shrink: 0;
}

.gl-path-inline {
  display: inline-flex;
  align-items: center;
  min-width: 0;
  font-size: 12px;
  white-space: nowrap;
  overflow: hidden;
}

.gl-path-dir {
  color: var(--tx-8);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
  flex-shrink: 1;
}

.gl-path-file {
  color: var(--tx-0);
  font-weight: 650;
  white-space: nowrap;
  flex-shrink: 0;
}

.gl-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border-radius: 5px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--tx-7);
  cursor: pointer;
  flex-shrink: 0;
}

.gl-icon-btn:hover {
  background: var(--bg-hover);
  border-color: var(--line-b);
  color: var(--tx-1);
}

.gl-sha-pill {
  display: inline-flex;
  align-items: center;
  padding: 0 5px;
  border-radius: 4px;
  border: 1px solid var(--line-b);
  background: var(--bg-card);
  color: var(--info);
  font-size: 10px;
  line-height: 17px;
  text-decoration: none;
  white-space: nowrap;
  flex-shrink: 0;
}

.gl-sha-pill:hover {
  border-color: var(--info);
}

.gl-pipe-strip {
  display: flex;
  align-items: center;
  flex-wrap: nowrap;
  gap: 4px;
  flex-shrink: 0;
}

.gl-pipe-pill {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 1px 6px;
  border-radius: 999px;
  border: 1px solid var(--line-b);
  background: var(--bg-card);
  font-size: 10px;
  line-height: 16px;
  color: var(--tx-7);
  white-space: nowrap;
}

.gl-pipe-pill.done {
  border-color: var(--line-ok);
  background: var(--bg-ok-soft);
  color:var(--ok-tx);
}

.gl-pipe-pill.doing {
  border-color: var(--line-warn);
  background: var(--bg-warn-soft);
  color:var(--warn-2);
}

.gl-pipe-dot {
  font-weight: 700;
  font-size: 9.5px;
}

.gl-pipe-det {
  opacity: 0.85;
  font-size: 9.5px;
}

/* GitLab 代码内容卡片 */
.gl-blob-card {
  flex: 1;
  min-height: 0;
  min-width: 0;
  max-width: 100%;
  background: var(--bg-editor);
  border: 1px solid var(--line-a);
  border-radius: 10px;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

.gl-blob-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 6px 8px;
  padding: 5px 10px;
  background: var(--bg-panel);
  border-bottom: 1px solid var(--line-e);
  flex-shrink: 0;
  min-width: 0;
}

.gl-head-left {
  display: flex;
  align-items: center;
  flex-wrap: nowrap;
  gap: 5px;
  min-width: 0;
  flex: 1 1 200px;
  overflow: hidden;
}

.gl-blob-subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: nowrap;
  gap: 8px;
  padding: 3px 10px;
  background: var(--bg-card);
  border-bottom: 1px solid var(--line-a);
  font-size: 10.5px;
  color: var(--tx-8);
  flex-shrink: 0;
  overflow-x: auto;
  scrollbar-width: none;
}

.gl-blob-subbar::-webkit-scrollbar {
  display: none;
}

.gl-sub-left {
  display: inline-flex;
  align-items: center;
  flex-wrap: nowrap;
  gap: 6px;
  min-width: 0;
  flex-shrink: 1;
  overflow: hidden;
}

.gl-sub-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

/* 契约追溯（Gitee #IL2RJB）：只用 app.css 的 token，深色与 body.light 都由 token 负责。 */
.gl-sub-text.trace-t-ok {
  color: var(--ok-tx);
}

.gl-sub-text.trace-t-warn {
  color: var(--warn-2);
}

.gl-sub-text.trace-t-gray {
  color: var(--tx-8);
}

.gl-blob-meta {
  font-size: 11px;
  color: var(--tx-8);
  white-space: nowrap;
  flex-shrink: 0;
}

.gl-blob-actions {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
  flex-shrink: 0;
  max-width: 100%;
}

.gl-view-switch {
  display: inline-flex;
  gap: 2px;
  padding: 2px;
  border-radius: 7px;
  background: var(--bg-inset);
}

.gl-view-switch .gl-action-btn {
  height: 22px;
  border-color: transparent;
  background: transparent;
}

.gl-view-switch .gl-action-btn[aria-pressed="true"] {
  border-color: var(--line-b);
  background: var(--bg-card);
  color: var(--tx-0);
  font-weight: 650;
}

.gl-action-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 25px;
  padding: 0 8px;
  border-radius: 6px;
  border: 1px solid var(--line-b);
  background: var(--bg-card);
  color: var(--tx-2);
  font-size: 11.5px;
  cursor: pointer;
}

.gl-action-btn:hover:not(:disabled) {
  border-color: var(--line-hover);
  background: var(--bg-hover);
  color: var(--tx-0);
}

.gl-action-btn.danger:hover:not(:disabled) {
  border-color: var(--line-err);
  color:var(--err-2);
}

.gl-action-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.gl-markdown {
  flex: 1;
  min-height: 0;
  overflow: auto;
  border-left: 0;
  overflow-wrap: anywhere;
}

.gl-markdown:focus-visible {
  outline: 2px solid var(--info);
  outline-offset: -2px;
}

.gl-markdown :deep(table) {
  display: block;
  overflow-x: auto;
  overflow-wrap: normal;
}

.gl-markdown :deep(.md-mermaid) {
  margin: 12px 0;
  border: 1px solid var(--line-b);
  border-radius: 10px;
  background: var(--bg-card);
  overflow: hidden;
  max-width: 100%;
}

.gl-markdown :deep(.md-mermaid-head) {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
  background: var(--bg-panel);
  border-bottom: 1px solid var(--line-e);
  font-size: 11px;
  color: var(--tx-11);
}

.gl-markdown :deep(.md-mermaid-head.error) {
  color:var(--warn-2);
  background: color-mix(in srgb, var(--warn) 8%, var(--bg-panel));
}

.gl-markdown :deep(.md-mermaid-label) {
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.gl-markdown :deep(.md-mermaid-actions) {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.gl-markdown :deep(.md-mermaid-btn) {
  height: 22px;
  padding: 0 8px;
  border-radius: 5px;
  border: 1px solid var(--line-b);
  background: var(--bg-card);
  color: var(--tx-2);
  font-size: 11px;
  cursor: pointer;
}

.gl-markdown :deep(.md-mermaid-btn:hover) {
  border-color: var(--line-hover);
  color: var(--tx-0);
}

.gl-markdown :deep(.md-mermaid-canvas) {
  padding: 14px 12px;
  overflow-x: auto;
  overflow-y: hidden;
  max-width: 100%;
  text-align: center;
}

.gl-markdown :deep(.md-mermaid-canvas.fit svg) {
  display: block;
  margin: 0 auto;
  max-width: 100%;
  height: auto;
}

.gl-markdown :deep(.md-mermaid-canvas.natural svg) {
  display: block;
  margin: 0 auto;
  max-width: none;
  height: auto;
}

.gl-markdown :deep(.md-mermaid .md-mermaid-src) {
  margin: 0;
  border: 0;
  border-radius: 0;
}

/* 行号 + 语法高亮 + 透明叠加编辑层（严格对齐 20px 行高） */
.gl-code-scroll {
  flex: 1;
  min-height: 0;
  min-width: 0;
  max-width: 100%;
  overflow: auto;
  background: var(--bg-editor);
}

.gl-code-grid {
  display: grid;
  grid-template-columns: 52px minmax(0, 1fr);
  min-width: 100%;
  width: max-content;
}

.gl-gutter {
  position: sticky;
  left: 0;
  z-index: 3;
  padding: 12px 0;
  background: var(--bg-panel);
  border-right: 1px solid var(--line-e);
  user-select: none;
  text-align: right;
}

.gl-ln {
  height: 20px;
  line-height: 20px;
  padding: 0 10px 0 6px;
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12px;
  color: var(--tx-9);
  cursor: pointer;
}

.gl-ln:hover {
  color: var(--tx-1);
}

.gl-ln.active {
  background: rgba(59, 130, 246, 0.14);
  color: var(--info);
  font-weight: 700;
}

.gl-canvas {
  position: relative;
  min-width: 0;
}

.gl-active-line-bg {
  position: absolute;
  left: 0;
  right: 0;
  height: 20px;
  background: rgba(59, 130, 246, 0.08);
  pointer-events: none;
  z-index: 0;
}

.gl-pre,
.gl-textarea {
  margin: 0;
  padding: 12px 16px;
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12.5px;
  line-height: 20px;
  tab-size: 2;
  white-space: pre;
  word-wrap: normal;
  box-sizing: border-box;
  letter-spacing: 0;
}

.gl-pre {
  position: relative;
  z-index: 1;
  min-width: 100%;
  color: var(--tx-1);
  pointer-events: none;
}

.gl-pre code {
  font-family: inherit;
  font-size: inherit;
  line-height: inherit;
  background: transparent;
  padding: 0;
}

.gl-textarea {
  position: absolute;
  inset: 0;
  z-index: 2;
  width: 100%;
  height: 100%;
  border: none;
  outline: none;
  resize: none;
  overflow: hidden;
  background: transparent;
  color: transparent;
  -webkit-text-fill-color: transparent;
  caret-color: var(--tx-0);
}

.gl-textarea.readonly {
  caret-color: transparent;
}

.gl-textarea::selection {
  background: rgba(59, 130, 246, 0.24);
  -webkit-text-fill-color: transparent;
}

@media (max-width: 960px) {
  .gl-browser {
    grid-template-columns: 1fr;
  }
  .gl-sidebar {
    height: auto;
    max-height: 260px;
  }
  .gl-main {
    height: 560px;
  }
}
</style>

<style>
/* GitLab 风格语法高亮配色（深色默认 + body.light 浅色高对比度） */
.gl-pre .hljs-comment,
.gl-pre .hljs-quote { color: #8b949e; font-style: italic; }
.gl-pre .hljs-keyword,
.gl-pre .hljs-selector-tag,
.gl-pre .hljs-meta .hljs-keyword { color: #ff7b72; }
.gl-pre .hljs-tag { color: #9ea7b3; }
.gl-pre .hljs-name { color: #7ee787; }
.gl-pre .hljs-attr,
.gl-pre .hljs-attribute,
.gl-pre .hljs-variable,
.gl-pre .hljs-property { color: #79c0ff; }
.gl-pre .hljs-string,
.gl-pre .hljs-doctag,
.gl-pre .hljs-regexp { color: #a5d6ff; }
.gl-pre .hljs-number,
.gl-pre .hljs-literal,
.gl-pre .hljs-boolean { color: #f2cc60; }
.gl-pre .hljs-title,
.gl-pre .hljs-type,
.gl-pre .hljs-built_in { color: #d2a8ff; }
.gl-pre .hljs-meta,
.gl-pre .hljs-symbol { color: #ffa657; }

body.light .gl-pre .hljs-comment,
body.light .gl-pre .hljs-quote { color: #6b7280; font-style: italic; }
body.light .gl-pre .hljs-keyword,
body.light .gl-pre .hljs-selector-tag,
body.light .gl-pre .hljs-meta .hljs-keyword { color: #cf222e; }
body.light .gl-pre .hljs-tag { color: #24292f; }
body.light .gl-pre .hljs-name { color: #116329; }
body.light .gl-pre .hljs-attr,
body.light .gl-pre .hljs-attribute,
body.light .gl-pre .hljs-property,
body.light .gl-pre .hljs-variable { color: #0550ae; }
body.light .gl-pre .hljs-string,
body.light .gl-pre .hljs-doctag,
body.light .gl-pre .hljs-regexp { color: #0a3069; }
body.light .gl-pre .hljs-number,
body.light .gl-pre .hljs-literal,
body.light .gl-pre .hljs-boolean { color: #953800; }
body.light .gl-pre .hljs-title,
body.light .gl-pre .hljs-type,
body.light .gl-pre .hljs-built_in { color: #6639ba; }
body.light .gl-pre .hljs-meta,
body.light .gl-pre .hljs-symbol { color: #57606a; }
</style>
