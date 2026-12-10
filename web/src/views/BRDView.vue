<script setup>
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import DocmostEditor from '../components/DocmostEditor.vue';
import { S, refresh, toast, currentProject, currentWorkspace } from '../store.js';
import { api } from '../api.js';
import { brdAPI } from '../brd-api.js';
import { icon } from '../icons.js';

const brd = computed(() => S.brd?.project === S.projId ? S.brd : null);
const proj = computed(() => currentProject());
const ws = computed(() => currentWorkspace());
const title = computed(() => {
  const p = proj.value;
  if (!p) return 'BRD';
  return 'BRD · ' + (ws.value ? ws.value.name + ' / ' : '') + p.name;
});
const can = computed(() => S.roleSigned && S.acts.includes('brd'));
const selected = ref('');
const historical = ref(null);
const historyError = ref('');
const readingHistory = computed(() => !!selected.value);
let historyRequest;
const writing = ref(false);
const ownWrite = ref(null);
const canEdit = computed(() => can.value && !!brd.value && !readingHistory.value && !writing.value && !ownWrite.value);
const visibleVersion = computed(() => readingHistory.value ? historical.value : brd.value?.versions?.at(-1));
const fileInput = ref(null);
let fileProject = '';
const byteLimit = 1024 * 1024;
const encoder = new TextEncoder();
const text = ref('');
const visibleText = computed(() => readingHistory.value ? historical.value?.text || '' : text.value);
const overLimit = computed(() => encoder.encode(text.value).length > byteLimit);
const note = ref('');
const suggesting = ref(false);
const worker = computed(() => S.agents.find((a) => a.id === 'x-ba')?.worker);
const canSuggest = computed(() => canEdit.value && worker.value?.model && worker.value.canRun && !worker.value.running && !suggesting.value && !!text.value.trim());
const dirty = computed(() => text.value !== (brd.value?.text || ''));
const canConfirm = computed(() => canEdit.value && !dirty.value && brd.value?.v && brd.value.st === 'draft');
const templateOpen = ref(false);
const insertedTemplate = ref('');
const templateText = computed(() => [
  '## 待确认事项',
  '- ' + (proj.value?.name || '本项目') + '：谁在什么场景下用、现在怎么解决',
  '- 做完之后哪个数会变（量化口径）',
  '- 不做的话哪个数不会变',
  '- 边界与例外：哪些情况不做 / 要人工确认',
].join('\n'));
const canAppendTemplate = computed(() => canEdit.value && !text.value.includes(templateText.value));
const undoStart = computed(() => {
  if (!insertedTemplate.value) return -1;
  // 只撤销仍可唯一识别的原插入片段，避免覆盖此后录入的文字。
  const start = text.value.indexOf(insertedTemplate.value);
  return start === text.value.lastIndexOf(insertedTemplate.value) ? start : -1;
});

function replaceDraft(snapshot) {
  text.value = snapshot?.text || '';
  templateOpen.value = false;
  insertedTemplate.value = '';
}

watch(
  [() => S.projId, brd, ownWrite],
  ([project, snapshot, write], [previousProject, previous]) => {
    if (project !== previousProject) {
      ownWrite.value = null;
      note.value = '';
      showLatest();
      replaceDraft(snapshot);
      return;
    }
    // SSE 可能先于写响应到达。以版本已出现在服务端投影为准更新本次写入的正文。
    if (write?.project === project && snapshot?.versions?.some(version => version.v === write.version)) {
      ownWrite.value = null;
      replaceDraft(snapshot);
      return;
    }
    if (snapshot?.v !== previous?.v && text.value === (previous?.text || '')) {
      replaceDraft(snapshot);
    }
  },
  { immediate: true },
);

function refreshAfterWrite(project, version) {
  if (S.projId === project) ownWrite.value = { project, version };
  return refresh();
}

onBeforeUnmount(() => historyRequest?.abort());

function onEditorUpdate(val) {
  if (canEdit.value) text.value = val;
}

function showLatest() {
  historyRequest?.abort();
  historyRequest = null;
  selected.value = '';
  historical.value = null;
  historyError.value = '';
}

async function showVersion(version) {
  showLatest();
  if (version === brd.value?.v) return;
  selected.value = version;
  templateOpen.value = false;
  const request = new AbortController();
  historyRequest = request;
  try {
    const snapshot = await brdAPI.version(S.projId, version, request.signal);
    if (historyRequest === request) historical.value = snapshot;
  } catch (error) {
    if (historyRequest === request) historyError.value = error.message;
  }
}

function chooseFile() {
  fileProject = S.projId;
  fileInput.value?.click();
}

async function upload(event) {
  const [file] = event.target.files;
  event.target.value = '';
  const project = S.projId;
  const chosenFor = fileProject;
  fileProject = '';
  if (!file || !canEdit.value || (chosenFor && chosenFor !== project)) return;
  if (file.size > byteLimit) {
    toast('BRD 正文不能超过 1 MiB', 'err');
    return;
  }
  writing.value = true;
  try {
    const draft = await brdAPI.upload(project, file);
    toast('已上传 BRD ' + draft.v, 'ok');
    if (S.projId === project) note.value = '';
    await refreshAfterWrite(project, draft.v);
  } catch (error) {
    toast(error.message, 'err');
  } finally {
    writing.value = false;
  }
}

async function save() {
  if (!can.value) {
    toast('工作台会话准备中', 'err');
    return;
  }
  if (!canEdit.value || overLimit.value) return;
  if (!text.value.trim()) {
    toast('内容为空，不能保存', 'err');
    return;
  }
  const project = brd.value.project;
  const savedNote = note.value;
  writing.value = true;
  try {
    const j = await api.saveBRD(text.value, savedNote, project);
    toast('已保存草稿 ' + j.v, 'ok');
    if (S.projId === project && note.value === savedNote) note.value = '';
    await refreshAfterWrite(project, j.v);
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    writing.value = false;
  }
}

async function confirm() {
  if (!canConfirm.value) return;
  const { project, v: version } = brd.value;
  if (!window.confirm('提交确认「' + proj.value.name + '」的 BRD ' + version + '？后续流程将使用此版本。')) return;

  writing.value = true;
  try {
    await brdAPI.confirm(project, version);
    toast('已确认 BRD ' + version, 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
    if (e.status === 409) await refresh();
  } finally {
    writing.value = false;
  }
}

async function suggest() {
  if (!canSuggest.value) return;
  const projectId = S.projId;
  const original = text.value;
  suggesting.value = true;
  try {
    const j = await api.runWorker('x-ba', {
      task: `请为「${proj.value?.name || '本项目'}」续写 BRD 的下一节。只返回新增正文。\n\n${original}`,
    });
    // 请求期间切了项目或修改了正文，结果不再基于当前草稿。
    if (S.projId !== projectId || text.value !== original || !canEdit.value) {
      toast('BRD 上下文已变化，请重新发起续写', 'warn');
      return;
    }
    text.value = original + '\n\n' + j.text + '\n';
    toast('已用 ' + j.model + ' 续写，内容尚未保存', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    suggesting.value = false;
  }
}

function appendTemplate() {
  if (!canAppendTemplate.value) return;
  const trailingLineBreaks = text.value.match(/\n{0,2}$/)[0].length;
  const separator = text.value ? '\n'.repeat(2 - trailingLineBreaks) : '';
  insertedTemplate.value = separator + templateText.value;
  text.value += insertedTemplate.value;
  templateOpen.value = false;
  toast('模板已追加到草稿，请检查后保存', 'ok');
}

function undoTemplate() {
  const start = undoStart.value;
  if (!canEdit.value || start < 0) return;
  text.value = text.value.slice(0, start) + text.value.slice(start + insertedTemplate.value.length);
  insertedTemplate.value = '';
  toast('已撤销模板插入', 'ok');
}
</script>

<template>
  <PageHeader
    :title="title"
    :sub="'项目级制品。BA 编辑 BRD，每次保存生成一个草稿版本。' + (proj && !proj.brd ? ' 这一份还没建过：先保存一次就是 v0.1。' : '')"
  >
    <button class="btn small" @click="S.view = 'projects'"><span v-html="icon('box', 12)" /> 返回项目</button>
    <button class="btn small" :disabled="!canSuggest" title="将当前 BRD 正文发送至火山方舟生成续写草稿" @click="suggest"><span v-html="icon('robot', 12)" /> {{ suggesting ? '正在续写…' : '让 X 续写下一节' }}</button>
    <button class="btn small" :disabled="!canEdit" :aria-expanded="canEdit && templateOpen" aria-controls="brd-template-preview" @click="templateOpen = !templateOpen">
      <span v-html="icon('doc', 12)" /> 预览待确认事项模板
    </button>
    <button v-if="insertedTemplate && canEdit" class="btn small" :disabled="undoStart < 0" :title="undoStart < 0 ? '请在正文中手动调整改动过的模板' : undefined" @click="undoTemplate">
      撤销模板插入
    </button>
    <template v-if="can">
      <input id="brd-file" ref="fileInput" type="file" accept=".md,.markdown" hidden @change="upload" />
      <button class="btn small" :disabled="!canEdit" title=".md / .markdown · UTF-8 · 1 MiB" @click="chooseFile">上传 Markdown</button>
    </template>
    <button class="btn small primary" :disabled="!canEdit || overLimit" @click="save">保存为草稿</button>
    <button v-if="can" class="btn small primary" :disabled="!canConfirm" :title="dirty ? '请先保存当前编辑内容' : undefined" @click="confirm">提交确认</button>
  </PageHeader>

  <div v-if="!can" class="perm-note">
    <span v-html="icon('lock', 12)" /> 工作台会话准备中。
  </div>

  <div v-if="!brd" class="card">
    <div role="status" class="small muted">
      <span v-if="!S.projId">请选择项目。</span>
      <span v-else-if="S.brdError">BRD 加载失败。{{ S.brdError }}</span>
      <span v-else>正在加载 BRD…</span>
    </div>
    <button v-if="S.brdError" class="btn small" @click="refresh">重新加载</button>
  </div>

  <template v-else>
    <section v-show="templateOpen && canEdit" id="brd-template-preview" class="card" aria-labelledby="brd-template-heading">
      <div class="ch"><h3 id="brd-template-heading">待确认事项模板</h3></div>
      <pre class="brd-template-text">{{ templateText }}</pre>
      <div class="row">
        <button class="btn small" @click="templateOpen = false">取消预览</button>
        <button class="btn small primary" :disabled="!canAppendTemplate" @click="appendTemplate">追加到草稿</button>
      </div>
    </section>

    <div class="card" style="padding: 0; overflow: hidden; margin-bottom: 11px">
      <div class="ed-bar">
        <span class="mono small" style="color: var(--info)">{{ visibleVersion?.file || 'BRD.md' }}</span>
        <a v-if="visibleVersion?.file" class="btn small" :href="brdAPI.originalURL(S.projId, visibleVersion.v)">下载原件</a>
        <span class="spacer" style="flex: 1" />
        <template v-if="readingHistory">
          <span class="small muted">历史版本 {{ selected }} · 只读</span>
          <button class="btn small" @click="showLatest">回到最新</button>
        </template>
        <template v-else>
          <span class="small muted">{{ text.length }} 字 · {{ text.split('\n').length }} 行</span>
          <span v-if="overLimit" role="status" class="tag t-warn">正文超过 1 MiB</span>
          <span v-if="dirty" class="tag t-warn" style="margin-left: 8px">未保存</span>
          <input v-model="note" :disabled="!canEdit" placeholder="保存说明（可选）" style="width: 200px; margin-left: 8px; padding: 4px 8px; font-size: 11px" />
        </template>
      </div>
      <div v-if="readingHistory && !historical" class="card small muted" role="status">
        {{ historyError || '正在加载历史版本…' }}
        <button v-if="historyError" class="btn small" @click="showVersion(selected)">重新加载</button>
      </div>
      <DocmostEditor
        v-else
        :model-value="visibleText"
        :readonly="!canEdit"
        editor-id="brd-ed"
        aria-label="BRD 正文"
        placeholder="撰写项目 BRD，输入 / 插入标题、表格、任务清单、代码块或流程图…"
        min-height="460px"
        max-height="clamp(460px, calc(100vh - 300px), 74vh)"
        @update:model-value="onEditorUpdate"
      />
    </div>

    <div class="card">
      <div class="ch">
        <span v-html="icon('git')" /><h3>BRD 版本线（渐进）</h3><span class="spacer" />
        <span v-if="brd.confirmedVersion" class="small muted" role="status">已确认 {{ brd.confirmedVersion }} · 后续流程使用此版本</span>
        <span v-else-if="brd.v" class="small muted" role="status">{{ brd.v }} · 待提交确认</span>
      </div>
      <div v-for="v in (brd.versions || []).slice().reverse()" :key="v.v + v.at" class="row" style="padding: 5px 0; border-bottom: 1px solid var(--line-e); font-size: 11.5px">
        <button class="btn small mono" :aria-pressed="(selected || brd.v) === v.v" @click="showVersion(v.v)">{{ v.v }}</button>
        <span class="tag" :class="v.st === 'draft' ? 't-warn' : v.st === 'superseded' ? 't-gray' : 't-ok'" style="font-size: 9px">
          {{ v.st === 'draft' ? '草稿' : v.st === 'superseded' ? '已被覆盖' : '已接受' }}
        </span>
        <span class="muted" style="flex: 1">{{ v.note }}<span v-if="v.file"> · {{ v.file }}</span></span>
        <span v-if="v.confirmedBy" class="small muted">确认 {{ v.confirmedBy }} · {{ v.confirmedAt }}</span>
        <span class="small muted">{{ v.by }} · {{ v.at }}</span>
      </div>
      <div v-if="!(brd.versions || []).length" class="small muted">还没有版本。上传或保存后生成 v0.1 草稿。</div>
    </div>
  </template>
</template>

<style scoped>
.brd-template-text {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  color: var(--tx-2);
  line-height: 1.8;
  padding: 10px 12px;
  background: var(--bg-editor);
  border-radius: 6px;
}
</style>
