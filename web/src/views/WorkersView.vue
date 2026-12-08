<script setup>
// Agent 工厂（v3.1）：把「生产 Agent 的人」和「被交付的 Agent」分开。
//
//   平台员工：写代码 / 跑测试 / 画原型 / 部署 / 续写 BRD 的执行者，固定 5 名，
//             不对外交付、没有评测集、不单独打 tag——升级它就是升级平台。
//   交付的 Agent：客户拿到手的那一屏工具，随交付单元走四阶段、有评测集、
//             能进发布批次——升级它就是一次交付。
import { computed, onMounted, ref } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import { S, refresh, toast } from '../store.js';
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

// ── ISS-16 经验规则 ────────────────────────────────────────────────
// 四类规则按固定顺序分组（口径 / 环境约束 / 操作约束 / 反例），与后端
// domain.RuleCategories 一致。页面只读投影：生效规则带版本与出处 dispatch，
// 候选（草稿）单独一组——候选不是规则，不能混进「生效」里。
//
// 写操作只有「提案 / 回滚」两个按钮走 API；生效（activate）需要一条已批准的 L2 拍板，
// 页面不提供一键生效：那会把「人审」降级成一个按钮。经验卡负责让人看见
// 「哪些候选在等拍板、当前生效的是哪版、最近一轮用了哪版」。
const RULE_GROUPS = [
  ['caliber', '口径'],
  ['environment', '环境约束'],
  ['operation', '操作约束'],
  ['counterexample', '反例'],
];
const rules = ref([]);
const rulesError = ref('');
const rulesLoading = ref(false);
const ruleDraft = ref({ id: '', category: 'caliber', text: '', dispatchId: '' });
const ruleSubmitting = ref(false);

const effectiveRules = computed(() => rules.value.filter((r) => r.effective));
const candidateRules = computed(() => rules.value.filter((r) => !r.effective));
// 生效版本记录在 versions 里；经验卡只展示「批准人」这类摘要，正文用规则本身的 text。
function effectiveVersionOf(rule) {
  return (rule.versions || []).find((v) => v.version === rule.effectiveVersion) || null;
}
function rulesOf(list, category) {
  return list.filter((r) => r.category === category);
}
const appliedStamp = ref(null);

async function loadRules() {
  if (!S.projId) {
    rules.value = [];
    appliedStamp.value = null;
    return;
  }
  rulesLoading.value = true;
  rulesError.value = '';
  try {
    const out = await api.rules(S.projId);
    rules.value = out.rules || [];
    appliedStamp.value = out.applied || null;
  } catch (e) {
    // 读不到就如实说「读不到」，不拿上一份投影假装是现在。
    rulesError.value = e.message;
  } finally {
    rulesLoading.value = false;
  }
}

async function proposeRule() {
  const draft = ruleDraft.value;
  if (!S.projId || ruleSubmitting.value) return;
  if (!draft.id.trim() || !draft.text.trim() || !draft.dispatchId.trim()) {
    rulesError.value = '规则标识、正文与出处 dispatch 都不能为空';
    return;
  }
  ruleSubmitting.value = true;
  rulesError.value = '';
  try {
    await api.proposeRule(S.projId, {
      id: draft.id.trim(),
      category: draft.category,
      text: draft.text.trim(),
      dispatchId: draft.dispatchId.trim(),
    });
    ruleDraft.value = { id: '', category: draft.category, text: '', dispatchId: '' };
    toast('规则候选已提交，等待人审拍板');
    await loadRules();
  } catch (e) {
    rulesError.value = e.message;
  } finally {
    ruleSubmitting.value = false;
  }
}

async function rollbackRule(rule) {
  if (!S.projId || ruleSubmitting.value) return;
  const reason = window.prompt('回滚理由（会进账本，事后可复核）', '');
  if (reason === null) return;
  ruleSubmitting.value = true;
  rulesError.value = '';
  try {
    const out = await api.rollbackRule(S.projId, rule.id, { reason });
    toast(out.effectiveVersion ? '已回滚到 v' + out.effectiveVersion : '已回滚，规则回到草稿态');
    await loadRules();
    await refresh();
  } catch (e) {
    rulesError.value = e.message;
  } finally {
    ruleSubmitting.value = false;
  }
}

onMounted(loadRules);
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
      <span class="small muted">选择员工派发任务</span>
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

  <!-- ISS-16 经验规则：按四类分组显示生效规则，带出处与版本。
       候选（草稿）单独一组，必须人审拍板后才会进「生效」——页面不提供一键生效。 -->
  <div class="card" data-rules-card>
    <div class="ch">
      <span v-html="icon('list')" /><h3>经验规则</h3>
      <span class="spacer" />
      <span class="small muted">
        <template v-if="rulesLoading">正在读取规则…</template>
        <template v-else-if="appliedStamp">最近一轮 prompt 用了 {{ appliedStamp.stamp.rules.length }} 版规则</template>
        <template v-else>规则按项目生效，人审后写入账本</template>
      </span>
    </div>
    <p v-if="rulesError" role="alert" class="small">{{ rulesError }}</p>
    <div v-if="!S.projId" class="small muted">先选择一个项目，再看它的经验规则。</div>
    <template v-else>
      <div v-for="[key, label] in RULE_GROUPS" :key="key" class="col" style="gap: 6px; margin-bottom: 10px">
        <div class="small muted">{{ label }}</div>
        <div v-if="!rulesOf(effectiveRules, key).length" class="small" style="color: var(--tx-12)">暂无生效规则</div>
        <div
          v-for="r in rulesOf(effectiveRules, key)"
          :key="r.id"
          class="trow"
          :data-rule="r.id"
          style="cursor: default; align-items: flex-start; gap: 8px"
        >
          <span class="tag t-ok" style="font-size: 9px">v{{ r.effectiveVersion }}</span>
          <div style="min-width: 0; flex: 1">
            <div class="small" style="color: var(--tx-2)">{{ r.text }}</div>
            <div class="small muted" style="margin-top: 2px">
              出处 <span class="mono">{{ r.dispatchId }}</span>
              <template v-if="effectiveVersionOf(r)?.activatedBy"> · 批准人 {{ effectiveVersionOf(r).activatedBy }}</template>
            </div>
          </div>
          <button class="btn tiny" :disabled="ruleSubmitting" @click="rollbackRule(r)">回滚</button>
        </div>
      </div>

      <div v-if="candidateRules.length" class="col" style="gap: 6px; margin-bottom: 10px">
        <div class="small muted">待拍板的候选（不是规则）</div>
        <div v-for="r in candidateRules" :key="r.id" class="trow" data-rule-candidate style="cursor: default; align-items: flex-start; gap: 8px">
          <span class="tag t-gray" style="font-size: 9px">{{ r.versions.length }} 版</span>
          <div style="min-width: 0; flex: 1">
            <div class="small" style="color: var(--tx-2)">{{ r.text }}</div>
            <div class="small muted" style="margin-top: 2px">
              出处 <span class="mono">{{ r.dispatchId }}</span> · 生效需 L2 拍板
            </div>
          </div>
        </div>
      </div>

      <form class="col" style="gap: 8px; margin-top: 4px" @submit.prevent="proposeRule">
        <div class="small muted">提出规则候选（必须带出处 dispatch；人审后才生效）</div>
        <div class="row wrap" style="gap: 8px">
          <input v-model="ruleDraft.id" class="small" style="flex: 1; min-width: 120px" placeholder="规则标识" :disabled="ruleSubmitting" />
          <select v-model="ruleDraft.category" class="small" :disabled="ruleSubmitting">
            <option v-for="[key, label] in RULE_GROUPS" :key="key" :value="key">{{ label }}</option>
          </select>
          <input v-model="ruleDraft.dispatchId" class="small" style="flex: 1; min-width: 140px" placeholder="出处 dispatch" :disabled="ruleSubmitting" />
        </div>
        <textarea v-model="ruleDraft.text" class="md-edit" rows="3" style="min-height: 0; width: 100%" placeholder="规则正文（一句话说清什么算对）" :disabled="ruleSubmitting" />
        <div>
          <button class="btn small primary" type="submit" :disabled="ruleSubmitting">提交候选</button>
        </div>
      </form>
    </template>
  </div>
</template>
