<script setup>
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue';
import { api } from '../api.js';
import { S } from '../store.js';
import {
  decisionChanges, decisionListBottomSpacing, decisionResolutionError,
  decisionOptions, optionTestId, pendingDecisionJumpItems, resolvePayload,
} from '../decision.js';
import { icon } from '../icons.js';

const props = defineProps({
  dispatchId: { type: String, default: '' },
  sessionId: { type: String, default: '' },
  compact: { type: Boolean, default: false },
});

const emit = defineEmits(['resolved', 'navigate', 'count-change']);

const effectiveDispatchId = computed(() => {
  if (props.dispatchId) return props.dispatchId;
  if (props.sessionId) {
    return props.sessionId.startsWith('super-') ? props.sessionId : 'super-' + props.sessionId;
  }
  return '';
});

const projection = ref(null);
const decisions = computed(() => (projection.value?.decisions || [])
  .filter((row) => row.level === 'L2')
  .sort((left, right) => Number(right.blocking) - Number(left.blocking)));
const pendingCount = computed(() => decisions.value.filter((d) => d.blocking).length);
const unavailable = computed(() => (projection.value?.projectInactive
  ? '项目暂不可用，恢复后才能拍板。'
  : '当前身份没有拍板动作，只能查看。'));
const readError = ref('');
const resolving = ref('');
const resolvingAction = ref('');
const errors = reactive(Object.create(null));
const reasons = reactive(Object.create(null));
const execResults = reactive(Object.create(null));
// listStyle 只下发「列表底部的留白」：内边距与 scroll-padding-block-end 取同一个常量，
// 保证「滚到底时最后一张卡不漏边」这件事只有一处定义（Gitee #IL46B8）。
const listStyle = computed(() => decisionListBottomSpacing());
const listRef = ref(null);
const activeJumpId = ref('');
const pendingJumpItems = computed(() => pendingDecisionJumpItems(decisions.value, actionKindLabel));
let read;
let poll;
let closed = false;

const ACTION_KIND_LABELS = {
  create_item: '新建工作项',
  create_task: '新建 Backlog 任务',
  run_item: '触发工作项流水线',
  trigger_run: '触发流水线执行',
  tag_unit: '交付单元打 Tag',
  create_release: '发起项目级发布',
  release: '发起项目级发布',
  rollback_release: '回滚发布批次',
  rollback: '回滚发布批次',
  save_brd: '更新项目 BRD',
  update_brd: '更新项目 BRD',
  save_artifact: '更新交付制品',
  update_artifact: '更新交付制品',
  propose_rule: '提交候选规则',
  activate_rule: '生效项目规则',
  rollback_rule: '回滚项目规则',
  sync_issues: '同步仓库 Issues',
  open_review: '发起代码交付评审',
  // 四个「人的确认闸门」（Gitee #IL41ZO）：actionKind 与工具名不同名，
  // 卡片标题按 actionKind 显示，用户看到的是「要批的是哪件事」。
  confirm_brd: '确认项目 BRD',
  accept_artifact: '接受制品为当前版',
  lock_backlog_inputs: '锁定 Backlog 输入快照',
};

function actionKindLabel(kind) {
  if (!kind) return '';
  return ACTION_KIND_LABELS[kind] || kind;
}

function parsePayload(raw) {
  if (!raw) return null;
  if (typeof raw === 'object') return raw;
  if (typeof raw === 'string') {
    try {
      return JSON.parse(raw);
    } catch {
      return null;
    }
  }
  return null;
}

function payloadTargets(decision) {
  const p = parsePayload(decision?.actionPayload);
  if (!p || typeof p !== 'object') return [];
  const fields = [
    ['项目', p.projectId || p.project || p.proj],
    ['单元', p.unitId || p.unit || p.pbc],
    ['工作项', p.itemId || p.item],
    ['标题', p.title || p.name],
    ['制品', p.artifact],
    ['版本', p.version],
    ['环境', p.env],
    ['方式', p.mode],
    ['单元清单', Array.isArray(p.units) ? p.units.join('、') : p.units],
    ['Tag', p.tag],
    ['批次', p.releaseId || p.batchId],
    ['目标', p.target],
  ];
  return fields
    .filter(([, val]) => val !== undefined && val !== null && String(val).trim() !== '')
    .map(([label, val]) => ({ label, value: String(val) }));
}

function confirmCopy(decision) {
  const meta = decision?.meta || {};
  return meta.confirmText || meta.confirm || meta.summary || meta.description || '';
}

function resultOf(decision) {
  if (!decision) return null;
  return execResults[decision.id]
    || decision.executionResult
    || decision.meta?.executionResult
    || null;
}

function shortDigest(digest) {
  if (!digest) return '';
  const s = String(digest);
  return s.length > 16 ? s.slice(0, 16) + '…' : s;
}

// hasOptions 判这张卡是不是多选一（Gitee #IL41ZX）。
// 有选项时按钮由选项生成，没有时仍是原来的「批准 / 驳回」两个按钮——
// 老账本没有 options 字段，读出来是 undefined，走的还是老路径。
function hasOptions(decision) {
  return decisionOptions(decision).length > 0;
}

// optionLabelOf 把已选中的 optionKey 还原成中文标签；找不到就显示 key 本身（不猜）。
function optionLabelOf(decision) {
  const key = decision?.optionKey;
  if (!key) return '';
  return decisionOptions(decision).find((o) => o.key === key)?.label || key;
}

watch(
  () => [pendingCount.value, decisions.value.length],
  ([pending, total]) => {
    emit('count-change', { pending, total });
  },
  { immediate: true },
);

watch(
  pendingJumpItems,
  (items) => {
    if (!items.length) {
      activeJumpId.value = '';
      return;
    }
    if (!items.some((item) => item.id === activeJumpId.value)) {
      activeJumpId.value = items[0].id;
    }
  },
  { immediate: true },
);

// scrollToDecision 只滚动 .decisions-list 自身到目标卡片顶部（Gitee #IL4914），
// 不调用会牵动外层页面的 scrollIntoView，避免把下方转录区和输入框带偏。
function scrollToDecision(id) {
  activeJumpId.value = id;
  const listEl = listRef.value;
  if (!listEl) return;
  const card = [...listEl.querySelectorAll('.decision-card')]
    .find((el) => el.getAttribute('data-decision') === id);
  if (!card) return;
  const delta = card.getBoundingClientRect().top - listEl.getBoundingClientRect().top;
  listEl.scrollTo({ top: Math.max(0, listEl.scrollTop + delta), behavior: 'smooth' });
}

async function refresh() {
  if (closed || !effectiveDispatchId.value) {
    projection.value = null;
    readError.value = '';
    return;
  }
  const targetDispatch = effectiveDispatchId.value;
  read?.abort();
  const request = new AbortController();
  read = request;
  try {
    const result = await api.sessionDecisions(targetDispatch, request.signal);
    if (request.signal.aborted || targetDispatch !== effectiveDispatchId.value) return;
    if (result?.dispatchId !== targetDispatch || !Array.isArray(result.decisions)) {
      throw new Error('未收到当前会话的拍板列表。');
    }
    projection.value = result;
    readError.value = '';
  } catch (error) {
    if (request.signal.aborted || targetDispatch !== effectiveDispatchId.value) return;
    if (error.status === 403 || error.status === 404) projection.value = null;
    readError.value = error.status === 403
      ? '当前身份没有权限查看会话拍板。'
      : '读取会话拍板失败，请刷新会话后重试。';
  } finally {
    if (read === request) read = null;
  }
}

async function resolve(decision, resolution, optionKey = '') {
  if (resolving.value || readError.value || !projection.value?.canResolve || !decision.blocking) return;
  const { id } = decision;
  const targetDispatch = effectiveDispatchId.value;
  const rawNote = String(reasons[id] || '').trim();
  // 后端 domain.DecisionRecord.AcceptResolve 要求非空 reason；允许用户留空备注并自动补齐默认说明。
  const optionLabel = optionKey
    ? (decisionOptions(decision).find((o) => o.key === optionKey)?.label || optionKey)
    : '';
  const finalReason = rawNote || (resolution === 'approved'
    ? (decision.actionKind ? `确认批准执行（${actionKindLabel(decision.actionKind)}）` : '工作台确认批准') +
      (optionLabel ? `，选中：${optionLabel}` : '')
    : '工作台驳回该拍板请求');

  resolving.value = id;
  // 选项按钮与「批准」共用同一个进行中标记，但文案要能区分是哪一项在提交。
  resolvingAction.value = resolution === 'approved' && optionKey ? optionTestId(optionKey) : resolution;
  delete errors[id];
  try {
    const receipt = await api.resolveSessionDecision(targetDispatch, id, resolvePayload(decision, resolution, finalReason, optionKey));
    if (receipt?.dispatchId !== targetDispatch || receipt.decision?.id !== id ||
        receipt.decision.state !== 'resolved' || receipt.decision.resolution !== resolution ||
        (optionKey && receipt.decision.optionKey !== optionKey)) {
      throw new Error('拍板回执无法核对。');
    }
    const executionResult = receipt.executionResult
      || receipt.decision?.executionResult
      || receipt.decision?.meta?.executionResult
      || null;
    if (executionResult) {
      execResults[id] = executionResult;
    }
    delete reasons[id];
    decisionChanges?.postMessage(null);
    emit('resolved', { decision: receipt.decision, executionResult, resolution });
  } catch (error) {
    errors[id] = decisionResolutionError(error);
  } finally {
    // 写响应可能丢失或另一入口已完成拍板，结论统一以重读的服务端投影为准。
    await refresh();
    resolving.value = '';
    resolvingAction.value = '';
  }
}

watch(effectiveDispatchId, () => {
  projection.value = null;
  readError.value = '';
  refresh();
});

// 原生模式收到 SSE 会话/决策通知时立即重拉，不等待 5 秒轮询。
watch(() => S.sessionTick, () => {
  if (effectiveDispatchId.value && !resolving.value) refresh();
});

defineExpose({ refresh });

onMounted(() => {
  refresh();
  decisionChanges?.addEventListener('message', refresh);
  poll = setInterval(() => {
    if (!read && !resolving.value && effectiveDispatchId.value) refresh();
  }, 5000);
});

onUnmounted(() => {
  closed = true;
  clearInterval(poll);
  read?.abort();
  decisionChanges?.removeEventListener('message', refresh);
});
</script>

<template>
  <section
    v-if="readError || decisions.length"
    class="session-decisions"
    :class="{ compact }"
    aria-labelledby="session-decisions-title"
  >
    <div class="decisions-head">
      <h3 id="session-decisions-title">
        L2 拍板确认
        <span v-if="pendingCount" class="tag t-warn">{{ pendingCount }} 待处理</span>
      </h3>
      <div
        v-if="pendingJumpItems.length > 1"
        class="decisions-jump-bar"
        role="navigation"
        aria-label="待拍板快速切换"
        data-testid="decisions-jump-bar"
      >
        <button
          v-for="item in pendingJumpItems"
          :key="item.id"
          type="button"
          class="btn tiny ghost decisions-jump-pill"
          :class="{ active: activeJumpId === item.id }"
          :data-testid="'decision-jump-' + item.id"
          :title="item.title"
          @click="scrollToDecision(item.id)"
        >
          #{{ item.index }} {{ item.label }}
        </button>
      </div>
    </div>

    <p v-if="readError" class="small t-warn" role="status">{{ readError }}</p>

    <ul
      v-if="decisions.length"
      ref="listRef"
      class="decisions-list"
      data-testid="decisions-list"
      :style="listStyle"
    >
      <li
        v-for="decision in decisions"
        :key="decision.id"
        class="decision-card"
        :class="{ blocking: decision.blocking }"
        :data-decision="decision.id"
      >
        <div class="row wrap decision-title-row">
          <span v-if="decision.blocking" class="tag t-warn">待拍板</span>
          <span v-else-if="decision.resolution === 'approved'" class="tag t-ok">已批准</span>
          <span v-else class="tag t-gray">已驳回</span>
          <span v-if="decision.actionKind" class="tag t-accent">
            {{ actionKindLabel(decision.actionKind) }}
          </span>
          <code class="small muted decision-id">{{ decision.id }}</code>
        </div>

        <div class="decision-question">{{ decision.question }}</div>

        <!-- 携带 actionKind / actionPayload 的动作目标与确认文案 -->
        <div
          v-if="decision.actionKind || payloadTargets(decision).length || confirmCopy(decision)"
          class="decision-action-box"
        >
          <div v-if="confirmCopy(decision)" class="decision-confirm small">
            {{ confirmCopy(decision) }}
          </div>
          <div v-if="payloadTargets(decision).length" class="decision-targets">
            <span
              v-for="item in payloadTargets(decision)"
              :key="item.label + item.value"
              class="target-chip"
            >
              <span class="target-k">{{ item.label }}</span>
              <span class="target-v">{{ item.value }}</span>
            </span>
          </div>
        </div>

        <!-- 证据引用列表 -->
        <div v-if="decision.evidence?.length" class="decision-evidence-row">
          <span
            v-for="ev in decision.evidence"
            :key="ev.kind + ':' + ev.id"
            class="ev-chip mono"
            :title="ev.digest"
          >
            {{ ev.kind }}:{{ ev.id }}
            <span v-if="ev.digest" class="muted">{{ shortDigest(ev.digest) }}</span>
          </span>
        </div>

        <!-- 待拍板动作区：可选备注 + 按钮组 -->
        <!-- 有选项时按钮由选项生成（Gitee #IL41ZX）；没有选项时保持原来的「批准执行」/「驳回」两个按钮，
             testid 一字不改——已有页面测试与验收脚本都按这两个 id 找按钮。 -->
        <template v-if="decision.blocking">
          <form
            v-if="projection?.canResolve && !readError"
            class="decision-form"
            @submit.prevent="hasOptions(decision) ? undefined : resolve(decision, 'approved')"
          >
            <input
              v-model="reasons[decision.id]"
              class="decision-note"
              type="text"
              maxlength="200"
              autocomplete="off"
              placeholder="可选备注（留空自动填写默认审批说明）"
              :disabled="!!resolving"
              :aria-label="'拍板备注 ' + decision.id"
            />
            <!-- 主要动作栏（Gitee #IL4914）：多选项卡把选项按钮与「驳回」放进同一 flex-wrap 动作栏
                 （右侧分色隔离防误触），不再把「驳回」单独挤到下一行；同时在卡内吸底（sticky bottom: 0），
                 确保即便遇到长题干/多行长选项，1280×800 下所有主按钮与「驳回」仍无需滚动即可点击。 -->
            <div
              class="decision-action-bar"
              :class="{ 'has-options': hasOptions(decision) }"
              :role="hasOptions(decision) ? 'group' : undefined"
              :aria-label="hasOptions(decision) ? '拍板选项 ' + decision.id : undefined"
            >
              <button
                v-for="option in decisionOptions(decision)"
                :key="option.key"
                type="button"
                class="btn small primary decision-option-btn"
                :data-testid="optionTestId(option.key)"
                :title="option.description || option.label"
                :disabled="!!resolving"
                @click="resolve(decision, 'approved', option.key)"
              >
                <span v-if="resolving === decision.id && resolvingAction === optionTestId(option.key)">提交中…</span>
                <span v-else>{{ option.label }}</span>
              </button>
              <button
                v-if="!hasOptions(decision)"
                type="submit"
                class="btn small primary"
                data-testid="decision-approve-btn"
                :disabled="!!resolving"
              >
                <span v-if="resolving === decision.id && resolvingAction === 'approved'">执行中…</span>
                <span v-else>{{ decision.actionKind ? '批准执行' : '批准' }}</span>
              </button>
              <button
                type="button"
                class="btn small danger decision-reject-btn"
                data-testid="decision-reject-btn"
                :disabled="!!resolving"
                @click="resolve(decision, 'rejected')"
              >
                <span v-if="resolving === decision.id && resolvingAction === 'rejected'">提交中…</span>
                <span v-else>驳回</span>
              </button>
            </div>
            <!-- 选项引导与说明排在动作栏之后（Gitee #IL46B8 / #IL4914）：说明是补充信息，按钮是必须
                 能点到的操作。列表高度封顶 34dvh，卡片比它高时被切掉的应该是说明，不该是「驳回」。
                 说明仍完整保留，滚动列表即可读到，选项按钮的 title 里也各有一份。 -->
            <div v-if="hasOptions(decision)" class="decision-option-descs">
              <p class="small muted decision-options-hint">这项决定要在下列选项中选一个，点哪一项就按哪一项执行。</p>
              <p
                v-for="option in decisionOptions(decision)"
                v-show="option.description"
                :key="'desc-' + option.key"
                class="small muted decision-option-desc"
              >
                {{ option.label }}：{{ option.description }}
              </p>
            </div>
          </form>
          <p v-else-if="!readError && errors[decision.id] !== unavailable" class="small muted">
            {{ unavailable }}
          </p>
        </template>

        <!-- 已拍板结论：有选项的卡把「选了哪一项」一并写出来（Gitee #IL41ZX）。 -->
        <p v-else class="small decision-resolved-line" role="status">
          {{ decision.resolution === 'approved' ? '已批准' : '已驳回' }}<template
            v-if="decision.resolution === 'approved' && decision.optionKey"
          >（选中：{{ optionLabelOf(decision) }}）</template> · {{ decision.by }} · {{ decision.reason }}
        </p>

        <!-- 后端返回的自动动作执行结果（executionResult.summary） -->
        <div
          v-if="resultOf(decision)"
          class="decision-exec-result"
          :class="{ failed: resultOf(decision).ok === false || resultOf(decision).status === 'failed' }"
          role="status"
          data-testid="decision-exec-result"
        >
          <div class="row wrap" style="gap: 6px">
            <span v-html="icon(resultOf(decision).ok === false || resultOf(decision).status === 'failed' ? 'alert' : 'check', 12)" />
            <span class="exec-summary">
              {{ resultOf(decision).summary || resultOf(decision).error || '动作已执行' }}
            </span>
            <button
              v-if="resultOf(decision).navTarget"
              type="button"
              class="btn tiny"
              style="margin-left: auto"
              @click="emit('navigate', resultOf(decision).navTarget)"
            >
              在工作台查看 →
            </button>
          </div>
        </div>

        <p v-if="errors[decision.id]" class="small t-err decision-err" role="alert">{{ errors[decision.id] }}</p>
      </li>
    </ul>
  </section>
</template>

<style scoped>
.session-decisions {
  padding: 10px 12px;
  border: 1px solid var(--line-c);
  border-radius: 10px;
  background: var(--bg-panel);
  overflow-wrap: anywhere;
  min-width: 0;
  max-width: 100%;
}

.session-decisions.compact {
  border-radius: 0;
  border-left: 0;
  border-right: 0;
  border-top: 0;
  padding: 9px 12px;
}

.decisions-head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.decisions-head h3 {
  margin: 0;
  font-size: 12.5px;
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--tx-1);
  flex: 0 0 auto;
  white-space: nowrap;
}

/* 多张待拍板卡快速定位胶囊（Gitee #IL4914）：与标题同行排布不增高度，超宽横向滚动。 */
.decisions-jump-bar {
  display: flex;
  align-items: center;
  gap: 4px;
  margin-left: auto;
  min-width: 0;
  overflow-x: auto;
  scrollbar-width: none;
}

.decisions-jump-bar::-webkit-scrollbar {
  display: none;
}

.decisions-jump-pill {
  flex: 0 0 auto;
  max-width: 140px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  border-color: var(--line-g);
  color: var(--tx-4);
}

.decisions-jump-pill.active {
  border-color: var(--line-warn2);
  background: var(--bg-warn-soft);
  color: var(--warn-2);
}

/* 列表高度维持改版前的 34dvh（Gitee #IL46B8 / #IL4914）：把列表撑到装下整张高卡，
   会把转录区压到 min-height 以下、再把输入框顶出视口，等于换一个键看不见。
   卡片比列表高时的兜底是「动作栏同行收敛 + 卡内吸底 + 底部留白与 scroll-padding-block-end」，
   底部留白两者由组件按 DECISION_LIST_BOTTOM_PAD 一起下发，滚到底动作行必完整露出。 */
.decisions-list {
  list-style: none;
  margin: 7px 0 0;
  padding: 0;
  max-height: 34dvh;
  overflow: auto;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.decision-card {
  padding: 7px 10px;
  border-radius: 8px;
  border: 1px solid var(--line-c);
  background: var(--bg-card);
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.decision-card.blocking {
  border-color: var(--line-warn2);
  background: var(--bg-warn-soft2);
}

.decision-title-row {
  gap: 6px;
}

.decision-id {
  margin-left: auto;
  font-size: 10px;
}

.decision-question {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--tx-1);
  line-height: 1.4;
}

.decision-action-box {
  background: var(--bg-inset);
  border: 1px solid var(--line-e);
  border-radius: 7px;
  padding: 5px 8px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.decision-confirm {
  color: var(--tx-3);
  line-height: 1.4;
}

.decision-targets {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
}

.target-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 1px 6px;
  border-radius: 5px;
  background: var(--bg-chip);
  border: 1px solid var(--line-g);
  font-size: 11px;
  max-width: 100%;
  overflow-wrap: anywhere;
}

.target-k {
  color: var(--tx-9);
}

.target-v {
  color: var(--tx-1);
  font-weight: 500;
}

.decision-evidence-row {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.ev-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 10px;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--bg-gray);
  border: 1px solid var(--line-g);
  color: var(--tx-5);
  max-width: 100%;
  overflow-wrap: anywhere;
}

.decision-form {
  display: flex;
  flex-direction: column;
  gap: 5px;
  margin-top: 0;
}

.decision-note {
  width: 100%;
  padding: 4px 8px;
  border-radius: 6px;
  border: 1px solid var(--line-h);
  background: var(--bg-editor);
  color: var(--tx-1);
  font-size: 12px;
}

.decision-note:focus {
  outline: none;
  border-color: var(--accent);
}

/* 统一动作栏（Gitee #IL4914）：选项按钮 / 批准 / 驳回共用同一 flex-wrap 行，
   并在卡内按 sticky bottom: 0 兜底——自然能放下时不触发遮挡，长选项或高卡时
   贴齐 .decisions-list 底边且严格局限在所属卡片内，绝不盖住相邻卡片。 */
.decision-action-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  position: sticky;
  bottom: 0;
  z-index: 1;
  background: var(--bg-warn-soft2);
  padding: 3px 0 2px;
}

.decision-option-btn {
  min-width: 60px;
  justify-content: center;
}

.decision-action-bar.has-options .decision-reject-btn {
  margin-left: auto;
}

.decision-options-hint {
  margin: 0;
}

/* 选项说明（Gitee #IL46B8 / #IL4914）：紧跟在动作栏之后，仍按原来间距排。
   说明是补充信息，列表封顶时先被切掉的是说明，不该是选项或「驳回」。 */
.decision-option-descs {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.decision-option-desc {
  margin: 0;
  line-height: 1.4;
}

.decision-resolved-line {
  margin: 0;
  color: var(--tx-6);
}

.decision-exec-result {
  padding: 6px 9px;
  border-radius: 7px;
  border: 1px solid var(--line-ok3);
  background: var(--bg-ok-soft3);
  color: var(--ok-tx);
  font-size: 11.5px;
  line-height: 1.5;
}

.decision-exec-result.failed {
  border-color: var(--line-err3);
  background: var(--bg-err-soft3);
  color: var(--err-2);
}

.exec-summary {
  flex: 1;
  min-width: 0;
}

.decision-err {
  margin: 0;
  padding: 4px 7px;
  border-radius: 5px;
}
</style>
