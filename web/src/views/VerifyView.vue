<script setup>
// VerifyView —— 真人验收台（紧凑主从分栏版 #IL1QYX）。
//
// 这一步不是看报告，是人自己上手跑一遍：照着清单操作、判过不过，
// 不过就提 bug。机器自检（四闸 / 评测台 / 知识库准确度）在构建页「质量报告」。
//
// 布局原则：
//   1. 顶部「交付总控栏」固定汇总进度、HEAD/tag 状态与高频主按钮（打开 test 页面 / 打 tag / 去发布编排）；
//   2. 中部「左目录 + 右详情」主从分栏：左栏定高内部滚动并支持状态/模块前缀/关键字筛选，不再把 50+ 条用例铺成整屏标签墙；
//   3. 底部「本轮提的 bug」0 条时收成一行状态条，有缺陷时自动展开。
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import AcceptTerminal from '../components/AcceptTerminal.vue';
import MaterialRuntime from '../components/MaterialRuntime.vue';
import SpecRuntime from '../components/SpecRuntime.vue';
import EnvDataBoundaryNotice from '../components/EnvDataBoundaryNotice.vue';
import { S, unitKind, currentAgent, currentUnit, toast, refresh, sourceStateLabel } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { kindCls, kindText } from '../derive.js';

const kind = computed(() => unitKind());
const unit = computed(() => currentUnit() || {});
const material = computed(() => unit.value.profile === 'material-inbound');
const agentUnit = computed(() => kind.value === 'agent');
const agent = computed(() => currentAgent());
const state = computed(() => S.stateStatus === 'ready' && S.state?.pbc === S.pbcId ? S.state : null);
const stateFailed = computed(() => S.stateStatus === 'error');
const defects = computed(() => state.value?.defects || []);
const chats = computed(() => state.value?.chats || []);
const can = (a) => (S.acts || []).includes(a);
const head = computed(() => state.value?.commits?.[0] || null);
const specHead = computed(() => state.value?.specHead || null);
const testApp = computed(() => state.value?.testApp);
const testStarting = ref(false);
const checkCommit = computed(() => state.value?.checkCommit || '');
const checks = computed(() => {
  if (kind.value !== 'agent' && head.value && checkCommit.value !== head.value.no) return [];
  return state.value?.checks || [];
});

// 左栏筛选：状态 + AI 预审结论 + 模块前缀（如 AT-AUTH / AT-INV）+ 搜索词
const statusFilter = ref('all'); // all | todo | pass | fail
const aiFilter = ref('all'); // all | pass | fail | unknown | attention
const groupFilter = ref('all');
const searchQuery = ref('');
const defectsOpen = ref(false);
// 缺陷写回仓库 Issue（Gitee #IL2RJ4）：能力是单元级的，页面只读这一份结论；
// 每条缺陷的引用按缺陷号单独查，写到哪一条就只显示那一条的结果。
const issueCap = ref(null);
const issueRefs = ref({});      // defectID → { issue, delivered, error }
const issueBusy = ref('');      // 正在写回 / 评论 / 关闭的缺陷号，用来禁按钮
let issueCapRead = null;

async function loadIssueCapability() {
  const unit = S.pbcId;
  if (!unit) return;
  issueCapRead?.abort();
  const read = new AbortController();
  issueCapRead = read;
  try {
    const j = await api.defectIssueCapability(unit, read.signal);
    if (!read.signal.aborted && j?.unit === unit) issueCap.value = j.capability || null;
  } catch {
    // 读不到就是判不了：不拿「能写」冒充已知，页面如实说不知道。
    if (!read.signal.aborted) issueCap.value = { writable: false, reason: '读取仓库能力失败，判不了' };
  }
}

async function loadDefectIssue(defectID) {
  const unit = S.pbcId;
  if (!unit || !defectID) return;
  try {
    const j = await api.readDefectIssue(unit, defectID);
    issueRefs.value = { ...issueRefs.value, [defectID]: { issue: j?.defect?.issue || null, delivered: !!j?.delivered, error: '' } };
  } catch (e) {
    issueRefs.value = { ...issueRefs.value, [defectID]: { issue: null, delivered: false, error: e.message } };
  }
}

async function writeDefectIssue(d) {
  const unit = S.pbcId;
  if (!unit || !d || issueBusy.value) return;
  issueBusy.value = d.id;
  try {
    const j = await api.createDefectIssue(unit, d.id, {
      labels: ['bug', 'defect', d.sev === '阻塞' || d.sev === '严重' ? 'severity:high' : 'severity:normal'],
    });
    toast(`已建 Issue #${j.issue?.number || '?'}`, 'ok');
    await loadDefectIssue(d.id);
  } catch (e) {
    // 平台原文照搬：未绑定 / 只读 / 凭据 / 权限各有各的原因，人要知道是哪一个。
    issueRefs.value = { ...issueRefs.value, [d.id]: { ...(issueRefs.value[d.id] || {}), error: e.message } };
    toast(e.message, 'err');
  } finally {
    issueBusy.value = '';
  }
}

async function commentDefectIssue(d) {
  const unit = S.pbcId;
  if (!unit || !d || issueBusy.value) return;
  issueBusy.value = d.id;
  try {
    await api.commentDefectIssue(unit, d.id);
    toast(`已把交付结论回写到 Issue #${issueRefs.value[d.id]?.issue?.number || ''}`, 'ok');
    await loadDefectIssue(d.id);
  } catch (e) {
    toast(e.message, 'err');
    await loadDefectIssue(d.id);
  } finally {
    issueBusy.value = '';
  }
}

async function closeDefectIssue(d) {
  const ref = issueRefs.value[d.id]?.issue;
  if (!ref || issueBusy.value) return;
  // 关闭会改外部看板上的状态，必须由人确认——它不是交付流程能替人做的决定。
  const ok = window.confirm(
    `关闭仓库 Issue #${ref.number || ''}？\n\n交付完成只会回写评论；关闭会让外部看板上这条变灰，` +
    `请在确认问题确实结束之后再做。`,
  );
  if (!ok) return;
  const unit = S.pbcId;
  issueBusy.value = d.id;
  try {
    await api.closeDefectIssue(unit, d.id);
    toast(`已关闭 Issue #${ref.number || ''}`, 'ok');
    await loadDefectIssue(d.id);
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    issueBusy.value = '';
  }
}

// 单元切换或缺陷列表变化时读一次能力，并补上还没读过的引用。
// 旧单元的引用先清掉：换单元后还留着上一条的 Issue 链接，人点开的是别人的单。
let issueUnit = '';
watch([() => S.pbcId, () => defects.value.length], () => {
  if (S.pbcId !== issueUnit) {
    issueUnit = S.pbcId;
    issueRefs.value = {};
    issueCap.value = null;
  }
  loadIssueCapability();
  for (const d of defects.value) {
    if (!issueRefs.value[d.id]) loadDefectIssue(d.id);
  }
}, { immediate: true });
onBeforeUnmount(() => issueCapRead?.abort());

// AI 协助预审状态与结果（按 HEAD 提交绑定，#IL1ZDQ）
const aiReviews = computed(() => {
  if (!state.value) return {};
  if (kind.value !== 'agent' && head.value && state.value.checkAiReviewCommit !== head.value.no) return {};
  return state.value.checkAiReviews || {};
});
const aiStatus = computed(() => state.value?.checkAiReviewStatus || null);
const aiRunning = computed(() => !!aiStatus.value?.running);
const aiStarting = ref(false);
const batchBusy = ref(false);
let aiPollTimer = null;

function stopAIPoll() {
  if (aiPollTimer) {
    clearInterval(aiPollTimer);
    aiPollTimer = null;
  }
}
function ensureAIPoll() {
  if (aiPollTimer) return;
  aiPollTimer = setInterval(() => {
    refresh();
  }, 2500);
}
watch(aiRunning, (running, prev) => {
  if (running) {
    ensureAIPoll();
  } else {
    stopAIPoll();
    if (prev && aiStatus.value && !aiStatus.value.error) {
      toast(aiStatus.value.stage || 'AI 协助预审已完成', 'ok');
    }
  }
}, { immediate: true });
onBeforeUnmount(stopAIPoll);

function aiOf(id) {
  return aiReviews.value?.[id] || null;
}

const aiCounts = computed(() => {
  let total = 0;
  let pass = 0;
  let fail = 0;
  let unknown = 0;
  for (const c of checks.value) {
    const r = aiOf(c.id);
    if (!r) continue;
    total++;
    if (r.verdict === 'pass') pass++;
    else if (r.verdict === 'fail') fail++;
    else unknown++;
  }
  return { total, pass, fail, unknown, attention: fail + unknown };
});

// 当前筛选范围内，AI 建议通过且尚未判定通过的条目（可一键批量采纳）
const batchPassCandidates = computed(() => checks.value.filter((c) => {
  if (groupFilter.value !== 'all' && groupPrefixOf(c.id) !== groupFilter.value) return false;
  if (c.st === 'pass') return false;
  return aiOf(c.id)?.verdict === 'pass';
}));

const curAI = computed(() => (cur.value ? aiOf(cur.value.id) : null));

function groupPrefixOf(id) {
  const m = String(id || '').match(/^((?:AT|AC)-[A-Za-z]+)-/);
  return m ? m[1] : '其他';
}

const checkGroups = computed(() => {
  const counts = new Map();
  for (const c of checks.value) {
    const g = groupPrefixOf(c.id);
    counts.set(g, (counts.get(g) || 0) + 1);
  }
  if (counts.size <= 1) return [];
  return [...counts.entries()].map(([name, count]) => ({ name, count }));
});

const statusCounts = computed(() => {
  let todo = 0;
  let pass = 0;
  let fail = 0;
  for (const c of checks.value) {
    if (c.st === 'pass') pass++;
    else if (c.st === 'fail') fail++;
    else todo++;
  }
  return { all: checks.value.length, todo, pass, fail };
});

const filteredChecks = computed(() => {
  const q = searchQuery.value.trim().toLowerCase();
  return checks.value
    .map((c, origIdx) => ({ c, origIdx }))
    .filter(({ c }) => {
      if (statusFilter.value === 'todo' && c.st !== 'todo') return false;
      if (statusFilter.value === 'pass' && c.st !== 'pass') return false;
      if (statusFilter.value === 'fail' && c.st !== 'fail') return false;
      if (aiFilter.value !== 'all') {
        const rv = aiOf(c.id)?.verdict || '';
        if (aiFilter.value === 'attention') {
          if (rv !== 'fail' && rv !== 'unknown') return false;
        } else if (rv !== aiFilter.value) {
          return false;
        }
      }
      if (groupFilter.value !== 'all' && groupPrefixOf(c.id) !== groupFilter.value) return false;
      if (q) {
        const hay = `${c.id} ${c.n} ${c.g || ''} ${c.w || ''} ${c.t || ''}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
});

const idx = computed(() => {
  if (S.retestCheck?.pbc === S.pbcId) {
    const requested = checks.value.findIndex((c) => c.id === S.retestCheck.id);
    if (requested >= 0) return requested;
  }
  return Math.min(S.vIdx || 0, Math.max(0, checks.value.length - 1));
});
const cur = computed(() => checks.value[idx.value] || null);
const repairing = computed(() => Object.values(state.value?.items || {}).some(
  (item) => item.run === 'running' && cur.value && item.repair?.check === cur.value.id,
));
const done = computed(() => checks.value.filter((c) => c.st !== 'todo').length);
const passN = computed(() => checks.value.filter((c) => c.st === 'pass').length);
const progressPct = computed(() => checks.value.length ? Math.round((passN.value / checks.value.length) * 100) : 0);

const terminal = ref(null);
const bugOpen = ref(false);
const bugTitle = ref('');
const bugSev = ref('一般');
const bugSteps = ref('');
// 刷新可以切换当前单元或验收清单，旧表单与筛选不能带到新对象。
watch([() => S.pbcId, checkCommit], () => {
  bugOpen.value = false;
  statusFilter.value = 'all';
  aiFilter.value = 'all';
  groupFilter.value = 'all';
  searchQuery.value = '';
});
watch(() => defects.value.length, (n) => {
  if (n > 0) defectsOpen.value = true;
}, { immediate: true });

// v3.2：打 tag 是验证页的收口。tag 是发布编排唯一认的东西——
// 没有 tag 的单元不会出现在批次里，也不会被「顺手带上」。
const unitTag = computed(() => (head.value && head.value.tag) || '');
const testsOK = computed(() => {
  const t = state.value?.test;
  return !!(t && head.value && t.commit === head.value.no && t.pass === t.total);
});
const scaffold = computed(() => {
  const test = state.value?.test;
  return test?.scope === 'scaffold' && test.commit === head.value?.no;
});
const gatesOK = computed(() => {
  const gs = state.value?.gates?.all || [];
  return gs.length > 0 && gs.every((g) => g.ok || g.unknown);
});
const remainAccept = computed(() => checks.value.filter((c) => c.st !== 'pass').length);
const staleAccept = computed(() => {
  const h = head.value && head.value.no;
  if (!h) return 0;
  return checks.value.filter((c) => c.st === 'pass' && c.commit !== h).length;
});
const itemReviews = computed(() => state.value?.itemReviews || {});
// Verify 未过的评审结论也拦住打 tag（Gitee #IL2RJC）：
// 后端 tagUnit 已经拒，这里让按钮先变灰并说明原因，不让人点了才知道。
// 只认明确说「不通过」的结论；没有评审记录的历史项不拦。
const reviewBlock = computed(() => {
  const h = head.value && head.value.no;
  if (!h) return '';
  for (const item of Object.values(itemReviews.value)) {
    if (!item || !item.readyForTag) continue;
    if (item.reviewStale) return `工作项 ${item.id} 的 AI 代码评审报告已过期，需重新评审后才能打 tag`;
    if (item.reviewVerdict === 'changes_requested') return `工作项 ${item.id} 的 AI 代码评审结论为「需修改」，整改复审通过后才能打 tag`;
  }
  return '';
});
const tagReason = computed(() => {
  if (!state.value) return stateFailed.value ? '判不了 · 读取单元失败' : '判不了 · 正在读取单元';
  if (!head.value) return '还没有提交';
  const structure = state.value?.gates?.all?.find((gate) => gate.key === 'structure');
  if (structure && !structure.ok) return structure.label + '：' + structure.detail;
  if (specHead.value?.blocked) return specHead.value.blocked;
  if (!head.value.digest) return 'HEAD 还没构建';
  if (!testsOK.value) return '机器测试未全过';
  if (!checks.value.length) return '没有验收清单';
  if (remainAccept.value) return '还差 ' + remainAccept.value + ' 条验收未通过';
  if (staleAccept.value) return '验收清单出自旧提交，要重出 AT 再验';
  if (!gatesOK.value) return '闸门未过';
  if (reviewBlock.value) return reviewBlock.value;
  return '';
});
const canTag = computed(() => !unitTag.value && !tagReason.value);

async function startTestApp() {
  if (!testApp.value?.startUrl || testStarting.value) return;
  testStarting.value = true;
  try {
    await api.startPBCTest(testApp.value.startUrl);
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    testStarting.value = false;
  }
}

async function doTag() {
  if (!canTag.value || !can('tag')) return;
  try {
    const j = await api.tagUnit(S.pbcId);
    toast('已打 tag ' + j.tag + ' · 进「发布编排」池', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}

// 回放：这个 tag 打下去的那一刻，账本是什么样、闸依据是什么。
const replay = ref(null);
const replayErr = ref('');
const replayOpen = ref(false);
watch(
  [() => S.pbcId, unitTag],
  async ([id, tag], _, onCleanup) => {
    replay.value = null;
    replayErr.value = '';
    replayOpen.value = false;
    if (!id || !tag) return;
    let current = true;
    onCleanup(() => { current = false; });
    try {
      const snapshot = await api.replay(id, tag);
      if (current) replay.value = snapshot;
    } catch (e) {
      if (current) replayErr.value = e.message;
    }
  },
  { immediate: true },
);
function gateText(g) {
  if (g.unknown) return '判不了';
  return g.ok ? '通过' : '未通过';
}

function sel(i) {
  S.retestCheck = null;
  S.vIdx = i;
  bugOpen.value = false;
}
function jumpPrev() {
  if (idx.value > 0) sel(idx.value - 1);
}
function jumpNext() {
  if (idx.value + 1 < checks.value.length) sel(idx.value + 1);
}
function jumpNextTodo() {
  const list = checks.value;
  if (!list.length) return;
  for (let offset = 1; offset <= list.length; offset++) {
    const next = (idx.value + offset) % list.length;
    if (list[next].st !== 'pass') {
      sel(next);
      return;
    }
  }
}
function openAT() {
  S.editArt = 'at';
  S.planTab = 'edit';
  S.view = 'plan';
}
function openRepair(id) {
  S.itemId = id;
  S.view = 'item';
}
function markCls(st) {
  return st === 'pass' ? 'pass' : st === 'fail' ? 'fail' : 'todo';
}
function markText(st) {
  return st === 'pass' ? '✓' : st === 'fail' ? '✕' : '○';
}
function stText(st) {
  return st === 'pass' ? '已通过' : st === 'fail' ? '不通过' : '待验';
}

async function pass() {
  const c = cur.value;
  if (!c) return;
  const curIndex = idx.value;
  try {
    await api.checkDecide(c.id, { st: 'pass', commit: checkCommit.value }, S.pbcId);
    toast(c.id + ' 判定：通过', 'ok');
    await refresh();
    // 若还有未通过条目，自动切到下一条待验项，减少来回翻找。
    const list = checks.value;
    for (let offset = 1; offset < list.length; offset++) {
      const next = (curIndex + offset) % list.length;
      if (list[next].st !== 'pass') {
        sel(next);
        break;
      }
    }
  } catch (e) {
    toast(e.message, 'err');
    await refresh();
  }
}

function aiBadgeText(v) {
  if (v === 'pass') return 'AI过';
  if (v === 'fail') return 'AI不过';
  if (v === 'unknown') return '判不了';
  return '';
}
function aiLabel(v) {
  if (v === 'pass') return 'AI 建议通过';
  if (v === 'fail') return 'AI 建议不通过';
  return 'AI 判不了（需人工核对）';
}
function aiTagCls(v) {
  if (v === 'pass') return 't-ok';
  if (v === 'fail') return 't-err';
  return 't-gray';
}

async function startAIReview() {
  if (!can('acceptAT') || aiRunning.value || aiStarting.value || !checks.value.length) return;
  aiStarting.value = true;
  try {
    const res = await api.checkAIReview(
      { commit: checkCommit.value, group: groupFilter.value, onlyTodo: true },
      S.pbcId,
    );
    toast(
      res.started
        ? `已启动 AI 协助预审（${res.status?.total || checks.value.length} 条），完成后自动汇总`
        : 'AI 协助预审已在后台执行中',
      'ok',
    );
    ensureAIPoll();
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    aiStarting.value = false;
  }
}

async function batchAcceptAIPass() {
  const ids = batchPassCandidates.value.map((c) => c.id);
  if (!ids.length || batchBusy.value || !can('acceptAT')) return;
  batchBusy.value = true;
  try {
    const res = await api.checkBatchDecide(
      { commit: checkCommit.value, ids, st: 'pass', source: 'ai_assist' },
      S.pbcId,
    );
    const n = (res.passed || []).length;
    toast(`已一键采纳 ${n} 条 AI 建议通过的验收项`, 'ok');
    await refresh();
    // 采纳完成后自动跳到下一条未通过（通常是 AI 标红或判不了）的条目，方便聚焦复核。
    const list = checks.value;
    const nextIdx = list.findIndex((c) => c.st !== 'pass');
    if (nextIdx >= 0) sel(nextIdx);
  } catch (e) {
    toast(e.message, 'err');
    await refresh();
  } finally {
    batchBusy.value = false;
  }
}

function jumpNextAIAttention() {
  aiFilter.value = 'attention';
  statusFilter.value = 'all';
  const first = checks.value.findIndex((c) => {
    const v = aiOf(c.id)?.verdict;
    return c.st !== 'pass' && (v === 'fail' || v === 'unknown');
  });
  if (first >= 0) sel(first);
}

function openBug() {
  const c = cur.value;
  if (!c) return;
  const ai = curAI.value;
  if (ai && ai.verdict === 'fail' && ai.bugTitle) {
    bugTitle.value = ai.bugTitle;
    bugSteps.value = [ai.bugSteps, ai.evidence ? `AI 核查证据：${ai.evidence}` : ''].filter(Boolean).join('\n');
  } else {
    bugTitle.value = c.n + '：' + String(c.t || '').slice(0, 12);
    bugSteps.value = agentUnit.value ? (terminal.value?.repro || '') : (ai?.reason ? `AI 预审提示：${ai.reason}` : '');
  }
  bugSev.value = '一般';
  bugOpen.value = true;
}

async function submitBug() {
  const c = cur.value;
  if (!bugOpen.value || !c) return;
  const t = bugTitle.value.trim();
  if (!t) {
    toast('先写清 bug 标题', 'err');
    return;
  }
  try {
    const j = await api.checkDecide(
      c.id,
      { st: 'fail', commit: checkCommit.value, title: t, sev: bugSev.value, steps: bugSteps.value },
      S.pbcId,
    );
    bugOpen.value = false;
    defectsOpen.value = true;
    toast('已提 bug：' + t, 'ok');
    if (j.defect) pushDefect(j.defect);
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}

function pushDefect(d) {
  if (d) toast('bug 已进 backlog，由 X 领活修', 'ok');
}
</script>

<template>
  <PageHeader
    :title="state ? '验证 <span class=&quot;small&quot; style=&quot;color:var(--ok-tx)&quot;>' + done + '/' + checks.length + ' 已验 · 通过 ' + passN + '</span>' : '验证'"
    sub="照着验收清单逐项核对，通过后直接打 tag 进发布编排；不通过就提 bug 进 backlog。"
  >
    <button class="btn small" @click="S.view = 'build'"><span v-html="icon('check', 12)" /> 看机器自检</button>
  </PageHeader>

  <div v-if="!can('acceptAT')" class="perm-note">
    <span v-html="icon('lock', 12)" /> 工作台会话准备中。
  </div>

  <!-- 顶部「交付与验收总控栏」（#IL1QYX）：把打 tag / 去发布编排 / 打开 test 业务页面统一提顶，进页一眼可见。 -->
  <section class="card verify-action-bar" data-testid="verify-action-bar" aria-label="验收与交付总控">
    <div class="vbar-main">
      <div class="vbar-meta">
        <span class="tag" :class="kindCls(kind)" style="font-size: 9px">{{ kindText(kind) }}</span>
        <strong style="font-size: 13px">{{ unit.name || S.pbcId }}</strong>
        <span v-if="head" class="mono small muted">HEAD {{ head.no }}</span>
        <span v-if="checks.length" class="vbar-prog">
          <span class="vbar-prog-track"><span class="vbar-prog-fill" :style="{ width: progressPct + '%' }" /></span>
          <span class="small" style="font-weight: 600; color:var(--ok-tx)">{{ passN }}/{{ checks.length }}</span>
        </span>
        <span v-if="unitTag" class="tag t-ok" style="font-size: 9.5px">{{ unitTag }} 已交付</span>
        <span v-else-if="tagReason" class="tag t-warn" style="font-size: 9.5px">{{ tagReason }}</span>
        <span v-else class="tag t-ok" style="font-size: 9.5px">验收全过，可以打 tag</span>
        <span v-if="material || agentUnit || specHead || testApp" class="tag t-info" style="font-size: 9px">test · {{ S.roleName || S.role }}</span>
      </div>

      <div class="vbar-actions">
        <a
          v-if="testApp?.url && can('acceptAT')"
          class="btn small"
          :href="testApp.url"
          target="_blank"
          rel="noopener noreferrer"
        >打开 test 业务页面</a>
        <button
          v-else-if="testApp?.startUrl && can('acceptAT')"
          type="button"
          class="btn small"
          :disabled="testStarting"
          @click="startTestApp"
        >{{ testStarting ? '正在启动…' : '启动 test 实例' }}</button>
        <button
          v-if="checks.length && can('acceptAT')"
          type="button"
          class="btn small vbar-ai-btn"
          data-testid="verify-btn-ai-review"
          :disabled="aiRunning || aiStarting"
          @click="startAIReview"
        >
          {{ aiRunning ? `AI 预审中 ${aiStatus?.done || 0}/${aiStatus?.total || checks.length}…` : aiStarting ? '启动 AI 预审…' : (aiCounts.total ? '重新 AI 预审' : 'AI 协助预审') }}
        </button>
        <button
          v-if="checks.length && remainAccept > 0"
          type="button"
          class="btn small"
          @click="jumpNextTodo"
        >下一条待验 ({{ remainAccept }})</button>
        <button
          v-if="unitTag"
          type="button"
          class="btn small primary"
          @click="S.view = 'orch'"
        ><span v-html="icon('layers', 11)" /> 去发布编排</button>
        <button
          v-else
          type="button"
          class="btn small primary"
          :disabled="!canTag || !can('tag')"
          @click="doTag"
        ><span v-html="icon('tag', 11)" /> 打 tag 固化交付物</button>
      </div>
    </div>

    <!-- 验证环境数据持久化与跨环境隔离边界提示（#IL2A1G） -->
    <EnvDataBoundaryNotice
      v-if="state && !agentUnit"
      env="test"
      :boundary="testApp?.dataBoundary || null"
      :origin="testApp?.origin || ''"
      compact
      class="vbar-boundary"
    />

    <!-- AI 协助预审进度与一键批量采纳条（#IL1ZDQ）：仅在运行中或已有预审结论时显示 -->
    <div v-if="checks.length && (aiRunning || aiCounts.total > 0)" class="vbar-ai" :class="{ 'is-running': aiRunning }" data-testid="verify-ai-bar">
      <div class="vbar-ai-left">
        <span class="tag" :class="aiRunning ? 't-info' : 't-ok'" style="font-size: 9.5px">
          {{ aiRunning ? `AI 预审中 ${aiStatus?.done || 0}/${aiStatus?.total || checks.length}` : `AI 已预审 ${aiCounts.total}/${checks.length}` }}
        </span>
        <span v-if="aiRunning" class="small muted">{{ aiStatus?.stage || '正在基于代码与单测证据逐项核验…' }}</span>
        <template v-else>
          <button type="button" class="vtab-mini ok" :class="{ on: aiFilter === 'pass' }" @click="aiFilter = aiFilter === 'pass' ? 'all' : 'pass'">
            建议通过 {{ aiCounts.pass }}
          </button>
          <button type="button" class="vtab-mini fail" :class="{ on: aiFilter === 'fail' }" @click="aiFilter = aiFilter === 'fail' ? 'all' : 'fail'">
            建议不通过 {{ aiCounts.fail }}
          </button>
          <button type="button" class="vtab-mini" :class="{ on: aiFilter === 'unknown' }" @click="aiFilter = aiFilter === 'unknown' ? 'all' : 'unknown'">
            判不了 {{ aiCounts.unknown }}
          </button>
          <button v-if="aiFilter !== 'all'" type="button" class="vtab-mini" @click="aiFilter = 'all'">重置筛选</button>
        </template>
      </div>
      <div class="vbar-ai-right">
        <button
          v-if="!aiRunning && aiCounts.attention > 0"
          type="button"
          class="btn small"
          data-testid="verify-btn-ai-attention"
          @click="jumpNextAIAttention"
        >复核异常/判不了 ({{ aiCounts.attention }})</button>
        <button
          v-if="batchPassCandidates.length > 0 && can('acceptAT')"
          type="button"
          class="btn small primary"
          data-testid="verify-btn-batch-accept"
          :disabled="batchBusy || aiRunning"
          @click="batchAcceptAIPass"
        >{{ batchBusy ? '采纳落账中…' : (groupFilter === 'all' ? `一键采纳 AI 建议通过 (${batchPassCandidates.length})` : `采纳 ${groupFilter} AI 通过 (${batchPassCandidates.length})`) }}</button>
      </div>
    </div>

    <!-- 紧凑回放条：保留 .replay-box 与「看依据」交互，默认只占极紧凑一行，不抢首屏空间。 -->
    <div v-if="unitTag && replay" class="replay-box vbar-replay">
      <div class="row wrap" style="align-items: center; gap: 6px">
        <span class="tag t-info" style="font-size: 9px">回放 {{ replay.tag }}</span>
        <span class="small muted">HEAD {{ replay.commit }} · {{ replay.test?.scope === 'scaffold' ? '脚手架' : '测试' }} {{ replay.test ? (replay.test.pass + '/' + replay.test.total) : '无记录' }} · 验收 {{ replay.checks.length ? (replay.checks.filter((c) => c.st === 'pass').length + '/' + replay.checks.length) : '无' }}</span>
        <span v-if="replay.gatesNote" class="small" style="color:var(--warn-2)">{{ replay.gatesNote }}</span>
        <span v-else class="replay-gates vbar-replay-gates">
          <span v-for="g in replay.gates" :key="g.key" class="tag" :class="g.ok && !g.unknown ? 't-ok' : g.unknown ? 't-gray' : 't-err'" style="font-size: 9px">
            {{ g.label }} · {{ gateText(g) }}
          </span>
        </span>
        <span class="spacer" style="flex: 1" />
        <button type="button" class="btn small" @click="replayOpen = !replayOpen">
          {{ replayOpen ? '收起依据' : '看依据' }}
        </button>
      </div>
      <div v-if="replayOpen" class="replay-facts" style="margin-top: 6px">
        <div v-for="f in replay.facts" :key="f.seq" class="replay-fact">
          <span class="mono small muted">#{{ f.seq }}</span>
          <span class="tag t-gray" style="font-size: 9px">{{ f.type }}</span>
          <span class="small muted">{{ f.actor }} · {{ f.at }}</span>
        </div>
      </div>
    </div>
  </section>

  <MaterialRuntime v-if="state && material" />
  <template v-else-if="specHead">
    <section class="card" aria-label="规格追踪">
      <div class="row wrap" style="gap: 8px">
        <strong>规格追踪</strong>
        <span class="small muted">第 {{ specHead.round }} 轮 · 方案版本 {{ specHead.revision }} · 提交 {{ specHead.commit }}</span>
        <button class="btn small" type="button" @click="openRepair(specHead.itemId)">查看规格工作项</button>
      </div>
      <p v-if="specHead.blocked" class="small">{{ specHead.blocked }}</p>
      <ul v-if="specHead.trace?.length">
        <li v-for="entry in specHead.trace" :key="entry.id" class="small">
          {{ entry.id }} → {{ entry.task }} → <code>{{ entry.implementation }}</code>
          → <code>{{ entry.test }}</code> · {{ entry.result || '判不了' }}
        </li>
      </ul>
    </section>
    <p v-if="(specHead.coding?.session || state?.commits?.[0]?.isolated) && !specHead.blocked" class="small muted">测试与构建已在独立容器完成。此制品需在独立环境中运行。</p>
    <SpecRuntime v-else-if="can('acceptAT') && !specHead.blocked" :key="S.pbcId + '/' + specHead.commit"
      :unit="S.pbcId" :commit="specHead.commit" />
  </template>
  <div v-else-if="testApp && !testApp.url && !testApp.startUrl" class="card small muted" style="padding: 8px 12px">
    {{ testApp.reason || '请刷新工作台后打开 test 业务页面' }}
  </div>

  <div v-if="scaffold" class="card small muted" style="padding: 8px 12px">
    当前提交仅通过脚手架检查，业务未验证。
  </div>

  <div v-if="!state" class="card">
    <div v-if="stateFailed" class="empty" role="alert">读取单元失败，判不了。</div>
    <div v-else class="empty" role="status">正在读取单元…</div>
  </div>

  <div v-else-if="!checks.length" class="card">
    <div v-if="agentUnit" class="empty">这个 Agent 单元还没有验收清单。</div>
    <div v-else class="empty">
      <p>当前提交没有可用的验收清单。使用 AT 模板时，请改写为本单元的验收标准并移除占位标识。</p>
      <p>在「方案 → AT」保存草稿或上传 .md 文件。每条用 AT-01 或 AC-01 等编号，并写清 Given、When、Then（或标准 Markdown 用例表格）。重新发起交付后，回到这里逐项验收，通过后即可打 tag。</p>
      <button class="btn small" type="button" @click="openAT">打开 AT 方案</button>
    </div>
  </div>

  <!-- 中部「左定高目录 + 右详情判定」主从分栏：一屏内同时看到目录筛选与当前用例「通过 / 不通过」操作。 -->
  <template v-else>
    <div class="verify-workspace" :class="{ 'is-agent': agentUnit }" data-testid="verify-workspace">
      <aside class="card verify-list-pane" aria-label="验收清单目录">
        <div class="vlist-head">
          <div class="vlist-tabs">
            <button type="button" class="vtab" :class="{ on: statusFilter === 'all' }" @click="statusFilter = 'all'">全部 {{ statusCounts.all }}</button>
            <button type="button" class="vtab" :class="{ on: statusFilter === 'todo' }" @click="statusFilter = 'todo'">待验 {{ statusCounts.todo }}</button>
            <button type="button" class="vtab" :class="{ on: statusFilter === 'pass' }" @click="statusFilter = 'pass'">通过 {{ statusCounts.pass }}</button>
            <button v-if="statusCounts.fail > 0 || statusFilter === 'fail'" type="button" class="vtab fail" :class="{ on: statusFilter === 'fail' }" @click="statusFilter = 'fail'">失败 {{ statusCounts.fail }}</button>
          </div>
          <div v-if="checks.length > 6" class="vlist-filters">
            <select v-if="checkGroups.length" v-model="groupFilter" class="bug-sev vlist-select" aria-label="按模块筛选">
              <option value="all">全部模块 ({{ checks.length }})</option>
              <option v-for="g in checkGroups" :key="g.name" :value="g.name">{{ g.name }} ({{ g.count }})</option>
            </select>
            <input
              v-model="searchQuery"
              type="search"
              class="vlist-search"
              placeholder="搜编号或场景…"
              aria-label="搜索验收项"
            />
          </div>
        </div>

        <div class="vlist-scroll ac-bar" data-testid="verify-check-list">
          <div v-if="!filteredChecks.length" class="small muted" style="padding: 16px 10px; text-align: center">
            当前筛选条件下没有验收项
          </div>
          <button
            v-for="row in filteredChecks"
            :key="row.c.id"
            type="button"
            class="ac-chip vlist-row"
            :class="[markCls(row.c.st), { on: row.origIdx === idx }]"
            :title="row.c.id + ' ' + row.c.n"
            @click="sel(row.origIdx)"
          >
            <span class="m">{{ markText(row.c.st) }}</span>
            <span class="mono vlist-id">{{ row.c.id }}</span>
            <span class="vlist-name">{{ row.c.n }}</span>
            <span
              v-if="aiOf(row.c.id)"
              class="tag vlist-ai-tag"
              :class="aiTagCls(aiOf(row.c.id).verdict)"
              :title="aiOf(row.c.id).reason"
            >{{ aiBadgeText(aiOf(row.c.id).verdict) }}</span>
            <span v-if="row.c.retestItem" class="tag t-warn" style="font-size: 9px; margin-left: auto">待重验</span>
          </button>
        </div>
      </aside>

      <div class="verify-detail-col">
        <AcceptTerminal v-if="agentUnit" ref="terminal" :unit="S.pbcId" :agent="agent" :chats="chats" style="margin-bottom: 9px" />

        <div v-if="cur" class="card verify-detail-card" data-testid="verify-detail-card">
          <div class="ch" style="padding: 10px 14px; gap: 8px">
            <span class="mono" style="font-size: 13px; font-weight: 700">{{ cur.id }}</span>
            <span class="tag" :class="cur.retestItem ? 't-warn' : cur.st === 'pass' ? 't-ok' : cur.st === 'fail' ? 't-err' : 't-gray'" style="font-size: 9.5px">
              {{ cur.retestItem ? '待重验' : stText(cur.st) }}
            </span>
            <span class="small muted">{{ idx + 1 }} / {{ checks.length }}</span>
            <span class="spacer" />
            <button type="button" class="btn small" :disabled="idx <= 0" @click="jumpPrev">← 上一条</button>
            <button type="button" class="btn small" :disabled="idx + 1 >= checks.length" @click="jumpNext">下一条 →</button>
          </div>

          <div style="padding: 4px 14px 14px">
            <div style="font-size: 14px; font-weight: 600; color: var(--tx-1); margin-bottom: 10px; line-height: 1.5">{{ cur.n }}</div>
            <p v-if="cur.retestItem" class="small" style="margin-bottom: 8px">修复项 {{ cur.retestItem }} 已完成机器交付。请按本条验收口径重新判定。</p>
            <p v-if="repairing" class="small muted" style="margin-bottom: 8px">修复正在执行，机器交付完成后即可重验。</p>

            <div class="tree-box vdetail-gwt">
              <div class="tree-line"><span class="k" style="width: 44px">Given</span><span class="v">{{ cur.g }}</span></div>
              <div class="tree-line"><span class="k" style="width: 44px">When</span><span class="v">{{ cur.w }}</span></div>
              <div class="tree-line"><span class="k" style="width: 44px">Then</span><span class="v">{{ cur.t }}</span></div>
            </div>

            <!-- AI 协助预审依据卡片（#IL1ZDQ） -->
            <div v-if="curAI" class="vdetail-ai-box" :class="'ai-' + curAI.verdict" data-testid="verify-ai-detail">
              <div class="row wrap" style="gap: 6px; align-items: center; margin-bottom: 4px">
                <span class="tag" :class="aiTagCls(curAI.verdict)" style="font-size: 9.5px">{{ aiLabel(curAI.verdict) }}</span>
                <span class="small" style="color: var(--tx-1); font-weight: 500">{{ curAI.reason }}</span>
                <span v-if="curAI.model || curAI.at" class="small muted" style="margin-left: auto">{{ [curAI.model, curAI.at].filter(Boolean).join(' · ') }}</span>
              </div>
              <div v-if="curAI.evidence" class="small muted mono" style="line-height: 1.5; word-break: break-all">
                依据：{{ curAI.evidence }}
              </div>
            </div>

            <div class="row wrap" style="gap: 8px; margin-top: 12px; align-items: center">
              <button
                type="button"
                class="btn primary vdetail-act-btn"
                data-testid="verify-btn-pass"
                :disabled="!can('acceptAT') || repairing"
                @click="pass"
              >
                <span v-html="icon('check', 12)" /> {{ remainAccept > 1 && cur.st !== 'pass' ? '通过并看下一条' : '通过' }}
              </button>
              <button
                type="button"
                class="btn vdetail-act-btn"
                style="color:var(--err-2)"
                data-testid="verify-btn-fail"
                :disabled="!can('acceptAT')"
                @click="openBug"
              >
                <span v-html="icon('alert', 12)" /> 不通过
              </button>
              <span v-if="!agentUnit" class="small muted" style="margin-left: auto">不通过时请填写实际操作与结果，将自动进入 backlog 修复</span>
            </div>

            <div v-if="bugOpen" style="margin-top: 12px; padding-top: 12px; border-top: 1px dashed var(--line-i)">
              <div class="small muted" style="margin-bottom: 4px">bug 标题</div>
              <input v-model="bugTitle" class="bug-title" style="font-size: 11.5px; margin-bottom: 6px; width: 100%" />
              <div class="small muted" style="margin-bottom: 4px">严重级</div>
              <select v-model="bugSev" class="bug-sev" style="font-size: 11.5px; margin-bottom: 8px; width: 100%">
                <option>阻塞</option><option>严重</option><option>一般</option><option>建议</option>
              </select>
              <div class="small muted" style="margin-bottom: 4px">{{ agentUnit ? '复现步骤（自动带入对话）' : '复现步骤' }}</div>
              <textarea v-model="bugSteps" class="bug-steps" style="font-size: 11px; height: 64px; width: 100%; margin-bottom: 8px" />
              <div class="row" style="gap: 6px">
                <button type="button" class="btn small primary" style="min-width: 96px" @click="submitBug">提交</button>
                <button type="button" class="btn small" @click="bugOpen = false">取消</button>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- 本轮缺陷区：0 条时收成一行紧凑状态条，有缺陷时自动展开。 -->
    <div class="card verify-defects-card" data-testid="verify-defects">
      <div class="ch" style="margin-bottom: 0; cursor: pointer" @click="defectsOpen = !defectsOpen">
        <span v-html="icon('alert')" />
        <h3>本轮提的 bug</h3>
        <span class="tag" :class="defects.length ? 't-err' : 't-gray'" style="font-size: 9.5px">{{ defects.length }} 条</span>
        <span class="small muted">会进 backlog 由 X 领活修复</span>
        <span class="spacer" />
        <button type="button" class="btn small ghost" @click.stop="defectsOpen = !defectsOpen">
          {{ defectsOpen ? '收起' : '展开' }}
        </button>
      </div>
      <div v-if="defectsOpen" style="margin-top: 8px; padding-top: 8px; border-top: 1px solid var(--line-e)">
        <div v-if="!defects.length" class="small muted">暂无缺陷。</div>
        <div
          v-for="d in defects"
          :key="d.id"
          class="verify-defect-row"
          data-testid="verify-defect-row"
        >
          <div class="row" style="padding: 6px 0 2px; gap: 8px; align-items: flex-start; border-bottom: none">
            <span class="mono small" style="color:var(--err-2)">{{ d.id }}</span>
            <span class="small" style="flex: 1">{{ d.t }}</span>
            <span class="small muted mono">{{ d.ac }}</span>
            <span class="tag" :class="d.sev === '阻塞' ? 't-err' : d.sev === '严重' ? 't-warn' : 't-gray'" style="font-size: 9px">{{ d.sev }}</span>
            <button v-if="d.repairItem" type="button" class="btn small" @click="openRepair(d.repairItem)">修复项 {{ d.repairItem }}</button>
          </div>
          <!-- 缺陷写回仓库 Issue（Gitee #IL2RJ4）：能写就给「建 Issue」，
               写回过就给出可点开的链接；交付完成后可评论，关闭必须人单独确认。 -->
          <div class="defect-issue" :data-testid="'defect-issue-' + d.id">
            <template v-if="issueRefs[d.id]?.issue">
              <a
                v-if="/^https?:\/\//i.test(issueRefs[d.id].issue.url || '')"
                class="defect-issue-link"
                :href="issueRefs[d.id].issue.url"
                target="_blank"
                rel="noopener noreferrer"
                data-testid="defect-issue-link"
              >Issue #{{ issueRefs[d.id].issue.number }}</a>
              <span v-else class="small">Issue #{{ issueRefs[d.id].issue.number }}</span>
              <span v-if="sourceStateLabel(issueRefs[d.id].issue)" class="tag t-gray" style="font-size: 9px">来源已关闭</span>
              <span v-else class="tag t-ok" style="font-size: 9px">已写回</span>
              <span v-if="issueRefs[d.id].issue.commentedAt" class="small muted">
                已回写交付评论 · {{ issueRefs[d.id].issue.commentedAt }}
              </span>
              <span v-else-if="issueRefs[d.id].delivered" class="small muted">交付已完成，可回写评论</span>
              <span v-else class="small muted">交付完成后可回写评论</span>
              <span class="spacer" />
              <button
                v-if="issueRefs[d.id].delivered && !issueRefs[d.id].issue.commentedAt"
                type="button"
                class="btn small"
                :disabled="issueBusy === d.id || !can('acceptAT')"
                data-testid="defect-issue-comment"
                @click="commentDefectIssue(d)"
              >回写交付评论</button>
              <button
                v-if="issueRefs[d.id].issue.state !== 'closed'"
                type="button"
                class="btn small danger"
                :disabled="issueBusy === d.id || !can('acceptAT')"
                data-testid="defect-issue-close"
                @click="closeDefectIssue(d)"
              >关闭 Issue</button>
            </template>
            <template v-else>
              <button
                type="button"
                class="btn small"
                :disabled="issueBusy === d.id || !can('backlog') || !issueCap?.writable"
                :title="issueCap?.writable ? '把这条缺陷写成仓库 Issue（标题、正文、标签与证据链接都会带上）' : (issueCap?.reason || '判不了能不能写回')"
                data-testid="defect-issue-create"
                @click="writeDefectIssue(d)"
              >{{ issueBusy === d.id ? '正在建 Issue…' : '建 Issue' }}</button>
              <span v-if="issueCap && !issueCap.writable" class="small muted" data-testid="defect-issue-blocked">
                写回不可用：{{ issueCap.reason }}
              </span>
              <span v-else-if="!issueCap" class="small muted">正在读取能否写回…</span>
              <span v-else class="small muted">
                会写到 {{ issueCap.provider }} · <span class="mono">{{ issueCap.repo }}</span>
              </span>
            </template>
            <span v-if="issueRefs[d.id]?.error" class="small" style="color:var(--err-2)" data-testid="defect-issue-error">
              {{ issueRefs[d.id].error }}
            </span>
          </div>
        </div>
      </div>
    </div>
  </template>
</template>

<style scoped>
.verify-action-bar { padding: 10px 14px; margin-bottom: 10px; min-width: 0; max-width: 100%; }
.vbar-boundary { margin-top: 8px; }
.vbar-main { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; }
.vbar-meta { display: flex; flex-wrap: wrap; align-items: center; gap: 7px; min-width: 0; }
.vbar-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
.vbar-prog { display: inline-flex; align-items: center; gap: 6px; }
.vbar-prog-track { width: 64px; height: 6px; border-radius: 999px; background: var(--line-e); overflow: hidden; display: inline-block; }
.vbar-prog-fill { display: block; height: 100%; background: var(--ok); transition: width .2s ease; }
.vbar-replay { margin-top: 8px; padding-top: 8px; }
.vbar-replay-gates { display: inline-flex; flex-wrap: wrap; gap: 4px; margin-top: 0; }
.vbar-ai-btn { border-color: color-mix(in srgb, var(--info) 45%, var(--line-h)); color: var(--info); background: color-mix(in srgb, var(--info) 8%, var(--bg-el)); font-weight: 500; }
.vbar-ai-btn:hover { color: var(--info); background: color-mix(in srgb, var(--info) 16%, var(--bg-el)); border-color: var(--info); }
.vbar-ai { margin-top: 8px; padding: 7px 10px; border-radius: 7px; border: 1px solid var(--line-e); background: var(--bg-panel); display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px; }
.vbar-ai.is-running { border-color: color-mix(in srgb, var(--info) 45%, var(--line-e)); background: color-mix(in srgb, var(--info) 6%, var(--bg-panel)); }
.vbar-ai-left, .vbar-ai-right { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
.vtab-mini { font-size: 10.5px; padding: 2px 7px; border-radius: 5px; border: 1px solid var(--line-e); background: var(--bg-el); color: var(--tx-6); cursor: pointer; }
.vtab-mini:hover { border-color: var(--line-hover); color: var(--tx-1); }
.vtab-mini.on { border-color: var(--accent); background: var(--bg-accent-soft); color: var(--tx-1); font-weight: 600; }
.vtab-mini.ok.on { border-color: var(--ok); color:var(--ok-tx); }
.vtab-mini.fail.on { border-color: var(--err); color:var(--err-2); }
.vlist-ai-tag { font-size: 9px; flex-shrink: 0; padding: 1px 5px; }
.vdetail-ai-box { margin-top: 10px; padding: 8px 11px; border-radius: 7px; border: 1px solid var(--line-e); background: var(--bg-panel); }
.vdetail-ai-box.ai-pass { border-color: color-mix(in srgb, var(--ok) 40%, var(--line-e)); background: color-mix(in srgb, var(--ok) 5%, var(--bg-panel)); }
.vdetail-ai-box.ai-fail { border-color: color-mix(in srgb, var(--err) 40%, var(--line-e)); background: color-mix(in srgb, var(--err) 5%, var(--bg-panel)); }

.verify-workspace { display: grid; grid-template-columns: 330px minmax(0, 1fr); gap: 10px; align-items: start; margin-bottom: 10px; }
@media (max-width: 960px) {
  .verify-workspace { grid-template-columns: 1fr; }
}
.verify-list-pane { padding: 0; margin: 0; overflow: hidden; display: flex; flex-direction: column; }
.vlist-head { padding: 8px 10px; border-bottom: 1px solid var(--line-e); background: var(--bg-panel); display: flex; flex-direction: column; gap: 6px; }
.vlist-tabs { display: flex; flex-wrap: wrap; gap: 4px; }
.vtab { font-size: 10.5px; padding: 3px 7px; border-radius: 6px; border: 1px solid var(--line-e); background: var(--bg-el); color: var(--tx-6); cursor: pointer; }
.vtab:hover { border-color: var(--line-hover); color: var(--tx-2); }
.vtab.on { border-color: var(--accent); background: var(--bg-accent-soft); color: var(--tx-1); font-weight: 600; }
.vtab.fail.on { border-color: var(--err); color:var(--err-2); }
.vlist-filters { display: flex; gap: 6px; }
.vlist-select { font-size: 11px; padding: 4px 6px; min-width: 116px; max-width: 140px; }
.vlist-search { flex: 1; min-width: 0; font-size: 11px; padding: 4px 8px; border-radius: 6px; border: 1px solid var(--line-f); background: var(--bg-el); color: var(--tx-1); }

.vlist-scroll { display: flex; flex-direction: column; flex-wrap: nowrap; gap: 3px; padding: 6px; max-height: 410px; overflow-y: auto; }
.vlist-row { display: flex; align-items: center; gap: 6px; width: 100%; text-align: left; padding: 6px 8px; border-radius: 6px; white-space: nowrap; flex-shrink: 0; }
.vlist-id { font-size: 10.5px; font-weight: 600; flex-shrink: 0; color: var(--tx-2); }
.vlist-name { font-size: 11px; color: var(--tx-6); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; flex: 1; min-width: 0; }
.vlist-row.on .vlist-name { color: var(--tx-1); font-weight: 500; }

.verify-detail-col { min-width: 0; }
.verify-detail-card { margin: 0; }
.vdetail-gwt { margin: 0; font-size: 12px; line-height: 1.7; padding: 10px 12px; }
.vdetail-gwt .tree-line { padding: 3px 0; }
.vdetail-act-btn { min-width: 126px; justify-content: center; }

.verify-defects-card { padding: 9px 14px; margin-bottom: 0; }
/* 写回 Issue 一行：链接、状态与动作排在同一行，读得出来源与下一步；
   窄屏换行也不把按钮挤成两半。 */
.verify-defect-row { border-bottom: 1px solid var(--line-e); padding-bottom: 6px; }
.verify-defect-row:last-child { border-bottom: none; }
.defect-issue { display: flex; flex-wrap: wrap; align-items: center; gap: 7px; padding: 0 0 2px 4px; }
.defect-issue-link { color: var(--info); font-size: 11.5px; font-weight: 600; }
.defect-issue-link:hover { text-decoration: underline; }
</style>
