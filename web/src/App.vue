<script setup>
import { onMounted, onUnmounted, computed, watch } from 'vue';
import { S, refresh, connect, setSessionRole, toast } from './store.js';
import { icon } from './icons.js';
import SideBar from './components/Sidebar.vue';
import RightPane from './components/RightPane.vue';
import HomeView from './views/HomeView.vue';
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
import NotifyView from './views/NotifyView.vue';
import BacklogAuditView from './views/BacklogAuditView.vue';
import DeliveryMetricsView from './views/DeliveryMetricsView.vue';
import TechView from './views/TechView.vue';
import ConfigView from './views/ConfigView.vue';
import TraceView from './views/TraceView.vue';
import AddProjectModal from './components/AddProjectModal.vue';
import BacklogRunVerification from './views/BacklogRunVerification.vue';
import ThemeToggle from './components/ThemeToggle.vue';

const VIEWS = {
  home: HomeView,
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
  notify: NotifyView,
  deliveryMetrics: DeliveryMetricsView,
  backlogAudit: BacklogAuditView,
  tech: TechView,
  config: ConfigView,
  trace: TraceView,
};

const current = computed(() => VIEWS[S.view] || ProjectsView);
const conversationURL = computed(() => S.projId
  ? '/conversation?' + new URLSearchParams({ project: S.projId })
  : '/conversation');
const backlogParams = ['backlogProject', 'backlogUnit', 'backlogGeneration', 'backlogRun'];
const params = new URLSearchParams(window.location.search);
const backlogTarget = backlogParams.some(key => params.has(key)) ? backlogParams.map(key => params.get(key) || '') : null;
const itemTarget = ['itemProject', 'itemUnit', 'item'].map(key => params.get(key));
if (backlogTarget) S.view = 'backlog-verification';
const focusedBacklog = computed(() => S.view === 'backlog-verification' && !!backlogTarget);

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

// 切换交付单元必须重拉投影：每个单元的 kind / versions / gates 都不同，
// 只改 pbcId 不刷新的话，页面会拿着上一个单元的账本渲染——那就是第二份真相。
watch(
  () => S.pbcId,
  (id, prev) => {
    if (id !== prev && (id || prev)) refresh();
  },
);

// v2.7：空项目没有当前单元。凡是「必须先有交付单元」的视图，
// 直接回项目页——不让它渲染空白再报错（原型 §五 的容错）。
const STAGE_VIEWS = ['plan', 'proto', 'build', 'verify', 'agent', 'item'];
watch(
  () => [S.view, S.pbcId],
  () => {
    if (!S.pbcId && STAGE_VIEWS.includes(S.view)) S.view = 'projects';
  },
  { immediate: true },
);

let closeStream = null;
onMounted(async () => {
  // 本地快照必须停用：否则它会掩盖后端真实状态。
  try {
    localStorage.removeItem('i3:snap');
  } catch {
    /* 忽略 */
  }
  closeStream = connect();
  await refresh();
  const [projectId, unitId, itemId] = itemTarget;
  const project = S.projects.find(p => p.id === projectId);
  if (!backlogTarget && project && itemId && S.units.some(u => u.id === unitId && u.proj === projectId)) {
    S.projId = projectId;
    S.wsId = project.ws || '';
    S.pbcId = unitId;
    S.itemId = itemId;
    S.view = 'item';
  }
});
onUnmounted(() => closeStream && closeStream());
</script>

<template>
  <div class="topbar">
    <div class="brand">
      <span class="logo">i3</span>
      <span>i3<small>构建工作台 · 编辑 → 提交 → 构建 → 交付</small></span>
    </div>
    <nav class="mods">
      <button class="mod lock" @click="grayModule('蓝图')">蓝图</button>
      <button class="mod active">构建</button>
      <button class="mod lock" @click="grayModule('运营')">运营</button>
      <button class="mod lock" @click="grayModule('配置')">配置</button>
    </nav>
    <div class="spacer"></div>
    <!-- 对话台是这一页的主行动；「隐藏右栏」是同栏的辅助开关，保持 ghost，两者靠底色与字重分层。 -->
    <a class="btn primary small conversation-link" :href="conversationURL">打开对话工作台</a>
    <button v-if="!focusedBacklog" class="btn ghost small" @click="S.rpOpen = !S.rpOpen">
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
      <button class="rolebtn x" @click="S.view = 'workers'">
        <span v-html="icon('robot', 12)" /> Agent 工厂 {{ S.agents.filter((a) => a.product).length }}
      </button>
    </div>
    <div class="avatar">{{ (S.roleName || 'BA').slice(0, 2) }}</div>
  </div>

  <!-- 与账本失联（#55）：保留最后一次成功数据，黄条说明现状，自动重连成功后自己消失 -->
  <div v-if="S.degraded" class="degraded" role="status">
    <span class="dot" /> {{ S.degraded }}
  </div>

  <div class="body">
    <SideBar />
    <main class="stage">
      <BacklogRunVerification v-if="focusedBacklog" :target="backlogTarget" />
      <component v-else :is="current" />
    </main>
    <RightPane v-if="!focusedBacklog" v-show="S.rpOpen" />
  </div>

  <AddProjectModal />

  <div id="toast">
    <div v-for="t in S.toasts" :key="t.id" class="tst" :class="t.kind">{{ t.text }}</div>
  </div>
</template>

<style scoped>
.conversation-link{ text-decoration:none }
/* 主行动按钮的悬停交给 .btn.primary 自己的提亮：这里再改字色会把橙底压成白字。 */
.conversation-link:hover{ filter:brightness(1.08) }
/* 浅色主题的 .btn.primary 是白字。全局 accent 渐变（--accent 起）对白字只有 3.4:1，
   这里只压深这个入口自己的底，把白字抬到 ≥5:1；不改全局 token（对比度那条线另在收）。
   两个 stop 与边框只取既有 token（--accent-tx2 / --accent-tx3），浅色下对白字分别约
   5.0:1 / 7.3:1；写死十六进制会在下次调主题时变成孤儿值。 */
body.light .conversation-link{
  background:linear-gradient(135deg,var(--accent-tx2),var(--accent-tx3));border-color:var(--accent-tx3)}
</style>
