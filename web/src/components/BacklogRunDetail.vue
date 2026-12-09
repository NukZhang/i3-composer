<script>
const statuses = {
  queued: ['排队中', 't-warn'],
  clarification: ['待补执行契约', 't-warn'],
  running: ['执行中', 't-warn'],
  intervention: ['待介入', 't-warn'],
  passed: ['自动步骤通过', 't-ok'],
  failed: ['执行失败', 't-err'],
};

export function runStatus(status, previewAvailable = false, validity) {
  if (status === 'passed' && validity?.status === 'changed') return ['历史执行 · 版本已过期', 't-warn'];
  if (status === 'passed' && validity?.status === 'unknown') return ['执行已记录 · 当前版本判不了', 't-warn'];
  if (status === 'passed' && !previewAvailable) return ['自动执行已记录', 't-warn'];
  return statuses[status] ?? ['判不了', 't-warn'];
}

export function isActiveBacklogRun(run) {
  return run?.status === 'queued' || run?.status === 'running';
}
</script>

<script setup>
import { computed, onMounted, onUnmounted, reactive, ref, useId, watch } from 'vue';
import { api } from '../api.js';
import { S } from '../store.js';
import BacklogCommitEvidence from './BacklogCommitEvidence.vue';
import BacklogOpinion, { normalizedOpinion } from './BacklogOpinion.vue';
import BacklogRunTimeline, { backlogRunStepNames } from './BacklogRunTimeline.vue';
import BacklogTestReport from './BacklogTestReport.vue';

const props = defineProps({
  projectId: { type: String, required: true },
  unitId: { type: String, required: true },
  generationId: { type: String, required: true },
  run: { type: Object, required: true },
  canBuild: { type: Boolean, required: true },
  reload: { type: Function, required: true },
  selectRun: { type: Function, default: null },
  comparisonRevision: { type: Number, required: true },
  readFailure: { type: Object, default: null },
  focusManual: { type: Boolean, default: false },
});

const id = useId();
const target = computed(() => [props.projectId, props.unitId, props.generationId, props.run.id]);
const recoveryReasons = {
  'dispatch-missing': '未找到此预约对应的工作流。',
  'started-missing': '已启动的工作流暂时无法定位，请重新核对运行状态。',
  unavailable: '暂时无法核对工作流状态，请重新读取运行记录。',
};
const intervention = computed(() => {
  const run = props.run;
  const recovery = run.recovery?.status === 'intervention' ? run.recovery : null;
  const step = recovery?.step || run.timeline?.currentStep || (run.status === 'queued' ? 'request' : 'workflow');
  if (props.readFailure?.active) return { step, reason: props.readFailure.reason };
  return recovery ? { step, reason: recoveryReasons[recovery.reason] || recovery.reason } : null;
});
const stageFailures = { generate: '生成受阻', check: '源码检查失败', tests: '自动测试失败' };
const status = computed(() => {
  if (intervention.value) return runStatus('intervention');
  const failure = props.run.status === 'failed' && stageFailures[props.run.result?.stage];
  return failure ? [failure, 't-err'] : runStatus(props.run.status, previewAvailable.value, effectiveValidity.value);
});
const workspaceInputs = computed(() => (props.run.inputs ?? []).filter(input => ['ad', 'at', 'proto'].includes(input.kind.toLowerCase())));
const sourceCommands = [
  { id: 'list', label: '依赖解析' },
  { id: 'vet', label: '静态检查' },
  { id: 'build', label: '编译' },
];
const sourceChecks = computed(() => new Map((props.run.sourceCheck?.steps ?? []).map(step => [step.command, step])));
// ISS-06：这一步真正跑了什么命令。旧账本没有命令清单时这里是空的，
// 页面写明判不了，而不是拿步骤名「go vet」冒充完整命令行。
const sourceCommandsRun = computed(() => props.run.sourceCheck?.commands ?? []);
// ISS-06：四类证据各自的闸。空数组表示这一轮还没有提交证据——
// 那时候不画「判不了」，而是整块不出现，避免拿四条灰条冒充「查过了」。
const evidenceGates = computed(() => props.run.evidenceGates ?? []);
const evidencePassed = computed(() => evidenceGates.value.filter(gate => gate.ok && !gate.unknown).length);;
const lockedPreviewURL = computed(() => props.run.result?.previewReady === true ? api.backlogRunPreviewURL(...target.value) : '');
const recordedRuntimeHealth = computed(() => {
  const { status, result } = props.run;
  return status === 'passed' && result?.stage === 'ready' &&
    result.previewReady === true && result.runtimeHealthStatus === 200;
});
const previewStatus = ref(null);
const previewAvailable = computed(() => !!lockedPreviewURL.value && previewStatus.value?.status === 'ready');
const buildLogURL = computed(() => props.run.buildEvidence?.artifact?.logDigest
  ? api.backlogRunBuildLogURL(...target.value) : '');
const buildFacts = computed(() => {
  const evidence = props.run.buildEvidence;
  if (!evidence) return [];
  const artifact = evidence.artifact;
  return [
    ['commit-number', '提交号', evidence.commitNumber],
    ['tree-sha', '提交树摘要', evidence.treeSha],
    ['workspace-digest', '工作区摘要', evidence.workspaceDigest],
    ['test-log-digest', '测试日志摘要', evidence.testLogDigest],
    ['binary-digest', '二进制摘要', artifact?.binaryDigest],
    ['image-ref', '镜像引用', artifact?.imageRef],
    ['image-digest', '镜像摘要', artifact?.imageDigest],
    ['log-digest', '构建日志摘要', artifact?.logDigest],
  ];
});

function shortBuildDigest(value) {
  return value.length > 24 ? value.slice(0, 20) + '…' : value;
}

const timelineLinks = computed(() => ({
  inputs: props.run.snapshotSeq ? { href: '#' + id + '-inputs' } : null,
  workspace: props.run.workspace?.digest ? { href: api.backlogRunWorkspaceURL(...target.value), download: true } : null,
  'source-check': props.run.sourceCheck ? { href: '#' + id + '-source-check' } : null,
  'test-report': props.run.testReport ? { href: '#' + id + '-test-report' } : null,
  'test-log': props.run.testReport?.logDigest ? { href: api.backlogRunTestLogURL(...target.value), download: true } : null,
  commit: props.run.commitEvidence ? { href: '#' + id + '-commit-evidence' } : null,
  'image-build': props.run.buildEvidence ? { href: '#' + id + '-build-evidence' } : null,
  'build-log': buildLogURL.value ? { href: buildLogURL.value, download: true } : null,
  preview: previewAvailable.value ? { href: lockedPreviewURL.value, newTab: true } : null,
}));
// 两个接口可能读到不同的账本快照。任一侧已有过期证据时，不能显示当前验收完成。
const effectiveValidity = computed(() => {
  const detail = props.run.validity;
  const freshness = previewStatus.value?.freshness || (previewAvailable.value ? 'unknown' : '');
  if (detail?.status === 'changed' || detail?.status === freshness) return detail;
  if (freshness === 'changed' || freshness === 'unknown') {
    return {
      status: freshness,
      reason: previewStatus.value?.freshnessReason ||
        (freshness === 'changed' ? '版本已过期，此处继续展示原执行。' : '判不了是否为当前版本，请核对输入与代码证据。'),
    };
  }
  return detail;
});
const runReadOnly = computed(() => ['changed', 'unknown'].includes(effectiveValidity.value?.status));
const freshnessHint = computed(() => {
  if (effectiveValidity.value?.status === 'changed') return '历史预览';
  if (effectiveValidity.value?.status === 'unknown') return '判不了预览是否对应当前输入。';
  return '';
});
const nodeNames = {
  'lock-inputs': '锁定输入', 'generate-backlog': '生成 Backlog', 'confirm-backlog': '确认 Backlog',
  workspace: '生成代码', 'source-check': '源码检查', tests: '自动测试', commit: '提交',
  build: '构建镜像', runtime: '启动与健康检查', preview: '预览',
};
function retryStepName(stage) {
  return backlogRunStepNames[stage] || nodeNames[stage] || stage || '判不了';
}

const rerun = computed(() => (effectiveValidity.value?.rerun ?? []).map(node => nodeNames[node] || node).join(' → '));
const changedInputs = computed(() => (effectiveValidity.value?.changedInputs ?? [])
  .map(kind => kind === 'proto' ? '原型' : kind.toUpperCase()).join('、'));
const checks = computed(() => new Map((props.run.checks ?? []).map(check => [check.id, check])));
const automaticIds = computed(() => props.run.automaticTestIds ?? []);
const manualIds = computed(() => props.run.manualTestIds ?? []);
const passedIds = computed(() => new Set(props.run.result?.passedTestIds ?? []));
const canTest = computed(() => props.run.status === 'passed' && !runReadOnly.value && S.acts.includes('test'));
const pendingManual = computed(() => manualIds.value.filter(id => !manualFact(id)).length);
const failedManual = computed(() => manualIds.value.some(id => manualFact(id)?.passed === false));
const allAutomaticTestsPassed = computed(() => automaticIds.value.length > 0 &&
  automaticIds.value.every(id => passedIds.value.has(id)) &&
  ['commit', 'build', 'runtime', 'ready'].includes(props.run.result?.stage));

const comparison = ref(null);
const comparisonLoading = ref(false);

const previewPollInterval = 9000;
const previewRequestTimeout = 20000;
let previewTimer;
let previewRead;

function stopPreviewCheck() {
  clearTimeout(previewTimer);
  previewRead?.abort();
  previewRead = null;
}

async function checkPreview({ reset = false } = {}) {
  if (reset) previewStatus.value = null;
  if (!lockedPreviewURL.value || document.visibilityState !== 'visible' || previewRead) return;
  clearTimeout(previewTimer);
  const controller = new AbortController();
  previewRead = controller;
  const deadline = setTimeout(() => controller.abort(), previewRequestTimeout);
  try {
    const result = await api.backlogRunPreviewStatus(...target.value, controller.signal);
    if (previewRead !== controller) return;
    previewStatus.value = ['ready', 'unavailable', 'blocked'].includes(result?.status)
      ? result
      : { status: 'unavailable', reason: '预览健康检查未返回有效状态。' };
  } catch (error) {
    if (previewRead !== controller) return;
    const result = error.body;
    previewStatus.value = ['unavailable', 'blocked'].includes(result?.status)
      ? result
      : { status: 'unavailable', reason: controller.signal.aborted ? '预览健康检查超时。' : error.message || '暂时无法核对预览。' };
  } finally {
    clearTimeout(deadline);
    if (previewRead === controller) {
      previewRead = null;
      if (document.visibilityState === 'visible' && lockedPreviewURL.value) {
        previewTimer = setTimeout(checkPreview, previewPollInterval);
      }
    }
  }
}

function updatePreviewVisibility() {
  if (document.visibilityState === 'visible') checkPreview({ reset: true });
  else stopPreviewCheck();
}

// 普通投影刷新不打断正在进行的核对。健康轮询保留上次读数，直到有新结果。
watch([lockedPreviewURL, () => S.role, () => props.comparisonRevision], () => {
  stopPreviewCheck();
  checkPreview({ reset: true });
}, { immediate: true });

// 结构比较读锁定运行的证据，独立于本次健康读数。
watch([lockedPreviewURL, () => props.comparisonRevision], async ([url], _before, onCleanup) => {
  comparison.value = null;
  comparisonLoading.value = !!url;
  if (!url) return;
  const controller = new AbortController();
  onCleanup(() => controller.abort());
  try {
    const result = await api.backlogRunComparison(...target.value, controller.signal);
    if (!controller.signal.aborted) comparison.value = result;
  } catch {
    if (!controller.signal.aborted) comparison.value = { status: 'unknown', reason: '暂时无法读取对比结果。' };
  } finally {
    if (!controller.signal.aborted) comparisonLoading.value = false;
  }
}, { immediate: true });

const contractText = ref('');
const contractError = ref('');
const contractGaps = ref([]);
const runtimeRetryError = ref('');
const stageRetryError = ref('');
const opinions = reactive({ contract: '', dispatch: '', stage: '', runtime: '' });
const manualDrafts = reactive(new Map());
const saving = ref(false);
const writeDisabled = computed(() => saving.value || !!S.degraded || !!props.readFailure);
const visibleGaps = computed(() => contractGaps.value.length ? contractGaps.value : (props.run.gaps ?? []));
const canSubmitContract = computed(() => props.run.status === 'clarification' && !runReadOnly.value && props.canBuild);
const canDispatch = computed(() => props.canBuild || S.acts.includes('runBacklog'));
const failedStage = computed(() => {
  const timeline = props.run.timeline;
  const failures = timeline?.steps?.filter(step => step.state === 'failed') ?? [];
  return (failures.find(step => step.id === timeline?.currentStep) ?? failures[0])?.id || props.run.result?.stage;
});
const stageRetryFailure = computed(() => props.run.status === 'failed' &&
  failedStage.value !== 'runtime' && props.run.result?.stage !== 'runtime');
const stageRetryPlan = computed(() => {
  const plan = props.run.retryPlan;
  if (stageRetryFailure.value && effectiveValidity.value?.status === 'current' && plan?.stage && plan.stage !== 'runtime') {
    return plan;
  }
  return null;
});
const stageRetrySeq = computed(() => {
  const run = props.run;
  if (!canDispatch.value || !stageRetryPlan.value || run.retryRunId || run.retryBlockedReason) return 0;
  return Number.isSafeInteger(run.retryAfterSeq) && run.retryAfterSeq > 0 ? run.retryAfterSeq : 0;
});
const dispatchMissing = computed(() => props.run.recovery?.status === 'intervention' && props.run.recovery.reason === 'dispatch-missing');
const canRetryDispatch = computed(() => props.run.status === 'queued' && effectiveValidity.value?.status === 'current' &&
  !props.readFailure && dispatchMissing.value && Number.isSafeInteger(props.run.dispatchSourceSeq) && props.run.dispatchSourceSeq > 0 &&
  !props.run.runtimeRetryPending && !(props.run.runtimeRetryFromSeq > 0) && canDispatch.value);
const runtimeRetryPending = computed(() => props.run.status === 'queued' && props.run.runtimeRetryPending === true);
const runtimeRetrySeq = computed(() => {
  const run = props.run;
  if (effectiveValidity.value?.status !== 'current' || !canDispatch.value) return 0;
  if (!runtimeRetryPending.value && run.status !== 'failed') return 0;
  if (runtimeRetryPending.value && intervention.value && !dispatchMissing.value) return 0;
  const seq = runtimeRetryPending.value ? run.runtimeRetryFromSeq : run.runtimeRetryAfterSeq;
  return Number.isSafeInteger(seq) && seq > 0 ? seq : 0;
});
watch(() => S.role, () => {
  for (const key of Object.keys(opinions)) opinions[key] = '';
  for (const draft of manualDrafts.values()) draft.opinion = '';
});
watch(() => props.run.dispatchSourceSeq, () => {
  opinions.dispatch = '';
}, { flush: 'sync' });
watch(runtimeRetrySeq, (seq, previous) => {
  if (seq && seq !== previous) opinions.runtime = '';
});

const groups = computed(() => [
  {
    title: '自动测试',
    manual: false,
    tests: automaticIds.value.map(id => ({ id, check: checks.value.get(id), passed: passedIds.value.has(id) })),
  },
  {
    title: '人工验证',
    manual: true,
    tests: manualIds.value.map(id => ({
      id, check: checks.value.get(id), fact: manualFact(id), draft: manualDrafts.get(id),
    })),
  },
]);

let mounted = true;
let manualSection;

function setManualSection(section) {
  manualSection = section;
}

onMounted(() => {
  if (props.focusManual) manualSection?.focus();
  document.addEventListener('visibilitychange', updatePreviewVisibility);
});

watch(manualIds, ids => {
  for (const testId of ids) {
    if (!manualDrafts.has(testId)) manualDrafts.set(testId, { outcome: '', evidence: '', opinion: '', error: '' });
  }
}, { immediate: true });

onUnmounted(() => {
  mounted = false;
  document.removeEventListener('visibilitychange', updatePreviewVisibility);
  stopPreviewCheck();
});

const contractExample = JSON.stringify({
  spec: {
    entity: '领料单',
    fields: [{ name: 'reference', label: '领料单号', kind: 'text', required: true }],
    scenarios: [{ id: 'AC-001', action: 'register', input: { reference: 'LL-001' }, expectedStatus: 201 }],
  },
  stories: [{ storyId: 'US-001', actions: ['register'] }],
}, null, 2);

async function save(send, afterSave = () => props.reload()) {
  saving.value = true;
  try {
    const result = await send();
    if (mounted) await afterSave(result);
  } finally {
    saving.value = false;
  }
}

async function submitContract() {
  let contract;
  try {
    contract = JSON.parse(contractText.value);
  } catch (e) {
    contractError.value = 'JSON 格式有误。' + e.message;
    return;
  }
  if (typeof contract?.spec?.entity !== 'string' || !Array.isArray(contract.spec.fields) ||
    !Array.isArray(contract.spec.scenarios) || !Array.isArray(contract.stories)) {
    contractError.value = '请填写含 spec（entity、fields、scenarios）和 stories 的 JSON 对象。';
    return;
  }
  await sendContract(contract);
}

async function sendContract(contract) {
  const opinion = normalizedOpinion(opinions.contract);
  if (!canSubmitContract.value || writeDisabled.value || !opinion) return;
  contractError.value = '';
  contractGaps.value = [];
  try {
    await save(async () => {
      await api.submitBacklogRunContract(...target.value, contract, opinion);
      opinions.contract = '';
    });
  } catch (e) {
    contractError.value = e.message;
    if (Array.isArray(e.body?.gaps)) contractGaps.value = e.body.gaps;
    if (!e.status || e.status === 409 || e.status >= 500) await props.reload();
  }
}

async function retryDispatch() {
  const opinion = normalizedOpinion(opinions.dispatch);
  if (!canRetryDispatch.value || writeDisabled.value || !opinion) return;
  const expectedSourceSeq = props.run.dispatchSourceSeq;
  contractError.value = '';
  await save(async () => {
    try {
      await api.dispatchBacklogRun(...target.value, opinion, expectedSourceSeq);
      opinions.dispatch = '';
      return {};
    } catch (e) {
      contractError.value = e.message;
      // 派发可能已经被接受。即使此回读被刷新抢占，也要等到新详情才能再次派发。
      if (!e.status || e.status === 408 || e.status >= 500) {
        return { reason: '暂时无法确认派发结果。' };
      }
      return e.status === 409 ? {} : null;
    }
  }, refresh => refresh ? props.reload(refresh.reason) : undefined);
}

function retryRunHref(runId) {
  return '/?' + new URLSearchParams({
    backlogProject: props.projectId, backlogUnit: props.unitId,
    backlogGeneration: props.generationId, backlogRun: runId,
  });
}

function selectRetryRun(runId) {
  if (props.selectRun) return props.selectRun(runId);
  window.location.assign(retryRunHref(runId));
}

function followRetryRun(event, runId) {
  if (!props.selectRun || event.button !== 0 || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
  event.preventDefault();
  return selectRetryRun(runId);
}

async function retryFromFailedStage() {
  const previousFinishedSeq = stageRetrySeq.value;
  const opinion = normalizedOpinion(opinions.stage);
  if (!previousFinishedSeq || writeDisabled.value || !opinion) return;
  stageRetryError.value = '';
  await save(async () => {
    try {
      const child = await api.retryBacklogRun(...target.value, previousFinishedSeq, opinion);
      if (typeof child?.id !== 'string' || !child.id || child.id === props.run.id) {
        throw new Error('暂未取得重试执行，请刷新运行记录后核对。');
      }
      opinions.stage = '';
      return child.id;
    } catch (e) {
      // 响应丢失时子执行可能已预约，先回读原执行上的关联。
      stageRetryError.value = e.message;
      return '';
    }
  }, childId => childId ? selectRetryRun(childId) : props.reload());
}

async function retryRuntime() {
  const previousFinishedSeq = runtimeRetrySeq.value;
  const opinion = normalizedOpinion(opinions.runtime);
  if (!previousFinishedSeq || writeDisabled.value || !opinion) return;
  runtimeRetryError.value = '';
  await save(async () => {
    try {
      await api.retryBacklogRunRuntime(...target.value, previousFinishedSeq, opinion);
      opinions.runtime = '';
    } catch (e) {
      // 调度报错前可能已记录重试请求。重读详情才能继续使用原终态序号。
      runtimeRetryError.value = e.message;
    }
  });
}

function manualFact(testId) {
  const facts = props.run.manual;
  return facts && Object.hasOwn(facts, testId) ? facts[testId] : null;
}

async function saveManual(testId) {
  if (!canTest.value || writeDisabled.value) return;
  const draft = manualDrafts.get(testId);
  const evidence = draft.evidence.trim();
  const opinion = normalizedOpinion(draft.opinion);
  if (!draft.outcome || !evidence) {
    draft.error = '请选择人工判定并填写证据。';
    return;
  }
  if (!opinion) return;
  draft.error = '';
  try {
    await save(() => api.recordBacklogRunManual(...target.value, {
      testId, passed: draft.outcome === 'passed', evidence, opinion,
    }));
    draft.outcome = '';
    draft.evidence = '';
    draft.opinion = '';
  } catch (e) {
    draft.error = e.message;
    if (e.status === 409) await props.reload();
  }
}
</script>

<template>
  <article class="run-detail" :aria-labelledby="id + '-heading'">
    <header class="run-detail-header">
      <h6 :id="id + '-heading'">运行详情 <code>{{ run.id }}</code></h6>
      <span role="status" class="tag" :class="status[1]">{{ status[0] }}</span>
      <a v-if="previewAvailable" class="btn small" :href="lockedPreviewURL" target="_blank" rel="noopener noreferrer">
        打开交互预览（新标签页）
      </a>
    </header>
    <p class="small muted" data-testid="backlog-pause-unsupported">在线暂停暂不支持</p>
    <section v-if="intervention" class="run-preview-status" data-testid="backlog-run-recovery" aria-label="运行待介入">
      <p class="small t-warn" role="status">
        {{ intervention.reason || '暂时无法确认执行状态。' }}
        <span v-if="readFailure"> 显示的是上次读取的证据。</span>
      </p>
      <button class="btn small" type="button" @click="reload()">重新核对运行状态</button>
    </section>
    <section v-if="runReadOnly" :id="id + '-validity'" class="run-preview-status" aria-label="结果有效性" tabindex="-1">
      <p class="small t-warn" role="status">{{ effectiveValidity.reason }}</p>
      <p v-if="changedInputs" class="small">变更输入：{{ changedInputs }}</p>
      <p v-if="rerun" class="small">需重跑：{{ rerun }}</p>
      <p class="small">本轮保留为只读证据。请核对最新输入与 Backlog 确认版本后发起新执行。</p>
    </section>
    <section v-if="lockedPreviewURL" class="run-preview-status" aria-label="预览状态">
      <p class="small" role="status">
        <span v-if="!previewStatus" class="muted">正在核对预览</span>
        <template v-else>
          <span v-if="previewAvailable" class="t-ok">预览健康</span>
          <span v-else-if="previewStatus.status === 'blocked'" class="t-warn">预览受阻</span>
          <span v-else class="t-warn">预览不可用</span>
          <span v-if="previewStatus.reason"> · {{ previewStatus.reason }}</span>
        </template>
      </p>
      <p v-if="freshnessHint" class="small t-warn">{{ freshnessHint }}</p>
      <p v-if="runReadOnly && previewAvailable" class="small muted">预览保留为只读证据。</p>
    </section>
    <p v-if="run.status === 'passed' && (failedManual || pendingManual || previewAvailable || runReadOnly)" class="small" role="status">
      <span v-if="failedManual" class="t-err">人工验证未通过</span>
      <span v-else-if="pendingManual" class="t-warn">待人工验证 {{ pendingManual }} 项</span>
      <template v-else>
        <span v-if="!manualIds.length" class="muted">无需人工验证。 </span>
        <span v-if="effectiveValidity?.status === 'current'" class="t-ok">业务验收完成</span>
        <span v-else-if="effectiveValidity?.status === 'changed' && manualIds.length" class="muted">历史人工验证已通过</span>
        <span v-else class="muted">已记录本轮验收证据</span>
      </template>
    </p>
    <p v-else-if="run.status !== 'passed' && allAutomaticTestsPassed" class="small t-ok">自动测试通过</p>
    <dl :id="id + '-inputs'" class="run-facts" aria-label="锁定输入" tabindex="-1">
      <dt>目标环境</dt><dd>{{ { dev: '开发', test: '测试' }[run.environment] || run.environment }}</dd>
      <dt>锁定版本</dt><dd>确认 #{{ run.confirmationSeq }}，快照 #{{ run.snapshotSeq }}</dd>
      <template v-if="run.snapshotHash"><dt>快照摘要</dt><dd><code>{{ run.snapshotHash }}</code></dd></template>
      <template v-if="run.includedStoryIds?.length"><dt>本轮 Story</dt><dd>{{ run.includedStoryIds.join('、') }}</dd></template>
      <template v-if="run.result?.stage"><dt>执行阶段</dt><dd>{{ run.result.stage }}</dd></template>
      <template v-if="run.result?.commit"><dt>提交包摘要</dt><dd><code>{{ run.result.commit }}</code></dd></template>
      <template v-if="run.result?.imageDigest"><dt>镜像摘要</dt><dd><code>{{ run.result.imageDigest }}</code></dd></template>
      <template v-if="run.result?.containerId"><dt>容器</dt><dd><code>{{ run.result.containerId }}</code></dd></template>
      <template v-if="recordedRuntimeHealth">
        <dt>启动时健康检查</dt><dd data-testid="backlog-runtime-health">HTTP {{ run.result.runtimeHealthStatus }}</dd>
      </template>
    </dl>
    <BacklogRunTimeline v-if="run.timeline || intervention" :timeline="run.timeline || {}"
      :links="timelineLinks" :intervention-step="intervention?.step" />
    <BacklogCommitEvidence v-if="run.commitEvidence || run.result?.commit" :id="id + '-commit-evidence'"
      :evidence="run.commitEvidence" />
    <section v-if="evidenceGates.length" :id="id + '-evidence-gates'" class="run-evidence-gates"
      data-testid="backlog-evidence-gates" aria-label="证据闸" tabindex="-1">
      <h6>证据闸 · {{ evidencePassed }}/{{ evidenceGates.length }} 通过<template v-if="evidencePassed !== evidenceGates.length">
          · {{ evidenceGates.filter(g => g.unknown).length }} 判不了</template></h6>
      <!-- 判不了的用灰「?」，不画绿勾：缺证据不等于查过了（宪法 II）。 -->
      <div class="row wrap" style="gap: 6px">
        <span v-for="gate in evidenceGates" :key="gate.key" class="achip"
          :style="'border-color:' + (gate.unknown ? 'var(--line-e)' : (gate.ok ? 'var(--line-ok)' : 'var(--line-err)'))">
          <b :style="{ color: gate.unknown ? 'var(--tx-9)' : (gate.ok ? 'var(--ok)' : 'var(--err)') }">{{ gate.unknown ? '?' : (gate.ok ? '✓' : '✕') }}</b>
          {{ gate.label }}
          <span style="color: var(--tx-9); margin-left: 5px">{{ gate.detail }}</span>
        </span>
      </div>
    </section>
    <section v-if="run.buildEvidence" :id="id + '-build-evidence'" class="run-build-evidence" data-testid="backlog-build-evidence"
      aria-label="镜像构建证据" tabindex="-1">
      <h6>镜像构建证据</h6>
      <dl class="run-facts">
        <template v-for="[field, label, value] in buildFacts" :key="field">
          <dt>{{ label }}</dt>
          <dd :data-build-field="field">
            <code v-if="value" :title="value">{{ field === 'image-ref' ? value : shortBuildDigest(value) }}</code>
            <span v-else class="muted">判不了</span>
          </dd>
        </template>
      </dl>
      <a v-if="buildLogURL" class="btn small" :href="buildLogURL" download>下载构建日志</a>
    </section>
    <section v-if="run.workspace" aria-label="代码工作区">
      <h6>代码工作区</h6>
      <dl class="run-facts">
        <dt>代码版本</dt><dd><code>{{ run.workspace.digest }}</code></dd>
        <dt>生成器版本</dt><dd><code>{{ run.workspace.generator }}</code></dd>
        <dt>Backlog</dt><dd>{{ run.generationId }} · 确认 #{{ run.confirmationSeq }}</dd>
        <template v-for="input in workspaceInputs" :key="input.kind">
          <dt>{{ input.kind.toLowerCase() === 'proto' ? '原型' : input.kind.toUpperCase() }}</dt>
          <dd>{{ input.version || '判不了' }}<template v-if="input.sourceSeq"> · 账本 #{{ input.sourceSeq }}</template></dd>
        </template>
      </dl>
      <a class="btn small" :href="api.backlogRunWorkspaceURL(...target)" download>下载代码工作区</a>
    </section>
    <section v-if="run.sourceCheck" :id="id + '-source-check'" aria-label="源码检查报告" tabindex="-1">
      <h6>源码检查报告</h6>
      <dl class="run-facts">
        <dt>代码版本</dt><dd><code>{{ run.sourceCheck.workspaceDigest }}</code></dd>
        <template v-for="command in sourceCommands" :key="command.id">
          <dt>{{ command.label }} <code>go {{ command.id }}</code></dt>
          <dd>
            <span v-if="!sourceChecks.has(command.id)" class="muted">未执行</span>
            <template v-else-if="sourceChecks.get(command.id).error">
              <span class="t-err">失败</span>
              <pre class="source-check-error">{{ sourceChecks.get(command.id).error }}</pre>
            </template>
            <span v-else class="t-ok">通过</span>
          </dd>
        </template>
        <dt>执行命令</dt>
        <dd data-testid="source-check-commands">
          <span v-if="sourceCommandsRun.length" class="source-check-commands">
            <code v-for="(row, index) in sourceCommandsRun" :key="index">
              {{ row.command }}<span v-if="row.outcome === 'failed'" class="t-err"> · 执行失败</span>
            </code>
          </span>
          <span v-else class="muted">判不了：这份检查报告没有回传命令清单。</span>
        </dd>
      </dl>
    </section>
    <BacklogTestReport v-if="run.testReport" :id="id + '-test-report'" tabindex="-1"
      :report="run.testReport" :checks="checks" :log-url="api.backlogRunTestLogURL(...target)" />
    <p v-if="run.result?.error" class="t-err" role="alert">{{ run.result.error }}</p>
    <p v-if="runtimeRetryError && (runtimeRetrySeq || run.status === 'failed')" class="small t-err" role="alert">{{ runtimeRetryError }}</p>
    <p v-if="runtimeRetrySeq && runtimeRetryPending" :id="id + '-runtime-retry-hint'" class="small muted" role="status">
      启动重试请求已记录。如果调度未完成，可再次点击，继续同一次启动重试。
    </p>
    <div v-if="runtimeRetrySeq" data-testid="backlog-run-runtime-retry">
      <BacklogOpinion v-model="opinions.runtime" :disabled="writeDisabled" />
      <button class="btn small primary" type="button" :disabled="writeDisabled || !normalizedOpinion(opinions.runtime)"
        :aria-describedby="runtimeRetryPending ? id + '-runtime-retry-hint' : undefined"
        @click="retryRuntime">重试启动实例</button>
    </div>
    <details v-if="run.runtimeFailures?.length" class="run-runtime-failures" data-testid="backlog-runtime-failures">
      <summary>历史启动失败（{{ run.runtimeFailures.length }} 次）</summary>
      <ol>
        <li v-for="failure in run.runtimeFailures" :key="failure.seq" :data-runtime-failure-seq="failure.seq">
          <div class="small muted">账本 #{{ failure.seq }} · <time :datetime="failure.at">{{ failure.at }}</time></div>
          <p class="small">{{ failure.reason }}</p>
        </li>
      </ol>
    </details>
    <section v-if="stageRetryFailure || run.retryParentId || run.retryRunId"
      class="run-checks" data-testid="backlog-stage-retry" aria-label="失败节点重试">
      <h6>失败节点重试</h6>
      <div v-if="stageRetryFailure && failedStage === 'tests'" data-testid="backlog-test-handoff" class="run-check">
        <p class="small"><strong>需要人工处理</strong></p>
        <p class="small muted">请核对失败的验收项并处理原因。修改锁定输入后，请使用新确认版本发起执行。</p>
        <a v-if="run.testReport" class="btn tiny" :href="'#' + id + '-test-report'">核对失败的测试报告</a>
      </div>
      <dl v-if="stageRetryFailure || run.retryStage" class="run-facts">
        <template v-if="stageRetryFailure">
          <dt>失败节点</dt><dd>{{ retryStepName(failedStage) }}</dd>
        </template>
        <template v-if="stageRetryPlan || run.retryStage">
          <dt>重试起点</dt><dd>{{ retryStepName(stageRetryPlan?.stage || run.retryStage) }}</dd>
        </template>
        <template v-if="stageRetryPlan">
          <dt>保留证据</dt><dd>{{ stageRetryPlan.retained?.map(retryStepName).join('、') || '无' }}</dd>
        </template>
      </dl>
      <p v-if="stageRetryError" class="small t-err" role="alert">{{ stageRetryError }}</p>
      <template v-if="stageRetryFailure && !run.retryRunId">
        <p v-if="runReadOnly" class="small muted">
          请查看<a :href="'#' + id + '-validity'">结果有效性</a>，并使用最新确认版本发起新执行。
        </p>
        <p v-else-if="run.retryBlockedReason" class="small muted">{{ run.retryBlockedReason }}</p>
        <p v-else-if="stageRetryPlan" :id="id + '-stage-retry-hint'" class="small muted">请先处理失败原因，再从重试起点继续。</p>
        <p v-else class="small muted">{{ run.retryAdvice || '判不了可安全重试的范围。请刷新运行记录后核对。' }}</p>
      </template>
      <BacklogOpinion v-if="stageRetrySeq" v-model="opinions.stage" :disabled="writeDisabled" />
      <div class="row wrap">
        <button v-if="stageRetrySeq" class="btn small primary" type="button"
          :disabled="writeDisabled || !normalizedOpinion(opinions.stage)"
          :aria-describedby="id + '-stage-retry-hint'" @click="retryFromFailedStage">从失败节点重试</button>
        <a v-if="run.retryRunId" class="btn small" :href="retryRunHref(run.retryRunId)"
          @click="followRetryRun($event, run.retryRunId)">查看重试执行</a>
        <a v-if="run.retryParentId" class="btn small" :href="retryRunHref(run.retryParentId)"
          @click="followRetryRun($event, run.retryParentId)">查看原执行</a>
      </div>
    </section>
    <section class="run-checks" aria-label="原型与运行态对比">
      <h6>原型与运行态对比</h6>
      <p class="small" role="status">
        <span v-if="comparisonLoading" class="muted">正在检查表单结构…</span>
        <span v-else-if="comparison?.status === 'differences'" class="t-err">发现结构差异（{{ comparison.differences.length }} 项）</span>
        <span v-else-if="comparison?.status === 'matched'">已检查的表单结构一致</span>
        <span v-else class="t-warn">判不了。{{ comparison?.reason || '执行尚无可核对的运行预览。' }}</span>
      </p>
      <details v-if="comparison?.differences?.length">
        <summary>查看差异</summary>
        <ul>
          <li v-for="diff in comparison.differences" :key="diff.side + diff.control.location">
            {{ diff.side === 'prototype' ? '运行态缺少' : '运行态新增' }}：{{ diff.control.label }}
            <code>{{ diff.control.location }}</code>
          </li>
        </ul>
      </details>
      <p class="small muted">未覆盖像素级还原。</p>
      <a class="btn small" :href="api.backlogRunComparisonURL(...target)" target="_blank" rel="noopener noreferrer">
        打开还原对比（新标签页）
      </a>
    </section>

    <section v-if="run.gaps?.length || run.status === 'clarification'" class="run-gaps">
      <h6>执行契约缺口</h6>
      <ul v-if="visibleGaps.length">
        <li v-for="(gap, index) in visibleGaps" :key="index">
          <code v-if="gap.storyId">{{ gap.storyId }}</code>
          <code v-if="gap.testId">{{ gap.testId }}</code>
          {{ gap.detail }}
        </li>
      </ul>
      <form v-if="canSubmitContract" class="run-form" data-testid="backlog-run-contract" @submit.prevent="submitContract">
        <label :for="id + '-contract'">执行契约 JSON</label>
        <p :id="id + '-contract-hint'" class="small muted">
          用锁定的 Story 和 AC 编号填写映射。自动场景填写 register 或 lookup，查询场景需注明 lookupExisting。
        </p>
        <textarea :id="id + '-contract'" v-model="contractText" :aria-describedby="id + '-contract-hint'"
          rows="8" spellcheck="false" class="mono" required :disabled="writeDisabled" />
        <details class="run-contract-example">
          <summary>查看 JSON 示例</summary>
          <pre>{{ contractExample }}</pre>
        </details>
        <BacklogOpinion v-model="opinions.contract" :disabled="writeDisabled" />
        <button class="btn small primary" type="submit"
          :disabled="writeDisabled || !normalizedOpinion(opinions.contract)">提交契约并继续</button>
      </form>
      <p v-else-if="run.status === 'clarification' && !runReadOnly" class="small muted">补交执行契约需要工作台会话。</p>
    </section>
    <p v-if="contractError && (run.status === 'clarification' || run.status === 'queued')" class="small t-err" role="alert">{{ contractError }}</p>
    <div v-if="canRetryDispatch" data-testid="backlog-run-dispatch-retry">
      <BacklogOpinion v-model="opinions.dispatch" :disabled="writeDisabled" />
      <button class="btn small primary" type="button" :disabled="writeDisabled || !normalizedOpinion(opinions.dispatch)"
        @click="retryDispatch">重试启动执行</button>
    </div>

    <section v-for="group in groups" :key="group.title" class="run-checks"
      :aria-label="group.manual ? '人工验证' : undefined"
      :tabindex="group.manual && focusManual ? -1 : undefined"
      :ref="group.manual && focusManual ? setManualSection : undefined">
      <h6>{{ group.title }}</h6>
      <p v-if="!group.tests.length" class="small muted">无</p>
      <div v-for="(test, index) in group.tests" :key="test.id" class="run-check">
        <header class="run-detail-header">
          <strong><code>{{ test.id }}</code> {{ test.check?.title }}</strong>
          <span v-if="test.fact" class="tag" :class="test.fact.passed ? 't-ok' : 't-err'">
            {{ test.fact.passed ? '人工通过' : '人工未通过' }}
          </span>
          <span v-else-if="group.manual" class="small muted">暂无人工结果</span>
          <span v-else-if="test.passed" class="tag t-ok">自动测试通过</span>
          <span v-else class="small muted">暂无自动通过证据</span>
        </header>
        <dl v-if="test.check" class="run-facts run-gwt">
          <dt>Given</dt><dd>{{ test.check.given }}</dd>
          <dt>When</dt><dd>{{ test.check.when }}</dd>
          <dt>Then</dt><dd>{{ test.check.then }}</dd>
        </dl>
        <p v-else class="small muted">判不了，暂缺锁定用例原文。</p>
        <dl v-if="test.fact" class="run-facts run-gwt">
          <dt>人工证据</dt><dd>{{ test.fact.evidence }}</dd>
          <dt>记录</dt><dd>{{ test.fact.by }} <time :datetime="test.fact.at">{{ test.fact.at }}</time></dd>
        </dl>
        <form v-if="test.draft && canTest" class="run-form"
          :data-testid="'backlog-run-manual-' + test.id" @submit.prevent="saveManual(test.id)">
          <div class="run-manual-outcome">
            <label :for="id + '-outcome-' + index">人工判定</label>
            <select :id="id + '-outcome-' + index" v-model="test.draft.outcome" required :disabled="writeDisabled">
              <option value="" disabled>请选择</option>
              <option value="passed">通过</option>
              <option value="failed">未通过</option>
            </select>
          </div>
          <label :for="id + '-evidence-' + index">人工证据</label>
          <textarea :id="id + '-evidence-' + index" v-model="test.draft.evidence"
            rows="2" required :disabled="writeDisabled" />
          <BacklogOpinion v-model="test.draft.opinion" :disabled="writeDisabled" />
          <button class="btn small" type="submit"
            :disabled="writeDisabled || !normalizedOpinion(test.draft.opinion)">保存人工结果</button>
          <p v-if="test.draft.error" class="small t-err" role="alert">{{ test.draft.error }}</p>
        </form>
      </div>
    </section>
  </article>
</template>

<style scoped>
.source-check-error { white-space: pre-wrap; overflow-wrap: anywhere; margin: 4px 0 0; }
.source-check-commands { display: flex; flex-direction: column; gap: 2px; }
.source-check-commands code { white-space: normal; overflow-wrap: anywhere; }
.run-detail { border-inline-start: 2px solid var(--accent); padding-inline-start: 12px; overflow-wrap: anywhere; }
.run-detail-header { display: flex; align-items: baseline; flex-wrap: wrap; gap: 4px 9px; }
.run-detail h6 { margin: 0; font-size: 13px; }
.run-detail-header code, .run-gaps code { margin-inline-end: 4px; }
.run-facts { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 3px 10px; margin: 8px 0; }
.run-facts dt { color: var(--tx-7); }
.run-facts dd { margin: 0; }
.run-build-evidence:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.run-evidence-gates:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.run-evidence-gates h6 { margin: 10px 0 4px; font-size: 13px; }
.run-gwt dd { max-width: 76ch; white-space: pre-wrap; }
.run-gaps { background: var(--bg-inset); border: 1px solid var(--line-e); border-radius: 6px; padding: 10px; margin: 12px 0; }
.run-gaps ul { margin: 6px 0; padding-inline-start: 18px; }
.run-checks { margin-top: 12px; }
.run-checks[tabindex="-1"]:focus-visible { outline: 2px solid var(--accent); outline-offset: 4px; }
.run-preview-status p { margin: 4px 0; }
.run-runtime-failures { margin: 8px 0; }
.run-runtime-failures summary { cursor: pointer; }
.run-runtime-failures ol { margin: 6px 0; padding-inline-start: 20px; }
.run-runtime-failures p { margin: 2px 0 6px; white-space: pre-wrap; }
.run-checks > h6 { padding: 4px 0; }
.run-check { border-top: 1px solid var(--line-e); padding: 8px 0; }
.run-form { display: grid; justify-items: start; gap: 6px; margin: 10px 0 0; max-width: 68ch; }
.run-form p { margin: 0; }
.run-form textarea { width: 100%; box-sizing: border-box; resize: vertical; }
.run-manual-outcome { display: flex; align-items: center; flex-wrap: wrap; gap: 6px 8px; }
.run-contract-example { max-width: 100%; min-width: 0; }
.run-contract-example summary { color: var(--tx-7); cursor: pointer; }
.run-contract-example pre { margin: 4px 0; white-space: pre-wrap; overflow-wrap: anywhere; }
.run-detail :is(a, button, summary, select, textarea):focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
</style>
