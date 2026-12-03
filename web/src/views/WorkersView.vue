<script setup>
// Agent 工厂（v3.1）：把「生产 Agent 的人」和「被交付的 Agent」分开。
//
//   平台员工：写代码 / 跑测试 / 画原型 / 部署 / 续写 BRD 的执行者，固定 5 名，
//             不对外交付、没有评测集、不单独打 tag——升级它就是升级平台。
//   交付的 Agent：客户拿到手的那一屏工具，随交付单元走四阶段、有评测集、
//             能进发布批次——升级它就是一次交付。
import { computed, ref } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import { S, refresh } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';

const products = computed(() => S.agents.filter((a) => a.product));
const workers = computed(() => S.agents.filter((a) => !a.product));
const STAGES = ['方案', '原型', '构建', '验证'];
const jobs = {
  'x-fe': '代码与测试草稿',
  'x-qa': 'BDD 用例与验收报告',
  'x-ui': '页面与交互原型草稿',
  'x-ops': '构建与部署诊断报告',
  'x-ba': 'BRD 续写与工作项草稿',
};
const selectedId = ref('');
const selected = computed(() => workers.value.find((a) => a.id === selectedId.value));
const task = ref('');
const unit = ref('');
const submitting = ref(false);
const result = ref(null);
const error = ref('');
const availableUnits = computed(() => S.units.filter((u) => u.proj === S.projId));

function choose(a) {
  selectedId.value = a.id;
  task.value = '';
  unit.value = '';
  result.value = null;
  error.value = '';
}

async function run() {
  const a = selected.value;
  if (!a?.worker?.canRun || !a.worker.model || a.worker.running || submitting.value || !task.value.trim()) return;
  submitting.value = true;
  result.value = null;
  error.value = '';
  try {
    result.value = await api.runWorker(a.id, { task: task.value, unit: unit.value });
  } catch (e) {
    error.value = e.message;
  } finally {
    submitting.value = false;
    await refresh();
  }
}

function openAgent(id) {
  S.agentId = id;
  S.agTab = '0';
  S.view = 'agent';
}
function unitOf(a) {
  return S.units.find((u) => u.agentId === a.id) || null;
}
function delivered(a) {
  const u = unitOf(a);
  return !!(u && u.headTag) || !!a.published;
}
const ev = computed(() => products.value.reduce((n, x) => n + (x.eval ? x.eval[0] : 0), 0));
const en = computed(() => products.value.reduce((n, x) => n + (x.eval ? x.eval[1] : 0), 0));
const rate = computed(() => (en.value ? Math.round((ev.value / en.value) * 100) + '%' : '—'));
const deliveredCount = computed(() => products.value.filter(delivered).length);
</script>

<template>
  <PageHeader
    title="Agent 工厂"
    sub="员工是平台自带的执行者；被交付、被评测、被版本化的是他们生产出来的 Agent。两者不混在一个花名册里。"
  />

  <div class="row wrap" style="gap: 7px; margin-bottom: 11px">
    <div
      v-for="x in [
        ['平台员工', workers.length + ' 名', 'var(--tx-7)'],
        ['交付的 Agent', products.length + ' 个', 'var(--purple)'],
        ['在产', products.filter((a) => !delivered(a)).length + ' 个', 'var(--warn)'],
        ['已交付', deliveredCount + ' 个', 'var(--ok)'],
        ['评测通过率', rate, 'var(--info)'],
      ]"
      :key="x[0]"
      class="card tight"
      style="flex: 1; min-width: 130px; margin: 0; background: var(--bg-panel)"
    >
      <div class="small muted">{{ x[0] }}</div>
      <div :style="'font-size:17px;font-weight:650;color:' + x[2]">{{ x[1] }}</div>
    </div>
  </div>

  <!-- 交付的 Agent：产物，可点开看四阶段与版本 -->
  <div class="card">
    <div class="ch">
      <span v-html="icon('robot')" /><h3>交付的 Agent</h3>
      <span class="spacer" />
      <span class="small muted">点开看四阶段 + 版本</span>
    </div>
    <div v-if="!products.length" class="small muted">这个演示项目里还没有交付的 Agent。</div>
    <div v-for="a in products" :key="a.id" class="agent-row" @click="openAgent(a.id)">
      <div style="min-width: 0; flex: 1">
        <div class="row" style="gap: 7px">
          <span style="font-size: 13px; font-weight: 600; color: var(--tx-1)">{{ a.n }}</span>
          <span class="tag t-purple" style="font-size: 9px">产物</span>
          <span class="mono small" style="color: var(--info)">v{{ a.ver }}</span>
          <span v-if="delivered(a)" class="tag t-ok" style="font-size: 9px">已交付</span>
        </div>
        <div class="small muted" style="margin-top: 3px">
          所属单元 {{ unitOf(a) ? unitOf(a).name : '—' }} · {{ (a.tools || []).length }} 个工具 · {{ a.model }}
        </div>
      </div>
      <div class="hide-sm" style="display: inline-flex; gap: 8px; align-items: center">
        <span
          v-for="(s, i) in (a.st || []).slice(0, 4)"
          :key="i"
          style="display: inline-flex; align-items: center; gap: 3px; font-size: 9.5px"
          :style="{ color: s === 'todo' ? 'var(--tx-12)' : 'var(--tx-6)' }"
        >
          <span :style="'width:6px;height:6px;border-radius:50%;background:' + (s === 'done' ? 'var(--ok)' : s === 'doing' ? 'var(--warn)' : 'var(--line-i)')" />{{ STAGES[i] }}
        </span>
      </div>
      <div style="text-align: right; min-width: 88px">
        <div class="small" :style="{ color: a.eval[0] === a.eval[1] ? 'var(--ok)' : 'var(--warn)' }">{{ a.eval[0] }}/{{ a.eval[1] }} 评测</div>
        <div class="small muted">{{ a.cost }}</div>
      </div>
      <span class="small" style="color: var(--tx-10)" v-html="icon('chev', 13)" />
    </div>
  </div>

  <div class="card">
    <div class="ch">
      <span v-html="icon('users')" /><h3>平台员工</h3>
      <span class="spacer" />
      <span class="small muted">按当前角色权限派发任务</span>
    </div>
    <div v-for="a in workers" :key="a.id" class="row wrap" :data-worker="a.id" style="padding: 8px 0; border-bottom: 1px solid var(--line-e); gap: 9px">
      <span style="font-size: 12.5px; font-weight: 600; color: var(--tx-2); min-width: 120px">{{ a.n }}</span>
      <span class="small muted" style="flex: 1">{{ jobs[a.id] || a.spe }}</span>
      <span v-if="a.worker?.model" class="small muted">{{ a.worker.model }}</span>
      <span class="tag" :class="a.worker?.running ? 't-warn' : 't-gray'">{{ a.worker?.running ? '执行中' : a.worker?.model ? '空闲' : '模型未接入' }}</span>
      <button class="btn small" :disabled="submitting || !a.worker?.model || !a.worker?.canRun || a.worker.running" @click="choose(a)">派发任务</button>
    </div>
  </div>

  <div v-if="selected" class="card">
    <div class="ch"><h3>{{ selected.n }} · {{ jobs[selected.id] }}</h3></div>
    <form class="col" style="gap: 9px" @submit.prevent="run">
      <label for="worker-task" class="small muted">任务内容将发送至火山方舟</label>
      <textarea id="worker-task" v-model="task" class="md-edit" rows="5" style="min-height: 0; width: 100%" :disabled="submitting" placeholder="填写任务目标、已有材料和交付要求" required />
      <label v-if="['x-qa', 'x-ops'].includes(selected.id)" class="row small" style="gap: 8px">
        附上单元账本证据
        <select v-model="unit" :disabled="submitting">
          <option value="">不附加</option>
          <option v-for="u in availableUnits" :key="u.id" :value="u.id">{{ u.name }}</option>
        </select>
      </label>
      <div>
        <button class="btn small primary" :disabled="!selected.worker?.canRun || submitting || selected.worker?.running || !task.trim()">{{ submitting ? '正在生成…' : '执行任务' }}</button>
      </div>
    </form>
    <p v-if="error" role="alert">{{ error }}</p>
    <div v-if="result" style="margin-top: 12px" aria-live="polite">
      <div class="small muted">{{ result.model }} · {{ result.ms }} ms · {{ result.tokens ?? '—' }} tokens</div>
      <div class="small muted">请求编号 {{ result.requestId }}</div>
      <pre style="white-space: pre-wrap; overflow-wrap: anywhere; margin-bottom: 0">{{ result.text }}</pre>
    </div>
  </div>
</template>
