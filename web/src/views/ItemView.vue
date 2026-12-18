<script setup>
import { computed, onUnmounted, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import SpecDeliveryPanel from '../components/SpecDeliveryPanel.vue';
import ItemIssueSource from '../components/ItemIssueSource.vue';
import ItemAssistDrawer from '../components/ItemAssistDrawer.vue';
import BacklogItemEditModal from '../components/BacklogItemEditModal.vue';
import BacklogItemDeleteModal from '../components/BacklogItemDeleteModal.vue';
import { S, refresh, toast, unitById, openSuperAgent, buildConversationURL } from '../store.js';
import { api } from '../api.js';
import {
  WORKER_NAME,
  isWaitingForTag,
  isBacklogItemMutable,
  deriveStep5Gate,
  deriveStep4NextAction,
  splitAdmitDataTokens,
  isAIPlanStaleFromNotes,
  computeDefaultStep,
  deriveAdmitChecklist,
  deriveStep0NextAction,
  deriveReadOnlyReturnAction,
  deriveRunningStepProgress,
  derivePrimaryAction,
  stepDisplayName,
  stepDisplayDesc,
} from '../derive.js';
import { icon } from '../icons.js';
import { md2html } from '../md.js';
import { formatLocalTime } from '../sessionClient.js';
import {
  effectiveWorkerModel,
  formatDurationMs,
  resolveStageWorkerAttribution,
} from '../workerFactory.js';

const inboxItem = computed(() => S.inbox.find((x) => x.pbc === S.pbcId && x.id === S.itemId) || null);
const itemKey = computed(() => JSON.stringify([S.pbcId, S.itemId]));
const detail = ref(null);
const err = ref('');
const scopedDetail = computed(() => (detail.value?.item?.id === S.itemId && detail.value?.item?.pbc === S.pbcId ? detail.value : null));
// 详情会对账 workflow 终态，收件箱可能仍显示对账前的运行状态。
const item = computed(() => inboxItem.value && (scopedDetail.value?.item || inboxItem.value));

watch(
  [itemKey, () => S.role, () => S.tick],
  async ([key, role], [previousKey, previousRole], onCleanup) => {
    if (key !== previousKey || role !== previousRole) {
      detail.value = null;
      err.value = '';
    }
    const { itemId, pbcId } = S;
    if (!itemId || !pbcId) return;
    let active = true;
    onCleanup(() => { active = false; });
    try {
      const result = await api.item(itemId, pbcId);
      if (!active) return;
      detail.value = result;
      err.value = '';
    } catch (e) {
      if (!active) return;
      detail.value = null;
      err.value = e.message;
    }
  },
  { immediate: true },
);

// 读取交付单元的 GitLab 仓库绑定信息，用于直达 specs/<itemId> 与 audit.md。
const unitRepoInfo = ref(null);
watch(
  [() => item.value?.pbc, () => S.tick],
  async ([pbc], [prevPbc], onCleanup) => {
    if (pbc !== prevPbc) unitRepoInfo.value = null;
    if (!pbc) return;
    let active = true;
    onCleanup(() => { active = false; });
    try {
      const res = await api.unitRepo(pbc);
      if (active) unitRepoInfo.value = res;
    } catch {
      if (active) unitRepoInfo.value = null;
    }
  },
  { immediate: true },
);

const repoWebUrl = computed(() => unitRepoInfo.value?.repo?.webUrl || unitRepoInfo.value?.lastSync?.webUrl || '');
const repoBranch = computed(() => unitRepoInfo.value?.repo?.branch || unitRepoInfo.value?.lastSync?.branch || 'main');
const gitlabSpecsUrl = computed(() => {
  if (!repoWebUrl.value || !item.value?.id) return '';
  return `${repoWebUrl.value.replace(/\/+$/, '')}/-/tree/${encodeURIComponent(repoBranch.value)}/specs/${encodeURIComponent(item.value.id)}`;
});
const gitlabAuditUrl = computed(() => {
  if (!repoWebUrl.value || !item.value?.id) return '';
  return `${repoWebUrl.value.replace(/\/+$/, '')}/-/blob/${encodeURIComponent(repoBranch.value)}/specs/${encodeURIComponent(item.value.id)}/audit.md`;
});

const facts = computed(() => scopedDetail.value?.facts || []);
const latestFact = computed(() => (facts.value.length ? facts.value[facts.value.length - 1] : null));
const factsOpen = ref(false);
watch(itemKey, () => { factsOpen.value = false; });

// 执行状态整份来自服务端（#161）：阶段、当前节点、负责方、最近更新与可执行动作。
const status = computed(() => scopedDetail.value?.status || inboxItem.value?.status || null);
const guidance = computed(() => scopedDetail.value?.guidance || null);
const notes = computed(() => scopedDetail.value?.notes || []);
const pendingDecision = computed(() => guidance.value?.pendingDecision || null);
const guidancePendingAdmit = computed(() => pendingDecision.value?.kind === 'admit');
const assistOpen = ref(false);
const specSectionEl = ref(null);
const aiBusy = ref(false);
const aiActionType = ref(''); // '' | 'specify' | 'clarify' | 'plan' | 'review' | 'rework'
const clarifyReply = ref('');
const latestAISpec = computed(() => notes.value.findLast((n) => (n.kind === 'ai' || n.kind === 'system') && n.action === 'ai_specify') || null);
const latestAIPlan = computed(() => notes.value.findLast((n) => (n.kind === 'ai' || n.kind === 'system') && n.action === 'ai_plan') || null);
const latestAIReview = computed(() => notes.value.findLast((n) => n.kind === 'ai' && n.action === 'ai_review') || null);
const clarifyAnswers = computed(() => notes.value.filter((n) => ['clarify_answer', 'clarify_auto_resolved', 'clarify_check'].includes(n.action)));
const clarifyHistory = computed(() => notes.value.filter((n) =>
  ['clarify_answer', 'clarify_auto_resolved', 'clarify_check'].includes(n.action)
  || ((n.kind === 'ai' || n.kind === 'system') && n.action === 'ai_specify' && n.questions?.length)));
const latestAIRework = computed(() => notes.value.findLast((n) => n.action === 'ai_rework_patched' && n.model) || null);

// 全阶段平台员工与模型归属投影（#IL2CKE）：严格优先取实际执行记录中的模型，基线模板不伪造模型调用。
const workerConfiguredModelMap = computed(() => {
  const map = {};
  const defaultModel = String(guidance.value?.modelName || '').trim();
  for (const agent of S.agents || []) {
    if (!agent || agent.product || !agent.id) continue;
    const m = effectiveWorkerModel(agent.worker, defaultModel);
    if (m) map[String(agent.id).trim().toLowerCase()] = m;
  }
  return map;
});
function configuredWorkerModel(agentId) {
  const id = String(agentId || '').trim().toLowerCase();
  return workerConfiguredModelMap.value[id] || String(guidance.value?.modelName || '').trim() || '';
}
const step1WorkerAttribution = computed(() => {
  const note = latestAISpec.value;
  return resolveStageWorkerAttribution('specify', {
    workerId: note?.workerId || note?.agentId || '',
    model: note?.model || '',
    configuredModel: note ? '' : configuredWorkerModel('x-ba'),
  });
});
const step2WorkerAttribution = computed(() => {
  const clarifyWithModel = clarifyHistory.value.findLast((n) => n?.model) || null;
  const model = clarifyWithModel?.model || latestAISpec.value?.model || '';
  const isBaselineOnly = Boolean(latestAISpec.value && !latestAISpec.value.model && !clarifyWithModel);
  return resolveStageWorkerAttribution('clarify', {
    workerId: clarifyWithModel?.workerId || clarifyWithModel?.agentId || latestAISpec.value?.workerId || latestAISpec.value?.agentId || '',
    model,
    configuredModel: isBaselineOnly ? '' : configuredWorkerModel('x-ba'),
  });
});
const step3WorkerAttribution = computed(() => {
  const note = latestAIPlan.value;
  return resolveStageWorkerAttribution('plan', {
    workerId: note?.workerId || note?.agentId || '',
    model: note?.model || '',
    configuredModel: note ? '' : configuredWorkerModel('x-fe'),
  });
});
const step4ReviewWorkerAttribution = computed(() => {
  const note = latestAIReview.value;
  return resolveStageWorkerAttribution('review', {
    workerId: note?.workerId || note?.agentId || '',
    model: note?.model || '',
    configuredModel: note ? '' : configuredWorkerModel('x-reviewer'),
  });
});
function stageTabWorkerMeta(stageKey) {
  // 键用五步口径（Gitee #IL2RJC）：Prepare 的规格半边由业务分析工程师产出，
  // Build 由全栈与评审官两段组成。旧键 specify / implement 不再出现在步骤条上。
  if (stageKey === 'prepare') {
    const a = step1WorkerAttribution.value;
    return a ? { text: a.shortName, title: a.label } : null;
  }
  if (stageKey === 'clarify') {
    const a = step2WorkerAttribution.value;
    return a ? { text: a.shortName, title: a.label } : null;
  }
  if (stageKey === 'plan') {
    const a = step3WorkerAttribution.value;
    return a ? { text: a.shortName, title: a.label } : null;
  }
  if (stageKey === 'build') {
    const fe = resolveStageWorkerAttribution('artifacts', {
      model: latestAIRework.value?.model || latestAIPlan.value?.model || '',
      configuredModel: configuredWorkerModel('x-fe'),
    });
    const rev = step4ReviewWorkerAttribution.value;
    if (!fe && !rev) return null;
    const text = [fe?.shortName, rev?.shortName].filter(Boolean).join(' / ');
    const title = [fe?.label, rev?.label].filter(Boolean).join(' · ');
    return { text, title };
  }
  return null;
}
function stepPipeWorkerAttribution(st) {
  const k = String(st?.k || '').trim().toLowerCase();
  if (!k || k === 'tag' || st?.human) return null;
  if (k === 'artifacts') {
    const model = st?.model || latestAIRework.value?.model || latestAIPlan.value?.model || '';
    return resolveStageWorkerAttribution('artifacts', {
      workerId: st?.workerId || st?.agentId || '',
      model,
      configuredModel: configuredWorkerModel('x-fe'),
    });
  }
  if (k === 'review') {
    const model = st?.model || latestAIReview.value?.model || '';
    return resolveStageWorkerAttribution('review', {
      workerId: st?.workerId || st?.agentId || latestAIReview.value?.workerId || latestAIReview.value?.agentId || '',
      model,
      configuredModel: configuredWorkerModel('x-reviewer'),
    });
  }
  return resolveStageWorkerAttribution(k, {
    workerId: st?.workerId || st?.agentId || '',
    model: st?.model || '',
  });
}
const stageEvidence = computed(() => guidance.value?.stageEvidence || null);
const waitingForTag = computed(() => isWaitingForTag(item.value, status.value));
const canBacklog = computed(() => (S.acts || []).includes('backlog'));
const canEditSpec = computed(() => S.roleSigned && canBacklog.value);
const canBuild = computed(() => (S.acts || []).includes('build'));
const hasWorkflow = computed(() => item.value?.kind === 'Story' && !!item.value.steps?.length);
const deliveryUnit = computed(() => unitById(item.value?.pbc));
const repair = computed(() => item.value?.repair || null);
const repairInputs = computed(() => scopedDetail.value?.repairInputs);

// 当前 Story 下属子任务列表（来自收件箱实时投影）。
const subTasks = computed(() => {
  if (!item.value || item.value.kind !== 'Story') return [];
  return S.inbox.filter((x) => x.pbc === item.value.pbc && x.kind !== 'Story' && x.parent === item.value.id);
});

// 与 Backlog 列表及后端 itemIsUnstarted 保持 100% 一致：仅未开始项允许修改/删除，已开始项严格只读。
const unitItems = computed(() => (item.value?.pbc ? S.inbox.filter((x) => x.pbc === item.value.pbc) : []));
const itemForMutability = computed(() => {
  if (!item.value) return null;
  return {
    ...item.value,
    notes: notes.value,
    status: status.value,
    reviewRunning: Boolean(scopedDetail.value?.reviewRunning),
    reworkRunning: Boolean(guidance.value?.reworkRunning),
  };
});
const canMutateCurrentItem = computed(() => Boolean(
  canBacklog.value && itemForMutability.value && isBacklogItemMutable(itemForMutability.value, unitItems.value),
));
const editModalOpen = ref(false);
const deleteModalOpen = ref(false);
const editableCurrentItem = computed(() => {
  if (!item.value) return null;
  const gInputs = guidance.value?.inputs || {};
  return {
    ...item.value,
    accept: item.value.accept?.length ? item.value.accept : (gInputs.accept || []),
    data: item.value.data?.length ? item.value.data : (gInputs.data || []),
    acceptBy: item.value.acceptBy || gInputs.acceptBy || '',
    complyBy: item.value.complyBy || gInputs.complyBy || '',
  };
});
function onCurrentItemDeleted() {
  S.itemId = '';
  openProjectsPool();
}

// 重开后旧事实仍可查，但执行结论要从新轮次开始取。
const roundFacts = computed(() => facts.value.slice(facts.value.findLastIndex((f) =>
  f.type === 'item.spec-delivery' && ['reopen', 'patch'].includes(f.payload?.action)) + 1));
const testResult = computed(() => roundFacts.value.findLast((f) => f.type === 'test.run')?.payload);
const buildDigest = computed(() => roundFacts.value.findLast((f) => f.type === 'build.succeeded')?.payload?.digest);
const deployURL = computed(() => roundFacts.value.findLast((f) => f.type === 'deploy.succeeded')?.payload?.url);
const latestCommitNo = computed(() => roundFacts.value.findLast((f) => f.type === 'commit.created')?.payload?.no
  || (S.state?.pbc === item.value?.pbc ? S.state?.commits?.[0]?.no : '') || '');

const busy = ref(false);
const specDelivery = ref(null);
const specLoading = ref(false);
const specError = ref('');
const specReload = ref(0);

watch(
  [itemKey, () => !!item.value, () => S.tick, specReload],
  async ([key, hasItem], [previousKey], onCleanup) => {
    if (key !== previousKey || !hasItem) {
      specDelivery.value = null;
      specError.value = '';
    }
    specLoading.value = hasItem;
    if (!hasItem) return;
    const { id, pbc } = item.value;
    const controller = new AbortController();
    onCleanup(() => controller.abort());
    try {
      const result = await api.specDelivery(id, pbc, controller.signal);
      if (controller.signal.aborted) return;
      specDelivery.value = result;
      specError.value = '';
    } catch (e) {
      if (controller.signal.aborted) return;
      // 旧版 BFF 没有规格入口，工作项依然可以走原执行链。
      if (e.status === 404 && !specDelivery.value?.eligible) {
        specDelivery.value = { eligible: false };
        specError.value = '';
      } else {
        specError.value = e.message;
      }
    } finally {
      if (!controller.signal.aborted) specLoading.value = false;
    }
  },
  { immediate: true },
);

const approvedDesign = computed(() => (S.itemApprovedDesign?.pbc === S.pbcId && S.itemApprovedDesign.itemId === S.itemId
  ? S.itemApprovedDesign : null));
onUnmounted(() => { S.itemApprovedDesign = null; });

const specEligible = computed(() => specDelivery.value?.eligible === true);
const specCurrent = computed(() => specDelivery.value?.current);
const repairCode = computed(() => specDelivery.value?.repair);
const codeBase = computed(() => specDelivery.value?.base || {});
const patchReady = computed(() => {
  const state = specCurrent.value;
  const base = codeBase.value;
  return state?.stage === 'draft' && state.baseCommit === base.commit
    && state.codeChange?.code === base.code && state.codeChange?.draft === base.draft;
});
const canConfirmPatch = computed(() => !!repairCode.value?.current && canBuild.value && !!codeBase.value.manual
  && ['idea', 'blocked', 'failed'].includes(item.value?.run) && !patchReady.value);
const specLocked = computed(() => !!item.value?.tag || ['tagged', 'published'].includes(item.value?.run));
// AI Spec Kit 只读锁定态以服务端 guidance.specLocked 为权威，缺省时按运行态兜底：
// 一旦进入执行中、已完成待打 tag（waiting/verified）、已打 tag/已发布或历史只读，spec/澄清/plan 一律只读。
const aiSpecLocked = computed(() => {
  if (typeof guidance.value?.specLocked === 'boolean') return guidance.value.specLocked;
  return !!item.value?.tag || !!status.value?.readOnly
    || waitingForTag.value
    || ['running', 'waiting', 'verified', 'tagged', 'published'].includes(item.value?.run);
});
const specLockReason = computed(() => guidance.value?.specLockedReason
  || (item.value?.run === 'running'
    ? '该工作项正在执行交付流水线，执行期间 Spec 规格与方案已锁定，仅支持查看'
    : '该工作项已完成交付阶段，Spec 规格与方案已锁定只读，仅支持查看'));
const reviewLocked = computed(() => {
  if (typeof guidance.value?.reviewLocked === 'boolean') return guidance.value.reviewLocked;
  return !!item.value?.tag || !!status.value?.readOnly
    || ['running', 'tagged', 'published'].includes(item.value?.run);
});
const specFailed = computed(() => !!specCurrent.value && item.value?.run === 'failed');
const specRunReady = computed(() => !specLoading.value && !specError.value
  && (!repair.value?.patchRequired || (repairCode.value?.current && patchReady.value))
  && (!specCurrent.value || (!specFailed.value && !specLocked.value && specCurrent.value.stage === 'draft')));

async function updateSpecDelivery(body) {
  const { id, pbc } = item.value;
  const key = itemKey.value;
  busy.value = true;
  try {
    await api.updateSpecDelivery(id, body, pbc);
    const tick = S.tick;
    await refresh();
    if (key === itemKey.value && tick === S.tick) specReload.value++;
  } catch (e) {
    if ((e.httpStatus ?? e.status) === 409 && key === itemKey.value) specReload.value++;
    throw e;
  } finally {
    busy.value = false;
  }
}

function openCode() {
  const unit = deliveryUnit.value;
  if (!unit) return;
  S.projId = unit.proj;
  S.pbcId = unit.id;
  S.bpTab = 'code';
  S.view = 'build';
}

async function confirmPatch() {
  const { commit, code, draft } = codeBase.value;
  try {
    await updateSpecDelivery({ action: 'patch', revision: specCurrent.value?.revision ?? 0, base: { commit, code, draft } });
    toast('已确认修复补丁 ' + draft, 'ok');
  } catch (e) {
    toast(e.message, 'err');
  }
}

// 入口准入的结论挂在工作项上（admit 字段，来自 item.admitted / item.admit.rejected）。
const admit = computed(() => (item.value && item.value.admit) || null);
const rejectLines = computed(() => {
  if (!repair.value) return admit.value?.reasons || [];
  return (repairInputs.value?.reasons || []).map((r) => `${r.n}：${r.missing}；找 ${r.ask}；${r.fix}`);
});
const needsInputs = computed(() => (repair.value ? rejectLines.value.length > 0 : admit.value?.st === 'rejected'));
const specInputsEditable = computed(() => !!specCurrent.value && !specLocked.value && !specFailed.value
  && ['draft', 'clarification', 'review', 'returned'].includes(specCurrent.value.stage));
const canEditInputs = computed(() => canBacklog.value && !aiSpecLocked.value
  && (!specCurrent.value || (canEditSpec.value && specInputsEditable.value)));
const checkPassed = computed(() => repair.value && S.state?.pbc === item.value?.pbc
  && S.state.checks?.some((check) => check.id === repair.value.check && check.st === 'pass'));
const canStart = computed(() => canBuild.value && specRunReady.value && (!repair.value || (repairInputs.value && !needsInputs.value && !checkPassed.value)));
const cannotStartReason = computed(() => {
  if (canStart.value) return '';
  if (!canBuild.value) return '当前工作台角色无权发起交付执行，请切换具备构建权限的角色。';
  if (specLoading.value) return '规格交付状态正在加载，请稍候…';
  if (specError.value) return '规格交付状态读取失败，请先点击下方「重试」。';
  if (repair.value?.patchRequired && !(repairCode.value?.current && patchReady.value)) {
    return '需先由 DA 保存代码草稿并确认修复补丁后才可发起修复。';
  }
  if (repair.value && checkPassed.value) return '对应验收项已通过，无需重复发起修复。';
  if (repair.value && needsInputs.value) return '请先补齐缺失的准入输入后再发起。';
  if (specCurrent.value && specFailed.value) return '当前规格交付已失败，请在下方规格交付面板处理或重开后再发起。';
  if (specCurrent.value && specLocked.value) return '该工作项已固化版本，如需变更请新建工作项。';
  if (specCurrent.value && specCurrent.value.stage !== 'draft') {
    return '当前结构化规格尚未处于可启动阶段，请在下方规格交付面板完成确认。';
  }
  return '当前暂不满足发起执行条件，请检查准入与规格状态。';
});
const waivers = computed(() => (admit.value && admit.value.waivers) || []);
const isItemUnstarted = computed(() => ['', 'idea', 'draft'].includes(item.value?.run || ''));
const canManualReview = computed(() => !isItemUnstarted.value);
const hasSpecDoc = computed(() => Boolean(latestAISpec.value || specCurrent.value?.docs?.spec));
const hasPlanDoc = computed(() => Boolean(latestAIPlan.value || specCurrent.value?.docs?.plan));
const aiPlanStale = computed(() => !aiSpecLocked.value && Boolean(guidance.value?.aiPlanStale || isAIPlanStaleFromNotes(notes.value)));

// 补输入的表单：只补三项硬项（验收口径 / 数据范围 / 责任人）。
const fixing = ref(false);
const fix = ref({ accept: '', data: '', acceptBy: '', complyBy: '' });
let originalFix = {};
const admitInputs = computed(() => {
  if (repairInputs.value) return repairInputs.value;
  if (guidance.value?.currentInputs) return guidance.value.currentInputs;
  const inputs = {};
  for (const { type, payload } of facts.value) {
    if (!['item.created', 'item.updated', 'item.admit.inputs'].includes(type) || payload?.id !== item.value?.id) continue;
    for (const key of ['accept', 'data', 'acceptBy', 'complyBy']) {
      if (payload[key]?.length) inputs[key] = payload[key];
    }
  }
  return inputs;
});
const inputSummaryLimited = computed(() => !repairInputs.value && !guidance.value?.currentInputs
  && (admitInputs.value.accept?.length === 20 || admitInputs.value.data?.length === 20));
const displayRejectLines = computed(() => {
  if (rejectLines.value.length) return rejectLines.value;
  return pendingDecision.value?.kind === 'admit' ? (pendingDecision.value.reasons || []) : [];
});
const suggestedData = computed(() => guidance.value?.suggestions?.data || []);
const selectedDataSet = computed(() => new Set(splitAdmitDataTokens(fix.value.data)));

// Prepare 阶段与「谁做的/模型/输入版本」都直接读后端结论（Gitee #IL2RJC）：
// 页面不再自己拼五步列表，也不再猜某一步用了哪个模型；后端没记的，displayUnknown 如实展示「判不了」。
const prepareStage = computed(() => pipelineStages.value.find((st) => st.key === 'prepare') || null);
const stageRecords = computed(() => guidance.value?.stageRecords || []);
const stageRecordOf = (key) => stageRecords.value.find((r) => r.key === key) || null;
const prepareAdmitHalf = computed(() => guidance.value?.prepareAdmit || null);
const prepareSpecHalf = computed(() => guidance.value?.prepareSpec || null);

// Prepare 准入 5 项核查表：优先尊重后端 guidance.admitChecks 真实 verdict（data 为 unknown 时如实展示待核验/判不了，不伪造绿勾）。
const admitChecklist = computed(() => deriveAdmitChecklist({
  admitChecks: guidance.value?.admitChecks || [],
  missingKeys: guidance.value?.suggestions?.missingKeys || [],
  displayRejectLines: displayRejectLines.value,
  inputs: admitInputs.value || {},
  admitted: admit.value?.st === 'admitted' || prepareStage.value?.status === 'done',
  waivers: waivers.value,
  subTasksCount: subTasks.value.length,
  backlogDoc: (guidance.value?.docs || []).find((d) => d.key === 'backlog') || null,
}));

const step0NextAction = computed(() => deriveStep0NextAction({
  aiSpecLocked: aiSpecLocked.value,
  needsInputs: needsInputs.value,
  guidancePendingAdmit: guidancePendingAdmit.value,
  admitted: admit.value?.st === 'admitted' || prepareStage.value?.status === 'done',
  pendingDecisionKind: pendingDecision.value?.kind || '',
  hasSpec: hasSpecDoc.value,
  hasPlan: hasPlanDoc.value,
  aiPlanStale: aiPlanStale.value,
}));

// 紧凑架构栈标签：把原来的多行大提示框压缩为带 title 悬浮详情的 1 枚胶囊。
const stackChipLabel = computed(() => {
  const sn = guidance.value?.stackNotice;
  if (!sn?.message) return '';
  const names = (sn.declared || []).join(' + ');
  if (sn.mismatch) return names ? `${names} · 沙箱差异` : '架构栈差异';
  return names ? `${names} 就绪` : '架构栈就绪';
});

// 阶段 Tab 导航（五步：Prepare / Clarify / Plan / Build / Verify）。
//
// 名字与顺序唯一来源是后端 domain.ItemStages（Gitee #IL2RJC），经 guidance.pipeline
// 下发；这里的兜底只在首次投影尚未返回时占位，键与后端口径一致，不再维护第二套六步定义。
const fallbackPipeline = [
  { key: 'prepare', index: 1, name: 'Prepare', label: '准备与规格', status: 'pending', summary: '待预检' },
  { key: 'clarify', index: 2, name: 'Clarify', label: '业务澄清', status: 'pending', summary: '按需触发' },
  { key: 'plan', index: 3, name: 'Plan', label: '方案与任务', status: 'pending', summary: '待方案' },
  { key: 'build', index: 4, name: 'Build', label: '实现与评审', status: 'pending', summary: '待执行' },
  { key: 'verify', index: 5, name: 'Verify', label: '验收与打 tag', status: 'pending', summary: '交付闸' },
];
const pipelineStages = computed(() => {
  const base = guidance.value?.pipeline?.length ? guidance.value.pipeline : fallbackPipeline;
  if (!aiPlanStale.value) return base;
  return base.map((st) => (st.key === 'plan'
    ? { ...st, status: 'waiting', summary: '澄清已更新 · 建议重出方案' }
    : st));
});

const reviewVerdict = computed(() => guidance.value?.reviewVerdict || '');
const reviewSummary = computed(() => guidance.value?.reviewSummary || '');
const reviewStale = computed(() => !!guidance.value?.reviewStale);
const reviewBusy = ref(false);
const reviewRunning = computed(() => !!(scopedDetail.value?.reviewRunning || guidance.value?.reviewRunning));
const reviewStage = computed(() => scopedDetail.value?.reviewStage || guidance.value?.reviewStage || '');
const reviewStep = computed(() => (item.value?.steps || []).find((st) => st.k === 'review') || null);
const buildStep = computed(() => (item.value?.steps || []).find((st) => st.k === 'build') || null);
const reviewStepDoing = computed(() => reviewRunning.value || reviewBusy.value || reviewStep.value?.st === 'doing');
const reviewBlockedBeforeBuild = computed(() => (
  !reworkRunning.value
  && !reviewStepDoing.value
  && (reviewStep.value?.st === 'blocked' || reviewStep.value?.st === 'warn')
  && buildStep.value?.st === 'todo'
));
const isItemRunning = computed(() => item.value?.run === 'running' || item.value?.st === 'running');
// 仅在真正处于 AI 代码评审阶段展示评审加载卡，避免步骤 1~4 运行时错显「正在执行 AI 代码评审」（#IL29HO）。
const showReviewLoadingCard = computed(() => reviewStepDoing.value || (isItemRunning.value && reviewStep.value?.st === 'doing'));
const runningStepProgress = computed(() => (
  !showReviewLoadingCard.value && !reworkRunning.value && step4NextAction.value?.kind !== 'building_after_review'
    ? deriveRunningStepProgress(item.value, status.value)
    : null
));
const reworkCount = computed(() => guidance.value?.reworkCount || 0);
const reworkReason = computed(() => guidance.value?.reworkReason || '');
const reworkRunning = computed(() => !!guidance.value?.reworkRunning);
const reworkStage = computed(() => guidance.value?.reworkStage || '');
const reworkLogs = computed(() => notes.value
  .filter((n) => ['auto_rework_triggered', 'review_rework', 'ai_rework_progress', 'ai_rework_patched', 'ai_rework_passed', 'ai_rework_error', 'ai_rework_limit'].includes(n.action))
  .slice(-6));
const latestAutoReworkTrigger = computed(() => {
  for (let i = notes.value.length - 1; i >= 0; i--) {
    const act = notes.value[i]?.action;
    if (act === 'ai_rework_passed' || act === 'ai_rework_limit' || act === 'ai_rework_error') return null;
    if (act === 'auto_rework_triggered') return notes.value[i];
  }
  return null;
});
const autoReworkRound = computed(() => {
  const fromStage = String(reworkStage.value || '').match(/第\s*(\d+)\s*\/\s*3\s*轮/);
  if (fromStage) return Math.min(3, Math.max(1, Number(fromStage[1])));
  const fromNote = String(latestAutoReworkTrigger.value?.text || '').match(/第\s*(\d+)\s*\/\s*3\s*轮/);
  if (fromNote) return Math.min(3, Math.max(1, Number(fromNote[1])));
  return Math.min(3, Math.max(1, reworkCount.value || 1));
});
const unattendedReworkActive = computed(() => (
  (reworkRunning.value && (String(reworkStage.value || '').includes('无人干预') || Boolean(latestAutoReworkTrigger.value)))
  || (!reworkRunning.value && Boolean(latestAutoReworkTrigger.value) && (item.value?.run === 'blocked' || item.value?.run === 'running'))
));
const reviewNeedsRework = computed(() => (
  !reworkRunning.value
  && !reviewStepDoing.value
  && (waitingForTag.value || item.value?.run === 'verified')
  && reviewVerdict.value === 'changes_requested'
  && !reviewStale.value
));
const reworkNote = ref('');

let reworkPollTimer = null;
watch(reworkRunning, (running) => {
  if (reworkPollTimer) {
    clearInterval(reworkPollTimer);
    reworkPollTimer = null;
  }
  if (running) {
    reworkPollTimer = setInterval(() => {
      if (!busy.value && !aiBusy.value) refresh();
    }, 3000);
  }
}, { immediate: true });

let reviewPollTimer = null;
watch(reviewRunning, (running) => {
  if (reviewPollTimer) {
    clearInterval(reviewPollTimer);
    reviewPollTimer = null;
  }
  if (running) {
    reviewPollTimer = setInterval(() => {
      if (!busy.value) refresh();
    }, 2500);
  }
}, { immediate: true });

onUnmounted(() => {
  if (reworkPollTimer) {
    clearInterval(reworkPollTimer);
    reworkPollTimer = null;
  }
  if (reviewPollTimer) {
    clearInterval(reviewPollTimer);
    reviewPollTimer = null;
  }
});

function stageArtifactTag(stageKey) {
  switch (stageKey) {
    case 'prepare':
      if (needsInputs.value || guidancePendingAdmit.value) return { text: '待补', cls: 't-warn' };
      return null;
    case 'clarify':
      if (pendingDecision.value?.kind === 'ai_clarify' || pendingDecision.value?.kind === 'clarification') {
        const cnt = pendingDecision.value.questions?.length || 0;
        return { text: cnt ? `${cnt} 题待答` : '待澄清', cls: 't-warn' };
      }
      if (clarifyAnswers.value.length) {
        const hasManual = clarifyAnswers.value.some((n) => n.action === 'clarify_answer');
        const hasAuto = clarifyAnswers.value.some((n) => n.action === 'clarify_auto_resolved');
        if (hasManual) return { text: `已答 ${clarifyAnswers.value.length}`, cls: 't-ok' };
        if (hasAuto) return { text: '直通决议', cls: 't-info' };
        return { text: '核查通过', cls: 't-ok' };
      }
      if (stageEvidence.value?.clarify) return { text: '准入留痕', cls: 't-gray' };
      return null;
    case 'plan':
      if (aiPlanStale.value) return { text: '待重生成', cls: 't-warn' };
      if (latestAIPlan.value || specCurrent.value?.docs?.plan) return { text: 'plan.md', cls: 't-ok' };
      if (subTasks.value.length) return { text: `${subTasks.value.length} 任务`, cls: 't-gray' };
      if (stageEvidence.value?.plan) return { text: '基线方案', cls: 't-gray' };
      return null;
    case 'build':
      if (reworkRunning.value) return { text: 'AI 整改中', cls: 't-info' };
      if (reviewStepDoing.value) return { text: 'AI 评审中', cls: 't-info' };
      if (reviewBlockedBeforeBuild.value) return { text: '评审拦截构建', cls: 't-err' };
      if (reviewNeedsRework.value) return { text: '需修改', cls: 't-err' };
      if (pendingDecision.value?.kind === 'rework_pending') return { text: reworkCount.value > 0 ? `第${reworkCount.value}轮整改` : '评审拦截', cls: 't-warn' };
      if (pendingDecision.value?.kind === 'review_recheck') return { text: '待复审', cls: 't-warn' };
      if (latestAIReview.value && reviewVerdict.value === 'pass' && !reviewStale.value) return { text: '评审通过', cls: 't-ok' };
      if (latestAIReview.value) return { text: 'review.md', cls: 't-gray' };
      if (testResult.value) return { text: `${testResult.value.pass}/${testResult.value.total}`, cls: testResult.value.pass === testResult.value.total ? 't-ok' : 't-err' };
      return null;
    case 'verify':
      if (item.value?.tag) return { text: item.value.tag, cls: 't-ok' };
      if (reworkRunning.value || reviewNeedsRework.value || ['rework_pending', 'review_recheck', 'rework_running'].includes(pendingDecision.value?.kind)) {
        return { text: '待评审放行', cls: 't-gray' };
      }
      if (waitingForTag.value) return { text: '待打 tag', cls: 't-warn' };
      return null;
    default:
      return null;
  }
}

const activeStep = ref('build');
let userPickedStepForKey = '';

function resolveDefaultStep() {
  return computeDefaultStep({
    item: item.value,
    pendingDecisionKind: pendingDecision.value?.kind || '',
    needsInputs: needsInputs.value,
    guidancePendingAdmit: guidancePendingAdmit.value,
    reworkRunning: reworkRunning.value,
    reviewStepDoing: reviewStepDoing.value,
    reviewNeedsRework: reviewNeedsRework.value,
    reviewBlockedBeforeBuild: reviewBlockedBeforeBuild.value,
    waitingForTag: waitingForTag.value,
    latestAISpec: hasSpecDoc.value,
    latestAIPlan: hasPlanDoc.value,
    aiPlanStale: aiPlanStale.value,
  });
}

function releaseAutoStep() {
  userPickedStepForKey = '';
  activeStep.value = resolveDefaultStep();
}

watch(
  [
    itemKey,
    () => scopedDetail.value?.item?.id,
    () => pendingDecision.value?.kind,
    needsInputs,
    waitingForTag,
    () => item.value?.run,
    reworkRunning,
    reviewStepDoing,
    aiPlanStale,
  ],
  (
    [key, , pdKind, , waitTag, runVal, rwRun, revDoing],
    [prevKey, , prevPdKind, , prevWaitTag, prevRunVal],
  ) => {
    if (key !== prevKey) {
      userPickedStepForKey = '';
    } else {
      // 关键生命周期跃迁时自动释放手动锁定，避免用户停在旧阶段断档（#IL29HO）：
      // 1) 机器步骤全部跑完进入 waitingForTag（且无评审阻塞/整改）；
      // 2) 从未运行态启动进入 running；
      // 3) 从 running 落入 waiting/verified/tagged 或评审拦截阻塞态。
      const enteredReadyForTag = !prevWaitTag && waitTag && !reviewNeedsRework.value && !rwRun && !revDoing && pdKind !== 'review_recheck';
      const startedRunning = prevRunVal && prevRunVal !== 'running' && runVal === 'running';
      const finishedRunning = prevRunVal === 'running' && ['waiting', 'verified', 'tagged', 'published', 'blocked', 'failed'].includes(runVal);
      const enteredReviewBlock = prevPdKind !== pdKind && ['review_rework', 'rework_pending', 'review_recheck'].includes(pdKind);
      if (enteredReadyForTag || startedRunning || finishedRunning || enteredReviewBlock) {
        userPickedStepForKey = '';
      }
    }
    if (userPickedStepForKey !== key) {
      activeStep.value = resolveDefaultStep();
    }
  },
  { immediate: true },
);

function selectStep(stepKey) {
  userPickedStepForKey = itemKey.value;
  activeStep.value = stepKey;
}

const readOnlyReturnAction = computed(() => deriveReadOnlyReturnAction({
  item: item.value,
  waitingForTag: waitingForTag.value,
  reworkRunning: reworkRunning.value,
  reviewStepDoing: reviewStepDoing.value,
  reviewNeedsRework: reviewNeedsRework.value,
  reviewBlockedBeforeBuild: reviewBlockedBeforeBuild.value,
  pendingDecisionKind: pendingDecision.value?.kind || '',
  hasProject: Boolean(deliveryUnit.value?.proj || S.projId),
  hasUnit: Boolean(deliveryUnit.value),
}));

function onReadOnlyReturn() {
  const act = readOnlyReturnAction.value?.action;
  if (act === 'step4') {
    selectStep('build');
  } else if (act === 'step5') {
    selectStep('verify');
  } else if (act === 'orch') {
    openReleaseOrch();
  } else if (act === 'verify') {
    openVerification();
  }
}

function fillFixFromProjection(useSuggestions = false) {
  const inputs = admitInputs.value || {};
  const sug = guidance.value?.suggestions || {};
  const curData = inputs.data || [];
  const nextData = curData.length ? curData : (useSuggestions && sug.data?.length ? sug.data : []);
  fix.value = {
    accept: (inputs.accept || []).join('\n'),
    data: nextData.join(', '),
    acceptBy: inputs.acceptBy || (useSuggestions ? (sug.acceptBy || '') : ''),
    complyBy: inputs.complyBy || (useSuggestions ? (sug.complyBy || '') : ''),
  };
  originalFix = {
    accept: (inputs.accept || []).join('\n'),
    data: curData.join(', '),
    acceptBy: inputs.acceptBy || '',
    complyBy: inputs.complyBy || '',
  };
}

function toggleSuggestedData(token) {
  const list = splitAdmitDataTokens(fix.value.data);
  const idx = list.indexOf(token);
  if (idx >= 0) list.splice(idx, 1);
  else list.push(token);
  fix.value.data = list.join(', ');
}

let autoOpenedItemKey = '';
watch([itemKey, specInputsEditable], ([key, editable], [previousKey]) => {
  if (key !== previousKey) {
    fixing.value = false;
    autoOpenedItemKey = '';
  } else if (!editable && !needsInputs.value && !guidancePendingAdmit.value) {
    fixing.value = false;
  }
});
watch([itemKey, guidancePendingAdmit, needsInputs, canEditInputs], ([key, pendingAdmit, needs, editable]) => {
  if (!editable || (!pendingAdmit && !needs)) return;
  if (autoOpenedItemKey === key) return;
  autoOpenedItemKey = key;
  fillFixFromProjection(true);
  fixing.value = true;
});

function toggleFix() {
  if (!fixing.value) {
    fillFixFromProjection(guidancePendingAdmit.value || needsInputs.value);
  }
  fixing.value = !fixing.value;
}

async function run() {
  if (busy.value || !canStart.value) return;
  const { id, pbc } = item.value;
  const key = itemKey.value;
  busy.value = true;
  try {
    const j = await api.runItem(id, pbc);
    toast(id + ' 已发起（实例 ' + j.instance + '）', 'ok');
    if (key === itemKey.value) {
      fixing.value = false;
      selectStep('build');
    }
  } catch (e) {
    toast(e.message, 'err');
    // 被准入挡下时，直接切到 STEP 1（Prepare）并把补录表单摊出来。
    if (key === itemKey.value && e.status === 400 && /准入/.test(e.message) && !/待确认项/.test(e.message)) {
      selectStep('prepare');
      if (!fixing.value) toggleFix();
    }
  }
  busy.value = false;
  await refresh();
}

async function submitFix(goSpecify = false) {
  if (busy.value || !canEditInputs.value) return;
  const body = {
    accept: fix.value.accept === originalFix.accept ? [] : fix.value.accept.split('\n').map((s) => s.trim()).filter(Boolean),
    data: fix.value.data === originalFix.data ? [] : splitAdmitDataTokens(fix.value.data),
    acceptBy: fix.value.acceptBy === originalFix.acceptBy ? '' : fix.value.acceptBy.trim(),
    complyBy: fix.value.complyBy === originalFix.complyBy ? '' : fix.value.complyBy.trim(),
  };
  if (!body.accept.length && !body.data.length && !body.acceptBy && !body.complyBy) {
    if (goSpecify && !needsInputs.value && !guidancePendingAdmit.value) {
      fixing.value = false;
      selectStep('prepare');
      return;
    }
    toast('至少补一项再提交', 'err');
    return;
  }
  const { id, pbc } = item.value;
  const key = itemKey.value;
  let saved = false;
  busy.value = true;
  try {
    await api.admitInputs(id, body, pbc);
    saved = true;
    toast(goSpecify ? '准入输入已保存，正在前往 STEP 1 生成 Spec' : '准入输入已保存', 'ok');
    if (key === itemKey.value) fixing.value = false;
  } catch (e) {
    toast(e.message, 'err');
  }
  busy.value = false;
  await refresh();
  if (saved && key === itemKey.value) {
    if (goSpecify) {
      selectStep('prepare');
    } else if (!needsInputs.value && !guidancePendingAdmit.value) {
      releaseAutoStep();
    }
  }
}

async function confirmAdmitAndRun(fromQuick = false) {
  if (busy.value || !canStart.value || !canEditInputs.value) return;
  if (fromQuick && !fixing.value) fillFixFromProjection(true);
  const accept = fix.value.accept.split('\n').map((s) => s.trim()).filter(Boolean);
  const data = splitAdmitDataTokens(fix.value.data);
  const acceptBy = fix.value.acceptBy.trim();
  const complyBy = fix.value.complyBy.trim();
  const { id, pbc } = item.value;
  const key = itemKey.value;
  busy.value = true;
  try {
    const j = await api.itemAssist(id, {
      action: 'admit_and_run',
      accept,
      data,
      acceptBy,
      complyBy,
      text: fromQuick ? '按建议值确认准入并立即发起执行' : '确认准入信息并立即发起执行',
    }, pbc);
    toast(id + ' 已确认准入并发起执行（实例 ' + j.instance + '）', 'ok');
    if (key === itemKey.value) {
      fixing.value = false;
      selectStep('build');
    }
  } catch (e) {
    toast(e.message, 'err');
    if (key === itemKey.value) {
      selectStep('prepare');
      if (!fixing.value) {
        fillFixFromProjection(true);
        fixing.value = true;
      }
    }
  }
  busy.value = false;
  await refresh();
}

function scrollToSpec() {
  specSectionEl.value?.scrollIntoView({ behavior: 'smooth', block: 'start' });
}

function openDoc(doc) {
  if (!doc) return;
  const unit = deliveryUnit.value;
  if (unit) {
    S.projId = unit.proj;
    S.pbcId = unit.id;
  }
  if (doc.key === 'brd') {
    S.view = 'brd';
    return;
  }
  if (['ad', 'prd', 'at'].includes(doc.key)) {
    S.editArt = doc.key;
    S.planTab = 'edit';
    S.view = 'plan';
    return;
  }
  if (doc.key === 'backlog') {
    S.bpTab = 'backlog';
    S.view = 'build';
  }
}

async function copyMarkdown(text, label = 'Markdown') {
  if (!text) return;
  try {
    await navigator.clipboard.writeText(text);
    toast(`已复制 ${label}`, 'ok');
  } catch {
    toast('复制失败，请手动选中复制', 'warn');
  }
}

async function runAISpecify() {
  if (aiBusy.value || !canBacklog.value || aiSpecLocked.value || !item.value) return;
  aiBusy.value = true;
  aiActionType.value = 'specify';
  const { id, pbc } = item.value;
  const key = itemKey.value;
  let qCount = 0;
  let ok = false;
  try {
    const res = await api.itemAssist(id, { action: 'ai_specify' }, pbc);
    ok = true;
    qCount = res?.questions?.length || 0;
    toast(`AI（${res.model}）已生成 spec.md${qCount ? `，并提出 ${qCount} 个待澄清问题` : ''}`, 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = false;
    aiActionType.value = '';
  }
  if (ok && key === itemKey.value) {
    // 若 AI 提出了待澄清问题，释放锁定以自动跟随进入 STEP 2 澄清；否则停留在 STEP 1 方便审阅 spec.md。
    if (qCount > 0) {
      releaseAutoStep();
    } else {
      selectStep('prepare');
    }
  }
}

async function submitClarifyAnswer(autoPlan = true) {
  const answer = clarifyReply.value.trim();
  if (!answer || aiBusy.value || !canBacklog.value || aiSpecLocked.value || !item.value) return;
  aiBusy.value = true;
  aiActionType.value = 'clarify';
  const { id, pbc } = item.value;
  const key = itemKey.value;
  let planGenerated = false;
  let ok = false;
  try {
    const res = await api.itemAssist(id, {
      action: 'clarify_answer',
      text: answer,
      autoPlan,
    }, pbc);
    ok = true;
    planGenerated = Boolean(res?.planGenerated);
    clarifyReply.value = '';
    if (planGenerated) {
      toast('澄清决定已落账，AI 已生成方案与任务（plan.md）', 'ok');
    } else {
      toast('澄清决定已落账，可继续点击「AI 生成方案与任务」推进', 'ok');
    }
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = false;
    aiActionType.value = '';
  }
  if (ok && key === itemKey.value) {
    // 澄清落账后释放阶段锁定，顺畅推进到 STEP 3（plan_ready / plan_stale / plan）。
    releaseAutoStep();
  }
}

async function runAIPlan() {
  if (aiBusy.value || !canBacklog.value || aiSpecLocked.value || !item.value) return;
  aiBusy.value = true;
  aiActionType.value = 'plan';
  const { id, pbc } = item.value;
  const key = itemKey.value;
  let ok = false;
  try {
    await api.itemAssist(id, { action: 'ai_plan' }, pbc);
    ok = true;
    toast('AI 已结合澄清与 AD 架构生成 plan.md 与任务清单', 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = false;
    aiActionType.value = '';
  }
  if (ok && key === itemKey.value) {
    selectStep('plan');
  }
}

// 单步重跑（Gitee #IL2RJC）：每步只调后端一条接口，前端不复制「能不能跑」的判据。
// 前置不齐时后端回 4xx 并逐条点名缺什么，这里原样转述，不把它改写成一句笼统的失败。
const stageRerunBusy = ref('');
const stageRerunNote = ref('');
async function rerunStage(stage) {
  if (!item.value || aiBusy.value || busy.value || stageRerunBusy.value) return;
  if (!canBacklog.value) {
    toast('重跑阶段需要工作台会话', 'warn');
    return;
  }
  stageRerunBusy.value = stage;
  stageRerunNote.value = '';
  const { id, pbc } = item.value;
  const key = itemKey.value;
  try {
    await api.rerunItemStage(id, stage, pbc);
    toast(`${stageLabelOf(stage)} 已重跑，页面已刷新`, 'ok');
    await refresh();
  } catch (e) {
    // 后端说的是「缺什么」，页面照着说；不吞成「操作失败」。
    stageRerunNote.value = e.message;
    toast(e.message, 'err');
  } finally {
    stageRerunBusy.value = '';
    if (key !== itemKey.value) stageRerunNote.value = '';
  }
}
function stageLabelOf(stage) {
  const st = pipelineStages.value.find((x) => x.key === stage);
  return st ? `STEP ${st.index} · ${st.label}` : stage;
}

async function runAIReview() {
  if (aiBusy.value || reviewBusy.value || reviewRunning.value || !canBacklog.value || reviewLocked.value || !canManualReview.value || !item.value) return;
  aiBusy.value = true;
  aiActionType.value = 'review';
  reviewBusy.value = true;
  const { id, pbc } = item.value;
  const key = itemKey.value;
  if (key === itemKey.value) selectStep('build');
  try {
    await api.itemAssist(id, { action: 'ai_review' }, pbc);
    if (key === itemKey.value) selectStep('build');
    toast('AI 已完成 Spec Kit 代码评审（review.md）', 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    reviewBusy.value = false;
    aiBusy.value = false;
    aiActionType.value = '';
  }
}

async function startAIRework() {
  if (aiBusy.value || busy.value || reworkRunning.value || !canBacklog.value || !canBuild.value || reviewLocked.value || !item.value) return;
  aiBusy.value = true;
  aiActionType.value = 'rework';
  const { id, pbc } = item.value;
  const key = itemKey.value;
  try {
    await api.itemAssist(
      id,
      { action: 'ai_rework', text: reworkNote.value.trim() },
      pbc,
    );
    reworkNote.value = '';
    if (key === itemKey.value) selectStep('build');
    toast('已交回 AI 研发自动改代码、编译测试并自动复审（直到评审通过）', 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = false;
    aiActionType.value = '';
  }
}

async function handBackForRework(autoRun = false) {
  if (aiBusy.value || busy.value || !canBacklog.value || reviewLocked.value || !item.value) return;
  if (autoRun && !canBuild.value) {
    toast('当前角色无权发起交付重跑，将仅交回研发整改', 'warn');
    autoRun = false;
  }
  aiBusy.value = true;
  aiActionType.value = 'rework';
  const { id, pbc } = item.value;
  const key = itemKey.value;
  try {
    const res = await api.itemAssist(
      id,
      { action: 'review_rework', text: reworkNote.value.trim(), autoRun },
      pbc,
    );
    reworkNote.value = '';
    if (key === itemKey.value) selectStep('build');
    if (autoRun) {
      toast('已交回研发整改并启动新一轮交付执行，完成后请复审', 'ok');
    } else {
      const round = res?.reworkRound || (reworkCount.value + 1);
      toast(`已交回研发整改（第 ${round} 轮），请修改源码后重新发起交付`, 'ok');
    }
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = false;
    aiActionType.value = '';
  }
}

function onDrawerClarifySubmitted(res) {
  if (res?.planGenerated) {
    releaseAutoStep();
  }
}

async function onAssistUpdated() {
  await refresh();
}

function openVerification() {
  const unit = deliveryUnit.value;
  if (!unit) return;
  S.projId = unit.proj;
  S.pbcId = unit.id;
  S.retestCheck = repair.value ? { pbc: unit.id, id: repair.value.check } : null;
  S.view = 'verify';
}

function openReleaseOrch() {
  const unit = deliveryUnit.value;
  const projId = unit?.proj || S.projId;
  if (!projId) return;
  S.projId = projId;
  const proj = S.projects.find((p) => p.id === projId);
  if (proj) S.wsId = proj.ws || '';
  if (unit) S.pbcId = unit.id;
  S.view = 'orch';
}

function openProjectsPool() {
  S.view = 'projects';
}

const step5Gate = computed(() => deriveStep5Gate({
  item: item.value,
  waitingForTag: waitingForTag.value,
  reviewNeedsRework: reviewNeedsRework.value,
  reviewBlockedBeforeBuild: reviewBlockedBeforeBuild.value,
  reworkRunning: reworkRunning.value,
  reviewStepDoing: reviewStepDoing.value,
  pendingDecisionKind: pendingDecision.value?.kind || '',
  needsInputs: needsInputs.value,
  guidancePendingAdmit: guidancePendingAdmit.value,
  hasSpec: hasSpecDoc.value,
  hasPlan: hasPlanDoc.value,
  aiPlanStale: aiPlanStale.value,
  hasUnit: Boolean(deliveryUnit.value),
  hasProject: Boolean(deliveryUnit.value?.proj || S.projId),
}));

function step5BtnClasses(tone) {
  if (tone === 'primary') return ['primary', 'step5-cta-primary'];
  if (tone === 'secondary') return ['step5-cta-secondary'];
  return ['step5-aux-btn'];
}

// STEP 4 代码评审通过/完成后的全态下一步引导（#IL29EY / #IL29HO）：
// 与现有 changes_requested / rework_pending / review_recheck 等整改卡片严格互斥。
const step4NextAction = computed(() => deriveStep4NextAction({
  item: item.value,
  waitingForTag: waitingForTag.value,
  reviewVerdict: reviewVerdict.value,
  reviewStale: reviewStale.value,
  reviewRunning: reviewStepDoing.value,
  reworkRunning: reworkRunning.value,
  pendingDecisionKind: pendingDecision.value?.kind || '',
  latestCommitNo: latestCommitNo.value,
  hasUnit: Boolean(deliveryUnit.value),
  hasProject: Boolean(deliveryUnit.value?.proj || S.projId),
  canAIRework: Boolean(guidance.value?.modelConfigured && canBacklog.value && canBuild.value && !reviewLocked.value),
  canHandBackRework: Boolean(canBacklog.value && !reviewLocked.value),
}));

// review.md 报告底部紧凑呼应操作条：同时覆盖通过/待复核态与整改/待复审态，避免长报告读完后失去操作入口（#IL29HO）。
const step4FooterState = computed(() => {
  const nextActions = step4NextAction.value?.actions || [];
  const hasProminent = nextActions.some((a) => a.tone === 'primary' || a.tone === 'secondary');
  if (hasProminent) {
    return {
      tone: step4NextAction.value.tone || 'ok',
      label: step4NextAction.value.footerLabel || '已完成评审阅读 · 下一步',
      actions: nextActions.filter((a) => a.tone === 'primary' || a.tone === 'secondary' || a.key === 'projects'),
    };
  }
  const canAIReworkNow = Boolean(guidance.value?.modelConfigured && canBacklog.value && canBuild.value && !reviewLocked.value);
  if (reviewNeedsRework.value) {
    const actions = [];
    if (canAIReworkNow) {
      actions.push({ key: 'ai_rework', label: '交回 AI 研发自动整改并复审', tone: 'primary' });
    }
    if (canBacklog.value && !reviewLocked.value) {
      actions.push({ key: 'hand_back_rework', label: '仅打回待人工修改', tone: canAIReworkNow ? 'secondary' : 'primary' });
    }
    actions.push({ key: 'open_code', label: '查看源码', tone: (!canAIReworkNow && !(canBacklog.value && !reviewLocked.value)) ? 'primary' : 'aux' });
    return { tone: 'err', label: '评审结论需修改 · 下一步', actions };
  }
  if (pendingDecision.value?.kind === 'rework_pending') {
    const actions = [];
    if (canAIReworkNow) {
      actions.push({ key: 'ai_rework', label: '立即让 AI 研发自动整改并复审', tone: 'primary' });
    }
    if (canStart.value) {
      actions.push({ key: 'run', label: '手动重跑交付', tone: canAIReworkNow ? 'secondary' : 'primary' });
    }
    actions.push({ key: 'open_code', label: '去源码页人工修改', tone: (!canAIReworkNow && !canStart.value) ? 'primary' : 'aux' });
    return { tone: 'warn', label: '待整改修复 · 下一步', actions };
  }
  if (pendingDecision.value?.kind === 'review_recheck') {
    const actions = [];
    const canRecheck = Boolean(!reviewLocked.value && guidance.value?.modelConfigured && canBacklog.value);
    if (canRecheck) {
      actions.push({ key: 'ai_review', label: '立即 AI 代码复审', tone: 'primary' });
    }
    actions.push({ key: 'step5', label: '前往 STEP 5 验收打 tag →', tone: canRecheck ? 'secondary' : 'primary' });
    return { tone: 'warn', label: '整改交付已完成 · 下一步', actions };
  }
  return null;
});
const step4FooterActions = computed(() => step4FooterState.value?.actions || []);

// STEP 4 链路上方状态说明：已完成/已固化 tag 用正向绿色，仅受阻/失败态使用错误红，消除红字误以为报错的歧义（#IL29EY）。
const step4StatusNote = computed(() => {
  const reason = status.value?.reason;
  if (!reason) return null;
  if (status.value?.phase === 'done') {
    if (item.value?.run === 'tagged') {
      return {
        tone: 'ok',
        text: item.value?.tag
          ? `✓ 已固化在 ${item.value.tag}，可前往项目发布编排`
          : '✓ 已打 tag，可前往项目发布编排',
      };
    }
    return { tone: 'ok', text: `✓ ${reason}` };
  }
  if (status.value?.phase === 'stuck') {
    return { tone: 'err', text: reason };
  }
  return { tone: 'neutral', text: reason };
});

function onStep4Action(key) {
  if (key === 'orch') {
    openReleaseOrch();
    return;
  }
  if (key === 'verify') {
    openVerification();
    return;
  }
  if (key === 'step5') {
    selectStep('verify');
    return;
  }
  if (key === 'projects') {
    openProjectsPool();
    return;
  }
  if (key === 'ai_rework') {
    startAIRework();
    return;
  }
  if (key === 'hand_back_rework') {
    handBackForRework(false);
    return;
  }
  if (key === 'open_code') {
    openCode();
    return;
  }
  if (key === 'run') {
    run();
    return;
  }
  if (key === 'ai_review') {
    runAIReview();
  }
}

function step4ActionDisabled(key) {
  if (key === 'ai_rework' || key === 'hand_back_rework' || key === 'ai_review') {
    return aiBusy.value || busy.value || reviewStepDoing.value;
  }
  if (key === 'run') {
    return !canStart.value || busy.value;
  }
  return false;
}

function step4ActionLabel(act) {
  if (act.key === 'ai_rework' && aiBusy.value) return '启动 AI 整改中…';
  if (act.key === 'hand_back_rework' && aiBusy.value) return '交回处理中…';
  if (act.key === 'ai_review' && (aiBusy.value || reviewStepDoing.value)) return 'AI 复审中…';
  return act.label;
}

// 顶部总控条唯一主决策按钮：覆盖全生命周期（含已打 tag、运行中、Plan 就绪与重澄清过期等状态）（#IL29HO）。
const primaryAction = computed(() => derivePrimaryAction({
  hasWorkflow: hasWorkflow.value,
  item: item.value,
  pendingDecision: pendingDecision.value,
  reworkRunning: reworkRunning.value,
  reviewStepDoing: reviewStepDoing.value,
  reviewNeedsRework: reviewNeedsRework.value,
  reviewLocked: reviewLocked.value,
  waitingForTag: waitingForTag.value,
  aiSpecLocked: aiSpecLocked.value,
  aiPlanStale: aiPlanStale.value,
  hasPlan: hasPlanDoc.value,
  needsInputs: needsInputs.value,
  specCurrent: specCurrent.value,
  specFailed: specFailed.value,
  repair: repair.value,
  modelConfigured: Boolean(guidance.value?.modelConfigured),
  canBacklog: canBacklog.value,
  canBuild: canBuild.value,
  canEditInputs: canEditInputs.value,
  canStart: canStart.value,
  hasUnit: Boolean(deliveryUnit.value),
  hasProject: Boolean(deliveryUnit.value?.proj || S.projId),
  aiBusy: aiBusy.value,
  busy: busy.value,
}));

function onPrimaryAction() {
  const act = primaryAction.value;
  if (!act || act.disabled) return;
  if (act.key === 'ai_rework') {
    startAIRework();
    return;
  }
  if (act.key === 'review_rework') {
    handBackForRework(false);
    return;
  }
  if (act.key === 'ai_review') {
    runAIReview();
    return;
  }
  if (act.key === 'orch') {
    openReleaseOrch();
    return;
  }
  if (act.key === 'verify') {
    openVerification();
    return;
  }
  if (act.key === 'focus_implement') {
    selectStep('build');
    return;
  }
  if (act.key === 'focus_clarify') {
    selectStep('clarify');
    return;
  }
  if (act.key === 'focus_plan') {
    selectStep('plan');
    return;
  }
  if (act.key === 'focus_tag') {
    selectStep('verify');
    return;
  }
  if (act.key === 'ai_plan') {
    runAIPlan();
    return;
  }
  if (act.key === 'open_spec') {
    scrollToSpec();
    return;
  }
  if (act.key === 'focus_admit') {
    if (activeStep.value === 'prepare' && fixing.value && canStart.value) {
      confirmAdmitAndRun(false);
      return;
    }
    selectStep('prepare');
    if (!fixing.value) {
      fillFixFromProjection(true);
      fixing.value = true;
    }
    return;
  }
  if (act.key === 'run') {
    run();
  }
}

function openSubTask(task) {
  if (!task) return;
  S.pbcId = task.pbc;
  S.itemId = task.id;
  S.view = 'item';
}

function ownerText(o) {
  return WORKER_NAME[o] || o || '待派';
}

function subTaskBadge(x) {
  if (x.run === 'verified' || x.st === 'done') return { text: '已完成', cls: 't-ok' };
  if (x.run === 'failed') return { text: '失败', cls: 't-err' };
  if (x.run === 'running' || x.st === 'doing') return { text: '执行中', cls: 't-info' };
  return { text: '待领', cls: 't-gray' };
}

function runText(runVal) {
  if (waitingForTag.value) return '待打 tag';
  if (runVal === 'verified' && item.value.kind !== 'Story') return '已完成';
  return {
    idea: '待领',
    draft: '待领',
    running: '执行中',
    waiting: '历史待发布',
    verified: '待打 tag',
    tagged: '已打 tag',
    paused: '已介入',
    blocked: '受阻',
    failed: '失败',
    published: '已发布',
  }[runVal] || runVal || '—';
}

function runCls(runVal) {
  if (waitingForTag.value) return 'cr-state waiting';
  return 'cr-state ' + (['published', 'running', 'verified', 'tagged', 'paused', 'blocked', 'failed'].includes(runVal) ? runVal : 'draft');
}

function effectiveStepState(st) {
  if (st?.k === 'review' && (reviewRunning.value || reviewBusy.value)) return 'doing';
  return st?.st || 'todo';
}

function stepCls(st) {
  const state = effectiveStepState(st);
  if (state === 'done') return 'done';
  if (state === 'doing') return 'doing';
  if (state === 'blocked' || state === 'warn') return 'blocked';
  if (state === 'skipped') return 'skipped';
  return st?.human ? 'human' : '';
}

function stepMark(st) {
  const state = effectiveStepState(st);
  if (state === 'done') return '✓';
  if (state === 'doing') return '⋯';
  if (state === 'blocked' || state === 'warn') return '!';
  if (state === 'skipped') return '–';
  return st?.human ? '人' : '○';
}

function stepDesc(st) {
  const state = effectiveStepState(st);
  if (st?.k === 'review') {
    if (state === 'doing') return reviewStage.value || '正在查证源码、架构与单测证据…';
    if (state === 'blocked' || state === 'warn') {
      return reviewSummary.value || (reviewBlockedBeforeBuild.value ? 'AI 代码评审未通过，已拦截构建，待整改修复' : '评审结论需修改，待整改复审');
    }
    if (state === 'skipped') return '未生成 review.md';
  }
  if (st?.k === 'build' && state === 'todo' && reviewBlockedBeforeBuild.value) {
    return 'AI 代码评审未通过已拦截构建，待整改修复后执行';
  }
  return stepDisplayDesc(st) || (state === 'done' ? '已完成' : '等待推进');
}

function stepTimeText(st) {
  const state = effectiveStepState(st);
  if (state === 'doing' || state === 'skipped' || !st?.at) return '';
  return formatLocalTime(st.at);
}

function clarifyEntryBadge(n) {
  switch (n.action) {
    case 'clarify_answer':
      return { text: '业务拍板', cls: 't-ok' };
    case 'clarify_auto_resolved':
      return { text: '直通自动采纳', cls: 't-info' };
    case 'clarify_check':
      return { text: '口径检查无阻塞', cls: 't-ok' };
    default:
      return { text: 'AI 提问', cls: 't-info' };
  }
}

// 事实类型 → 人可以读懂的一句话。
function factText(f) {
  return {
    'item.created': '工作项创建',
    'item.updated': '工作项更新',
    'item.deleted': '工作项删除',
    'item.note': '协作对话 / Spec 产出',
    'item.admitted': '入口准入放行',
    'item.admit.rejected': '入口准入拒绝',
    'item.admit.inputs': '补准入输入',
    'item.run.started': '发起交付（workflow 已启动）',
    'item.step.done': '一步完成',
    'item.waiting': '等待打 tag 门禁',
    'publish.decided': '人的发布决定',
    'item.published': '已发布（打 tag）',
    'item.blocked': '受阻',
    'item.run.failed': '这一轮执行失败',
    'tag.created': '打了 tag',
    'test.run': '真跑测试',
    'build.succeeded': '镜像构建完成',
    'deploy.succeeded': '部署完成',
    'artifact.drafted': '制品草稿落账',
    'artifact.accepted': '制品被接受',
    'commit.created': '原子提交',
    'annotation.added': '批注',
    'svc.verified': '服务验收结果',
    'unit.created': '交付单元登记',
    'brd.saved': 'BRD 保存',
  }[f.type] || f.type;
}

function factDetail(f) {
  const p = f.payload || {};
  switch (f.type) {
    case 'test.run':
      return `${p.pass}/${p.total} ${p.scope === 'scaffold' ? '脚手架检查通过，业务未验证' : '通过'}`
        + (p.failures && p.failures.length ? `（${p.failures.join('、')}）` : '');
    case 'build.succeeded':
      return p.digest ? String(p.digest).slice(0, 19) + '…' : '';
    case 'deploy.succeeded':
      return p.url || '';
    case 'item.published':
      return `${p.tag || ''} · v${p.version || ''}`;
    case 'publish.decided':
      return p.approve ? '同意发布' : '不同意发布';
    case 'item.waiting':
      return p.reason || '';
    case 'item.note':
      return p.action ? `${p.action}${p.model ? ' · ' + p.model : ''}` : '';
    default:
      return '';
  }
}

const itemConversationHref = computed(() => {
  if (scopedDetail.value?.conversationHref) return scopedDetail.value.conversationHref;
  if (!item.value) return '';
  return buildConversationURL({
    view: 'chat',
    project: S.projId,
    unit: item.value.pbc,
    item: item.value.id,
  });
});

function openItemSuperAgent() {
  if (!item.value) return;
  let linkedSession = '';
  const href = scopedDetail.value?.conversationHref || '';
  if (href) {
    try {
      const parsed = new URL(href, window.location.origin);
      linkedSession = parsed.searchParams.get('session') || '';
    } catch {
      /* 忽略非法链接 */
    }
  }
  S.pbcId = item.value.pbc;
  S.itemId = item.value.id;
  S.view = 'item';
  openSuperAgent({ sessionId: linkedSession || S.agentSessionId, open: true });
}
</script>

<template>
  <PageHeader
    :title="item ? item.id + ' · ' + item.t : '工作项'"
    :sub="item ? item.kind + ' · 类型 ' + item.type + ' · 模式 ' + (item.mode === 'fast' ? '直通' : '介入') : '未选择'"
  >
    <button
      v-if="item"
      type="button"
      class="btn small"
      :class="{ primary: S.agentDrawerOpen }"
      data-testid="open-item-super-agent"
      title="打开全局 Super Agent 协作抽屉，自动携带当前工作项上下文"
      @click="openItemSuperAgent"
    >
      ✨ Super Agent 协作
    </button>
    <button
      v-if="item"
      type="button"
      class="btn small"
      :class="{ primary: assistOpen }"
      data-testid="toggle-item-assist"
      title="打开工作项内辅助记录与协作面板"
      @click="assistOpen = !assistOpen"
    >
      项内协作<span v-if="notes.length" class="tag t-gray" style="margin-left: 4px; font-size: 9px">{{ notes.length }}</span>
    </button>
    <button class="btn small" @click="openProjectsPool"><span v-html="icon('list', 12)" /> 回到需求池</button>
  </PageHeader>

  <div v-if="err" class="card" style="border-color: var(--line-err)">
    <div class="small" style="color:var(--err-2)">{{ err }}</div>
  </div>
  <div v-else-if="!item" class="card">
    <div class="empty">这个工作项不在账本里（可能属于另一个交付单元）。</div>
  </div>

  <div v-else class="item-layout" :class="{ 'with-assist': assistOpen, 'drawer-open': S.agentDrawerOpen }">
    <div class="item-main">
      <!-- 区域 1：顶部紧凑总控条（状态 + 单元/作者 + 前置文档/模型/架构栈胶囊 + 唯一主操作与快捷动作） -->
      <div class="card item-control-bar" data-testid="item-control-bar">
        <div class="icb-top">
          <div class="icb-identity">
            <span :class="runCls(item.run)">{{ runText(item.run) }}</span>
            <span class="small muted">{{ item.pbc }} · 作者 {{ item.by }}</span>
            <span v-if="item.run === 'published'" class="small muted">
              · 已发布 {{ item.version || '' }}{{ item.tag ? ' · tag ' + item.tag : '' }}
            </span>
            <span v-else-if="item.run === 'tagged' && item.tag" class="small muted">· tag {{ item.tag }}</span>
            <span v-else-if="item.run === 'blocked'" class="small" style="color:var(--err-2)">
              · 卡在 {{ stepDisplayName((item.steps || [])[item.step]) }}：{{ item.blocked || '' }}
            </span>
            <span v-else-if="item.run === 'failed'" class="small" style="color:var(--err-2)">
              · {{ roundFacts.findLast((f) => f.type === 'item.run.failed')?.payload?.reason || '本轮执行失败' }}
            </span>
            <span v-else-if="hasWorkflow && item.run === 'running'" class="small muted">
              · 正在执行{{ status?.node ? '（' + status.node + '）' : '' }}
            </span>
            <span v-if="item.source?.kind === 'issue'" class="small" data-testid="item-issue-source">
              <ItemIssueSource :source="item.source" />
            </span>
            <!-- 来自已确认 Backlog 草稿（Gitee #IL46D0）：说清依据是哪一版、哪条 Story。 -->
            <span v-else-if="item.source?.kind === 'backlog' && item.source.backlog" class="small muted"
              data-testid="item-backlog-source">
              来自 Backlog 第 {{ item.source.backlog.edition || '?' }} 版（{{ item.source.backlog.story }}）
            </span>
          </div>

          <div class="icb-actions">
            <button
              v-if="primaryAction"
              type="button"
              class="btn small primary"
              data-testid="item-primary-action"
              :disabled="primaryAction.disabled"
              @click="onPrimaryAction"
            >
              <span v-if="primaryAction.key === 'run'" v-html="icon('play', 11)" />
              {{ primaryAction.label }}
            </button>
            <button
              v-if="hasWorkflow && guidance?.modelConfigured && canBacklog && !aiSpecLocked"
              type="button"
              class="btn small"
              data-testid="btn-ai-specify"
              :disabled="aiBusy || busy"
              @click="runAISpecify"
            >{{ aiActionType === 'specify' ? '生成 Spec 中…' : (aiBusy ? 'AI 推演中…' : (latestAISpec ? '重生成 Spec' : 'AI 生成 Spec')) }}</button>
            <button
              v-if="hasWorkflow && guidance?.modelConfigured && canBacklog && !reviewLocked && canManualReview"
              type="button"
              class="btn small"
              data-testid="btn-ai-review"
              :disabled="aiBusy || busy || reviewStepDoing"
              @click="runAIReview"
            >{{ (aiActionType === 'review' || reviewStepDoing) ? 'AI 评审中…' : 'AI 代码评审' }}</button>
            <button
              type="button"
              class="btn small"
              :class="{ ok: S.agentDrawerOpen }"
              title="在右侧 Super Agent 抽屉中结合当前工作项上下文协作"
              @click="openItemSuperAgent"
            >✨ Super Agent</button>
            <button
              type="button"
              class="btn small"
              :class="{ ok: assistOpen }"
              @click="assistOpen = !assistOpen"
            >协作抽屉<template v-if="notes.length"> ({{ notes.length }})</template></button>
            <button
              v-if="canMutateCurrentItem"
              type="button"
              class="btn small"
              data-testid="item-edit-btn"
              @click="editModalOpen = true"
            >修改</button>
            <button
              v-if="canMutateCurrentItem"
              type="button"
              class="btn small item-del-btn"
              data-testid="item-delete-btn"
              @click="deleteModalOpen = true"
            >删除</button>
            <a
              v-if="gitlabSpecsUrl"
              :href="gitlabSpecsUrl"
              target="_blank"
              rel="noopener"
              class="btn small gitlab-pill"
              data-testid="item-gitlab-specs-link"
              :title="`在 GitLab 查看本工作项 specs/${item.id} 过程产物`"
            >
              <span v-html="icon('git', 11)" />
              <span>GitLab specs/{{ item.id }} ↗</span>
            </a>
            <a v-if="itemConversationHref" class="btn small ghost" :href="itemConversationHref">对话台</a>
          </div>
        </div>

        <div class="icb-meta">
          <div v-if="guidance?.docs?.length" class="icb-docs" aria-label="前置上下文文档">
            <button
              v-for="doc in guidance.docs"
              :key="doc.key"
              type="button"
              class="doc-pill"
              :class="doc.ready ? 'ready' : 'missing'"
              :title="doc.ready ? `${doc.label} ${doc.version}（点击查看/编辑）` : `${doc.label} 待建（点击补充）`"
              @click="openDoc(doc)"
            >
              <span class="doc-pill-k">{{ doc.key.toUpperCase() }}</span>
              <span class="doc-pill-v">{{ doc.ready ? doc.version : '待建' }}</span>
            </button>
          </div>
          <span class="spacer" />
          <div class="icb-badges">
            <span
              v-if="guidance"
              class="tag"
              :class="guidance.modelConfigured ? 't-ok' : 't-gray'"
              style="font-size: 10px"
            >{{ guidance.modelConfigured ? 'AI · ' + guidance.modelName : '未配置模型' }}</span>
            <span
              v-if="guidance?.stackNotice?.message"
              class="tag stack-pill"
              :class="guidance.stackNotice.mismatch ? 't-warn' : 't-ok'"
              :title="guidance.stackNotice.message"
              data-testid="ad-stack-notice"
            >{{ stackChipLabel }}</span>
            <span v-if="status?.readOnly" class="tag t-warn" style="font-size: 10px">历史只读</span>
            <span
              v-else-if="aiSpecLocked"
              class="tag t-gray"
              style="font-size: 10px"
              data-testid="spec-locked-badge"
              :title="specLockReason"
            >Spec 已锁定 · 只读</span>
          </div>
        </div>
      </div>

      <!-- 软项放行 waiver 黄条（仅存在 waiver 时出现） -->
      <div v-if="admit && admit.st === 'admitted' && waivers.length" class="ws warn compact-waiver">
        <div class="ws-h">
          <span v-html="icon('alert')" /> 准入放行，以下软项未补齐（waiver）
        </div>
        <ul class="admit-list">
          <li v-for="(w, i) in waivers" :key="i">{{ w }}</li>
        </ul>
      </div>

      <!-- 缺陷修复上下文卡片（仅缺陷修复项出现） -->
      <div v-if="repair" class="card compact-card">
        <div class="ch"><h3>缺陷 {{ repair.defect }} · 验收项 {{ repair.check }}</h3></div>
        <div v-for="accept in repairInputs?.accept || []" :key="accept" class="small">{{ accept }}</div>
        <div v-if="repair.sourceItem" class="small muted">准入数据和责任人来源于工作项 {{ repair.sourceItem }}。</div>
        <template v-if="repairCode">
          <p class="small muted">失败提交 {{ repairCode.failureCommit }} · 失败判定 #{{ repairCode.decisionSeq }}</p>
          <p class="small">复现步骤 {{ repairCode.steps || '未记录' }}</p>
          <p class="small">实现位置 <code>{{ repairCode.implementation || '判不了' }}</code>
            <template v-if="repairCode.test"> · 场景测试 <code>{{ repairCode.test }}</code></template>
          </p>
          <p class="small muted">当前基线 {{ codeBase.commit }} · 代码 {{ codeBase.code }} · 草稿 {{ codeBase.draft || '无' }}</p>
          <p v-if="specCurrent?.codeChange" class="small muted">本轮确认的补丁 {{ specCurrent.codeChange.draft }}
            <template v-if="specCurrent.codeChange.paths?.length"> · {{ specCurrent.codeChange.paths.join('、') }}</template>
          </p>
          <div v-if="canBuild && repairCode.current && ['idea', 'blocked', 'failed'].includes(item.run)" class="row wrap" style="gap: 6px; margin-top: 6px">
            <button type="button" class="btn small" :disabled="busy" @click="openCode">打开代码编辑器</button>
            <button type="button" class="btn small primary" :disabled="busy || !canConfirmPatch" @click="confirmPatch">确认修复补丁</button>
          </div>
          <p v-if="!patchReady && item.run === 'idea'" class="small muted">DA 保存代码草稿并确认补丁后可发起修复。</p>
        </template>
      </div>

      <!-- 非代码执行类 Task 提示 -->
      <div v-if="!hasWorkflow" class="card compact-card">
        <div class="ch"><span v-html="icon('doc')" /><h3>这类项不跑代码链路</h3></div>
        <div class="small muted">它推进的是制品或配置，不是软件交付。</div>
      </div>

      <!-- 区域 2：五步（STEP 1 ~ STEP 5）阶段导航 + 统一阶段详情面板（Gitee #IL2RJC） -->
      <div v-else class="card step-workbench" data-testid="item-guidance-pipeline">
        <div class="step-tablist" role="tablist" aria-label="交付阶段导航">
          <button
            v-for="st in pipelineStages"
            :key="st.key"
            type="button"
            role="tab"
            :aria-selected="activeStep === st.key"
            :data-stage="st.key"
            :data-testid="'step-tab-' + st.key"
            class="step-tab"
            :class="[st.status, { active: activeStep === st.key }]"
            @click="selectStep(st.key)"
          >
            <span class="st-top">
              <span class="st-idx">STEP {{ st.index }}</span>
              <span class="st-mark">{{ st.status === 'done' ? '✓' : st.status === 'waiting' ? '●' : st.status === 'running' ? '⋯' : st.status === 'blocked' ? '!' : st.status === 'skipped' ? '◎' : '○' }}</span>
            </span>
            <span class="st-name">{{ st.label }}</span>
            <span
              v-if="stageTabWorkerMeta(st.key)"
              class="st-worker"
              :data-testid="'step-tab-worker-' + st.key"
              :title="stageTabWorkerMeta(st.key).title"
            >{{ stageTabWorkerMeta(st.key).text }}</span>
            <span class="st-foot">
              <span class="st-sum" :title="st.summary">{{ st.summary }}</span>
              <span
                v-if="stageArtifactTag(st.key)"
                class="tag st-artifact"
                :class="stageArtifactTag(st.key).cls"
              >{{ stageArtifactTag(st.key).text }}</span>
            </span>
          </button>
        </div>

        <div class="step-panel" role="tabpanel" data-testid="item-step-panel">
          <!-- 本步记录（Gitee #IL2RJC）：谁做的、哪个模型、读的哪一版输入。
               只展示账本里已有的字段；没记的由后端写在 unknown 里，这里原样显示「判不了」。 -->
          <div
            v-if="stageRecordOf(activeStep)"
            class="inline-callout neutral stage-record"
            data-testid="stage-record"
            :data-stage="activeStep"
          >
            <span class="tag" :class="stageRecordOf(activeStep).actor === 'agent' ? 't-info' : stageRecordOf(activeStep).actor === 'human' ? 't-ok' : 't-gray'" style="font-size: 9.5px">
              {{ stageRecordOf(activeStep).actor === 'agent' ? 'Agent 执行' : stageRecordOf(activeStep).actor === 'human' ? '人工执行' : stageRecordOf(activeStep).actor === 'system' ? '系统跳过' : '执行者不明' }}
            </span>
            <span class="small">
              <b>{{ stageRecordOf(activeStep).name }}</b> ·
              模型 <span class="mono" data-testid="stage-record-model">{{ stageRecordOf(activeStep).model || '未记录（判不了）' }}</span> ·
              输入版本 <span class="mono" data-testid="stage-record-input">{{ stageRecordOf(activeStep).inputVersion || '未记录（判不了）' }}</span>
            </span>
            <span v-if="stageRecordOf(activeStep).unknown" class="small muted" data-testid="stage-record-unknown">{{ stageRecordOf(activeStep).unknown }}</span>
          </div>

          <!-- 单步重跑（Gitee #IL2RJC）：五步各自可重跑。
               能不能跑由后端判，前端只负责把拒绝理由原样说给用户。 -->
          <div class="stage-rerun" data-testid="stage-rerun" :data-stage="activeStep">
            <button
              type="button"
              class="btn small"
              data-testid="stage-rerun-btn"
              :disabled="!canBacklog || aiBusy || busy || !!stageRerunBusy"
              @click="rerunStage(activeStep)"
            >{{ stageRerunBusy === activeStep ? '正在重跑…' : `重跑 ${stageLabelOf(activeStep)}` }}</button>
            <span v-if="stageRerunNote" class="small muted" data-testid="stage-rerun-note">{{ stageRerunNote }}</span>
          </div>

          <!-- STEP 1 · Prepare 准备与规格（准入 5 项核查 + spec.md 两半） -->
          <template v-if="activeStep === 'prepare'">
            <div class="sp-head">
              <h4>STEP 1 · Prepare 准入预检与业务规格</h4>
              <span
                class="tag"
                :class="needsInputs || guidancePendingAdmit ? 't-warn' : (admit?.st === 'admitted' || pipelineStages[0]?.status === 'done' ? 't-ok' : 't-gray')"
                style="font-size: 10px"
              >{{ needsInputs || guidancePendingAdmit ? '待补齐硬项' : (admit?.st === 'admitted' || pipelineStages[0]?.status === 'done' ? '准入已通过' : '待核查') }}</span>
              <span v-if="aiSpecLocked" class="tag t-gray" style="font-size: 10px">已锁定 · 只读</span>
              <span class="spacer" />
              <button
                type="button"
                class="btn small ghost"
                data-testid="step-admit-assist-btn"
                @click="assistOpen = true"
              >协作抽屉讨论</button>
              <button
                v-if="canEditInputs && !needsInputs && !guidancePendingAdmit"
                type="button"
                class="btn small"
                :disabled="busy || !scopedDetail"
                @click="toggleFix"
              >{{ fixing ? '收起表单' : '编辑准入输入' }}</button>
            </div>

            <div
              v-if="aiSpecLocked"
              class="inline-callout neutral"
              data-testid="admit-readonly-banner"
            >
              <span>{{ specLockReason }}</span>
              <button
                type="button"
                class="btn small primary"
                data-testid="readonly-return-btn"
                @click="onReadOnlyReturn"
              >{{ readOnlyReturnAction.label }}</button>
            </div>

            <div class="admit-checks-grid" data-testid="admit-checklist">
              <div v-for="chk in admitChecklist" :key="chk.key" class="admit-chk" :class="chk.state">
                <div class="ac-top">
                  <span class="ac-ico">{{ chk.state === 'pass' ? '✓' : chk.state === 'fail' ? '✕' : chk.state === 'warn' ? '!' : '?' }}</span>
                  <b>{{ chk.label }}</b>
                  <span class="tag t-gray" style="font-size: 8.5px">{{ chk.hard ? '硬' : '软' }}</span>
                </div>
                <div class="ac-detail" :title="chk.title || chk.detail">{{ chk.detail }}</div>
              </div>
            </div>

            <div
              v-if="needsInputs || guidancePendingAdmit || fixing || (canEditInputs && specInputsEditable)"
              class="gate"
              style="flex-direction: column; align-items: stretch; gap: 8px; margin-top: 10px"
            >
              <div class="row" style="gap: 8px; align-items: center">
                <span v-html="icon('lock')" />
                <b v-if="needsInputs && repair">发起修复前需补准入输入</b>
                <b v-else-if="needsInputs">入口准入没过 · {{ admit.at }} 由 {{ admit.by }} 判</b>
                <b v-else-if="guidancePendingAdmit">{{ pendingDecision.title }}</b>
                <b v-else>准入输入</b>
                <span class="spacer" style="flex: 1" />
                <button
                  v-if="canEditInputs"
                  type="button"
                  class="btn small"
                  :class="{ primary: !fixing && (needsInputs || guidancePendingAdmit) }"
                  data-testid="expand-admit-fix-btn"
                  :disabled="busy || !scopedDetail"
                  @click="toggleFix"
                >
                  {{ fixing ? '收起补录' : ((needsInputs || guidancePendingAdmit) ? '展开补录准入项' : '补输入') }}
                </button>
              </div>
              <div v-if="guidancePendingAdmit && pendingDecision?.summary" class="small muted">{{ pendingDecision.summary }}</div>
              <ul v-if="displayRejectLines.length" class="admit-list">
                <li v-for="(r, i) in displayRejectLines" :key="i">{{ r }}</li>
              </ul>
              <div v-if="!canBacklog" class="small muted">补录准入输入需要工作台会话。</div>
              <div v-else-if="!canEditInputs" class="small muted">本轮准入输入已锁定。</div>
              <div v-else-if="specInputsEditable" class="small muted">规格中的字段须纳入声明的数据范围，DA 才能确认方案。</div>

              <div v-if="fixing && canEditInputs" class="admit-fix">
                <div v-if="!specInputsEditable" class="small muted">
                  核对下方预填值后，可点击「保存准入并前往 STEP 1 生成 Spec →」按 Spec 流程推进，或点击「确认并立即发起执行」一次落账并启动交付。
                </div>
                <div v-if="inputSummaryLimited" class="small muted">账本摘要每项最多显示 20 条。修改范围或口径时，请填写要保留的完整列表。</div>
                <label>验收口径（每行一条，写成「当……则……」）
                  <textarea v-model="fix.accept" rows="2" placeholder="当业主提交缴费单，则应生成幂等键且重复提交不重复入账" />
                </label>
                <div v-if="suggestedData.length" class="suggest-box">
                  <div class="small muted" style="margin-bottom: 4px">从当前工作项与单元文档识别的候选数据范围（点击即可勾选加入）：</div>
                  <div class="row wrap" style="gap: 5px">
                    <button
                      v-for="tb in suggestedData"
                      :key="tb"
                      type="button"
                      class="btn small suggest-chip"
                      :class="{ on: selectedDataSet.has(tb) }"
                      @click="toggleSuggestedData(tb)"
                    >{{ selectedDataSet.has(tb) ? '✓ ' : '+ ' }}{{ tb }}</button>
                  </div>
                </div>
                <label>数据范围（库表 / 字段，逗号、分号或换行分隔）
                  <input v-model="fix.data" placeholder="fee.bill.amount, fee.bill.due_date" />
                </label>
                <div class="row" style="gap: 8px">
                  <label style="flex: 1">验收人<input v-model="fix.acceptBy" placeholder="BA 业务" /></label>
                  <label style="flex: 1">合规背责人<input v-model="fix.complyBy" placeholder="SA 系统" /></label>
                </div>
                <div class="row wrap" style="gap: 6px; align-items: center">
                  <button
                    v-if="!specCurrent"
                    type="button"
                    class="btn small primary"
                    data-testid="save-admit-go-specify"
                    :disabled="busy"
                    @click="submitFix(true)"
                  >保存准入并前往 STEP 1 生成 Spec →</button>
                  <button
                    v-if="hasWorkflow && canStart && ['idea', 'blocked', 'failed'].includes(item.run) && !specCurrent"
                    type="button"
                    class="btn small step5-cta-secondary"
                    data-testid="confirm-admit-and-run"
                    :disabled="busy"
                    @click="confirmAdmitAndRun(false)"
                  >确认并立即发起执行</button>
                  <button
                    type="button"
                    class="btn small"
                    :class="{ primary: !!specCurrent }"
                    data-testid="submit-admit-fix"
                    :disabled="busy"
                    @click="submitFix(false)"
                  >补进账本</button>
                  <button type="button" class="btn small ghost" @click="assistOpen = true">在协作抽屉沟通</button>
                </div>
                <div
                  v-if="hasWorkflow && !canStart && ['idea', 'blocked', 'failed'].includes(item.run) && !specCurrent && cannotStartReason"
                  class="small muted"
                  data-testid="admit-cannot-start-reason"
                >
                  暂不可直接发起执行：{{ cannotStartReason }}
                </div>
              </div>
            </div>

            <div v-else-if="admitInputs.accept?.length || admitInputs.data?.length" class="admit-summary-box">
              <div v-if="admitInputs.accept?.length" class="small">
                <b>验收口径：</b>{{ admitInputs.accept.join('；') }}
              </div>
              <div v-if="admitInputs.data?.length" class="small muted">
                <b>数据范围：</b><code>{{ admitInputs.data.join(', ') }}</code>
                <template v-if="admitInputs.acceptBy || admitInputs.complyBy">
                  · 验收人 {{ admitInputs.acceptBy || '—' }} · 合规背责人 {{ admitInputs.complyBy || '—' }}
                </template>
              </div>
            </div>

            <div
              v-if="step0NextAction"
              class="inline-callout"
              :class="step0NextAction.tone"
              data-testid="step0-next-action"
              style="margin-top: 8px"
            >
              <span>{{ step0NextAction.message }}</span>
              <button
                type="button"
                class="btn small primary"
                data-testid="step0-next-action-btn"
                @click="selectStep(step0NextAction.targetStep)"
              >{{ step0NextAction.label }}</button>
            </div>
            <!-- Prepare 下半：spec.md 业务规格。准入与规格合成 STEP 1（Gitee #IL2RJC）：
                 准入判的是「能不能进」，spec 判的是「拿什么进」，同一面板分开说，不另起一格。 -->
            <div class="prepare-spec-half" data-testid="prepare-spec-half">
              <div class="sp-head">
                <h4>Prepare 下半 · spec.md 业务规格</h4>
                <span class="tag" :class="prepareSpecHalf?.status === 'done' ? 't-ok' : prepareSpecHalf?.status === 'skipped' ? 't-gray' : 't-warn'" style="font-size: 9.5px" data-testid="prepare-spec-status">{{ prepareSpecHalf?.summary || '待生成' }}</span>
              </div>
              <div
                v-if="aiActionType === 'specify'"
                class="review-loading-card ai-loading-card"
                data-testid="ai-loading-specify"
                style="margin-bottom: 10px"
              >
                <div class="rlc-head">
                  <span class="rlc-spinner" aria-hidden="true" />
                  <div class="rlc-copy">
                    <div class="rlc-title">✨ 正在用 AI 生成 spec.md…</div>
                    <div class="rlc-sub">
                      正在结合 BRD、AD 架构与工作项验收口径推演业务规格与待澄清问题，完成后将自动刷新展示，请稍候…
                    </div>
                  </div>
                  <span class="tag t-info rlc-badge" style="font-size: 10px">
                    <span class="rlc-pulse-dot" aria-hidden="true" /> {{ step1WorkerAttribution?.shortName || 'X-业务分析' }} · {{ step1WorkerAttribution?.model || guidance?.modelName || 'AI 模型' }}
                  </span>
                </div>
              </div>

              <template v-if="latestAISpec">
                <div class="sp-head">
                  <h4>STEP 1 · spec.md（{{ latestAISpec.model ? 'AI 规格文档' : '基线规格文档' }}）</h4>
                  <span v-if="aiSpecLocked" class="tag t-gray" style="font-size: 10px" data-testid="spec-readonly-tag">已锁定 · 只读</span>
                  <span v-if="step1WorkerAttribution" class="worker-attr-bar" data-testid="step1-worker-attribution">
                    <span class="tag t-info worker-attr-badge">
                      {{ step1WorkerAttribution.name }} <span class="mono">({{ step1WorkerAttribution.agentId }})</span>
                    </span>
                    <span class="small muted worker-attr-meta">
                      <template v-if="latestAISpec.model">
                        <span class="mono worker-attr-model">{{ latestAISpec.model }}</span><template v-if="latestAISpec.tokens"> · {{ latestAISpec.tokens }} tok</template><template v-if="latestAISpec.ms"> · {{ formatDurationMs(latestAISpec.ms) }}</template><template v-if="latestAISpec.at"> · {{ latestAISpec.at }}</template>
                      </template>
                      <template v-else>
                        确定性基线模板（未调用模型）<template v-if="latestAISpec.at"> · {{ latestAISpec.at }}</template>
                      </template>
                    </span>
                  </span>
                  <span class="spacer" />
                  <button type="button" class="btn small" @click="copyMarkdown(latestAISpec.text, 'spec.md')">复制 Markdown</button>
                  <button
                    v-if="!aiSpecLocked"
                    type="button"
                    class="btn small"
                    data-testid="step-specify-assist-btn"
                    @click="assistOpen = true"
                  >有疑问？协作讨论</button>
                  <button
                    v-if="!aiSpecLocked && guidance?.modelConfigured && canBacklog"
                    type="button"
                    class="btn small"
                    data-testid="step-specify-regen-btn"
                    :disabled="aiBusy || busy"
                    @click="runAISpecify"
                  >{{ aiActionType === 'specify' ? 'AI 生成中…' : '重新生成 spec.md' }}</button>
                </div>
                <div
                  v-if="aiSpecLocked"
                  class="inline-callout neutral"
                  data-testid="spec-readonly-banner"
                >
                  <span>{{ specLockReason }}</span>
                  <button
                    type="button"
                    class="btn small primary"
                    data-testid="readonly-return-btn"
                    @click="onReadOnlyReturn"
                  >{{ readOnlyReturnAction.label }}</button>
                </div>
                <div
                  v-else-if="pendingDecision?.kind === 'ai_clarify'"
                  class="inline-callout warn"
                >
                  <span>AI 提出了 <b>{{ pendingDecision.questions?.length || 0 }}</b> 个待澄清问题，回答后即可自动生成方案；有疑问可先在协作抽屉追问 AI。</span>
                  <div class="row wrap" style="gap: 6px">
                    <button type="button" class="btn small" @click="assistOpen = true">先在协作抽屉追问</button>
                    <button type="button" class="btn small primary" data-testid="goto-step-clarify-btn" @click="selectStep('clarify')">前往 STEP 2 回答澄清 →</button>
                  </div>
                </div>
                <div
                  v-else-if="aiPlanStale || pendingDecision?.kind === 'ai_plan_stale'"
                  class="inline-callout warn"
                >
                  <span>最新业务澄清已更新，旧版 <code>plan.md</code> 可能已过期，建议前往 STEP 3 重新生成技术方案。</span>
                  <button type="button" class="btn small primary" @click="selectStep('plan')">前往 STEP 3 重新生成方案 →</button>
                </div>
                <div
                  v-else-if="!latestAIPlan"
                  class="inline-callout ok"
                >
                  <span><code>spec.md</code> 已就绪且无待澄清阻塞，可继续推进技术方案与任务拆解。</span>
                  <button type="button" class="btn small primary" @click="selectStep('plan')">前往 STEP 3 生成方案与任务 →</button>
                </div>
                <div
                  v-else
                  class="inline-callout ok"
                  data-testid="step1-has-plan-callout"
                >
                  <span><code>spec.md</code> 与技术方案（<code>plan.md</code>）均已就绪，可前往 STEP 3 审阅方案并发起交付执行。</span>
                  <button type="button" class="btn small primary" @click="selectStep('plan')">前往 STEP 3 查看方案并执行 →</button>
                </div>
                <div class="review-doc-card has-footer">
                  <div class="pv step-md-body" data-testid="item-ai-speckit-docs" v-html="md2html(latestAISpec.text)" />
                  <div
                    class="review-next-footer"
                    :class="aiSpecLocked ? 'neutral' : ((pendingDecision?.kind === 'ai_clarify' || aiPlanStale) ? 'warn' : 'ok')"
                    data-testid="step1-doc-footer"
                  >
                    <span class="rnf-label">{{ aiSpecLocked ? '规格已锁定 · 返回主线' : '已阅读 spec.md · 下一步' }}</span>
                    <div class="rnf-actions">
                      <button
                        v-if="aiSpecLocked"
                        type="button"
                        class="btn small primary step5-cta-primary"
                        @click="onReadOnlyReturn"
                      >{{ readOnlyReturnAction.label }}</button>
                      <button
                        v-else-if="pendingDecision?.kind === 'ai_clarify'"
                        type="button"
                        class="btn small primary step5-cta-primary"
                        @click="selectStep('clarify')"
                      >前往 STEP 2 回答澄清 →</button>
                      <button
                        v-else-if="aiPlanStale || pendingDecision?.kind === 'ai_plan_stale'"
                        type="button"
                        class="btn small primary step5-cta-primary"
                        @click="selectStep('plan')"
                      >前往 STEP 3 重新生成方案 →</button>
                      <button
                        v-else-if="!latestAIPlan"
                        type="button"
                        class="btn small primary step5-cta-primary"
                        @click="selectStep('plan')"
                      >前往 STEP 3 生成方案与任务 →</button>
                      <button
                        v-else
                        type="button"
                        class="btn small primary step5-cta-primary"
                        @click="selectStep('plan')"
                      >前往 STEP 3 查看方案并执行 →</button>
                    </div>
                  </div>
                </div>
              </template>

              <template v-else-if="specCurrent?.docs?.spec">
                <div class="sp-head">
                  <h4>STEP 1 · spec.md（结构化规格）</h4>
                  <span v-if="aiSpecLocked" class="tag t-gray" style="font-size: 10px" data-testid="spec-readonly-tag">已锁定 · 只读</span>
                  <span v-if="step1WorkerAttribution" class="worker-attr-bar" data-testid="step1-worker-attribution">
                    <span class="tag t-info worker-attr-badge">
                      {{ step1WorkerAttribution.name }} <span class="mono">({{ step1WorkerAttribution.agentId }})</span>
                    </span>
                  </span>
                  <span class="spacer" />
                  <button type="button" class="btn small" @click="copyMarkdown(specCurrent.docs.spec, 'spec.md')">复制 Markdown</button>
                </div>
                <div
                  v-if="aiSpecLocked"
                  class="inline-callout neutral"
                  data-testid="spec-readonly-banner"
                >
                  <span>{{ specLockReason }}</span>
                  <button
                    type="button"
                    class="btn small primary"
                    data-testid="readonly-return-btn"
                    @click="onReadOnlyReturn"
                  >{{ readOnlyReturnAction.label }}</button>
                </div>
                <div class="review-doc-card has-footer">
                  <div class="pv step-md-body" v-html="md2html(specCurrent.docs.spec)" />
                  <div class="review-next-footer" :class="aiSpecLocked ? 'neutral' : 'ok'" data-testid="step1-doc-footer">
                    <span class="rnf-label">{{ aiSpecLocked ? '规格已锁定 · 返回主线' : '已阅读结构化 spec.md · 下一步' }}</span>
                    <div class="rnf-actions">
                      <button
                        v-if="aiSpecLocked"
                        type="button"
                        class="btn small primary step5-cta-primary"
                        @click="onReadOnlyReturn"
                      >{{ readOnlyReturnAction.label }}</button>
                      <button
                        v-else-if="pendingDecision?.kind === 'clarification'"
                        type="button"
                        class="btn small primary step5-cta-primary"
                        @click="selectStep('clarify')"
                      >前往 STEP 2 补齐澄清项 →</button>
                      <button
                        v-else
                        type="button"
                        class="btn small primary step5-cta-primary"
                        @click="selectStep('plan')"
                      >前往 STEP 3 查看方案与任务 →</button>
                    </div>
                  </div>
                </div>
              </template>

              <template v-else-if="stageEvidence?.specify">
                <div class="sp-head">
                  <h4>{{ stageEvidence.specify.title }}</h4>
                  <span class="tag t-gray" style="font-size: 10px" data-testid="spec-readonly-tag">已锁定 · 只读</span>
                  <span v-if="step1WorkerAttribution" class="worker-attr-bar" data-testid="step1-worker-attribution">
                    <span class="tag t-info worker-attr-badge">
                      {{ step1WorkerAttribution.name }} <span class="mono">({{ step1WorkerAttribution.agentId }})</span>
                    </span>
                  </span>
                  <span
                    v-for="ver in stageEvidence.specify.versions || []"
                    :key="ver"
                    class="tag t-gray"
                    style="font-size: 9.5px"
                  >{{ ver }}</span>
                  <span class="spacer" />
                  <button type="button" class="btn small" @click="copyMarkdown(stageEvidence.specify.markdown, 'spec-snapshot.md')">复制快照</button>
                  <button type="button" class="btn small" @click="openDoc({ key: 'prd' })">查看单元 PRD</button>
                  <button type="button" class="btn small" @click="openDoc({ key: 'ad' })">查看单元 AD</button>
                </div>
                <div class="inline-callout neutral" data-testid="spec-historical-banner">
                  <span>{{ stageEvidence.specify.source }}</span>
                  <button
                    type="button"
                    class="btn small primary"
                    data-testid="readonly-return-btn"
                    @click="onReadOnlyReturn"
                  >{{ readOnlyReturnAction.label }}</button>
                </div>
                <div class="review-doc-card has-footer">
                  <div class="pv step-md-body" data-testid="item-stage-evidence-specify" v-html="md2html(stageEvidence.specify.markdown)" />
                  <div class="review-next-footer neutral" data-testid="step1-doc-footer">
                    <span class="rnf-label">历史基线快照 · 返回主线</span>
                    <div class="rnf-actions">
                      <button type="button" class="btn small primary step5-cta-primary" @click="onReadOnlyReturn">{{ readOnlyReturnAction.label }}</button>
                    </div>
                  </div>
                </div>
              </template>

              <div v-else class="sp-empty">
                <div class="sp-head" style="margin-bottom: 6px">
                  <div class="sp-empty-title" style="margin-bottom: 0">
                    {{ aiSpecLocked ? '交付前未生成独立 spec.md（规格已锁定 · 只读）' : '尚未生成工作项级 spec.md' }}
                  </div>
                  <span v-if="step1WorkerAttribution" class="worker-attr-bar" data-testid="step1-worker-attribution">
                    <span class="tag t-info worker-attr-badge">
                      {{ step1WorkerAttribution.name }} <span class="mono">({{ step1WorkerAttribution.agentId }})</span>
                    </span>
                    <span v-if="step1WorkerAttribution.model" class="mono worker-attr-model">{{ step1WorkerAttribution.model }}</span>
                  </span>
                </div>
                <div class="small muted">
                  <template v-if="aiSpecLocked">
                    {{ specLockReason }}。本工作项已按单元级 <b>PRD / AD / Backlog</b> 口径推进交付，当前仅支持查阅历史文档。
                  </template>
                  <template v-else>
                    当前采用单元级 <b>PRD / AD / Backlog</b> 口径推进交付。你可以让 AI 结合 BRD、AD 架构与本工作项上下文，立即产出可审阅的 <code>spec.md</code> 与业务澄清问题。
                  </template>
                </div>
                <div class="row wrap" style="gap: 8px; margin-top: 10px; align-items: center">
                  <button
                    v-if="aiSpecLocked"
                    type="button"
                    class="btn small primary"
                    data-testid="readonly-return-btn"
                    @click="onReadOnlyReturn"
                  >{{ readOnlyReturnAction.label }}</button>
                  <button
                    v-else-if="guidance?.modelConfigured && canBacklog"
                    type="button"
                    class="btn small primary"
                    data-testid="step-specify-gen-btn"
                    :disabled="aiBusy || busy"
                    @click="runAISpecify"
                  >{{ aiActionType === 'specify' ? 'AI 正在生成 spec.md…' : '立即用 AI 生成 spec.md' }}</button>
                  <template v-else>
                    <button
                      v-if="needsInputs || guidancePendingAdmit"
                      type="button"
                      class="btn small primary"
                      data-testid="step-specify-fallback-admit"
                      @click="selectStep('prepare')"
                    >前往 STEP 1 补齐准入 →</button>
                    <button
                      v-else-if="['idea', 'blocked', 'failed'].includes(item.run)"
                      type="button"
                      class="btn small primary"
                      data-testid="step-specify-skip-run-btn"
                      :disabled="!canStart || busy"
                      @click="run"
                    >跳过独立 Spec，直接发起执行 →</button>
                    <span class="tag t-gray">当前未配置大模型，暂不可自动生成 spec.md</span>
                  </template>
                  <button v-if="!aiSpecLocked" type="button" class="btn small" @click="assistOpen = true">有疑问？先在协作抽屉讨论</button>
                  <button type="button" class="btn small" @click="openDoc({ key: 'prd' })">查看单元 PRD</button>
                  <button type="button" class="btn small" @click="openDoc({ key: 'ad' })">查看单元 AD</button>
                </div>
                <div
                  v-if="!aiSpecLocked && !guidance?.modelConfigured && !needsInputs && !guidancePendingAdmit && ['idea', 'blocked', 'failed'].includes(item.run) && !canStart && cannotStartReason"
                  class="small muted"
                  style="margin-top: 6px"
                >{{ cannotStartReason }}</div>
              </div>
            </div>
          </template>

          <!-- STEP 2 · Clarify 业务澄清 -->
          <template v-else-if="activeStep === 'clarify'">
            <div class="sp-head">
              <h4>STEP 2 · Clarify 业务澄清</h4>
              <span
                class="tag"
                :class="!aiSpecLocked && (pendingDecision?.kind === 'ai_clarify' || pendingDecision?.kind === 'clarification' || aiPlanStale) ? 't-warn' : (aiSpecLocked && !clarifyHistory.length && stageEvidence?.clarify ? 't-gray' : 't-ok')"
                style="font-size: 10px"
              >{{ !aiSpecLocked && (pendingDecision?.kind === 'ai_clarify' || pendingDecision?.kind === 'clarification') ? '待你拍板' : (!aiSpecLocked && aiPlanStale ? '澄清已更新' : (aiSpecLocked && !clarifyHistory.length && stageEvidence?.clarify ? '历史准入放行' : '口径无阻塞')) }}</span>
              <span v-if="aiSpecLocked" class="tag t-gray" style="font-size: 10px" data-testid="clarify-readonly-tag">已锁定 · 只读</span>
              <span v-if="step2WorkerAttribution" class="worker-attr-bar" data-testid="step2-worker-attribution">
                <span class="tag t-info worker-attr-badge">
                  {{ step2WorkerAttribution.name }} <span class="mono">({{ step2WorkerAttribution.agentId }})</span>
                </span>
                <span v-if="step2WorkerAttribution.model" class="small muted worker-attr-meta">
                  <span class="mono worker-attr-model">{{ step2WorkerAttribution.model }}</span>
                </span>
              </span>
              <span class="spacer" />
              <button type="button" class="btn small" @click="assistOpen = true">
                {{ aiSpecLocked ? '在协作抽屉查阅/讨论' : '对问题有疑问？协作抽屉追问 AI' }}
              </button>
            </div>

            <div
              v-if="aiActionType === 'clarify'"
              class="review-loading-card ai-loading-card"
              data-testid="ai-loading-clarify"
              style="margin-bottom: 10px"
            >
              <div class="rlc-head">
                <span class="rlc-spinner" aria-hidden="true" />
                <div class="rlc-copy">
                  <div class="rlc-title">✨ 正在提交业务澄清决议并推演技术方案…</div>
                  <div class="rlc-sub">
                    正在落账你的业务决定并结合 AD 架构文档产出 plan.md 与任务清单，请稍候…
                  </div>
                </div>
                <span class="tag t-info rlc-badge" style="font-size: 10px">
                  <span class="rlc-pulse-dot" aria-hidden="true" /> {{ guidance?.modelName || 'AI 模型' }}
                </span>
              </div>
            </div>

            <div
              v-if="!aiSpecLocked && pendingDecision?.kind === 'ai_clarify'"
              class="clarify-active-box"
              data-testid="item-pending-decision"
            >
              <div class="small" style="font-weight: 600; margin-bottom: 4px">{{ pendingDecision.title }}</div>
              <div class="small muted" style="margin-bottom: 8px">{{ pendingDecision.summary }}</div>
              <ul v-if="pendingDecision.questions?.length" class="admit-list" style="margin-bottom: 8px">
                <li v-for="q in pendingDecision.questions" :key="q.key"><b>{{ q.key }}：</b>{{ q.prompt }}</li>
              </ul>
              <div v-if="canBacklog" class="clarify-box">
                <textarea
                  v-model="clarifyReply"
                  rows="3"
                  data-testid="clarify-reply-input"
                  :disabled="aiBusy"
                  placeholder="逐条回复你的业务拍板意见（例如：1. 按推荐方案执行；2. 首版固定阈值，二期再做可配置）…"
                />
                <div v-if="!clarifyReply.trim()" class="small muted" data-testid="clarify-empty-hint" style="margin-top: 4px">
                  请在上方输入框填写你的业务拍板意见后提交（支持逐条编号回复）。
                </div>
                <div class="row wrap" style="gap: 8px; margin-top: 6px">
                  <button
                    v-if="guidance?.modelConfigured"
                    type="button"
                    class="btn small primary"
                    data-testid="submit-clarify-and-plan"
                    :disabled="aiBusy || !clarifyReply.trim()"
                    @click="submitClarifyAnswer(true)"
                  >{{ aiActionType === 'clarify' ? 'AI 正在结合澄清生成方案…' : '提交澄清回答并让 AI 生成方案' }}</button>
                  <button
                    type="button"
                    class="btn small"
                    :class="{ primary: !guidance?.modelConfigured }"
                    data-testid="submit-clarify-only"
                    :disabled="aiBusy || !clarifyReply.trim()"
                    @click="submitClarifyAnswer(false)"
                  >仅保存澄清回答</button>
                  <button
                    type="button"
                    class="btn small ghost"
                    data-testid="clarify-ask-drawer-btn"
                    @click="assistOpen = true"
                  >先在协作抽屉追问 AI</button>
                </div>
              </div>
              <div v-else class="inline-callout neutral" data-testid="clarify-no-permission-hint" style="margin-bottom: 0">
                <span>当前工作台角色无权提交业务澄清决定，请切换具备需求编辑权限的角色或在协作抽屉留言。</span>
                <button type="button" class="btn small" @click="assistOpen = true">在协作抽屉留言</button>
              </div>
            </div>

            <div v-else-if="!aiSpecLocked && pendingDecision?.kind === 'clarification'" class="clarify-active-box" data-testid="item-pending-decision">
              <div class="small" style="font-weight: 600; margin-bottom: 4px">{{ pendingDecision.title }}</div>
              <div class="small muted" style="margin-bottom: 8px">{{ pendingDecision.summary }}</div>
              <ul v-if="pendingDecision.questions?.length" class="admit-list" style="margin-bottom: 8px">
                <li v-for="q in pendingDecision.questions" :key="q.key"><b>{{ q.key }}：</b>{{ q.prompt }}</li>
              </ul>
              <button type="button" class="btn small primary" @click="scrollToSpec">去规格交付面板补齐澄清项</button>
            </div>

            <div v-else-if="aiSpecLocked" class="inline-callout neutral" data-testid="clarify-readonly-banner">
              <span>{{ specLockReason }}。下方仅展示历史澄清留痕。</span>
              <button
                type="button"
                class="btn small primary"
                data-testid="readonly-return-btn"
                @click="onReadOnlyReturn"
              >{{ readOnlyReturnAction.label }}</button>
            </div>

            <div
              v-else-if="pendingDecision?.kind === 'ai_plan_stale' || aiPlanStale"
              class="inline-callout warn"
              data-testid="clarify-plan-stale-banner"
            >
              <span>最新澄清已更新，建议重新生成 <code>plan.md</code>，使接口契约与任务清单与最新业务口径保持一致。</span>
              <div class="row wrap" style="gap: 6px">
                <button
                  v-if="guidance?.modelConfigured && canBacklog"
                  type="button"
                  class="btn small primary"
                  data-testid="clarify-regen-plan-btn"
                  :disabled="aiBusy || busy"
                  @click="runAIPlan"
                >{{ aiActionType === 'plan' ? 'AI 生成中…' : '重新生成 plan.md' }}</button>
                <button
                  type="button"
                  class="btn small"
                  :class="{ primary: !(guidance?.modelConfigured && canBacklog) }"
                  @click="selectStep('plan')"
                >前往 STEP 3 查看方案 →</button>
              </div>
            </div>

            <div v-else-if="pendingDecision?.kind === 'ai_plan_ready'" class="inline-callout ok">
              <span>{{ pendingDecision.title }}。</span>
              <div class="row wrap" style="gap: 6px">
                <button
                  v-if="guidance?.modelConfigured && canBacklog"
                  type="button"
                  class="btn small primary"
                  data-testid="clarify-next-ai-plan"
                  :disabled="aiBusy || busy"
                  @click="runAIPlan"
                >{{ aiActionType === 'plan' ? 'AI 生成中…' : '立即用 AI 生成方案与任务' }}</button>
                <button
                  type="button"
                  class="btn small"
                  :class="{ primary: !(guidance?.modelConfigured && canBacklog) }"
                  @click="selectStep('plan')"
                >前往 STEP 3 生成方案与任务 →</button>
              </div>
            </div>

            <div v-else class="inline-callout ok" data-testid="clarify-no-block-callout">
              <span>当前业务口径无澄清阻塞{{ clarifyAnswers.length ? `，已记录 ${clarifyAnswers.length} 条澄清决策` : '' }}。</span>
              <div class="row wrap" style="gap: 6px">
                <button
                  v-if="!latestAISpec && guidance?.modelConfigured && canBacklog"
                  type="button"
                  class="btn small primary"
                  data-testid="clarify-gen-spec-btn"
                  :disabled="aiBusy || busy"
                  @click="runAISpecify"
                >{{ aiActionType === 'specify' ? 'AI 生成中…' : '立即用 AI 生成 spec.md' }}</button>
                <button
                  v-else-if="!latestAISpec && (needsInputs || guidancePendingAdmit)"
                  type="button"
                  class="btn small primary"
                  @click="selectStep('prepare')"
                >前往 STEP 1 补齐准入 →</button>
                <button
                  v-else-if="!latestAISpec && canStart && ['idea', 'blocked', 'failed'].includes(item.run)"
                  type="button"
                  class="btn small primary"
                  :disabled="busy"
                  @click="run"
                >跳过澄清，直接发起执行 →</button>
                <button
                  v-else
                  type="button"
                  class="btn small primary"
                  data-testid="clarify-goto-plan-btn"
                  @click="selectStep('plan')"
                >{{ hasPlanDoc ? '前往 STEP 3 查看方案并执行 →' : '前往 STEP 3 生成方案与任务 →' }}</button>
              </div>
            </div>

            <div v-if="clarifyHistory.length" class="clarify-timeline">
              <div class="small muted" style="margin-bottom: 6px; font-weight: 600">历史澄清记录（{{ clarifyHistory.length }} 条）</div>
              <div v-for="(n, idx) in clarifyHistory" :key="(n.seq || idx) + '-' + n.action" class="clarify-entry" :class="n.kind">
                <div class="ce-head">
                  <span class="tag" :class="clarifyEntryBadge(n).cls" style="font-size: 9px">
                    {{ clarifyEntryBadge(n).text }}
                  </span>
                  <span class="small muted">{{ n.by || n.model || '系统' }} · {{ n.at || '' }}</span>
                </div>
                <ul v-if="n.action === 'ai_specify' && n.questions?.length" class="admit-list" style="margin-top: 4px">
                  <li v-for="(q, qi) in n.questions" :key="qi"><b>Q{{ qi + 1 }}：</b>{{ q }}</li>
                </ul>
                <div v-else-if="n.action === 'clarify_auto_resolved' || n.action === 'clarify_check'" class="pv" style="margin-top: 6px" v-html="md2html(n.text)" />
                <div v-else class="small" style="white-space: pre-wrap; margin-top: 4px">{{ n.text }}</div>
              </div>
              <div
                v-if="aiSpecLocked || pendingDecision?.kind !== 'ai_clarify'"
                class="review-next-footer timeline-footer"
                :class="aiSpecLocked ? 'neutral' : (aiPlanStale ? 'warn' : 'ok')"
                data-testid="step2-timeline-footer"
              >
                <span class="rnf-label">{{ aiSpecLocked ? '已查看澄清留痕 · 返回主线' : '已查看澄清记录 · 下一步' }}</span>
                <div class="rnf-actions">
                  <button
                    v-if="aiSpecLocked"
                    type="button"
                    class="btn small primary step5-cta-primary"
                    @click="onReadOnlyReturn"
                  >{{ readOnlyReturnAction.label }}</button>
                  <button
                    v-else-if="(aiPlanStale || pendingDecision?.kind === 'ai_plan_stale') && guidance?.modelConfigured && canBacklog"
                    type="button"
                    class="btn small primary step5-cta-primary"
                    :disabled="aiBusy || busy"
                    @click="runAIPlan"
                  >{{ aiActionType === 'plan' ? 'AI 生成中…' : '重新生成 plan.md' }}</button>
                  <button
                    v-else-if="pendingDecision?.kind === 'ai_plan_ready' && guidance?.modelConfigured && canBacklog"
                    type="button"
                    class="btn small primary step5-cta-primary"
                    :disabled="aiBusy || busy"
                    @click="runAIPlan"
                  >{{ aiActionType === 'plan' ? 'AI 生成中…' : '立即用 AI 生成方案与任务' }}</button>
                  <button
                    v-else
                    type="button"
                    class="btn small primary step5-cta-primary"
                    @click="selectStep('plan')"
                  >{{ hasPlanDoc ? '前往 STEP 3 查看方案并执行 →' : '前往 STEP 3 生成方案与任务 →' }}</button>
                </div>
              </div>
            </div>
            <div v-else-if="stageEvidence?.clarify" style="margin-top: 8px">
              <div class="inline-callout neutral" data-testid="clarify-historical-banner">
                <span>{{ stageEvidence.clarify.source }}</span>
                <button
                  type="button"
                  class="btn small primary"
                  data-testid="readonly-return-btn"
                  @click="onReadOnlyReturn"
                >{{ readOnlyReturnAction.label }}</button>
              </div>
              <div class="review-doc-card has-footer">
                <div class="pv step-md-body" data-testid="item-stage-evidence-clarify" v-html="md2html(stageEvidence.clarify.markdown)" />
                <div class="review-next-footer neutral" data-testid="step2-timeline-footer">
                  <span class="rnf-label">历史准入留痕 · 返回主线</span>
                  <div class="rnf-actions">
                    <button type="button" class="btn small primary step5-cta-primary" @click="onReadOnlyReturn">{{ readOnlyReturnAction.label }}</button>
                  </div>
                </div>
              </div>
            </div>
          </template>

          <!-- STEP 3 · Plan 方案与任务 -->
          <template v-else-if="activeStep === 'plan'">
            <div
              v-if="aiActionType === 'plan' || aiActionType === 'clarify'"
              class="review-loading-card ai-loading-card"
              data-testid="ai-loading-plan"
              style="margin-bottom: 10px"
            >
              <div class="rlc-head">
                <span class="rlc-spinner" aria-hidden="true" />
                <div class="rlc-copy">
                  <div class="rlc-title">✨ 正在用 AI 生成 plan.md 与实施任务…</div>
                  <div class="rlc-sub">
                    正在结合 spec.md、业务澄清决议与 AD 架构文档拆解接口契约、数据模型与任务清单，请稍候…
                  </div>
                </div>
                <span class="tag t-info rlc-badge" style="font-size: 10px">
                  <span class="rlc-pulse-dot" aria-hidden="true" /> {{ step3WorkerAttribution?.shortName || 'X-全栈' }} · {{ step3WorkerAttribution?.model || guidance?.modelName || 'AI 模型' }}
                </span>
              </div>
            </div>

            <template v-if="latestAIPlan">
              <div class="sp-head">
                <h4>STEP 3 · plan.md & tasks.md{{ latestAIPlan.model ? '' : '（基线方案）' }}</h4>
                <span v-if="aiSpecLocked" class="tag t-gray" style="font-size: 10px" data-testid="plan-readonly-tag">已锁定 · 只读</span>
                <span v-else-if="aiPlanStale" class="tag t-warn" style="font-size: 10px" data-testid="plan-stale-tag">澄清已更新 · 建议重生成</span>
                <span v-if="step3WorkerAttribution" class="worker-attr-bar" data-testid="step3-worker-attribution">
                  <span class="tag t-accent worker-attr-badge">
                    {{ step3WorkerAttribution.name }} <span class="mono">({{ step3WorkerAttribution.agentId }})</span>
                  </span>
                  <span class="small muted worker-attr-meta">
                    <template v-if="latestAIPlan.model">
                      <span class="mono worker-attr-model">{{ latestAIPlan.model }}</span><template v-if="latestAIPlan.tokens"> · {{ latestAIPlan.tokens }} tok</template><template v-if="latestAIPlan.ms"> · {{ formatDurationMs(latestAIPlan.ms) }}</template><template v-if="latestAIPlan.at"> · {{ latestAIPlan.at }}</template>
                    </template>
                    <template v-else>
                      确定性基线模板（未调用模型）<template v-if="latestAIPlan.at"> · {{ latestAIPlan.at }}</template>
                    </template>
                  </span>
                </span>
                <span class="spacer" />
                <button type="button" class="btn small" @click="copyMarkdown(latestAIPlan.text, 'plan.md')">复制 Markdown</button>
                <button
                  v-if="!aiSpecLocked"
                  type="button"
                  class="btn small"
                  data-testid="step-plan-assist-btn"
                  @click="assistOpen = true"
                >有疑问？协作讨论</button>
                <button
                  v-if="!aiSpecLocked && guidance?.modelConfigured && canBacklog"
                  type="button"
                  class="btn small"
                  data-testid="btn-ai-plan"
                  :disabled="aiBusy || busy"
                  @click="runAIPlan"
                >{{ aiActionType === 'plan' ? 'AI 推演中…' : '重新生成方案与任务' }}</button>
              </div>
              <div
                v-if="aiSpecLocked"
                class="inline-callout neutral"
                data-testid="plan-readonly-banner"
              >
                <span>{{ specLockReason }}</span>
                <button
                  type="button"
                  class="btn small primary"
                  data-testid="readonly-return-btn"
                  @click="onReadOnlyReturn"
                >{{ readOnlyReturnAction.label }}</button>
              </div>
              <div
                v-else-if="pendingDecision?.kind === 'ai_clarify' || pendingDecision?.kind === 'clarification'"
                class="inline-callout warn"
                data-testid="plan-pending-clarify-banner"
              >
                <span>STEP 2 仍有未回答的业务澄清问题，建议先完成澄清再确认方案并启动执行。</span>
                <button type="button" class="btn small primary" @click="selectStep('clarify')">先前往 STEP 2 完成业务澄清 →</button>
              </div>
              <div
                v-else-if="pendingDecision?.kind === 'ai_plan_stale' || aiPlanStale"
                class="inline-callout warn"
                data-testid="plan-stale-banner"
              >
                <span>最新澄清已更新，建议重新生成 <code>plan.md</code>，使接口契约与任务清单与最新业务决定保持一致。</span>
                <div class="row wrap" style="gap: 6px">
                  <button
                    v-if="guidance?.modelConfigured && canBacklog"
                    type="button"
                    class="btn small primary"
                    data-testid="plan-stale-regen-btn"
                    :disabled="aiBusy || busy"
                    @click="runAIPlan"
                  >{{ aiActionType === 'plan' ? 'AI 生成中…' : '重新生成 plan.md' }}</button>
                  <button
                    v-if="canStart && ['idea', 'blocked', 'failed'].includes(item.run)"
                    type="button"
                    class="btn small"
                    :class="{ primary: !(guidance?.modelConfigured && canBacklog) }"
                    :disabled="busy"
                    @click="run"
                  >仍用当前方案发起执行 →</button>
                </div>
              </div>
              <div
                v-else-if="needsInputs || guidancePendingAdmit"
                class="inline-callout warn"
              >
                <span>技术方案已生成，发起交付执行前还需补齐 STEP 1 准入确认项。</span>
                <button type="button" class="btn small primary" @click="selectStep('prepare')">前往 STEP 1 补齐并启动 →</button>
              </div>
              <div
                v-else-if="['idea', 'blocked', 'failed'].includes(item.run)"
                class="inline-callout"
                :class="canStart ? 'ok' : 'neutral'"
              >
                <span>
                  <template v-if="canStart">技术方案与任务已就绪；如需调整可在协作抽屉补充后重生成，确认无误即可启动交付流水线。</template>
                  <template v-else>技术方案与任务已就绪，但当前暂不可启动：{{ cannotStartReason }}</template>
                </span>
                <button
                  type="button"
                  class="btn small primary"
                  data-testid="step-plan-run-btn"
                  :disabled="!canStart || busy"
                  :title="canStart ? '' : cannotStartReason"
                  @click="run"
                >确认方案并发起执行 →</button>
              </div>
              <div class="review-doc-card has-footer">
                <div class="pv step-md-body" v-html="md2html(latestAIPlan.text)" />
                <div
                  class="review-next-footer"
                  :class="aiSpecLocked ? 'neutral' : ((pendingDecision?.kind === 'ai_clarify' || pendingDecision?.kind === 'clarification' || aiPlanStale || needsInputs || guidancePendingAdmit) ? 'warn' : 'ok')"
                  data-testid="step3-doc-footer"
                >
                  <span class="rnf-label">{{ aiSpecLocked ? '方案已锁定 · 返回主线' : '已审阅 plan.md · 下一步' }}</span>
                  <div class="rnf-actions">
                    <button
                      v-if="aiSpecLocked"
                      type="button"
                      class="btn small primary step5-cta-primary"
                      @click="onReadOnlyReturn"
                    >{{ readOnlyReturnAction.label }}</button>
                    <button
                      v-else-if="pendingDecision?.kind === 'ai_clarify' || pendingDecision?.kind === 'clarification'"
                      type="button"
                      class="btn small primary step5-cta-primary"
                      @click="selectStep('clarify')"
                    >先前往 STEP 2 完成业务澄清 →</button>
                    <button
                      v-else-if="(aiPlanStale || pendingDecision?.kind === 'ai_plan_stale') && guidance?.modelConfigured && canBacklog"
                      type="button"
                      class="btn small primary step5-cta-primary"
                      :disabled="aiBusy || busy"
                      @click="runAIPlan"
                    >{{ aiActionType === 'plan' ? 'AI 生成中…' : '重新生成 plan.md' }}</button>
                    <button
                      v-else-if="needsInputs || guidancePendingAdmit"
                      type="button"
                      class="btn small primary step5-cta-primary"
                      @click="selectStep('prepare')"
                    >前往 STEP 1 补齐并启动 →</button>
                    <button
                      v-else-if="['idea', 'blocked', 'failed'].includes(item.run)"
                      type="button"
                      class="btn small primary step5-cta-primary"
                      :disabled="!canStart || busy"
                      :title="canStart ? '' : cannotStartReason"
                      @click="run"
                    >确认方案并发起执行 →</button>
                    <button
                      v-else
                      type="button"
                      class="btn small primary step5-cta-primary"
                      @click="selectStep('build')"
                    >前往 STEP 4 查看执行 →</button>
                  </div>
                </div>
              </div>
            </template>

            <template v-else-if="specCurrent?.docs?.plan">
              <div class="sp-head">
                <h4>STEP 3 · plan.md（结构化方案）</h4>
                <span v-if="aiSpecLocked" class="tag t-gray" style="font-size: 10px" data-testid="plan-readonly-tag">已锁定 · 只读</span>
                <span v-if="step3WorkerAttribution" class="worker-attr-bar" data-testid="step3-worker-attribution">
                  <span class="tag t-accent worker-attr-badge">
                    {{ step3WorkerAttribution.name }} <span class="mono">({{ step3WorkerAttribution.agentId }})</span>
                  </span>
                </span>
                <span class="spacer" />
                <button type="button" class="btn small" @click="copyMarkdown(specCurrent.docs.plan, 'plan.md')">复制 Markdown</button>
              </div>
              <div
                v-if="aiSpecLocked"
                class="inline-callout neutral"
                data-testid="plan-readonly-banner"
              >
                <span>{{ specLockReason }}</span>
                <button
                  type="button"
                  class="btn small primary"
                  data-testid="readonly-return-btn"
                  @click="onReadOnlyReturn"
                >{{ readOnlyReturnAction.label }}</button>
              </div>
              <div class="review-doc-card has-footer">
                <div class="pv step-md-body" v-html="md2html(specCurrent.docs.plan)" />
                <div class="review-next-footer" :class="aiSpecLocked ? 'neutral' : 'ok'" data-testid="step3-doc-footer">
                  <span class="rnf-label">{{ aiSpecLocked ? '方案已锁定 · 返回主线' : '已审阅结构化 plan.md · 下一步' }}</span>
                  <div class="rnf-actions">
                    <button
                      v-if="aiSpecLocked"
                      type="button"
                      class="btn small primary step5-cta-primary"
                      @click="onReadOnlyReturn"
                    >{{ readOnlyReturnAction.label }}</button>
                    <button
                      v-else-if="pendingDecision && ['plan_review', 'plan_revise'].includes(pendingDecision.kind)"
                      type="button"
                      class="btn small primary step5-cta-primary"
                      @click="scrollToSpec"
                    >{{ pendingDecision.actions?.[0]?.label || '去规格交付面板拍板 →' }}</button>
                    <button
                      v-else-if="['idea', 'blocked', 'failed'].includes(item.run)"
                      type="button"
                      class="btn small primary step5-cta-primary"
                      :disabled="!canStart || busy"
                      :title="canStart ? '' : cannotStartReason"
                      @click="run"
                    >确认方案并发起执行 →</button>
                    <button
                      v-else
                      type="button"
                      class="btn small primary step5-cta-primary"
                      @click="selectStep('build')"
                    >前往 STEP 4 查看执行 →</button>
                  </div>
                </div>
              </div>
            </template>

            <template v-else-if="stageEvidence?.plan">
              <div class="sp-head">
                <h4>{{ stageEvidence.plan.title }}</h4>
                <span class="tag t-gray" style="font-size: 10px" data-testid="plan-readonly-tag">已锁定 · 只读</span>
                <span v-if="step3WorkerAttribution" class="worker-attr-bar" data-testid="step3-worker-attribution">
                  <span class="tag t-accent worker-attr-badge">
                    {{ step3WorkerAttribution.name }} <span class="mono">({{ step3WorkerAttribution.agentId }})</span>
                  </span>
                </span>
                <span
                  v-for="ver in stageEvidence.plan.versions || []"
                  :key="ver"
                  class="tag t-gray"
                  style="font-size: 9.5px"
                >{{ ver }}</span>
                <span class="spacer" />
                <button type="button" class="btn small" @click="copyMarkdown(stageEvidence.plan.markdown, 'plan-snapshot.md')">复制快照</button>
              </div>
              <div class="inline-callout neutral" data-testid="plan-historical-banner">
                <span>{{ stageEvidence.plan.source }}</span>
                <button
                  type="button"
                  class="btn small primary"
                  data-testid="readonly-return-btn"
                  @click="onReadOnlyReturn"
                >{{ readOnlyReturnAction.label }}</button>
              </div>
              <div class="review-doc-card has-footer">
                <div class="pv step-md-body" data-testid="item-stage-evidence-plan" v-html="md2html(stageEvidence.plan.markdown)" />
                <div class="review-next-footer neutral" data-testid="step3-doc-footer">
                  <span class="rnf-label">历史基线方案 · 返回主线</span>
                  <div class="rnf-actions">
                    <button type="button" class="btn small primary step5-cta-primary" @click="onReadOnlyReturn">{{ readOnlyReturnAction.label }}</button>
                  </div>
                </div>
              </div>
            </template>

            <div v-else class="sp-empty">
              <div class="sp-head" style="margin-bottom: 6px">
                <div class="sp-empty-title" style="margin-bottom: 0">
                  {{ aiSpecLocked ? '交付前未生成独立 plan.md（方案已锁定 · 只读）' : '尚未生成技术方案与实施任务（plan.md）' }}
                </div>
                <span v-if="step3WorkerAttribution" class="worker-attr-bar" data-testid="step3-worker-attribution">
                  <span class="tag t-accent worker-attr-badge">
                    {{ step3WorkerAttribution.name }} <span class="mono">({{ step3WorkerAttribution.agentId }})</span>
                  </span>
                  <span v-if="step3WorkerAttribution.model" class="mono worker-attr-model">{{ step3WorkerAttribution.model }}</span>
                </span>
              </div>
              <div class="small muted">
                <template v-if="aiSpecLocked">
                  {{ specLockReason }}。本工作项已按单元方案推进交付，下方可继续查看关联子任务清单。
                </template>
                <template v-else-if="pendingDecision?.kind === 'ai_clarify' || pendingDecision?.kind === 'clarification'">
                  STEP 2 仍有未回答的业务澄清问题，建议先完成业务澄清后再生成技术方案与实施任务。
                </template>
                <template v-else>
                  AI 可结合本工作项规格、业务澄清决议与 AD 架构声明，产出接口契约、数据模型与可执行的任务清单。
                </template>
              </div>
              <div class="row wrap" style="gap: 8px; margin-top: 10px; align-items: center">
                <button
                  v-if="aiSpecLocked"
                  type="button"
                  class="btn small primary"
                  data-testid="readonly-return-btn"
                  @click="onReadOnlyReturn"
                >{{ readOnlyReturnAction.label }}</button>
                <button
                  v-else-if="pendingDecision?.kind === 'ai_clarify' || pendingDecision?.kind === 'clarification'"
                  type="button"
                  class="btn small primary"
                  data-testid="plan-goto-clarify-btn"
                  @click="selectStep('clarify')"
                >先前往 STEP 2 完成业务澄清 →</button>
                <button
                  v-else-if="guidance?.modelConfigured && canBacklog"
                  type="button"
                  class="btn small primary"
                  data-testid="btn-ai-plan"
                  :disabled="aiBusy || busy"
                  @click="runAIPlan"
                >{{ aiActionType === 'plan' ? 'AI 正在生成方案与任务…' : '立即用 AI 生成方案与任务' }}</button>
                <template v-else>
                  <button
                    v-if="needsInputs || guidancePendingAdmit"
                    type="button"
                    class="btn small primary"
                    @click="selectStep('prepare')"
                  >前往 STEP 1 补齐准入 →</button>
                  <button
                    v-else-if="['idea', 'blocked', 'failed'].includes(item.run)"
                    type="button"
                    class="btn small primary"
                    data-testid="step-plan-fallback-run-btn"
                    :disabled="!canStart || busy"
                    :title="canStart ? '' : cannotStartReason"
                    @click="run"
                  >直接发起执行 →</button>
                  <span class="tag t-gray">当前未配置大模型，暂不可自动生成 plan.md</span>
                </template>
                <button v-if="!aiSpecLocked" type="button" class="btn small" @click="assistOpen = true">有疑问？协作抽屉讨论</button>
              </div>
              <div
                v-if="!aiSpecLocked && !guidance?.modelConfigured && !(pendingDecision?.kind === 'ai_clarify' || pendingDecision?.kind === 'clarification') && !needsInputs && !guidancePendingAdmit && ['idea', 'blocked', 'failed'].includes(item.run) && !canStart && cannotStartReason"
                class="small muted"
                style="margin-top: 6px"
              >{{ cannotStartReason }}</div>
            </div>

            <!-- Story 下属子任务紧凑表格 -->
            <div v-if="subTasks.length" class="subtasks-block" data-testid="item-subtasks">
              <div class="sp-head" style="margin-top: 12px">
                <h4>下属子任务（{{ subTasks.length }} 条）</h4>
              </div>
              <div class="subtasks-scroll">
                <table class="tb subtasks-tb">
                  <thead>
                    <tr>
                      <th style="width: 72px">编号</th>
                      <th>任务标题</th>
                      <th style="width: 48px">点数</th>
                      <th style="width: 104px">负责人</th>
                      <th style="width: 76px">状态</th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr v-for="t in subTasks" :key="t.id" class="subtask-row" @click="openSubTask(t)">
                      <td class="mono small" style="white-space: nowrap">{{ t.id }}</td>
                      <td class="small">{{ t.t }}</td>
                      <td class="small muted" style="white-space: nowrap">{{ t.pt || '—' }}</td>
                      <td class="small" style="white-space: nowrap">{{ ownerText(t.owner) }}</td>
                      <td style="white-space: nowrap"><span class="tag" :class="subTaskBadge(t).cls" style="font-size: 9.5px">{{ subTaskBadge(t).text }}</span></td>
                    </tr>
                  </tbody>
                </table>
              </div>
              <div
                class="review-next-footer timeline-footer"
                :class="aiSpecLocked ? 'neutral' : 'ok'"
                data-testid="step3-subtasks-footer"
              >
                <span class="rnf-label">{{ aiSpecLocked ? '已查看子任务清单 · 返回主线' : '已查看子任务清单 · 下一步' }}</span>
                <div class="rnf-actions">
                  <button
                    v-if="aiSpecLocked"
                    type="button"
                    class="btn small primary step5-cta-primary"
                    @click="onReadOnlyReturn"
                  >{{ readOnlyReturnAction.label }}</button>
                  <button
                    v-else-if="pendingDecision?.kind === 'ai_clarify' || pendingDecision?.kind === 'clarification'"
                    type="button"
                    class="btn small primary step5-cta-primary"
                    @click="selectStep('clarify')"
                  >先前往 STEP 2 完成业务澄清 →</button>
                  <button
                    v-else-if="needsInputs || guidancePendingAdmit"
                    type="button"
                    class="btn small primary step5-cta-primary"
                    @click="selectStep('prepare')"
                  >前往 STEP 1 补齐并启动 →</button>
                  <button
                    v-else-if="['idea', 'blocked', 'failed'].includes(item.run)"
                    type="button"
                    class="btn small primary step5-cta-primary"
                    :disabled="!canStart || busy"
                    :title="canStart ? '' : cannotStartReason"
                    @click="run"
                  >{{ hasPlanDoc ? '确认方案并发起执行 →' : '直接发起执行 →' }}</button>
                  <button
                    v-else
                    type="button"
                    class="btn small primary step5-cta-primary"
                    @click="selectStep('build')"
                  >前往 STEP 4 查看执行 →</button>
                </div>
              </div>
            </div>
          </template>

          <!-- STEP 4 · Build 实现与评审（四合一紧凑视图：横向 6 格进度 + 真实执行证据一行 + review.md） -->
          <template v-else-if="activeStep === 'build'">
            <div class="sp-head">
              <h4>STEP 4 · Build 执行链路与测试评审</h4>
              <span class="small muted">{{ item.steps.length }} 步</span>
              <template v-if="status">
                <span class="tag" :class="status.phase === 'done' ? 't-ok' : status.phase === 'doing' ? 't-info' : status.phase === 'stuck' ? 't-err' : 't-gray'" style="font-size: 9.5px">
                  {{ status.phaseText }}
                </span>
                <span class="small muted">{{ status.node }} · 负责方 {{ status.responsible }} · 更新 {{ status.updatedAt }}</span>
              </template>
            </div>
            <div
              v-if="step4StatusNote"
              class="step4-status-note"
              :class="step4StatusNote.tone"
              data-testid="step4-status-note"
            >{{ step4StatusNote.text }}</div>

            <!-- 紧凑横向 7 格执行进度条（#IL28MS：第 5/7 步 AI 代码评审 → 第 6/7 步 构建产物 → 第 7/7 步 打 tag 进池） -->
            <div
              class="exec-steps-grid"
              :style="{ '--exec-cols': Math.min(Math.max((item.steps || []).length, 1), 7) }"
              data-testid="item-exec-steps"
            >
              <div
                v-for="(st, i) in item.steps || []"
                :key="st.k || i"
                class="exec-cell tl-item"
                :class="stepCls(st)"
                :data-step-key="st.k || ''"
                :data-step-state="effectiveStepState(st)"
                :title="stepDesc(st) || stepDisplayName(st)"
              >
                <div class="ec-top">
                  <span class="ec-dot">{{ stepMark(st) }}</span>
                  <span class="ec-name">{{ stepDisplayName(st) }}</span>
                  <span v-if="st.human" class="tag t-warn" style="font-size: 8.5px">人工闸</span>
                  <span
                    v-else-if="st.k === 'review' && effectiveStepState(st) === 'doing'"
                    class="tag t-info"
                    style="font-size: 8.5px"
                  >评审中</span>
                  <span
                    v-else-if="st.k === 'review' && (effectiveStepState(st) === 'blocked' || effectiveStepState(st) === 'warn')"
                    class="tag t-err"
                    style="font-size: 8.5px"
                  >需修改</span>
                  <span
                    v-else-if="st.k === 'review' && effectiveStepState(st) === 'skipped'"
                    class="tag t-gray"
                    style="font-size: 8.5px"
                  >未生成</span>
                </div>
                <div
                  v-if="stepPipeWorkerAttribution(st)"
                  class="ec-worker"
                  :data-testid="'step4-pipe-worker-' + st.k"
                  :title="stepPipeWorkerAttribution(st).label"
                >
                  <span class="ec-worker-name">{{ stepPipeWorkerAttribution(st).name }}</span>
                  <span
                    v-if="stepPipeWorkerAttribution(st).model"
                    class="ec-worker-model mono"
                  >{{ stepPipeWorkerAttribution(st).model }}</span>
                </div>
                <div class="ec-desc" :class="{ 'ec-desc-live': effectiveStepState(st) === 'doing' }">{{ stepDesc(st) }}</div>
                <div v-if="stepTimeText(st)" class="ec-time mono">{{ stepTimeText(st) }}</div>
              </div>
            </div>

            <!-- 真实执行证据一行摘要条 -->
            <div class="evidence-strip" data-testid="item-exec-evidence">
              <span class="small muted" style="font-weight: 600">执行证据：</span>
              <template v-if="testResult || buildDigest || deployURL">
                <span
                  v-if="testResult"
                  class="achip"
                  :style="'border-color:' + (testResult.pass === testResult.total ? 'var(--line-ok)' : 'var(--line-err)')"
                >
                  <b :style="{ color: testResult.pass === testResult.total ? 'var(--ok)' : 'var(--err)' }">{{ testResult.pass }}/{{ testResult.total }}</b>
                  {{ testResult.scope === 'scaffold' ? '脚手架检查通过（业务未验证）' : '测试通过' }}
                </span>
                <span v-if="buildDigest" class="achip" :title="buildDigest">
                  <b>{{ buildDigest.slice(0, 19) }}…</b> 构建摘要
                </span>
                <span v-if="deployURL" class="achip">
                  <b style="color: var(--info)">{{ deployURL }}</b> 部署地址
                </span>
              </template>
              <span v-else class="small muted">尚未产生真实测试或镜像构建证据，发起执行后将在此如实记录。</span>
            </div>
            <div v-if="testResult?.failures?.length" class="small" style="color:var(--err-2); margin-top: 4px">
              失败用例：{{ testResult.failures.join('、') }}
            </div>

            <!-- 评审整改闭环门禁条（#IL1Y69 / #IL1Y9D / #IL2AG0）：AI 评审需修改时拦截前进，无人干预模式自动触发 AI 研发改代码→编译测试→重跑交付→自动复审直至评审通过 -->
            <div
              v-if="reworkRunning || unattendedReworkActive"
              class="inline-callout info rework-callout"
              data-testid="rework-running-banner"
              style="margin-top: 8px"
            >
              <div class="rework-head">
                <div>
                  <div v-if="unattendedReworkActive" class="rework-title info" data-testid="unattended-auto-rework-notice">
                    无人干预模式已自动触发 AI 修复与复审（第 {{ autoReworkRound }}/3 轮），通过后将直达 STEP 5 待你验证
                  </div>
                  <div v-else class="rework-title info">AI 研发正在自动改代码、真跑测试并自动复审（评审通过前不放行 STEP 5）</div>
                  <div class="small muted" style="margin-top: 2px">{{ reworkStage || latestAutoReworkTrigger?.text || '正在后台执行 AI 代码整改与离线编译测试…' }}</div>
                </div>
                <span class="tag" :class="unattendedReworkActive ? 't-warn' : 't-info'" style="font-size: 10px">
                  {{ unattendedReworkActive ? `无人干预第 ${autoReworkRound}/3 轮` : '自主闭环执行中…' }}
                </span>
              </div>
              <div v-if="reworkLogs.length" class="rework-log-list">
                <div v-for="(lg, idx) in reworkLogs" :key="idx" class="rework-log-item">
                  <span class="mono muted">{{ lg.at || '' }}</span>
                  <span>{{ lg.text }}</span>
                </div>
              </div>
            </div>
            <div
              v-else-if="reviewNeedsRework"
              class="inline-callout err rework-callout"
              data-testid="review-rework-banner"
              style="margin-top: 8px"
            >
              <div class="rework-head">
                <div>
                  <div class="rework-title">AI 代码评审结论为「需修改」· 暂不放行 STEP 5 验收打 tag</div>
                  <div v-if="reviewSummary" class="small muted" style="margin-top: 2px">{{ reviewSummary }}</div>
                </div>
                <div class="row wrap" style="gap: 6px; flex-shrink: 0">
                  <button
                    v-if="guidance?.modelConfigured && canBacklog && canBuild"
                    type="button"
                    class="btn small primary"
                    data-testid="btn-ai-rework"
                    :disabled="aiBusy || busy"
                    @click="startAIRework"
                  >{{ aiBusy ? '启动 AI 整改中…' : '交回 AI 研发自动整改并复审' }}</button>
                  <button
                    v-if="canBacklog"
                    type="button"
                    class="btn small"
                    :class="{ primary: !(guidance?.modelConfigured && canBuild) }"
                    data-testid="btn-review-rework"
                    :disabled="aiBusy || busy"
                    @click="handBackForRework(false)"
                  >仅打回待人工修改</button>
                  <button
                    type="button"
                    class="btn small"
                    :class="{ primary: !canBacklog }"
                    @click="openCode"
                  >查看源码</button>
                </div>
              </div>
              <div v-if="canBacklog" class="rework-input-row">
                <input
                  v-model="reworkNote"
                  type="text"
                  class="rework-input"
                  data-testid="input-review-rework-note"
                  placeholder="补充给 AI 研发的整改重点（选填，点击「交回 AI 研发自动整改并复审」将自动改代码、编译测试并复审直至通过）"
                />
              </div>
            </div>
            <div
              v-else-if="pendingDecision?.kind === 'rework_pending'"
              class="inline-callout warn rework-callout"
              data-testid="rework-pending-banner"
              style="margin-top: 8px"
            >
              <div class="rework-head">
                <div>
                  <div v-if="reviewBlockedBeforeBuild"><b>AI 代码评审未通过，已拦截构建，待整改修复</b></div>
                  <div v-else-if="reworkCount > 0"><b>已交回研发整改（第 {{ reworkCount }} 轮）</b></div>
                  <div v-else><b>AI 代码评审未通过，待整改修复</b></div>
                  <div class="small muted" style="margin-top: 2px">{{ reworkReason || reviewSummary || item.blocked || '等待 AI 研发自动修改代码并重跑复审。' }}</div>
                </div>
                <div class="row wrap" style="gap: 6px; flex-shrink: 0">
                  <button
                    v-if="guidance?.modelConfigured && canBacklog && canBuild"
                    type="button"
                    class="btn small primary"
                    data-testid="btn-ai-rework-resume"
                    :disabled="aiBusy || busy"
                    @click="startAIRework"
                  >{{ aiBusy ? '启动 AI 整改中…' : '立即让 AI 研发自动整改并复审' }}</button>
                  <button
                    v-if="canStart"
                    type="button"
                    class="btn small"
                    :class="{ primary: !(guidance?.modelConfigured && canBacklog && canBuild) }"
                    data-testid="btn-rework-rerun"
                    :disabled="busy"
                    @click="run"
                  >手动重跑交付</button>
                  <button
                    type="button"
                    class="btn small"
                    :class="{ primary: !(guidance?.modelConfigured && canBacklog && canBuild) && !canStart }"
                    @click="openCode"
                  >去源码页人工修改</button>
                </div>
              </div>
              <div v-if="canBacklog" class="rework-input-row">
                <input
                  v-model="reworkNote"
                  type="text"
                  class="rework-input"
                  data-testid="input-review-rework-note"
                  placeholder="可补充整改要求（选填），点击右侧按钮由 AI 自动修改代码并循环复审直到通过"
                />
              </div>
              <div v-if="reworkLogs.length" class="rework-log-list">
                <div v-for="(lg, idx) in reworkLogs" :key="idx" class="rework-log-item">
                  <span class="mono muted">{{ lg.at || '' }}</span>
                  <span>{{ lg.text }}</span>
                </div>
              </div>
            </div>
            <div
              v-else-if="pendingDecision?.kind === 'review_recheck'"
              class="inline-callout warn"
              data-testid="review-recheck-banner"
              style="margin-top: 8px"
            >
              <span>第 {{ reworkCount }} 轮整改交付已完成，请运行 AI 代码复审确认上述问题已关闭。</span>
              <div class="row wrap" style="gap: 6px; flex-shrink: 0">
                <button
                  v-if="!reviewLocked && guidance?.modelConfigured && canBacklog"
                  type="button"
                  class="btn small primary"
                  data-testid="btn-review-recheck"
                  :disabled="aiBusy || busy"
                  @click="runAIReview"
                >{{ (aiActionType === 'review' || reviewStepDoing) ? 'AI 复审中…' : '立即 AI 代码复审' }}</button>
                <button
                  type="button"
                  class="btn small"
                  :class="{ primary: !(!reviewLocked && guidance?.modelConfigured && canBacklog) }"
                  @click="selectStep('verify')"
                >前往 STEP 5 验收打 tag →</button>
              </div>
            </div>
            <div
              v-else-if="item.run === 'blocked' || item.run === 'failed'"
              class="inline-callout warn"
              style="margin-top: 8px"
            >
              <span>本轮执行受阻或失败，可先在协作抽屉排查分析或补充约束，处理后重新发起执行。</span>
              <div class="row wrap" style="gap: 6px">
                <button type="button" class="btn small" @click="assistOpen = true">在协作抽屉排查分析</button>
                <button v-if="canStart" type="button" class="btn small primary" :disabled="busy" @click="run">重新发起执行</button>
              </div>
            </div>
            <div
              v-else-if="isItemUnstarted"
              class="inline-callout"
              :class="(needsInputs || guidancePendingAdmit) ? 'warn' : (canStart ? 'ok' : 'neutral')"
              data-testid="step4-unstarted-callout"
              style="margin-top: 8px"
            >
              <span v-if="needsInputs || guidancePendingAdmit">
                当前工作项尚未启动交付执行，请先前往 STEP 1 补齐准入确认项后再发起。
              </span>
              <span v-else-if="canStart">
                当前工作项尚未启动交付执行，发起后将自动完成代码生成、真实测试、AI 代码评审与构建产物。
              </span>
              <span v-else>
                当前工作项尚未启动交付执行，但暂不可启动：{{ cannotStartReason }}
              </span>
              <div class="row wrap" style="gap: 6px; flex-shrink: 0">
                <button
                  v-if="needsInputs || guidancePendingAdmit"
                  type="button"
                  class="btn small primary step5-cta-primary"
                  data-testid="step4-unstarted-admit-btn"
                  @click="selectStep('prepare')"
                >前往 STEP 1 补齐准入 →</button>
                <button
                  v-else
                  type="button"
                  class="btn small primary step5-cta-primary"
                  data-testid="step4-unstarted-run-btn"
                  :disabled="!canStart || busy"
                  :title="canStart ? '' : cannotStartReason"
                  @click="run"
                >立即发起执行 →</button>
              </div>
            </div>
            <div
              v-else-if="runningStepProgress"
              class="review-loading-card"
              data-testid="step4-running-card"
              style="margin-top: 8px"
            >
              <div class="rlc-head">
                <span class="rlc-spinner" aria-hidden="true" />
                <div class="rlc-copy">
                  <div class="rlc-title">{{ runningStepProgress.title }}</div>
                  <div class="rlc-sub">{{ runningStepProgress.subtitle }}</div>
                </div>
                <span class="tag t-info rlc-badge" style="font-size: 10px">
                  <span class="rlc-pulse-dot" aria-hidden="true" /> 第 {{ runningStepProgress.stepNumber }}/{{ runningStepProgress.total }} 步
                </span>
              </div>
            </div>
            <div
              v-else-if="step4NextAction"
              class="inline-callout step4-next-callout"
              :class="[step4NextAction.tone, 'step4-kind-' + step4NextAction.kind]"
              :data-step4-kind="step4NextAction.kind"
              data-testid="step4-next-action"
              style="margin-top: 8px"
            >
              <div class="step4-next-copy">
                <span v-if="step4NextAction.kind === 'building_after_review'" class="rlc-spinner step4-next-spinner" aria-hidden="true" />
                <span>{{ step4NextAction.message }}</span>
              </div>
              <div v-if="step4NextAction.actions.length" class="step4-next-actions">
                <button
                  v-for="act in step4NextAction.actions"
                  :key="act.key"
                  type="button"
                  class="btn small"
                  :class="step5BtnClasses(act.tone)"
                  :data-testid="'step4-next-' + act.key"
                  :disabled="step4ActionDisabled(act.key)"
                  @click="onStep4Action(act.key)"
                >{{ step4ActionLabel(act) }}</button>
              </div>
            </div>
            <div
              v-else-if="waitingForTag || item.run === 'verified'"
              class="inline-callout ok"
              style="margin-top: 8px"
            >
              <span>机器步骤已完成，建议先核对 AI 代码评审报告，确认无误后前往 STEP 5 验收并打 tag。</span>
              <div class="row wrap" style="gap: 6px; flex-shrink: 0">
                <button
                  v-if="!latestAIReview && !reviewLocked && canManualReview && guidance?.modelConfigured && canBacklog"
                  type="button"
                  class="btn small"
                  :disabled="aiBusy || busy"
                  @click="runAIReview"
                >{{ (aiActionType === 'review' || reviewStepDoing) ? 'AI 评审中…' : '先跑 AI 代码评审' }}</button>
                <button type="button" class="btn small primary step5-cta-primary" @click="selectStep('verify')">前往 STEP 5 验收打 tag →</button>
              </div>
            </div>

            <!-- AI 代码评审报告（review.md） -->
            <div class="review-block">
              <div
                v-if="showReviewLoadingCard"
                class="review-loading-card"
                data-testid="review-running-card"
                style="margin-top: 10px"
              >
                <div class="rlc-head">
                  <span class="rlc-spinner" aria-hidden="true" />
                  <div class="rlc-copy">
                    <div class="rlc-title">✨ 正在执行 AI 代码评审（review.md 生成中…）</div>
                    <div class="rlc-sub">
                      {{ reviewStage || '正在自动查证源码、架构与单测证据，完成后将自动刷新展示报告，请稍候…' }}
                    </div>
                  </div>
                  <span class="tag t-info rlc-badge" style="font-size: 10px">
                    <span class="rlc-pulse-dot" aria-hidden="true" /> {{ step4ReviewWorkerAttribution?.shortName || 'X-评审官' }} · 实时评审中
                  </span>
                </div>
              </div>
              <template v-if="latestAIReview">
                <div class="sp-head" style="margin-top: 10px">
                  <h4>review.md · AI 代码评审报告</h4>
                  <span
                    v-if="reviewStale"
                    class="tag t-warn"
                    style="font-size: 10px"
                    data-testid="review-verdict-tag"
                  >上一轮评审 · 待重新复审</span>
                  <span
                    v-else-if="reviewVerdict === 'changes_requested'"
                    class="tag t-err"
                    style="font-size: 10px"
                    data-testid="review-verdict-tag"
                  >结论：需修改</span>
                  <span
                    v-else-if="reviewVerdict === 'needs_verification'"
                    class="tag t-warn"
                    style="font-size: 10px"
                    data-testid="review-verdict-tag"
                  >结论：待人工复核</span>
                  <span
                    v-else-if="reviewVerdict === 'unknown'"
                    class="tag t-gray"
                    style="font-size: 10px"
                    data-testid="review-verdict-tag"
                  >结论：判不了</span>
                  <span
                    v-else-if="reviewVerdict === 'pass'"
                    class="tag t-ok"
                    style="font-size: 10px"
                    data-testid="review-verdict-tag"
                  >结论：通过</span>
                  <span v-if="reviewLocked && !isItemRunning" class="tag t-gray" style="font-size: 10px" data-testid="review-readonly-tag">评审已锁定 · 只读</span>
                  <span v-if="step4ReviewWorkerAttribution" class="worker-attr-bar" data-testid="step4-review-worker-attribution">
                    <span class="tag t-purple worker-attr-badge">
                      {{ step4ReviewWorkerAttribution.name }} <span class="mono">({{ step4ReviewWorkerAttribution.agentId }})</span>
                    </span>
                    <span class="small muted worker-attr-meta">
                      <template v-if="latestAIReview.model">
                        <span class="mono worker-attr-model">{{ latestAIReview.model }}</span><template v-if="latestAIReview.tokens"> · {{ latestAIReview.tokens }} tok</template><template v-if="latestAIReview.ms"> · {{ formatDurationMs(latestAIReview.ms) }}</template><template v-if="latestAIReview.at"> · {{ latestAIReview.at }}</template>
                      </template>
                      <template v-else-if="latestAIReview.at">
                        {{ latestAIReview.at }}
                      </template>
                    </span>
                  </span>
                  <span class="spacer" />
                  <button type="button" class="btn small" @click="copyMarkdown(latestAIReview.text, 'review.md')">复制 Markdown</button>
                  <button
                    v-if="!reviewLocked && canManualReview && guidance?.modelConfigured && canBacklog"
                    type="button"
                    class="btn small"
                    data-testid="btn-ai-review-panel"
                    :disabled="aiBusy || busy || reviewStepDoing"
                    @click="runAIReview"
                  >{{ (aiActionType === 'review' || reviewStepDoing) ? 'AI 评审中…' : '重新 AI 代码评审' }}</button>
                </div>
                <div class="review-doc-card" :class="{ 'has-footer': step4FooterActions.length }">
                  <div class="pv step-md-body" v-html="md2html(latestAIReview.text)" />
                  <div
                    v-if="step4FooterActions.length && step4FooterState"
                    class="review-next-footer"
                    :class="step4FooterState.tone"
                    data-testid="review-next-footer"
                  >
                    <span class="rnf-label">{{ step4FooterState.label }}</span>
                    <div class="rnf-actions">
                      <button
                        v-for="act in step4FooterActions"
                        :key="'foot-' + act.key"
                        type="button"
                        class="btn small"
                        :class="step5BtnClasses(act.tone)"
                        :data-testid="'review-footer-' + act.key"
                        :disabled="step4ActionDisabled(act.key)"
                        @click="onStep4Action(act.key)"
                      >{{ step4ActionLabel(act) }}</button>
                    </div>
                  </div>
                </div>
              </template>
              <div v-else-if="!showReviewLoadingCard && !isItemUnstarted && !runningStepProgress" class="inline-callout neutral" style="margin-top: 10px">
                <span>
                  {{ reviewLocked ? '历史交付项未生成 review.md。' : '尚未生成 AI 代码评审报告（review.md）。可对照 Spec 与源码自动检视缺陷与边界风险。' }}
                </span>
                <button
                  v-if="!reviewLocked && canManualReview && guidance?.modelConfigured && canBacklog"
                  type="button"
                  class="btn small primary"
                  data-testid="btn-ai-review-panel"
                  :disabled="aiBusy || busy || reviewStepDoing"
                  @click="runAIReview"
                >{{ (aiActionType === 'review' || reviewStepDoing) ? 'AI 评审中…' : '立即执行 AI 代码评审' }}</button>
              </div>
            </div>
          </template>

          <!-- STEP 5 · Verify 验收与打 tag -->
          <template v-else-if="activeStep === 'verify'">
            <div class="sp-head">
              <h4>STEP 5 · Verify & Tag 验收交付闸</h4>
              <span
                class="tag"
                :class="item.tag || item.run === 'tagged' || item.run === 'published' ? 't-ok' : (step5Gate.gateBlock ? (step5Gate.gateBlock.tone === 'info' ? 't-info' : step5Gate.gateBlock.tone === 'err' ? 't-err' : 't-warn') : (waitingForTag || item.run === 'verified' ? 't-warn' : 't-gray'))"
                style="font-size: 10px"
              >
                {{ item.tag ? '已打 ' + item.tag : (item.run === 'published' ? '已发布' : (step5Gate.gateBlock ? '待评审放行' : (waitingForTag || item.run === 'verified' ? '等待验收打 tag' : '待机器执行完成'))) }}
              </span>
            </div>

            <div class="verify-summary-box" :class="'step5-phase-' + step5Gate.phase" data-testid="step5-verify-box">
              <div
                v-if="step5Gate.gateBlock"
                class="inline-callout"
                :class="step5Gate.gateBlock.tone"
                data-testid="step5-gate-block"
                style="margin-bottom: 10px"
              >
                <span>
                  {{ step5Gate.gateBlock.message }}<template v-if="(step5Gate.gateBlock.kind === 'review_blocked' || step5Gate.gateBlock.kind === 'review_rework') && reviewSummary">（{{ reviewSummary }}）</template>
                </span>
                <button
                  type="button"
                  class="btn small primary step5-cta-primary"
                  data-testid="step5-gate-back-btn"
                  @click="selectStep(step5Gate.gateBlock.backStep)"
                >{{ step5Gate.gateBlock.backLabel }}</button>
              </div>
              <div class="step5-summary-copy">
                <template v-if="step5Gate.phase === 'tagged'">
                  本工作项已通过验收并固化版本 <b>{{ item.tag || item.version }}</b>，可前往项目发布编排纳入批次发布，或前往验证页复核验收证据。
                </template>
                <template v-else-if="step5Gate.gateBlock">
                  {{ step5Gate.gateBlock.message }}
                </template>
                <template v-else-if="step5Gate.phase === 'ready'">
                  <template v-if="repair">机器修复已完成，请前往验证页重验 <b>{{ repair.check }}</b> 并确认打 tag。</template>
                  <template v-else>自动化链路（生成、收敛、提交、测试、AI 代码评审、构建）已全部完成，请前往验证页验收并打 tag 进发布池。</template>
                </template>
                <template v-else>
                  完成准入、方案与自动化执行链路（测试、AI 代码评审、构建产物）后，将解锁验证页人工验收与打 tag 固化动作。
                </template>
              </div>

              <div class="row wrap" style="gap: 6px; margin-bottom: 10px">
                <span v-if="latestCommitNo" class="achip"><b>{{ latestCommitNo }}</b> 当前提交</span>
                <span v-if="item.tag" class="achip" style="border-color: var(--line-ok)"><b style="color:var(--ok-tx)">{{ item.tag }}</b> 固化 Tag</span>
                <span v-if="testResult" class="achip" :style="'border-color:' + (testResult.pass === testResult.total ? 'var(--line-ok)' : 'var(--line-err)')">
                  <b :style="{ color: testResult.pass === testResult.total ? 'var(--ok)' : 'var(--err)' }">{{ testResult.pass }}/{{ testResult.total }}</b>
                  {{ testResult.scope === 'scaffold' ? '脚手架通过' : '测试通过' }}
                </span>
                <span v-if="buildDigest" class="achip" :title="buildDigest"><b>{{ buildDigest.slice(0, 19) }}…</b> 镜像摘要</span>
                <span v-if="deployURL" class="achip"><b style="color: var(--info)">{{ deployURL }}</b> 预览地址</span>
              </div>

              <div class="step5-actions" data-testid="step5-actions">
                <button
                  v-if="step5Gate.showOrch"
                  type="button"
                  class="btn small"
                  :class="step5BtnClasses(step5Gate.orchTone)"
                  data-testid="step-tag-orch-btn"
                  @click="openReleaseOrch"
                >{{ step5Gate.orchLabel }}</button>
                <button
                  v-if="step5Gate.showBackToImplement"
                  type="button"
                  class="btn small"
                  :class="step5BtnClasses(step5Gate.backToImplementTone)"
                  data-testid="step-tag-back-implement-btn"
                  @click="selectStep(step5Gate.backTargetStep || 'implement')"
                >{{ step5Gate.backToImplementLabel }}</button>
                <button
                  v-if="deliveryUnit && step5Gate.verifyTone !== 'none'"
                  type="button"
                  class="btn small"
                  :class="step5BtnClasses(step5Gate.verifyTone)"
                  data-testid="step-tag-verify-btn"
                  @click="openVerification"
                >{{ step5Gate.verifyLabel }}</button>
                <button
                  v-if="step5Gate.showProjects"
                  type="button"
                  class="btn small"
                  :class="step5BtnClasses(step5Gate.projectsTone)"
                  data-testid="step-tag-projects-btn"
                  @click="openProjectsPool"
                >{{ step5Gate.projectsLabel }}</button>
                <button type="button" class="btn small step5-aux-btn" @click="assistOpen = true">在协作抽屉记录验收意见</button>
                <a
                  v-if="gitlabAuditUrl"
                  :href="gitlabAuditUrl"
                  target="_blank"
                  rel="noopener"
                  class="btn small gitlab-pill step5-aux-btn"
                  data-testid="item-gitlab-audit-link"
                >查看 GitLab specs/{{ item.id }}/audit.md ↗</a>
              </div>
            </div>
          </template>
        </div>
      </div>

      <!-- 结构化规格交付面板（仅支持 Go 分层规格交付的工作项显示，常规项不占空间） -->
      <div v-if="specEligible && !repairCode" ref="specSectionEl">
        <SpecDeliveryPanel
          :key="itemKey"
          :current="specCurrent"
          :base="codeBase"
          :base-spec="specDelivery.baseSpec"
          :history="specDelivery.history || []"
          :approved-design="approvedDesign"
          :can-edit="canEditSpec"
          :can-review="canBuild"
          :locked="specLocked"
          :failed="specFailed"
          :busy="busy || specLoading || !!specError"
          :submit-action="updateSpecDelivery"
          @edit-code="openCode"
        />
      </div>
      <div v-if="specError" class="card row wrap" role="status">
        <span class="small">规格交付读取失败：{{ specError }}</span>
        <button type="button" class="btn small" :disabled="specLoading" @click="specReload++">重试</button>
      </div>

      <!-- 区域 3：底部折叠式「工作项审计事实流（N 条）」，默认紧凑一行，展开后全量审计 -->
      <div class="card facts-accordion" data-testid="item-facts-accordion">
        <div class="ch facts-head" @click="factsOpen = !factsOpen">
          <span v-html="icon('layers', 12)" />
          <h3>这条工作项的账本事实</h3>
          <span class="small muted">{{ facts.length }} 条</span>
          <span v-if="!factsOpen && latestFact" class="facts-preview small muted">
            · 最新 #{{ latestFact.seq }} {{ factText(latestFact) }}<template v-if="factDetail(latestFact)">（{{ factDetail(latestFact) }}）</template> · {{ latestFact.actor }} · {{ latestFact.at }}
          </span>
          <span class="spacer" />
          <button
            type="button"
            class="btn small ghost"
            data-testid="toggle-item-facts"
            @click.stop="factsOpen = !factsOpen"
          >{{ factsOpen ? '收起事实流' : '展开事实流' }}</button>
        </div>

        <div v-if="factsOpen" class="facts-body">
          <div v-if="!facts.length" class="small muted">账本里还没有与它相关的事实。</div>
          <div v-for="f in facts" :key="f.seq" class="row fact-row">
            <span class="mono small" style="color: var(--tx-11); width: 42px; flex-shrink: 0">#{{ f.seq }}</span>
            <span class="tag t-gray" style="font-size: 9px; flex-shrink: 0">{{ f.type }}</span>
            <span class="muted" style="flex: 1; min-width: 0">
              {{ factText(f) }}<span v-if="factDetail(f)" class="mono small" style="color: var(--tx-11); margin-left: 6px">{{ factDetail(f) }}</span>
            </span>
            <span class="small muted" style="flex-shrink: 0">{{ f.actor }} · {{ f.at }}</span>
            <span v-if="f.actor === 'seed'" class="tag t-gray" style="font-size: 8px; flex-shrink: 0">演示数据</span>
          </div>
        </div>
      </div>
    </div>

    <ItemAssistDrawer
      v-if="assistOpen"
      :item-id="item.id"
      :pbc="item.pbc"
      :notes="notes"
      :guidance="guidance"
      :conversation-href="scopedDetail?.conversationHref || ''"
      :can-write="canBacklog"
      :can-run="canStart"
      :busy="busy"
      :ai-busy="aiBusy"
      :spec-locked="aiSpecLocked"
      :spec-locked-reason="specLockReason"
      @close="assistOpen = false"
      @updated="onAssistUpdated"
      @quick-admit-run="confirmAdmitAndRun(true)"
      @ai-specify="runAISpecify"
      @ai-plan="runAIPlan"
      @focus-clarify="selectStep('clarify')"
      @clarify-submitted="onDrawerClarifySubmitted"
      @open-spec="scrollToSpec"
      @verify="openVerification"
      @run="run"
    />

    <BacklogItemEditModal
      :open="editModalOpen"
      :item="editableCurrentItem"
      :unit-id="item.pbc"
      @close="editModalOpen = false"
    />

    <BacklogItemDeleteModal
      :open="deleteModalOpen"
      :item="item"
      :unit-id="item.pbc"
      :cascade-tasks="subTasks"
      @close="deleteModalOpen = false"
      @deleted="onCurrentItemDeleted"
    />
  </div>
</template>

<style scoped>
.item-layout { display: block; min-width: 0; max-width: 100%; }
.item-layout.with-assist {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(280px, 340px);
  gap: 12px;
  align-items: start;
}
@media (max-width: 1080px) {
  .item-layout.with-assist { grid-template-columns: minmax(0, 1fr); }
}
@media (max-width: 1440px) {
  .item-layout.with-assist.drawer-open { grid-template-columns: minmax(0, 1fr); }
}
.item-main { min-width: 0; max-width: 100%; display: flex; flex-direction: column; gap: 10px; }
.item-main > .card { margin-bottom: 0; }
.compact-card { padding: 11px 13px; }
.item-del-btn { color: var(--err-2); border-color: color-mix(in srgb, var(--line-err) 75%, var(--line-c)); }
.item-del-btn:hover { border-color: var(--err-2); background: var(--bg-err-soft); color: var(--err-2); }

/* 区域 1：顶部紧凑总控条 */
.item-control-bar { padding: 10px 13px; }
.icb-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px 10px;
}
.icb-identity {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 8px;
  min-width: 0;
}
.icb-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin-left: auto;
}
.icb-meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 8px;
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--line-e);
}
.icb-docs {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px;
}
.doc-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 7px;
  border-radius: 999px;
  border: 1px solid var(--line-c);
  background: var(--bg-el);
  color: var(--tx-2);
  font-size: 10.5px;
  cursor: pointer;
  transition: .14s;
}
.doc-pill:hover { border-color: var(--accent); color:var(--accent-tx2); }
.doc-pill.ready { border-color: var(--line-ok); background: var(--bg-ok-soft); }
.doc-pill-k { font-weight: 600; }
.doc-pill-v { color: var(--tx-8); font-size: 10px; }
.doc-pill.ready .doc-pill-v { color: var(--ok-tx); }
.icb-badges { display: flex; align-items: center; flex-wrap: wrap; gap: 5px; }
.stack-pill { font-size: 10px; cursor: help; max-width: 240px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.gitlab-pill { text-decoration: none; }
.compact-waiver { margin: 0; }

/* 区域 2：五步（STEP 1 ~ STEP 5）Tab 导航 + 统一详情面板（Gitee #IL2RJC） */
.step-workbench { padding: 11px 13px; }
.step-tablist {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 6px;
}
@media (max-width: 960px) {
  .step-tablist { grid-template-columns: repeat(3, minmax(0, 1fr)); }
}
@media (max-width: 560px) {
  .step-tablist { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
.step-tab {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  text-align: left;
  padding: 8px 9px;
  border-radius: 8px;
  border: 1px solid var(--line-c);
  border-bottom: 2.5px solid transparent;
  background: var(--bg-el);
  color: var(--tx-0);
  cursor: pointer;
  transition: border-color .15s, background-color .15s, transform .12s, box-shadow .15s;
}
.step-tab:hover {
  border-color: var(--line-hover);
  background: var(--bg-hover);
}
.step-tab.done { border-color: var(--line-ok); background: var(--bg-ok-soft); }
.step-tab.waiting { border-color: var(--line-warn); background: var(--bg-warn-soft); }
.step-tab.running { border-color: var(--line-info, var(--info)); background: var(--bg-info-soft); }
.step-tab.blocked { border-color: var(--line-err); background: var(--bg-err-soft); }
.step-tab.skipped { border-style: dashed; border-color: var(--line-c); background: var(--bg-el); opacity: 0.92; }
.step-tab.active {
  border-color: var(--accent);
  border-bottom-color: var(--accent);
  background: var(--bg-sel);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--accent) 35%, transparent);
}
.st-top {
  display: flex;
  justify-content: space-between;
  align-items: center;
  font-size: 9.5px;
  color: var(--tx-9);
}
.step-tab.active .st-idx { color:var(--accent-tx2); font-weight: 700; }
.st-mark { font-weight: 700; }
.step-tab.done .st-mark { color:var(--ok-tx); }
.step-tab.waiting .st-mark { color:var(--warn-2); }
.step-tab.running .st-mark { color: var(--info); }
.step-tab.blocked .st-mark { color:var(--err-2); }
.step-tab.skipped .st-mark { color: var(--tx-9); }
.st-name { font-size: 11.5px; font-weight: 600; color: var(--tx-1); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.st-worker {
  font-size: 9.5px;
  line-height: 1.3;
  color: var(--tx-6);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  min-width: 0;
  max-width: 100%;
}
.step-tab.active .st-worker { color: var(--accent-tx2); }
.st-foot { display: flex; align-items: center; justify-content: space-between; gap: 4px; min-width: 0; }
.st-sum { font-size: 10px; color: var(--tx-8); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; flex: 1; }
.st-artifact { font-size: 8.5px; padding: 0 4px; line-height: 15px; flex-shrink: 0; }

.step-panel {
  margin-top: 10px;
  padding-top: 10px;
  border-top: 1px solid var(--line-e);
}
.sp-head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 8px;
  margin-bottom: 8px;
  min-width: 0;
}
.sp-head h4 { margin: 0; font-size: 12.5px; font-weight: 600; color: var(--tx-1); }
.worker-attr-bar {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px 7px;
  min-width: 0;
  max-width: 100%;
}
.worker-attr-badge {
  font-size: 10px;
  font-weight: 600;
  flex: 0 0 auto;
}
.worker-attr-badge.t-purple {
  background: var(--bg-purple-soft);
  color: var(--purple);
  border-color: var(--line-purple);
}
.worker-attr-meta {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 2px;
  min-width: 0;
  max-width: 100%;
  overflow-wrap: anywhere;
}
.worker-attr-model {
  font-size: 10.5px;
  color: var(--tx-3);
  background: var(--bg-inset);
  border: 1px solid var(--line-f);
  border-radius: 4px;
  padding: 0 5px;
  max-width: 240px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* STEP 1 · Prepare 准入 5 项核查 */
.admit-checks-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(124px, 1fr));
  gap: 6px;
}
.admit-chk {
  min-width: 0;
  padding: 7px 8px;
  border-radius: 7px;
  border: 1px solid var(--line-c);
  background: var(--bg-inset);
}
.admit-chk.pass { border-color: var(--line-ok); background: var(--bg-ok-soft); }
.admit-chk.fail { border-color: var(--line-err); background: var(--bg-err-soft); }
.admit-chk.warn { border-color: var(--line-warn); background: var(--bg-warn-soft); }
.admit-chk.unknown { border-style: dashed; border-color: var(--line-c); background: var(--bg-inset); }
.ac-top { display: flex; align-items: center; gap: 4px; font-size: 11px; margin-bottom: 3px; }
.ac-ico { font-weight: 700; width: 12px; text-align: center; }
.admit-chk.pass .ac-ico { color:var(--ok-tx); }
.admit-chk.fail .ac-ico { color:var(--err-2); }
.admit-chk.warn .ac-ico { color:var(--warn-2); }
.admit-chk.unknown .ac-ico { color: var(--tx-8); }
.ac-detail { font-size: 10.5px; color: var(--tx-8); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.admit-summary-box {
  margin-top: 8px;
  padding: 8px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-e);
  background: var(--bg-inset);
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.suggest-box { margin: 4px 0 6px; }
.suggest-chip { font-family: var(--mono, monospace); font-size: 11px; }
.suggest-chip.on {
  border-color: var(--accent);
  color:var(--accent-tx2);
  background: var(--bg-sel);
}

/* STEP 1 / 3 / 4 Markdown 渲染区 */
.step-md-body {
  max-height: 360px;
  max-width: 100%;
  min-width: 0;
  overflow: auto;
  overflow-wrap: anywhere;
  border: 1px solid var(--line-e);
  border-radius: 8px;
  padding: 10px 14px;
  background: var(--bg-panel);
}
.step-md-body :deep(table) {
  display: block;
  max-width: 100%;
  overflow-x: auto;
}
.step-md-body :deep(pre) {
  max-width: 100%;
  overflow-x: auto;
}
.sp-empty {
  padding: 14px 16px;
  border-radius: 8px;
  border: 1px dashed var(--line-c);
  background: var(--bg-inset);
}
.sp-empty-title { font-size: 12.5px; font-weight: 600; color: var(--tx-1); margin-bottom: 4px; }

/* STEP 2 澄清 */
.inline-callout {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  padding: 8px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-c);
  background: var(--bg-inset);
  font-size: 12px;
  margin-bottom: 8px;
}
.inline-callout.ok { border-color: var(--line-ok); background: var(--bg-ok-soft); }
.inline-callout.warn { border-color: var(--line-warn); background: var(--bg-warn-soft); }
/* 五步「谁做的 / 模型 / 输入版本」记录条（Gitee #IL2RJC）：一条说明，不加卡片不加边框层级。 */
.stage-record {
  align-items: flex-start;
  margin-bottom: 10px;
}
.stage-record .small { line-height: 1.5; }
.stage-record .muted { flex-basis: 100%; }
/* 单步重跑条：一行按钮 + 一句后端原文理由。 */
.stage-rerun {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 10px;
}
/* Prepare 面板的 spec.md 半边：与准入核查分开说，用一条分隔线而不是第二个卡片。 */
.prepare-spec-half {
  margin-top: 12px;
  padding-top: 10px;
  border-top: 1px solid var(--line-e);
}
.clarify-active-box {
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid var(--accent);
  background: var(--bg-inset);
  margin-bottom: 10px;
}
.clarify-box textarea {
  width: 100%;
  resize: vertical;
  border: 1px solid var(--line-c);
  border-radius: 7px;
  background: var(--bg-editor);
  color: var(--tx-0);
  padding: 8px 10px;
  font: inherit;
  font-size: 12px;
}
.clarify-timeline { margin-top: 8px; display: flex; flex-direction: column; gap: 6px; }
.clarify-entry {
  padding: 8px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-e);
  background: var(--bg-inset);
}
.ce-head { display: flex; align-items: center; gap: 6px; }

/* STEP 3 子任务表 */
.subtasks-scroll { width: 100%; max-width: 100%; overflow-x: auto; }
.subtasks-tb { margin-top: 4px; width: 100%; min-width: 480px; }
.subtask-row { cursor: pointer; }
.subtask-row:hover { background: var(--bg-hover3); }

/* STEP 4 横向 7 格执行链路 + 证据条 + AI 评审动态加载卡（#IL289Z） */
.exec-steps-grid {
  display: grid;
  grid-template-columns: repeat(var(--exec-cols, 7), minmax(0, 1fr));
  gap: 6px;
}
@media (max-width: 1440px) {
  .item-layout.drawer-open .exec-steps-grid { grid-template-columns: repeat(4, minmax(0, 1fr)); }
}
@media (max-width: 1180px) {
  .exec-steps-grid { grid-template-columns: repeat(4, minmax(0, 1fr)); }
}
@media (max-width: 760px) {
  .exec-steps-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
@keyframes reviewPulse {
  0%, 100% { opacity: 1; transform: scale(1); }
  50% { opacity: 0.42; transform: scale(0.84); }
}
@keyframes reviewSpin {
  to { transform: rotate(360deg); }
}
.exec-cell,
.exec-cell.tl-item {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 7px 8px;
  border-radius: 7px;
  border: 1px solid var(--line-c);
  background: var(--bg-inset);
  min-width: 0;
}
.exec-cell.done { border-color: var(--line-ok); background: var(--bg-ok-soft); }
.exec-cell.doing {
  border-color: var(--line-info, var(--info));
  background: var(--bg-info-soft);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--info) 30%, transparent);
}
.exec-cell.blocked { border-color: var(--line-err); background: var(--bg-err-soft); }
.exec-cell.skipped {
  border-style: dashed;
  border-color: var(--line-c);
  background: var(--bg-el);
  opacity: 0.88;
}
.exec-cell.human { border-color: var(--line-warn); background: var(--bg-warn-soft); }
.ec-top { display: flex; align-items: center; gap: 4px; min-width: 0; }
.ec-dot { font-size: 11px; font-weight: 700; width: 13px; text-align: center; flex-shrink: 0; color: var(--tx-9); }
.exec-cell.done .ec-dot { color:var(--ok-tx); }
.exec-cell.doing .ec-dot { color: var(--info); animation: reviewPulse 1.4s ease-in-out infinite; }
.exec-cell.blocked .ec-dot { color:var(--err-2); }
.exec-cell.skipped .ec-dot { color: var(--tx-9); }
.exec-cell.human .ec-dot { color:var(--warn-2); }
.ec-name { font-size: 11px; font-weight: 600; color: var(--tx-1); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; flex: 1; }
.ec-worker {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  max-width: 100%;
  overflow: hidden;
  font-size: 9.5px;
  line-height: 1.35;
}
.ec-worker-name {
  color: var(--tx-5);
  font-weight: 500;
  white-space: nowrap;
  flex-shrink: 0;
}
.ec-worker-model {
  font-size: 9px;
  color: var(--info);
  background: var(--bg-info-soft);
  border: 1px solid var(--line-info);
  border-radius: 4px;
  padding: 0 4px;
  min-width: 0;
  flex: 0 1 auto;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ec-desc {
  font-size: 10px;
  color: var(--tx-8);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ec-desc.ec-desc-live {
  white-space: normal;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  color: var(--info);
  line-height: 1.35;
}
.ec-time { font-size: 9.5px; color: var(--tx-11); }

.review-loading-card {
  padding: 12px 14px;
  border-radius: 8px;
  border: 1px solid var(--line-info, var(--info));
  background: var(--bg-info-soft);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--info) 20%, transparent);
}
.rlc-head {
  display: flex;
  align-items: center;
  gap: 10px;
}
.rlc-spinner {
  width: 16px;
  height: 16px;
  border-radius: 50%;
  border: 2px solid color-mix(in srgb, var(--info) 28%, transparent);
  border-top-color: var(--info);
  flex-shrink: 0;
  animation: reviewSpin 0.9s linear infinite;
}
.rlc-copy {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 3px;
}
.rlc-title {
  font-size: 12.5px;
  font-weight: 700;
  color: var(--info);
}
.rlc-sub {
  font-size: 11.5px;
  color: var(--tx-4);
  line-height: 1.45;
  overflow-wrap: anywhere;
}
.rlc-badge {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  flex-shrink: 0;
}
.rlc-pulse-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  animation: reviewPulse 1.3s ease-in-out infinite;
}

.evidence-strip {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 8px;
  padding: 7px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-e);
  background: var(--bg-inset);
}

.inline-callout.err {
  border-color: var(--line-err);
  background: var(--bg-err-soft);
}
.inline-callout.info {
  border-color: var(--line-info, var(--info));
  background: var(--bg-info-soft);
}

/* STEP 4 状态说明与评审后全态下一步引导条（#IL29EY，兼顾亮/暗双主题对比度与换行） */
.step4-status-note {
  margin-bottom: 8px;
  font-size: 11.5px;
  line-height: 1.5;
}
.step4-status-note.ok {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 10px;
  border-radius: 999px;
  background: var(--bg-ok-soft);
  border: 1px solid var(--line-ok);
  color: var(--ok-tx);
  font-weight: 500;
}
.step4-status-note.err {
  color: var(--err-2);
}
.step4-status-note.neutral {
  color: var(--tx-6);
}
.step4-next-callout {
  padding: 10px 12px;
  gap: 10px 12px;
  align-items: center;
  line-height: 1.55;
}
.step4-next-copy {
  flex: 1 1 280px;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--tx-2);
  font-size: 12px;
}
.step4-next-callout.info .step4-next-copy {
  color: var(--info);
  font-weight: 500;
}
.step4-next-callout.warn .step4-next-copy {
  color: var(--warn-2);
}
.step4-next-spinner {
  width: 14px;
  height: 14px;
}
.step4-next-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 7px;
  flex-shrink: 0;
}
.review-doc-card.has-footer .step-md-body {
  border-bottom: 0;
  border-bottom-left-radius: 0;
  border-bottom-right-radius: 0;
}
.review-next-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px 10px;
  padding: 8px 12px;
  border: 1px solid var(--line-e);
  border-top: 0;
  border-radius: 0 0 8px 8px;
  background: var(--bg-inset);
}
.review-next-footer.ok {
  border-color: var(--line-ok);
  border-top: 1px solid color-mix(in srgb, var(--line-ok) 65%, var(--line-e));
  background: var(--bg-ok-soft);
}
.review-next-footer.warn {
  border-color: var(--line-warn);
  border-top: 1px solid color-mix(in srgb, var(--line-warn) 65%, var(--line-e));
  background: var(--bg-warn-soft);
}
.review-next-footer.err {
  border-color: var(--line-err);
  border-top: 1px solid color-mix(in srgb, var(--line-err) 65%, var(--line-e));
  background: var(--bg-err-soft);
}
.review-next-footer.neutral {
  border-color: var(--line-c);
  border-top: 1px solid var(--line-e);
  background: var(--bg-inset);
}
.review-next-footer.timeline-footer {
  margin-top: 6px;
  border-top: 1px solid var(--line-e);
  border-radius: 8px;
}
.review-next-footer.timeline-footer.ok {
  border-top-color: var(--line-ok);
}
.review-next-footer.timeline-footer.warn {
  border-top-color: var(--line-warn);
}
.review-next-footer.timeline-footer.neutral {
  border-top-color: var(--line-c);
}
.rnf-label {
  font-size: 11.5px;
  font-weight: 600;
  color: var(--tx-4);
}
.review-next-footer.ok .rnf-label {
  color: var(--ok-tx);
}
.review-next-footer.warn .rnf-label {
  color: var(--warn-2);
}
.review-next-footer.err .rnf-label {
  color: var(--err-2);
}
.rnf-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin-left: auto;
}
.rework-callout {
  flex-direction: column;
  align-items: stretch;
  gap: 8px;
}
.rework-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
}
.rework-title {
  font-size: 12.5px;
  font-weight: 700;
  color:var(--err-2);
}
.rework-title.info {
  color: var(--info);
}
.rework-log-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding-top: 6px;
  border-top: 1px dashed var(--line-c);
  font-size: 11px;
  color: var(--tx-4);
}
.rework-log-item {
  display: flex;
  gap: 8px;
  align-items: baseline;
}
.rework-input-row {
  display: flex;
  gap: 6px;
}
.rework-input {
  flex: 1;
  min-width: 0;
  height: 30px;
  padding: 0 10px;
  border-radius: 6px;
  border: 1px solid var(--line-c);
  background: var(--bg-editor);
  color: var(--tx-0);
  font: inherit;
  font-size: 12px;
}
.rework-input:focus {
  outline: none;
  border-color: var(--accent);
}

/* STEP 5 验收打 tag（#IL28FD：主/次/辅三级视觉层级，兼顾亮色与暗色主题对比度） */
.verify-summary-box {
  padding: 12px 14px;
  border-radius: 8px;
  border: 1px solid var(--line-e);
  background: var(--bg-inset);
}
.step5-summary-copy {
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--tx-2);
  margin-bottom: 10px;
}
.step5-summary-copy b {
  color: var(--tx-1);
}
.step5-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 2px;
}
.step5-cta-primary {
  padding: 5px 13px;
  font-weight: 650;
  color: #1a1207;
  box-shadow: 0 1px 2px color-mix(in srgb, var(--accent-deep) 24%, transparent);
  transition: filter .15s, border-color .15s, box-shadow .15s, transform .12s;
}
.step5-cta-primary:hover:not(:disabled) {
  color: #1a1207;
  filter: brightness(1.06);
  border-color: var(--accent-deep);
  box-shadow: 0 3px 10px color-mix(in srgb, var(--accent-deep) 30%, transparent);
  transform: translateY(-0.5px);
}
.step5-cta-primary:active:not(:disabled) {
  transform: translateY(0);
  filter: brightness(0.98);
}
.step5-cta-primary:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
}
.step5-cta-secondary {
  padding: 5px 12px;
  border-color: color-mix(in srgb, var(--accent) 55%, var(--line-accent));
  background: var(--bg-accent-soft);
  color: var(--accent-tx2);
  font-weight: 600;
  transition: background-color .15s, border-color .15s, color .15s, box-shadow .15s, transform .12s;
}
.step5-cta-secondary:hover:not(:disabled) {
  border-color: var(--accent);
  background: var(--bg-accent-soft2);
  color: var(--accent-tx3);
  box-shadow: 0 2px 8px color-mix(in srgb, var(--accent) 18%, transparent);
  transform: translateY(-0.5px);
}
.step5-cta-secondary:active:not(:disabled) {
  transform: translateY(0);
}
.step5-cta-secondary:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
}
.step5-aux-btn {
  background: var(--bg-el);
  border-color: var(--line-c);
  color: var(--tx-6);
}
.step5-aux-btn:hover:not(:disabled) {
  background: var(--bg-hover);
  border-color: var(--line-hover);
  color: var(--tx-1);
}
.step5-aux-btn:focus-visible {
  outline: 2px solid var(--line-hover);
  outline-offset: 2px;
}

/* 区域 3：折叠式审计事实流 */
.facts-accordion { padding: 9px 13px; }
.facts-head {
  margin-bottom: 0;
  cursor: pointer;
  gap: 6px;
  align-items: center;
}
.facts-preview {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 55%;
}
.facts-body {
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--line-e);
  max-height: 320px;
  overflow: auto;
}
.fact-row {
  padding: 5px 0;
  border-bottom: 1px solid var(--line-e);
  font-size: 11.5px;
  gap: 6px;
}
.fact-row:last-child { border-bottom: 0; }
</style>
