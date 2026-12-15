// Agent 工厂「当前任务」与「和这位说话」的纯函数（Gitee #IL2RJ3）。
//
// 为什么单独成模块：这两件事都要能被 Node 单测直接验证口径（判不了就是判不了、
// 会话归属不许被页面猜），放在 .vue 里就只能靠浏览器断言，而浏览器断言跑不进
// `npm --prefix web test`。模块只做派生，不持有状态，也不发请求。

// UNKNOWN_TEXT 是「判不了」的统一措辞：页面各处都按它显示，不各写一套近义词。
export const UNKNOWN_TEXT = '判不了';

const str = (v) => String(v ?? '').trim();

// workerCurrentTask 把 /api/workers/activity 单条 item 的 currentTask 归一成卡片上的三段。
//
// 判据只有一条：**服务端给了可核对的单元/工作项/阶段之一才算看到任务**。给了 unknown，
// 或者一个字段都没有，都显示「判不了」——不能把「没这个字段」当成「没有任务」，
// 那是两种截然不同的结论（前者是读不到，后者是确实空闲）。
//
// 单元/工作项/阶段分开判：某一格读不到就那一格写「判不了」，不拿别的格子顶上，
// 也不因为格子多就整行不显示。items 也可能来自只回 activeTasks 的旧后端：那时没有
// currentTask 字段，三段一起判不了。
export function workerCurrentTask(item) {
  const raw = item && typeof item === 'object' ? item.currentTask : null;
  const missing = '服务端未提供当前任务字段';
  if (!raw || typeof raw !== 'object') {
    return { known: false, running: false, reason: missing, fields: emptyFields() };
  }
  const unit = str(raw.unit);
  const unitName = str(raw.unitName);
  const storyId = str(raw.storyId);
  const stage = str(raw.stage);
  if (raw.unknown || (!unit && !storyId && !stage)) {
    return {
      known: false,
      running: false,
      reason: str(raw.reason) || '账本里读不到这一位的执行记录',
      fields: emptyFields(),
    };
  }
  return {
    known: true,
    running: !!raw.running,
    reason: str(raw.reason),
    fields: {
      // 单元名读不到时只显示单元 ID：名字缺失是判不了，但「在哪个单元」本身有据。
      unit: unitName || unit || UNKNOWN_TEXT,
      story: storyId || UNKNOWN_TEXT,
      stage: stage || UNKNOWN_TEXT,
    },
    text: [unitName || unit, storyId, stage].filter(Boolean).join(' · '),
  };
}

function emptyFields() {
  return { unit: UNKNOWN_TEXT, story: UNKNOWN_TEXT, stage: UNKNOWN_TEXT };
}

// currentTaskFields 给模板用：无论读没读到，三段都是可直接渲染的字符串。
export function currentTaskFields(task) {
  const t = task && typeof task === 'object' ? task : null;
  return (t && t.fields) || emptyFields();
}

// DELIVERY_STAGES 与交付 Agent 的五阶段顺序一致（AgentView 与工厂页共用同一口径）。
export const DELIVERY_STAGES = Object.freeze(['方案', '原型', '构建', '验证', '发布']);

// productAgentCurrentTask 给出「交付的 Agent」卡片上的当前任务三段。
//
// 交付 Agent 没有平台员工那样的执行流水：/api/workers/activity 只覆盖 6 名平台员工，
// 所以它的「工作项」一格本就没有可比对的证据，如实写判不了；能核对的是「挂在哪个交付单元」
// 与「走到五阶段里的哪一步」。两样都没有时整行判不了，不拿 Agent 的自述任务冒充工作项。
export function productAgentCurrentTask(agent, unit) {
  const a = agent && typeof agent === 'object' ? agent : null;
  const u = unit && typeof unit === 'object' ? unit : null;
  const stages = Array.isArray(a?.st) ? a.st : [];
  let stage = '';
  const doing = stages.findIndex((s) => s === 'doing');
  if (doing >= 0 && doing < DELIVERY_STAGES.length) {
    stage = DELIVERY_STAGES[doing];
  } else if (stages.length && stages.every((s) => s === 'done')) {
    stage = '已交付';
  } else if (stages.length && stages[0] === 'done') {
    // 没有 doing 且未全完成：停在最后一个 done 的后一步，说「进行到哪」而不是编一个当前步。
    let lastDone = -1;
    stages.forEach((s, i) => { if (s === 'done') lastDone = i; });
    stage = lastDone >= 0 && lastDone + 1 < DELIVERY_STAGES.length
      ? DELIVERY_STAGES[lastDone] + '已完成'
      : '';
  }
  if (!u && !stage) {
    return {
      known: false,
      reason: a ? '这个 Agent 还没挂到交付单元，也没有阶段投影' : '没有这个 Agent 的定义',
      fields: emptyFields(),
    };
  }
  return {
    known: true,
    reason: a ? '' : '没有这个 Agent 的定义',
    fields: {
      unit: str(u?.name) || str(u?.id) || UNKNOWN_TEXT,
      story: UNKNOWN_TEXT,
      stage: stage || UNKNOWN_TEXT,
    },
    text: [str(u?.name) || str(u?.id), stage].filter(Boolean).join(' · '),
  };
}

// AGENT_SESSION_LABEL 是把「会话归属」说成人话的唯一口径：superagent 保留既有称呼，
// 其余按账本名称，读不到名字时退回 ID（而不是编一个名字）。
export function agentSessionLabel(agentId, agentName = '') {
  const id = str(agentId);
  if (!id) return '未知 Agent';
  if (id === 'superagent') return 'SuperAgent';
  return str(agentName) || id;
}

// agentConversationHref 造「和这位 Agent 开一段对话」的直达链接。
//
// 会话必须显式带上 agentId：不带时服务端按 SuperAgent 落账，页面就会显示成正在和
// SuperAgent 说话——那正是这次要修掉的事。这里不写 project：具体 Agent 的会话只开
// 无项目绑定的形态（项目协调会话由 SuperAgent 独占，见 bff 的取舍说明）。
export function agentConversationHref(agentId, extra = {}) {
  const id = str(agentId);
  const query = new URLSearchParams({ view: 'chat' });
  if (id) query.set('agentId', id);
  const existing = str(extra.session);
  if (existing) query.set('session', existing);
  return '/conversation?' + query.toString();
}

// sessionBelongsToAgent 判一段已打开的会话是不是在跟指定 Agent 说话。
// 用于页头显示归属时兜底：服务端回执的 agentId 才作数，页面不按标题猜。
export function sessionBelongsToAgent(session, agentId) {
  const want = str(agentId);
  const got = str(session && session.agentId);
  if (!want) return false;
  return got === want;
}

// canStartAgentConversation 判「这一位现在能不能发起对话」。
// 未被服务端登记（无 id）的一律不给入口；平台员工停用后也不给——发出去只会 409，
// 让入口一开始就说清比事后报错好。
export function canStartAgentConversation(agent) {
  if (!agent || !str(agent.id)) return false;
  if (agent.worker && agent.worker.enabled === false) return false;
  return true;
}