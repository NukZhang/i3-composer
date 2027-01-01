<script setup>
import { onMounted, onUnmounted, computed, ref, watch } from 'vue';
import { api } from './api.js';
import {
  S,
  refresh,
  refreshUnit,
  connect,
  setSessionRole,
  toast,
  buildConversationURL,
  navigateWorkbench,
  serializeViewParam,
} from './store.js';
import { icon } from './icons.js';
import { shouldCollapseCompanionPane, resolvePanelToggle, reconcilePanelsOnResize } from './layout.js';
import SideBar from './components/Sidebar.vue';
import RightPane from './components/RightPane.vue';
import SuperAgentDrawer from './components/SuperAgentDrawer.vue';
import HomeView from './views/HomeView.vue';
import WorkspaceView from './views/WorkspaceView.vue';
import ProjectsView from './views/ProjectsView.vue';
import PlanView from './views/PlanView.vue';
import ProtoView from './views/ProtoView.vue';
import BuildView from './views/BuildView.vue';
import VerifyView from './views/VerifyView.vue';
import OrchView from './views/OrchView.vue';
import WorkersView from './views/WorkersView.vue';
import AgentView from './views/AgentView.vue';
import ItemView from './views/ItemView.vue';
import BRDView from './views/BRDView.vue';
import ADWorkbenchView from './views/ADWorkbenchView.vue';
import NotifyView from './views/NotifyView.vue';
import BacklogAuditView from './views/BacklogAuditView.vue';
import DeliveryMetricsView from './views/DeliveryMetricsView.vue';
import TechView from './views/TechView.vue';
import ConfigView from './views/ConfigView.vue';
import TraceView from './views/TraceView.vue';
import BlueprintView from './views/BlueprintView.vue';
import OpsView from './views/OpsView.vue';
import AddProjectModal from './components/AddProjectModal.vue';
import ResourceDeleteModal from './components/ResourceDeleteModal.vue';
import BacklogRunVerification from './views/BacklogRunVerification.vue';
import ThemeToggle from './components/ThemeToggle.vue';
import ErrorBoundary from './components/ErrorBoundary.vue';

const VIEWS = {
  home: HomeView,
  workspace: WorkspaceView,
  projects: ProjectsView,
  plan: PlanView,
  proto: ProtoView,
  build: BuildView,
  verify: VerifyView,
  orch: OrchView,
  workers: WorkersView,
  agent: AgentView,
  item: ItemView,
  brd: BRDView,
  // 项目级整体 AD（Gitee #IL4HNO）：与 BRD 总览同级，不是新顶层菜单。
  ad: ADWorkbenchView,
  notify: NotifyView,
  deliveryMetrics: DeliveryMetricsView,
  backlogAudit: BacklogAuditView,
  tech: TechView,
  config: ConfigView,
  trace: TraceView,
  // 蓝图（#IL2RJ5）：顶栏与侧栏的「蓝图」都进这一页。它不是第五个阶段，
  // 而是项目级的一张图：单元清单 + 接口/事件 + 单元之间的依赖。
  blueprint: BlueprintView,
  // 运营（#IL2RJ6）：发布概况、PPC 单元视图、成员角色与权限矩阵、高风险生产发布单独授权与配置变更审计。
  ops: OpsView,
};

const current = computed(() => VIEWS[S.view] || ProjectsView);
// AD 工作台（整体 AD / PBC AD 下钻）沿用原型单一白色主画布：舞台底色与留白只在 AD 生效。
const adStage = computed(() => S.view === 'ad' || (S.view === 'plan' && S.editArt === 'ad'));
// AD 工作台（整体 AD 与 PBC 下钻）默认收起右侧运行时栏，把首屏留给关系图与 PBC AD；
// 仍可从顶栏「显示右栏」手动展开。只在进入 AD 视图时自动收起一次，不覆盖用户随后手动切换的选择。
watch(adStage, (on) => {
  if (on) S.rpOpen = false;
});
const conversationURL = computed(() => buildConversationURL());

const backlogParams = ['backlogProject', 'backlogUnit', 'backlogGeneration', 'backlogRun'];
const initialParams = new URLSearchParams(window.location.search);
const backlogTarget = backlogParams.some((key) => initialParams.has(key))
  ? backlogParams.map((key) => initialParams.get(key) || '')
  : null;
if (backlogTarget) S.view = 'backlog-verification';
const focusedBacklog = computed(() => S.view === 'backlog-verification' && !!backlogTarget);
const viewResetKey = computed(() => [
  S.view || '',
  S.wsId || '',
  S.projId || '',
  S.pbcId || '',
  S.itemId || '',
  S.editArt || '',
  S.planTab || '',
  S.workersFocus || '',
  focusedBacklog.value ? (backlogTarget || []).join(':') : '',
].join('|'));
const hydrated = ref(false);

watch(focusedBacklog, (focused, wasFocused) => {
  if (focused || !wasFocused) return;
  const url = new URL(window.location.href);
  for (const key of backlogParams) url.searchParams.delete(key);
  window.history.replaceState(window.history.state, '', url);
});

const ROLE_IDS = ['BA', 'PA', 'DA', 'SA'];

async function setRole(id) {
  try {
    const j = await setSessionRole(id);
    toast('已切换为 ' + j.name + ' · 只显示与你有关的待办与确认', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}

function grayModule(name) {
  toast(name + '模块：规划中（本演示只做「构建」）', 'warn');
}

function collapseRightPaneIfNeeded() {
  // 中等宽度屏幕（含 1440px）下展开 Super Agent 抽屉时自动收起辅助右栏，
  // 无论由顶栏按钮、协作入口还是 ?agent=open 深链/F5 刷新触发，都避免四栏同时展开挤压主内容区（#IL275V）。
  if (S.rpOpen && typeof window !== 'undefined' && shouldCollapseCompanionPane(window.innerWidth)) {
    S.rpOpen = false;
  }
}

function toggleSuperAgent() {
  const width = typeof window !== 'undefined' ? window.innerWidth : Infinity;
  const next = resolvePanelToggle(S, 'agentDrawer', width);
  S.agentDrawerOpen = next.agentDrawerOpen;
  S.rpOpen = next.rpOpen;
}

function toggleRightPane() {
  const width = typeof window !== 'undefined' ? window.innerWidth : Infinity;
  const next = resolvePanelToggle(S, 'rightPane', width);
  S.agentDrawerOpen = next.agentDrawerOpen;
  S.rpOpen = next.rpOpen;
}

function handleWindowResize() {
  if (typeof window === 'undefined') return;
  const next = reconcilePanelsOnResize(S, window.innerWidth);
  if (S.rpOpen !== next.rpOpen) S.rpOpen = next.rpOpen;
}

function handleGlobalKeydown(ev) {
  if ((ev.metaKey || ev.ctrlKey) && !ev.altKey && ev.key.toLowerCase() === 'k') {
    ev.preventDefault();
    toggleSuperAgent();
  }
}

function applyRouteFromParams(params) {
  if (backlogTarget) return;
  const legacyProject = params.get('itemProject') || '';
  const legacyUnit = params.get('itemUnit') || '';
  const view = params.get('view') || '';
  const workspaceId = params.get('workspace') || '';
  const projectId = params.get('project') || legacyProject;
  const unitId = params.get('unit') || legacyUnit;
  const itemId = params.get('item') || '';
  const artifact = params.get('artifact') || '';
  const sessionId = params.get('session') || '';
  const agentParam = (params.get('agent') || '').toLowerCase();

  if (view || workspaceId || projectId || unitId || itemId || artifact) {
    navigateWorkbench(
      { view, workspaceId, projectId, unitId, itemId, artifact, sessionId },
      { skipRefresh: true },
    );
  }
  if (sessionId) {
    S.agentSessionId = sessionId;
    S.agentDrawerOpen = true;
    collapseRightPaneIfNeeded();
  } else if (agentParam === 'open' || agentParam === '1' || agentParam === 'true') {
    S.agentDrawerOpen = true;
    collapseRightPaneIfNeeded();
  }
}

function syncBrowserURL() {
  if (!hydrated.value || focusedBacklog.value) return;
  const url = new URL(window.location.href);
  const sp = url.searchParams;

  const setOrDel = (key, val) => {
    if (val) sp.set(key, String(val));
    else sp.delete(key);
  };

  setOrDel('view', serializeViewParam(S.view, S.workersFocus));
  setOrDel('workspace', S.view === 'workspace' ? S.wsId : '');
  setOrDel('project', S.projId);
  setOrDel('unit', S.pbcId);
  setOrDel('item', S.view === 'item' ? S.itemId : '');
  const activeArtifact = S.view === 'plan' && S.planTab !== 'history'
    ? S.editArt
    : (S.view === 'brd' ? 'brd' : '');
  setOrDel('artifact', activeArtifact);
  setOrDel('session', S.agentSessionId);
  setOrDel('agent', S.agentDrawerOpen ? 'open' : '');
  sp.delete('itemProject');
  sp.delete('itemUnit');

  const nextHref = url.toString();
  if (nextHref !== window.location.href) {
    window.history.replaceState(window.history.state, '', nextHref);
  }
}

function onPopState() {
  applyRouteFromParams(new URLSearchParams(window.location.search));
}

async function refreshAgentBadge() {
  if (!S.roleSigned) return;
  try {
    const res = await api.decisionTodos();
    if (res?.reading === 'read' && Array.isArray(res.waiting)) {
      const scoped = S.projId
        ? res.waiting.filter((d) => !d.projectId || d.projectId === S.projId)
        : res.waiting;
      S.agentPendingDecisions = scoped.length;
    }
  } catch {
    /* 静默降级：徽标读取失败不打断主工作台 */
  }
}

// 切换交付单元必须重拉投影：每个单元的 kind / versions / gates 都不同，
// 只改 pbcId 不刷新的话，页面会拿着上一个单元的账本渲染——那就是第二份真相。
// 已完成初始会话与单元列表水合时，优先走轻量 refreshUnit() 立即拉取当前单元 /api/state，
// 不阻塞在全站无关大列表上。
watch(
  () => S.pbcId,
  (id, prev) => {
    if (id !== prev && (id || prev)) {
      if (hydrated.value && S.roleSigned) {
        refreshUnit();
      } else {
        refresh();
      }
    }
  },
);

// 离开 Agent 工厂时重置 rules 子聚焦，避免下次从侧栏点进工厂误留在 rules。
watch(() => S.view, (v) => {
  if (v !== 'workers' && S.workersFocus) S.workersFocus = '';
});

// v2.7：空项目没有当前单元。凡是「必须先有交付单元」的视图，
// 直接回项目页——不让它渲染空白再报错（原型 §五 的容错）。
const STAGE_VIEWS = ['plan', 'proto', 'build', 'verify', 'agent', 'item'];
watch(
  () => [S.view, S.pbcId, hydrated.value],
  () => {
    if (!hydrated.value) return;
    if (!S.pbcId && STAGE_VIEWS.includes(S.view)) S.view = 'projects';
  },
  { immediate: true },
);

watch(
  () => [
    S.view,
    S.wsId,
    S.projId,
    S.pbcId,
    S.itemId,
    S.editArt,
    S.planTab,
    S.workersFocus,
    S.agentSessionId,
    S.agentDrawerOpen,
  ],
  syncBrowserURL,
);

watch(
  () => S.agentDrawerOpen,
  (open) => {
    if (open) collapseRightPaneIfNeeded();
  },
  { immediate: true },
);

watch(() => [S.sessionTick, S.projId, S.roleSigned], () => {
  if (!S.agentDrawerOpen) refreshAgentBadge();
});

let closeStream = null;
onMounted(async () => {
  // 本地快照必须停用：否则它会掩盖后端真实状态。
  try {
    localStorage.removeItem('i3:snap');
  } catch {
    /* 忽略 */
  }
  window.addEventListener('keydown', handleGlobalKeydown);
  window.addEventListener('popstate', onPopState);
  window.addEventListener('resize', handleWindowResize);
  closeStream = connect();
  await refresh();
  const prevPbc = S.pbcId;
  applyRouteFromParams(initialParams);
  hydrated.value = true;
  if (!S.pbcId && STAGE_VIEWS.includes(S.view)) S.view = 'projects';
  syncBrowserURL();
  if (S.pbcId && S.pbcId !== prevPbc) {
    await refresh();
  }
  refreshAgentBadge();
});

onUnmounted(() => {
  window.removeEventListener('keydown', handleGlobalKeydown);
  window.removeEventListener('popstate', onPopState);
  window.removeEventListener('resize', handleWindowResize);
  if (closeStream) closeStream();
});
</script>

<template>
  <div class="topbar" :class="{ 'ad-topbar': adStage }">
    <!-- 产品名「Ginloop」（原 i3 / 锦程）与对外说法「智能应用工厂」口径见 docs/glossary.md；
         仓库标识仍沿用 i3-composer，界面只写产品名，不混用代码标识。 -->
    <div class="brand">
      <span class="logo" aria-hidden="true">G</span>
      <span>Ginloop<small>智能应用工厂 · 编辑 → 提交 → 构建 → 交付</small></span>
    </div>
    <nav class="mods">
      <!-- 蓝图不再锁死（#IL2RJ5）：它就是项目级的那张图，与侧栏同一个视图。 -->
      <button class="mod" :class="{ active: S.view === 'blueprint' }" @click="S.view = 'blueprint'">蓝图</button>
      <button class="mod" :class="{ active: S.view !== 'blueprint' && S.view !== 'ops' }" @click="S.view = S.pbcId ? 'plan' : 'projects'">构建</button>
      <!-- 运营不再锁死（#IL2RJ6）：进入统一运营入口（发布概况 + 权限矩阵 + 配置审计 + ITSM 留位）。 -->
      <button class="mod" :class="{ active: S.view === 'ops' }" data-testid="topbar-ops" @click="S.view = 'ops'">运营</button>
      <button class="mod lock" @click="grayModule('配置')">配置</button>
    </nav>
    <div class="spacer"></div>
    <!-- 全局可折叠 Super Agent 协作抽屉常驻入口 -->
    <button
      type="button"
      class="btn small super-agent-btn"
      :class="{ on: S.agentDrawerOpen }"
      data-testid="toggle-super-agent"
      title="展开/收起 Super Agent 协作抽屉（Cmd/Ctrl + K）"
      @click="toggleSuperAgent"
    >
      <span aria-hidden="true">✨</span>
      <span>Super Agent</span>
      <span v-if="S.agentRunning" class="sa-btn-dot" title="Super Agent 运行中" aria-label="运行中" />
      <span
        v-else-if="S.agentPendingDecisions > 0"
        class="sa-btn-badge"
        :title="S.agentPendingDecisions + ' 条待拍板请求'"
      >{{ S.agentPendingDecisions }}</span>
    </button>
    <!-- 对话台全屏入口，保留当前项目/单元/工作项/会话上下文 -->
    <a class="btn primary small conversation-link" :href="conversationURL">打开对话工作台</a>
    <button v-if="!focusedBacklog" class="btn ghost small" @click="toggleRightPane">
      <span>{{ S.rpOpen ? '隐藏右栏' : '显示右栏' }}</span>
    </button>
    <ThemeToggle />
    <div class="rolebar">
      <button
        v-for="id in ROLE_IDS"
        :key="id"
        class="rolebtn"
        :class="{ on: S.role === id }"
        :disabled="!S.roleSigned"
        @click="setRole(id)"
      >{{ id }}</button>
      <button class="rolebtn x" @click="S.workersFocus = ''; S.view = 'workers'">
        <span v-html="icon('robot', 12)" /> Agent 工厂 {{ S.agents.filter((a) => a.product).length }}
      </button>
    </div>
    <div class="avatar">{{ (S.roleName || 'BA').slice(0, 2) }}</div>
  </div>

  <!-- 与账本失联（#55）：保留最后一次成功数据，黄条说明现状，自动重连成功后自己消失 -->
  <div v-if="S.degraded" class="degraded" role="status">
    <span class="dot" /> {{ S.degraded }}
  </div>

  <div class="body" :class="{ 'drawer-open': S.agentDrawerOpen }">
    <SideBar />
    <main class="stage" :class="{ 'ad-stage': adStage }">
      <ErrorBoundary :reset-key="viewResetKey" scope="工作台主视图">
        <BacklogRunVerification v-if="focusedBacklog" :target="backlogTarget" />
        <component v-else :is="current" />
      </ErrorBoundary>
    </main>
    <RightPane v-if="!focusedBacklog" v-show="S.rpOpen" />
    <SuperAgentDrawer />
  </div>

  <AddProjectModal />
  <ResourceDeleteModal />

  <div id="toast">
    <div v-for="t in S.toasts" :key="t.id" class="tst" :class="t.kind">{{ t.text }}</div>
  </div>
</template>

<style scoped>
.conversation-link{ text-decoration:none }
/* AD 页窄屏：让顶栏按内容换行撑开，避免固定 52px 把第二行按钮裁成一条橙色残影。 */
@media (max-width: 820px) {
  .topbar.ad-topbar { flex: 0 0 auto; height: auto; }
}
/* 主行动按钮的悬停交给 .btn.primary 自己的提亮：这里再改字色会把橙底压成白字。 */
.conversation-link:hover{ filter:brightness(1.08) }

.super-agent-btn {
  border-color: var(--line-accent);
  background: var(--bg-accent-soft);
  color: var(--accent-tx2);
  font-weight: 600;
  gap: 5px;
}

.super-agent-btn:hover {
  border-color: var(--accent);
  background: var(--bg-accent-soft2);
  color: var(--accent-tx);
}

.super-agent-btn.on {
  border-color: var(--accent);
  background: var(--bg-accent-soft2);
  color: var(--accent-tx);
  box-shadow: 0 0 0 1px var(--accent);
}

.sa-btn-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--accent);
  animation: sa-topbar-pulse 1.3s ease-in-out infinite;
}

.sa-btn-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 16px;
  height: 16px;
  padding: 0 4px;
  border-radius: 999px;
  background: var(--accent-deep);
  color: var(--bg-0);
  font-size: 10px;
  font-weight: 700;
  line-height: 1;
}

@keyframes sa-topbar-pulse {
  0%, 100% { opacity: 1; transform: scale(1); }
  50% { opacity: 0.45; transform: scale(0.8); }
}
</style>
