<script setup>
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, useId } from 'vue';
import { api } from '../api.js';
import {
  admitReasons, admitWaivers, avatarOf, badgesOf, boardColumn, cardState, executorOf,
  factDetail, factLabel, groupColumns, itemTag, navSummary, roleLabel, stepStateTone,
} from '../conversationBoard.js';
import {
  createNativeSession, detectServerStampTimezone, formatLocalTime, formatRelativeTime,
  listSessions, plainSnippet,
} from '../sessionClient.js';
import ConversationContext from '../components/ConversationContext.vue';
import ConversationDecisions from '../components/ConversationDecisions.vue';
import ConversationEvents from '../components/ConversationEvents.vue';
import GoalBacklog from '../components/GoalBacklog.vue';
import ThemeToggle from '../components/ThemeToggle.vue';
import { stepDisplayName } from '../derive.js';
import { icon } from '../icons.js';
import {
  ATTACHMENT_ACCEPT, addAttachment, attachmentPayload, humanBytes, mimeFor, mergeSpeechFinal,
  readFileAttachment, recallModel, rememberModel, removeAttachment, resolveModel,
  speechErrorText, speechRecognitionCtor,
} from '../conversationComposer.js';

defineProps({
  workers: Array,
  gitBaseline: String,
});

const ROLE_IDS = ['BA', 'PA', 'DA', 'SA'];

const params = new URLSearchParams(window.location.search);
const rawViewParam = (params.get('view') || '').toLowerCase();
const initialSessionParam = params.get('session') || '';
const initialProjectParam = params.get('project') || '';
const initialUnitParam = params.get('unit') || '';
const initialItemParam = params.get('item') || '';
const initialItemUnitParam = params.get('itemUnit') || '';
const initialGroupParam = params.get('group') || '';
const initialRunParam = params.get('run') || '';
// agentId 是「正在跟谁说话」（Gitee #IL2RJ3）：从 Agent 工厂卡片进来时带上，
// 新建的会话与 SuperAgent 共用同一个入口，只把当事人换掉。
const initialAgentParam = (params.get('agentId') || '').trim();

// 两态共用 /conversation：明确指定 ?view=chat 或带 ?session=（且未强制 view=kanban/board）直接进入对话视图，
// 其余进入看板并严格按 URL 的 project / unit / group / item 恢复筛选与详情选中态。
const view = ref(
  rawViewParam === 'chat'
    ? 'chat'
    : (rawViewParam === 'kanban' || rawViewParam === 'board')
      ? 'board'
      : initialSessionParam
        ? 'chat'
        : 'board',
);
const sessionId = ref(initialSessionParam);
const activeProjectId = ref(initialProjectParam);
// 当前要对话的 Agent：新建会话时落账给服务端，页头据此显示「正在和谁说话」。
const targetAgentId = ref(initialAgentParam);
const activeUnitId = ref(initialUnitParam);
// 从看板切入 Super Agent 协作时记录关联的工作项上下文，发送消息自动携带 pageContext。
const collabContext = ref(
  initialItemParam
    ? {
        projectId: initialProjectParam,
        unitId: initialUnitParam || initialItemUnitParam,
        itemId: initialItemParam,
        title: '',
      }
    : null,
);
const pendingRestoreItem = ref(
  initialItemParam
    ? { id: initialItemParam, unit: initialItemUnitParam || initialUnitParam }
    : null,
);

// ---------- 历史会话列表（#IL26FD GET /api/sessions） ----------
const sessionList = ref([]);
const sessionListLoading = ref(false);
const sessionListError = ref('');
const roleSwitching = ref(false);
const contextRefreshTick = ref(0);
let sessionListSeq = 0;
let sessionListAbort = null;

// ---------- 对话态 ----------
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
let stopSSE = null;
let goalRequestId;
const pageLifetime = new AbortController();

const binding = computed(() => session.value?.binding);
// 页头与气泡上的「和谁说话」：以服务端回执的 agentId 为准，读不到就用 URL 指定的那位，
// 都没有时保持既有称呼 SuperAgent。名字按需从 /api/agents/{id} 读，读不到就退回 ID——
// 页头要能说清「正在和谁说话」，但不能为了这一行字把整份 agents 投影拉进对话页。
const agentNames = ref({});
const conversationAgentLabel = computed(() => {
  const id = String(session.value?.agentId || targetAgentId.value || '').trim();
  if (!id || id === 'superagent') return 'SuperAgent';
  return String(agentNames.value[id] || id);
});
// 页头标题：与具体 Agent 说话时写清是哪一位，与 SuperAgent 时保持原文案（既有页面断言不变）。
const conversationTitle = computed(() => (
  conversationAgentLabel.value === 'SuperAgent'
    ? '与 SuperAgent 的对话'
    : '与 ' + conversationAgentLabel.value + ' 的对话'
));
// resolveAgentName 把当前当事人补成一个名字；失败时保持 ID，页面不因此报错。
async function resolveAgentName(id) {
  const key = String(id || '').trim();
  if (!key || key === 'superagent' || agentNames.value[key]) return;
  try {
    const a = await api.agent(key);
    const label = String(a?.n || a?.name || '').trim();
    if (label) agentNames.value = { ...agentNames.value, [key]: label };
  } catch {
    /* 名字读不到只是显示退回 ID，不影响对话 */
  }
}

const canQueue = computed(() => capabilities.value.sendModes.includes('queue'));
const canSteer = computed(() => capabilities.value.sendModes.includes('steer') && !!activeTurnId.value);
const staleSteer = computed(() => mode.value === 'steer' && (!canSteer.value || steerTarget.value !== activeTurnId.value));
const canCompose = computed(() => session.value && !readError.value && !writeBlocked.value &&
  (!binding.value || canQueue.value || canSteer.value || pendingTurn.value));
const canAdjust = computed(() => Boolean(canCompose.value && !action.value && !pendingTurn.value));
const canSend = computed(() => canCompose.value && !action.value &&
  (draft.value.trim() || attachments.value.length) &&
  (pendingTurn.value || !binding.value || (mode.value === 'queue' ? canQueue.value : !staleSteer.value)));

function newRequestId() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('');
}

function chooseMode(value) {
  mode.value = value;
  steerTarget.value = value === 'steer' ? activeTurnId.value : '';
}

// ---------- 附件 / 模型 / 语音（Gitee #IL2D3O / #IL2D3K / #IL2D3L） ----------
const attachments = ref([]);          // 已加入的附件：name / mime / kind / size / text
const attachmentErrors = ref([]);     // 逐条拒绝原因，显示在 chip 位置
const dragActive = ref(false);
const fileInput = ref(null);

const modelCatalog = ref({ default: '', models: [], source: 'default' });
const selectedModel = ref('');
const modelBusy = ref(false);

const speechSupported = ref(false);
const speechListening = ref(false);
const speechInterim = ref('');
const speechError = ref('');
let recognition = null;

const modelOptions = computed(() => {
  const list = modelCatalog.value?.models || [];
  return list.length ? list : (modelCatalog.value?.default ? [modelCatalog.value.default] : []);
});
const modelSwitchable = computed(() => modelOptions.value.length > 1);
const attachmentTotal = computed(() => attachments.value.reduce((sum, item) => sum + Number(item.size || 0), 0));
// 自由会话（无项目绑定的原生草稿）走 /turns 单轮入口，不承载附件；附件只在项目会话里开放。
const attachmentsEnabled = computed(() => !!binding.value);

async function loadModelCatalog(id = sessionId.value) {
  modelBusy.value = true;
  try {
    const catalog = await api.models();
    if (!catalog || typeof catalog !== 'object') throw new Error('Invalid model catalog');
    modelCatalog.value = {
      default: String(catalog.default || ''),
      models: Array.isArray(catalog.models) ? catalog.models.map(String) : [],
      source: catalog.source || 'default',
    };
    // 切换会话各自恢复：存的是该会话上次的选择，名单变化时回落到默认。
    selectedModel.value = resolveModel(recallModel(window.sessionStorage, id), modelCatalog.value);
  } catch {
    // 模型目录读不到时不让页面报错：只显示默认标签且不带 model 发送。
    modelCatalog.value = { default: '', models: [], source: 'default' };
    selectedModel.value = '';
  } finally {
    modelBusy.value = false;
  }
}

function chooseModel(name) {
  const next = resolveModel(name, modelCatalog.value);
  if (!next || next === selectedModel.value) return;
  selectedModel.value = next;
  rememberModel(window.sessionStorage, sessionId.value, next === modelCatalog.value.default ? '' : next);
}

function resetComposerExtras() {
  attachments.value = [];
  attachmentErrors.value = [];
  stopSpeech();
  speechError.value = '';
  speechInterim.value = '';
}

async function addFiles(fileList) {
  if (!attachmentsEnabled.value) return;
  attachmentErrors.value = [];
  const files = Array.from(fileList || []);
  for (const file of files) {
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
  if (attachments.value.length) {
    await nextTick();
    composer.value?.focus();
  }
}

function dropFiles(event) {
  dragActive.value = false;
  if (!attachmentsEnabled.value) return;
  const files = event?.dataTransfer?.files;
  if (files?.length) addFiles(files);
}

function pickFiles() {
  fileInput.value?.click();
}

function onFilePicked(event) {
  addFiles(event?.target?.files);
  if (event?.target) event.target.value = '';
}

function dropAttachment(name) {
  attachments.value = removeAttachment(attachments.value, name);
  attachmentErrors.value = [];
}

// 粘贴：有文件就当附件，纯文本照常进草稿（默认行为不拦截）。
function onPaste(event) {
  if (!attachmentsEnabled.value) return;
  const items = Array.from(event?.clipboardData?.items || []);
  const files = items.filter((item) => item.kind === 'file').map((item) => item.getAsFile()).filter(Boolean);
  if (!files.length) return;
  event.preventDefault();
  addFiles(files);
}

function toggleSpeech() {
  if (!speechSupported.value) return;
  if (speechListening.value) {
    stopSpeech();
    return;
  }
  startSpeech();
}

function startSpeech() {
  const Ctor = speechRecognitionCtor(window);
  if (!Ctor) {
    speechSupported.value = false;
    return;
  }
  stopSpeech();
  speechError.value = '';
  speechInterim.value = '';
  try {
    recognition = new Ctor();
  } catch {
    speechSupported.value = false;
    recognition = null;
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
        // final 结果追加到草稿末尾并保留原有文字；interim 只做灰字预览。
        draft.value = mergeSpeechFinal(draft.value, phrase);
        speechInterim.value = '';
      } else {
        interim += phrase;
      }
    }
    if (interim) speechInterim.value = interim;
  };
  recognition.onerror = (event) => {
    // 不弹原始错误码：给出中文原因，并在停止态下清理按钮。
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

function stopSpeech() {
  if (recognition) {
    try {
      recognition.stop();
    } catch {
      // 已结束的识别再 stop 会抛：忽略即可，引用在 onend 里置空。
    }
  }
  recognition = null;
  speechListening.value = false;
  speechInterim.value = '';
}

// 附件只显示元数据；点开时按 digest 回读正文（只读弹层，不落任何新事实）。
const attachmentViewer = ref(null);
// 每次打开领一个递增序号，回包按序号认领：回读是异步的，Esc / 遮罩 / 关闭按钮可能在
// 请求回来之前就把弹层关掉，慢回来的旧回包若照旧写状态，已关闭的弹层会自己复现挡住对话区；
// 连点两次时两次回包也会互相覆盖。序号一变（关闭或又开了一次）旧回包一律丢弃。
let attachmentViewerSeq = 0;
// 关闭时顺手中断在途请求，省掉一次没用的正文传输；丢弃判定仍靠序号，不依赖中断是否生效。
let attachmentViewerAbort = null;

function closeAttachmentViewer() {
  attachmentViewerSeq += 1;
  if (attachmentViewerAbort) {
    attachmentViewerAbort.abort();
    attachmentViewerAbort = null;
  }
  attachmentViewer.value = null;
}

// Esc 关闭：弹层没有可聚焦元素时，keydown 不冒泡到这里，所以常驻在 window 上监听。
function onViewerKeydown(event) {
  if (event?.key === 'Escape' && attachmentViewer.value) closeAttachmentViewer();
}

async function openAttachment(att) {
  if (!att?.digest || !sessionId.value) return;
  // 前一次回读若还没回来，先中断它，避免连点时两个回包都在路上。
  if (attachmentViewerAbort) attachmentViewerAbort.abort();
  attachmentViewerSeq += 1;
  const seq = attachmentViewerSeq;
  const controller = new AbortController();
  attachmentViewerAbort = controller;
  attachmentViewer.value = { name: att.name, size: att.bytes, text: '', error: '' };
  try {
    const body = await api.sessionAttachment(sessionId.value, att.name, att.digest, controller.signal);
    // 弹层已被关掉或又开了一次：这个回包过期，不碰任何状态，否则关掉的弹层会复现。
    if (seq !== attachmentViewerSeq || !attachmentViewer.value) return;
    if (typeof body?.text === 'string') attachmentViewer.value = { ...attachmentViewer.value, text: body.text };
    else throw new Error('Invalid attachment');
  } catch (error) {
    // 错误分支同样要先判弹层还在：直接写 null.error 会抛 TypeError（被上层吞掉，表现为无反应）。
    if (seq !== attachmentViewerSeq || !attachmentViewer.value || controller.signal.aborted) return;
    attachmentViewer.value.error = error.status === 404 ? '附件不在当前会话里。' : '附件正文暂时读不到。';
  } finally {
    // 只有仍是自己那一份控制器时才清空，避免把下一次打开的控制器误清。
    if (attachmentViewerAbort === controller) attachmentViewerAbort = null;
  }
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
  // 发送成功后附件与逐条错误一起清空；语音只停识别，不碰已写入的草稿。
  resetComposerExtras();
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

async function readSession(scopedProject = '') {
  if (!sessionId.value) return;
  try {
    const summary = await api.session(sessionId.value, scopedProject);
    // 会话当事人可以是 SuperAgent，也可以是具体 Agent（Gitee #IL2RJ3）：只要求「有一个非空
    // agentId」且绑定形态自洽，不再把归属写死成 superagent——那会把刚建好的 Agent 会话
    // 判成无效摘要。项目协调会话（有 binding）仍只认 superagent，与服务端一致。
    if (summary?.id !== sessionId.value || !String(summary.agentId || '').trim() ||
        (summary.binding && (summary.agentId !== 'superagent' ||
          summary.binding.purpose !== 'coordinator' || !summary.binding.projectId ||
          !summary.binding.goalId || !summary.binding.dispatchId))) {
      throw new Error('Invalid session summary');
    }
    // 本次读到绑定之前，页面是否已经拿着同一条绑定：补绑（对话内建项目后服务端补 session.rebound）
    // 的那一次刷新要顺手把导航与历史会话列表重新读一遍，否则新项目不在左栏、会话列表也还是旧的。
    const hadBinding = !!session.value?.binding;
    session.value = summary;
    resolveAgentName(summary.agentId);
    if (summary.binding) {
      const wasUnbound = !hadBinding;
      if (summary.binding.projectId && activeProjectId.value !== summary.binding.projectId) {
        activeProjectId.value = summary.binding.projectId;
        expandedProjects[summary.binding.projectId] = true;
      }
      // 补绑会话绑定前的单轮转录仍在 /turns 里，绑定后的事件流在 /events 里，两段都要读回来一起呈现。
      if (summary.rebound) await loadReboundTurns(summary);
      syncWorkspaceURL();
      if (wasUnbound) {
        await loadNav();
        loadSessions();
      }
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

// loadReboundTurns 读回补绑会话在绑定前提交的单轮转录。失败不影响事件流：
// 历史轮次读不到就是「判不了」，不在页面上冒充成没发生过。
async function loadReboundTurns(summary) {
  try {
    const result = await api.sessionTurns(summary.id);
    turns.value = Array.isArray(result?.turns) ? result.turns : [];
  } catch {
    turns.value = [];
  }
}

async function loadSessions({ autoSelect = false } = {}) {
  const seq = ++sessionListSeq;
  sessionListAbort?.abort();
  const controller = new AbortController();
  sessionListAbort = controller;
  sessionListLoading.value = true;
  sessionListError.value = '';
  try {
    const res = await listSessions({ project: activeProjectId.value, limit: 30 }, controller.signal);
    if (seq !== sessionListSeq || controller.signal.aborted) return;
    sessionList.value = Array.isArray(res?.sessions) ? res.sessions : [];
    if (autoSelect && !sessionId.value && sessionList.value.length > 0) {
      await openSession(sessionList.value[0]);
    }
  } catch (error) {
    if (seq !== sessionListSeq || controller.signal.aborted) return;
    sessionList.value = [];
    sessionListError.value = describeError(error, '读取历史会话');
  } finally {
    if (seq === sessionListSeq) sessionListLoading.value = false;
  }
}

async function openSession(item) {
  if (!item?.id) return;
  if (sessionId.value === item.id && session.value && !readError.value) {
    syncWorkspaceURL();
    return;
  }
  sessionId.value = item.id;
  if (item.projectId && activeProjectId.value !== item.projectId) {
    activeProjectId.value = item.projectId;
    expandedProjects[item.projectId] = true;
  }
  session.value = null;
  turns.value = [];
  clearEventView();
  readError.value = '';
  writeError.value = '';
  writeBlocked.value = false;
  pendingTurn.value = null;
  resetComposerExtras();
  // 模型选择按会话恢复（Gitee #IL2D3K）：切会话时各自取回上次的选择。
  selectedModel.value = resolveModel(recallModel(window.sessionStorage, item.id), modelCatalog.value);
  syncWorkspaceURL();
  await refreshSession();
  contextRefreshTick.value++;
}

async function refreshSession() {
  if (!sessionId.value || action.value) return;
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
  const project = activeProjectId.value;
  try {
    // 从 Agent 工厂卡片进来时带 agentId（Gitee #IL2RJ3）：会话归属落成那一位；
    // 项目协调会话仍由 SuperAgent 独占，这里只在没有项目时传。
    const created = project
      ? await api.createSessionGoal(project, goalRequestId ||= newRequestId())
      : await createNativeSession({
          requestId: goalRequestId ||= newRequestId(),
          agentId: targetAgentId.value && targetAgentId.value !== 'superagent' ? targetAgentId.value : '',
        });
    if (!created?.id || (project && (created.binding?.projectId !== project || !created.binding.dispatchId))) {
      throw new Error('Invalid session creation response');
    }
    goalRequestId = '';
    sessionId.value = created.id;
    session.value = null;
    turns.value = [];
    clearEventView();
    resetComposerExtras();
    selectedModel.value = resolveModel(recallModel(window.sessionStorage, created.id), modelCatalog.value);
    writeBlocked.value = false;
    syncWorkspaceURL();
    await readSession();
    loadSessions();
    contextRefreshTick.value++;
  } catch (error) {
    if (error.status && error.status < 500) goalRequestId = '';
    writeError.value = project && error.status === 404 ? '项目或项目会话入口当前不可用。' :
      describeError(error, project ? '新建项目会话' : '新建会话');
  } finally {
    action.value = '';
  }
  if (sessionId.value !== currentId && canCompose.value) {
    await nextTick();
    composer.value?.focus();
  }
}

function buildPageContext() {
  if (!collabContext.value?.itemId && !activeUnitId.value && !activeProjectId.value) return undefined;
  const ctx = {
    view: collabContext.value?.itemId ? 'item' : 'conversation',
    url: window.location.pathname + window.location.search,
  };
  if (activeProjectId.value) ctx.projectId = activeProjectId.value;
  const unit = collabContext.value?.unitId || activeUnitId.value;
  if (unit) ctx.unitId = unit;
  if (collabContext.value?.itemId) ctx.itemId = collabContext.value.itemId;
  return ctx;
}

async function sendTurn() {
  if (!canSend.value) return;
  const summary = session.value;
  const bound = summary.binding;
  const input = draft.value.trim();
  const pageContext = buildPageContext();
  // 模型是每轮参数（Gitee #IL2D3K）：只有用户明确选了非默认模型才带 model。
  const model = selectedModel.value && selectedModel.value !== modelCatalog.value.default
    ? selectedModel.value : '';
  // 附件随消息一起提交（Gitee #IL2D3O）：正文已在 chip 里读好，这里只做形状转换。
  const attachmentList = attachmentPayload(attachments.value);
  const turn = pendingTurn.value || (bound
    ? {
        messageId: newRequestId(),
        text: input,
        mode: mode.value,
        ...(mode.value === 'steer' ? { expectedTurnId: steerTarget.value } : {}),
        ...(pageContext ? { pageContext } : {}),
        ...(model ? { model } : {}),
        ...(attachmentList.length ? { attachments: attachmentList } : {}),
      }
    : {
        turnId: newRequestId(),
        input,
        ...(pageContext ? { pageContext } : {}),
        ...(model ? { model } : {}),
      });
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
    // 模型被服务端拒绝（Gitee #IL2D3K）：回落到默认模型并重取白名单，下一条消息即可发送。
    if (code === 'MODEL_NOT_ALLOWED') {
      selectedModel.value = modelCatalog.value.default;
      rememberModel(window.sessionStorage, summary.id, '');
      writeError.value += '。已回到默认模型，请重试。';
      loadModelCatalog(summary.id);
    }
    // 附件被拒（Gitee #IL2D3O）：原因由服务端逐条给出，保留草稿与附件，让用户删掉问题附件再发。
    if (error.status === 413 || (error.status === 400 && turn.attachments)) {
      pendingTurn.value = null;
      writeError.value = error.message || '附件未通过校验，请删除后重试。';
    } else if (!error.status || (error.status === 409 && !code) ||
        (error.status >= 500 && code !== 'SESSION_DRAFT_FAILED')) {
      pendingTurn.value = turn;
    } else {
      pendingTurn.value = null;
    }
  }
  try {
    if (bound && session.value) await syncEvents(summary);
    else if (!bound && (!writeError.value || pendingTurn.value)) await readSession();
    loadSessions();
  } finally {
    action.value = '';
  }
  await scrollToLatest();
}

function handleEventNavigate(target) {
  if (!target || typeof target !== 'object') return;
  const qs = new URLSearchParams();
  const rawView = String(target.view || '').trim().toLowerCase();
  const effectiveView = target.itemId && (!rawView || ['item', 'build', 'unit', 'backlog'].includes(rawView))
    ? 'item'
    : (target.view || '');
  if (effectiveView) qs.set('view', effectiveView);
  const proj = target.projectId || activeProjectId.value;
  if (proj) qs.set('project', proj);
  const unit = target.unitId || activeUnitId.value;
  if (unit) qs.set('unit', unit);
  if (target.itemId) qs.set('item', target.itemId);
  if (target.artifact) qs.set('artifact', target.artifact);
  if (sessionId.value) qs.set('session', sessionId.value);
  qs.set('agent', 'open');
  window.location.href = '/?' + qs.toString();
}

function clearCollabContext() {
  collabContext.value = null;
  syncWorkspaceURL();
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

// ---------- 看板态 ----------
// 看板的数据全部读自既有投影：/api/inbox（工作项 + 执行状态）、/api/units（单元与 HEAD）、
// /api/projects（项目与归档）以及每单元的 /api/state（验收清单、测试、构建、门禁）。
// 不新增接口，也不把后端没有的结论在前端算出来（推导规则见 conversationBoard.js）。

const board = reactive({
  loaded: false,      // 含每单元投影的完整看板已读回
  navLoaded: false,   // 导航三份投影已读回（对话视图只读这一层）
  loading: false,
  error: '',
  items: [],
  units: [],
  projects: [],
  role: '',
  roleName: '',
  signed: false,
  acts: [],
  states: {},       // pbc → /api/state 投影
  stateErrors: {},  // pbc → 读不到的原因
});
const filter = ref(
  initialUnitParam
    ? { kind: 'unit', unit: initialUnitParam }
    : initialProjectParam
      ? { kind: 'project', project: initialProjectParam }
      : initialGroupParam === 'active'
        ? { kind: 'active' }
        : initialGroupParam === 'inbox'
          ? { kind: 'inbox' }
          : { kind: 'all' },
);
const runFilter = ref(['running', 'mine'].includes(initialRunParam) ? initialRunParam : 'all');
const archivedOpen = ref(false);
const expandedProjects = reactive(initialProjectParam ? { [initialProjectParam]: true } : {});
const selectedKey = ref('');
const detail = reactive({
  loading: false,
  pending: '',      // 正在读取的工作项编号：换卡时详情栏据此显示明确的加载态
  error: '',
  item: null,
  facts: [],
  status: null,
  conversationHref: '',
  dispatch: '',
  decisions: [],
  decisionsError: '',
  comment: '',
  commentError: '',
  commentState: '',
  commentBusy: false,
});
const commentId = useId();

let boardTimer = null;
let boardRead = 0;
let detailRead = 0;

function syncURL(patch) {
  const url = new URL(window.location.href);
  for (const [key, value] of Object.entries(patch)) {
    if (value === undefined || value === null || value === '') url.searchParams.delete(key);
    else url.searchParams.set(key, value);
  }
  window.history.replaceState(window.history.state, '', url);
}

// 统一把当前视图、项目/单元/分组筛选、选中卡片与会话 ID 同步到 URL Query，确保 F5 刷新完整保留状态。
function syncWorkspaceURL() {
  if (view.value === 'chat') {
    syncURL({
      view: 'chat',
      project: activeProjectId.value || '',
      unit: activeUnitId.value || '',
      session: sessionId.value || '',
      // 当事人跟着 URL 走：刷新后新建会话仍落到同一位 Agent，而不是悄悄换回 SuperAgent。
      agentId: targetAgentId.value && targetAgentId.value !== 'superagent' ? targetAgentId.value : '',
      item: collabContext.value?.itemId || '',
      itemUnit: '',
      group: '',
      run: '',
    });
    return;
  }
  const current = filter.value;
  let projParam = '';
  let unitParam = '';
  let groupParam = '';
  if (current.kind === 'unit') {
    unitParam = current.unit || '';
    projParam = unitById.value.get(unitParam)?.proj || activeProjectId.value || '';
  } else if (current.kind === 'project') {
    projParam = current.project || '';
  } else if (current.kind === 'active' || current.kind === 'inbox') {
    groupParam = current.kind;
  }
  let itemParam = '';
  let itemUnitParam = '';
  if (selectedKey.value) {
    const slash = selectedKey.value.indexOf('/');
    if (slash > 0) {
      const pbc = selectedKey.value.slice(0, slash);
      itemParam = selectedKey.value.slice(slash + 1);
      if (pbc !== unitParam) itemUnitParam = pbc;
    }
  }
  syncURL({
    view: 'kanban',
    project: projParam,
    unit: unitParam,
    group: groupParam,
    run: runFilter.value !== 'all' ? runFilter.value : '',
    item: itemParam,
    itemUnit: itemUnitParam,
    session: '',
    agentId: '',
  });
}

// 顶栏「返回交付工作台」链接保留当前项目上下文。
const workbenchHomeHref = computed(() => (
  activeProjectId.value
    ? '/?' + new URLSearchParams({ project: activeProjectId.value }).toString()
    : '/'
));

// 左侧图标栏高亮严格互斥：收件箱 / 工作 / 对话 三选一。
const activeRail = computed(() => {
  if (view.value === 'chat') return 'chat';
  if (filter.value.kind === 'inbox') return 'inbox';
  return 'work';
});

function setView(next) {
  if (view.value === next) return;
  view.value = next;
  syncWorkspaceURL();
  // 左栏在两种视图下都显示，切到对话时也要有导航投影；看板自会连单元投影一起读。
  if (next === 'chat') {
    if (!board.navLoaded) loadNav();
    loadSessions({ autoSelect: !sessionId.value });
    if (sessionId.value && !session.value) refreshSession();
  } else if (next === 'board' && !board.loaded) {
    loadBoard();
  }
}

function openInbox() {
  view.value = 'board';
  filter.value = { kind: 'inbox' };
  activeProjectId.value = '';
  activeUnitId.value = '';
  syncWorkspaceURL();
  if (!board.loaded) loadBoard();
}

function openWorkBoard() {
  view.value = 'board';
  if (filter.value.kind === 'inbox') {
    filter.value = { kind: 'all' };
  }
  syncWorkspaceURL();
  if (!board.loaded) loadBoard();
}

function setGroupFilter(kind) {
  filter.value = { kind };
  activeProjectId.value = '';
  activeUnitId.value = '';
  if (view.value === 'chat') {
    syncWorkspaceURL();
    loadSessions();
    contextRefreshTick.value++;
  } else {
    syncWorkspaceURL();
  }
}

function setRunFilter(next) {
  runFilter.value = next;
  syncWorkspaceURL();
}

const unitById = computed(() => new Map(board.units.map(unit => [unit.id, unit])));
const projectById = computed(() => new Map(board.projects.map(project => [project.id, project])));

function unitOf(item) {
  return item ? unitById.value.get(item.pbc) || null : null;
}
function projectOf(item) {
  const unit = unitOf(item);
  return unit ? projectById.value.get(unit.proj) || null : null;
}

const boardTitle = computed(() => {
  const current = filter.value;
  if (current.kind === 'unit') {
    const u = unitById.value.get(current.unit);
    return u ? `${u.name} · 单元看板` : '单元看板';
  }
  if (current.kind === 'project') {
    const p = projectById.value.get(current.project);
    return p ? `${p.name} · 项目看板` : '项目看板';
  }
  if (current.kind === 'active') return '我的智能体在做';
  if (current.kind === 'inbox') return '收件箱 · 待我处理';
  return '全部任务';
});

const activeProjectName = computed(() => (
  activeProjectId.value ? (projectById.value.get(activeProjectId.value)?.name || activeProjectId.value) : ''
));

// 这三个都是计数（number），不是数组：模板里直接插值，判空用 > 0。
// 名字带 Count 就是为了别让人再按 .length 用——number.length 是 undefined，
// 会静默把计数和圆点一起变没。
const activeCount = computed(() => nav.value.activeCount);
const awaitingCount = computed(() => nav.value.awaitingCount);
const pooledUnits = computed(() => nav.value.pooledCount);

function needsMe(item) {
  if (['blocked', 'failed'].includes(item.run)) return true;
  if (['waiting', 'verified'].includes(item.run)) return true;
  if (!item.run || item.run === 'idea') {
    const owner = (item.status && item.status.responsible) || item.owner || '';
    return board.role && owner === board.role;
  }
  return false;
}

// 左栏导航的派生只读 projects / units / items 三份投影（navSummary），
// 不读 board.states：对话视图不拉每单元投影，左栏也必须和看板一模一样。
const nav = computed(() => navSummary(board.projects, board.items, board.units, archivedOpen.value));
const visibleProjects = computed(() => nav.value.projects);
const archivedCount = computed(() => nav.value.archivedCount);
function unitsOfProject(pid) {
  return nav.value.unitsOf(pid);
}

const filteredItems = computed(() => {
  let rows = board.items;
  const current = filter.value;
  if (current.kind === 'inbox') rows = rows.filter(needsMe);
  if (current.kind === 'active') rows = rows.filter((item) => ['run', 'review'].includes(boardColumn(item)));
  if (current.kind === 'project') rows = rows.filter((item) => (unitOf(item) || {}).proj === current.project);
  if (current.kind === 'unit') rows = rows.filter((item) => item.pbc === current.unit);
  if (runFilter.value === 'running') rows = rows.filter((item) => item.run === 'running');
  if (runFilter.value === 'mine') rows = rows.filter(needsMe);
  return rows;
});

function itemAt(item) {
  return (item.status && item.status.updatedAt) || item.at || '';
}

// 列头计数与列内卡片共用 groupColumns 返回的同一个 cards 数组，
// 不在模板里另算一份：两处一旦各自过滤，就会出现截图里「列头 1、实际 2 张」的错位。
const columns = computed(() => groupColumns(filteredItems.value, itemAt));

function stateOf(item) {
  return (item && board.states[item.pbc]) || null;
}

function cardBadges(item) {
  return badgesOf(item, stateOf(item));
}

function tagTone(tone) {
  switch (tone) {
    case 'ok': return 't-ok';
    case 'warn': return 't-warn';
    case 'err': return 't-err';
    case 'info': return 't-info';
    case 'accent': return 't-accent';
    default: return 't-gray';
  }
}

function cardTime(item) {
  return formatRelativeTime(itemAt(item));
}

function cardTimeTitle(item) {
  return formatLocalTime(itemAt(item));
}

function isSelected(item) {
  return selectedKey.value === item.pbc + '/' + item.id;
}

function select(item) {
  selectedKey.value = item.pbc + '/' + item.id;
  syncWorkspaceURL();
  // 换卡时先把上一项的详情清空：否则新标题下会挂着旧事实，直到新读返回；
  // 清空后由 detail.loading / pending 给出明确的「正在读取」态，而不是一块空白。
  detail.item = null;
  detail.status = null;
  detail.facts = [];
  detail.conversationHref = '';
  detail.error = '';
  detail.dispatch = '';
  detail.decisions = [];
  detail.decisionsError = '';
  detail.commentState = '';
  loadDetail(item);
}

// 直达 /conversation（未先访问 /）时自动检查并签发默认角色 Cookie，与 store.js 保持一致。
async function ensureSignedRole() {
  try {
    const inbox = await api.inbox();
    board.role = inbox.role || 'BA';
    board.roleName = inbox.name || roleLabel(board.role);
    board.signed = inbox.signed === true;
    board.acts = inbox.acts || [];
    if (!inbox.signed) {
      const issued = await api.setRole(inbox.role || 'BA');
      board.role = issued.role || 'BA';
      board.roleName = issued.name || roleLabel(board.role);
      board.signed = issued.signed === true;
      board.acts = issued.acts || [];
    }
  } catch (error) {
    board.error = '初始化角色会话失败：' + (error.message || '未知错误');
  }
}

async function switchRole(nextRole) {
  if (roleSwitching.value || nextRole === board.role) return;
  roleSwitching.value = true;
  try {
    const issued = await api.setRole(nextRole);
    board.role = issued.role || nextRole;
    board.roleName = issued.name || roleLabel(board.role);
    board.signed = issued.signed === true;
    board.acts = issued.acts || [];
    writeBlocked.value = false;
    readError.value = '';
    writeError.value = '';
    contextRefreshTick.value++;
    if (view.value === 'board') {
      await loadBoard({ silent: true });
    } else {
      await Promise.all([
        loadNav(),
        loadSessions(),
        sessionId.value ? refreshSession() : Promise.resolve(),
      ]);
    }
  } catch (error) {
    board.error = '切换角色失败：' + (error.message || '未知错误');
  } finally {
    roleSwitching.value = false;
  }
}

function restoreSelectionFromURL() {
  if (activeUnitId.value) {
    const u = unitById.value.get(activeUnitId.value);
    if (u?.proj) {
      if (!activeProjectId.value) activeProjectId.value = u.proj;
      expandedProjects[u.proj] = true;
    }
  } else if (activeProjectId.value) {
    expandedProjects[activeProjectId.value] = true;
  }
  const target = pendingRestoreItem.value;
  if (!target) return;
  pendingRestoreItem.value = null;
  const matched = board.items.find((item) => (
    (target.unit ? item.pbc === target.unit : true) && item.id === target.id
  )) || board.items.find((item) => item.id === target.id);
  if (matched) {
    if (collabContext.value && !collabContext.value.title) {
      collabContext.value = {
        ...collabContext.value,
        projectId: projectOf(matched)?.id || activeProjectId.value,
        unitId: matched.pbc,
        itemId: matched.id,
        title: matched.t || '',
      };
    }
    if (view.value === 'board') {
      selectedKey.value = matched.pbc + '/' + matched.id;
      loadDetail(matched);
    }
  }
}

// 对话视图的左栏与看板共用同一份导航投影：只读 /api/inbox + /api/units + /api/projects，
// 不碰每单元的 /api/state（那是看板卡片才要的验收/测试投影），也不进 8 秒轮询——
// 对话视图靠 SSE + 1 秒会话轮询，导航读一次就够，切回看板时仍由 loadBoard 补齐单元投影。
async function fillNav(read) {
  const [inbox, units, projects] = await Promise.all([api.inbox(), api.units(), api.projects()]);
  // 有更新的读在跑时，这次的结果已经过时，不能再往页面上写。
  if (read !== boardRead) return false;
  board.items = inbox.items || [];
  detectServerStampTimezone(
    board.items.map((item) => ({ iso: item.status?.updatedAt, short: item.at })),
  );
  board.role = inbox.role || '';
  board.roleName = inbox.name || '';
  board.signed = inbox.signed === true;
  board.acts = inbox.acts || [];
  board.units = units.units || [];
  board.projects = projects.projects || [];
  board.error = '';
  board.navLoaded = true;
  restoreSelectionFromURL();
  return true;
}

async function loadNav() {
  const read = ++boardRead;
  try {
    await fillNav(read);
  } catch (error) {
    if (read !== boardRead) return;
    board.error = error.status === 403 ? '当前身份读不到需求池。'
      : '读取导航失败：' + (error.message || '未知错误');
  }
}

async function loadBoard({ silent = false } = {}) {
  const read = ++boardRead;
  if (!silent) board.loading = true;
  try {
    if (!await fillNav(read)) return;
    // 卡片在需求池读回后就能画出来；单元投影（验收清单、测试、tag）可能要几秒，
    // 不能让它把按钮一直钉在「正在读取…」上，卡片先用工作项自身的状态显示。
    board.loading = false;
    await loadStates(read);
    if (read !== boardRead) return;
    board.loaded = true;
    // 看板刷新时详情跟着刷新：右侧那一栏读的是同一轮投影，不能比卡片旧。
    // 但详情正在读时不能另起一次：新读会让在途请求作废（read !== detailRead），
    // 那一栏就会在慢单元上长时间停在空态，看起来像「选中了却没内容」。
    if (selectedKey.value && !detail.loading) {
      const current = board.items.find((item) => item.pbc + '/' + item.id === selectedKey.value);
      if (current) await loadDetail(current, { silent: true });
      else {
        selectedKey.value = '';
        syncWorkspaceURL();
      }
    }
  } catch (error) {
    if (read !== boardRead) return;
    board.error = error.status === 403 ? '当前身份读不到需求池。'
      : '读取看板失败：' + (error.message || '未知错误');
  } finally {
    if (read === boardRead) board.loading = false;
  }
}

async function loadStates(read) {
  const wanted = Array.from(new Set(board.items.map((item) => item.pbc).filter(Boolean)));
  await Promise.all(wanted.map(async (pbc) => {
    try {
      const state = await api.state(pbc);
      if (read !== boardRead) return;
      board.states[pbc] = state;
      delete board.stateErrors[pbc];
    } catch (error) {
      if (read !== boardRead) return;
      // 读不到就如实说「判不了」：卡片只显示工作项自己的状态，不拿别的单元的数冒充。
      board.stateErrors[pbc] = error.status === 404
        ? '单元尚无可读投影。'
        : '读不到单元投影：' + (error.message || '未知错误');
    }
  }));
}

async function loadDetail(item, { silent = false } = {}) {
  const read = ++detailRead;
  // 读的是同一项时保留已渲染的内容做静默刷新；换项或首次读取则显示加载态。
  detail.loading = true;
  detail.pending = item.id || '';
  if (!silent && detail.item && (detail.item.id !== item.id || detail.item.pbc !== item.pbc)) detail.item = null;
  detail.error = '';
  detail.commentError = '';
  faceKey(item);
  try {
    const result = await api.item(item.id, item.pbc);
    if (read !== detailRead) return;
    if (!result?.item || !Array.isArray(result.facts)) throw new Error('Invalid item detail');
    detail.item = result.item;
    detail.status = result.status || null;
    detail.guidance = result.guidance || null;
    detail.reviewRunning = !!(result.reviewRunning || result.guidance?.reviewRunning);
    detail.reviewStage = result.reviewStage || result.guidance?.reviewStage || '';
    // 账本事实按先后落链；详情栏看的是「最近发生了什么」，新的排在上面。
    detail.facts = result.facts.slice().reverse();
    detectServerStampTimezone([
      { iso: result.status?.updatedAt, short: result.item?.at },
      ...result.facts.map((f) => ({ iso: f.at, short: f.payload?.at })),
    ]);
    detail.conversationHref = result.conversationHref || '';
    await loadDecisions(result.conversationHref, read);
  } catch (error) {
    if (read !== detailRead) return;
    detail.error = error.status === 403 ? '当前身份读不到这一项的账本。'
      : error.status === 404 ? '这一项在账本里不存在，可能刚被别处改动。'
        : '读取工作项详情失败：' + (error.message || '未知错误');
    detail.item = null;
    detail.facts = [];
    detail.status = null;
    detail.decisions = [];
    detail.dispatch = '';
    detail.decisionsError = '';
  } finally {
    if (read === detailRead) detail.loading = false;
  }
}

function faceKey(item) {
  // 切换卡片时先把上一项的拍板与评论回执清掉，免得旧结论挂在新标题下。
  if (detail.item && detail.item.id === item.id && detail.item.pbc === item.pbc) return;
  detail.dispatch = '';
  detail.decisions = [];
  detail.decisionsError = '';
  detail.commentState = '';
}

async function loadDecisions(href, read) {
  detail.dispatch = '';
  detail.decisions = [];
  detail.decisionsError = '';
  if (!href) return;
  const url = new URL(href, window.location.href);
  const id = url.searchParams.get('session') || '';
  if (!id) return;
  try {
    const summary = await api.session(id, url.searchParams.get('project') || '');
    const dispatchId = summary?.binding?.dispatchId || '';
    if (read !== detailRead) return;
    if (!dispatchId) return;
    const projection = await api.sessionDecisions(dispatchId);
    if (read !== detailRead) return;
    detail.dispatch = dispatchId;
    // 「待你拍板」只要 L2 + 等待中的：L1 是知会，已决的不再等人。
    detail.decisions = (projection?.decisions || [])
      .filter((decision) => decision.level === 'L2' && decision.state === 'waiting')
      .map((decision) => decision);
  } catch (error) {
    if (read !== detailRead) return;
    detail.dispatch = '';
    detail.decisionsError = error.status === 403
      ? '当前身份无权读取这一项关联会话的拍板。'
      : '读取关联会话的拍板失败，请稍后重试。';
  }
}

const cardStateOf = (item) => cardState(item);
const executor = (item) => executorOf(item);
const tagOf = (item) => itemTag(item, stateOf(item));

const detailWorkbenchHref = computed(() => {
  if (!detail.item) return '/';
  const qs = new URLSearchParams({ view: 'item' });
  const proj = projectOf(detail.item)?.id || activeProjectId.value;
  if (proj) qs.set('project', proj);
  if (detail.item.pbc) qs.set('unit', detail.item.pbc);
  if (detail.item.id) qs.set('item', detail.item.id);
  return '/?' + qs.toString();
});

async function collaborateInChat(item) {
  if (!item) return;
  const projId = projectOf(item)?.id || activeProjectId.value;
  const unitId = item.pbc || activeUnitId.value;
  const itemId = item.id || '';
  if (projId) {
    activeProjectId.value = projId;
    expandedProjects[projId] = true;
  }
  if (unitId) activeUnitId.value = unitId;
  collabContext.value = {
    projectId: projId,
    unitId,
    itemId,
    title: item.t || '',
  };
  view.value = 'chat';
  let linkedSessionId = '';
  if (detail.conversationHref) {
    try {
      const u = new URL(detail.conversationHref, window.location.href);
      linkedSessionId = u.searchParams.get('session') || '';
    } catch {
      linkedSessionId = '';
    }
  }
  if (linkedSessionId) {
    sessionId.value = linkedSessionId;
    session.value = null;
    turns.value = [];
    clearEventView();
  } else if (session.value?.binding?.projectId && projId && session.value.binding.projectId !== projId) {
    sessionId.value = '';
    session.value = null;
    turns.value = [];
    clearEventView();
  }
  syncWorkspaceURL();
  if (!board.navLoaded) await loadNav();
  if (sessionId.value) {
    await Promise.all([refreshSession(), loadSessions()]);
  } else {
    await loadSessions({ autoSelect: true });
    if (!sessionId.value) await createSession();
  }
  contextRefreshTick.value++;
  await nextTick();
  composer.value?.focus();
}

const canComment = computed(() => !!detail.dispatch && !detail.commentBusy && !!detail.comment.trim());

async function sendComment() {
  if (!canComment.value) return;
  const dispatch = detail.dispatch;
  const message = { messageId: newRequestId(), text: detail.comment.trim(), mode: 'queue' };
  detail.commentBusy = true;
  detail.commentError = '';
  detail.commentState = '';
  try {
    const receipt = await api.sendSessionMessage(dispatch, message);
    if (receipt?.dispatchId !== dispatch || receipt.messageId !== message.messageId || receipt.state !== 'queued') {
      throw new Error('Invalid message receipt');
    }
    detail.comment = '';
    detail.commentState = '已排队，SuperAgent 会按顺序处理。';
    await loadDetail(detail.item || { id: '', pbc: '' }, { silent: true });
  } catch (error) {
    detail.commentError = error.status === 403
      ? '评论被拒绝。请确认当前身份拥有会话发送权限。'
      : '评论发送失败：' + (error.message || '请检查连接后重试。');
  } finally {
    detail.commentBusy = false;
  }
}

const gateRows = computed(() => {
  const state = detail.item ? board.states[detail.item.pbc] : null;
  return (state?.gates?.all) || [];
});
const gateSummary = computed(() => {
  const rows = gateRows.value;
  if (!rows.length) return '';
  const passed = rows.filter((gate) => gate.ok && !gate.unknown).length;
  const unknown = rows.filter((gate) => gate.unknown).length;
  const failed = rows.filter((gate) => !gate.ok).length;
  const parts = [`门禁 ${passed}/${rows.length} 过`];
  if (unknown) parts.push(`${unknown} 判不了`);
  if (failed) parts.push(`${failed} 未过`);
  return parts.join(' · ');
});

// 从事实流提取每一步 item.step.done 的权威 RFC3339 时间戳，避免无时区短戳引起时区偏差。
const stepFactAtByIndex = computed(() => {
  const map = new Map();
  // detail.facts 已按新→旧倒序，首次命中即为该步最新落账时间。
  for (const fact of detail.facts) {
    if (fact?.type !== 'item.step.done' || !fact.at) continue;
    const key = fact.payload?.k;
    if (typeof key === 'string' && key) {
      if (!map.has('k:' + key)) {
        map.set('k:' + key, fact.at);
      }
      continue;
    }
    const idx = fact.payload?.step;
    if (typeof idx === 'number' && !map.has(idx)) {
      map.set(idx, fact.at);
    }
  }
  return map;
});

const stepRows = computed(() => {
  const raw = detail.item?.steps || [];
  const realTag = detail.item ? tagOf(detail.item) : '';
  const reviewActive = !!(detail.reviewRunning || detail.guidance?.reviewRunning);
  const reviewRaw = raw.find((s) => s?.k === 'review');
  const buildRaw = raw.find((s) => s?.k === 'build');
  const reviewBlockedBuild = !reviewActive
    && (reviewRaw?.st === 'blocked' || reviewRaw?.st === 'warn')
    && buildRaw?.st === 'todo';
  // 未实际打 tag（tag 为空或处于待打 tag / verified 态）时，最后一步「打 tag 进池」绝不能渲染为已完成绿勾 ✓。
  const awaitingTag = !realTag || ['waiting', 'verified'].includes(detail.item?.run);
  const normalizeStep = (step, total) => {
    const rawStep = raw[step.index];
    const title = rawStep?.k === 'artifacts'
      ? stepDisplayName({ k: 'artifacts', n: step.title || rawStep.n })
      : (step.index === 0 ? stepDisplayName(step.title) : step.title);
    const isTagStep = rawStep?.k === 'tag'
      || /打\s*tag/i.test(step.title || '')
      || (total >= 6 && step.index === total - 1);
    const isReviewStep = rawStep?.k === 'review'
      || /代码评审/i.test(step.title || '');
    const isBuildStep = rawStep?.k === 'build'
      || /构建/.test(step.title || '');
    let state = step.state;
    let statusHint = '';
    let hintClass = '';
    if (isReviewStep) {
      if (reviewActive || rawStep?.st === 'doing' || state === 'doing') {
        state = 'doing';
        statusHint = '评审中';
        hintClass = 't-info';
      } else if (rawStep?.st === 'blocked' || rawStep?.st === 'warn' || state === 'blocked') {
        state = 'blocked';
        statusHint = reviewBlockedBuild ? '需修改 · 已拦截构建' : '需修改';
        hintClass = 't-err';
      } else if (rawStep?.st === 'skipped' || state === 'skipped') {
        state = 'skipped';
        statusHint = '未生成';
        hintClass = 'muted';
      } else if (rawStep?.st === 'done' || state === 'done') {
        state = 'done';
      }
    }
    if (isBuildStep && state === 'todo' && reviewBlockedBuild) {
      statusHint = '评审拦截';
      hintClass = 't-warn';
    }
    if (isTagStep && awaitingTag) {
      if (state === 'done' || state === 'doing' || ['waiting', 'verified'].includes(detail.item?.run)) {
        state = 'waiting';
        statusHint = '待打 tag';
        hintClass = 't-warn';
      }
    }
    const factAt = (rawStep?.k && stepFactAtByIndex.value.get('k:' + rawStep.k))
      || (isBuildStep ? (stepFactAtByIndex.value.get(step.index) || stepFactAtByIndex.value.get(4)) : '')
      || (!isReviewStep && !isBuildStep ? stepFactAtByIndex.value.get(step.index) : '')
      || '';
    const hideAt = (isTagStep && awaitingTag) || (isReviewStep && (state === 'doing' || state === 'skipped'));
    return {
      ...step,
      title,
      state,
      statusHint,
      hintClass,
      hintTitle: isReviewStep && state === 'doing' && detail.reviewStage ? detail.reviewStage : '',
      at: hideAt ? '' : (step.at || factAt || rawStep?.at || ''),
    };
  };

  if (detail.status?.steps?.length) {
    const list = detail.status.steps;
    return list.map((step) => normalizeStep({
      index: step.index,
      title: step.title,
      state: step.state,
      at: step.at || '',
      isNode: step.isNode,
    }, list.length));
  }
  if (raw.length) {
    return raw.map((step, index) => normalizeStep({
      index,
      title: step.n,
      state: step.st === 'done' ? 'done'
        : step.st === 'doing' ? 'doing'
          : step.st === 'blocked' ? 'blocked'
            : step.st === 'skipped' ? 'skipped'
              : detail.item.step === index ? 'doing' : 'todo',
      at: step.at || '',
      isNode: false,
    }, raw.length));
  }
  return [];
});
const detailBadges = computed(() => (detail.item ? badgesOf(detail.item, board.states[detail.item.pbc]) : []));
// 详情用完整理由：卡片只写项数，这里逐条展开，且不截断（推导在 conversationBoard.js）。
const detailAdmitReasons = computed(() => (detail.item ? admitReasons(detail.item) : []));
const detailAdmitWaivers = computed(() => (detail.item ? admitWaivers(detail.item) : []));
const detailTest = computed(() => {
  if (!detail.item) return null;
  const state = board.states[detail.item.pbc];
  return state && state.test && detail.item.version && state.test.commit === detail.item.version ? state.test : null;
});
const detailCommits = computed(() => {
  if (!detail.item) return [];
  const state = board.states[detail.item.pbc];
  return (state?.commits || []).slice(0, 3);
});
const unitLabel = computed(() => {
  if (!detail.item) return '';
  const unit = unitOf(detail.item);
  return unit ? unit.name : detail.item.pbc;
});
const projectLabel = computed(() => {
  if (!detail.item) return '';
  const project = projectOf(detail.item);
  return project ? project.name : '';
});

function factTime(fact) {
  return formatRelativeTime(fact.at);
}
function factTimeTitle(fact) {
  return formatLocalTime(fact.at);
}
function factActor(fact) {
  return roleLabel(fact.actor) || fact.actor || '—';
}
function stepTone(step) {
  if (step.state === 'waiting') return 'warn';
  if (step.state === 'skipped') return 'gray';
  return stepStateTone(step.state);
}
function branchOf(step) {
  // 进行中与待打 tag 均由 CSS 绘制状态圆点，完成显示 ✓，需修改显示 !，未生成显示 –。
  if (step.state === 'done') return '✓';
  if (step.state === 'blocked') return '!';
  if (step.state === 'skipped') return '–';
  return '';
}

function sessionStatusInfo(item) {
  if (item.running || item.status === 'running') return { label: '运行中', cls: 't-info' };
  if (item.status === 'failed') return { label: '失败', cls: 't-err' };
  if (item.status === 'cancelled') return { label: '已取消', cls: 't-gray' };
  return null;
}

function selectProject(id) {
  const sameProject = activeProjectId.value === id;
  activeProjectId.value = id;
  activeUnitId.value = '';
  filter.value = { kind: 'project', project: id };
  if (view.value === 'chat') {
    expandedProjects[id] = sameProject ? !expandedProjects[id] : true;
    // 切换项目后清理上一项目的会话绑定，立即同步 URL 并重拉新项目的历史会话列表。
    if (!sameProject || (session.value?.binding?.projectId && session.value.binding.projectId !== id)) {
      sessionId.value = '';
      session.value = null;
      turns.value = [];
      clearEventView();
      readError.value = '';
      writeError.value = '';
      writeBlocked.value = false;
      pendingTurn.value = null;
      if (collabContext.value?.projectId && collabContext.value.projectId !== id) {
        collabContext.value = null;
      }
    }
    syncWorkspaceURL();
    loadSessions({ autoSelect: !sessionId.value });
    contextRefreshTick.value++;
  } else {
    expandedProjects[id] = !expandedProjects[id];
    syncWorkspaceURL();
  }
}

function selectUnit(unitId) {
  const unit = unitById.value.get(unitId);
  const proj = unit?.proj || activeProjectId.value;
  const projectChanged = Boolean(proj && activeProjectId.value && proj !== activeProjectId.value);
  activeUnitId.value = unitId;
  if (proj) {
    activeProjectId.value = proj;
    expandedProjects[proj] = true;
  }
  filter.value = { kind: 'unit', unit: unitId };
  if (view.value === 'chat') {
    if (projectChanged || (session.value?.binding?.projectId && proj && session.value.binding.projectId !== proj)) {
      sessionId.value = '';
      session.value = null;
      turns.value = [];
      clearEventView();
      readError.value = '';
      writeError.value = '';
      writeBlocked.value = false;
      pendingTurn.value = null;
    }
    syncWorkspaceURL();
    loadSessions({ autoSelect: !sessionId.value });
    contextRefreshTick.value++;
  } else {
    syncWorkspaceURL();
  }
}

function toggleArchived() {
  archivedOpen.value = !archivedOpen.value;
}

onMounted(async () => {
  // 浏览器标签页也带产品名，切到对话台后仍能看出这是「Ginloop」。
  document.title = 'Ginloop · 对话工作台';
  window.addEventListener('keydown', onViewerKeydown);
  // 语音输入只在浏览器提供构造器时显示按钮；不支持时页面不报错（Gitee #IL2D3L）。
  speechSupported.value = !!speechRecognitionCtor(window);
  // 首次直达 /conversation 时先确保已签发 i3_sess 角色 Cookie，再请求会话与看板投影。
  await ensureSignedRole();
  // 签名 Cookie 就绪后再取模型白名单：未签名时后端只回默认模型。
  loadModelCatalog();
  // URL 指定了当事人就先补名字：页头从第一帧起就能说清「正在和谁说话」，
  // 不用等会话回执回来才从 ID 变成名字。
  resolveAgentName(targetAgentId.value);
  if (view.value === 'board') {
    loadBoard();
  } else {
    await loadNav();
    if (sessionId.value) {
      await Promise.all([refreshSession(), loadSessions()]);
    } else if (targetAgentId.value && targetAgentId.value !== 'superagent') {
      // 从 Agent 工厂卡片进来（Gitee #IL2RJ3）：当事人已在 URL 里指定，直接开一条新会话。
      // 这里不自动选中历史里的第一条——那可能是跟另一位说的话，页头会显示成别人的会话。
      await loadSessions();
      await createSession();
    } else {
      await loadSessions({ autoSelect: true });
    }
  }
  contextRefreshTick.value++;

  // 订阅 SSE 事件流：会话状态、工作项或项目变化时即时刷新，减少轮询延迟。
  if (typeof EventSource !== 'undefined') {
    try {
      stopSSE = api.stream('units', () => {
        if (view.value === 'chat') {
          if (binding.value && session.value && action.value !== 'create') syncEvents(session.value);
          loadSessions();
        } else if (!board.loading && !detail.loading) {
          loadBoard({ silent: true });
        }
      });
    } catch {
      stopSSE = null;
    }
  }

  // 私有事件沿专用游标读取，公开时间线不应透露会话活动。
  poll = setInterval(() => {
    if (view.value === 'chat' && binding.value && session.value && action.value !== 'create') syncEvents(session.value);
  }, 1500);
  // 看板跟随账本变化：按固定节奏兜底重读投影。
  boardTimer = setInterval(() => {
    if (view.value === 'board' && !board.loading && !detail.loading) loadBoard({ silent: true });
  }, 8000);
});
onUnmounted(() => {
  window.removeEventListener('keydown', onViewerKeydown);
  clearInterval(poll);
  clearInterval(boardTimer);
  sessionListAbort?.abort();
  if (stopSSE) stopSSE();
  stopSpeech();
  attachmentViewerAbort?.abort();
  pageLifetime.abort();
});
</script>

<template>
  <div class="conversation-workspace">
    <header class="topbar workspace-topbar">
      <div class="brand">
        <span class="logo" aria-hidden="true">G</span>
        <h1>Ginloop · 对话工作台</h1>
      </div>
      <div class="spacer"></div>
      <div class="view-toggle" role="group" aria-label="工作台视图">
        <button type="button" class="btn small" :class="{ primary: view === 'board' }"
          :aria-pressed="view === 'board'" @click="setView('board')">看板</button>
        <button type="button" class="btn small" :class="{ primary: view === 'chat' }"
          :aria-pressed="view === 'chat'" @click="setView('chat')">对话</button>
      </div>
      <div class="rolebar workspace-rolebar" role="group" aria-label="当前工作台角色">
        <button
          v-for="id in ROLE_IDS"
          :key="id"
          type="button"
          class="rolebtn"
          :class="{ on: board.role === id }"
          :aria-pressed="board.role === id"
          :disabled="roleSwitching"
          :title="'切换为 ' + roleLabel(id)"
          @click="switchRole(id)"
        >{{ id }}</button>
      </div>
      <span class="role-badge small" :title="'当前身份：' + (board.roleName || roleLabel(board.role) || 'BA')">
        {{ board.roleName || roleLabel(board.role) || 'BA' }}
      </span>
      <ThemeToggle />
      <a class="btn ghost small" :href="workbenchHomeHref">返回交付工作台</a>
    </header>

    <div class="wb-shell" :class="{ 'is-chat': view === 'chat' }">
      <!-- 图标栏：工作台级导航（收件箱 / 工作 / 对话 高亮严格互斥） -->
      <aside class="wb-rail" aria-label="工作台导航">
        <button type="button" class="wb-rail-item" :class="{ on: activeRail === 'inbox' }"
          :aria-pressed="activeRail === 'inbox'" title="收件箱 · 待你处理的工作项"
          @click="openInbox">
          <span class="wb-ic" aria-hidden="true" v-html="icon('inbox', 16)" />
          <span class="wb-rail-label">收件箱</span>
          <span v-if="awaitingCount > 0" class="wb-dot">{{ awaitingCount }}</span>
        </button>
        <button type="button" class="wb-rail-item" :class="{ on: activeRail === 'work' }"
          :aria-pressed="activeRail === 'work'" title="工作 · 交付阶段看板"
          @click="openWorkBoard">
          <span class="wb-ic" aria-hidden="true" v-html="icon('board', 16)" />
          <span class="wb-rail-label">工作</span>
        </button>
        <a class="wb-rail-item" href="/?view=dashboard" title="团队 · 前往交付工作台总览">
          <span class="wb-ic" aria-hidden="true" v-html="icon('users', 16)" />
          <span class="wb-rail-label">团队</span>
        </a>
        <button type="button" class="wb-rail-item" :class="{ on: activeRail === 'chat' }"
          :aria-pressed="activeRail === 'chat'" title="对话 · 与 SuperAgent 的会话"
          aria-label="对话 · 与 SuperAgent 的会话" @click="setView('chat')">
          <span class="wb-ic" aria-hidden="true" v-html="icon('chat', 16)" />
          <span class="wb-rail-label">对话</span>
        </button>
        <button type="button" class="wb-rail-item" disabled aria-disabled="true"
          title="自动化 · 规划中，本演示未接入">
          <span class="wb-ic" aria-hidden="true" v-html="icon('clock', 16)" />
          <span class="wb-rail-label">自动化</span>
        </button>
      </aside>

      <!-- 导航：分组 + 计数，条目沿用现有投影 -->
      <nav class="wb-nav" aria-label="工作台分类">
        <div class="wb-group">我的工作</div>
        <button type="button" class="wb-row" :class="{ on: view === 'board' && filter.kind === 'active' }"
          :aria-pressed="view === 'board' && filter.kind === 'active'" @click="setGroupFilter('active')">
          <span>我的智能体在做</span><span class="wb-count">{{ activeCount }}</span>
        </button>
        <button type="button" class="wb-row" :class="{ on: view === 'board' && filter.kind === 'all' }"
          :aria-pressed="view === 'board' && filter.kind === 'all'" @click="setGroupFilter('all')">
          <span>全部任务</span><span class="wb-count">{{ board.items.length }}</span>
        </button>

        <div class="wb-group">
          项目<span class="wb-line" aria-hidden="true"></span>
          <button type="button" class="wb-archived" :aria-pressed="archivedOpen"
            :disabled="archivedCount === 0" :title="archivedCount === 0 ? '暂无已归档项目' : '显示或隐藏已归档项目'"
            @click="toggleArchived">已归档 {{ archivedCount }}</button>
        </div>
        <div v-if="!visibleProjects.length" class="wb-hint">还没有可见项目。</div>
        <template v-for="project in visibleProjects" :key="project.id">
          <div class="wb-proj-row" :class="{ on: view === 'chat' ? (activeProjectId === project.id && !activeUnitId) : (filter.kind === 'project' && filter.project === project.id) }">
            <button type="button" class="wb-proj" :aria-expanded="expandedProjects[project.id] === true"
              :data-proj="project.id" @click="selectProject(project.id)">
              <span class="wb-swatch" aria-hidden="true"></span>
              <span class="wb-proj-name" :title="project.name">{{ project.name }}</span>
              <span v-if="project.archived" class="wb-archived-tag">已归档</span>
              <span class="wb-count">{{ unitsOfProject(project.id).length }}</span>
              <span class="wb-chev" :class="{ open: expandedProjects[project.id] === true }" aria-hidden="true"
                v-html="icon('chev', 11)" />
            </button>
          </div>
          <template v-if="expandedProjects[project.id] === true">
            <button v-for="unit in unitsOfProject(project.id)" :key="unit.id" type="button"
              class="wb-row wb-unit-row" :class="{ on: view === 'chat' ? activeUnitId === unit.id : (filter.kind === 'unit' && filter.unit === unit.id) }"
              :aria-pressed="view === 'chat' ? activeUnitId === unit.id : (filter.kind === 'unit' && filter.unit === unit.id)" :data-unit="unit.id"
              @click="selectUnit(unit.id)">
              <span class="wb-unit-name">{{ unit.name }}</span>
              <span class="wb-count mono">{{ unit.head || '—' }}</span>
            </button>
            <div v-if="!unitsOfProject(project.id).length" class="wb-hint wb-hint-sub">还没有交付单元</div>
          </template>
        </template>

        <div class="wb-group">团队<span class="wb-line" aria-hidden="true"></span></div>
        <a class="wb-row wb-link" href="/?view=agents" title="前往交付工作台 Agent 工厂">Agent 工厂</a>
        <a class="wb-row wb-link" href="/?view=rules" title="前往交付工作台规则库">规则库</a>
        <a class="wb-row wb-link" href="/?view=metrics" title="前往交付工作台交付指标">交付指标</a>
      </nav>

      <main class="wb-main">
        <!-- 看板 -->
        <section v-if="view === 'board'" class="board" aria-label="交付阶段看板">
          <div class="board-head">
            <h2>{{ boardTitle }}</h2>
            <span class="board-count small muted">
              {{ filteredItems.length }} 个工作项 · {{ pooledUnits }} 个单元在池
            </span>
            <div class="spacer"></div>
            <div class="board-seg" role="group" aria-label="筛选工作项">
              <button type="button" class="seg-btn" :aria-pressed="runFilter === 'all'"
                :class="{ on: runFilter === 'all' }" @click="setRunFilter('all')">全部</button>
              <button type="button" class="seg-btn" :aria-pressed="runFilter === 'running'"
                :class="{ on: runFilter === 'running' }" @click="setRunFilter('running')">正在跑</button>
              <button type="button" class="seg-btn" :aria-pressed="runFilter === 'mine'"
                :class="{ on: runFilter === 'mine' }" @click="setRunFilter('mine')">等我</button>
            </div>
            <button type="button" class="btn ghost small" :disabled="board.loading" @click="loadBoard()">
              {{ board.loading ? '正在读取…' : '刷新' }}
            </button>
          </div>

          <p v-if="board.error" class="board-error" role="alert">{{ board.error }}</p>
          <p v-for="(reason, pbc) in board.stateErrors" :key="'err-' + pbc" class="board-note small">
            {{ unitById.get(pbc)?.name || pbc }}：{{ reason }}（卡片只显示工作项自身的状态）
          </p>

          <div class="board-cols">
            <section v-for="column in columns" :key="column.key" class="board-col" :class="'tone-' + column.tone"
              :aria-labelledby="'board-col-' + column.key">
              <div class="col-head">
                <span class="col-key" aria-hidden="true"></span>
                <h2 :id="'board-col-' + column.key">{{ column.title }}</h2>
                <span class="col-count" :data-count="column.cards.length">{{ column.cards.length }}</span>
              </div>
              <p v-if="!column.cards.length" class="col-empty small muted">
                {{ board.loaded ? '这一列暂时没有工作项。' : '正在读取…' }}
              </p>
              <ul class="col-list" role="listbox" :aria-label="column.title + '的工作项'">
                <li v-for="item in column.cards" :key="item.pbc + '/' + item.id" role="option"
                  :aria-selected="isSelected(item)" tabindex="0" class="board-card"
                  :class="{ sel: isSelected(item) }" :data-item="item.id" :data-unit="item.pbc"
                  @click="select(item)" @keydown.enter.prevent="select(item)" @keydown.space.prevent="select(item)">
                  <div class="card-top">
                    <span class="card-id mono">{{ item.id }}</span>
                    <span class="card-kind small muted">{{ item.kind }}</span>
                    <span class="card-state" :class="'tone-' + cardStateOf(item).tone" :title="cardStateOf(item).text">
                      <span class="state-dot" aria-hidden="true"></span>{{ cardStateOf(item).text }}
                    </span>
                  </div>
                  <div class="card-title">{{ item.t }}</div>
                  <div class="card-foot">
                    <span class="card-avatar" aria-hidden="true">{{ avatarOf(executor(item)) }}</span>
                    <span class="card-exec">{{ executor(item) }}</span>
                    <span class="card-time" :title="cardTimeTitle(item)">{{ cardTime(item) }}</span>
                  </div>
                  <div v-if="cardBadges(item).length" class="card-badges">
                    <span v-for="badge in cardBadges(item)" :key="badge.text" class="tag" :class="tagTone(badge.tone)"
                      :title="badge.full || badge.text">
                      {{ badge.text }}
                    </span>
                  </div>
                </li>
              </ul>
            </section>
          </div>
        </section>

        <!-- 对话：保留原有三栏（SuperAgent/Goal、转录、Worker 与证据） -->
        <template v-else>
          <nav class="workspace-jumps row" aria-label="对话区域">
            <a class="btn ghost small" href="#conversation">对话</a>
            <a class="btn ghost small" href="#goals">Goal</a>
            <a class="btn ghost small" href="#conversation-context">Worker 与证据</a>
          </nav>
          <div class="workspace-columns">
            <aside id="goals" class="workspace-rail goal-rail" aria-label="历史会话与 Goal">
              <section class="card session-list-card" aria-label="历史会话列表">
                <div class="ch">
                  <h3>历史会话</h3>
                  <span class="tag t-gray">{{ sessionList.length }}</span>
                  <div class="spacer"></div>
                  <button type="button" class="btn tiny primary" :disabled="!!action || !!pendingTurn" @click="createSession">
                    + 新建
                  </button>
                </div>
                <p v-if="activeProjectName" class="small muted session-scope">
                  当前项目：<b>{{ activeProjectName }}</b>
                  <template v-if="activeUnitId"> · {{ unitById.get(activeUnitId)?.name || activeUnitId }}</template>
                </p>
                <p v-else class="small muted session-scope">全部可见会话（点左侧项目可按项目筛选）</p>
                <p v-if="sessionListError" class="small t-err" role="alert">{{ sessionListError }}</p>
                <p v-else-if="sessionListLoading && !sessionList.length" class="small muted">正在加载会话列表…</p>
                <p v-else-if="!sessionList.length" class="small muted">暂无历史会话，点上方「+ 新建」开始对话。</p>
                <ul v-else class="session-list" role="listbox" aria-label="历史会话">
                  <li v-for="item in sessionList" :key="item.id">
                    <button
                      type="button"
                      class="session-item"
                      :class="{ on: item.id === sessionId }"
                      :aria-selected="item.id === sessionId"
                      :data-session="item.id"
                      @click="openSession(item)"
                    >
                      <div class="session-item-top">
                        <span class="session-item-title">{{ item.title || '新对话' }}</span>
                        <span v-if="sessionStatusInfo(item)" class="tag" :class="sessionStatusInfo(item).cls">
                          {{ sessionStatusInfo(item).label }}
                        </span>
                        <span v-if="item.pendingDecisions > 0" class="tag t-warn">
                          待拍板 {{ item.pendingDecisions }}
                        </span>
                      </div>
                      <p v-if="plainSnippet(item.lastMessage)" class="session-item-summary small muted">{{ plainSnippet(item.lastMessage) }}</p>
                      <div class="session-item-meta small muted">
                        <span>{{ roleLabel(item.role) || item.role || '—' }}</span>
                        <span v-if="item.projectId && !activeProjectId">· {{ projectById.get(item.projectId)?.name || item.projectId }}</span>
                        <span class="session-item-time" :title="formatLocalTime(item.updatedAt || item.createdAt)">
                          {{ formatRelativeTime(item.updatedAt || item.createdAt) }}
                        </span>
                      </div>
                    </button>
                  </li>
                </ul>
              </section>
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
                <p v-else-if="activeProjectId" class="muted small">项目 <code>{{ activeProjectId }}</code> 尚未打开 Goal 会话。</p>
                <p v-else class="muted small">选择左侧项目后点「新建项目会话」可绑定项目 Goal。</p>
              </section>
              <GoalBacklog v-if="binding" :key="session.id" :project="binding.projectId" :session-id="session.id"
                :dispatch-id="binding.dispatchId" />
            </aside>

            <main id="conversation" class="workspace-main">
              <section class="card conversation-card" aria-labelledby="conversation-title">
                <div class="ch wrap conversation-heading">
                  <h2 id="conversation-title">{{ conversationTitle }}</h2>
                  <!-- 页头写清「正在和谁说话」（Gitee #IL2RJ3）：与具体 Agent 对话时补一个归属标签，
                       SuperAgent 会话不重复标，既有页面断言保持原样。 -->
                  <span v-if="conversationAgentLabel !== 'SuperAgent'" class="tag t-purple" data-testid="conversation-agent">
                    {{ conversationAgentLabel }}
                  </span>
                  <span v-if="activeProjectName" class="tag t-gray">{{ activeProjectName }}</span>
                  <span v-if="activeUnitId" class="tag t-info">{{ unitById.get(activeUnitId)?.name || activeUnitId }}</span>
                  <div class="spacer"></div>
                  <button v-if="sessionId" type="button" class="btn ghost small" :disabled="!!action" @click="refreshSession">刷新会话</button>
                  <button type="button" class="btn small" :class="{ primary: !session }" :disabled="!!action || !!pendingTurn" @click="createSession">
                    {{ action === 'create' ? '正在新建…' : activeProjectId ? '新建项目会话' : '新建会话' }}
                  </button>
                </div>

                <ConversationDecisions v-if="binding" :key="session.id" ref="decisionPanel"
                  :dispatch-id="binding.dispatchId" />
                <div ref="transcript" class="conversation-transcript" role="region" aria-label="SuperAgent 转录" tabindex="0">
                  <p v-if="readError" class="workspace-error" role="alert">{{ readError }}</p>
                  <div v-else-if="action === 'read' && !session" class="workspace-empty muted" role="status">正在读取会话…</div>
                  <template v-else-if="binding && events.length">
                    <!-- 补绑会话（对话内建项目后补绑定，Gitee #IL31O0）：绑定前的单轮转录排在事件流之前，
                         两段加起来才是这条对话的完整历史。 -->
                    <ol v-if="turns.length" class="conversation-turns" aria-label="绑定前的对话轮次">
                      <li v-for="turn in turns" :key="turn.turnId" class="conversation-turn">
                        <div class="message message-human">
                          <div class="message-author small">你</div>
                          <div class="message-text">{{ turn.transcript.input }}</div>
                        </div>
                        <div class="message message-agent">
                          <div class="message-author small">
                            {{ conversationAgentLabel }}
                            <span v-if="turn.transcript.model" class="message-model small muted">模型：{{ turn.transcript.model }}</span>
                          </div>
                          <div class="message-text">{{ turn.transcript.reply }}</div>
                        </div>
                      </li>
                    </ol>
                    <ConversationEvents :events="events" :session-id="sessionId"
                      :agent-label="conversationAgentLabel"
                      @navigate="handleEventNavigate" @open-attachment="openAttachment" />
                  </template>
                  <ol v-else-if="turns.length" class="conversation-turns">
                    <li v-for="turn in turns" :key="turn.turnId" class="conversation-turn">
                      <div class="message message-human">
                        <div class="message-author small">你</div>
                        <div class="message-text">{{ turn.transcript.input }}</div>
                      </div>
                      <div class="message message-agent">
                        <div class="message-author small">
                          {{ conversationAgentLabel }}
                          <!-- 转录里已有当轮实际模型（Gitee #IL2D3K）：有就显示，没有不显示。 -->
                          <span v-if="turn.transcript.model" class="message-model small muted">模型：{{ turn.transcript.model }}</span>
                        </div>
                        <div class="message-text">{{ turn.transcript.reply }}</div>
                      </div>
                    </li>
                  </ol>
                  <div v-else class="workspace-empty">
                    <strong>{{ session ? '会话尚无消息' : '尚未打开会话' }}</strong>
                    <p class="muted">{{ session ? '可以提出需求，或直接说「帮我建个项目」。' : '新建以开始，或在左侧历史会话列表中选择一条。' }}</p>
                  </div>
                </div>

                <p v-if="writeError" class="workspace-error" role="alert">{{ writeError }}</p>
                <div v-if="pendingTurn" class="row wrap small muted">
                  <span role="status">发送结果待确认。{{ pendingTurn.messageId ? '查证沿用原消息和发送方式。' : '重试会使用同一轮次和原始消息。' }}</span>
                  <button v-if="pendingTurn.messageId" class="btn ghost small" type="button" :disabled="!!action" @click="clearPending">结束查证</button>
                </div>
                <div v-if="collabContext?.itemId" class="collab-context-chip small" data-testid="collab-context-chip">
                  <span>协作上下文：</span>
                  <code class="mono">{{ collabContext.unitId }}</code>
                  <span>·</span>
                  <strong>{{ collabContext.itemId }}</strong>
                  <span v-if="collabContext.title" class="collab-context-title">{{ collabContext.title }}</span>
                  <button type="button" class="collab-context-close" aria-label="移除工作项上下文" @click="clearCollabContext">×</button>
                </div>
                <form v-if="session && !readError && (!binding || canCompose)" class="workspace-composer" @submit.prevent="sendTurn"
                  @dragover.prevent="dragActive = true" @dragleave.prevent="dragActive = false" @drop.prevent="dropFiles"
                  :class="{ 'drag-active': dragActive }" data-testid="workspace-composer">
                  <!-- 输入框的称呼跟着当事人走：aria-label 仍是「发给 …」，既有用例按它找输入框。 -->
                  <label class="small" for="superagent-input">发给 {{ conversationAgentLabel }}</label>
                  <!-- 模型选择（Gitee #IL2D3K）：只有一份模型时不可切换，也不显示下拉。 -->
                  <div class="row wrap composer-model" role="group" aria-label="本轮模型">
                    <span class="small muted">模型</span>
                    <template v-if="modelSwitchable">
                      <button v-for="name in modelOptions" :key="name" type="button" class="btn small model-chip"
                        :aria-pressed="selectedModel === name" :disabled="!!action || !!pendingTurn || modelBusy"
                        :title="name" @click="chooseModel(name)">{{ name }}</button>
                    </template>
                    <span v-else class="model-static" data-testid="model-static">{{ modelOptions[0] || '未配置模型' }}</span>
                  </div>
                  <!-- 附件 chip（Gitee #IL2D3O）：显示名与大小，可逐个移除；超限原因就显示在这里。 -->
                  <ul v-if="attachments.length || attachmentErrors.length" class="composer-attachments" aria-label="待发送附件">
                    <li v-for="att in attachments" :key="att.name" class="attachment-chip" :data-testid="'attachment-' + att.name">
                      <span class="attachment-name" :title="att.name">{{ att.name }}</span>
                      <span class="attachment-size muted">{{ humanBytes(att.size) }}</span>
                      <button type="button" class="attachment-remove" :aria-label="'移除 ' + att.name"
                        :disabled="!!action" @click="dropAttachment(att.name)">×</button>
                    </li>
                    <li v-for="(reason, i) in attachmentErrors" :key="'err-' + i" class="attachment-error small" role="alert">
                      {{ reason }}
                    </li>
                  </ul>
                  <textarea id="superagent-input" ref="composer" v-model="draft" rows="3" autocomplete="off"
                    :placeholder="collabContext?.itemId ? `围绕 ${collabContext.itemId} 提需求、补约束或推进交付…` : (binding ? '提需求、补约束、改方向；可拖入 .md/.txt/.json 附件' : '说一句「帮我建个项目」，从立项到交付都在对话里完成；可拖入 .md/.txt/.json 附件')"
                    :readonly="!!pendingTurn || !!action || writeBlocked" @paste="onPaste" />
                  <p v-if="dragActive" class="composer-drag-hint small" role="status">松开即可添加附件（.md / .txt / .json）</p>
                  <!-- 语音输入（Gitee #IL2D3L）：不支持时整个按钮不渲染，页面不报错。 -->
                  <div v-if="speechSupported || speechError" class="row wrap composer-speech">
                    <button v-if="speechSupported" type="button" class="btn small speech-btn"
                      :class="{ listening: speechListening }" aria-label="语音输入" :aria-pressed="speechListening"
                      :disabled="!!action || !!pendingTurn || writeBlocked" @click="toggleSpeech">
                      {{ speechListening ? '停止' : '语音输入' }}
                    </button>
                    <span v-if="speechListening" class="small speech-status" role="status">
                      正在听…<span v-if="speechInterim" class="speech-interim">{{ speechInterim }}</span>
                    </span>
                    <span v-else-if="speechError" class="small speech-error" role="alert">{{ speechError }}</span>
                  </div>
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
                    <span class="small muted" role="status">{{ action === 'send' ? (binding ? '正在等待投递结果…' : '等待 ' + conversationAgentLabel + ' 回复…') : '' }}</span>
                    <div class="row composer-tools">
                      <!-- 点击选择文件（Gitee #IL2D3O）：accept 与后端接受的文本类型一致。 -->
                      <input ref="fileInput" type="file" class="visually-hidden" multiple :accept="ATTACHMENT_ACCEPT"
                        :disabled="!attachmentsEnabled" data-testid="attachment-input" @change="onFilePicked" />
                      <button type="button" class="btn ghost small" :disabled="!attachmentsEnabled || !!action || !!pendingTurn || writeBlocked"
                        aria-label="添加附件"
                        :title="attachmentsEnabled ? '添加附件（.md / .txt / .json）' : '自由会话不承载附件，请在项目会话中使用'"
                        @click="pickFiles">附件</button>
                      <button type="submit" class="btn primary" :disabled="!canSend">{{ pendingTurn ? (pendingTurn.messageId ? '查证消息' : '重试发送') : '发送' }}</button>
                    </div>
                  </div>
                </form>
                <p v-else-if="binding && !readError" class="small muted">当前会话暂不可发送，可查看已授权的事件。</p>
              </section>
            </main>

            <aside id="conversation-context" class="workspace-rail context-rail" aria-label="Worker 作业与证据">
              <ConversationContext
                :workers="workers"
                :git-baseline="gitBaseline"
                :can-adjust="canAdjust"
                :project-id="activeProjectId"
                :unit-id="activeUnitId"
                :item-id="collabContext?.itemId || ''"
                :session-id="sessionId"
                :refresh-tick="contextRefreshTick"
                :signed-role="board.signed"
                @adjust="suggestAdjustment"
              />
            </aside>
          </div>
        </template>
      </main>

      <!-- 右侧详情：选中卡片的事实流、执行链路、待拍板与评论 -->
      <aside v-if="view === 'board'" class="wb-detail" aria-label="工作项详情">
        <div v-if="!selectedKey" class="detail-empty">
          <strong>选中一张卡片</strong>
          <p class="small muted">右侧会显示这一项的事实流、七步执行链路与待拍板；底部可以直接给关联的 SuperAgent 会话留言。</p>
        </div>
        <template v-else>
          <p v-if="detail.error" class="workspace-error" role="alert">{{ detail.error }}</p>
          <div v-else-if="detail.loading && !detail.item" class="detail-empty" role="status">
            正在读取 {{ detail.pending || '工作项' }} 的账本…
          </div>
          <template v-else-if="detail.item">
            <div class="detail-meta small muted">
              <strong>{{ detail.item.id }}</strong>
              <span>· {{ detail.item.kind }}</span>
              <span v-if="detail.item.by">· 作者 {{ roleLabel(detail.item.by) || detail.item.by }}</span>
              <span class="detail-time" :title="formatLocalTime(detail.status?.updatedAt || detail.item.at)">
                {{ formatRelativeTime(detail.status?.updatedAt || detail.item.at) }}
              </span>
            </div>
            <h3 class="detail-title">{{ detail.item.t }}</h3>

            <div class="detail-pills">
              <span class="pill" :class="tagTone(cardStateOf(detail.item).tone)">{{ cardStateOf(detail.item).text }}</span>
              <span v-for="badge in detailBadges" :key="badge.text" class="pill" :class="tagTone(badge.tone)"
                :title="badge.full || badge.text">
                {{ badge.text }}
              </span>
              <span class="pill">{{ unitLabel }}<template v-if="projectLabel"> · {{ projectLabel }}</template></span>
            </div>

            <div class="detail-actions">
              <a class="btn small" :href="detailWorkbenchHref" data-testid="detail-open-workbench">在交付工作台打开 ↗</a>
              <button type="button" class="btn small primary" data-testid="detail-collab-superagent"
                @click="collaborateInChat(detail.item)">在 Super Agent 中协作</button>
            </div>

            <div class="detail-body small">
              <p v-if="detail.item.accept?.length"><b>验收口径：</b>{{ detail.item.accept.join('；') }}</p>
              <p v-if="detail.item.data?.length"><b>数据范围：</b>{{ detail.item.data.join('、') }}</p>
              <p v-if="detail.item.acceptBy || detail.item.complyBy" class="muted">
                验收人 {{ detail.item.acceptBy || '未指派' }} · 合规背责人 {{ detail.item.complyBy || '未指派' }}
              </p>
              <p class="muted">最近更新 {{ formatLocalTime(detail.status?.updatedAt) }} · 当前节点 {{ detail.status?.node || '判不了' }}</p>
              <p v-if="detail.status?.reason" class="detail-reason">{{ detail.status.reason }}</p>
              <p v-if="detail.status?.backlog?.text" class="muted">{{ detail.status.backlog.text }}</p>
              <p v-if="detailTest?.scope === 'scaffold'" class="muted">
                测试证据范围仅限技术脚手架（{{ detailTest.pass }}/{{ detailTest.total }}），不代表业务验收。
              </p>
              <!-- 卡片只写「准入未过 · N 项」；完整理由在详情里逐条换行，便于核对「缺什么 / 找谁 / 补哪」。 -->
              <div v-if="detailAdmitReasons.length" class="detail-admit" role="list" aria-label="准入拒绝理由">
                <p class="detail-admit-head"><b>准入未过</b> · {{ detailAdmitReasons.length }} 项</p>
                <p v-for="(reason, i) in detailAdmitReasons" :key="i" role="listitem" class="detail-admit-row">
                  <span class="mono">{{ i + 1 }}</span>{{ reason }}
                </p>
              </div>
              <p v-else-if="detailAdmitWaivers.length" class="detail-admit-waivers">
                放行豁免：{{ detailAdmitWaivers.join('；') }}
              </p>
            </div>

            <section class="detail-sec" aria-labelledby="detail-facts-title">
              <div class="sec-head">
                <h4 id="detail-facts-title">动态</h4>
                <span class="small muted">账本事实流</span>
              </div>
              <p v-if="!detail.facts.length" class="small muted">这一项还没有账本事实。</p>
              <div v-else class="detail-feed">
                <div v-for="fact in detail.facts" :key="fact.seq" class="feed-row" :data-fact="fact.type">
                  <span class="feed-avatar" aria-hidden="true">{{ avatarOf(factActor(fact)) }}</span>
                  <div class="feed-main small">
                    <b>{{ factActor(fact) }}</b> {{ factLabel(fact.type) }}
                    <span v-if="factDetail(fact)" class="feed-detail muted">{{ factDetail(fact) }}</span>
                  </div>
                  <span class="feed-time" :title="factTimeTitle(fact)">{{ factTime(fact) }}</span>
                </div>
              </div>
            </section>

            <section class="detail-sec" aria-labelledby="detail-steps-title">
              <div class="sec-head">
                <h4 id="detail-steps-title">执行链路</h4>
                <span class="small muted">{{ stepRows.length }} 步</span>
              </div>
              <div class="detail-plan">
                <div class="plan-head small">
                  <span>{{ unitLabel }} · {{ detail.item.version || '—' }}</span>
                  <span class="muted">{{ tagOf(detail.item) ? 'tag ' + tagOf(detail.item) : '未打 tag' }}</span>
                </div>
                <div v-for="step in stepRows" :key="step.index" class="plan-step small"
                  :class="['tone-' + stepTone(step), { node: step.isNode }]"
                  :title="step.hintTitle || ''">
                  <span class="step-dot" aria-hidden="true">{{ branchOf(step) }}</span>
                  <span class="step-title">{{ step.title }}</span>
                  <span class="step-at" :class="step.hintClass || (step.statusHint ? 't-warn' : '')"
                    :title="step.hintTitle || (step.at ? formatLocalTime(step.at) : '')">
                    {{ step.statusHint || (step.at ? formatRelativeTime(step.at) : '') }}
                  </span>
                </div>
                <p v-if="gateSummary" class="small plan-gates">{{ gateSummary }}</p>
                <div v-if="gateRows.length" class="gate-chips">
                  <span v-for="gate in gateRows" :key="gate.key" class="tag"
                    :class="gate.unknown ? 't-warn' : gate.ok ? 't-ok' : 't-err'"
                    :title="gate.detail">{{ gate.label }}{{ gate.unknown ? ' · 判不了' : gate.ok ? '' : ' · 未过' }}</span>
                </div>
                <p v-if="detailCommits.length" class="small plan-gates">
                  HEAD {{ detailCommits[0].no }}<span v-if="detailCommits[0].digest"> · {{ detailCommits[0].digest.slice(0, 19) }}…</span>
                </p>
              </div>
            </section>

            <section class="detail-sec" aria-labelledby="detail-decisions-title">
              <div class="sec-head">
                <h4 id="detail-decisions-title">待你拍板</h4>
                <span class="small muted">{{ detail.decisions.length }}</span>
              </div>
              <p v-if="detail.decisionsError" class="small t-warn">{{ detail.decisionsError }}</p>
              <p v-else-if="!detail.dispatch && detail.conversationHref" class="small muted">关联会话暂不可读，拍板状态判不了。</p>
              <p v-else-if="!detail.conversationHref" class="small muted">这一项没有关联会话，没有会话级拍板。</p>
              <p v-else-if="!detail.decisions.length" class="small muted">关联会话里没有等待中的 L2 拍板。</p>
              <div v-else class="detail-plan decision-list">
                <div v-for="decision in detail.decisions" :key="decision.id" class="plan-step small decision-row"
                  :data-decision="decision.id">
                  <span class="step-dot warn" aria-hidden="true" />
                  <span class="step-title">{{ decision.question }}</span>
                  <span class="step-at">{{ decision.level }} · 待拍板</span>
                </div>
                <p class="small plan-gates">拍板在「对话」区完成，结论按 ISS-10 落账。</p>
              </div>
            </section>

            <form class="detail-comment" @submit.prevent="sendComment">
              <label class="small" :for="commentId">给关联会话留言</label>
              <textarea :id="commentId" v-model="detail.comment" rows="2" autocomplete="off"
                :readonly="detail.commentBusy" :disabled="!detail.dispatch"
                :placeholder="detail.dispatch ? '补约束、提疑问，按「排队」投递给 SuperAgent' : '这一项没有可投递的关联会话'" />
              <div class="row wrap comment-foot">
                <span v-if="detail.commentError" class="small t-err" role="alert">{{ detail.commentError }}</span>
                <span v-else-if="detail.commentState" class="small t-ok" role="status">{{ detail.commentState }}</span>
                <span v-else-if="!detail.dispatch" class="small muted" role="status">评论需要关联的 Goal 会话。</span>
                <div class="spacer"></div>
                <button type="submit" class="btn small primary" :disabled="!canComment">
                  {{ detail.commentBusy ? '正在投递…' : '发送' }}
                </button>
              </div>
            </form>
          </template>
        </template>
      </aside>
    </div>
  </div>

  <!-- 附件正文只读弹层（Gitee #IL2D3O）：只展示已回读的正文，不写任何新事实。
       Esc 在 window 上监听（见 closeAttachmentViewer 的挂载逻辑）：弹层本身没焦点时也能关。 -->
  <div v-if="attachmentViewer" class="attachment-viewer" role="dialog" aria-modal="true" aria-label="附件正文"
    data-testid="attachment-viewer" @click.self="closeAttachmentViewer">
    <div class="attachment-viewer-card">
      <div class="attachment-viewer-head">
        <strong>{{ attachmentViewer.name }}</strong>
        <span class="small muted">{{ humanBytes(attachmentViewer.size) }}</span>
        <button type="button" class="btn ghost small" aria-label="关闭附件正文" data-testid="attachment-viewer-close"
          @click="closeAttachmentViewer">关闭</button>
      </div>
      <p v-if="attachmentViewer.error" class="workspace-error small" role="alert">{{ attachmentViewer.error }}</p>
      <pre v-else class="attachment-viewer-body" data-testid="attachment-viewer-body">{{ attachmentViewer.text || '正在读取…' }}</pre>
    </div>
  </div>
</template>

<style scoped>
.conversation-workspace{ height:100dvh; display:flex; flex-direction:column; overflow:hidden }
.workspace-topbar{ flex:none; gap:10px }
.workspace-topbar h1{ margin:0; font:inherit }
.workspace-topbar a,.workspace-jumps a{ text-decoration:none }
.view-toggle{ display:flex; gap:2px; padding:2px; border:1px solid var(--line-a); border-radius:8px; background:var(--bg-chip) }
.view-toggle .btn{ border:1px solid transparent; background:transparent }
/* 选中态不能用全局 .btn.primary：它的渐变底被这里的 transparent 覆盖后只剩深棕字，
   深色 1.06:1、浅色 1.11:1（截图里「看板」几乎看不见）。改用 accent-soft 底 + accent-tx2 字，
   与看板里的分段按钮同一套写法，深 8.1:1 / 浅 4.6:1。 */
.conversation-workspace .view-toggle .btn.primary{ background:var(--bg-accent-soft2); border-color:var(--line-accent);
  color:var(--accent-tx2); font-weight:600 }
.workspace-rolebar{ gap:3px; padding:2px }
.workspace-rolebar .rolebtn{ padding:4px 8px; font-size:11px }
.role-badge{ padding:3px 8px; border-radius:999px; border:1px solid var(--line-c); background:var(--bg-chip);
  color:var(--tx-3); white-space:nowrap }

/* 四栏骨架：图标栏 48 / 导航 200 / 看板或对话 / 详情 360 */
.wb-shell{ flex:1; min-height:0; display:grid; grid-template-columns:48px 200px minmax(0,1fr) 360px }
.wb-shell.is-chat{ grid-template-columns:48px 200px minmax(0,1fr) }

.wb-rail{ grid-column:1; background:var(--bg-side); border-right:1px solid var(--line-1); display:flex; flex-direction:column;
  align-items:center; gap:3px; padding:10px 0; min-height:0; overflow:auto }
.wb-rail-item{ position:relative; width:40px; height:46px; padding:0; display:flex; flex-direction:column; align-items:center;
  justify-content:center; gap:3px; border:1px solid transparent; border-radius:8px; background:transparent;
  /* 字号抬到系统下限 10px：9px 在侧栏上最易糊。--tx-7/--tx-6 在浅色下只有 4.4–5.7:1，
     仍用 --tx-5（深 7.8 / 浅 7.4）。按钮默认的 1px 6px 内距会把 40px 压到 26px、三个汉字
     （30px）被截；归零内距后 40px 装得下，仍超过时按 title 截断，不许溢出。 */
  color:var(--tx-5); font-size:10px; line-height:1.2; text-decoration:none; cursor:pointer }
.wb-rail-item:hover{ color:var(--tx-2); background:var(--bg-hover2) }
.wb-rail-item.on{ background:var(--bg-card); border-color:var(--line-c); color:var(--tx-0) }
.wb-rail-item:disabled{ color:var(--tx-4); cursor:not-allowed; opacity:.8 }
.wb-rail-label{ white-space:nowrap; max-width:100%; overflow:hidden; text-overflow:ellipsis }
/* 未读徽标上的数字同样抬到 10px：深色用页面底色墨（5.4:1），浅色下 --bg-0 是浅灰不可读，
   改用 --tx-1 深墨（4.5:1）。两处都是既有 token。 */
body.light .wb-dot{ color:var(--tx-1) }
.wb-dot{ position:absolute; top:3px; right:5px; min-width:13px; height:13px; border-radius:999px;
  background:var(--accent-deep); color:var(--bg-0); font-size:10px; line-height:1;
  display:flex; align-items:center; justify-content:center; padding:0 3px }

.wb-nav{ grid-column:2; background:var(--bg-panel); border-right:1px solid var(--line-1); padding:10px 8px;
  display:flex; flex-direction:column; gap:2px; min-height:0; overflow:auto }
.wb-group{ display:flex; align-items:center; gap:6px; padding:10px 8px 4px; font-size:10.5px; color:var(--tx-6) }
.wb-line{ flex:1; height:1px; background:var(--line-c) }
.wb-archived{ border:0; background:transparent; color:var(--tx-5); font-size:10.5px; padding:0 4px; cursor:pointer;
  border-radius:4px; font-variant-numeric:tabular-nums }
.wb-archived:hover:not(:disabled){ background:var(--bg-el); color:var(--tx-2) }
.wb-archived:disabled{ color:var(--tx-4); opacity:.8; cursor:not-allowed }
.wb-archived[aria-pressed="true"]{ background:var(--bg-sel); color:var(--accent-tx2) }
.wb-row{ display:flex; align-items:center; gap:8px; width:100%; min-height:30px; padding:0 8px; border:1px solid transparent;
  border-radius:6px; background:transparent; color:var(--tx-5); font-size:12.5px; text-align:start; cursor:pointer;
  text-decoration:none }
.wb-row:hover{ background:var(--bg-hover3); color:var(--tx-2) }
.wb-row.on{ background:var(--bg-sel); color:var(--accent-tx2) }
.wb-count{ margin-left:auto; font-size:10.5px; color:var(--tx-5); font-variant-numeric:tabular-nums }
.wb-row.on .wb-count{ color:var(--tx-6) }
.wb-proj-row{ display:flex; align-items:center }
.wb-proj{ display:flex; align-items:center; gap:7px; width:100%; min-height:30px; padding:0 8px; border:1px solid transparent;
  border-radius:6px; background:transparent; color:var(--tx-5); font-size:12px; cursor:pointer; text-align:start }
.wb-proj:hover{ background:var(--bg-hover3); color:var(--tx-2) }
.wb-proj-row.on .wb-proj{ background:var(--bg-sel); color:var(--accent-tx2) }
.wb-swatch{ width:7px; height:7px; border-radius:2px; background:var(--info); flex:0 0 auto }
.wb-proj-name{ overflow:hidden; text-overflow:ellipsis; white-space:nowrap }
.wb-archived-tag{ font-size:10px; color:var(--tx-5); border:1px solid var(--line-g); border-radius:4px; padding:0 4px }
.wb-chev{ margin-left:4px; color:var(--tx-6); display:inline-flex; transition:transform .15s }
.wb-chev.open{ transform:rotate(90deg) }
.wb-unit-row{ padding-left:20px; font-size:11.5px }
.wb-unit-name{ overflow:hidden; text-overflow:ellipsis; white-space:nowrap }
.wb-hint{ padding:4px 10px; font-size:11px; color:var(--tx-5) }
.wb-hint-sub{ padding-left:20px }
.wb-link{ color:var(--tx-5) }

.wb-main{ grid-column:3; min-width:0; min-height:0; display:flex; flex-direction:column; overflow:hidden }

/* 看板 */
.board{ flex:1; min-height:0; display:flex; flex-direction:column; background:var(--bg-0) }
.board-head{ display:flex; align-items:center; gap:10px; padding:12px 14px 10px; flex-wrap:wrap }
.board-head h2{ margin:0; font-size:14px; font-weight:650; color:var(--tx-1) }
.board-count{ white-space:nowrap; color:var(--tx-5) }
.board-seg{ display:flex; border:1px solid var(--line-h); border-radius:999px; overflow:hidden; background:var(--bg-card) }
.seg-btn{ border:0; background:transparent; height:24px; padding:0 10px; font-size:11px; color:var(--tx-5); cursor:pointer }
.seg-btn:hover{ color:var(--tx-2) }
.seg-btn.on{ background:var(--bg-accent-soft2); color:var(--accent-tx2); font-weight:600 }
.board-error{ margin:0 14px 8px; padding:8px 10px; border-radius:7px; background:var(--bg-err-soft); border:1px solid var(--line-err); color:var(--err-2); font-size:11.5px }
.board-note{ margin:0 14px 6px; color:var(--warn-2) }
.board-cols{ flex:1; min-height:0; display:grid; grid-template-columns:repeat(4,minmax(0,1fr)); gap:10px;
  padding:2px 14px 14px; overflow:auto; align-items:start }
.board-col{ background:var(--bg-inset); border:1px solid var(--line-e); border-radius:10px; padding:8px; min-width:0 }
.col-head{ display:flex; align-items:center; gap:7px; padding:4px 4px 9px }
.col-head h2{ margin:0; font-size:11.5px; font-weight:600; color:var(--tx-2b); white-space:nowrap }
.col-key{ width:7px; height:7px; border-radius:2px; background:var(--tx-11) }
.board-col.tone-todo .col-key{ background:var(--warn) }
.board-col.tone-run .col-key{ background:var(--info) }
.board-col.tone-review .col-key{ background:var(--purple) }
.board-col.tone-tagged .col-key{ background:var(--ok) }
.col-count{ margin-left:auto; font-size:10.5px; font-weight:600; color:var(--tx-6);
  font-variant-numeric:tabular-nums }
.col-empty{ padding:10px 6px; margin:0 }
.col-list{ list-style:none; margin:0; padding:0; display:flex; flex-direction:column; gap:7px }

/* 卡片内边距收到 8/8、胶囊内距 1px 4px、胶囊间距 3px：字号抬到 10.5px 后单个胶囊变宽
   8–10px，窄列（1200 视口卡片内容宽约 100px）会把「第 1/6 步 生成源码」挤到第二行，
   卡高就会比改前多 12–18px。省下的这 6px 横向空间刚好够它留在同一行。 */
.board-card{ background:var(--bg-card); border:1px solid var(--line-c); border-radius:10px; padding:8px;
  cursor:pointer; outline:none }
.board-card:hover{ border-color:var(--line-hover) }
.board-card.sel{ border-color:var(--accent); box-shadow:inset 0 0 0 1px var(--line-accent) }
.board-card:focus-visible{ outline:2px solid var(--accent); outline-offset:1px }
.card-top{ display:flex; align-items:center; gap:6px; font-size:10.5px; color:var(--tx-6); min-width:0 }
.card-id{ color:var(--tx-5); font-size:11px }
.card-kind{ font-size:10px; color:var(--tx-5); border:1px solid var(--line-e); border-radius:4px; padding:0 4px; line-height:1.4 }
.card-state{ margin-left:auto; display:inline-flex; align-items:center; gap:4px; font-size:10px; white-space:nowrap; color:var(--tx-6) }
.state-dot{ width:6px; height:6px; border-radius:50%; background:currentColor }
.card-state.tone-ok{ color:var(--ok-tx) }
.card-state.tone-warn{ color:var(--warn-2) }
.card-state.tone-err{ color:var(--err-2) }
.card-state.tone-info{ color:var(--info-2) }
.card-state.tone-gray{ color:var(--tx-6) }
.card-title{ margin:5px 0 7px; font-size:12.5px; font-weight:600; line-height:1.4; color:var(--tx-1); overflow-wrap:anywhere }
.card-foot{ display:flex; align-items:center; gap:6px; font-size:10.5px; color:var(--tx-5); min-width:0 }
.card-avatar{ width:17px; height:17px; border-radius:50%; background:var(--bg-avatar); border:1px solid var(--line-avatar);
  color:var(--tx-3); display:flex; align-items:center; justify-content:center; font-size:10px; font-weight:600; flex:0 0 auto }
.card-exec{ overflow:hidden; text-overflow:ellipsis; white-space:nowrap }
.card-time{ margin-left:auto; color:var(--tx-5); white-space:nowrap }
.card-badges{ display:flex; flex-wrap:wrap; gap:4px 3px; margin-top:6px; min-width:0 }
/* 准入理由常常一整句：标签在卡片里最多占两行并正常换行，超出两行的仍在 title 上给全文，
   不能像以前那样用省略号把「准入未过 · …」切成半句——理由断了就判不了。
   字号对齐系统 `.tag` 的 10.5px，不再自成一档 9.5px。
   line-height 用 14px 整而不是 1.35：10.5 × 1.35 = 14.175 会把小数带进盒高（实测胶囊 18.17px），
   整数行高让单行恒为 18px（14 + 2 内距 + 2 边），逐卡高度是整数、不多出零头。 */
.card-badges .tag{ font-size:10.5px; padding:1px 4px; display:inline-block; max-width:100%;
  white-space:normal; overflow-wrap:anywhere; vertical-align:middle; line-height:14px }
/* 准入理由整段放正文里换行显示，标签只写结论；两套主题都用弱化但可读的 --tx-7。 */
/* 卡片胶囊是判断依据：浅色 soft 底上 --ok/--warn/--err 只有 4.0–4.3:1，改用各自的
   -tx / -2 深档（≥4.5）；深色下这些档位更亮，不会变糊。 */
.card-badges .tag.t-ok{ color:var(--ok-tx) }
.card-badges .tag.t-warn{ color:var(--warn-2) }
.card-badges .tag.t-err{ color:var(--err-2) }
.card-badges .tag.t-gray{ color:var(--tx-5) }

/* 右侧详情 */
.wb-detail{ grid-column:4; min-width:0; min-height:0; overflow:auto; background:var(--bg-panel);
  border-left:1px solid var(--line-1); padding:14px 16px 18px }
.detail-empty{ padding:24px 6px; display:grid; gap:5px; text-align:center }
.detail-empty p{ margin:0 }
.detail-meta{ display:flex; align-items:center; gap:5px; flex-wrap:wrap }
.detail-time{ margin-left:auto; color:var(--tx-5) }
.detail-title{ margin:7px 0 9px; font-size:15px; line-height:1.3; font-weight:650; color:var(--tx-1); overflow-wrap:anywhere }
.detail-pills{ display:flex; flex-wrap:wrap; gap:5px; margin-bottom:10px }
.detail-actions{ display:flex; flex-wrap:wrap; gap:6px; margin-bottom:12px }
.detail-actions a{ text-decoration:none }
.pill{ display:inline-flex; align-items:center; gap:4px; min-height:22px; padding:0 8px; border-radius:999px;
  border:1px solid var(--line-g); background:var(--bg-card); color:var(--tx-5); font-size:11px; white-space:nowrap }
.pill.t-ok{ background:var(--bg-ok-soft3); color:var(--ok-tx); border-color:var(--line-ok3) }
.pill.t-warn{ background:var(--bg-warn-soft); color:var(--warn-2); border-color:var(--line-warn2) }
.pill.t-err{ background:var(--bg-err-soft3); color:var(--err-2); border-color:var(--line-err3) }
.pill.t-info{ background:var(--bg-info-soft); color:var(--info); border-color:var(--line-info) }
.pill.t-accent{ background:var(--bg-accent-soft2); color:var(--accent-tx2); border-color:var(--line-accent) }
.pill.t-gray{ background:var(--bg-gray); color:var(--tx-5); border-color:var(--line-g) }
.detail-body{ margin-bottom:12px; line-height:1.6; color:var(--tx-4); overflow-wrap:anywhere }
.detail-body .muted{ color:var(--tx-5) }
.detail-body p{ margin:0 0 3px; padding-right:12px }
/* 详情栏 360 宽、左右各 16 内边距，行内文字仍贴到右缘：再给正文 12px 呼吸位。 */
.wb-detail .detail-body{ padding-right:12px }
.detail-admit{ margin-top:7px; padding:7px 9px; border:1px solid var(--line-err3); border-radius:7px;
  background:var(--bg-err-soft3) }
.detail-admit-head{ margin:0 0 4px; color:var(--err-2); font-weight:600 }
.detail-admit-row{ margin:0 0 3px; color:var(--tx-4); line-height:1.55; overflow-wrap:anywhere }
.detail-admit-row .mono{ margin-right:5px; color:var(--tx-6) }
.detail-admit-waivers{ margin-top:7px; color:var(--warn-2); overflow-wrap:anywhere }
.detail-body b{ color:var(--tx-2); font-weight:600 }
.detail-reason{ color:var(--warn-2) }
.detail-sec{ margin-bottom:14px }
.sec-head{ display:flex; align-items:center; gap:6px; margin-bottom:7px }
.sec-head h4{ margin:0; font-size:11.5px; font-weight:600; color:var(--tx-2b) }
.sec-head .small{ margin-left:auto; color:var(--tx-5) }
.detail-feed{ display:flex; flex-direction:column; gap:7px; max-height:220px; overflow:auto; padding-right:2px }
.feed-row{ display:flex; gap:7px; align-items:flex-start; font-size:11px; color:var(--tx-5) }
.feed-avatar{ flex:0 0 auto; width:17px; height:17px; border-radius:50%; background:var(--bg-avatar);
  border:1px solid var(--line-avatar); color:var(--tx-3); display:flex; align-items:center; justify-content:center; font-size:10px; font-weight:600 }
.feed-main{ flex:1; min-width:0; line-height:1.5; overflow-wrap:anywhere }
.feed-main b{ color:var(--tx-2); font-weight:600 }
.feed-detail{ margin-left:3px }
.feed-time{ flex:0 0 auto; font-size:10px; color:var(--tx-5); white-space:nowrap }

.detail-plan{ border:1px solid var(--line-c); border-radius:9px; background:var(--bg-card); padding:9px 11px }
.plan-head{ display:flex; align-items:center; justify-content:space-between; gap:8px; color:var(--tx-6); margin-bottom:5px }
.plan-step{ display:flex; align-items:center; gap:8px; padding:6px 0; border-top:1px solid var(--line-e); color:var(--tx-6) }
.plan-step:first-of-type{ border-top:0 }
/* 行高归 1：圆点只有 12px，继承 `.small` 的 15.5px 行高会把 ✓ 顶出圆外 0.8px（实测墨迹上沿 -0.8），
   在截图里就像标记破了圈。 */
.step-dot{ width:12px; height:12px; border-radius:50%; border:1px solid var(--line-g); background:var(--bg-card);
  display:flex; align-items:center; justify-content:center; font-size:10px; line-height:1; color:var(--tx-6); flex:0 0 auto }
.plan-step.tone-ok .step-dot{ background:var(--bg-ok-soft3); border-color:var(--line-ok3); color:var(--ok-tx);
  font-weight:700; font-size:10px }
.plan-step.tone-info .step-dot{ background:var(--bg-info-soft); border-color:var(--line-info); color:var(--info) }
/* 进行中：空心圆由 CSS 画（6px 直径、1px 边框），不再写字形——「•」与全站分隔符「·」撞形，
   和完成的「✓」也不成对。完成态仍是 ✓，失败态仍是 err 色调的实心点。 */
.plan-step.tone-info .step-dot::before{ content:''; width:6px; height:6px; border-radius:50%;
  border:1px solid currentColor; background:transparent }
/* 待打 tag 等人工确认态：琥珀色空心圆，绝不混用绿色完成勾 ✓。 */
.plan-step.tone-warn .step-dot{ background:var(--bg-warn-soft); border-color:var(--line-warn2); color:var(--warn-2) }
.plan-step.tone-warn .step-dot::before{ content:''; width:6px; height:6px; border-radius:50%;
  border:1.5px solid currentColor; background:transparent }
.plan-step.tone-err .step-dot{ background:var(--bg-err-soft3); border-color:var(--line-err3); color:var(--err-2) }
.plan-step.node{ color:var(--tx-2) }
.plan-step.node .step-dot{ border-color:var(--accent); color:var(--accent-tx2) }
.step-title{ overflow:hidden; text-overflow:ellipsis; white-space:nowrap }
.step-at{ margin-left:auto; font-size:10px; color:var(--tx-5); white-space:nowrap }
.plan-gates{ margin:6px 0 0; font-size:10.5px; color:var(--tx-5) }
.gate-chips{ display:flex; flex-wrap:wrap; gap:4px; margin-top:6px }
.gate-chips .tag{ font-size:10px }
/* 9.5px 的门禁胶囊是判断依据：浅色下 --ok/--err/--warn 在 soft 底上只有 4.0–4.3:1，
   改用各自的 -tx / -2 深色档（≥4.5），深色随之更清楚。 */
.gate-chips .tag.t-ok{ color:var(--ok-tx) }
.gate-chips .tag.t-warn{ color:var(--warn-2) }
.gate-chips .tag.t-err{ color:var(--err-2) }
.step-dot.warn{ border-color:var(--warn); background:var(--bg-warn-soft) }
.decision-row .step-title{ white-space:normal; color:var(--tx-3) }

.detail-comment{ display:grid; gap:5px; margin-top:4px }
.detail-comment label{ color:var(--tx-7) }
.detail-comment textarea{ width:100%; background:var(--bg-editor); border:1px solid var(--line-h); border-radius:7px;
  color:var(--tx-2); font:inherit; font-size:12px; padding:7px 9px; resize:vertical; outline:none }
.detail-comment textarea:focus{ border-color:var(--accent) }
.detail-comment textarea:disabled{ color:var(--tx-6); background:var(--bg-skip) }
.comment-foot{ gap:8px }

/* 对话态：沿用原有三栏布局，只把外层放进主区域 */
.workspace-jumps{ display:none }
.workspace-columns{ flex:1; min-height:0; display:grid; grid-template-columns:256px minmax(0,1fr) 292px }
.workspace-rail,.workspace-main{ min-width:0; overflow:auto; padding:14px }
.workspace-rail{ background:var(--bg-side) }
.goal-rail{ border-right:1px solid var(--line-1) }
.context-rail{ border-left:1px solid var(--line-1) }
.session-list-card .session-scope{ margin-bottom:8px; line-height:1.45 }
.session-list-card .session-scope b{ color:var(--tx-2) }
.session-list{ list-style:none; margin:0; padding:0; display:grid; gap:6px; max-height:320px; overflow:auto }
.session-item{ width:100%; text-align:left; padding:7px 8px; border-radius:7px; border:1px solid var(--line-e);
  background:var(--bg-inset); color:var(--tx-3); cursor:pointer; display:grid; gap:4px; transition:border-color .15s, background .15s }
.session-item:hover{ border-color:var(--line-hover); background:var(--bg-hover3) }
.session-item.on{ border-color:var(--line-accent); background:var(--bg-sel); color:var(--tx-0) }
.session-item-top{ display:flex; align-items:center; gap:5px; min-width:0; flex-wrap:wrap }
.session-item-title{ font-size:12px; font-weight:600; color:var(--tx-1); overflow:hidden; text-overflow:ellipsis;
  white-space:nowrap; flex:1; min-width:0 }
.session-item-summary{ margin:0; font-size:11px; line-height:1.4; display:-webkit-box; -webkit-line-clamp:2;
  -webkit-box-orient:vertical; overflow:hidden; overflow-wrap:anywhere }
.session-item-meta{ display:flex; align-items:center; gap:5px; font-size:10.5px; min-width:0 }
.session-item-time{ margin-left:auto; white-space:nowrap }
.collab-context-chip{ display:flex; align-items:center; gap:5px; flex-wrap:wrap; padding:6px 9px; border-radius:7px;
  border:1px solid var(--line-accent); background:var(--bg-accent-soft); color:var(--tx-2) }
.collab-context-title{ color:var(--tx-5); overflow:hidden; text-overflow:ellipsis; white-space:nowrap; max-width:260px }
.collab-context-close{ margin-left:auto; border:0; background:transparent; color:var(--tx-5); cursor:pointer;
  font-size:14px; line-height:1; padding:0 4px }
.collab-context-close:hover{ color:var(--tx-0) }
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
.workspace-error{ color:var(--err-2); background:var(--bg-err-soft); border:1px solid var(--line-err); border-radius:7px; padding:8px 10px; margin:0 }
.conversation-transcript > .workspace-error{ margin:12px }

/* 模型选择 / 附件 chip / 语音输入（Gitee #IL2D3O / #IL2D3K / #IL2D3L） */
.composer-model{ align-items:center; gap:6px }
.model-chip{ padding:2px 9px; font-size:11px; max-width:220px; overflow:hidden; text-overflow:ellipsis; white-space:nowrap }
.composer-model [aria-pressed="true"]{ background:var(--bg-sel); border-color:var(--line-accent); color:var(--tx-0); font-weight:600 }
.model-static{ font-size:11px; color:var(--tx-5); padding:2px 9px; border:1px solid var(--line-e); border-radius:999px;
  max-width:260px; overflow:hidden; text-overflow:ellipsis; white-space:nowrap }
.composer-attachments{ list-style:none; margin:0; padding:0; display:flex; flex-wrap:wrap; gap:6px }
.attachment-chip{ display:inline-flex; align-items:center; gap:6px; max-width:100%; padding:2px 4px 2px 9px;
  border:1px solid var(--line-accent); border-radius:999px; background:var(--bg-accent-soft); font-size:11px }
.attachment-name{ max-width:240px; overflow:hidden; text-overflow:ellipsis; white-space:nowrap; color:var(--tx-2) }
.attachment-size{ font-variant-numeric:tabular-nums }
.attachment-remove{ border:0; background:transparent; color:var(--tx-5); cursor:pointer; font-size:13px; line-height:1; padding:0 3px }
.attachment-remove:hover{ color:var(--tx-0) }
/* 逐条拒绝原因就显示在 chip 位置：不混进 sendError，用户删掉对应附件即可继续。 */
.attachment-error{ flex-basis:100%; color:var(--warn-2) }
.workspace-composer.drag-active{ outline:2px dashed var(--accent); outline-offset:3px; border-radius:9px }
.composer-drag-hint{ margin:0; color:var(--accent-tx2) }
.composer-speech{ align-items:center; gap:8px }
.speech-btn.listening{ background:var(--bg-warn-soft); border-color:var(--line-warn2); color:var(--warn-2) }
.speech-status{ color:var(--warn-2) }
.speech-interim{ color:var(--tx-6); margin-left:6px; font-style:italic }
.speech-error{ color:var(--err-2) }
.visually-hidden{ position:absolute; width:1px; height:1px; padding:0; margin:-1px; overflow:hidden;
  clip:rect(0 0 0 0); white-space:nowrap; border:0 }
.composer-tools{ gap:6px; align-items:center }
.message-model{ margin-left:8px; font-weight:500 }
/* 附件正文只读弹层：固定在视口居中，点击遮罩关闭。 */
.attachment-viewer{ position:fixed; inset:0; z-index:60; display:flex; align-items:center; justify-content:center;
  background:rgba(0,0,0,.42); padding:24px }
.attachment-viewer-card{ width:min(720px,92vw); max-height:80dvh; display:flex; flex-direction:column; gap:8px;
  background:var(--bg-card); border:1px solid var(--line-h); border-radius:12px; padding:14px 16px;
  box-shadow:0 12px 32px var(--shadow-2) }
.attachment-viewer-head{ display:flex; align-items:center; gap:8px }
.attachment-viewer-head strong{ overflow:hidden; text-overflow:ellipsis; white-space:nowrap }
.attachment-viewer-head .btn{ margin-left:auto }
.attachment-viewer-body{ margin:0; overflow:auto; white-space:pre-wrap; overflow-wrap:anywhere; font-size:12px;
  line-height:1.6; color:var(--tx-1); background:var(--bg-inset); border:1px solid var(--line-c); border-radius:8px; padding:10px }
.conversation-workspace :deep(.btn:not(.primary):hover){ color:var(--tx-0) }
.conversation-workspace :deep(:is(button,a,textarea,[tabindex]):focus-visible){ outline:2px solid var(--accent); outline-offset:2px }

/* 窄屏：图标栏按约定隐藏；导航收起为顶部切换，主区域整列铺开，详情落到看板下方 */
@media(max-width:1100px){
  .wb-shell,.wb-shell.is-chat{ display:flex; flex-direction:column; overflow:auto }
  .wb-rail,.wb-nav{ display:none }
  .wb-main{ overflow:visible }
  .wb-detail{ border-left:0; border-top:1px solid var(--line-1); overflow:visible }
  .board-cols{ grid-template-columns:repeat(4,minmax(210px,1fr)) }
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
  .wb-shell{ height:auto; min-height:0 }
  .board-cols{ grid-template-columns:minmax(230px,1fr); overflow-x:auto; overflow-y:visible }
}
</style>
