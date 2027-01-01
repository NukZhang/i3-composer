<script setup>
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import { S, myTodo, unitKind, unitsOfProject, refresh, toast, openResourceDeleteModal } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';

// 单元 badge：pbc 显示 HEAD；agent 显示「产物」——它是交付出去的东西，
// 不是平台员工（员工不对外交付，也不单独打 tag）。
function badge(u) {
  const k = u.kind || 'pbc';
  if (k === 'agent') return '产物';
  if (k === 'hybrid') return 'P+A';
  return u.head || '—';
}
function badgeColor(k) {
  return k === 'agent' ? 'var(--purple)' : k === 'hybrid' ? 'var(--accent)' : 'var(--tx-9)';
}

const unread = computed(() => S.notifications.length + (S.itemDecisions || []).length);
// v3.2：单元只剩四个阶段。发布被提到项目级——「发布编排」不是第五个阶段，
// 它是对整批单元做的动作，入口挂在项目行上。
const STAGES = [
  ['plan', '方案', 'git'],
  ['proto', '原型', 'layout'],
  ['build', '构建', 'cpu'],
  ['verify', '验证', 'check'],
];

// 两级结构：工作空间（文件夹）→ 项目。项目可以不属于任何工作空间。
// 已归档项目默认隐藏，主动打开筛选后才和当前项目一起列出（#231）；
// 正处于彻底删除/失败待重试态的项目始终保持可见，确保用户可直接点击徽标续清（#IL7NK9）。
const visible = (p) => S.showArchived || !p.archived || p.deleting || p.deleteFailed;
const archivedCount = computed(() => S.projects.filter((p) => p.archived).length);
watch(archivedCount, (count) => {
  if (count === 0) S.showArchived = false;
});
const grouped = computed(() =>
  S.workspaces
    .filter((w) => S.showArchived || !w.archived)
    .map((w) => ({ w, projects: S.projects.filter((p) => p.ws === w.id && visible(p)) })),
);
const solo = computed(() => S.projects.filter((p) => !p.ws && visible(p)));
const currentProject = computed(() => S.projects.find((p) => p.id === S.projId) || null);
const curUnits = computed(() => unitsOfProject(S.projId));

function open(id) {
  S.wsOpen[id] = !(S.wsOpen[id] !== false);
}
function isOpen(id) {
  return S.wsOpen[id] !== false; // 默认展开
}
function openWorkspace(id) {
  S.wsId = id;
  S.view = 'workspace';
}
function go(v) {
  S.view = v;
}
function openProject(id) {
  S.projId = id;
  const p = S.projects.find((x) => x.id === id);
  S.wsId = (p && p.ws) || '';
  const mine = unitsOfProject(id);
  S.pbcId = mine.length ? mine[0].id : '';
  S.view = 'projects';
}
function openUnit(id) {
  S.pbcId = id;
  const u = S.units.find((x) => x.id === id);
  if (u && u.proj) {
    S.projId = u.proj;
    const p = S.projects.find((x) => x.id === u.proj);
    S.wsId = (p && p.ws) || '';
  }
  if (u && u.head) S.selCommit = u.head;
  S.view = 'plan';
}
// v3.1：发布编排是项目级动作，入口是项目行右侧的图标，不占单元列表的一行。
// 点项目名进项目页，点图标进编排——两个动作分开。
function openOrch(pid) {
  S.projId = pid;
  const mine = unitsOfProject(pid);
  S.pbcId = mine.length ? mine[0].id : '';
  S.view = 'orch';
  refresh();
}
// 图标颜色即状态：灰 = 还没有单元；黄 = 有单元待交付；绿 = 全部就绪。
function orchState(pid) {
  const us = unitsOfProject(pid);
  if (!us.length) return 'none';
  return us.every((u) => u.headTag) ? 'ready' : 'pending';
}
function orchTitle(pid) {
  const us = unitsOfProject(pid);
  if (!us.length) return '发布编排 · 还没有交付单元';
  const pending = us.filter((u) => !u.headTag).length;
  return pending ? '发布编排 · ' + pending + ' 待交付' : '发布编排 · 全部就绪';
}
function orchColor(pid) {
  const st = orchState(pid);
  return st === 'ready' ? 'var(--ok)' : st === 'pending' ? 'var(--warn)' : 'var(--tx-9)';
}
// 「＋」弹窗里的写操作（建项目 / 建工作空间）都是 PA 的 ActPbc；「加入已有」谁都能做。
const canAdd = computed(() => (S.acts || []).includes('pbc'));
function add() {
  S.addOpen = true;
  // 没有 ActPbc 的人一打开就落在「加入已有」这页：那里才是他真能做的事（#36）。
  S.addTab = canAdd.value ? 'new' : 'join';
  S.addKind = 'proj';
}

// ---------- 侧边栏行更多操作菜单（Teleport 到 body，避免被 .sidebar overflow-x:hidden 裁切，#IL7NK9） ----------
const moreMenu = ref(null); // { kind: 'project'|'unit', item, top, left }

function isMenuOpen(kind, id) {
  return !!(moreMenu.value && moreMenu.value.kind === kind && moreMenu.value.item?.id === id);
}

function closeMoreMenu() {
  moreMenu.value = null;
}

function toggleMoreMenu(ev, kind, item) {
  if (isMenuOpen(kind, item.id)) {
    closeMoreMenu();
    return;
  }
  const btn = ev?.currentTarget;
  const rect = btn && typeof btn.getBoundingClientRect === 'function'
    ? btn.getBoundingClientRect()
    : { top: 80, bottom: 100, left: 220, right: 238 };
  const menuWidth = 176;
  const estHeight = kind === 'project' ? 148 : 108;
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1280;
  const vh = typeof window !== 'undefined' ? window.innerHeight : 800;
  let left = rect.right + 6;
  if (left + menuWidth > vw - 8) {
    left = Math.max(8, rect.left - menuWidth - 6);
  }
  let top = rect.top;
  if (top + estHeight > vh - 8) {
    top = Math.max(8, vh - estHeight - 8);
  }
  moreMenu.value = { kind, item, top, left };
}

function openPurgeForProject(p) {
  closeMoreMenu();
  if (!p || p.shared || !canAdd.value) return;
  openResourceDeleteModal({
    targetType: 'project',
    targetId: p.id,
    targetName: p.name || p.id,
    projId: p.id,
  });
}

function openPurgeForUnit(u) {
  closeMoreMenu();
  if (!u || !canAdd.value) return;
  openResourceDeleteModal({
    targetType: 'unit',
    targetId: u.id,
    targetName: u.name || u.id,
    createdSeq: u.registrySeq || 0,
    projId: u.proj || S.projId,
  });
}

async function archiveOrRestoreProject(p) {
  closeMoreMenu();
  if (!p || !canAdd.value) return;
  try {
    if (p.archived) {
      await api.restoreProject(p.id);
      toast('已恢复项目「' + p.name + '」', 'ok');
    } else {
      await api.archiveProject(p.id, '');
      toast('已归档项目「' + p.name + '」', 'ok');
    }
  } catch (e) {
    toast(e.message || '操作失败', 'err');
  }
  await refresh();
}

function handleDocClick(ev) {
  if (!moreMenu.value) return;
  const target = ev?.target;
  if (target && typeof target.closest === 'function') {
    if (target.closest('.sb-more-menu') || target.closest('.sb-more-btn')) return;
  }
  closeMoreMenu();
}

function handleGlobalEsc(ev) {
  if (ev.key === 'Escape' && moreMenu.value) {
    closeMoreMenu();
  }
}

onMounted(() => {
  window.addEventListener('mousedown', handleDocClick);
  window.addEventListener('keydown', handleGlobalEsc);
  window.addEventListener('resize', closeMoreMenu);
  window.addEventListener('scroll', closeMoreMenu, true);
});

onUnmounted(() => {
  window.removeEventListener('mousedown', handleDocClick);
  window.removeEventListener('keydown', handleGlobalEsc);
  window.removeEventListener('resize', closeMoreMenu);
  window.removeEventListener('scroll', closeMoreMenu, true);
});
</script>

<template>
  <nav class="sidebar" id="sidebar">
    <div class="sb-group">我的工作</div>
    <div class="trow" :class="{ on: S.view === 'home' }" @click="go('home')">
      <span v-html="icon('box')" /> 工作台
      <span v-if="myTodo.length" class="badge">{{ myTodo.length }}</span>
    </div>

    <div class="sb-group sb-projects">
      项目
      <button
        type="button"
        class="sb-archived"
        :aria-label="'显示已归档项目（' + archivedCount + ' 个）'"
        :aria-pressed="S.showArchived"
        :disabled="archivedCount === 0"
        :title="archivedCount === 0 ? '暂无已归档项目' : S.showArchived ? '隐藏已归档项目' : '显示已归档项目'"
        @click="S.showArchived = !S.showArchived"
      >已归档 {{ archivedCount }}</button>
      <!-- 新建 / 加入弹窗里能做的写操作（建项目、建工作空间）都是 PA 的 ActPbc。
           没有它的人仍然能打开弹窗加入已有项目，所以入口不藏；但标题先说是谁的活（#36）。 -->
      <button
        type="button"
        class="sb-add"
        aria-label="新建或加入项目"
        :title="canAdd ? '新建项目 / 工作空间，或加入已有' : '工作台会话准备中'"
        @click="add"
      ><span aria-hidden="true" v-html="icon('plus', 12)" /></button>
    </div>

    <!-- 工作空间 → 项目（点击工作空间名称进入团队工作空间首页，点击三角展开/收起，#IL2RJE） -->
    <template v-for="g in grouped" :key="g.w.id">
      <div
        class="sb-ws"
        :class="{ on: S.view === 'workspace' && S.wsId === g.w.id }"
        :data-ws="g.w.id"
      >
        <button
          type="button"
          class="sb-ws-toggle"
          :aria-label="(isOpen(g.w.id) ? '收起' : '展开') + g.w.name"
          @click.stop="open(g.w.id)"
        >
          <span class="ar2" :style="isOpen(g.w.id) ? 'transform:rotate(90deg)' : ''" />
        </button>
        <button
          type="button"
          class="sb-ws-link"
          :data-ws-home="g.w.id"
          :title="'打开工作空间首页：' + g.w.name"
          @click="openWorkspace(g.w.id)"
        >
          <span class="sb-ws-name">{{ g.w.name }}</span>
          <span v-if="g.w.private" class="sb-ws-priv">私有</span>
          <span class="cnt">{{ g.projects.length }}</span>
        </button>
      </div>
      <template v-if="isOpen(g.w.id)">
        <template v-for="p in g.projects" :key="p.id">
          <div
            class="trow sub sb-action-row"
            :class="{ on: S.projId === p.id && S.view !== 'orch', 'menu-open': isMenuOpen('project', p.id) }"
            :title="p.owner || ''"
            style="padding-left:18px"
            :data-proj="p.id"
            @click="openProject(p.id)"
          >
            <span v-html="icon('box', 12)" />
            <span class="sb-name">{{ p.name }}</span>
            <button
              v-if="p.deleteFailed || p.deleting"
              type="button"
              class="sb-purge-badge"
              :class="p.deleteFailed ? 'is-failed' : 'is-running'"
              :data-testid="'sb-purge-badge-proj-' + p.id"
              :title="p.deleteFailed ? '彻底删除未完成，点击查看详情并一键重试' : '彻底删除清理中，点击查看进度'"
              @click.stop="openPurgeForProject(p)"
            >{{ p.deleteFailed ? '清理失败' : '清理中' }}</button>
            <span v-else-if="p.archived" class="sb-archive-state">已归档</span>
            <span v-if="p.shared" class="cnt" style="color: var(--info)">共享</span>
            <button
              type="button"
              class="sb-more-btn"
              :aria-expanded="isMenuOpen('project', p.id)"
              :aria-label="'更多操作：' + p.name"
              :data-testid="'sb-more-proj-' + p.id"
              title="更多操作"
              @click.stop="toggleMoreMenu($event, 'project', p)"
            ><span aria-hidden="true" v-html="icon('more', 12)" /></button>
            <button
              class="orch-ico"
              :class="{ on: S.view === 'orch' && S.projId === p.id }"
              :style="{ color: orchColor(p.id) }"
              :title="orchTitle(p.id)"
              @click.stop="openOrch(p.id)"
            ><span v-html="icon('layers', 12)" /></button>
          </div>
          <template v-if="S.projId === p.id">
            <div class="trow sub" :class="{ on: S.view === 'brd' }" @click="go('brd')">
              <span v-html="icon('doc', 12)" /> BRD
              <span v-if="p.brd" class="mono" style="color:var(--warn-2)">{{ p.brd.v }}</span>
              <span v-else class="cnt" style="color:var(--warn-2)">待建</span>
            </div>
            <div
              class="trow sub"
              :class="{ on: S.view === 'ad' }"
              data-testid="nav-ad-overview"
              @click="go('ad')"
            >
              <span v-html="icon('layers', 12)" /> AD 架构设计
            </div>
            <template v-for="u in curUnits" :key="u.id">
              <div
                class="trow sub sb-action-row"
                :class="{ on: S.pbcId === u.id && S.view !== 'orch', 'menu-open': isMenuOpen('unit', u.id) }"
                :title="'v' + (u.head || '—') + ' · ' + (u.kind === 'agent' ? 'Agent' : u.kind === 'hybrid' ? 'PBC + Agent' : 'PBC')"
                :data-unit="u.id"
                @click="openUnit(u.id)"
              >
                <span v-html="icon(u.kind === 'agent' ? 'robot' : 'layers', 12)" />
                <span class="sb-name">{{ u.name }}</span>
                <button
                  v-if="u.deleteFailed || u.deleting"
                  type="button"
                  class="sb-purge-badge"
                  :class="u.deleteFailed ? 'is-failed' : 'is-running'"
                  :data-testid="'sb-purge-badge-unit-' + u.id"
                  :title="u.deleteFailed ? '彻底删除未完成，点击重试' : '彻底删除清理中'"
                  @click.stop="openPurgeForUnit(u)"
                >{{ u.deleteFailed ? '清理失败' : '清理中' }}</button>
                <span v-else class="cnt" :style="{ color: badgeColor(u.kind), fontWeight: 600 }">{{ badge(u) }}</span>
                <button
                  type="button"
                  class="sb-more-btn"
                  :aria-expanded="isMenuOpen('unit', u.id)"
                  :aria-label="'更多操作：' + u.name"
                  :data-testid="'sb-more-unit-' + u.id"
                  title="更多操作"
                  @click.stop="toggleMoreMenu($event, 'unit', u)"
                ><span aria-hidden="true" v-html="icon('more', 12)" /></button>
              </div>
              <template v-if="S.pbcId === u.id && S.view !== 'orch'">
                <div
                  v-for="m in STAGES"
                  :key="m[0]"
                  class="trow sub2"
                  :class="{ on: S.view === m[0] }"
                  @click="go(m[0])"
                >
                  <span v-html="icon(m[2], 11)" /> {{ m[1] }}
                  <span v-if="m[0] === 'plan' && S.state && S.state.gates && S.state.gates.all && S.state.gates.all.some((g2) => !g2.ok)" class="cnt" style="color:var(--warn-2)">
                    {{ S.state.gates.all.filter((g2) => !g2.ok).length }}
                  </span>
                </div>
              </template>
            </template>
            <div v-if="!curUnits.length" class="trow sub2" style="cursor: default; color: var(--tx-12)">还没有交付单元</div>
          </template>
        </template>
        <div v-if="!g.projects.length" class="trow sub2" style="cursor: default; color: var(--tx-12)">还没有项目</div>
      </template>
    </template>

    <!-- 未归入工作空间的项目 -->
    <template v-if="solo.length">
      <div class="sb-solo">未归入工作空间</div>
      <template v-for="p in solo" :key="p.id">
        <div
          class="trow sub sb-action-row"
          :class="{ on: S.projId === p.id && S.view !== 'orch', 'menu-open': isMenuOpen('project', p.id) }"
          :title="p.owner || ''"
          style="padding-left:18px"
          :data-proj="p.id"
          @click="openProject(p.id)"
        >
          <span v-html="icon('box', 12)" />
          <span class="sb-name">{{ p.name }}</span>
          <button
            v-if="p.deleteFailed || p.deleting"
            type="button"
            class="sb-purge-badge"
            :class="p.deleteFailed ? 'is-failed' : 'is-running'"
            :data-testid="'sb-purge-badge-proj-' + p.id"
            :title="p.deleteFailed ? '彻底删除未完成，点击查看详情并一键重试' : '彻底删除清理中，点击查看进度'"
            @click.stop="openPurgeForProject(p)"
          >{{ p.deleteFailed ? '清理失败' : '清理中' }}</button>
          <span v-else-if="p.archived" class="sb-archive-state">已归档</span>
          <span v-if="p.shared" class="cnt" style="color: var(--info)">共享</span>
          <button
            type="button"
            class="sb-more-btn"
            :aria-expanded="isMenuOpen('project', p.id)"
            :aria-label="'更多操作：' + p.name"
            :data-testid="'sb-more-proj-' + p.id"
            title="更多操作"
            @click.stop="toggleMoreMenu($event, 'project', p)"
          ><span aria-hidden="true" v-html="icon('more', 12)" /></button>
          <button
            class="orch-ico"
            :class="{ on: S.view === 'orch' && S.projId === p.id }"
            :style="{ color: orchColor(p.id) }"
            :title="orchTitle(p.id)"
            @click.stop="openOrch(p.id)"
          ><span v-html="icon('layers', 12)" /></button>
        </div>
        <template v-if="S.projId === p.id">
          <div class="trow sub" :class="{ on: S.view === 'brd' }" @click="go('brd')">
            <span v-html="icon('doc', 12)" /> BRD
            <span v-if="p.brd" class="mono" style="color:var(--warn-2)">{{ p.brd.v }}</span>
            <span v-else class="cnt" style="color:var(--warn-2)">待建</span>
          </div>
          <div
            class="trow sub"
            :class="{ on: S.view === 'ad' }"
            data-testid="nav-ad-overview"
            @click="go('ad')"
          >
            <span v-html="icon('layers', 12)" /> AD 架构设计
          </div>
          <template v-for="u in unitsOfProject(p.id)" :key="u.id">
            <div
              class="trow sub sb-action-row"
              :class="{ on: S.pbcId === u.id && S.view !== 'orch', 'menu-open': isMenuOpen('unit', u.id) }"
              :title="'v' + (u.head || '—')"
              :data-unit="u.id"
              @click="openUnit(u.id)"
            >
              <span v-html="icon(u.kind === 'agent' ? 'robot' : 'layers', 12)" />
              <span class="sb-name">{{ u.name }}</span>
              <button
                v-if="u.deleteFailed || u.deleting"
                type="button"
                class="sb-purge-badge"
                :class="u.deleteFailed ? 'is-failed' : 'is-running'"
                :data-testid="'sb-purge-badge-unit-' + u.id"
                :title="u.deleteFailed ? '彻底删除未完成，点击重试' : '彻底删除清理中'"
                @click.stop="openPurgeForUnit(u)"
              >{{ u.deleteFailed ? '清理失败' : '清理中' }}</button>
              <span v-else class="cnt" :style="{ color: badgeColor(u.kind), fontWeight: 600 }">{{ badge(u) }}</span>
              <button
                type="button"
                class="sb-more-btn"
                :aria-expanded="isMenuOpen('unit', u.id)"
                :aria-label="'更多操作：' + u.name"
                :data-testid="'sb-more-unit-' + u.id"
                title="更多操作"
                @click.stop="toggleMoreMenu($event, 'unit', u)"
              ><span aria-hidden="true" v-html="icon('more', 12)" /></button>
            </div>
            <template v-if="S.pbcId === u.id && S.view !== 'orch'">
              <div v-for="m in STAGES" :key="m[0]" class="trow sub2" :class="{ on: S.view === m[0] }" @click="go(m[0])">
                <span v-html="icon(m[2], 11)" /> {{ m[1] }}
              </div>
            </template>
          </template>
          <div v-if="!unitsOfProject(p.id).length" class="trow sub2" style="cursor: default; color: var(--tx-12)">还没有交付单元</div>
        </template>
      </template>
    </template>

    <div class="sb-group">运行</div>
    <!-- 项目级轨迹：右栏 330px 装不下的多线视图，这里给全宽入口（#136）。 -->
    <div class="trow" :class="{ on: S.view === 'trace' }" @click="go('trace')">
      <span v-html="icon('git')" /> 轨迹
      <span class="cnt">多线</span>
    </div>
    <div class="trow" :class="{ on: S.view === 'notify' }" @click="go('notify')">
      <span v-html="icon('bell')" /> 通知中心
      <span v-if="unread" class="badge">{{ unread }}</span>
    </div>
    <button type="button" class="trow metrics-nav" :class="{ on: S.view === 'deliveryMetrics' }"
      :aria-current="S.view === 'deliveryMetrics' ? 'page' : undefined" @click="go('deliveryMetrics')">
      <span aria-hidden="true" v-html="icon('list')" /> 交付指标
    </button>
    <button type="button" class="trow metrics-nav" :class="{ on: S.view === 'backlogAudit' }"
      :aria-current="S.view === 'backlogAudit' ? 'page' : undefined" @click="go('backlogAudit')">
      <span aria-hidden="true" v-html="icon('list')" /> 执行审计
    </button>
    <div class="trow" :class="{ on: S.view === 'tech' }" @click="go('tech')">
      <span v-html="icon('cpu')" /> 技术架构
    </div>

    <div class="sb-group">平台模块</div>
    <div class="trow" :class="{ on: S.view === 'blueprint' }" @click="go('blueprint')">
      <span v-html="icon('layers')" /> 蓝图
    </div>
    <div class="trow" :class="{ on: S.view === 'config' }" @click="go('config')">
      <span v-html="icon('plug')" /> 配置<span class="cnt">SA</span>
    </div>
    <div class="trow" :class="{ on: S.view === 'ops' }" data-testid="nav-ops" @click="go('ops')">
      <span v-html="icon('shield')" /> 运营
    </div>

    <!-- 行右侧「...」下拉菜单：通过 Teleport 挂到 body + position:fixed，杜绝被侧边栏 overflow-x 裁切 -->
    <Teleport to="body">
      <div
        v-if="moreMenu"
        class="sb-more-menu"
        role="menu"
        data-testid="sb-more-menu"
        :style="{ top: moreMenu.top + 'px', left: moreMenu.left + 'px' }"
        @click.stop
      >
        <template v-if="moreMenu.kind === 'project'">
          <button
            type="button"
            class="sb-more-item"
            role="menuitem"
            @click="openProject(moreMenu.item.id); closeMoreMenu()"
          ><span v-html="icon('box', 12)" /> 打开项目</button>
          <button
            v-if="canAdd && !moreMenu.item.shared"
            type="button"
            class="sb-more-item"
            role="menuitem"
            @click="archiveOrRestoreProject(moreMenu.item)"
          ><span v-html="icon('clock', 12)" /> {{ moreMenu.item.archived ? '恢复项目' : '归档项目' }}</button>
          <div class="sb-more-sep" role="separator" />
          <button
            type="button"
            class="sb-more-item is-danger"
            role="menuitem"
            data-testid="sb-menu-delete-proj"
            :disabled="!canAdd || moreMenu.item.shared"
            :title="moreMenu.item.shared ? '共享项目仅支持退出或归档，不支持彻底删除' : (!canAdd ? '当前角色缺少项目删除权限' : '彻底删除项目及托管仓库与关联数据')"
            @click="openPurgeForProject(moreMenu.item)"
          ><span v-html="icon('trash', 12)" /> {{ moreMenu.item.deleteFailed ? '重试删除项目…' : '彻底删除项目…' }}</button>
        </template>
        <template v-else-if="moreMenu.kind === 'unit'">
          <button
            type="button"
            class="sb-more-item"
            role="menuitem"
            @click="openUnit(moreMenu.item.id); closeMoreMenu()"
          ><span v-html="icon('layers', 12)" /> 打开单元</button>
          <div class="sb-more-sep" role="separator" />
          <button
            type="button"
            class="sb-more-item is-danger"
            role="menuitem"
            data-testid="sb-menu-delete-unit"
            :disabled="!canAdd"
            :title="!canAdd ? '当前角色缺少单元删除权限' : '彻底删除 PBC 及托管仓库与本地数据'"
            @click="openPurgeForUnit(moreMenu.item)"
          ><span v-html="icon('trash', 12)" /> {{ moreMenu.item.deleteFailed ? '重试删除 PBC…' : '彻底删除 PBC…' }}</button>
        </template>
      </div>
    </Teleport>
  </nav>
</template>

<style scoped>
.sb-projects { gap: 4px; }
.sb-archived, .sb-projects .sb-add {
  flex: none;
  min-height: 24px;
  border: 0;
  border-radius: 4px;
  background: transparent;
}
.sb-archived {
  margin-inline-start: auto;
  padding: 0 6px;
  color: var(--tx-8);
  font-size: 10.5px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.sb-archived:disabled { color: var(--tx-11); }
.sb-archived:not(:disabled) { cursor: pointer; }
.sb-archived:not(:disabled):hover { background: var(--bg-el); color: var(--tx-2); }
.sb-archived[aria-pressed='true'] { background: var(--bg-sel); color:var(--accent-tx2); }
.sb-projects .sb-add { width: 24px; height: 24px; margin: 0; padding: 0; }
.sb-projects button:focus-visible { outline: 2px solid var(--accent); outline-offset: -2px; }
.sb-archive-state { flex: none; color: var(--tx-8); font-size: 10px; }
.sb-name { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.metrics-nav { border: 0; width: 100%; text-align: start; }
.metrics-nav:not(.on):not(:hover) { background: transparent; }
.metrics-nav:focus-visible { outline: 2px solid var(--accent); outline-offset: -2px; }
.sb-ws.on { background: var(--bg-sel); color: var(--accent-tx2); border-radius: 6px; }
.sb-ws-toggle {
  border: 0;
  background: transparent;
  padding: 2px 3px;
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: inherit;
}
.sb-ws-link {
  flex: 1 1 auto;
  min-width: 0;
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  padding: 0;
  cursor: pointer;
  display: flex;
  align-items: center;
  gap: 5px;
  text-align: left;
}
.sb-ws-name { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sb-ws-priv { font-size: 9px; color: var(--warn-2); flex: 0 0 auto; }

.sb-more-btn {
  flex: 0 0 auto;
  width: 18px;
  height: 18px;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: var(--tx-8);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 0;
  cursor: pointer;
  opacity: 0;
  pointer-events: none;
  transition: opacity .12s, background .12s, color .12s;
}
.sb-action-row:hover .sb-more-btn,
.sb-action-row:focus-within .sb-more-btn,
.sb-action-row.menu-open .sb-more-btn {
  opacity: 1;
  pointer-events: auto;
}
.sb-more-btn:hover,
.sb-action-row.menu-open .sb-more-btn {
  background: var(--bg-hover);
  color: var(--tx-1);
}
.sb-more-btn:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: -1px;
}

.sb-purge-badge {
  flex: 0 0 auto;
  border-radius: 999px;
  font-size: 9.5px;
  line-height: 1.3;
  padding: 1px 6px;
  cursor: pointer;
  font-weight: 600;
  white-space: nowrap;
}
.sb-purge-badge.is-failed {
  border: 1px solid var(--line-err);
  background: var(--bg-err-soft);
  color: var(--err-2);
}
.sb-purge-badge.is-running {
  border: 1px solid var(--line-warn);
  background: var(--bg-warn-soft);
  color: var(--warn-2);
}
</style>

<style>
/* Teleport 挂载到 body 的侧栏更多操作下拉菜单：严格复用 app.css 语义变量适配暗/亮双主题，且使用 EasyList 安全类名 */
.sb-more-menu {
  position: fixed;
  z-index: 120;
  min-width: 172px;
  padding: 5px;
  border-radius: 8px;
  border: 1px solid var(--line-c);
  background: var(--bg-modal);
  box-shadow: 0 12px 32px var(--shadow-1);
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.sb-more-item {
  width: 100%;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--tx-1);
  font: inherit;
  font-size: 12px;
  padding: 6px 9px;
  display: flex;
  align-items: center;
  gap: 7px;
  text-align: left;
  cursor: pointer;
  transition: background .12s, color .12s;
}
.sb-more-item:hover:not(:disabled) {
  background: var(--bg-hover);
}
.sb-more-item.is-danger {
  color: var(--err-2);
}
.sb-more-item.is-danger:hover:not(:disabled) {
  background: var(--bg-err-soft);
}
.sb-more-item:disabled {
  color: var(--tx-11);
  cursor: not-allowed;
  opacity: .65;
}
.sb-more-sep {
  height: 1px;
  margin: 3px 4px;
  background: var(--line-1);
}
</style>
