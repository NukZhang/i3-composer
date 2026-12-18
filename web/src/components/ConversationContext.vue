<script setup>
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue';
import { api } from '../api.js';
import { cardState, itemTag } from '../conversationBoard.js';
import { detectServerStampTimezone, formatLocalTime, formatRelativeTime } from '../sessionClient.js';

const props = defineProps({
  workers: { type: Array, default: () => [] },
  gitBaseline: { type: String, default: '' },
  canAdjust: Boolean,
  projectId: { type: String, default: '' },
  unitId: { type: String, default: '' },
  itemId: { type: String, default: '' },
  sessionId: { type: String, default: '' },
  refreshTick: { type: Number, default: 0 },
  // signedRole 是「签名角色 Cookie 已就绪」（Gitee #IL46CO）。
  // 直开 /conversation 时父组件在 onMounted 里异步签发角色，子组件若不等它
  // 就先拉 /api/live，首屏那一条必然 403：接口要求服务端真签出来的会话。
  // 默认 false：宁可晚一帧拿到「Worker 作业」，也不发一条注定失败的请求。
  signedRole: { type: Boolean, default: false },
});
const emit = defineEmits(['adjust', 'select-item']);

const selected = ref('');
const loading = ref(false);
const sseConnected = ref(false);
const lastUpdatedAt = ref('');
const readError = ref('');

const state = reactive({
  liveJobs: [],
  liveError: '',
  units: [],
  items: [],
  unitState: null,
  repoBaseline: null,
  unitRepo: null,
});

// 根挂载未传 props 时，回退读取 URL Query 中的 project / unit，避免永久空占位。
function urlScope() {
  if (typeof window === 'undefined') return { project: '', unit: '' };
  const qs = new URLSearchParams(window.location.search);
  return {
    project: qs.get('project') || '',
    unit: qs.get('unit') || '',
  };
}

const effectiveUnitId = computed(() => props.unitId || urlScope().unit || '');
const effectiveProjectId = computed(() => {
  if (props.projectId) return props.projectId;
  const fromUrl = urlScope().project;
  if (fromUrl) return fromUrl;
  if (effectiveUnitId.value) {
    const unit = state.units.find((u) => u.id === effectiveUnitId.value);
    if (unit?.proj) return unit.proj;
  }
  return '';
});

const unitById = computed(() => new Map(state.units.map((u) => [u.id, u])));

const scopedUnits = computed(() => {
  if (effectiveUnitId.value) {
    const u = unitById.value.get(effectiveUnitId.value);
    return u ? [u] : [];
  }
  if (effectiveProjectId.value) {
    return state.units.filter((u) => u.proj === effectiveProjectId.value);
  }
  return state.units;
});

const scopedUnitIds = computed(() => new Set(scopedUnits.value.map((u) => u.id)));

const scopedItems = computed(() => {
  if (effectiveUnitId.value) {
    return state.items.filter((item) => item.pbc === effectiveUnitId.value);
  }
  if (effectiveProjectId.value) {
    return state.items.filter((item) => scopedUnitIds.value.has(item.pbc));
  }
  return state.items;
});

const statusCounts = computed(() => {
  let running = 0;
  let awaiting = 0;
  let blocked = 0;
  let tagged = 0;
  for (const item of scopedItems.value) {
    if (item.run === 'running') running++;
    else if (item.run === 'waiting' || item.run === 'verified') awaiting++;
    else if (item.run === 'blocked' || item.run === 'failed') blocked++;
    else if (item.tag || item.run === 'tagged' || item.run === 'published') tagged++;
  }
  return { total: scopedItems.value.length, running, awaiting, blocked, tagged };
});

// 优先展示当前协作工作项、运行中、受阻/待打 tag 项，其次按最近更新时间排序。
const activeItems = computed(() => {
  const rank = (item) => {
    if (props.itemId && item.id === props.itemId && (!effectiveUnitId.value || item.pbc === effectiveUnitId.value)) return 0;
    if (item.run === 'running') return 1;
    if (item.run === 'blocked' || item.run === 'failed') return 2;
    if (item.run === 'waiting' || item.run === 'verified') return 3;
    return 4;
  };
  return scopedItems.value
    .slice()
    .sort((a, b) => {
      const diff = rank(a) - rank(b);
      if (diff !== 0) return diff;
      const atA = a.status?.updatedAt || a.at || '';
      const atB = b.status?.updatedAt || b.at || '';
      return String(atB).localeCompare(String(atA));
    })
    .slice(0, 6);
});

const mergedWorkers = computed(() => {
  const fromProps = Array.isArray(props.workers) ? props.workers : [];
  const fromLive = state.liveJobs
    .filter((job) => {
      if (effectiveUnitId.value && job.unitId && job.unitId !== effectiveUnitId.value) return false;
      if (effectiveProjectId.value && job.projectId && job.projectId !== effectiveProjectId.value) return false;
      return true;
    })
    .map((job) => ({
      id: `live:${job.kind}:${job.unitId || job.projectId}:${job.id}`,
      name: `${job.unitName || job.projectName || job.unitId || '作业'} · ${job.id}`,
      status: job.stageLabel || job.stage || job.status || '运行中',
      waiting: job.waiting?.label || '',
      waitingHuman: !!job.waiting?.human,
      executor: job.executorKnown ? (job.executor || '判不了') : '判不了',
      elapsedMs: job.elapsedMs,
      startedAt: job.startedAt || '',
      href: job.href || '',
      transcript: '',
      evidence: '',
      isLive: true,
    }));
  return [...fromProps, ...fromLive];
});

const unitGateSummary = computed(() => {
  const gates = state.unitState?.gates?.all || [];
  if (!gates.length) return '';
  const passed = gates.filter((g) => g.ok && !g.unknown).length;
  const unknown = gates.filter((g) => g.unknown).length;
  const failed = gates.filter((g) => !g.ok).length;
  const parts = [`门禁 ${passed}/${gates.length}`];
  if (unknown) parts.push(`${unknown} 判不了`);
  if (failed) parts.push(`${failed} 未过`);
  return parts.join(' · ');
});

const recentCommits = computed(() => {
  if (state.unitState?.commits?.length) return state.unitState.commits.slice(0, 4);
  return [];
});

const activeUnit = computed(() => (effectiveUnitId.value ? unitById.value.get(effectiveUnitId.value) || null : null));

const baselineInfo = computed(() => {
  const rb = state.repoBaseline;
  const ur = state.unitRepo;
  const repo = rb?.repo || ur?.repo || null;
  const baseline = rb?.baseline || null;
  const lastSync = ur?.lastSync || null;
  if (!repo && !baseline && !lastSync) return null;
  return {
    url: repo?.webUrl || repo?.url || lastSync?.webUrl || '',
    branch: repo?.branch || lastSync?.branch || '',
    commit: baseline?.commit || lastSync?.commit || '',
    state: baseline?.state || '',
    behind: rb?.behind,
    checkedAt: rb?.checkedAt || baseline?.at || lastSync?.at || '',
    checkedError: rb?.checkedError || '',
  };
});

function formatElapsed(ms) {
  if (!Number.isFinite(ms) || ms < 0) return '';
  const sec = Math.floor(ms / 1000);
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m ${sec % 60}s`;
  return `${Math.floor(min / 60)}h ${min % 60}m`;
}

function toneClass(tone) {
  switch (tone) {
    case 'ok': return 't-ok';
    case 'warn': return 't-warn';
    case 'err': return 't-err';
    case 'info': return 't-info';
    default: return 't-gray';
  }
}

function itemWorkbenchHref(item) {
  const unit = unitById.value.get(item.pbc);
  const qs = new URLSearchParams({ view: 'item', unit: item.pbc, item: item.id });
  const proj = unit?.proj || effectiveProjectId.value;
  if (proj) qs.set('project', proj);
  return '/?' + qs.toString();
}

let fetchSeq = 0;
let activeAbort = null;
let stopStream = null;
let streamPbc = '';
let fallbackTimer = null;
let debounceTimer = null;

async function refresh({ silent = false } = {}) {
  const seq = ++fetchSeq;
  activeAbort?.abort();
  const controller = new AbortController();
  activeAbort = controller;
  if (!silent) loading.value = true;
  readError.value = '';

  try {
    const [unitsRes, inboxRes] = await Promise.all([
      api.units().catch(() => null),
      api.inbox().catch(() => null),
    ]);
    if (seq !== fetchSeq || controller.signal.aborted) return;

    if (unitsRes?.units) state.units = unitsRes.units;
    if (inboxRes?.items) {
      state.items = inboxRes.items;
      // 同步校准服务端短时间格式与 RFC3339 时间的时区偏移。
      detectServerStampTimezone(
        inboxRes.items.map((it) => ({ iso: it.status?.updatedAt, short: it.at })),
      );
    }

    const projId = effectiveProjectId.value;
    const unitId = effectiveUnitId.value || (projId
      ? (state.units.find((u) => u.proj === projId)?.id || '')
      : '');

    const tasks = [];
    // /api/live 要求服务端真签出来的会话（bff 的 requireSigned）。首屏签发角色
    // 是父组件的异步动作，这里没就绪就先不发：发出去也只会是一条 403，
    // 而且会把「Worker 作业」区拖到下一次 15s 轮询才有数据（Gitee #IL46CO）。
    // 签名就绪后由下面的 signedRole watch 立即补拉，轮询节奏不变。
    if (props.signedRole) {
      tasks.push(
        api.live(projId, controller.signal)
          .then((res) => {
            if (seq !== fetchSeq) return;
            state.liveJobs = Array.isArray(res?.jobs) ? res.jobs : [];
            state.liveError = '';
          })
          .catch((err) => {
            if (seq !== fetchSeq || controller.signal.aborted) return;
            state.liveJobs = [];
            // 403 如实说出来，不吞：走到这里说明签名角色自认为就绪，服务端却拒了，
            // 多半是 Cookie 过期或换角色途中，用户需要知道这块数据没读到。
            state.liveError = err?.status === 403
              ? '在跑作业需要签名会话，当前会话未通过校验，稍后会自动重试。'
              : (err?.message || '');
          }),
      );
    } else {
      state.liveJobs = [];
      state.liveError = '';
    }

    if (unitId) {
      tasks.push(
        api.state(unitId, controller.signal)
          .then((res) => { if (seq === fetchSeq) state.unitState = res; })
          .catch(() => { if (seq === fetchSeq) state.unitState = null; }),
      );
      tasks.push(
        api.unitRepo(unitId)
          .then((res) => { if (seq === fetchSeq) state.unitRepo = res; })
          .catch(() => { if (seq === fetchSeq) state.unitRepo = null; }),
      );
    } else {
      state.unitState = null;
      state.unitRepo = null;
    }

    if (projId) {
      tasks.push(
        api.repoBaseline(projId)
          .then((res) => { if (seq === fetchSeq) state.repoBaseline = res; })
          .catch(() => { if (seq === fetchSeq) state.repoBaseline = null; }),
      );
    } else {
      state.repoBaseline = null;
    }

    await Promise.all(tasks);
    if (seq === fetchSeq) {
      lastUpdatedAt.value = new Date().toISOString();
    }
  } catch (err) {
    if (seq === fetchSeq && !controller.signal.aborted) {
      readError.value = err?.message || '读取上下文失败';
    }
  } finally {
    if (seq === fetchSeq) loading.value = false;
  }
}

function scheduleRefresh() {
  clearTimeout(debounceTimer);
  debounceTimer = setTimeout(() => refresh({ silent: true }), 180);
}

// 接入服务端 SSE（BFF 实际事件流为 /api/timeline/stream，发布项目/单元/会话变更通知）。
function reconnectStream() {
  const target = effectiveUnitId.value || 'units';
  if (stopStream && streamPbc === target) return;
  if (stopStream) {
    stopStream();
    stopStream = null;
  }
  streamPbc = target;
  if (typeof EventSource === 'undefined') return;
  try {
    sseConnected.value = true;
    stopStream = api.stream(target, () => {
      sseConnected.value = true;
      scheduleRefresh();
    });
  } catch {
    sseConnected.value = false;
  }
}

watch(
  () => [props.projectId, props.unitId, props.itemId, props.sessionId, props.refreshTick],
  () => {
    reconnectStream();
    refresh({ silent: true });
  },
);

watch(() => props.signedRole, (signed) => {
  if (signed) refresh({ silent: true });
});

onMounted(() => {
  reconnectStream();
  refresh();
  fallbackTimer = setInterval(() => refresh({ silent: true }), 15000);
});

onUnmounted(() => {
  activeAbort?.abort();
  clearTimeout(debounceTimer);
  clearInterval(fallbackTimer);
  if (stopStream) stopStream();
});
</script>

<template>
  <section class="card">
    <div class="ch">
      <h3>Worker 作业</h3>
      <span class="tag" :class="mergedWorkers.length ? 't-info' : 't-gray'">
        {{ mergedWorkers.length ? `${mergedWorkers.length} 运行中` : '空闲' }}
      </span>
      <div class="spacer" />
      <button type="button" class="btn ghost tiny" :disabled="loading" @click="refresh()">
        {{ loading ? '同步中' : '刷新' }}
      </button>
    </div>
    <p v-if="readError" class="small t-err">{{ readError }}</p>
    <p v-else-if="state.liveError" class="muted small">{{ state.liveError }}</p>
    <p v-if="!mergedWorkers.length" class="muted small">
      {{ effectiveProjectId || effectiveUnitId ? '当前范围暂无运行中的 Worker 作业。' : '当前暂无运行中的 Worker 作业。' }}
    </p>
    <div v-for="worker in mergedWorkers" :key="worker.id" class="worker">
      <button type="button" class="btn ghost worker-row" :aria-expanded="selected === worker.id"
              @click="selected = selected === worker.id ? '' : worker.id">
        <span class="worker-name">{{ worker.name }}</span>
        <span v-if="worker.status" class="tag" :class="worker.waitingHuman ? 't-warn' : 't-info'">{{ worker.status }}</span>
      </button>
      <div v-if="selected === worker.id" class="worker-detail small">
        <template v-if="worker.isLive">
          <div class="ctx-kv"><span>执行者</span><b>{{ worker.executor }}</b></div>
          <div v-if="worker.elapsedMs != null" class="ctx-kv"><span>已耗时</span><span>{{ formatElapsed(worker.elapsedMs) }}</span></div>
          <div v-if="worker.waiting" class="ctx-kv"><span>等待对象</span><span :class="{ 't-warn': worker.waitingHuman }">{{ worker.waiting }}</span></div>
          <div v-if="worker.startedAt" class="ctx-kv"><span>开始于</span><span :title="formatLocalTime(worker.startedAt)">{{ formatRelativeTime(worker.startedAt) }}</span></div>
          <div class="row wrap ctx-actions">
            <a v-if="worker.href" class="btn tiny ghost" :href="worker.href">查看作业 ↗</a>
            <button type="button" class="btn tiny" :disabled="!canAdjust" @click="emit('adjust', worker.name)">
              让 SuperAgent 调整
            </button>
          </div>
        </template>
        <template v-else>
          <h4>只读转录</h4>
          <pre v-if="worker.transcript">{{ worker.transcript }}</pre>
          <p v-else class="muted small">转录不可用。</p>
          <h4>作业证据</h4>
          <pre v-if="worker.evidence">{{ worker.evidence }}</pre>
          <p v-else class="muted small">证据不可用。</p>
          <button type="button" class="btn small" :disabled="!canAdjust" @click="emit('adjust', worker.name)">
            让 SuperAgent 调整
          </button>
        </template>
      </div>
    </div>
  </section>

  <section class="card">
    <div class="ch">
      <h3>活跃工作项</h3>
      <span class="tag t-gray">{{ statusCounts.total }}</span>
      <span v-if="sseConnected" class="live-dot" title="已接入实时事件流自动刷新" aria-hidden="true" />
    </div>
    <div class="ctx-stats small">
      <span>运行 <b>{{ statusCounts.running }}</b></span>
      <span>待打 tag <b>{{ statusCounts.awaiting }}</b></span>
      <span v-if="statusCounts.blocked" class="t-err">受阻 <b>{{ statusCounts.blocked }}</b></span>
      <span>已进池 <b>{{ statusCounts.tagged }}</b></span>
    </div>
    <div v-if="activeUnit" class="ctx-unit-bar small">
      <span><b>{{ activeUnit.name }}</b></span>
      <span class="mono muted">HEAD {{ activeUnit.head || '—' }}</span>
      <span v-if="activeUnit.headTag" class="tag t-ok">tag {{ activeUnit.headTag }}</span>
    </div>
    <p v-if="unitGateSummary" class="small muted ctx-gate">{{ unitGateSummary }}</p>
    <p v-if="!activeItems.length" class="muted small">
      {{ loading ? '正在读取项目工作项…' : '当前范围暂无工作项。' }}
    </p>
    <ul v-else class="ctx-items">
      <li v-for="item in activeItems" :key="item.pbc + '/' + item.id" class="ctx-item"
          :class="{ active: itemId && item.id === itemId && (!effectiveUnitId || item.pbc === effectiveUnitId) }">
        <div class="ctx-item-head">
          <a class="ctx-item-id mono" :href="itemWorkbenchHref(item)" :title="'在交付工作台打开 ' + item.id">{{ item.id }}</a>
          <span class="tag" :class="toneClass(cardState(item).tone)">{{ cardState(item).text }}</span>
          <span class="ctx-item-time" :title="formatLocalTime(item.status?.updatedAt || item.at)">
            {{ formatRelativeTime(item.status?.updatedAt || item.at) }}
          </span>
        </div>
        <div class="ctx-item-title">{{ item.t }}</div>
        <div class="ctx-item-sub small muted">
          <span>{{ unitById.get(item.pbc)?.name || item.pbc }}</span>
          <span v-if="itemTag(item, state.unitState)">· tag {{ itemTag(item, state.unitState) }}</span>
          <span v-else-if="item.version">· {{ item.version }}</span>
        </div>
      </li>
    </ul>
  </section>

  <section class="card">
    <div class="ch">
      <h3>Git 基线与交付</h3>
      <span v-if="lastUpdatedAt" class="small muted" :title="'上次同步 ' + formatLocalTime(lastUpdatedAt)">
        {{ formatRelativeTime(lastUpdatedAt) }}
      </span>
    </div>
    <pre v-if="gitBaseline">{{ gitBaseline }}</pre>
    <template v-else-if="baselineInfo || recentCommits.length">
      <div v-if="baselineInfo" class="ctx-baseline small">
        <div v-if="baselineInfo.branch" class="ctx-kv">
          <span>分支</span>
          <code class="mono">{{ baselineInfo.branch }}</code>
        </div>
        <div v-if="baselineInfo.commit" class="ctx-kv">
          <span>基线提交</span>
          <code class="mono" :title="baselineInfo.commit">{{ baselineInfo.commit.slice(0, 12) }}</code>
        </div>
        <div v-if="baselineInfo.behind !== undefined && baselineInfo.behind !== null" class="ctx-kv">
          <span>远端同步</span>
          <span class="tag" :class="baselineInfo.behind ? 't-warn' : 't-ok'">
            {{ baselineInfo.behind ? '落后远端' : '已对齐' }}
          </span>
        </div>
        <div v-if="baselineInfo.checkedAt" class="ctx-kv">
          <span>检查时间</span>
          <span :title="formatLocalTime(baselineInfo.checkedAt)">{{ formatRelativeTime(baselineInfo.checkedAt) }}</span>
        </div>
        <a v-if="baselineInfo.url" class="ctx-repo-link" :href="baselineInfo.url" target="_blank" rel="noreferrer">
          查看仓库 ↗
        </a>
        <p v-if="baselineInfo.checkedError" class="t-warn">{{ baselineInfo.checkedError }}</p>
      </div>
      <div v-if="recentCommits.length" class="ctx-commits small">
        <div class="ctx-subhead muted">最近原子提交</div>
        <div v-for="c in recentCommits" :key="c.no" class="ctx-commit-row">
          <code class="mono">{{ c.no }}</code>
          <span v-if="c.tag" class="tag t-ok">{{ c.tag }}</span>
          <span class="ctx-commit-msg muted">{{ c.msg || (c.digest ? c.digest.slice(0, 14) + '…' : '—') }}</span>
        </div>
      </div>
    </template>
    <p v-else class="muted small">
      {{ effectiveProjectId ? '当前项目暂未绑定 Git 基线或尚无提交记录。' : '选择左侧项目或单元后自动加载 Git 基线与提交记录。' }}
    </p>
  </section>
</template>

<style scoped>
p{ margin:0 }
h4{ font-size:inherit; margin:0 0 4px }
pre{ white-space:pre-wrap; overflow-wrap:anywhere; margin:0 }
.worker + .worker{ margin-top:8px }
.worker-row{ width:100%; justify-content:space-between; white-space:normal; text-align:left; gap:6px }
.worker-name{ overflow:hidden; text-overflow:ellipsis }
.worker-row[aria-expanded="true"]{ background:var(--bg-sel); border-color:var(--line-accent); color:var(--tx-0) }
.worker-detail{ margin-top:8px; padding:10px; background:var(--bg-inset); border:1px solid var(--line-c); border-radius:7px; display:grid; gap:5px }
.worker-detail :is(pre,p){ margin-bottom:6px }
.ctx-kv{ display:flex; align-items:center; justify-content:space-between; gap:8px; color:var(--tx-5) }
.ctx-kv b,.ctx-kv code{ color:var(--tx-2) }
.ctx-actions{ margin-top:4px; gap:6px }
.live-dot{ width:7px; height:7px; border-radius:50%; background:var(--ok); margin-left:auto; flex:none }
.ctx-stats{ display:flex; flex-wrap:wrap; gap:8px; color:var(--tx-5); margin-bottom:8px }
.ctx-stats b{ color:var(--tx-2); font-variant-numeric:tabular-nums }
.ctx-unit-bar{ display:flex; align-items:center; flex-wrap:wrap; gap:6px; padding:6px 8px; margin-bottom:8px;
  border:1px solid var(--line-e); border-radius:6px; background:var(--bg-inset) }
.ctx-gate{ margin-bottom:8px }
.ctx-items{ list-style:none; margin:0; padding:0; display:grid; gap:7px }
.ctx-item{ padding:7px 8px; border:1px solid var(--line-e); border-radius:7px; background:var(--bg-inset); display:grid; gap:3px }
.ctx-item.active{ border-color:var(--line-accent); background:var(--bg-sel) }
.ctx-item-head{ display:flex; align-items:center; gap:5px; min-width:0 }
.ctx-item-id{ font-size:11px; font-weight:600; color:var(--accent-tx2); text-decoration:none }
.ctx-item-id:hover{ text-decoration:underline }
.ctx-item-time{ margin-left:auto; font-size:10px; color:var(--tx-5); white-space:nowrap }
.ctx-item-title{ font-size:12px; color:var(--tx-2); line-height:1.4; overflow-wrap:anywhere }
.ctx-item-sub{ display:flex; flex-wrap:wrap; gap:4px; font-size:10.5px }
.ctx-baseline{ display:grid; gap:5px; margin-bottom:8px }
.ctx-repo-link{ font-size:11.5px; color:var(--info); text-decoration:none }
.ctx-repo-link:hover{ text-decoration:underline }
.ctx-commits{ display:grid; gap:5px; border-top:1px solid var(--line-e); padding-top:8px }
.ctx-subhead{ font-size:10.5px }
.ctx-commit-row{ display:flex; align-items:center; gap:6px; min-width:0 }
.ctx-commit-msg{ overflow:hidden; text-overflow:ellipsis; white-space:nowrap }
</style>
