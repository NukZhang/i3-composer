<script setup>
// VerifyView —— 真人验收台（原型 v2.5 / v2.6）。
//
// 这一步不是看报告，是人自己上手跑一遍：照着清单操作、判过不过，
// 不过就提 bug。机器自检（四闸 / 评测台 / 知识库准确度）已经挪到
// 构建页的「质量报告」——那是构建结果的查看，不算验收。
import { computed, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import AcceptTerminal from '../components/AcceptTerminal.vue';
import MaterialRuntime from '../components/MaterialRuntime.vue';
import SpecRuntime from '../components/SpecRuntime.vue';
import { S, unitKind, currentAgent, currentUnit, toast, refresh } from '../store.js';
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

const terminal = ref(null);
const bugOpen = ref(false);
const bugTitle = ref('');
const bugSev = ref('一般');
const bugSteps = ref('');
// 刷新可以切换当前单元或验收清单，旧表单不能提交给新对象。
watch([() => S.pbcId, checkCommit], () => { bugOpen.value = false; });

// v3.2：打 tag 挪到验证页末尾。tag 是发布编排唯一认的东西——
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
// 清单是「这一版」的吗：改完代码重新提交后，旧清单不该继续算数（#70）。
// 后端 CheckBlock 用的是同一条判据，页面先说清楚，别让人点了才吃 400。
const staleAccept = computed(() => {
  const h = head.value && head.value.no;
  if (!h) return 0;
  return checks.value.filter((c) => c.st === 'pass' && c.commit !== h).length;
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
//
// 它只读 /replay，并且允许失败：老账本没有 gate.evaluated 时接口照样 200，
// 只是 gatesNote 说明「当时没记录闸门」。失败就说失败，不拿今天的闸顶上。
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
    // 不同单元可以有同名 tag，迟到的回放必须留在原来的读取里。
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
  try {
    await api.checkDecide(c.id, { st: 'pass', commit: checkCommit.value }, S.pbcId);
    toast(c.id + ' 判定：通过', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}

function openBug() {
  const c = cur.value;
  if (!c) return;
  bugTitle.value = c.n + '：' + String(c.t || '').slice(0, 12);
  bugSev.value = '一般';
  // Agent 对话有可引用的记录。PBC 由验收人填写实际操作。
  bugSteps.value = agentUnit.value ? (terminal.value?.repro || '') : '';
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
    toast('已提 bug：' + t, 'ok');
    if (j.defect) pushDefect(j.defect);
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}

function pushDefect(d) {
  // 通知后端已经落账，这里只是让右侧列表立刻有反馈；刷新后以投影为准。
  if (d) toast('bug 已进 backlog，由 X 领活修', 'ok');
}
</script>

<template>
  <PageHeader
    :title="state ? '验证 <span class=&quot;small&quot; style=&quot;color:var(--ok)&quot;>' + done + '/' + checks.length + ' 已验 · 通过 ' + passN + '</span>' : '验证'"
    sub="这一步不是看报告，是人自己上手跑一遍：照着清单操作、判过不过，不过就提 bug。机器自检在构建页的「质量报告」里。"
  >
    <button class="btn small" @click="S.view = 'build'"><span v-html="icon('check', 12)" /> 看机器自检</button>
  </PageHeader>

  <div class="unitbar">
    <span class="tag" :class="kindCls(kind)" style="font-size: 9px">{{ kindText(kind) }}</span>
    <span class="muted">{{ unit.name || '' }}<template v-if="state"> · 验收清单 {{ checks.length }} 条</template></span>
    <span v-if="checks.length && checks[0].commit" class="small muted">· 出自提交 {{ checks[0].commit }}</span>
  </div>

  <div v-if="!can('acceptAT')" class="perm-note">
    <span v-html="icon('lock', 12)" /> 工作台会话准备中。
  </div>

  <div class="row wrap" style="gap: 6px; margin-bottom: 9px; font-size: 11px">
    <span v-if="material || agentUnit || specHead || testApp" class="tag t-info" style="font-size: 9px">验收环境 test</span>
    <span class="small muted">以 {{ S.roleName || S.role }} 身份验收</span>
  </div>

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
  <section v-else-if="testApp" class="card" aria-label="test 业务应用">
    <div class="row wrap" style="gap: 8px">
      <strong>test 业务应用</strong>
      <span v-if="testApp.commit" class="small muted">提交 {{ testApp.commit }}</span>
      <a v-if="testApp.url && can('acceptAT')" class="btn small" :href="testApp.url" target="_blank" rel="noopener noreferrer">打开 test 业务页面</a>
      <span v-else class="small muted">{{ testApp.reason || '请刷新工作台后打开业务页面' }}</span>
      <button v-if="testApp.startUrl && can('acceptAT')" type="button" class="btn small" :disabled="testStarting" @click="startTestApp">
        {{ testStarting ? '正在启动…' : '启动 test 实例' }}
      </button>
    </div>
  </section>
  <div v-else-if="!agentUnit && checks.length" class="card small muted">
    当前单元未接入可操作的业务制品。请按验收清单核对实际操作和结果。
  </div>

  <div v-if="scaffold" class="card small muted">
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
      <p>在「方案 → AT」保存草稿或上传 .md 文件。每条用 AT-01 或 AC-01 等编号，并写清 Given、When、Then。重新发起交付后，回到这里逐项验收，通过后即可打 tag。</p>
      <button class="btn small" type="button" @click="openAT">打开 AT 方案</button>
    </div>
  </div>

  <template v-else>
    <div class="card" style="margin-bottom: 9px">
      <div class="ac-bar">
        <button
          v-for="(c, i) in checks"
          :key="c.id"
          class="ac-chip"
          :class="[markCls(c.st), { on: i === idx }]"
          @click="sel(i)"
        >
          <span class="m">{{ markText(c.st) }}</span>{{ c.id }} {{ c.n }}
          <span v-if="c.retestItem" class="tag t-warn">待重验</span>
        </button>
      </div>
    </div>

    <div :style="{ display: 'grid', gridTemplateColumns: agentUnit ? '1fr 234px' : '1fr', gap: '9px', alignItems: 'start' }">
      <AcceptTerminal v-if="agentUnit" ref="terminal" :unit="S.pbcId" :agent="agent" :chats="chats" />

      <div class="card" style="margin: 0">
        <div class="ch" style="padding: 8px 10px">
          <h3 style="font-size: 12px">{{ cur.id }}</h3>
          <span class="spacer" />
          <span class="tag" :class="cur.retestItem ? 't-warn' : cur.st === 'pass' ? 't-ok' : cur.st === 'fail' ? 't-err' : 't-gray'" style="font-size: 9px">{{ cur.retestItem ? '待重验' : stText(cur.st) }}</span>
        </div>
        <div style="padding: 0 10px 10px">
          <div style="font-size: 11.5px; font-weight: 600; color: var(--tx-2); margin-bottom: 7px">{{ cur.n }}</div>
          <p v-if="cur.retestItem" class="small">修复项 {{ cur.retestItem }} 已完成机器交付。请按本条验收口径重新判定。</p>
          <p v-if="repairing" class="small muted">修复正在执行，机器交付完成后即可重验。</p>
          <div class="tree-box" style="margin: 0; font-size: 10.5px">
            <div class="tree-line"><span class="k" style="width: 34px">Given</span><span class="v">{{ cur.g }}</span></div>
            <div class="tree-line"><span class="k" style="width: 34px">When</span><span class="v">{{ cur.w }}</span></div>
            <div class="tree-line"><span class="k" style="width: 34px">Then</span><span class="v">{{ cur.t }}</span></div>
          </div>
          <div class="row" style="gap: 5px; margin-top: 9px">
            <button class="btn small primary" style="flex: 1" :disabled="!can('acceptAT') || repairing" @click="pass">
              <span v-html="icon('check', 11)" /> 通过
            </button>
            <button class="btn small" style="flex: 1; color: var(--err)" :disabled="!can('acceptAT')" @click="openBug">
              <span v-html="icon('alert', 11)" /> 不提过
            </button>
          </div>
          <div v-if="!agentUnit" class="small muted" style="margin-top: 7px; line-height: 1.6">
            不通过时请填写实际操作、结果及相关编号。
          </div>

          <div v-if="bugOpen" style="margin-top: 9px; padding-top: 9px; border-top: 1px dashed var(--line-i)">
            <div class="small muted" style="margin-bottom: 4px">bug 标题</div>
            <input v-model="bugTitle" class="bug-title" style="font-size: 11px; margin-bottom: 6px; width: 100%" />
            <div class="small muted" style="margin-bottom: 4px">严重级</div>
            <select v-model="bugSev" class="bug-sev" style="font-size: 11px; margin-bottom: 8px; width: 100%">
              <option>阻塞</option><option>严重</option><option>一般</option><option>建议</option>
            </select>
            <div class="small muted" style="margin-bottom: 4px">{{ agentUnit ? '复现步骤（自动带入对话）' : '复现步骤' }}</div>
            <textarea v-model="bugSteps" class="bug-steps" style="font-size: 10.5px; height: 56px; width: 100%; margin-bottom: 8px" />
            <div class="row" style="gap: 5px">
              <button class="btn small primary" style="flex: 1" @click="submitBug">提交</button>
              <button class="btn small" @click="bugOpen = false">取消</button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <div class="card">
      <div class="ch"><span v-html="icon('alert')" /><h3>本轮提的 bug</h3><span class="spacer" />
        <span class="small muted">{{ defects.length }} 条 · 会进 backlog 由 X 修</span>
      </div>
      <div v-if="!defects.length" class="small muted">暂无缺陷。</div>
      <div
        v-for="d in defects"
        :key="d.id"
        class="row"
        style="padding: 6px 0; border-bottom: 1px solid var(--line-e); gap: 8px; align-items: flex-start"
      >
        <span class="mono small" style="color: var(--err)">{{ d.id }}</span>
        <span class="small" style="flex: 1">{{ d.t }}</span>
        <span class="small muted mono">{{ d.ac }}</span>
        <span class="tag" :class="d.sev === '阻塞' ? 't-err' : d.sev === '严重' ? 't-warn' : 't-gray'" style="font-size: 9px">{{ d.sev }}</span>
        <button v-if="d.repairItem" class="btn small" @click="openRepair(d.repairItem)">修复项 {{ d.repairItem }}</button>
      </div>
      <div class="small muted" style="margin-top: 8px">
        {{ kind === 'agent' ? '缺陷进入 backlog。修复后可以重新判定这条验收。' : '缺陷进入 backlog。修复并创建新提交后，BA 按新提交的清单重新验收。' }}
      </div>
    </div>


  </template>

    <!-- v3.2：打 tag 是验证页的收口。打完进「发布编排」池，上环境在那边定。 -->
    <div class="card">
      <div class="ch">
        <span v-html="icon('tag')" /><h3>交付物</h3>
        <span class="spacer" />
        <span class="small muted">{{ head ? ('HEAD ' + head.no + (head.digest ? ' · ' + head.digest.slice(0, 21) + '…' : '')) : '—' }}</span>
      </div>
      <div v-if="unitTag" class="row" style="gap: 8px; align-items: center">
        <span class="tag t-ok" style="font-size: 9px">{{ unitTag }} 已交付</span>
        <span class="small muted">已进「发布编排」池；上哪个环境、和谁一起上，在项目级定。</span>
        <span class="spacer" style="flex: 1" />
        <button class="btn small" @click="S.view = 'orch'"><span v-html="icon('layers', 11)" /> 去发布编排</button>
      </div>
      <template v-else>
        <div class="row" style="gap: 8px; align-items: center">
          <span v-if="tagReason" class="tag t-warn" style="font-size: 9px">{{ tagReason }}</span>
          <span v-else class="tag t-ok" style="font-size: 9px">验收全过，可以打 tag</span>
          <span class="spacer" style="flex: 1" />
          <button class="btn small primary" :disabled="!canTag || !can('tag')" @click="doTag">
            <span v-html="icon('tag', 11)" /> 打 tag 固化交付物
          </button>
        </div>
        <div class="small muted" style="margin-top: 6px">tag 是发布编排唯一认的东西：没有 tag 的单元不会进批次。</div>
      </template>

      <!-- 回放：打在 tag.created 那一刻的账本上。读的是当时落账的闸，
           不是按今天的账本重算一遍——那算的是现在，不是当时。 -->
      <div v-if="unitTag && replay" class="replay-box">
        <div class="row" style="align-items: center; gap: 8px">
          <span class="tag t-info" style="font-size: 9px">回放 {{ replay.tag }}</span>
          <span class="small muted">取自 seq {{ replay.seq }} · {{ replay.at }} · 证据 {{ replay.facts.length }} 条</span>
          <span class="spacer" style="flex: 1" />
          <button class="btn small" @click="replayOpen = !replayOpen">
            {{ replayOpen ? '收起依据' : '看依据' }}
          </button>
        </div>
        <div class="small muted" style="margin-top: 5px">
          这一刻 HEAD 是 {{ replay.commit }}，{{ replay.test?.scope === 'scaffold' ? '脚手架检查' : '测试' }} {{ replay.test ? (replay.test.pass + '/' + replay.test.total) : '没有记录' }}；
          验收 {{ replay.checks.length ? (replay.checks.filter((c) => c.st === 'pass').length + '/' + replay.checks.length + ' 通过') : '无清单' }}。
        </div>
        <div v-if="replay.gatesNote" class="small" style="margin-top: 6px; color: var(--warn)">{{ replay.gatesNote }}</div>
        <div v-else class="replay-gates">
          <span v-for="g in replay.gates" :key="g.key" class="tag" :class="g.ok && !g.unknown ? 't-ok' : g.unknown ? 't-gray' : 't-err'" style="font-size: 9px">
            {{ g.label }} · {{ gateText(g) }}
          </span>
        </div>
        <div v-if="replayOpen" class="replay-facts">
          <div v-for="f in replay.facts" :key="f.seq" class="replay-fact">
            <span class="mono small muted">#{{ f.seq }}</span>
            <span class="tag t-gray" style="font-size: 9px">{{ f.type }}</span>
            <span class="small muted">{{ f.actor }} · {{ f.at }}</span>
          </div>
        </div>
      </div>
    </div>
</template>
