// Backlog 清单 → 明细的纯函数（Gitee #IL2RJ9）。
//
// 这里只做「展示层映射」：谁是当前版本、哪一版能执行，都由服务端投影给出
// （`current` / `notExecutableReason` 字段），前端绝不按「最新」自己再判一次——
// 两套口径一旦分叉，页面说的和接口拦的就对不上。
// 无副作用、零 DOM 依赖，便于 Node 单测与 Vue 组件共用。

// 生成状态的中文与色调。queued 且已经开始跑时显示「生成中」，
// 与 BacklogGenerations 的既有文案一致。
export const BACKLOG_STATUS = Object.freeze({
  queued: Object.freeze({ text: '排队中', tone: 't-warn' }),
  generated: Object.freeze({ text: '已生成', tone: 't-ok' }),
  failed: Object.freeze({ text: '生成失败', tone: 't-err' }),
});

export function backlogStatusMeta(row) {
  const status = String(row?.status || '');
  const base = BACKLOG_STATUS[status];
  if (!base) return { text: status || '判不了', tone: 't-gray' };
  if (status === 'queued' && row?.startedAt) return { text: '生成中', tone: 't-warn' };
  return base;
}

// 「当前版本」一句话：显式选出来的说「人选的」，按旧口径推出来的如实说「默认口径」。
export function backlogCurrentLabel(current) {
  if (!current || !current.generationId) return '还没有可用的当前版本';
  const edition = current.edition ? '第 ' + current.edition + ' 版' : current.generationId;
  if (current.explicit) {
    const who = [current.by, current.at].filter(Boolean).join(' · ');
    return who ? `当前版本：${edition}（${who} 设定）` : `当前版本：${edition}（已显式设定）`;
  }
  return `当前版本：${edition}（尚未显式设定，按最新一版有草稿的记录）`;
}

// 明细顶部那句「你正在看哪一版、是不是当前版本」。
// 非当前版本时把「不能发起执行」的理由原样带出来，与按钮禁用文案、接口拒绝文案同一句。
export function backlogDetailNotice(detail) {
  if (!detail) return { isCurrent: false, tone: 't-gray', text: '' };
  const edition = detail.edition ? '第 ' + detail.edition + ' 版' : '这一版';
  const id = detail.id || '';
  if (detail.current === true) {
    return {
      isCurrent: true, tone: 't-ok',
      text: `你正在看 ${edition}${id ? '（' + id + '）' : ''}，它是当前版本。`,
    };
  }
  return {
    isCurrent: false, tone: 't-warn',
    text: `你正在看 ${edition}${id ? '（' + id + '）' : ''}，它不是当前版本：${detail.notExecutableReason || '执行按当前版本校验'}`,
  };
}

// 「只看当前」的筛选。没有当前版本时不隐藏任何行：藏掉全部会让人以为没有版本，
// 而事实是「一版都还没定」——那是另一句话。
export function filterBacklogRows(rows, onlyCurrent) {
  const list = Array.isArray(rows) ? rows : [];
  if (!onlyCurrent) return list;
  const hasCurrent = list.some((row) => row?.current === true);
  if (!hasCurrent) return list;
  return list.filter((row) => row?.current === true);
}

// 只有一个版本时直接进明细（少点一次）。人点过「返回清单」之后不再自动拉回。
export function autoOpenDetailId(rows, leftList) {
  const list = Array.isArray(rows) ? rows : [];
  if (leftList || list.length !== 1) return '';
  return list[0]?.id || '';
}

// 清单里每行的版本说明：版本号 + 第几版 + 是不是当前。
export function backlogRowVersionLabel(row) {
  if (!row) return '—';
  const parts = [];
  if (row.edition) parts.push('第 ' + row.edition + ' 版');
  if (row.current) parts.push('当前');
  if (row.historical) parts.push('已被取代');
  return parts.join(' · ') || '—';
}

// 一行摘要的计数文案：没生成出草稿时计数是伪造不了的，如实说「未产出」。
export function backlogRowCounts(row) {
  if (!row || !row.hasDraft) return '未产出草稿';
  return `${row.storyCount ?? 0} Story · ${row.taskCount ?? 0} Task · ${row.testCount ?? 0} 用例`;
}

// 执行类动作的禁用口径（Gitee #IL2RJ9）。
//
// 只要「这一版不是当前版本」或「这一版还不能执行」，按钮就禁用，理由用服务端给的
// notExecutableReason 原样带出：按钮上的话与接口拒绝的话必须逐字一致，
// 否则人看到的是两套解释，会以为换一种操作路径就能绕过。
//
// 返回 { disabled, reason }：
//   - detail 为 null（还没读到明细）时一律禁用，理由说「正在读取」——不让人在
//     不知道版本口径的情况下点下去；
//   - 能执行时 disabled=false。
export function backlogExecutionGate(detail) {
  if (!detail) return { disabled: true, reason: '正在读取这一版的版本口径，暂时不能发起执行' };
  if (detail.canExecute === true) return { disabled: false, reason: '' };
  return { disabled: true, reason: detail.notExecutableReason || '这一版不是当前版本；执行按当前版本校验' };
}