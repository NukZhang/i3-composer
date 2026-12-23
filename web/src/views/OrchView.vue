<script setup>
// OrchView —— 项目级「发布编排」（原型 v2.8–v3.2）。
//
// 单元只做到「可以交付」：四阶段走完、打 tag 进池。上哪个环境、和谁一起上，
// 在这里定。三条硬规则写在页面上，也写在账本里：
//   1. 勾选的最小单位是「一次 tag」，不是「服务」或「Agent」；
//   2. 批次锁住勾选那批的 tag 与 digest，生成后不可改；
//   3. 回滚只能整批——只回一半会留下说不清的组合。
import { computed, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import ProjectGoals from '../components/ProjectGoals.vue';
import EnvDataBoundaryNotice from '../components/EnvDataBoundaryNotice.vue';
import { S, currentProject, toast, refresh } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { releaseHint } from '../blueprint.js';
import { canaryBatchLabel, canaryBatchLines, canaryPlanFromPercents, canarySummary, canaryTargetBlocked } from '../canary.js';
import { batchLiveDisplay, batchStatusDisplay, envHealthDisplay, envStatusDisplay } from '../releaseDisplay.js';
import { advanceProdGateState, prodReleaseGateState } from '../opsPortal.js';

const data = ref(null);
const sel = ref({});
const env = ref('SIT');
const mode = ref('full');
const filter = ref('all');
const preview = ref(false);
const busy = ref(false);
const sitEntryErrors = ref({});
const openingEntries = new Set();
const can = (a) => (S.acts || []).includes(a);
// 兼容旧编排接口把空单元集合返回为 null。
const units = computed(() => data.value?.units ?? []);

// 各环境在跑什么（Gitee #IL2RJ0）：单独一个只读投影，不跟编排那份一起动。
// 它按环境汇总批次锁定的 tag / digest 与执行侧的存活结论；缺证据就是 unknown（「判不了」）。
const envData = ref(null);
const envErr = ref('');
// 晋级进行中：按批次号记，避免同一行重复点。
const advancing = ref('');

async function loadEnvs() {
  if (!S.projId) return;
  try {
    const cur = S.projId;
    const j = await api.releaseEnvs(cur);
    if (cur !== S.projId) return; // 切项目时旧请求可能晚到
    envData.value = j;
    envErr.value = '';
  } catch (e) {
    if (S.projId) envErr.value = e.message;
    envData.value = null;
  }
}

function healthView(row) {
  return envHealthDisplay(row);
}
function targetText(t) {
  return ({ gitlab: 'GitLab', ssh: '远端 SSH', local: '本机进程' })[t] || '无目标';
}
function envStatusText(row) {
  return envStatusDisplay(row);
}
function shortDigest(d) {
  return d ? d.slice(0, 12) : '—';
}
// 批次行上的「晋级到 X」：只给 active 的批次，且目标必须比它高。
// 进不去的批次说明原因——不是目标环境 / 不是 active / 已是最高的那一档。
const topEnv = computed(() => (data.value?.envs || [])[data.value?.envs?.length - 1] || '');
function advanceTo(b) {
  const order = data.value?.envs || [];
  const at = order.indexOf(b.env);
  return at >= 0 && at + 1 < order.length ? order[at + 1] : '';
}
function advanceBlocked(b) {
  if (b.status !== 'active') return '只有已发布的批次能晋级';
  if (!advanceTo(b)) return '已经是最高一档环境，没有更上级可晋级';
  return '';
}

async function doAdvance(b, to) {
  if (!to || advancing.value) return;
  if (!window.confirm(`把批次 ${b.id}（${b.env}）整批晋级到 ${to}？新批次锁定的还是这一批的 tag 与 digest。`)) return;
  advancing.value = b.id;
  try {
    const nb = await api.advance(S.projId, { from: b.id, to, note: '从 ' + b.env + ' 晋级' });
    toast('批次 ' + nb.id + ' 已晋级到 ' + nb.env + ' · 来源 ' + (nb.sourceBatch || b.id), 'ok');
    await load();
    refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    advancing.value = '';
  }
}

function kindText(k) {
  return k === 'agent' ? 'Agent' : 'PBC';
}
function kindCls(k) {
  return k === 'agent' ? 't-purple' : 't-info';
}

async function load() {
  if (!S.projId) return;
  try {
    data.value = await api.orch(S.projId);
    const o = {};
    for (const u of units.value) o[u.id] = true; // 默认全选
    sel.value = o;
    blueprint.value = data.value.blueprint || null;
    if (data.value.envs && data.value.envs.length && !data.value.envs.includes(env.value)) env.value = data.value.envs[0];
  } catch (e) {
    toast('拉取编排失败：' + e.message, 'err');
    data.value = null;
  }
  await loadEnvs();
}
watch(
  () => [S.projId, S.view, S.tick, S.role],
  () => {
    if (S.view === 'orch') load();
  },
  { immediate: true },
);
const filtered = computed(() =>
  filter.value === 'all' ? units.value : units.value.filter((u) => u.kind === filter.value),
);
const counts = computed(() => ({
  all: units.value.length,
  pbc: units.value.filter((u) => u.kind === 'pbc').length,
  agent: units.value.filter((u) => u.kind === 'agent').length,
}));
const selected = computed(() => units.value.filter((u) => sel.value[u.id]));
const selectedReady = computed(() => selected.value.filter((u) => u.ready).length);
const blocked = computed(() => selected.value.filter((u) => !u.ready));
const unselected = computed(() => units.value.filter((u) => !sel.value[u.id]));
const gitLabSelection = computed(() => env.value === 'SIT' && selected.value.some((u) => u.sitBackend === 'gitlab' || u.sitBackend === 'ssh'));
const selectedRemoteProvider = computed(() => {
  if (env.value !== 'SIT') return '';
  if (selected.value.some((u) => u.sitBackend === 'ssh')) return 'ssh';
  if (selected.value.some((u) => u.sitBackend === 'gitlab')) return 'gitlab';
  return '';
});
const remoteMixed = computed(() => gitLabSelection.value && selected.value.length > 1);

// ---------- 分批放量（Gitee #IL2RJ2）----------
//
// 灰度现在是真的分批：每一批独立起进程、各自过健康门禁。页面只负责收集参数，
// 切成「每批放哪些单元」与接口用同一套规则（canary.js），不在这里另算一份。
const canaryPercents = ref([50, 100]);
const canaryInterval = ref(0);
const canaryOnFailure = ref('stop');
// 分批只在本机进程部署上成立：远端目标（GitLab SIT / SSH）明确禁用并说明原因，
// 与后端 canaryRejectReason 同一句理由。
const canaryBlockedReason = computed(() => canaryTargetBlocked(env.value, selectedRemoteProvider.value));
const canaryTargetDisabled = computed(() => !!canaryBlockedReason.value);
const canaryPlan = computed(() => canaryPlanFromPercents(canaryPercents.value, selected.value.map((u) => u.id)));
const canaryUnitName = (id) => (units.value.find((u) => u.id === id) || {}).name || id;
const canaryPreview = computed(() => canaryPlan.value.batches.map((b) => ({
  ...b,
  names: b.units.map(canaryUnitName),
  label: canaryBatchLabel(b.units.map(canaryUnitName)),
})));
const canaryError = computed(() => {
  if (mode.value !== 'gray') return '';
  if (canaryTargetDisabled.value) return canaryBlockedReason.value;
  return canaryPlan.value.error;
});
// 选中灰度但目标不支持时退回全量：不允许「选了分批、发出去是全量」这种静默降级。
watch([canaryTargetDisabled, env], () => {
  if (canaryTargetDisabled.value && mode.value === 'gray') mode.value = 'full';
});

const canRelease = computed(() => selected.value.length > 0 && blocked.value.length === 0 && !remoteMixed.value);
// 生产发布高风险单独授权（Gitee #IL2RJ6）：结论由服务端 GET /api/projects/{id}/orch 下发，
// 未授权时禁用发布与晋级到生产的按钮并写明原因，不让用户在本地猜测。
const prodGate = computed(() => prodReleaseGateState(env.value, data.value?.prodReleaseAuth));
function advanceProdGate(b) {
  return advanceProdGateState(advanceTo(b), data.value?.prodReleaseAuth);
}

// 蓝图给的发布顺序与阻断结论（#IL2RJ5）。判定在服务端（domain 纯函数），
// 这里只换一句话展示：有环或依赖的单元没上线就阻止这一批；缺证据只写「判不了」，不拦。
//
// 勾选一变就按当前勾选重算一次，不重读整页编排（那个读接口会现场探批次进程，很贵）。
const hint = computed(() => releaseHint(blueprint.value));
const blueprintBlocked = computed(() => !!(hint.value && hint.value.tone === 'err'));
const blueprint = ref(null);
let hintRead = null;
async function loadBlueprintHint(ids) {
  if (!S.projId) {
    blueprint.value = null;
    return;
  }
  hintRead?.abort();
  const read = new AbortController();
  hintRead = read;
  try {
    const j = await api.blueprintRelease(S.projId, ids, read.signal);
    if (hintRead !== read) return;
    blueprint.value = j.blueprint || null;
  } catch {
    // 蓝图结论读不到不在这里挡发布：服务端发批时会用同一逻辑再判一次，
    // 页面少一句提示比编一句结论好。
    if (hintRead === read) blueprint.value = null;
  } finally {
    if (hintRead === read) hintRead = null;
  }
}
watch(
  () => [S.projId, S.tick, selected.value.map((u) => u.id).join(',')],
  () => {
    if (S.view !== 'orch') return;
    const ids = selected.value.map((u) => u.id);
    if (!ids.length) {
      blueprint.value = null;
      return;
    }
    loadBlueprintHint(ids);
  },
  { immediate: true },
);

// 批次状态（#IL3GBO B14）：账本历史 active 保持不可变，但按 currentForEnv 明确区分
// 「当前生效」与「历史上线（已被后续批次替代）」，不把旧批次继续画成绿色。
function batchStatus(b) {
  return batchStatusDisplay(b);
}
function batchLive(b) {
  return batchLiveDisplay(b, liveOf(b));
}
// 只有 active 且没回滚的批次还能「整批回滚」；失败批次已收过进程，不需要再回滚。
function canRollback(b) {
  if (!b.remote) return b.status === 'active' || b.status === 'failed';
  if (b.remote.provider === 'ssh') return b.status === 'active';
  return b.status === 'active' && data.value.batches.some((prior) => prior.status === 'superseded' &&
    prior.remote && prior.units[0]?.id === b.units[0]?.id);
}
// 分批放量（Gitee #IL2RJ2）：放量比例与逐批状态全部由服务端从进度事实算出，页面只换一句话。
// 早年的 gray 批次没有 canaryStatus —— canarySummary 说「早年灰度未分批」，不冒充成已分批。
function canaryOf(b) {
  return canarySummary(b);
}
function canaryLines(b) {
  return canaryBatchLines(b);
}
// live 是编排接口现场探的 /healthz：账本说发过，进程在不在是另一回事（#29）。
function liveOf(b) {
  const i = ((data.value && data.value.batches) || []).findIndex((x) => x.id === b.id);
  return i >= 0 && !!((data.value.live || [])[i]);
}

function toggle(u) {
  sel.value[u.id] = !sel.value[u.id];
}
function selectKinds() {
  const o = {};
  for (const u of units.value) o[u.id] = filter.value === 'all' || u.kind === filter.value;
  sel.value = o;
}

async function doRelease() {
  if (!canRelease.value || blueprintBlocked.value || canaryError.value || prodGate.value.blocked) return;
  preview.value = false;
  busy.value = true;
  try {
    const body = { env: env.value, mode: mode.value, units: selected.value.map((u) => u.id) };
    if (mode.value === 'gray') {
      // 分批参数写进请求体，也随批次落进账本：每批放哪些单元、批间间隔、失败策略。
      body.canary = {
        batches: canaryPlan.value.batches.map((b) => ({ units: b.units })),
        intervalSeconds: Number(canaryInterval.value) || 0,
        onFailure: canaryOnFailure.value,
      };
    }
    const b = await api.release(S.projId, body);
    const canary = b.canaryStatus;
    toast(b.status === 'pending'
      ? '批次 ' + b.id + ' 已排队'
      : b.status === 'failed'
        ? '批次 ' + b.id + ' 未走完：' + (b.reason || '见批次原因')
        : '批次 ' + b.id + ' 已发布到 ' + b.env + ' · 锁定 ' + b.units.length + ' 个 tag'
          + (canary && canary.known ? ' · 已放量 ' + canary.deployed + '/' + canary.total : ''),
    b.status === 'failed' ? 'err' : 'ok');
    await load();
    refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    busy.value = false;
  }
}

async function openSITEntry(event, path) {
  // 通用 PBC 需要签名会话。专用业务页保留原有链接行为。
  if (!path.startsWith('/api/projects/')) return;
  event.preventDefault();
  if (openingEntries.has(path)) return;
  delete sitEntryErrors.value[path];
  // 在点击事件内预开标签，避免异步鉴权结束后触发浏览器的弹窗拦截。
  const tab = window.open('about:blank', '_blank');
  if (tab) tab.opener = null;
  openingEntries.add(path);
  try {
    await api.checkSITEntry(path);
    if (tab && !tab.closed) tab.location.replace(path);
    else if (!tab) window.location.assign(path);
  } catch (e) {
    tab?.close();
    sitEntryErrors.value[path] = e.status === 403
      ? '请刷新工作台后再打开 SIT 业务页面。'
      : '无法打开 SIT 业务页面，请刷新发布编排后重试。';
  } finally {
    openingEntries.delete(path);
  }
}

async function rollback(b) {
  const hasPrevRemote = b.remote && (data.value?.batches || []).some((prior) =>
    prior.status === 'superseded' && prior.remote && prior.units[0]?.id === b.units[0]?.id);
  const prompt = b.remote
    ? (hasPrevRemote ? '恢复到上一个成功的远端 SIT 版本？' : '回滚并停止当前远端 SIT 容器？')
    : '整批回滚 ' + b.id + '？批次是发布单位，不能只回一半。';
  if (!window.confirm(prompt)) return;
  busy.value = true;
  try {
    const result = await api.rollback(S.projId, b.id);
    toast(result.status === 'pending'
      ? '恢复批次 ' + result.id + ' 已排队'
      : '批次 ' + b.id + ' 已整批回滚', 'ok');
    await load();
    refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <PageHeader
    title="发布编排"
    sub="单元只做到可以交付；上哪个环境、和谁一起上，在这里定。勾选的最小单位是一次 tag，批次锁住 tag 与 digest，只能整批回滚。"
  >
    <span class="tag t-info" style="font-size: 9px">{{ currentProject() ? currentProject().name : '—' }}</span>
  </PageHeader>

  <ProjectGoals />
  <div v-if="!data" class="card"><div class="empty">正在读取编排…</div></div>

  <template v-else>
    <!-- 各环境在跑什么（Gitee #IL2RJ0）：发布是「构建」链路的最后一环，这一块仍在本页，
         不新建页面。每行数据都来自账本：批次锁定的 tag / digest，加上执行侧的存活结论。 -->
    <div class="card orch-envs" data-testid="orch-envs">
      <div class="ch">
        <span v-html="icon('layers')" /><h3>各环境在跑什么</h3><span class="spacer" />
        <span class="small muted">数据来自各环境最近一批的账本事实</span>
      </div>
      <div v-if="envErr" class="small" style="color: var(--err-2)">读不到环境汇总：{{ envErr }}</div>
      <div v-else-if="!envData" class="small muted">正在读取各环境…</div>
      <template v-else>
        <div class="orch-env-row orch-env-head">
          <span>环境</span><span>目标</span><span>在跑单元与 tag</span><span>digest</span>
          <span>批次</span><span>健康</span><span>最近更新</span>
        </div>
        <div v-for="row in envData.envs" :key="row.env" class="orch-env-row" :data-env="row.env">
          <span class="tag t-info" style="font-size: 9px">{{ row.env }}</span>
          <span class="small" :style="{ color: row.target ? 'var(--tx-6)' : 'var(--tx-11)' }">{{ targetText(row.target) }}</span>
          <span class="small">
            <template v-if="row.units.length">
              <span v-for="(u, i) in row.units" :key="u.id">
                {{ i ? '；' : '' }}{{ u.name }} <span class="mono muted">{{ u.tag || '—' }}</span>
              </span>
            </template>
            <span v-else class="muted">没有在跑的单元</span>
          </span>
          <span class="mono small muted">
            <template v-if="row.units.length">{{ shortDigest(row.units[0].digest) }}<span v-if="row.units.length > 1"> +{{ row.units.length - 1 }}</span></template>
            <span v-else>—</span>
          </span>
          <span class="mono small muted">{{ row.batchId || '—' }}</span>
          <span>
            <span class="tag" :class="healthView(row).cls" style="font-size: 9px">{{ healthView(row).text }}</span>
            <span v-if="healthView(row).reason" class="small muted" data-testid="env-health-reason" style="display: block; margin-top: 2px">{{ healthView(row).reason }}</span>
          </span>
          <span class="small muted">{{ row.at || '—' }}<span v-if="row.status"> · {{ envStatusText(row) }}</span></span>
        </div>
      </template>
    </div>

    <!-- 环境差异：同一个单元在两档环境里 tag 或 digest 不一致时列出来，
         并给出「先去哪个环境补齐」。落后量按 tag 在账本里的先后算，算不出来就不给数字。 -->
    <div v-if="envData && envData.diff && envData.diff.length" class="card orch-diff" data-testid="orch-env-diff">
      <div class="ch">
        <span v-html="icon('alert')" /><h3>环境差异</h3><span class="spacer" />
        <span class="small muted">{{ envData.diff.length }} 个单元不一致</span>
      </div>
      <div v-for="d in envData.diff" :key="d.unit" class="orch-diff-row" :data-unit="d.unit">
        <div class="row" style="gap: 6px; align-items: center">
          <span style="font-size: 11.5px; font-weight: 600; color: var(--tx-2)">{{ d.unit }}</span>
          <span v-if="d.digestDiffers" class="tag t-warn" style="font-size: 9px">同名不同物：tag 一样、digest 不同</span>
          <span class="spacer" />
          <span v-if="d.catchUp" class="small" style="color: var(--warn-2)">先去 {{ d.catchUp }} 补齐</span>
        </div>
        <div v-for="s in d.sides" :key="s.env" class="row small" style="gap: 8px; padding: 2px 0">
          <span class="tag t-gray" style="font-size: 9px">{{ s.env }}</span>
          <span class="mono">{{ s.tag }}</span>
          <span class="mono muted">{{ shortDigest(s.digest) }}</span>
          <span v-if="s.behind !== null" :style="{ color: s.behind > 0 ? 'var(--warn-2)' : 'var(--tx-11)' }">
            {{ s.behind > 0 ? '落后 ' + s.behind + ' 个 tag' : '最新' }}
          </span>
          <span v-else class="muted">{{ s.reason || '判不了' }}</span>
        </div>
      </div>
    </div>
    <div class="card" style="margin-bottom: 9px">
      <div class="ch">
        <span v-html="icon('layers')" /><h3>编排链</h3>
        <span class="spacer" />
        <span class="small muted">已选 {{ selected.length }}/{{ units.length }} 个单元 · {{ selectedReady }} 就绪</span>
      </div>

      <div class="row wrap" style="gap: 6px; margin-bottom: 10px">
        <button class="btn small" :class="{ primary: filter === 'all' }" @click="filter = 'all'; selectKinds()">全部 {{ counts.all }}</button>
        <button v-if="counts.pbc" class="btn small" :class="{ primary: filter === 'pbc' }" @click="filter = 'pbc'; selectKinds()">只 PBC {{ counts.pbc }}</button>
        <button v-if="counts.agent" class="btn small" :class="{ primary: filter === 'agent' }" @click="filter = 'agent'; selectKinds()">只 Agent {{ counts.agent }}</button>
        <span class="spacer" style="flex: 1" />
        <span class="small muted">点卡片 = 勾选 / 取消；未勾选的不参与这一批</span>
      </div>

      <div class="orch-chain">
        <template v-for="(u, i) in filtered" :key="u.id">
          <div class="orch-card" :class="{ off: !sel[u.id], ready: u.ready }" @click="toggle(u)">
            <div class="row" style="gap: 6px; align-items: center">
              <span class="orch-box">{{ sel[u.id] ? '☑' : '□' }}</span>
              <span class="tag" :class="kindCls(u.kind)" style="font-size: 9px">{{ kindText(u.kind) }}</span>
              <span class="spacer" />
              <span v-if="!sel[u.id]" class="small muted">未勾选</span>
            </div>
            <div style="font-size: 12px; font-weight: 600; color: var(--tx-2); margin: 5px 0 3px">{{ u.name }}</div>
            <div class="small" :style="{ color: u.ready ? 'var(--ok)' : 'var(--warn)' }">
              {{ u.ready ? (u.tag + ' 已进池') : (u.reason || '未就绪') }}
            </div>
            <div class="small muted mono" style="margin-top: 2px">{{ u.head || '—' }}</div>
            <div v-if="u.sitBackend === 'gitlab' && env === 'SIT'" class="small muted">GitLab SIT</div>
            <div v-else-if="u.sitBackend === 'ssh' && env === 'SIT'" class="small" style="color:var(--ok-tx)">远端 SIT 服务器</div>
            <div class="row" style="gap: 5px; margin-top: 6px">
              <button class="btn small" @click.stop="S.pbcId = u.id; S.view = 'verify'">去看看</button>
            </div>
          </div>
          <span v-if="i < filtered.length - 1" class="orch-arrow">→</span>
        </template>
      </div>
      <div v-if="!filtered.length" class="small muted">这个项目还没有交付单元。</div>
    </div>

    <!-- 发布目标环境数据存储与隔离边界提示（#IL2A1G） -->
    <EnvDataBoundaryNotice
      :env="env"
      :remote-provider="selectedRemoteProvider"
      class="orch-boundary"
    />

    <!-- 蓝图给的发布顺序提示（#IL2RJ5）：只在这一页加提示，不新建页面。
         有环或依赖的单元没上线 → 阻止这一批；缺证据 → 只写「判不了」。 -->
    <div v-if="hint" class="card" :class="'orch-blueprint ' + hint.tone" data-testid="orch-blueprint">
      <div class="ch">
        <span v-html="icon('layers')" /><h3>{{ hint.title }}</h3><span class="spacer" />
        <span class="tag" :class="hint.tone === 'err' ? 't-err' : hint.tone === 'warn' ? 't-warn' : 't-ok'" style="font-size: 9px">
          {{ hint.tone === 'err' ? '阻止发布' : hint.unknown ? '判不了' : '可以发' }}
        </span>
      </div>
      <div v-for="(line, i) in hint.lines" :key="'bp-' + i" class="small" style="line-height: 1.7">{{ line }}</div>
    </div>

    <div class="orch-release-grid" :class="{ 'drawer-open': S.agentDrawerOpen }">
      <div class="card" style="margin: 0">
        <div class="ch"><span v-html="icon('cloud')" /><h3>本批锁定</h3><span class="spacer" />
          <span class="small muted">生成后不可改</span>
        </div>
        <div v-if="!selected.length" class="small muted">一个单元都没勾。未勾选的单元不会以任何形式被带上。</div>
        <template v-else>
          <div v-for="u in selected" :key="u.id" class="row" style="padding: 5px 0; border-bottom: 1px solid var(--line-e); gap: 8px">
            <span class="tag" :class="kindCls(u.kind)" style="font-size: 9px">{{ kindText(u.kind) }}</span>
            <span style="font-size: 11.5px; flex: 1">{{ u.name }}</span>
            <span v-if="u.tag" class="mono small">{{ u.tag }}</span>
            <span v-else class="tag t-err" style="font-size: 9px">未打 tag</span>
            <span class="mono small muted">{{ u.digest ? u.digest.slice(0, 21) + '…' : '—' }}</span>
          </div>
        </template>
        <div v-if="unselected.length" class="small muted" style="margin-top: 8px">
          本批不动：{{ unselected.map((u) => u.name).join('、') }}——它们保持线上现状，不会被改动。
        </div>
      </div>

      <div class="card" style="margin: 0">
        <div class="ch"><span v-html="icon('alert')" /><h3>就绪检查</h3></div>
        <div class="row" style="gap: 6px; margin-bottom: 7px">
          <span class="small muted" style="width: 34px">环境</span>
          <select v-model="env" class="bug-sev" style="flex: 1; font-size: 11px">
            <option v-for="e in data.envs" :key="e">{{ e }}</option>
          </select>
        </div>
        <div class="row" style="gap: 6px; margin-bottom: 9px">
          <span class="small muted" style="width: 34px">方式</span>
          <select v-model="mode" class="bug-sev" style="flex: 1; font-size: 11px" data-testid="orch-mode">
            <option value="full">全量</option>
            <!-- 灰度从 #IL2RJ2 起是真分批放量：每一批单独起进程、各自过健康门禁。
                 远端目标不支持分批时把这一项标出原因，并自动退回全量，不静默降级。 -->
            <option value="gray" :disabled="canaryTargetDisabled">灰度（按批放量）</option>
          </select>
        </div>
        <div v-if="mode === 'gray'" class="canary-params" data-testid="orch-canary">
          <div class="small muted" style="margin-bottom: 6px">
            每一批单独起进程并过健康门禁，过了才进下一批。每批括号里是这一批会放出去的单元：
          </div>
          <div v-for="(p, i) in canaryPercents" :key="'cp-' + i" class="row" style="gap: 6px; margin-bottom: 5px">
            <span class="small muted" style="width: 44px">第 {{ i + 1 }} 批</span>
            <input
              type="number"
              min="1"
              max="100"
              style="width: 72px"
              :data-testid="'canary-percent-' + i"
              :value="p"
              @input="canaryPercents[i] = Number($event.target.value)"
            >
            <span class="small muted">% 累计</span>
            <span class="small" style="flex: 1; color: var(--tx-6)">{{ canaryPreview[i] ? canaryPreview[i].label : '—' }}</span>
            <button
              v-if="canaryPercents.length > 2"
              class="btn small"
              data-testid="canary-remove"
              @click="canaryPercents.splice(i, 1)"
            >删</button>
          </div>
          <div class="row" style="gap: 6px; margin-bottom: 5px">
            <button class="btn small" data-testid="canary-add" :disabled="canaryPercents.length >= 8" @click="canaryPercents.splice(canaryPercents.length - 1, 0, Math.min(100, (canaryPercents[canaryPercents.length - 2] || 0) + 25))">
              加一批
            </button>
            <span class="spacer" />
            <span class="small muted">最后一批必须是 100%</span>
          </div>
          <div class="row" style="gap: 6px; margin-bottom: 5px">
            <span class="small muted" style="width: 44px">批间隔</span>
            <input
              type="number"
              min="0"
              max="300"
              style="width: 72px"
              data-testid="canary-interval"
              :value="canaryInterval"
              @input="canaryInterval = Number($event.target.value)"
            >
            <span class="small muted">秒（上一批过完门禁后等待 0–300 秒）</span>
          </div>
          <div class="row" style="gap: 6px; margin-bottom: 5px">
            <span class="small muted" style="width: 44px">某批失败</span>
            <select v-model="canaryOnFailure" class="bug-sev" style="flex: 1; font-size: 11px" data-testid="canary-onfailure">
              <option value="stop">停（停在已放量比例，已上线的仍可整批回滚）</option>
              <option value="continue">继续（后批照跑，整批最终算失败并点名失败的那一批）</option>
            </select>
          </div>
          <div v-if="canaryError" class="small" style="color: var(--err-2)" data-testid="canary-error">{{ canaryError }}</div>
          <div v-else class="small muted" data-testid="canary-summary">
            共 {{ canaryPreview.length }} 批 · 已放量比例按「成功批次的单元数 / 总数」算，从账本进度事实得出
          </div>
        </div>
        <div v-else-if="canaryTargetDisabled" class="small muted" style="margin: -3px 0 9px 40px">{{ canaryBlockedReason }}</div>
        <div v-for="u in selected" :key="'r-' + u.id" class="small" style="padding: 3px 0">
          <span :style="{ color: u.ready ? 'var(--ok)' : 'var(--err)' }">{{ u.ready ? '✓' : '✕' }}</span>
          {{ u.name }}
          <span class="muted">{{ u.ready ? (u.tag) : (u.reason || '未就绪') }}</span>
        </div>
        <button
          class="btn primary"
          style="width: 100%; margin-top: 10px"
          data-testid="orch-release-btn"
          :disabled="!canRelease || blueprintBlocked || !!canaryError || !can('tag') || prodGate.blocked || busy"
          :title="prodGate.blocked ? prodGate.reason : ''"
          @click="preview = true"
        >
          <span v-html="icon('cloud', 12)" /> 发布本批次（{{ selected.length }} 个单元）
        </button>
        <div v-if="prodGate.blocked" class="orch-prod-blocked small" data-testid="orch-prod-auth-blocked">
          <div>{{ prodGate.reason }}</div>
          <button type="button" class="btn tiny" style="margin-top: 5px" @click="S.view = 'ops'">前往运营页授权</button>
        </div>
        <div v-else-if="prodGate.grantSummary" class="small" style="margin-top: 6px; color: var(--ok)" data-testid="orch-prod-auth-ok">
          {{ prodGate.grantSummary }}
        </div>
        <div v-if="!selected.length" class="small muted" style="margin-top: 6px">一个单元都没勾。</div>
        <div v-else-if="blueprintBlocked" class="small" style="margin-top: 6px; color:var(--err-2)">
          蓝图不允许这样发：先按上面的提示拆环，或先把依赖的单元发上线。
        </div>
        <div v-else-if="remoteMixed" class="small" style="margin-top: 6px; color:var(--err-2)">远端 SIT 每批只支持一个可执行 PBC。</div>
        <div v-else-if="blocked.length" class="small" style="margin-top: 6px; color:var(--err-2)">
          有 {{ blocked.length }} 个单元未就绪，整批不发——不会被「顺手带上」。
        </div>
        <div v-if="unselected.length" class="small muted" style="margin-top: 6px">
          未勾选的 {{ unselected.length }} 个单元保持线上现状，不会被改动。
        </div>
      </div>
    </div>

    <div class="card">
      <div class="ch"><span v-html="icon('git')" /><h3>历史批次</h3><span class="spacer" />
        <span class="small muted">{{ (data.batches || []).length }} 个</span>
      </div>
      <div v-if="!(data.batches || []).length" class="small muted">还没有发布过批次。</div>
      <div v-for="b in data.batches || []" :key="b.id" class="row wrap" style="padding: 7px 0; border-bottom: 1px solid var(--line-e); gap: 8px; align-items: center">
        <span class="mono small">{{ b.id }}</span>
        <span class="tag t-info" style="font-size: 9px">{{ b.env }}</span>
        <!-- 灰度口径（#IL2RJ2）：真分批说「已放量 N/M」，早年那种「选了灰度但一次性全上」照实说未分批。 -->
        <span class="tag" :class="canaryOf(b).tone" style="font-size: 9px" :title="canaryOf(b).title" data-testid="batch-mode">{{ canaryOf(b).text }}</span>
        <!-- 逐批结果：第几批、放了谁、什么状态。没有分批证据的老批次这里为空。 -->
        <span v-if="canaryLines(b).length" class="canary-lines" data-testid="batch-canary-lines">
          <span v-for="l in canaryLines(b)" :key="'cl-' + b.id + '-' + l.index" class="small">
            第 {{ l.index + 1 }} 批 <span class="mono muted">{{ l.detail }}</span>
            <span class="tag" :class="l.tone" style="font-size: 9px">{{ l.text }}</span>
            <span class="muted">{{ l.units.map(canaryUnitName).join('、') }}</span>
          </span>
        </span>
        <span class="small" style="flex: 1">
          <template v-for="(u, idx) in b.units" :key="u.id">
            {{ idx ? '；' : '' }}{{ u.name }} {{ u.tag }}
            <template v-if="b.remote">
              {{ b.remote.provider === 'ssh' ? '· 远端 SIT' : '· GitLab SIT' }} · 提交 {{ u.commit }}
              <span v-if="b.remote.provider === 'ssh' && b.remote.publicUrl" class="mono muted"> · {{ b.remote.publicUrl }}</span>
              <span v-if="b.remote.commitSha" class="mono muted" :title="b.remote.commitSha"> · {{ b.remote.commitSha.slice(0, 12) }}</span>
              <span v-if="b.remote.imageDigest" class="mono muted" :title="b.remote.imageDigest"> · 镜像 {{ b.remote.imageDigest.slice(0, 19) }}…</span>
              <template v-if="b.remote.pipelineUrl">
                · <a :href="b.remote.pipelineUrl" target="_blank" rel="noopener noreferrer">流水线 #{{ b.remote.pipelineId }}</a>
              </template>
              <template v-if="u.browserUrl && b.status === 'active'">
                · <a :href="u.browserUrl" target="_blank" rel="noopener noreferrer">打开 SIT 业务页面</a>
              </template>
              <span v-else-if="u.browserReason" class="muted"> · {{ u.browserReason }}</span>
              <span v-if="b.remote.rollbackOf" class="muted"> · 恢复自 {{ b.remote.rollbackOf }} 的上一版本</span>
            </template>
            <template v-else-if="u.url">
              <span class="muted"> · 进程内部 {{ u.url }} · </span>
              <a v-if="u.healthUrl" :href="u.healthUrl" target="_blank" rel="noopener">核对 PBC 运行</a>
              <span v-else class="muted">批次核对入口不可用</span>
              <template v-if="u.browserUrl && b.status === 'active'">
                · <a :href="u.browserUrl" target="_blank" rel="noopener noreferrer" @click="openSITEntry($event, u.browserUrl)">打开 SIT 业务页面</a>
                <span v-if="sitEntryErrors[u.browserUrl]" class="small" style="display: block; color:var(--err-2)" role="alert">{{ sitEntryErrors[u.browserUrl] }}</span>
              </template>
              <span v-else-if="u.browserReason" class="muted"> · {{ u.browserReason }}</span>
            </template>
            <span v-else-if="u.browserReason" class="muted"> · {{ u.browserReason }}</span>
            <template v-else-if="u.binary || b.status === 'failed'"> · 未上线</template>
            <template v-else> · 定义</template>
          </template>
        </span>
        <!-- 状态区分「当前生效」与「历史上线」（#IL3GBO B14）；进程在不在由读时对账与 live 单独说（#29 / #IL3GBO B15） -->
        <span class="tag" :class="batchStatus(b).cls" :title="batchStatus(b).title" data-testid="batch-status" style="font-size: 9px">{{ batchStatus(b).text }}</span>
        <span v-if="batchStatus(b).supersededText" class="small muted" data-testid="batch-superseded">{{ batchStatus(b).supersededText }}</span>
        <span v-if="batchLive(b).show" class="tag" :class="batchLive(b).cls" :title="batchLive(b).title" data-testid="batch-live" style="font-size: 9px">{{ batchLive(b).text }}</span>
        <span v-if="b.reason" class="small" style="color:var(--err-2); flex: 1 0 100%">{{ b.reason }}</span>
        <span class="small muted">{{ b.by }} · {{ b.at }}</span>
        <span v-if="b.sourceBatch" class="small muted">来源 {{ b.sourceBatch }}</span>
        <!-- 晋级：只给 active 且还有更高一档的批次。进不去时说明原因，不把按钮画成灰却不说为什么。 -->
        <button
          v-if="can('tag') && advanceTo(b)"
          class="btn small"
          :disabled="busy || advancing === b.id || advanceProdGate(b).blocked"
          :title="advanceProdGate(b).blocked ? advanceProdGate(b).reason : ''"
          data-testid="advance-batch"
          @click="doAdvance(b, advanceTo(b))"
        >{{ advancing === b.id ? '晋级中…' : '晋级到 ' + advanceTo(b) }}</button>
        <span v-if="can('tag') && advanceTo(b) && advanceProdGate(b).blocked" class="small" style="color: var(--warn-2)" data-testid="advance-prod-blocked-reason">
          {{ advanceProdGate(b).reason }}
        </span>
        <span v-else-if="can('tag') && !advanceTo(b)" class="small muted">{{ advanceBlocked(b) }}</span>
        <button class="btn small" v-if="canRollback(b) && can('tag')" :disabled="busy" @click="rollback(b)">整批回滚</button>
      </div>
    </div>

    <div v-if="preview" class="mbox-bg" @click.self="preview = false">
      <div class="card mbox orch-mbox">
        <div class="ch"><h3>确认发布 · {{ env }} · {{ mode === 'gray' ? '分批放量' : '全量' }}</h3></div>
        <div class="small muted" style="margin-bottom: 8px">这一批会锁住以下 tag 与 digest，生成后不可改；没勾的单元不在其中。</div>
        <!-- 分批放量：确认框里把「第几批放谁」摊开，别让人签一份自己没看过的分批计划。 -->
        <div v-if="mode === 'gray'" class="canary-plan" data-testid="canary-plan">
          <div v-for="p in canaryPreview" :key="'pp-' + p.percent" class="small" style="padding: 2px 0">
            {{ p.percent }}% · {{ p.label }}
          </div>
          <div class="small muted" style="margin-top: 4px">
            批间隔 {{ Number(canaryInterval) || 0 }} 秒 · 某批失败：{{ canaryOnFailure === 'continue' ? '继续后批（整批最终算失败）' : '停（停在已放量比例）' }}
          </div>
        </div>
        <EnvDataBoundaryNotice
          :env="env"
          :remote-provider="selectedRemoteProvider"
          compact
          style="margin-bottom: 8px"
        />
        <div v-for="u in selected" :key="'p-' + u.id" class="row" style="gap: 8px; padding: 4px 0">
          <span class="tag" :class="kindCls(u.kind)" style="font-size: 9px">{{ kindText(u.kind) }}</span>
          <span style="flex: 1; font-size: 11.5px">{{ u.name }}</span>
          <span class="mono small">{{ u.tag }}</span>
          <span class="mono small muted">{{ u.digest.slice(0, 17) }}…</span>
        </div>
        <div class="row" style="gap: 6px; margin-top: 12px; justify-content: flex-end">
          <button class="btn small" @click="preview = false">取消</button>
          <button class="btn small primary" :disabled="busy || prodGate.blocked" @click="doRelease">发布</button>
        </div>
      </div>
    </div>
  </template>
</template>

<style scoped>
.orch-chain { display: flex; align-items: stretch; gap: 4px; overflow-x: auto; padding-bottom: 4px; }
.orch-card { min-width: 170px; flex: 1; border: 1px solid var(--line-i); border-radius: 7px; padding: 8px 10px; cursor: pointer;
  background: var(--bg-el); transition: border-color .12s, opacity .12s; }
.orch-card.ready { border-color: color-mix(in srgb, var(--ok) 45%, transparent); }
.orch-card.off { border-style: dashed; opacity: .55; }
.orch-card:hover { border-color: var(--accent); }
.orch-box { font-size: 13px; color: var(--tx-6); }
.orch-arrow { align-self: center; color: var(--tx-11); font-size: 12px; }
.orch-boundary { margin-bottom: 9px; }
/* 各环境在跑什么（#IL2RJ0）：一行一个环境。只用全局 token，深色/浅色都跟着走。 */
.orch-envs { margin-bottom: 9px; }
.orch-env-row {
  display: grid;
  grid-template-columns: 64px 84px minmax(0, 1.6fr) 132px 132px minmax(110px, 0.9fr) minmax(110px, 0.8fr);
  gap: 8px;
  align-items: start;
  padding: 6px 0;
  border-bottom: 1px solid var(--line-e);
}
.orch-env-row:last-child { border-bottom: none; }
.orch-env-head { color: var(--tx-11); font-size: 10px; padding-bottom: 4px; }
.orch-diff { margin-bottom: 9px; }
.orch-diff-row { padding: 6px 0; border-bottom: 1px solid var(--line-e); }
.orch-diff-row:last-child { border-bottom: none; }
@media (max-width: 1240px) {
  .orch-env-row { grid-template-columns: 64px 84px minmax(0, 1.4fr) 110px 110px minmax(96px, 0.8fr); }
  .orch-env-row > :last-child { display: none; }
}
.orch-blueprint { margin-bottom: 9px; }
.orch-blueprint.err { border-color: var(--line-err3); background: var(--bg-err-soft3); }
.orch-blueprint.warn { border-color: var(--line-warn2); background: var(--bg-warn-soft); }
.orch-release-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(260px, 330px);
  gap: 9px;
  align-items: start;
  min-width: 0;
  max-width: 100%;
}
.orch-release-grid > .card { min-width: 0; max-width: 100%; }
@media (max-width: 1120px) {
  .orch-release-grid { grid-template-columns: minmax(0, 1fr); }
}
@media (max-width: 1440px) {
  .orch-release-grid.drawer-open { grid-template-columns: minmax(0, 1fr); }
}
.orch-mbox { width: min(520px, calc(100vw - 32px)); max-width: 100%; }
/* 分批放量参数（#IL2RJ2）：只用全局 token，深色 / 浅色都跟着走。 */
.canary-params {
  margin: 0 0 9px 40px;
  padding: 8px 10px;
  border: 1px solid var(--line-i);
  border-radius: 7px;
  background: var(--bg-el);
}
/* 历史批次的逐批结果：一行一批，窄屏自动折行。 */
.canary-lines { display: flex; flex-wrap: wrap; gap: 4px 10px; flex: 1 0 100%; padding-left: 2px; }
.canary-plan { border: 1px solid var(--line-i); border-radius: 7px; padding: 6px 9px; margin-bottom: 8px; background: var(--bg-el); }
.orch-prod-blocked {
  margin-top: 8px;
  padding: 7px 9px;
  border-radius: 7px;
  border: 1px solid var(--line-warn2);
  background: var(--bg-warn-soft);
  color: var(--warn-2);
  line-height: 1.55;
}
.mbox-bg { position: fixed; inset: 0; background: rgba(0,0,0,.45); display: flex; align-items: center; justify-content: center; z-index: 50; }
</style>
