// 团队工作空间首页展示层纯函数（Gitee #IL2RJE）。
//
// 硬口径：
//  1. 缺失、读失败或无执行记录时一律返回 unknown=true 与「判不了」，绝不伪造数据或判绿；
//  2. 未接入的外部工具一律标记「未接入」且 actionable=false，不呈现半截不可用按钮；
//  3. 成员增删与历史只读取服务端账本投影，不在本地构造第二份真相。

export const ACCESS_LABELS = {
  admin: '管理员',
  member: '协作人',
  viewer: '只读',
};

export const AGENT_SCOPE_LABELS = {
  platform: '平台员工',
  delivery: '交付 Agent',
};

export const WORKSPACE_ISSUE_FILTERS = [
  { key: 'all', label: '全部待办' },
  { key: 'blocked', label: '阻塞/失败' },
  { key: 'issue', label: '仓库 Issue' },
  { key: 'i3', label: 'Ginloop 内创建' },
];

export function workspaceUseLabel(use) {
  if (use === 'team') return '团队空间';
  if (use === 'org') return '客户/园区';
  return '工作空间';
}

export function workspaceVisibilityMeta(ws) {
  if (!ws) return { label: '判不了', tone: 't-gray', isPrivate: false };
  if (ws.private) return { label: '私有', tone: 't-warn', isPrivate: true };
  if (ws.shared) return { label: '共享', tone: 't-info', isPrivate: false };
  return { label: '公开', tone: 't-gray', isPrivate: false };
}

export function workspaceSummaryCards(home) {
  if (!home || !home.workspace) {
    return [
      { key: 'members', label: '团队成员', value: '判不了', sub: '未加载工作空间', tone: 't-gray', unknown: true },
      { key: 'agents', label: '在跑 Agent', value: '判不了', sub: '未加载工作空间', tone: 't-gray', unknown: true },
      { key: 'issues', label: '待办 Issue / 工作项', value: '判不了', sub: '未加载工作空间', tone: 't-gray', unknown: true },
      { key: 'releases', label: '最近发布与失败', value: '判不了', sub: '未加载工作空间', tone: 't-gray', unknown: true },
    ];
  }
  const members = Array.isArray(home.members) ? home.members : [];
  const humans = members.filter((m) => m.kind === 'human').length;
  const agents = members.filter((m) => m.kind === 'agent').length;

  const ag = home.agentActivity || { unknown: true, reason: '缺少 Agent 活跃态数据' };
  const iss = home.issues || { unknown: true, reason: '缺少工作项与 Issue 数据' };
  const rel = home.releases || { unknown: true, reason: '缺少发布批次数据' };

  return [
    {
      key: 'members',
      label: '团队成员',
      value: `${members.length}`,
      sub: `人 ${humans} · Agent ${agents}`,
      tone: members.length > 0 ? 't-info' : 't-gray',
      unknown: false,
    },
    {
      key: 'agents',
      label: 'Agent 活跃态',
      value: ag.unknown ? '判不了' : `${ag.runningCount || 0} 运行中`,
      sub: ag.unknown ? (ag.reason || '暂无执行记录') : `共跟踪 ${(ag.items || []).length} 个 · 判不了 ${ag.unknownCount || 0}`,
      tone: ag.unknown ? 't-gray' : (ag.runningCount > 0 ? 't-info' : 't-gray'),
      unknown: !!ag.unknown,
    },
    {
      key: 'issues',
      label: '待办 Issue / 工作项',
      value: iss.unknown ? '判不了' : `${iss.pendingCount || 0}`,
      sub: iss.unknown
        ? (iss.reason || '无法读取空间工作项')
        : `阻塞/失败 ${iss.blockedCount || 0} · 仓库 Issue ${iss.repoIssueCount || 0}`,
      tone: iss.unknown ? 't-gray' : ((iss.blockedCount || 0) > 0 ? 't-err' : 't-info'),
      unknown: !!iss.unknown,
    },
    {
      key: 'releases',
      label: '最近发布与失败',
      value: rel.unknown ? '判不了' : `${rel.totalCount || 0} 批次`,
      sub: rel.unknown
        ? (rel.reason || '暂无发布记录')
        : `生效 ${rel.activeCount || 0} · 失败 ${rel.failedCount || 0} · 回滚 ${rel.rolledbackCount || 0}`,
      tone: rel.unknown ? 't-gray' : ((rel.failedCount || 0) > 0 ? 't-err' : 't-ok'),
      unknown: !!rel.unknown,
    },
  ];
}

// normalizeAgentRows 合并工作空间首页与实时 /api/workers/activity 数据。
// 实时快照仅用于刷新已跟踪平台员工的在跑状态；缺失或无记录时保持「判不了」，绝不判绿。
export function normalizeAgentRows(home, liveWorkers) {
  const sec = home?.agentActivity;
  if (!sec) {
    return {
      source: 'ledger + /api/workers/activity',
      unknown: true,
      statusText: '判不了',
      reason: '工作空间 Agent 活跃态数据缺失',
      runningCount: 0,
      unknownCount: 0,
      items: [],
    };
  }
  const liveById = new Map();
  for (const w of Array.isArray(liveWorkers?.items) ? liveWorkers.items : (Array.isArray(liveWorkers) ? liveWorkers : [])) {
    if (w && w.agentId) liveById.set(w.agentId, w);
  }
  let runningCount = 0;
  let unknownCount = 0;
  const items = (sec.items || []).map((raw) => {
    const row = { ...raw };
    const live = row.agentScope === 'platform' ? liveById.get(row.agentId) : null;
    if (live) {
      if (live.running && !row.running) {
        row.running = true;
        row.status = 'running';
        row.statusText = '运行中';
        row.unknown = false;
        row.activeCount = live.activeCount || 1;
        if (live.currentTask && !live.currentTask.unknown) {
          row.currentTask = { ...(row.currentTask || {}), ...live.currentTask, running: true };
        }
      } else if (!live.running && row.running && live.currentTask) {
        row.running = false;
        row.activeCount = 0;
        if (live.currentTask.unknown) {
          row.status = 'unknown';
          row.statusText = '判不了';
          row.unknown = true;
          row.reason = live.currentTask.reason || '账本与运行态均缺少执行记录';
        } else {
          row.status = 'idle';
          row.statusText = '空闲';
          row.unknown = false;
          row.currentTask = { ...(row.currentTask || {}), ...live.currentTask, running: false };
        }
      }
      if (live.effectiveModel) row.effectiveModel = live.effectiveModel;
    }
    if (row.unknown || row.status === 'unknown') {
      row.status = 'unknown';
      row.statusText = '判不了';
      row.unknown = true;
      row.tone = 't-gray';
      unknownCount++;
    } else if (row.status === 'running' || row.running) {
      row.status = 'running';
      row.statusText = '运行中';
      row.tone = 't-info';
      runningCount++;
    } else if (row.status === 'published') {
      row.tone = 't-ok';
    } else {
      row.tone = 't-gray';
    }
    row.scopeLabel = AGENT_SCOPE_LABELS[row.agentScope] || row.agentScope || 'Agent';
    return row;
  });

  const allUnknown = items.length === 0 || (unknownCount === items.length && runningCount === 0);
  const unknown = !!sec.unknown && runningCount === 0 ? true : allUnknown;
  return {
    source: sec.source || 'ledger + /api/workers/activity',
    unknown,
    statusText: unknown ? '判不了' : (runningCount > 0 ? `${runningCount} 个运行中` : `${items.length} 个已跟踪`),
    reason: unknown ? (sec.reason || '缺少可判定的 Agent 运行或账本记录') : '',
    runningCount,
    unknownCount,
    items,
  };
}

export function normalizeIssueRows(home, filterKey = 'all') {
  const sec = home?.issues;
  if (!sec) {
    return {
      unknown: true,
      statusText: '判不了',
      reason: '工作空间待办 Issue / 工作项数据缺失',
      totalItems: 0,
      pendingCount: 0,
      blockedCount: 0,
      repoIssueCount: 0,
      items: [],
    };
  }
  const all = Array.isArray(sec.items) ? sec.items : [];
  const filtered = all.filter((item) => {
    switch (filterKey) {
      case 'blocked':
        return !!(item.blocked || item.failed || item.status?.phase === 'stuck');
      case 'issue':
        return !!(item.source && item.source.kind === 'issue');
      case 'i3':
        return !item.source || item.source.kind !== 'issue';
      default:
        return true;
    }
  });
  return {
    unknown: !!sec.unknown,
    statusText: sec.unknown ? '判不了' : (sec.statusText || `${sec.pendingCount || 0} 条待办`),
    reason: sec.reason || '',
    totalItems: sec.totalItems || 0,
    pendingCount: sec.pendingCount || 0,
    blockedCount: sec.blockedCount || 0,
    repoIssueCount: sec.repoIssueCount || 0,
    unknownUnits: sec.unknownUnits || [],
    items: filtered,
  };
}

export function normalizeReleaseRows(home) {
  const sec = home?.releases;
  if (!sec) {
    return {
      unknown: true,
      status: 'unknown',
      statusText: '判不了',
      reason: '工作空间发布批次数据缺失',
      totalCount: 0,
      activeCount: 0,
      failedCount: 0,
      rolledbackCount: 0,
      batches: [],
      recentFailures: [],
    };
  }
  const mapRow = (b) => {
    const status = b.status || 'unknown';
    let statusLabel = '判不了';
    let tone = 't-gray';
    if (status === 'active') {
      statusLabel = '已生效';
      tone = 't-ok';
    } else if (status === 'failed') {
      statusLabel = '失败';
      tone = 't-err';
    } else if (status === 'rolledback') {
      statusLabel = '已回滚';
      tone = 't-warn';
    }
    return { ...b, statusLabel, tone };
  };
  return {
    unknown: !!sec.unknown,
    status: sec.unknown ? 'unknown' : (sec.status || 'ok'),
    statusText: sec.unknown ? '判不了' : (sec.statusText || `${sec.totalCount || 0} 个批次`),
    reason: sec.reason || '',
    totalCount: sec.totalCount || 0,
    activeCount: sec.activeCount || 0,
    failedCount: sec.failedCount || 0,
    rolledbackCount: sec.rolledbackCount || 0,
    batches: (sec.batches || []).map(mapRow),
    recentFailures: (sec.recentFailures || []).map(mapRow),
  };
}

export function formatMemberRow(m) {
  const isHuman = m?.kind === 'human';
  return {
    ...m,
    isHuman,
    kindLabel: isHuman ? '成员' : (AGENT_SCOPE_LABELS[m?.agentScope] || 'Agent'),
    kindTone: isHuman ? 't-info' : (m?.agentScope === 'delivery' ? 't-purple' : 't-gray'),
    accessLabel: isHuman ? (ACCESS_LABELS[m?.access] || m?.access || '协作人') : '',
    displayName: m?.name || m?.id || '—',
  };
}

export function formatMemberHistoryRow(ev) {
  if (!ev) return null;
  let actionLabel = '变更';
  let actionTone = 't-gray';
  let summary = '';
  if (ev.action === 'added') {
    actionLabel = '新增成员';
    actionTone = 't-ok';
    const target = ev.memberName ? `${ev.memberName}（${ev.memberId}）` : (ev.memberId || '—');
    const detail = ev.kind === 'human'
      ? `人 · ${ACCESS_LABELS[ev.access] || ev.access || '协作人'}`
      : `${AGENT_SCOPE_LABELS[ev.agentScope] || 'Agent'}`;
    summary = `加入 ${target} · ${detail}`;
  } else if (ev.action === 'removed') {
    actionLabel = '移除成员';
    actionTone = 't-err';
    const target = ev.memberName ? `${ev.memberName}（${ev.memberId}）` : (ev.memberId || '—');
    const kindText = ev.kind === 'human' ? '人' : (AGENT_SCOPE_LABELS[ev.agentScope] || 'Agent');
    summary = `移除 ${target} · ${kindText}`;
  } else if (ev.action === 'visibility') {
    actionLabel = '可见性变更';
    actionTone = 't-warn';
    summary = ev.private ? '设为私有工作空间（仅成员可访问）' : '设为公开工作空间';
  }
  return {
    seq: ev.seq,
    at: ev.at || '—',
    actor: ev.actor || '—',
    action: ev.action,
    actionLabel,
    actionTone,
    summary,
    note: ev.note || '',
  };
}

// normalizeIntegrationSlots 强制未接入工具显式标注「未接入」且不包含半截可用按钮。
export function normalizeIntegrationSlots(home) {
  const list = Array.isArray(home?.integrations) ? home.integrations : [];
  return list.map((slot) => {
    const integrated = slot.integrated === true && slot.status !== 'not_integrated';
    return {
      ...slot,
      integrated,
      statusText: integrated ? (slot.statusText || '已接入') : '未接入',
      tone: integrated ? 't-ok' : 't-gray',
      actionable: false,
      capabilities: Array.isArray(slot.capabilities) ? slot.capabilities : [],
      boundProjects: Array.isArray(slot.boundProjects) ? slot.boundProjects : [],
    };
  });
}

export function createMemberForm(kind = 'human') {
  return {
    kind: kind === 'agent' ? 'agent' : 'human',
    id: '',
    access: 'member',
    note: '',
  };
}

export function canSubmitMemberForm(form) {
  if (!form || typeof form !== 'object') return false;
  if (form.kind !== 'human' && form.kind !== 'agent') return false;
  return String(form.id || '').trim().length > 0;
}

export function buildAddMemberPayload(form) {
  const kind = form?.kind === 'agent' ? 'agent' : 'human';
  const id = String(form?.id || '').trim();
  const payload = { kind, id };
  if (kind === 'human') {
    payload.role = id.toUpperCase();
    payload.id = id.toUpperCase();
    payload.access = ['admin', 'member', 'viewer'].includes(form?.access) ? form.access : 'member';
  }
  const note = String(form?.note || '').trim();
  if (note) payload.note = note;
  return payload;
}
