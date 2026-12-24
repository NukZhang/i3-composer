// 项目首页（ProjectsView + ProjectOverview）的全状态收口逻辑（Gitee #IL5SKY）。
//
// 职责约定：
//   - ProjectOverview 统一承载项目级「唯一下一步」主行动入口与全项目状态摘要；
//   - ProjectsView 下方各分区负责展示与维护已有资源，不再在无 BRD 正常态重复渲染第二张「还没有 BRD」卡片；
//   - 仅当 /api/projects/{id}/overview 接口出错时，ProjectsView 才渲染兜底的「还没有 BRD」卡片，避免入口锁死。

/**
 * 判断 ProjectOverview 的展示模式。
 * @param {object|null|undefined} view /api/projects/{id}/overview 返回体
 * @param {string|null|undefined} err 错误信息
 * @returns {'error'|'loading'|'empty'|'active'}
 */
export function overviewDisplayMode(view, err) {
  if (err) return 'error';
  if (!view) return 'loading';
  const units = Array.isArray(view.units) ? view.units : [];
  if (!view.brd && units.length === 0) return 'empty';
  return 'active';
}

/**
 * 决定 ProjectsView 是否渲染兜底的「还没有 BRD」空态卡片。
 * 正常加载、待起步空态、已有单元但缺 BRD 时，统一由 ProjectOverview 提供唯一「+ 新建 BRD」主按钮；
 * 只有概览接口异常且当前项目无 BRD 时才显示兜底卡片，避免正常页面出现两张重复卡片与两个主按钮。
 */
export function shouldShowFallbackEmptyBRDCard({ hasBRD, overviewMode }) {
  if (hasBRD) return false;
  return overviewMode === 'error';
}

/**
 * 生成项目概览卡片右上角摘要文案。
 * 0 个单元时只显示「0 个单元」，避免出现无意义的「制品就绪 0/0」。
 */
export function overviewHeaderMeta(view) {
  const units = Number(view?.counts?.units ?? (Array.isArray(view?.units) ? view.units.length : 0));
  if (units <= 0) return '0 个单元';
  const ready = Number(view?.counts?.ready ?? 0);
  const artifacts = Number(view?.counts?.artifacts ?? 0);
  return `${units} 个单元 · 制品就绪 ${ready}/${units * artifacts}`;
}

/**
 * 将服务端下发的 nextStep.action 映射为前端可执行动作。
 * - create_brd / create_unit 交由父级 ProjectsView 执行真实建单动作（建 0.1 草稿 / 展开新建单元表单），
 *   避免在当前项目页上点击「新建交付单元」只设置 S.view = 'projects' 导致无响应。
 */
export function resolveOverviewNextAction(nextStep, { canCreateBrd = false, canCreateUnit = false } = {}) {
  const action = nextStep?.action || '';
  const unit = nextStep?.unit || '';
  if (!action || action === 'done') return { kind: 'none', disabled: false };
  if (action === 'create_brd') return { kind: 'emit', event: 'create-brd', disabled: !canCreateBrd };
  if (action === 'confirm_brd') return { kind: 'view', view: 'brd', disabled: false };
  if (action === 'create_unit') return { kind: 'emit', event: 'create-unit', disabled: !canCreateUnit };
  if (action === 'fill_artifacts' || action === 'start_delivery') return { kind: 'view', view: 'plan', unit, disabled: false };
  if (action === 'tag') return { kind: 'view', view: 'build', unit, disabled: false };
  if (action === 'release') return { kind: 'view', view: 'orch', unit, disabled: false };
  return { kind: 'none', disabled: false };
}
