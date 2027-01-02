// 纯派生：只从 /api/state 的投影算，不产生新真相。
// 这些函数和 internal/domain 里的同名判断是一一对应的——
// 前端算它们只是为了显示（哪个制品过期、下一个版本号是多少），
// 判定本身（能不能打 tag）永远以服务端 gates 为准。

export const ART_ORDER = ['prd', 'proto', 'ad', 'at', 'backlog', 'code'];
export const ART = {
  prd: { n: 'PRD', icon: 'doc' },
  proto: { n: '原型', icon: 'layout' },
  ad: { n: 'AD', icon: 'layers' },
  at: { n: 'AT', icon: 'check' },
  backlog: { n: 'Backlog', icon: 'list' },
  code: { n: '代码', icon: 'cpu' },
};
export const PLAN_ARTS = ['prd', 'ad', 'at'];

export function latest(versions, t) {
  const a = (versions && versions[t]) || [];
  return a.length ? a[a.length - 1] : null;
}

export function findVer(versions, t, v) {
  return ((versions && versions[t]) || []).find((x) => x.v === v) || null;
}

// 等人工闸的当前 Story 带有完整机器步骤。历史状态或缺少步骤时不推断。
// 第 5/7 步「AI 代码评审」为 done / blocked / skipped / doing 时仍属于已达待打 tag 闸门（前提是后续第 6/7 步构建产物也已完成）。
export function isWaitingForTag(item, status = item?.status) {
  if (item?.kind !== 'Story' || item.run !== 'waiting' || status?.readOnly || item.tag) return false;
  const steps = item.steps || [];
  const gate = steps[item.step];
  return item.step === steps.length - 1 && gate?.k === 'tag' && gate.human === true && gate.st === 'todo'
    && steps.slice(0, item.step).every(step => (step.k === 'review' ? step.st !== 'todo' : step.st === 'done'));
}

function isSourceTestPath(p) {
  return p.endsWith('_test.go') || p.endsWith('Test.java') || p.endsWith('.test.ts') || p.endsWith('.spec.ts');
}

// 质量报告的来源要同时对得上当前提交及其测试事实。
export function pbcTestSource(head, test, versions, material, commits = []) {
  if (!head?.no || test?.commit !== head.no || !(test.total > 0)) {
    return '当前提交暂无测试证据';
  }
  const codeVersion = head.tree?.code;
  const matches = (versions?.code || []).filter((version) => version.v === codeVersion && version.st === 'accepted');
  const code = matches.length === 1 ? matches[0] : null;
  const generated = ['生成', '重算'].includes(code?.source);
  if (test.scope === 'scaffold') return generated ? '通用示例测试（脚手架检查）' : '脚手架检查';
  if (code?.source === '手动编辑') {
    const tests = Object.entries(code.files || {}).filter(([path]) => isSourceTestPath(path));
    let sharesExample = false;
    for (const commit of commits) {
      if (commit.by !== 'seed') continue;
      const samples = versions.code.filter((version) => version.v === commit.tree?.code);
      if (samples.length !== 1 || samples[0].source !== '生成') continue;
      const files = samples[0].files || {};
      const shared = tests.filter(([path, content]) => files[path] === content).length;
      const sampleCount = Object.keys(files).filter((path) => isSourceTestPath(path)).length;
      if (shared > 0 && shared === tests.length && shared === sampleCount) return '通用示例测试';
      sharesExample ||= shared > 0;
    }
    // 保留了样例又加了其他文件时，旧测试事实无法证明执行了哪一组。
    // 例如 Go 可能按平台排除新文件。没有证据就保留未知来源。
    return sharesExample ? '测试来源判不了' : '当前提交的业务测试';
  }
  if (code?.source === '规格生成') return '规格业务测试';
  if (test.sandbox === 'jdk21-maven-offline' && (code?.files?.['backend/pom.xml'] || code?.files?.['pom.xml'])) {
    return 'Java Spring Boot 3 (JUnit 5) + Vue 3 离线测试';
  }
  if (material && generated) return '材料入库业务测试';
  if (head.by === 'seed' && code?.source === '生成') return '通用示例测试';
  return '测试来源判不了';
}

export function drafts(versions) {
  const out = [];
  for (const t of ART_ORDER) {
    const l = latest(versions, t);
    if (l && l.st === 'draft') out.push({ t, v: l });
  }
  return out;
}

export function staleList(versions) {
  const out = [];
  for (const t of ART_ORDER) {
    const l = latest(versions, t);
    if (!l) continue;
    const bad = (l.df || []).filter((d) => {
      const up = latest(versions, d.t);
      return up && up.v !== d.v;
    });
    if (bad.length) out.push({ t, v: l, on: bad });
  }
  return out;
}

// 下一个制品版本号：1.0.2 → 1.0.3。和 domain.NextVersion 同规则。
export function nextVersion(cur) {
  if (!cur) return '1.0.1';
  const p = String(cur).split('.');
  if (p.length !== 3) return '1.0.1';
  return p[0] + '.' + p[1] + '.' + (Number(p[2]) + 1);
}

export function nextCommitNo(commits) {
  if (!commits || !commits.length) return '1.0.1';
  return nextVersion(commits[0].no);
}

export function nextTag(commits) {
  const tags = (commits || []).filter((c) => c.tag).map((c) => c.tag);
  if (!tags.length) return 'v1.0.0';
  const n = Math.max(...tags.map((t) => Number(String(t).replace(/^v/, '').split('.')[2]) || 0));
  return 'v1.0.' + (n + 1);
}

export function kindText(k) {
  return k === 'agent' ? 'Agent' : k === 'hybrid' ? 'PBC + Agent' : 'PBC';
}
export function kindCls(k) {
  return k === 'agent' ? 't-purple' : k === 'hybrid' ? 't-accent' : 't-info';
}

// 七步链路的执行者名：与 wf 的 workerFor 一致。
export const WORKER_NAME = {
  'x-fe': 'X-全栈工程师',
  'x-qa': 'X-测试工程师',
  'x-ui': 'X-原型工程师',
  'x-architect': 'X-系统架构师',
  'x-reviewer': 'X-代码评审官',
  'x-ops': 'X-运维工程师',
  'x-ba': 'X-业务分析工程师',
  // v3.1 起，质检与催缴是「交付的产物」，不是平台员工。
  // 老账本里的 id 仍可能出现在历史事实里，显示名跟着改，避免两种口径。
  'qa-agent': '质检 Agent',
  'dun-agent': '催缴话术 Agent',
  'x-qc': '质检 Agent',
  'x-dun': '催缴话术 Agent',
};

// ---------- Agent 编排（v2.6） ----------

// 七种节点的展示信息，与原型 AG_T 一致。
export const NODE_TYPE = {
  start: { n: '开始', col: 'var(--tx-9)', ic: 'play' },
  tool: { n: '工具', col: 'var(--info)', ic: 'box' },
  kb: { n: '知识库', col: 'var(--ok)', ic: 'doc' },
  llm: { n: '模型', col: 'var(--purple)', ic: 'cpu' },
  branch: { n: '分支', col: 'var(--warn)', ic: 'git' },
  hitl: { n: '人工', col: 'var(--err)', ic: 'users' },
  end: { n: '结束', col: 'var(--tx-7)', ic: 'check' },
};

export function nodeType(t) {
  return NODE_TYPE[t] || NODE_TYPE.tool;
}

// 画布坐标：与原型 agX / agY 同规则。
export function agX(n) {
  return 12 + n.c * 112;
}
export function agY(n) {
  return 14 + n.r * 98;
}

// 节点耗时：原型里 ms>1000 显示秒。
export function msText(ms) {
  if (!ms) return '—';
  return ms >= 1000 ? (ms / 1000).toFixed(1) + 's' : ms + 'ms';
}
export function tokText(tok) {
  if (!tok) return '—';
  return tok >= 1000 ? (tok / 1000).toFixed(1) + 'k' : String(tok);
}

// toolWiring 从节点配置里反查每个白名单工具用在哪。
// 白名单给了但流程里没接线，是一个有用的信号：要么流程漏了一步，要么权限该收回去。
export function toolWiring(agent) {
  const tools = (agent && agent.tools) || [];
  const nodes = (agent && agent.flow && agent.flow.nodes) || [];
  return tools.map((t) => {
    const used = nodes
      .filter((n) => {
        const c = n.cfg || {};
        if (c.tool === t) return true;
        if (Array.isArray(c.tools) && c.tools.indexOf(t) >= 0) return true;
        if (typeof c.pre === 'string' && c.pre.indexOf(t) >= 0) return true;
        return false;
      })
      .map((n) => n.n);
    return { tool: t, nodes: used, wired: used.length > 0 };
  });
}

// toolsOutside 是编排在用、白名单里却没有的工具。
//
// 只认结构化的 tool / tools：`pre` 是给人看的一句话，从里面猜工具名会把
// 「不要调用 shell.exec」也当成在用 shell.exec。后端 domain.Flow.ToolsOutside
// 用的是同一条规则——两边对不上，闸红了页面却说没越界。
export function toolsOutside(agent) {
  const allow = (agent && agent.tools) || [];
  const nodes = (agent && agent.flow && agent.flow.nodes) || [];
  const out = [];
  const index = {};
  nodes.forEach((n) => {
    const c = n.cfg || {};
    const names = [];
    if (typeof c.tool === 'string' && c.tool) names.push(c.tool);
    if (Array.isArray(c.tools)) c.tools.forEach((x) => typeof x === 'string' && x && names.push(x));
    names.forEach((t) => {
      if (allow.indexOf(t) >= 0) return;
      if (index[t] === undefined) {
        index[t] = out.length;
        out.push({ tool: t, nodes: [] });
      }
      out[index[t]].nodes.push(n.n || n.id);
    });
  });
  return out;
}

// 编排整体统计：一轮多久、花多少 token。
export function flowStats(flow) {
  const nodes = (flow && flow.nodes) || [];
  return {
    nodes: nodes.length,
    edges: (flow && flow.edges ? flow.edges.length : 0),
    ms: nodes.reduce((a, n) => a + (n.ms || 0), 0),
    tok: nodes.reduce((a, n) => a + (n.tok || 0), 0),
    llm: nodes.filter((n) => n.t === 'llm').length,
  };
}

// 知识库问题单里待修的条数。
export function kbIssueTotal(kb) {
  if (!kb || !kb.issues) return 0;
  return kb.issues.reduce((a, x) => a + (x.c || 0), 0);
}

export function scoreColor(s) {
  return s >= 0.9 ? 'var(--ok)' : s >= 0.7 ? 'var(--warn)' : 'var(--err)';
}
export function scoreBg(s) {
  return s >= 0.9 ? 'var(--bg-ok-soft)' : s >= 0.7 ? 'var(--bg-warn-soft2)' : 'var(--bg-err-soft)';
}

export function evPct(x) {
  return (x * 100).toFixed(1) + '%';
}
export function evRate(run) {
  return run && run.total ? run.pass / run.total : 0;
}
export function evCur(a) {
  return a && a.runs && a.runs.length ? a.runs[0] : null;
}
export function evBase(a) {
  if (!a || !a.runs || !a.runs.length) return null;
  return a.runs.find((r) => r.base) || a.runs[1] || a.runs[0];
}

// 拆分数据范围输入：兼容换行、中英文逗号、顿号及中英文分号（#IL29HO）。
export function splitAdmitDataTokens(raw) {
  return String(raw || '')
    .split(/[\n,，、;；]/)
    .map((s) => s.trim())
    .filter(Boolean);
}

// 从协作记录 notes 中检测重澄清后旧 plan.md 是否已过期（#IL29HO）。
// 当最近一次 ai_specify 之后的最新 clarify_answer 晚于最新 ai_plan 时返回 true。
export function isAIPlanStaleFromNotes(notes = []) {
  if (!Array.isArray(notes) || !notes.length) return false;
  let specIdx = -1;
  for (let i = 0; i < notes.length; i += 1) {
    const n = notes[i];
    if ((n?.kind === 'ai' || n?.kind === 'system') && n?.action === 'ai_specify' && String(n?.text || '').trim()) {
      specIdx = i;
    }
  }
  const start = specIdx >= 0 ? specIdx + 1 : 0;
  let lastClarify = null;
  let lastPlan = null;
  for (let i = start; i < notes.length; i += 1) {
    const n = notes[i];
    if (!n) continue;
    if (n.kind === 'user' && n.action === 'clarify_answer') {
      lastClarify = { idx: i, seq: Number(n.seq) || 0, at: String(n.at || '').trim() };
    } else if ((n.kind === 'ai' || n.kind === 'system') && n.action === 'ai_plan' && String(n.text || '').trim()) {
      lastPlan = { idx: i, seq: Number(n.seq) || 0, at: String(n.at || '').trim() };
    }
  }
  if (!lastPlan || !lastClarify) return false;
  if (lastClarify.seq > 0 && lastPlan.seq > 0) {
    return lastClarify.seq > lastPlan.seq;
  }
  if (lastClarify.at && lastPlan.at && lastClarify.at !== lastPlan.at) {
    return lastClarify.at > lastPlan.at;
  }
  return lastClarify.idx > lastPlan.idx;
}

// 计算工作项详情页默认落点阶段（Gitee #IL2RJC 统一五步：prepare / clarify / plan / build / verify）：
// 1. 先判活跃阻塞 / 进行中态（整改/评审运行与阻塞、执行中、待澄清、待准入、待方案确认/过期、受阻/失败）；
// 2. 再判 waitingForTag / verified / tag / tagged / published -> verify，避免 latestAIReview 存在时锁死在 build；
// 3. 未启动态按已有文档顺延。
//
// 返回值只可能是五步的键；历史账本里的 implement / review / admit 仍由页面经
// 后端 ItemStageOfNoteAction 归一，这里不再产出第二套键名。
export function computeDefaultStep({
  item = null,
  pendingDecisionKind = '',
  needsInputs = false,
  guidancePendingAdmit = false,
  reworkRunning = false,
  reviewStepDoing = false,
  reviewNeedsRework = false,
  reviewBlockedBeforeBuild = false,
  waitingForTag = false,
  latestAISpec = false,
  latestAIPlan = false,
  aiPlanStale = false,
} = {}) {
  const run = item?.run || '';
  const tagged = Boolean(item?.tag || run === 'tagged' || run === 'published');

  if (
    reworkRunning
    || reviewStepDoing
    || reviewNeedsRework
    || reviewBlockedBeforeBuild
    || ['review_rework', 'rework_pending', 'review_recheck', 'rework_running', 'review_running'].includes(pendingDecisionKind)
    || run === 'running'
  ) {
    return 'build';
  }
  if (pendingDecisionKind === 'ai_clarify' || pendingDecisionKind === 'clarification') {
    return 'clarify';
  }
  if (!tagged && !waitingForTag && (needsInputs || guidancePendingAdmit || pendingDecisionKind === 'admit')) {
    return 'prepare';
  }
  if (
    ['ai_plan_ready', 'ai_plan_stale', 'plan_review', 'plan_revise'].includes(pendingDecisionKind)
    || (!tagged && !waitingForTag && aiPlanStale)
  ) {
    return 'plan';
  }
  if (['blocked', 'failed'].includes(run) || pendingDecisionKind === 'intervene') {
    return 'build';
  }
  if (waitingForTag || run === 'verified' || tagged) {
    return 'verify';
  }
  if (latestAIPlan) return 'plan';
  if (latestAISpec) return 'prepare';
  return 'prepare';
}

// Prepare（STEP 1）准入 5 项核查表派生：优先尊重服务端 guidance.admitChecks 真实 verdict（含 unknown 判不了），绝不伪造绿勾（#IL29HO）。
export function deriveAdmitChecklist({
  admitChecks = [],
  missingKeys = [],
  displayRejectLines = [],
  inputs = {},
  admitted = false,
  waivers = [],
  subTasksCount = 0,
  backlogDoc = null,
} = {}) {
  const checkMap = new Map();
  for (const c of admitChecks || []) {
    if (c?.k) checkMap.set(c.k, c);
  }
  const missingSet = new Set(missingKeys || []);
  const reasonsText = (displayRejectLines || []).join('\n');
  const scopeWaived = (waivers || []).some((w) => String(w).includes('范围边界'));
  const ctxWaived = (waivers || []).some((w) => String(w).includes('上下文齐备'));

  const targetChk = checkMap.get('target');
  const dataChk = checkMap.get('data');
  const ownerChk = checkMap.get('owner');
  const scopeChk = checkMap.get('scope');
  const ctxChk = checkMap.get('context');

  const targetFail = targetChk ? targetChk.st === 'fail' : (missingSet.has('target') || reasonsText.includes('目标可断言'));
  const dataFail = dataChk ? dataChk.st === 'fail' : (missingSet.has('data') || reasonsText.includes('数据与权限'));
  const ownerFail = ownerChk ? ownerChk.st === 'fail' : (missingSet.has('owner') || reasonsText.includes('责任人'));

  const dataPreview = inputs?.data?.length
    ? inputs.data.slice(0, 3).join(', ') + (inputs.data.length > 3 ? ` 等 ${inputs.data.length} 项` : '')
    : '';

  // 数据与权限：后端未接授权账本时返回 st='unknown'，如实呈现待核验态（unknown），不伪造绿勾。
  let dataState = 'pending';
  let dataDetail = '待核查';
  let dataTitle = '';
  if (dataFail) {
    dataState = 'fail';
    dataDetail = dataChk?.missing || '缺少声明的库表/字段';
    dataTitle = dataChk?.d || dataDetail;
  } else if (dataChk?.st === 'unknown') {
    dataState = 'unknown';
    dataDetail = dataPreview ? `${dataPreview} · 权限判不了` : '权限待核验（判不了）';
    dataTitle = dataChk.d || dataDetail;
  } else if (dataChk?.st === 'pass') {
    dataState = 'pass';
    dataDetail = dataPreview || dataChk.d || '已放行';
    dataTitle = dataChk.d || dataDetail;
  } else if (inputs?.data?.length || admitted) {
    dataState = 'unknown';
    dataDetail = dataPreview ? `${dataPreview} · 权限判不了` : '已放行（权限待核验）';
    dataTitle = dataDetail;
  }

  let scopeState = 'unknown';
  let scopeDetail = '判不了';
  if (scopeWaived || scopeChk?.st === 'fail') {
    scopeState = 'warn';
    scopeDetail = '未拆任务（waiver）';
  } else if (scopeChk?.st === 'pass' || subTasksCount > 0) {
    scopeState = 'pass';
    scopeDetail = subTasksCount > 0 ? `已拆 ${subTasksCount} 条子任务` : (scopeChk?.d || '软项已通过');
  } else if (admitted) {
    scopeState = 'pass';
    scopeDetail = '软项已通过';
  }

  let ctxState = 'unknown';
  let ctxDetail = '待建 Backlog';
  if (ctxWaived || ctxChk?.st === 'fail') {
    ctxState = 'warn';
    ctxDetail = '缺少 Backlog（waiver）';
  } else if (ctxChk?.st === 'pass' || backlogDoc?.ready) {
    ctxState = 'pass';
    ctxDetail = backlogDoc?.ready ? `Backlog ${backlogDoc.version}` : (ctxChk?.d || '软项已通过');
  } else if (admitted) {
    ctxState = 'pass';
    ctxDetail = '软项已通过';
  }

  return [
    {
      key: 'target',
      label: '目标可断言',
      hard: true,
      state: targetFail ? 'fail' : (targetChk?.st === 'unknown' ? 'unknown' : ((targetChk?.st === 'pass' || inputs?.accept?.length || admitted) ? 'pass' : 'pending')),
      detail: targetFail
        ? (targetChk?.missing || '缺少可断言验收口径')
        : (inputs?.accept?.length ? `已填 ${inputs.accept.length} 条口径` : (targetChk?.d || (admitted ? '采用单元人工 AT/PRD' : '待核查'))),
      title: targetChk?.d || '',
    },
    {
      key: 'data',
      label: '数据与权限',
      hard: true,
      state: dataState,
      detail: dataDetail,
      title: dataTitle,
    },
    {
      key: 'owner',
      label: '责任人',
      hard: true,
      state: ownerFail ? 'fail' : (ownerChk?.st === 'unknown' ? 'unknown' : ((ownerChk?.st === 'pass' || (inputs?.acceptBy && inputs?.complyBy) || admitted) ? 'pass' : 'pending')),
      detail: ownerFail
        ? (ownerChk?.missing || '需指定验收人与合规背责人')
        : ((inputs?.acceptBy || inputs?.complyBy) ? `${inputs.acceptBy || '—'} / ${inputs.complyBy || '—'}` : (ownerChk?.d || (admitted ? '已指定' : '待核查'))),
      title: ownerChk?.d || '',
    },
    {
      key: 'scope',
      label: '范围边界',
      hard: false,
      state: scopeState,
      detail: scopeDetail,
      title: scopeChk?.d || scopeDetail,
    },
    {
      key: 'context',
      label: '上下文齐备',
      hard: false,
      state: ctxState,
      detail: ctxDetail,
      title: ctxChk?.d || ctxDetail,
    },
  ];
}

// Prepare（STEP 1）准入通过且未锁定时，无论是否已有 spec.md/plan.md，均动态给出唯一清晰的下一步主按钮（#IL29HO）。
//
// Gitee #IL2RJC：准入与 spec 合成 Prepare 一步，所以「没有 spec」的目标仍落在 prepare
// （同一个面板的 spec 半边），而不是另起一格。
export function deriveStep0NextAction({
  aiSpecLocked = false,
  needsInputs = false,
  guidancePendingAdmit = false,
  admitted = false,
  pendingDecisionKind = '',
  hasSpec = false,
  hasPlan = false,
  aiPlanStale = false,
} = {}) {
  if (aiSpecLocked || needsInputs || guidancePendingAdmit || !admitted) return null;
  if (pendingDecisionKind === 'ai_clarify' || pendingDecisionKind === 'clarification') {
    return {
      tone: 'warn',
      targetStep: 'clarify',
      label: '前往 STEP 2 回答澄清 →',
      message: '准入预检已通过，当前有待拍板的业务澄清问题，请前往 STEP 2 完成澄清。',
    };
  }
  if (!hasSpec) {
    return {
      tone: 'ok',
      targetStep: 'prepare',
      label: '前往 STEP 1 生成 Spec →',
      message: '准入预检已通过，可前往 STEP 1 生成业务规格（spec.md）并梳理澄清问题。',
    };
  }
  if (aiPlanStale || pendingDecisionKind === 'ai_plan_stale') {
    return {
      tone: 'warn',
      targetStep: 'plan',
      label: '前往 STEP 3 重新生成方案 →',
      message: '准入预检已通过，但最新业务澄清已更新，建议前往 STEP 3 重新生成 plan.md。',
    };
  }
  if (!hasPlan) {
    return {
      tone: 'ok',
      targetStep: 'plan',
      label: '前往 STEP 3 生成方案 →',
      message: '准入预检已通过且 spec.md 已就绪，下一步请前往 STEP 3 生成技术方案与任务拆解。',
    };
  }
  return {
    tone: 'ok',
    targetStep: 'plan',
    label: '前往 STEP 3 确认方案并执行 →',
    message: '准入预检与技术方案（plan.md）均已就绪，前往 STEP 3 确认方案即可发起交付执行。',
  };
}

// Prepare ~ Plan 只读锁定态统一的「返回当前活跃阶段」横幅右侧动作（#IL29HO）。
export function deriveReadOnlyReturnAction({
  item = null,
  waitingForTag = false,
  reworkRunning = false,
  reviewStepDoing = false,
  reviewNeedsRework = false,
  reviewBlockedBeforeBuild = false,
  pendingDecisionKind = '',
  hasProject = false,
  hasUnit = false,
} = {}) {
  const run = item?.run || '';
  const tagged = Boolean(item?.tag || run === 'tagged' || run === 'published');

  if (
    reworkRunning
    || reviewNeedsRework
    || reviewBlockedBeforeBuild
    || ['review_rework', 'rework_pending', 'review_recheck', 'rework_running'].includes(pendingDecisionKind)
  ) {
    return { action: 'step4', label: '前往 STEP 4 整改复审 →' };
  }
  if (reviewStepDoing || run === 'running' || pendingDecisionKind === 'review_running') {
    return { action: 'step4', label: '查看 STEP 4 执行进度 →' };
  }
  if (run === 'blocked' || run === 'failed' || pendingDecisionKind === 'intervene') {
    return { action: 'step4', label: '前往 STEP 4 排查处理 →' };
  }
  if (tagged) {
    if (hasProject) return { action: 'orch', label: '前往项目发布编排 →' };
    if (hasUnit) return { action: 'verify', label: '前往验证页 →' };
    return { action: 'step5', label: '查看 STEP 5 交付结果 →' };
  }
  if (waitingForTag || run === 'verified') {
    return { action: 'step5', label: '前往 STEP 5 验收打 tag →' };
  }
  return { action: 'step5', label: '查看 STEP 5 交付闸 →' };
}

// 历史 Redis 账本步骤 1（k="artifacts"）文案兼容映射（#IL2BTA）：
// 保持内部键 k="artifacts" 不变，仅把历史旧标题/旧副标题平滑映射为「生成源码」。
const LEGACY_ARTIFACTS_STEP_NAME = '生成制品';
const ARTIFACTS_STEP_NAME = '生成源码';
const LEGACY_ARTIFACTS_STEP_DESC = 'X 团队按变更类型产出 PRD / 原型 / AD / AT / Backlog';
const ARTIFACTS_STEP_DESC = '按变更更新业务源码与配套工程文档';

export function normalizeDeliveryStep(step) {
  if (!step || typeof step !== 'object') return step;
  if (step.k !== 'artifacts') return step;
  const n = step.n === LEGACY_ARTIFACTS_STEP_NAME ? ARTIFACTS_STEP_NAME : step.n;
  const d = step.d === LEGACY_ARTIFACTS_STEP_DESC ? ARTIFACTS_STEP_DESC : step.d;
  if (n === step.n && d === step.d) return step;
  return { ...step, n, d };
}

export function stepDisplayName(step) {
  if (!step) return '';
  if (typeof step === 'string') {
    return step === LEGACY_ARTIFACTS_STEP_NAME ? ARTIFACTS_STEP_NAME : step;
  }
  return normalizeDeliveryStep(step).n || '';
}

export function stepDisplayDesc(step) {
  if (!step || typeof step !== 'object') return '';
  return normalizeDeliveryStep(step).d || '';
}

// Build（STEP 4）步骤 1~4（非 AI 评审、非构建中）通用运行进度条派生，避免在步骤 1~4 错显「正在执行 AI 代码评审」（#IL29HO）。
export function deriveRunningStepProgress(item, status = null) {
  if (!item || (item.run !== 'running' && item.st !== 'running')) return null;
  const steps = item.steps || [];
  if (!steps.length) {
    return {
      stepIndex: 0,
      stepNumber: 1,
      total: 1,
      key: '',
      name: status?.node || '执行中',
      title: `正在执行：${status?.node || '交付流水线'}…`,
      subtitle: '完成后将自动推进测试、AI 代码评审与构建产物，请稍候…',
    };
  }
  let idx = steps.findIndex((s) => s.st === 'doing');
  if (idx < 0) {
    idx = Math.min(Math.max(Number(item.step) || 0, 0), steps.length - 1);
  }
  const cur = normalizeDeliveryStep(steps[idx] || {});
  // review / build 有专属加载条，不在通用运行进度条中重复展示。
  if (cur.k === 'review') return null;
  const stepNumber = idx + 1;
  const name = cur.n || status?.node || '执行中';
  return {
    stepIndex: idx,
    stepNumber,
    total: steps.length,
    key: cur.k || '',
    name,
    title: `正在执行第 ${stepNumber}/${steps.length} 步「${name}」…`,
    subtitle: cur.d || '流水线正在自动推进，完成后将刷新状态并进入后续测试与 AI 代码评审，请稍候…',
  };
}

// 顶部总控条唯一主决策按钮派生（#IL29HO）：覆盖全生命周期，包含已打 tag、运行中、Plan 就绪等全部状态。
export function derivePrimaryAction({
  hasWorkflow = false,
  item = null,
  pendingDecision = null,
  reworkRunning = false,
  reviewStepDoing = false,
  reviewNeedsRework = false,
  reviewLocked = false,
  waitingForTag = false,
  aiSpecLocked = false,
  aiPlanStale = false,
  hasPlan = false,
  needsInputs = false,
  specCurrent = null,
  specFailed = false,
  repair = null,
  modelConfigured = false,
  canBacklog = false,
  canBuild = false,
  canEditInputs = false,
  canStart = false,
  hasUnit = false,
  hasProject = false,
  aiBusy = false,
  busy = false,
} = {}) {
  if (!hasWorkflow || !item) return null;
  const pd = pendingDecision;
  const run = item.run || '';
  const tagged = Boolean(item.tag || run === 'tagged' || run === 'published');

  if (reworkRunning || pd?.kind === 'rework_running') {
    return { key: 'focus_implement', label: 'AI 研发自动整改中 · 查看 STEP 4', disabled: false };
  }
  if (reviewStepDoing || pd?.kind === 'review_running') {
    return { key: 'focus_implement', label: 'AI 代码评审中 · 查看 STEP 4', disabled: false };
  }
  if (pd?.kind === 'review_rework' && canBacklog) {
    if (modelConfigured && canBuild) {
      return { key: 'ai_rework', label: aiBusy ? '启动 AI 整改中…' : '交回 AI 研发自动整改', disabled: aiBusy || busy };
    }
    return { key: 'review_rework', label: aiBusy ? '交回处理中…' : '交回研发整改', disabled: aiBusy || busy };
  }
  if (pd?.kind === 'rework_pending') {
    if (modelConfigured && canBacklog && canBuild) {
      return { key: 'ai_rework', label: aiBusy ? '启动 AI 整改中…' : '让 AI 研发自动整改并复审', disabled: aiBusy || busy };
    }
    return { key: 'run', label: '整改完成，重新发起', disabled: !canStart || busy };
  }
  if (pd?.kind === 'review_recheck') {
    if (modelConfigured && canBacklog && !reviewLocked) {
      return { key: 'ai_review', label: aiBusy ? 'AI 复审中…' : '立即 AI 代码复审', disabled: aiBusy || busy };
    }
    return { key: 'focus_implement', label: '前往 STEP 4 核对复审', disabled: false };
  }
  if (tagged) {
    if (hasProject) {
      return { key: 'orch', label: '前往项目发布编排 →', disabled: false };
    }
    if (hasUnit) {
      return { key: 'verify', label: '前往验证页 →', disabled: false };
    }
    return { key: 'focus_tag', label: '查看 STEP 5 交付闸 →', disabled: false };
  }
  if (pd?.kind === 'tag' || ((waitingForTag || run === 'verified') && !reviewNeedsRework && hasUnit)) {
    return { key: 'verify', label: '去验证页验收并打 tag', disabled: busy };
  }
  if (run === 'running') {
    return { key: 'focus_implement', label: '执行中 · 查看 STEP 4 进度', disabled: false };
  }
  if (pd?.kind === 'ai_clarify') {
    return { key: 'focus_clarify', label: '去回答澄清问题', disabled: aiBusy };
  }
  if (!aiSpecLocked && (pd?.kind === 'ai_plan_stale' || aiPlanStale)) {
    if (modelConfigured && canBacklog) {
      return { key: 'ai_plan', label: aiBusy ? 'AI 生成中…' : '重新生成 plan.md', disabled: aiBusy || busy };
    }
    return { key: 'focus_plan', label: '前往 STEP 3 查看方案', disabled: false };
  }
  if (!aiSpecLocked && pd?.kind === 'ai_plan_ready' && modelConfigured && canBacklog) {
    return { key: 'ai_plan', label: aiBusy ? 'AI 生成中…' : 'AI 生成方案与任务', disabled: aiBusy || busy };
  }
  if (pd && ['clarification', 'plan_review', 'plan_revise'].includes(pd.kind)) {
    return { key: 'open_spec', label: pd.actions?.[0]?.label || '查看规格交付', disabled: busy };
  }
  if (!specFailed && ['idea', 'blocked', 'failed'].includes(run)) {
    if ((pd?.kind === 'admit' || needsInputs) && canEditInputs && !specCurrent && !repair) {
      return { key: 'focus_admit', label: '补齐准入并执行', disabled: busy };
    }
    if (run === 'idea' && hasPlan) {
      return {
        key: 'run',
        label: '确认方案并发起执行',
        disabled: !canStart || busy,
      };
    }
    return {
      key: 'run',
      label: run === 'idea' ? '发起直通' : '重新发起',
      disabled: !canStart || busy,
    };
  }
  return null;
}

// Verify（STEP 5：验收与打 tag）状态与按钮视觉层级派生（#IL28FD / #IL29HO）：
//   - tagged：与 STEP 4 保持完全一致的主次层级 -> 主按钮「前往项目发布编排 →」，次按钮「前往验证页 →」，辅按钮「回到需求池继续下一条」；
//   - ready：等待验收打 tag -> 「前往验证页验收并打 tag →」为品牌主色 CTA；当 reworkRunning / reviewStepDoing / review_recheck 时拦截打 tag 主按钮，
//     交由门禁提示条展示唯一主按钮「返回 STEP 4 查看/复审 →」；reviewNeedsRework 时主焦点让位给返回 STEP 4 整改；
//   - pending：尚未进入 Verify -> 按工作项实际阻塞阶段分流主按钮（Prepare/Clarify/Plan/Build），且与 reviewBlockedBeforeBuild 门禁条去重，避免双「返回 STEP 4」。
export function deriveStep5Gate({
  item,
  waitingForTag = false,
  reviewNeedsRework = false,
  reviewBlockedBeforeBuild = false,
  reworkRunning = false,
  reviewStepDoing = false,
  pendingDecisionKind = '',
  needsInputs = false,
  guidancePendingAdmit = false,
  hasSpec = false,
  hasPlan = false,
  aiPlanStale = false,
  hasUnit = false,
  hasProject = false,
} = {}) {
  const run = item?.run || '';
  const tagged = Boolean(item?.tag || run === 'tagged' || run === 'published');
  const ready = !tagged && Boolean(waitingForTag || run === 'verified');
  const phase = tagged ? 'tagged' : (ready ? 'ready' : 'pending');

  if (phase === 'tagged') {
    return {
      phase,
      gateBlock: null,
      tagIntercepted: false,
      showOrch: Boolean(hasProject),
      orchLabel: hasProject ? '前往项目发布编排 →' : '',
      orchTone: hasProject ? 'primary' : 'none',
      verifyLabel: '前往验证页 →',
      verifyTone: hasUnit ? (hasProject ? 'secondary' : 'primary') : 'none',
      showProjects: true,
      projectsLabel: '回到需求池继续下一条',
      projectsTone: 'aux',
      showBackToImplement: false,
      backTargetStep: '',
      backToImplementLabel: '',
      backToImplementTone: 'none',
    };
  }

  let gateBlock = null;
  if (reworkRunning) {
    gateBlock = {
      kind: 'rework_running',
      tone: 'info',
      interceptTag: true,
      message: 'AI 研发正在自动整改、重跑测试并复审，评审通过前暂不放行打 tag。',
      backStep: 'build',
      backLabel: '返回 STEP 4 查看整改进度 →',
    };
  } else if (reviewStepDoing) {
    gateBlock = {
      kind: 'review_running',
      tone: 'info',
      interceptTag: true,
      message: 'AI 代码评审正在执行中，评审结论产出前暂不放行打 tag。',
      backStep: 'build',
      backLabel: '返回 STEP 4 查看评审进度 →',
    };
  } else if (reviewBlockedBeforeBuild) {
    gateBlock = {
      kind: 'review_blocked',
      tone: 'err',
      interceptTag: true,
      message: 'AI 代码评审未通过，已拦截构建，请先返回 STEP 4 让 AI 研发自动整改并复审通过，待构建产物完成后再打 tag。',
      backStep: 'build',
      backLabel: '返回 STEP 4 整改复审 →',
    };
  } else if (reviewNeedsRework) {
    gateBlock = {
      kind: 'review_rework',
      tone: 'err',
      interceptTag: false,
      message: '当前 AI 代码评审结论为「需修改」，请先返回 STEP 4 交回研发整改并复审通过后再打 tag。',
      backStep: 'build',
      backLabel: '返回 STEP 4 整改复审 →',
    };
  } else if (pendingDecisionKind === 'review_recheck') {
    gateBlock = {
      kind: 'review_recheck',
      tone: 'warn',
      interceptTag: true,
      message: '新一轮整改交付已完成，上一轮评审报告已过期，请先返回 STEP 4 执行 AI 代码复审后再打 tag。',
      backStep: 'build',
      backLabel: '返回 STEP 4 执行复审 →',
    };
  }

  if (phase === 'ready') {
    if (reworkRunning || reviewStepDoing) {
      return {
        phase,
        gateBlock,
        tagIntercepted: true,
        showOrch: false,
        orchLabel: '',
        orchTone: 'none',
        verifyLabel: '',
        verifyTone: 'none',
        showProjects: false,
        projectsLabel: '',
        projectsTone: 'none',
        showBackToImplement: false,
        backTargetStep: '',
        backToImplementLabel: '',
        backToImplementTone: 'none',
      };
    }
    if (pendingDecisionKind === 'review_recheck') {
      return {
        phase,
        gateBlock,
        tagIntercepted: true,
        showOrch: false,
        orchLabel: '',
        orchTone: 'none',
        verifyLabel: '跳过复审，前往验证页',
        verifyTone: hasUnit ? 'aux' : 'none',
        showProjects: false,
        projectsLabel: '',
        projectsTone: 'none',
        showBackToImplement: false,
        backTargetStep: '',
        backToImplementLabel: '',
        backToImplementTone: 'none',
      };
    }
    return {
      phase,
      gateBlock,
      tagIntercepted: false,
      showOrch: false,
      orchLabel: '',
      orchTone: 'none',
      verifyLabel: '前往验证页验收并打 tag →',
      verifyTone: hasUnit ? (reviewNeedsRework ? 'secondary' : 'primary') : 'none',
      showProjects: false,
      projectsLabel: '',
      projectsTone: 'none',
      showBackToImplement: false,
      backTargetStep: '',
      backToImplementLabel: '',
      backToImplementTone: 'none',
    };
  }

  // phase === 'pending'：若已有 gateBlock（如 reviewBlockedBeforeBuild / reworkRunning / reviewStepDoing），
  // 由门禁条展示唯一「返回 Build」主按钮，避免底部再重复渲染第二个返回按钮。
  if (gateBlock) {
    const runningBlock = reworkRunning || reviewStepDoing;
    return {
      phase,
      gateBlock,
      tagIntercepted: Boolean(gateBlock.interceptTag),
      showOrch: false,
      orchLabel: '',
      orchTone: 'none',
      verifyLabel: runningBlock ? '' : '前往验证页',
      verifyTone: runningBlock ? 'none' : (hasUnit ? 'aux' : 'none'),
      showProjects: false,
      projectsLabel: '',
      projectsTone: 'none',
      showBackToImplement: false,
      backTargetStep: '',
      backToImplementLabel: '',
      backToImplementTone: 'none',
    };
  }

  let backTargetStep = 'build';
  let backToImplementLabel = '返回 STEP 4 查看执行与评审进度 →';
  if (needsInputs || guidancePendingAdmit || pendingDecisionKind === 'admit') {
    backTargetStep = 'prepare';
    backToImplementLabel = '前往 STEP 1 补齐准入 →';
  } else if (pendingDecisionKind === 'ai_clarify' || pendingDecisionKind === 'clarification') {
    backTargetStep = 'clarify';
    backToImplementLabel = '前往 STEP 2 回答澄清 →';
  } else if (['ai_plan_ready', 'ai_plan_stale', 'plan_review', 'plan_revise'].includes(pendingDecisionKind) || aiPlanStale) {
    backTargetStep = 'plan';
    backToImplementLabel = '前往 STEP 3 完成方案与任务 →';
  } else if (['', 'idea', 'draft'].includes(run)) {
    if (!hasSpec) {
      backTargetStep = 'prepare';
      backToImplementLabel = '前往 STEP 1 生成 Spec →';
    } else if (!hasPlan) {
      backTargetStep = 'plan';
      backToImplementLabel = '前往 STEP 3 生成方案与任务 →';
    } else {
      backTargetStep = 'plan';
      backToImplementLabel = '前往 STEP 3 确认方案并执行 →';
    }
  }

  return {
    phase,
    gateBlock: null,
    tagIntercepted: false,
    showOrch: false,
    orchLabel: '',
    orchTone: 'none',
    verifyLabel: '前往验证页',
    verifyTone: hasUnit ? 'aux' : 'none',
    showProjects: false,
    projectsLabel: '',
    projectsTone: 'none',
    showBackToImplement: true,
    backTargetStep,
    backToImplementLabel,
    backToImplementTone: 'primary',
  };
}

// Build（STEP 4：实现与评审）代码评审通过/完成后的全态下一步引导派生（#IL29EY / #IL29HO）：
//   - 与现有 changes_requested / rework_pending / review_recheck / reworkRunning / reviewRunning 等整改/阻塞态严格互斥，
//     这些状态统一返回 null，避免与原有整改卡片重复或冲突。
//   - 覆盖五种非阻塞状态：
//     1. tagged_passed：评审通过或已完成 + 当前项已固化 Tag（如 US-12 run==='tagged' 且 tag='v1.0.3'）
//     2. tagged_legacy：历史 skipped / unknown 评审的已打 tag 项（诚实不伪造「评审通过」，同样给出发布编排引导）
//     3. building_after_review：AI 代码评审已通过，第 6/7 步「构建产物」正在执行中
//     4. needs_verification：AI 代码评审返回 needs_verification 或 unknown（判不了）且未阻塞未打 tag
//     5. ready_for_tag：评审通过 + 构建已完成 + 尚未打 tag（如 US-08）
export function deriveStep4NextAction({
  item,
  waitingForTag = false,
  reviewVerdict = '',
  reviewStale = false,
  reviewRunning = false,
  reworkRunning = false,
  pendingDecisionKind = '',
  latestCommitNo = '',
  hasUnit = false,
  hasProject = false,
  canAIRework = false,
  canHandBackRework = false,
} = {}) {
  if (!item) return null;

  const steps = item.steps || [];
  const reviewStep = steps.find((s) => s.k === 'review') || null;
  const buildStep = steps.find((s) => s.k === 'build') || null;
  const buildIdx = steps.findIndex((s) => s.k === 'build');

  // 与现有评审中、AI 整改中、需修改/待整改/待复审及失败受阻卡片互斥，避免重复渲染。
  if (
    reworkRunning
    || reviewRunning
    || reviewStep?.st === 'doing'
    || reviewStep?.st === 'blocked'
    || reviewStep?.st === 'warn'
    || ['rework_running', 'review_running', 'rework_pending', 'review_rework', 'review_recheck'].includes(pendingDecisionKind)
    || item.run === 'blocked'
    || item.run === 'failed'
    || (!reviewStale && reviewVerdict === 'changes_requested')
  ) {
    return null;
  }

  const tagged = Boolean(item.tag || item.run === 'tagged' || item.run === 'published');
  const reviewPassed = !reviewStale && reviewVerdict === 'pass';
  const reviewNeedsVerification = !reviewStale && reviewVerdict === 'needs_verification';
  const reviewUnknown = !reviewStale && reviewVerdict === 'unknown';
  const reviewCompleted = reviewStep?.st === 'done' && !reviewStale && !reviewNeedsVerification && !reviewUnknown;
  const buildDoing = Boolean(
    buildStep?.st === 'doing'
    || (item.run === 'running' && buildIdx >= 0 && item.step === buildIdx && buildStep?.st !== 'done')
    || (item.run === 'running' && reviewPassed && buildStep && buildStep.st !== 'done'),
  );

  // 1. tagged_passed / tagged_legacy：当前项已固化 Tag（兼容历史 skipped / unknown 评审项，绝不伪造「评审通过」）。
  if (tagged) {
    const version = item.version || latestCommitNo || '';
    const tag = item.tag || '';
    const actions = [];
    if (hasProject) {
      actions.push({ key: 'orch', label: '前往项目发布编排 →', tone: 'primary' });
    }
    if (hasUnit) {
      actions.push({ key: 'verify', label: '前往验证页 →', tone: hasProject ? 'secondary' : 'primary' });
    }
    actions.push({ key: 'step5', label: '查看 STEP 5 交付闸', tone: 'aux' });
    actions.push({ key: 'projects', label: '回到需求池继续下一条', tone: 'aux' });

    if (reviewPassed || reviewCompleted) {
      let message = '';
      if (version && tag) {
        message = `AI 代码评审与测试均已通过，当前提交 ${version} 已包含在版本 ${tag} 中，可前往项目发布编排纳入批次发布，或回到需求池推进下一条。`;
      } else if (tag) {
        message = `AI 代码评审与测试均已通过，当前提交已包含在版本 ${tag} 中，可前往项目发布编排纳入批次发布，或回到需求池推进下一条。`;
      } else if (version) {
        message = `AI 代码评审与测试均已通过，当前提交 ${version} 已完成版本固化，可前往项目发布编排纳入批次发布，或回到需求池推进下一条。`;
      } else {
        message = 'AI 代码评审与测试均已通过，当前项已完成版本固化，可前往项目发布编排纳入批次发布，或回到需求池推进下一条。';
      }
      return {
        kind: 'tagged_passed',
        tone: 'ok',
        footerLabel: tag ? `已固化在 ${tag} · 下一步` : '版本已固化 · 下一步',
        message,
        actions,
      };
    }

    const reviewQualifier = reviewUnknown ? '历史评审结论判不了' : '未执行 AI 代码评审';
    let legacyMsg = '';
    if (version && tag) {
      legacyMsg = `当前提交 ${version} 已包含在版本 ${tag} 中（${reviewQualifier}），可前往项目发布编排纳入批次发布，或回到需求池推进下一条。`;
    } else if (tag) {
      legacyMsg = `当前提交已包含在版本 ${tag} 中（${reviewQualifier}），可前往项目发布编排纳入批次发布，或回到需求池推进下一条。`;
    } else if (version) {
      legacyMsg = `当前提交 ${version} 已完成版本固化（${reviewQualifier}），可前往项目发布编排纳入批次发布，或回到需求池推进下一条。`;
    } else {
      legacyMsg = `当前项已完成版本固化（${reviewQualifier}），可前往项目发布编排纳入批次发布，或回到需求池推进下一条。`;
    }
    return {
      kind: 'tagged_legacy',
      tone: 'ok',
      footerLabel: tag ? `已固化在 ${tag} · 下一步` : '版本已固化 · 下一步',
      message: legacyMsg,
      actions,
    };
  }

  // 2. building_after_review：AI 代码评审已通过，第 6/7 步「构建产物」正在执行中。
  if (!tagged && (reviewPassed || reviewCompleted) && buildDoing) {
    return {
      kind: 'building_after_review',
      tone: 'info',
      footerLabel: '',
      message: 'AI 代码评审已通过，正在执行第 6/7 步「构建产物」，完成后将自动开放验收打 tag…',
      actions: [],
    };
  }

  // 3. needs_verification：AI 代码评审返回 needs_verification / unknown（判不了）且未阻塞未打 tag。
  if (!tagged && (reviewNeedsVerification || reviewUnknown) && !buildDoing && item.run !== 'running') {
    const actions = [
      { key: 'step5', label: '前往 STEP 5 人工验收 →', tone: 'primary' },
    ];
    if (canAIRework) {
      actions.push({ key: 'ai_rework', label: '交回 AI 整改', tone: 'secondary' });
    } else if (canHandBackRework) {
      actions.push({ key: 'hand_back_rework', label: '交回研发整改', tone: 'secondary' });
    }
    return {
      kind: 'needs_verification',
      tone: 'warn',
      footerLabel: reviewUnknown ? '评审判不了 · 待人工核对' : '待人工复核 · 下一步',
      message: reviewUnknown
        ? 'AI 代码评审结论为「判不了」（缺少充分证据），请结合下方报告人工核对后决定继续验收或交回整改。'
        : 'AI 代码评审存在待人工复核项，请结合下方报告决定继续验收或交回整改。',
      actions,
    };
  }

  // 4. ready_for_tag：评审通过 + 构建已完成 + 尚未打 tag（如 US-08）。
  const buildDone = !buildStep || buildStep.st === 'done';
  if (
    !tagged
    && (reviewPassed || reviewCompleted)
    && buildDone
    && (waitingForTag || item.run === 'verified' || (buildStep?.st === 'done' && item.run === 'waiting'))
  ) {
    const actions = [
      { key: 'step5', label: '前往 STEP 5 验收打 tag →', tone: 'primary' },
    ];
    if (hasUnit) {
      actions.push({ key: 'verify', label: '直接去验证页 →', tone: 'secondary' });
    }
    return {
      kind: 'ready_for_tag',
      tone: 'ok',
      footerLabel: '评审与构建已通过 · 下一步',
      message: '测试、AI 代码评审与构建产物均已通过，下一步请前往 STEP 5 验收并打 tag 进发布池。',
      actions,
    };
  }

  return null;
}

const STARTED_ITEM_NOTE_ACTIONS = new Set([
  'run_started',
  'ai_review',
  'ai_review_skipped',
  'ai_rework_progress',
  'ai_rework_patched',
  'ai_rework_passed',
  'ai_rework_error',
  'ai_rework_limit',
]);

function isBacklogItemSelfUnstarted(item) {
  if (!item || typeof item !== 'object') return false;
  const run = String(item.run || '').trim();
  if (run && run !== 'idea') return false;
  const st = String(item.st || '').trim();
  if (st && st !== 'todo') return false;
  if (Number(item.step || 0) !== 0) return false;
  if (String(item.tag || '').trim()) return false;
  if (String(item.version || '').trim()) return false;
  if (String(item.blocked || '').trim()) return false;
  if (String(item.failed || '').trim()) return false;
  if (item.reviewRunning || item.reworkRunning) return false;
  if (item.status?.readOnly) return false;
  if (Array.isArray(item.steps) && item.steps.some((s) => {
    const stepSt = String(s?.st || '').trim();
    return stepSt && stepSt !== 'todo';
  })) {
    return false;
  }
  if (Array.isArray(item.notes) && item.notes.some((n) => STARTED_ITEM_NOTE_ACTIONS.has(String(n?.action || '').trim()))) {
    return false;
  }
  return true;
}

// 统一判断 Backlog 工作项是否处于「未开始」且允许修改/删除（与后端 itemIsUnstarted 口径 100% 一致）：
//   - 自身必须未开始（run 为空或 idea、st 为空或 todo、step===0、无 tag/version/blocked/failed、无非 todo 步骤与运行记录）；
//   - 若为父 Story（或有挂在其下的子任务），名下所有子任务均须未开始；
//   - 若为子任务且提供了同单元列表，所属父 Story 也须未开始。
export function isBacklogItemMutable(item, allItems = []) {
  if (!isBacklogItemSelfUnstarted(item)) return false;
  if (!Array.isArray(allItems) || !allItems.length) return true;
  const sameUnit = (other) => !item.pbc || !other?.pbc || other.pbc === item.pbc;
  if (item.parent) {
    const parent = allItems.find((x) => x && x.id === item.parent && sameUnit(x));
    if (parent && !isBacklogItemSelfUnstarted(parent)) return false;
  }
  const children = allItems.filter((x) => x && x.parent === item.id && sameUnit(x));
  if (children.some((child) => !isBacklogItemSelfUnstarted(child))) return false;
  return true;
}

