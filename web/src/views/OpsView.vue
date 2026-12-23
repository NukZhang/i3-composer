<script setup>
// OpsView —— 运营入口（Gitee #IL2RJ6）。
//
// 这一页把项目级运营视角收口成四块：
//   1. 发布概况与 PPC 发布视图：各环境在跑版本、最近批次、失败/回滚记录，以及单元「已上线 / 待发布 / 有依赖未上线」；
//      点击单元直接进入现有发布编排页（OrchView / #IL2RJ0），不另建第二套发布页；查不到的数据显式写「判不了」，不判绿。
//   2. 成员与角色 / 基本权限管理：角色 → 可用动作（Act）矩阵配置化 + 高风险动作（生产发布）单独授权，
//      所有变更落账本事实并在本页展示「谁、何时、改了什么」的完整历史。
//   3. 配置变更记录：汇总来自账本的权限、成员、凭据/连接器、项目与平台配置变更审计。
//   4. ITSM 预留位置：显式标注「未实现」，不提供半截可用按钮。
import { computed, reactive, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import { S, currentProject, toast, refresh } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { batchStatusDisplay } from '../releaseDisplay.js';
import {
  OPS_AUDIT_FILTERS,
  auditCategoryMeta,
  buildOrchTargetForUnit,
  diffRoleActs,
  envRowDisplay,
  filterAuditRecords,
  filterPPCUnits,
  groupActCatalog,
  itsmPlaceholderState,
  ppcRuntimeDisplay,
  ppcStateDisplay,
} from '../opsPortal.js';

const opsData = ref(null);
const fallbackPerms = ref(null);
const loading = ref(false);
const loadError = ref('');

// PPC 单元与审计筛选（纯展示态）
const ppcFilter = ref('all');
const auditFilter = ref('all');

// 权限矩阵编辑态
const selectedRole = ref('BA');
const draftActs = ref([]);
const matrixReason = ref('');
const savingMatrix = ref(false);

// 高风险生产发布授权表单
const grantForm = reactive({
  targetType: 'role',
  targetId: 'SA',
  scope: 'project', // project | global
  reason: '',
});
const granting = ref(false);
const revokingKey = ref('');

// 成员登记表单
const memberForm = reactive({
  id: '',
  name: '',
  role: 'DA',
  note: '',
});
const savingMember = ref(false);
const removingMember = ref('');

const projectName = computed(() => {
  if (opsData.value?.projectName) return opsData.value.projectName;
  const p = currentProject();
  return p ? p.name : '未选项目';
});

const permissions = computed(() => opsData.value?.permissions || fallbackPerms.value || null);
const canManage = computed(() => !!permissions.value?.canManagePermissions);
const manageBlockedReason = computed(() => permissions.value?.manageBlockedReason || '权限矩阵与生产发布授权只对 SA 开放');

const releaseOverview = computed(() => opsData.value?.releaseOverview || null);
const envs = computed(() => releaseOverview.value?.envs || []);
const recentBatches = computed(() => releaseOverview.value?.recentBatches || []);
const incidents = computed(() => releaseOverview.value?.incidents || []);
const releaseSummary = computed(() => releaseOverview.value?.summary || null);

const ppcUnits = computed(() => opsData.value?.ppcUnits || []);
const ppcSummary = computed(() => opsData.value?.ppcSummary || { total: 0, online: 0, pending: 0, blockedDep: 0, unknown: 0 });
const filteredPPCUnits = computed(() => filterPPCUnits(ppcUnits.value, ppcFilter.value));

const roles = computed(() => permissions.value?.roles || []);
const actCatalog = computed(() => permissions.value?.actCatalog || []);
const groupedActs = computed(() => groupActCatalog(actCatalog.value));
const prodGrants = computed(() => permissions.value?.prodGrants || []);
const members = computed(() => permissions.value?.members || []);
const permissionHistory = computed(() => permissions.value?.history || []);
const prodAuth = computed(() => opsData.value?.prodReleaseAuth || permissions.value?.prodReleaseAuth || null);

const configAudits = computed(() => {
  if (opsData.value?.configAudits) return opsData.value.configAudits;
  return permissionHistory.value.map((h) => ({
    id: `ops:${h.seq}`,
    ledger: 'ops',
    seq: h.seq,
    at: h.at,
    actor: h.actor,
    category: h.category,
    type: h.type,
    target: h.target,
    summary: h.summary,
    reason: h.reason,
    proj: h.proj,
  }));
});
const filteredAudits = computed(() => filterAuditRecords(configAudits.value, auditFilter.value));
const itsm = computed(() => itsmPlaceholderState(opsData.value?.itsm));

const selectedRoleRow = computed(() => roles.value.find((r) => r.role === selectedRole.value) || null);
const matrixDiff = computed(() => diffRoleActs(selectedRoleRow.value?.acts || [], draftActs.value));

function syncDraftFromSelectedRole() {
  const row = selectedRoleRow.value;
  draftActs.value = row ? [...(row.acts || [])] : [];
}

watch(
  () => [selectedRole.value, permissions.value?.seq],
  () => {
    syncDraftFromSelectedRole();
  },
  { immediate: true },
);

watch(
  () => S.projId,
  (pid) => {
    if (!pid && grantForm.scope === 'project') grantForm.scope = 'global';
  },
  { immediate: true },
);

watch(
  () => grantForm.targetType,
  (t) => {
    if (t === 'role') {
      if (!['BA', 'PA', 'DA', 'SA'].includes(grantForm.targetId)) grantForm.targetId = 'SA';
    } else if (t === 'member') {
      const first = members.value[0];
      grantForm.targetId = first ? first.id : '';
    }
  },
);

let readCtrl = null;
async function load() {
  readCtrl?.abort();
  const ctrl = new AbortController();
  readCtrl = ctrl;
  loading.value = true;
  loadError.value = '';
  const proj = S.projId;
  try {
    if (proj) {
      const j = await api.projectOps(proj, ctrl.signal);
      if (readCtrl !== ctrl || proj !== S.projId) return;
      opsData.value = j;
      fallbackPerms.value = null;
    } else {
      const p = await api.opsPermissions('', ctrl.signal);
      if (readCtrl !== ctrl) return;
      opsData.value = null;
      fallbackPerms.value = p;
    }
    syncDraftFromSelectedRole();
  } catch (e) {
    if (e && e.name === 'AbortError') return;
    if (readCtrl !== ctrl) return;
    loadError.value = e.message || '读取运营数据失败';
  } finally {
    if (readCtrl === ctrl) loading.value = false;
  }
}

watch(
  () => [S.projId, S.view, S.tick, S.role],
  () => {
    if (S.view === 'ops') load();
  },
  { immediate: true },
);

function goOrch(unit) {
  const target = buildOrchTargetForUnit(S.projId, unit);
  if (target.projId) S.projId = target.projId;
  if (target.pbcId) S.pbcId = target.pbcId;
  S.view = target.view;
}

function toggleDraftAct(actMeta) {
  if (!canManage.value) return;
  if (selectedRole.value === 'SA' && actMeta.protectedForSA) return;
  const idx = draftActs.value.indexOf(actMeta.act);
  if (idx >= 0) draftActs.value.splice(idx, 1);
  else draftActs.value.push(actMeta.act);
}

async function saveRoleMatrix() {
  if (!canManage.value || !matrixDiff.value.changed || savingMatrix.value) return;
  savingMatrix.value = true;
  try {
    await api.updateOpsRolePolicy(selectedRole.value, {
      acts: [...draftActs.value],
      reason: matrixReason.value.trim(),
      expectedSeq: permissions.value?.seq || 0,
    });
    toast(`已更新角色 ${selectedRole.value} 的权限矩阵并落账`, 'ok');
    matrixReason.value = '';
    await load();
    refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    savingMatrix.value = false;
  }
}

async function submitGrantProdRelease() {
  if (!canManage.value || granting.value) return;
  if (!grantForm.targetId) {
    toast('请先选择授权对象', 'err');
    return;
  }
  granting.value = true;
  try {
    const proj = grantForm.scope === 'project' && S.projId ? S.projId : '';
    await api.grantProdRelease({
      targetType: grantForm.targetType,
      targetId: grantForm.targetId,
      proj,
      reason: grantForm.reason.trim(),
    });
    toast('已授予生产发布单独授权并写入账本', 'ok');
    grantForm.reason = '';
    await load();
    refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    granting.value = false;
  }
}

function grantRowKey(g) {
  return `${g.targetType}|${g.targetId}|${g.proj || ''}`;
}

async function revokeGrant(g) {
  if (!canManage.value || revokingKey.value) return;
  const label = g.targetType === 'role' ? `角色 ${g.targetId}` : `成员 ${g.targetName || g.targetId}`;
  if (!window.confirm(`撤销 ${label} 的生产发布单独授权？撤销后将立即失去生产发布权限。`)) return;
  revokingKey.value = grantRowKey(g);
  try {
    await api.revokeProdRelease({
      targetType: g.targetType,
      targetId: g.targetId,
      proj: g.proj || '',
      reason: '运营页手动撤销生产发布授权',
    });
    toast(`已撤销 ${label} 的生产发布授权`, 'ok');
    await load();
    refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    revokingKey.value = '';
  }
}

async function submitMember() {
  if (!canManage.value || savingMember.value) return;
  if (!memberForm.id.trim() || !memberForm.name.trim()) {
    toast('请填写成员 ID 与姓名', 'err');
    return;
  }
  savingMember.value = true;
  try {
    await api.upsertOpsMember({
      id: memberForm.id.trim(),
      name: memberForm.name.trim(),
      role: memberForm.role,
      note: memberForm.note.trim(),
    });
    toast(`已登记成员 ${memberForm.name.trim()}（${memberForm.role}）`, 'ok');
    memberForm.id = '';
    memberForm.name = '';
    memberForm.note = '';
    await load();
    refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    savingMember.value = false;
  }
}

async function removeMember(m) {
  if (!canManage.value || removingMember.value) return;
  if (!window.confirm(`移除成员 ${m.name}（${m.id}）？其成员级生产发布授权也将一并失效。`)) return;
  removingMember.value = m.id;
  try {
    await api.removeOpsMember(m.id, '运营页移除成员');
    toast(`已移除成员 ${m.name}`, 'ok');
    await load();
    refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    removingMember.value = '';
  }
}

function targetText(t) {
  return ({ gitlab: 'GitLab', ssh: '远端 SSH', local: '本机进程' })[t] || '无目标';
}

function shortDigest(d) {
  return d ? d.slice(0, 12) : '—';
}

function kindText(k) {
  return k === 'agent' ? 'Agent' : k === 'hybrid' ? 'PBC + Agent' : 'PBC';
}

function actLabel(actId) {
  const found = actCatalog.value.find((a) => a.act === actId);
  return found ? found.label : actId;
}
</script>

<template>
  <PageHeader
    title="运营"
    sub="项目发布概况、PPC 发布单元视图、成员角色与权限矩阵、高风险生产发布单独授权与配置变更审计。"
  >
    <span class="tag t-info" style="font-size: 9px">{{ projectName }}</span>
    <button v-if="S.projId" class="btn small" style="margin-left: 6px" data-testid="ops-go-orch" @click="goOrch(null)">
      <span v-html="icon('layers', 12)" /> 前往发布编排
    </button>
    <button class="btn small" style="margin-left: 6px" :disabled="loading" @click="load">
      <span v-html="icon('refresh', 12)" /> 刷新
    </button>
  </PageHeader>

  <p v-if="loadError" class="card small t-err" role="alert" data-testid="ops-load-error">
    读取运营数据失败：{{ loadError }}
  </p>

  <div v-if="loading && !opsData && !fallbackPerms" class="card">
    <div class="empty">正在读取运营视图…</div>
  </div>

  <!-- 块 1：发布概况 & PPC 发布视图 -->
  <section class="ops-section" data-testid="ops-release-overview">
    <div v-if="!S.projId" class="card" style="border-style: dashed">
      <div class="ch"><span v-html="icon('cloud')" /><h3>发布概况</h3></div>
      <div class="small muted">请先在左侧选择一个项目，这里才会聚合该项目的各环境在跑版本、批次记录与 PPC 发布状态。</div>
    </div>

    <template v-else-if="releaseOverview">
      <div class="card">
        <div class="ch">
          <span v-html="icon('cloud')" /><h3>发布概况 · 各环境在跑版本</h3>
          <span class="spacer" />
          <span class="small muted">数据来自账本与执行侧读时对账；缺少证据显式标「判不了」，不判绿</span>
        </div>

        <div v-if="releaseSummary" class="ops-kpis" data-testid="ops-release-kpis">
          <div class="ops-kpi">
            <span class="small muted">在线环境</span>
            <b style="color: var(--ok)">{{ releaseSummary.envOnline }}</b>
          </div>
          <div class="ops-kpi">
            <span class="small muted">进程已不在</span>
            <b :style="{ color: releaseSummary.envDead ? 'var(--err-2)' : 'var(--tx-6)' }">{{ releaseSummary.envDead }}</b>
          </div>
          <div class="ops-kpi">
            <span class="small muted">判不了</span>
            <b style="color: var(--tx-8)">{{ releaseSummary.envUnknown }}</b>
          </div>
          <div class="ops-kpi">
            <span class="small muted">总批次数</span>
            <b>{{ releaseSummary.batchTotal }}</b>
          </div>
          <div class="ops-kpi">
            <span class="small muted">失败 / 回滚</span>
            <b :style="{ color: (releaseSummary.failedCount + releaseSummary.rolledbackCount) ? 'var(--warn-2)' : 'var(--tx-6)' }">
              {{ releaseSummary.failedCount }} / {{ releaseSummary.rolledbackCount }}
            </b>
          </div>
        </div>

        <div class="ops-env-table" data-testid="ops-env-table">
          <div class="ops-env-row ops-env-head">
            <span>环境</span><span>目标</span><span>在跑单元与 tag</span><span>digest</span><span>批次</span><span>健康状态</span><span>更新与批次状态</span>
          </div>
          <div v-for="row in envs" :key="row.env" class="ops-env-row" :data-ops-env="row.env">
            <span class="tag" :class="row.env === '生产' ? 't-warn' : 't-info'" style="font-size: 9px">{{ row.env }}</span>
            <span class="small muted">{{ targetText(row.target) }}</span>
            <span class="small">
              <template v-if="(row.units || []).length">
                <span v-for="(u, i) in row.units" :key="u.id">
                  {{ i ? '；' : '' }}{{ u.name }} <span class="mono muted">{{ u.tag || '—' }}</span>
                </span>
              </template>
              <span v-else class="muted">没有在跑的单元</span>
            </span>
            <span class="mono small muted">
              <template v-if="(row.units || []).length">{{ shortDigest(row.units[0].digest) }}<span v-if="row.units.length > 1"> +{{ row.units.length - 1 }}</span></template>
              <span v-else>—</span>
            </span>
            <span class="mono small muted">{{ row.batchId || '—' }}</span>
            <span>
              <span class="tag" :class="envRowDisplay(row).healthTone" style="font-size: 9px" data-testid="ops-env-health">
                {{ envRowDisplay(row).healthText }}
              </span>
              <div v-if="envRowDisplay(row).reason" class="small muted" style="margin-top: 2px">{{ envRowDisplay(row).reason }}</div>
            </span>
            <span class="small muted">{{ row.at || '—' }}<span v-if="row.status"> · {{ envRowDisplay(row).statusText }}</span></span>
          </div>
        </div>
      </div>

      <!-- PPC 发布概况视图：已上线 / 待发布 / 有依赖未上线 / 判不了，点击直达现有发布编排页 -->
      <div class="card" data-testid="ops-ppc-units">
        <div class="ch">
          <span v-html="icon('layers')" /><h3>PPC 发布概况</h3>
          <span class="spacer" />
          <span class="small muted">点击单元进入现有「发布编排」页执行发版，不另建发布页面</span>
        </div>

        <div class="row wrap" style="gap: 6px; margin-bottom: 10px">
          <button class="btn small" :class="{ primary: ppcFilter === 'all' }" @click="ppcFilter = 'all'">全部 {{ ppcSummary.total }}</button>
          <button class="btn small" :class="{ primary: ppcFilter === 'online' }" @click="ppcFilter = 'online'">已上线 {{ ppcSummary.online }}</button>
          <button class="btn small" :class="{ primary: ppcFilter === 'pending' }" @click="ppcFilter = 'pending'">待发布 {{ ppcSummary.pending }}</button>
          <button class="btn small" :class="{ primary: ppcFilter === 'blocked_dep' }" @click="ppcFilter = 'blocked_dep'">有依赖未上线 {{ ppcSummary.blockedDep }}</button>
          <button v-if="ppcSummary.unknown" class="btn small" :class="{ primary: ppcFilter === 'unknown' }" @click="ppcFilter = 'unknown'">判不了 {{ ppcSummary.unknown }}</button>
        </div>

        <div v-if="!filteredPPCUnits.length" class="small muted">当前筛选条件下没有交付单元。</div>
        <table v-else class="tb">
          <thead>
            <tr>
              <th style="width: 160px">单元</th>
              <th style="width: 72px">类型</th>
              <th style="width: 96px">当前 tag</th>
              <th style="width: 118px">发布状态</th>
              <th style="width: 112px">运行态健康</th>
              <th>说明与依赖情况</th>
              <th style="width: 106px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="u in filteredPPCUnits" :key="u.id" :data-ops-unit="u.id">
              <td>
                <button type="button" class="ops-link" @click="goOrch(u)">{{ u.name }}</button>
                <div class="mono small muted">{{ u.id }}</div>
              </td>
              <td><span class="tag" :class="u.kind === 'agent' ? 't-purple' : 't-info'" style="font-size: 9px">{{ kindText(u.kind) }}</span></td>
              <td class="mono small">{{ u.tag || '—' }}</td>
              <td>
                <span class="tag" :class="ppcStateDisplay(u).tone" style="font-size: 9px" data-testid="ops-ppc-state">
                  {{ ppcStateDisplay(u).text }}
                </span>
              </td>
              <td>
                <span class="tag" :class="ppcRuntimeDisplay(u).tone" style="font-size: 9px" :title="ppcRuntimeDisplay(u).reason">
                  {{ ppcRuntimeDisplay(u).text }}
                </span>
              </td>
              <td class="small">
                <div>{{ u.detail || '—' }}</div>
                <div v-if="!u.depKnown" class="small muted" style="margin-top: 2px">{{ u.depReason || '蓝图未登记依赖，依赖状态判不了' }}</div>
                <div v-else-if="(u.unmetDeps || []).length" class="small" style="color: var(--warn-2); margin-top: 2px">
                  未上线依赖：{{ u.unmetDeps.map((d) => d.name).join('、') }}
                </div>
              </td>
              <td>
                <button type="button" class="btn tiny" data-testid="ops-unit-to-orch" @click="goOrch(u)">去发布编排</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- 最近批次与失败/回滚记录 -->
      <div class="ops-split-grid">
        <div class="card" style="margin: 0" data-testid="ops-recent-batches">
          <div class="ch">
            <span v-html="icon('git')" /><h3>最近发布批次</h3>
            <span class="spacer" />
            <span class="small muted">{{ recentBatches.length }} 条</span>
          </div>
          <div v-if="!recentBatches.length" class="small muted">账本里还没有发布批次。</div>
          <div v-for="b in recentBatches" :key="b.id" class="ops-list-row">
            <div class="row wrap" style="gap: 6px; align-items: center">
              <span class="mono small">{{ b.id }}</span>
              <span class="tag" :class="b.env === '生产' ? 't-warn' : 't-info'" style="font-size: 9px">{{ b.env }}</span>
              <span class="tag" :class="batchStatusDisplay(b).cls" style="font-size: 9px">{{ batchStatusDisplay(b).text }}</span>
              <span class="spacer" />
              <span class="small muted">{{ b.by }} · {{ b.at }}</span>
            </div>
            <div class="small muted" style="margin-top: 3px">
              {{ (b.units || []).map((u) => `${u.name} ${u.tag || '—'}`).join('；') }}
              <span v-if="b.sourceBatch"> · 晋级自 {{ b.sourceBatch }}</span>
            </div>
          </div>
        </div>

        <div class="card" style="margin: 0" data-testid="ops-incidents">
          <div class="ch">
            <span v-html="icon('alert')" /><h3>失败与回滚记录</h3>
            <span class="spacer" />
            <span class="small muted">{{ incidents.length }} 条</span>
          </div>
          <div v-if="!incidents.length" class="small muted">当前项目没有失败或回滚批次记录。</div>
          <div v-for="b in incidents" :key="'inc-' + b.id" class="ops-list-row">
            <div class="row wrap" style="gap: 6px; align-items: center">
              <span class="mono small">{{ b.id }}</span>
              <span class="tag t-info" style="font-size: 9px">{{ b.env }}</span>
              <span class="tag t-err" style="font-size: 9px">{{ b.status === 'rolledback' ? '已回滚' : '发布失败' }}</span>
              <span class="spacer" />
              <span class="small muted">{{ b.rollbackAt || b.at }}</span>
            </div>
            <div v-if="b.reason" class="small" style="color: var(--err-2); margin-top: 3px">{{ b.reason }}</div>
            <div v-else-if="b.rollbackBy" class="small muted" style="margin-top: 3px">由 {{ b.rollbackBy }} 执行整批回滚</div>
          </div>
        </div>
      </div>
    </template>
  </section>

  <!-- 块 2：成员与角色 / 基本权限管理 + 高风险生产发布单独授权 -->
  <section v-if="permissions" class="ops-section" data-testid="ops-permissions">
    <div v-if="!canManage" class="perm-note" data-testid="ops-manage-readonly">
      <span v-html="icon('lock', 12)" /> {{ manageBlockedReason }}。当前会话仅可查看权限配置与变更历史。
    </div>

    <!-- 2A：高风险动作单独授权（生产发布） -->
    <div class="card" data-testid="ops-prod-release-auth">
      <div class="ch">
        <span v-html="icon('shield')" /><h3>高风险动作单独授权 · 生产发布</h3>
        <span class="spacer" />
        <span class="tag" :class="prodAuth && prodAuth.allowed ? 't-ok' : 't-warn'" style="font-size: 9px">
          {{ prodAuth && prodAuth.allowed ? '当前角色已授权' : '当前角色未授权' }}
        </span>
      </div>
      <div class="small muted" style="margin-bottom: 8px; line-height: 1.65">
        生产环境发布不随默认角色权限开放，必须由 SA 单独授予并写入账本；未授权时编排页按钮禁用且接口返回 403（不落任何账本事实）。
        当前工作台按角色会话归因，对成员授权时同步对该成员所属角色生效，成员移除或撤销授权后立即失效。
      </div>
      <div v-if="prodAuth && !prodAuth.allowed" class="ops-warn-box small" data-testid="ops-current-prod-status">
        {{ prodAuth.reason }}
      </div>
      <div v-else-if="prodAuth && prodAuth.allowed" class="ops-ok-box small" data-testid="ops-current-prod-status">
        当前角色 {{ permissions.currentRole }} 已获得生产发布单独授权（{{ prodAuth.scope === 'project' ? '本项目' : '全工作空间' }} · {{ prodAuth.target }} · 由 {{ prodAuth.grantBy }} 于 {{ prodAuth.grantAt }} 授予）。
      </div>

      <table v-if="prodGrants.length" class="tb" style="margin-top: 8px" data-testid="ops-prod-grants-table">
        <thead>
          <tr>
            <th>授权对象</th>
            <th style="width: 110px">生效范围</th>
            <th style="width: 140px">授权人 / 时间</th>
            <th>原因</th>
            <th style="width: 96px">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="g in prodGrants" :key="grantRowKey(g)">
            <td class="small">
              <b>{{ g.targetType === 'role' ? `角色 ${g.targetId}` : `成员 ${g.targetName || g.targetId}` }}</b>
              <span v-if="g.targetType === 'member'" class="muted">（{{ g.targetId }} · {{ g.role }}）</span>
            </td>
            <td><span class="tag t-info" style="font-size: 9px">{{ g.proj ? `项目 ${g.proj}` : '全工作空间' }}</span></td>
            <td class="small muted">{{ g.grantedBy }} · {{ g.grantedAt }}</td>
            <td class="small muted">{{ g.reason || '—' }}</td>
            <td>
              <button
                type="button"
                class="btn tiny"
                :disabled="!canManage || revokingKey === grantRowKey(g)"
                :title="canManage ? '撤销此生产发布授权' : manageBlockedReason"
                data-testid="ops-revoke-prod-grant"
                @click="revokeGrant(g)"
              >{{ revokingKey === grantRowKey(g) ? '撤销中…' : '撤销授权' }}</button>
            </td>
          </tr>
        </tbody>
      </table>
      <div v-else class="small muted" style="margin-top: 8px">当前没有任何生效的生产发布单独授权，所有角色均无法触发生产发布。</div>

      <form v-if="canManage" class="ops-inline-form" data-testid="ops-grant-prod-form" @submit.prevent="submitGrantProdRelease">
        <div class="field" style="margin: 0">
          <label>对象类型</label>
          <select v-model="grantForm.targetType" style="width: 108px">
            <option value="role">角色</option>
            <option value="member">成员</option>
          </select>
        </div>
        <div class="field" style="margin: 0">
          <label>授权对象</label>
          <select v-if="grantForm.targetType === 'role'" v-model="grantForm.targetId" style="width: 140px">
            <option v-for="r in roles" :key="r.role" :value="r.role">{{ r.name }}</option>
          </select>
          <select v-else v-model="grantForm.targetId" style="width: 170px">
            <option v-if="!members.length" value="">请先登记成员</option>
            <option v-for="m in members" :key="m.id" :value="m.id">{{ m.name }}（{{ m.role }}）</option>
          </select>
        </div>
        <div class="field" style="margin: 0">
          <label>生效范围</label>
          <select v-model="grantForm.scope" style="width: 136px">
            <option v-if="S.projId" value="project">仅当前项目</option>
            <option value="global">全工作空间</option>
          </select>
        </div>
        <div class="field" style="margin: 0; flex: 1 1 200px">
          <label>授权原因</label>
          <input v-model="grantForm.reason" maxlength="200" placeholder="例如：发版窗口指定值班人" />
        </div>
        <button type="submit" class="btn small primary" :disabled="granting || !grantForm.targetId" data-testid="ops-grant-prod-submit">
          {{ granting ? '授予中…' : '授予生产发布权限' }}
        </button>
      </form>
    </div>

    <!-- 2B：角色 → 可用动作（Act）权限矩阵 -->
    <div class="card" data-testid="ops-role-matrix">
      <div class="ch">
        <span v-html="icon('users')" /><h3>角色权限矩阵（Act 配置化）</h3>
        <span class="spacer" />
        <span class="small muted">账本序号 #{{ permissions.seq }} · 修改即落账并实时生效</span>
      </div>

      <div class="row wrap" style="gap: 6px; margin-bottom: 10px">
        <button
          v-for="r in roles"
          :key="r.role"
          type="button"
          class="btn small"
          :class="{ primary: selectedRole === r.role }"
          :data-ops-role-tab="r.role"
          @click="selectedRole = r.role"
        >
          {{ r.name }}
          <span class="mono" style="margin-left: 4px; opacity: 0.85">{{ (r.acts || []).length }}</span>
          <span v-if="r.custom" class="tag t-info" style="font-size: 8.5px; margin-left: 4px">已定制</span>
        </button>
      </div>

      <div class="ops-matrix-groups">
        <div v-for="grp in groupedActs.groups" :key="grp.group" class="ops-matrix-group">
          <div class="ops-matrix-group-title">{{ grp.group }}</div>
          <label
            v-for="item in grp.items"
            :key="item.act"
            class="ops-act-item"
            :class="{ disabled: !canManage || (selectedRole === 'SA' && item.protectedForSA) }"
            :title="selectedRole === 'SA' && item.protectedForSA ? 'SA 必须保留此基础管理权限，防止锁死' : ''"
          >
            <input
              type="checkbox"
              :checked="draftActs.includes(item.act)"
              :disabled="!canManage || (selectedRole === 'SA' && item.protectedForSA)"
              @change="toggleDraftAct(item)"
            />
            <span class="small">{{ item.label }}</span>
            <span class="mono small muted">{{ item.act }}</span>
          </label>
        </div>
      </div>

      <div v-if="groupedActs.highRisk.length" class="small muted" style="margin-top: 8px">
        高风险动作（{{ groupedActs.highRisk.map((x) => `${x.label} / ${x.act}`).join('、') }}）不在此常规矩阵内配置，需使用上方「高风险动作单独授权」。
      </div>

      <div v-if="canManage" class="row wrap" style="gap: 8px; margin-top: 10px; align-items: center">
        <input v-model="matrixReason" maxlength="200" placeholder="变更说明（可选，例如：收紧 BA 打标权限）" style="flex: 1 1 240px" />
        <span v-if="matrixDiff.changed" class="small" style="color: var(--accent-tx2)">
          <template v-if="matrixDiff.added.length">+{{ matrixDiff.added.map(actLabel).join('、') }}</template>
          <template v-if="matrixDiff.added.length && matrixDiff.removed.length"> · </template>
          <template v-if="matrixDiff.removed.length">-{{ matrixDiff.removed.map(actLabel).join('、') }}</template>
        </span>
        <button
          type="button"
          class="btn small primary"
          :disabled="!matrixDiff.changed || savingMatrix"
          data-testid="ops-save-matrix"
          @click="saveRoleMatrix"
        >{{ savingMatrix ? '保存中…' : `保存 ${selectedRole} 权限变更` }}</button>
      </div>
    </div>

    <!-- 2C：成员与角色 + 权限变更历史 -->
    <div class="ops-split-grid">
      <div class="card" style="margin: 0" data-testid="ops-members">
        <div class="ch">
          <span v-html="icon('users')" /><h3>成员与角色</h3>
          <span class="spacer" />
          <span class="small muted">{{ members.length }} 名在册成员</span>
        </div>

        <table v-if="members.length" class="tb">
          <thead>
            <tr>
              <th>成员</th>
              <th style="width: 72px">角色</th>
              <th>备注</th>
              <th style="width: 68px"></th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="m in members" :key="m.id" :data-ops-member="m.id">
              <td class="small">
                <b>{{ m.name }}</b>
                <div class="mono small muted">{{ m.id }}</div>
              </td>
              <td><span class="tag t-info" style="font-size: 9px">{{ m.role }}</span></td>
              <td class="small muted">{{ m.note || '—' }}</td>
              <td>
                <button
                  type="button"
                  class="btn tiny"
                  :disabled="!canManage || removingMember === m.id"
                  :title="canManage ? '移除成员' : manageBlockedReason"
                  @click="removeMember(m)"
                >移除</button>
              </td>
            </tr>
          </tbody>
        </table>
        <div v-else class="small muted">尚未登记具名成员；当前仅使用内置四个演示角色席位（BA / PA / DA / SA）。</div>

        <form v-if="canManage" class="ops-inline-form" style="margin-top: 10px" data-testid="ops-member-form" @submit.prevent="submitMember">
          <input v-model="memberForm.id" maxlength="32" placeholder="成员 ID（如 zhangsan）" style="width: 140px" />
          <input v-model="memberForm.name" maxlength="40" placeholder="姓名" style="width: 110px" />
          <select v-model="memberForm.role" style="width: 106px">
            <option v-for="r in roles" :key="'mr-' + r.role" :value="r.role">{{ r.name }}</option>
          </select>
          <input v-model="memberForm.note" maxlength="120" placeholder="职责备注（可选）" style="flex: 1 1 130px" />
          <button type="submit" class="btn small primary" :disabled="savingMember">登记 / 更新</button>
        </form>
      </div>

      <div class="card" style="margin: 0" data-testid="ops-permission-history">
        <div class="ch">
          <span v-html="icon('clock')" /><h3>权限变更历史</h3>
          <span class="spacer" />
          <span class="small muted">谁 · 何时 · 改了什么（{{ permissionHistory.length }} 条）</span>
        </div>
        <div v-if="!permissionHistory.length" class="small muted">暂无权限或成员变更记录。</div>
        <div v-for="h in permissionHistory" :key="'ph-' + h.seq" class="ops-list-row" data-testid="ops-perm-history-row">
          <div class="row wrap" style="gap: 6px; align-items: center">
            <span class="tag" :class="auditCategoryMeta(h.category).tone" style="font-size: 9px">{{ auditCategoryMeta(h.category).label }}</span>
            <span class="small" style="font-weight: 600">{{ h.actor }}</span>
            <span class="small muted">{{ h.at }}</span>
            <span class="spacer" />
            <span class="mono small muted">#{{ h.seq }}</span>
          </div>
          <div class="small" style="margin-top: 3px">{{ h.summary }}</div>
          <div v-if="h.reason" class="small muted" style="margin-top: 2px">说明：{{ h.reason }}</div>
        </div>
      </div>
    </div>
  </section>

  <!-- 块 3：配置变更记录（全账本审计） -->
  <section class="ops-section">
    <div class="card" data-testid="ops-config-audits">
      <div class="ch">
        <span v-html="icon('list')" /><h3>配置变更记录</h3>
        <span class="spacer" />
        <span class="small muted">聚合 ops / integrations / projects / agents 账本事实，不回显凭据明文</span>
      </div>

      <div class="row wrap" style="gap: 6px; margin-bottom: 10px">
        <button
          v-for="f in OPS_AUDIT_FILTERS"
          :key="f.key"
          type="button"
          class="btn small"
          :class="{ primary: auditFilter === f.key }"
          @click="auditFilter = f.key"
        >{{ f.label }}</button>
      </div>

      <div v-if="!filteredAudits.length" class="small muted">当前筛选条件下暂无配置变更记录。</div>
      <table v-else class="tb">
        <thead>
          <tr>
            <th style="width: 148px">时间</th>
            <th style="width: 68px">操作人</th>
            <th style="width: 112px">类别</th>
            <th style="width: 156px">对象</th>
            <th>变更内容与说明</th>
            <th style="width: 116px">账本出处</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="rec in filteredAudits" :key="rec.id">
            <td class="mono small muted">{{ rec.at || '—' }}</td>
            <td class="small">{{ rec.actor || '—' }}</td>
            <td><span class="tag" :class="auditCategoryMeta(rec.category).tone" style="font-size: 9px">{{ auditCategoryMeta(rec.category).label }}</span></td>
            <td class="small">{{ rec.target }}</td>
            <td class="small">
              <div>{{ rec.summary }}</div>
              <div v-if="rec.reason" class="small muted">{{ rec.reason }}</div>
            </td>
            <td class="mono small muted">{{ rec.ledger }}#{{ rec.seq }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>

  <!-- 块 4：ITSM 预留位置（本期明确未实现，禁止任何半截可用按钮） -->
  <section class="ops-section">
    <div class="card ops-itsm-card" data-testid="ops-itsm-placeholder">
      <div class="ch">
        <span v-html="icon('lock')" /><h3>{{ itsm.title }}</h3>
        <span class="spacer" />
        <span class="tag t-gray" style="font-size: 9.5px" data-testid="ops-itsm-status">{{ itsm.statusText }}</span>
      </div>
      <p class="small muted" style="margin: 0 0 10px; line-height: 1.7">{{ itsm.note }}</p>
      <div class="ops-itsm-grid">
        <div v-for="m in itsm.reservedModules" :key="m.key" class="ops-itsm-tile" aria-disabled="true">
          <span class="small" style="color: var(--tx-6)">{{ m.label }}</span>
          <span class="tag t-gray" style="font-size: 9px">{{ m.status }}</span>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.ops-section { margin-bottom: 10px; }
.ops-kpis {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(110px, 1fr));
  gap: 8px;
  margin-bottom: 10px;
}
.ops-kpi {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 8px 10px;
  border: 1px solid var(--line-e);
  border-radius: 7px;
  background: var(--bg-el);
}
.ops-kpi b { font-size: 16px; font-variant-numeric: tabular-nums; color: var(--tx-2); }
.ops-env-row {
  display: grid;
  grid-template-columns: 60px 80px minmax(0, 1.5fr) 116px 124px minmax(110px, 0.9fr) minmax(110px, 0.85fr);
  gap: 8px;
  align-items: start;
  padding: 6px 0;
  border-bottom: 1px solid var(--line-e);
}
.ops-env-row:last-child { border-bottom: 0; }
.ops-env-head { color: var(--tx-11); font-size: 10px; padding-bottom: 4px; }
@media (max-width: 1200px) {
  .ops-env-row { grid-template-columns: 60px 76px minmax(0, 1.4fr) 108px minmax(100px, 0.9fr); }
  .ops-env-row > :nth-child(4),
  .ops-env-row > :nth-child(7) { display: none; }
}
.ops-link {
  border: 0;
  background: transparent;
  color: var(--accent-tx2);
  font-size: 12.5px;
  font-weight: 600;
  cursor: pointer;
  padding: 0;
  text-align: left;
}
.ops-link:hover { text-decoration: underline; }
.ops-split-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 9px;
  margin-bottom: 9px;
}
@media (max-width: 1080px) {
  .ops-split-grid { grid-template-columns: minmax(0, 1fr); }
}
.ops-list-row {
  padding: 7px 0;
  border-bottom: 1px solid var(--line-e);
}
.ops-list-row:last-child { border-bottom: 0; }
.ops-warn-box {
  padding: 8px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-warn2);
  background: var(--bg-warn-soft);
  color: var(--warn-2);
  line-height: 1.6;
}
.ops-ok-box {
  padding: 8px 10px;
  border-radius: 7px;
  border: 1px solid color-mix(in srgb, var(--ok) 45%, transparent);
  background: var(--bg-el);
  color: var(--tx-3);
  line-height: 1.6;
}
.ops-inline-form {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: flex-end;
  margin-top: 10px;
  padding-top: 10px;
  border-top: 1px dashed var(--line-a);
}
.ops-matrix-groups {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(230px, 1fr));
  gap: 8px;
}
.ops-matrix-group {
  border: 1px solid var(--line-e);
  border-radius: 7px;
  padding: 8px 10px;
  background: var(--bg-el);
}
.ops-matrix-group-title {
  font-size: 10.5px;
  font-weight: 600;
  color: var(--tx-8);
  margin-bottom: 6px;
}
.ops-act-item {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 3px 0;
  cursor: pointer;
}
.ops-act-item.disabled { opacity: 0.7; cursor: not-allowed; }
.ops-act-item .mono { margin-inline-start: auto; font-size: 10px; }
.ops-itsm-card { border-style: dashed; }
.ops-itsm-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(170px, 1fr));
  gap: 8px;
}
.ops-itsm-tile {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 10px;
  border: 1px dashed var(--line-i);
  border-radius: 7px;
  background: var(--bg-el);
  cursor: default;
  user-select: none;
}
</style>
