<script setup>
import { computed, onUnmounted, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import SpecDeliveryPanel from '../components/SpecDeliveryPanel.vue';
import ItemStatus from '../components/ItemStatus.vue';
import ItemIssueSource from '../components/ItemIssueSource.vue';
import ItemAssistDrawer from '../components/ItemAssistDrawer.vue';
import { S, refresh, toast, unitById } from '../store.js';
import { api } from '../api.js';
import { isWaitingForTag } from '../derive.js';
import { icon } from '../icons.js';
import { md2html } from '../md.js';

const inboxItem = computed(() => S.inbox.find((x) => x.pbc === S.pbcId && x.id === S.itemId) || null);
const itemKey = computed(() => JSON.stringify([S.pbcId, S.itemId]));
const detail = ref(null);
const err = ref('');
const scopedDetail = computed(() => detail.value?.item?.id === S.itemId && detail.value?.item?.pbc === S.pbcId ? detail.value : null);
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

const facts = computed(() => scopedDetail.value?.facts || []);
// 执行状态整份来自服务端（#161）：阶段、当前节点、负责方、最近更新与可执行动作。
// 收件箱里也带同一份结论，详情读不到时用它兜底，不让这一块空着。
const status = computed(() => scopedDetail.value?.status || inboxItem.value?.status || null);
const guidance = computed(() => scopedDetail.value?.guidance || null);
const notes = computed(() => scopedDetail.value?.notes || []);
const pendingDecision = computed(() => guidance.value?.pendingDecision || null);
const guidancePendingAdmit = computed(() => pendingDecision.value?.kind === 'admit');
const assistOpen = ref(false);
const specSectionEl = ref(null);
const aiBusy = ref(false);
const clarifyReply = ref('');
const aiDocTab = ref('spec');
const latestAISpec = computed(() => notes.value.findLast((n) => n.kind === 'ai' && n.action === 'ai_specify') || null);
const latestAIPlan = computed(() => notes.value.findLast((n) => n.kind === 'ai' && n.action === 'ai_plan') || null);
const latestAIReview = computed(() => notes.value.findLast((n) => n.kind === 'ai' && n.action === 'ai_review') || null);
const waitingForTag = computed(() => isWaitingForTag(item.value, status.value));
const canBacklog = computed(() => (S.acts || []).includes('backlog'));
const canEditSpec = computed(() => S.roleSigned && canBacklog.value);
const canBuild = computed(() => (S.acts || []).includes('build'));
const hasWorkflow = computed(() => item.value?.kind === 'Story' && !!item.value.steps?.length);
const deliveryUnit = computed(() => unitById(item.value?.pbc));
const repair = computed(() => item.value?.repair || null);
const repairInputs = computed(() => scopedDetail.value?.repairInputs);

// 重开后旧事实仍可查，但执行结论要从新轮次开始取。
const roundFacts = computed(() => facts.value.slice(facts.value.findLastIndex((f) =>
  f.type === 'item.spec-delivery' && ['reopen', 'patch'].includes(f.payload?.action)) + 1));
const testResult = computed(() => roundFacts.value.findLast((f) => f.type === 'test.run')?.payload);
const buildDigest = computed(() => roundFacts.value.findLast((f) => f.type === 'build.succeeded')?.payload?.digest);
const deployURL = computed(() => roundFacts.value.findLast((f) => f.type === 'deploy.succeeded')?.payload?.url);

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

const approvedDesign = computed(() => S.itemApprovedDesign?.pbc === S.pbcId && S.itemApprovedDesign.itemId === S.itemId
  ? S.itemApprovedDesign : null);
onUnmounted(() => { S.itemApprovedDesign = null; });

const specEligible = computed(() => specDelivery.value?.eligible === true);
const specCurrent = computed(() => specDelivery.value?.current);
const repairCode = computed(() => specDelivery.value?.repair);
const codeBase = computed(() => specDelivery.value?.base || {});
const patchReady = computed(() => {
  const state = specCurrent.value;
  const base = codeBase.value;
  return state?.stage === 'draft' && state.baseCommit === base.commit &&
    state.codeChange?.code === base.code && state.codeChange?.draft === base.draft;
});
const canConfirmPatch = computed(() => !!repairCode.value?.current && canBuild.value && !!codeBase.value.manual &&
  ['idea', 'blocked', 'failed'].includes(item.value?.run) && !patchReady.value);
const specLocked = computed(() => !!item.value?.tag || ['tagged', 'published'].includes(item.value?.run));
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
// 被拒的原因：一人一行。它是后端 err 原文的一部分，这里只负责把三行摊开显示，
// 不改写措辞——「缺什么 / 找谁 / 补哪」是后端给的，前端不发明。
const rejectLines = computed(() => {
  if (!repair.value) return admit.value?.reasons || [];
  return (repairInputs.value?.reasons || []).map((r) => `${r.n}：${r.missing}；找 ${r.ask}；${r.fix}`);
});
const needsInputs = computed(() => repair.value ? rejectLines.value.length > 0 : admit.value?.st === 'rejected');
const specInputsEditable = computed(() => !!specCurrent.value && !specLocked.value && !specFailed.value
  && ['draft', 'clarification', 'review', 'returned'].includes(specCurrent.value.stage));
const canEditInputs = computed(() => canBacklog.value && (!specCurrent.value || (canEditSpec.value && specInputsEditable.value)));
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
  // 普通项详情的事实摘要与投影使用相同的非空覆盖规则。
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
    if (key === itemKey.value) fixing.value = false;
  } catch (e) {
    toast(e.message, 'err');
    // 被准入挡下时，直接把「补哪」的表单摊出来，不让用户猜怎么补。
    // 待确认项挡住的不摊表单：那是 Backlog 里的口径裁决，不是这条工作项缺输入（#159）。
    if (key === itemKey.value && e.status === 400 && /准入/.test(e.message) && !/待确认项/.test(e.message) && !fixing.value) toggleFix();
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
    if (key === itemKey.value) fixing.value = false;
  } catch (e) {
    toast(e.message, 'err');
    if (key === itemKey.value && !fixing.value) {
      fillFixFromProjection(true);
      fixing.value = true;
    }
  }
  busy.value = false;
  await refresh();
}

function scrollToSpec() {
  specSectionEl.value?.scrollIntoView({ behavior: 'smooth', block: 'start' });
}

function onPipelineStageClick(stage) {
  if (stage.key === 'admit' && canEditInputs.value) {
    if (!fixing.value) fillFixFromProjection(true);
    fixing.value = true;
    return;
  }
  if (['specify', 'clarify', 'plan'].includes(stage.key)) {
    scrollToSpec();
    return;
  }
  if (stage.key === 'tag' && waitingForTag.value) {
    openVerification();
  }
}

function onDecisionAction(key) {
  if (key === 'admit_and_run') {
    confirmAdmitAndRun(false);
    return;
  }
  if (key === 'ai_specify') {
    runAISpecify();
    return;
  }
  if (key === 'ai_plan') {
    runAIPlan();
    return;
  }
  if (key === 'open_spec') {
    scrollToSpec();
    return;
  }
  if (key === 'open_assist') {
    assistOpen.value = true;
    return;
  }
  if (key === 'verify') {
    openVerification();
    return;
  }
  if (key === 'run') {
    run();
  }
}

async function runAISpecify() {
  if (aiBusy.value || !canBacklog.value || !item.value) return;
  aiBusy.value = true;
  const { id, pbc } = item.value;
  try {
    const res = await api.itemAssist(id, { action: 'ai_specify' }, pbc);
    aiDocTab.value = 'spec';
    const qCount = res?.questions?.length || 0;
    toast(`AI（${res.model}）已生成 spec.md${qCount ? ` 并提出 ${qCount} 个待澄清问题` : ''}`, 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = false;
  }
}

async function submitClarifyAnswer(autoPlan = true) {
  const answer = clarifyReply.value.trim();
  if (!answer || aiBusy.value || !canBacklog.value || !item.value) return;
  aiBusy.value = true;
  const { id, pbc } = item.value;
  try {
    const res = await api.itemAssist(id, {
      action: 'clarify_answer',
      text: answer,
      autoPlan,
    }, pbc);
    clarifyReply.value = '';
    if (res?.planGenerated) {
      aiDocTab.value = 'plan';
      toast('澄清决定已落账，AI 已生成方案与任务（plan.md）', 'ok');
    } else {
      toast('澄清决定已落账', 'ok');
    }
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = false;
  }
}

async function runAIPlan() {
  if (aiBusy.value || !canBacklog.value || !item.value) return;
  aiBusy.value = true;
  const { id, pbc } = item.value;
  try {
    await api.itemAssist(id, { action: 'ai_plan' }, pbc);
    aiDocTab.value = 'plan';
    toast('AI 已结合澄清与 AD 架构生成 plan.md 与任务清单', 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = false;
  }
}

async function runAIReview() {
  if (aiBusy.value || !canBacklog.value || !item.value) return;
  aiBusy.value = true;
  const { id, pbc } = item.value;
  try {
    await api.itemAssist(id, { action: 'ai_review' }, pbc);
    aiDocTab.value = 'review';
    toast('AI 已完成 Spec Kit 代码评审（review.md）', 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiBusy.value = false;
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

function onStatusAction(key) {
  if (key === 'run') {
    run();
    return;
  }
  if (key === 'backlog') {
    S.bpTab = 'backlog';
    S.view = 'build';
    return;
  }
  if (key === 'verify') {
    openVerification();
    return;
  }
  if (key === 'release') {
    S.view = 'orch';
  }
}

function runText(run) {
  if (waitingForTag.value) return '待打 tag';
  if (run === 'verified' && item.value.kind !== 'Story') return '已完成';
  return { idea: '未发起', draft: '未发起', running: '执行中', waiting: '历史待发布', verified: '待打 tag', tagged: '已打 tag', paused: '已介入', blocked: '受阻', failed: '失败', published: '已发布' }[run] || run || '—';
}
function runCls(run) {
  if (waitingForTag.value) return 'cr-state waiting';
  return 'cr-state ' + (['published', 'running', 'verified', 'tagged', 'paused', 'blocked', 'failed'].includes(run) ? run : 'draft');
}
function stepCls(st) {
  return st === 'done' ? 'done' : st === 'doing' ? 'doing' : st === 'blocked' ? 'blocked' : st.human ? 'human' : '';
}
function stepMark(st) {
  return st === 'done' ? '✓' : st === 'doing' ? '·' : st === 'blocked' ? '!' : st.human ? '你' : '';
}
// 事实类型 → 人可以读懂的一句话。它只是给事实加注释，不新增任何状态。
function factText(f) {
  return {
    'item.created': '工作项创建',
    'item.updated': '工作项更新',
    'item.note': '协作对话',
    'item.admitted': '入口准入放行',
    'item.admit.rejected': '入口准入拒绝',
    'item.admit.inputs': '补准入输入',
    'item.run.started': '发起交付（workflow 已启动）',
    'item.step.done': '一步完成',
    'item.waiting': '历史发布流程等待记录',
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

// factDetail 从事实 payload 里取出结论。账本不只记「发生过什么」，
// 还要能就地核对「到底发生了什么」——测试几条过、digest 是哪个、部署在哪。
function factDetail(f) {
  const p = f.payload || {};
  switch (f.type) {
    case 'test.run':
      return `${p.pass}/${p.total} ${p.scope === 'scaffold' ? '脚手架检查通过，业务未验证' : '通过'}` + (p.failures && p.failures.length ? `（${p.failures.join('、')}）` : '');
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
    default:
      return '';
  }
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
      :class="{ primary: assistOpen }"
      data-testid="toggle-item-assist"
      @click="assistOpen = !assistOpen"
    >
      协作对话<span v-if="notes.length" class="tag t-gray" style="margin-left: 4px; font-size: 9px">{{ notes.length }}</span>
    </button>
    <button class="btn small" @click="S.view = 'projects'"><span v-html="icon('list', 12)" /> 回到需求池</button>
  </PageHeader>

  <div v-if="err" class="card" style="border-color: var(--line-err)"><div class="small" style="color: var(--err)">{{ err }}</div></div>
  <div v-else-if="!item" class="card"><div class="empty">这个工作项不在账本里（可能属于另一个交付单元）。</div></div>

  <div v-else class="item-layout" :class="{ 'with-assist': assistOpen }">
    <div class="item-main">
    <div class="card" style="padding: 11px 13px">
      <div class="row">
        <span :class="runCls(item.run)">{{ runText(item.run) }}</span>
        <span class="small muted">
          <template v-if="item.run === 'published'">已发布 {{ item.version || '' }}{{ item.tag ? ' · tag ' + item.tag : '' }}</template>
          <template v-else-if="item.run === 'blocked'">卡在 {{ ((item.steps || [])[item.step] || {}).n || '' }}：{{ item.blocked || '' }}</template>
          <template v-else-if="item.run === 'failed'">{{ roundFacts.findLast((f) => f.type === 'item.run.failed')?.payload?.reason }}</template>
          <template v-else-if="hasWorkflow && item.run === 'running'">正在跑，可以随时介入</template>
        </span>
        <span class="spacer" style="flex: 1" />
        <span class="small muted">{{ item.pbc }} · 作者 {{ item.by }}</span>
      </div>
      <div v-if="item.source?.kind === 'issue'" class="small" data-testid="item-issue-source">
        <ItemIssueSource :source="item.source" />
      </div>
      <a v-if="scopedDetail?.conversationHref" class="btn small" :href="scopedDetail.conversationHref">在对话台继续</a>
    </div>

    <!-- Spec Kit / 交付阶段进度轨道（#IL1P9Q / #IL1PGB）：全部来自服务端真实投影，支持真实 AI 规格与方案推演。 -->
    <div v-if="guidance?.pipeline?.length && hasWorkflow" class="card guidance-rail-card" data-testid="item-guidance-pipeline">
      <div class="ch" style="margin-bottom: 8px; gap: 6px; flex-wrap: wrap">
        <h3>交付阶段进度</h3>
        <span class="tag" :class="guidance.modelConfigured ? 't-ok' : 't-gray'" style="font-size: 10px">
          {{ guidance.modelConfigured ? 'AI · ' + guidance.modelName : '未配置模型' }}
        </span>
        <span class="spacer" style="flex: 1" />
        <button
          v-if="guidance.modelConfigured && canBacklog"
          type="button"
          class="btn small"
          :class="{ primary: !latestAISpec }"
          data-testid="btn-ai-specify"
          :disabled="aiBusy || busy"
          @click="runAISpecify"
        >{{ aiBusy ? 'AI 推演中…' : (latestAISpec ? '重新 AI 推演规格' : 'AI 生成 Spec 与澄清') }}</button>
        <button
          v-if="guidance.modelConfigured && canBacklog && latestAISpec"
          type="button"
          class="btn small"
          data-testid="btn-ai-plan"
          :disabled="aiBusy || busy"
          @click="runAIPlan"
        >{{ aiBusy ? 'AI 推演中…' : 'AI 生成方案' }}</button>
        <button
          v-if="guidance.modelConfigured && canBacklog"
          type="button"
          class="btn small"
          data-testid="btn-ai-review"
          :disabled="aiBusy || busy"
          @click="runAIReview"
        >{{ aiBusy ? 'AI 评审中…' : (latestAIReview ? '重新 AI 代码评审' : 'AI 代码评审') }}</button>
        <div v-if="guidance.docs?.length" class="row wrap" style="gap: 5px">
          <span
            v-for="doc in guidance.docs"
            :key="doc.key"
            class="tag"
            :class="doc.ready ? 't-ok' : 't-gray'"
            style="font-size: 10px"
            :title="doc.ready ? doc.label + ' ' + doc.version : doc.label + ' 暂无版本'"
          >{{ doc.key.toUpperCase() }} {{ doc.ready ? doc.version : '待建' }}</span>
        </div>
      </div>
      <div class="guidance-rail">
        <button
          v-for="st in guidance.pipeline"
          :key="st.key"
          type="button"
          class="guidance-stage"
          :class="st.status"
          :data-stage="st.key"
          @click="onPipelineStageClick(st)"
        >
          <span class="gs-top">
            <span>STEP {{ st.index }}</span>
            <span>{{ st.status === 'done' ? '✓' : st.status === 'waiting' ? '●' : st.status === 'running' ? '⋯' : st.status === 'blocked' ? '!' : '' }}</span>
          </span>
          <span class="gs-name">{{ st.label }}</span>
          <span class="gs-sum">{{ st.summary }}</span>
        </button>
      </div>
      <div
        v-if="guidance.stackNotice?.message"
        class="small stack-notice"
        :class="{ ready: !guidance.stackNotice.mismatch }"
        data-testid="ad-stack-notice"
      >
        <b>{{ guidance.stackNotice.mismatch ? '架构栈说明：' : '架构栈已就绪：' }}</b>{{ guidance.stackNotice.message }}
      </div>
    </div>

    <!-- 非准入类待你决策引导卡（AI Clarify / Plan / Tag / 受阻介入），一眼明确当前该做什么。 -->
    <div
      v-if="pendingDecision && pendingDecision.kind !== 'admit'"
      class="card decision-banner"
      data-testid="item-pending-decision"
    >
      <div class="row wrap" style="gap: 8px; align-items: center; margin-bottom: 6px">
        <span class="tag t-warn">待你决策 · {{ pendingDecision.stage }}</span>
        <b>{{ pendingDecision.title }}</b>
      </div>
      <div class="small muted" style="margin-bottom: 8px">{{ pendingDecision.summary }}</div>
      <ul v-if="pendingDecision.questions?.length" class="admit-list" style="margin-bottom: 8px">
        <li v-for="q in pendingDecision.questions" :key="q.key"><b>{{ q.key }}：</b>{{ q.prompt }}</li>
      </ul>
      <div v-if="pendingDecision.kind === 'ai_clarify' && canBacklog" class="clarify-box">
        <textarea
          v-model="clarifyReply"
          rows="3"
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
            :disabled="aiBusy || !clarifyReply.trim()"
            @click="submitClarifyAnswer(false)"
          >仅保存澄清回答</button>
          <button type="button" class="btn small ghost" @click="assistOpen = true">在协作抽屉细聊</button>
        </div>
      </div>
      <div v-else class="row wrap" style="gap: 8px">
        <button
          v-for="act in pendingDecision.actions || []"
          :key="act.key"
          type="button"
          class="btn small"
          :class="{ primary: act.primary }"
          :disabled="busy || aiBusy"
          @click="onDecisionAction(act.key)"
        >{{ act.label }}</button>
      </div>
    </div>

    <!-- AI 产出的 Spec Kit 文档（spec.md / plan.md / review.md）真实展示区 -->
    <div v-if="latestAISpec || latestAIPlan || latestAIReview" class="card ai-docs-card" data-testid="item-ai-speckit-docs">
      <div class="ch" style="margin-bottom: 8px; gap: 6px">
        <h3>AI Spec Kit 文档</h3>
        <button
          v-if="latestAISpec"
          type="button"
          class="btn small"
          :class="{ primary: aiDocTab === 'spec' }"
          @click="aiDocTab = 'spec'"
        >spec.md</button>
        <button
          v-if="latestAIPlan"
          type="button"
          class="btn small"
          :class="{ primary: aiDocTab === 'plan' }"
          @click="aiDocTab = 'plan'"
        >plan.md & tasks.md</button>
        <button
          v-if="latestAIReview"
          type="button"
          class="btn small"
          :class="{ primary: aiDocTab === 'review' }"
          @click="aiDocTab = 'review'"
        >review.md</button>
        <span class="spacer" style="flex: 1" />
        <span v-if="aiDocTab === 'spec' && latestAISpec" class="small muted">
          模型 {{ latestAISpec.model }} · {{ latestAISpec.tokens }} tok · {{ (latestAISpec.ms / 1000).toFixed(1) }}s
        </span>
        <span v-else-if="aiDocTab === 'plan' && latestAIPlan" class="small muted">
          模型 {{ latestAIPlan.model }} · {{ latestAIPlan.tokens }} tok · {{ (latestAIPlan.ms / 1000).toFixed(1) }}s
        </span>
        <span v-else-if="aiDocTab === 'review' && latestAIReview" class="small muted">
          模型 {{ latestAIReview.model }} · {{ latestAIReview.tokens }} tok · {{ (latestAIReview.ms / 1000).toFixed(1) }}s
        </span>
      </div>
      <div
        v-if="aiDocTab === 'spec' && latestAISpec"
        class="pv ai-doc-body"
        v-html="md2html(latestAISpec.text)"
      />
      <div
        v-else-if="aiDocTab === 'plan' && latestAIPlan"
        class="pv ai-doc-body"
        v-html="md2html(latestAIPlan.text)"
      />
      <div
        v-else-if="aiDocTab === 'review' && latestAIReview"
        class="pv ai-doc-body"
        v-html="md2html(latestAIReview.text)"
      />
    </div>

    <ItemStatus v-if="status" :status="status" :busy="busy" :can-run="canStart" @action="onStatusAction" />

    <div v-if="repair" class="card">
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
        <div v-if="canBuild && repairCode.current && ['idea', 'blocked', 'failed'].includes(item.run)" class="row wrap">
          <button type="button" class="btn small" :disabled="busy" @click="openCode">打开代码编辑器</button>
          <button type="button" class="btn small primary" :disabled="busy || !canConfirmPatch" @click="confirmPatch">确认修复补丁</button>
        </div>
        <p v-if="!patchReady && item.run === 'idea'" class="small muted">DA 保存代码草稿并确认补丁后可发起修复。</p>
      </template>
    </div>

    <!-- 入口准入：放行了但软项没补 → 黄条（别把自己卡死，也别假装五项全判过） -->
    <div v-if="admit && admit.st === 'admitted' && waivers.length" class="ws warn" style="margin-bottom: 11px">
      <div class="ws-h">
        <span v-html="icon('alert')" /> 准入放行，但这两项还没补齐（waiver）
      </div>
      <ul class="admit-list">
        <li v-for="(w, i) in waivers" :key="i">{{ w }}</li>
      </ul>
      <div class="small muted">放行不等于判过：这些是软项，不挡发起，但会一直挂在账本上，直到补上。</div>
    </div>

    <!-- 规格评审另查每个业务字段是否在数据范围内，补录入口要在评审前就可用。 -->
    <div v-if="needsInputs || guidancePendingAdmit || (canEditInputs && specInputsEditable)" class="gate" style="flex-direction: column; align-items: stretch; gap: 8px">
      <div class="row" style="gap: 8px; align-items: center">
        <span v-html="icon('lock')" />
        <b v-if="needsInputs && repair">发起修复前需补准入输入</b>
        <b v-else-if="needsInputs">入口准入没过 · {{ admit.at }} 由 {{ admit.by }} 判</b>
        <b v-else-if="guidancePendingAdmit">{{ pendingDecision.title }}</b>
        <b v-else>准入输入</b>
        <span class="spacer" style="flex: 1" />
        <button v-if="canEditInputs" class="btn small" :disabled="busy || !scopedDetail" @click="toggleFix">{{ fixing ? '收起补录' : '补输入' }}</button>
      </div>
      <div v-if="guidancePendingAdmit && pendingDecision?.summary" class="small muted">{{ pendingDecision.summary }}</div>
      <ul v-if="displayRejectLines.length" class="admit-list">
        <li v-for="(r, i) in displayRejectLines" :key="i">{{ r }}</li>
      </ul>
      <div v-if="!canBacklog" class="small muted">补录准入输入需要工作台会话。</div>
      <div v-else-if="!canEditInputs" class="small muted">本轮准入输入已锁定。</div>
      <div v-else-if="specInputsEditable" class="small muted">规格中的字段须纳入声明的数据范围，DA 才能确认方案。</div>
      <div v-if="fixing && canEditInputs" class="admit-fix">
        <div v-if="!specInputsEditable" class="small muted">核对下方预填值后，点击「确认并立即发起执行」将一次落账并启动交付；也可仅点击「补进账本」保存。</div>
        <div v-if="inputSummaryLimited" class="small muted">账本摘要每项最多显示 20 条。修改范围或口径时，请填写要保留的完整列表。</div>
        <label>验收口径（每行一条，写成「当……则……」）
          <textarea v-model="fix.accept" rows="2" placeholder="当业主提交缴费单，则应生成幂等键且重复提交不重复入账" /></label>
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
          <input v-model="fix.data" placeholder="fee.bill.amount, fee.bill.due_date" /></label>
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
          <button class="btn small" :class="{ primary: !(hasWorkflow && canStart && ['idea', 'blocked', 'failed'].includes(item.run) && !specCurrent) }" :disabled="busy" @click="submitFix">补进账本</button>
          <button type="button" class="btn small ghost" @click="assistOpen = true">在协作抽屉沟通</button>
        </div>
      </div>
    </div>

    <div ref="specSectionEl">
    <SpecDeliveryPanel
      v-if="specEligible && !repairCode"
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

    <div v-if="!hasWorkflow" class="card">
      <div class="ch"><span v-html="icon('doc')" /><h3>这类项不跑代码链路</h3></div>
      <div class="small muted">它推进的是制品或配置，不是软件交付。</div>
    </div>

    <div v-else class="card">
      <div class="ch">
        <span v-html="icon('git')" /><h3>执行链路</h3><span class="spacer" />
        <span class="small muted">{{ item.steps.length }} 步</span>
      </div>
      <div class="tl">
        <div v-for="(st, i) in item.steps || []" :key="i" class="tl-item" :class="stepCls(st)">
          <div class="tl-dot">{{ stepMark(st) }}</div>
          <div class="tl-h">
            <b>{{ st.n }}</b>
            <span v-if="st.human" class="tag t-warn" style="font-size: 9px">人工闸</span>
            <span v-if="st.st === 'done' && st.at" class="small muted">{{ st.at }}</span>
            <span class="spacer" style="flex: 1" />
          </div>
          <div class="tl-d">{{ st.d }}</div>
        </div>
      </div>
    </div>

    <!-- failed 与 blocked 一样给出口：失败是可看见、可重来的一次事件，不是永久损伤（#53） -->
    <div v-if="hasWorkflow && !specFailed && ['idea', 'blocked', 'failed'].includes(item.run)" class="row" style="margin-bottom: 11px; gap: 6px; flex-wrap: wrap">
      <button class="btn primary" :disabled="!canStart || busy" @click="run">
        <span v-html="icon('play', 12)" /> {{ item.run === 'idea' ? '发起直通' : '重新发起' }}
      </button>
      <span class="small muted">
        <template v-if="checkPassed">关联验收项已通过，如需继续修复，请重新登记失败。</template>
        <template v-else-if="!canBuild">工作台会话准备中。</template>
        <template v-else-if="specLoading">正在读取规格交付状态。</template>
        <template v-else-if="specError">请先重新读取规格交付状态。</template>
        <template v-else-if="specEligible && !specCurrent">当前按普通交付流程发起。首次保存业务规格可启用规格交付。</template>
        <template v-else-if="specCurrent?.stage === 'blocked'">开启新轮次后可以重新发起交付。</template>
        <template v-else>生成制品、收敛、提交、测试并构建。机器完成后进入验证。</template>
      </span>
    </div>

    <div v-if="hasWorkflow && (item.run === 'verified' || waitingForTag) && deliveryUnit" class="row wrap" style="gap: 8px; margin-bottom: 9px">
      <button class="btn small primary" @click="openVerification">前往验证</button>
      <span v-if="repair" class="small muted">机器交付已完成，请重验 {{ repair.check }}。</span>
      <span v-else class="small muted">在验证页验收并打 tag。打 tag 后可从项目的发布编排发起批次。</span>
    </div>

    <div v-if="item.run === 'published'" class="ws clean" style="margin-top: 4px">
      <div class="ws-h"><span v-html="icon('check')" /> 历史发布记录 · {{ item.version || '' }}<span v-if="item.url" style="color: var(--info)"> · {{ item.url }}</span></div>
    </div>

    <div v-if="testResult || buildDigest || deployURL" class="card">
      <div class="ch"><span v-html="icon('check')" /><h3>这一轮真跑出来的结论</h3><span class="spacer" />
        <span class="small muted">测试条数来自 go test，摘要是编译产物的 sha256</span>
      </div>
      <div class="row wrap" style="gap: 6px">
        <span v-if="testResult" class="achip" :style="'border-color:' + (testResult.pass === testResult.total ? 'var(--line-ok)' : 'var(--line-err)')">
          <b :style="{ color: testResult.pass === testResult.total ? 'var(--ok)' : 'var(--err)' }">{{ testResult.pass }}/{{ testResult.total }}</b>
          {{ testResult.scope === 'scaffold' ? '脚手架检查通过，业务未验证' : '测试通过' }}
        </span>
        <span v-if="buildDigest" class="achip"><b>{{ buildDigest.slice(0, 19) }}…</b> 构建产物摘要</span>
        <span v-if="deployURL" class="achip"><b style="color: var(--info)">{{ deployURL }}</b> 部署地址</span>
      </div>
      <div v-if="testResult && testResult.failures && testResult.failures.length" class="small" style="color: var(--err); margin-top: 7px">
        失败用例：{{ testResult.failures.join('、') }}
      </div>
    </div>

    <div class="card">
      <div class="ch"><span v-html="icon('layers')" /><h3>这条工作项的账本事实</h3><span class="spacer" /><span class="small muted">{{ facts.length }} 条</span></div>
      <div v-if="!facts.length" class="small muted">账本里还没有与它相关的事实。</div>
      <div v-for="f in facts" :key="f.seq" class="row" style="padding: 5px 0; border-bottom: 1px solid var(--line-e); font-size: 11.5px">
        <span class="mono small" style="color: var(--tx-11); width: 42px">#{{ f.seq }}</span>
        <span class="tag t-gray" style="font-size: 9px">{{ f.type }}</span>
        <span class="muted" style="flex: 1">{{ factText(f) }}<span v-if="factDetail(f)" class="mono small" style="color: var(--tx-11); margin-left: 6px">{{ factDetail(f) }}</span></span>
        <span class="small muted">{{ f.actor }} · {{ f.at }}</span>
        <span v-if="f.actor === 'seed'" class="tag t-gray" style="font-size: 8px">演示数据</span>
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
      @close="assistOpen = false"
      @updated="onAssistUpdated"
      @quick-admit-run="confirmAdmitAndRun(true)"
      @ai-specify="runAISpecify"
      @ai-plan="runAIPlan"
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
.item-main { min-width: 0; }
.guidance-rail-card { padding: 11px 13px; }
.guidance-rail {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 6px;
}
@media (max-width: 860px) {
  .guidance-rail { grid-template-columns: repeat(3, minmax(0, 1fr)); }
}
.guidance-stage {
  display: flex;
  flex-direction: column;
  gap: 2px;
  text-align: left;
  padding: 7px 8px;
  border-radius: 8px;
  border: 1px solid var(--line-c);
  background: var(--bg-el);
  color: var(--tx-0);
  cursor: pointer;
}
.guidance-stage.done { border-color: var(--line-ok); background: var(--bg-ok-soft, var(--bg-el)); }
.guidance-stage.waiting { border-color: var(--line-warn); background: var(--bg-warn-soft, var(--bg-el)); }
.guidance-stage.running { border-color: var(--line-info, var(--info)); background: var(--bg-info-soft, var(--bg-el)); }
.guidance-stage.blocked { border-color: var(--line-err); background: var(--bg-err-soft, var(--bg-el)); }
.gs-top {
  display: flex;
  justify-content: space-between;
  font-size: 9.5px;
  color: var(--tx-9);
}
.gs-name { font-size: 11.5px; font-weight: 600; }
.gs-sum { font-size: 10.5px; color: var(--tx-8); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.decision-banner {
  border-color: var(--accent);
  padding: 12px 14px;
}
.suggest-box { margin: 4px 0 6px; }
.suggest-chip { font-family: var(--mono, monospace); font-size: 11px; }
.suggest-chip.on {
  border-color: var(--accent);
  color: var(--accent-tx);
  background: var(--bg-sel);
}
.stack-notice {
  margin-top: 8px;
  padding: 7px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-warn);
  background: var(--bg-warn-soft, var(--bg-el));
  color: var(--tx-1);
}
.stack-notice.ready {
  border-color: var(--line-ok);
  background: var(--bg-ok-soft, var(--bg-el));
}
.clarify-box textarea {
  width: 100%;
  resize: vertical;
  border: 1px solid var(--line-c);
  border-radius: 8px;
  background: var(--bg-el);
  color: var(--tx-0);
  padding: 8px 10px;
  font: inherit;
  font-size: 12px;
}
.ai-docs-card { padding: 12px 14px; }
.ai-doc-body {
  max-height: 360px;
  overflow: auto;
  border: 1px solid var(--line-e);
  border-radius: 8px;
  padding: 10px 14px;
  background: var(--bg-el);
}
</style>
