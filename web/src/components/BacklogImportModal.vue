<script setup>
import { computed, ref, watch } from 'vue';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { S, refresh, toast } from '../store.js';
import {
  MAX_BACKLOG_IMPORT_BYTES,
  backlogTemplate,
  downloadBacklogTemplate,
  parseBacklogMarkdown,
  splitDataScopeList,
} from '../backlog-md.js';

const props = defineProps({
  open: { type: Boolean, default: false },
  unitId: { type: String, required: true },
  unitName: { type: String, default: '' },
  nextVersion: { type: String, default: '1.0.1' },
  existingItems: { type: Array, default: () => [] },
  initialFile: { type: String, default: '' },
  initialText: { type: String, default: '' },
});

const emit = defineEmits(['close', 'imported']);

const fileInput = ref(null);
const fileName = ref('backlog.md');
const text = ref('');
const note = ref('');
const defaultData = ref('');
const defaultAcceptBy = ref('BA 业务');
const defaultComplyBy = ref('SA 系统');
const syncProjection = ref(true);
const dragging = ref(false);
const submitting = ref(false);

const canImport = computed(() => (S.acts || []).includes('backlog'));
const parsed = computed(() => parseBacklogMarkdown(text.value, props.existingItems, {
  defaultData: splitDataScopeList(defaultData.value),
  defaultAcceptBy: defaultAcceptBy.value.trim(),
  defaultComplyBy: defaultComplyBy.value.trim(),
}));
const addCount = computed(() => parsed.value.diff.filter((d) => d.change === 'add').length);
const updateCount = computed(() => parsed.value.diff.filter((d) => d.change === 'update').length);
const keepCount = computed(() => parsed.value.diff.filter((d) => d.change === 'keep').length);
const overLimit = computed(() => new TextEncoder().encode(text.value).length > MAX_BACKLOG_IMPORT_BYTES);
const canSubmit = computed(() => canImport.value && !submitting.value && !overLimit.value && parsed.value.errors.length === 0);

watch(
  () => [props.open, props.initialFile, props.initialText],
  ([isOpen, initFile, initText]) => {
    if (!isOpen) return;
    dragging.value = false;
    submitting.value = false;
    syncProjection.value = true;
    fileName.value = initFile || 'backlog.md';
    text.value = initText || '';
    note.value = initFile ? '手动导入 ' + initFile : '';
  },
  { immediate: true },
);

function pickFile() {
  if (!fileInput.value) return;
  fileInput.value.value = '';
  fileInput.value.click();
}

function readLocalFile(file) {
  if (!file) return;
  if (!/\.(md|markdown)$/i.test(file.name)) {
    toast('只支持导入 .md / .markdown 格式的文件', 'err');
    return;
  }
  if (file.size > MAX_BACKLOG_IMPORT_BYTES) {
    toast('backlog.md 文件不能超过 1 MiB', 'err');
    return;
  }
  const reader = new FileReader();
  reader.onload = () => {
    fileName.value = file.name;
    text.value = String(reader.result || '');
    note.value = '手动导入 ' + file.name;
    toast('已读取本地文件：' + file.name, 'ok');
  };
  reader.onerror = () => toast('读取本地文件失败，请重试', 'err');
  reader.readAsText(file, 'utf-8');
}

function onFileChange(e) {
  const file = e.target.files && e.target.files[0];
  readLocalFile(file);
}

function onDrop(e) {
  e.preventDefault();
  dragging.value = false;
  const file = e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files[0];
  if (file) readLocalFile(file);
}

function fillTemplate() {
  fileName.value = 'backlog-template.md';
  text.value = backlogTemplate(props.unitName);
  note.value = '基于标准模板创建 Backlog';
}

function downloadTpl() {
  downloadBacklogTemplate(props.unitName);
  toast('已下载标准 backlog-template.md 模板', 'ok');
}

async function submit() {
  if (!canSubmit.value || !props.unitId) return;
  submitting.value = true;
  try {
    const res = await api.importBacklog(props.unitId, {
      file: fileName.value || 'backlog.md',
      text: text.value,
      note: note.value.trim(),
      syncProjection: syncProjection.value,
      defaultData: splitDataScopeList(defaultData.value),
      defaultAcceptBy: defaultAcceptBy.value.trim(),
      defaultComplyBy: defaultComplyBy.value.trim(),
    });
    const s = res.summary || {};
    const detail = res.syncProjection
      ? `新增 ${s.added || 0} 项` + (s.updated ? `、更新 ${s.updated} 项` : '') + (s.kept ? `、保留执行态 ${s.kept} 项` : '')
      : '仅保存文档草稿';
    toast(`已导入 Backlog ${res.version}（${detail}）`, 'ok');
    await refresh();
    emit('imported', res);
    emit('close');
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    submitting.value = false;
  }
}
</script>

<template>
  <div v-if="open" class="bk-imp-mask" role="dialog" aria-modal="true" aria-labelledby="bk-imp-title" @click.self="emit('close')">
    <div class="bk-imp-modal">
      <div class="bk-imp-hd">
        <span v-html="icon('doc', 14)" />
        <h2 id="bk-imp-title">导入本地 backlog.md · {{ unitName || unitId }}</h2>
        <span class="tag t-info" style="font-size: 10px">支持拖拽 / 实时解析校验</span>
        <span class="spacer" />
        <button type="button" class="btn small" @click="downloadTpl">下载标准模板</button>
        <button type="button" class="btn small ghost" @click="emit('close')">关闭</button>
      </div>

      <div class="bk-imp-bd">
        <div v-if="!canImport" class="bk-imp-perm">
          当前角色 {{ S.roleName || S.role }} 没有 Backlog 写入权限（仅可预览解析）。
        </div>

        <input ref="fileInput" type="file" accept=".md,.markdown,text/markdown" hidden @change="onFileChange" />
        <div
          class="bk-imp-drop"
          :class="{ drag: dragging }"
          @dragover.prevent="dragging = true"
          @dragleave="dragging = false"
          @drop="onDrop"
          @click="pickFile"
        >
          <div class="row wrap" style="justify-content: center; gap: 8px" @click.stop>
            <button type="button" class="btn small primary" @click="pickFile">选择本地 backlog.md 文件</button>
            <span class="small muted">或直接把 .md 文件拖放到此处</span>
            <span class="small muted">|</span>
            <button type="button" class="btn small" @click="fillTemplate">载入标准格式示例</button>
          </div>
        </div>

        <div class="bk-imp-grid">
          <div class="bk-imp-pane">
            <div class="bk-imp-pane-hd">
              <span>Markdown 原文</span>
              <span class="tag mono" style="font-size: 10px">{{ fileName || 'backlog.md' }}</span>
              <span class="spacer" />
              <span class="small muted">{{ parsed.lines }} 行 · 可现场修改重算</span>
            </div>
            <textarea
              v-model="text"
              class="bk-imp-ta"
              spellcheck="false"
              aria-label="backlog.md 原文"
              placeholder="选择本地 backlog.md 文件，或直接粘贴 / 编辑 Markdown 内容…"
            />
          </div>

          <div class="bk-imp-pane">
            <div class="bk-imp-pane-hd">
              <span>实时解析与校验预览</span>
              <span class="spacer" />
              <span v-if="overLimit" class="tag t-err" style="font-size: 10px">超过 1 MiB</span>
              <span v-else class="tag" :class="parsed.errors.length ? 't-err' : 't-ok'" style="font-size: 10px">
                {{ parsed.errors.length ? parsed.errors.length + ' 项阻断' : '可导入' }}
              </span>
            </div>
            <div class="bk-imp-preview">
              <div class="row wrap" style="gap: 6px; margin-bottom: 8px">
                <span class="tag t-info">{{ parsed.stories }} Story</span>
                <span class="tag">{{ parsed.tasks }} Task</span>
                <span class="tag">{{ parsed.looseTasks }} 人负责任务</span>
                <span class="tag t-accent">共 {{ parsed.totalPt }} 点</span>
                <template v-if="existingItems.length">
                  <span class="tag t-ok">新增 {{ addCount }}</span>
                  <span class="tag t-info">更新 {{ updateCount }}</span>
                  <span v-if="keepCount" class="tag t-warn">保留执行态 {{ keepCount }}</span>
                </template>
              </div>

              <div v-if="parsed.errors.length || parsed.warnings.length" class="bk-imp-alerts">
                <div v-for="(err, idx) in parsed.errors" :key="'e-' + idx" class="bk-imp-alert err">{{ err }}</div>
                <div v-for="(warn, idx) in parsed.warnings" :key="'w-' + idx" class="bk-imp-alert">{{ warn }}</div>
              </div>
              <div v-else class="small" style="color:var(--ok-tx); margin-bottom: 8px">
                格式完整，无编号冲突与缺项。
              </div>

              <table v-if="parsed.diff.length" class="tb backlog-tb">
                <thead>
                  <tr>
                    <th style="width: 66px">编号</th>
                    <th>标题</th>
                    <th style="width: 40px">点</th>
                    <th style="width: 72px">负责</th>
                    <th style="width: 68px">变更</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="d in parsed.diff" :key="d.id" :class="{ 'bk-story': d.kind === 'Story', 'bk-task': d.kind !== 'Story' }">
                    <td class="mono small">{{ d.id }}</td>
                    <td class="small"><span v-if="d.parent" class="bk-branch">└</span>{{ d.title }}</td>
                    <td class="small muted">{{ d.pt || '—' }}</td>
                    <td class="small muted">{{ d.owner || '待认领' }}</td>
                    <td>
                      <span v-if="d.change === 'add'" class="tag t-ok" style="font-size: 9.5px">新增</span>
                      <span v-else-if="d.change === 'update'" class="tag t-info" style="font-size: 9.5px">更新</span>
                      <span v-else-if="d.change === 'keep'" class="tag t-warn" style="font-size: 9.5px" title="已进入执行或完成态，导入不会覆盖状态">保留态</span>
                      <span v-else class="tag t-gray" style="font-size: 9.5px">无变化</span>
                    </td>
                  </tr>
                </tbody>
              </table>
              <div v-else class="small muted" style="padding: 16px; text-align: center">
                在左侧选择文件或粘贴 backlog.md 后，这里实时展示解析结果与增量对照。
              </div>
            </div>
          </div>
        </div>

        <div v-if="syncProjection" class="bk-imp-defaults">
          <div class="small muted" style="margin-bottom: 6px">
            默认准入补齐（仅对 backlog.md 中未单独写明数据范围 / 责任人的 Story 生效，便于导入后直接发起构建）
          </div>
          <div class="row wrap" style="gap: 8px">
            <label class="bk-imp-field" style="flex: 1.5">
              <span>默认数据范围（库表/字段，逗号分隔）</span>
              <input v-model="defaultData" placeholder="例如：fg_01_invest, fg_02_version" />
            </label>
            <label class="bk-imp-field" style="flex: 0.8">
              <span>默认验收人</span>
              <input v-model="defaultAcceptBy" placeholder="BA 业务" />
            </label>
            <label class="bk-imp-field" style="flex: 0.8">
              <span>默认合规背责人</span>
              <input v-model="defaultComplyBy" placeholder="SA 系统" />
            </label>
          </div>
        </div>
      </div>

      <div class="bk-imp-ft">
        <label class="row small" style="gap: 6px; cursor: pointer">
          <input v-model="syncProjection" type="checkbox" />
          <span>同步生成 / 更新工作项执行投影</span>
        </label>
        <input
          v-model="note"
          class="bk-imp-note"
          maxlength="120"
          placeholder="保存说明（可选，例如：第 2 轮评审更新）"
        />
        <span class="spacer" />
        <span class="small muted">目标版本：<b class="mono">{{ nextVersion }}</b>（草稿）</span>
        <button type="button" class="btn small" @click="emit('close')">取消</button>
        <button type="button" class="btn small primary" :disabled="!canSubmit" @click="submit">
          {{ submitting ? '正在导入…' : `确认导入 ${nextVersion}（${syncProjection ? parsed.items.length + ' 条工作项' : '仅存文档'}）` }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.bk-imp-mask {
  position: fixed;
  inset: 0;
  background: var(--mask);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 80;
  padding: 16px;
}
.bk-imp-modal {
  width: min(1020px, 96vw);
  max-height: 90vh;
  background: var(--bg-modal);
  border: 1px solid var(--line-c);
  border-radius: 12px;
  box-shadow: 0 18px 48px var(--shadow-1);
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.bk-imp-hd {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--line-1);
  background: var(--bg-top);
}
.bk-imp-hd h2 {
  font-size: 14px;
  margin: 0;
  font-weight: 650;
}
.bk-imp-bd {
  padding: 14px 16px;
  overflow: auto;
  flex: 1;
}
.bk-imp-ft {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 16px;
  border-top: 1px solid var(--line-1);
  background: var(--bg-inset);
  flex-wrap: wrap;
}
.bk-imp-perm {
  padding: 8px 11px;
  border-radius: 8px;
  border: 1px solid var(--line-warn2);
  background: var(--bg-warn-soft2);
  color:var(--warn-2);
  font-size: 11.5px;
  margin-bottom: 10px;
}
.bk-imp-drop {
  border: 1.5px dashed var(--line-hover);
  border-radius: 10px;
  padding: 12px 14px;
  background: var(--bg-inset);
  cursor: pointer;
  transition: .15s;
}
.bk-imp-drop:hover,
.bk-imp-drop.drag {
  border-color: var(--accent);
  background: var(--bg-accent-soft);
}
.bk-imp-grid {
  display: grid;
  grid-template-columns: 1fr 1.12fr;
  gap: 12px;
  margin-top: 11px;
}
@media (max-width: 900px) {
  .bk-imp-grid {
    grid-template-columns: 1fr;
  }
}
.bk-imp-pane {
  border: 1px solid var(--line-c);
  border-radius: 9px;
  background: var(--bg-card);
  overflow: hidden;
  display: flex;
  flex-direction: column;
}
.bk-imp-pane-hd {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 7px 11px;
  background: var(--bg-inset);
  border-bottom: 1px solid var(--line-1);
  font-size: 11.5px;
  font-weight: 600;
}
.bk-imp-ta {
  width: 100%;
  min-height: 300px;
  border: 0;
  background: var(--bg-editor);
  color: var(--tx-0);
  padding: 11px 12px;
  font: 11.5px/1.65 "SF Mono", Menlo, Consolas, monospace;
  resize: vertical;
  outline: none;
  flex: 1;
}
.bk-imp-preview {
  max-height: 340px;
  overflow: auto;
  padding: 10px 12px;
}
.bk-imp-alerts {
  margin-bottom: 8px;
}
.bk-imp-alert {
  padding: 6px 9px;
  border-radius: 7px;
  font-size: 11.5px;
  margin-bottom: 5px;
  border: 1px solid var(--line-warn2);
  background: var(--bg-warn-soft2);
  color:var(--warn-2);
}
.bk-imp-alert.err {
  border-color: var(--line-err3);
  background: var(--bg-err-soft3);
  color:var(--err-2);
}
.bk-imp-note {
  padding: 5px 9px;
  border-radius: 6px;
  border: 1px solid var(--line-h);
  background: var(--bg-editor);
  color: var(--tx-0);
  font-size: 11.5px;
  width: 220px;
}
.bk-imp-defaults {
  margin-top: 10px;
  padding: 9px 11px;
  border: 1px solid var(--line-c);
  border-radius: 9px;
  background: var(--bg-inset);
}
.bk-imp-field {
  display: flex;
  flex-direction: column;
  gap: 3px;
  font-size: 11px;
  color: var(--tx-7);
}
.bk-imp-field input {
  padding: 5px 8px;
  border-radius: 6px;
  border: 1px solid var(--line-h);
  background: var(--bg-editor);
  color: var(--tx-0);
  font-size: 11.5px;
}
</style>
