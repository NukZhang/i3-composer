<script setup>
import { computed, onUnmounted, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import SpecDeliveryPanel from '../components/SpecDeliveryPanel.vue';
import ItemIssueSource from '../components/ItemIssueSource.vue';
import ItemAssistDrawer from '../components/ItemAssistDrawer.vue';
import { S, refresh, toast, unitById, openSuperAgent, buildConversationURL } from '../store.js';
import { api } from '../api.js';
import { WORKER_NAME, isWaitingForTag, deriveStep5Gate, deriveStep4NextAction } from '../derive.js';
import { icon } from '../icons.js';
import { md2html } from '../md.js';
import { formatLocalTime } from '../sessionClient.js';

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
const clarifyReply = ref('');
const latestAISpec = computed(() => notes.value.findLast((n) => (n.kind === 'ai' || n.kind === 'system') && n.action === 'ai_specify') || null);
const latestAIPlan = computed(() => notes.value.findLast((n) => (n.kind === 'ai' || n.kind === 'system') && n.action === 'ai_plan') || null);
const latestAIReview = computed(() => notes.value.findLast((n) => n.kind === 'ai' && n.action === 'ai_review') || null);
const clarifyAnswers = computed(() => notes.value.filter((n) => ['clarify_answer', 'clarify_auto_resolved', 'clarify_check'].includes(n.action)));
const clarifyHistory = computed(() => notes.value.filter((n) =>
  ['clarify_answer', 'clarify_auto_resolved', 'clarify_check'].includes(n.action)
  || ((n.kind === 'ai' || n.kind === 'system') && n.action === 'ai_specify' && n.questions?.length)));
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
const waivers = computed(() => (admit.value && admit.value.waivers) || []);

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
const selectedDataSet = computed(() => new Set(
  fix.value.data.split(/[\n,，、;；]/).map((s) => s.trim()).filter(Boolean),
));

// STEP 0 准入 5 项核查表：全部据实投影自服务端 admit / guidance / currentInputs，不伪造通过。
const admitChecklist = computed(() => {
  const missingKeys = new Set(guidance.value?.suggestions?.missingKeys || []);
  const reasonsText = displayRejectLines.value.join('\n');
  const inputs = admitInputs.value || {};
  const admitted = admit.value?.st === 'admitted' || guidance.value?.pipeline?.[0]?.status === 'done';
  const backlogDoc = (guidance.value?.docs || []).find((d) => d.key === 'backlog');

  const targetFail = missingKeys.has('target') || reasonsText.includes('目标可断言');
  const dataFail = missingKeys.has('data') || reasonsText.includes('数据与权限');
  const ownerFail = missingKeys.has('owner') || reasonsText.includes('责任人');
  const scopeWaived = waivers.value.some((w) => w.includes('范围边界'));
  const ctxWaived = waivers.value.some((w) => w.includes('上下文齐备'));

  return [
    {
      key: 'target',
      label: '目标可断言',
      hard: true,
      state: targetFail ? 'fail' : ((inputs.accept?.length || admitted) ? 'pass' : 'pending'),
      detail: targetFail
        ? '缺少可断言验收口径'
        : (inputs.accept?.length ? `已填 ${inputs.accept.length} 条口径` : (admitted ? '采用单元人工 AT/PRD' : '待核查')),
    },
    {
      key: 'data',
      label: '数据与权限',
      hard: true,
      state: dataFail ? 'fail' : ((inputs.data?.length || admitted) ? 'pass' : 'pending'),
      detail: dataFail
        ? '缺少声明的库表/字段'
        : (inputs.data?.length ? inputs.data.slice(0, 3).join(', ') + (inputs.data.length > 3 ? ` 等 ${inputs.data.length} 项` : '') : (admitted ? '已放行' : '待核查')),
    },
    {
      key: 'owner',
      label: '责任人',
      hard: true,
      state: ownerFail ? 'fail' : (((inputs.acceptBy && inputs.complyBy) || admitted) ? 'pass' : 'pending'),
      detail: ownerFail
        ? '需指定验收人与合规背责人'
        : ((inputs.acceptBy || inputs.complyBy) ? `${inputs.acceptBy || '—'} / ${inputs.complyBy || '—'}` : (admitted ? '已指定' : '待核查')),
    },
    {
      key: 'scope',
      label: '范围边界',
      hard: false,
      state: scopeWaived ? 'warn' : (subTasks.value.length ? 'pass' : (admitted ? 'pass' : 'unknown')),
      detail: scopeWaived
        ? '未拆任务（waiver）'
        : (subTasks.value.length ? `已拆 ${subTasks.value.length} 条子任务` : (admitted ? '软项已通过' : '判不了')),
    },
    {
      key: 'context',
      label: '上下文齐备',
      hard: false,
      state: ctxWaived ? 'warn' : (backlogDoc?.ready ? 'pass' : (admitted ? 'pass' : 'unknown')),
      detail: ctxWaived
        ? '缺少 Backlog（waiver）'
        : (backlogDoc?.ready ? `Backlog ${backlogDoc.version}` : (admitted ? '软项已通过' : '待建 Backlog')),
    },
  ];
});

// 紧凑架构栈标签：把原来的多行大提示框压缩为带 title 悬浮详情的 1 枚胶囊。
const stackChipLabel = computed(() => {
  const sn = guidance.value?.stackNotice;
  if (!sn?.message) return '';
  const names = (sn.declared || []).join(' + ');
  if (sn.mismatch) return names ? `${names} · 沙箱差异` : '架构栈差异';
  return names ? `${names} 就绪` : '架构栈就绪';
});

// 阶段 Tab 导航（STEP 0 ~ STEP 5）：交互切换并自动定位最有价值的阶段。
const fallbackPipeline = [
  { key: 'admit', index: 0, label: '准入预检', status: 'pending', summary: '待预检' },
  { key: 'specify', index: 1, label: 'Specify 规格', status: 'pending', summary: '待生成' },
  { key: 'clarify', index: 2, label: 'Clarify 澄清', status: 'pending', summary: '按需触发' },
  { key: 'plan', index: 3, label: 'Plan & Tasks', status: 'pending', summary: '待方案' },
  { key: 'implement', index: 4, label: 'Implement 测试', status: 'pending', summary: '待执行' },
  { key: 'tag', index: 5, label: 'Verify & Tag', status: 'pending', summary: '交付闸' },
];
const pipelineStages = computed(() => (guidance.value?.pipeline?.length ? guidance.value.pipeline : fallbackPipeline));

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
const showReviewLoadingCard = computed(() => reviewStepDoing.value || (!latestAIReview.value && isItemRunning.value));
const reworkCount = computed(() => guidance.value?.reworkCount || 0);
const reworkReason = computed(() => guidance.value?.reworkReason || '');
const reworkRunning = computed(() => !!guidance.value?.reworkRunning);
const reworkStage = computed(() => guidance.value?.reworkStage || '');
const reworkLogs = computed(() => notes.value
  .filter((n) => ['review_rework', 'ai_rework_progress', 'ai_rework_patched', 'ai_rework_passed', 'ai_rework_error', 'ai_rework_limit'].includes(n.action))
  .slice(-6));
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
    case 'admit':
      if (needsInputs.value || guidancePendingAdmit.value) return { text: '待补', cls: 't-warn' };
      return null;
    case 'specify':
      if (latestAISpec.value || specCurrent.value?.docs?.spec) return { text: 'spec.md', cls: 't-ok' };
      if (stageEvidence.value?.specify) return { text: '基线快照', cls: 't-gray' };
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
      if (latestAIPlan.value || specCurrent.value?.docs?.plan) return { text: 'plan.md', cls: 't-ok' };
      if (subTasks.value.length) return { text: `${subTasks.value.length} 任务`, cls: 't-gray' };
      if (stageEvidence.value?.plan) return { text: '基线方案', cls: 't-gray' };
      return null;
    case 'implement':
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
    case 'tag':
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

const activeStep = ref('implement');
let userPickedStepForKey = '';

function computeDefaultStep() {
  const pd = pendingDecision.value;
  if (pd?.kind === 'ai_clarify' || pd?.kind === 'clarification') return 'clarify';
  if (needsInputs.value || guidancePendingAdmit.value || pd?.kind === 'admit') return 'admit';
  if (pd?.kind === 'ai_plan_ready' || pd?.kind === 'plan_review' || pd?.kind === 'plan_revise') return 'plan';
  if (['review_rework', 'rework_pending', 'review_recheck', 'rework_running', 'review_running'].includes(pd?.kind) || reworkRunning.value || reviewStepDoing.value) return 'implement';
  if (latestAIReview.value || ['running', 'blocked', 'failed'].includes(item.value?.run)) return 'implement';
  if (waitingForTag.value || item.value?.run === 'verified' || item.value?.tag || ['tagged', 'published'].includes(item.value?.run)) return 'tag';
  if (latestAIPlan.value) return 'plan';
  if (latestAISpec.value) return 'specify';
  return 'specify';
}

watch(
  [itemKey, () => scopedDetail.value?.item?.id, () => pendingDecision.value?.kind, needsInputs, waitingForTag, () => !!latestAIReview.value],
  ([key], [prevKey]) => {
    if (key !== prevKey) {
      userPickedStepForKey = '';
    }
    if (userPickedStepForKey !== key) {
      activeStep.value = computeDefaultStep();
    }
  },
  { immediate: true },
);

function selectStep(stepKey) {
  userPickedStepForKey = itemKey.value;
  activeStep.value = stepKey;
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
  const list = fix.value.data.split(/[\n,，、;；]/).map((s) => s.trim()).filter(Boolean);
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
      selectStep('implement');
    }
  } catch (e) {
    toast(e.message, 'err');
    // 被准入挡下时，直接切到 STEP 0 并把补录表单摊出来。
    if (key === itemKey.value && e.status === 400 && /准入/.test(e.message) && !/待确认项/.test(e.message)) {
      selectStep('admit');
      if (!fixing.value) toggleFix();
    }
  }
  busy.value = false;
  await refresh();
}

async function submitFix() {
  if (busy.value || !canEditInputs.value) return;
  const body = {
    accept: fix.value.accept === originalFix.accept ? [] : fix.value.accept.split('\n').map((s) => s.trim()).filter(Boolean),
    data: fix.value.data === originalFix.data ? [] : fix.value.data.split(/[\n,，、]/).map((s) => s.trim()).filter(Boolean),
    acceptBy: fix.value.acceptBy === originalFix.acceptBy ? '' : fix.value.acceptBy.trim(),
    complyBy: fix.value.complyBy === originalFix.complyBy ? '' : fix.value.complyBy.trim(),
  };
  if (!body.accept.length && !body.data.length && !body.acceptBy && !body.complyBy) {
    toast('至少补一项再提交', 'err');
    return;
  }
  const { id, pbc } = item.value;
  const key = itemKey.value;
  busy.value = true;
  try {
    await api.admitInputs(id, body, pbc);
    toast('准入输入已保存', 'ok');
    if (key === itemKey.value) fixing.value = false;
  } catch (e) {
    toast(e.message, 'err');
  }
  busy.value = false;
  await refresh();
}

async function confirmAdmitAndRun(fromQuick = false) {
  if (busy.value || !canStart.value || !canEditInputs.value) return;
  if (fromQuick && !fixing.value) fillFixFromProjection(true);
  const accept = fix.value.accept.split('\n').map((s) => s.trim()).filter(Boolean);
  const data = fix.value.data.split(/[\n,，、;；]/).map((s) => s.trim()).filter(Boolean);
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
      selectStep('implement');
    }
  } catch (e) {
    toast(e.message, 'err');
    if (key === itemKey.value) {
      selectStep('admit');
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
  const { id, pbc } = item.value;
  const key = itemKey.value;
  try {
    const res = await api.itemAssist(id, { action: 'ai_specify' }, pbc);
    if (key === itemKey.value) selectStep('specify');
    const qCount = res?.questions?.length || 0;
    toast(`AI（${res.model}）已生成 spec.md${qCount ? `，并提出 ${qCount} 个待澄清问题` : ''}`, 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = false;
  }
}

async function submitClarifyAnswer(autoPlan = true) {
  const answer = clarifyReply.value.trim();
  if (!answer || aiBusy.value || !canBacklog.value || aiSpecLocked.value || !item.value) return;
  aiBusy.value = true;
  const { id, pbc } = item.value;
  const key = itemKey.value;
  try {
    const res = await api.itemAssist(id, {
      action: 'clarify_answer',
      text: answer,
      autoPlan,
    }, pbc);
    clarifyReply.value = '';
    if (res?.planGenerated) {
      if (key === itemKey.value) selectStep('plan');
      toast('澄清决定已落账，AI 已生成方案与任务（plan.md）', 'ok');
    } else {
      toast('澄清决定已落账，可继续点击「AI 生成方案与任务」推进', 'ok');
    }
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = false;
  }
}

async function runAIPlan() {
  if (aiBusy.value || !canBacklog.value || aiSpecLocked.value || !item.value) return;
  aiBusy.value = true;
  const { id, pbc } = item.value;
  const key = itemKey.value;
  try {
    await api.itemAssist(id, { action: 'ai_plan' }, pbc);
    if (key === itemKey.value) selectStep('plan');
    toast('AI 已结合澄清与 AD 架构生成 plan.md 与任务清单', 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = false;
  }
}

async function runAIReview() {
  if (aiBusy.value || reviewBusy.value || reviewRunning.value || !canBacklog.value || reviewLocked.value || !item.value) return;
  aiBusy.value = true;
  reviewBusy.value = true;
  const { id, pbc } = item.value;
  const key = itemKey.value;
  if (key === itemKey.value) selectStep('implement');
  try {
    await api.itemAssist(id, { action: 'ai_review' }, pbc);
    if (key === itemKey.value) selectStep('implement');
    toast('AI 已完成 Spec Kit 代码评审（review.md）', 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    reviewBusy.value = false;
    aiBusy.value = false;
  }
}

async function startAIRework() {
  if (aiBusy.value || busy.value || reworkRunning.value || !canBacklog.value || !canBuild.value || reviewLocked.value || !item.value) return;
  aiBusy.value = true;
  const { id, pbc } = item.value;
  const key = itemKey.value;
  try {
    await api.itemAssist(
      id,
      { action: 'ai_rework', text: reworkNote.value.trim() },
      pbc,
    );
    reworkNote.value = '';
    if (key === itemKey.value) selectStep('implement');
    toast('已交回 AI 研发自动改代码、编译测试并自动复审（直到评审通过）', 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = false;
  }
}

async function handBackForRework(autoRun = false) {
  if (aiBusy.value || busy.value || !canBacklog.value || reviewLocked.value || !item.value) return;
  if (autoRun && !canBuild.value) {
    toast('当前角色无权发起交付重跑，将仅交回研发整改', 'warn');
    autoRun = false;
  }
  aiBusy.value = true;
  const { id, pbc } = item.value;
  const key = itemKey.value;
  try {
    const res = await api.itemAssist(
      id,
      { action: 'review_rework', text: reworkNote.value.trim(), autoRun },
      pbc,
    );
    reworkNote.value = '';
    if (key === itemKey.value) selectStep('implement');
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
  }
}

function onDrawerClarifySubmitted(res) {
  if (res?.planGenerated) {
    selectStep('plan');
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
  hasUnit: Boolean(deliveryUnit.value),
  hasProject: Boolean(deliveryUnit.value?.proj || S.projId),
}));

function step5BtnClasses(tone) {
  if (tone === 'primary') return ['primary', 'step5-cta-primary'];
  if (tone === 'secondary') return ['step5-cta-secondary'];
  return ['step5-aux-btn'];
}

// STEP 4 代码评审通过/完成后的全态下一步引导（#IL29EY）：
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

// review.md 报告底部紧凑呼应操作条仅在存在主/次按钮时展示；已打 tag 态附带「回到需求池继续下一条」方便连续推进。
const step4FooterActions = computed(() => {
  const actions = step4NextAction.value?.actions || [];
  const hasProminent = actions.some((a) => a.tone === 'primary' || a.tone === 'secondary');
  if (!hasProminent) return [];
  return actions.filter((a) => a.tone === 'primary' || a.tone === 'secondary' || a.key === 'projects');
});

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
    selectStep('tag');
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
  }
}

function step4ActionDisabled(key) {
  if (key === 'ai_rework' || key === 'hand_back_rework') {
    return aiBusy.value || busy.value;
  }
  return false;
}

function step4ActionLabel(act) {
  if (act.key === 'ai_rework' && aiBusy.value) return '启动 AI 整改中…';
  if (act.key === 'hand_back_rework' && aiBusy.value) return '交回处理中…';
  return act.label;
}

// 顶部总控条唯一主决策按钮：根据当前待决项与执行态动态给出，避免多处重复按钮。
const primaryAction = computed(() => {
  if (!hasWorkflow.value || !item.value) return null;
  const pd = pendingDecision.value;
  if (reworkRunning.value || pd?.kind === 'rework_running') {
    return { key: 'rework_running', label: 'AI 研发自动整改中…', disabled: true };
  }
  if (reviewStepDoing.value || pd?.kind === 'review_running') {
    return { key: 'review_running', label: 'AI 代码评审中…', disabled: true };
  }
  if (pd?.kind === 'review_rework' && canBacklog.value) {
    if (guidance.value?.modelConfigured && canBuild.value) {
      return { key: 'ai_rework', label: aiBusy.value ? '启动 AI 整改中…' : '交回 AI 研发自动整改', disabled: aiBusy.value || busy.value };
    }
    return { key: 'review_rework', label: aiBusy.value ? '交回处理中…' : '交回研发整改', disabled: aiBusy.value || busy.value };
  }
  if (pd?.kind === 'rework_pending') {
    if (guidance.value?.modelConfigured && canBacklog.value && canBuild.value) {
      return { key: 'ai_rework', label: aiBusy.value ? '启动 AI 整改中…' : '让 AI 研发自动整改并复审', disabled: aiBusy.value || busy.value };
    }
    return { key: 'run', label: '整改完成，重新发起', disabled: !canStart.value || busy.value };
  }
  if (pd?.kind === 'review_recheck' && guidance.value?.modelConfigured && canBacklog.value) {
    return { key: 'ai_review', label: aiBusy.value ? 'AI 复审中…' : '立即 AI 代码复审', disabled: aiBusy.value || busy.value };
  }
  if (pd?.kind === 'tag' || ((waitingForTag.value || item.value.run === 'verified') && !reviewNeedsRework.value && deliveryUnit.value)) {
    return { key: 'verify', label: '去验证页验收并打 tag', disabled: busy.value };
  }
  if (pd?.kind === 'ai_clarify') {
    return { key: 'focus_clarify', label: '去回答澄清问题', disabled: aiBusy.value };
  }
  if (pd?.kind === 'ai_plan_ready' && guidance.value?.modelConfigured && canBacklog.value) {
    return { key: 'ai_plan', label: aiBusy.value ? 'AI 生成中…' : 'AI 生成方案与任务', disabled: aiBusy.value || busy.value };
  }
  if (pd && ['clarification', 'plan_review', 'plan_revise'].includes(pd.kind)) {
    return { key: 'open_spec', label: pd.actions?.[0]?.label || '查看规格交付', disabled: busy.value };
  }
  if (!specFailed.value && ['idea', 'blocked', 'failed'].includes(item.value.run)) {
    if (pd?.kind === 'admit' && canEditInputs.value && !specCurrent.value && !repair.value) {
      return { key: 'focus_admit', label: '补齐准入并执行', disabled: busy.value };
    }
    return {
      key: 'run',
      label: item.value.run === 'idea' ? '发起直通' : '重新发起',
      disabled: !canStart.value || busy.value,
    };
  }
  return null;
});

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
  if (act.key === 'verify') {
    openVerification();
    return;
  }
  if (act.key === 'focus_clarify') {
    selectStep('clarify');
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
    if (activeStep.value === 'admit' && fixing.value && canStart.value) {
      confirmAdmitAndRun(false);
      return;
    }
    selectStep('admit');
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
  return st?.d || (state === 'done' ? '已完成' : '等待推进');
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

function formatMs(ms) {
  if (!ms) return '';
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)}s` : `${ms}ms`;
}

// 事实类型 → 人可以读懂的一句话。
function factText(f) {
  return {
    'item.created': '工作项创建',
    'item.updated': '工作项更新',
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

  <div v-else class="item-layout" :class="{ 'with-assist': assistOpen }">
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
              · 卡在 {{ ((item.steps || [])[item.step] || {}).n || '' }}：{{ item.blocked || '' }}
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
            >{{ aiBusy ? 'AI 推演中…' : (latestAISpec ? '重生成 Spec' : 'AI 生成 Spec') }}</button>
            <button
              v-if="hasWorkflow && guidance?.modelConfigured && canBacklog && !reviewLocked"
              type="button"
              class="btn small"
              data-testid="btn-ai-review"
              :disabled="aiBusy || busy || reviewStepDoing"
              @click="runAIReview"
            >{{ (aiBusy || reviewStepDoing) ? 'AI 评审中…' : 'AI 代码评审' }}</button>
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

      <!-- 区域 2：可点击 STEP 0 ~ STEP 5 阶段导航 + 统一阶段详情面板 -->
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
          <!-- STEP 0 · 准入预检 -->
          <template v-if="activeStep === 'admit'">
            <div class="sp-head">
              <h4>STEP 0 · 准入预检（5 项核查）</h4>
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

            <div class="admit-checks-grid" data-testid="admit-checklist">
              <div v-for="chk in admitChecklist" :key="chk.key" class="admit-chk" :class="chk.state">
                <div class="ac-top">
                  <span class="ac-ico">{{ chk.state === 'pass' ? '✓' : chk.state === 'fail' ? '✕' : chk.state === 'warn' ? '!' : '?' }}</span>
                  <b>{{ chk.label }}</b>
                  <span class="tag t-gray" style="font-size: 8.5px">{{ chk.hard ? '硬' : '软' }}</span>
                </div>
                <div class="ac-detail" :title="chk.detail">{{ chk.detail }}</div>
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
                <button v-if="canEditInputs" class="btn small" :disabled="busy || !scopedDetail" @click="toggleFix">
                  {{ fixing ? '收起补录' : '补输入' }}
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
                  核对下方预填值后，点击「确认并立即发起执行」将一次落账并启动交付；也可仅点击「补进账本」保存并重判。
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
                <label>数据范围（库表 / 字段，逗号或换行分隔）
                  <input v-model="fix.data" placeholder="fee.bill.amount, fee.bill.due_date" />
                </label>
                <div class="row" style="gap: 8px">
                  <label style="flex: 1">验收人<input v-model="fix.acceptBy" placeholder="BA 业务" /></label>
                  <label style="flex: 1">合规背责人<input v-model="fix.complyBy" placeholder="SA 系统" /></label>
                </div>
                <div class="row wrap" style="gap: 6px">
                  <button
                    v-if="hasWorkflow && canStart && ['idea', 'blocked', 'failed'].includes(item.run) && !specCurrent"
                    type="button"
                    class="btn primary small"
                    data-testid="confirm-admit-and-run"
                    :disabled="busy"
                    @click="confirmAdmitAndRun(false)"
                  >确认并立即发起执行</button>
                  <button
                    class="btn small"
                    :class="{ primary: !(hasWorkflow && canStart && ['idea', 'blocked', 'failed'].includes(item.run) && !specCurrent) }"
                    :disabled="busy"
                    @click="submitFix"
                  >补进账本</button>
                  <button type="button" class="btn small ghost" @click="assistOpen = true">在协作抽屉沟通</button>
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
              v-if="!aiSpecLocked && !needsInputs && !guidancePendingAdmit && (admit?.st === 'admitted' || pipelineStages[0]?.status === 'done') && !latestAISpec"
              class="inline-callout ok"
              style="margin-top: 8px"
            >
              <span>准入预检已通过，可前往 STEP 1 生成业务规格（<code>spec.md</code>）并梳理澄清问题。</span>
              <button type="button" class="btn small primary" @click="selectStep('specify')">前往 STEP 1 生成 Spec →</button>
            </div>
          </template>

          <!-- STEP 1 · Specify 规格 -->
          <template v-else-if="activeStep === 'specify'">
            <template v-if="latestAISpec">
              <div class="sp-head">
                <h4>STEP 1 · spec.md（{{ latestAISpec.model ? 'AI 规格文档' : '基线规格文档' }}）</h4>
                <span v-if="aiSpecLocked" class="tag t-gray" style="font-size: 10px" data-testid="spec-readonly-tag">已锁定 · 只读</span>
                <span class="small muted">
                  <template v-if="latestAISpec.model">
                    {{ latestAISpec.model }} · {{ latestAISpec.tokens }} tok · {{ formatMs(latestAISpec.ms) }}<template v-if="latestAISpec.at"> · {{ latestAISpec.at }}</template>
                  </template>
                  <template v-else>
                    确定性基线模板（未调用模型）<template v-if="latestAISpec.at"> · {{ latestAISpec.at }}</template>
                  </template>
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
                >{{ aiBusy ? 'AI 生成中…' : '重新生成 spec.md' }}</button>
              </div>
              <div
                v-if="aiSpecLocked"
                class="inline-callout neutral"
                data-testid="spec-readonly-banner"
              >
                <span>{{ specLockReason }}</span>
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
                v-else-if="!latestAIPlan"
                class="inline-callout ok"
              >
                <span><code>spec.md</code> 已就绪且无待澄清阻塞，可继续推进技术方案与任务拆解。</span>
                <button type="button" class="btn small primary" @click="selectStep('plan')">前往 STEP 3 生成方案与任务 →</button>
              </div>
              <div class="pv step-md-body" data-testid="item-ai-speckit-docs" v-html="md2html(latestAISpec.text)" />
            </template>

            <template v-else-if="specCurrent?.docs?.spec">
              <div class="sp-head">
                <h4>STEP 1 · spec.md（结构化规格）</h4>
                <span v-if="aiSpecLocked" class="tag t-gray" style="font-size: 10px" data-testid="spec-readonly-tag">已锁定 · 只读</span>
                <span class="spacer" />
                <button type="button" class="btn small" @click="copyMarkdown(specCurrent.docs.spec, 'spec.md')">复制 Markdown</button>
              </div>
              <div class="pv step-md-body" v-html="md2html(specCurrent.docs.spec)" />
            </template>

            <template v-else-if="stageEvidence?.specify">
              <div class="sp-head">
                <h4>{{ stageEvidence.specify.title }}</h4>
                <span class="tag t-gray" style="font-size: 10px" data-testid="spec-readonly-tag">已锁定 · 只读</span>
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
              </div>
              <div class="pv step-md-body" data-testid="item-stage-evidence-specify" v-html="md2html(stageEvidence.specify.markdown)" />
            </template>

            <div v-else class="sp-empty">
              <div class="sp-empty-title">
                {{ aiSpecLocked ? '交付前未生成独立 spec.md（规格已锁定 · 只读）' : '尚未生成工作项级 spec.md' }}
              </div>
              <div class="small muted">
                <template v-if="aiSpecLocked">
                  {{ specLockReason }}。本工作项已按单元级 <b>PRD / AD / Backlog</b> 口径推进交付，当前仅支持查阅历史文档。
                </template>
                <template v-else>
                  当前采用单元级 <b>PRD / AD / Backlog</b> 口径推进交付。你可以让 AI 结合 BRD、AD 架构与本工作项上下文，立即产出可审阅的 <code>spec.md</code> 与业务澄清问题。
                </template>
              </div>
              <div class="row wrap" style="gap: 8px; margin-top: 10px">
                <button
                  v-if="!aiSpecLocked && guidance?.modelConfigured && canBacklog"
                  type="button"
                  class="btn small primary"
                  data-testid="step-specify-gen-btn"
                  :disabled="aiBusy || busy"
                  @click="runAISpecify"
                >{{ aiBusy ? 'AI 正在生成 spec.md…' : '立即用 AI 生成 spec.md' }}</button>
                <span v-else-if="!aiSpecLocked" class="tag t-gray">当前未配置大模型，暂不可自动生成 spec.md</span>
                <button v-if="!aiSpecLocked" type="button" class="btn small" @click="assistOpen = true">有疑问？先在协作抽屉讨论</button>
                <button type="button" class="btn small" @click="openDoc({ key: 'prd' })">查看单元 PRD</button>
                <button type="button" class="btn small" @click="openDoc({ key: 'ad' })">查看单元 AD</button>
              </div>
            </div>
          </template>

          <!-- STEP 2 · Clarify 澄清 -->
          <template v-else-if="activeStep === 'clarify'">
            <div class="sp-head">
              <h4>STEP 2 · Clarify 业务澄清</h4>
              <span
                class="tag"
                :class="!aiSpecLocked && (pendingDecision?.kind === 'ai_clarify' || pendingDecision?.kind === 'clarification') ? 't-warn' : (aiSpecLocked && !clarifyHistory.length && stageEvidence?.clarify ? 't-gray' : 't-ok')"
                style="font-size: 10px"
              >{{ !aiSpecLocked && (pendingDecision?.kind === 'ai_clarify' || pendingDecision?.kind === 'clarification') ? '待你拍板' : (aiSpecLocked && !clarifyHistory.length && stageEvidence?.clarify ? '历史准入放行' : '口径无阻塞') }}</span>
              <span v-if="aiSpecLocked" class="tag t-gray" style="font-size: 10px" data-testid="clarify-readonly-tag">已锁定 · 只读</span>
              <span class="spacer" />
              <button type="button" class="btn small" @click="assistOpen = true">
                {{ aiSpecLocked ? '在协作抽屉查阅/讨论' : '对问题有疑问？协作抽屉追问 AI' }}
              </button>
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
                <div class="row wrap" style="gap: 8px; margin-top: 6px">
                  <button
                    type="button"
                    class="btn small primary"
                    data-testid="submit-clarify-and-plan"
                    :disabled="aiBusy || !clarifyReply.trim()"
                    @click="submitClarifyAnswer(true)"
                  >{{ aiBusy ? 'AI 正在结合澄清生成方案…' : '提交澄清回答并让 AI 生成方案' }}</button>
                  <button
                    type="button"
                    class="btn small"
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
                >{{ aiBusy ? 'AI 生成中…' : '立即用 AI 生成方案与任务' }}</button>
                <button type="button" class="btn small" @click="selectStep('plan')">前往 STEP 3 查看 →</button>
              </div>
            </div>

            <div v-else class="inline-callout ok">
              <span>当前业务口径无澄清阻塞{{ clarifyAnswers.length ? `，已记录 ${clarifyAnswers.length} 条澄清决策` : '' }}。</span>
              <div class="row wrap" style="gap: 6px">
                <button
                  v-if="!latestAISpec && guidance?.modelConfigured && canBacklog"
                  type="button"
                  class="btn small"
                  :disabled="aiBusy || busy"
                  @click="runAISpecify"
                >用 AI 检查并生成 Spec</button>
                <button
                  v-else-if="latestAISpec"
                  type="button"
                  class="btn small"
                  @click="selectStep('plan')"
                >前往 STEP 3 方案与任务 →</button>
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
            </div>
            <div v-else-if="stageEvidence?.clarify" style="margin-top: 8px">
              <div class="inline-callout neutral" data-testid="clarify-historical-banner">
                <span>{{ stageEvidence.clarify.source }}</span>
              </div>
              <div class="pv step-md-body" data-testid="item-stage-evidence-clarify" v-html="md2html(stageEvidence.clarify.markdown)" />
            </div>
          </template>

          <!-- STEP 3 · Plan & Tasks -->
          <template v-else-if="activeStep === 'plan'">
            <template v-if="latestAIPlan">
              <div class="sp-head">
                <h4>STEP 3 · plan.md & tasks.md{{ latestAIPlan.model ? '' : '（基线方案）' }}</h4>
                <span v-if="aiSpecLocked" class="tag t-gray" style="font-size: 10px" data-testid="plan-readonly-tag">已锁定 · 只读</span>
                <span class="small muted">
                  <template v-if="latestAIPlan.model">
                    {{ latestAIPlan.model }} · {{ latestAIPlan.tokens }} tok · {{ formatMs(latestAIPlan.ms) }}<template v-if="latestAIPlan.at"> · {{ latestAIPlan.at }}</template>
                  </template>
                  <template v-else>
                    确定性基线模板（未调用模型）<template v-if="latestAIPlan.at"> · {{ latestAIPlan.at }}</template>
                  </template>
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
                >{{ aiBusy ? 'AI 推演中…' : '重新生成方案与任务' }}</button>
              </div>
              <div
                v-if="aiSpecLocked"
                class="inline-callout neutral"
                data-testid="plan-readonly-banner"
              >
                <span>{{ specLockReason }}</span>
              </div>
              <div
                v-else-if="needsInputs || guidancePendingAdmit"
                class="inline-callout warn"
              >
                <span>技术方案已生成，发起交付执行前还需补齐 STEP 0 准入确认项。</span>
                <button type="button" class="btn small primary" @click="selectStep('admit')">前往 STEP 0 补齐并启动 →</button>
              </div>
              <div
                v-else-if="canStart && ['idea', 'blocked', 'failed'].includes(item.run)"
                class="inline-callout ok"
              >
                <span>技术方案与任务已就绪；如需调整可在协作抽屉补充后重生成，确认无误即可启动交付流水线。</span>
                <button
                  type="button"
                  class="btn small primary"
                  data-testid="step-plan-run-btn"
                  :disabled="busy"
                  @click="run"
                >确认方案并发起执行 →</button>
              </div>
              <div class="pv step-md-body" v-html="md2html(latestAIPlan.text)" />
            </template>

            <template v-else-if="specCurrent?.docs?.plan">
              <div class="sp-head">
                <h4>STEP 3 · plan.md（结构化方案）</h4>
                <span v-if="aiSpecLocked" class="tag t-gray" style="font-size: 10px" data-testid="plan-readonly-tag">已锁定 · 只读</span>
                <span class="spacer" />
                <button type="button" class="btn small" @click="copyMarkdown(specCurrent.docs.plan, 'plan.md')">复制 Markdown</button>
              </div>
              <div class="pv step-md-body" v-html="md2html(specCurrent.docs.plan)" />
            </template>

            <template v-else-if="stageEvidence?.plan">
              <div class="sp-head">
                <h4>{{ stageEvidence.plan.title }}</h4>
                <span class="tag t-gray" style="font-size: 10px" data-testid="plan-readonly-tag">已锁定 · 只读</span>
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
              </div>
              <div class="pv step-md-body" data-testid="item-stage-evidence-plan" v-html="md2html(stageEvidence.plan.markdown)" />
            </template>

            <div v-else class="sp-empty">
              <div class="sp-empty-title">
                {{ aiSpecLocked ? '交付前未生成独立 plan.md（方案已锁定 · 只读）' : '尚未生成技术方案与实施任务（plan.md）' }}
              </div>
              <div class="small muted">
                <template v-if="aiSpecLocked">
                  {{ specLockReason }}。本工作项已按单元方案推进交付，下方可继续查看关联子任务清单。
                </template>
                <template v-else>
                  AI 可结合本工作项规格、业务澄清决议与 AD 架构声明，产出接口契约、数据模型与可执行的任务清单。
                </template>
              </div>
              <div v-if="!aiSpecLocked" class="row wrap" style="gap: 8px; margin-top: 10px">
                <button
                  v-if="guidance?.modelConfigured && canBacklog"
                  type="button"
                  class="btn small primary"
                  data-testid="btn-ai-plan"
                  :disabled="aiBusy || busy"
                  @click="runAIPlan"
                >{{ aiBusy ? 'AI 正在生成方案与任务…' : '立即用 AI 生成方案与任务' }}</button>
                <span v-else class="tag t-gray">当前未配置大模型，暂不可自动生成 plan.md</span>
                <button type="button" class="btn small" @click="assistOpen = true">有疑问？协作抽屉讨论</button>
              </div>
            </div>

            <!-- Story 下属子任务紧凑表格 -->
            <div v-if="subTasks.length" class="subtasks-block" data-testid="item-subtasks">
              <div class="sp-head" style="margin-top: 12px">
                <h4>下属子任务（{{ subTasks.length }} 条）</h4>
              </div>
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
                    <td class="mono small">{{ t.id }}</td>
                    <td class="small">{{ t.t }}</td>
                    <td class="small muted">{{ t.pt || '—' }}</td>
                    <td class="small">{{ ownerText(t.owner) }}</td>
                    <td><span class="tag" :class="subTaskBadge(t).cls" style="font-size: 9.5px">{{ subTaskBadge(t).text }}</span></td>
                  </tr>
                </tbody>
              </table>
            </div>
          </template>

          <!-- STEP 4 · Implement 测试与评审（四合一紧凑视图：横向 6 格进度 + 真实执行证据一行 + review.md） -->
          <template v-else-if="activeStep === 'implement'">
            <div class="sp-head">
              <h4>STEP 4 · 执行链路与测试评审</h4>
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
                :title="stepDesc(st) || st.n"
              >
                <div class="ec-top">
                  <span class="ec-dot">{{ stepMark(st) }}</span>
                  <span class="ec-name">{{ st.n }}</span>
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

            <!-- 评审整改闭环门禁条（#IL1Y69 / #IL1Y9D）：AI 评审需修改时拦截前进，支持 AI 研发自主改代码→编译测试→重跑交付→自动复审直至评审通过 -->
            <div
              v-if="reworkRunning"
              class="inline-callout info rework-callout"
              data-testid="rework-running-banner"
              style="margin-top: 8px"
            >
              <div class="rework-head">
                <div>
                  <div class="rework-title info">AI 研发正在自动改代码、真跑测试并自动复审（评审通过前不放行 STEP 5）</div>
                  <div class="small muted" style="margin-top: 2px">{{ reworkStage || '正在后台执行 AI 代码整改与离线编译测试…' }}</div>
                </div>
                <span class="tag t-info" style="font-size: 10px">自主闭环执行中…</span>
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
                    data-testid="btn-review-rework"
                    :disabled="aiBusy || busy"
                    @click="handBackForRework(false)"
                  >仅打回待人工修改</button>
                  <button type="button" class="btn small" @click="openCode">查看源码</button>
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
                  <button type="button" class="btn small" @click="openCode">去源码页人工修改</button>
                  <button
                    v-if="canStart"
                    type="button"
                    class="btn small"
                    data-testid="btn-rework-rerun"
                    :disabled="busy"
                    @click="run"
                  >手动重跑交付</button>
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
                >{{ aiBusy ? 'AI 复审中…' : '立即 AI 代码复审' }}</button>
                <button type="button" class="btn small" @click="selectStep('tag')">前往 STEP 5 验收打 tag →</button>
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
                  v-if="!latestAIReview && !reviewLocked && guidance?.modelConfigured && canBacklog"
                  type="button"
                  class="btn small"
                  :disabled="aiBusy || busy"
                  @click="runAIReview"
                >{{ aiBusy ? 'AI 评审中…' : '先跑 AI 代码评审' }}</button>
                <button type="button" class="btn small primary step5-cta-primary" @click="selectStep('tag')">前往 STEP 5 验收打 tag →</button>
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
                    <span class="rlc-pulse-dot" aria-hidden="true" /> 实时评审中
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
                    v-else-if="reviewVerdict === 'pass'"
                    class="tag t-ok"
                    style="font-size: 10px"
                    data-testid="review-verdict-tag"
                  >结论：通过</span>
                  <span v-if="reviewLocked && !isItemRunning" class="tag t-gray" style="font-size: 10px" data-testid="review-readonly-tag">评审已锁定 · 只读</span>
                  <span class="small muted">
                    {{ latestAIReview.model }} · {{ latestAIReview.tokens }} tok · {{ formatMs(latestAIReview.ms) }}<template v-if="latestAIReview.at"> · {{ latestAIReview.at }}</template>
                  </span>
                  <span class="spacer" />
                  <button type="button" class="btn small" @click="copyMarkdown(latestAIReview.text, 'review.md')">复制 Markdown</button>
                  <button
                    v-if="!reviewLocked && guidance?.modelConfigured && canBacklog"
                    type="button"
                    class="btn small"
                    data-testid="btn-ai-review-panel"
                    :disabled="aiBusy || busy || reviewStepDoing"
                    @click="runAIReview"
                  >{{ (aiBusy || reviewStepDoing) ? 'AI 评审中…' : '重新 AI 代码评审' }}</button>
                </div>
                <div class="review-doc-card" :class="{ 'has-footer': step4FooterActions.length }">
                  <div class="pv step-md-body" v-html="md2html(latestAIReview.text)" />
                  <div
                    v-if="step4FooterActions.length"
                    class="review-next-footer"
                    :class="step4NextAction.tone"
                    data-testid="review-next-footer"
                  >
                    <span class="rnf-label">{{ step4NextAction.footerLabel || '已完成评审阅读 · 下一步' }}</span>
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
              <div v-else-if="!showReviewLoadingCard" class="inline-callout neutral" style="margin-top: 10px">
                <span>
                  {{ reviewLocked ? '历史交付项未生成 review.md。' : '尚未生成 AI 代码评审报告（review.md）。可对照 Spec 与源码自动检视缺陷与边界风险。' }}
                </span>
                <button
                  v-if="!reviewLocked && guidance?.modelConfigured && canBacklog"
                  type="button"
                  class="btn small primary"
                  data-testid="btn-ai-review-panel"
                  :disabled="aiBusy || busy || reviewStepDoing"
                  @click="runAIReview"
                >{{ (aiBusy || reviewStepDoing) ? 'AI 评审中…' : '立即执行 AI 代码评审' }}</button>
              </div>
            </div>
          </template>

          <!-- STEP 5 · Verify & Tag -->
          <template v-else-if="activeStep === 'tag'">
            <div class="sp-head">
              <h4>STEP 5 · Verify & Tag 验收交付闸</h4>
              <span
                class="tag"
                :class="item.tag || item.run === 'tagged' || item.run === 'published' ? 't-ok' : (waitingForTag || item.run === 'verified' ? 't-warn' : 't-gray')"
                style="font-size: 10px"
              >
                {{ item.tag ? '已打 ' + item.tag : (item.run === 'published' ? '已发布' : (waitingForTag || item.run === 'verified' ? '等待验收打 tag' : '待机器执行完成')) }}
              </span>
            </div>

            <div class="verify-summary-box" :class="'step5-phase-' + step5Gate.phase" data-testid="step5-verify-box">
              <div
                v-if="reviewNeedsRework || reviewBlockedBeforeBuild"
                class="inline-callout err"
                style="margin-bottom: 10px"
              >
                <span v-if="reviewBlockedBeforeBuild">AI 代码评审未通过，已拦截构建（{{ reviewSummary || '存在未解决的阻塞项' }}），请先返回 STEP 4 让 AI 研发自动整改并复审通过，待构建产物完成后再打 tag。</span>
                <span v-else>当前 AI 代码评审结论为「需修改」（{{ reviewSummary || '存在未解决的阻塞项' }}），请先返回 STEP 4 交回研发整改并复审通过后再打 tag。</span>
                <button type="button" class="btn small primary step5-cta-primary" @click="selectStep('implement')">返回 STEP 4 整改复审</button>
              </div>
              <div class="step5-summary-copy">
                <template v-if="step5Gate.phase === 'tagged'">
                  本工作项已通过验收并固化版本 <b>{{ item.tag || item.version }}</b>，可前往项目发布编排纳入批次发布。
                </template>
                <template v-else-if="step5Gate.phase === 'ready'">
                  <template v-if="repair">机器修复已完成，请前往验证页重验 <b>{{ repair.check }}</b> 并确认打 tag。</template>
                  <template v-else>自动化链路（生成、收敛、提交、测试、AI 代码评审、构建）已全部完成，请前往验证页验收并打 tag 进发布池。</template>
                </template>
                <template v-else-if="reviewBlockedBeforeBuild">
                  AI 代码评审未通过，已拦截构建，待整改修复并复审通过后继续构建产物与打 tag。
                </template>
                <template v-else>
                  完成测试、AI 代码评审与构建产物后，将解锁验证页人工验收与打 tag 固化动作。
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
                  v-if="step5Gate.showBackToImplement"
                  type="button"
                  class="btn small"
                  :class="step5BtnClasses(step5Gate.backToImplementTone)"
                  data-testid="step-tag-back-implement-btn"
                  @click="selectStep('implement')"
                >{{ step5Gate.backToImplementLabel }}</button>
                <button
                  v-if="deliveryUnit"
                  type="button"
                  class="btn small"
                  :class="step5BtnClasses(step5Gate.verifyTone)"
                  data-testid="step-tag-verify-btn"
                  @click="openVerification"
                >{{ step5Gate.verifyLabel }}</button>
                <button
                  v-if="step5Gate.showOrch"
                  type="button"
                  class="btn small"
                  :class="step5BtnClasses(step5Gate.orchTone)"
                  data-testid="step-tag-orch-btn"
                  @click="openReleaseOrch"
                >{{ step5Gate.orchLabel }}</button>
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
  </div>
</template>

<style scoped>
.item-layout { display: block; }
.item-layout.with-assist {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 340px;
  gap: 12px;
  align-items: start;
}
@media (max-width: 1080px) {
  .item-layout.with-assist { grid-template-columns: 1fr; }
}
.item-main { min-width: 0; display: flex; flex-direction: column; gap: 10px; }
.item-main > .card { margin-bottom: 0; }
.compact-card { padding: 11px 13px; }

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

/* 区域 2：可点击 STEP 0 ~ STEP 5 Tab 导航 + 统一详情面板 */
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
}
.sp-head h4 { margin: 0; font-size: 12.5px; font-weight: 600; color: var(--tx-1); }

/* STEP 0 准入 5 项核查 */
.admit-checks-grid {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 6px;
}
@media (max-width: 960px) {
  .admit-checks-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
.admit-chk {
  padding: 7px 8px;
  border-radius: 7px;
  border: 1px solid var(--line-c);
  background: var(--bg-inset);
}
.admit-chk.pass { border-color: var(--line-ok); background: var(--bg-ok-soft); }
.admit-chk.fail { border-color: var(--line-err); background: var(--bg-err-soft); }
.admit-chk.warn { border-color: var(--line-warn); background: var(--bg-warn-soft); }
.ac-top { display: flex; align-items: center; gap: 4px; font-size: 11px; margin-bottom: 3px; }
.ac-ico { font-weight: 700; width: 12px; text-align: center; }
.admit-chk.pass .ac-ico { color:var(--ok-tx); }
.admit-chk.fail .ac-ico { color:var(--err-2); }
.admit-chk.warn .ac-ico { color:var(--warn-2); }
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
  overflow: auto;
  border: 1px solid var(--line-e);
  border-radius: 8px;
  padding: 10px 14px;
  background: var(--bg-panel);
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
.subtasks-tb { margin-top: 4px; }
.subtask-row { cursor: pointer; }
.subtask-row:hover { background: var(--bg-hover3); }

/* STEP 4 横向 7 格执行链路 + 证据条 + AI 评审动态加载卡（#IL289Z） */
.exec-steps-grid {
  display: grid;
  grid-template-columns: repeat(var(--exec-cols, 7), minmax(0, 1fr));
  gap: 6px;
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
