<script setup>
import { computed, onUnmounted, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import DocmostEditor from '../components/DocmostEditor.vue';
import PBCADPanel from '../components/PBCADPanel.vue';
import ErrorBoundary from '../components/ErrorBoundary.vue';
import { S, refresh, refreshUnit, currentUnit, unitKind, currentAgent, toast } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { latest, findVer, drafts, staleList, kindCls, kindText, PLAN_ARTS, ART, nextCommitNo, nextTag } from '../derive.js';
import {
  authorityMeta,
  dddLayerMeta,
  conflictText,
  countsText,
  dependencyState,
  directionText,
  issuesOf,
  methodBadge,
  structureTitle,
} from '../adStructure.js';
import { aiDraftBlockedReason, aiDraftBody, aiDraftRow, rowForVersion, runText, staleText, versionTag } from '../aiDrafts.js';
import {
  acceptDraftDisabledReason,
  canShowAcceptDraft,
  summarizeATCheck,
  templateDownloadHref,
} from '../planArtifact.js';

const unitState = computed(() => (S.state && S.state.pbc === S.pbcId ? S.state : null));
const versions = computed(() => (unitState.value && unitState.value.versions) || {});
const commits = computed(() => (unitState.value && unitState.value.commits) || []);
const gates = computed(() => (unitState.value && unitState.value.gates) || { all: [] });
const unit = computed(() => currentUnit() || {});
const kind = computed(() => unitKind());
const agent = computed(() => currentAgent());
const editing = computed(() => S.planTab !== 'history');
const errorResetKey = computed(() => [
  S.projId || '',
  S.pbcId || '',
  S.planTab || '',
  S.editArt || '',
  S.adPbcTab || '',
].join('|'));
// AD 下钻只保留 PBC AD 一个主视图；旧「治理 / 文档与版本」子页入口已移除，
// 底层账本记录与授权/编辑/回退能力保留在 PBC AD 与后端接口中。
const ws = computed(() => drafts(versions.value));
const stale = computed(() => staleList(versions.value));
const head = computed(() => commits.value[0] || null);

const selCommit = computed(() => commits.value.find((c) => c.no === S.selCommit) || head.value);
const commitGates = computed(() => {
  const structure = S.state?.structureGates?.[selCommit.value?.no];
  return gates.value.all.map((gate) => gate.key === 'structure' && structure ? structure : gate);
});

// 编辑器状态：只存「未保存的文本」，保存后立刻回到投影。
const text = ref('');
const note = ref('');
const dirty = ref(false);

// 版本线里点开的旧版本：非空时编辑器切到「阅读」状态（只读），
// 正文单独按版本取——版本列表不该为了看一版把整条版本线的正文都搬过来。
const reading = ref('');
const readText = ref('');
const readMeta = ref(null);
// readStructure 是正在阅读的那一版的结构结论；不在阅读态时为 null。
// 必须在下面 watch({immediate:true}) 之前声明：回调里的 backToLatest() 会在 setup 阶段同步写入它，
// 声明在 watch 之后会触发 TDZ（ReferenceError: Cannot access '...' before initialization）。
const readStructure = ref(null);
const uploadInput = ref(null);

// 切换制品 / 换单元时才强制回到「编辑最新版」。
watch(
  () => [S.editArt, S.pbcId],
  () => {
    const l = latest(versions.value, S.editArt);
    text.value = (l && l.md) || '';
    note.value = '';
    dirty.value = false;
    backToLatest();
  },
  { immediate: true },
);

// 最新版推进（保存草稿、上传、他人写入都走 refresh）时只更新编辑器缓冲，
// 不动阅读态：正在读某一旧版时，后台刷新不该把人从旧版正文里拽出来
// （#143 上传用例在保存后偶发丢按钮就是这个）。仍在编辑最新版的人才跟着走。
watch(
  () => latest(versions.value, S.editArt) && latest(versions.value, S.editArt).v,
  () => {
    if (reading.value) return;
    const l = latest(versions.value, S.editArt);
    text.value = (l && l.md) || '';
    note.value = '';
    dirty.value = false;
  },
);

function onEditorUpdate(val) {
  if (reading.value || !canWriteDoc.value) return;
  text.value = val;
  dirty.value = true;
}

async function saveDraft() {
  if (!text.value.trim()) {
    toast('内容为空，不能保存', 'err');
    return;
  }
  try {
    const j = await api.saveDraft(S.pbcId, { artifact: S.editArt, text: text.value, note: note.value });
    toast('已保存为草稿 ' + j.version + '（进工作区）', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  }
  await refreshUnit({ syncGlobalBg: true });
}

// 上传 .md 原件：落成一条新的草稿版本，来源记「手动上传」。
// 成功后统一走 refreshUnit，界面看到的版本线就是账本，不在本地拼一版。
function pickUpload() {
  if (canUploadMarkdown.value) uploadInput.value?.click();
}

async function onUpload(e) {
  const file = e.target.files && e.target.files[0];
  e.target.value = ''; // 选同一个文件两次也要能触发 change
  if (!file || !canUploadMarkdown.value) return;
  try {
    const j = await api.uploadArtifact(S.pbcId, S.editArt, file, S.projId);
    toast('已上传 ' + j.file + '，生成草稿 ' + j.version, 'ok');
  } catch (err) {
    toast(err.message, 'err');
  }
  await refreshUnit({ syncGlobalBg: true });
}

async function openVersion(v) {
  if (!v || v === latestArt.value.v) {
    backToLatest();
    return;
  }
  try {
    const j = await api.artifactVersions(S.pbcId, S.editArt, v);
    const row = (j.versions || [])[0];
    if (!row) throw new Error('账本里读不到 ' + v);
    reading.value = v;
    readText.value = row.md || '';
    readMeta.value = row;
  } catch (err) {
    toast(err.message, 'err');
  }
  // AD 结构化（#IL2RJA）：读旧版本时，结构区块跟着切到那一版的结构，
  // 而不是继续显示最新版——否则「正文是 1.0.1、结构是 1.0.3」会被读成一份契约。
  await loadReadStructure();
}

async function loadReadStructure() {
  if (!isAD.value || !reading.value) {
    readStructure.value = null;
    return;
  }
  const v = reading.value;
  try {
    const j = await api.adStructureOfVersion(S.pbcId, v);
    if (reading.value !== v) return; // 阅读版已切换：迟到的响应不覆盖
    readStructure.value = j;
  } catch (e) {
    readStructure.value = null;
    toast(e.message, 'err');
  }
}

function backToLatest() {
  reading.value = '';
  readText.value = '';
  readMeta.value = null;
  readStructure.value = null;
}

function openArt(t) {
  S.editArt = t;
  S.planTab = 'edit';
}
function selC(no) {
  S.selCommit = no;
}
function typeMeta(t) {
  return {
    new: { n: '需求新增', cls: 't-info' },
    feature: { n: '需求变更', cls: 't-accent' },
    defect: { n: '缺陷修复', cls: 't-err' },
    backlog: { n: 'backlog 录入', cls: 't-gray' },
    doc: { n: '纯文档', cls: 't-gray' },
  }[t] || { n: t || '—', cls: 't-gray' };
}
function isHead(c) {
  return head.value && c.no === head.value.no;
}
function changesOf(c) {
  const i = commits.value.findIndex((x) => x.no === c.no);
  const older = commits.value[i + 1];
  return ['prd', 'proto', 'ad', 'at', 'backlog', 'code']
    .filter((t) => (c.tree && c.tree[t]) !== ((older && older.tree && older.tree[t]) || ''))
    .map((t) => ({ t, from: (older && older.tree && older.tree[t]) || '—', to: (c.tree && c.tree[t]) || '—' }));
}
const latestArt = computed(() => latest(versions.value, S.editArt) || {});
const DOC_ACT = { prd: 'prd', ad: 'acceptProto', at: 'acceptAT', backlog: 'acceptAT' };
const canWriteDoc = computed(() => !DOC_ACT[S.editArt] || S.acts.includes(DOC_ACT[S.editArt]));
const hasUploadAct = computed(() => S.editArt !== 'backlog' && !!DOC_ACT[S.editArt] && canWriteDoc.value);
const canUploadMarkdown = computed(() => S.roleSigned && hasUploadAct.value);

// 统一标准模板下载（Gitee #IL5X7M）：PRD / AT 直接复用后端单一来源模板。
const planTemplateHref = computed(() => templateDownloadHref(S.editArt, unit.value?.name || ''));

// 方案页显式接受草稿（Gitee #IL5X7M）：仅对有权限角色、PRD/AT 且最新可见版本处于 draft 时显示。
const accepting = ref(false);
const acceptError = ref('');
const showAcceptDraft = computed(() =>
  canShowAcceptDraft({
    signed: S.roleSigned,
    canWrite: canWriteDoc.value,
    artifact: S.editArt,
    reading: reading.value,
    latest: latestArt.value,
  }),
);
const hasAcceptedPRD = computed(() =>
  Array.isArray(versions.value.prd) && versions.value.prd.some((v) => v && v.st === 'accepted'),
);
const acceptDisabledReason = computed(() =>
  acceptDraftDisabledReason({
    dirty: dirty.value,
    accepting: accepting.value,
    artifact: S.editArt,
    prdAccepted: hasAcceptedPRD.value,
  }),
);

watch(
  () => [S.editArt, S.pbcId, latestArt.value?.v, latestArt.value?.st],
  () => {
    acceptError.value = '';
  },
);

async function acceptDraft() {
  if (!showAcceptDraft.value || accepting.value) return;
  if (acceptDisabledReason.value) {
    acceptError.value = acceptDisabledReason.value;
    toast(acceptDisabledReason.value, 'err');
    return;
  }
  const art = S.editArt;
  const ver = latestArt.value.v;
  accepting.value = true;
  acceptError.value = '';
  try {
    const j = await api.acceptArtifact(S.pbcId, { artifact: art, version: ver }, S.projId);
    toast('已接受 ' + ART[art].n + ' ' + (j?.version || ver), 'ok');
    await refreshUnit({ syncGlobalBg: true });
  } catch (e) {
    acceptError.value = e.message || '接受草稿失败';
    toast(acceptError.value, 'err');
  } finally {
    accepting.value = false;
  }
}

// AT 编辑器顶部实时解析状态徽标（Gitee #IL5X7M）：防抖调用 POST /api/artifacts/at/check（纯只读）。
const atCheck = ref(null);
const atChecking = ref(false);
const atCheckError = ref('');
const atCheckExpanded = ref(false);
const atCheckBadge = computed(() => summarizeATCheck(atCheck.value));

let atCheckTimer = null;
let atCheckController = null;
let atCheckSeq = 0;

function stopATCheck() {
  if (atCheckTimer) clearTimeout(atCheckTimer);
  atCheckTimer = null;
  if (atCheckController) atCheckController.abort();
  atCheckController = null;
}

async function runATCheck(md, file) {
  stopATCheck();
  const seq = ++atCheckSeq;
  const controller = new AbortController();
  atCheckController = controller;
  atChecking.value = true;
  atCheckError.value = '';
  try {
    const rep = await api.checkATTemplate(md, file, controller.signal);
    if (seq !== atCheckSeq) return;
    atCheck.value = rep;
    if (rep && rep.ready) {
      atCheckExpanded.value = false;
    }
  } catch (e) {
    if (seq !== atCheckSeq || e?.name === 'AbortError') return;
    atCheckError.value = e.message || 'AT 解析检查失败';
  } finally {
    if (seq === atCheckSeq) {
      atChecking.value = false;
      if (atCheckController === controller) atCheckController = null;
    }
  }
}

watch(
  () => [S.editArt, S.pbcId, !!S.state, reading.value, reading.value ? readText.value : text.value, latestArt.value?.v],
  ([art, pbc, stateReady, rd, content, ver], prev) => {
    if (art !== 'at' || !stateReady) {
      stopATCheck();
      atCheck.value = null;
      atChecking.value = false;
      atCheckError.value = '';
      atCheckExpanded.value = false;
      return;
    }
    const file = (rd && readMeta.value?.file) || latestArt.value?.file || 'at.md';
    const switchedContext = !prev || prev[0] !== art || prev[1] !== pbc || prev[2] !== stateReady || prev[3] !== rd || prev[5] !== ver;
    stopATCheck();
    if (switchedContext) {
      runATCheck(content || '', file);
    } else {
      atCheckTimer = setTimeout(() => {
        atCheckTimer = null;
        runATCheck(content || '', file);
      }, 300);
    }
  },
  { immediate: true },
);

async function addAnnotationRound() {
  try {
    await api.addAnnotation({ x: 0.06, y: 0.18, w: 0.22, h: 0.16, text: '缴费单列表要支持按账期筛选', round: '待提交' });
    toast('批注已记录', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}

// ---------- AD 结构化（Gitee #IL2RJA） ----------
//
// 三个约定：
//   - 结构视图只读接口给结论，页面不自己判「以谁为准」；
//   - 抽取与确认都是真实写入（各落一版新草稿），成功后重新拉全量；
//   - 未确认 / 对不上蓝图时把原因原样显示，不写成「已生效」。
const adStruct = ref(null);
const adStructError = ref('');
const adStructBusy = ref(false);

const isAD = computed(() => S.editArt === 'ad');
const adAuthority = computed(() => authorityMeta(adRes.value));
const adCounts = computed(() => countsText(adCountsSource.value && adCountsSource.value.counts));
// readingView 是「正在读的那一版」的结构结论；不在阅读态时为空。
// 阅读旧版时，结构区块跟着切到那一版，而不是继续显示最新版。
const readingView = computed(() => (reading.value && readStructure.value ? readStructure.value : null));
const adRes = computed(() => {
  if (reading.value) return (readingView.value && readingView.value.resolution) || null;
  return (adStruct.value && adStruct.value.resolution) || null;
});
const adCountsSource = computed(() =>
  reading.value ? (readingView.value && readingView.value.resolution) || null : adRes.value,
);
// 明细看「当前生效那一份」：以结构为准时是已确认结构，否则是正文预填。
const adShown = computed(() => {
  const r = adRes.value;
  if (!r) return null;
  return r.authority === 'structure' ? r.structure || null : r.preview || null;
});
const adIssues = computed(() => issuesOf(adRes.value && adRes.value.issues));
const adConflictLines = computed(() => conflictText(adRes.value && adRes.value.conflicts));
const adDeps = computed(() =>
  reading.value ? { state: 'unknown', text: '判不了', detail: '读的是历史版本：依赖核对只对最新版做，历史版本不重判', tone: 't-gray' }
    : dependencyState(adStruct.value && adStruct.value.blueprint),
);
// 代码 ← 契约 ← AD（#IL2RJB）：接口给出代码版本的契约引用，页面只换一句话显示。
const adContractTrace = computed(() => dddLayerMeta(adStruct.value && adStruct.value.codeContract));
const adTitle = computed(() =>
  structureTitle(reading.value || (adStruct.value && adStruct.value.version), adRes.value),
);
// 只有「还没确认过」的结构才给人按确认：抽取出来的预填也算（那是人要确认的对象）。
// 读历史版本时不能确认——确认落的是最新版，不是正在读的这一版。
const canConfirmNow = computed(() => !reading.value && !!(adStruct.value && adStruct.value.canConfirm));
// 分阶段设计的输入：BRD 版本线来自全局投影（S.brd）；项目取当前项目。
// 没有 BRD 或没有项目时组件自己说「还没有选中项目」，页面不在这里判。
const brdVersions = computed(() => (S.brd && S.brd.versions) || []);
const brdVersion = computed(() => (S.brd && S.brd.v) || '');
const adStructureJSON = computed(() => {
  const c = adShown.value;
  return c ? JSON.stringify(c, null, 2) : '';
});

let adStructSeq = 0;

async function loadADStructure() {
  const seq = ++adStructSeq;
  const pbc = S.pbcId;
  if (!isAD.value || !pbc || !unitState.value || !latestArt.value.v) {
    adStruct.value = null;
    adStructError.value = '';
    return;
  }
  try {
    const out = await api.adStructure(pbc);
    if (seq !== adStructSeq || S.pbcId !== pbc) return;
    adStruct.value = out;
    adStructError.value = '';
  } catch (e) {
    if (seq !== adStructSeq || S.pbcId !== pbc) return;
    // 还没有 AD 版本是「判不了」，不是页面出错：原样说明，不编一个空结构。
    adStruct.value = null;
    adStructError.value = e.message;
  }
}

watch(
  () => [S.editArt, S.pbcId, S.tick, !!unitState.value, latestArt.value?.v],
  () => { loadADStructure(); },
  { immediate: true },
);

async function extractStructure() {
  if (!adStruct.value || adStructBusy.value) return;
  adStructBusy.value = true;
  try {
    const j = await api.extractADStructure(S.pbcId, adStruct.value.version, '按正文抽取结构化契约');
    toast('已抽取为草稿 ' + j.version + '（未确认，代码生成仍按 Markdown）', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    adStructBusy.value = false;
  }
  await refresh();
  await loadADStructure();
}

async function confirmStructure() {
  const shown = adShown.value;
  if (!adStruct.value || !shown || adStructBusy.value) return;
  adStructBusy.value = true;
  try {
    // 确认落的是「当前这一版的结构」，未确认的预填同样可以确认：
    // 服务端会做校验，阻断问题它自己会拒绝，页面不预判。
    const j = await api.confirmADStructure(S.pbcId, adStruct.value.version, shown, '确认结构化契约');
    toast('已确认结构，落成新草稿 ' + j.version + '（确认人 ' + (j.confirmedBy || '—') + '）', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    adStructBusy.value = false;
  }
}

// ---------- AI 生成草稿（Gitee #IL2RJF） ----------
//
// 三条约定，与上传 / 保存同一条口径：
//   - 点了按钮才生成（不是后台自动跑），输入版本取服务端认定的「已确认」版本；
//   - 生成中只显示服务端给的阶段，不造百分比：读不到阶段就写「生成中…」；
//   - 结果是一版真实制品版本（Source=AI 生成 / St=draft），成功后 refresh，
//     过期与未确认的标记全部由 /api/state 的 aiDrafts 带下来。
const aiAvailability = computed(() => (S.state && S.state.ai) || { configured: false });
const aiRunning = computed(() => aiAvailability.value.running || {});
const aiRows = computed(() => (S.state && S.state.aiDrafts) || []);
const aiNote = ref('');
const aiBusy = ref('');

// confirmedBRD 是项目当前已确认的 BRD 版本；没有就不让生成（接口同样会拒）。
const confirmedBRD = computed(() => {
  const brd = S.brd && S.brd.project === S.projId ? S.brd : null;
  if (!brd || !brd.confirmedVersion) return '';
  // 确认版本必须仍是已确认的那一版：服务端 Confirmed() 是最新一条 accepted。
  const hit = (brd.versions || []).find((v) => v.v === brd.confirmedVersion && v.st === 'accepted');
  return hit ? hit.v : '';
});

function aiBlocked(art) {
  return aiDraftBlockedReason({
    signed: S.roleSigned,
    canWrite: canWriteDoc.value,
    // 投影还没到（S.state 为空）时 stateReady=false：说「正在读取」，
    // 不把「还没读到」显示成「没配模型」。
    stateReady: !!S.state,
    modelConfigured: !!aiAvailability.value.configured,
    artifact: art,
    brd: confirmedBRD.value,
    versions: versions.value,
    running: !!(aiRunning.value[art] && aiRunning.value[art].running),
  });
}

const aiBlockedReason = computed(() => aiBlocked(S.editArt));
const canAIDraft = computed(() => !!DOC_ACT[S.editArt] && S.editArt !== 'backlog' && !aiBlockedReason.value);

function aiRowOf(art) {
  return aiDraftRow(aiRows.value, art);
}

function aiTag(version) {
  return versionTag(version, rowForVersion(aiRows.value, version));
}

function aiStale(art) {
  return staleText(aiRowOf(art));
}

function aiProgress(art) {
  return runText(aiRunning.value[art]);
}

async function startAIDraft() {
  const art = S.editArt;
  if (!DOC_ACT[art] || art === 'backlog') return;
  const blocked = aiBlocked(art);
  if (blocked) {
    toast(blocked, 'err');
    return;
  }
  aiBusy.value = art;
  try {
    const body = aiDraftBody({ artifact: art, confirmedBRD: confirmedBRD.value, versions: versions.value, note: aiNote.value });
    const j = await api.aiDraftStart(S.projId, S.pbcId, art, body);
    if (j && j.started === false) {
      toast('上一次生成还在跑，等它完成后再试', 'warn');
    } else {
      toast('已发起 AI 生成，完成后会落一版新草稿', 'ok');
      pollAIDraft(art);
    }
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = '';
    await refresh();
  }
}

// 轮询只看「这一版是不是还在跑」：进度来自 /api/state，不自己计时也不估百分比。
// 换单元 / 换制品就停，不给新上下文套旧进度。
let aiTimer = null;
let aiPollFor = '';
function stopAIPoll() {
  if (aiTimer) clearTimeout(aiTimer);
  aiTimer = null;
  aiPollFor = '';
}

function pollAIDraft(art) {
  const key = S.pbcId + '|' + art;
  if (aiTimer && aiPollFor === key) return;
  stopAIPoll();
  aiPollFor = key;
  aiTimer = setTimeout(async () => {
    aiTimer = null;
    if (S.roleSigned) {
      const st = aiRunning.value[art];
      const failed = st && !st.running && st.error;
      if (failed) toast(st.error, 'err');
    }
    await refresh();
    const cur = aiRunning.value[art];
    if (S.pbcId + '|' + art !== key) return;
    if (cur && cur.running) {
      aiTimer = setTimeout(() => pollAIDraft(art), 2000);
      aiPollFor = key;
    } else {
      aiPollFor = '';
    }
  }, 2000);
}

// 页面被别的入口打开（刷新后仍在跑）时从服务端现状接上轮询。
watch(
  () => [S.pbcId, S.editArt, aiRunning.value[S.editArt] && aiRunning.value[S.editArt].running],
  ([pbc, art, running]) => {
    if (!pbc || !art || !running) {
      if (!running) stopAIPoll();
      return;
    }
    pollAIDraft(art);
  },
);

onUnmounted(() => {
  stopAIPoll();
  stopATCheck();
});
</script>

<template>
  <PageHeader
    :title="unit.name + ' <span class=&quot;tag ' + kindCls(kind) + '&quot; style=&quot;vertical-align:3px&quot;>' + kindText(kind) + '</span>'"
    :sub="'HEAD <code style=&quot;color:var(--accent-tx2)&quot;>' + ((head && head.no) || '—') + '</code> · 已交付 ' + ((unit.tags || []).join(' / ') || '—') + ' · ' + (kind === 'agent' ? '交付物是 Agent 定义 + 评测集' : kind === 'hybrid' ? '交付物是服务代码 + Agent 定义' : '交付物是编辑好的 md')"
  >
    <button class="btn primary small" @click="S.view = 'projects'"><span v-html="icon('plus', 12)" /> 发起变更</button>
  </PageHeader>

  <div class="unitbar" :class="{ 'ad-unitbar': isAD }">
    <span class="tag" :class="kindCls(kind)" style="font-size: 9px">{{ kindText(kind) }}</span>
    <template v-if="kind === 'pbc'">
      <b>微服务 ×1</b><span class="muted">验证看还原对比 + 测试验收</span>
    </template>
    <template v-else-if="kind === 'agent'">
      <b>Agent ×1</b>
      <span class="mono">{{ (agent && agent.n) || unit.name }} v{{ (agent && agent.ver) || '—' }}</span>
      <span class="muted">模型 {{ (agent && agent.model) || '—' }} · 工具 {{ ((agent && agent.tools) || []).length }} 个</span>
      <span class="spacer" style="flex: 1" />
      <span class="muted">没有微服务，验证看评测集 {{ (agent && agent.eval && agent.eval[0]) || 0 }}/{{ (agent && agent.eval && agent.eval[1]) || 0 }}</span>
    </template>
    <template v-else>
      <b>微服务 ×1 + Agent ×1</b>
      <span class="mono">{{ (agent && agent.n) || unit.name }} v{{ (agent && agent.ver) || '—' }}</span>
      <span class="muted">服务管「什么时候催」，Agent 管「怎么说」</span>
      <span class="spacer" style="flex: 1" />
      <span class="muted">两条判据都要过</span>
    </template>
  </div>

  <div v-if="kind !== 'pbc' && agent" class="card">
    <div class="ch">
      <span v-html="icon('robot')" /><h3>方案 · Agent 定义（交付物本身，不是平台员工）</h3>
      <span class="spacer" />
      <span class="mono small" style="color: var(--info)">{{ agent.n }} v{{ agent.ver }}</span>
      <button class="btn small" style="margin-left: 8px" @click="S.agentId = agent.id; S.view = 'agent'"><span v-html="icon('robot', 11)" /> 打开</button>
    </div>
    <div class="small muted" style="margin-bottom: 5px">系统提示词</div>
    <div class="pv" style="border: 1px solid var(--line-1); border-radius: 8px; padding: 10px 13px; font-size: 11.5px; line-height: 1.8">{{ agent.prompt }}</div>
    <div class="small muted" style="margin: 10px 0 5px">工具白名单</div>
    <div class="row wrap" style="gap: 4px">
      <span v-for="t in agent.tools || []" :key="t" class="achip"><b>{{ t }}</b></span>
    </div>
  </div>

  <div class="ws" :class="{ clean: !ws.length && !stale.length, 'ad-ws': isAD }">
    <template v-if="ws.length || stale.length">
      <div class="ws-h">
        <span v-html="icon('alert')" /> 工作区：{{ ws.length }} 项未提交变更
        <span v-if="stale.length" style="color:var(--err-2)"> · {{ stale.length }} 个制品过期</span>
      </div>
      <div v-for="x in ws" :key="x.t" class="ws-item">
        <span v-html="icon('chev', 10)" />
        <b style="font-weight: 500">{{ ART[x.t].n }}</b>
        <span class="mono" style="color: var(--info)">{{ x.v.v }}</span>
        <span class="muted">{{ x.v.note || '' }}</span>
        <span class="tag t-purple" style="font-size: 9px">{{ x.v.by || '—' }}</span>
        <span class="muted" style="margin-left: auto">{{ x.v.at }}</span>
      </div>
      <div v-for="s in stale" :key="s.t" class="ws-item" style="color:var(--err-2)">
        <span v-html="icon('alert', 10)" />
        <b style="font-weight: 500">{{ ART[s.t].n }} {{ s.v.v }}</b>
        仍指向 {{ s.on.map((d) => d.t.toUpperCase() + ' ' + d.v).join('、') }}，与最新不同步
      </div>
      <div class="row" style="margin-top: 9px">
        <!-- 提交只能由 workflow 做，这里不该是可点的按钮。降级成状态文本：
             一个亮着却按了没反应的按钮比一句说明更让人困惑（#24）。 -->
        <span v-if="stale.length" class="small" style="color:var(--warn-2)">有 {{ stale.length }} 个制品过期，提交已锁定</span>
        <span v-else-if="!ws.length" class="small muted">工作区无变更</span>
        <span v-else class="small" style="color: var(--accent-tx2)">待 workflow 提交为 {{ nextCommitNo(commits) }}</span>
        <span class="small muted">提交由 workflow 完成（DA 发起交付后自动跑）</span>
      </div>
    </template>
    <template v-else>
      <div class="ws-h"><span v-html="icon('check')" /> 工作区干净 · 与 HEAD {{ (head && head.no) || '—' }} 一致</div>
      <div class="small muted">编辑 PRD/AD/AT 后保存为草稿会进工作区；发起变更（需求/缺陷/backlog）由 Agent 落草稿。</div>
    </template>
  </div>

  <div class="ptabs" :class="{ 'ad-top-tabs': isAD }">
    <div
      v-for="t in PLAN_ARTS"
      :key="t"
      class="ptab"
      :class="{ on: editing && S.editArt === t }"
      @click="openArt(t)"
    >
      {{ ART[t].n }}
      <span v-if="ws.some((x) => x.t === t)" class="dot" />
    </div>
    <div class="ptab" :class="{ on: S.planTab === 'history' }" @click="S.planTab = 'history'">
      <span v-html="icon('git', 11)" /> 提交历史
    </div>
    <div class="spacer" />
    <template v-if="editing">
      <span class="small muted" style="margin-right: 8px" data-testid="plan-latest-version">
        <template v-if="latestArt.v">
          {{ latestArt.v }} · {{ latestArt.st === 'draft' ? '草稿' : '已接受' }}
        </template>
        <template v-else-if="isAD">待生成详细 AD</template>
        <template v-else>暂无版本</template>
      </span>
    </template>
  </div>

  <ErrorBoundary :reset-key="errorResetKey" scope="方案与架构内容区">
  <template v-if="S.planTab === 'history'">
    <div style="display: grid; grid-template-columns: 286px 1fr; gap: 12px; align-items: start">
      <div class="card" style="margin: 0">
        <div class="ch"><span v-html="icon('git')" /><h3>提交历史</h3><span class="spacer" /><span class="small muted">{{ commits.length }} 次</span></div>
        <div class="clist">
          <div v-if="!commits.length" class="small muted">账本里还没有提交。</div>
          <div v-for="c in commits" :key="c.no" class="citem" :class="{ on: c.no === S.selCommit }" @click="selC(c.no)">
            <div class="top">
              <span class="no">{{ c.no }}</span>
              <span class="tag" :class="typeMeta(c.type).cls">{{ typeMeta(c.type).n }}</span>
              <span v-if="c.tag" class="tagname">{{ c.tag }}</span>
              <span v-if="isHead(c)" class="tag t-gray" style="margin-left: auto">HEAD</span>
            </div>
            <div class="msg">{{ c.msg }}</div>
            <div class="foot">{{ c.by }} · {{ c.at }}</div>
          </div>
        </div>
      </div>
      <div v-if="selCommit">
        <div class="card">
          <div class="ch">
            <span v-html="icon('git')" /><h3>提交 {{ selCommit.no }}</h3>
            <span class="tag" :class="typeMeta(selCommit.type).cls">{{ typeMeta(selCommit.type).n }}</span>
            <span v-if="selCommit.tag" class="tagname">{{ selCommit.tag }}</span>
            <span class="spacer" />
            <span class="tag" :class="isHead(selCommit) ? 't-info' : 't-gray'">{{ isHead(selCommit) ? 'HEAD' : '历史' }}</span>
          </div>
          <div class="small" style="color: var(--tx-4); margin-bottom: 8px">{{ selCommit.msg }}</div>
          <div class="small muted" style="margin-bottom: 9px">{{ selCommit.by }} · {{ selCommit.at }} · tree {{ selCommit.treeSha }}</div>
          <div class="small" style="color: var(--tx-7); margin-bottom: 5px">变更集</div>
          <div class="tree-box" style="margin-bottom: 10px">
            <div v-for="x in changesOf(selCommit)" :key="x.t" class="tree-line">
              <span class="k">{{ ART[x.t].n }}</span><span class="v">{{ x.from }} → {{ x.to }}</span>
            </div>
            <div v-if="!changesOf(selCommit).length" class="tree-line"><span class="df">（无变更，继承上一棵树）</span></div>
          </div>
          <div class="small" style="color: var(--tx-7); margin-bottom: 5px">完整树（该提交下所有制品）</div>
          <div class="tree-box" style="margin-bottom: 10px">
            <div v-for="t in ['prd', 'proto', 'ad', 'at', 'backlog', 'code']" :key="t" class="tree-line">
              <span class="k">{{ ART[t].n }}</span><span class="v">{{ (selCommit.tree && selCommit.tree[t]) || '—' }}</span>
              <span v-if="changesOf(selCommit).some((x) => x.t === t)" class="tag t-accent" style="font-size: 9px; padding: 0 4px">本次</span>
              <span class="df">衍生自 {{ (findVer(versions, t, selCommit.tree[t]) && findVer(versions, t, selCommit.tree[t]).df || []).map((d) => d.t.toUpperCase() + ' ' + d.v).join(' · ') || '—' }}</span>
            </div>
          </div>
          <div class="small" style="color: var(--tx-7); margin-bottom: 4px">交付闸</div>
          <!-- 判不了的闸（unknown）用灰色问号，不能画成绿勾：
               绿勾说的是「查过了、没问题」，这里根本没查。 -->
          <div v-for="g in commitGates" :key="g.key" class="ck">
            <span class="dot" :style="'background:' + (g.unknown ? 'var(--bg-gray)' : (g.ok ? 'var(--bg-ok-soft4)' : 'var(--bg-err-soft3)') ) + ';color:' + (g.unknown ? 'var(--tx-7)' : (g.ok ? 'var(--ok)' : 'var(--err)'))">
              <span v-html="icon(g.unknown ? 'alert' : (g.ok ? 'check' : 'alert'), 10)" />
            </span>
            <span :style="{ color: g.unknown ? 'var(--tx-7)' : (g.ok ? 'var(--tx-4)' : 'var(--err)') }">{{ g.label }}</span>
            <span class="small muted" style="margin-left: auto">{{ g.detail }}</span>
          </div>
          <hr class="sep" />
          <div class="row">
            <span v-if="selCommit.tag" class="tag t-ok"><span v-html="icon('tag', 11)" /> {{ selCommit.tag }} 已交付</span>
            <button v-if="selCommit.tag" class="btn small" style="margin-left: auto" @click="S.view = 'orch'">去发布编排</button>
            <template v-else>
              <!-- 判不了的闸不算「通过」，单独说清楚是哪几条。 -->
              <span class="tag" :class="commitGates.length && commitGates.every((g) => g.ok) ? 't-ok' : 't-warn'">
                {{ commitGates.filter((g) => g.ok && !g.unknown).length }}/{{ commitGates.length }} 闸通过<template v-if="commitGates.some((g) => g.unknown)"> · {{ commitGates.filter((g) => g.unknown).length }} 判不了</template>
              </span>
              <span v-if="isHead(selCommit)" class="small muted">验收通过后，SA 在验证页打 tag。</span>
            </template>
          </div>
        </div>
        <div class="card">
          <div class="ch"><span v-html="icon('layers')" /><h3>制品版本（各自独立，不排队）</h3><span class="spacer" /><span class="small muted">方案 3 条 + 原型 + Backlog + 代码</span></div>
          <table class="tb">
            <thead><tr><th style="width: 76px">制品</th><th style="width: 74px">最新</th><th style="width: 62px">来源</th><th>衍生自</th><th style="width: 96px">状态</th></tr></thead>
            <tbody>
              <tr v-for="t in ['prd', 'proto', 'ad', 'at', 'backlog', 'code']" :key="t">
                <template v-if="latest(versions, t)">
                  <td><b style="font-weight: 550">{{ ART[t].n }}</b><div class="small muted">{{ (versions[t] || []).length }} 版</div></td>
                  <td class="mono" style="color: var(--info)">{{ latest(versions, t).v }}</td>
                  <td class="small muted">{{ latest(versions, t).source }}</td>
                  <td class="small muted">{{ (latest(versions, t).df || []).map((d) => d.t.toUpperCase() + ' ' + d.v).join(' · ') || '—' }}</td>
                  <td>
                    <span v-if="latest(versions, t).st === 'draft'" class="tag t-warn">草稿</span>
                    <span v-else-if="stale.some((x) => x.t === t)" class="tag t-err">过期</span>
                    <span v-else class="tag t-ok">已接受</span>
                    <div class="small muted" style="margin-top: 2px; font-size: 10px">{{ latest(versions, t).by || '—' }} · {{ latest(versions, t).at }}</div>
                  </td>
                </template>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  </template>

  <template v-else>
    <PBCADPanel
      v-if="isAD"
      :unit="S.pbcId"
      :project="S.projId"
      :readonly="!!reading || !canWriteDoc"
      :brd-versions="brdVersions"
      :brd-version="brdVersion"
      :initial-tab="S.adPbcTab"
      @tab-applied="S.adPbcTab = ''"
    />
    <template v-if="!isAD">
    <div class="card">
      <div class="ch">
        <span v-html="icon('doc')" /><h3>{{ ART[S.editArt].n }} · 文档</h3><span class="spacer" />
        <span
          class="tag"
          :class="!latestArt.v ? 't-gray' : (dirty || latestArt.st === 'draft') ? 't-warn' : 't-ok'"
          data-testid="plan-artifact-status"
        >
          <template v-if="!latestArt.v">暂无版本</template>
          <template v-else>{{ latestArt.v }} {{ latestArt.st === 'draft' ? '草稿' : '已接受' }}</template>
        </span>
        <a
          v-if="planTemplateHref"
          class="btn small"
          style="margin-left: 8px"
          :href="planTemplateHref"
          :download="'i3-' + S.editArt + '-template.md'"
          :title="'下载标准 ' + ART[S.editArt].n + ' Markdown 模板'"
          data-testid="plan-download-template"
        ><span v-html="icon('doc', 11)" /> 下载模板</a>
        <!-- 上传只对 PRD / AD / AT 开放：原型走导入，Backlog 由 AT 生成。 -->
        <template v-if="canUploadMarkdown">
          <input ref="uploadInput" type="file" accept=".md,.markdown,text/markdown" hidden @change="onUpload" />
          <button class="btn small" style="margin-left: 8px" @click="pickUpload"><span v-html="icon('plus', 11)" /> 上传 .md</button>
        </template>
        <!-- AI 生成草稿（Gitee #IL2RJF）：与「上传 .md」并列，只对 PRD / AD / AT 开放。
             不可点时把原因写在 title 上，不让「按钮灰着但不说为什么」。 -->
        <template v-if="DOC_ACT[S.editArt] && S.editArt !== 'backlog'">
          <input
            v-model="aiNote"
            placeholder="AI 补充要求（可选）"
            style="width: 170px; margin-left: 8px; padding: 3px 8px; font-size: 11px"
            data-testid="ai-draft-note"
          />
          <button
            class="btn small"
            style="margin-left: 6px"
            :disabled="!canAIDraft || aiBusy === S.editArt"
            :title="aiBlockedReason || '按已确认上游生成一版 AI 草稿（未确认，需人工确认）'"
            data-testid="ai-draft-start"
            @click="startAIDraft"
          >{{ aiProgress(S.editArt) ? '生成中…' : 'AI 生成草稿' }}</button>
        </template>
        <button class="btn small primary" style="margin-left: 8px" :disabled="!!reading || !canWriteDoc" @click="saveDraft">保存草稿</button>
        <button
          v-if="showAcceptDraft"
          type="button"
          class="btn small ok"
          style="margin-left: 6px"
          :disabled="!!acceptDisabledReason"
          :title="acceptDisabledReason || ('将当前 ' + ART[S.editArt].n + ' 草稿 ' + latestArt.v + ' 接受为当前生效版本')"
          data-testid="plan-accept-draft"
          @click="acceptDraft"
        ><span v-html="icon('check', 11)" /> {{ accepting ? '接受中…' : '接受此草稿' }}</button>
      </div>
      <div v-if="showAcceptDraft && S.editArt === 'at' && !hasAcceptedPRD" class="small muted" style="margin: 4px 0 6px" data-testid="plan-accept-prereq">
        提示：接受 AT 草稿前需先在「PRD」页接受 PRD 版本（无需先生成或接受 AD）。
      </div>
      <div v-if="acceptError" class="plan-accept-error" role="alert" data-testid="plan-accept-error">
        <span><b>无法接受当前草稿：</b>{{ acceptError }}</span>
        <button type="button" class="btn tiny ghost" @click="acceptError = ''">关闭</button>
      </div>
      <div class="dc">
        <div class="dc-main">
          <div class="dc-top">
            <div class="dc-crumb"><span v-html="icon('box', 11)" /> <b>{{ unit.name }}</b> <span style="color: var(--tx-13)">/</span> <b>{{ ART[S.editArt].n }}</b></div>
            <span class="mono small" style="color: var(--info); margin-left: 4px">{{ S.editArt }}.md</span>
            <span v-if="reading" class="tag t-gray" style="margin-left: 6px">阅读 {{ reading }}</span>
            <span class="dc-meta dc-meta-inline">
              <template v-if="reading && readMeta">
                <span>{{ readMeta.v }}</span><span>·</span>
                <span :title="'按角色记录，没有账号级身份'">{{ readMeta.by || '—' }}</span><span>·</span>
                <span>{{ readMeta.at || '—' }}</span><span>·</span>
                <span>{{ readMeta.source || '—' }}</span>
                <template v-if="readMeta.file"><span>·</span><span>{{ readMeta.file }}</span></template>
              </template>
              <template v-else-if="latestArt.v">
                <span>{{ latestArt.v }}</span><span>·</span>
                <span :title="'按角色记录，没有账号级身份'">{{ latestArt.by || '—' }}</span><span>·</span>
                <span>{{ latestArt.at || '—' }}</span>
              </template>
            </span>
            <span class="spacer" style="flex: 1" />
            <span class="small muted">{{ (reading ? readText : text).length }} 字</span>
            <span v-if="dirty && !reading" class="tag t-warn" style="margin-left: 6px">未保存</span>
            <!-- 旧版本只读：要接着改，回到最新版再编辑，而不是在一个历史版本上漂移。 -->
            <button v-if="reading" class="btn small" style="margin-left: 6px" @click="backToLatest">回到最新{{ latestArt.v || '' }}</button>
            <span v-else-if="!canWriteDoc" class="small muted" style="margin-left: 6px">工作台会话准备中</span>
            <input
              v-else
              v-model="note"
              placeholder="保存说明（可选）"
              style="width: 190px; margin-left: 8px; padding: 3px 8px; font-size: 11px"
            />
          </div>
          <div v-if="S.editArt === 'at'" class="at-check-bar" data-testid="at-check-bar">
            <span v-if="atCheckError" class="tag t-warn" data-testid="at-check-error">解析检查失败：{{ atCheckError }}</span>
            <span v-else-if="atChecking && !atCheck" class="small muted" data-testid="at-check-loading">正在解析验收用例…</span>
            <template v-else-if="atCheck">
              <button
                v-if="atCheckBadge.state === 'blocked' || atCheckBadge.warnings.length"
                type="button"
                class="at-check-toggle"
                :aria-expanded="atCheckExpanded"
                data-testid="at-check-badge"
                :data-status="atCheckBadge.state"
                @click="atCheckExpanded = !atCheckExpanded"
              >
                <span class="tag" :class="atCheckBadge.tone">{{ atCheckBadge.text }}</span>
                <span class="small muted" style="margin-left: 6px">{{ atCheckExpanded ? '收起定位 ▲' : '查看定位 ▼' }}</span>
              </button>
              <span
                v-else
                class="tag"
                :class="atCheckBadge.tone"
                data-testid="at-check-badge"
                :data-status="atCheckBadge.state"
              >{{ atCheckBadge.text }}</span>
              <span v-if="atChecking" class="small muted" style="margin-left: 6px">更新中…</span>
            </template>
            <div v-if="atCheckExpanded && atCheckBadge.issues.length" class="at-check-details" data-testid="at-check-details">
              <div v-for="(iss, idx) in atCheckBadge.issues" :key="(iss.code || 'at') + '-' + idx" class="at-check-item">
                <span class="tag" :class="iss.severity === 'block' ? 't-err' : 't-warn'" style="font-size: 9px">{{ iss.severity === 'block' ? '阻断' : '提示' }}</span>
                <span v-if="iss.path" class="mono small muted">{{ iss.path }}</span>
                <span class="small">{{ iss.text }}</span>
                <span v-if="iss.hint" class="small muted">（建议：{{ iss.hint }}）</span>
              </div>
            </div>
          </div>
          <DocmostEditor
            :model-value="reading ? readText : text"
            :readonly="!!reading || !canWriteDoc"
            :aria-label="ART[S.editArt].n + ' 正文'"
            placeholder="编辑方案文档，输入 / 插入标题、表格、任务清单、代码块、流程图或 AC 条目…"
            min-height="460px"
            max-height="clamp(460px, calc(100vh - 300px), 74vh)"
            @update:model-value="onEditorUpdate"
          />
          <div v-if="!reading && canWriteDoc && S.editArt === 'at'" class="small muted" style="padding: 7px 12px; border-top: 1px solid var(--line-e); background: var(--bg-panel)">
            每条验收用 AT-01 或 AC-01 编号，并写清 Given（前提）、When（操作）、Then（预期）。可在正文中输入 <code>/ac</code> 快速插入模板；提交后在验证页判定。
          </div>
        </div>
      </div>
      <div class="small muted" style="margin-top: 7px">
        保存会生成新的草稿版本（进工作区），提交由 workflow 完成——「保存」不等于「接受」，这是两条不同的账本事实。
        <button class="btn small" style="margin-left: 8px" @click="addAnnotationRound">加一条原型批注</button>
      </div>
    </div>
    <!-- AD 结构化（Gitee #IL2RJA）：结构视图只在这一块，不新建页面、不加菜单。 -->
    <div v-if="isAD" class="card ad-struct" data-testid="ad-structure">
      <div class="ch">
        <span v-html="icon('layers')" /><h3>AD 结构化 · 组件 / API / 事件 / 数据模型</h3>
        <span class="spacer" />
        <span class="small muted">{{ adTitle }}</span>
        <button class="btn small" style="margin-left: 8px" :disabled="adStructBusy || !canWriteDoc || !!reading" @click="extractStructure">
          按正文抽取
        </button>
        <button
          class="btn small primary"
          style="margin-left: 6px"
          :disabled="adStructBusy || !canConfirmNow"
          :title="(adStruct && adStruct.confirmBlocked) || ''"
          data-testid="ad-structure-confirm"
          @click="confirmStructure"
        >确认结构</button>
      </div>

      <div v-if="adStructError" class="small" style="color: var(--warn-2)" data-testid="ad-structure-error">
        判不了：{{ adStructError }}
      </div>
      <template v-else-if="adStruct">
        <div class="row wrap" style="gap: 6px; margin-bottom: 6px" data-testid="ad-structure-authority">
          <span class="tag" :class="adAuthority.tone">{{ adAuthority.text }}</span>
          <span class="small muted">{{ adCounts }}</span>
        </div>
        <div v-if="adAuthority.detail" class="small muted" style="margin-bottom: 6px">{{ adAuthority.detail }}</div>
        <div v-if="adStruct.confirmBlocked" class="small muted" style="margin-bottom: 6px">
          为什么现在不能确认：{{ adStruct.confirmBlocked }}
        </div>

        <!-- 依赖核对的结论单独一行：对不上就说清是哪一条，不混进「结构没问题」里。 -->
        <div class="row wrap" style="gap: 6px; margin-bottom: 6px" data-testid="ad-structure-deps">
          <span class="tag" :class="adDeps.tone">依赖：{{ adDeps.text }}</span>
          <span v-if="adDeps.detail" class="small" style="color: var(--warn-2)">{{ adDeps.detail }}</span>
        </div>

        <!-- 冲突提示：Markdown 与结构不一致时，明确说以谁为准。 -->
        <div v-if="adConflictLines.length" class="ad-struct-warn" data-testid="ad-structure-conflicts">
          <div class="ad-struct-h">Markdown 与结构不一致 {{ adConflictLines.length }} 处</div>
          <div v-for="(c, i) in adConflictLines" :key="'c-' + i" class="small muted">{{ c }}</div>
          <div class="small" style="margin-top: 3px">
            {{ adAuthority.authority === 'structure' ? '以结构化契约为准；正文里的这几条不会进生成上下文。' : '当前以 Markdown 为准；确认结构后才会改按结构生成。' }}
          </div>
        </div>

        <!-- 校验结论：阻断与提示分开列，阻断项说清哪一条不能确认。 -->
        <div v-if="adIssues.blocking.length" class="ad-struct-warn" data-testid="ad-structure-blocking">
          <div class="ad-struct-h">阻断问题 {{ adIssues.blocking.length }} 处（确认会被拒绝）</div>
          <div v-for="(i, n) in adIssues.blocking" :key="'b-' + n" class="small">{{ i.where }}：{{ i.text }}</div>
        </div>
        <div v-if="adIssues.warnings.length" class="small muted" style="margin-bottom: 6px">
          提示 {{ adIssues.warnings.length }} 处：{{ adIssues.warnings.map((i) => i.where + '：' + i.text).join('；') }}
        </div>

        <template v-if="adShown">
          <div v-if="(adShown.components || []).length" class="bp-group">
            <div class="bp-group-h">组件 {{ adShown.components.length }}</div>
            <div v-for="(c, i) in adShown.components" :key="'ac-' + i" class="bp-item">
              <span class="small" style="font-weight: 550">{{ c.name }}</span>
              <span v-if="c.type" class="tag t-gray" style="font-size: 9px">{{ c.type }}</span>
              <span class="small muted" style="flex: 1">{{ c.responsibility || '未写职责' }}</span>
              <span class="mono small">:{{ c.port || '—' }}</span>
            </div>
          </div>
          <div v-if="(adShown.apis || []).length" class="bp-group">
            <div class="bp-group-h">对外 API {{ adShown.apis.length }}</div>
            <div v-for="(a, i) in adShown.apis" :key="'aa-' + i" class="bp-item">
              <span class="tag t-gray mono" style="font-size: 9px">{{ methodBadge(a.method) }}</span>
              <span class="mono small">{{ a.path }}</span>
              <span class="small" style="flex: 1">{{ a.name || '—' }}</span>
              <span class="small muted">
                {{ a.request ? '入：' + a.request : '入：—' }} · {{ a.response ? '出：' + a.response : '出：—' }}
              </span>
              <span v-if="(a.errors || []).length" class="small muted">
                错误码：{{ a.errors.map((e) => e.code + (e.meaning ? ' ' + e.meaning : '')).join('、') }}
              </span>
            </div>
          </div>
          <div v-if="(adShown.events || []).length" class="bp-group">
            <div class="bp-group-h">事件 {{ adShown.events.length }}</div>
            <div v-for="(e, i) in adShown.events" :key="'ae-' + i" class="bp-item">
              <span class="tag t-gray" style="font-size: 9px">{{ directionText(e.direction) }}</span>
              <span class="mono small">{{ e.topic }}</span>
              <span class="small muted" style="flex: 1">{{ e.payload ? '载荷：' + e.payload : '载荷：—' }}</span>
            </div>
          </div>
          <div v-if="(adShown.entities || []).length" class="bp-group">
            <div class="bp-group-h">数据模型 {{ adShown.entities.length }}</div>
            <div v-for="(ent, i) in adShown.entities" :key="'an-' + i" class="bp-item">
              <span class="small" style="font-weight: 550">{{ ent.name }}</span>
              <span class="small muted" style="flex: 1">
                {{ (ent.fields || []).map((f) => f.name + (f.type ? ':' + f.type : '') + (f.required ? '*' : '')).join('、') || '未写字段' }}
              </span>
              <span v-if="(ent.relations || []).length" class="small muted">
                关系：{{ ent.relations.map((r) => (r.name ? r.name + ' → ' : '') + r.target + (r.kind ? ' ' + r.kind : '')).join('、') }}
              </span>
            </div>
          </div>
          <div v-if="(adShown.dependencies || []).length" class="bp-group">
            <div class="bp-group-h">依赖 {{ adShown.dependencies.length }}</div>
            <div v-for="(d, i) in adShown.dependencies" :key="'ad-' + i" class="bp-item">
              <span class="small">依赖 <b style="font-weight: 550">{{ d.unit }}</b></span>
              <span class="tag t-gray" style="font-size: 9px">{{ d.kind === 'event' ? '事件' : 'API' }}</span>
              <span class="mono small" style="flex: 1">{{ d.ref }}</span>
            </div>
          </div>
          <!-- 契约 → 代码追溯（Gitee #IL2RJB）：代码 ← 契约 ← AD 读在方案页既有结构区块里，不加新区域。 -->
        <div class="small muted" style="margin: 6px 0" data-testid="ad-contract-trace">
          <template v-if="adStruct && adStruct.codeContract">
            <span class="tag" :class="adContractTrace.tone">{{ adContractTrace.text }}</span>
            <span style="margin-left: 6px">{{ adContractTrace.detail }}</span>
          </template>
          <template v-else>
            <span class="tag t-gray">契约 → 代码：判不了</span>
            <span style="margin-left: 6px">还没有按契约生成的代码版本</span>
          </template>
        </div>
        <details class="ad-struct-json">
            <summary class="small muted">按字段看结构（生成上下文里的那一份）</summary>
            <pre class="ad-struct-pre">{{ adStructureJSON }}</pre>
          </details>
        </template>
        <div v-else class="small muted">这一版没有可展示的结构：正文里也抽不出接口或事件。</div>
      </template>
    </div>
    <div class="card">
      <div class="ch"><span v-html="icon('git')" /><h3>{{ ART[S.editArt].n }} 版本线</h3><span class="spacer" /><span class="small muted">{{ (versions[S.editArt] || []).length }} 版 · 点任意版本查看</span></div>
      <!-- 未确认 / 过期（Gitee #IL2RJF）：结论来自 /api/state 的 aiDrafts，
           页面不拿 DF 自己再算一遍。过期时写明「基于 X，当前 Y」。 -->
      <div v-if="aiStale(S.editArt)" class="ai-draft-stale" role="status" data-testid="ai-draft-stale">
        AI 生成草稿 {{ (aiRowOf(S.editArt) || {}).version }}：{{ aiStale(S.editArt) }}
      </div>
      <div v-else-if="aiProgress(S.editArt) && (aiRunning[S.editArt] || {}).running" class="small muted" role="status" data-testid="ai-draft-running">
        {{ aiProgress(S.editArt) }}
      </div>
      <div v-else-if="(aiRunning[S.editArt] || {}).error" class="ai-draft-failed" role="alert" data-testid="ai-draft-error">
        <b>这次生成没有结果。</b>{{ aiRunning[S.editArt].error }}
      </div>
      <div
        v-for="x in (versions[S.editArt] || []).slice().reverse()"
        :key="x.v"
        class="row vline"
        :class="{ on: reading === x.v }"
        style="padding: 5px 0; border-bottom: 1px solid var(--line-e); font-size: 11.5px; cursor: pointer"
        @click="openVersion(x.v)"
      >
        <span class="mono" style="color:var(--warn-2); width: 50px">{{ x.v }}</span>
        <span class="tag" :class="x.st === 'draft' ? 't-warn' : x.st === 'superseded' ? 't-gray' : 't-ok'" style="font-size: 9px">
          {{ x.st === 'draft' ? '草稿' : x.st === 'superseded' ? '已被覆盖' : '已接受' }}
        </span>
        <span v-if="aiTag(x)" class="tag" :class="aiTag(x).tone" style="font-size: 9px" :title="aiTag(x).title" data-testid="ai-draft-tag">{{ aiTag(x).text }}</span>
        <span class="muted" style="flex: 1">{{ x.note || '' }}</span>
        <span v-if="x.file" class="small muted" style="margin-right: 8px">{{ x.file }}</span>
        <span class="small muted">{{ x.by }} · {{ x.at }}</span>
      </div>
    </div>
    </template>
  </template>
  </ErrorBoundary>
</template>

<style scoped>
/* AI 生成草稿（#IL2RJF）：只用 app.css 的 token，深色与 body.light 都由 token 负责。 */
.ai-draft-stale {
  border: 1px solid var(--line-warn2);
  background: var(--bg-warn-soft2);
  border-radius: 8px;
  padding: 7px 10px;
  margin-bottom: 7px;
  font-size: 11.5px;
  color: var(--warn-2);
}
.ai-draft-failed {
  border: 1px solid var(--line-e);
  background: var(--bg-panel);
  border-radius: 8px;
  padding: 7px 10px;
  margin-bottom: 7px;
  font-size: 11.5px;
  color: var(--err);
}

.plan-accept-error {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  border: 1px solid var(--line-err);
  background: var(--bg-err-soft2);
  color: var(--err-2);
  border-radius: 8px;
  padding: 7px 10px;
  margin-bottom: 8px;
  font-size: 11.5px;
  line-height: 1.5;
}

.at-check-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
  padding: 6px 12px;
  border-bottom: 1px solid var(--line-e);
  background: var(--bg-panel);
}
.at-check-toggle {
  display: inline-flex;
  align-items: center;
  background: transparent;
  border: 0;
  padding: 0;
  cursor: pointer;
  color: inherit;
  font: inherit;
}
.at-check-details {
  flex-basis: 100%;
  margin-top: 4px;
  padding: 7px 9px;
  border: 1px dashed var(--line-warn2);
  border-radius: 7px;
  background: var(--bg-warn-soft2);
  display: grid;
  gap: 4px;
}
.at-check-item {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 5px;
  line-height: 1.5;
}

.dc-meta-inline {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  margin-left: 8px;
  font-size: 10.5px;
  color: var(--tx-10);
}

/* AD 结构化区块（#IL2RJA）：只用 app.css 的 token，深色与 body.light 都由 token 负责。 */
.ad-struct-warn {
  border: 1px solid var(--line-warn2);
  background: var(--bg-warn-soft2);
  border-radius: 8px;
  padding: 7px 10px;
  margin-bottom: 7px;
}
.ad-struct-h {
  font-size: 11.5px;
  color: var(--warn-2);
  margin-bottom: 3px;
}
.ad-struct-json {
  margin-top: 8px;
  border-top: 1px dashed var(--line-a);
  padding-top: 6px;
}
.ad-struct-json summary {
  cursor: pointer;
}
.ad-struct-pre {
  margin: 6px 0 0;
  max-height: 260px;
  overflow: auto;
  background: var(--bg-code);
  border: 1px solid var(--line-f);
  border-radius: 8px;
  padding: 8px 10px;
  font-family: "SF Mono", Menlo, monospace;
  font-size: 10.5px;
  color: var(--tx-4);
}

/* AD 下钻页（Gitee 样式还原）：压缩未提交条与二级页签，二级改为轻量下划线 nav，
   把首屏与留白让给 PBC AD 主体；不改其它方案页的样式。 */
.unitbar.ad-unitbar { display: none; }
.ws.ad-ws {
  display: flex; flex-wrap: wrap; align-items: center; gap: 3px 10px;
  padding: 4px 9px; margin-bottom: 6px; border-radius: 7px;
  border-color: var(--ad-line, var(--line-warn2)); background: var(--ad-wash, var(--bg-warn-soft2));
}
.ws.ad-ws.clean { border-color: var(--ad-line, var(--line-ok3)); background: var(--ad-paper, var(--bg-ok-soft)); }
.ws.ad-ws .ws-h { margin-bottom: 0; font-size: 11px; gap: 6px; color: var(--ad-dim, var(--warn-2)); }
.ws.ad-ws .ws-item { padding: 0; font-size: 11px; }
.ws.ad-ws > .small.muted { display: none; }
.ws.ad-ws > .row { margin-top: 0 !important; gap: 6px; }
.ws.ad-ws > .row .small { font-size: 11px; }
.ad-top-tabs { margin-bottom: 0; min-height: 0; }
.ad-top-tabs .ptab { padding: 3px 9px; font-size: 11.5px; }
</style>
