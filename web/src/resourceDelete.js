// 彻底删除弹窗的确认门禁与请求体构造纯函数，供 ResourceDeleteModal.vue 与单测共用。

/**
 * 判断彻底删除确认按钮是否可点击：
 * - 不再要求用户输入项目/PBC名称，降低批量清理旧项目的操作摩擦；
 * - 仍受加载态、预检拦截（共享项目/远端活跃发布）及托管 GitLab 仓二次勾选约束。
 */
export function canSubmitResourceDelete({ phase, plan, confirmDeleteRepos = false } = {}) {
  if (phase !== 'confirm' || !plan || plan.blocked) return false;
  const hasManagedRepos = Array.isArray(plan.managedRepos) && plan.managedRepos.length > 0;
  if (hasManagedRepos && !confirmDeleteRepos) return false;
  return true;
}

/**
 * 构造调用 POST /api/projects/{id}/delete 或 /api/units/{id}/purge 的请求体。
 * 不再传递 confirmName；在失败补偿重试态下，托管仓确认沿用已开始清理的上下文（true）。
 */
export function buildResourceDeleteBody({
  targetType,
  plan,
  createdSeq = 0,
  confirmDeleteRepos = false,
  wasConfirm = true,
  forceSkipFailedExternal = false,
} = {}) {
  const hasManagedRepos = Array.isArray(plan?.managedRepos) && plan.managedRepos.length > 0;
  const body = {
    confirmDeleteRepos: hasManagedRepos ? (wasConfirm ? Boolean(confirmDeleteRepos) : true) : false,
    forceSkipFailedExternal: Boolean(forceSkipFailedExternal),
  };
  if (targetType === 'unit') {
    body.createdSeq = Number(plan?.createdSeq || createdSeq || 0);
  }
  return body;
}
