<script setup>
import { computed, onUnmounted, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import { S, refresh, toast, unitsOfProject, sourceLabel, sourceStateLabel } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import {
  WORKSPACE_ISSUE_FILTERS,
  workspaceUseLabel,
  workspaceVisibilityMeta,
  workspaceSummaryCards,
  normalizeAgentRows,
  normalizeIssueRows,
  normalizeReleaseRows,
  formatMemberRow,
  formatMemberHistoryRow,
  normalizeIntegrationSlots,
  createMemberForm,
  canSubmitMemberForm,
  buildAddMemberPayload,
} from '../workspaceHome.js';

const loading = ref(false);
const error = ref('');
const home = ref(null);
const liveWorkers = ref(null);
const issueFilter = ref('all');
const memberTab = ref('members'); // members | history
const memberForm = ref(createMemberForm('human'));
const savingMember = ref(false);
const removingKey = ref('');
const togglingVisibility = ref(false);

let homeAbort = null;
let liveAbort = null;

const activeWsId = computed(() => {
  if (S.wsId) return S.wsId;
  const first = S.workspaces.find((w) => !w.archived) || S.workspaces[0];
  return first ? first.id : '';
});

const wsInfo = computed(() => home.value?.workspace || null);
const visibility = computed(() => workspaceVisibilityMeta(wsInfo.value));
const canManage = computed(() => Boolean(home.value?.permissions?.canManage));
const summaryCards = computed(() => workspaceSummaryCards(home.value));
const agentSection = computed(() => normalizeAgentRows(home.value, liveWorkers.value));
const issueSection = computed(() => normalizeIssueRows(home.value, issueFilter.value));
const releaseSection = computed(() => normalizeReleaseRows(home.value));
const integrations = computed(() => normalizeIntegrationSlots(home.value));
const projects = computed(() => home.value?.projects || []);
const members = computed(() => (home.value?.members || []).map(formatMemberRow));
const historyRows = computed(() => (home.value?.memberHistory || []).map(formatMemberHistoryRow).filter(Boolean));
const humanCandidates = computed(() => home.value?.candidates?.humans || []);
const agentCandidates = computed(() => home.value?.candidates?.agents || []);
const currentCandidates = computed(() => (memberForm.value.kind === 'human' ? humanCandidates.value : agentCandidates.value));
const canSubmitMember = computed(() => canManage.value && !savingMember.value && canSubmitMemberForm(memberForm.value));

async function loadWorkspaceHome(silent = false) {
  const id = activeWsId.value;
  if (!id) {
    home.value = null;
    error.value = '';
    return;
  }
  homeAbort?.abort();
  const ctrl = new AbortController();
  homeAbort = ctrl;
  if (!silent) loading.value = true;
  error.value = '';
  try {
    const [h, w] = await Promise.all([
      api.workspaceHome(id, ctrl.signal),
      api.workerActivity(ctrl.signal).catch(() => null),
    ]);
    if (ctrl.signal.aborted) return;
    home.value = h;
    if (w) liveWorkers.value = w;
  } catch (e) {
    if (ctrl.signal.aborted) return;
    error.value = e.message || '加载团队工作空间失败';
    if (e.status === 403) {
      home.value = null;
    }
  } finally {
    if (homeAbort === ctrl) {
      loading.value = false;
      homeAbort = null;
    }
  }
}

async function refreshLiveWorkersOnly() {
  if (!home.value) return;
  liveAbort?.abort();
  const ctrl = new AbortController();
  liveAbort = ctrl;
  try {
    const w = await api.workerActivity(ctrl.signal);
    if (!ctrl.signal.aborted && w) liveWorkers.value = w;
  } catch {
    // 静默降级：保留工作空间首页已有的账本/运行态投影，不假装判绿。
  } finally {
    if (liveAbort === ctrl) liveAbort = null;
  }
}

watch(
  () => [activeWsId.value, S.tick, S.role],
  () => {
    loadWorkspaceHome(Boolean(home.value && home.value.workspace?.id === activeWsId.value));
  },
  { immediate: true },
);

watch(
  () => S.workerActivityTick,
  () => {
    refreshLiveWorkersOnly();
  },
);

onUnmounted(() => {
  homeAbort?.abort();
  liveAbort?.abort();
});

function switchMemberKind(kind) {
  memberForm.value = createMemberForm(kind);
}

async function submitAddMember() {
  if (!canSubmitMember.value || !activeWsId.value) return;
  savingMember.value = true;
  try {
    const payload = buildAddMemberPayload(memberForm.value);
    await api.addWorkspaceMember(activeWsId.value, payload);
    toast('已加入工作空间成员并落账', 'ok');
    memberForm.value = createMemberForm(memberForm.value.kind);
    await Promise.all([loadWorkspaceHome(true), refresh()]);
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    savingMember.value = false;
  }
}

async function removeMember(m) {
  if (!canManage.value || !activeWsId.value || removingKey.value) return;
  const key = `${m.kind}:${m.id}`;
  removingKey.value = key;
  try {
    await api.removeWorkspaceMember(activeWsId.value, m.kind, m.id);
    toast(`已移除成员「${m.displayName}」（已落账）`, 'ok');
    await Promise.all([loadWorkspaceHome(true), refresh()]);
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    removingKey.value = '';
  }
}

async function toggleVisibility() {
  if (!canManage.value || !wsInfo.value || togglingVisibility.value) return;
  const nextPrivate = !wsInfo.value.private;
  togglingVisibility.value = true;
  try {
    await api.updateWorkspaceVisibility(wsInfo.value.id, nextPrivate);
    toast(nextPrivate ? '已设为私有工作空间（仅成员可访问其内项目）' : '已设为公开工作空间', 'ok');
    await Promise.all([loadWorkspaceHome(true), refresh()]);
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    togglingVisibility.value = false;
  }
}

function openProject(pid) {
  S.projId = pid;
  const p = S.projects.find((x) => x.id === pid);
  if (p && p.ws) S.wsId = p.ws;
  const mine = unitsOfProject(pid);
  S.pbcId = mine.length ? mine[0].id : '';
  S.view = 'projects';
}

function openItem(item) {
  S.projId = item.projectId;
  S.pbcId = item.unitId;
  S.itemId = item.id;
  S.view = 'item';
}

function openRelease(batch) {
  S.projId = batch.projectId;
  const mine = unitsOfProject(batch.projectId);
  S.pbcId = mine.length ? mine[0].id : '';
  S.view = 'orch';
  refresh();
}
</script>

<template>
  <div class="ws-view" data-testid="workspace-view">
    <PageHeader
      :title="'工作空间 · ' + (wsInfo ? wsInfo.name : '—')"
      :sub="wsInfo
        ? `${workspaceUseLabel(wsInfo.use)} · ${wsInfo.projectCount || 0} 个项目 · ${wsInfo.unitCount || 0} 个交付单元 · 成员权限与现有 Act 一致`
        : '选择或新建一个团队工作空间，统一查看成员（人与 Agent）、在跑 Agent、待办 Issue 与最近发布。'"
    >
      <span v-if="wsInfo" class="tag" :class="visibility.tone" data-testid="workspace-visibility-tag">
        <span v-if="visibility.isPrivate" v-html="icon('lock', 11)" /> {{ visibility.label }}
      </span>
      <button
        v-if="wsInfo && canManage"
        type="button"
        class="btn small"
        style="margin-left: 6px"
        :disabled="togglingVisibility"
        data-testid="workspace-visibility-btn"
        @click="toggleVisibility"
      >
        {{ wsInfo.private ? '设为公开' : '设为私有' }}
      </button>
      <button
        type="button"
        class="btn small"
        style="margin-left: 6px"
        :disabled="loading"
        data-testid="workspace-refresh-btn"
        @click="loadWorkspaceHome(false)"
      >
        <span v-html="icon('refresh', 12)" /> 刷新
      </button>
    </PageHeader>

    <div v-if="!activeWsId" class="card">
      <div class="empty">还没有工作空间。点击侧栏「项目」右侧的 ＋ 新建一个团队工作空间。</div>
    </div>

    <div v-else-if="error && !home" class="card ws-error-card" role="alert" data-testid="workspace-error">
      <div class="ch">
        <span v-html="icon('alert')" />
        <h3>无法访问工作空间</h3>
      </div>
      <div class="small" style="color: var(--err-2)">{{ error }}</div>
    </div>

    <div v-else-if="loading && !home" class="card">
      <div class="empty">正在读取工作空间账本与运行态…</div>
    </div>

    <template v-else-if="home">
      <div v-if="error" class="ws-inline-err" role="alert">{{ error }}</div>

      <!-- 顶部汇总指标（缺失显式「判不了」，不判绿） -->
      <div class="ws-kpi-grid" data-testid="workspace-summary">
        <div
          v-for="card in summaryCards"
          :key="card.key"
          class="card ws-kpi"
          :data-testid="'ws-kpi-' + card.key"
        >
          <div class="ws-kpi-head">
            <span class="small muted">{{ card.label }}</span>
            <span class="tag" :class="card.tone">{{ card.unknown ? '判不了' : '已读' }}</span>
          </div>
          <div class="ws-kpi-val" :class="{ 'ws-unknown': card.unknown }">{{ card.value }}</div>
          <div class="small muted ws-kpi-sub">{{ card.sub }}</div>
        </div>
      </div>

      <!-- 空间内项目列表 -->
      <div class="card" data-testid="workspace-projects">
        <div class="ch">
          <span v-html="icon('box')" />
          <h3>空间内项目</h3>
          <span class="spacer" />
          <span class="small muted">{{ projects.length }} 个活跃项目</span>
        </div>
        <div v-if="!projects.length" class="empty">
          当前工作空间还没有项目。点侧栏「项目」旁的 ＋ 创建项目并归入本空间。
        </div>
        <div v-else class="ws-proj-list">
          <button
            v-for="p in projects"
            :key="p.id"
            type="button"
            class="ws-proj-chip"
            :data-ws-proj="p.id"
            @click="openProject(p.id)"
          >
            <div class="ws-proj-top">
              <span class="ws-proj-name">{{ p.name }}</span>
              <span v-if="p.private" class="tag t-warn">私有</span>
              <span v-if="p.repo" class="tag t-info">{{ p.repo.provider }}</span>
            </div>
            <div class="small muted ws-proj-meta">
              <span>{{ p.unitCount || 0 }} 个单元</span>
              <span>·</span>
              <span>BRD {{ p.brd ? p.brd.v : '待建' }}</span>
              <span v-if="p.owner">· 负责人 {{ p.owner }}</span>
            </div>
          </button>
        </div>
      </div>

      <!-- 统一视角双栏：Agent 活跃状态 + 待办 Issue / 工作项 -->
      <div class="ws-main-grid">
        <!-- Agent 活跃状态 -->
        <section class="card ws-panel" data-testid="workspace-agents">
          <div class="ch">
            <span v-html="icon('robot')" />
            <h3>在跑 Agent 与活跃态</h3>
            <span class="spacer" />
            <span class="tag" :class="agentSection.unknown ? 't-gray' : (agentSection.runningCount > 0 ? 't-info' : 't-gray')">
              {{ agentSection.statusText }}
            </span>
          </div>
          <div class="small muted ws-source-note">
            数据来源：账本 + <code class="mono">/api/workers/activity</code>
          </div>

          <div v-if="agentSection.unknown && !agentSection.items.length" class="ws-unknown-box" data-testid="workspace-agents-unknown">
            <span class="tag t-gray">判不了</span>
            <span class="small muted">{{ agentSection.reason }}</span>
          </div>

          <div v-else class="ws-list">
            <div v-if="agentSection.unknown" class="ws-unknown-box" data-testid="workspace-agents-unknown">
              <span class="tag t-gray">判不了</span>
              <span class="small muted">{{ agentSection.reason }}</span>
            </div>
            <div
              v-for="a in agentSection.items"
              :key="a.agentId"
              class="ws-list-row"
              :data-ws-agent="a.agentId"
            >
              <div class="ws-row-top">
                <div class="ws-row-title">
                  <b>{{ a.name }}</b>
                  <span class="mono small muted">{{ a.agentId }}</span>
                  <span class="tag" :class="a.agentScope === 'delivery' ? 't-purple' : 't-gray'">{{ a.scopeLabel }}</span>
                  <span v-if="a.assigned" class="tag t-info">已归属</span>
                </div>
                <span class="tag" :class="a.tone">{{ a.statusText }}</span>
              </div>
              <div class="small muted ws-row-sub">
                <template v-if="a.unknown">
                  <span>判不了：{{ a.reason || '缺少运行与账本执行证据' }}</span>
                </template>
                <template v-else-if="a.currentTask && !a.currentTask.unknown">
                  <span>{{ a.currentTask.running ? '正在执行' : '最近执行' }}：</span>
                  <span v-if="a.currentTask.projectName">{{ a.currentTask.projectName }} / </span>
                  <span>{{ a.currentTask.unitName || a.currentTask.unit || '—' }}</span>
                  <span v-if="a.currentTask.storyId"> · {{ a.currentTask.storyId }}</span>
                  <span v-if="a.currentTask.stage"> · {{ a.currentTask.stage }}</span>
                </template>
                <template v-else-if="a.agentScope === 'delivery'">
                  <span>{{ a.role || '交付 Agent 产物' }}</span>
                  <span v-if="a.unitIds && a.unitIds.length"> · 关联单元 {{ a.unitIds.join(', ') }}</span>
                </template>
                <template v-else>
                  <span>模型 {{ a.effectiveModel || '默认' }}</span>
                </template>
              </div>
            </div>
          </div>
        </section>

        <!-- 待办 Issue / 工作项 -->
        <section class="card ws-panel" data-testid="workspace-issues">
          <div class="ch">
            <span v-html="icon('list')" />
            <h3>待办 Issue / 工作项</h3>
            <span class="spacer" />
            <span class="tag" :class="issueSection.unknown ? 't-gray' : (issueSection.blockedCount > 0 ? 't-err' : 't-info')">
              {{ issueSection.statusText }}
            </span>
          </div>

          <div v-if="!issueSection.unknown" class="ws-filter-bar" role="group" aria-label="待办筛选">
            <button
              v-for="f in WORKSPACE_ISSUE_FILTERS"
              :key="f.key"
              type="button"
              class="ws-chip"
              :class="{ on: issueFilter === f.key }"
              @click="issueFilter = f.key"
            >{{ f.label }}</button>
          </div>

          <div v-if="issueSection.unknown" class="ws-unknown-box" data-testid="workspace-issues-unknown">
            <span class="tag t-gray">判不了</span>
            <span class="small muted">{{ issueSection.reason }}</span>
          </div>
          <div v-else-if="!issueSection.items.length" class="empty">
            当前筛选条件下无待办工作项（共统计 {{ issueSection.totalItems }} 条工作项）。
          </div>
          <div v-else class="ws-list">
            <button
              v-for="it in issueSection.items"
              :key="it.unitId + ':' + it.id"
              type="button"
              class="ws-list-row ws-clickable"
              @click="openItem(it)"
            >
              <div class="ws-row-top">
                <div class="ws-row-title">
                  <span class="mono small">{{ it.id }}</span>
                  <span class="ws-ellipsis">{{ it.title }}</span>
                </div>
                <span
                  class="tag"
                  :class="it.blocked || it.failed || it.status?.phase === 'stuck' ? 't-err' : 't-info'"
                >{{ it.status?.phaseText || it.st }}</span>
              </div>
              <div class="small muted ws-row-sub">
                <span>{{ it.projectName }} / {{ it.unitName }}</span>
                <span>· 来源 {{ sourceLabel(it.source) }}</span>
                <span v-if="sourceStateLabel(it.source)">（{{ sourceStateLabel(it.source) }}）</span>
                <span v-if="it.owner && it.owner !== '—'">· 负责 {{ it.owner }}</span>
              </div>
              <div v-if="it.blocked || it.failed" class="small ws-err-line">
                {{ it.blocked || it.failed }}
              </div>
            </button>
          </div>
        </section>

        <!-- 最近发布与失败 -->
        <section class="card ws-panel" data-testid="workspace-releases">
          <div class="ch">
            <span v-html="icon('tag')" />
            <h3>最近发布与失败</h3>
            <span class="spacer" />
            <span
              class="tag"
              :class="releaseSection.unknown ? 't-gray' : (releaseSection.failedCount > 0 ? 't-err' : 't-ok')"
            >{{ releaseSection.statusText }}</span>
          </div>

          <div v-if="releaseSection.unknown" class="ws-unknown-box" data-testid="workspace-releases-unknown">
            <span class="tag t-gray">判不了</span>
            <span class="small muted">{{ releaseSection.reason }}</span>
          </div>

          <div v-else class="ws-list">
            <div v-if="releaseSection.recentFailures.length" class="ws-fail-banner">
              <span v-html="icon('alert', 12)" />
              <span>近期存在 {{ releaseSection.failedCount }} 次失败批次，点击可进入对应项目发布编排排查。</span>
            </div>
            <button
              v-for="b in releaseSection.batches"
              :key="b.id"
              type="button"
              class="ws-list-row ws-clickable"
              @click="openRelease(b)"
            >
              <div class="ws-row-top">
                <div class="ws-row-title">
                  <span class="mono small">{{ b.id }}</span>
                  <b>{{ b.projectName }}</b>
                  <span class="tag t-gray">{{ b.env }}</span>
                </div>
                <span class="tag" :class="b.tone">{{ b.statusLabel }}</span>
              </div>
              <div class="small muted ws-row-sub">
                <span>{{ b.unitCount }} 个单元</span>
                <span v-if="b.unitNames && b.unitNames.length">（{{ b.unitNames.join('、') }}）</span>
                <span v-if="b.by">· {{ b.by }}</span>
                <span v-if="b.at">· {{ b.at }}</span>
              </div>
              <div v-if="b.reason" class="small ws-err-line">失败原因：{{ b.reason }}</div>
            </button>
          </div>
        </section>

        <!-- 外部工具集成位（显式标注「未接入」，不出现半截不可用按钮） -->
        <section class="card ws-panel" data-testid="workspace-integrations">
          <div class="ch">
            <span v-html="icon('plug')" />
            <h3>外部工具集成位</h3>
            <span class="spacer" />
            <span class="tag t-gray">工作空间级 · 未接入</span>
          </div>
          <div class="small muted ws-source-note">
            以下为工作空间级外部工具集成预留位，当前未接通的通道均如实标注「未接入」，不提供伪造按钮。
          </div>
          <div class="ws-list">
            <div
              v-for="slot in integrations"
              :key="slot.id"
              class="ws-list-row"
              :data-integration="slot.id"
            >
              <div class="ws-row-top">
                <div class="ws-row-title">
                  <b>{{ slot.name }}</b>
                  <span class="small muted">{{ slot.category }}</span>
                </div>
                <span class="tag" :class="slot.tone" :data-integration-status="slot.id">{{ slot.statusText }}</span>
              </div>
              <div class="small muted ws-row-sub">{{ slot.note }}</div>
              <div v-if="slot.capabilities.length" class="ws-cap-row">
                <span v-for="cap in slot.capabilities" :key="cap" class="ws-cap-pill">{{ cap }} · 未接入</span>
              </div>
              <div v-if="slot.boundProjects.length" class="small muted ws-bound-note">
                已有项目级仓库绑定：{{ slot.boundProjects.join('、') }}
              </div>
            </div>
          </div>
        </section>
      </div>

      <!-- 团队成员管理（人与 Agent）与账本变更历史 -->
      <section class="card" data-testid="workspace-members">
        <div class="ch">
          <span v-html="icon('users')" />
          <h3>团队成员（人与 Agent）与变更历史</h3>
          <span class="spacer" />
          <div class="ws-filter-bar" role="tablist">
            <button
              type="button"
              role="tab"
              class="ws-chip"
              :class="{ on: memberTab === 'members' }"
              :aria-selected="memberTab === 'members'"
              data-testid="ws-tab-members"
              @click="memberTab = 'members'"
            >当前成员（{{ members.length }}）</button>
            <button
              type="button"
              role="tab"
              class="ws-chip"
              :class="{ on: memberTab === 'history' }"
              :aria-selected="memberTab === 'history'"
              data-testid="ws-tab-history"
              @click="memberTab = 'history'"
            >账本变更历史（{{ historyRows.length }}）</button>
          </div>
        </div>

        <template v-if="memberTab === 'members'">
          <!-- 添加成员表单 -->
          <div v-if="canManage" class="ws-member-form" data-testid="ws-add-member-form">
            <div class="ws-kind-switch" role="group" aria-label="成员类型">
              <button
                type="button"
                class="btn small"
                :class="{ primary: memberForm.kind === 'human' }"
                data-testid="ws-kind-human"
                @click="switchMemberKind('human')"
              >添加人类角色</button>
              <button
                type="button"
                class="btn small"
                :class="{ primary: memberForm.kind === 'agent' }"
                data-testid="ws-kind-agent"
                @click="switchMemberKind('agent')"
              >归属 Agent</button>
            </div>
            <div class="ws-form-row">
              <div class="field ws-field">
                <label for="ws-member-select">{{ memberForm.kind === 'human' ? '选择角色' : '选择 Agent' }}</label>
                <select id="ws-member-select" v-model="memberForm.id" :disabled="savingMember" data-testid="ws-member-select">
                  <option value="">请选择…</option>
                  <option v-for="cand in currentCandidates" :key="cand.id" :value="cand.id">
                    {{ cand.name }}（{{ cand.id }}）{{ cand.agentScope === 'delivery' ? ' · 交付 Agent' : cand.agentScope === 'platform' ? ' · 平台员工' : '' }}
                  </option>
                </select>
              </div>
              <div v-if="memberForm.kind === 'human'" class="field ws-field">
                <label for="ws-member-access">空间权限</label>
                <select id="ws-member-access" v-model="memberForm.access" :disabled="savingMember" data-testid="ws-member-access">
                  <option value="admin">管理员（可管成员与项目）</option>
                  <option value="member">协作人（按会话 Act 读写）</option>
                  <option value="viewer">只读（仅查看，不可写）</option>
                </select>
              </div>
              <div class="field ws-field ws-field-grow">
                <label for="ws-member-note">变更备注（可选，写入账本）</label>
                <input
                  id="ws-member-note"
                  v-model="memberForm.note"
                  maxlength="200"
                  placeholder="例如：负责计费改造交付"
                  :disabled="savingMember"
                  data-testid="ws-member-note"
                />
              </div>
              <button
                type="button"
                class="btn small primary"
                :disabled="!canSubmitMember"
                data-testid="ws-member-submit"
                @click="submitAddMember"
              >{{ savingMember ? '落账中…' : '加入工作空间' }}</button>
            </div>
          </div>
          <div v-else class="small muted" style="margin-bottom: 10px">
            当前会话仅可查看工作空间成员；管理成员需要已签名会话及工作空间协作/管理员权限。
          </div>

          <!-- 成员列表 -->
          <div v-if="!members.length" class="empty">
            尚未登记工作空间成员（存量公开工作空间保持兼容；可随时添加人类角色与 Agent 并落账）。
          </div>
          <div v-else class="ws-member-grid">
            <div
              v-for="m in members"
              :key="m.kind + ':' + m.id"
              class="ws-member-card"
              :data-member="m.kind + ':' + m.id"
            >
              <div class="ws-row-top">
                <div class="ws-row-title">
                  <span v-html="icon(m.isHuman ? 'users' : 'robot', 13)" />
                  <b>{{ m.displayName }}</b>
                  <span class="mono small muted">{{ m.id }}</span>
                </div>
                <span class="tag" :class="m.kindTone">{{ m.kindLabel }}</span>
              </div>
              <div class="small muted ws-row-sub">
                <span v-if="m.isHuman">空间权限：{{ m.accessLabel }}</span>
                <span v-else>{{ m.role || 'Agent 成员' }}</span>
                <span v-if="m.addedBy">· 由 {{ m.addedBy }} 加入</span>
                <span v-if="m.seq">· #{{ m.seq }}</span>
              </div>
              <div v-if="canManage" class="ws-member-actions">
                <button
                  type="button"
                  class="btn tiny danger"
                  :disabled="removingKey === m.kind + ':' + m.id"
                  :data-remove-member="m.kind + ':' + m.id"
                  @click="removeMember(m)"
                >移除</button>
              </div>
            </div>
          </div>
        </template>

        <!-- 账本变更历史 -->
        <div v-else data-testid="workspace-member-history">
          <div v-if="!historyRows.length" class="empty">
            账本中尚无成员或可见性变更记录。增删成员或切换私有/公开后会按序追加事实并在此展示。
          </div>
          <div v-else class="ws-history-list">
            <div v-for="ev in historyRows" :key="ev.seq + '-' + ev.action" class="ws-history-row">
              <span class="mono small muted">#{{ ev.seq }}</span>
              <span class="tag" :class="ev.actionTone">{{ ev.actionLabel }}</span>
              <span class="ws-history-summary">{{ ev.summary }}</span>
              <span v-if="ev.note" class="small muted">（{{ ev.note }}）</span>
              <span class="spacer" />
              <span class="small muted">{{ ev.actor }} · {{ ev.at }}</span>
            </div>
          </div>
        </div>
      </section>
    </template>
  </div>
</template>

<style scoped>
.ws-view { display: flex; flex-direction: column; gap: 12px; min-width: 0; }
.ws-error-card { border-color: var(--line-err); }
.ws-inline-err {
  padding: 8px 12px;
  border-radius: 7px;
  border: 1px solid var(--line-err);
  background: var(--bg-err-soft);
  color: var(--err-2);
  font-size: 12px;
}

.ws-kpi-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 10px;
}
.ws-kpi { margin: 0; display: flex; flex-direction: column; gap: 4px; }
.ws-kpi-head { display: flex; align-items: center; justify-content: space-between; gap: 6px; }
.ws-kpi-val { font-size: 20px; font-weight: 700; color: var(--tx-1); line-height: 1.25; }
.ws-kpi-val.ws-unknown { color: var(--tx-7); }
.ws-kpi-sub { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

.ws-proj-list { display: flex; flex-wrap: wrap; gap: 8px; }
.ws-proj-chip {
  text-align: left;
  min-width: 200px;
  max-width: 280px;
  padding: 9px 11px;
  border-radius: 8px;
  border: 1px solid var(--line-a);
  background: var(--bg-inset);
  color: var(--tx-1);
  cursor: pointer;
  display: flex;
  flex-direction: column;
  gap: 4px;
  transition: border-color .15s, background .15s;
}
.ws-proj-chip:hover { border-color: var(--accent); background: var(--bg-hover2); }
.ws-proj-top { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.ws-proj-name { font-weight: 600; font-size: 13px; }
.ws-proj-meta { display: flex; align-items: center; gap: 5px; flex-wrap: wrap; }

.ws-main-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
  align-items: start;
}
.ws-panel { margin: 0; min-width: 0; }
.ws-source-note { margin-bottom: 8px; }
.ws-unknown-box {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border-radius: 7px;
  border: 1px dashed var(--line-h);
  background: var(--bg-inset);
}

.ws-list { display: flex; flex-direction: column; gap: 7px; }
.ws-list-row {
  padding: 9px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-e);
  background: var(--bg-inset);
  color: var(--tx-1);
  text-align: left;
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.ws-clickable { cursor: pointer; transition: border-color .15s, background .15s; }
.ws-clickable:hover { border-color: var(--accent); background: var(--bg-hover2); }
.ws-row-top { display: flex; align-items: center; justify-content: space-between; gap: 8px; min-width: 0; }
.ws-row-title { display: flex; align-items: center; gap: 6px; min-width: 0; flex-wrap: wrap; }
.ws-row-sub { display: flex; align-items: center; gap: 5px; flex-wrap: wrap; }
.ws-ellipsis { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 300px; }
.ws-err-line { color: var(--err-2); }
.ws-fail-banner {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 7px 10px;
  border-radius: 6px;
  border: 1px solid var(--line-err);
  background: var(--bg-err-soft);
  color: var(--err-2);
  font-size: 12px;
}

.ws-filter-bar { display: flex; align-items: center; gap: 4px; flex-wrap: wrap; margin-bottom: 8px; }
.ws-chip {
  padding: 3px 9px;
  border-radius: 6px;
  border: 1px solid var(--line-h);
  background: transparent;
  color: var(--tx-6);
  font-size: 11px;
  cursor: pointer;
}
.ws-chip:hover { color: var(--tx-2); border-color: var(--line-hover); }
.ws-chip.on { background: var(--bg-sel); border-color: var(--line-accent); color: var(--accent-tx2); font-weight: 600; }

.ws-cap-row { display: flex; flex-wrap: wrap; gap: 5px; margin-top: 2px; }
.ws-cap-pill {
  padding: 1px 7px;
  border-radius: 999px;
  border: 1px solid var(--line-h);
  background: var(--bg-gray);
  color: var(--tx-8);
  font-size: 10.5px;
}
.ws-bound-note { color: var(--info); }

.ws-member-form {
  padding: 10px 12px;
  margin-bottom: 12px;
  border-radius: 8px;
  border: 1px solid var(--line-a);
  background: var(--bg-inset);
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.ws-kind-switch { display: flex; gap: 6px; }
.ws-form-row { display: flex; flex-wrap: wrap; gap: 8px; align-items: flex-end; }
.ws-field { margin: 0; min-width: 170px; }
.ws-field-grow { flex: 1 1 200px; }

.ws-member-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(240px, 1fr));
  gap: 8px;
}
.ws-member-card {
  padding: 10px 11px;
  border-radius: 7px;
  border: 1px solid var(--line-e);
  background: var(--bg-inset);
  display: flex;
  flex-direction: column;
  gap: 5px;
}
.ws-member-actions { display: flex; justify-content: flex-end; margin-top: 2px; }

.ws-history-list { display: flex; flex-direction: column; gap: 6px; }
.ws-history-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  padding: 7px 10px;
  border-radius: 6px;
  border: 1px solid var(--line-e);
  background: var(--bg-inset);
  font-size: 12px;
}
.ws-history-summary { color: var(--tx-1); }

@media (max-width: 1120px) {
  .ws-kpi-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .ws-main-grid { grid-template-columns: 1fr; }
}
@media (max-width: 640px) {
  .ws-kpi-grid { grid-template-columns: 1fr; }
}
</style>
