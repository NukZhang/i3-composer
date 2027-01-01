// store.js —— 一个极小的响应式 store。
//
// 为什么不用 Pinia：这个应用只有一个全局状态（当前投影 + 视图状态），
// 引入一个状态库的收益抵不过「多一层间接」的成本。这里只用 Vue 的
// reactive + 一个 refresh 串行器，语义和 v2.1 的 adapter 完全一致。

import { computed, reactive, watch } from 'vue';
import { api } from './api.js';
import { isWorkerActivityEvent } from './workerFactory.js';

export const S = reactive({
  // 视图
  view: 'home',        // home | projects | brd | plan | proto | build | verify | orch | agent | workers | item | notify | tech | config
  pbcId: 'fee',
  agentId: '',
  itemId: '',
  itemApprovedDesign: null,
  selCommit: '',
  role: 'BA',
  roleName: '',
  roleSigned: false,
  acts: [],
  homeTab: 'todo',
  planTab: 'edit',
  editArt: 'prd',
  adPbcTab: '',
  protoMode: 'live',
  bpTab: '',
  agTab: '0',
  agRoll: 0,
  evView: 'full',
  evRow: null,
  rpTab: 'rt',
  // 右栏默认收起，首次进入工作台把主视图留宽；用户可通过顶栏「显示右栏」手动展开。
  rpOpen: false,
  annoOn: false,
  loading: false,
  newTask: '',

  // v2.5 真人验收台：当前验收项。
  vIdx: 0,
  retestCheck: null,
  // v2.6 编排工作台：选中的节点、是否跑过一条。
  agNode: null,
  agRan: false,

  // v2.7：工作空间 → 项目。当前项目挂在这两个 id 上。
  wsId: '',
  projId: '',
  wsOpen: {},     // 工作空间展开状态（纯展示态，不进账本）
  addOpen: false, // 「＋ 新建项目 / 工作空间」弹窗
  addTab: 'new',  // new | join
  addKind: 'proj',// proj | ws
  deleteModal: null,    // 全局彻底删除弹窗载荷（#IL7NK9）
  deletingTarget: null, // 正在彻底删除中的目标，防止删除瞬态 SSE 触发 404 抢跑请求

  // 投影（全部来自 /api/*，不持有第二份真相）
  state: null,      // /api/state
  stateStatus: 'loading',
  units: [],        // /api/units
  removedUnits: [], // /api/units.removed：作废过的单元（账本只追加，作废是一条事实，#40）
  projects: [],     // /api/projects → projects（含已归档，flagged archived）
  workspaces: [],   // /api/projects → workspaces
  showArchived: false, // 侧栏是否连已归档项目一起列出（#231）
  catalog: { projects: [], spaces: [] },
  projUnits: {},    // 项目 id → 单元数
  goalProject: '',  // 可信身份可读取 Goal 的试点项目（试点部署只有一个）
  goalProjects: [], // 演示模式：可读 Goal 的已登记项目（未配置试点授权文件时由服务端下发）
  brd: null,        // /api/brd?proj=
  brdError: '',
  agents: [],       // /api/agents
  facts: [],        // /api/facts
  notifications: [],// /api/notifications
  itemDecisions: [],// /api/item-decisions：各活跃单元工作项待处理决策（#IL1P9Q）
  inbox: [],        // /api/inbox

  // 纯展示态（不进账本）
  // degraded：与账本失联时的降级状态（#55）。非空时页面保留最后一次成功投影，
  // 顶部挂黄条并自动重连——不能因为一次抖动就把账本"清空"成第二份真相（状态为空）。
  degraded: '',
  toasts: [],
  runtime: [],      // 右栏运行时日志
  // 每次重拉投影自增：账本外的东西（如发布批次）没有状态可挂，
  // 订阅者看它来判断「该重新读一遍了」。
  tick: 0,
  // 平台员工运行态与配置 SSE 直通刷新计数器（#IL2C9X）：
  // 收到 worker.activity / worker.config.updated 时立即递增，驱动 Agent 工厂毫秒级拉取 /api/workers/activity。
  workerActivityTick: 0,

  // v3.3 轨迹（#135/#136）：读自 /api/units|projects/*/trace 的只读投影。
  // traceSeq 是这次投影看到的最高账本序号；traceError 非空时页面如实说「读不到」，
  // 不拿上一份轨迹假装是现在（与「运行时」同一条诚实规则）。
  traceSeq: 0,
  traceError: '',
  // 全宽轨迹页选中的过滤类别（提交/构建/测试/验收/缺陷/发布）。空 = 全亮。
  traceFilters: [],

  // Super Agent 全局协作抽屉与深度路由辅助状态（#IL26GV，纯前端视图态，不进账本）。
  workersFocus: '',
  agentDrawerOpen: false,
  agentSessionId: '',
  agentRunning: false,
  agentPendingDecisions: 0,
  agentDraftPrompt: '',
  sessionTick: 0,
  lastSessionEvent: null,
});

let seq = 0;
export function toast(text, kind) {
  const id = ++seq;
  S.toasts.push({ id, text, kind: kind || '' });
  setTimeout(() => {
    const i = S.toasts.findIndex((t) => t.id === id);
    if (i >= 0) S.toasts.splice(i, 1);
  }, 2600);
}

const RUNTIME_KIND = {
  'item.run.started': 'WF',
  'item.step.done': 'ACTOR',
  'item.waiting': 'CONF',
  'item.published': 'PUB',
  'publish.decided': 'CONF',
  'item.blocked': 'CONF',
  'item.note': 'ACTOR',
  'tag.created': 'PUB',
  'deploy.succeeded': 'BIND',
  'annotation.added': 'PUB',
  'agent.eval.run': 'ACTOR',
  'agent.published': 'PUB',
  'agent.rollout': 'PUB',
  'agent.rollback': 'PUB',
  'svc.verified': 'ACTOR',
  'unit.created': 'STATE',
};

export function pushRuntime(type, text) {
  S.runtime.unshift({ at: nowHM(), k: RUNTIME_KIND[type] || 'OTEL', x: text, type });
  if (S.runtime.length > 200) S.runtime.pop();
}

function nowHM() {
  const d = new Date();
  return String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0');
}

let roleRevision = 0;

// applySession 更新当前角色归因与会话有效性。
// 换角色（或会话失效）后 Goal 可读性要重新由服务端确认，但不能一刀切清空：
// 试点部署的可读性由服务端按「角色 + 名单」判定，旧值必须清掉、等新的项目回包；
// 演示/原生模式的 goalProjects 只表示「已登记、未归档、签名会话有效」，与角色无关，
// 当前项目仍在列表里就把 goalProject 维持在 S.projId。否则角色切换后的那一轮
// refresh 先清空、再等 8 秒项目回包才补回，「项目 Goal」卡片会闪一下（评审 P2-3）。
function applySession(session) {
  if (!session.signed) {
    S.goalProject = '';
    S.goalProjects = [];
  } else if (S.role !== session.role) {
    S.goalProject = S.goalProjects.includes(S.projId) ? S.projId : '';
  }
  S.role = session.role;
  S.roleName = session.name;
  S.roleSigned = session.signed === true;
  S.acts = session.acts || [];
}

export async function setSessionRole(role) {
  const session = await api.setRole(role);
  roleRevision++;
  applySession(session);
  return session;
}

async function loadInbox() {
  const revision = roleRevision;
  const inbox = await api.inbox();
  // 切换角色前发出的读取可能晚到。只用当前会话的响应更新操作权限。
  if (revision === roleRevision) applySession(inbox);
  return inbox;
}

let pbcRead = null;
let pbcStateSeq = 0;

watch(() => S.pbcId, (id) => {
  // 切走又切回时单元号可能相同。递增序号并取消旧读取，杜绝慢响应回写串单元。
  pbcStateSeq++;
  pbcRead?.abort();
  pbcRead = null;
  S.state = null;
  S.facts = [];
  S.stateStatus = id ? 'loading' : 'ready';
  S.selCommit = '';
}, { flush: 'sync' });

// 单个 PBC 的状态与轨迹投影：最高优先级直发 /api/state?pbc=<unit>，
// 并与 /api/facts 并行拉取；通过序号 + AbortController 保证连续切单元不串味。
async function loadPbcState(targetPbc) {
  const pbc = targetPbc !== undefined ? targetPbc : S.pbcId;
  if (!pbc) {
    S.state = null;
    S.facts = [];
    S.stateStatus = 'ready';
    return;
  }
  const seq = ++pbcStateSeq;
  pbcRead?.abort();
  const read = new AbortController();
  pbcRead = read;
  // 同一单元的后台刷新沿用最近一次成功投影；读取失败后，验证页要等新的证据。
  if (S.stateStatus === 'error' || (S.state && S.state.pbc !== pbc)) {
    S.stateStatus = 'loading';
  }
  // 轨迹与状态并行发起，轨迹读取不阻塞主内容（/api/state）就绪。
  const factsPromise = api.facts(pbc, 60)
    .then((res) => {
      if (read.signal.aborted || seq !== pbcStateSeq || S.pbcId !== pbc) return;
      S.facts = (res && res.facts) || [];
    })
    .catch(() => {});
  try {
    const st = await api.state(pbc, read.signal);
    if (read.signal.aborted || seq !== pbcStateSeq || S.pbcId !== pbc) return;
    if (st?.pbc !== pbc) throw new Error('返回的单元状态与请求不符');
    S.state = st;
    S.stateStatus = 'ready';
    if (!S.selCommit || !(st.commits || []).some((c) => c.no === S.selCommit)) {
      S.selCommit = st.commits?.[0]?.no || '';
    }
    void factsPromise;
  } catch (error) {
    if (read.signal.aborted || seq !== pbcStateSeq || S.pbcId !== pbc) return;
    S.stateStatus = 'error';
    throw error;
  } finally {
    if (pbcRead === read) pbcRead = null;
  }
}

// 兼容旧内部命名：单次拉取当前单元投影（不再重复串行拉取 /api/inbox）。
async function loadPbc() {
  return loadPbcState(S.pbcId);
}

let brdRequest = null;

async function loadBRD() {
  const project = S.projId;
  if (!project) return;
  if (brdRequest?.project === project) return brdRequest.result;

  const request = { project };
  brdRequest = request;
  S.brdError = '';
  // 接口不返回项目号，用请求的项目标记投影；请求身份还能区分切走再切回。
  const read = api.brd(project).then((brd) => {
    if (brdRequest === request) S.brd = { ...brd, project };
  }).catch((error) => {
    if (brdRequest !== request) return;
    S.brdError = error.message;
    throw error;
  }).finally(() => {
    if (brdRequest === request) brdRequest = null;
  });
  // 项目切走后，即使旧网络请求还没返回，也要让等待读取的全局同步继续。
  const superseded = new Promise((resolve) => { request.release = resolve; });
  request.result = Promise.race([read, superseded]);
  return request.result;
}

watch(() => S.projId, () => {
  // 立即隔离上一项目的投影。两个项目都没有单元时也必须发起读取。
  brdRequest?.release();
  brdRequest = null;
  S.brd = null;
  S.brdError = '';
  loadBRD().catch((error) => {
    if (error.retryable) scheduleRetry();
  });
}, { flush: 'sync' });

let nextProjectRead = 0;
let appliedProjectRead = 0;

function applyProjectList(pj, read, revision) {
  // 创建成功后会独立重拉项目；更早的全量同步可能稍后才结束。
  if (read < appliedProjectRead) return;
  appliedProjectRead = read;
  S.projects = pj.projects || [];
  S.workspaces = pj.workspaces || [];
  S.catalog = pj.catalog || { projects: [], spaces: [] };
  S.projUnits = pj.unitCount || {};
  if (revision === roleRevision) {
    S.goalProject = pj.goalProject || '';
    // 演示模式没有唯一试点项目，服务端下发可读 Goal 的项目列表；
    // 旧部署只下发单个 goalProject 时保持原语义。
    const goalProjects = pj.goalProjects || (S.goalProject ? [S.goalProject] : []);
    // 内容没变就保留原数组引用：每 8 秒的常规刷新会走到这里，
    // 每次都换新数组会让依赖它的组件（ProjectGoals）误以为可读范围变了、
    // 清空已读投影再重读，卡片就跟着闪一下。
    if (!sameList(S.goalProjects, goalProjects)) S.goalProjects = goalProjects;
    // 常规刷新（不带 ?project=）在演示模式只回列表、不回单个 goalProject。
    // 当前项目仍在可读列表里就把标记保持为它，否则每轮刷新都会清空
    // S.goalProject，「项目 Goal」卡片随轮询闪断（评审 P2-3）。
    // 试点部署没有 goalProjects，这段不生效，行为与原来一致。
    if (goalProjects.includes(S.projId)) S.goalProject = S.projId;
  }
}

// sameList 比较两个字符串数组的内容，用于避免无变化时替换引用。
function sameList(left, right) {
  if (left === right) return true;
  if (!Array.isArray(left) || left.length !== right.length) return false;
  return left.every((value, index) => value === right[index]);
}

export async function refreshProjectsAfterWrite() {
  const read = ++nextProjectRead;
  const revision = roleRevision;
  applyProjectList(await api.projects(), read, revision);
}

// createdUnitId：刚登记的单元。下一次全量刷新时把选中落到它所属的项目上。
//
// 侧栏只在项目被选中时才列出它的单元，而选中是一个本地状态：
// 用接口新建的、还没有单元的项目，界面上一进工作台就会被退回「第一个项目」，
// 从此再也点不中——它刚登记的那个单元也就永远不出现在侧栏。这里记一下，
// 在全量刷新里显式把选中交还给这个单元（见 loadGlobal 里的 created）。
let createdUnitId = '';

async function loadGlobalCore() {
  const projectRead = ++nextProjectRead;
  const revision = roleRevision;
  const [units, pj] = await Promise.all([
    api.units(),
    api.projects(),
  ]);
  S.units = units.units || [];
  S.removedUnits = units.removed || [];
  applyProjectList(pj, projectRead, revision);

  // 当前单元刚登记时补上：侧栏的项目行要「有单元才列出来」，而选中项目时它还没有单元。
  // 只限当前项目，不动其他项目的选中态。
  const created = createdUnitId;
  createdUnitId = '';
  if (created) {
    const u = S.units.find((x) => x.id === created);
    if (u && u.proj) {
      S.projId = u.proj;
      const p = S.projects.find((x) => x.id === u.proj);
      S.wsId = (p && p.ws) || '';
      S.pbcId = u.id;
      return;
    }
  }

  // 当前项目：沿用已知的；没有或已经被删就落到第一个未归档项目（#231）。
  const ids = S.projects.map((p) => p.id);
  if (!S.projId || ids.indexOf(S.projId) < 0) {
    const firstVisible = S.projects.find((p) => !p.archived) || S.projects[0];
    S.projId = firstVisible ? firstVisible.id : '';
  }
  const cur = currentProject();
  // 在团队工作空间首页时，若当前工作空间仍在可见列表里，保留用户选中的工作空间（#IL2RJE）。
  if (S.view === 'workspace' && S.wsId && S.workspaces.some((w) => w.id === S.wsId)) {
    // 保持当前选中的工作空间不变
  } else {
    S.wsId = (cur && cur.ws) || (S.workspaces[0]?.id || '');
  }

  // 当前交付单元必须属于当前项目：切项目时单元跟着换。
  const mine = S.units.filter((u) => u.proj === S.projId);
  if (!S.pbcId || !mine.some((u) => u.id === S.pbcId)) {
    S.pbcId = mine.length ? mine[0].id : '';
  }
}

// 旁路全局数据（需求池/通知/待决策/Agent 列表）异步静默并行刷新，不阻塞主内容区渲染。
let sideRefreshSeq = 0;
function refreshGlobalSideInBackground({ skipInbox = false } = {}) {
  const seq = ++sideRefreshSeq;
  const tasks = [
    skipInbox
      ? Promise.resolve(null)
      : loadInbox().then((ib) => {
        if (seq === sideRefreshSeq && ib) S.inbox = ib.items || [];
      }),
    api.agents().then((agents) => {
      if (seq === sideRefreshSeq && agents) S.agents = agents.agents || [];
    }),
    api.notifications().then((notifications) => {
      if (seq === sideRefreshSeq && notifications) S.notifications = notifications.notifications || [];
    }),
    api.itemDecisions().then((itemDecs) => {
      if (seq === sideRefreshSeq && itemDecs) S.itemDecisions = itemDecs.items || [];
    }),
  ];
  return Promise.allSettled(tasks);
}

let inflight = null;
let pending = false;
let lastError = '';
let retryTimer = null;

// RETRY_MS 是失联后的自动重连间隔。sidecar 重启通常是秒级；
// 2 秒一次既不会在它没起来时刷屏，也不会让人盯着旧数据干等。
const RETRY_MS = 2000;

function scheduleRetry() {
  if (retryTimer) return;
  retryTimer = setTimeout(() => {
    retryTimer = null;
    refresh();
  }, RETRY_MS);
}

// refreshUnit 用于切单元与单单元写操作（保存草稿/接受草稿/上传原型/详设轮询）：
// 最高优先级立即拉取当前单元 /api/state?pbc=<unit>，不被全站无关大列表阻塞；
// 可选在后台静默同步单元列表与全局旁路数据。
export async function refreshUnit({ syncGlobalBg = false } = {}) {
  const pbc = S.pbcId;
  if (!S.roleSigned) {
    return refresh();
  }
  try {
    await loadPbcState(pbc);
    if (S.pbcId === pbc) {
      S.tick++;
      lastError = '';
      S.degraded = '';
    }
    if (syncGlobalBg) {
      void Promise.allSettled([
        loadGlobalCore(),
        refreshGlobalSideInBackground(),
      ]);
    }
  } catch (e) {
    if (S.pbcId !== pbc) return;
    if (S.stateStatus === 'loading') S.stateStatus = 'error';
    if (e.retryable) {
      S.degraded = e.message;
      scheduleRetry();
    } else if (e.message !== lastError) {
      lastError = e.message;
      toast('拉取账本失败：' + e.message, 'err');
    }
  }
}

// refresh 是全量同步入口：并行拉取会话/核心列表/当前单元状态/BRD，旁路大列表静默并发不阻塞首屏。
export function refresh() {
  if (inflight) {
    pending = true;
    return inflight;
  }
  inflight = (async () => {
    S.loading = true;
    try {
      let inboxLoaded = false;
      // 首次进入或签名失效时先完成工作台会话签发，复用这次 /api/inbox 响应不重复请求。
      if (!S.roleSigned) {
        const session = await loadInbox();
        S.inbox = session.items || [];
        inboxLoaded = true;
        if (!session.signed && !S.roleSigned) await setSessionRole(session.role);
      }

      // 最高优先级立即并行发出：核心项目/单元清单，以及已确认归属的当前激活单元 /api/state 与项目 BRD。
      // 冷启动尚未拉回单元清单时，对默认占位值 'fee' 不抢跑请求，避免非演示环境产生无意义的 404 与未捕获拒绝。
      const initialPbc = S.pbcId;
      const initialProj = S.projId;
      const deletingPbc = S.deletingTarget && (
        (S.deletingTarget.type === 'unit' && S.deletingTarget.id === initialPbc) ||
        (S.deletingTarget.type === 'project' && S.deletingTarget.id === initialProj)
      );
      const deletingProj = S.deletingTarget && S.deletingTarget.type === 'project' && S.deletingTarget.id === initialProj;
      const canSpeculatePbc = !deletingPbc && Boolean(initialPbc) && (S.units.some((u) => u.id === initialPbc) || initialPbc !== 'fee');
      let pbcTaskErr = null;
      const pbcTask = canSpeculatePbc
        ? loadPbcState(initialPbc).catch((err) => { pbcTaskErr = err; })
        : Promise.resolve();
      const globalCoreTask = loadGlobalCore();
      let brdTaskErr = null;
      const brdTask = (initialProj && !deletingProj)
        ? loadBRD().catch((err) => { brdTaskErr = err; })
        : Promise.resolve();
      const sideTask = refreshGlobalSideInBackground({ skipInbox: inboxLoaded });

      await globalCoreTask;

      // 若核心列表回来后选中的单元或项目发生变化（如首次进入或新建单元），立即补齐对应读取并丢弃旧抢跑错误。
      const followUps = [];
      if (S.pbcId && (!canSpeculatePbc || S.pbcId !== initialPbc)) {
        followUps.push(loadPbcState(S.pbcId));
      } else if (canSpeculatePbc) {
        followUps.push(pbcTask.then(() => { if (pbcTaskErr) throw pbcTaskErr; }));
      }
      if (S.projId && (S.projId !== initialProj || deletingProj)) {
        followUps.push(loadBRD());
      } else if (initialProj && !deletingProj) {
        followUps.push(brdTask.then(() => { if (brdTaskErr) throw brdTaskErr; }));
      }
      await Promise.all(followUps);
      // 旁路数据在后台完成即可，首次无数据时也不阻塞当前单元渲染。
      void sideTask;
      S.tick++;
      lastError = '';
      // 恢复正常的这一刻把黄条撤掉：降级状态只活在失联期间。
      S.degraded = '';
    } catch (e) {
      // 前置读取失败也会使当前单元拿不到首份投影。
      if (S.stateStatus === 'loading') S.stateStatus = 'error';
      // 拉不到就保留上一份投影；同一条错误只提示一次（SSE 断线时不会刷屏）。
      // 可重试的（sidecar 失联）挂黄条、自动重连，不弹错误——那不是用户做错了什么（#55）。
      if (e.retryable) {
        S.degraded = e.message;
        scheduleRetry();
      } else if (e.message !== lastError) {
        lastError = e.message;
        toast('拉取账本失败：' + e.message, 'err');
      }
    } finally {
      S.loading = false;
      inflight = null;
    }
    if (pending) {
      pending = false;
      refresh();
    }
  })();
  return inflight;
}

// ---------- 彻底删除弹窗控制与零 404 路由切态（#IL7NK9） ----------

const UNIT_ONLY_VIEWS = ['plan', 'proto', 'build', 'verify', 'agent', 'item'];

export function openResourceDeleteModal(target) {
  if (!target || !target.targetType || !target.targetId) return;
  S.deleteModal = {
    targetType: target.targetType,
    targetId: String(target.targetId),
    targetName: String(target.targetName || target.targetId),
    createdSeq: Number(target.createdSeq || 0),
    projId: String(target.projId || ''),
  };
}

export function closeResourceDeleteModal() {
  S.deleteModal = null;
}

// switchAwayFromDeletedUnit 在调用 refresh() 之前同步把视图与选中态切离已删单元，
// 防止 refresh() 对已销毁单元发起抢跑 /api/state 产生 404 与错误 Toast。
export function switchAwayFromDeletedUnit(unitId, projId) {
  const uid = String(unitId || '');
  if (!uid) return;
  const remainingUnits = (S.units || []).filter((u) => u.id !== uid);
  S.units = remainingUnits;
  if (S.pbcId !== uid) return;

  const ownerProj = String(projId || S.projId || '');
  const siblings = remainingUnits.filter((u) => u.proj === ownerProj);
  S.itemId = '';
  if (siblings.length > 0) {
    S.pbcId = siblings[0].id;
    if (S.view === 'item') S.view = 'plan';
  } else {
    S.pbcId = '';
    if (UNIT_ONLY_VIEWS.includes(S.view)) {
      S.view = 'projects';
    }
  }
}

// switchAwayFromDeletedProject 在调用 refresh() 之前同步切离已删项目与名下单元/会话，
// 优先切到同工作空间下一个未归档存活项目，无存活项目则优雅落入空态 projects 视图。
export function switchAwayFromDeletedProject(projId) {
  const pid = String(projId || '');
  if (!pid) return;
  const prevProj = (S.projects || []).find((p) => p.id === pid) || null;
  const remainingProjects = (S.projects || []).filter((p) => p.id !== pid);
  const remainingUnits = (S.units || []).filter((u) => u.proj !== pid);
  S.projects = remainingProjects;
  S.units = remainingUnits;

  if (S.projId !== pid) return;
  S.itemId = '';
  if (S.agentSessionId) {
    S.agentSessionId = '';
    S.agentDrawerOpen = false;
  }

  const sameWs = prevProj?.ws
    ? remainingProjects.find((p) => p.ws === prevProj.ws && !p.archived)
    : null;
  const nextProj = sameWs || remainingProjects.find((p) => !p.archived) || remainingProjects[0] || null;
  if (nextProj) {
    S.projId = nextProj.id;
    S.wsId = nextProj.ws || '';
    const nextUnits = remainingUnits.filter((u) => u.proj === nextProj.id);
    S.pbcId = nextUnits.length ? nextUnits[0].id : '';
    S.view = 'projects';
  } else {
    S.projId = '';
    S.pbcId = '';
    S.view = 'projects';
  }
}

export async function afterUnitPurged(unitId, projId) {
  switchAwayFromDeletedUnit(unitId, projId);
  try {
    await refresh();
  } finally {
    if (S.deletingTarget?.type === 'unit' && S.deletingTarget?.id === unitId) {
      S.deletingTarget = null;
    }
  }
}

export async function afterProjectDeleted(projId) {
  switchAwayFromDeletedProject(projId);
  try {
    await refresh();
  } finally {
    if (S.deletingTarget?.type === 'project' && S.deletingTarget?.id === projId) {
      S.deletingTarget = null;
    }
  }
}

export function connect() {
  // SSE 是按账本推的；空项目也要能收到「项目/BRD 变了」与原生会话变更通知。
  const onSSEChange = () => {
    // 弹窗正在执行两阶段清理期间暂缓由进度 SSE 触发的全量刷新，避免瞬态 404；
    // 清理结束或失败后由 afterUnitPurged / afterProjectDeleted / modal 统一精准刷新。
    if (S.deletingTarget) return;
    refresh();
  };
  return api.stream(S.pbcId || 'units', onSSEChange, (msg) => {
    if (msg && msg.type === 'unit.purged' && msg.data?.id) {
      switchAwayFromDeletedUnit(msg.data.id, msg.data.proj);
    } else if (msg && msg.type === 'project.deleted' && msg.data?.id) {
      switchAwayFromDeletedProject(msg.data.id);
    }
    if (msg && msg.pbc === 'sessions') {
      S.lastSessionEvent = { type: msg.type || '', data: msg.data || {}, at: Date.now() };
      S.sessionTick++;
    }
    if (isWorkerActivityEvent(msg)) {
      S.workerActivityTick++;
    }
  });
}


// ---------- 问题跟踪：来源与待办归口（Gitee #IL2RJ4） ----------
//
// 这几条只钉口径，不持有状态：
//   - 待办归口回答「这条为什么在人这里」，与后端 internal/bff/inbox_todo.go 同名字段；
//   - 来源列回答「从哪来、现在什么状态」，与 /api/inbox 的 source 摘要同一份数据。
// 落在 store.js 是因为工作台与项目页都要用，且两处必须给出同一套说法。

export const SETTLED_RUNS = ['waiting', 'verified', 'tagged', 'published'];

// todoKindOf 回答「这条为什么在人这里」。
export function todoKindOf(item) {
  if (!item) return 'unknown';
  if (item.repair && (item.repair.defect || item.repair.check)) return 'defect';
  const source = item.source;
  if (source && source.state !== 'closed') {
    if (Array.isArray(source.assignees) && source.assignees.length) return 'assignee';
    if (source.kind === 'issue') return 'issue';
  }
  if (!item.owner || item.owner === '—') return 'unowned';
  return 'owner';
}

// myTodoOf 给出一条待办的展示口径。pending=false 的行仍要显示（如实），
// 只是不进「我的待办」的计数——它不是等人处理的。
export function myTodoOf(item) {
  const kind = todoKindOf(item);
  const source = (item && item.source) || null;
  const note = kind === 'defect'
    ? `修复 ${item.repair.defect || '—'} 后重验 ${item.repair.check || '—'}`
    : (sourceStateLabel(source) || '');
  return {
    kind,
    owner: (item && item.owner) || '',
    assignee: kind === 'assignee' ? source.assignees[0] : '',
    issue: source && source.number ? String(source.number) : '',
    note,
    pending: !!(item && item.st !== 'done' && !SETTLED_RUNS.includes(item.run)),
  };
}

// sourceLabel 是需求池「来源」列的短标签：编号能点开就只写编号，
// 指向本机就写「Ginloop 内创建」——不写「未知」，那会让人以为读失败了。
export function sourceLabel(source) {
  if (!source || source.kind !== 'issue') return 'Ginloop 内创建';
  return source.number ? '#' + source.number : '仓库 Issue';
}

// sourceStateLabel 只说来源这一侧的状态：关闭了就写「来源已关闭」。
export function sourceStateLabel(source) {
  if (!source || source.kind !== 'issue') return '';
  return source.state === 'closed' ? '来源已关闭' : '';
}

// ISSUE_SOURCE_FILTERS 是来源列的筛选项。顺序固定，页面直接渲染。
export const ISSUE_SOURCE_FILTERS = [
  { key: 'all', label: '全部来源' },
  { key: 'issue', label: '仓库 Issue' },
  { key: 'i3', label: 'Ginloop 内创建' },
  { key: 'closed', label: '来源已关闭' },
];

// sourceFilterMatches 是筛选判据：来源与同步状态分开筛，互不冒充。
export function sourceFilterMatches(source, key) {
  switch (key) {
    case 'issue':
      return !!(source && source.kind === 'issue');
    case 'i3':
      return !source || source.kind !== 'issue';
    case 'closed':
      return !!(source && source.kind === 'issue' && source.state === 'closed');
    default:
      return true;
  }
}

// 侧栏计数和工作台使用同一份待办，账本中的历史等待记录只供查看。
//
// 归口（Gitee #IL2RJ4）：服务端在 /api/inbox 每条上给出 todo（for / assignee / note），
// 缺这条字段时（旧投影）回落到上面的 myTodoOf 判断，两边同一套口径。
// pending 由本地按工作项状态算：服务端只回答「归谁」，不替它记「还在不等人处理」。
export const myTodo = computed(() => S.inbox.filter((item) => {
  const todo = item.todo || myTodoOf(item);
  if (!myTodoOf(item).pending) return false;
  // 来源 issue 指定了谁，这条就进谁的待办；没指定才按负责方。
  if (todo.for === 'assignee') {
    return String(todo.assignee || '').toUpperCase() === String(S.role).toUpperCase();
  }
  return item.owner === S.role;
}));

// todoKindOfItem 供视图给待办行加「来自 Issue / 修复项」的说明，不另建一套判据。
export function todoKindOfItem(item) {
  return (item && item.todo && item.todo.for) || todoKindOf(item);
}

// 便捷读：当前单元与它的 Agent。
export function currentUnit() {
  return S.units.find((u) => u.id === S.pbcId) || null;
}

// currentProject / currentWorkspace 是 v2.7 的上下文。
export function currentProject() {
  return S.projects.find((p) => p.id === S.projId) || null;
}
export function currentWorkspace() {
  return S.workspaces.find((w) => w.id === S.wsId) || null;
}
export function unitsOfProject(pid) {
  return S.units.filter((u) => u.proj === pid);
}
// projectTitle 是侧栏 / 面包屑用的「工作空间 / 项目」。
export function projectTitle() {
  const p = currentProject();
  if (!p) return '—';
  const w = currentWorkspace();
  return (w ? w.name + ' / ' : '') + p.name;
}

export function currentAgent() {
  const u = currentUnit();
  if (!u || !u.agentId) return null;
  return S.agents.find((a) => a.id === u.agentId) || null;
}

export function unitKind() {
  const u = currentUnit();
  return (u && u.kind) || 'pbc';
}

export function unitById(id) {
  return S.units.find((u) => u.id === id) || null;
}

export function agentById(id) {
  return S.agents.find((a) => a.id === id) || null;
}

// ---------- 深度路由与 Super Agent 页面-对话双向联动（#IL26GV） ----------
const VIEW_ALIAS_MAP = {
  dashboard: 'home',
  home: 'home',
  workspace: 'workspace',
  project: 'projects',
  projects: 'projects',
  brd: 'brd',
  unit: 'plan',
  plan: 'plan',
  proto: 'proto',
  build: 'build',
  verify: 'verify',
  release: 'orch',
  orch: 'orch',
  item: 'item',
  agents: 'workers',
  workers: 'workers',
  rules: 'workers',
  agent: 'agent',
  metrics: 'deliveryMetrics',
  deliverymetrics: 'deliveryMetrics',
  audit: 'backlogAudit',
  backlogaudit: 'backlogAudit',
  notify: 'notify',
  tech: 'tech',
  trace: 'trace',
  blueprint: 'blueprint',
  ops: 'ops',
  config: 'config',
  // 项目级整体 AD（Gitee #IL4IG5）：?view=ad 必须保持 AD 视图，不能落到 plan/project。
  ad: 'ad',
};

const URL_VIEW_MAP = {
  home: 'dashboard',
  workspace: 'workspace',
  projects: 'project',
  brd: 'brd',
  plan: 'plan',
  proto: 'proto',
  build: 'build',
  verify: 'verify',
  orch: 'release',
  item: 'item',
  workers: 'agents',
  agent: 'agent',
  deliveryMetrics: 'metrics',
  backlogAudit: 'audit',
  notify: 'notify',
  tech: 'tech',
  trace: 'trace',
  blueprint: 'blueprint',
  ops: 'ops',
  config: 'config',
  ad: 'ad',
};

export const VIEW_LABELS = {
  home: '工作台',
  workspace: '团队工作空间',
  projects: '项目管理',
  brd: '项目 BRD',
  plan: '方案',
  proto: '原型',
  build: '构建',
  verify: '验证',
  orch: '发布编排',
  item: '工作项',
  workers: 'Agent 工厂',
  rules: '规则库',
  agent: 'Agent 编排',
  deliveryMetrics: '交付指标',
  backlogAudit: '执行审计',
  notify: '通知中心',
  tech: '技术架构',
  trace: '执行轨迹',
  blueprint: '蓝图',
  ops: '运营',
  config: '配置',
  ad: 'AD 架构设计',
};

const VALID_ARTIFACTS = new Set(['prd', 'ad', 'at', 'backlog']);

export function normalizeViewParam(raw) {
  const key = String(raw || '').trim();
  if (!key) return { view: '', workersFocus: '' };
  const lowered = key.toLowerCase();
  const mapped = VIEW_ALIAS_MAP[lowered] || VIEW_ALIAS_MAP[key] || '';
  if (!mapped) return { view: '', workersFocus: '' };
  return { view: mapped, workersFocus: lowered === 'rules' ? 'rules' : '' };
}

export function serializeViewParam(view, workersFocus) {
  if (view === 'workers' && workersFocus === 'rules') return 'rules';
  return URL_VIEW_MAP[view] || view || 'dashboard';
}

export function openSuperAgent(opts = {}) {
  if (opts.sessionId) S.agentSessionId = String(opts.sessionId);
  if (opts.prompt) S.agentDraftPrompt = String(opts.prompt);
  S.agentDrawerOpen = opts.open !== false;
}

export function buildPageContext() {
  const viewParam = serializeViewParam(S.view, S.workersFocus);
  const ctx = { view: viewParam };
  if (S.projId) ctx.projectId = S.projId;
  if (S.pbcId && !['home', 'workers', 'notify', 'tech', 'config', 'deliveryMetrics', 'backlogAudit', 'blueprint', 'ops'].includes(S.view)) {
    ctx.unitId = S.pbcId;
  } else if (S.pbcId && ['projects', 'brd', 'orch'].includes(S.view)) {
    ctx.unitId = S.pbcId;
  }
  if (S.view === 'item' && S.itemId) ctx.itemId = S.itemId;
  if (S.view === 'plan' && S.planTab !== 'history' && S.editArt) {
    ctx.artifact = S.editArt;
  } else if (S.view === 'brd') {
    ctx.artifact = 'brd';
  }
  if (typeof window !== 'undefined' && window.location) {
    ctx.url = window.location.pathname + window.location.search;
  }
  return ctx;
}

export function buildConversationURL(overrides = {}) {
  const query = new URLSearchParams();
  query.set('view', overrides.view || 'chat');
  const project = overrides.project !== undefined ? overrides.project : S.projId;
  const unit = overrides.unit !== undefined ? overrides.unit : S.pbcId;
  const item = overrides.item !== undefined ? overrides.item : (S.view === 'item' ? S.itemId : '');
  const session = overrides.session !== undefined ? overrides.session : S.agentSessionId;
  // agentId 指定「正在和谁说话」（Gitee #IL2RJ3）：只对无项目绑定的会话生效。
  if (overrides.agentId && !project) query.set('agentId', String(overrides.agentId));
  if (project) query.set('project', String(project));
  if (unit) query.set('unit', String(unit));
  if (item) query.set('item', String(item));
  if (session) query.set('session', String(session));
  return '/conversation?' + query.toString();
}

function parseNavHref(href) {
  if (!href || typeof href !== 'string') return {};
  try {
    const base = typeof window !== 'undefined' ? window.location.origin : 'http://localhost';
    const parsed = new URL(href, base);
    const sp = parsed.searchParams;
    return {
      view: sp.get('view') || '',
      workspaceId: sp.get('workspace') || '',
      projectId: sp.get('project') || sp.get('itemProject') || '',
      unitId: sp.get('unit') || sp.get('itemUnit') || sp.get('pbc') || '',
      itemId: sp.get('item') || '',
      artifact: sp.get('artifact') || '',
      sessionId: sp.get('session') || '',
    };
  } catch {
    return {};
  }
}

export function navigateWorkbench(rawTarget, options = {}) {
  if (!rawTarget || typeof rawTarget !== 'object') return false;
  const fromHref = parseNavHref(rawTarget.href);
  const workspaceId = String(rawTarget.workspaceId || rawTarget.workspace || fromHref.workspaceId || '').trim();
  const projectId = String(rawTarget.projectId || rawTarget.project || fromHref.projectId || '').trim();
  let unitId = String(rawTarget.unitId || rawTarget.unit || rawTarget.pbc || fromHref.unitId || '').trim();
  const itemId = String(rawTarget.itemId || rawTarget.item || fromHref.itemId || '').trim();
  const artifact = String(rawTarget.artifact || fromHref.artifact || '').trim().toLowerCase();
  const rawView = String(rawTarget.view || fromHref.view || '').trim();
  const sessionId = String(rawTarget.sessionId || rawTarget.session || fromHref.sessionId || '').trim();

  if (sessionId) S.agentSessionId = sessionId;

  // 1. 解析工作空间与项目
  if (workspaceId) {
    S.wsId = workspaceId;
  }
  if (projectId) {
    const proj = S.projects.find((p) => p.id === projectId);
    if (proj) {
      S.projId = proj.id;
      if (!workspaceId) S.wsId = proj.ws || '';
    } else if (!S.projects.length) {
      S.projId = projectId;
    }
  }

  // 2. 若仅给了 itemId，尝试从 inbox 反查所属单元
  if (!unitId && itemId) {
    const found = (S.inbox || []).find((it) => it.id === itemId && (!S.projId || unitById(it.pbc)?.proj === S.projId))
      || (S.inbox || []).find((it) => it.id === itemId);
    if (found?.pbc) unitId = found.pbc;
  }

  // 3. 解析交付单元并反向对齐项目
  if (unitId) {
    const u = S.units.find((x) => x.id === unitId);
    if (u) {
      S.pbcId = u.id;
      if (u.proj) {
        S.projId = u.proj;
        const proj = S.projects.find((p) => p.id === u.proj);
        if (proj) S.wsId = proj.ws || '';
      }
      if (u.head) S.selCommit = u.head;
    } else if (!S.units.length) {
      S.pbcId = unitId;
    }
  } else if (projectId) {
    const mine = unitsOfProject(S.projId);
    if (!mine.some((u) => u.id === S.pbcId)) {
      S.pbcId = mine.length ? mine[0].id : '';
    }
  }

  // 4. 工作项与制品定位
  if (itemId) S.itemId = itemId;
  if (artifact && VALID_ARTIFACTS.has(artifact)) {
    S.editArt = artifact;
    S.planTab = 'edit';
  }

  // 5. 视图切换（含别名与智能默认）
  // 携带 itemId 且视图为空或泛指 build/unit/backlog/item 时，统一落到工作项详情页（#IL275V），
  // 避免未显式切到非工作项视图（如 verify/orch/brd）时误停在构建或单元页。
  const normalized = normalizeViewParam(rawView);
  const loweredRawView = rawView.toLowerCase();
  let targetView = normalized.view;
  if (itemId && (!loweredRawView || ['item', 'build', 'unit', 'backlog'].includes(loweredRawView))) {
    targetView = 'item';
  } else if (!targetView) {
    if (itemId) targetView = 'item';
    else if (artifact === 'brd') targetView = 'brd';
    else if (artifact && VALID_ARTIFACTS.has(artifact)) targetView = 'plan';
    else if (unitId) targetView = 'plan';
    else if (projectId) targetView = 'projects';
  }

  if (targetView) {
    S.workersFocus = normalized.workersFocus;
    S.view = targetView;
  }

  if (normalized.workersFocus === 'rules' && typeof document !== 'undefined') {
    setTimeout(() => {
      document.querySelector('[data-rules-card]')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }, 120);
  }

  if (!options.skipRefresh) {
    refresh();
  }
  return true;
}
