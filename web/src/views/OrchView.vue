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
}
watch(
  () => [S.projId, S.view, S.tick],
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
const canRelease = computed(() => selected.value.length > 0 && blocked.value.length === 0 && !remoteMixed.value);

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

// 批次状态：账本里是什么就是什么；failed / superseded 不再被画成绿色「已上线」。
function batchText(b) {
  // active 只代表「账本上是这一批在上」，不代表进程还活着——是否在线由 live 标签单独说（#29）。
  if (b.status === 'pending' && b.remote?.provider === 'ssh') return '远端 SIT 部署中';
  if (b.status === 'pending' && b.remote?.verificationPending) return '等待核对 SIT';
  if (b.status === 'pending') return b.remote?.pipelineId ? 'GitLab 发布中' : b.remote?.commitSha ? '等待 GitLab 流水线' : '等待同步源码';
  return ({ active: '已发布', rolledback: '已回滚', failed: '发布失败', superseded: '已替换' })[b.status] || b.status;
}
function batchCls(b) {
  return ({ active: 't-ok', pending: 't-warn', rolledback: 't-err', failed: 't-err' })[b.status] || 't-gray';
}
// 只有 active 且没回滚的批次还能「整批回滚」；失败批次已收过进程，不需要再回滚。
function canRollback(b) {
  if (!b.remote) return b.status === 'active' || b.status === 'failed';
  if (b.remote.provider === 'ssh') return b.status === 'active';
  return b.status === 'active' && data.value.batches.some((prior) => prior.status === 'superseded' &&
    prior.remote && prior.units[0]?.id === b.units[0]?.id);
}
function hasURL(b) {
  return (b.units || []).some((u) => u.url);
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
  if (!canRelease.value || blueprintBlocked.value) return;
  preview.value = false;
  busy.value = true;
  try {
    const b = await api.release(S.projId, { env: env.value, mode: mode.value, units: selected.value.map((u) => u.id) });
    toast(b.status === 'pending'
      ? '批次 ' + b.id + ' 已排队'
      : '批次 ' + b.id + ' 已发布到 ' + b.env + ' · 锁定 ' + b.units.length + ' 个 tag', 'ok');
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
          <select v-model="mode" class="bug-sev" style="flex: 1; font-size: 11px">
            <option value="full">全量</option>
            <!-- 灰度还没接（#23）：标成不可选并写明原因，别让人以为自己选了一个有区别的方式。 -->
            <option value="gray" disabled>灰度（还没接，请用全量）</option>
          </select>
        </div>
        <div class="small muted" style="margin: -3px 0 9px 40px">灰度按比例分批放量还没实现，现在只有全量。</div>
        <div v-for="u in selected" :key="'r-' + u.id" class="small" style="padding: 3px 0">
          <span :style="{ color: u.ready ? 'var(--ok)' : 'var(--err)' }">{{ u.ready ? '✓' : '✕' }}</span>
          {{ u.name }}
          <span class="muted">{{ u.ready ? (u.tag) : (u.reason || '未就绪') }}</span>
        </div>
        <button class="btn primary" style="width: 100%; margin-top: 10px" :disabled="!canRelease || blueprintBlocked || !can('tag') || busy" @click="preview = true">
          <span v-html="icon('cloud', 12)" /> 发布本批次（{{ selected.length }} 个单元）
        </button>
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
        <span class="tag t-gray" style="font-size: 9px" :title="b.mode === 'gray' ? '这是早期批次留下的记录：当时灰度没有真正分批放量' : ''">{{ b.mode === 'gray' ? '灰度（未开放）' : '全量' }}</span>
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
        <!-- 状态只说账本里的结论；进程在不在由 live 单独说（#29：以前旧批次明明已经死了还写「已上线」） -->
        <span class="tag" :class="batchCls(b)" style="font-size: 9px">{{ batchText(b) }}</span>
        <span v-if="b.status === 'active' && hasURL(b)" class="tag" :class="liveOf(b) ? 't-ok' : 't-err'" style="font-size: 9px">{{ liveOf(b) ? '进程在线' : '进程不在' }}</span>
        <span v-if="b.reason" class="small" style="color:var(--err-2); flex: 1 0 100%">{{ b.reason }}</span>
        <span class="small muted">{{ b.by }} · {{ b.at }}</span>
        <button class="btn small" v-if="canRollback(b) && can('tag')" :disabled="busy" @click="rollback(b)">整批回滚</button>
      </div>
    </div>

    <div v-if="preview" class="mbox-bg" @click.self="preview = false">
      <div class="card mbox orch-mbox">
        <div class="ch"><h3>确认发布 · {{ env }}</h3></div>
        <div class="small muted" style="margin-bottom: 8px">这一批会锁住以下 tag 与 digest，生成后不可改；没勾的单元不在其中。</div>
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
          <button class="btn small primary" :disabled="busy" @click="doRelease">发布</button>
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
.mbox-bg { position: fixed; inset: 0; background: rgba(0,0,0,.45); display: flex; align-items: center; justify-content: center; z-index: 50; }
</style>
