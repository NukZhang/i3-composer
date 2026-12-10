<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import { icon } from '../icons.js';
import { buildVisibleTreeRows, detectFileMeta, formatFileSize, highlightSource } from '../codeHighlight.js';
import { md2html } from '../md.js';
import { renderMermaidBlocks } from '../mermaidRender.js';
import { toast } from '../store.js';

const props = defineProps({
  files: { type: Array, default: () => [] },
  readOnlyPaths: { type: Array, default: () => [] },
  selectedDocMeta: { type: Object, default: null },
  selectedPath: { type: String, default: '' },
  content: { type: String, default: '' },
  codeVersion: { type: String, default: '' },
  codeSource: { type: String, default: '' },
  derivedFrom: { type: Array, default: () => [] },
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
const breadcrumbs = computed(() => String(props.selectedPath || '').split('/').filter(Boolean));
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

    <!-- 右侧：GitLab 风格面包屑 + 摘要条 + 语法高亮代码卡片 -->
    <section class="gl-main">
      <!-- 面包屑栏 -->
      <div class="gl-breadcrumb-bar">
        <span class="gl-branch-pill mono" :title="'当前代码版本 ' + (codeVersion || '草稿')">
          <span v-html="icon('git', 11)" />
          {{ repoBranch }}
        </span>
        <nav class="gl-crumbs mono" aria-label="文件路径">
          <template v-for="(seg, idx) in breadcrumbs" :key="idx">
            <span v-if="idx > 0" class="gl-crumb-sep">/</span>
            <span :class="{ current: idx === breadcrumbs.length - 1 }">{{ seg }}</span>
          </template>
        </nav>
        <button
          type="button"
          class="gl-icon-btn"
          :title="copiedPath ? '已复制路径' : '复制文件路径'"
          @click="copyText(selectedPath, 'path')"
        >
          <span v-html="icon(copiedPath ? 'check' : 'copy', 12)" />
        </button>
        <div class="gl-breadcrumb-actions">
          <template v-if="isReadOnlyDoc">
            <span class="tag t-info gl-ro-badge" data-testid="repo-doc-readonly-badge">
              {{ selectedDocMeta?.kind === 'spec' ? 'Spec 产物 · 只读' : '工程文档 · 只读' }}
            </span>
            <button
              v-if="selectedDocMeta?.target"
              type="button"
              class="btn small primary"
              data-testid="repo-doc-jump-edit"
              :title="selectedDocMeta.actionTitle || '去对应页面编辑'"
              @click="emit('open-doc', selectedDocMeta)"
            >
              {{ selectedDocMeta.target.startsWith('item/') ? '去工作项详情 →' : '去对应页面编辑 →' }}
            </button>
          </template>
          <button v-else-if="canEdit" type="button" class="btn small" :disabled="disabled" @click="focusEditor">编辑源码</button>
        </div>
      </div>

      <!-- 紧凑提交摘要 + 5 步横向流水线状态条（替代原右侧窄栏，完整释放代码宽度） -->
      <div class="gl-commit-bar">
        <div class="gl-commit-info">
          <span class="gl-file-badge lg" :class="'ft-' + fileMeta.tone">{{ fileMeta.badge }}</span>
          <div class="gl-commit-text">
            <div class="gl-commit-title">
              <span>{{ fileBaseName }}</span>
              <span class="gl-lang-pill">{{ fileMeta.label }}</span>
              <span v-if="isReadOnlyDoc" class="tag t-info" style="font-size: 10px">{{ selectedDocMeta?.label ? selectedDocMeta.label + ' · 只读' : '工程文档 · 只读' }}</span>
              <span v-else-if="dirty" class="tag t-warn" style="font-size: 10px">未保存改动</span>
            </div>
            <div class="gl-commit-sub">
              <template v-if="isReadOnlyDoc">
                <span>与 GitLab 仓库同源 · 不进入代码草稿版本</span>
              </template>
              <template v-else>
                <span>CODE <b class="mono">{{ codeVersion || '草稿' }}</b></span>
                <span v-if="derivedFrom.length">· 衍生自 {{ derivedFrom.map((d) => d.t.toUpperCase() + ' ' + d.v).join(' · ') }}</span>
                <span v-if="manualBase">· 改自 {{ manualBase }}（{{ changedCount }} 文件变更）</span>
              </template>
              <a v-if="repoSyncSha && repoWebUrl" :href="repoWebUrl" target="_blank" rel="noopener" class="gl-sha-pill mono" title="在 GitLab 查看已同步提交">
                GitLab {{ repoSyncSha.slice(0, 8) }} ↗
              </a>
            </div>
          </div>
        </div>
        <div class="gl-pipe-strip" title="Dapr workflow 实时流水线投影">
          <span v-for="s in pipelineSteps" :key="s.n" class="gl-pipe-pill" :class="s.state" :title="s.label + '：' + s.detail">
            <span class="gl-pipe-dot">{{ s.state === 'done' ? '✓' : s.n }}</span>
            <span>{{ s.label }}</span>
            <span class="gl-pipe-det mono">{{ s.detail }}</span>
          </span>
        </div>
      </div>

      <!-- GitLab 代码卡片 -->
      <div class="gl-blob-card" data-testid="code-blob-card">
        <div class="gl-blob-head">
          <span class="gl-file-badge" :class="'ft-' + fileMeta.tone">{{ fileMeta.badge }}</span>
          <span class="gl-blob-name mono" :title="selectedPath">{{ fileBaseName }}</span>
          <span class="gl-blob-meta">{{ byteSize }} · {{ lineCount }} 行</span>
          <div class="gl-blob-actions">
            <div v-if="isMarkdown" class="gl-view-switch" role="group" aria-label="Markdown 显示方式">
              <button type="button" class="gl-action-btn" :aria-pressed="showPreview" @click="showSource = false">预览</button>
              <button type="button" class="gl-action-btn" :aria-pressed="showSource" @click="showSource = true">源码</button>
            </div>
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
  grid-template-columns: clamp(208px, 24%, 252px) minmax(0, 1fr);
  gap: 12px;
  align-items: stretch;
  min-height: 620px;
}

/* 左侧 GitLab 目录树 */
.gl-sidebar {
  background: var(--bg-card);
  border: 1px solid var(--line-a);
  border-radius: 10px;
  display: flex;
  flex-direction: column;
  min-width: 0;
  max-height: 700px;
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

/* 右侧主区域 */
.gl-main {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}

.gl-breadcrumb-bar {
  display: flex;
  align-items: center;
  gap: 6px 8px;
  flex-wrap: wrap;
  padding: 6px 10px;
  background: var(--bg-card);
  border: 1px solid var(--line-a);
  border-radius: 9px;
}

.gl-breadcrumb-actions {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  flex-shrink: 0;
}

.gl-branch-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 9px;
  border-radius: 6px;
  border: 1px solid var(--line-b);
  background: var(--bg-panel);
  font-size: 11.5px;
  font-weight: 600;
  color: var(--tx-1);
}

.gl-crumbs {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
  font-size: 12px;
  color: var(--tx-7);
  min-width: 0;
}

.gl-crumbs .current {
  color: var(--tx-0);
  font-weight: 650;
}

.gl-crumb-sep {
  color: var(--tx-10);
}

.gl-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  border-radius: 6px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--tx-7);
  cursor: pointer;
}

.gl-icon-btn:hover {
  background: var(--bg-hover);
  border-color: var(--line-b);
  color: var(--tx-1);
}

/* 提交摘要 + 横向 5 步流水线状态条 */
.gl-commit-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  padding: 9px 12px;
  background: var(--bg-card);
  border: 1px solid var(--line-a);
  border-radius: 9px;
}

.gl-commit-info {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.gl-commit-text {
  min-width: 0;
}

.gl-commit-title {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 7px;
  font-size: 14px;
  font-weight: 650;
  color: var(--tx-0);
}

.gl-lang-pill {
  font-size: 10px;
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--bg-inset);
  color: var(--tx-7);
}

.gl-commit-sub {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 2px;
  font-size: 11.5px;
  color: var(--tx-8);
}

.gl-sha-pill {
  display: inline-flex;
  align-items: center;
  padding: 1px 7px;
  border-radius: 5px;
  border: 1px solid var(--line-b);
  background: var(--bg-panel);
  color: var(--info);
  font-size: 11px;
  text-decoration: none;
}

.gl-sha-pill:hover {
  border-color: var(--info);
}

.gl-pipe-strip {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px;
}

.gl-pipe-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 3px 8px;
  border-radius: 999px;
  border: 1px solid var(--line-b);
  background: var(--bg-panel);
  font-size: 11px;
  color: var(--tx-7);
}

.gl-pipe-pill.done {
  border-color: var(--line-ok);
  background: var(--bg-ok-soft);
  color: var(--ok);
}

.gl-pipe-pill.doing {
  border-color: var(--line-warn);
  background: var(--bg-warn-soft);
  color: var(--warn);
}

.gl-pipe-dot {
  font-weight: 700;
  font-size: 10px;
}

.gl-pipe-det {
  opacity: 0.85;
  font-size: 10px;
}

/* GitLab 代码内容卡片 */
.gl-blob-card {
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
  flex-wrap: wrap;
  gap: 6px 8px;
  padding: 8px 12px;
  background: var(--bg-panel);
  border-bottom: 1px solid var(--line-a);
}

.gl-blob-name {
  font-size: 12.5px;
  font-weight: 650;
  color: var(--tx-0);
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100%;
}

.gl-blob-meta {
  font-size: 11.5px;
  color: var(--tx-8);
  white-space: nowrap;
}

.gl-blob-actions {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px;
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
  height: 26px;
  padding: 0 9px;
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
  color: var(--err);
}

.gl-action-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.gl-markdown {
  min-height: 0;
  max-height: 560px;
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
  color: var(--warn);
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
  overflow: auto;
  max-height: 560px;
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
    max-height: 260px;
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
