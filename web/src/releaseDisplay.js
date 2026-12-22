// 发布编排（OrchView）的展示层纯函数（Gitee #IL3GBO B14 / B15 / 环境差异）。
//
// 所有判断结论均由服务端给出：
//   - 批次列表的 currentForEnv / supersededBy 区分「当前该环境正在生效的批次」与「历史上线批次」，
//     同时保持账本 status="active" 不可变；
//   - 环境矩阵与单元运行态的 health / runtimeStatus / reason 来自读时对账，明确区分
//     「在线」「进程已不在」「判不了」并原样展示原因，不把重启后已回收的进程留在「已发布」。

// batchStatusDisplay 返回历史批次行上的主状态标签及替代提示。
export function batchStatusDisplay(batch) {
  if (!batch) return { text: '—', cls: 't-gray', title: '', supersededText: '' };
  if (batch.status === 'pending' && batch.remote?.provider === 'ssh') {
    return { text: '远端 SIT 部署中', cls: 't-warn', title: '', supersededText: '' };
  }
  if (batch.status === 'pending' && batch.remote?.verificationPending) {
    return { text: '等待核对 SIT', cls: 't-warn', title: '', supersededText: '' };
  }
  if (batch.status === 'pending') {
    const text = batch.remote?.pipelineId
      ? 'GitLab 发布中'
      : batch.remote?.commitSha
        ? '等待 GitLab 流水线'
        : '等待同步源码';
    return { text, cls: 't-warn', title: '', supersededText: '' };
  }
  if (batch.status === 'active') {
    // 兼容旧接口（未下发 currentForEnv 字段时按当前生效显示，不误伤老数据）。
    if (batch.currentForEnv === false) {
      const supersededText = batch.supersededBy
        ? `已被 ${batch.supersededBy} 替代`
        : '非该环境当前生效批次';
      return {
        text: '历史上线',
        cls: 't-gray',
        title: `历史上线批次（账本保留 active，${supersededText}）`,
        supersededText,
      };
    }
    return {
      text: '当前生效',
      cls: 't-ok',
      title: '该环境当前最新已发布批次（账本状态 active）',
      supersededText: '',
    };
  }
  if (batch.status === 'rolledback') {
    return { text: '已回滚', cls: 't-err', title: '', supersededText: '' };
  }
  if (batch.status === 'failed') {
    return { text: '发布失败', cls: 't-err', title: batch.reason || '', supersededText: '' };
  }
  if (batch.status === 'superseded') {
    const supersededText = batch.supersededBy ? `已被 ${batch.supersededBy} 替代` : '';
    return { text: '已替换', cls: 't-gray', title: supersededText, supersededText };
  }
  return { text: batch.status || '—', cls: 't-gray', title: '', supersededText: '' };
}

// batchLiveDisplay 返回批次行上「进程在线 / 进程已不在」的运行态标签及原因说明。
export function batchLiveDisplay(batch, isLive) {
  if (!batch || batch.status !== 'active') {
    return { show: false, text: '', cls: '', title: '' };
  }
  const hasURL = (batch.units || []).some((u) => u && u.url);
  if (!hasURL) {
    return { show: false, text: '', cls: '', title: '' };
  }
  if (isLive) {
    return { show: true, text: '进程在线', cls: 't-ok', title: '该批次可执行单元进程正在运行' };
  }
  const missing = (batch.units || []).find((u) => u && u.runtimeReason);
  return {
    show: true,
    text: '进程已不在',
    cls: 't-err',
    title: (missing && missing.runtimeReason) || '进程已不在：当前服务未托管该部署进程，请重新发布',
  };
}

// envHealthDisplay 返回环境矩阵行的健康标签、样式与说明（ok / dead / unknown 三态均保留 reason）。
export function envHealthDisplay(row) {
  const h = row && row.health;
  const reason = (row && row.reason) || '';
  if (h === 'ok') return { text: '在线', cls: 't-ok', reason };
  if (h === 'dead') return { text: '进程已不在', cls: 't-err', reason: reason || '进程已不在：当前服务未托管该部署进程' };
  return { text: '判不了', cls: 't-gray', reason };
}

// envStatusDisplay 返回环境矩阵行右侧的批次状态文案：
// 当账本记为 active 但读时对账发现进程已不在时，明确提示「账本已发布 · 进程已不在」，避免误读为正常运行。
export function envStatusDisplay(row) {
  if (!row || !row.status) return '';
  if (row.status === 'active' && (row.health === 'dead' || row.runtimeStatus === 'missing')) {
    return '账本已发布 · 进程已不在';
  }
  return ({
    active: '当前生效',
    pending: '部署中',
    rolledback: '已回滚',
    failed: '发布失败',
    superseded: '已替换',
  })[row.status] || row.status;
}
