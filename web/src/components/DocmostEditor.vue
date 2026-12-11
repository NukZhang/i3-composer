<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { Editor, EditorContent, VueNodeViewRenderer } from '@tiptap/vue-3';
import { BubbleMenu } from '@tiptap/vue-3/menus';
import StarterKit from '@tiptap/starter-kit';
import { Markdown } from '@tiptap/markdown';
import { TableKit } from '@tiptap/extension-table';
import { TaskList, TaskItem } from '@tiptap/extension-list';
import { Placeholder } from '@tiptap/extensions';
import CodeBlockLowlight from '@tiptap/extension-code-block-lowlight';
import { common, createLowlight } from 'lowlight';
import MermaidCodeBlock from './MermaidCodeBlock.vue';
import { SLASH_GROUPS, filterSlashCommands } from './slashCommands.js';

const MermaidAwareCodeBlock = CodeBlockLowlight.extend({
  addNodeView() {
    return VueNodeViewRenderer(MermaidCodeBlock);
  },
});

const props = defineProps({
  modelValue: { type: String, default: '' },
  readonly: { type: Boolean, default: false },
  editorId: { type: String, default: '' },
  ariaLabel: { type: String, default: 'Markdown 正文' },
  placeholder: { type: String, default: '开始写作，或输入 / 插入标题、表格、任务清单、代码块…' },
  minHeight: { type: String, default: '420px' },
  maxHeight: { type: String, default: '' },
  showOutline: { type: Boolean, default: true },
});

const emit = defineEmits(['update:modelValue']);

const lowlight = createLowlight(common);

const CODE_LANGS = [
  { value: '', label: '纯文本' },
  { value: 'mermaid', label: 'Mermaid 流程图' },
  { value: 'go', label: 'Go' },
  { value: 'javascript', label: 'JavaScript' },
  { value: 'typescript', label: 'TypeScript' },
  { value: 'json', label: 'JSON' },
  { value: 'yaml', label: 'YAML' },
  { value: 'sql', label: 'SQL' },
  { value: 'bash', label: 'Bash' },
  { value: 'python', label: 'Python' },
  { value: 'markdown', label: 'Markdown' },
  { value: 'html', label: 'HTML' },
  { value: 'css', label: 'CSS' },
];

const LARGE_DOC_BYTES = 200 * 1024;
const textEncoder = new TextEncoder();

const shellRef = ref(null);
const canvasRef = ref(null);
const editor = ref(null);
const mode = ref('wysiwyg'); // 'wysiwyg' | 'source'
const largeDocMode = ref(false);
const outlineOpen = ref(false);
const headings = ref([]);

function isLargeDoc(val) {
  return textEncoder.encode(String(val || '')).length > LARGE_DOC_BYTES;
}

// 只记录本组件真正发出过的 Markdown，用于区分「自身编辑回流」与「外部更新（切换项目/续写/上传）」，
// 避免初始化或仅切换视图时把原文重新序列化从而误触发 dirty。
const lastEmitted = ref(null);
let syncingFromProp = false;

// 链接编辑内联浮层
const linkBarOpen = ref(false);
const linkUrl = ref('');
const linkInputRef = ref(null);

// Slash `/` 命令菜单状态
const slashOpen = ref(false);
const slashQuery = ref('');
const slashRange = ref(null);
const slashIndex = ref(0);
const slashPos = ref({ top: 0, left: 0 });
const slashMenuRef = ref(null);

const filteredSlash = computed(() => filterSlashCommands(slashQuery.value));

const groupedSlash = computed(() => {
  const list = filteredSlash.value;
  return SLASH_GROUPS.map((group) => ({
    group,
    items: list.filter((item) => item.group === group),
  })).filter((g) => g.items.length > 0);
});

const isInTable = computed(() => !!editor.value && !props.readonly && mode.value === 'wysiwyg' && editor.value.isActive('table'));
const isInCodeBlock = computed(() => !!editor.value && !props.readonly && mode.value === 'wysiwyg' && editor.value.isActive('codeBlock'));
const currentCodeLang = computed(() => (editor.value ? editor.value.getAttributes('codeBlock')?.language || '' : ''));

function refreshHeadings(ed) {
  const target = ed || editor.value;
  if (!target) {
    headings.value = [];
    return;
  }
  const items = [];
  target.state.doc.descendants((node, pos) => {
    if (node.type.name === 'heading') {
      const text = node.textContent.trim();
      if (text) {
        items.push({
          id: `${pos}-${node.attrs.level}`,
          level: node.attrs.level,
          text,
          pos,
        });
      }
    }
  });
  headings.value = items;
}

function closeSlash() {
  slashOpen.value = false;
  slashQuery.value = '';
  slashRange.value = null;
  slashIndex.value = 0;
}

function updateSlashMenu(ed) {
  if (!ed || props.readonly || mode.value !== 'wysiwyg') {
    closeSlash();
    return;
  }
  const { state, view } = ed;
  const { selection } = state;
  if (!selection.empty || ed.isActive('codeBlock')) {
    closeSlash();
    return;
  }
  const { $from, from } = selection;
  const textBefore = $from.parent.textBetween(0, $from.parentOffset, '\0', '\0');
  const match = /(?:^|\s)\/([^\s/]*)$/.exec(textBefore);
  if (!match) {
    closeSlash();
    return;
  }
  const query = match[1] || '';
  slashQuery.value = query;
  slashRange.value = { from: from - query.length - 1, to: from };
  slashIndex.value = 0;

  if (view) {
    try {
      const coords = view.coordsAtPos(from);
      const menuWidth = 286;
      const menuMaxHeight = 320;
      let left = coords.left;
      if (left + menuWidth > window.innerWidth - 12) {
        left = Math.max(12, window.innerWidth - menuWidth - 12);
      }
      let top = coords.bottom + 6;
      if (top + menuMaxHeight > window.innerHeight - 12 && coords.top > menuMaxHeight) {
        top = Math.max(8, coords.top - menuMaxHeight - 6);
      }
      slashPos.value = { top, left };
    } catch {
      // coordsAtPos 在极端节点边界可能抛错，降级关闭菜单避免卡死输入。
      closeSlash();
      return;
    }
  }
  slashOpen.value = true;
}

function runSlashCommand(cmd) {
  const ed = editor.value;
  if (!ed || !cmd) return;
  const range = slashRange.value;
  closeSlash();
  if (range) {
    ed.chain().focus().deleteRange(range).run();
  }
  cmd.run(ed);
}

function handleEditorKeyDown(_view, event) {
  if (!slashOpen.value) return false;
  const items = filteredSlash.value;
  if (event.key === 'Escape') {
    closeSlash();
    return true;
  }
  if (!items.length) return false;
  if (event.key === 'ArrowDown') {
    event.preventDefault();
    slashIndex.value = (slashIndex.value + 1) % items.length;
    scrollActiveSlashIntoView();
    return true;
  }
  if (event.key === 'ArrowUp') {
    event.preventDefault();
    slashIndex.value = (slashIndex.value - 1 + items.length) % items.length;
    scrollActiveSlashIntoView();
    return true;
  }
  if (event.key === 'Enter' || event.key === 'Tab') {
    event.preventDefault();
    runSlashCommand(items[slashIndex.value] || items[0]);
    return true;
  }
  return false;
}

function scrollActiveSlashIntoView() {
  nextTick(() => {
    const el = slashMenuRef.value?.querySelector('.dm-slash-item.active');
    el?.scrollIntoView({ block: 'nearest' });
  });
}

function shouldShowBubble({ editor: ed, state }) {
  if (props.readonly || mode.value !== 'wysiwyg' || slashOpen.value) return false;
  if (ed.isActive('codeBlock')) return false;
  const { from, to } = state.selection;
  return to > from && state.doc.textBetween(from, to, ' ').trim().length > 0;
}

function openLinkBar() {
  if (!editor.value || props.readonly) return;
  linkUrl.value = editor.value.getAttributes('link')?.href || '';
  linkBarOpen.value = true;
  nextTick(() => linkInputRef.value?.focus());
}

function applyLink() {
  const ed = editor.value;
  if (!ed) return;
  const url = linkUrl.value.trim();
  if (!url) {
    ed.chain().focus().unsetLink().run();
  } else {
    const normalized = /^(https?:\/\/|mailto:|\/|#)/i.test(url) ? url : `https://${url}`;
    ed.chain().focus().extendMarkRange('link').setLink({ href: normalized }).run();
  }
  linkBarOpen.value = false;
}

function removeLink() {
  editor.value?.chain().focus().unsetLink().run();
  linkUrl.value = '';
  linkBarOpen.value = false;
}

function setCodeLanguage(e) {
  const lang = e.target.value;
  editor.value?.chain().focus().updateAttributes('codeBlock', { language: lang || null }).run();
}

function jumpToHeading(item) {
  const ed = editor.value;
  if (!ed) return;
  if (mode.value === 'source') {
    mode.value = 'wysiwyg';
    nextTick(() => jumpToHeading(item));
    return;
  }
  try {
    const domInfo = ed.view.domAtPos(item.pos + 1);
    const el = domInfo.node?.nodeType === 1 ? domInfo.node : domInfo.node?.parentElement;
    const scroller = canvasRef.value;
    if (el && scroller && scroller.scrollHeight > scroller.clientHeight + 2) {
      const elRect = el.getBoundingClientRect();
      const scRect = scroller.getBoundingClientRect();
      const targetTop = Math.max(0, scroller.scrollTop + (elRect.top - scRect.top) - 24);
      scroller.scrollTo({ top: targetTop, behavior: 'smooth' });
    } else {
      el?.scrollIntoView({ behavior: 'smooth', block: 'center' });
    }
    if (!props.readonly) {
      ed.chain().focus().setTextSelection(item.pos + 1).run();
    }
  } catch {
    // 标题位置在快速编辑后可能失效，忽略本次跳转。
  }
}

function switchMode(nextMode) {
  if (mode.value === nextMode) return;
  if (nextMode === 'wysiwyg' && largeDocMode.value) return;
  closeSlash();
  linkBarOpen.value = false;
  mode.value = nextMode;
  if (nextMode === 'wysiwyg' && editor.value) {
    syncFromProp(props.modelValue);
    nextTick(() => {
      if (!props.readonly) editor.value?.commands.focus();
    });
  }
}

function onSourceInput(e) {
  if (props.readonly) return;
  const val = e.target.value;
  largeDocMode.value = isLargeDoc(val);
  lastEmitted.value = val;
  emit('update:modelValue', val);
}

function syncFromProp(val) {
  const ed = editor.value;
  if (!ed) return;
  syncingFromProp = true;
  try {
    ed.commands.setContent(val || '', { contentType: 'markdown', emitUpdate: false });
    refreshHeadings(ed);
  } finally {
    syncingFromProp = false;
  }
}

function onDocClick(e) {
  if (slashOpen.value && slashMenuRef.value && !slashMenuRef.value.contains(e.target)) {
    closeSlash();
  }
}

onMounted(() => {
  const initialLarge = isLargeDoc(props.modelValue);
  largeDocMode.value = initialLarge;
  if (initialLarge) mode.value = 'source';

  const ed = new Editor({
    editable: !props.readonly,
    content: initialLarge ? '' : (props.modelValue || ''),
    contentType: 'markdown',
    extensions: [
      StarterKit.configure({
        codeBlock: false,
        // 关闭 TrailingNode：避免加载仅含标题/表格/代码块的文档或切换只读态时，
        // 编辑器擅自追加空段落并误触发「未保存」状态。
        trailingNode: false,
        heading: { levels: [1, 2, 3, 4] },
        link: {
          openOnClick: false,
          HTMLAttributes: { rel: 'noopener noreferrer', target: '_blank' },
        },
      }),
      MermaidAwareCodeBlock.configure({
        lowlight,
        defaultLanguage: null,
      }),
      TableKit.configure({
        table: { resizable: true },
      }),
      TaskList,
      TaskItem.configure({ nested: true }),
      Placeholder.configure({
        placeholder: () => (props.readonly ? '' : props.placeholder),
      }),
      Markdown.configure({
        markedOptions: { gfm: true },
      }),
    ],
    editorProps: {
      attributes: {
        class: 'dm-prosemirror',
        'aria-label': props.ariaLabel,
        spellcheck: 'false',
      },
      handleKeyDown: handleEditorKeyDown,
    },
    onUpdate: ({ editor: instance, transaction }) => {
      refreshHeadings(instance);
      updateSlashMenu(instance);
      if (syncingFromProp || props.readonly || !transaction?.docChanged) return;
      const md = instance.getMarkdown();
      lastEmitted.value = md;
      emit('update:modelValue', md);
    },
    onSelectionUpdate: ({ editor: instance }) => {
      updateSlashMenu(instance);
    },
  });

  editor.value = ed;
  refreshHeadings(ed);
  document.addEventListener('mousedown', onDocClick);
});

watch(
  () => props.readonly,
  (ro) => {
    syncingFromProp = true;
    try {
      editor.value?.setEditable(!ro);
    } finally {
      syncingFromProp = false;
    }
    if (ro) {
      closeSlash();
      linkBarOpen.value = false;
    }
  },
);

watch(
  () => props.modelValue,
  (val) => {
    if (val === lastEmitted.value) return;
    lastEmitted.value = null;
    const large = isLargeDoc(val);
    if (large) {
      largeDocMode.value = true;
      mode.value = 'source';
      headings.value = [];
      return;
    }
    if (largeDocMode.value) {
      largeDocMode.value = false;
      mode.value = 'wysiwyg';
    }
    if (mode.value === 'wysiwyg') {
      syncFromProp(val);
    }
  },
);

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocClick);
  editor.value?.destroy();
  editor.value = null;
});
</script>

<template>
  <div
    ref="shellRef"
    class="dm-shell"
    :class="{ readonly: readonly, 'mode-source': mode === 'source' }"
    data-testid="md-editor"
    :data-readonly="readonly ? 'true' : 'false'"
  >
    <!-- 顶部格式化与模式工具栏 -->
    <div class="dm-toolbar">
      <template v-if="!readonly && mode === 'wysiwyg' && editor">
        <div class="dm-tgrp">
          <button type="button" class="dm-tbtn" title="撤销 (Ctrl/Cmd+Z)" :disabled="!editor.can().undo()" @click="editor.chain().focus().undo().run()">↶</button>
          <button type="button" class="dm-tbtn" title="重做 (Ctrl/Cmd+Shift+Z)" :disabled="!editor.can().redo()" @click="editor.chain().focus().redo().run()">↷</button>
        </div>
        <span class="dm-tsep" />
        <div class="dm-tgrp">
          <button type="button" class="dm-tbtn" :class="{ on: editor.isActive('heading', { level: 1 }) }" title="一级标题" @click="editor.chain().focus().toggleHeading({ level: 1 }).run()">H1</button>
          <button type="button" class="dm-tbtn" :class="{ on: editor.isActive('heading', { level: 2 }) }" title="二级标题" @click="editor.chain().focus().toggleHeading({ level: 2 }).run()">H2</button>
          <button type="button" class="dm-tbtn" :class="{ on: editor.isActive('heading', { level: 3 }) }" title="三级标题" @click="editor.chain().focus().toggleHeading({ level: 3 }).run()">H3</button>
        </div>
        <span class="dm-tsep" />
        <div class="dm-tgrp">
          <button type="button" class="dm-tbtn" :class="{ on: editor.isActive('bold') }" title="粗体 (Ctrl/Cmd+B)" @click="editor.chain().focus().toggleBold().run()"><b>B</b></button>
          <button type="button" class="dm-tbtn" :class="{ on: editor.isActive('italic') }" title="斜体 (Ctrl/Cmd+I)" @click="editor.chain().focus().toggleItalic().run()"><i>I</i></button>
          <button type="button" class="dm-tbtn" :class="{ on: editor.isActive('strike') }" title="删除线" @click="editor.chain().focus().toggleStrike().run()"><s>S</s></button>
          <button type="button" class="dm-tbtn mono" :class="{ on: editor.isActive('code') }" title="行内代码" @click="editor.chain().focus().toggleCode().run()">&lt;/&gt;</button>
          <button type="button" class="dm-tbtn" :class="{ on: editor.isActive('link') || linkBarOpen }" title="插入或编辑链接" @click="openLinkBar">链接</button>
        </div>
        <span class="dm-tsep" />
        <div class="dm-tgrp">
          <button type="button" class="dm-tbtn" :class="{ on: editor.isActive('bulletList') }" title="无序列表" @click="editor.chain().focus().toggleBulletList().run()">• 列表</button>
          <button type="button" class="dm-tbtn" :class="{ on: editor.isActive('orderedList') }" title="有序列表" @click="editor.chain().focus().toggleOrderedList().run()">1. 编号</button>
          <button type="button" class="dm-tbtn" :class="{ on: editor.isActive('taskList') }" title="任务清单" @click="editor.chain().focus().toggleTaskList().run()">☑ 任务</button>
        </div>
        <span class="dm-tsep" />
        <div class="dm-tgrp">
          <button type="button" class="dm-tbtn" :class="{ on: editor.isActive('blockquote') }" title="引用块" @click="editor.chain().focus().toggleBlockquote().run()">❝ 引用</button>
          <button type="button" class="dm-tbtn" :class="{ on: editor.isActive('codeBlock') }" title="代码块" @click="editor.chain().focus().toggleCodeBlock().run()">代码块</button>
          <button type="button" class="dm-tbtn" :class="{ on: editor.isActive('table') }" title="插入 3×3 表格" @click="editor.chain().focus().insertTable({ rows: 3, cols: 3, withHeaderRow: true }).run()">⊞ 表格</button>
          <button type="button" class="dm-tbtn" title="插入分割线" @click="editor.chain().focus().setHorizontalRule().run()">—</button>
        </div>
      </template>

      <template v-else-if="readonly">
        <span class="small muted">只读预览</span>
      </template>

      <template v-else>
        <span class="small muted">
          {{ largeDocMode ? '正文超过 200 KiB，自动使用 Markdown 源码模式保证流畅编辑' : 'Markdown 源码模式 · 直接编辑纯文本，无格式改写' }}
        </span>
      </template>

      <span class="spacer" />

      <button
        v-if="showOutline && headings.length > 0"
        type="button"
        class="dm-tbtn"
        :class="{ on: outlineOpen }"
        title="切换文档目录大纲"
        @click="outlineOpen = !outlineOpen"
      >
        大纲 ({{ headings.length }})
      </button>

      <div class="dm-seg" role="tablist" aria-label="编辑模式">
        <button
          type="button"
          role="tab"
          :aria-selected="mode === 'wysiwyg'"
          :disabled="largeDocMode"
          :title="largeDocMode ? '正文超过 200 KiB 时使用源码模式' : undefined"
          data-testid="md-mode-wysiwyg"
          class="dm-seg-btn"
          :class="{ on: mode === 'wysiwyg' }"
          @click="switchMode('wysiwyg')"
        >
          {{ readonly ? '阅读视图' : '所见即所得' }}
        </button>
        <button
          type="button"
          role="tab"
          :aria-selected="mode === 'source'"
          data-testid="md-mode-source"
          class="dm-seg-btn"
          :class="{ on: mode === 'source' }"
          @click="switchMode('source')"
        >
          Markdown 源码
        </button>
      </div>
    </div>

    <!-- 链接编辑内联条 -->
    <div v-if="linkBarOpen && !readonly && mode === 'wysiwyg'" class="dm-subbar">
      <span class="small muted">链接地址</span>
      <input
        ref="linkInputRef"
        v-model="linkUrl"
        type="text"
        class="dm-link-input"
        placeholder="https://example.com 或 /docs/..."
        @keydown.enter.prevent="applyLink"
        @keydown.esc.prevent="linkBarOpen = false"
      />
      <button type="button" class="btn tiny primary" @click="applyLink">应用</button>
      <button v-if="editor?.isActive('link')" type="button" class="btn tiny danger" @click="removeLink">移除</button>
      <button type="button" class="btn tiny" @click="linkBarOpen = false">取消</button>
    </div>

    <!-- 上下文表格操作条（光标进入表格时自动展开） -->
    <div v-if="isInTable" class="dm-subbar">
      <span class="small muted">表格</span>
      <button type="button" class="dm-sbtn" @click="editor.chain().focus().addRowBefore().run()">+ 上方插行</button>
      <button type="button" class="dm-sbtn" @click="editor.chain().focus().addRowAfter().run()">+ 下方插行</button>
      <button type="button" class="dm-sbtn" @click="editor.chain().focus().deleteRow().run()">删行</button>
      <span class="dm-tsep" />
      <button type="button" class="dm-sbtn" @click="editor.chain().focus().addColumnBefore().run()">+ 左插列</button>
      <button type="button" class="dm-sbtn" @click="editor.chain().focus().addColumnAfter().run()">+ 右插列</button>
      <button type="button" class="dm-sbtn" @click="editor.chain().focus().deleteColumn().run()">删列</button>
      <span class="dm-tsep" />
      <button type="button" class="dm-sbtn" @click="editor.chain().focus().toggleHeaderRow().run()">切换表头</button>
      <button type="button" class="dm-sbtn" @click="editor.chain().focus().mergeOrSplit().run()">合并/拆分</button>
      <button type="button" class="dm-sbtn danger" @click="editor.chain().focus().deleteTable().run()">删表</button>
    </div>

    <!-- 上下文代码块语言条 -->
    <div v-else-if="isInCodeBlock" class="dm-subbar">
      <span class="small muted">代码块语言</span>
      <select class="dm-lang-sel" :value="currentCodeLang" @change="setCodeLanguage">
        <option v-for="lang in CODE_LANGS" :key="lang.value" :value="lang.value">{{ lang.label }}</option>
      </select>
      <span class="small muted">按 Ctrl/Cmd + Enter 跳出代码块</span>
    </div>

    <!-- 主内容区（含可选右侧大纲；配置 maxHeight 时内部独立滚动，不带动外层窗口） -->
    <div
      class="dm-body"
      :class="{ 'is-scrollable': !!maxHeight }"
      :style="maxHeight ? { minHeight: minHeight, height: maxHeight, maxHeight: maxHeight } : { minHeight: minHeight }"
    >
      <div v-show="mode === 'wysiwyg'" ref="canvasRef" class="dm-canvas" @scroll="closeSlash">
        <div class="dm-paper">
          <BubbleMenu
            v-if="editor"
            :editor="editor"
            :should-show="shouldShowBubble"
            :options="{ strategy: 'fixed', placement: 'top', offset: 8 }"
          >
            <div class="dm-bubble">
              <button type="button" class="dm-bbtn" :class="{ on: editor.isActive('heading', { level: 2 }) }" @click="editor.chain().focus().toggleHeading({ level: 2 }).run()">H2</button>
              <button type="button" class="dm-bbtn" :class="{ on: editor.isActive('heading', { level: 3 }) }" @click="editor.chain().focus().toggleHeading({ level: 3 }).run()">H3</button>
              <span class="dm-bsep" />
              <button type="button" class="dm-bbtn" :class="{ on: editor.isActive('bold') }" @click="editor.chain().focus().toggleBold().run()"><b>B</b></button>
              <button type="button" class="dm-bbtn" :class="{ on: editor.isActive('italic') }" @click="editor.chain().focus().toggleItalic().run()"><i>I</i></button>
              <button type="button" class="dm-bbtn" :class="{ on: editor.isActive('strike') }" @click="editor.chain().focus().toggleStrike().run()"><s>S</s></button>
              <button type="button" class="dm-bbtn mono" :class="{ on: editor.isActive('code') }" @click="editor.chain().focus().toggleCode().run()">&lt;/&gt;</button>
              <button type="button" class="dm-bbtn" :class="{ on: editor.isActive('link') }" @click="openLinkBar">链接</button>
            </div>
          </BubbleMenu>

          <EditorContent :editor="editor" class="dm-content dc-body" />
        </div>
      </div>

      <textarea
        v-show="mode === 'source'"
        :id="editorId || undefined"
        class="md-edit dm-source"
        spellcheck="false"
        :readonly="readonly"
        :aria-label="ariaLabel"
        :value="modelValue"
        @input="onSourceInput"
      />

      <!-- 折叠式文档大纲（TOC） -->
      <aside v-if="showOutline && outlineOpen && headings.length > 0" class="dm-outline" aria-label="文档目录">
        <div class="dm-outline-h">文档大纲</div>
        <button
          v-for="h in headings"
          :key="h.id"
          type="button"
          class="dm-outline-item"
          :class="'lv-' + h.level"
          :title="h.text"
          @click="jumpToHeading(h)"
        >
          {{ h.text }}
        </button>
      </aside>
    </div>

    <!-- 底部提示条（编辑态） -->
    <div v-if="!readonly && mode === 'wysiwyg'" class="dm-foot">
      <span>输入 <kbd>/</kbd> 打开块命令菜单</span>
      <span class="dot-sep">·</span>
      <span>选中文字调出浮动工具栏</span>
      <span class="dot-sep">·</span>
      <span>支持 Markdown 快捷语法（<code>#</code> / <code>-</code> / <code>- [ ]</code> / <code>```</code>）与直接落纯 <code>.md</code></span>
    </div>

    <!-- Slash `/` 命令悬浮面板（挂载到 body，避免被父卡片 overflow:hidden 裁切） -->
    <Teleport to="body">
      <div
        v-if="slashOpen && !readonly && mode === 'wysiwyg'"
        ref="slashMenuRef"
        class="dm-slash"
        :style="{ top: slashPos.top + 'px', left: slashPos.left + 'px' }"
        role="listbox"
        aria-label="插入块命令"
      >
        <div v-if="!filteredSlash.length" class="dm-slash-empty">没有匹配「{{ slashQuery }}」的块</div>
        <template v-else>
          <div v-for="grp in groupedSlash" :key="grp.group" class="dm-slash-grp">
            <div class="dm-slash-gh">{{ grp.group }}</div>
            <button
              v-for="item in grp.items"
              :key="item.id"
              type="button"
              class="dm-slash-item"
              :class="{ active: filteredSlash[slashIndex]?.id === item.id }"
              @mouseenter="slashIndex = filteredSlash.findIndex((x) => x.id === item.id)"
              @mousedown.prevent="runSlashCommand(item)"
            >
              <span class="dm-slash-badge">{{ item.badge }}</span>
              <span class="dm-slash-meta">
                <span class="dm-slash-title">{{ item.title }}</span>
                <span class="dm-slash-desc">{{ item.desc }}</span>
              </span>
            </button>
          </div>
        </template>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.dm-shell {
  position: relative;
  display: flex;
  flex-direction: column;
  background: var(--bg-scr);
  color: var(--tx-2);
}

.dm-toolbar {
  display: flex;
  align-items: center;
  gap: 5px;
  flex-wrap: wrap;
  padding: 6px 10px;
  background: var(--bg-panel);
  border-bottom: 1px solid var(--line-e);
}

.dm-tgrp {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}

.dm-tsep {
  width: 1px;
  height: 15px;
  background: var(--line-b);
  margin: 0 3px;
}

.dm-tbtn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 24px;
  min-width: 24px;
  padding: 0 7px;
  border-radius: 5px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--tx-5);
  font-size: 11px;
  cursor: pointer;
  transition: background 0.12s, color 0.12s, border-color 0.12s;
}

.dm-tbtn:hover:not(:disabled) {
  background: var(--bg-hover);
  color: var(--tx-1);
}

.dm-tbtn.on {
  background: var(--bg-accent-soft2);
  border-color: var(--line-accent);
  color:var(--accent-tx2);
}

.dm-tbtn:disabled {
  opacity: 0.35;
  cursor: not-allowed;
}

.dm-seg {
  display: inline-flex;
  padding: 2px;
  border-radius: 6px;
  background: var(--bg-chip);
  border: 1px solid var(--line-a);
}

.dm-seg-btn {
  border: 0;
  background: transparent;
  color: var(--tx-7);
  font-size: 11px;
  padding: 2px 8px;
  border-radius: 4px;
  cursor: pointer;
}

.dm-seg-btn.on {
  background: var(--bg-el);
  color: var(--tx-1);
  font-weight: 550;
}

.dm-subbar {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  padding: 5px 12px;
  background: var(--bg-inset);
  border-bottom: 1px solid var(--line-e);
  font-size: 11px;
}

.dm-sbtn {
  border: 1px solid var(--line-b);
  background: var(--bg-btn);
  color: var(--tx-3);
  border-radius: 5px;
  padding: 2px 7px;
  font-size: 11px;
  cursor: pointer;
}

.dm-sbtn:hover {
  border-color: var(--line-hover);
  color: var(--tx-1);
}

.dm-sbtn.danger {
  color:var(--err-2);
  border-color: var(--line-err);
}

.dm-link-input {
  width: 280px;
  max-width: 100%;
  padding: 3px 8px;
  font-size: 11.5px;
}

.dm-lang-sel {
  width: 132px;
  padding: 2px 6px;
  font-size: 11px;
}

.dm-body {
  display: flex;
  flex: 1;
  min-height: 420px;
  position: relative;
}

.dm-body.is-scrollable {
  /* 配置 maxHeight 时必须用 flex: 0 0 auto 保持高度为确定值，否则 flex: 1 (flex-basis: 0%)
     会让子容器 height: 100% 退化为内容高度并被 overflow: hidden 裁切、导致无法滚动（#IL1Y90）。 */
  flex: 0 0 auto;
  align-items: stretch;
  overflow: hidden;
}

.dm-canvas {
  flex: 1;
  min-width: 0;
  overflow: auto;
  padding: 22px 16px 36px;
  background: var(--bg-scr);
}

.dm-body.is-scrollable .dm-canvas {
  height: 100%;
  max-height: 100%;
  min-height: 0;
  overflow-y: auto;
}

.dm-paper {
  max-width: 780px;
  margin: 0 auto;
  padding: 0 28px;
}

.dm-source {
  flex: 1;
  min-height: 420px;
  border: 0;
  resize: vertical;
}

.dm-body.is-scrollable .dm-source {
  height: 100%;
  max-height: 100%;
  min-height: 0;
  overflow-y: auto;
  resize: none;
}

.dm-outline {
  width: 210px;
  flex: 0 0 210px;
  border-left: 1px solid var(--line-e);
  background: var(--bg-side);
  padding: 12px 8px;
  overflow: auto;
  max-height: 640px;
}

.dm-body.is-scrollable .dm-outline {
  height: 100%;
  max-height: 100%;
  min-height: 0;
  overflow-y: auto;
}

.dm-outline-h {
  font-size: 10px;
  letter-spacing: 0.4px;
  color: var(--tx-10);
  padding: 0 8px 8px;
  font-weight: 600;
}

.dm-outline-item {
  display: block;
  width: 100%;
  text-align: left;
  border: 0;
  background: transparent;
  color: var(--tx-6);
  font-size: 11.5px;
  line-height: 1.45;
  padding: 4px 8px;
  border-radius: 5px;
  cursor: pointer;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.dm-outline-item:hover {
  background: var(--bg-hover2);
  color: var(--tx-1);
}

.dm-outline-item.lv-1 { font-weight: 600; color: var(--tx-2); }
.dm-outline-item.lv-2 { padding-left: 14px; }
.dm-outline-item.lv-3 { padding-left: 24px; font-size: 11px; }
.dm-outline-item.lv-4 { padding-left: 34px; font-size: 10.5px; }

.dm-foot {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  padding: 5px 12px;
  border-top: 1px solid var(--line-e);
  background: var(--bg-panel);
  color: var(--tx-10);
  font-size: 10.5px;
}

.dm-foot kbd,
.dm-foot code {
  background: var(--bg-code);
  border: 1px solid var(--line-d);
  border-radius: 4px;
  padding: 0 4px;
  color: var(--tx-4);
  font-size: 10px;
}

.dot-sep {
  color: var(--tx-13);
}

/* 选中文本浮动工具栏 */
.dm-bubble {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 4px 6px;
  border-radius: 8px;
  background: var(--bg-modal);
  border: 1px solid var(--line-h);
  box-shadow: 0 8px 24px var(--shadow-1);
}

.dm-bbtn {
  height: 24px;
  min-width: 24px;
  padding: 0 6px;
  border-radius: 5px;
  border: 0;
  background: transparent;
  color: var(--tx-3);
  font-size: 11px;
  cursor: pointer;
}

.dm-bbtn:hover {
  background: var(--bg-hover);
  color: var(--tx-1);
}

.dm-bbtn.on {
  background: var(--bg-accent-soft2);
  color:var(--accent-tx2);
}

.dm-bsep {
  width: 1px;
  height: 14px;
  background: var(--line-b);
  margin: 0 3px;
}

/* Slash `/` 命令菜单 */
.dm-slash {
  position: fixed;
  z-index: 120;
  width: 286px;
  max-height: 320px;
  overflow: auto;
  padding: 6px;
  border-radius: 10px;
  background: var(--bg-modal);
  border: 1px solid var(--line-h);
  box-shadow: 0 12px 32px var(--shadow-1);
}

.dm-slash-empty {
  padding: 12px;
  font-size: 11.5px;
  color: var(--tx-9);
  text-align: center;
}

.dm-slash-grp + .dm-slash-grp {
  margin-top: 6px;
  padding-top: 6px;
  border-top: 1px solid var(--line-e);
}

.dm-slash-gh {
  font-size: 10px;
  font-weight: 600;
  color: var(--tx-10);
  padding: 2px 8px 4px;
}

.dm-slash-item {
  display: flex;
  align-items: center;
  gap: 9px;
  width: 100%;
  padding: 6px 8px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  text-align: left;
  cursor: pointer;
}

.dm-slash-item.active,
.dm-slash-item:hover {
  background: var(--bg-hover);
}

.dm-slash-badge {
  width: 28px;
  height: 28px;
  flex: 0 0 28px;
  border-radius: 6px;
  border: 1px solid var(--line-b);
  background: var(--bg-panel);
  color:var(--accent-tx2);
  font-size: 11px;
  font-weight: 650;
  display: flex;
  align-items: center;
  justify-content: center;
  font-family: ui-monospace, Menlo, monospace;
}

.dm-slash-meta {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.dm-slash-title {
  font-size: 12px;
  font-weight: 550;
  color: var(--tx-1);
  line-height: 1.3;
}

.dm-slash-desc {
  font-size: 10.5px;
  color: var(--tx-9);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* ProseMirror 纸面排版：对齐 Docmost 块级文档视觉 */
.dm-content :deep(.dm-prosemirror) {
  outline: none;
  min-height: 360px;
  font-size: 13.5px;
  line-height: 1.85;
  color: var(--tx-2);
}

.dm-content :deep(.dm-prosemirror > * + *) {
  margin-top: 0.45em;
}

.dm-content :deep(.dm-prosemirror p.is-editor-empty:first-child::before) {
  content: attr(data-placeholder);
  float: left;
  color: var(--tx-11);
  pointer-events: none;
  height: 0;
}

.dm-content :deep(.dm-prosemirror h1) {
  font-size: 22px;
  font-weight: 680;
  color: var(--tx-1);
  margin: 22px 0 10px;
  padding-bottom: 6px;
  border-bottom: 1px solid var(--line-e);
  line-height: 1.35;
}

.dm-content :deep(.dm-prosemirror h1:first-child) {
  margin-top: 0;
}

.dm-content :deep(.dm-prosemirror h2) {
  font-size: 16.5px;
  font-weight: 640;
  color: var(--tx-1);
  margin: 20px 0 8px;
  line-height: 1.4;
}

.dm-content :deep(.dm-prosemirror h3) {
  font-size: 14px;
  font-weight: 620;
  color: var(--tx-2);
  margin: 15px 0 6px;
}

.dm-content :deep(.dm-prosemirror h4) {
  font-size: 13px;
  font-weight: 600;
  color: var(--tx-4);
  margin: 12px 0 4px;
}

.dm-content :deep(.dm-prosemirror p) {
  margin: 0 0 8px;
}

.dm-content :deep(.dm-prosemirror a) {
  color: var(--info);
  text-decoration: underline;
  text-underline-offset: 2px;
}

.dm-content :deep(.dm-prosemirror ul),
.dm-content :deep(.dm-prosemirror ol) {
  padding-left: 22px;
  margin: 6px 0 10px;
}

.dm-content :deep(.dm-prosemirror li) {
  margin: 2px 0;
}

.dm-content :deep(.dm-prosemirror li > p) {
  margin: 0;
}

/* 任务清单（TaskList） */
.dm-content :deep(.dm-prosemirror ul[data-type="taskList"]) {
  list-style: none;
  padding-left: 2px;
}

.dm-content :deep(.dm-prosemirror ul[data-type="taskList"] li) {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  margin: 4px 0;
}

.dm-content :deep(.dm-prosemirror ul[data-type="taskList"] li > label) {
  flex: 0 0 auto;
  margin-top: 4px;
  user-select: none;
}

.dm-content :deep(.dm-prosemirror ul[data-type="taskList"] li > label input[type="checkbox"]) {
  width: 14px;
  height: 14px;
  accent-color: var(--accent);
  cursor: pointer;
}

.dm-content :deep(.dm-prosemirror ul[data-type="taskList"] li[data-checked="true"] > div) {
  color: var(--tx-9);
  text-decoration: line-through;
}

.dm-content :deep(.dm-prosemirror ul[data-type="taskList"] li > div) {
  flex: 1;
  min-width: 0;
}

.dm-content :deep(.dm-prosemirror blockquote) {
  margin: 10px 0;
  padding: 6px 14px;
  border-left: 3px solid var(--accent);
  background: var(--bg-note);
  border-radius: 0 6px 6px 0;
  color: var(--tx-4);
}

.dm-content :deep(.dm-prosemirror hr) {
  border: 0;
  border-top: 1px solid var(--line-b);
  margin: 18px 0;
}

.dm-content :deep(.dm-prosemirror code) {
  background: var(--bg-code);
  border: 1px solid var(--line-d);
  padding: 1px 5px;
  border-radius: 4px;
  font-size: 12px;
  color: var(--ok-code);
  font-family: "SF Mono", Menlo, Consolas, monospace;
}

.dm-content :deep(.dm-prosemirror pre) {
  background: var(--bg-code);
  border: 1px solid var(--line-b);
  border-radius: 8px;
  padding: 12px 14px;
  overflow: auto;
  margin: 10px 0;
  line-height: 1.65;
}

.dm-content :deep(.dm-prosemirror pre code) {
  background: transparent;
  border: 0;
  padding: 0;
  color: var(--tx-2);
  font-size: 12px;
}

/* 可调宽表格 */
.dm-content :deep(.dm-prosemirror .tableWrapper) {
  overflow-x: auto;
  margin: 12px 0;
}

.dm-content :deep(.dm-prosemirror table) {
  width: 100%;
  border-collapse: collapse;
  table-layout: fixed;
  font-size: 12.5px;
}

.dm-content :deep(.dm-prosemirror th),
.dm-content :deep(.dm-prosemirror td) {
  border: 1px solid var(--line-b);
  padding: 7px 10px;
  vertical-align: top;
  position: relative;
  min-width: 64px;
}

.dm-content :deep(.dm-prosemirror th) {
  background: var(--bg-th);
  color: var(--tx-1);
  font-weight: 600;
  text-align: left;
}

.dm-content :deep(.dm-prosemirror .selectedCell::after) {
  content: '';
  position: absolute;
  inset: 0;
  background: rgba(125, 184, 232, 0.16);
  pointer-events: none;
}

.dm-content :deep(.dm-prosemirror .column-resize-handle) {
  position: absolute;
  right: -2px;
  top: 0;
  bottom: 0;
  width: 4px;
  background: var(--info);
  cursor: col-resize;
}

/* 代码块 lowlight 语法高亮（自动适配深/浅主题变量） */
.dm-content :deep(.hljs-comment),
.dm-content :deep(.hljs-quote) { color: var(--tx-10); font-style: italic; }
.dm-content :deep(.hljs-keyword),
.dm-content :deep(.hljs-selector-tag) { color: var(--purple); }
.dm-content :deep(.hljs-string),
.dm-content :deep(.hljs-attr) { color: var(--ok-code); }
.dm-content :deep(.hljs-number),
.dm-content :deep(.hljs-literal) { color:var(--warn-2); }
.dm-content :deep(.hljs-title),
.dm-content :deep(.hljs-function),
.dm-content :deep(.hljs-section) { color: var(--info); }
.dm-content :deep(.hljs-built_in),
.dm-content :deep(.hljs-type) { color:var(--accent-tx2); }
.dm-content :deep(.hljs-variable),
.dm-content :deep(.hljs-name) { color:var(--err-2); }
</style>
