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
    const tests = Object.entries(code.files || {}).filter(([path]) => path.endsWith('_test.go'));
    let sharesExample = false;
    for (const commit of commits) {
      if (commit.by !== 'seed') continue;
      const samples = versions.code.filter((version) => version.v === commit.tree?.code);
      if (samples.length !== 1 || samples[0].source !== '生成') continue;
      const files = samples[0].files || {};
      const shared = tests.filter(([path, content]) => files[path] === content).length;
      const sampleCount = Object.keys(files).filter(path => path.endsWith('_test.go')).length;
      if (shared > 0 && shared === tests.length && shared === sampleCount) return '通用示例测试';
      sharesExample ||= shared > 0;
    }
    // 保留了样例又加了其他文件时，旧测试事实无法证明执行了哪一组。
    // 例如 Go 可能按平台排除新文件。没有证据就保留未知来源。
    return sharesExample ? '测试来源判不了' : '当前提交的业务测试';
  }
  if (code?.source === '规格生成') return '规格业务测试';
  if (test.sandbox === 'jdk21-maven-offline' && code?.files?.['backend/pom.xml']) return 'Java Spring Boot 3 (JUnit 5) + Vue 3 离线测试';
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

// STEP 5（Verify & Tag 验收交付闸）状态与按钮视觉层级派生（#IL28FD）：
//   - tagged：已固化版本 / 已发布 -> 「前往验证页 →」升级为品牌主色 CTA，旁置「前往项目发布编排 →」品牌弱色描边次级高亮；
//   - ready：等待验收打 tag -> 「前往验证页验收并打 tag →」保持品牌主色 CTA（AI 评审需修改时主焦点让位给返回 STEP 4 整改，避免双主按钮冲突）；
//   - pending：尚未进入 STEP 5 -> 提供清晰的「返回 STEP 4 查看执行与评审进度」弱高亮引导，其余按钮保持低干扰辅助层级。
export function deriveStep5Gate({
  item,
  waitingForTag = false,
  reviewNeedsRework = false,
  hasUnit = false,
  hasProject = false,
} = {}) {
  const tagged = Boolean(item?.tag || item?.run === 'tagged' || item?.run === 'published');
  const ready = !tagged && Boolean(waitingForTag || item?.run === 'verified');
  const phase = tagged ? 'tagged' : (ready ? 'ready' : 'pending');

  if (phase === 'tagged') {
    return {
      phase,
      verifyLabel: '前往验证页 →',
      verifyTone: hasUnit ? 'primary' : 'none',
      showOrch: Boolean(hasProject),
      orchLabel: '前往项目发布编排 →',
      orchTone: 'secondary',
      showBackToImplement: false,
      backToImplementLabel: '',
      backToImplementTone: 'none',
    };
  }
  if (phase === 'ready') {
    return {
      phase,
      verifyLabel: '前往验证页验收并打 tag →',
      verifyTone: hasUnit ? (reviewNeedsRework ? 'secondary' : 'primary') : 'none',
      showOrch: false,
      orchLabel: '',
      orchTone: 'none',
      showBackToImplement: false,
      backToImplementLabel: '',
      backToImplementTone: 'none',
    };
  }
  return {
    phase,
    verifyLabel: '前往验证页',
    verifyTone: hasUnit ? 'aux' : 'none',
    showOrch: false,
    orchLabel: '',
    orchTone: 'none',
    showBackToImplement: true,
    backToImplementLabel: '返回 STEP 4 查看执行与评审进度',
    backToImplementTone: 'secondary',
  };
}

// STEP 4（Implement 测试与评审）代码评审通过/完成后的全态下一步引导派生（#IL29EY）：
//   - 与现有 changes_requested / rework_pending / review_recheck / reworkRunning / reviewRunning 等整改/阻塞态严格互斥，
//     这些状态统一返回 null，避免与原有整改卡片重复或冲突。
//   - 覆盖四种非阻塞状态：
//     1. tagged_passed：评审通过或已完成 + 当前项已固化 Tag（如 US-12 run==='tagged' 且 tag='v1.0.3'）
//     2. building_after_review：AI 代码评审已通过，第 6/7 步「构建产物」正在执行中
//     3. needs_verification：AI 代码评审返回 needs_verification / 需人工复核且未阻塞未打 tag
//     4. ready_for_tag：评审通过 + 构建已完成 + 尚未打 tag（如 US-08）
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
  const reviewCompleted = reviewStep?.st === 'done' && !reviewStale && !reviewNeedsVerification;
  const buildDoing = Boolean(
    buildStep?.st === 'doing'
    || (item.run === 'running' && buildIdx >= 0 && item.step === buildIdx && buildStep?.st !== 'done')
    || (item.run === 'running' && reviewPassed && buildStep && buildStep.st !== 'done'),
  );

  // 1. tagged_passed：评审通过或已完成 + 当前项已固化 Tag（如 US-12）。
  if (tagged && (reviewPassed || reviewCompleted)) {
    const version = item.version || latestCommitNo || '';
    const tag = item.tag || '';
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

    const actions = [];
    if (hasProject) {
      actions.push({ key: 'orch', label: '前往项目发布编排 →', tone: 'primary' });
    }
    if (hasUnit) {
      actions.push({ key: 'verify', label: '前往验证页 →', tone: hasProject ? 'secondary' : 'primary' });
    }
    actions.push({ key: 'step5', label: '查看 STEP 5 交付闸', tone: 'aux' });
    actions.push({ key: 'projects', label: '回到需求池继续下一条', tone: 'aux' });

    return {
      kind: 'tagged_passed',
      tone: 'ok',
      footerLabel: tag ? `已固化在 ${tag} · 下一步` : '版本已固化 · 下一步',
      message,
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

  // 3. needs_verification：AI 代码评审返回 needs_verification / 需人工复核且未阻塞未打 tag。
  if (!tagged && reviewNeedsVerification && !buildDoing && item.run !== 'running') {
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
      footerLabel: '待人工复核 · 下一步',
      message: 'AI 代码评审存在待人工复核项，请结合下方报告决定继续验收或交回整改。',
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
