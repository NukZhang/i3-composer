// api.js —— 与 BFF 的唯一通道。
//
// 三条硬规则（前后端投影与写操作不变量，见 README.md 与 AGENTS.md）：
//   1. 每个读都打在 /api/*，页面不持有自己的真相；
//   2. 每个写都是一个真实请求，成功后重新拉全量，绝不做本地乐观更新——
//      否则越权时界面已经变了，而账本里什么也没发生；
//   3. 错误只把后端原文抛出来，前端不发明措辞。

export class ApiError extends Error {
  constructor(message, status, body) {
    super(message);
    this.status = status;
    this.body = body;
    // retryable：服务端说「现在读不到账本，稍后再试」（503 + degraded=dapr，见 #55）。
    // 界面据此保留上一份投影、挂黄条自动重连，而不是把页面清空。
    this.retryable = !!(body && body.retryable);
    this.degraded = (body && body.degraded) || '';
  }
}

async function request(path, opts) {
  const init = { headers: { 'Content-Type': 'application/json' }, ...(opts || {}) };
  const r = await fetch(path, init);
  const txt = await r.text();
  let body = null;
  if (txt) {
    try {
      body = JSON.parse(txt);
    } catch {
      body = null; // 非 JSON：保留 null，错误信息退化成状态码
    }
  }
  if (body && body.retryable) {
    // 标准做法报 503；部分代理/网关会把 5xx 改写成 200 再透传 JSON。
    // 判据以 body 为准：只要服务端说「可重试」，就按失联处理（#55）。
    const e = new ApiError(body.error || '请求失败', 503, body);
    e.httpStatus = r.status;
    throw e;
  }
  if (!r.ok) {
    throw new ApiError((body && body.error) || '请求失败（HTTP ' + r.status + '）', r.status, body);
  }
  return body;
}

const q = (pbc) => (pbc ? '?pbc=' + encodeURIComponent(pbc) : '');
const stateURL = pbc => '/api/state' + q(pbc);
const backlogUnitURL = (project, unit) =>
  '/api/projects/' + encodeURIComponent(project) + '/units/' + encodeURIComponent(unit);
const backlogInputsURL = (project, unit) => backlogUnitURL(project, unit) + '/backlog-inputs';
const backlogGenerationsURL = (project, unit) => backlogUnitURL(project, unit) + '/backlog-generations';
// 清单 → 明细两级与显式「设为当前版本」（Gitee #IL2RJ9）：
// 清单读一行一版与当前版本结论，「设为当前版本」是一次真实写入。
const backlogListURL = (project, unit) => backlogUnitURL(project, unit) + '/backlog-list';
const backlogCurrentURL = (project, unit) => backlogUnitURL(project, unit) + '/backlog-current';
const backlogTasksURL = (project, unit, generation) =>
  backlogGenerationsURL(project, unit) + '/' + encodeURIComponent(generation) + '/tasks';
const backlogTestsURL = (project, unit, generation) =>
  backlogGenerationsURL(project, unit) + '/' + encodeURIComponent(generation) + '/tests';
const backlogRunsURL = (project, unit, generation) =>
  backlogGenerationsURL(project, unit) + '/' + encodeURIComponent(generation) + '/runs';
const backlogRunURL = (project, unit, generation, run) =>
  backlogRunsURL(project, unit, generation) + '/' + encodeURIComponent(run);
const backlogRefURL = (project, unit, loc) => {
  const query = new URLSearchParams({
    generation: loc.generation, snapshotSeq: String(loc.snapshotSeq), kind: loc.kind,
    v: loc.version, digest: loc.digest, startLine: String(loc.startLine), endLine: String(loc.endLine),
  });
  return backlogUnitURL(project, unit) + '/backlog-ref?' + query.toString();
};
const backlogConflictAnswerURL = (project, unit, generation, conflict) =>
  backlogGenerationsURL(project, unit) + '/' + encodeURIComponent(generation) +
  '/conflicts/' + encodeURIComponent(conflict) + '/answer';
const backlogEditURL = (project, unit, generation) =>
  backlogGenerationsURL(project, unit) + '/' + encodeURIComponent(generation) + '/edits';
const backlogConfirmURL = (project, unit, generation) =>
  backlogGenerationsURL(project, unit) + '/' + encodeURIComponent(generation) + '/confirmation';
const postJSON = body => ({ method: 'POST', body: body === undefined ? undefined : JSON.stringify(body) });
const sessionURL = id => '/api/sessions/' + encodeURIComponent(id);
const sessionDispatchId = id => {
  const s = String(id || '').trim();
  return s.startsWith('super-') ? s : 'super-' + s;
};
const sanitizePageContext = ctx => {
  if (!ctx || typeof ctx !== 'object') return undefined;
  const out = {};
  for (const key of ['view', 'projectId', 'unitId', 'itemId', 'artifact', 'url']) {
    const val = typeof ctx[key] === 'string' ? ctx[key].trim() : '';
    if (val) out[key] = val;
  }
  return Object.keys(out).length ? out : undefined;
};
const goalsURL = project => '/api/projects/' + encodeURIComponent(project) + '/goals';
const specDeliveryURL = (id, pbc) => '/api/items/' + encodeURIComponent(id) + '/spec-delivery' + q(pbc);
const prototypeImportURL = (pbc, seq) => '/api/prototype-imports/' + encodeURIComponent(seq) + q(pbc);
export const MAX_PROTOTYPE_IMPORT_BYTES = 20 * 1024 * 1024;

export const api = {
  health: () => request('/api/health'),
  configRuntimes: (signal) => request('/api/config/runtimes', { signal, cache: 'no-store' }),

  // 对话模型白名单（Gitee #IL2D3K）：未签名时后端只回默认模型。
  models: (signal) => request('/api/models', { signal, cache: 'no-store' }),
  // 会话附件正文按 digest 回读（Gitee #IL2D3O）：只在用户点开 chip 时请求。
  sessionAttachment: (sessionId, name, digest, signal) => request(sessionURL(sessionId) +
    '/attachments/' + encodeURIComponent(name) + '?digest=' + encodeURIComponent(digest),
    { signal, cache: 'no-store' }),

  // Super Agent 会话与拍板接口（原生工作台与外部网关共用，保留旧签名兼容 ConversationWorkspace）。
  listSessions: (projectId, limit, signal) => {
    const query = new URLSearchParams();
    if (projectId) query.set('project', String(projectId));
    if (Number.isInteger(limit) && limit > 0) query.set('limit', String(limit));
    const qs = query.toString();
    return request('/api/sessions' + (qs ? '?' + qs : ''), { signal, cache: 'no-store' });
  },
  createProjectGoal: (projectId, title, summary) => {
    // 后端 decodeAgentSessionBody 启用 DisallowUnknownFields，只发送契约内的 title 字段。
    const resolvedTitle = String(title || summary || '').trim().slice(0, 120);
    const body = resolvedTitle ? { title: resolvedTitle } : {};
    return request(goalsURL(projectId), postJSON(body));
  },
  // agentId 是「正在跟谁说话」（Gitee #IL2RJ3）：只有不带项目时才传——项目协调会话
  // 由 SuperAgent 独占，服务端会按绑定身份拒绝其它 Agent。
  createSession: (projectId, title, agentId) => {
    const body = {};
    if (projectId) body.projectId = String(projectId).trim();
    if (title) body.title = String(title).trim().slice(0, 120);
    if (agentId && !projectId) body.agentId = String(agentId).trim();
    return request('/api/sessions', postJSON(body));
  },
  createSessionGoal: (project, requestId) =>
    request(goalsURL(project), postJSON({ requestId })),
  projectGoals: (project, session, signal) => request(goalsURL(project) +
    (session ? '?' + new URLSearchParams({ session }) : ''), { signal, cache: 'no-store' }),
  materializeGoal: (project, session, inputs) =>
    request(goalsURL(project) + '/' + encodeURIComponent(session) + '/backlog', postJSON(inputs)),
  session: (id, project) => request(sessionURL(id) + (project ? '?' + new URLSearchParams({ project }) : ''),
    { cache: 'no-store' }),
  getSession: (sessionId, project) => request(sessionURL(sessionId) + (project ? '?' + new URLSearchParams({ project }) : ''),
    { cache: 'no-store' }),
  sessionTurns: id => request(sessionURL(id) + '/turns', { cache: 'no-store' }),
  sendSessionTurn: (id, turn) => request(sessionURL(id) + '/turns', postJSON(turn)),
  sessionEvents: (id, after, signal) => request(sessionURL(id) + '/events' +
    (after ? '?' + new URLSearchParams({ after }) : ''), { cache: 'no-store', signal }),
  getSessionEvents: (sessionId, after, signal) => request(sessionURL(sessionId) + '/events' +
    (after ? '?' + new URLSearchParams({ after }) : ''), { cache: 'no-store', signal }),
  sendSessionMessage: (idOrDispatch, textOrMessage, pageContext) => {
    if (textOrMessage && typeof textOrMessage === 'object') {
      // 兼容既有调用：sendSessionMessage(dispatchId, { messageId, text, mode, expectedTurnId, pageContext })
      // 也承载可选 attachments / model（Gitee #IL2D3O / #IL2D3K）。
      const path = String(idOrDispatch || '').startsWith('super-')
        ? '/api/dispatches/' + encodeURIComponent(idOrDispatch) + '/messages'
        : sessionURL(idOrDispatch) + '/messages';
      return request(path, postJSON(textOrMessage));
    }
    const payload = { text: String(textOrMessage || '') };
    const cleaned = sanitizePageContext(pageContext);
    if (cleaned) payload.pageContext = cleaned;
    return request(sessionURL(idOrDispatch) + '/messages', postJSON(payload));
  },
  cancelSession: (sessionId) => request(sessionURL(sessionId) + '/cancel', postJSON({})),

  // 拍板（ISS-10 / ISS-11）。后端路由挂在 /api/dispatches/{dispatchId}/decisions，
  // sessionId 自动映射为 super-{sessionId}，同时保留 dispatch 原调用签名。
  decisionTodos: (signal) => request('/api/decisions', { signal, cache: 'no-store' }),
  itemDecisions: (signal) => request('/api/item-decisions', { signal, cache: 'no-store' }),
  itemAssist: (id, body, pbc) =>
    request('/api/items/' + encodeURIComponent(id) + '/assist' + q(pbc), postJSON(body)),
  // 五步定义（Gitee #IL2RJC）：名字、顺序、说明只在后端 domain.ItemStages 维护，页面不再自拼一份。
  itemStages: (signal) => request('/api/item-stages', { signal, cache: 'no-store' }),
  // 单步重跑：前置不齐时后端回 4xx 并点名缺什么，页面原样转述，不在本地猜。
  rerunItemStage: (id, stage, pbc) =>
    request('/api/items/' + encodeURIComponent(id) + '/stages/' + encodeURIComponent(stage) + '/run' + q(pbc),
      postJSON({})),
  sessionDecisions: (dispatch, signal) =>
    request('/api/dispatches/' + encodeURIComponent(sessionDispatchId(dispatch)) + '/decisions', { signal, cache: 'no-store' }),
  listSessionDecisions: (sessionId, signal) =>
    request('/api/dispatches/' + encodeURIComponent(sessionDispatchId(sessionId)) + '/decisions', { signal, cache: 'no-store' }),
  resolveDecision: (dispatch, decisionID, body) =>
    request('/api/dispatches/' + encodeURIComponent(sessionDispatchId(dispatch)) + '/decisions/' +
      encodeURIComponent(decisionID) + '/resolve', postJSON(body)),
  resolveSessionDecision: (sessionId, decisionId, payload) =>
    request('/api/dispatches/' + encodeURIComponent(sessionDispatchId(sessionId)) + '/decisions/' +
      encodeURIComponent(decisionId) + '/resolve', postJSON(payload)),

  // 读
  state: (pbc, signal) => request(stateURL(pbc), { signal }),
  stateURL,
  live: (project, signal) => request('/api/live' + (project ? '?' + new URLSearchParams({ project }) : ''),
    { signal, cache: 'no-store' }),
  backlogInputs: (project, unit) => request(backlogInputsURL(project, unit)),
  lockBacklogInputs: (project, unit, token) =>
    request(backlogInputsURL(project, unit), { method: 'POST', body: JSON.stringify({ token }) }),
  backlogSnapshotInput: (project, unit, seq, kind, signal) =>
    request(api.backlogSnapshotInputURL(project, unit, seq, kind), { signal }),
  backlogGenerations: (project, unit, signal) => request(backlogGenerationsURL(project, unit), { signal }),
  // 清单：一行一版 + 服务端判出的当前版本（页面不按「最新」自己猜）。
  backlogList: (project, unit, signal) => request(backlogListURL(project, unit), { signal, cache: 'no-store' }),
  // 设为当前版本：expectedSeq 是请求方读到的账本序号，并发切换时由服务端拒绝并要求刷新。
  setBacklogCurrent: (project, unit, generationId, expectedSeq) =>
    request(backlogCurrentURL(project, unit), postJSON({ generationId, expectedSeq })),
  backlogGeneration: (project, unit, id, signal) =>
    request(backlogGenerationsURL(project, unit) + '/' + encodeURIComponent(id), { signal }),
  backlogCoverage: (project, unit, generation, signal) =>
    request(backlogGenerationsURL(project, unit) + '/' + encodeURIComponent(generation) + '/coverage', { signal }),
  backlogTasks: (project, unit, generation, signal) => request(backlogTasksURL(project, unit, generation), { signal }),
  backlogTests: (project, unit, generation, signal) => request(backlogTestsURL(project, unit, generation), { signal }),
  // 工作项回到生成时锁定的原文段落（#158）：版本或摘要对不上时后端判失效，不拿新正文顶替。
  backlogRef: (project, unit, loc, signal) => request(backlogRefURL(project, unit, loc), { signal }),
  completeBacklogTask: (project, unit, generation, task, evidence) =>
    request(backlogTasksURL(project, unit, generation) + '/' + encodeURIComponent(task) + '/completion', {
      method: 'POST',
      body: JSON.stringify({ evidence }),
    }),
  generateBacklog: (project, unit, snapshotSeq, snapshotHash) =>
    request(backlogGenerationsURL(project, unit), {
      method: 'POST',
      body: JSON.stringify({ snapshotSeq, snapshotHash }),
    }),
  // 集中答复待确认项（#159）：答复落成一条事实，原上传文件不改写。
  answerBacklogConflict: (project, unit, generation, conflict, text) =>
    request(backlogConflictAnswerURL(project, unit, generation, conflict), {
      method: 'POST',
      body: JSON.stringify({ text }),
    }),
  // 草稿修订与确认（#160）：保存落一条修订事实产出新一版；确认锁住版本与输入快照。
  editBacklogDraft: (project, unit, generation, edit, { expectedRevision, opinion } = {}) =>
    request(backlogEditURL(project, unit, generation), postJSON({ edit, expectedRevision, opinion })),
  confirmBacklogDraft: (project, unit, generation, decision) =>
    request(backlogConfirmURL(project, unit, generation), postJSON(decision)),
  // 按已确认草稿生成工作项（Gitee #IL46D0）：确认是前置，生成是幂等的、可重跑。
  materializeBacklogItems: (project, unit, generation, defaults = {}) =>
    request(backlogGenerationsURL(project, unit) + '/' + encodeURIComponent(generation) + '/items',
      postJSON(defaults)),
  rejectBacklogDraft: (project, unit, generation, decision) =>
    request(backlogGenerationsURL(project, unit) + '/' + encodeURIComponent(generation) + '/rejection', postJSON(decision)),
  backlogRunPlan: (project, unit, generation, selection, signal) =>
    request(backlogGenerationsURL(project, unit) + '/' + encodeURIComponent(generation) + '/run-plan', {
      method: 'POST',
      body: JSON.stringify(selection),
      signal,
    }),
  backlogRuns: (project, unit, generation, signal) =>
    request(backlogRunsURL(project, unit, generation), { signal }),
  backlogRun: (project, unit, generation, run, signal) =>
    request(backlogRunURL(project, unit, generation, run), { signal }),
  backlogAuditRuns: (project, runId, signal) => {
    const query = runId ? '?' + new URLSearchParams({ runId }) : '';
    return request('/api/projects/' + encodeURIComponent(project) + '/backlog-audit' + query, { signal });
  },
  backlogRunAudit: (project, unit, generation, run, signal) =>
    request(backlogRunURL(project, unit, generation, run) + '/audit', { signal }),
  backlogDraftAudit: (project, unit, generation, signal) =>
    request(backlogGenerationsURL(project, unit) + '/' + encodeURIComponent(generation) + '/audit', { signal }),
  backlogSnapshotInputURL: (project, unit, seq, kind) =>
    backlogInputsURL(project, unit) + '/' + encodeURIComponent(seq) + '/' + encodeURIComponent(kind),
  createBacklogRun: (project, unit, generation, payload) =>
    request(backlogRunsURL(project, unit, generation), { method: 'POST', body: JSON.stringify(payload) }),
  submitBacklogRunContract: (project, unit, generation, run, contract, opinion) =>
    request(backlogRunURL(project, unit, generation, run) + '/contract',
      postJSON(opinion === undefined ? contract : { ...contract, opinion })),
  dispatchBacklogRun: (project, unit, generation, run, opinion, expectedSourceSeq) =>
    request(backlogRunURL(project, unit, generation, run) + '/dispatch',
      postJSON(opinion === undefined ? undefined : { opinion, expectedSourceSeq })),
  retryBacklogRun: (project, unit, generation, run, previousFinishedSeq, opinion) =>
    request(backlogRunURL(project, unit, generation, run) + '/retry', postJSON({ previousFinishedSeq, opinion })),
  retryBacklogRunRuntime: (project, unit, generation, run, previousFinishedSeq, opinion) =>
    request(backlogRunURL(project, unit, generation, run) + '/runtime-retry', postJSON({ previousFinishedSeq, opinion })),
  recordBacklogRunManual: (project, unit, generation, run, result) =>
    request(backlogRunURL(project, unit, generation, run) + '/manual', {
      method: 'POST',
      body: JSON.stringify(result),
    }),
  backlogRunWorkspaceURL: (project, unit, generation, run) =>
    backlogRunURL(project, unit, generation, run) + '/workspace',
  backlogRunTestLogURL: (project, unit, generation, run) =>
    backlogRunURL(project, unit, generation, run) + '/test-log',
  backlogRunBuildLogURL: (project, unit, generation, run) =>
    backlogRunURL(project, unit, generation, run) + '/build-log',
  backlogRunPreviewURL: (project, unit, generation, run) =>
    backlogRunURL(project, unit, generation, run) + '/preview',
  backlogRunPreviewStatus: (project, unit, generation, run, signal) =>
    request(backlogRunURL(project, unit, generation, run) + '/preview/status', { signal, cache: 'no-store' }),
  backlogRunComparisonURL: (project, unit, generation, run) =>
    backlogRunURL(project, unit, generation, run) + '/comparison',
  backlogRunComparison: (project, unit, generation, run, signal) =>
    request(backlogRunURL(project, unit, generation, run) + '/comparison?summary=1', { signal }),
  retryBacklogGeneration: (project, unit, id, opinion) =>
    request(backlogGenerationsURL(project, unit) + '/' + encodeURIComponent(id) + '/retry',
      postJSON(opinion === undefined ? undefined : { opinion })),
  prototypeImportURL,
  nativePrototypeURL: (pbc, seq) => '/api/prototype-imports/' + encodeURIComponent(seq) + '/native' + q(pbc),
  async prototypeImportFile(pbc, seq, signal) {
    const response = await fetch(prototypeImportURL(pbc, seq), { signal });
    if (!response.ok) throw new ApiError('原型文件读取失败（HTTP ' + response.status + '）', response.status);
    return response.blob();
  },
  async prototypeImportSnapshot(pbc, seq, signal) {
    const path = '/api/prototype-imports/' + encodeURIComponent(seq) + '/snapshot' + q(pbc);
    const response = await fetch(path, { signal });
    if (!response.ok) {
      const body = await response.json().catch(() => null);
      throw new ApiError(body?.error || '快照读取失败（HTTP ' + response.status + '）', response.status);
    }
    if (response.headers.get('Content-Type')?.split(';', 1)[0].trim().toLowerCase() !== 'image/png') {
      throw new ApiError('快照响应格式无效，应为 PNG', response.status);
    }
    return response.blob();
  },
  overview: (pbc) => request('/api/overview' + q(pbc)),
  units: () => request('/api/units'),
  brd: (proj) => request('/api/brd' + (proj ? '?proj=' + encodeURIComponent(proj) : '')),
  // v2.7：工作空间 → 项目
  projects: () => request('/api/projects?archived=1'),
  createProject: (body, key) => request('/api/projects', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key },
    body: JSON.stringify(body),
  }),
  joinProject: (id) => request('/api/projects/join', { method: 'POST', body: JSON.stringify({ id }) }),
  startBRD: (proj) => request('/api/projects/' + encodeURIComponent(proj) + '/brd', { method: 'POST' }),
  // 归档 / 恢复：账本只追加，归档是一条事实；演示数据可一键清理（#231）。
  archiveProject: (id, reason) => request('/api/projects/' + encodeURIComponent(id) + '/archive', { method: 'POST', body: JSON.stringify({ reason: reason || '' }) }),
  restoreProject: (id) => request('/api/projects/' + encodeURIComponent(id) + '/restore', { method: 'POST' }),
  // 项目与 PBC 彻底删除两阶段接口（#IL7NK9）：预检 -> 确认/重试 -> 查询进度。
  projectDeletePlan: (id) => request('/api/projects/' + encodeURIComponent(id) + '/delete-plan', { cache: 'no-store' }),
  deleteProject: (id, body) => request('/api/projects/' + encodeURIComponent(id) + '/delete', postJSON(body || {})),
  projectDeleteStatus: (id) => request('/api/projects/' + encodeURIComponent(id) + '/delete-status', { cache: 'no-store' }),
  unitDeletePlan: (id) => request('/api/units/' + encodeURIComponent(id) + '/delete-plan', { cache: 'no-store' }),
  purgeUnit: (id, body) => request('/api/units/' + encodeURIComponent(id) + '/purge', postJSON(body || {})),
  unitDeleteStatus: (id) => request('/api/units/' + encodeURIComponent(id) + '/delete-status', { cache: 'no-store' }),
  archiveWorkspace: (id) => request('/api/workspaces/' + encodeURIComponent(id) + '/archive', { method: 'POST' }),
  restoreWorkspace: (id) => request('/api/workspaces/' + encodeURIComponent(id) + '/restore', { method: 'POST' }),
  purgeDemo: () => request('/api/demo/purge', { method: 'POST' }),
  // Git 访问凭据（#230）：密文由服务端加密入库，接口只回元数据与掩码。
  gitCredentials: () => request('/api/integrations/git-credentials'),
  saveGitCredential: (body) => request('/api/integrations/git-credentials', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  }),
  revokeGitCredential: (id) => request('/api/integrations/git-credentials/' + encodeURIComponent(id), { method: 'DELETE' }),
  testGitCredential: (id) => request('/api/integrations/git-credentials/' + encodeURIComponent(id) + '/test', { method: 'POST' }),
  // 通用连接器（Gitee #IL2RJ7）：登记只回元数据与凭据掩码，接口永不回显明文。
  // 契约与「未接入真实服务」的口径都随列表回执下发，页面不自己硬编码一份。
  connectors: () => request('/api/integrations/connectors'),
  registerConnector: (body) => request('/api/integrations/connectors', {
    method: 'POST',
    body: JSON.stringify(body),
  }),
  updateConnector: (id, body) => request('/api/integrations/connectors/' + encodeURIComponent(id), {
    method: 'PUT',
    body: JSON.stringify(body),
  }),
  disableConnector: (id) => request('/api/integrations/connectors/' + encodeURIComponent(id) + '/disable', { method: 'POST' }),
  testConnector: (id) => request('/api/integrations/connectors/' + encodeURIComponent(id) + '/test', { method: 'POST' }),
  // 从已登记连接器拉一份外部文档，落成这个项目的 BRD 新草稿版本（显式动作，不后台轮询）。
  pullBRD: (proj, connectorId, documentId) =>
    request('/api/projects/' + encodeURIComponent(proj) + '/brd/pull', {
      method: 'POST',
      body: JSON.stringify({ connectorId, documentId }),
    }),
  // MCP 接入（Gitee #IL367H / #IL5Q0M）：WorkBuddy 在客户机上出站连到 Ginloop。
  // 默认按平台级读写全部令牌（无需传 proj）；传入 proj 时保留单项目兼容过滤。
  // 列表与生成/轮换/吊销都只回掩码；明文只出现在生成（或轮换）那一次的响应里。
  mcpAccess: (proj) => request(proj ? '/api/integrations/mcp?proj=' + encodeURIComponent(proj) : '/api/integrations/mcp'),
  issueMCPToken: (body) => request('/api/integrations/mcp/tokens', {
    method: 'POST',
    body: JSON.stringify(body || {}),
  }),
  revokeMCPToken: (id, proj) =>
    request('/api/integrations/mcp/tokens/' + encodeURIComponent(id) + (proj ? '?proj=' + encodeURIComponent(proj) : ''), {
      method: 'DELETE',
    }),
  // v3.3 项目概览（#140）：只读。五类制品状态、当前 Backlog 版本、最近执行、唯一下一步。
  projectOverview: (id) => request('/api/projects/' + encodeURIComponent(id) + '/overview'),
  // 005：仓库现状、需求同步与交付评审。现状的 GET 是只读，POST 才现读仓库并落账。
  repoBaseline: (id) => request('/api/projects/' + encodeURIComponent(id) + '/repo/baseline'),
  refreshRepoBaseline: (id) => request('/api/projects/' + encodeURIComponent(id) + '/repo/baseline', { method: 'POST' }),
  syncIssues: (id, unit) => request('/api/projects/' + encodeURIComponent(id) + '/issues/sync', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ unit }),
  }),
  // 缺陷写回仓库 Issue（Gitee #IL2RJ4）：能力（能不能写、为什么不能）、建单、评论、关闭。
  // 关闭是独立动作：交付完成只回写评论，关不关由人在仓库里决定。
  defectIssueCapability: (unit, signal) =>
    request('/api/units/' + encodeURIComponent(unit) + '/defect-issue-capability', { signal, cache: 'no-store' }),
  readDefectIssue: (unit, defect, signal) =>
    request('/api/units/' + encodeURIComponent(unit) + '/defects/' + encodeURIComponent(defect) + '/issue',
      { signal, cache: 'no-store' }),
  createDefectIssue: (unit, defect, body) =>
    request('/api/units/' + encodeURIComponent(unit) + '/defects/' + encodeURIComponent(defect) + '/issue',
      postJSON(body || {})),
  commentDefectIssue: (unit, defect) =>
    request('/api/units/' + encodeURIComponent(unit) + '/defects/' + encodeURIComponent(defect) + '/issue/comment',
      { method: 'POST' }),
  closeDefectIssue: (unit, defect) =>
    request('/api/units/' + encodeURIComponent(unit) + '/defects/' + encodeURIComponent(defect) + '/issue/close',
      { method: 'POST' }),
  unitReview: (unit, signal) => request('/api/units/' + encodeURIComponent(unit) + '/review', { signal, cache: 'no-store' }),
  openReview: (unit, tag) => request('/api/units/' + encodeURIComponent(unit) + '/review', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ tag }),
  }),
  // 交付单元级默认 GitLab 仓库状态、工程文件只读视图与一键同步（#IL1RJC / #IL1SA1）。
  unitRepo: (unit) => request('/api/units/' + encodeURIComponent(unit) + '/repo', { cache: 'no-store' }),
  unitRepoFiles: (unit) => request('/api/units/' + encodeURIComponent(unit) + '/repo/files', { cache: 'no-store' }),
  syncUnitRepo: (unit, message) => request('/api/units/' + encodeURIComponent(unit) + '/repo/sync', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ message: message || '' }),
  }),
  // User Story DAG 依赖编排、批量并行调度与串行 Merge Queue（#IL2A4A / #IL2A49 / #IL2AG0）。
  storyDag: (unit, signal) =>
    request('/api/units/' + encodeURIComponent(unit) + '/story-dag', { signal, cache: 'no-store' }),
  analyzeStoryDag: (unit, body, signal) =>
    request('/api/units/' + encodeURIComponent(unit) + '/story-dag/analyze', {
      method: 'POST',
      body: JSON.stringify(body || {}),
      signal,
    }),
  startStoryBatch: (unit, body) =>
    request('/api/units/' + encodeURIComponent(unit) + '/story-dag/batch', postJSON(body || {})),
  startStoryDAGBatch: (unit, body) => {
    const payload = { ...(body || {}) };
    if (typeof body?.autoRework === 'boolean') {
      payload.autoRework = body.autoRework;
    }
    return request('/api/units/' + encodeURIComponent(unit) + '/story-dag/batch', postJSON(payload));
  },
  setUnitMergeMode: (unit, mergeMode) =>
    request('/api/units/' + encodeURIComponent(unit) + '/merge-mode', {
      method: 'PATCH',
      body: JSON.stringify({ mergeMode }),
    }),
  updateUnitAutoRework: (unit, autoRework) =>
    request('/api/units/' + encodeURIComponent(unit) + '/auto-rework', {
      method: 'PATCH',
      body: JSON.stringify({ autoRework: Boolean(autoRework) }),
    }),
  mergeStoryQueueEntry: (unit, storyId) =>
    request('/api/units/' + encodeURIComponent(unit) + '/merge-queue/' + encodeURIComponent(storyId) + '/merge', {
      method: 'POST',
    }),
  createWorkspace: (body) => request('/api/workspaces', { method: 'POST', body: JSON.stringify(body) }),
  joinWorkspace: (id) => request('/api/workspaces/join', { method: 'POST', body: JSON.stringify({ id }) }),
  // 团队工作空间（Gitee #IL2RJE）：首页统一视角、成员（人与 Agent）增删及历史、可见性切换。
  workspaceHome: (id, signal) =>
    request('/api/workspaces/' + encodeURIComponent(id) + '/home', { signal, cache: 'no-store' }),
  workspaceMembers: (id, signal) =>
    request('/api/workspaces/' + encodeURIComponent(id) + '/members', { signal, cache: 'no-store' }),
  addWorkspaceMember: (id, body) =>
    request('/api/workspaces/' + encodeURIComponent(id) + '/members', postJSON(body)),
  removeWorkspaceMember: (id, kind, memberId, note) => {
    const qs = note ? '?' + new URLSearchParams({ note }) : '';
    return request(
      '/api/workspaces/' + encodeURIComponent(id) + '/members/' + encodeURIComponent(kind) + '/' + encodeURIComponent(memberId) + qs,
      { method: 'DELETE' },
    );
  },
  updateWorkspaceVisibility: (id, isPrivate, note) =>
    request('/api/workspaces/' + encodeURIComponent(id) + '/visibility', {
      method: 'PATCH',
      body: JSON.stringify({ private: Boolean(isPrivate), note: note || '' }),
    }),
  agents: () => request('/api/agents'),
  agent: (id) => request('/api/agents/' + encodeURIComponent(id)),
  // Agent 工厂（#IL2BY7 / #IL2BY8 / #IL2CKE）：平台员工实时运行态、独立配置与工作记录查询接口。
  workerActivity: (signal) => request('/api/workers/activity', { signal, cache: 'no-store' }),
  workerConfigs: (signal) => request('/api/workers/config', { signal, cache: 'no-store' }),
  updateWorkerConfig: (agentId, body) =>
    request('/api/workers/' + encodeURIComponent(agentId) + '/config', {
      method: 'PATCH',
      body: JSON.stringify(body || {}),
    }),
  workerHistory: (agentId, opts, signal) => {
    const params = new URLSearchParams();
    if (opts && opts.limit) params.set('limit', String(opts.limit));
    if (opts && opts.status && opts.status !== 'all') params.set('status', opts.status);
    const qs = params.toString();
    return request('/api/workers/' + encodeURIComponent(agentId) + '/history' + (qs ? '?' + qs : ''), {
      signal,
      cache: 'no-store',
    });
  },
  // ISS-16 经验规则：读经验卡、提候选、人审后生效、回滚。
  // 写操作成功后由调用方重拉投影——经验卡不持有第二份真相。
  rules: (project) => request('/api/projects/' + encodeURIComponent(project) + '/rules'),
  proposeRule: (project, body) =>
    request('/api/projects/' + encodeURIComponent(project) + '/rules', postJSON(body)),
  activateRule: (project, id, body) =>
    request('/api/projects/' + encodeURIComponent(project) + '/rules/' + encodeURIComponent(id) + '/activate', postJSON(body)),
  rollbackRule: (project, id, body) =>
    request('/api/projects/' + encodeURIComponent(project) + '/rules/' + encodeURIComponent(id) + '/rollback', postJSON(body)),
  runWorker: (id, body) => request('/api/agents/' + encodeURIComponent(id) + '/work', { method: 'POST', body: JSON.stringify(body) }),
  tasks: (pbc, tab) => request('/api/tasks' + q(pbc) + '&tab=' + encodeURIComponent(tab)),
  item: (id, pbc) => request('/api/items/' + encodeURIComponent(id) + q(pbc)),
  specDelivery: (id, pbc, signal) => request(specDeliveryURL(id, pbc), { signal }),
  // 页面只看最近的事实流；整本账（几百条还在长）不该每轮 refresh 都走一遍（#46）。
  facts: (pbc, limit) => request('/api/facts' + q(pbc) + (limit ? '&limit=' + limit : '')),
  // v3.3 轨迹（#135/#136）：把账本读成「线路 + 站点」，站点带 (line, seq) 可回到事实原文。
  // 只读，不写账本；limit/sinceSeq 原样透传给投影。
  unitTrace: (id, limit, sinceSeq) =>
    request('/api/units/' + encodeURIComponent(id) + '/trace'
      + '?' + new URLSearchParams({
        ...(limit ? { limit: String(limit) } : {}),
        ...(sinceSeq ? { sinceSeq: String(sinceSeq) } : {}),
      }).toString()),
  projectTrace: (id, limit, sinceSeq) =>
    request('/api/projects/' + encodeURIComponent(id) + '/trace'
      + '?' + new URLSearchParams({
        ...(limit ? { limit: String(limit) } : {}),
        ...(sinceSeq ? { sinceSeq: String(sinceSeq) } : {}),
      }).toString()),
  notifications: () => request('/api/notifications'),
  deliveryMetrics: (project, signal, version) =>
    request('/api/delivery-metrics'
      + '?' + new URLSearchParams({
        ...(project ? { project } : {}),
        ...(version ? { version } : {}),
      }).toString(), { signal, cache: 'no-store' }),
  // 版本视图（Gitee #IL2RJH）：里程碑与 issue 归属只来自显式同步，没有后台轮询。
  versions: (project, signal) =>
    request('/api/versions'
      + '?' + new URLSearchParams(project ? { project } : {}).toString(), { signal, cache: 'no-store' }),
  syncVersions: (project) =>
    request('/api/versions/sync', { method: 'POST', body: JSON.stringify(project ? { project } : {}) }),
  inbox: () => request('/api/inbox'),

  // 写（角色来自服务端会话 cookie）
  setRole: (role) => request('/api/role', { method: 'POST', body: JSON.stringify({ role }) }),
  createTask: (pbc, body) => request('/api/tasks' + q(pbc), { method: 'POST', body: JSON.stringify(body) }),
  // 更新未开始工作项元信息（Story 支持 dependsOn 前置依赖数组，带后端环检测校验）。
  updateItem: (id, body, pbc) =>
    request('/api/items/' + encodeURIComponent(id) + q(pbc), {
      method: 'PATCH',
      body: JSON.stringify(body || {}),
    }),
  deleteItem: (id, pbc) =>
    request('/api/items/' + encodeURIComponent(id) + q(pbc), { method: 'DELETE' }),
  runItem: (id, pbc, body) => request('/api/items/' + encodeURIComponent(id) + '/run' + q(pbc),
    body && typeof body === 'object' ? postJSON(body) : { method: 'POST' }),
  updateSpecDelivery: (id, body, pbc) =>
    request(specDeliveryURL(id, pbc), { method: 'POST', body: JSON.stringify(body) }),
  // 准入被拒后补输入：验收口径 / 数据范围 / 责任人。发起时重判。
  admitInputs: (id, body, pbc) =>
    request('/api/items/' + encodeURIComponent(id) + '/inputs' + q(pbc), {
      method: 'POST',
      body: JSON.stringify(body || {}),
    }),
  createUnit: (body) => request('/api/units', { method: 'POST', body: JSON.stringify(body) }),
  startPBCTest: (path) => request(path, { method: 'POST' }),
  stopPBCTest: (path) => request(path, { method: 'POST' }),
  materialPreview: (id) => request('/api/units/' + encodeURIComponent(id) + '/material-preview', { method: 'POST' }),
  specPreview: (id, body) =>
    request('/api/units/' + encodeURIComponent(id) + '/spec-preview', { method: 'POST', body: JSON.stringify(body) }),
  // 作废单元：账本只追加，删掉就是一条 unit.removed 事实，单元自己的日志一条不动（#40）。
  // createdSeq 是 CAS：作废只针对「列表里看到的那一版登记」，登记换过就 409，让调用方刷新重来。
  removeUnit: (id, createdSeq) =>
    request('/api/units/' + encodeURIComponent(id) + '?createdSeq=' + encodeURIComponent(createdSeq), { method: 'DELETE' }),
  svcVerify: (id, body) =>
    request('/api/units/' + encodeURIComponent(id) + '/svcverify', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  // v3.2：单元打 tag 进「发布编排」池；发布会是项目级批次
  tagUnit: (id) => request('/api/units/' + encodeURIComponent(id) + '/tag', { method: 'POST' }),
  // 只读回放：按 tag 打下去的那一刻重算投影，回答「凭什么能发」。
  replay: (id, tag) =>
    request('/api/units/' + encodeURIComponent(id) + '/replay' + (tag ? '?tag=' + encodeURIComponent(tag) : '')),
  orch: (proj) => request('/api/projects/' + encodeURIComponent(proj) + '/orch'),
  // 蓝图（Gitee #IL2RJ5）：单元清单 + 接口/事件元数据 + 单元之间的依赖边。
  // 依赖边登记的是整张图的全量快照（不是单条增量）：增删一条都要重判环，
  // 传全量才不会让「两个人各加一条」变成互相覆盖。
  blueprint: (proj, signal) =>
    request('/api/projects/' + encodeURIComponent(proj) + '/blueprint', { signal, cache: 'no-store' }),
  // 编排页勾选一变就重算「这一批能不能按依赖发」：只跑一次纯函数判定，
  // 不重读整页编排（编排读接口要现场探批次进程，很贵）。
  blueprintRelease: (proj, units, signal) => {
    const query = new URLSearchParams();
    if (units && units.length) query.set('units', units.join(','));
    return request('/api/projects/' + encodeURIComponent(proj) + '/blueprint/release' +
      (query.toString() ? '?' + query.toString() : ''), { signal, cache: 'no-store' });
  },
  saveBlueprintEdges: (proj, body) =>
    request('/api/projects/' + encodeURIComponent(proj) + '/blueprint/edges', {
      method: 'PUT',
      body: JSON.stringify(body || {}),
    }),
  saveBlueprintUnitMeta: (proj, unit, body) =>
    request('/api/projects/' + encodeURIComponent(proj) + '/units/' + encodeURIComponent(unit) + '/blueprint', {
      method: 'PUT',
      body: JSON.stringify(body || {}),
    }),
  checkSITEntry: (path) => request(path, { method: 'HEAD', redirect: 'error', cache: 'no-store' }),
  release: (proj, body) =>
    request('/api/projects/' + encodeURIComponent(proj) + '/orch/release', {
      method: 'POST',
      body: JSON.stringify(body || {}),
    }),
  rollback: (proj, id, note) =>
    request('/api/projects/' + encodeURIComponent(proj) + '/orch/rollback', {
      method: 'POST',
      body: JSON.stringify({ id, note: note || '' }),
    }),
  // 跨环境汇总（Gitee #IL2RJ0）：每个环境在跑什么 + 环境差异。只读投影，缺证据时给 unknown。
  releaseEnvs: (proj, signal) =>
    request('/api/projects/' + encodeURIComponent(proj) + '/release-envs', { signal, cache: 'no-store' }),
  // 晋级：新批次锁定来源批次那批 tag 与 digest，不重新取 HEAD。
  advance: (proj, body) =>
    request('/api/projects/' + encodeURIComponent(proj) + '/orch/advance', {
      method: 'POST',
      body: JSON.stringify(body || {}),
    }),
  // 运营入口（Gitee #IL2RJ6）：项目发布概况、PPC 单元视图、成员角色与权限矩阵、生产发布单独授权、配置变更审计。
  projectOps: (proj, signal) =>
    request('/api/projects/' + encodeURIComponent(proj) + '/ops', { signal, cache: 'no-store' }),
  opsPermissions: (proj, signal) =>
    request('/api/ops/permissions' + (proj ? '?proj=' + encodeURIComponent(proj) : ''), { signal, cache: 'no-store' }),
  updateOpsRolePolicy: (role, body) =>
    request('/api/ops/permissions/roles/' + encodeURIComponent(role), {
      method: 'PUT',
      body: JSON.stringify(body || {}),
    }),
  grantProdRelease: (body) =>
    request('/api/ops/permissions/prod-release', postJSON(body || {})),
  revokeProdRelease: (body) =>
    request('/api/ops/permissions/prod-release/revoke', postJSON(body || {})),
  upsertOpsMember: (body) =>
    request('/api/ops/members', postJSON(body || {})),
  removeOpsMember: (id, reason) =>
    request('/api/ops/members/' + encodeURIComponent(id) + (reason ? '?reason=' + encodeURIComponent(reason) : ''), {
      method: 'DELETE',
    }),
  saveBRD: (text, note, proj) => request('/api/brd' + (proj ? '?proj=' + encodeURIComponent(proj) : ''), { method: 'POST', body: JSON.stringify({ text, note }) }),
  agentEval: (id, body) =>
    request('/api/agents/' + encodeURIComponent(id) + '/eval', { method: 'POST', body: JSON.stringify(body) }),
  agentBaseline: (id, runId) =>
    request('/api/agents/' + encodeURIComponent(id) + '/baseline', {
      method: 'POST',
      body: JSON.stringify({ runId }),
    }),
  agentPublish: (id) => request('/api/agents/' + encodeURIComponent(id) + '/publish', { method: 'POST' }),
  agentRollout: (id, pct) =>
    request('/api/agents/' + encodeURIComponent(id) + '/rollout', {
      method: 'POST',
      body: JSON.stringify({ pct }),
    }),
  agentRollback: (id) => request('/api/agents/' + encodeURIComponent(id) + '/rollback', { method: 'POST' }),

  // v2.6：编排工作台。保存编排 → digest 变；构建 → 换版本号；
  // 试跑 → 记录一轮；沉淀 → 进评测集。
  agentFlow: (id, flow) =>
    request('/api/agents/' + encodeURIComponent(id) + '/flow', {
      method: 'PUT',
      body: JSON.stringify({ flow }),
    }),
  agentBuild: (id) => request('/api/agents/' + encodeURIComponent(id) + '/build', { method: 'POST' }),
  agentTrial: (id, body) =>
    request('/api/agents/' + encodeURIComponent(id) + '/trial', {
      method: 'POST',
      body: JSON.stringify(body || {}),
    }),
  agentCase: (id, cse) =>
    request('/api/agents/' + encodeURIComponent(id) + '/cases', {
      method: 'POST',
      body: JSON.stringify(cse || {}),
    }),
  kbDispatch: (id, idx) =>
    request('/api/agents/' + encodeURIComponent(id) + '/kb/' + idx + '/dispatch', { method: 'POST' }),

  // v2.5：真人验收台；#IL1ZDQ 新增 AI 协助预审与一键批量采纳
  checkDecide: (id, body, pbc) =>
    request('/api/checks/' + encodeURIComponent(id) + '/decide' + q(pbc), {
      method: 'POST',
      body: JSON.stringify(body || {}),
    }),
  checkAIReview: (body, pbc) =>
    request('/api/checks/ai-review' + q(pbc), postJSON(body || {})),
  checkBatchDecide: (body, pbc) =>
    request('/api/checks/batch-decide' + q(pbc), postJSON(body || {})),
  verifyChat: (unit, text) =>
    request('/api/units/' + encodeURIComponent(unit) + '/chat', {
      method: 'POST',
      body: JSON.stringify({ text }),
    }),

  importPrototype(pbc, file, createdSeq, delivery = false) {
    const body = new FormData();
    body.append('file', file);
    // 浏览器生成 multipart boundary，不能沿用 JSON 请求头。
    const registration = createdSeq > 0 ? '&createdSeq=' + encodeURIComponent(createdSeq) : '';
    const route = delivery ? '/api/prototype-deliveries' : '/api/prototype-imports';
    return request(route + q(pbc) + registration, { method: 'POST', headers: {}, body });
  },
  addAnnotation: (body, pbc) => request('/api/annotations' + q(pbc), { method: 'POST', body: JSON.stringify(body) }),
  saveDraft: (pbc, body) =>
    request('/api/artifacts' + q(pbc), { method: 'POST', body: JSON.stringify(body) }),
  // 显式接受当前草稿（Gitee #IL41ZO / #IL5X7M）：只落 artifact.accepted，前置缺失原样返回后端原因。
  acceptArtifact: (pbc, body, proj) =>
    request('/api/artifacts/accept' + q(pbc) + (proj ? '&proj=' + encodeURIComponent(proj) : ''), postJSON(body)),
  // AT 实时确定性解析体检（Gitee #IL5X7M）：纯只读不落账。
  checkATTemplate: (text, file, signal) =>
    request('/api/artifacts/at/check', {
      method: 'POST',
      body: JSON.stringify({ text: text || '', file: file || '' }),
      signal,
    }),
  // 统一标准模板下载路径（brd | prd | at）与 WorkBuddy Skill 套件下载路径（Gitee #IL5X7M）。
  templateDownloadURL: (kind, name) => {
    const k = String(kind || '').trim().toLowerCase();
    if (!name) return '/api/templates/' + encodeURIComponent(k);
    const param = k === 'brd' ? 'projectName' : 'unitName';
    return '/api/templates/' + encodeURIComponent(k) + '?' + param + '=' + encodeURIComponent(name);
  },
  mcpSkillsZipURL: () => '/api/integrations/mcp/skills.zip',
  // WorkBuddy 快速开始指南同源读取与一键下载（Gitee #IL5XXG）。
  mcpQuickstartURL: (download = false) =>
    '/api/integrations/mcp/quickstart' + (download ? '?download=1' : ''),
  async mcpQuickstart(signal) {
    const r = await fetch('/api/integrations/mcp/quickstart', { signal, cache: 'no-store' });
    const txt = await r.text();
    if (!r.ok) {
      let body = null;
      try { body = JSON.parse(txt); } catch { body = null; }
      throw new ApiError((body && body.error) || '读取快速开始指南失败（HTTP ' + r.status + '）', r.status, body);
    }
    return txt;
  },
  // 本地 backlog.md 快捷导入（#IL1GZT）：落成 Backlog 草稿版本，可选同步工作项投影。
  importBacklog: (pbc, body) =>
    request('/api/backlog/import' + q(pbc), postJSON(body)),

  // v3.3：制品文件上传（#143 PRD / #144 AD / #145 AT）。
  // 与保存草稿同一条事实，所以成功后同样只需重拉：版本线自己会多出一版。
  uploadArtifact(pbc, artifact, file, proj) {
    const body = new FormData();
    body.append('file', file);
    const path =
      '/api/artifacts/upload' + q(pbc) +
      '&artifact=' + encodeURIComponent(artifact) +
      (proj ? '&proj=' + encodeURIComponent(proj) : '');
    // 浏览器生成 multipart boundary，不能沿用 JSON 请求头。
    return request(path, { method: 'POST', headers: {}, body });
  },
  // AD 结构化（Gitee #IL2RJA）：结构视图只读；抽取与确认各落一版新的 AD 草稿。
  // 确认必须带 expected（人看到的那一版），过期即 409——不让迟到的请求盖掉新版本。
  adStructure: (pbc) =>
    request('/api/artifacts/ad-structure' + q(pbc), { cache: 'no-store' }),
  adStructureOfVersion: (pbc, v) =>
    request('/api/artifacts/ad-structure/version' + q(pbc) + '&v=' + encodeURIComponent(v)),
  extractADStructure: (pbc, expected, note) =>
    request('/api/artifacts/ad-structure' + q(pbc), {
      method: 'PUT',
      body: JSON.stringify({ action: 'extract', expected, note }),
    }),
  confirmADStructure: (pbc, expected, structure, note) =>
    request('/api/artifacts/ad-structure' + q(pbc), {
      method: 'PUT',
      body: JSON.stringify({ action: 'confirm', expected, structure, note }),
    }),
  // AD 设计视图与编辑（Gitee #IL48ZS P8）：
  //   - 读：一次聚合视图（九个分区 + 授权 + 校验结论 + 按钮可用性）；
  //   - 写：编辑只回传被改的那一块（服务端按稳定 ID 合并），落一版未确认草稿；
  //   - 对象级确认 / 撤销确认 / 转严格口径各一个入口。全部走服务端结论，前端不预判。
  adDesign: (pbc) => request('/api/artifacts/ad-design' + q(pbc), { cache: 'no-store' }),
  // 项目级整体 AD（Gitee #IL4HNO）：系统上下文的只读聚合视图。
  adOverview: (project, signal) =>
    request('/api/projects/' + encodeURIComponent(project) + '/ad-overview', { signal, cache: 'no-store' }),
  // 候选 PBC 只读预览与显式确认绑定（Gitee #IL4IIE）：
  //   - 预览读完成快照的结构视图（design_draft，只读）；绑定需显式 confirm=true。
  adOverviewCandidate: (project, pbcId, runId, signal) => {
    const query = new URLSearchParams();
    if (pbcId) query.set('pbc', pbcId);
    if (runId) query.set('runId', runId);
    return request(
      '/api/projects/' + encodeURIComponent(project) + '/ad-overview/candidate?' + query.toString(),
      { signal, cache: 'no-store' },
    );
  },
  bindOverviewPBC: (project, body) =>
    request('/api/projects/' + encodeURIComponent(project) + '/ad-overview/bind', postJSON(body || {})),
  updateADStructure: (pbc, expected, structure, note) =>
    request('/api/artifacts/ad-structure' + q(pbc), {
      method: 'PUT',
      body: JSON.stringify({ action: 'update', expected, structure, note }),
    }),
  confirmADObjects: (pbc, expected, ids, note) =>
    request('/api/artifacts/ad-design/confirm-objects' + q(pbc), {
      method: 'POST',
      body: JSON.stringify({ ids, expected, note }),
    }),
  revokeADConfirm: (pbc, expected, objectIds, reason, note) =>
    request('/api/artifacts/ad-design/revoke-confirm' + q(pbc), {
      method: 'POST',
      body: JSON.stringify({ objectIds, reason, expected, note }),
    }),
  authorizeAD: (pbc, expected, adVersion, scope, note) =>
    request('/api/artifacts/ad-structure/authorize' + q(pbc), {
      method: 'POST',
      body: JSON.stringify({ adVersion, scope, expected, note }),
    }),
  revokeADAuthorization: (pbc, expected, grantId, reason) =>
    request('/api/artifacts/ad-structure/authorize/revoke' + q(pbc), {
      method: 'POST',
      body: JSON.stringify({ grantId, reason, expected }),
    }),
  rollbackADStructure: (pbc, expected, from, note) =>
    request('/api/artifacts/ad-structure/rollback' + q(pbc), {
      method: 'POST',
      body: JSON.stringify({ from, expected, note }),
    }),
  transitionADAuthorization: (pbc, expected, note) =>
    request('/api/artifacts/ad-structure/authorize/transition' + q(pbc), {
      method: 'POST',
      body: JSON.stringify({ expected, note }),
    }),
  // AD 设计独立评测（Gitee #IL48ZS T11）：
  //   - 读：八维记分卡、逐项结论、失效状态与「能不能构建」；
  //   - 写：评审人只提交判断（verdict / 理由 / 证据 / 案例 ID），
  //     分数、摘要、独立性与席位一律从服务端读。
  adEvaluation: (pbc, signal) =>
    request('/api/artifacts/ad-evaluation' + q(pbc), { signal, cache: 'no-store' }),
  recordADEvaluation: (pbc, expected, caseId, note, judgments, extra) =>
    request('/api/artifacts/ad-evaluation' + q(pbc), {
      method: 'POST',
      // round / regressionOf 是 T13 的跨轮字段：可选，不传就是 T11 的写法。
      body: JSON.stringify({ caseId, note, expected, judgments, ...(extra || {}) }),
    }),
  // AD 三轮评测的案例登记（Gitee #IL48ZS T13）：
  //   - 读：登记与每个案例的轮次表；
  //   - 写：只提交「这份案例是什么」，摘要、封存摘要、是否用过一律服务端算。
  adEvalCases: (pbc, signal) =>
    request('/api/artifacts/ad-eval-cases' + q(pbc), { signal, cache: 'no-store' }),
  registerADEvalCase: (pbc, expected, body) =>
    request('/api/artifacts/ad-eval-cases' + q(pbc), {
      method: 'POST',
      body: JSON.stringify({ ...(body || {}), expected }),
    }),
  // 构建后反查（Gitee #IL48ZS T12）：GET 现算证据矩阵，POST 只落案例与备注。
  // 矩阵、计数与结论由服务端重算；请求体里写 passed / counts 也不会被采信。
  adTraceback: (pbc, signal) =>
    request('/api/artifacts/ad-traceback' + q(pbc), { signal, cache: 'no-store' }),
  recordADTraceback: (pbc, expected, caseId, note) =>
    request('/api/artifacts/ad-traceback' + q(pbc), {
      method: 'POST',
      body: JSON.stringify({ caseId, note, expected }),
    }),
  // 分阶段架构设计（Gitee #IL48ZS T3 / P4）：启动 / 读取 / 取消 / 差异预览。
  startDesignRun: (project, body) =>
    request('/api/projects/' + encodeURIComponent(project) + '/design/runs', postJSON(body || {})),
  designRuns: (project, signal) =>
    request('/api/projects/' + encodeURIComponent(project) + '/design/runs', { signal, cache: 'no-store' }),
  designRun: (project, runID, signal) =>
    request('/api/projects/' + encodeURIComponent(project) + '/design/runs/' + encodeURIComponent(runID),
      { signal, cache: 'no-store' }),
  designRunDiff: (project, runID, from, to, signal) => {
    const query = new URLSearchParams();
    if (from) query.set('from', from);
    if (to) query.set('to', to);
    const qs = query.toString();
    return request(
      '/api/projects/' + encodeURIComponent(project) + '/design/runs/' + encodeURIComponent(runID) + '/diff' +
        (qs ? '?' + qs : ''),
      { signal, cache: 'no-store' },
    );
  },
  cancelDesignRun: (project, runID, reason) =>
    request('/api/projects/' + encodeURIComponent(project) + '/design/runs/' + encodeURIComponent(runID) + '/cancel',
      postJSON({ reason })),

  // 单元级 AI 生成草稿（Gitee #IL2RJF）：PRD / AD / AT 各一个入口。
  // 受理后回 202；结果是一版真实制品版本（Source=AI 生成 / St=draft），
  // 成功后照旧 refresh 读版本线，不在本地拼一版。
  aiDraftStart: (project, unit, artifact, body) =>
    request(
      '/api/projects/' + encodeURIComponent(project) + '/units/' + encodeURIComponent(unit) +
        '/artifacts/' + encodeURIComponent(artifact) + '/ai-draft',
      postJSON(body || {}),
    ),
  aiDraftStatus: (project, unit, artifact) =>
    request(
      '/api/projects/' + encodeURIComponent(project) + '/units/' + encodeURIComponent(unit) +
        '/artifacts/' + encodeURIComponent(artifact) + '/ai-draft',
      { cache: 'no-store' },
    ),

  // 版本列表只给元数据；要正文再按 v 单独取（正文可能上万字，不随列表搬）。
  artifactVersions: (pbc, artifact, v) =>
    request(
      '/api/artifacts/versions' + q(pbc) + '&artifact=' + encodeURIComponent(artifact) +
        (v ? '&v=' + encodeURIComponent(v) : ''),
    ),

  // SSE：只通知「有变化了」，不携带账本内容。原生 Super Agent 会话变更经同通道广播元数据。
  stream(pbc, onChange, onEvent) {
    const es = new EventSource('/api/timeline/stream' + q(pbc));
    let timer = null;
    let disconnected = false;
    function scheduleRefresh() {
      clearTimeout(timer);
      timer = setTimeout(onChange, 120);
    }
    es.addEventListener('change', (ev) => {
      if (typeof onEvent === 'function' && ev && ev.data) {
        try {
          onEvent(JSON.parse(ev.data));
        } catch {
          /* 忽略非 JSON 帧 */
        }
      }
      scheduleRefresh();
    });
    es.addEventListener('error', () => { disconnected = true; });
    es.addEventListener('open', () => {
      // SSE 不补发失联期间的变化。重连后从服务端重新读取状态。
      if (disconnected) scheduleRefresh();
      disconnected = false;
    });
    return () => {
      clearTimeout(timer);
      es.close();
    };
  },
};
