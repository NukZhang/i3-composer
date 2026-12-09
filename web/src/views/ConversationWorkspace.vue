<script setup>
import { computed, nextTick, onMounted, onUnmounted, ref } from 'vue';
import { api } from '../api.js';
import ConversationContext from '../components/ConversationContext.vue';
import ConversationDecisions from '../components/ConversationDecisions.vue';
import ConversationEvents from '../components/ConversationEvents.vue';
import GoalBacklog from '../components/GoalBacklog.vue';
import ThemeToggle from '../components/ThemeToggle.vue';

defineProps({
  workers: Array,
  gitBaseline: String,
});

const params = new URLSearchParams(window.location.search);
const sessionId = ref(params.get('session') || '');
const projectId = ref(params.get('project') || '');
const session = ref(null);
const turns = ref([]);
const events = ref([]);
const capabilities = ref({ sendModes: [] });
const activeTurnId = ref('');
const transcript = ref(null);
const decisionPanel = ref(null);
const composer = ref(null);
const draft = ref('');
const pendingTurn = ref(null);
const action = ref('');
const readError = ref('');
const writeError = ref('');
const writeBlocked = ref(false);
const mode = ref('queue');
const steerTarget = ref('');
let cursor = '';
let eventRead;
let poll;
let goalRequestId;
const pageLifetime = new AbortController();

const binding = computed(() => session.value?.binding);
const canQueue = computed(() => capabilities.value.sendModes.includes('queue'));
const canSteer = computed(() => capabilities.value.sendModes.includes('steer') && !!activeTurnId.value);
const staleSteer = computed(() => mode.value === 'steer' && (!canSteer.value || steerTarget.value !== activeTurnId.value));
const canCompose = computed(() => session.value && !readError.value && !writeBlocked.value &&
  (!binding.value || canQueue.value || canSteer.value || pendingTurn.value));
const canAdjust = computed(() => Boolean(canCompose.value && !action.value && !pendingTurn.value));
const canSend = computed(() => canCompose.value && !action.value && draft.value.trim() &&
  (pendingTurn.value || !binding.value || (mode.value === 'queue' ? canQueue.value : !staleSteer.value)));

function newRequestId() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('');
}

function chooseMode(value) {
  mode.value = value;
  steerTarget.value = value === 'steer' ? activeTurnId.value : '';
}

function clearEventView() {
  events.value = [];
  cursor = '';
  capabilities.value = { sendModes: [] };
  activeTurnId.value = '';
  chooseMode('queue');
}

function clearPending() {
  pendingTurn.value = null;
  draft.value = '';
  writeError.value = '';
}

async function scrollToLatest() {
  await nextTick();
  transcript.value?.scrollTo({ top: transcript.value.scrollHeight });
}

function describeError(error, verb) {
  if (error.status === 403) return `${verb}被拒绝。请确认当前身份拥有会话权限，并通过已接入的试点访问。`;
  if (error.status === 404) return '会话不存在或不可访问。';
  if (error.status === 413) return '输入或会话转录已超过容量限制。';
  return error.status ? error.message : `${verb}失败，请检查连接后重试。`;
}

function syncEvents(summary) {
  const id = summary.id;
  if (eventRead?.id === id) return eventRead.promise;
  const request = { id };
  eventRead = request;
  request.promise = (async () => {
    let next = cursor;
    const rows = [];
    try {
      let page;
      do {
        page = await api.sessionEvents(id, next, pageLifetime.signal);
        if (page?.sessionId !== id || page.dispatchId !== summary.binding.dispatchId ||
            !Array.isArray(page.events) || !Array.isArray(page.capabilities?.sendModes) ||
            typeof page.nextCursor !== 'string' || (page.hasMore && page.nextCursor === next)) {
          throw new Error('Invalid session events');
        }
        rows.push(...page.events);
        next = page.nextCursor;
      } while (page.hasMore);
      if (sessionId.value !== id) return;
      const pane = transcript.value;
      const follow = !pane || pane.scrollHeight - pane.clientHeight - pane.scrollTop <= 32;
      if (rows.length) events.value = events.value.concat(rows);
      cursor = next;
      capabilities.value = page.capabilities;
      activeTurnId.value = page.activeTurnId || '';
      readError.value = '';
      const pending = pendingTurn.value;
      if (pending?.messageId && events.value.some(row => row.type === 'text' && row.messageId === pending.messageId &&
          row.data.speaker === 'human' && row.data.state === (pending.mode === 'queue' ? 'queued' : 'steered') &&
          row.data.text === pending.text && (pending.mode === 'queue' || row.turnId === pending.expectedTurnId))) {
        clearPending();
      }
      if (follow && rows.length) await scrollToLatest();
    } catch (error) {
      if (sessionId.value !== id || pageLifetime.signal.aborted) return;
      if (error.status === 403) {
        session.value = null;
        clearEventView();
      }
      readError.value = error.status === 404 ? '项目会话的事件入口当前不可用。' : describeError(error, '读取会话事件');
    } finally {
      if (eventRead === request) eventRead = null;
    }
  })();
  return request.promise;
}

async function readSession() {
  try {
    const summary = await api.session(sessionId.value, projectId.value);
    if (summary?.id !== sessionId.value || summary.agentId !== 'superagent' ||
        (summary.binding && (summary.binding.purpose !== 'coordinator' || !summary.binding.projectId ||
          !summary.binding.goalId || !summary.binding.dispatchId))) {
      throw new Error('Invalid session summary');
    }
    session.value = summary;
    if (summary.binding) {
      projectId.value = summary.binding.projectId;
      await syncEvents(summary);
      return;
    }
    const result = await api.sessionTurns(sessionId.value);
    if (!Array.isArray(result?.turns)) throw new Error('Invalid session turns');
    turns.value = result.turns;
    readError.value = '';
    // 响应丢失时先按已提交转录核对轮次，再由用户决定是否重试。
    if (pendingTurn.value && turns.value.some(turn => turn.turnId === pendingTurn.value.turnId &&
        turn.transcript.input === pendingTurn.value.input)) {
      clearPending();
    }
  } catch (error) {
    if (error.status === 403 || error.status === 404) {
      session.value = null;
      clearEventView();
    }
    turns.value = [];
    readError.value = describeError(error, '读取会话');
  }
}

async function refreshSession() {
  if (action.value) return;
  action.value = 'read';
  try {
    await readSession();
    await decisionPanel.value?.refresh();
  } finally {
    action.value = '';
  }
  await scrollToLatest();
}

async function createSession() {
  if (action.value || pendingTurn.value) return;
  action.value = 'create';
  const currentId = sessionId.value;
  writeError.value = '';
  const project = projectId.value;
  try {
    const created = project
      ? await api.createSessionGoal(project, goalRequestId ||= newRequestId())
      : await api.createSession();
    if (!created?.id || (project && (created.binding?.projectId !== project || !created.binding.dispatchId))) {
      throw new Error('Invalid session creation response');
    }
    goalRequestId = '';
    sessionId.value = created.id;
    const url = new URL(window.location.href);
    url.searchParams.set('session', created.id);
    window.history.replaceState(window.history.state, '', url);
    session.value = null;
    turns.value = [];
    clearEventView();
    writeBlocked.value = false;
    await readSession();
  } catch (error) {
    if (error.status && error.status < 500) goalRequestId = '';
    writeError.value = project && error.status === 404 ? '项目或项目会话入口当前不可用。' :
      describeError(error, project ? '新建 Goal' : '新建会话');
  } finally {
    action.value = '';
  }
  if (sessionId.value !== currentId && canCompose.value) {
    await nextTick();
    composer.value?.focus();
  }
}

async function sendTurn() {
  if (!canSend.value) return;
  const summary = session.value;
  const bound = summary.binding;
  const input = draft.value.trim();
  const turn = pendingTurn.value || (bound
    ? { messageId: newRequestId(), text: input, mode: mode.value,
        ...(mode.value === 'steer' ? { expectedTurnId: steerTarget.value } : {}) }
    : { turnId: newRequestId(), input });
  action.value = 'send';
  writeError.value = '';
  try {
    if (bound) {
      const receipt = await api.sendSessionMessage(bound.dispatchId, turn);
      const steering = turn.mode === 'steer';
      if (receipt?.sessionId !== summary.id || receipt.dispatchId !== bound.dispatchId || receipt.messageId !== turn.messageId ||
          receipt.mode !== turn.mode || receipt.state !== (steering ? 'steered' : 'queued') ||
          (steering && receipt.turnId !== turn.expectedTurnId)) throw new Error('Invalid message receipt');
    } else {
      const receipt = await api.sendSessionTurn(summary.id, turn);
      if (receipt?.turnId !== turn.turnId) throw new Error('Invalid session turn receipt');
    }
    clearPending();
  } catch (error) {
    const code = error.body?.code;
    if (error.status === 403 || code === 'SESSION_DRAFT_CHANGED') writeBlocked.value = true;
    writeError.value = describeError(error, '发送消息');
    if (code === 'SESSION_DRAFT_CHANGED') writeError.value += '。可新建会话后继续。';
    if (code === 'SESSION_STEER_TURN_CHANGED') {
      steerTarget.value = '';
      writeError.value += '。请重新选择发送方式。';
    }
    if (!error.status || (error.status === 409 && !code) ||
        (error.status >= 500 && code !== 'SESSION_DRAFT_FAILED')) {
      pendingTurn.value = turn;
    } else {
      pendingTurn.value = null;
    }
  }
  try {
    if (bound && session.value) await syncEvents(summary);
    else if (!bound && (!writeError.value || pendingTurn.value)) await readSession();
  } finally {
    action.value = '';
  }
  await scrollToLatest();
}

async function suggestAdjustment(workerName) {
  if (!canAdjust.value) return;
  const instruction = `请让${workerName}：`;
  const existing = draft.value.trimEnd();
  if (!existing.endsWith(instruction)) draft.value = existing ? `${existing}\n${instruction}` : instruction;
  await nextTick();
  composer.value?.focus();
  composer.value?.setSelectionRange(draft.value.length, draft.value.length);
}

onMounted(() => {
  document.title = 'i3 对话工作台';
  if (sessionId.value) refreshSession();
  // 私有事件沿专用游标读取，公开时间线不应透露会话活动。
  poll = setInterval(() => {
    if (binding.value && action.value !== 'create') syncEvents(session.value);
  }, 1000);
});
onUnmounted(() => {
  clearInterval(poll);
  pageLifetime.abort();
});
</script>

<template>
  <div class="conversation-workspace">
    <header class="topbar workspace-topbar">
      <div class="brand">
        <span class="logo" aria-hidden="true">i3</span>
        <h1>对话工作台</h1>
      </div>
      <div class="spacer"></div>
      <ThemeToggle />
      <a class="btn ghost small" href="/">返回交付工作台</a>
    </header>

    <nav class="workspace-jumps row" aria-label="工作台区域">
      <a class="btn ghost small" href="#conversation">对话</a>
      <a class="btn ghost small" href="#goals">Goal</a>
      <a class="btn ghost small" href="#conversation-context">Worker 与证据</a>
    </nav>

    <div class="workspace-columns">
      <aside id="goals" class="workspace-rail goal-rail" aria-label="SuperAgent 与 Goal">
        <section class="card agent-card">
          <div class="ch">
            <h3>SuperAgent</h3>
            <span class="tag t-accent">{{ binding ? '协调会话' : '会话草稿' }}</span>
          </div>
          <template v-if="session">
            <p class="small muted">{{ binding ? '固定执行器版本' : '固定草稿版本' }}</p>
            <code class="small" :title="session.draftVersion">{{ session.draftVersion.slice(0, 19) }}…</code>
          </template>
          <p v-else class="small muted">{{ sessionId ? '会话摘要不可用。' : '尚未打开会话。' }}</p>
        </section>
        <section class="card">
          <div class="ch"><h3>Goal</h3></div>
          <dl v-if="binding" class="binding-details small">
            <dt>项目</dt><dd><code>{{ binding.projectId }}</code></dd>
            <dt>Goal</dt><dd><code :title="binding.goalId">{{ binding.goalId }}</code></dd>
            <dt>协调 Dispatch</dt><dd><code :title="binding.dispatchId">{{ binding.dispatchId }}</code></dd>
          </dl>
          <p v-else-if="projectId" class="muted small">项目 <code>{{ projectId }}</code> 尚未打开 Goal 会话。</p>
          <p v-else class="muted small">从交付台打开项目工作台可新建 Goal。</p>
        </section>
        <GoalBacklog v-if="binding" :key="session.id" :project="binding.projectId" :session-id="session.id"
          :dispatch-id="binding.dispatchId" />
      </aside>

      <main id="conversation" class="workspace-main">
        <section class="card conversation-card" aria-labelledby="conversation-title">
          <div class="ch wrap conversation-heading">
            <h2 id="conversation-title">与 SuperAgent 的对话</h2>
            <div class="spacer"></div>
            <button v-if="sessionId" type="button" class="btn ghost small" :disabled="!!action" @click="refreshSession">刷新会话</button>
            <button type="button" class="btn small" :class="{ primary: !session }" :disabled="!!action || !!pendingTurn" @click="createSession">
              {{ action === 'create' ? '正在新建…' : projectId ? '新建 Goal' : '新建会话' }}
            </button>
          </div>

          <ConversationDecisions v-if="binding" :key="session.id" ref="decisionPanel"
            :dispatch-id="binding.dispatchId" />
          <div ref="transcript" class="conversation-transcript" role="region" aria-label="SuperAgent 转录" tabindex="0">
            <p v-if="readError" class="workspace-error" role="alert">{{ readError }}</p>
            <div v-else-if="action === 'read' && !session" class="workspace-empty muted" role="status">正在读取会话…</div>
            <ConversationEvents v-else-if="binding && events.length" :events="events" />
            <ol v-else-if="turns.length" class="conversation-turns">
              <li v-for="turn in turns" :key="turn.turnId" class="conversation-turn">
                <div class="message message-human">
                  <div class="message-author small">你</div>
                  <div class="message-text">{{ turn.transcript.input }}</div>
                </div>
                <div class="message message-agent">
                  <div class="message-author small">SuperAgent</div>
                  <div class="message-text">{{ turn.transcript.reply }}</div>
                </div>
              </li>
            </ol>
            <div v-else class="workspace-empty">
              <strong>{{ session ? '会话尚无消息' : '尚未打开会话' }}</strong>
              <p class="muted">{{ session ? '可以提出需求，或补充交付约束。' : '新建以开始，或打开已有会话的链接。' }}</p>
            </div>
          </div>

          <p v-if="writeError" class="workspace-error" role="alert">{{ writeError }}</p>
          <div v-if="pendingTurn" class="row wrap small muted">
            <span role="status">发送结果待确认。{{ pendingTurn.messageId ? '查证沿用原消息和发送方式。' : '重试会使用同一轮次和原始消息。' }}</span>
            <button v-if="pendingTurn.messageId" class="btn ghost small" type="button" :disabled="!!action" @click="clearPending">结束查证</button>
          </div>
          <form v-if="session && !readError && (!binding || canCompose)" class="workspace-composer" @submit.prevent="sendTurn">
            <label class="small" for="superagent-input">发给 SuperAgent</label>
            <textarea id="superagent-input" ref="composer" v-model="draft" rows="3" autocomplete="off"
              placeholder="提需求、补约束、改方向" :readonly="!!pendingTurn || !!action || writeBlocked" />
            <div v-if="binding" class="row wrap message-modes" role="group" aria-label="发送方式">
              <button class="btn small" type="button" :aria-pressed="mode === 'queue'"
                :disabled="!!action || !!pendingTurn || !canQueue" @click="chooseMode('queue')">排队</button>
              <button class="btn small" type="button" :aria-pressed="mode === 'steer' && !staleSteer"
                :disabled="!!action || !!pendingTurn || !canSteer" @click="chooseMode('steer')">插话</button>
              <span class="small muted" role="status" v-if="staleSteer">原轮已变化，请重新选择发送方式。</span>
              <span class="small muted" v-else-if="capabilities.steerUnavailable">当前执行器不支持同轮插话。</span>
              <span class="small muted" v-else-if="!canSteer">有可插话的活跃轮次时启用。</span>
            </div>
            <div class="row composer-actions">
              <span class="small muted" role="status">{{ action === 'send' ? (binding ? '正在等待投递结果…' : '等待 SuperAgent 回复…') : '' }}</span>
              <button type="submit" class="btn primary" :disabled="!canSend">{{ pendingTurn ? (pendingTurn.messageId ? '查证消息' : '重试发送') : '发送' }}</button>
            </div>
          </form>
          <p v-else-if="binding && !readError" class="small muted">当前会话暂不可发送，可查看已授权的事件。</p>
        </section>
      </main>

      <aside id="conversation-context" class="workspace-rail context-rail" aria-label="Worker 作业与证据">
        <ConversationContext :workers="workers" :git-baseline="gitBaseline" :can-adjust="canAdjust" @adjust="suggestAdjustment" />
      </aside>
    </div>
  </div>
</template>

<style scoped>
.conversation-workspace{ height:100dvh; display:flex; flex-direction:column; overflow:auto }
.workspace-topbar{ flex:none; gap:10px }
.workspace-topbar h1{ margin:0; font:inherit }
.workspace-topbar a,.workspace-jumps a{ text-decoration:none }
.workspace-jumps{ display:none }
.workspace-columns{ flex:1; min-height:0; display:grid; grid-template-columns:232px minmax(0,1fr) 284px }
.workspace-rail,.workspace-main{ min-width:0; overflow:auto; padding:14px }
.workspace-rail{ background:var(--bg-side) }
.goal-rail{ border-right:1px solid var(--line-1) }
.context-rail{ border-left:1px solid var(--line-1) }
.agent-card{ background:var(--bg-accent-soft); border-color:var(--line-accent) }
.workspace-rail p,.workspace-empty p{ margin:0 }
.agent-card code{ display:block; margin-top:4px; overflow-wrap:anywhere }
.binding-details{ margin:0; overflow-wrap:anywhere }
.binding-details dt{ color:var(--tx-7) }
.binding-details dd{ margin:0 0 6px }
.binding-details code[title]{ display:block; overflow:hidden; text-overflow:ellipsis; white-space:nowrap }
.workspace-main{ padding:16px 20px }
.conversation-card{ min-height:100%; margin:0; display:flex; flex-direction:column; gap:10px }
.conversation-heading{ margin:0 }
.conversation-heading h2{ font-size:14px; margin:0 }
.conversation-transcript{ flex:1 1 0; min-height:180px; overflow:auto; border:1px solid var(--line-c); border-radius:10px; background:var(--bg-inset) }
.workspace-empty{ min-height:100%; padding:20px; display:grid; align-content:center; text-align:center; gap:4px }
.conversation-turns{ margin:0; padding:16px; list-style:none }
.conversation-turn + .conversation-turn{ margin-top:20px }
.message{ border-left:2px solid var(--accent); padding-left:10px }
.message-human{ border-color:var(--info); margin-bottom:12px }
.message-author{ color:var(--tx-6); font-weight:600; margin-bottom:3px }
.message-text{ white-space:pre-wrap; overflow-wrap:anywhere }
.workspace-composer{ display:grid; gap:6px }
.composer-actions{ justify-content:space-between }
.message-modes [aria-pressed="true"]{ background:var(--bg-sel); border-color:var(--line-accent); color:var(--tx-0) }
.workspace-error{ color:var(--err); background:var(--bg-err-soft); border:1px solid var(--line-err); border-radius:7px; padding:8px 10px; margin:0 }
.conversation-transcript > .workspace-error{ margin:12px }
.conversation-workspace :deep(.btn:not(.primary):hover){ color:var(--tx-0) }
.conversation-workspace :deep(:is(button,a,textarea,[tabindex]):focus-visible){ outline:2px solid var(--accent); outline-offset:2px }

@media(max-width:1060px){
  .workspace-columns{ grid-template-columns:188px minmax(0,1fr) 236px }
  .workspace-main{ padding:14px }
}
@media(max-width:800px){
  .workspace-jumps{ display:flex; flex-wrap:wrap; margin:10px 12px 0 }
  .workspace-columns{ display:flex; flex-direction:column; min-height:auto }
  .workspace-main{ order:-1 }
  .workspace-main,.workspace-rail{ overflow:visible; padding:12px }
  .workspace-rail{ border:0; border-top:1px solid var(--line-1) }
  .conversation-transcript{ flex:auto; height:clamp(180px,40dvh,380px) }
  .workspace-topbar{ height:auto; min-height:52px; flex-wrap:wrap; padding-block:8px }
}
</style>
