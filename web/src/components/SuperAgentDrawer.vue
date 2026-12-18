<script setup>
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue';
import { api } from '../api.js';
import {
  S,
  VIEW_LABELS,
  buildConversationURL,
  buildPageContext,
  currentProject,
  currentUnit,
  navigateWorkbench,
  refresh,
  toast,
} from '../store.js';
import { icon } from '../icons.js';
import {
  ATTACHMENT_ACCEPT, addAttachment, attachmentPayload, humanBytes, mergeSpeechFinal,
  readFileAttachment, removeAttachment, speechErrorText, speechRecognitionCtor,
} from '../conversationComposer.js';
import ConversationEvents from './ConversationEvents.vue';
import ConversationDecisions from './ConversationDecisions.vue';

const ARTIFACT_LABELS = {
  brd: 'BRD',
  prd: 'PRD',
  ad: 'AD',
  at: 'AT',
  backlog: 'Backlog',
};

const sessions = ref([]);
const loadingSessions = ref(false);
const activeSession = ref(null);
const events = ref([]);
const activeTurnId = ref('');
const draft = ref('');
const sending = ref(false);
const cancelling = ref(false);
const creating = ref(false);
const readError = ref('');
const writeError = ref('');
const transcriptEl = ref(null);
const composerEl = ref(null);
const decisionPanelEl = ref(null);
const localPendingDecisions = ref(0);
// 抽屉里的附件与语音（Gitee #IL2D3O / #IL2D3L）：与独立对话台共用同一份判定常量。
const attachments = ref([]);
const attachmentErrors = ref([]);
const fileInputEl = ref(null);
const dragActive = ref(false);
const speechSupported = ref(false);
const speechListening = ref(false);
const speechInterim = ref('');
const speechError = ref('');
let recognition = null;

let cursor = '';
let eventsReq = null;
let sessionsReq = null;
let runningPoll = null;
let closed = false;

const activeSessionId = computed({
  get: () => S.agentSessionId,
  set: (val) => { S.agentSessionId = val || ''; },
});

const activeDispatchId = computed(() => {
  if (activeSession.value?.binding?.dispatchId) return activeSession.value.binding.dispatchId;
  const listed = sessions.value.find((s) => s.id === activeSessionId.value);
  if (listed?.dispatchId) return listed.dispatchId;
  return '';
});

const hasPendingQueuedMessage = computed(() => {
  const finished = new Set();
  for (const ev of events.value) {
    if (!ev?.messageId) continue;
    if ((ev.type === 'text' && ev.data?.speaker === 'superagent') || ev.type === 'error') {
      finished.add(ev.messageId);
    }
  }
  // 决策结论的系统消息（Gitee #IL41ZH）也是排队中会跑的一轮：把它算作运行中，
  // 否则批准后到队列真正领取的这段空档里页面看起来是「闲着」。
  return events.value.some(
    (ev) => ev?.type === 'text'
      && (ev.data?.speaker === 'human' || ev.data?.speaker === 'system')
      && ev.data?.state === 'queued'
      && ev.messageId
      && !finished.has(ev.messageId),
  );
});

const isRunning = computed(() => Boolean(activeTurnId.value || sending.value || hasPendingQueuedMessage.value));

watch(isRunning, (val) => {
  S.agentRunning = val;
  syncRunningPoll();
}, { immediate: true });

// 实时跟随左侧工作台上下文的胶囊展示
const pageContext = computed(() => buildPageContext());

const contextSegments = computed(() => {
  const segs = [];
  const viewKey = S.view === 'workers' && S.workersFocus === 'rules' ? 'rules' : S.view;
  segs.push(VIEW_LABELS[viewKey] || viewKey || '工作台');

  const proj = currentProject();
  if (proj && !['home', 'workers', 'notify', 'tech', 'config'].includes(S.view)) {
    segs.push(proj.name || proj.id);
  }
  const unit = currentUnit();
  if (unit && ['plan', 'proto', 'build', 'verify', 'item', 'agent'].includes(S.view)) {
    segs.push(unit.name || unit.id);
  }
  if (S.view === 'item' && S.itemId) {
    segs.push(S.itemId);
  } else if (S.view === 'plan' && S.planTab !== 'history' && S.editArt) {
    segs.push(ARTIFACT_LABELS[S.editArt] || S.editArt.toUpperCase());
  } else if (S.view === 'plan' && S.planTab === 'history') {
    segs.push('提交历史');
  }
  return segs;
});

const contextTooltip = computed(() => {
  const ctx = pageContext.value;
  return [
    ctx.view ? `视图: ${ctx.view}` : '',
    ctx.projectId ? `项目: ${ctx.projectId}` : '',
    ctx.unitId ? `单元: ${ctx.unitId}` : '',
    ctx.itemId ? `工作项: ${ctx.itemId}` : '',
    ctx.artifact ? `制品: ${ctx.artifact}` : '',
  ].filter(Boolean).join(' · ');
});

// 随当前页面上下文动态补充的快捷意图芯片
const quickChips = computed(() => {
  const chips = [
    { label: '总结当前页面状态', prompt: '请结合我当前所在页面，简明总结现状、风险和建议的下一步操作。' },
    { label: '列出待办工作项', prompt: '列出当前项目下的待办与进行中工作项，按优先级说明当前状态。' },
    { label: '帮我新建一条 Backlog 任务', prompt: '请结合当前项目与交付单元，帮我拟定并新建一条 Backlog 工作项（先向我确认标题与验收口径）。' },
  ];
  if (S.view === 'item' && S.itemId) {
    chips.unshift({
      label: `分析 ${S.itemId} 卡点`,
      prompt: `请分析当前工作项 ${S.itemId} 的推进状态、未满足条件与具体建议。`,
    });
  } else if (['plan', 'verify'].includes(S.view) && S.pbcId) {
    chips.unshift({
      label: '检查当前阶段门禁',
      prompt: '请检查当前交付单元的门禁与制品就绪情况，指出缺失项。',
    });
  }
  return chips.slice(0, 4);
});

const fullscreenHref = computed(() => buildConversationURL({
  view: 'chat',
  project: S.projId || activeSession.value?.binding?.projectId || '',
  unit: S.pbcId || '',
  item: S.view === 'item' ? S.itemId : '',
  session: activeSessionId.value || '',
}));

function syncRunningPoll() {
  if (runningPoll) {
    clearInterval(runningPoll);
    runningPoll = null;
  }
  if (!closed && S.agentDrawerOpen && isRunning.value && activeSessionId.value) {
    runningPoll = setInterval(() => {
      if (!closed && S.agentDrawerOpen && activeSessionId.value && !eventsReq) {
        syncEvents({ silent: true });
      }
    }, 1500);
  }
}

function updateGlobalPendingCount(list) {
  const fromList = (list || []).reduce((sum, item) => sum + (Number(item.pendingDecisions) || 0), 0);
  S.agentPendingDecisions = Math.max(fromList, localPendingDecisions.value);
}

async function scrollToLatest(force = false) {
  await nextTick();
  const pane = transcriptEl.value;
  if (!pane) return;
  const nearBottom = pane.scrollHeight - pane.clientHeight - pane.scrollTop <= 64;
  if (force || nearBottom) {
    pane.scrollTo({ top: pane.scrollHeight, behavior: force ? 'smooth' : 'auto' });
  }
}

function describeError(err, actionName) {
  if (!err) return `${actionName}失败`;
  if (err.status === 403) return `${actionName}被拒绝，请确认当前工作台会话已签名。`;
  if (err.status === 404) return '会话或项目不存在。';
  if (err.status === 409) return err.message || '会话状态已变更，请重试。';
  return err.message || `${actionName}失败，请稍后重试。`;
}

function resetEventStream() {
  events.value = [];
  cursor = '';
  activeTurnId.value = '';
  readError.value = '';
  localPendingDecisions.value = 0;
}

async function loadSessions({ autoSelect = true, silent = false } = {}) {
  if (closed) return;
  sessionsReq?.abort();
  const ctrl = new AbortController();
  sessionsReq = ctrl;
  if (!silent) loadingSessions.value = true;
  try {
    const res = await api.listSessions(S.projId || '', 30, ctrl.signal);
    if (ctrl.signal.aborted || closed) return;
    const list = Array.isArray(res?.sessions) ? res.sessions : [];
    sessions.value = list;
    updateGlobalPendingCount(list);

    if (autoSelect) {
      const currentInList = activeSessionId.value && list.some((s) => s.id === activeSessionId.value);
      if (currentInList) {
        // 保持当前选中会话
        if (!activeSession.value || activeSession.value.id !== activeSessionId.value) {
          await selectSession(activeSessionId.value, { forceReload: false });
        }
      } else if (activeSessionId.value) {
        // 可能是 URL 深链指定的会话（跨项目或刚创建），尝试直接读取校验
        const ok = await selectSession(activeSessionId.value, { forceReload: true, fallbackToFirst: true });
        if (!ok && list.length) {
          await selectSession(list[0].id, { forceReload: true });
        }
      } else if (list.length) {
        await selectSession(list[0].id, { forceReload: true });
      } else {
        activeSession.value = null;
        resetEventStream();
      }
    }
  } catch (err) {
    if (ctrl.signal.aborted || closed) return;
    if (!silent) readError.value = describeError(err, '读取会话列表');
  } finally {
    if (sessionsReq === ctrl) sessionsReq = null;
    if (!silent) loadingSessions.value = false;
  }
}

async function selectSession(id, { forceReload = true, fallbackToFirst = false } = {}) {
  if (!id) {
    activeSessionId.value = '';
    activeSession.value = null;
    resetEventStream();
    return false;
  }
  const changed = activeSessionId.value !== id || activeSession.value?.id !== id;
  activeSessionId.value = id;
  if (changed || forceReload) {
    resetEventStream();
  }
  try {
    const summary = await api.getSession(id);
    if (closed || activeSessionId.value !== id) return false;
    activeSession.value = summary;
    await syncEvents({ forceScroll: true });
    return true;
  } catch (err) {
    if (closed || activeSessionId.value !== id) return false;
    if (fallbackToFirst && (err.status === 404 || err.status === 403)) {
      activeSessionId.value = '';
      activeSession.value = null;
      return false;
    }
    readError.value = describeError(err, '读取会话');
    return false;
  }
}

async function syncEvents({ forceScroll = false, silent = false } = {}) {
  const id = activeSessionId.value;
  if (!id || closed) return;
  if (eventsReq?.id === id) return eventsReq.promise;

  const ctrl = new AbortController();
  const req = { id, ctrl };
  eventsReq = req;
  req.promise = (async () => {
    let next = cursor;
    const batch = [];
    try {
      let page;
      do {
        page = await api.getSessionEvents(id, next, ctrl.signal);
        if (ctrl.signal.aborted || closed || activeSessionId.value !== id) return;
        if (Array.isArray(page?.events)) batch.push(...page.events);
        const nextCursor = typeof page?.nextCursor === 'string' ? page.nextCursor : next;
        if (page?.hasMore && nextCursor === next) break;
        next = nextCursor;
      } while (page?.hasMore);

      if (closed || activeSessionId.value !== id) return;
      const hadActive = Boolean(activeTurnId.value);
      if (batch.length) {
        // 按事件 id 去重合并，防止并发拉取重复渲染
        const seen = new Set(events.value.map((e) => e.id));
        const fresh = batch.filter((e) => !seen.has(e.id));
        if (fresh.length) events.value = events.value.concat(fresh);
      }
      cursor = next;
      activeTurnId.value = page?.activeTurnId || '';
      readError.value = '';

      if (batch.length || forceScroll) {
        await scrollToLatest(forceScroll);
      }
      // 当运行态结束时，顺带刷新左侧工作台投影与会话列表（可能产生了新工作项/制品/决策）
      if (hadActive && !activeTurnId.value) {
        loadSessions({ autoSelect: false, silent: true });
        decisionPanelEl.value?.refresh?.();
        refresh();
      }
    } catch (err) {
      if (ctrl.signal.aborted || closed || activeSessionId.value !== id) return;
      if (!silent) readError.value = describeError(err, '读取会话事件');
    } finally {
      if (eventsReq === req) eventsReq = null;
    }
  })();
  return req.promise;
}

async function createNewSession(initialTitle = '') {
  if (creating.value) return null;
  creating.value = true;
  writeError.value = '';
  try {
    const created = await api.createSession(S.projId || '', initialTitle);
    if (!created?.id) throw new Error('未返回有效会话标识');
    activeSession.value = created;
    activeSessionId.value = created.id;
    resetEventStream();
    await loadSessions({ autoSelect: false, silent: true });
    await syncEvents({ forceScroll: true, silent: true });
    await nextTick();
    composerEl.value?.focus({ preventScroll: true });
    return created;
  } catch (err) {
    writeError.value = describeError(err, '新建对话');
    return null;
  } finally {
    creating.value = false;
  }
}

async function sendMessage(overrideText) {
  const text = String(overrideText !== undefined ? overrideText : draft.value).trim();
  // 只有附件、没有文字也允许发送（Gitee #IL2D3O）：附件本身就是这轮输入。
  const attachmentList = overrideText === undefined ? attachmentPayload(attachments.value) : [];
  if ((!text && !attachmentList.length) || sending.value) return;
  writeError.value = '';
  sending.value = true;
  try {
    let id = activeSessionId.value;
    if (!id) {
      const created = await createNewSession(text.slice(0, 36) || attachmentList[0]?.name || '附件对话');
      if (!created?.id) return;
      id = created.id;
    }
    if (attachmentList.length) {
      await api.sendSessionMessage(id, {
        messageId: Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join(''),
        text,
        mode: 'queue',
        attachments: attachmentList,
        ...(pageContext.value ? { pageContext: pageContext.value } : {}),
      });
    } else {
      await api.sendSessionMessage(id, text, pageContext.value);
    }
    if (overrideText === undefined) {
      draft.value = '';
      attachments.value = [];
      attachmentErrors.value = [];
    }
    await syncEvents({ forceScroll: true });
    loadSessions({ autoSelect: false, silent: true });
  } catch (err) {
    writeError.value = describeError(err, '发送消息');
  } finally {
    sending.value = false;
    await nextTick();
    composerEl.value?.focus({ preventScroll: true });
  }
}

// 附件：读文件 → 逐条判定（类型/单份/合计/数量），原因显示在 chip 位置。
async function addDrawerFiles(fileList) {
  attachmentErrors.value = [];
  for (const file of Array.from(fileList || [])) {
    let candidate;
    try {
      candidate = await readFileAttachment(file);
    } catch {
      attachmentErrors.value.push(`${file.name || '文件'} 读取失败，请重新选择`);
      continue;
    }
    const verdict = addAttachment(attachments.value, candidate);
    attachments.value = verdict.list;
    if (verdict.error) attachmentErrors.value.push(verdict.error);
  }
}

function onDrawerDrop(event) {
  dragActive.value = false;
  if (event?.dataTransfer?.files?.length) addDrawerFiles(event.dataTransfer.files);
}

function onDrawerPaste(event) {
  const files = Array.from(event?.clipboardData?.items || [])
    .filter((item) => item.kind === 'file').map((item) => item.getAsFile()).filter(Boolean);
  if (!files.length) return;
  event.preventDefault();
  addDrawerFiles(files);
}

function onDrawerFilePicked(event) {
  addDrawerFiles(event?.target?.files);
  if (event?.target) event.target.value = '';
}

function toggleDrawerSpeech() {
  if (!speechSupported.value) return;
  if (speechListening.value) {
    stopDrawerSpeech();
    return;
  }
  const Ctor = speechRecognitionCtor(window);
  if (!Ctor) {
    speechSupported.value = false;
    return;
  }
  stopDrawerSpeech();
  speechError.value = '';
  speechInterim.value = '';
  try {
    recognition = new Ctor();
  } catch {
    speechSupported.value = false;
    return;
  }
  recognition.lang = 'zh-CN';
  recognition.continuous = true;
  recognition.interimResults = true;
  recognition.onresult = (event) => {
    let interim = '';
    for (let i = event.resultIndex; i < event.results.length; i++) {
      const result = event.results[i];
      const phrase = result[0]?.transcript || '';
      if (result.isFinal) {
        draft.value = mergeSpeechFinal(draft.value, phrase);
        speechInterim.value = '';
      } else {
        interim += phrase;
      }
    }
    if (interim) speechInterim.value = interim;
  };
  recognition.onerror = (event) => {
    if (event?.error && event.error !== 'aborted') speechError.value = speechErrorText(event.error);
    speechListening.value = false;
    speechInterim.value = '';
  };
  recognition.onend = () => {
    speechListening.value = false;
    speechInterim.value = '';
    recognition = null;
  };
  try {
    recognition.start();
    speechListening.value = true;
  } catch {
    speechListening.value = false;
    recognition = null;
    speechError.value = '语音识别启动失败，请重试或改用键盘输入。';
  }
}

function stopDrawerSpeech() {
  if (recognition) {
    try {
      recognition.stop();
    } catch {
      // 已结束的识别再 stop 会抛：忽略即可。
    }
  }
  recognition = null;
  speechListening.value = false;
  speechInterim.value = '';
}

async function stopRunning() {
  const id = activeSessionId.value;
  if (!id || cancelling.value) return;
  cancelling.value = true;
  writeError.value = '';
  try {
    await api.cancelSession(id);
    await syncEvents({ forceScroll: true, silent: true });
    await loadSessions({ autoSelect: false, silent: true });
  } catch (err) {
    writeError.value = describeError(err, '停止执行');
  } finally {
    cancelling.value = false;
  }
}

function handleChipClick(chip) {
  if (isRunning.value) {
    draft.value = chip.prompt;
    composerEl.value?.focus({ preventScroll: true });
    return;
  }
  sendMessage(chip.prompt);
}

function handleSessionSelect(ev) {
  const val = ev.target.value;
  if (val === '__new__') {
    createNewSession();
    return;
  }
  selectSession(val, { forceReload: true });
}

function handleComposerKeydown(ev) {
  if (ev.key === 'Enter' && !ev.shiftKey && !ev.isComposing) {
    ev.preventDefault();
    sendMessage();
  }
}

function onNavigate(navTarget) {
  if (!navTarget) return;
  const ok = navigateWorkbench(navTarget);
  if (ok) {
    // 保持抽屉打开，让用户在左侧实时看到跳转目标并继续协作
    S.agentDrawerOpen = true;
    toast('已在工作台定位到目标位置', 'ok');
  }
}

async function onDecisionResolved() {
  await syncEvents({ forceScroll: true, silent: true });
  await loadSessions({ autoSelect: false, silent: true });
  refresh();
}

function onDecisionCountChange({ pending }) {
  localPendingDecisions.value = pending || 0;
  updateGlobalPendingCount(sessions.value);
}

function sessionOptionLabel(item) {
  const base = item.title || item.goalId || item.id.slice(0, 8);
  const parts = [];
  if (item.running) parts.push('运行中');
  if (item.pendingDecisions > 0) parts.push(`${item.pendingDecisions} 待拍板`);
  if (!parts.length && item.turnCount > 0) parts.push(`${item.turnCount} 轮`);
  return parts.length ? `${base}（${parts.join(' · ')}）` : base;
}

// 消费从其他视图传入的预填提示词
function consumeDraftPrompt() {
  if (S.agentDraftPrompt) {
    draft.value = S.agentDraftPrompt;
    S.agentDraftPrompt = '';
    nextTick(() => composerEl.value?.focus({ preventScroll: true }));
  }
}

watch(() => S.agentDrawerOpen, (open) => {
  syncRunningPoll();
  if (open) {
    loadSessions({ autoSelect: true, silent: false });
    consumeDraftPrompt();
    nextTick(() => {
      scrollToLatest(true);
      composerEl.value?.focus({ preventScroll: true });
    });
  }
});

watch(() => S.agentDraftPrompt, (val) => {
  if (val && S.agentDrawerOpen) consumeDraftPrompt();
});

// 切换项目时自动切到该项目的会话列表
watch(() => S.projId, (projId, prev) => {
  if (projId === prev) return;
  if (activeSession.value?.binding?.projectId && activeSession.value.binding.projectId !== projId) {
    activeSessionId.value = '';
    activeSession.value = null;
    resetEventStream();
  }
  if (S.agentDrawerOpen) {
    loadSessions({ autoSelect: true, silent: false });
  }
});

// 外部（如 URL 恢复或快捷键）更改 agentSessionId 时自动切换
watch(() => S.agentSessionId, (id) => {
  if (S.agentDrawerOpen && id && activeSession.value?.id !== id) {
    selectSession(id, { forceReload: true });
  }
});

// 页面 → 对话 SSE 实时响应：收到 sessions 通道推送立即拉取增量事件与拍板状态
watch(() => S.sessionTick, () => {
  if (!S.agentDrawerOpen) return;
  const ev = S.lastSessionEvent;
  if (activeSessionId.value && (!ev?.data?.sessionId || ev.data.sessionId === activeSessionId.value)) {
    syncEvents({ silent: true });
    decisionPanelEl.value?.refresh?.();
  }
  loadSessions({ autoSelect: false, silent: true });
});

// 页面执行业务操作后（S.tick 脉冲）同步刷新会话列表与当前事件流
watch(() => S.tick, () => {
  if (!S.agentDrawerOpen || !activeSessionId.value) return;
  if (!eventsReq) syncEvents({ silent: true });
});

onMounted(() => {
  // 语音只在浏览器提供构造器时显示（Gitee #IL2D3L）；不支持不渲染按钮，页面不报错。
  speechSupported.value = !!speechRecognitionCtor(window);
  if (S.agentDrawerOpen) {
    loadSessions({ autoSelect: true, silent: false });
    consumeDraftPrompt();
  }
});

onUnmounted(() => {
  closed = true;
  S.agentRunning = false;
  stopDrawerSpeech();
  if (runningPoll) clearInterval(runningPoll);
  eventsReq?.ctrl?.abort();
  sessionsReq?.abort();
});
</script>

<template>
  <aside
    v-if="S.agentDrawerOpen"
    class="sa-drawer"
    aria-label="Super Agent 协作抽屉"
    data-testid="super-agent-drawer"
  >
    <!-- 抽屉顶栏：标题 + 全屏展开 + 关闭 -->
    <header class="sa-head">
      <div class="sa-title">
        <span class="sa-spark" aria-hidden="true">✨</span>
        <strong>Super Agent</strong>
        <span v-if="isRunning" class="sa-run-dot" title="正在执行" aria-label="运行中" />
        <span
          v-if="S.agentPendingDecisions > 0"
          class="tag t-warn sa-badge"
          title="待你拍板的 L2 请求数"
        >{{ S.agentPendingDecisions }} 待拍板</span>
      </div>
      <div class="sa-head-actions">
        <a
          class="btn tiny ghost sa-expand-link"
          :href="fullscreenHref"
          title="在全屏对话工作台中继续当前会话"
          data-testid="super-agent-fullscreen"
        >全屏展开 ↗</a>
        <button
          type="button"
          class="btn tiny ghost sa-close-btn"
          aria-label="收起 Super Agent 抽屉"
          title="收起抽屉（Cmd/Ctrl + K）"
          data-testid="super-agent-close"
          @click="S.agentDrawerOpen = false"
        >×</button>
      </div>
    </header>

    <!-- 会话选择器 + 新建对话 -->
    <div class="sa-session-bar">
      <select
        class="sa-session-select"
        aria-label="切换对话会话"
        data-testid="super-agent-session-select"
        :value="activeSessionId"
        :disabled="loadingSessions || creating"
        @change="handleSessionSelect"
      >
        <option v-if="!sessions.length && !activeSessionId" value="">
          {{ loadingSessions ? '加载会话中…' : '暂无历史会话（发消息自动创建）' }}
        </option>
        <option
          v-if="activeSessionId && !sessions.some((s) => s.id === activeSessionId)"
          :value="activeSessionId"
        >
          当前会话 {{ activeSessionId.slice(0, 8) }}
        </option>
        <option v-for="s in sessions" :key="s.id" :value="s.id">
          {{ sessionOptionLabel(s) }}
        </option>
      </select>
      <button
        type="button"
        class="btn small sa-new-btn"
        data-testid="super-agent-new-session"
        :disabled="creating"
        @click="createNewSession()"
      >
        {{ creating ? '创建中…' : '+ 新建对话' }}
      </button>
    </div>

    <!-- 当前页面上下文实时胶囊 -->
    <div class="sa-context-bar" :title="contextTooltip" data-testid="super-agent-context-capsule">
      <span class="sa-ctx-dot" aria-hidden="true" />
      <span class="sa-ctx-label">当前上下文</span>
      <span class="sa-ctx-path">
        <template v-for="(seg, idx) in contextSegments" :key="idx + seg">
          <span v-if="idx > 0" class="sa-ctx-sep">·</span>
          <span class="sa-ctx-seg" :class="{ last: idx === contextSegments.length - 1 }">{{ seg }}</span>
        </template>
      </span>
    </div>

    <!-- L2 拍板确认区（置顶展示，不淹没在消息流底部） -->
    <ConversationDecisions
      v-if="activeDispatchId"
      ref="decisionPanelEl"
      :key="activeDispatchId"
      :dispatch-id="activeDispatchId"
      compact
      @resolved="onDecisionResolved"
      @navigate="onNavigate"
      @count-change="onDecisionCountChange"
    />

    <!-- 对话事件流主体 -->
    <div ref="transcriptEl" class="sa-body" role="region" aria-label="Super Agent 对话内容">
      <div v-if="readError" class="sa-alert" role="alert">
        {{ readError }}
      </div>

      <ConversationEvents
        v-if="events.length"
        :events="events"
        :session-id="activeSessionId"
        :project-id="S.projId"
        @navigate="onNavigate"
      />

      <div v-else class="sa-empty">
        <div class="sa-empty-title">随时与 Super Agent 协作推进交付</div>
        <p class="small muted">
          我会实时感知你左侧工作台所在的项目、单元、制品与工作项上下文；调用工具后可直接带你定位到对应页面，关键变更通过 L2 拍板由你确认。
        </p>
      </div>

      <!-- 运行中动效与停止按钮 -->
      <div v-if="isRunning" class="sa-thinking" role="status" data-testid="super-agent-thinking">
        <span class="sa-spinner" aria-hidden="true" />
        <span class="sa-thinking-text">Super Agent 正在思考与执行…</span>
        <button
          type="button"
          class="btn tiny danger sa-stop-btn"
          data-testid="super-agent-stop"
          :disabled="cancelling"
          @click="stopRunning"
        >
          {{ cancelling ? '停止中…' : '停止' }}
        </button>
      </div>
    </div>

    <!-- 底部快捷芯片与输入区 -->
    <footer class="sa-footer">
      <div class="sa-chips" aria-label="快捷意图">
        <button
          v-for="chip in quickChips"
          :key="chip.label"
          type="button"
          class="sa-chip"
          :disabled="sending"
          @click="handleChipClick(chip)"
        >{{ chip.label }}</button>
      </div>

      <div v-if="writeError" class="sa-write-err small" role="alert">{{ writeError }}</div>

      <form class="sa-composer" :class="{ 'drag-active': dragActive }" @submit.prevent="sendMessage()"
        @dragover.prevent="dragActive = true" @dragleave.prevent="dragActive = false" @drop.prevent="onDrawerDrop">
        <!-- 附件 chip（Gitee #IL2D3O）：显示名与大小，可逐个移除，超限原因就显示在这里。 -->
        <ul v-if="attachments.length || attachmentErrors.length" class="sa-attachments" aria-label="待发送附件">
          <li v-for="att in attachments" :key="att.name" class="sa-attachment-chip" :data-testid="'attachment-' + att.name">
            <span class="sa-attachment-name" :title="att.name">{{ att.name }}</span>
            <span class="small muted">{{ humanBytes(att.size) }}</span>
            <button type="button" class="sa-attachment-remove" :aria-label="'移除 ' + att.name"
              :disabled="sending" @click="attachments = removeAttachment(attachments, att.name)">×</button>
          </li>
          <li v-for="(reason, i) in attachmentErrors" :key="'err-' + i" class="sa-attachment-error small" role="alert">
            {{ reason }}
          </li>
        </ul>
        <textarea
          ref="composerEl"
          v-model="draft"
          class="sa-input"
          rows="2"
          maxlength="8000"
          aria-label="向 Super Agent 发送消息"
          data-testid="super-agent-input"
          placeholder="向 Super Agent 提问或下达交付指令…（Enter 发送，Shift+Enter 换行；可拖入 .md/.txt/.json 附件）"
          :disabled="sending"
          @keydown="handleComposerKeydown"
          @paste="onDrawerPaste"
        />
        <p v-if="dragActive" class="small sa-drag-hint" role="status">松开即可添加附件（.md / .txt / .json）</p>
        <div v-if="speechSupported || speechError" class="sa-speech row">
          <button v-if="speechSupported" type="button" class="btn tiny" aria-label="语音输入"
            :aria-pressed="speechListening" :class="{ listening: speechListening }" :disabled="sending"
            @click="toggleDrawerSpeech">{{ speechListening ? '停止' : '语音输入' }}</button>
          <span v-if="speechListening" class="small sa-speech-status" role="status">
            正在听…<span v-if="speechInterim" class="sa-speech-interim">{{ speechInterim }}</span>
          </span>
          <span v-else-if="speechError" class="small sa-speech-error" role="alert">{{ speechError }}</span>
        </div>
        <div class="sa-composer-bar">
          <span class="small muted sa-shortcut-hint">Cmd/Ctrl+K 折叠</span>
          <div class="sa-composer-btns">
            <input ref="fileInputEl" type="file" class="sa-file-input" multiple :accept="ATTACHMENT_ACCEPT"
              data-testid="attachment-input" @change="onDrawerFilePicked" />
            <button type="button" class="btn small" aria-label="添加附件" title="添加附件（.md / .txt / .json）"
              :disabled="sending" @click="fileInputEl?.click()">附件</button>
            <button
              v-if="isRunning"
              type="button"
              class="btn small danger"
              :disabled="cancelling"
              @click="stopRunning"
            >{{ cancelling ? '停止中…' : '停止' }}</button>
            <button
              type="submit"
              class="btn small primary"
              data-testid="super-agent-send"
              :disabled="sending || !draft.trim()"
            >
              <span v-html="icon('play', 11)" />
              {{ sending ? '发送中…' : '发送' }}
            </button>
          </div>
        </div>
      </form>
    </footer>
  </aside>
</template>

<style scoped>
.sa-drawer {
  /* 响应式收敛抽屉宽度：在 1280px~1440px 常见视口下平滑收敛，避免压扁中间主工作区（#IL29S2） */
  width: clamp(320px, 27vw, 400px);
  flex: 0 0 clamp(320px, 27vw, 400px);
  max-width: min(400px, calc(100vw - 200px));
  height: 100%;
  background: var(--bg-panel);
  border-left: 1px solid var(--line-c);
  display: flex;
  flex-direction: column;
  min-width: 0;
  overflow: hidden;
  box-shadow: -6px 0 22px var(--shadow-2);
  position: relative;
  z-index: 20;
}

@media (max-width: 1080px) {
  .sa-drawer {
    position: fixed;
    top: 52px;
    right: 0;
    bottom: 0;
    height: auto;
    width: min(400px, 92vw);
    flex: none;
    max-width: 92vw;
    z-index: 40;
  }
}

.sa-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 12px;
  background: var(--bg-top);
  border-bottom: 1px solid var(--line-0);
  flex: 0 0 auto;
  min-width: 0;
}

.sa-title {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 13.5px;
  color: var(--tx-0);
  min-width: 0;
}

.sa-spark {
  font-size: 14px;
}

.sa-run-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--accent);
  box-shadow: 0 0 0 3px var(--bg-accent-soft2);
  animation: sa-pulse 1.3s ease-in-out infinite;
}

.sa-badge {
  font-size: 10px;
  padding: 1px 6px;
}

.sa-head-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: 0 0 auto;
}

.sa-expand-link {
  text-decoration: none;
  color: var(--tx-4);
  font-size: 11px;
  padding: 3px 7px;
}

.sa-expand-link:hover {
  color: var(--accent-tx2);
  border-color: var(--line-accent);
}

.sa-close-btn {
  width: 24px;
  height: 24px;
  padding: 0;
  justify-content: center;
  font-size: 16px;
  line-height: 1;
}

.sa-session-bar {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--line-e);
  background: var(--bg-1);
  flex: 0 0 auto;
}

.sa-session-select {
  flex: 1;
  min-width: 0;
  height: 28px;
  padding: 0 8px;
  border-radius: 6px;
  border: 1px solid var(--line-h);
  background: var(--bg-editor);
  color: var(--tx-1);
  font-size: 12px;
}

.sa-session-select:focus {
  outline: none;
  border-color: var(--accent);
}

.sa-new-btn {
  flex: 0 0 auto;
  height: 28px;
  padding: 0 9px;
}

/* 当前页面上下文实时胶囊 */
.sa-context-bar {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 6px 12px;
  background: var(--bg-accent-soft);
  border-bottom: 1px solid var(--line-accent);
  font-size: 11.5px;
  flex: 0 0 auto;
  min-width: 0;
}

.sa-ctx-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--accent);
  flex: 0 0 auto;
}

.sa-ctx-label {
  color: var(--tx-8);
  font-size: 10.5px;
  flex: 0 0 auto;
}

.sa-ctx-path {
  display: flex;
  align-items: center;
  gap: 4px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
  color: var(--tx-2);
}

.sa-ctx-sep {
  color: var(--tx-10);
}

.sa-ctx-seg.last {
  color: var(--accent-tx2);
  font-weight: 600;
}

.sa-body {
  flex: 1;
  overflow-y: auto;
  overflow-x: hidden;
  min-height: 0;
  min-width: 0;
  display: flex;
  flex-direction: column;
}

.sa-alert {
  margin: 10px 12px 0;
  padding: 8px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-err3);
  background: var(--bg-err-soft3);
  color: var(--err-2);
  font-size: 12px;
}

.sa-empty {
  margin: auto 16px;
  padding: 20px 14px;
  text-align: center;
  border: 1px dashed var(--line-h);
  border-radius: 10px;
  background: var(--bg-card);
}

.sa-empty-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--tx-1);
  margin-bottom: 6px;
}

.sa-empty p {
  margin: 0;
  line-height: 1.6;
}

.sa-thinking {
  margin: 4px 14px 12px;
  padding: 8px 10px;
  border-radius: 8px;
  border: 1px solid var(--line-accent);
  background: var(--bg-accent-soft);
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--accent-tx2);
}

.sa-spinner {
  width: 12px;
  height: 12px;
  border-radius: 50%;
  border: 2px solid var(--line-accent);
  border-top-color: var(--accent);
  animation: sa-spin 0.8s linear infinite;
  flex: 0 0 auto;
}

.sa-thinking-text {
  flex: 1;
  min-width: 0;
}

.sa-stop-btn {
  flex: 0 0 auto;
}

.sa-footer {
  flex: 0 0 auto;
  padding: 8px 12px 10px;
  border-top: 1px solid var(--line-c);
  background: var(--bg-1);
  display: flex;
  flex-direction: column;
  gap: 7px;
  min-width: 0;
  max-width: 100%;
}

.sa-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
}

.sa-chip {
  border: 1px solid var(--line-h);
  background: var(--bg-chip);
  color: var(--tx-3);
  border-radius: 999px;
  padding: 3px 9px;
  font-size: 11px;
  cursor: pointer;
  transition: 0.14s;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sa-chip:hover:not(:disabled) {
  border-color: var(--accent);
  color: var(--accent-tx2);
  background: var(--bg-accent-soft);
}

.sa-chip:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.sa-write-err {
  color: var(--err-2);
  background: var(--bg-err-soft3);
  border: 1px solid var(--line-err3);
  border-radius: 6px;
  padding: 5px 8px;
}

/* 附件 / 语音（Gitee #IL2D3O / #IL2D3L）：与独立对话台共用 conversationComposer.js 的判定。 */
.sa-attachments { list-style: none; margin: 0; padding: 0; display: flex; flex-wrap: wrap; gap: 5px }
.sa-attachment-chip { display: inline-flex; align-items: center; gap: 5px; max-width: 100%; padding: 1px 3px 1px 8px;
  border: 1px solid var(--line-accent); border-radius: 999px; background: var(--bg-accent-soft); font-size: 11px }
.sa-attachment-name { max-width: 180px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--tx-2) }
.sa-attachment-remove { border: 0; background: transparent; color: var(--tx-5); cursor: pointer; font-size: 13px; line-height: 1; padding: 0 3px }
.sa-attachment-remove:hover { color: var(--tx-0) }
.sa-attachment-error { flex-basis: 100%; color: var(--warn-2) }
.sa-composer.drag-active { outline: 2px dashed var(--accent); outline-offset: 3px; border-radius: 9px }
.sa-drag-hint { margin: 0; color: var(--accent-tx2) }
.sa-speech { align-items: center; gap: 8px }
.sa-speech .btn.listening { background: var(--bg-warn-soft); border-color: var(--line-warn2); color: var(--warn-2) }
.sa-speech-status { color: var(--warn-2) }
.sa-speech-interim { color: var(--tx-6); margin-left: 6px; font-style: italic }
.sa-speech-error { color: var(--err-2) }
.sa-file-input { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px; overflow: hidden;
  clip: rect(0 0 0 0); white-space: nowrap; border: 0 }

.sa-composer {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.sa-input {
  width: 100%;
  resize: none;
  padding: 8px 10px;
  border-radius: 8px;
  border: 1px solid var(--line-h);
  background: var(--bg-editor);
  color: var(--tx-1);
  font-family: inherit;
  font-size: 12.5px;
  line-height: 1.5;
}

.sa-input:focus {
  outline: none;
  border-color: var(--accent);
}

.sa-composer-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.sa-shortcut-hint {
  font-size: 10.5px;
}

.sa-composer-btns {
  display: flex;
  align-items: center;
  gap: 6px;
}

@keyframes sa-spin {
  to { transform: rotate(360deg); }
}

@keyframes sa-pulse {
  0%, 100% { opacity: 1; transform: scale(1); }
  50% { opacity: 0.5; transform: scale(0.85); }
}
</style>
