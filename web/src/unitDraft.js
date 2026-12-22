// 新建交付单元草稿的项目作用域与提交构造（Gitee #IL4SYR）。
// 草稿显式绑定发起时的项目编号与提交态，切项目或取消重开后旧草稿即失效，
// 防止跨项目误提交及旧请求异步回执关闭、改写新表单。

export function createUnitDraft(projId) {
  const proj = String(projId || '').trim();
  if (!proj) return null;
  return {
    proj,
    saving: false,
    fields: {
      id: '',
      name: '',
      kind: 'pbc',
      agentId: '',
      profile: '',
      responsibility: '',
    },
  };
}

export function canSubmitUnitDraft(draft, currentProjId) {
  return Boolean(
    draft
    && !draft.saving
    && draft.proj
    && draft.proj === String(currentProjId || '').trim(),
  );
}

export function buildUnitCreatePayload(draft) {
  const f = draft.fields;
  const isPBC = f.kind === 'pbc';
  return {
    ...f,
    // 切换构成（例如先选 Agent 再切回 PBC）时不能把另一构成遗留字段带进提交体。
    agentId: isPBC ? '' : f.agentId,
    profile: isPBC ? f.profile : '',
    responsibility: isPBC ? f.responsibility : '',
    proj: draft.proj,
  };
}

export function isActiveUnitDraft(currentDraft, submittedDraft) {
  return Boolean(submittedDraft) && currentDraft === submittedDraft;
}
