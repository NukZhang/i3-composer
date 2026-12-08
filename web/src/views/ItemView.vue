<script setup>
import { computed, onUnmounted, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import SpecDeliveryPanel from '../components/SpecDeliveryPanel.vue';
import ItemStatus from '../components/ItemStatus.vue';
import ItemIssueSource from '../components/ItemIssueSource.vue';
import { S, refresh, setSessionRole, toast, unitById } from '../store.js';
import { api } from '../api.js';
import { isWaitingForTag } from '../derive.js';
import { icon } from '../icons.js';

const inboxItem = computed(() => S.inbox.find((x) => x.pbc === S.pbcId && x.id === S.itemId) || null);
const itemKey = computed(() => JSON.stringify([S.pbcId, S.itemId]));
const detail = ref(null);
const err = ref('');
const scopedDetail = computed(() => detail.value?.item?.id === S.itemId && detail.value?.item?.pbc === S.pbcId ? detail.value : null);
// 详情会对账 workflow 终态，收件箱可能仍显示对账前的运行状态。
const item = computed(() => inboxItem.value && (scopedDetail.value?.item || inboxItem.value));

watch(
  [itemKey, () => S.tick],
  async ([key], [previousKey], onCleanup) => {
    if (key !== previousKey) {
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
const waitingForTag = computed(() => isWaitingForTag(item.value, status.value));
const canBacklog = computed(() => (S.acts || []).includes('backlog'));
const canEditSpec = computed(() => canBacklog.value && S.role === 'BA');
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
const baSessionReady = ref(false);
watch(() => S.role, () => { baSessionReady.value = false; });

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
  && (!specCurrent.value || (S.role === 'DA' && !specFailed.value && !specLocked.value && specCurrent.value.stage === 'draft')));

async function activateBASession() {
  if (!canEditSpec.value || busy.value) return;
  busy.value = true;
  try {
    await setSessionRole('BA');
    baSessionReady.value = true;
    toast('BA 会话已建立', 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    busy.value = false;
  }
}

async function updateSpecDelivery(body) {
  const { id, pbc } = item.value;
  const key = itemKey.value;
  busy.value = true;
  try {
    await api.updateSpecDelivery(id, body, pbc);
    if (body.action === 'save') baSessionReady.value = true;
    const tick = S.tick;
    await refresh();
    if (key === itemKey.value && tick === S.tick) specReload.value++;
  } catch (e) {
    if (e.status === 403 && body.action === 'save') baSessionReady.value = false;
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
  const inputs = {};
  // 普通项详情的事实摘要与投影使用相同的非空覆盖规则。
  for (const { type, payload } of facts.value) {
    if (!['item.created', 'item.admit.inputs'].includes(type) || payload?.id !== item.value?.id) continue;
    for (const key of ['accept', 'data', 'acceptBy', 'complyBy']) {
      if (payload[key]?.length) inputs[key] = payload[key];
    }
  }
  return inputs;
});
const inputSummaryLimited = computed(() => !repairInputs.value
  && (admitInputs.value.accept?.length === 20 || admitInputs.value.data?.length === 20));
watch([itemKey, specInputsEditable], ([key, editable], [previousKey]) => {
  if (key !== previousKey || !editable) fixing.value = false;
});

function toggleFix() {
  if (!fixing.value) {
    const inputs = admitInputs.value;
    fix.value = {
      accept: (inputs?.accept || []).join('\n'),
      data: (inputs?.data || []).join(', '),
      acceptBy: inputs?.acceptBy || '',
      complyBy: inputs?.complyBy || '',
    };
    originalFix = { ...fix.value };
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
    if (specCurrent.value && key === itemKey.value) baSessionReady.value = true;
    toast('准入输入已保存', 'ok');
    if (key === itemKey.value) fixing.value = false;
  } catch (e) {
    if (e.status === 403 && specCurrent.value && key === itemKey.value) baSessionReady.value = false;
    toast(e.message, 'err');
  }
  busy.value = false;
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
    <button class="btn small" @click="S.view = 'projects'"><span v-html="icon('list', 12)" /> 回到需求池</button>
  </PageHeader>

  <div v-if="err" class="card" style="border-color: var(--line-err)"><div class="small" style="color: var(--err)">{{ err }}</div></div>
  <div v-else-if="!item" class="card"><div class="empty">这个工作项不在账本里（可能属于另一个交付单元）。</div></div>

  <template v-else>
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
    </div>

    <ItemStatus v-if="status" :status="status" />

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
    <div v-if="needsInputs || (canEditInputs && specInputsEditable)" class="gate" style="flex-direction: column; align-items: stretch; gap: 8px">
      <div class="row" style="gap: 8px; align-items: center">
        <span v-html="icon('lock')" />
        <b v-if="needsInputs && repair">发起修复前需补准入输入</b>
        <b v-else-if="needsInputs">入口准入没过 · {{ admit.at }} 由 {{ admit.by }} 判</b>
        <b v-else>准入输入</b>
        <span class="spacer" style="flex: 1" />
        <button v-if="canEditInputs" class="btn small" :disabled="busy || !scopedDetail" @click="toggleFix">{{ fixing ? '收起补录' : '补输入' }}</button>
      </div>
      <ul v-if="needsInputs" class="admit-list">
        <li v-for="(r, i) in rejectLines" :key="i">{{ r }}</li>
      </ul>
      <div v-if="!canBacklog" class="small muted">由 BA 补录准入输入。</div>
      <div v-else-if="!canEditInputs" class="small muted">本轮准入输入已锁定。</div>
      <div v-else-if="specInputsEditable" class="small muted">规格中的字段须纳入声明的数据范围，DA 才能确认方案。</div>
      <div v-if="fixing && canEditInputs" class="admit-fix">
        <div v-if="!specInputsEditable" class="small muted">按「补哪」的顺序逐项补，发起时会重新判。</div>
        <div v-if="inputSummaryLimited" class="small muted">账本摘要每项最多显示 20 条。修改范围或口径时，请填写要保留的完整列表。</div>
        <label>验收口径（每行一条，写成「当……则……」）
          <textarea v-model="fix.accept" rows="2" placeholder="当业主提交缴费单，则应生成幂等键且重复提交不重复入账" /></label>
        <label>数据范围（库表 / 字段，逗号或换行分隔）
          <input v-model="fix.data" placeholder="fee.bill.amount, fee.bill.due_date" /></label>
        <div class="row" style="gap: 8px">
          <label style="flex: 1">验收人<input v-model="fix.acceptBy" placeholder="BA 业务" /></label>
          <label style="flex: 1">合规背责人<input v-model="fix.complyBy" placeholder="SA 系统" /></label>
        </div>
        <div class="row" style="gap: 6px">
          <button class="btn primary small" :disabled="busy" @click="submitFix">补进账本</button>
        </div>
      </div>
    </div>

    <SpecDeliveryPanel
      v-if="specEligible && !repairCode"
      :key="itemKey"
      :current="specCurrent"
      :base="codeBase"
      :base-spec="specDelivery.baseSpec"
      :history="specDelivery.history || []"
      :approved-design="approvedDesign"
      :can-edit="canEditSpec"
      :can-review="canBuild && S.role === 'DA'"
      :locked="specLocked"
      :failed="specFailed"
      :offer-ba-session="!baSessionReady"
      :busy="busy || specLoading || !!specError"
      :submit-action="updateSpecDelivery"
      @activate-ba="activateBASession"
      @edit-code="openCode"
    />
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
        <template v-else-if="!canBuild">当前角色没有 build 权限（DA 专属）</template>
        <template v-else-if="specLoading">正在读取规格交付状态。</template>
        <template v-else-if="specError">请先重新读取规格交付状态。</template>
        <template v-else-if="specEligible && !specCurrent">当前按普通交付流程发起。BA 首次保存业务规格可启用规格交付。</template>
        <template v-else-if="specCurrent?.stage === 'blocked'">开启新轮次后可以重新发起交付。</template>
        <template v-else>生成制品、收敛、提交、测试并构建。机器完成后进入验证。</template>
      </span>
    </div>

    <div v-if="hasWorkflow && (item.run === 'verified' || waitingForTag) && deliveryUnit" class="row wrap" style="gap: 8px; margin-bottom: 9px">
      <button class="btn small primary" @click="openVerification">前往验证</button>
      <span v-if="repair" class="small muted">机器交付已完成，请 BA 重验 {{ repair.check }}。</span>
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
  </template>
</template>
