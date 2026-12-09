<script setup>
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue';
import DecisionActions from '../components/DecisionActions.vue';
import PageHeader from '../components/PageHeader.vue';
import { api } from '../api.js';
import { decisionChanges, decisionResolutionError } from '../decision.js';
import { S, refresh, toast, unitById } from '../store.js';

// 通知中心（ISS-11 / 界面微调清单 A-5）：从「站内通知」改成两区待办。
//
// 判断依据与取舍：
//
//  1. 两区不是页面自己按级别猜出来的，而是后端投影给的两份：
//     `GET /api/decisions` 只回「等待中」的决策，并按 domain 的 Blocking / Informing
//     分成 waiting（L2，挡住动作）与 informing（L1，不挡动作）。L0 出生即已决，
//     已决与到期的记录都不在列表里，所以「拍板完成后消失」是投影的天然结果，
//     不需要页面记得删掉哪一条。
//
//  2. 「另一处拍板也同步消失」（对话工作台、将来的飞书）：SSE 是按账本推的，
//     会话账本是私有账本、不推公共时间线；本机页签只交换重读信号，可见期间也定时重读。
//     重读而不是本地 splice 的原因是：本地删除只能证明页面相信了什么，
//     重读能证明账本里真的没有这条等待了（宪法 II：不拿页面状态当第二份真相）。
//     页签从后台切回来时同样重读，避免带着上一屏的旧待办让人重复拍板。
//
//  3. 证据链接指回决策的出处（对话工作台，带 project 与 session）：L2 的
//     Evidence 只有种类、标识与内容摘要，正文留在产物仓库或 Git；页面不伪造一个
//     打不开的链接，也不把摘要当正文展示。缺证据时如实标「判不了」，不判绿。
//
//  4. 「知会你」保留原有站内通知（Backlog 回执、tag、部署、Agent 发布）的整块渲染，
//     只读不阻塞：它们本来就不是待办，不能因为改了分区就把回执证据藏起来。

const environmentNames = { dev: '开发', test: '测试' };

// 决策证据的六种来源（与 internal/domain/decision.go 的 decisionEvidenceKinds 一致）。
// 这里只改显示名；认不出来源时按原值显示，不猜。
const evidenceKindNames = {
  artifact: '制品', diff: '差异', run: '运行', check: '检查', review: '评审', tool: '工具调用',
};

function unitName(id) {
  const u = unitById(id);
  return u ? u.name : id;
}
function go(n) {
  S.pbcId = n.unit === 'agents' ? S.pbcId : n.unit || S.pbcId;
  S.view = n.unit === 'agents' ? 'workers' : 'plan';
}

function localHref(value) {
  if (typeof value !== 'string' || !value.trim()) return '';
  try {
    const url = new URL(value, window.location.href);
    return url.origin === window.location.origin && url.protocol === window.location.protocol ? value : '';
  } catch {
    return '';
  }
}
function receiptStatus(receipt) {
  if (receipt.status === 'failed') return '执行失败';
  if (receipt.validity?.status === 'changed') return '历史执行 · 版本已过期';
  if (receipt.validity?.status === 'unknown') return '执行已记录 · 当前版本判不了';
  return '自动步骤通过';
}

function historicalPreview(receipt) {
  return ['changed', 'unknown'].includes(receipt.validity?.status);
}

// ---------- 等你拍板 / 知会你 ----------

// 待办投影。null 表示还没读到（页面显示「正在读取」而不是「没有待办」）：
// 读不到与确实没有是两件事，不能显示成同一句。
const todos = ref(null);
const todosError = ref('');
const readAt = ref('');
const resolveError = ref('');
const resolving = ref('');
// 每条待办的理由输入，按 dispatch/session/decision 定位；切角色或重读都保留草稿。
const reasons = reactive({});

let activeRead = null;
let pendingRead = false;
let poll = null;

// canDecide 取服务端会话的动作位（workbenchActs 里的 decideDecision）。
// 没有它就是只读视角：按钮禁用并说明原因，而不是递一个按了会 403 的按钮。
const canDecide = computed(() => S.roleSigned && (S.acts || []).includes('decideDecision'));
const signedOut = computed(() => !S.roleSigned);

const waiting = computed(() => (todos.value?.waiting) || []);
const informing = computed(() => (todos.value?.informing) || []);
const itemDecisions = computed(() => S.itemDecisions || []);
const quickBusy = ref('');

function openItemDecision(row, targetView = 'item') {
  if (row.projectId) S.projId = row.projectId;
  if (row.pbc) S.pbcId = row.pbc;
  if (row.itemId) S.itemId = row.itemId;
  S.view = targetView;
}

async function quickConfirmItemDecision(row) {
  const key = row.pbc + '/' + row.itemId;
  if (quickBusy.value || !row.canQuickRun) return;
  quickBusy.value = key;
  try {
    const data = row.currentInputs?.data?.length ? row.currentInputs.data : (row.suggestions?.data || []);
    const acceptBy = row.currentInputs?.acceptBy || row.suggestions?.acceptBy || 'BA 业务';
    const complyBy = row.currentInputs?.complyBy || row.suggestions?.complyBy || 'SA 系统';
    const j = await api.itemAssist(row.itemId, {
      action: 'admit_and_run',
      data,
      acceptBy,
      complyBy,
      text: '在通知中心按建议值确认准入并立即发起执行',
    }, row.pbc);
    toast(row.itemId + ' 已确认准入并启动执行（实例 ' + j.instance + '）', 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    quickBusy.value = '';
  }
}

function todoKey(todo) {
  return String(todo.sessionId) + '/' + String(todo.id);
}

function shortDigest(value) {
  const text = String(value || '');
  return text.length > 20 ? text.slice(0, 16) + '…' : text;
}

const dateFormat = new Intl.DateTimeFormat('zh-CN', {
  month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false,
});

function displayAt(value) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? '判不了' : dateFormat.format(date);
}

async function readTodos() {
  if (activeRead) {
    pendingRead = true;
    return;
  }
  const read = new AbortController();
  activeRead = read;
  try {
    const result = await api.decisionTodos(read.signal);
    if (activeRead !== read) return;
    if (!Array.isArray(result?.waiting) || !Array.isArray(result?.informing) || typeof result.reading !== 'string') {
      throw new Error('接口未返回待办列表。');
    }
    todos.value = result;
    readAt.value = result.at || '';
    todosError.value = '';
  } catch (e) {
    if (activeRead !== read) return;
    // 读失败保留上一份投影并挂提示：一次抖动不能把「有 2 条待拍板」清成「没有」。
    todosError.value = e.status === 403
      ? '待拍板需要签名会话，请刷新工作台后重试。'
      : '待拍板读取失败。' + (e.message || '') + (todos.value ? '当前仍显示上一次读到的待办。' : '');
  } finally {
    if (activeRead === read) activeRead = null;
    if (pendingRead) {
      pendingRead = false;
      readTodos();
    }
  }
}

// decide 只有一个出口：先写账本（resolve），成功后按后端重读。
//
// 不做本地乐观删除：另一处（对话工作台、飞书）拍板时这里不会收到 SSE，
// 只有重读能让两份视图落在同一条事实上。失败也重读一次，确认账本确实没变。
async function decide(todo, resolution, reason) {
  if (!canDecide.value || resolving.value || todo.projectArchived) return;
  const key = todoKey(todo);
  resolving.value = key;
  resolveError.value = '';
  try {
    await api.resolveDecision(todo.dispatchId, todo.id, { resolution, reason });
    reasons[key] = '';
    decisionChanges?.postMessage(null);
    toast(resolution === 'approved' ? '已拍板：批准' : '已拍板：驳回', 'ok');
  } catch (e) {
    resolveError.value = decisionResolutionError(e);
  } finally {
    // 无论成功还是失败都按后端重读：成功时该项消失，失败时确认仍停在原地。
    await readTodos();
    resolving.value = '';
  }
}

// 证据自身只有种类、标识与内容摘要：没有可打开的正文链接，就如实说「只记了摘要」，
// 不画一个点了没反应的按钮（ISS-10 的 L2 用摘要锁住同一次执行）。
function evidenceTitle(evidence) {
  return `${evidenceKindNames[evidence.kind] || evidence.kind}证据 ${evidence.id} · 内容摘要 ${evidence.digest}`;
}

watch(() => [S.roleSigned, S.role, S.acts.length], () => {
  activeRead?.abort();
  activeRead = null;
  todosError.value = '';
  readTodos();
});
watch(() => S.tick, readTodos);

function onVisibility() {
  // 页签切回来立即重读：在对话页拍完板再切回通知页，看到的必须已经是新结论。
  if (document.visibilityState === 'visible') readTodos();
}

onMounted(() => {
  readTodos();
  decisionChanges?.addEventListener('message', readTodos);
  // 私有会话账本不推公共时间线，可见期间按固定节奏重读，使另一处拍板也能落到这里。
  poll = setInterval(() => {
    if (document.visibilityState === 'visible') readTodos();
  }, 5000);
  document.addEventListener('visibilitychange', onVisibility);
});
onUnmounted(() => {
  clearInterval(poll);
  decisionChanges?.removeEventListener('message', readTodos);
  document.removeEventListener('visibilitychange', onVisibility);
  activeRead?.abort();
  activeRead = null;
});
</script>

<template>
  <PageHeader title="通知中心" sub="分成「工作项待处理决策」「会话等你拍板」与「知会你」：工作项准入/澄清/方案/打 tag 与会话 L2 在这里集中处理，完成后自动从列表消失。" />

  <section class="card decision-zone" aria-labelledby="item-decision-heading" data-testid="item-decision-waiting">
    <div class="ch">
      <h3 id="item-decision-heading">工作项待处理决策</h3>
      <span v-if="itemDecisions.length" class="tag t-accent">{{ itemDecisions.length }}</span>
      <span class="spacer" />
      <button type="button" class="btn ghost small" :disabled="!!quickBusy" @click="refresh">刷新</button>
    </div>
    <p v-if="!itemDecisions.length" class="empty">当前没有阻塞在准入、澄清、方案拍板或待打 tag 的工作项。</p>
    <ul v-else class="decision-list" aria-label="工作项待处理决策">
      <li
        v-for="row in itemDecisions"
        :key="row.pbc + '/' + row.itemId"
        class="decision-row"
        :data-item-decision="row.itemId"
      >
        <header class="row wrap">
          <span class="tag t-warn">{{ row.decision.level }} · {{ row.decision.stage }}</span>
          <strong class="decision-question">{{ row.itemId }} · {{ row.itemTitle }}</strong>
          <span class="spacer" />
          <span v-if="row.updatedAt" class="small muted">{{ row.updatedAt }}</span>
        </header>
        <div class="row wrap small muted decision-meta">
          <span>项目 {{ row.projectName || row.projectId }}</span>
          <span>单元 {{ row.unitName || row.pbc }}</span>
          <span>{{ row.decision.title }}</span>
        </div>
        <div class="small muted" style="margin-top: 4px">{{ row.decision.summary }}</div>
        <div v-if="row.decision.kind === 'admit' && row.suggestions?.data?.length" class="small muted" style="margin-top: 4px">
          建议数据范围：<code>{{ row.suggestions.data.join(', ') }}</code> · 验收 {{ row.suggestions.acceptBy }} · 合规 {{ row.suggestions.complyBy }}
        </div>
        <div class="row wrap decision-actions" style="margin-top: 8px; gap: 6px">
          <button
            v-if="row.canQuickRun"
            type="button"
            class="btn small primary"
            :disabled="quickBusy === row.pbc + '/' + row.itemId"
            @click="quickConfirmItemDecision(row)"
          >{{ quickBusy === row.pbc + '/' + row.itemId ? '正在发起…' : '按建议值确认并立即发起' }}</button>
          <button
            v-if="row.decision.kind === 'tag'"
            type="button"
            class="btn small primary"
            @click="openItemDecision(row, 'verify')"
          >去验证页验收打 tag</button>
          <button
            type="button"
            class="btn small"
            :class="{ primary: !row.canQuickRun && row.decision.kind !== 'tag' }"
            @click="openItemDecision(row, 'item')"
          >打开工作项处理</button>
        </div>
      </li>
    </ul>
  </section>

  <section class="card decision-zone" aria-labelledby="decision-waiting-heading" data-testid="decision-waiting">
    <div class="ch">
      <h3 id="decision-waiting-heading">等你拍板</h3>
      <span v-if="waiting.length" class="tag t-accent">{{ waiting.length }}</span>
      <span class="spacer" />
      <span v-if="readAt" class="small muted">读于 {{ displayAt(readAt) }}</span>
      <button type="button" class="btn ghost small" :disabled="!!resolving || signedOut" @click="readTodos">刷新</button>
    </div>
    <p v-if="signedOut" class="small muted" role="status">待拍板需要签名会话；刷新工作台后再试。</p>
    <p v-else-if="todosError" class="small t-warn" role="status">{{ todosError }}</p>
    <p v-else-if="!todos" class="small muted" role="status">正在读取待拍板…</p>
    <p v-else-if="todos.reading === 'unavailable'" class="small muted" role="status">{{ todos.reason }}</p>
    <p v-else-if="todos.reading === 'forbidden'" class="small t-warn" role="status">{{ todos.reason }}</p>
    <p v-else-if="!waiting.length" class="empty">没有等你拍板的事。</p>
    <ul v-else class="decision-list" aria-label="等你拍板">
      <li v-for="todo in waiting" :key="todoKey(todo)" class="decision-row" data-level="L2"
        :data-decision="todo.id" :data-session="todo.sessionId">
        <header class="row wrap">
          <span class="tag t-warn">L2 · 停下等人</span>
          <strong class="decision-question">{{ todo.question }}</strong>
          <span class="spacer" />
          <time class="small muted" :datetime="todo.requestedAt" :title="todo.requestedAt">{{ displayAt(todo.requestedAt) }}</time>
        </header>
        <div class="row wrap small muted decision-meta">
          <span v-if="todo.projectName || todo.projectId">项目 {{ todo.projectName || todo.projectId }}<span v-if="todo.projectArchived"> · 已归档</span></span>
          <span v-if="todo.goalId">Goal <code :title="todo.goalId">{{ todo.goalId }}</code></span>
          <span>发起 {{ todo.requestedBy || '判不了' }}</span>
          <!-- L2 的时限只是提醒：超时仍保持等待，不产生任何自动结论（ISS-10）。 -->
          <span v-if="todo.timeoutMinutes > 0" class="t-warn">已给出 {{ todo.timeoutMinutes }} 分钟时限，超时仍等待</span>
        </div>
        <div class="row wrap decision-evidence" role="list" aria-label="证据">
          <template v-if="todo.evidence?.length">
            <span v-for="evidence in todo.evidence" :key="evidence.kind + ':' + evidence.id + ':' + evidence.digest"
              class="decision-evidence-item" role="listitem">
              <span class="tag t-gray" :title="evidenceTitle(evidence)">{{ evidenceKindNames[evidence.kind] || evidence.kind }}证据 · {{ evidence.id }}</span>
              <code class="small" :title="evidence.digest">{{ shortDigest(evidence.digest) }}</code>
            </span>
          </template>
          <span v-else class="tag t-warn">无证据 · 判不了</span>
          <!-- 证据正文（diff / 运行 / 工具调用）留在会话私有边界与产物仓库里，入口是对话工作台。 -->
          <a v-if="localHref(todo.conversationHref)" class="btn tiny ghost" :href="localHref(todo.conversationHref)"
            :aria-label="`到对话工作台核对证据并处理 ${todo.id}`">到对话台核对证据</a>
        </div>
        <DecisionActions v-model="reasons[todoKey(todo)]" :disabled="!canDecide || !!resolving || todo.projectArchived"
          :submitting="resolving === todoKey(todo)" @resolve="(resolution, reason) => decide(todo, resolution, reason)">
          <span v-if="!canDecide && !signedOut" class="small muted">当前身份没有拍板动作，只能查看。</span>
          <span v-else-if="todo.projectArchived" class="small muted">项目已归档，恢复后才能拍板。</span>
        </DecisionActions>
      </li>
    </ul>
    <p v-if="resolveError" class="small t-err" role="alert">{{ resolveError }}</p>
  </section>

  <section class="card decision-zone" aria-labelledby="decision-informing-heading" aria-label="知会你" data-testid="decision-informing">
    <div class="ch">
      <h3 id="decision-informing-heading">知会你</h3>
      <span v-if="informing.length" class="tag">{{ informing.length }}</span>
      <span class="spacer" />
      <span class="small muted">只读，不阻塞任何动作</span>
    </div>
    <ul v-if="informing.length" class="decision-list" aria-label="知会你的决策">
      <li v-for="todo in informing" :key="todoKey(todo)" class="decision-row" data-level="L1"
        :data-decision="todo.id" :data-session="todo.sessionId">
        <header class="row wrap">
          <span class="tag t-info">L1 · 已先做</span>
          <span class="decision-question">{{ todo.question }}</span>
          <span class="spacer" />
          <time class="small muted" :datetime="todo.requestedAt" :title="todo.requestedAt">{{ displayAt(todo.requestedAt) }}</time>
        </header>
        <div class="row wrap small muted decision-meta">
          <span v-if="todo.projectName || todo.projectId">项目 {{ todo.projectName || todo.projectId }}</span>
          <span>发起 {{ todo.requestedBy || '判不了' }}</span>
          <!-- 到期只记「继续」，不记成「通过」：界面沿用同一条说法。 -->
          <span v-if="todo.timeoutMinutes > 0">到期按 {{ todo.timeoutMinutes }} 分钟自动继续（结论记为「继续」）</span>
        </div>
        <div class="row wrap decision-actions">
          <a v-if="localHref(todo.conversationHref)" class="btn tiny ghost" :href="localHref(todo.conversationHref)"
            :aria-label="`查看知会出处 ${todo.id}`">查看出处</a>
        </div>
      </li>
    </ul>
    <p v-else class="small muted">暂无需要知会的决策。</p>

    <!-- 既有站内通知（Backlog 回执、tag、部署、Agent 发布）归在这一区：它们本来就不是待办，
         只读不阻塞；不能因为改了分区就把回执里的执行证据藏起来。 -->
    <div class="notify-subhead">
      <h4 id="notification-heading">站内通知</h4>
      <span v-if="S.notifications.length" class="tag">{{ S.notifications.length }}</span>
      <span class="spacer" />
      <span class="small muted">只到站内，外部 IM 未接</span>
    </div>
    <div v-if="!S.notifications.length" class="empty">暂无通知</div>
    <ul v-else class="notification-list" aria-label="站内通知">
      <li v-for="(n, index) in S.notifications" :key="n.id ?? index" class="notification">
        <article v-if="n.receipt" :aria-label="'Backlog 执行回执 ' + n.receipt.runId">
          <header class="row wrap">
            <span class="tag" :class="n.receipt.status === 'failed' ? 't-err' : n.receipt.validity?.status === 'current' ? 't-ok' : 't-warn'">
              {{ receiptStatus(n.receipt) }}
            </span>
            <strong class="notification-text">{{ n.text }}</strong>
            <span class="spacer" />
            <time class="small muted">{{ n.at }}</time>
          </header>
          <p v-if="n.receipt.validity?.reason" class="small t-warn">{{ n.receipt.validity.reason }}</p>
          <dl class="receipt-facts">
            <template v-if="n.receipt.status === 'failed' && n.receipt.failureStage">
              <dt>失败阶段</dt><dd><span class="tag t-err" data-testid="backlog-receipt-failure-stage">{{ n.receipt.failureStage }}</span></dd>
            </template>
            <dt>单元</dt><dd>{{ unitName(n.unit) }}</dd>
            <dt>Backlog 版本</dt><dd><code>{{ n.receipt.generationId }}</code> · 确认 #{{ n.receipt.confirmationSeq }}</dd>
            <dt>执行</dt><dd><code>{{ n.receipt.runId }}</code></dd>
            <dt>目标环境</dt><dd>{{ environmentNames[n.receipt.environment] || n.receipt.environment }}</dd>
            <template v-if="n.receipt.workspaceDigest"><dt>代码工作区摘要</dt><dd><code>{{ n.receipt.workspaceDigest }}</code></dd></template>
            <template v-if="n.receipt.commit"><dt>提交</dt><dd><code>{{ n.receipt.commit }}</code></dd></template>
            <template v-if="n.receipt.imageDigest"><dt>镜像摘要</dt><dd><code>{{ n.receipt.imageDigest }}</code></dd></template>
            <template v-if="n.receipt.containerId"><dt>执行时启动的容器</dt><dd><code>{{ n.receipt.containerId }}</code></dd></template>
          </dl>
          <p v-if="n.receipt.tests" class="row wrap small receipt-summary">
            <strong>自动测试</strong>
            <span>通过 {{ n.receipt.tests.passed }} · 失败 {{ n.receipt.tests.failed }} · 未执行 {{ n.receipt.tests.notRun }} · 未完成 {{ n.receipt.tests.incomplete }}</span>
          </p>
          <p v-else class="row wrap small receipt-summary">
            <strong>自动测试</strong>
            <span class="muted">
              <template v-if="n.receipt.recordedAcceptancePassed">账本记录 {{ n.receipt.recordedAcceptancePassed }} 项验收通过，</template>完整统计判不了
            </span>
          </p>
          <p class="row wrap small receipt-summary">
            <strong>人工验证</strong>
            <template v-if="n.receipt.manual">
              <span v-if="n.receipt.manual.total === 0" class="muted">无需人工验证</span>
              <span v-else class="muted">共 {{ n.receipt.manual.total }} 项</span>
              <span v-if="n.receipt.manual.pending > 0" class="tag t-warn">待人工验证 {{ n.receipt.manual.pending }} 项</span>
              <span v-if="n.receipt.manual.failed > 0" class="tag t-err">人工验证未通过 {{ n.receipt.manual.failed }} 项</span>
              <template v-if="n.receipt.manual.pending === 0 && n.receipt.manual.failed === 0">
                <span v-if="n.receipt.status === 'passed' && n.receipt.validity?.status === 'current'" class="tag t-ok">业务验收完成</span>
                <span v-else-if="n.receipt.status === 'passed' && n.receipt.validity?.status === 'changed' && n.receipt.manual.total > 0">
                  历史人工验证已通过
                </span>
                <span v-else-if="n.receipt.manual.total > 0">人工验证已完成</span>
              </template>
            </template>
            <span v-else class="muted">判不了</span>
          </p>
          <div class="row wrap receipt-actions">
            <a v-if="localHref(n.href)" class="btn small" :href="localHref(n.href)">
              {{ n.receipt.status === 'failed' ? '查看并处理本轮失败' : '查看运行详情' }}
            </a>
            <a v-if="n.receipt.status === 'passed' && localHref(n.receipt.previewURL)" class="btn small"
              :href="localHref(n.receipt.previewURL)" target="_blank" rel="noopener noreferrer">
              打开交互预览（新标签页）
            </a>
            <span v-if="n.receipt.status === 'passed' && localHref(n.receipt.previewURL)" class="small muted">
              <template v-if="historicalPreview(n.receipt)">历史预览只读，</template>打开时核对容器当前状态
            </span>
          </div>
        </article>
        <button v-else type="button" class="row wrap notification-legacy" @click="go(n)">
          <span class="notification-dot" aria-hidden="true" />
          <span class="tag t-warn">{{ n.type }}</span>
          <span class="notification-text">{{ n.text }}</span>
          <span class="spacer" />
          <span class="small muted">{{ n.at }}</span>
        </button>
      </li>
    </ul>
  </section>
</template>

<style scoped>
.decision-zone { margin-bottom: 11px; }
.decision-zone h3 { margin: 0; }
/* 站内通知是「知会你」区里的子块：h4 默认外边距会把两块拉开一段不该有的空隙，
   这里与 .ch 的 9px 下边距对齐，视觉上仍是同一张卡里的两段。 */
.notify-subhead { display: flex; align-items: center; gap: 8px; margin: 12px 0 9px; padding-top: 11px; border-top: 1px solid var(--line-e); }
.notify-subhead h4 { margin: 0; font-size: 12px; font-weight: 600; color: var(--tx-2b); }
.decision-list { list-style: none; margin: 0; padding: 0; }
.decision-row { padding: 10px 0; overflow-wrap: anywhere; }
.decision-row + .decision-row { border-top: 1px solid var(--line-e); }
.decision-question { font-size: 12.5px; }
.decision-meta { margin-top: 3px; gap: 4px 10px; }
.decision-evidence { margin-top: 7px; gap: 4px 8px; }
.decision-evidence-item { display: inline-flex; align-items: center; gap: 4px; }
.decision-evidence-item a { text-decoration: none; }
.decision-actions { margin-top: 8px; gap: 6px; }
.decision-zone :is(a, button, input):focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }

.notification-list { list-style: none; margin-top: 0; padding: 0; }
.notification { padding: 10px 0; overflow-wrap: anywhere; }
.notification + .notification { border-top: 1px solid var(--line-e); }
.notification-text { font-size: 12.5px; }
.notification-legacy { width: 100%; border: 0; padding: 0; background: transparent; color: inherit; font: inherit; text-align: start; cursor: pointer; }
.notification-legacy:hover .notification-text { text-decoration: underline; }
.notification-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--accent-deep); }
.notification :is(a, button):focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.receipt-facts { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 4px 10px; margin: 8px 0; }
.receipt-facts dt { color: var(--tx-7); }
.receipt-facts dd { margin: 0; }
.receipt-summary { margin: 6px 0; }
.receipt-actions { margin-top: 10px; }
.receipt-actions:empty { display: none; }
</style>
