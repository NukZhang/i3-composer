<script setup>
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { refresh, toast } from '../store.js';
import {
  DEFAULT_MAX_PARALLEL,
  autoReworkMeta,
  batchStatusMeta,
  buildBatchStoryGroups,
  buildWaveGroups,
  clampMaxParallel,
  formatDependsOnBadge,
  getSelectableUnstartedStories,
  isStoryDagUnsupportedError,
  mergeModeMeta,
  normalizeAutoRework,
  normalizeMergeMode,
  normalizeMergeQueue,
} from '../storyDag.js';

const props = defineProps({
  open: { type: Boolean, default: false },
  unitId: { type: String, default: '' },
  unitName: { type: String, default: '' },
  items: { type: Array, default: () => [] },
  dagState: { type: Object, default: null },
  canManage: { type: Boolean, default: true },
});

const emit = defineEmits(['close', 'updated']);

const selectedIds = ref([]);
const maxParallel = ref(DEFAULT_MAX_PARALLEL);
const mergeMode = ref('auto');
const autoRework = ref(true);

const analyzing = ref(false);
const launching = ref(false);
const mergingStoryId = ref('');
const analyzeError = ref('');
const unsupported = ref(false);
const analysisResult = ref(null);

let analyzeTimer = null;
let analyzeAbort = null;
let analyzeSeq = 0;

const parallelChoices = [1, 2, 3, 4, 5];

const unstartedStories = computed(() => getSelectableUnstartedStories(props.items, props.items));
const itemByUpper = computed(() => {
  const map = new Map();
  for (const it of props.items || []) {
    if (it && it.id) map.set(String(it.id).toUpperCase(), it);
  }
  return map;
});

const selectedSet = computed(() => new Set(selectedIds.value.map((id) => String(id).toUpperCase())));

function isSelected(id) {
  return selectedSet.value.has(String(id || '').toUpperCase());
}

function toggleStorySelection(id) {
  const clean = String(id || '').trim();
  if (!clean) return;
  const upper = clean.toUpperCase();
  const next = selectedIds.value.filter((x) => String(x).toUpperCase() !== upper);
  if (next.length === selectedIds.value.length) {
    next.push(clean);
  }
  selectedIds.value = next;
}

function selectAllUnstarted() {
  selectedIds.value = unstartedStories.value.map((s) => s.id);
}

function clearSelection() {
  selectedIds.value = [];
}

function cancelPendingAnalyze() {
  if (analyzeTimer) {
    clearTimeout(analyzeTimer);
    analyzeTimer = null;
  }
  if (analyzeAbort) {
    analyzeAbort.abort();
    analyzeAbort = null;
  }
}

async function runAnalyze() {
  cancelPendingAnalyze();
  if (!props.open || !props.unitId) return;
  if (!selectedIds.value.length) {
    analysisResult.value = null;
    analyzeError.value = '';
    analyzing.value = false;
    return;
  }

  const seq = ++analyzeSeq;
  const ctrl = new AbortController();
  analyzeAbort = ctrl;
  analyzing.value = true;
  analyzeError.value = '';
  try {
    const res = await api.analyzeStoryDag(props.unitId, { storyIds: [...selectedIds.value] }, ctrl.signal);
    if (seq !== analyzeSeq || ctrl.signal.aborted) return;
    unsupported.value = false;
    analysisResult.value = res || null;
  } catch (e) {
    if (seq !== analyzeSeq || ctrl.signal.aborted) return;
    if (isStoryDagUnsupportedError(e)) {
      unsupported.value = true;
      analyzeError.value = '';
      analysisResult.value = null;
    } else {
      analyzeError.value = e.message || '依赖分析失败，请重试';
    }
  } finally {
    if (seq === analyzeSeq) {
      analyzing.value = false;
    }
  }
}

function scheduleAnalyze(immediate = false) {
  cancelPendingAnalyze();
  if (!props.open || !props.unitId) return;
  if (immediate) {
    runAnalyze();
    return;
  }
  analyzeTimer = setTimeout(() => {
    analyzeTimer = null;
    runAnalyze();
  }, 120);
}

// 弹窗打开时同步单元默认配置并默认全选未开始 Story 立即分析。
watch(
  () => props.open,
  (isOpen) => {
    if (!isOpen) {
      cancelPendingAnalyze();
      return;
    }
    unsupported.value = false;
    analyzeError.value = '';
    analysisResult.value = null;
    maxParallel.value = clampMaxParallel(props.dagState?.maxParallel, DEFAULT_MAX_PARALLEL);
    mergeMode.value = normalizeMergeMode(props.dagState?.mergeMode);
    autoRework.value = normalizeAutoRework(props.dagState?.autoRework);
    selectedIds.value = unstartedStories.value.map((s) => s.id);
    scheduleAnalyze(true);
  },
);

watch(
  () => selectedIds.value.join(','),
  () => {
    if (props.open) scheduleAnalyze(false);
  },
);

// 若列表在弹窗打开期间刷新（例如某条 Story 已开始），自动剔除不再可勾选的 ID。
watch(
  () => unstartedStories.value.map((s) => s.id).join(','),
  () => {
    if (!props.open) return;
    const valid = new Set(unstartedStories.value.map((s) => String(s.id).toUpperCase()));
    const filtered = selectedIds.value.filter((id) => valid.has(String(id).toUpperCase()));
    if (filtered.length !== selectedIds.value.length) {
      selectedIds.value = filtered;
    }
  },
);

onBeforeUnmount(() => cancelPendingAnalyze());

const effectivePlan = computed(() => analysisResult.value?.plan || null);
const hasCycle = computed(() => Boolean(effectivePlan.value?.hasCycle));
const cyclePath = computed(() => (Array.isArray(effectivePlan.value?.cyclePath) ? effectivePlan.value.cyclePath : []));
const readyIdSet = computed(() => {
  const list = analysisResult.value?.readyIds || [];
  return new Set(list.map((id) => String(id).toUpperCase()));
});
const waveGroups = computed(() => buildWaveGroups(effectivePlan.value, props.items));
const softConflicts = computed(() => (
  Array.isArray(effectivePlan.value?.softConflicts) ? effectivePlan.value.softConflicts : []
));
const missingDepEntries = computed(() => {
  const raw = effectivePlan.value?.missingDeps;
  if (!raw || typeof raw !== 'object') return [];
  return Object.entries(raw)
    .filter(([, deps]) => Array.isArray(deps) && deps.length > 0)
    .map(([storyId, deps]) => ({ storyId, deps }));
});

const activeBatch = computed(() => props.dagState?.batch || null);
const batchStatusInfo = computed(() => batchStatusMeta(activeBatch.value?.status));
const batchStoryGroups = computed(() => buildBatchStoryGroups(activeBatch.value));
const batchBlockedIds = computed(() => (
  Array.isArray(activeBatch.value?.blockedIds) ? activeBatch.value.blockedIds.filter(Boolean) : []
));
const mergeQueueEntries = computed(() => normalizeMergeQueue(props.dagState?.mergeQueue));
const mergeModeInfo = computed(() => mergeModeMeta(mergeMode.value));
const autoReworkInfo = computed(() => autoReworkMeta(autoRework.value));

const canLaunch = computed(() => (
  props.canManage
  && !launching.value
  && !analyzing.value
  && !unsupported.value
  && selectedIds.value.length > 0
  && !hasCycle.value
));

function storyTitleById(id) {
  const hit = itemByUpper.value.get(String(id || '').toUpperCase());
  return hit ? String(hit.t || hit.title || '').trim() : '';
}

function storyDepsBadge(story) {
  return formatDependsOnBadge(story?.dependsOn, 2);
}

function close() {
  if (launching.value) return;
  emit('close');
}

async function launchBatch() {
  if (!canLaunch.value || !props.unitId) return;
  launching.value = true;
  analyzeError.value = '';
  try {
    const res = await api.startStoryDAGBatch(props.unitId, {
      storyIds: [...selectedIds.value],
      maxParallel: clampMaxParallel(maxParallel.value, DEFAULT_MAX_PARALLEL),
      mergeMode: normalizeMergeMode(mergeMode.value),
      autoRework: Boolean(autoRework.value),
    });
    const startedCount = Array.isArray(res?.startedIds) ? res.startedIds.length : 0;
    const queuedCount = Array.isArray(res?.queuedIds) ? res.queuedIds.length : 0;
    toast(`已按 DAG 发起并行交付：立即启动 ${startedCount} 条，排队等待 ${queuedCount} 条`, 'ok');
    await refresh();
    emit('updated', res || null);
  } catch (e) {
    analyzeError.value = e.message || '发起并行交付失败';
    toast(analyzeError.value, 'err');
  } finally {
    launching.value = false;
  }
}

async function triggerMerge(storyId) {
  if (!props.unitId || !storyId || mergingStoryId.value) return;
  mergingStoryId.value = storyId;
  try {
    const res = await api.mergeStoryQueueEntry(props.unitId, storyId);
    const unblocked = Array.isArray(res?.unblockedIds) ? res.unblockedIds : [];
    const suffix = unblocked.length ? `，已自动唤醒下游 ${unblocked.join(', ')}` : '';
    toast(`已触发 ${storyId} 合入 main${suffix}`, 'ok');
    await refresh();
    emit('updated', res || null);
  } catch (e) {
    toast(`${storyId} 合入失败：${e.message || '请稍后重试'}`, 'err');
  } finally {
    mergingStoryId.value = '';
  }
}
</script>

<template>
  <div
    v-if="open"
    class="sd-mask"
    role="dialog"
    aria-modal="true"
    aria-labelledby="story-dag-modal-title"
    data-testid="story-dag-modal"
    @click.self="close"
    @keydown.esc.stop="close"
  >
    <div class="sd-modal">
      <div class="sd-hd">
        <span v-html="icon('git', 14)" />
        <h2 id="story-dag-modal-title">智能并行交付 · Story DAG 编排</h2>
        <span class="tag t-info mono" style="font-size: 10px">{{ unitName || unitId }}</span>
        <span class="tag" :class="mergeModeInfo.tone" style="font-size: 10px">{{ mergeModeInfo.shortLabel }}</span>
        <span class="tag" :class="autoReworkInfo.tone" style="font-size: 10px">{{ autoReworkInfo.shortLabel }}</span>
        <span class="spacer" />
        <button
          type="button"
          class="btn small ghost"
          :disabled="analyzing || !selectedIds.length"
          @click="runAnalyze"
        >
          <span v-html="icon('refresh', 11)" /> 重新分析
        </button>
        <button type="button" class="btn small ghost" :disabled="launching" @click="close">关闭</button>
      </div>

      <div class="sd-bd">
        <div v-if="unsupported" class="sd-banner sd-banner-info" role="status" data-testid="story-dag-unsupported">
          当前后端版本尚未启用 Story DAG 并行调度接口（<code>/api/units/{{ unitId }}/story-dag</code>），已自动降级为只读预览。
        </div>
        <div v-if="analyzeError" class="sd-banner sd-banner-err" role="alert" data-testid="story-dag-error">
          {{ analyzeError }}
        </div>

        <div class="sd-grid">
          <!-- 左栏：未开始 Story 勾选 + 并发上限与合入策略 -->
          <section class="sd-pane sd-left">
            <div class="sd-pane-hd">
              <h3>待调度 Story（{{ selectedIds.length }}/{{ unstartedStories.length }}）</h3>
              <div class="sd-pane-actions">
                <button
                  type="button"
                  class="btn tiny ghost"
                  :disabled="!unstartedStories.length || selectedIds.length === unstartedStories.length"
                  data-testid="story-dag-select-all"
                  @click="selectAllUnstarted"
                >全选未开始</button>
                <button
                  type="button"
                  class="btn tiny ghost"
                  :disabled="!selectedIds.length"
                  data-testid="story-dag-clear"
                  @click="clearSelection"
                >清空</button>
              </div>
            </div>

            <div v-if="!unstartedStories.length" class="sd-empty small muted">
              当前单元暂无可启动的未开始 Story（已运行或已完成的 Story 不会重复入队）。
            </div>
            <div v-else class="sd-story-list" data-testid="story-dag-story-list">
              <label
                v-for="s in unstartedStories"
                :key="s.id"
                class="sd-story-opt"
                :class="{ checked: isSelected(s.id) }"
              >
                <input
                  type="checkbox"
                  :checked="isSelected(s.id)"
                  :data-testid="'story-dag-check-' + s.id"
                  @change="toggleStorySelection(s.id)"
                />
                <div class="sd-story-opt-body">
                  <div class="sd-story-opt-top">
                    <span class="mono sd-story-id">{{ s.id }}</span>
                    <span
                      v-if="storyDepsBadge(s).text"
                      class="sd-mini-dep"
                      :title="storyDepsBadge(s).title"
                    >{{ storyDepsBadge(s).text }}</span>
                  </div>
                  <div class="sd-story-opt-title" :title="s.t">{{ s.t }}</div>
                </div>
              </label>
            </div>

            <div class="sd-config-box">
              <div class="sd-config-row">
                <span class="sd-config-label">并发上限（Worktree 槽位）</span>
                <div class="sd-seg" role="group" aria-label="并发上限">
                  <button
                    v-for="n in parallelChoices"
                    :key="n"
                    type="button"
                    class="sd-seg-btn mono"
                    :class="{ on: maxParallel === n }"
                    :data-testid="'story-dag-parallel-' + n"
                    @click="maxParallel = n"
                  >{{ n }}</button>
                </div>
              </div>

              <div class="sd-config-row sd-config-col">
                <span class="sd-config-label">PR 合入 main 策略</span>
                <div class="sd-mode-group">
                  <label class="sd-mode-card" :class="{ on: mergeMode === 'auto' }">
                    <input
                      v-model="mergeMode"
                      type="radio"
                      name="story-dag-merge-mode"
                      value="auto"
                      data-testid="story-dag-mode-auto"
                    />
                    <div class="sd-mode-text">
                      <strong>全自动 squash 合入 main</strong>
                      <span class="small muted">测试绿 + AI 评审通过 + Rebase 干净即自动合入并清理分支</span>
                    </div>
                  </label>
                  <label class="sd-mode-card" :class="{ on: mergeMode === 'manual' }">
                    <input
                      v-model="mergeMode"
                      type="radio"
                      name="story-dag-merge-mode"
                      value="manual"
                      data-testid="story-dag-mode-manual"
                    />
                    <div class="sd-mode-text">
                      <strong>人工审批合入</strong>
                      <span class="small muted">PR 就绪停在「待审批合入」，人工点击后再合入 main</span>
                    </div>
                  </label>
                </div>
              </div>

              <div class="sd-config-row sd-config-col">
                <span class="sd-config-label">无人干预模式（AI 评审门禁）</span>
                <label class="sd-auto-rework-card" :class="{ on: autoRework }">
                  <input
                    v-model="autoRework"
                    type="checkbox"
                    data-testid="story-dag-auto-rework"
                  />
                  <div class="sd-mode-text">
                    <strong>无人干预：AI 评审不通过自动修复（最多 3 轮）</strong>
                    <span class="small muted">评审需修改时自动改码、跑测并复审，通过后自动入队合入 main，人只需最终验证</span>
                  </div>
                </label>
              </div>
            </div>
          </section>

          <!-- 右栏：实时 DAG 依赖分析（环依赖阻断 / 拓扑波次 / 软冲突提示） -->
          <section class="sd-pane sd-right">
            <div class="sd-pane-hd">
              <h3>实时依赖分析与并行波次</h3>
              <span v-if="analyzing" class="tag t-info" style="font-size: 10px">分析中…</span>
              <span v-else-if="effectivePlan && !hasCycle" class="tag t-ok" style="font-size: 10px">
                共 {{ waveGroups.length }} 个波次 · 首波可并 {{ waveGroups[0]?.storyIds.length || 0 }} 条
              </span>
            </div>

            <div v-if="!selectedIds.length" class="sd-empty small muted">
              请在左侧勾选至少一条未开始 Story，系统将自动计算有向无环图与并行执行波次。
            </div>

            <template v-else-if="effectivePlan">
              <!-- 环依赖阻断红框 -->
              <div v-if="hasCycle" class="sd-cycle-alert" role="alert" data-testid="story-dag-cycle-alert">
                <div class="sd-cycle-title">
                  <span v-html="icon('alert', 13)" />
                  <strong>检测到环依赖，已阻断发起并行交付</strong>
                </div>
                <div class="sd-cycle-path mono">
                  {{ cyclePath.length ? cyclePath.join(' → ') : '存在循环前置依赖' }}
                </div>
                <div class="small muted">
                  请先在 Backlog 中点击对应 Story 的「修改」按钮调整前置依赖（<code>dependsOn</code>）消除闭环后再启动。
                </div>
              </div>

              <!-- 缺失依赖提醒 -->
              <div v-if="missingDepEntries.length" class="sd-warn-box" data-testid="story-dag-missing-deps">
                <div class="sd-box-title">
                  <span v-html="icon('alert', 12)" />
                  <strong>存在未纳入本次批次或缺失的前置依赖</strong>
                </div>
                <ul class="sd-plain-list small">
                  <li v-for="m in missingDepEntries" :key="m.storyId">
                    <span class="mono">{{ m.storyId }}</span> 依赖 <span class="mono">{{ m.deps.join(', ') }}</span>
                  </li>
                </ul>
              </div>

              <!-- 拓扑执行波次 -->
              <div v-if="!hasCycle && waveGroups.length" class="sd-waves" data-testid="story-dag-waves">
                <div v-for="wave in waveGroups" :key="wave.index" class="sd-wave-card">
                  <div class="sd-wave-hd">
                    <span class="tag" :class="wave.index === 1 ? 't-ok' : 't-info'" style="font-size: 10px">
                      {{ wave.label }}
                    </span>
                    <span class="sd-wave-detail">{{ wave.detail }}</span>
                    <span class="spacer" />
                    <span class="small muted">{{ wave.stories.length }} 条</span>
                  </div>
                  <div class="sd-wave-items">
                    <div v-for="st in wave.stories" :key="st.id" class="sd-wave-item">
                      <span class="mono sd-wave-id">{{ st.id }}</span>
                      <span class="sd-wave-title" :title="st.title">{{ st.title || '—' }}</span>
                      <span
                        v-if="readyIdSet.has(st.id.toUpperCase())"
                        class="tag t-ok"
                        style="font-size: 9.5px"
                      >立即可跑</span>
                      <span
                        v-if="st.dependsOn.length"
                        class="sd-mini-dep"
                        :title="'显式前置依赖：' + st.dependsOn.join(', ')"
                      >依赖 {{ st.dependsOn.join(', ') }}</span>
                    </div>
                  </div>
                </div>
              </div>

              <!-- 隐式资源重叠提示（softConflicts） -->
              <div v-if="softConflicts.length" class="sd-soft-box" data-testid="story-dag-soft-conflicts">
                <div class="sd-box-title">
                  <span v-html="icon('layers', 12)" />
                  <strong>隐式数据范围重叠提示（{{ softConflicts.length }} 处）</strong>
                  <span class="tag t-warn" style="font-size: 9.5px">允许并行开发</span>
                </div>
                <div class="small muted" style="margin-bottom: 6px">
                  以下 Story 涉及重叠数据实体，允许并行开发，将由 Merge Queue 串行 Rebase 合入 main。
                </div>
                <div class="sd-soft-list">
                  <div v-for="(sc, idx) in softConflicts" :key="idx" class="sd-soft-row small">
                    <span class="mono sd-soft-pair">{{ sc.from }} ↔ {{ sc.to }}</span>
                    <span class="sd-soft-reason">{{ sc.reason || '共享数据范围，将由 Merge Queue 串行 Rebase 合入' }}</span>
                  </div>
                </div>
              </div>
            </template>

            <div v-else-if="!analyzing && !unsupported" class="sd-empty small muted">
              点击「重新分析」加载依赖编排计划。
            </div>
          </section>
        </div>

        <!-- 活跃批次 & Merge Queue 追踪区 -->
        <section class="sd-queue-section" data-testid="story-dag-merge-queue">
          <div class="sd-pane-hd">
            <h3>活跃批次 &amp; Merge Queue 追踪</h3>
            <span v-if="activeBatch" class="tag t-info mono" style="font-size: 10px">
              批次 {{ activeBatch.batchId || activeBatch.id || '运行中' }}
            </span>
            <span v-if="activeBatch?.maxParallel" class="small muted">
              并发 {{ activeBatch.maxParallel }} · {{ mergeModeMeta(activeBatch.mergeMode).shortLabel }} · {{ autoReworkMeta(activeBatch.autoRework).shortLabel }}
            </span>
            <span class="spacer" />
            <span class="small muted">共 {{ mergeQueueEntries.length }} 条追踪记录</span>
          </div>

          <div v-if="activeBatch" class="sd-batch-summary small" data-testid="story-dag-batch-summary">
            <span v-if="Array.isArray(activeBatch.startedIds)">
              已启动 <strong class="mono">{{ activeBatch.startedIds.length }}</strong>
            </span>
            <span v-if="Array.isArray(activeBatch.queuedIds)">
              排队中 <strong class="mono">{{ activeBatch.queuedIds.length }}</strong>
            </span>
            <span v-if="Array.isArray(activeBatch.completedIds)">
              已完成 <strong class="mono">{{ activeBatch.completedIds.length }}</strong>
            </span>
            <span v-if="batchBlockedIds.length > 0 || activeBatch.status === 'blocked'">
              受阻 <strong class="mono">{{ batchBlockedIds.length }}</strong>
            </span>
            <span
              v-if="activeBatch.status"
              class="tag"
              :class="batchStatusInfo.tone"
              style="font-size: 9.5px"
              data-testid="story-dag-batch-status"
            >{{ batchStatusInfo.label }}</span>
          </div>

          <div v-if="batchStoryGroups.length" class="sd-batch-groups" data-testid="story-dag-batch-groups">
            <div
              v-for="grp in batchStoryGroups"
              :key="grp.key"
              class="sd-batch-group"
              :data-testid="'story-dag-batch-' + grp.key"
            >
              <span class="sd-batch-group-label small muted">{{ grp.label }}：</span>
              <span
                v-for="sid in grp.ids"
                :key="sid"
                class="tag mono sd-batch-id-chip"
                :class="grp.tone"
                :title="storyTitleById(sid) || sid"
              >{{ sid }}</span>
            </div>
          </div>

          <div v-if="!mergeQueueEntries.length" class="sd-empty small muted" style="padding: 12px">
            当前单元还没有进行中或已记录的 Merge Queue 条目。发起并行交付后，每个 Story 的 Worktree 分支与 PR 合入状态将实时展示在这里。
          </div>
          <div v-else class="sd-mq-list">
            <div
              v-for="entry in mergeQueueEntries"
              :key="entry.storyId"
              class="sd-mq-row"
              :data-testid="'story-dag-mq-' + entry.storyId"
            >
              <div class="sd-mq-main">
                <div class="sd-mq-top">
                  <span class="mono sd-story-id">{{ entry.storyId }}</span>
                  <span v-if="storyTitleById(entry.storyId)" class="sd-mq-title" :title="storyTitleById(entry.storyId)">
                    {{ storyTitleById(entry.storyId) }}
                  </span>
                  <span class="tag" :class="entry.meta.tone" style="font-size: 10px">{{ entry.meta.label }}</span>
                  <span v-if="entry.branch" class="sd-branch-code mono" :title="entry.branch">{{ entry.branch }}</span>
                  <a
                    v-if="entry.prUrl"
                    :href="entry.prUrl"
                    target="_blank"
                    rel="noopener"
                    class="sd-pr-link mono"
                    :data-testid="'story-dag-pr-' + entry.storyId"
                  >{{ entry.prNumber ? 'PR #' + entry.prNumber + ' ↗' : '查看 PR ↗' }}</a>
                </div>
                <div v-if="entry.conflictFiles.length" class="sd-conflicts">
                  <span class="small sd-conflict-label">冲突文件：</span>
                  <span v-for="file in entry.conflictFiles" :key="file" class="sd-conflict-file mono">{{ file }}</span>
                </div>
                <div
                  v-if="entry.error"
                  class="small"
                  :class="(entry.status === 'running' || entry.status === 'reworking') ? 'sd-mq-warn' : 'sd-mq-err'"
                >{{ entry.error }}</div>
              </div>
              <div v-if="entry.meta.canTriggerMerge" class="sd-mq-ops">
                <button
                  type="button"
                  class="btn small"
                  :class="entry.status === 'awaiting_approval' ? 'primary' : ''"
                  :disabled="!canManage || mergingStoryId === entry.storyId"
                  :data-testid="'story-dag-merge-' + entry.storyId"
                  @click="triggerMerge(entry.storyId)"
                >{{ mergingStoryId === entry.storyId ? '合并中…' : entry.meta.actionLabel }}</button>
              </div>
            </div>
          </div>
        </section>
      </div>

      <div class="sd-ft">
        <span class="small muted sd-ft-summary">
          <template v-if="hasCycle">存在环依赖，修复前无法启动批次</template>
          <template v-else-if="selectedIds.length">
            已选 {{ selectedIds.length }} 条 Story · 并发上限 {{ maxParallel }} · {{ mergeModeInfo.shortLabel }} · {{ autoReworkInfo.shortLabel }}
          </template>
          <template v-else>请选择至少一条未开始 Story 发起并行交付</template>
        </span>
        <span class="spacer" />
        <button type="button" class="btn small" :disabled="launching" @click="close">取消</button>
        <button
          type="button"
          class="btn small primary"
          :disabled="!canLaunch"
          data-testid="launch-story-batch-btn"
          @click="launchBatch"
        >{{ launching ? '发起中…' : '按 DAG 发起并行交付' }}</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.sd-mask {
  position: fixed;
  inset: 0;
  background: var(--mask);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 95;
  padding: 16px;
}
.sd-modal {
  width: min(920px, 95vw);
  max-width: 100%;
  max-height: 90vh;
  background: var(--bg-modal);
  border: 1px solid var(--line-c);
  border-radius: 12px;
  box-shadow: 0 20px 52px var(--shadow-1);
  display: flex;
  flex-direction: column;
  overflow: hidden;
  min-width: 0;
}
.sd-hd {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--line-1);
  background: var(--bg-top);
  min-width: 0;
}
.sd-hd h2 {
  font-size: 14px;
  margin: 0;
  font-weight: 650;
  color: var(--tx-0);
}
.sd-bd {
  padding: 14px 16px;
  overflow-y: auto;
  overflow-x: hidden;
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
}
.sd-banner {
  padding: 8px 11px;
  border-radius: 8px;
  font-size: 12px;
  overflow-wrap: anywhere;
}
.sd-banner-err {
  border: 1px solid var(--line-err);
  background: var(--bg-err-soft);
  color: var(--err-2);
}
.sd-banner-info {
  border: 1px solid var(--line-info);
  background: var(--bg-info-soft);
  color: var(--info);
}
.sd-grid {
  display: grid;
  grid-template-columns: minmax(260px, 320px) minmax(0, 1fr);
  gap: 12px;
  align-items: start;
  min-width: 0;
}
@media (max-width: 820px) {
  .sd-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
.sd-pane,
.sd-queue-section {
  background: var(--bg-card);
  border: 1px solid var(--line-c);
  border-radius: 10px;
  padding: 11px 12px;
  display: flex;
  flex-direction: column;
  gap: 9px;
  min-width: 0;
  max-width: 100%;
}
.sd-pane-hd {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}
.sd-pane-hd h3 {
  margin: 0;
  font-size: 12.5px;
  font-weight: 600;
  color: var(--tx-1);
}
.sd-pane-actions {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-left: auto;
}
.sd-empty {
  padding: 14px 10px;
  border-radius: 8px;
  background: var(--bg-inset);
  border: 1px dashed var(--line-g);
  text-align: center;
}
.sd-story-list {
  display: flex;
  flex-direction: column;
  gap: 5px;
  max-height: 220px;
  overflow-y: auto;
  padding-right: 2px;
  min-width: 0;
}
.sd-story-opt {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 6px 8px;
  border-radius: 7px;
  border: 1px solid var(--line-e);
  background: var(--bg-inset);
  cursor: pointer;
  transition: border-color .14s ease, background .14s ease;
  min-width: 0;
}
.sd-story-opt:hover {
  border-color: var(--line-hover);
}
.sd-story-opt.checked {
  border-color: var(--line-accent);
  background: var(--bg-accent-soft);
}
.sd-story-opt input[type="checkbox"] {
  width: auto;
  min-width: 14px;
  height: 14px;
  padding: 0;
  margin: 2px 0 0;
  flex: 0 0 auto;
  accent-color: var(--accent);
  background: transparent;
  border: 0;
}
.sd-story-opt-body {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
  white-space: normal;
  word-break: break-word;
}
.sd-story-opt-top {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px;
  min-width: 0;
}
.sd-story-id {
  font-size: 11px;
  font-weight: 600;
  color: var(--tx-1);
}
.sd-story-opt-title {
  font-size: 11.5px;
  line-height: 1.4;
  color: var(--tx-4);
  white-space: normal;
  word-break: break-word;
}
.sd-mini-dep {
  font-size: 10px;
  padding: 0 6px;
  border-radius: 999px;
  background: var(--bg-purple-soft);
  color: var(--purple);
  border: 1px solid var(--line-purple);
  white-space: nowrap;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
}
.sd-config-box {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding-top: 8px;
  border-top: 1px solid var(--line-e);
}
.sd-config-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.sd-config-col {
  flex-direction: column;
  align-items: stretch;
}
.sd-config-label {
  font-size: 11.5px;
  font-weight: 500;
  color: var(--tx-5);
}
.sd-seg {
  display: inline-flex;
  gap: 3px;
  padding: 2px;
  border-radius: 7px;
  background: var(--bg-inset);
  border: 1px solid var(--line-g);
}
.sd-seg-btn {
  border: 0;
  background: transparent;
  color: var(--tx-6);
  font-size: 11.5px;
  width: 26px;
  height: 22px;
  border-radius: 5px;
  cursor: pointer;
}
.sd-seg-btn:hover {
  color: var(--tx-1);
  background: var(--bg-hover);
}
.sd-seg-btn.on {
  background: var(--accent);
  color: #1a1207;
  font-weight: 700;
}
.sd-mode-group {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.sd-mode-card {
  display: flex;
  align-items: flex-start;
  gap: 7px;
  padding: 7px 9px;
  border-radius: 8px;
  border: 1px solid var(--line-g);
  background: var(--bg-inset);
  cursor: pointer;
}
.sd-mode-card.on {
  border-color: var(--line-accent);
  background: var(--bg-accent-soft);
}
.sd-mode-card input[type="radio"] {
  width: auto;
  min-width: 14px;
  height: 14px;
  padding: 0;
  margin: 2px 0 0;
  flex: 0 0 auto;
  accent-color: var(--accent);
  background: transparent;
  border: 0;
}
.sd-auto-rework-card {
  display: flex;
  align-items: flex-start;
  gap: 7px;
  padding: 7px 9px;
  border-radius: 8px;
  border: 1px solid var(--line-g);
  background: var(--bg-inset);
  cursor: pointer;
  min-width: 0;
}
.sd-auto-rework-card.on {
  border-color: var(--line-accent);
  background: var(--bg-accent-soft);
}
.sd-auto-rework-card input[type="checkbox"] {
  width: auto;
  min-width: 14px;
  height: 14px;
  padding: 0;
  margin: 2px 0 0;
  flex: 0 0 auto;
  accent-color: var(--accent);
  background: transparent;
  border: 0;
}
.sd-mode-text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
  white-space: normal;
  word-break: break-word;
}
.sd-mode-text strong {
  font-size: 12px;
  color: var(--tx-1);
}
.sd-mode-text .small {
  line-height: 1.45;
  white-space: normal;
  word-break: break-word;
}
.sd-cycle-alert {
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid var(--line-err2);
  background: var(--bg-err-soft3);
  color: var(--err-2);
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.sd-cycle-title,
.sd-box-title {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-size: 12px;
}
.sd-cycle-path {
  padding: 6px 8px;
  border-radius: 6px;
  background: var(--bg-editor);
  border: 1px solid var(--line-err);
  color: var(--err-2);
  font-size: 11.5px;
  overflow-wrap: anywhere;
}
.sd-warn-box,
.sd-soft-box {
  padding: 9px 11px;
  border-radius: 8px;
  border: 1px solid var(--line-warn2);
  background: var(--bg-warn-soft2);
  color: var(--warn-2);
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.sd-plain-list {
  margin: 2px 0 0;
  padding-left: 16px;
  color: var(--tx-3);
}
.sd-waves {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.sd-wave-card {
  border: 1px solid var(--line-e);
  background: var(--bg-inset);
  border-radius: 8px;
  padding: 8px 10px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}
.sd-wave-hd {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.sd-wave-detail {
  font-size: 11.5px;
  font-weight: 500;
  color: var(--tx-3);
}
.sd-wave-items {
  display: flex;
  flex-direction: column;
  gap: 5px;
}
.sd-wave-item {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  padding: 5px 8px;
  border-radius: 6px;
  background: var(--bg-card);
  border: 1px solid var(--line-e);
  min-width: 0;
}
.sd-wave-id {
  font-size: 11px;
  font-weight: 600;
  color: var(--tx-1);
  flex: 0 0 auto;
}
.sd-wave-title {
  font-size: 11.5px;
  color: var(--tx-3);
  flex: 1 1 120px;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sd-soft-list {
  display: flex;
  flex-direction: column;
  gap: 5px;
}
.sd-soft-row {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 6px;
  padding: 4px 7px;
  border-radius: 6px;
  background: var(--bg-card);
  border: 1px solid var(--line-e);
  color: var(--tx-3);
}
.sd-soft-pair {
  font-weight: 600;
  color: var(--warn-2);
  flex: 0 0 auto;
}
.sd-soft-reason {
  min-width: 0;
  overflow-wrap: anywhere;
}
.sd-batch-summary {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  padding: 6px 9px;
  border-radius: 7px;
  background: var(--bg-inset);
  border: 1px solid var(--line-e);
  color: var(--tx-4);
  min-width: 0;
  max-width: 100%;
}
.sd-batch-groups {
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 6px 9px;
  border-radius: 7px;
  background: var(--bg-inset);
  border: 1px solid var(--line-e);
  min-width: 0;
  max-width: 100%;
}
.sd-batch-group {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px;
  min-width: 0;
}
.sd-batch-group-label {
  flex: 0 0 auto;
  white-space: nowrap;
}
.sd-batch-id-chip {
  font-size: 10px;
  padding: 1px 6px;
}
.sd-mq-list {
  display: flex;
  flex-direction: column;
  gap: 7px;
}
.sd-mq-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  padding: 8px 10px;
  border-radius: 8px;
  background: var(--bg-inset);
  border: 1px solid var(--line-e);
  min-width: 0;
}
.sd-mq-main {
  flex: 1 1 260px;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.sd-mq-top {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}
.sd-mq-title {
  font-size: 11.5px;
  color: var(--tx-3);
  max-width: 240px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sd-branch-code {
  font-size: 10.5px;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--bg-panel);
  border: 1px solid var(--line-g);
  color: var(--tx-5);
  max-width: 220px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sd-pr-link {
  font-size: 10.5px;
  color: var(--info);
  text-decoration: none;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--bg-info-soft);
  border: 1px solid var(--line-info);
  white-space: nowrap;
}
.sd-pr-link:hover {
  text-decoration: underline;
}
.sd-conflicts {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
}
.sd-conflict-label {
  color: var(--err-2);
  font-weight: 500;
}
.sd-conflict-file {
  font-size: 10px;
  padding: 1px 5px;
  border-radius: 4px;
  background: var(--bg-err-soft);
  border: 1px solid var(--line-err);
  color: var(--err-2);
  overflow-wrap: anywhere;
}
.sd-mq-err {
  color: var(--err-2);
  overflow-wrap: anywhere;
}
.sd-mq-warn {
  color: var(--warn-2);
  overflow-wrap: anywhere;
}
.sd-mq-ops {
  flex: 0 0 auto;
  margin-left: auto;
}
.sd-ft {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  padding: 11px 16px;
  border-top: 1px solid var(--line-1);
  background: var(--bg-inset);
}
.sd-ft-summary {
  min-width: 0;
  overflow-wrap: anywhere;
}
</style>
