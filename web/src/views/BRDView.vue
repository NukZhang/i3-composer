<script setup>
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import DocmostEditor from '../components/DocmostEditor.vue';
import { S, refresh, toast, currentProject, currentWorkspace } from '../store.js';
import { api } from '../api.js';
import { brdAPI, brdReviewAPI } from '../brd-api.js';
import { icon } from '../icons.js';
import {
  brdConfirmNeedsReason,
  brdConfirmReasonError,
  brdKnowledgeNotice,
  brdReviewCanRun,
  brdReviewHeadline,
  brdReviewScopeText,
  brdVerdictMeta,
  groupBRDReviewItems,
} from '../brdReview.js';
import { brdPullCanRun, pullKindLabel, pullResult } from '../connectorPull.js';
import {
  brdTemplateAlertItems,
  brdTemplateBadge,
  brdTemplateCountSummary,
  brdTemplateSectionLabel,
  brdTemplateSectionTone,
} from '../brdTemplate.js';

const brd = computed(() => S.brd?.project === S.projId ? S.brd : null);
const proj = computed(() => currentProject());
const ws = computed(() => currentWorkspace());
const title = computed(() => {
  const p = proj.value;
  if (!p) return 'BRD';
  return 'BRD · ' + (ws.value ? ws.value.name + ' / ' : '') + p.name;
});
const can = computed(() => S.roleSigned && S.acts.includes('brd'));

// BRD 评审（Gitee #IL2RJ8）：结论、失效判定与知识库范围一律读服务端下发的那一份。
// 页面不自己重算「这一版评审过没有」——失效是服务端的读时判断。
const review = computed(() => brd.value?.review || null);
const reviewStale = computed(() => !!brd.value?.reviewStale);
const reviewHeadline = computed(() => brdReviewHeadline({
  review: review.value, stale: reviewStale.value, current: brd.value?.v, version: brd.value?.v,
}));
const reviewGroups = computed(() => groupBRDReviewItems(review.value?.items));
const knowledgeNotice = computed(() => brdKnowledgeNotice({
  knowledgeBase: brd.value?.knowledgeBase, knowledgeNote: brd.value?.knowledgeNote,
}));
const scopeText = computed(() => brdReviewScopeText(brd.value?.reviewScope));
const reviewRun = computed(() => brd.value?.reviewStatus || null);
const reviewRunning = computed(() => !!reviewRun.value?.running);
const reviewStarting = ref(false);
const reviewFailed = computed(() => !!reviewRun.value?.error && !reviewRunning.value);
const confirmReason = ref('');
// 需要理由的是「这一版自己的、还作数的阻断结论」：失效的旧评审不拦确认。
const currentReview = computed(() => (review.value ? { ...review.value, stale: reviewStale.value } : null));
const needsReason = computed(() => brdConfirmNeedsReason(currentReview.value));
const reasonError = computed(() => brdConfirmReasonError(currentReview.value, confirmReason.value));
// 已确认版本上落账的理由（有阻断项时确认人写下的那一句）。
const confirmedReason = computed(() => {
  const list = brd.value?.versions || [];
  const done = list.find((v) => v.v === brd.value?.confirmedVersion);
  return done?.confirmReason || '';
});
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
// 标准 BRD 模板解析与缺失检查（Gitee #IL5685）：默认读服务端 GET /api/brd 随版本下发的 templateCheck，
// 编辑草稿未保存时可点「立即按模板检查」走 POST /api/brd/check 实时刷新。
const liveTemplateCheck = ref(null);
const templateChecking = ref(false);
const templateLoading = ref(false);
const activeTemplateCheck = computed(() => {
  if (readingHistory.value) return null;
  if (liveTemplateCheck.value) return liveTemplateCheck.value;
  return brd.value?.templateCheck || null;
});
const templateBadge = computed(() => brdTemplateBadge(activeTemplateCheck.value));
const templateCounts = computed(() => brdTemplateCountSummary(activeTemplateCheck.value));
const templateAlerts = computed(() => brdTemplateAlertItems(activeTemplateCheck.value));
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
  liveTemplateCheck.value = null;
}

// 评审轮询的定时器声明放在主 watch 之前：主 watch 是 immediate 的，
// 它在 setup 阶段就会调用 stopReviewPoll；定时器变量若声明在后面会撞 TDZ。
let reviewTimer = null;
let reviewPollFor = '';

watch(
  [() => S.projId, brd, ownWrite],
  ([project, snapshot, write], [previousProject, previous]) => {
    if (project !== previousProject) {
      ownWrite.value = null;
      note.value = '';
      stopReviewPoll();
      confirmReason.value = '';
      showLatest();
      replaceDraft(snapshot);
      return;
    }
    // 切到别的版本线（新版落账、重评落账）时，确认理由块收起：它属于上一版。
    if (snapshot?.v !== previous?.v) {
      confirmReason.value = '';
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

onBeforeUnmount(() => {
  historyRequest?.abort();
  stopReviewPoll();
});

function onEditorUpdate(val) {
  if (canEdit.value) {
    text.value = val;
    liveTemplateCheck.value = null;
  }
}

async function runTemplateCheck() {
  if (templateChecking.value) return;
  templateChecking.value = true;
  try {
    const file = visibleVersion.value?.file || (brd.value?.v || 'draft.md');
    liveTemplateCheck.value = await brdAPI.checkTemplate(text.value, file);
  } catch (e) {
    toast('模板检查失败：' + e.message, 'err');
  } finally {
    templateChecking.value = false;
  }
}

async function loadStandardTemplate() {
  if (!canEdit.value || templateLoading.value) return;
  if (text.value.trim() && !window.confirm('当前编辑器已有正文，载入标准模板将替换编辑器中的未保存内容（不会自动覆盖已保存版本）。确定继续？')) {
    return;
  }
  templateLoading.value = true;
  try {
    const spec = await brdAPI.templateSpec(proj.value?.name || '');
    if (spec?.markdown) {
      text.value = spec.markdown;
      liveTemplateCheck.value = await brdAPI.checkTemplate(spec.markdown, spec.filename || 'i3-brd-template.md');
      toast('已载入标准 BRD 模板，请替换为实际业务内容后保存', 'ok');
    }
  } catch (e) {
    toast('载入标准模板失败：' + e.message, 'err');
  } finally {
    templateLoading.value = false;
  }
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
  if (!canConfirm.value || writing.value) return;
  const { project, v: version } = brd.value;
  // 有阻断项时先要理由：评审只给意见，但「明知有阻断还确认」必须留下为什么。
  // 服务端同样会拒（400），这里先拦一次是为了让人在同一处把话写完，不是替代服务端校验。
  if (needsReason.value && reasonError.value) {
    toast(reasonError.value, 'err');
    return;
  }
  const prompt = needsReason.value
    ? '这一版评审结论为有阻断项。确认「' + proj.value.name + '」的 BRD ' + version + '？理由会随确认记录在案。'
    : '提交确认「' + proj.value.name + '」的 BRD ' + version + '？后续流程将使用此版本。';
  if (!window.confirm(prompt)) return;

  writing.value = true;
  try {
    const reason = needsReason.value ? confirmReason.value.trim() : '';
    const out = await brdAPI.confirm(project, version, reason);
    // 回执里的 reviewed=false 就是「未评审」：确认照常，但页面上要说清这一版没评审过。
    toast(out?.reviewed === false ? '已确认 BRD ' + version + '（未评审）' : '已确认 BRD ' + version, 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
    if (e.status === 409) await refresh();
  } finally {
    writing.value = false;
  }
}

// startReview 发起一次评审（异步）：受理后按现状轮询，直到 running 变 false；
// 失败原因用服务端原文（reviewStatus.error），不自己编一句「失败了」。
function stopReviewPoll() {
  if (reviewTimer) clearTimeout(reviewTimer);
  reviewTimer = null;
  reviewPollFor = '';
}

// ensureReviewPoll 盯着「这个项目这一版」的评审跑完。轮询键带项目与版本：
// 中途换了项目或出了新版，就停下，不给新上下文套旧进度。
function ensureReviewPoll(project, version) {
  const key = project + '|' + version;
  if (reviewTimer && reviewPollFor === key) return;
  stopReviewPoll();
  reviewPollFor = key;
  reviewTimer = setTimeout(async () => {
    reviewTimer = null;
    if (S.projId !== project || brd.value?.v !== version) {
      reviewPollFor = '';
      return;
    }
    await refresh();
    if (brd.value?.reviewStatus?.running) {
      reviewTimer = setTimeout(() => ensureReviewPoll(project, version), 2000);
    } else {
      reviewPollFor = '';
    }
  }, 2000);
}

const canReview = computed(() => brdReviewCanRun({
  canEdit: can.value && !readingHistory.value && !writing.value && !reviewStarting.value,
  dirty: dirty.value,
  running: reviewRunning.value,
  version: brd.value?.v,
  current: brd.value?.versions?.at(-1)?.v,
  hasText: !!text.value.trim(),
}));

async function startReview() {
  if (!canReview.value || reviewStarting.value) return;
  const { project, v: version } = brd.value;
  reviewStarting.value = true;
  try {
    const out = await brdReviewAPI.start(project, version);
    if (out?.started === false) {
      toast('已有评审在跑，等它结束', 'warn');
    } else {
      toast('已发起 ' + version + ' 的评审，正在后台生成意见', 'ok');
    }
    await refresh();
    ensureReviewPoll(project, version);
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    reviewStarting.value = false;
  }
}

// 从连接器拉 BRD（Gitee #IL2RJ7）：显式动作，不做后台轮询、不静默覆盖。
//
// 连接器列表只对 PA / SA 可读；读不到就不显示入口，而是说明为什么没有入口。
// 拉取结果是三种结局之一（新增 / 已是最新 / 冲突不覆盖），文案与色调由
// connectorPull.js 的纯函数给出，页面不另写一套解释。
const canReadConnectors = computed(() => S.roleSigned && (S.role === 'PA' || S.role === 'SA'));
const connectorOptions = ref([]);
const connectorNote = ref('');
const pullOpen = ref(false);
const pullForm = ref({ connectorId: '', documentId: '' });
const pullBusy = ref(false);
const pullOutcome = ref(null);
const pullError = ref('');

const pullCanRun = computed(() => brdPullCanRun({
  canRead: canReadConnectors.value && can.value,
  project: S.projId,
  connectorId: pullForm.value.connectorId,
  documentId: pullForm.value.documentId,
  busy: pullBusy.value,
}));

async function loadConnectorOptions() {
  connectorOptions.value = [];
  connectorNote.value = '';
  if (!canReadConnectors.value) return;
  try {
    const j = await api.connectors();
    const rows = j.connectors || [];
    connectorOptions.value = rows.filter((c) => !c.disabled && (c.capabilities || []).includes('brd.read'));
    connectorNote.value = j.workbuddy?.note || '';
  } catch (e) {
    connectorNote.value = '读不到连接器登记：' + e.message;
  }
}

function openPull() {
  if (!canReadConnectors.value) return;
  pullOpen.value = true;
  pullError.value = '';
  pullOutcome.value = null;
  loadConnectorOptions();
}

// 拉取入口只在有可选连接器时出现；没有登记时说明怎么登记，不留半截按钮。
const canOpenPull = computed(() => canReadConnectors.value && can.value);

async function pullFromConnector() {
  if (!pullCanRun.value) return;
  const project = S.projId;
  const connector = connectorOptions.value.find((c) => c.id === pullForm.value.connectorId);
  // 显式动作：拉取会把外部正文落成一版新草稿，先让人确认一次。
  if (!window.confirm(`从「${connector?.name || '连接器'}」拉取文档 ${pullForm.value.documentId}，落成「${proj.value?.name || '本项目'}」BRD 的新草稿？同一外部版本重复拉取不会新增。`)) return;
  pullBusy.value = true;
  pullError.value = '';
  pullOutcome.value = null;
  try {
    const out = await api.pullBRD(project, pullForm.value.connectorId, pullForm.value.documentId.trim());
    pullOutcome.value = pullResult(out);
    if (S.projId === project) {
      note.value = '';
      await refreshAfterWrite(project, out.v);
    }
  } catch (e) {
    // 失败回显服务端原文与稳定分类；不落占位内容，也不把 409 当成「拉取失败」含糊过去。
    if (e.body && e.body.conflict) {
      pullOutcome.value = pullResult({ conflict: true, ...e.body });
    } else {
      pullError.value = e.body?.kind
        ? pullKindLabel(e.body.kind) + '：' + (e.message || '')
        : (e.message || '拉取失败');
      pullOutcome.value = e.body?.localVersion
        ? pullResult({ conflict: true, ...e.body })
        : null;
    }
  } finally {
    pullBusy.value = false;
  }
}

// 版本的来源与外部出处：只读服务端下发的字段，页面不猜。
function versionSource(v) {
  if (v?.source) return v.source;
  return v?.file ? '手动上传' : '手动编辑';
}

function typeLabelForPull(type) {
  return type === 'workbuddy' ? 'WorkBuddy' : '通用 HTTP';
}

function externalLabel(v) {
  const ext = v?.external;
  if (!ext) return '';
  return `外部 ${ext.id} @ ${ext.version}${ext.updatedAt ? ' · 更新于 ' + ext.updatedAt : ' · 外部未提供更新时间'}`;
}

// 页面被别的入口打开（例如刷新后仍在跑）时，从服务端现状接上轮询。
// 不设 immediate：setup 阶段同步执行的回调会读到还没初始化的 ref（TDZ）。
// reviewStatus 随 /api/brd 投影到达后 reviewRunning 才变 true，那时再起轮询。
watch(
  [() => brd.value?.project, () => brd.value?.v, reviewRunning],
  ([project, version, running]) => {
    if (running && project && version) ensureReviewPoll(project, version);
    else stopReviewPoll();
  },
);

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
      <a
        class="btn small"
        :href="brdAPI.templateDownloadURL(proj?.name || '')"
        download="i3-brd-template.md"
        title="下载标准 BRD Markdown 模板，按章节填写可避免解析缺项与 PBC 漂移"
        data-testid="brd-download-template"
      ><span v-html="icon('doc', 12)" /> 下载 BRD 模板</a>
      <button class="btn small" :disabled="!canEdit" title=".md / .markdown · UTF-8 · 1 MiB" @click="chooseFile">上传 Markdown</button>
    </template>
    <!-- 从连接器拉 BRD（Gitee #IL2RJ7）：显式动作，不后台轮询；只对 PA / SA 显示入口。 -->
    <button v-if="canOpenPull" class="btn small" data-brd-pull-open aria-expanded="pullOpen" @click="openPull">
      <span v-html="icon('plug', 12)" /> 从连接器拉取
    </button>
    <button class="btn small primary" :disabled="!canEdit || overLimit" @click="save">保存为草稿</button>
    <button v-if="can" class="btn small" :disabled="!canReview" :title="reviewRunning ? '已有评审在跑' : dirty ? '请先保存当前编辑内容再评审' : (!canEdit ? '当前不可编辑' : '对当前最新草稿发起结构化评审')" @click="startReview">
      <span v-html="icon('eye', 12)" /> {{ reviewRunning ? '评审进行中…' : '发起评审' }}
    </button>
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

    <!-- 模板解析与缺失检查（Gitee #IL5685）：上传或保存后自动按标准模板核对 7 个章节，
         明确提醒缺失内容、格式问题与修复方法，确保后续路径 A 解析与输出稳定。 -->
    <section v-if="!readingHistory" class="card" aria-labelledby="brd-template-check-heading" data-testid="brd-template-check">
      <div class="ch">
        <span v-html="icon('doc')" /><h3 id="brd-template-check-heading">模板解析与缺失检查</h3>
        <span class="tag" :class="templateBadge.tone" role="status" data-testid="brd-template-check-badge">{{ templateBadge.text }}</span>
        <span class="spacer" />
        <a
          class="btn small"
          :href="brdAPI.templateDownloadURL(proj?.name || '')"
          download="i3-brd-template.md"
          data-testid="brd-template-check-download"
        >下载标准模板</a>
        <button
          v-if="canEdit"
          type="button"
          class="btn small"
          :disabled="templateLoading"
          data-testid="brd-load-standard-template"
          @click="loadStandardTemplate"
        >{{ templateLoading ? '载入中…' : '填入标准模板' }}</button>
        <button
          type="button"
          class="btn small"
          :disabled="templateChecking || !text.trim()"
          data-testid="brd-template-check-run"
          @click="runTemplateCheck"
        >{{ templateChecking ? '检查中…' : '立即按模板检查' }}</button>
      </div>

      <div v-if="!activeTemplateCheck" class="small muted" data-testid="brd-template-check-empty">
        尚未上传或保存 BRD。建议先点击「下载标准模板」或「填入标准模板」，按标准章节填写后保存/上传，系统会自动解析并提醒缺失项。
      </div>
      <template v-else>
        <div class="small" style="line-height: 1.7; margin-bottom: 6px" data-testid="brd-template-check-summary">
          <b>{{ activeTemplateCheck.summary }}</b>
          <span v-if="dirty && !liveTemplateCheck" class="tag t-warn" style="margin-left: 6px; font-size: 9px">正文有未保存修改，点「立即按模板检查」刷新</span>
        </div>
        <div class="small muted" style="margin-bottom: 8px" data-testid="brd-template-check-counts">
          识别统计：{{ templateCounts }}
        </div>

        <div class="brd-tpl-grid" data-testid="brd-template-sections">
          <div
            v-for="sec in (activeTemplateCheck.sections || [])"
            :key="sec.key"
            class="brd-tpl-cell"
            :data-testid="'brd-tpl-sec-' + sec.key"
            :data-status="sec.status"
          >
            <div class="row" style="gap: 6px; align-items: center">
              <b class="small">{{ sec.title }}</b>
              <span class="spacer" />
              <span class="tag" :class="brdTemplateSectionTone(sec)" style="font-size: 9px">{{ brdTemplateSectionLabel(sec) }}</span>
            </div>
            <div class="small muted" style="margin-top: 3px; line-height: 1.5">{{ sec.message }}</div>
          </div>
        </div>

        <div v-if="templateAlerts.length" class="brd-tpl-alerts" role="alert" data-testid="brd-template-alerts">
          <div class="small" style="font-weight: 600; color: var(--tx-3); margin-bottom: 4px">
            缺失与格式提醒（共 {{ templateAlerts.length }} 项）
          </div>
          <ul class="brd-review-items">
            <li v-for="al in templateAlerts" :key="al.key" data-testid="brd-template-alert-item">
              <div class="row" style="gap: 6px; align-items: center; margin-bottom: 2px">
                <span class="tag" :class="al.tone" style="font-size: 9px">{{ al.badge }}</span>
                <span class="small" style="font-weight: 600">{{ al.title }}</span>
              </div>
              <div class="small" style="color: var(--tx-4); line-height: 1.65">
                {{ al.text }}
                <template v-if="al.guidance"><br /><span class="muted">建议：{{ al.guidance }}</span></template>
              </div>
            </li>
          </ul>
        </div>
      </template>
    </section>

    <!-- BRD 评审（Gitee #IL2RJ8）：结论分级 + 分组条目 + 版本失效提示。
         只读服务端下发的 review / reviewStale；这一块不写账本、不改正文。 -->
    <section class="card" aria-labelledby="brd-review-heading">
      <div class="ch">
        <span v-html="icon('eye')" /><h3 id="brd-review-heading">评审结论</h3><span class="spacer" />
        <span class="tag" :class="reviewHeadline.tone" role="status" data-brd-review-headline>{{ reviewHeadline.text }}</span>
        <button v-if="can" class="btn small" :disabled="!canReview" @click="startReview">
          {{ reviewRunning ? '评审进行中…' : (review ? '重新评审' : '对当前草稿发起评审') }}
        </button>
      </div>

      <!-- 跑的状态与真实错误：失败原因原样带出，不给一句「失败了」。 -->
      <div v-if="reviewRunning" class="small muted" role="status" data-brd-review-running>
        {{ reviewRun.stage || '评审进行中…' }}
      </div>
      <div v-else-if="reviewFailed" class="honest" role="alert" data-brd-review-error>
        <b>这次评审没有结论。</b>{{ reviewRun.error }}
      </div>

      <!-- 失效提示：旧评审原样展示，但必须写明它是哪一版、当前最新是哪一版。 -->
      <div v-if="reviewStale" class="honest" role="status" data-brd-review-stale>
        <b>需重评。</b>`{{ review.v }}` 的评审已不适用于当前最新版本 `{{ brd.v }}`；重评之前请勿把上面的结论当作这一版的意见。
      </div>

      <!-- 知识库未接入的口径：这一条是硬要求，必须写明只做了文档内检查与仓库内文档比对。 -->
      <div class="small muted" role="note" data-brd-review-scope :class="{ 't-gray': !knowledgeNotice.integrated }" style="margin: 6px 0; line-height: 1.7">
        <span class="tag t-gray" style="margin-right: 6px">{{ knowledgeNotice.integrated ? '已接知识库' : '未接知识库' }}</span>{{ knowledgeNotice.text }}<br /><span style="color: var(--tx-5)">{{ scopeText }}</span>
      </div>

      <template v-if="review">
        <div class="small muted" style="margin-bottom: 6px">
          评审 {{ review.by || '—' }} · {{ review.at }} · 模型 {{ review.model || '—' }}
          <span v-if="review.scope"> · 范围 {{ review.scope }}</span>
          <span v-if="review.repoDocs && review.repoDocs.length"> · 比对文档 {{ review.repoDocs.join('、') }}</span>
          <span v-if="review.truncated" class="tag t-warn" style="margin-left: 6px; font-size: 9px">材料超出评审预算，已截断</span>
        </div>
        <div v-if="!reviewGroups.length" class="small muted">
          {{ review.verdict === 'pass' ? '这一版没有需要改的地方。' : '模型没有给出可复核的条目（缺条款位置或缺建议的条目已丢弃）。' }}
        </div>
        <div v-for="g in reviewGroups" :key="g.key" class="brd-review-group">
          <div class="small" style="color: var(--tx-3); font-weight: 600; margin-bottom: 2px">{{ g.label }}（{{ g.items.length }}）</div>
          <ul class="brd-review-items">
            <li v-for="(it, i) in g.items" :key="g.key + i">
              <span class="mono small" style="color: var(--info)">{{ it.locator }}</span>
              <div class="small" style="color: var(--tx-4); line-height: 1.7">
                依据：{{ it.basis || '（模型未给依据）' }}<br />建议：{{ it.advice }}
              </div>
            </li>
          </ul>
        </div>
      </template>
      <div v-else-if="!reviewRunning && !reviewFailed" class="small muted" data-brd-review-empty>
        这一版还没有评审。评审只产出意见，不会自动确认，也不会改 BRD 正文。
      </div>

      <!-- 有阻断项时确认必须写理由：理由随确认事实一起落账。 -->
      <div v-if="needsReason && canEdit" class="brd-confirm-reason" data-brd-confirm-reason>
        <label class="small" for="brd-confirm-reason">这一版评审结论为有阻断项，确认时必须写明理由（会随确认记录在案）</label>
        <textarea id="brd-confirm-reason" v-model="confirmReason" rows="2" maxlength="1000"
          placeholder="例如：阻断项已与业务方确认，先按现口径发布，下版补" />
        <div v-if="reasonError" class="small" style="color: var(--err-2)" role="alert">{{ reasonError }}</div>
      </div>
      <!-- 已确认的版本：理由只读展示（写完之后不再让人改历史）。 -->
      <div v-else-if="confirmedReason" class="small muted" data-brd-confirm-reason-readonly>
        确认理由：「{{ confirmedReason }}」
      </div>
    </section>

    <!-- 拉取面板：连接器下拉、外部文档标识、三种结局与失败原文。
         面板本身不占独立页面，也不在别处加菜单（与 issue 的口径一致）。 -->
    <section v-if="pullOpen && canOpenPull" class="card" aria-labelledby="brd-pull-heading" data-brd-pull-panel>
      <div class="ch">
        <span v-html="icon('plug')" /><h3 id="brd-pull-heading">从连接器拉取 BRD</h3><span class="spacer" />
        <button class="btn small" @click="pullOpen = false">收起</button>
      </div>
      <p v-if="connectorNote" class="small muted" data-brd-pull-note style="line-height: 1.7; margin-bottom: 8px">{{ connectorNote }}</p>
      <p v-if="!connectorOptions.length" class="small muted" data-brd-pull-empty>
        没有可用于拉取 BRD 的连接器。先到「配置」页登记一个并测试连通；登记只对 SA 开放。
      </p>
      <template v-else>
        <div class="row wrap" style="gap: 8px; align-items: flex-end">
          <div class="field" style="margin: 0; flex: 1 1 220px"><label>连接器</label>
            <select v-model="pullForm.connectorId" data-brd-pull-connector>
              <option value="">请选择</option>
              <option v-for="c in connectorOptions" :key="c.id" :value="c.id">{{ c.name }}（{{ typeLabelForPull(c.type) }}）</option>
            </select>
          </div>
          <div class="field" style="margin: 0; flex: 1 1 220px"><label>外部文档标识</label>
            <input v-model="pullForm.documentId" placeholder="例如 brd-123" data-brd-pull-document @keyup.enter="pullFromConnector" />
          </div>
          <button class="btn small primary" :disabled="!pullCanRun" data-brd-pull-run @click="pullFromConnector">
            {{ pullBusy ? '拉取中…' : '拉取并生成草稿' }}
          </button>
        </div>
        <div class="small muted" style="margin-top: 6px">
          同一外部文档 + 同一外部版本重复拉取不会新增版本；外部版本变新才新增一版。本地已有更新的草稿时不覆盖，会点名当前本地版本。
        </div>
      </template>
      <!-- 结局与失败逐项回显：新增 / 已是最新 / 冲突，或失败原因原文。 -->
      <div v-if="pullOutcome" class="small" data-brd-pull-outcome style="margin-top: 10px; line-height: 1.7">
        <span class="tag" :class="pullOutcome.tone">{{ pullOutcome.text }}</span>
        <div style="margin-top: 4px">{{ pullOutcome.detail }}</div>
      </div>
      <div v-if="pullError" class="honest" role="alert" data-brd-pull-error style="margin-top: 10px">
        <b>这次拉取没有结果。</b>{{ pullError }}
      </div>
    </section>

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
        <span v-if="brd.reviews && brd.reviews[v.v]" class="tag" :class="brdVerdictMeta(brd.reviews[v.v].verdict).tone" style="font-size: 9px">
          评审 {{ brdVerdictMeta(brd.reviews[v.v].verdict).text }}
        </span>
        <span v-if="brd.reviews && brd.reviews[v.v] && v.v !== brd.v" class="tag t-gray" style="font-size: 9px">需重评</span>
        <span class="tag t-gray" style="font-size: 9px" data-brd-version-source>{{ versionSource(v) }}</span>
        <span class="muted" style="flex: 1">
          {{ v.note }}<span v-if="v.file"> · {{ v.file }}</span>
          <span v-if="v.external" class="mono" style="color: var(--tx-5); margin-left: 6px">{{ externalLabel(v) }}</span>
        </span>
        <span v-if="v.confirmReason" class="small muted" :title="v.confirmReason">确认理由：{{ v.confirmReason }}</span>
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
/* 评审条目：只用 app.css 的 token，深色与 body.light 都不另写颜色。 */
.brd-review-group {
  margin-top: 9px;
}
.brd-review-items {
  margin: 0;
  padding-left: 18px;
  display: grid;
  gap: 6px;
}
.brd-review-items li {
  padding: 7px 9px;
  border: 1px solid var(--line-e);
  border-radius: 7px;
  background: var(--bg-inset);
  list-style: disc;
}
.brd-confirm-reason {
  margin-top: 11px;
  padding: 9px 11px;
  border: 1px dashed var(--line-warn2);
  border-radius: 8px;
  background: var(--bg-warn-soft2);
  display: grid;
  gap: 6px;
}
.brd-confirm-reason textarea {
  width: 100%;
  box-sizing: border-box;
  resize: vertical;
  padding: 6px 8px;
  font: inherit;
  font-size: 12px;
  color: var(--tx-2);
  background: var(--bg-card);
  border: 1px solid var(--line-h);
  border-radius: 6px;
}
.brd-tpl-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: 8px;
  margin-bottom: 8px;
}
.brd-tpl-cell {
  padding: 8px 10px;
  border: 1px solid var(--line-e);
  border-radius: 7px;
  background: var(--bg-inset);
}
.brd-tpl-alerts {
  margin-top: 8px;
  padding: 9px 11px;
  border: 1px dashed var(--line-warn2);
  border-radius: 8px;
  background: var(--bg-warn-soft2);
}
</style>
