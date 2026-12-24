<script setup>
import { computed, ref, watch } from 'vue';
import { S } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import {
  overviewDisplayMode,
  overviewHeaderMeta,
  resolveOverviewNextAction,
} from '../projectViewState.js';
import ProjectGoals from './ProjectGoals.vue';

// 项目概览（US-002 / #140，Gitee #IL5SKY）：重新进入项目时，一眼看清「制品齐不齐、执行到哪、下一步做什么」。
//
// 数据只来自 GET /api/projects/{id}/overview（只读投影），不在这里另算判断——
// 「下一步」由服务端按固定优先级给出，前端统一在这里渲染项目级唯一主按钮并触发对应操作或跳转。
const props = defineProps({
  canCreateBrd: { type: Boolean, default: true },
  canCreateUnit: { type: Boolean, default: true },
});
const emit = defineEmits(['create-brd', 'create-unit', 'mode-change']);

const view = ref(null);
const err = ref('');
const loading = ref(false);
let loadedProjId = '';

async function load() {
  const id = S.projId;
  if (!id) {
    loadedProjId = '';
    view.value = null;
    err.value = '';
    return;
  }
  // 切换项目时清空旧项目投影，避免短暂残留上一个项目的概览与下一步按钮。
  if (id !== loadedProjId) {
    loadedProjId = id;
    view.value = null;
    err.value = '';
  }
  loading.value = true;
  try {
    const v = await api.projectOverview(id);
    if (id !== S.projId) return; // 切项目时旧请求可能晚到
    view.value = v;
    err.value = '';
  } catch (e) {
    if (id !== S.projId) return;
    err.value = e.message;
  } finally {
    loading.value = false;
  }
}

// 跟随项目与账本变更（refresh 会推进 S.tick）：不做乐观更新（宪法 I）。
watch(() => [S.projId, S.tick], load, { immediate: true });

const mode = computed(() => overviewDisplayMode(view.value, err.value));
watch(mode, (m) => emit('mode-change', m), { immediate: true });

const ns = computed(() => (view.value && view.value.nextStep) || null);
const units = computed(() => (view.value && view.value.units) || []);
const headerMeta = computed(() => overviewHeaderMeta(view.value));
const nextAction = computed(() =>
  resolveOverviewNextAction(ns.value, {
    canCreateBrd: props.canCreateBrd,
    canCreateUnit: props.canCreateUnit,
  }),
);

// 把「下一步」的 action 映射到实际动作或页面跳转；done 不跳，没有按钮。
function goNext() {
  const act = nextAction.value;
  if (act.disabled || act.kind === 'none') return;
  if (act.kind === 'emit') {
    emit(act.event);
    return;
  }
  if (act.unit) S.pbcId = act.unit;
  if (act.kind === 'view') S.view = act.view;
}

const showNext = computed(() => Boolean(ns.value && ns.value.action && ns.value.action !== 'done'));

function artCls(a) {
  return a.ready ? 't-ok' : a.st === 'draft' ? 't-warn' : 't-gray';
}
function artText(a) {
  if (a.st === 'missing') return '缺';
  return a.ready ? a.v : (a.v + ' 草稿');
}
function artTip(a) {
  return a.ready ? (a.name + ' 已就绪 ' + a.v) : a.st === 'draft' ? (a.name + ' 只有草稿 ' + a.v + '，未确认') : (a.name + ' 还没有版本');
}
</script>

<template>
  <ProjectGoals />
  <div v-if="mode === 'error'" class="card" style="border-color: var(--err)">
    <div class="small" style="color:var(--err-2)">读不到项目概览：{{ err }}</div>
  </div>

  <!-- 空项目：没有 BRD 也没有单元。由项目概览统一提供唯一「+ 新建 BRD」主入口，不伪造进度（US-002 空态）。 -->
  <div v-else-if="mode === 'empty'" class="card" style="border-style: dashed" data-testid="project-overview-empty">
    <div class="ch">
      <span v-html="icon('layout')" /><h3>项目概览</h3><span class="spacer" />
      <span class="tag t-warn" style="font-size: 9px">待起步</span>
    </div>
    <div class="small muted" style="line-height: 1.75">
      这个项目还没有 BRD，也没有交付单元。<br />
      下一步：先写一版 BRD（可先写粗稿、后续渐进补充），再拆出第一个交付单元。
    </div>
    <div class="row" style="margin-top: 10px; gap: 6px">
      <button class="btn small primary" :disabled="!canCreateBrd" data-testid="overview-create-brd" @click="emit('create-brd')">
        <span v-html="icon('plus', 11)" /> 新建 BRD
      </button>
      <span class="small muted">新建后是 0.1 的空白模板（背景 / 目标 / 范围 / 关键规则 / 验收口径）</span>
    </div>
  </div>

  <div v-else-if="mode === 'active'" class="card" data-testid="project-overview-active">
    <div class="ch">
      <span v-html="icon('layout')" /><h3>项目概览</h3><span class="spacer" />
      <span class="small muted">{{ headerMeta }}</span>
    </div>

    <!-- 唯一下一步主操作 -->
    <div v-if="showNext" class="ov-next" :style="!units.length ? { marginBottom: 0 } : undefined">
      <div class="ov-next-txt">
        <div class="ov-next-label"><span class="tag t-info">下一步</span> {{ ns.label }}</div>
        <div class="small muted">{{ ns.why }}</div>
      </div>
      <button class="btn small primary" :disabled="nextAction.disabled" data-testid="overview-next-btn" @click="goNext">
        {{ ns.label }} <span v-html="icon('chev', 11)" />
      </button>
    </div>
    <div v-else-if="ns" class="ov-next" :style="{ background: 'var(--bg-ok-soft)', ...(units.length ? {} : { marginBottom: 0 }) }">
      <div class="ov-next-txt">
        <div class="ov-next-label"><span class="tag t-ok">已交付</span> {{ ns.label }}</div>
        <div class="small muted">{{ ns.why }}</div>
      </div>
    </div>

    <!-- 每单元：五类制品状态 + 当前 Backlog 版本 + 最近执行 -->
    <div v-if="units.length" class="ov-units">
      <div v-for="u in units" :key="u.id" class="ov-unit">
        <div class="ov-unit-h">
          <span class="mono">{{ u.id }}</span>
          <span class="ov-unit-name">{{ u.name }}</span>
          <span class="spacer" style="flex: 1" />
          <span v-if="u.head" class="small muted">HEAD <span class="mono">{{ u.head }}</span></span>
          <span v-if="u.tag" class="tag t-ok" style="font-size: 9px">{{ u.tag }}</span>
          <span class="small muted">{{ u.lastRun }}</span>
        </div>
        <div class="ov-arts">
          <span
            v-for="a in u.artifacts"
            :key="a.t"
            class="tag ov-art"
            :class="artCls(a)"
            :title="artTip(a)"
            :data-art="a.t"
            :data-ready="a.ready ? '1' : '0'"
          >{{ a.name }} <span class="mono">{{ artText(a) }}</span></span>
        </div>
        <div class="small muted" style="margin-top: 4px">
          当前 Backlog：<span class="mono">{{ u.backlog || '—' }}</span>
        </div>
      </div>
    </div>
  </div>
</template>
