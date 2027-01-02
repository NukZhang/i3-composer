<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import LiveJobsPanel from '../components/LiveJobsPanel.vue';
import AgentStudio from '../components/AgentStudio.vue';
import QualityReport from '../components/QualityReport.vue';
import MaterialRuntime from '../components/MaterialRuntime.vue';
import EnvDataBoundaryNotice from '../components/EnvDataBoundaryNotice.vue';
import BacklogImportModal from '../components/BacklogImportModal.vue';
import BacklogItemEditModal from '../components/BacklogItemEditModal.vue';
import BacklogItemDeleteModal from '../components/BacklogItemDeleteModal.vue';
import BacklogInputs from '../components/BacklogInputs.vue';
import BacklogGenerations from '../components/BacklogGenerations.vue';
import BacklogEdits from '../components/BacklogEdits.vue';
import BacklogCoverage from '../components/BacklogCoverage.vue';
import BacklogStories from '../components/BacklogStories.vue';
import BacklogTests from '../components/BacklogTests.vue';
import BacklogRunPlan from '../components/BacklogRunPlan.vue';
import StoryDagModal from '../components/StoryDagModal.vue';
import CodeRepoBrowser from '../components/CodeRepoBrowser.vue';
import { S, unitKind, currentAgent, currentUnit, toast, refresh, pushRuntime } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { latest, kindCls, kindText, ART, WORKER_NAME, pbcTestSource, isWaitingForTag, isBacklogItemMutable } from '../derive.js';
import {
  autoReworkMeta,
  findMergeQueueEntry,
  formatDependsOnBadge,
  indexMergeQueueByStory,
  isStaleFailedMergeEntry,
  isStoryDagUnsupportedError,
  mergeModeMeta,
  normalizeAutoRework,
  normalizeMergeMode,
  normalizeMergeQueue,
  parseDependsOnInput,
} from '../storyDag.js';
import { md2html } from '../md.js';
import { MAX_SOURCE_DRAFT_BYTES, readSourceFolder, validSourcePath } from '../sourceFiles.js';
import { MAX_BACKLOG_IMPORT_BYTES, downloadBacklogTemplate } from '../backlog-md.js';
import {
  autoOpenDetailId,
  backlogCurrentLabel,
  backlogDetailNotice,
  backlogExecutionGate,
  backlogRowCounts,
  backlogStatusMeta,
  filterBacklogRows,
} from '../backlogList.js';

const versions = computed(() => (S.state && S.state.versions) || {});
const kind = computed(() => unitKind());
const material = computed(() => currentUnit()?.profile === 'material-inbound');
const hasSvc = computed(() => kind.value !== 'agent');
const isAgent = computed(() => kind.value !== 'pbc');
const agent = computed(() => currentAgent());
const code = computed(() => (S.state?.pbc === S.pbcId && latest(versions.value, 'code')) || {});
const gates = computed(() => (S.state && S.state.gates) || { all: [] });
const svc = computed(() => (S.state && S.state.svcVerify) || { pass: 0, total: 0, fails: [] });
const reportState = computed(() => S.state?.pbc === S.pbcId ? S.state : null);
const testApp = computed(() => reportState.value?.testApp || null);
const previewStarting = ref(false);
const previewStopping = ref(false);
const previewError = ref('');
const canOperatePreview = computed(() => (S.acts || []).some((a) => a === 'build' || a === 'acceptAT' || a === 'backlog'));

async function startGenericPreview() {
  if (!testApp.value?.startUrl || previewStarting.value) return;
  previewStarting.value = true;
  previewError.value = '';
  try {
    await api.startPBCTest(testApp.value.startUrl);
    toast('测试预览实例已启动', 'ok');
    await refresh();
  } catch (e) {
    previewError.value = e?.message || '启动预览实例失败';
    toast(previewError.value, 'err');
  } finally {
    previewStarting.value = false;
  }
}

async function stopGenericPreview() {
  if (!testApp.value?.stopUrl || previewStopping.value) return;
  previewStopping.value = true;
  previewError.value = '';
  try {
    await api.stopPBCTest(testApp.value.stopUrl);
    toast('测试预览实例已停止', 'ok');
    await refresh();
  } catch (e) {
    previewError.value = e?.message || '停止预览实例失败';
    toast(previewError.value, 'err');
  } finally {
    previewStopping.value = false;
  }
}
const test = computed(() => reportState.value?.test || null);
const builds = computed(() => reportState.value?.builds || {});
const head = computed(() => reportState.value?.commits?.[0] || null);
const approvedDesign = computed(() => head.value?.tree?.code === code.value.v ? reportState.value?.specHead : null);

// 交付单元独立 GitLab 仓库托管、同步与工程文档只读文件树（#IL1RJC / #IL1SA1）。
const unitRepoInfo = ref(null);
const syncingRepo = ref(false);
const repoDocFiles = ref(Object.create(null));
const repoDocMeta = ref(Object.create(null));
let repoFilesReqSeq = 0;

async function loadUnitRepo() {
  const id = S.pbcId;
  if (!id) { unitRepoInfo.value = null; return; }
  try {
    unitRepoInfo.value = await api.unitRepo(id);
  } catch {
    unitRepoInfo.value = null;
  }
}

async function loadUnitRepoFiles() {
  const id = S.pbcId;
  const reqSeq = ++repoFilesReqSeq;
  if (!id) {
    repoDocFiles.value = Object.create(null);
    repoDocMeta.value = Object.create(null);
    return;
  }
  try {
    const res = await api.unitRepoFiles(id);
    if (reqSeq !== repoFilesReqSeq || S.pbcId !== id) return;
    repoDocFiles.value = Object.assign(Object.create(null), res?.repoFiles || {});
    repoDocMeta.value = Object.assign(Object.create(null), res?.fileMeta || {});
    // 若单元尚无源码文件且当前未选中路径，则默认定位到第一份工程文件（README.md / docs/*）。
    if (!path.value && allBrowserFiles.value.length) {
      path.value = fileList.value[0] || allBrowserFiles.value[0];
    }
  } catch {
    if (reqSeq !== repoFilesReqSeq || S.pbcId !== id) return;
    repoDocFiles.value = Object.create(null);
    repoDocMeta.value = Object.create(null);
  }
}

// User Story DAG 依赖编排与 Merge Queue 实时投影（#IL2A4A）：
// 所有 ref/let 与加载函数必须声明在 immediate watch 之前，避免生产构建触发 TDZ ReferenceError。
const storyDagOpen = ref(false);
const storyDagState = ref(null);
const storyDagUnsupported = ref(false);
const switchingMergeMode = ref(false);
const switchingAutoRework = ref(false);
const mergingStoryId = ref('');
let storyDagReqSeq = 0;
let storyDagAbort = null;

async function loadStoryDag() {
  const id = S.pbcId;
  const reqSeq = ++storyDagReqSeq;
  if (storyDagAbort) {
    storyDagAbort.abort();
    storyDagAbort = null;
  }
  if (!id) {
    storyDagState.value = null;
    storyDagUnsupported.value = false;
    return;
  }
  const ctrl = new AbortController();
  storyDagAbort = ctrl;
  try {
    const res = await api.storyDag(id, ctrl.signal);
    if (reqSeq !== storyDagReqSeq || S.pbcId !== id || ctrl.signal.aborted) return;
    storyDagUnsupported.value = false;
    storyDagState.value = res || null;
  } catch (e) {
    if (reqSeq !== storyDagReqSeq || S.pbcId !== id || ctrl.signal.aborted) return;
    if (isStoryDagUnsupportedError(e)) {
      storyDagUnsupported.value = true;
      storyDagState.value = null;
    }
  }
}

watch(() => [S.pbcId, S.tick], () => {
  loadUnitRepo();
  loadUnitRepoFiles();
  loadStoryDag();
}, { immediate: true });

const unitMergeMode = computed(() => normalizeMergeMode(storyDagState.value?.mergeMode));
const unitMergeModeInfo = computed(() => mergeModeMeta(unitMergeMode.value));
const unitAutoRework = computed(() => normalizeAutoRework(storyDagState.value?.autoRework));
const unitAutoReworkInfo = computed(() => autoReworkMeta(unitAutoRework.value));
const dagNodeByUpper = computed(() => {
  const map = new Map();
  const nodes = storyDagState.value?.plan?.nodes;
  if (Array.isArray(nodes)) {
    for (const node of nodes) {
      if (node && node.id) map.set(String(node.id).toUpperCase(), node);
    }
  }
  return map;
});
const mergeQueueEntries = computed(() => normalizeMergeQueue(storyDagState.value?.mergeQueue));
const mergeQueueByStory = computed(() => indexMergeQueueByStory(storyDagState.value?.mergeQueue));
const pendingMergeCount = computed(() => mergeQueueEntries.value.filter((e) => e.meta.canTriggerMerge).length);
const canManageStoryDag = computed(() => (S.acts || []).some((a) => a === 'backlog' || a === 'build'));

function storyDependsOn(story) {
  if (!story?.id) return [];
  const stateItem = S.state?.pbc === (story.pbc || S.pbcId) ? S.state?.items?.[story.id] : null;
  const dagNode = dagNodeByUpper.value.get(String(story.id).toUpperCase()) || null;
  const raw = Array.isArray(story.dependsOn) && story.dependsOn.length
    ? story.dependsOn
    : (Array.isArray(stateItem?.dependsOn) && stateItem.dependsOn.length
      ? stateItem.dependsOn
      : (dagNode?.dependsOn || []));
  return parseDependsOnInput(raw, story.id);
}

function storyDepBadge(story) {
  return formatDependsOnBadge(storyDependsOn(story), 2);
}

function storyMergeEntry(story) {
  const entry = findMergeQueueEntry(mergeQueueByStory.value, story?.id);
  if (!entry || isStaleFailedMergeEntry(entry, story)) return null;
  return entry;
}

function storyMergeTooltip(entry) {
  if (!entry) return '';
  const parts = [`${entry.meta.label} · ${entry.branch}`];
  if (entry.conflictFiles.length) parts.push(`冲突文件：${entry.conflictFiles.join(', ')}`);
  if (entry.error) parts.push(entry.error);
  return parts.join('\n');
}

async function toggleUnitMergeMode() {
  const id = S.pbcId;
  if (!id || switchingMergeMode.value) return;
  const nextMode = unitMergeModeInfo.value.nextMode;
  switchingMergeMode.value = true;
  try {
    const res = await api.setUnitMergeMode(id, nextMode);
    const applied = normalizeMergeMode(res?.mergeMode || nextMode);
    storyDagUnsupported.value = false;
    storyDagState.value = { ...(storyDagState.value || { unit: id }), mergeMode: applied };
    toast(`已切换单元合入策略：${mergeModeMeta(applied).label}`, 'ok');
    await Promise.all([refresh(), loadStoryDag()]);
  } catch (e) {
    if (isStoryDagUnsupportedError(e)) {
      storyDagUnsupported.value = true;
      toast('当前后端版本尚未启用单元合入策略切换接口', 'warn');
    } else {
      toast('切换合入策略失败：' + (e.message || '请稍后重试'), 'err');
    }
  } finally {
    switchingMergeMode.value = false;
  }
}

async function toggleUnitAutoRework() {
  const id = S.pbcId;
  if (!id || switchingAutoRework.value) return;
  const nextEnabled = unitAutoReworkInfo.value.nextEnabled;
  switchingAutoRework.value = true;
  try {
    const res = await api.updateUnitAutoRework(id, nextEnabled);
    const applied = normalizeAutoRework(res?.autoRework ?? nextEnabled);
    storyDagUnsupported.value = false;
    storyDagState.value = { ...(storyDagState.value || { unit: id }), autoRework: applied };
    toast(`已切换单元无人干预模式：${autoReworkMeta(applied).label}`, 'ok');
    await Promise.all([refresh(), loadStoryDag()]);
  } catch (e) {
    if (isStoryDagUnsupportedError(e)) {
      storyDagUnsupported.value = true;
      toast('当前后端版本尚未启用自动 AI 修复开关接口', 'warn');
    } else {
      toast('切换自动 AI 修复失败：' + (e.message || '请稍后重试'), 'err');
    }
  } finally {
    switchingAutoRework.value = false;
  }
}

async function triggerInlineStoryMerge(storyId) {
  const id = S.pbcId;
  if (!id || !storyId || mergingStoryId.value) return;
  mergingStoryId.value = storyId;
  try {
    const res = await api.mergeStoryQueueEntry(id, storyId);
    const unblocked = Array.isArray(res?.unblockedIds) ? res.unblockedIds : [];
    const suffix = unblocked.length ? `，已自动唤醒下游 ${unblocked.join(', ')}` : '';
    toast(`已触发 ${storyId} 合入 main${suffix}`, 'ok');
    await Promise.all([refresh(), loadStoryDag()]);
  } catch (e) {
    toast(`${storyId} 合入失败：${e.message || '请稍后重试'}`, 'err');
  } finally {
    mergingStoryId.value = '';
  }
}

const effectiveRepoLink = computed(() => {
  const r = unitRepoInfo.value?.repo;
  if (r?.webUrl) return { url: r.webUrl, label: r.repo || 'GitLab', managed: !!r.managed };
  const ls = unitRepoInfo.value?.lastSync;
  if (ls?.webUrl) return { url: ls.webUrl, label: ls.repo || 'GitLab', managed: !!ls.managed };
  return null;
});

const repoSyncHint = computed(() => {
  const ls = unitRepoInfo.value?.lastSync;
  if (ls?.repoCommit) {
    return `最近已同步到 ${ls.repo} (${ls.branch || 'main'}) · 提交 ${ls.repoCommit.slice(0, 8)} · ${ls.filesCount || 0} 个文件 · ${ls.at || ''}`;
  }
  const dg = unitRepoInfo.value?.defaultGitLab;
  if (dg?.enabled) {
    return `未绑定外部仓库时默认托管到 ${dg.baseUrl}/${dg.group}（一个交付单元一个仓库），统一同步工程文档、原型与全部源码`;
  }
  return '同步当前单元的工程文档、原型与源码到仓库';
});

const showRepoSyncAction = computed(() =>
  !!unitRepoInfo.value && (!!unitRepoInfo.value.repo || !!unitRepoInfo.value.projectRepo || !!unitRepoInfo.value.defaultGitLab?.enabled));

async function syncUnitToRepo() {
  const id = S.pbcId;
  if (!id || syncingRepo.value) return;
  syncingRepo.value = true;
  try {
    const res = await api.syncUnitRepo(id);
    const shortSha = (res.repoCommit || '').slice(0, 8);
    toast(
      (res.created ? '已自动在 GitLab 建仓并同步：' : '已同步到 GitLab：') +
      `${res.repo?.repo || ''}（${res.filesCount || 0} 个文件 · ${shortSha}）`,
      'ok',
    );
    await refresh();
    await Promise.all([loadUnitRepo(), loadUnitRepoFiles()]);
  } catch (e) {
    toast('同步到 GitLab 失败：' + e.message, 'err');
  } finally {
    syncingRepo.value = false;
  }
}

function openApprovedDesign() {
  const link = approvedDesign.value;
  if (!link) return;
  S.itemApprovedDesign = { pbc: S.pbcId, itemId: link.itemId, round: link.round, revision: link.revision, commit: link.commit };
  S.itemId = link.itemId;
  S.view = 'item';
}
const testSource = computed(() => S.pbcId && !reportState.value
  ? '正在读取测试证据'
  : pbcTestSource(head.value, test.value, reportState.value?.versions, material.value, reportState.value?.commits));

// 标签页按构成给：纯 PBC 有源码与预览，Agent 有编排，组合两者都有，
// 质量报告对三种都有（机器自检统一收拢在这里）。
const tab = computed(() => {
  const t = S.bpTab;
  if (t === 'backlog') return 'backlog';
  if (t === 'agentdef' && isAgent.value) return 'agentdef';
  if (t === 'code' && hasSvc.value) return 'code';
  if (t === 'quality') return 'quality';
  if (t === 'preview' && hasSvc.value) return 'preview';
  return isAgent.value ? 'agentdef' : 'code';
});

const runningBadge = { text: '执行中', tone: 't-warn' };
const workflowBadges = {
  running: runningBadge,
  waiting: { text: '历史待发布', tone: 't-gray' },
  verified: { text: '待打 tag', tone: 't-ok' },
  tagged: { text: '已打 tag', tone: 't-ok' },
  published: { text: '已发布', tone: 't-ok' },
  paused: { text: '已介入', tone: 't-warn' },
  blocked: { text: '受阻', tone: 't-err' },
  failed: { text: '失败', tone: 't-err' },
};
const taskBadges = {
  todo: { text: '待领', tone: 't-gray' },
  doing: runningBadge,
  done: { text: '已完成', tone: 't-ok' },
};

function backlogBadge(item) {
  const fromParent = item.kind !== 'Story' && item.parent ? `随 ${item.parent} ` : '';
  // 历史 Task 的 verified 或随父 Story 进入待打 tag 的子 Task 均视为已完成，打 tag 属于交付 Story。
  if (item.kind !== 'Story' && item.run === 'verified') {
    return { ...taskBadges.done, title: fromParent ? `${fromParent}完成机器交付，等待 Story 打 tag` : '已完成' };
  }
  if (item.kind !== 'Story' && (item.run === 'tagged' || item.run === 'published')) {
    const base = workflowBadges[item.run];
    return { ...base, title: `${fromParent}${base.text}${item.tag ? ' ' + item.tag : ''}` };
  }
  if (isWaitingForTag(item)) return { text: '待打 tag', tone: 't-warn', title: '机器步骤已完成，等待验收打 tag' };
  if (workflowBadges[item.run]) {
    const base = workflowBadges[item.run];
    return { ...base, title: item.blocked || item.failed || `${fromParent}${base.text}` };
  }
  const base = taskBadges[item.st] || taskBadges.todo;
  return { ...base, title: base.text };
}

const items = computed(() => S.inbox.filter((x) => x.pbc === S.pbcId)
  .map((item) => ({ ...item, badge: backlogBadge(item) })));
const itemsForStoryDag = computed(() => items.value.map((it) => (
  it.kind === 'Story' ? { ...it, dependsOn: storyDependsOn(it) } : it
)));

// 前置文档就绪状态与当前单元待决策索引（#IL1P9Q）：均来自实时服务端投影。
const docReadiness = computed(() => {
  const proj = S.projects.find((p) => p.id === S.projId) || null;
  const brdV = (S.brd?.project === S.projId && S.brd?.v) || proj?.brd?.v || '';
  const latestV = (k) => {
    const arr = versions.value?.[k] || [];
    return arr.length ? arr[arr.length - 1].v : '';
  };
  return [
    { key: 'brd', label: 'BRD', version: brdV, ready: !!brdV, view: 'brd' },
    { key: 'ad', label: 'AD 架构', version: latestV('ad'), ready: !!latestV('ad'), view: 'plan', art: 'ad' },
    { key: 'prd', label: 'PRD', version: latestV('prd'), ready: !!latestV('prd'), view: 'plan', art: 'prd' },
    { key: 'at', label: 'AT 验收', version: latestV('at'), ready: !!latestV('at'), view: 'plan', art: 'at' },
    { key: 'proto', label: '原型', version: latestV('proto'), ready: !!latestV('proto'), view: 'proto' },
    { key: 'backlog', label: 'Backlog', version: latestV('backlog'), ready: !!latestV('backlog'), view: 'build' },
  ];
});
const pendingDecisionByItem = computed(() => {
  const map = Object.create(null);
  for (const row of S.itemDecisions || []) {
    if (row.pbc === S.pbcId && row.itemId) map[row.itemId] = row;
  }
  return map;
});

// Story 单一开工就绪标签（#IL1PGB）：避免「待领」和「准入预检」叠在一起，一眼看出能不能直接开干。
function storyReadiness(s) {
  const pending = pendingDecisionByItem.value[s.id]?.decision;
  if (s.tag || s.run === 'tagged') return { text: '已打 tag', tone: 't-ok', title: '已打 tag 进发布池' };
  if (s.run === 'published') return { text: '已发布', tone: 't-ok', title: '已发布' };
  if (pending?.kind === 'rework_running') {
    return { text: 'AI 整改中', tone: 't-info', title: pending.summary || 'AI 研发正在自动修改代码并重新复审' };
  }
  if (pending?.kind === 'review_rework') {
    return { text: '评审需修改', tone: 't-err', title: pending.summary || 'AI 代码评审未通过，请交回研发整改' };
  }
  if (pending?.kind === 'rework_pending') {
    return { text: '待研发整改', tone: 't-warn', title: pending.summary || '已交回研发整改，修改源码后重新发起交付' };
  }
  if (pending?.kind === 'review_recheck') {
    return { text: '待 AI 复审', tone: 't-warn', title: pending.summary || '整改重跑已完成，请执行 AI 代码复审' };
  }
  if (isWaitingForTag(s) || pending?.kind === 'tag') {
    return { text: '待打 tag', tone: 't-warn', title: pending?.summary || '机器步骤已完成，等待验收打 tag' };
  }
  if (s.run === 'running') return { text: '执行中', tone: 't-info', title: '流水线正在执行中' };
  if (s.run === 'blocked') return { text: '受阻', tone: 't-err', title: s.blocked || '执行受阻' };
  if (s.run === 'failed') return { text: '失败', tone: 't-err', title: s.failed || '上一轮执行失败' };
  if (pending?.kind === 'admit') {
    const detail = (pending.reasons || []).join('\n') || pending.summary || '缺少准入信息，点查看一键补齐即可开干';
    return { text: '缺准入', tone: 't-warn', title: detail };
  }
  if (pending?.kind === 'ai_clarify' || pending?.kind === 'clarification') {
    return { text: '待澄清', tone: 't-warn', title: pending.title || '有业务问题等你澄清' };
  }
  if (pending?.kind === 'ai_plan_ready' || pending?.kind === 'plan_review' || pending?.kind === 'plan_revise') {
    return { text: '待拍板', tone: 't-warn', title: pending.title || '等待确认方案' };
  }
  return { text: '可开干', tone: 't-ok', title: '准入条件已满足，点查看即可发起执行或 AI Spec Kit 推演' };
}
function openDocTarget(doc) {
  if (doc.view === 'brd' || doc.view === 'proto') {
    S.view = doc.view;
    return;
  }
  if (doc.view === 'plan') {
    if (doc.art) S.editArt = doc.art;
    S.planTab = 'edit';
    S.view = 'plan';
  }
}

// 清单 → 明细两级与显式「设为当前版本」（Gitee #IL2RJ9）。
//
// 构建页 Backlog 默认落在清单：一次生成一行（版本、时间、提交人、Story/Task/用例计数、
// 状态、是否已确认、是否当前）；点一行进入那一版的明细。当前版本只从服务端投影取，
// 页面不按「最新」自己猜——多版本场景下最新一版可能还没生成完，也不一定是人要交付的
// 那一版（判据唯一来源：后端 store.CurrentBacklogGeneration）。
const bkList = ref(null);          // { seq, current, generations }
const bkListError = ref('');
const bkSelected = ref('');        // '' = 清单，否则是选中的生成记录 ID
const bkDetail = ref(null);
const bkDetailError = ref('');
const bkOnlyCurrent = ref(false);  // 「只看当前」
const bkSetBusy = ref(false);
const bkSetError = ref('');
const showDoc = ref(false);
// 单版本直接进明细只做一次：人点「返回清单」之后不能再被自动拉回明细。
const bkLeftList = ref(false);
let bkListRead;
let bkDetailRead;

const bkRows = computed(() => bkList.value?.generations || []);
const bkCurrent = computed(() => bkList.value?.current || null);
// 「只看当前」走纯函数：没有当前版本时不隐藏任何行（藏掉全部会让人以为没有版本）。
const bkVisibleRows = computed(() => filterBacklogRows(bkRows.value, bkOnlyCurrent.value));
const canSetBacklogCurrent = computed(() => (S.acts || []).includes('backlog'));
const bkDetailNotice = computed(() => backlogDetailNotice(bkDetail.value));
const bkDetailIsCurrent = computed(() => bkDetail.value?.current === true);
const bkCurrentText = computed(() => backlogCurrentLabel(bkCurrent.value));
// 「第 N 版」的展示口径与工作项状态一致：最早一版是第 1 版。
const bkEditionOf = (row) => (row?.edition ? '第 ' + row.edition + ' 版' : '—');
// 明细里的确认/执行信息取自服务端字段，前端不自己推。
const bkDraft = computed(() => bkDetail.value?.draft || null);
const bkExecution = computed(() => backlogExecutionGate(bkDetail.value));
// 文档卡片按投影里最新一版正文取：它回答「这一版要干什么」，
// 不随清单选择漂移——翻旧版时不拿旧文档冒充现行口径。
const bkCur = computed(() => (versions.value && versions.value.backlog ? versions.value.backlog[bkVers.value.length - 1] : null));

async function loadBacklogList() {
  const project = S.projId;
  const unit = S.pbcId;
  if (!project || !unit) {
    bkList.value = null;
    return;
  }
  bkListRead?.abort();
  const request = new AbortController();
  bkListRead = request;
  const { signal } = request;
  try {
    const result = await api.backlogList(project, unit, signal);
    if (signal.aborted) return;
    bkList.value = result;
    bkListError.value = '';
    // 选中的版本可能已被新的登记筛掉（换单元、重新登记）：回到清单，不留在空明细上。
    if (bkSelected.value && !result.generations.some((row) => row.id === bkSelected.value)) {
      bkSelected.value = '';
      bkDetail.value = null;
    }
    // 只有一个版本时直接进明细，少点一次（验收第 4 条）。
    const auto = autoOpenDetailId(result.generations, bkLeftList.value);
    if (auto && auto !== bkSelected.value) openBacklogDetail(auto);
    else if (bkSelected.value) loadBacklogDetail(bkSelected.value);
  } catch (e) {
    if (!signal.aborted) bkListError.value = e.message || '暂时无法读取 Backlog 清单';
  }
}

async function loadBacklogDetail(id) {
  const project = S.projId;
  const unit = S.pbcId;
  if (!project || !unit || !id) return;
  bkDetailRead?.abort();
  const request = new AbortController();
  bkDetailRead = request;
  const { signal } = request;
  if (bkDetail.value?.id !== id) bkDetail.value = null;
  bkDetailError.value = '';
  try {
    const result = await api.backlogGeneration(project, unit, id, signal);
    if (signal.aborted || bkSelected.value !== id) return;
    bkDetail.value = result;
  } catch (e) {
    if (!signal.aborted && bkSelected.value === id) bkDetailError.value = e.message || '暂时无法读取这一版明细';
  }
}

function openBacklogDetail(id) {
  if (!id) return;
  bkLeftList.value = false;
  bkSelected.value = id;
  return loadBacklogDetail(id);
}

function backToBacklogList() {
  bkLeftList.value = true;
  bkSelected.value = '';
  bkDetail.value = null;
  bkDetailError.value = '';
  bkDetailRead?.abort();
}

async function setAsCurrentVersion(row) {
  if (!row || !canSetBacklogCurrent.value || bkSetBusy.value) return;
  bkSetBusy.value = true;
  bkSetError.value = '';
  try {
    // 带上读到的账本序号：别人在这期间也切换过时，接口拒绝并要求刷新，不覆盖别人的决定。
    const result = await api.setBacklogCurrent(S.projId, S.pbcId, row.id, bkList.value?.seq || 0);
    toast('已把第 ' + (result.edition || row.edition) + ' 版设为当前版本，执行按这一版校验', 'ok');
    await refresh();
    await loadBacklogList();
    if (bkSelected.value === row.id) await loadBacklogDetail(row.id);
  } catch (e) {
    bkSetError.value = e.message || '切换失败';
    toast(bkSetError.value, 'err');
    await loadBacklogList();
  } finally {
    bkSetBusy.value = false;
  }
}

watch(
  () => [S.pbcId, S.tick, tab.value],
  ([unit, , active], previous) => {
    if (!active) return;
    if (!previous || previous[0] !== unit) {
      // 换单元等于换一份清单：选择、只看当前与自动进明细都重新开始。
      bkSelected.value = '';
      bkDetail.value = null;
      bkLeftList.value = false;
      bkOnlyCurrent.value = false;
      showDoc.value = false;
    }
    loadBacklogList();
  },
  { immediate: true },
);

onBeforeUnmount(() => {
  bkListRead?.abort();
  bkDetailRead?.abort();
});

// v3.2：Backlog 文档是工作项的注脚，默认收起，点开才渲染。
const bkVers = computed(() => (versions.value && versions.value.backlog) || []);
const bkLatest = computed(() => (bkVers.value.length ? bkVers.value[bkVers.value.length - 1].v : ''));
const bkDoc = computed(() => (bkCur.value && (bkCur.value.md || bkCur.value.note)) || '（Backlog 文档随提交进树）');
const bkLines = computed(() => (bkCur.value && bkCur.value.md ? String(bkCur.value.md).split('\n').length : 0));
const bkNextVersion = computed(() => {
  const m = String(bkLatest.value || '').match(/^(\d+)\.(\d+)\.(\d+)$/);
  return m ? `${m[1]}.${m[2]}.${Number(m[3]) + 1}` : '1.0.1';
});

// 本地 backlog.md 快捷导入（#IL1GZT）：支持顶部入口、空态拖拽与重新导入新版本。
const importOpen = ref(false);
const importFile = ref('');
const importText = ref('');
const quickFileInput = ref(null);
const dropActive = ref(false);
const canImportBacklog = computed(() => (S.acts || []).includes('backlog'));

// 未开始 Backlog 工作项修改 / 删除（#IL29M9）：与后端 itemIsUnstarted 口径严格一致。
const editingItem = ref(null);
const deletingItem = ref(null);
const canMutateRow = (row) => canImportBacklog.value && isBacklogItemMutable(row, items.value);
const deletingCascadeTasks = computed(() => {
  if (!deletingItem.value || deletingItem.value.kind !== 'Story') return [];
  return tasksOf(deletingItem.value.id);
});
function openEditItem(row) {
  if (!canMutateRow(row)) return;
  const stateItem = S.state?.pbc === row.pbc ? S.state?.items?.[row.id] : null;
  const resolvedDependsOn = storyDependsOn(row);
  editingItem.value = stateItem
    ? {
      ...stateItem,
      ...row,
      accept: row.accept ?? stateItem.accept,
      data: row.data ?? stateItem.data,
      dependsOn: resolvedDependsOn,
      acceptBy: row.acceptBy ?? stateItem.acceptBy,
      complyBy: row.complyBy ?? stateItem.complyBy,
    }
    : { ...row, dependsOn: resolvedDependsOn };
}
function openDeleteItem(row) {
  if (!canMutateRow(row)) return;
  deletingItem.value = { ...row };
}

function openBacklogImport(file = '', text = '') {
  importFile.value = file;
  importText.value = text;
  importOpen.value = true;
}

function pickQuickBacklogFile() {
  if (!quickFileInput.value) return;
  quickFileInput.value.value = '';
  quickFileInput.value.click();
}

function readQuickBacklogFile(file) {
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
  reader.onload = () => openBacklogImport(file.name, String(reader.result || ''));
  reader.onerror = () => toast('读取本地文件失败，请重试', 'err');
  reader.readAsText(file, 'utf-8');
}

function onQuickBacklogFile(e) {
  const file = e.target.files && e.target.files[0];
  readQuickBacklogFile(file);
}

function onBacklogDrop(e) {
  e.preventDefault();
  dropActive.value = false;
  const file = e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files[0];
  if (file) readQuickBacklogFile(file);
}

function downloadTemplateFile() {
  downloadBacklogTemplate(currentUnit()?.name || S.pbcId);
  toast('已下载标准 backlog-template.md 模板', 'ok');
}

// story 与 task 分层：默认收起各 User Story 下的子任务，点行展开当前 Story；
// 没挂 story 上的人负责任务（补 BRD、拆 PBC、登记接口）单独一段。
const stories = computed(() => items.value.filter((x) => x.kind === 'Story'));
const tasksOf = (sid) => items.value.filter((x) => x.kind !== 'Story' && x.parent === sid);
const looseTasks = computed(() => items.value.filter((x) => x.kind !== 'Story' && !x.parent));
const doingCount = computed(() => items.value.filter((x) => x.badge.text === '执行中').length);

const expandedStories = ref(Object.create(null));
watch(
  () => S.pbcId,
  () => {
    expandedStories.value = Object.create(null);
  },
);
function isStoryExpanded(sid) {
  return !!expandedStories.value[sid];
}
function toggleStory(sid) {
  if (!tasksOf(sid).length) return;
  expandedStories.value = {
    ...expandedStories.value,
    [sid]: !expandedStories.value[sid],
  };
}
const hasExpandableStories = computed(() => stories.value.some((s) => tasksOf(s.id).length > 0));
const allStoriesExpanded = computed(() => (
  hasExpandableStories.value
  && stories.value.filter((s) => tasksOf(s.id).length > 0).every((s) => !!expandedStories.value[s.id])
));
function toggleAllStories() {
  if (allStoriesExpanded.value) {
    expandedStories.value = Object.create(null);
    return;
  }
  const next = Object.create(null);
  for (const s of stories.value) {
    if (tasksOf(s.id).length) next[s.id] = true;
  }
  expandedStories.value = next;
}
// 代码编辑器：草稿内容从投影里取；改动只有「保存为草稿」才会落账。
// 关键不变量：files 与 savedFiles 严格只存放代码制品文件，绝不混入只读工程文档（repoDocFiles）。
function cloneFileMap(src) {
  const out = Object.create(null);
  if (!src) return out;
  for (const k of Object.keys(src)) out[k] = String(src[k] ?? '');
  return out;
}

function fileMapsEqual(a, b) {
  const ka = Object.keys(a || {});
  const kb = Object.keys(b || {});
  if (ka.length !== kb.length) return false;
  for (const k of ka) {
    if (!Object.hasOwn(b, k) || a[k] !== b[k]) return false;
  }
  return true;
}

const files = ref(Object.create(null));
const savedFiles = ref(Object.create(null));
const path = ref('');
const userPickedPath = ref(false);
// dirty 由草稿与已保存源码快照真实逐文件比对得出，避免初始化或浏览只读文档时误报「有未保存改动」。
const dirty = computed(() => !fileMapsEqual(files.value, savedFiles.value));
const editUnit = ref('');
const baseCode = ref('');
const saving = ref(false);
const readingFolder = ref(false);
const folderInput = ref(null);
const newFilePath = ref('');
const adding = ref(false);
const pendingFolder = ref(null);
const canEdit = computed(() => S.acts.includes('build') && S.state?.pbc === S.pbcId);
const outdated = computed(() => baseCode.value !== (code.value.v || ''));
const busy = computed(() => saving.value || readingFolder.value);
// 旧证据失效（#IL0GEU）：服务端按「工作区里有没有未提交草稿」给结论，
// 页面直接显示这份结论，不自己拿版本号再推一遍。
const invalidated = computed(() => (S.state?.pbc === S.pbcId && S.state?.invalidated) || null);

// 未保存就离开构建页 / 切页签之前问一句。
// 不能只在编辑器里写「未保存」——人一旦点走，这段内容就没了，账本里也没有它。
// 拦下一次真实的「视图切换」即可覆盖点侧栏、点页签和阶段按钮，不必给每个入口挂守卫。
// 同一次离开只问一次：用户确认后先把草稿恢复为账本快照，后续的路由/视图变化不再重复弹窗。
const leaving = ref(false);
function confirmLeave() {
  if (!dirty.value || !canEdit.value) return true;
  const ok = window.confirm('代码有未保存的改动。\n\n离开会丢掉这些改动；要保留就先点「保存为草稿」。确定离开吗？');
  if (ok) loadSavedSource();
  return ok;
}
watch(
  () => S.view,
  (next, prev) => {
    if (prev !== 'build' || next === 'build' || !dirty.value || !canEdit.value) return;
    if (!leaving.value && !confirmLeave()) {
      S.view = 'build';
      return;
    }
    leaving.value = false;
    loadSavedSource();
  },
);
function switchTab(next) {
  if (next === tab.value) return;
  if (!leaving.value && dirty.value && canEdit.value) {
    leaving.value = true;
    if (!confirmLeave()) {
      leaving.value = false;
      return;
    }
  }
  leaving.value = false;
  S.bpTab = next;
}

// goRelease 是「发布」tab 的唯一动作：与 ProjectOverview 里 action === 'release' 走同一个跳转，
// 不复制一套逻辑。未保存的改动仍按上面的口径确认，避免跳页把草稿丢掉。
function goRelease() {
  if (!leaving.value && dirty.value && canEdit.value) {
    if (!window.confirm('构建页有未保存的改动，去发布编排会丢掉它们。继续？')) return;
  }
  S.view = 'orch';
}

// 浏览器关闭 / 刷新前的原生提示。只能在 setup 顶层注册，卸载时移除。
function beforeUnload(event) {
  if (!dirty.value || !canEdit.value) return;
  event.preventDefault();
  event.returnValue = '';
}
onMounted(() => window.addEventListener('beforeunload', beforeUnload));
onBeforeUnmount(() => {
  window.removeEventListener('beforeunload', beforeUnload);
  storyDagAbort?.abort();
});

const fileList = computed(() => Object.keys(files.value).sort());
const repoDocOnlyPaths = computed(() => Object.keys(repoDocFiles.value).filter((p) => !Object.hasOwn(files.value, p)).sort());
const allBrowserFiles = computed(() => [...fileList.value, ...repoDocOnlyPaths.value].sort());
const isSelectedRepoDoc = computed(() => !!path.value && !Object.hasOwn(files.value, path.value) && Object.hasOwn(repoDocFiles.value, path.value));
const current = computed(() => (Object.hasOwn(files.value, path.value) ? files.value[path.value] : (repoDocFiles.value[path.value] || '')));

function fallbackRepoDocMeta(p) {
  if (p === 'README.md') return { kind: 'readme', target: '', label: '工程索引' };
  if (p === 'docs/brd.md') return { kind: 'doc', target: 'brd', label: '项目 BRD' };
  if (p === 'docs/project-ad.md') return { kind: 'doc', target: 'ad-overview', label: '项目宏观 AD' };
  if (p === 'docs/prd.md') return { kind: 'doc', target: 'plan/prd', label: '需求规格 PRD' };
  if (p === 'docs/ad.md') return { kind: 'doc', target: 'plan/ad', label: '架构设计 AD' };
  if (p === 'docs/ad-contract.json') return { kind: 'doc', target: 'plan/ad', label: 'AD 结构化契约' };
  if (p === 'docs/at.md') return { kind: 'doc', target: 'plan/at', label: '验收测试 AT' };
  if (p === 'docs/backlog.md') return { kind: 'doc', target: 'build/backlog', label: '需求池 Backlog' };
  if (p.startsWith('prototype/')) return { kind: 'prototype', target: 'proto', label: '交互原型' };
  if (p.startsWith('specs/')) {
    const segs = p.split('/');
    if (segs.length >= 2 && segs[1]) {
      return { kind: 'spec', target: 'item/' + segs[1], label: `工作项 ${segs[1]} 规格` };
    }
  }
  return { kind: 'doc', target: '', label: '工程文档' };
}

function repoDocActionTitle(target, label) {
  if (target === 'brd') return '前往项目 BRD 页面编辑';
  if (target === 'ad-overview' || target === 'adOverview') return '前往项目级整体 AD 视图查看';
  if (target?.startsWith('plan/')) return `前往方案页编辑 ${label || target.slice(5).toUpperCase()}`;
  if (target === 'build/backlog') return '切换到 Backlog 页签管理需求池';
  if (target === 'proto') return '前往交互原型页面编辑或上传';
  if (target?.startsWith('item/')) return `前往工作项 ${target.slice('item/'.length)} 详情页查看 Spec 与过程数据`;
  return '';
}

const selectedDocMeta = computed(() => {
  if (!isSelectedRepoDoc.value) return null;
  const raw = repoDocMeta.value[path.value] || fallbackRepoDocMeta(path.value);
  return {
    ...raw,
    actionTitle: repoDocActionTitle(raw.target, raw.label),
  };
});

function openRepoDocEditor(meta) {
  const target = meta?.target || '';
  if (!target) return;
  if (target === 'brd') {
    S.view = 'brd';
    return;
  }
  if (target === 'ad-overview' || target === 'adOverview') {
    S.view = 'ad';
    return;
  }
  if (target.startsWith('plan/')) {
    S.editArt = target.slice('plan/'.length);
    S.planTab = 'edit';
    S.view = 'plan';
    return;
  }
  if (target === 'build/backlog') {
    switchTab('backlog');
    return;
  }
  if (target === 'proto') {
    S.view = 'proto';
    return;
  }
  if (target.startsWith('item/')) {
    const itemId = target.slice('item/'.length).trim();
    if (!itemId) return;
    S.itemId = itemId;
    S.view = 'item';
  }
}

function selectBrowserPath(nextPath) {
  userPickedPath.value = true;
  path.value = nextPath;
}

function loadSavedSource() {
  const saved = cloneFileMap(code.value.files);
  files.value = cloneFileMap(saved);
  savedFiles.value = saved;
  const codePaths = Object.keys(files.value).sort();
  if (!userPickedPath.value && codePaths.length && !Object.hasOwn(files.value, path.value)) {
    // 首次进入有源码的单元时优先定位到首个源码文件，避免 /repo/files 先返回导致落到只读文档。
    path.value = codePaths[0];
  } else if (!Object.hasOwn(files.value, path.value) && !Object.hasOwn(repoDocFiles.value, path.value)) {
    path.value = codePaths[0] || repoDocOnlyPaths.value[0] || '';
  }
  baseCode.value = code.value.v || '';
  pendingFolder.value = null;
}

watch(
  () => [S.pbcId, code.value.v, code.value.files],
  ([unit]) => {
    if (editUnit.value !== unit) {
      editUnit.value = unit;
      adding.value = false;
      newFilePath.value = '';
      path.value = '';
      userPickedPath.value = false;
      repoDocFiles.value = Object.create(null);
      repoDocMeta.value = Object.create(null);
      loadSavedSource();
    } else if (!dirty.value && !saving.value) {
      loadSavedSource();
    }
  },
  { immediate: true },
);

function addSourceFile() {
  const name = newFilePath.value.trim();
  if (!validSourcePath(name)) {
    toast('请输入有效的相对文件路径，如 internal/service.go', 'warn');
    return;
  }
  if (fileList.value.some((p) => p === name || p.startsWith(name + '/') || name.startsWith(p + '/'))) {
    toast('路径已存在或与文件树冲突：' + name, 'warn');
    return;
  }
  files.value[name] = '';
  path.value = name;
  adding.value = false;
  newFilePath.value = '';
}

function removeSourceFile() {
  if (!Object.hasOwn(files.value, path.value)) return;
  delete files.value[path.value];
  path.value = fileList.value[0] || repoDocOnlyPaths.value[0] || '';
}

function pickPreferredSourceFile(tree) {
  const keys = Object.keys(tree || {}).sort();
  if (!keys.length) return '';
  if (Object.hasOwn(tree, 'backend/pom.xml')) {
    const appJava = keys.find((k) => k.endsWith('/Application.java'));
    return appJava || 'backend/pom.xml';
  }
  if (Object.hasOwn(tree, 'pom.xml')) return 'pom.xml';
  if (Object.hasOwn(tree, 'pbc.yaml')) return 'pbc.yaml';
  if (Object.hasOwn(tree, 'main.go')) return 'main.go';
  if (Object.hasOwn(tree, 'src/main.ts')) return 'src/main.ts';
  return keys[0];
}

function stageFolder(tree) {
  files.value = cloneFileMap(tree);
  path.value = pickPreferredSourceFile(files.value) || fileList.value[0];
  pendingFolder.value = null;
}

async function importFolder(event) {
  const selection = Array.from(event.target.files);
  event.target.value = '';
  if (!selection.length || !canEdit.value || busy.value || outdated.value) return;
  const unit = S.pbcId;
  const version = baseCode.value;
  readingFolder.value = true;
  try {
    const allowedManifests = head.value?.execution
      ? ['package.json']
      : ['backend/pom.xml', 'pom.xml', 'build.gradle', 'build.gradle.kts', 'go.mod', 'package.json'];
    const tree = await readSourceFolder(selection, allowedManifests);
    if (S.pbcId !== unit || !canEdit.value || version !== baseCode.value || outdated.value) {
      toast('源码版本或编辑权限已变化，请重新选择目录', 'warn');
      return;
    }
    if (fileList.value.length) pendingFolder.value = tree;
    else stageFolder(tree);
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    readingFolder.value = false;
  }
}

function onCodeInput(e) {
  if (isSelectedRepoDoc.value || !canEdit.value || busy.value || outdated.value || pendingFolder.value) return;
  if (!Object.hasOwn(files.value, path.value)) return;
  const next = e.target.value;
  if (files.value[path.value] === next) return;
  files.value[path.value] = next;
}

async function saveCode() {
  if (!canEdit.value || !dirty.value || busy.value || outdated.value || !fileList.value.length) return;
  const unit = S.pbcId;
  const draft = { artifact: 'code', files: cloneFileMap(files.value), fromCode: baseCode.value, note: '人工维护源码文件树' };
  if (new TextEncoder().encode(JSON.stringify(draft)).byteLength > MAX_SOURCE_DRAFT_BYTES) {
    toast('代码草稿超过 2 MiB，请减少文件后再保存', 'err');
    return;
  }
  saving.value = true;
  try {
    const j = await api.saveDraft(unit, draft);
    pushRuntime('STATE', 'artifact.drafted code ' + j.version);
    toast('已保存代码草稿 ' + j.version + '。打 tag 前需重新提交、测试和构建。', 'ok');
    // 正文仍由账本回读。若回读延迟，保留当前编辑区并等 SSE 更新版本。
    if (S.pbcId === unit) {
      baseCode.value = j.version;
      savedFiles.value = cloneFileMap(files.value);
    }
    await refresh();
    if (S.pbcId === unit && code.value.v && code.value.v !== draft.fromCode) loadSavedSource();
  } catch (e) {
    toast(e.message, 'err');
    if (e.status === 409 || e.httpStatus === 409) await refresh();
  } finally {
    saving.value = false;
  }
}

function ownerText(o) {
  return WORKER_NAME[o] || o || '待派';
}

// ---- 生成说明 / AC ↔ 测试 / 本次 vs 上一版（#96） ----
//
// 这一页能审的只有「生成器真的产出了什么」。所以三件事写清楚：
//   1. 当前生成器只产出 Go 单文件骨架，术语按工作项标题选（#93）；
//      规格 / 方案 / 任务三层视图要等 #90 产出真数据，这里不摆假占位。
//   2. 代码里的每一条 AC 落在哪个测试用例——对照的是真文件内容，不是清单文案。
//   3. 本次生成与上一版逐行差了什么——用的是账本里已有的版本历史，不新增事实。
const codeVers = computed(() => (versions.value && versions.value.code) || []);
const prevVer = computed(() => {
  const arr = codeVers.value;
  return arr.length >= 2 ? arr[arr.length - 2] : null;
});
const curFiles = computed(() => code.value.files || {});
const prevFiles = computed(() => (prevVer.value && prevVer.value.files) || {});
const ownFile = (tree, name) => Object.hasOwn(tree, name) ? tree[name] : undefined;
const diffPaths = computed(() => {
  const out = [];
  const seen = new Set();
  for (const p of [...Object.keys(prevFiles.value), ...Object.keys(curFiles.value)]) {
    if (seen.has(p)) continue;
    seen.add(p);
    const a = ownFile(prevFiles.value, p);
    const b = ownFile(curFiles.value, p);
    if (a !== b) out.push(p);
  }
  return out;
});
const diffOpen = ref(false);
const genNoteOpen = ref(false);
const acMapOpen = ref(false);
function fileBaseName(p) {
  const s = String(p || '');
  const i = s.lastIndexOf('/');
  return i >= 0 ? s.slice(i + 1) : s;
}
function fileDirHint(p) {
  const s = String(p || '');
  const i = s.lastIndexOf('/');
  if (i <= 0) return '';
  const dir = s.slice(0, i);
  const segs = dir.split('/');
  if (segs.length <= 3) return dir;
  return segs[0] + '/…/' + segs.slice(-2).join('/');
}
function lineDiff(a, b) {
  const oldText = a ?? '';
  const newText = b ?? '';
  // 导入的源码可包含大模板。限制 LCS 的开销，正文仍可在编辑器里完整查看。
  if (oldText.length + newText.length > 192 * 1024) return null;
  const A = a == null ? [] : a.split('\n');
  const B = b == null ? [] : b.split('\n');
  const n = A.length;
  const m = B.length;
  if (n + m > 6000 || n * m > 300000) return null;
  const L = Array.from({ length: n + 1 }, () => new Int32Array(m + 1));
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      L[i][j] = A[i] === B[j] ? L[i + 1][j + 1] + 1 : Math.max(L[i + 1][j], L[i][j + 1]);
    }
  }
  const out = [];
  let i = 0;
  let j = 0;
  while (i < n && j < m) {
    if (A[i] === B[j]) {
      out.push({ t: ' ', s: A[i] });
      i++;
      j++;
    } else if (L[i + 1][j] >= L[i][j + 1]) {
      out.push({ t: '-', s: A[i] });
      i++;
    } else {
      out.push({ t: '+', s: B[j] });
      j++;
    }
  }
  while (i < n) out.push({ t: '-', s: A[i++] });
  while (j < m) out.push({ t: '+', s: B[j++] });
  return out;
}
const diffs = computed(() =>
  diffPaths.value.map((p) => {
    const lines = lineDiff(ownFile(prevFiles.value, p), ownFile(curFiles.value, p));
    return { path: p, lines, added: lines?.filter((l) => l.t === '+').length,
      removed: lines?.filter((l) => l.t === '-').length };
  }),
);

// AC 清单的取法有讲究：必须取「这一版代码自己依存的 AT」。
//
// 不能直接拿 S.state.checks 去对测试注释：种子单元的 checks 是旧清单，
// 它的 AC-1 是「账期按自然月生成」，而代码里的 AC-1 是「健康检查可用」——
// id 撞了、语义不同，硬对会把两条不相干的东西配成一对，看着像验过了。
// 所以先按 code.df 里记的 at 版本取那一版 AT 的 AC（这才是代码的依据），
// 取不到才退回验收清单，再取不到就只列代码里真的断言了的 AC。
const acList = computed(() => {
  const arr = (versions.value && versions.value.at) || [];
  const df = (code.value.df || []).find((d) => d.t === 'at');
  const at = (df && arr.find((v) => v.v === df.v)) || arr[arr.length - 1] || null;
  if (at && at.md) {
    const rows = [...String(at.md).matchAll(/^###\s*(AC-\d+)\s+(.+)$/gm)].map((m) => ({ id: m[1], n: m[2].trim() }));
    if (rows.length) return { src: 'at', v: at.v, rows, stale: !!(df && at.v !== df.v) };
  }
  const list = (S.state && S.state.checks) || [];
  if (list.length) return { src: 'checks', v: '', rows: list.map((c) => ({ id: c.id, n: c.n })), stale: false };
  return { src: 'code', v: '', rows: [], stale: false };
});

// AC 在代码里的落点：测试文件里按「// TestXxx：AC-n」的注释对齐（支持 Java JUnit 5 与 Go 测试文件）。
// 没有对应用例就如实显示「没找到」——那说明这条 AC 没被验。
const isJavaVue = computed(() => !!(curFiles.value['backend/pom.xml'] || curFiles.value['pom.xml'] || curFiles.value['pbc.yaml']));
const isGoProject = computed(() => !!curFiles.value['go.mod'] && !isJavaVue.value);
const serviceStackSummary = computed(() => {
  if (!hasSvc.value) return '自动生成 Agent 编排定义';
  if (isJavaVue.value) return '企业标准 Java 21 · Spring Boot 3 (V5) + Vue 3 服务';
  if (head.value?.execution) return 'TypeScript · Node.js 24 LTS 服务';
  if (isGoProject.value) return 'Go 单模块服务';
  return '默认企业标准 Java 21 · Spring Boot 3 (V5) + Vue 3';
});
const newFilePlaceholder = computed(() => {
  if (isGoProject.value) return 'internal/service.go';
  if (head.value?.execution) return 'src/service.ts';
  return 'backend/src/main/java/pbc/Service.java';
});
const acTestFile = computed(() => {
  if (!isJavaVue.value) return 'main_test.go';
  const keys = Object.keys(curFiles.value || {}).sort();
  return keys.find((k) => k.endsWith('StoryListTest.java'))
    || keys.find((k) => k.endsWith('DddContractTest.java'))
    || keys.find((k) => k.endsWith('ScaffoldHealthTest.java'))
    || keys.find((k) => k.endsWith('Test.java'))
    || '';
});
const acMap = computed(() => {
  const tests = curFiles.value[acTestFile.value] || '';
  const decls = [...tests.matchAll(/\/\/\s*(\w+)：\s*(AC-\d+)/g)].map((m) => ({ fn: m[1], ac: m[2] }));
  const rows = acList.value.rows.length
    ? acList.value.rows
    : [...new Set(decls.map((d) => d.ac))].sort().map((id) => ({ id, n: '' }));
  return rows.map((a) => ({ id: a.id, n: a.n, fn: (decls.find((d) => d.ac === a.id) || {}).fn || '' }));
});
</script>

<template>
  <PageHeader
    :title="'构建 <span class=&quot;mono&quot; style=&quot;color:var(--ok-tx);font-size:13px&quot;>代码 ' + (code.v || '—') + '</span>'"
    :sub="kind === 'agent'
      ? '给 Agent 开发员工用的编排页：画流程、配节点、调提示词、试跑一条；产物是一份编排 + digest，机器评测在「质量报告」。'
      : kind === 'hybrid'
        ? '两条线各建各的：服务走代码与镜像，Agent 走编排与 digest。Agent 那部分在「Agent 编排」tab 里画。'
        : 'Backlog → 代码 → 镜像。机器自检（闸表 / 还原 / 测试）在这一页的「质量报告」里；人上手验收在「验证」阶段。'"
  >
    <div class="row wrap build-header-actions" style="gap: 6px; align-items: center; justify-content: flex-end">
      <a
        v-if="effectiveRepoLink"
        :href="effectiveRepoLink.url"
        target="_blank"
        rel="noopener"
        class="btn small gitlab-repo-pill"
        data-testid="unit-gitlab-link"
        :title="repoSyncHint"
      >
        <span v-html="icon('git', 12)" />
        <span class="gitlab-repo-label">{{ effectiveRepoLink.label }}</span>
        <span>↗</span>
      </a>
      <button
        v-if="showRepoSyncAction"
        type="button"
        class="btn small"
        :class="{ primary: !effectiveRepoLink }"
        :disabled="syncingRepo"
        data-testid="unit-gitlab-sync"
        :title="repoSyncHint"
        @click="syncUnitToRepo"
      >
        {{ syncingRepo ? '同步中…' : (effectiveRepoLink ? '同步到 GitLab' : '托管到 GitLab') }}
      </button>
      <button class="btn small" @click="S.view = 'verify'"><span v-html="icon('check', 12)" /> 去验证</button>
    </div>
  </PageHeader>

  <LiveJobsPanel unit-only />

  <div class="ptabs">
    <div class="ptab" :class="{ on: tab === 'backlog' }" @click="switchTab('backlog')">
      <span v-html="icon('list', 11)" /> Backlog
      <span class="tag t-gray" style="font-size: 9px; margin-left: 7px">{{ items.length }}</span>
    </div>
    <div v-if="hasSvc" class="ptab" :class="{ on: tab === 'code' }" @click="switchTab('code')">
      <span v-html="icon('cpu', 11)" /> 源码与流水线
    </div>
    <div v-if="isAgent" class="ptab" :class="{ on: tab === 'agentdef' }" @click="switchTab('agentdef')">
      <span v-html="icon('robot', 11)" /> Agent 编排
    </div>
    <div class="ptab" :class="{ on: tab === 'quality' }" @click="switchTab('quality')">
      <span v-html="icon('check', 11)" /> 质量报告
    </div>
    <div v-if="hasSvc" class="ptab" :class="{ on: tab === 'preview' }" @click="switchTab('preview')">
      <span v-html="icon('cloud', 11)" /> 启动预览
    </div>
    <!-- 发布是构建链路的最后一环（Gitee #IL2RJ0）：这里只是入口，跳的是同一页发布编排。
         不在这里再写一套发布逻辑——侧栏项目行右侧的 layers 图标到的是同一个视图、同一份投影。 -->
    <div class="ptab" data-testid="build-release-tab" @click="goRelease">
      <span v-html="icon('layers', 11)" /> 发布
    </div>
    <div class="spacer" />
    <span class="small muted">{{ serviceStackSummary }}</span>
  </div>

  <!-- Backlog（Gitee #IL2RJ9）：清单 → 明细两级；当前版本由服务端判定，可显式切换 -->
  <template v-if="tab === 'backlog'">
    <input ref="quickFileInput" type="file" accept=".md,.markdown,text/markdown" hidden @change="onQuickBacklogFile" />
    <div class="ws" :class="{ clean: !!bkCurrent }">
      <div class="ws-h">
        <span v-html="icon('list')" /> Backlog
        <span class="tag" :class="bkCurrent ? 't-ok' : 't-warn'" style="font-size: 9px" data-testid="backlog-current-label">
          {{ bkCurrentText }}
        </span>
        <span class="spacer" style="flex: 1" />
        <button
          type="button"
          class="btn small bk-merge-mode-btn"
          :disabled="switchingMergeMode || !S.pbcId"
          data-testid="unit-merge-mode-toggle"
          :title="unitMergeModeInfo.desc + '（点击切换合入策略）'"
          @click="toggleUnitMergeMode"
        >
          <span class="bk-mode-dot" :class="unitMergeMode === 'manual' ? 'warn' : 'ok'" />
          <span>{{ switchingMergeMode ? '切换中…' : unitMergeModeInfo.shortLabel }}</span>
        </button>
        <button
          type="button"
          class="btn small bk-merge-mode-btn bk-auto-rework-btn"
          :disabled="switchingAutoRework || !S.pbcId"
          data-testid="unit-auto-rework-toggle"
          :title="unitAutoReworkInfo.desc + '（点击切换无人干预自动修复）'"
          @click="toggleUnitAutoRework"
        >
          <span class="bk-mode-dot" :class="unitAutoRework ? 'ok' : 'muted'" />
          <span>{{ switchingAutoRework ? '切换中…' : unitAutoReworkInfo.shortLabel }}</span>
        </button>
        <button
          type="button"
          class="btn small"
          data-testid="open-story-dag-btn"
          title="分析 Story 依赖图、拓扑并行波次与 Merge Queue 状态"
          @click="storyDagOpen = true"
        >
          <span v-html="icon('git', 11)" /> 智能并行交付
          <span v-if="pendingMergeCount" class="tag t-warn bk-dag-cnt">{{ pendingMergeCount }}</span>
        </button>
        <button type="button" class="btn small" @click="downloadTemplateFile">下载模板</button>
        <button
          type="button"
          class="btn small primary"
          :title="canImportBacklog ? '导入本地 backlog.md 并预览解析工作项' : '当前角色只读预览，无 Backlog 写入权限'"
          @click="openBacklogImport()"
        >
          <span v-html="icon('plus', 11)" /> 导入 backlog.md
        </button>
      </div>
      <div class="small muted">文档里是 story 拆分口径、点数与待确认项；可直接导入本地 <code>backlog.md</code>，系统解析预览后再落草稿与工作项。</div>
      <div class="row wrap doc-ready-strip" style="margin-top: 8px; gap: 6px" data-testid="backlog-doc-readiness">
        <span class="small muted">前置文档：</span>
        <button
          v-for="doc in docReadiness"
          :key="doc.key"
          type="button"
          class="btn small"
          style="padding: 2px 8px; font-size: 11px"
          :title="doc.ready ? doc.label + ' ' + doc.version + ' 已就绪' : '点击去补充 ' + doc.label"
          @click="openDocTarget(doc)"
        >
          <span>{{ doc.label }}</span>
          <span class="tag" :class="doc.ready ? 't-ok' : 't-gray'" style="margin-left: 4px; font-size: 9.5px">
            {{ doc.ready ? doc.version : '待建' }}
          </span>
        </button>
      </div>
    </div>

    <!-- 前置输入锁定与 AI Backlog 智能生成引擎（#IL7LQF）：打通 5 类输入锁定 → Dapr Workflow 智能生成 → 覆盖率 → 草稿编辑确认与物化 -->
    <BacklogInputs
      v-if="S.projId && S.pbcId"
      :key="S.projId + ':' + S.pbcId + ':inputs'"
      :project-id="S.projId"
      :unit-id="S.pbcId"
    >
      <template #default="{ snapshot, snapshots }">
        <BacklogGenerations
          :key="S.projId + ':' + S.pbcId + ':generations'"
          :project-id="S.projId"
          :unit-id="S.pbcId"
          :snapshot="snapshot"
          :snapshots="snapshots"
        />
      </template>
    </BacklogInputs>

    <!-- 清单（Gitee #IL2RJ9）：每次生成一行，点一行进入该版明细 -->
    <div class="card" data-testid="backlog-list" aria-label="Backlog 清单">
      <div class="ch">
        <span v-html="icon('list')" /><h3>Backlog 清单</h3>
        <span class="spacer" />
        <span class="small muted">
          <template v-if="bkRows.length">{{ bkRows.length }} 版 · {{ bkCurrentText }}</template>
          <template v-else-if="bkCur">已手动导入 Backlog {{ bkCur.v }}（{{ items.length }} 条工作项） · 暂无 AI 生成版本</template>
          <template v-else>0 版 · {{ bkCurrentText }}</template>
        </span>
        <label class="small row" style="gap: 4px; margin-left: 8px">
          <input v-model="bkOnlyCurrent" type="checkbox" data-testid="backlog-only-current" />
          只看当前
        </label>
        <button type="button" class="btn small" style="margin-left: 8px" :disabled="!bkSelected" @click="backToBacklogList">
          返回清单
        </button>
        <button type="button" class="btn small" @click="loadBacklogList">刷新</button>
        <button type="button" class="btn small primary" @click="openBacklogImport()">
          <span v-html="icon('plus', 11)" /> 导入 backlog.md
        </button>
      </div>
      <p v-if="bkListError" class="small t-err" role="alert">{{ bkListError }}</p>
      <p v-else-if="!bkList" class="small muted" role="status">正在读取 Backlog 清单…</p>
      <div v-else-if="!bkRows.length && bkCur" class="bk-imported-summary" data-testid="backlog-imported-only" role="status">
        <div class="row wrap" style="gap: 8px; align-items: center">
          <span class="tag t-ok" style="font-size: 9.5px">已导入 {{ bkCur.v }}</span>
          <strong class="small">{{ bkCur.file || 'backlog.md' }}</strong>
          <span class="small muted">已投影 {{ items.length }} 条工作项（见下方「工作项」与「Backlog 文档」）；尚未触发 AI 生成版本，可在上方锁定输入快照并生成草稿。</span>
        </div>
      </div>
      <div v-else-if="!bkRows.length" class="bk-empty-drop"
        @dragover.prevent="dropActive = true" @dragleave="dropActive = false" @drop="onBacklogDrop" @click="openBacklogImport()">
        <div class="bk-empty-title">还没有生成过 AI Backlog 版本</div>
        <div class="small muted">可在上方「Backlog 前置检查」锁定 5 类输入快照并点击「生成 Backlog 草稿」，或直接导入本地 backlog.md。</div>
      </div>
      <div v-else class="bk-table-scroll">
        <table class="tb backlog-list-tb" aria-label="Backlog 版本清单">
          <thead>
            <tr>
              <th>版本</th>
              <th>时间</th>
              <th>提交人</th>
              <th>Story / Task / 用例</th>
              <th>状态</th>
              <th>已确认</th>
              <th>当前</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="row in bkVisibleRows" :key="row.id" :data-generation-id="row.id"
              :class="{ 'bk-row-current': row.current }">
              <td class="mono small">
                <span class="bk-ver-label">{{ bkEditionOf(row) }}</span>
                <div class="small muted bk-ver-id">{{ row.id }}</div>
              </td>
              <td class="small"><time :datetime="row.at">{{ row.at }}</time></td>
              <td class="small">{{ row.by }}</td>
              <td class="small">{{ backlogRowCounts(row) }}</td>
              <td>
                <span class="tag" :class="backlogStatusMeta(row).tone" style="font-size: 9.5px">{{ backlogStatusMeta(row).text }}</span>
                <div v-if="!row.executable" class="small muted bk-not-exec" data-testid="backlog-not-executable">
                  {{ row.notExecutableReason }}
                </div>
              </td>
              <td>
                <span class="tag" :class="row.confirmedCurrent ? 't-ok' : (row.confirmed ? 't-warn' : 't-gray')" style="font-size: 9.5px">
                  {{ row.confirmedCurrent ? '已确认' : (row.confirmed ? '确认后又有修订' : '未确认') }}
                </span>
              </td>
              <td>
                <span v-if="row.current" class="tag t-ok" style="font-size: 9.5px" data-testid="backlog-row-current">
                  当前{{ row.currentExplicit ? '' : '（默认口径）' }}
                </span>
                <span v-else-if="row.historical" class="tag t-gray" style="font-size: 9.5px">已被取代</span>
                <span v-else class="small muted">—</span>
              </td>
              <td>
                <div class="bk-row-ops">
                  <button type="button" class="btn small" :data-testid="'backlog-open-' + row.id"
                    @click="openBacklogDetail(row.id)">明细</button>
                  <button
                    v-if="!row.current && canSetBacklogCurrent && row.hasDraft"
                    type="button"
                    class="btn small"
                    :disabled="bkSetBusy"
                    :data-testid="'backlog-set-current-' + row.id"
                    title="把这一版设为执行与准入的依据"
                    @click="setAsCurrentVersion(row)"
                  >设为当前版本</button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
        <p v-if="bkOnlyCurrent && !bkVisibleRows.length" class="small muted">当前还没有可用的当前版本。</p>
      </div>
      <p v-if="bkSetError" class="small t-err" role="alert">{{ bkSetError }}</p>
      <p v-if="!canSetBacklogCurrent" class="small muted">设为当前版本需要 Backlog 写入权限（工作台会话）。</p>
    </div>

    <!-- 明细（Gitee #IL2RJ9）：顶部写明「你正在看哪一版、是不是当前版本」 -->
    <div class="card" data-testid="backlog-detail" aria-label="Backlog 版本明细">
      <div class="ch">
        <span v-html="icon('doc')" /><h3>版本明细</h3>
        <span class="spacer" />
        <span v-if="bkDetail" class="tag" :class="bkDetailNotice.tone" style="font-size: 9.5px" data-testid="backlog-detail-notice">
          {{ bkDetailNotice.text }}
        </span>
      </div>
      <p v-if="bkDetailError" class="small t-err" role="alert">{{ bkDetailError }}</p>
      <p v-else-if="!bkSelected" class="small muted">先在上面的清单里选一版；只有一版时会直接打开。</p>
      <p v-else-if="!bkDetail" class="small muted" role="status">正在读取这一版明细…</p>
      <template v-else>
        <dl class="bk-detail-fields">
          <dt>版本</dt><dd>{{ bkEditionOf(bkDetail) }} · <code>{{ bkDetail.id }}</code></dd>
          <dt>生成</dt><dd>{{ bkDetail.by }} · <time :datetime="bkDetail.at">{{ bkDetail.at }}</time> · 状态 {{ backlogStatusMeta(bkDetail).text }}</dd>
          <dt>锁定快照</dt><dd>#{{ bkDetail.snapshotSeq }} <code class="bk-digest">{{ bkDetail.snapshotHash }}</code></dd>
          <dt>是否当前版本</dt>
          <dd>
            <span class="tag" :class="bkDetailIsCurrent ? 't-ok' : 't-warn'" style="font-size: 9.5px">
              {{ bkDetailIsCurrent ? '是当前版本' : '不是当前版本' }}
            </span>
          </dd>
        </dl>
        <!-- 非当前版本时执行类按钮禁用并写明原因；接口侧同样拒绝（同一句理由）。 -->
        <div v-if="!bkDetail.canExecute" class="bk-not-exec-banner" data-testid="backlog-exec-blocked" role="status">
          <span class="tag t-warn">不能发起执行</span>
          <span class="small">{{ bkDetail.notExecutableReason }}</span>
        </div>
        <section v-if="bkDraft" class="bk-detail-draft">
          <h4>草稿</h4>
          <p class="small muted">
            {{ bkDraft.stories?.length || 0 }} Story · {{ bkDraft.tasks?.length || 0 }} Task · {{ bkDraft.tests?.length || 0 }} 用例
            · {{ bkDetail.confirmedCurrent ? '已确认当前草稿' : (bkDetail.confirmed ? '确认后又有修订' : '未确认') }}
          </p>
          <BacklogCoverage :key="bkDetail.id + ':detail-coverage'"
            :project-id="S.projId" :unit-id="S.pbcId" :generation-id="bkDetail.id" />
          <BacklogEdits v-if="bkDetail.id === bkRows[0]?.id || bkDetail.current" :key="bkDetail.id + ':detail-edits'"
            :project-id="S.projId" :unit-id="S.pbcId" :generation-id="bkDetail.id" :draft="bkDraft"
            :input-freshness="bkDetail.current ? 'current' : 'historical'" />
          <BacklogStories v-if="bkDraft.stories?.length" :key="bkDetail.id + ':stories'"
            :project-id="S.projId" :unit-id="S.pbcId" :generation-id="bkDetail.id"
            :snapshot-seq="bkDetail.snapshotSeq" :draft="bkDraft" />
          <BacklogTests :key="bkDetail.id + ':tests'" :project-id="S.projId" :unit-id="S.pbcId"
            :generation-id="bkDetail.id" :snapshot-seq="bkDetail.snapshotSeq" :draft="bkDraft" />
          <!-- 执行入口（Gitee #IL2RJ9）：非当前版本时整块禁用并把服务端理由原样带出，
               接口用同一句话拒绝，不出现「按钮说一套、接口说另一套」。 -->
          <BacklogRunPlan :key="bkDetail.id + ':run'" :project-id="S.projId" :unit-id="S.pbcId"
            :generation-id="bkDetail.id" :draft="bkDraft"
            :input-freshness="bkDetail.current ? 'current' : 'historical'"
            :disabled-reason="bkExecution.reason" />
        </section>
        <p v-else-if="bkDetail.status === 'queued'" class="small muted" role="status">这一版还在生成，草稿尚未产出。</p>
        <p v-else-if="bkDetail.failure" class="small t-err">生成失败：{{ bkDetail.failure.reason }}</p>
        <p v-else class="small muted">这一版没有可展示的草稿。</p>
      </template>
    </div>

    <div class="card">
      <div class="ch">
        <span v-html="icon('list')" /><h3>工作项</h3>
        <span class="spacer" />
        <span class="small muted">{{ stories.length }} story · {{ items.length - stories.length }} task · 执行中 {{ doingCount }} 条</span>
        <button
          v-if="hasExpandableStories"
          type="button"
          class="btn small ghost"
          data-testid="toggle-all-stories"
          style="margin-left: 8px"
          @click="toggleAllStories"
        >{{ allStoriesExpanded ? '收起全部' : '展开全部' }}</button>
      </div>
      <div
        v-if="!items.length"
        class="bk-empty-drop"
        :class="{ drag: dropActive }"
        @dragover.prevent="dropActive = true"
        @dragleave="dropActive = false"
        @drop="onBacklogDrop"
        @click="openBacklogImport()"
      >
        <div class="bk-empty-title">这个单元还没有工作项 · 拖入本地 backlog.md 或点击快速导入</div>
        <div class="small muted" style="margin-bottom: 10px">支持标准 Markdown（US-xx Story / T-xxx Task / 点数 / 负责人 / 验收口径），导入前可预览校验与增量对照。</div>
        <div class="row wrap" style="justify-content: center; gap: 8px" @click.stop>
          <button type="button" class="btn small primary" @click="pickQuickBacklogFile">选择本地 backlog.md</button>
          <button type="button" class="btn small" @click="downloadTemplateFile">下载标准模板</button>
          <button type="button" class="btn small ghost" @click="S.view = 'projects'">去项目页需求池提一条</button>
        </div>
      </div>
      <div v-else class="bk-table-scroll" :class="{ 'drawer-open': S.agentDrawerOpen }">
        <table class="tb backlog-tb">
          <thead>
            <tr>
              <th class="bk-col-id">编号</th>
              <th class="bk-col-title">工作项</th>
              <th class="bk-col-pt">点</th>
              <th class="bk-col-owner">负责</th>
              <th class="bk-col-status">开工状态</th>
              <th class="bk-col-ops">操作</th>
            </tr>
          </thead>
          <tbody>
            <template v-for="s in stories" :key="s.id">
              <tr
                class="bk-story"
                :class="{ expandable: tasksOf(s.id).length > 0, expanded: isStoryExpanded(s.id) }"
                :aria-expanded="tasksOf(s.id).length > 0 ? isStoryExpanded(s.id) : undefined"
                @click="toggleStory(s.id)"
              >
                <td class="mono small bk-id-cell">{{ s.id }}</td>
                <td class="small bk-title">
                  <div class="bk-story-title">
                    <span
                      v-if="hasExpandableStories"
                      class="bk-chevron-slot"
                      aria-hidden="true"
                    >
                      <span
                        v-if="tasksOf(s.id).length"
                        class="bk-chevron"
                        :class="{ open: isStoryExpanded(s.id) }"
                      >▸</span>
                    </span>
                    <div class="bk-title-body">
                      <span class="bk-title-text">{{ s.t }}</span>
                      <span v-if="tasksOf(s.id).length" class="bk-sub-cnt">{{ tasksOf(s.id).length }} 个子任务</span>
                      <div v-if="storyDepBadge(s).text || storyMergeEntry(s)" class="bk-story-meta">
                        <span
                          v-if="storyDepBadge(s).text"
                          class="bk-dep-badge"
                          :title="storyDepBadge(s).title"
                          :data-testid="'backlog-dep-' + s.id"
                        >{{ storyDepBadge(s).text }}</span>
                        <template v-if="storyMergeEntry(s)">
                          <span
                            class="tag bk-mq-badge"
                            :class="storyMergeEntry(s).meta.tone"
                            :title="storyMergeTooltip(storyMergeEntry(s))"
                            :data-testid="'backlog-mq-' + s.id"
                          >{{ storyMergeEntry(s).meta.label }}</span>
                          <a
                            v-if="storyMergeEntry(s).prUrl"
                            :href="storyMergeEntry(s).prUrl"
                            target="_blank"
                            rel="noopener"
                            class="bk-pr-link mono"
                            :title="storyMergeEntry(s).branch || storyMergeEntry(s).prUrl"
                            :data-testid="'backlog-pr-' + s.id"
                            @click.stop
                          >{{ storyMergeEntry(s).prNumber ? 'PR #' + storyMergeEntry(s).prNumber : 'PR ↗' }}</a>
                          <button
                            v-if="storyMergeEntry(s).meta.canTriggerMerge"
                            type="button"
                            class="btn tiny bk-mq-merge-btn"
                            :disabled="mergingStoryId === s.id"
                            :data-testid="'backlog-mq-merge-' + s.id"
                            @click.stop="triggerInlineStoryMerge(s.id)"
                          >{{ mergingStoryId === s.id ? '合并中…' : storyMergeEntry(s).meta.actionLabel }}</button>
                        </template>
                      </div>
                    </div>
                  </div>
                </td>
                <td class="small muted bk-pt-cell">{{ s.pt || '' }}</td>
                <td class="small bk-owner-cell">
                  <span class="bk-owner-text" :title="ownerText(s.owner)">{{ ownerText(s.owner) }}</span>
                </td>
                <td class="bk-status-cell">
                  <span
                    class="tag"
                    :class="storyReadiness(s).tone"
                    style="font-size: 10px"
                    :title="storyReadiness(s).title"
                  >{{ storyReadiness(s).text }}</span>
                </td>
                <td class="bk-ops-cell" @click.stop>
                  <div class="bk-row-ops">
                    <button
                      type="button"
                      class="btn small"
                      :class="{ primary: !!pendingDecisionByItem[s.id] }"
                      :data-testid="'backlog-view-' + s.id"
                      @click="S.pbcId = s.pbc; S.itemId = s.id; S.view = 'item'"
                    >查看</button>
                    <template v-if="canMutateRow(s)">
                      <button
                        type="button"
                        class="btn small"
                        :data-testid="'backlog-edit-' + s.id"
                        @click="openEditItem(s)"
                      >修改</button>
                      <button
                        type="button"
                        class="btn small bk-del-btn"
                        :data-testid="'backlog-delete-' + s.id"
                        @click="openDeleteItem(s)"
                      >删除</button>
                    </template>
                  </div>
                </td>
              </tr>
              <template v-if="isStoryExpanded(s.id)">
                <tr v-for="x in tasksOf(s.id)" :key="x.id" class="bk-task">
                  <td class="mono small bk-id-cell">{{ x.id }}</td>
                  <td class="small bk-title">
                    <div class="bk-task-title">
                      <span class="bk-branch" aria-hidden="true">└</span>
                      <span class="bk-title-text">{{ x.t }}</span>
                    </div>
                  </td>
                  <td class="small muted bk-pt-cell">{{ x.pt || '' }}</td>
                  <td class="small bk-owner-cell">
                    <span class="bk-owner-text" :title="ownerText(x.owner)">{{ ownerText(x.owner) }}</span>
                  </td>
                  <td class="bk-status-cell"><span class="tag" :class="x.badge.tone" style="font-size: 9px" :title="x.badge.title">{{ x.badge.text }}</span></td>
                  <td class="bk-ops-cell">
                    <div class="bk-row-ops">
                      <button
                        type="button"
                        class="btn small"
                        :data-testid="'backlog-view-' + x.id"
                        @click="S.pbcId = x.pbc; S.itemId = x.id; S.view = 'item'"
                      >查看</button>
                      <template v-if="canMutateRow(x)">
                        <button
                          type="button"
                          class="btn small"
                          :data-testid="'backlog-edit-' + x.id"
                          @click="openEditItem(x)"
                        >修改</button>
                        <button
                          type="button"
                          class="btn small bk-del-btn"
                          :data-testid="'backlog-delete-' + x.id"
                          @click="openDeleteItem(x)"
                        >删除</button>
                      </template>
                    </div>
                  </td>
                </tr>
              </template>
            </template>
            <tr v-if="looseTasks.length" class="bk-orphan">
              <td colspan="6" class="small">人负责的任务 · 不挂在 story 下</td>
            </tr>
            <tr v-for="x in looseTasks" :key="x.id">
              <td class="mono small bk-id-cell">{{ x.id }}</td>
              <td class="small bk-title">
                <div class="bk-task-title">
                  <span class="bk-branch" aria-hidden="true">└</span>
                  <span class="bk-title-text">{{ x.t }}</span>
                </div>
              </td>
              <td class="small muted bk-pt-cell">{{ x.pt || '' }}</td>
              <td class="small bk-owner-cell">
                <span class="bk-owner-text" :title="ownerText(x.owner)">{{ ownerText(x.owner) }}</span>
              </td>
              <td class="bk-status-cell"><span class="tag" :class="x.badge.tone" style="font-size: 9px">{{ x.badge.text }}</span></td>
              <td class="bk-ops-cell">
                <div class="bk-row-ops">
                  <button
                    type="button"
                    class="btn small"
                    :data-testid="'backlog-view-' + x.id"
                    @click="S.pbcId = x.pbc; S.itemId = x.id; S.view = 'item'"
                  >查看</button>
                  <template v-if="canMutateRow(x)">
                    <button
                      type="button"
                      class="btn small"
                      :data-testid="'backlog-edit-' + x.id"
                      @click="openEditItem(x)"
                    >修改</button>
                    <button
                      type="button"
                      class="btn small bk-del-btn"
                      :data-testid="'backlog-delete-' + x.id"
                      @click="openDeleteItem(x)"
                    >删除</button>
                  </template>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div class="card">
      <div class="ch">
        <span v-html="icon('doc')" /><h3>Backlog 文档</h3>
        <span class="spacer" />
        <span class="mono small" style="color: var(--info)">{{ bkCur?.file || (bkLatest ? bkLatest + '.md' : '—.md') }}</span>
        <span class="small muted">{{ bkLines }} 行 · 随提交进树</span>
        <button type="button" class="btn small" style="margin-left: 8px" @click="openBacklogImport()">导入新版本</button>
        <button class="btn small" style="margin-left: 4px" :disabled="!bkCur" @click="showDoc = !showDoc">{{ showDoc ? '收起' : '展开全文' }}</button>
      </div>
      <div v-if="showDoc && bkCur" class="pv" style="max-height: 380px; overflow: auto; border: 1px solid var(--line-1); border-radius: 8px; padding: 12px 18px" v-html="md2html(bkDoc)" />
      <div v-else class="small muted">{{ bkCur ? '文档默认收起：展开看 story 拆分口径、点数与待确认项；工作项是它的执行投影。' : '尚未导入 Backlog 文档。点击上方「导入 backlog.md」即可上传本地 Markdown。' }}</div>
    </div>

    <BacklogImportModal
      :open="importOpen"
      :unit-id="S.pbcId"
      :unit-name="currentUnit()?.name || S.pbcId"
      :next-version="bkNextVersion"
      :existing-items="items"
      :initial-file="importFile"
      :initial-text="importText"
      @close="importOpen = false"
    />

    <BacklogItemEditModal
      :open="!!editingItem"
      :item="editingItem"
      :unit-id="S.pbcId"
      :sibling-stories="stories"
      @close="editingItem = null"
      @saved="loadStoryDag"
    />

    <BacklogItemDeleteModal
      :open="!!deletingItem"
      :item="deletingItem"
      :unit-id="S.pbcId"
      :cascade-tasks="deletingCascadeTasks"
      @close="deletingItem = null"
    />

    <StoryDagModal
      :open="storyDagOpen"
      :unit-id="S.pbcId"
      :unit-name="currentUnit()?.name || S.pbcId"
      :items="itemsForStoryDag"
      :dag-state="storyDagState"
      :can-manage="canManageStoryDag"
      @close="storyDagOpen = false"
      @updated="loadStoryDag"
    />
  </template>

  <!-- Agent 编排工作台 -->
  <template v-else-if="tab === 'agentdef'">
    <AgentStudio :agent="agent" />
  </template>

  <!-- 质量报告（机器自检） -->
  <template v-else-if="tab === 'quality'">
    <div class="small muted" style="margin-bottom: 8px">
      机器自检 · {{ kind === 'pbc' ? testSource + ' · 提交中的代码 ' + (head?.tree?.code || '—') : kind === 'hybrid' ? '服务 ' + svc.pass + '/' + svc.total + ' · Agent ' + (agent ? agent.eval[0] : 0) + '/' + (agent ? agent.eval[1] : 0) : (agent ? agent.eval[0] : 0) + '/' + (agent ? agent.eval[1] : 0) }} · 判定归验证阶段的人
    </div>
    <QualityReport :kind="kind" :gates="gates" :agent="agent" :head="head?.no" :svc="svc" :test="test" :builds="builds" />
  </template>

  <!-- 启动预览 -->
  <template v-else-if="tab === 'preview'">
    <!-- 验证环境数据持久化与隔离边界提示（#IL2A1G）；仅在运行实例已启动时显示固定预览域，不伪造运行地址 -->
    <EnvDataBoundaryNotice
      env="test"
      :boundary="reportState?.testApp?.dataBoundary || null"
      :origin="reportState?.testApp?.url ? (reportState.testApp.origin || '') : ''"
      class="preview-boundary"
    />
    <!-- 有未提交草稿时，旧镜像的预览代表不了当前工作区：先说清楚，再给入口。 -->
    <div v-if="invalidated" class="card" data-testid="source-invalidated">
      <div class="row wrap" style="gap: 8px; align-items: center">
        <span class="tag t-warn">旧证据已失效</span>
        <span class="small" style="flex: 1">{{ invalidated.reason }}</span>
      </div>
      <div class="small muted" style="margin-top: 6px; line-height: 1.7">
        草稿 {{ invalidated.draft }} 还没进提交：<b>测试</b>的通过记录、<b>镜像</b>摘要与 <b>预览</b>进程
        都对应提交 <span class="mono">{{ head?.no || '—' }}</span>。
        要重新拿到这三样，先在「源码与流水线」提交，再到需求池发起。
      </div>
    </div>
    <MaterialRuntime v-if="material" />
    <div v-else class="card pbc-preview-card" data-testid="pbc-preview-card">
      <div class="ch">
        <span v-html="icon('cloud')" /><h3>业务预览实例（test）</h3>
        <span class="spacer" />
        <span
          class="tag"
          :class="!reportState ? 't-gray' : testApp?.url ? 't-ok' : testApp?.startUrl ? 't-info' : 't-warn'"
          data-testid="pbc-preview-status"
        >
          <template v-if="!reportState">加载中</template>
          <template v-else-if="testApp?.url">运行中</template>
          <template v-else-if="testApp?.startUrl">待启动</template>
          <template v-else>暂不可启动</template>
        </span>
      </div>
      <p v-if="!reportState" class="small muted" role="status">正在读取当前单元预览运行状态…</p>
      <template v-else>
        <div class="row wrap" style="gap: 8px; align-items: center; margin-bottom: 8px">
          <a
            v-if="testApp?.url"
            class="btn small primary"
            :href="testApp.url"
            target="_blank"
            rel="noopener noreferrer"
            data-testid="pbc-preview-open"
          >打开预览页面 ↗</a>
          <button
            v-if="testApp?.startUrl && !testApp?.url"
            type="button"
            class="btn small primary"
            :disabled="previewStarting || !canOperatePreview"
            :title="canOperatePreview ? '启动本单元最新构建的本地测试预览实例' : '当前角色无启动预览权限'"
            data-testid="pbc-preview-start"
            @click="startGenericPreview"
          >{{ previewStarting ? '正在启动预览…' : '启动预览' }}</button>
          <button
            v-if="testApp?.stopUrl"
            type="button"
            class="btn small danger"
            :disabled="previewStopping || !canOperatePreview"
            data-testid="pbc-preview-stop"
            @click="stopGenericPreview"
          >{{ previewStopping ? '正在停止…' : '停止预览' }}</button>
          <button type="button" class="btn small" @click="refresh()">刷新状态</button>
          <button type="button" class="btn small" @click="S.view = 'verify'">去验证页</button>
        </div>
        <p v-if="previewError" class="small t-err" role="alert" data-testid="pbc-preview-error">{{ previewError }}</p>
        <dl v-if="testApp?.commit || testApp?.origin || testApp?.startedAt" class="pbc-preview-meta small">
          <template v-if="testApp?.commit"><dt>待验提交</dt><dd class="mono">{{ testApp.commit }}</dd></template>
          <template v-if="testApp?.digest"><dt>制品摘要</dt><dd class="mono">{{ testApp.digest }}</dd></template>
          <template v-if="testApp?.origin"><dt>隔离预览域</dt><dd class="mono">{{ testApp.origin }}</dd></template>
          <template v-if="testApp?.startedAt"><dt>启动时间</dt><dd class="mono">{{ testApp.startedAt }}</dd></template>
        </dl>
        <p v-if="testApp?.reason && !testApp?.url" class="small muted" data-testid="pbc-preview-reason">
          {{ testApp.reason }}
        </p>
      </template>
    </div>
  </template>

  <!-- 源码与流水线（Code-First 布局 #IL1R18：顶部 1 行工具栏 → 首屏直达源码 IDE → 辅助信息折叠收在下方） -->
  <template v-else>
    <div v-if="approvedDesign" class="card row wrap" style="gap: 8px; padding: 8px 12px; margin-bottom: 8px">
      <strong>已保存源码的批准设计</strong>
      <span class="small muted">{{ approvedDesign.itemId }} · 第 {{ approvedDesign.round }} 轮 · 修订 {{ approvedDesign.revision }} · 提交 {{ approvedDesign.commit }}</span>
      <span v-if="approvedDesign.coding?.session" class="tag t-info">DSH · {{ approvedDesign.coding.model }}</span>
      <button type="button" class="btn small" @click="openApprovedDesign">查看批准设计</button>
    </div>

    <!-- 旧证据失效：服务端按「工作区里有没有未提交草稿」给结论，这里照实摆出来。 -->
    <div v-if="invalidated" class="card" style="padding: 8px 12px; margin-bottom: 8px" data-testid="source-invalidated">
      <div class="row wrap" style="gap: 8px; align-items: center">
        <span class="tag t-warn">旧证据已失效</span>
        <span class="small" style="flex: 1">{{ invalidated.reason }}（草稿 {{ invalidated.draft }} 尚未进入提交 <span class="mono">{{ head?.no || '—' }}</span>）</span>
      </div>
    </div>

    <!-- 顶部极简源码工具栏：左摘要 + 右操作组在 1280px 下自然折行不截断 -->
    <div class="card code-toolbar" :class="{ dirty }" data-testid="code-toolbar">
      <div class="code-toolbar-row">
        <div class="code-toolbar-meta">
          <span class="tag" :class="dirty ? 't-warn' : 't-ok'" style="font-size: 10px">
            <span v-html="icon(dirty ? 'alert' : 'check', 10)" /> {{ dirty ? '有未保存改动' : '源码与账本一致' }}
          </span>
          <span class="mono small" style="font-weight: 600">CODE {{ code.v || '待保存' }}</span>
          <span class="small muted">
            {{ fileList.length }} 个源码文件<template v-if="repoDocOnlyPaths.length"> · {{ repoDocOnlyPaths.length }} 份工程文档</template> · {{ code.source || '手动编辑' }}
          </span>
          <span v-if="isJavaVue" class="tag t-ok" style="font-size: 9.5px">Vue 3 + Java Spring Boot 3</span>
        </div>
        <div v-if="canEdit" class="code-toolbar-actions">
          <button type="button" class="btn small" :disabled="busy || outdated || !!pendingFolder" @click="adding = !adding">新增文件</button>
          <button type="button" class="btn small" :disabled="busy || outdated || !!pendingFolder" @click="folderInput?.click()">{{ readingFolder ? '正在读取目录…' : '导入源码目录' }}</button>
          <input ref="folderInput" type="file" webkitdirectory hidden data-testid="code-source-folder" @change="importFolder" />
          <button v-if="dirty" type="button" class="btn small" :disabled="busy" @click="loadSavedSource">放弃未保存改动</button>
          <button type="button" class="btn small primary" :disabled="!dirty || !fileList.length || busy || outdated || !!pendingFolder" @click="saveCode">保存为草稿</button>
        </div>
      </div>
      <p v-if="outdated && dirty" class="small source-message" role="status">账本上的代码版本已变化。可先复制未保存的内容，再点「放弃未保存改动」载入最新版本。</p>
      <p v-else-if="canEdit && !fileList.length" class="small muted source-message">新增文件，或选择包含 {{ head?.execution ? 'package.json' : 'pom.xml / backend/pom.xml / go.mod / package.json' }} 的源码目录（默认推荐企业标准 Java V5 工程，UTF-8 文本，上限 2 MiB）。</p>
      <form v-if="adding" class="row wrap source-form" @submit.prevent="addSourceFile">
        <label for="new-source-path" class="small">文件路径</label>
        <input id="new-source-path" v-model="newFilePath" :placeholder="newFilePlaceholder" required />
        <button class="btn small" type="submit" :disabled="busy || outdated || !!pendingFolder">添加文件</button>
      </form>
      <div v-if="pendingFolder" class="row wrap source-form">
        <span class="small">用选中的 {{ Object.keys(pendingFolder).length }} 个文件替换编辑区？</span>
        <button type="button" class="btn small" :disabled="outdated" @click="stageFolder(pendingFolder)">替换文件树</button>
        <button type="button" class="btn small" @click="pendingFolder = null">取消导入</button>
      </div>
    </div>

    <!-- 主角：GitLab 风格目录树 + 语法高亮源码浏览器（#IL1S30 / #IL1SA1 与 GitLab 仓库 100% 逐文件对齐） -->
    <div v-if="!allBrowserFiles.length" class="card"><div class="empty">代码制品还没有文件内容。</div></div>
    <CodeRepoBrowser
      v-else
      :files="allBrowserFiles"
      :read-only-paths="repoDocOnlyPaths"
      :selected-doc-meta="selectedDocMeta"
      :selected-path="path"
      :content="current"
      :code-version="code.v || ''"
      :code-source="code.source || ''"
      :derived-from="code.df || []"
      :contract="code.contract || null"
      :manual-base="code.base || ''"
      :changed-count="(code.changed || []).length"
      :dirty="dirty"
      :can-edit="canEdit"
      :disabled="busy || outdated || !!pendingFolder"
      :head-commit="head"
      :test-result="test"
      :code-state="code.st || ''"
      :unit-repo="unitRepoInfo"
      @select="selectBrowserPath"
      @input="onCodeInput"
      @remove="removeSourceFile"
      @open-doc="openRepoDocEditor"
    />

    <!-- 辅助信息折叠条：全部放在源码下方，默认各占紧凑一行，按需展开 -->
    <div class="code-meta-strips">
      <!-- 本次 vs 上一版 diff -->
      <div v-if="prevVer" class="card code-strip" data-testid="code-diff-strip">
        <div class="ch" style="margin-bottom: 0; cursor: pointer" @click="diffOpen = !diffOpen">
          <span v-html="icon('layers', 11)" /><h3>本次生成改了什么</h3>
          <span class="small muted">{{ code.v }} vs {{ prevVer.v }} · {{ diffPaths.length }} 个文件有变化</span>
          <span class="spacer" />
          <button type="button" class="btn small" @click.stop="diffOpen = !diffOpen">
            {{ diffOpen ? '收起 diff' : '看 diff' }}
          </button>
        </div>
        <template v-if="diffOpen">
          <div v-if="!diffPaths.length" class="small muted" style="margin-top: 8px">这一版与上一版逐字节相同（重新生成不会改内容：生成是确定性的）。</div>
          <template v-else>
            <div class="row wrap" style="gap: 5px; margin-top: 8px">
              <span v-for="d in diffs" :key="d.path" class="tag t-gray mono" style="font-size: 9px">
                {{ d.path }}
                <template v-if="d.lines"><span style="color:var(--ok-tx)">+{{ d.added }}</span> <span style="color:var(--err-2)">-{{ d.removed }}</span></template>
                <span v-else>文件差异过大</span>
              </span>
            </div>
            <div class="diffbox">
              <template v-for="d in diffs" :key="'b' + d.path">
                <div class="diff-h mono">{{ d.path }}</div>
                <div v-if="!d.lines" class="diff-l">文件差异过大，当前内容可在文件树查看。</div>
                <div v-for="(l, i) in d.lines" :key="i" class="diff-l" :class="l.t === '+' ? 'add' : l.t === '-' ? 'del' : ''">
                  <span class="sign">{{ l.t }}</span><span class="code">{{ l.s || ' ' }}</span>
                </div>
              </template>
            </div>
          </template>
        </template>
      </div>

      <!-- 生成说明 -->
      <div v-if="code.v && !approvedDesign && code.source !== '手动编辑'" class="card code-strip gennote" data-testid="code-gennote-strip">
        <div class="ch" style="margin-bottom: 0; cursor: pointer" @click="genNoteOpen = !genNoteOpen">
          <span v-html="icon('cpu', 11)" /><h3>这一版代码是怎么来的</h3>
          <span v-if="isJavaVue" class="tag t-ok" style="font-size: 9.5px">企业标准 Java 21 (V5) + Vue 3</span>
          <span v-else-if="isGoProject" class="tag t-gray" style="font-size: 9.5px">Go 单模块工程</span>
          <span v-else class="tag t-gray" style="font-size: 9.5px">多栈工程说明</span>
          <span class="spacer" />
          <button type="button" class="btn small ghost" @click.stop="genNoteOpen = !genNoteOpen">
            {{ genNoteOpen ? '收起说明' : '展开说明' }}
          </button>
        </div>
        <div v-if="genNoteOpen" style="margin-top: 8px; padding-top: 8px; border-top: 1px solid var(--line-e)">
          <template v-if="isJavaVue">
            <div class="small" style="line-height: 1.75">
              采用企业标准 <b>Java 21 + Spring Boot 3.3.5 (V5 · MyBatis-Plus 3.5.7 + Flyway 10.10 + ArchUnit 1.3.0) + Vue 3.5</b> 前后端一体化工程：
              默认采用 PostgreSQL 16+ 方言（AD 显式声明 MySQL 时切 MySQL 8），内置 <code>pbc.yaml</code>、<code>SecurityContextHolder</code>、优雅停机（<code>server.shutdown: graceful</code>）与模块边界测试；
              若已确认结构化 AD 契约，自动叠加 DDD 分层与契约测试。
              流水线在容器内真实执行离线 <code>vite build</code>、<code>mvn -o test</code> 与 <code>mvn -o package</code>（将前端产物内嵌至 Spring Boot Fat JAR，并按文件型 H2 持久化启动预览）。
            </div>
            <div class="row wrap" style="gap: 5px; margin-top: 8px">
              <span class="tag t-ok" style="font-size: 9px">后端：Java 21 · Spring Boot 3.3.5 · MyBatis-Plus 3.5.7</span>
              <span class="tag t-ok" style="font-size: 9px">数据与边界：Flyway 10.10 · ArchUnit 1.3.0</span>
              <span class="tag t-ok" style="font-size: 9px">前端：Vue 3.5 · Vite 6 离线构建</span>
              <span class="tag t-gray" style="font-size: 9px">业务明细可通过编辑器、i3-pbc V5 增量或 AI Spec Kit 持续演进</span>
            </div>
          </template>
          <template v-else>
            <div class="small" style="line-height: 1.75">
              当前工程为 <b>Go 单模块 / DDD 工程</b>（保留既有 <code>go.mod</code> 存量单元或按 AD 显式声明 Go 生成）：
              包含健康检查、结构化契约分层路由与单元测试；若使用规格交付，可在工作项中审阅规格、设计与任务。
              新建 PBC 若 AD 未显式指定语言，系统将默认采用企业标准 Java 21 (V5) + Vue 3 模板。
            </div>
            <div class="row wrap" style="gap: 5px; margin-top: 8px">
              <span class="tag t-gray" style="font-size: 9px">多栈支持：默认 Java V5 · 兼容 Go / TypeScript</span>
              <span class="tag t-gray" style="font-size: 9px">存量保护：已有 go.mod 保持 Go 不误切</span>
              <span class="tag t-gray" style="font-size: 9px">口径：不写死业务费率与种子数据</span>
            </div>
          </template>
        </div>
      </div>

      <!-- 验收落点：默认折叠为一行进度条，展开后在定高 260px 内滚动 -->
      <div v-if="!approvedDesign && acMap.length" class="card code-strip" data-testid="code-acmap-strip">
        <div class="ch" style="margin-bottom: 0; cursor: pointer" @click="acMapOpen = !acMapOpen">
          <span v-html="icon('check', 11)" /><h3>验收落点</h3>
          <span class="small muted">{{ acMap.filter((a) => a.fn).length }}/{{ acMap.length }} 条有对应用例</span>
          <span class="spacer" />
          <button type="button" class="btn small ghost" @click.stop="acMapOpen = !acMapOpen">
            {{ acMapOpen ? '收起列表' : '展开列表' }}
          </button>
        </div>
        <div v-if="acMapOpen" style="margin-top: 8px; padding-top: 8px; border-top: 1px solid var(--line-e)">
          <div class="acmap acmap-scroll">
            <div v-for="a in acMap" :key="a.id" class="acmap-row">
              <span class="mono small" :class="a.fn ? 'ok' : 'miss'">{{ a.id }}</span>
              <span class="small" style="flex: 1">{{ a.n || '—' }}</span>
              <button v-if="a.fn" type="button" class="btn small" @click="selectBrowserPath(acTestFile)">
                <span class="mono" style="font-size: 10px">{{ a.fn }}</span>
              </button>
              <span v-else class="tag t-warn" style="font-size: 9px">代码里没有对应用例</span>
            </div>
          </div>
          <div class="small muted" style="margin-top: 7px">
            清单取自这一版代码依存的 <code>AT {{ acList.v || '—' }}</code>，落点按测试文件里的
            <code>// TestXxx：AC-n</code> 注释对齐——验的是文件内容，不是验收页的文案。
            <template v-if="acList.src === 'checks'">（没找到那一版 AT，退回验收清单，编号可能对不上，慎读。）</template>
            <template v-if="acList.src === 'code'">（没有清单，只列代码里真的断言了的 AC。）</template>
          </div>
        </div>
      </div>
    </div>
  </template>
</template>

<style scoped>
/* 清单 → 明细两级（Gitee #IL2RJ9）：清单一行一版，当前版本一行高亮，明细给出可执行性。 */
.backlog-list-tb{width:100%;min-width:640px}
.backlog-list-tb td{vertical-align:top}
.bk-ver-label{font-weight:600;color:var(--tx-1);white-space:nowrap}
.bk-ver-id{font-size:9.5px;overflow-wrap:anywhere}
.backlog-list-tb tr.bk-row-current td{background:var(--bg-accent-soft)}
.bk-not-exec{max-width:200px;margin-top:3px;font-size:10px;line-height:1.4;overflow-wrap:break-word}
.bk-detail-fields{display:grid;grid-template-columns:auto 1fr;gap:4px 12px;margin:8px 0 10px;font-size:12px}
.bk-detail-fields dt{color:var(--tx-11)}
.bk-detail-fields dd{margin:0;min-width:0;overflow-wrap:anywhere}
.bk-digest{font-size:10.5px;overflow-wrap:anywhere}
.bk-not-exec-banner{display:flex;align-items:center;flex-wrap:wrap;gap:8px;padding:7px 10px;margin:6px 0 10px;border:1px solid var(--line-warn);border-radius:8px;background:var(--bg-warn-soft)}
.bk-detail-draft{margin-top:8px}
.bk-detail-draft h4{margin:0 0 4px;font-size:12px;color:var(--tx-1)}
.bk-empty-drop{border:1.5px dashed var(--line-hover);border-radius:10px;padding:22px 16px;text-align:center;background:var(--bg-inset);cursor:pointer;transition:.15s}
.bk-empty-drop:hover,.bk-empty-drop.drag{border-color:var(--accent);background:var(--bg-accent-soft)}
.bk-empty-title{font-size:13px;font-weight:600;color:var(--tx-1);margin-bottom:4px}
/* Backlog 表格外包滚动容器与固定水平双栏标题结构：抽屉开启与窄屏下绝不撑破页面、箭头永不单独折行（#IL29S2） */
.bk-table-scroll{width:100%;max-width:100%;overflow-x:auto;-webkit-overflow-scrolling:touch}
.backlog-tb{width:100%;min-width:580px}
.backlog-tb th.bk-col-id,.backlog-tb td.bk-id-cell{width:64px;white-space:nowrap}
.backlog-tb th.bk-col-title,.backlog-tb td.bk-title{min-width:210px}
.backlog-tb th.bk-col-pt,.backlog-tb td.bk-pt-cell{width:40px;white-space:nowrap;text-align:center}
.backlog-tb th.bk-col-owner,.backlog-tb td.bk-owner-cell{width:96px;max-width:104px;white-space:nowrap}
.bk-owner-text{display:block;max-width:96px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.bk-table-scroll.drawer-open .bk-owner-text{max-width:76px}
.backlog-tb th.bk-col-status,.backlog-tb td.bk-status-cell{width:88px;white-space:nowrap}
.backlog-tb th.bk-col-ops,.backlog-tb td.bk-ops-cell{width:1%;white-space:nowrap;text-align:right}
.backlog-tb tr.bk-story.expandable{cursor:pointer;transition:background .12s ease}
.backlog-tb tr.bk-story.expandable:hover td{background:var(--bg-hover3)}
.bk-story-title{display:flex;flex-wrap:nowrap;align-items:flex-start;gap:4px;min-width:0}
.bk-chevron-slot{flex:0 0 18px;width:18px;height:1.45em;display:inline-flex;align-items:center;justify-content:center}
.bk-chevron{display:inline-flex;align-items:center;justify-content:center;width:14px;height:14px;font-size:11px;color:var(--tx-11);transition:transform .15s ease;flex-shrink:0}
.bk-chevron.open{transform:rotate(90deg);color:var(--accent-tx2)}
.bk-title-body{flex:1 1 auto;min-width:0;line-height:1.45}
.bk-title-text{line-height:1.45;overflow-wrap:break-word;word-break:break-word}
.bk-sub-cnt{display:inline-flex;align-items:center;vertical-align:1px;margin-left:6px;font-size:10px;font-weight:400;color:var(--tx-11);background:var(--bg-inset);border:1px solid var(--line-e);border-radius:999px;padding:0 6px;line-height:16px;white-space:nowrap}
.bk-merge-mode-btn{gap:5px;border-color:var(--line-g);background:var(--bg-inset);color:var(--tx-3);flex-shrink:0;white-space:nowrap}
.bk-mode-dot{width:6px;height:6px;border-radius:50%;flex:0 0 6px}
.bk-mode-dot.ok{background:var(--ok)}
.bk-mode-dot.warn{background:var(--warn)}
.bk-mode-dot.muted{background:var(--tx-11)}
.bk-dag-cnt{font-size:9px;padding:0 5px;margin-left:2px}
.bk-story-meta{display:flex;flex-wrap:wrap;align-items:center;gap:4px;margin-top:3px;min-width:0;max-width:100%}
.bk-dep-badge{display:inline-flex;align-items:center;font-size:10px;line-height:16px;padding:0 6px;border-radius:999px;background:var(--bg-purple-soft);color:var(--purple);border:1px solid var(--line-purple);white-space:nowrap;max-width:100%;overflow:hidden;text-overflow:ellipsis}
.bk-mq-badge{font-size:9.5px;padding:0 6px;line-height:16px}
.bk-pr-link{display:inline-flex;align-items:center;font-size:10px;line-height:16px;padding:0 5px;border-radius:4px;background:var(--bg-info-soft);border:1px solid var(--line-info);color:var(--info);text-decoration:none;white-space:nowrap}
.bk-pr-link:hover{text-decoration:underline}
.bk-mq-merge-btn{padding:0 6px;line-height:16px;font-size:10px}
.bk-task-title{display:flex;flex-wrap:nowrap;align-items:flex-start;gap:5px;min-width:0}
.bk-task-title .bk-branch{flex:0 0 14px;margin-right:0;line-height:1.45}
.bk-task-title .bk-title-text{flex:1 1 auto;min-width:0}
.bk-row-ops{display:inline-flex;align-items:center;justify-content:flex-end;gap:6px;flex-wrap:nowrap}
.bk-row-ops .btn.small{padding:3px 8px;font-size:11px;line-height:1.35;white-space:nowrap;flex-shrink:0}
.bk-del-btn{color:var(--err-2);border-color:color-mix(in srgb, var(--line-err) 75%, var(--line-c))}
.bk-del-btn:hover{border-color:var(--err-2);background:var(--bg-err-soft);color:var(--err-2)}
.build-header-actions{max-width:100%;flex-shrink:0}
.preview-boundary{margin-bottom:9px}
.code-toolbar{padding:8px 12px;margin-bottom:8px}
.code-toolbar.dirty{border-color:color-mix(in srgb, var(--warn) 55%, var(--line-c))}
.code-toolbar-row{display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:8px 10px}
.code-toolbar-meta{display:flex;align-items:center;flex-wrap:wrap;gap:6px 8px;min-width:0}
.code-toolbar-actions{display:flex;align-items:center;flex-wrap:wrap;gap:6px;margin-left:auto;max-width:100%}
.source-actions,.source-form{gap:8px}
.source-form{margin-top:8px}
.source-message{margin:6px 0 0}

/* Code-First IDE 主视图：加宽文件树展示清晰文件名与路径，代码区横向滚动不乱折行 */
.bwrap.code-ide{grid-template-columns:236px minmax(0, 1fr) 216px;height:clamp(460px, calc(100vh - 285px), 680px);min-height:460px;margin-bottom:10px}
@media (max-width: 1080px){
  .bwrap.code-ide{grid-template-columns:210px minmax(0, 1fr);height:520px}
  .bwrap.code-ide .pipe-col{display:none}
}
.source-file-list{min-height:0;overflow:auto;flex:1;padding:4px 0}
.source-file-list .fitem{width:100%;font-family:inherit;text-align:left;background:none;border:0;border-left:2px solid transparent;align-items:flex-start;padding:6px 10px;gap:7px}
.source-file-list .fitem:hover{background:var(--bg-hover3)}
.source-file-list .fitem.on{background:var(--bg-accent-soft);border-left-color:var(--accent)}
.fitem-ico{flex-shrink:0;margin-top:2px;opacity:.75}
.fitem-meta{display:flex;flex-direction:column;min-width:0;flex:1;gap:1px}
.fitem-meta .fname{font-size:11.5px;font-weight:600;color:var(--tx-2);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.fitem.on .fitem-meta .fname{color:var(--accent-tx2)}
.fitem-meta .fdir{font-size:9.5px;color:var(--tx-11);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.bwrap.code-ide .codepane textarea{white-space:pre;overflow-x:auto;line-height:1.65}

.code-meta-strips{display:flex;flex-direction:column;gap:8px;min-width:0;max-width:100%}
.code-strip{padding:9px 12px;margin:0;min-width:0;max-width:100%}
.gennote .small code { font-family: var(--mono, ui-monospace); font-size: 10.5px; padding: 0 3px; background: var(--bg-panel); border-radius: 3px; }
.acmap { display: flex; flex-direction: column; gap: 4px; min-width: 0; }
.acmap-scroll { max-height: 260px; overflow-y: auto; padding-right: 4px; }
.acmap-row { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; padding: 4px 0; border-bottom: 1px solid var(--line-e); min-width: 0; }
.acmap-row > span:nth-child(2) { min-width: 0; overflow-wrap: anywhere; }
.acmap-row:last-child { border-bottom: 0; }
.acmap-row .ok { color:var(--ok-tx); }
.acmap-row .miss { color:var(--warn-2); }
.diffbox { margin-top: 8px; border: 1px solid var(--line-e); border-radius: 6px; overflow: auto; max-height: 320px; background: var(--bg-panel); }
.diff-h { position: sticky; top: 0; padding: 4px 8px; background: var(--bg-panel); border-bottom: 1px solid var(--line-e); font-size: 10px; color: var(--tx-11); }
.diff-l { display: flex; gap: 8px; padding: 1px 8px; font-family: var(--mono, ui-monospace); font-size: 10.5px; white-space: pre; }
.diff-l .sign { width: 8px; color: var(--tx-11); }
.diff-l.add { background: color-mix(in srgb, var(--ok) 12%, transparent); }
.diff-l.add .sign { color:var(--ok-tx); }
.diff-l.del { background: color-mix(in srgb, var(--err) 10%, transparent); }
.diff-l.del .sign { color:var(--err-2); }
.bk-imported-summary { padding: 10px 12px; border: 1px solid var(--line-e); border-radius: 6px; background: var(--bg-inset); }
.pbc-preview-card { display: flex; flex-direction: column; gap: 4px; }
.pbc-preview-meta { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 4px 12px; margin: 4px 0; }
.pbc-preview-meta dt { color: var(--tx-11); }
.pbc-preview-meta dd { margin: 0; overflow-wrap: anywhere; }
</style>
