// opsPortal.js —— 运营入口（Gitee #IL2RJ6）的纯展示与状态派生函数。
//
// 所有判断结论均来自服务端投影（GET /api/projects/{id}/ops、/api/ops/permissions、/api/projects/{id}/orch），
// 这里只把服务端返回翻成一致的标签、样式与过滤结果，不在前端另算第二份权限真相：
//   - 状态查不到或缺少执行侧证据时，一律显示「判不了」，绝不判绿；
//   - 高风险生产发布未授权时，明确禁用按钮并原样透出服务端原因；
//   - ITSM 预留位置固定标「未实现」，不产出任何可点击动作描述符。
import { envHealthDisplay, envStatusDisplay } from './releaseDisplay.js';

export const OPS_DEFAULT_PROD_REASON =
  '生产发布需要单独授权：当前角色未获得本项目生产发布授权，请先由 SA 在「运营」页授予生产发布权限';

// ppcStateDisplay 返回 PPC 单元在运营页的主发布态标签与样式。
export function ppcStateDisplay(unit) {
  if (!unit || !unit.releaseState) {
    return { text: '判不了', tone: 't-gray', state: 'unknown' };
  }
  switch (unit.releaseState) {
    case 'online':
      return { text: unit.releaseStateText || '已上线', tone: 't-ok', state: 'online' };
    case 'blocked_dep':
      return { text: unit.releaseStateText || '有依赖未上线', tone: 't-warn', state: 'blocked_dep' };
    case 'pending':
      return { text: unit.releaseStateText || '待发布', tone: 't-info', state: 'pending' };
    default:
      return { text: unit.releaseStateText || '判不了', tone: 't-gray', state: 'unknown' };
  }
}

// ppcRuntimeDisplay 返回单个 PPC 单元的执行侧健康态，缺失证据时显式「判不了」且不判绿。
export function ppcRuntimeDisplay(unit) {
  const h = unit && unit.runtimeHealth;
  const reason = (unit && unit.runtimeReason) || '';
  if (h === 'ok') return { text: '在线', tone: 't-ok', reason };
  if (h === 'dead') return { text: '进程已不在', tone: 't-err', reason: reason || '进程已不在' };
  return { text: '判不了', tone: 't-gray', reason: reason || '缺少运行态证据，判不了' };
}

// envRowDisplay 统一运营页「各环境在跑版本」每一行的健康与状态文案。
export function envRowDisplay(row) {
  if (!row) {
    return { healthText: '判不了', healthTone: 't-gray', statusText: '判不了', reason: '缺少环境数据' };
  }
  const h = envHealthDisplay(row);
  const statusText = envStatusDisplay(row) || (row.batchId ? row.status : '未发布');
  return {
    healthText: h.text,
    healthTone: h.cls,
    statusText,
    reason: h.reason || (h.text === '判不了' ? '账本或执行侧缺少证据，判不了' : ''),
  };
}

// prodReleaseGateState 返回发布编排页「发布本批次」在选中环境为「生产」时的门禁状态。
export function prodReleaseGateState(env, auth) {
  if (env !== '生产') {
    return { blocked: false, reason: '', grantSummary: '' };
  }
  if (auth && auth.allowed === true) {
    const scope = auth.scope === 'project' ? '本项目' : '全工作空间';
    const target = auth.target ? ` · 授权对象 ${auth.target}` : '';
    const by = auth.grantBy ? `（由 ${auth.grantBy} 授予）` : '';
    return {
      blocked: false,
      reason: '',
      grantSummary: `已获得生产发布单独授权（${scope}${target}）${by}`,
    };
  }
  return {
    blocked: true,
    reason: (auth && auth.reason) || OPS_DEFAULT_PROD_REASON,
    grantSummary: '',
  };
}

// advanceProdGateState 返回批次行「晋级到 生产」按钮的门禁状态。
export function advanceProdGateState(targetEnv, auth) {
  return prodReleaseGateState(targetEnv, auth);
}

// buildOrchTargetForUnit 构造从运营页 PPC 单元跳转到现有发布编排页（IL2RJ0）的目标参数。
export function buildOrchTargetForUnit(projId, unit) {
  return {
    projId: String(projId || ''),
    pbcId: unit && unit.id ? String(unit.id) : '',
    view: 'orch',
  };
}

// groupActCatalog 按分组拆出常规可配置权限与高风险独立授权动作。
export function groupActCatalog(catalog) {
  const groups = [];
  const byGroup = new Map();
  const highRisk = [];
  for (const item of catalog || []) {
    if (!item || !item.act) continue;
    if (item.highRisk) {
      highRisk.push(item);
      continue;
    }
    const name = item.group || '其他';
    let bucket = byGroup.get(name);
    if (!bucket) {
      bucket = { group: name, items: [] };
      byGroup.set(name, bucket);
      groups.push(bucket);
    }
    bucket.items.push(item);
  }
  return { groups, highRisk };
}

// diffRoleActs 计算权限矩阵草稿相对当前生效集合的新增与移除明细。
export function diffRoleActs(beforeActs, afterActs) {
  const before = new Set(beforeActs || []);
  const after = new Set(afterActs || []);
  const added = [];
  const removed = [];
  for (const a of after) {
    if (!before.has(a)) added.push(a);
  }
  for (const a of before) {
    if (!after.has(a)) removed.push(a);
  }
  return { added, removed, changed: added.length > 0 || removed.length > 0 };
}

// auditCategoryMeta 返回配置变更审计条目的中文类别与样式。
export function auditCategoryMeta(category) {
  switch (category) {
    case 'permission':
      return { label: '权限矩阵', tone: 't-info' };
    case 'prod_release':
      return { label: '生产发布授权', tone: 't-warn' };
    case 'member':
      return { label: '成员与角色', tone: 't-purple' };
    case 'integration':
      return { label: '连接器与凭据', tone: 't-info' };
    case 'project_config':
      return { label: '项目与规则配置', tone: 't-gray' };
    case 'worker_config':
      return { label: '平台员工配置', tone: 't-gray' };
    default:
      return { label: category || '变更记录', tone: 't-gray' };
  }
}

// OPS_AUDIT_FILTERS 是配置变更记录的筛选标签页。
export const OPS_AUDIT_FILTERS = [
  { key: 'all', label: '全部记录' },
  { key: 'auth', label: '权限与授权' },
  { key: 'member', label: '成员角色' },
  { key: 'integration', label: '连接器与凭据' },
  { key: 'project', label: '项目与平台配置' },
];

// filterAuditRecords 按筛选键过滤审计列表。
export function filterAuditRecords(records, filterKey) {
  const list = Array.isArray(records) ? records : [];
  switch (filterKey) {
    case 'auth':
      return list.filter((r) => r.category === 'permission' || r.category === 'prod_release');
    case 'member':
      return list.filter((r) => r.category === 'member');
    case 'integration':
      return list.filter((r) => r.category === 'integration');
    case 'project':
      return list.filter((r) => r.category === 'project_config' || r.category === 'worker_config');
    default:
      return list;
  }
}

// filterPPCUnits 按状态筛选 PPC 发布概况单元列表。
export function filterPPCUnits(units, stateKey) {
  const list = Array.isArray(units) ? units : [];
  if (!stateKey || stateKey === 'all') return list;
  return list.filter((u) => (u?.releaseState || 'unknown') === stateKey);
}

// itsmPlaceholderState 归一 ITSM 预留位置元数据：始终显式「未实现」，绝不返回可操作入口。
export function itsmPlaceholderState(itsm) {
  const fallbackModules = [
    { key: 'change', label: '变更单审批', status: '未实现' },
    { key: 'incident', label: '事件 / 故障工单', status: '未实现' },
    { key: 'cmdb', label: 'CMDB 配置项', status: '未实现' },
    { key: 'sla', label: 'SLA 与值班响应', status: '未实现' },
  ];
  const modules = Array.isArray(itsm?.reservedModules) && itsm.reservedModules.length
    ? itsm.reservedModules.map((m) => ({
      key: m.key || m.label,
      label: m.label || m.key || '—',
      status: '未实现',
    }))
    : fallbackModules;
  return {
    implemented: false,
    statusText: '未实现',
    title: (itsm && itsm.title) || 'ITSM · 变更与工单管理',
    note: (itsm && itsm.note) || '本期未实现：仅预留企业 IT 服务管理位置，暂不提供工单或变更单操作。',
    reservedModules: modules,
  };
}
