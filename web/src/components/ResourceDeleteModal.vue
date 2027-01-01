<script setup>
import { computed, onUnmounted, ref, watch } from 'vue';
import { api } from '../api.js';
import { icon } from '../icons.js';
import {
  S,
  afterProjectDeleted,
  afterUnitPurged,
  closeResourceDeleteModal,
  refresh,
  toast,
} from '../store.js';

const modal = computed(() => S.deleteModal);
const isOpen = computed(() => Boolean(modal.value && modal.value.targetType && modal.value.targetId));
const isProject = computed(() => modal.value?.targetType === 'project');

const phase = ref('loading'); // loading | confirm | running | failed
const plan = ref(null);
const job = ref(null);
const loadErr = ref('');
const actionErr = ref('');
const confirmInput = ref('');
const confirmDeleteRepos = ref(false);
const forceSkipAck = ref(false);

let pollTimer = null;

function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
}

onUnmounted(stopPolling);

const targetName = computed(() =>
  String(plan.value?.targetName || modal.value?.targetName || modal.value?.targetId || ''),
);

const managedRepos = computed(() => plan.value?.managedRepos || []);
const externalRepos = computed(() => plan.value?.externalRepos || []);
const incomingDeps = computed(() => plan.value?.incomingDeps || []);
const activeRemoteReleases = computed(() => plan.value?.activeRemoteReleases || []);
const runningProcesses = computed(() => plan.value?.runningProcesses || []);
const dockerContainers = computed(() => plan.value?.dockerContainers || []);
const activeWorkflows = computed(() => plan.value?.activeWorkflows || []);

const hasManagedRepos = computed(() => managedRepos.value.length > 0);
const hasRuntimeResources = computed(() =>
  runningProcesses.value.length > 0 || dockerContainers.value.length > 0 || activeWorkflows.value.length > 0,
);
const nameMatched = computed(() =>
  targetName.value !== '' && confirmInput.value.trim() === targetName.value.trim(),
);
const canSubmitConfirm = computed(() => {
  if (phase.value !== 'confirm' || !plan.value || plan.value.blocked) return false;
  if (!nameMatched.value) return false;
  if (hasManagedRepos.value && !confirmDeleteRepos.value) return false;
  return true;
});

function buildPreviewSteps(p) {
  const steps = [
    { id: 'cancel_jobs', kind: 'cancel_jobs', label: '终止运行中工作流、队列与会话', status: 'pending' },
    { id: 'stop_runtime', kind: 'stop_runtime', label: '停止本地预览进程、Docker 容器与数据卷', status: 'pending' },
  ];
  for (let i = 0; i < (p?.managedRepos || []).length; i++) {
    const repo = p.managedRepos[i];
    steps.push({
      id: `delete_repo_${i + 1}`,
      kind: 'delete_repo',
      label: `永久删除托管 GitLab 仓库 ${repo.repo}`,
      resource: repo.repo,
      status: 'pending',
    });
  }
  steps.push(
    { id: 'clean_dirs', kind: 'clean_dirs', label: '清理本地工作目录与 Git Worktree 缓存', status: 'pending' },
    { id: 'finalize_ledger', kind: 'finalize_ledger', label: '物理擦除专属账本、快照、索引与级联配置', status: 'pending' },
    { id: 'cas_gc', kind: 'cas_gc', label: '执行 CAS 制品引用垃圾回收', status: 'pending' },
  );
  return steps;
}

async function fetchPlan() {
  if (!modal.value) return;
  stopPolling();
  phase.value = 'loading';
  plan.value = null;
  job.value = null;
  loadErr.value = '';
  actionErr.value = '';
  confirmInput.value = '';
  confirmDeleteRepos.value = false;
  forceSkipAck.value = false;

  const { targetType, targetId } = modal.value;
  try {
    const res = targetType === 'project'
      ? await api.projectDeletePlan(targetId)
      : await api.unitDeletePlan(targetId);
    if (!modal.value || modal.value.targetId !== targetId) return;
    plan.value = res;
    if (res?.existingJob && res.existingJob.status === 'failed') {
      job.value = res.existingJob;
      phase.value = 'failed';
    } else if (res?.existingJob && res.existingJob.status === 'running') {
      job.value = res.existingJob;
      phase.value = 'running';
      startPolling(targetType, targetId);
    } else {
      phase.value = 'confirm';
    }
  } catch (e) {
    loadErr.value = e.message || '读取删除预检清单失败';
    phase.value = 'confirm';
  }
}

watch(
  () => modal.value && `${modal.value.targetType}:${modal.value.targetId}`,
  (key) => {
    if (key) {
      fetchPlan();
    } else {
      stopPolling();
    }
  },
  { immediate: true },
);

function close() {
  if (phase.value === 'running') return;
  stopPolling();
  closeResourceDeleteModal();
}

function startPolling(targetType, targetId) {
  stopPolling();
  pollTimer = setInterval(async () => {
    try {
      const st = targetType === 'project'
        ? await api.projectDeleteStatus(targetId)
        : await api.unitDeleteStatus(targetId);
      if (st && phase.value === 'running') {
        job.value = st;
      }
    } catch {
      /* 任务尚未落盘或瞬时查询失败，静默等待主请求返回 */
    }
  }, 450);
}

async function runDelete({ forceSkipFailedExternal = false } = {}) {
  if (!modal.value || phase.value === 'running') return;
  const { targetType, targetId, createdSeq, projId } = modal.value;
  const confirmName = targetName.value;
  actionErr.value = '';
  phase.value = 'running';
  if (!job.value) {
    job.value = {
      status: 'running',
      steps: buildPreviewSteps(plan.value),
    };
  } else {
    job.value = { ...job.value, status: 'running', error: '' };
  }

  S.deletingTarget = { type: targetType, id: targetId };
  startPolling(targetType, targetId);

  try {
    const body = {
      confirmName,
      confirmDeleteRepos: hasManagedRepos.value ? true : confirmDeleteRepos.value,
      forceSkipFailedExternal: Boolean(forceSkipFailedExternal),
    };
    if (targetType === 'unit') {
      body.createdSeq = Number(plan.value?.createdSeq || createdSeq || 0);
    }
    const res = targetType === 'project'
      ? await api.deleteProject(targetId, body)
      : await api.purgeUnit(targetId, body);
    stopPolling();
    job.value = res;

    if (res?.status === 'completed') {
      const label = targetType === 'project' ? `项目「${confirmName}」` : `PBC「${confirmName}」`;
      toast(`已彻底删除${label}`, 'ok');
      if (targetType === 'project') {
        await afterProjectDeleted(targetId);
      } else {
        await afterUnitPurged(targetId, plan.value?.projectId || projId || S.projId);
      }
      closeResourceDeleteModal();
      return;
    }

    // 部分失败：保留当前弹窗进入补偿重试态，不擦除本地账本。
    phase.value = 'failed';
    actionErr.value = res?.error || '部分外部清理步骤失败，请核对后重试';
    S.deletingTarget = null;
    await refresh();
  } catch (e) {
    stopPolling();
    S.deletingTarget = null;
    actionErr.value = e.message || '删除请求失败';
    if (job.value && Array.isArray(job.value.steps) && job.value.steps.some((s) => s.status === 'done' || s.status === 'failed')) {
      phase.value = 'failed';
    } else {
      phase.value = 'confirm';
    }
    toast(actionErr.value, 'err');
    await refresh();
  }
}

function stepStatusText(st) {
  switch (st) {
    case 'done': return '已完成';
    case 'running': return '执行中…';
    case 'failed': return '失败';
    case 'skipped': return '已跳过';
    default: return '待执行';
  }
}
</script>

<template>
  <Teleport to="body">
    <div
      v-if="isOpen"
      class="purge-modal-mask"
      role="dialog"
      aria-modal="true"
      aria-labelledby="purge-modal-title"
      data-testid="resource-delete-modal"
      @click.self="close"
      @keydown.esc.stop="close"
    >
      <div class="purge-modal-card">
        <div class="purge-modal-hd">
          <span class="purge-modal-ico" v-html="icon('alert', 15)" />
          <h2 id="purge-modal-title">
            {{ isProject ? `彻底删除项目「${targetName}」` : `彻底删除 PBC「${targetName}」` }}
          </h2>
          <span class="spacer" />
          <button
            type="button"
            class="btn small ghost"
            :disabled="phase === 'running'"
            data-testid="purge-modal-close"
            @click="close"
          >关闭</button>
        </div>

        <div class="purge-modal-bd">
          <!-- 态 0：加载预检清单 -->
          <div v-if="phase === 'loading'" class="purge-plan-loading" data-testid="purge-plan-loading">
            正在从服务端核查关联托管仓库、运行态预览、跨 PBC 蓝图依赖与活跃发布批次…
          </div>

          <!-- 态 1：预检确认态 -->
          <template v-else-if="phase === 'confirm'">
            <div v-if="loadErr" class="purge-box purge-box-danger" role="alert">
              {{ loadErr }}
            </div>
            <div v-if="actionErr" class="purge-box purge-box-danger" role="alert" data-testid="purge-action-error">
              {{ actionErr }}
            </div>

            <template v-if="plan">
              <!-- 拦截态：共享项目或远端活跃发布批次 -->
              <div v-if="plan.blocked" class="purge-box purge-box-danger" role="alert" data-testid="purge-blocked-box">
                <div class="purge-box-hd">当前无法直接彻底删除</div>
                <p class="purge-box-text">{{ plan.blockReason }}</p>
                <ul v-if="activeRemoteReleases.length" class="purge-plan-list">
                  <li v-for="rel in activeRemoteReleases" :key="rel.batchId">
                    <span class="tag t-err">{{ rel.env }}</span>
                    <code class="mono">{{ rel.batchId }}</code>
                    <span v-if="rel.provider" class="muted">{{ rel.provider }}</span>
                    <a v-if="rel.publicUrl" :href="rel.publicUrl" target="_blank" rel="noopener" class="purge-link">{{ rel.publicUrl }}</a>
                  </li>
                </ul>
              </div>

              <!-- 影响规模摘要 -->
              <div class="purge-plan-summary" data-testid="purge-plan-summary">
                <div class="purge-stat">
                  <span class="purge-stat-k">交付单元</span>
                  <span class="purge-stat-v">{{ (plan.units || []).length }} 个</span>
                </div>
                <div class="purge-stat">
                  <span class="purge-stat-k">托管 GitLab 仓</span>
                  <span class="purge-stat-v" :class="{ 'is-danger': hasManagedRepos }">{{ managedRepos.length }} 个</span>
                </div>
                <div v-if="isProject" class="purge-stat">
                  <span class="purge-stat-k">Super Agent 会话</span>
                  <span class="purge-stat-v">{{ plan.sessionCount || 0 }} 个</span>
                </div>
                <div class="purge-stat">
                  <span class="purge-stat-k">专属 Webhook</span>
                  <span class="purge-stat-v">{{ plan.webhookCount || 0 }} 个</span>
                </div>
                <div v-if="isProject" class="purge-stat">
                  <span class="purge-stat-k">单项目 MCP 令牌</span>
                  <span class="purge-stat-v">{{ plan.projectMcpTokenCount || 0 }} 个</span>
                </div>
              </div>

              <div v-if="isProject && plan.crossProjectMcpTokenCount > 0" class="purge-box purge-box-info">
                <div class="purge-box-hd">跨项目 MCP 令牌受保护</div>
                <p class="purge-box-text">
                  当前平台存在 <b>{{ plan.crossProjectMcpTokenCount }}</b> 个全项目 MCP 令牌，删除本项目绝不会吊销它们。
                </p>
              </div>

              <!-- 托管 GitLab 仓库清单（将永久两步清除） -->
              <div v-if="hasManagedRepos" class="purge-box purge-box-danger" data-testid="purge-managed-repos">
                <div class="purge-box-hd">以下 {{ managedRepos.length }} 个 Ginloop 自动托管 GitLab 仓库将被永久销毁（不可恢复）</div>
                <ul class="purge-plan-list">
                  <li v-for="r in managedRepos" :key="r.repo">
                    <span class="tag t-err">托管</span>
                    <code class="mono">{{ r.repo }}</code>
                    <a v-if="r.webUrl" :href="r.webUrl" target="_blank" rel="noopener" class="purge-link">核对仓库 ↗</a>
                  </li>
                </ul>
              </div>

              <!-- 跨 PBC 蓝图入边依赖警告 -->
              <div v-if="incomingDeps.length" class="purge-box purge-box-danger" data-testid="purge-incoming-deps">
                <div class="purge-box-hd">跨 PBC 蓝图依赖警告（{{ incomingDeps.length }} 个单元依赖当前 PBC）</div>
                <p class="purge-box-text">
                  确认删除后，系统将自动移除以下悬空依赖边并更新项目蓝图快照，避免其他单元被发布门禁卡死：
                </p>
                <ul class="purge-plan-list">
                  <li v-for="dep in incomingDeps" :key="dep.from + '->' + dep.to + ':' + dep.via">
                    <b>{{ dep.fromName }}</b>
                    <span class="muted">→</span>
                    <b>{{ dep.toName }}</b>
                    <code v-if="dep.via" class="mono muted">via {{ dep.via }}</code>
                  </li>
                </ul>
              </div>

              <!-- 将自动停止的运行态预览/容器/作业 -->
              <div v-if="hasRuntimeResources" class="purge-box purge-box-warn" data-testid="purge-runtime-box">
                <div class="purge-box-hd">以下运行态资源将在删除前自动优雅停止并清理</div>
                <ul class="purge-plan-list">
                  <li v-for="proc in runningProcesses" :key="proc.unitId + ':' + proc.env">
                    <span class="tag t-warn">本机进程</span>
                    <span>{{ proc.unitId }} ({{ proc.env }})</span>
                    <code v-if="proc.url" class="mono muted">{{ proc.url }}</code>
                  </li>
                  <li v-for="ct in dockerContainers" :key="ct.id">
                    <span class="tag t-warn">Docker 容器</span>
                    <code class="mono">{{ ct.name }}</code>
                    <span v-if="ct.env" class="muted">{{ ct.env }}（含持久化数据卷）</span>
                  </li>
                  <li v-for="wfId in activeWorkflows" :key="wfId">
                    <span class="tag t-warn">在跑作业</span>
                    <code class="mono">{{ wfId }}</code>
                  </li>
                </ul>
              </div>

              <!-- 外部仓库保护说明（仅解绑、绝不删远端） -->
              <div v-if="externalRepos.length" class="purge-box purge-box-info" data-testid="purge-external-repos">
                <div class="purge-box-hd">外部代码仓库安全保护（仅在平台解绑，绝不删除远端仓库）</div>
                <ul class="purge-plan-list">
                  <li v-for="r in externalRepos" :key="r.provider + ':' + r.repo">
                    <span class="tag t-info">仅解绑</span>
                    <code class="mono">{{ r.repo }}</code>
                    <span class="muted">{{ r.note }}</span>
                  </li>
                </ul>
              </div>

              <div v-if="plan.hasAssemblyRepo && plan.assemblyRepoNotice && !isProject" class="purge-box purge-box-info">
                <p class="purge-box-text">{{ plan.assemblyRepoNotice }}</p>
              </div>

              <!-- 强防误删确认输入 -->
              <div v-if="!plan.blocked" class="purge-confirm-area">
                <label class="purge-confirm-label" for="purge-confirm-input">
                  请输入 <code class="mono">{{ targetName }}</code> 以确认彻底删除：
                </label>
                <input
                  id="purge-confirm-input"
                  v-model="confirmInput"
                  type="text"
                  autocomplete="off"
                  data-testid="purge-confirm-input"
                  :placeholder="'输入「' + targetName + '」'"
                />

                <label
                  v-if="hasManagedRepos"
                  class="row check-row purge-check-row"
                  for="purge-confirm-repos"
                >
                  <input
                    id="purge-confirm-repos"
                    v-model="confirmDeleteRepos"
                    type="checkbox"
                    data-testid="purge-confirm-repos"
                  />
                  <span>
                    我已知晓将一并永久删除上述 <b>{{ managedRepos.length }}</b> 个托管 GitLab 仓库及其全部代码历史，且无法恢复
                  </span>
                </label>
              </div>
            </template>
          </template>

          <!-- 态 2 & 态 3：实时清理执行态 / 部分失败补偿重试态 -->
          <template v-else>
            <div v-if="phase === 'failed'" class="purge-box purge-box-danger" role="alert" data-testid="purge-failed-box">
              <div class="purge-box-hd">清理未完成（本地账本已保留，可安全重试）</div>
              <p class="purge-box-text">
                {{ actionErr || job?.error || '存在外部资源清理失败步骤，已完成项将在重试时自动幂等跳过。' }}
              </p>
            </div>
            <div v-else class="purge-box purge-box-warn" data-testid="purge-running-box">
              <div class="purge-box-hd">正在执行彻底清理，请勿关闭窗口…</div>
              <p class="purge-box-text">系统按「停作业 → 停预览与容器 → 删托管 GitLab 仓 → 清目录 → 擦除账本 → CAS 回收」顺序逐项落盘进度。</p>
            </div>

            <ul class="purge-step-list" data-testid="purge-step-list">
              <li
                v-for="st in (job?.steps || [])"
                :key="st.id"
                class="purge-step-item"
                :class="'is-' + (st.status || 'pending')"
                :data-step-id="st.id"
                :data-step-status="st.status"
              >
                <span class="purge-step-badge">{{ stepStatusText(st.status) }}</span>
                <div class="purge-step-main">
                  <div class="purge-step-label">{{ st.label }}</div>
                  <div v-if="st.detail" class="purge-step-detail">{{ st.detail }}</div>
                  <div v-if="st.error" class="purge-step-error">{{ st.error }}</div>
                </div>
              </li>
            </ul>

            <details v-if="phase === 'failed'" class="purge-force-box" data-testid="purge-force-skip-details">
              <summary>高级补偿选项：外部仓库已无法访问时强制完成本地清理</summary>
              <div class="purge-force-body">
                <p class="purge-box-text">
                  仅当远端 GitLab 不可达或令牌权限长期无法恢复时使用。系统将跳过失败的外部仓库步骤并完成本地账本清理，后续需手动在 GitLab 清理残余仓库。
                </p>
                <label class="row check-row purge-check-row" for="purge-force-skip-ack">
                  <input id="purge-force-skip-ack" v-model="forceSkipAck" type="checkbox" data-testid="purge-force-skip-ack" />
                  <span>我确认跳过失败的外部项并手动处理远端残留仓库</span>
                </label>
                <button
                  type="button"
                  class="btn small danger"
                  :disabled="!forceSkipAck"
                  data-testid="purge-force-skip-btn"
                  @click="runDelete({ forceSkipFailedExternal: true })"
                >跳过失败外部项，强制完成本地清理</button>
              </div>
            </details>
          </template>
        </div>

        <div class="purge-modal-ft">
          <span class="spacer" />
          <template v-if="phase === 'confirm' || phase === 'loading'">
            <button type="button" class="btn small" @click="close">取消</button>
            <button
              type="button"
              class="btn small danger"
              :disabled="!canSubmitConfirm"
              data-testid="purge-confirm-submit"
              @click="runDelete({ forceSkipFailedExternal: false })"
            ><span v-html="icon('trash', 12)" /> {{ isProject ? '确认彻底删除项目' : '确认彻底删除 PBC' }}</button>
          </template>
          <template v-else-if="phase === 'running'">
            <button type="button" class="btn small danger" disabled>清理执行中…</button>
          </template>
          <template v-else-if="phase === 'failed'">
            <button type="button" class="btn small" @click="close">稍后处理</button>
            <button
              type="button"
              class="btn small primary"
              data-testid="purge-retry-btn"
              @click="runDelete({ forceSkipFailedExternal: false })"
            >一键重试失败项</button>
          </template>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
/* 严格使用 app.css 语义变量适配暗/亮双主题，类名采用 EasyList 安全前缀 .purge-* */
.purge-modal-mask {
  position: fixed;
  inset: 0;
  background: var(--mask);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 130;
  padding: 16px;
}
.purge-modal-card {
  width: min(560px, 94vw);
  max-height: 88vh;
  background: var(--bg-modal);
  border: 1px solid var(--line-c);
  border-radius: 12px;
  box-shadow: 0 20px 52px var(--shadow-1);
  display: flex;
  flex-direction: column;
  overflow: hidden;
  color: var(--tx-1);
}
.purge-modal-hd {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--line-1);
  background: var(--bg-top);
}
.purge-modal-ico {
  color: var(--err-2);
  display: inline-flex;
  align-items: center;
}
.purge-modal-hd h2 {
  margin: 0;
  font-size: 14px;
  font-weight: 650;
  color: var(--tx-0);
}
.purge-modal-bd {
  padding: 14px 16px;
  display: flex;
  flex-direction: column;
  gap: 10px;
  overflow: auto;
}
.purge-plan-loading {
  padding: 18px 8px;
  text-align: center;
  color: var(--tx-6);
  font-size: 12.5px;
}
.purge-plan-summary {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(112px, 1fr));
  gap: 8px;
}
.purge-stat {
  padding: 8px 10px;
  border-radius: 8px;
  border: 1px solid var(--line-c);
  background: var(--bg-inset);
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.purge-stat-k {
  font-size: 11px;
  color: var(--tx-7);
}
.purge-stat-v {
  font-size: 13px;
  font-weight: 650;
  color: var(--tx-0);
}
.purge-stat-v.is-danger {
  color: var(--err-2);
}
.purge-box {
  padding: 10px 12px;
  border-radius: 8px;
  font-size: 12px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.purge-box-danger {
  border: 1px solid var(--line-err);
  background: var(--bg-err-soft);
  color: var(--tx-1);
}
.purge-box-danger .purge-box-hd {
  color: var(--err-2);
  font-weight: 650;
}
.purge-box-warn {
  border: 1px solid var(--line-warn);
  background: var(--bg-warn-soft);
  color: var(--tx-1);
}
.purge-box-warn .purge-box-hd {
  color: var(--warn-2);
  font-weight: 650;
}
.purge-box-info {
  border: 1px solid var(--line-info);
  background: var(--bg-info-soft);
  color: var(--tx-1);
}
.purge-box-info .purge-box-hd {
  color: var(--info);
  font-weight: 650;
}
.purge-box-text {
  margin: 0;
  line-height: 1.55;
  color: var(--tx-2);
}
.purge-plan-list {
  margin: 0;
  padding-left: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 5px;
  max-height: 150px;
  overflow: auto;
}
.purge-plan-list li {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-size: 11.5px;
  color: var(--tx-2);
}
.purge-link {
  color: var(--info);
  text-decoration: none;
  font-size: 11px;
}
.purge-link:hover {
  text-decoration: underline;
}
.purge-confirm-area {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-top: 4px;
}
.purge-confirm-label {
  font-size: 12px;
  color: var(--tx-2);
}
.purge-check-row {
  font-size: 12px;
  line-height: 1.5;
  color: var(--tx-2);
}
.purge-step-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.purge-step-item {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 8px 10px;
  border-radius: 8px;
  border: 1px solid var(--line-c);
  background: var(--bg-inset);
}
.purge-step-item.is-done {
  border-color: var(--line-ok);
  background: var(--bg-ok-soft);
}
.purge-step-item.is-failed {
  border-color: var(--line-err);
  background: var(--bg-err-soft);
}
.purge-step-item.is-running {
  border-color: var(--line-warn);
  background: var(--bg-warn-soft);
}
.purge-step-badge {
  flex: 0 0 auto;
  font-size: 10.5px;
  font-weight: 650;
  padding: 2px 7px;
  border-radius: 999px;
  background: var(--bg-el);
  color: var(--tx-6);
}
.purge-step-item.is-done .purge-step-badge {
  color: var(--ok);
}
.purge-step-item.is-failed .purge-step-badge {
  color: var(--err-2);
}
.purge-step-item.is-running .purge-step-badge {
  color: var(--warn-2);
}
.purge-step-main {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.purge-step-label {
  font-size: 12px;
  font-weight: 600;
  color: var(--tx-0);
}
.purge-step-detail {
  font-size: 11px;
  color: var(--tx-6);
  word-break: break-word;
}
.purge-step-error {
  font-size: 11.5px;
  color: var(--err-2);
  word-break: break-word;
}
.purge-force-box {
  border: 1px dashed var(--line-err);
  border-radius: 8px;
  padding: 8px 10px;
  background: var(--bg-inset);
  font-size: 12px;
  color: var(--tx-2);
}
.purge-force-box summary {
  cursor: pointer;
  color: var(--tx-5);
  font-weight: 600;
}
.purge-force-body {
  margin-top: 8px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  align-items: flex-start;
}
.purge-modal-ft {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 16px;
  border-top: 1px solid var(--line-1);
  background: var(--bg-inset);
}
</style>
