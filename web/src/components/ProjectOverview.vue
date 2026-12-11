<script setup>
import { computed, ref, watch } from 'vue';
import { S } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import ProjectGoals from './ProjectGoals.vue';

// 项目概览（US-002 / #140）：重新进入项目时，一眼看清「制品齐不齐、执行到哪、下一步做什么」。
//
// 数据只来自 GET /api/projects/{id}/overview（只读投影），不在这里另算判断——
// 「下一步」由服务端按固定优先级给出，前端只负责把它渲染成一个主按钮并跳转到对应页面。
const view = ref(null);
const err = ref('');
const loading = ref(false);

async function load() {
  const id = S.projId;
  if (!id) {
    view.value = null;
    err.value = '';
    return;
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

const ns = computed(() => (view.value && view.value.nextStep) || null);
const units = computed(() => (view.value && view.value.units) || []);
const brd = computed(() => (view.value && view.value.brd) || null);

// 把「下一步」的 action 映射到页面跳转；done 不跳，没有按钮。
function goNext() {
  const a = ns.value && ns.value.action;
  const unit = ns.value && ns.value.unit;
  if (a === 'create_brd' || a === 'confirm_brd') { S.view = 'brd'; return; }
  // 单元先切到该单元，再进对应阶段页。
  if (unit) S.pbcId = unit;
  if (a === 'create_unit') { S.view = 'projects'; return; }
  if (a === 'fill_artifacts') { S.view = 'plan'; return; }
  if (a === 'start_delivery') { S.view = 'plan'; return; }
  if (a === 'tag') { S.view = 'build'; return; }
  if (a === 'release') { S.view = 'orch'; return; }
}

const showNext = computed(() => ns.value && ns.value.action !== 'done');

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
  <div v-if="err" class="card" style="border-color: var(--err)">
    <div class="small" style="color:var(--err-2)">读不到项目概览：{{ err }}</div>
  </div>

  <!-- 空项目：没有 BRD。给入口，不空白、不报错、不伪造进度（US-002 空态）。 -->
  <div v-else-if="view && !brd && !units.length" class="card" style="border-style: dashed">
    <div class="ch">
      <span v-html="icon('layout')" /><h3>项目概览</h3><span class="spacer" />
      <span class="tag t-warn" style="font-size: 9px">待起步</span>
    </div>
    <div class="small muted" style="line-height: 1.75">
      这个项目还没有 BRD，也没有交付单元。<br />
      下一步：先写一版 BRD，拆出第一个交付单元。
    </div>
    <div class="row" style="margin-top: 10px; gap: 6px">
      <button class="btn small primary" @click="S.view = 'brd'">
        <span v-html="icon('plus', 11)" /> 新建 BRD
      </button>
      <span class="small muted">BRD 是这个项目唯一的入口；写完再拆单元</span>
    </div>
  </div>

  <div v-else-if="view" class="card">
    <div class="ch">
      <span v-html="icon('layout')" /><h3>项目概览</h3><span class="spacer" />
      <span class="small muted">
        {{ view.counts.units }} 个单元 · 制品就绪 {{ view.counts.ready }}/{{ view.counts.units * view.counts.artifacts }}
      </span>
    </div>

    <!-- 唯一下一步主操作 -->
    <div v-if="showNext" class="ov-next">
      <div class="ov-next-txt">
        <div class="ov-next-label"><span class="tag t-info">下一步</span> {{ ns.label }}</div>
        <div class="small muted">{{ ns.why }}</div>
      </div>
      <button class="btn small primary" @click="goNext">
        {{ ns.label }} <span v-html="icon('chev', 11)" />
      </button>
    </div>
    <div v-else class="ov-next" style="background: var(--bg-ok-soft)">
      <div class="ov-next-txt">
        <div class="ov-next-label"><span class="tag t-ok">已交付</span> {{ ns.label }}</div>
        <div class="small muted">{{ ns.why }}</div>
      </div>
    </div>

    <!-- 每单元：五类制品状态 + 当前 Backlog 版本 + 最近执行 -->
    <div class="ov-units">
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
