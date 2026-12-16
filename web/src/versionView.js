// 版本视图的展示层纯函数（Gitee #IL2RJH）。
//
// 判断全部在服务端（internal/domain/version_view.go）：这里只把结论换成一句话，
// 不重新判一遍。缺证据一律「判不了」——没同步、里程碑列表没读完、issue 没挂
// 里程碑，三种情况说三句不同的话，不混成一句「暂无数据」。

// SYNC_NOTE 固定说明数据来源：版本视图不做后台轮询，只来自人点同步那一次读取。
export const SYNC_NOTE = '数据来自人工触发的里程碑同步（Gitee / GitLab API），不做后台轮询。';

// syncStateText 把一次版本读取的来源说清：
//   - 没绑定仓库：页面写「未接入同步」，并说明缺哪一环；
//   - 有绑定但没同步：写「未接入同步（尚未读过）」；
//   - 同步过：写读的是哪个仓库、哪一刻。
export function syncStateText(view) {
  if (!view) return { text: '判不了', detail: '还没有读取版本数据', synced: false };
  if (!view.repo) {
    return {
      text: '未接入同步',
      detail: view.binding || '还没有可用的仓库绑定，版本视图读不到里程碑',
      synced: false,
    };
  }
  if (!view.synced) {
    // 有绑定但还没读过：仓库名要说出来，否则人不知道该去同步哪个仓库。
    const which = '仓库 ' + view.repo + ' 还没有同步过里程碑';
    return { text: '未接入同步（尚未读取）', detail: which + '。' + SYNC_NOTE, synced: false };
  }
  const at = view.readAt ? view.readAt.replace('T', ' ').replace(/(\.\d+)?Z$/, ' UTC') : '';
  return {
    text: at ? '数据来自 ' + at + ' 的一次读取' : '数据来自最近一次读取',
    detail: '仓库 ' + view.repo + '。' + SYNC_NOTE,
    synced: true,
  };
}

// versionCount 把服务端给的一版计数换成可直接展示的行。
// Known=false 时每一格都是「判不了」，并带上服务端写的缺证据原因。
export function versionCount(version) {
  if (!version || typeof version !== 'object') {
    return { known: false, reason: '判不了：这一版还没读到', cells: [] };
  }
  const known = version.known === true;
  const cell = (value) => (known && Number.isSafeInteger(value) && value >= 0 ? String(value) : '判不了');
  const cells = [
    { id: 'total', label: '范围内', value: cell(version.total) },
    { id: 'done', label: '已完成', value: cell(version.done) },
    { id: 'inProgress', label: '进行中', value: cell(version.inProgress) },
    { id: 'notStarted', label: '未开始', value: cell(version.notStarted) },
    { id: 'blocked', label: '阻塞', value: cell(version.blocked) },
    { id: 'cancelled', label: '已取消', value: cell(version.cancelled) },
  ];
  return { known, reason: known ? '' : version.unknownReason || '判不了：缺少证据', cells };
}

// versionProgress 给出「完成度」的一句话；分母为 0 时是「范围内还没有 issue」，不是 0%。
export function versionProgress(version) {
  if (!version || version.known !== true) return '判不了';
  const total = Number.isSafeInteger(version.total) ? version.total : null;
  const done = Number.isSafeInteger(version.done) ? version.done : null;
  if (total === null || done === null) return '判不了';
  if (total === 0) return '范围内还没有 issue';
  return done + ' / ' + total;
}

// versionFilterOptions 是版本筛选的下拉项：只列服务端给的版本，不自己编。
// 判不了的版本也列出来——选它时页面会说明判不了，而不是让它消失。
export function versionFilterOptions(view) {
  const versions = (view && view.versions) || [];
  return versions.map((v) => ({
    value: v.label,
    label: v.known ? v.label : v.label + '（判不了）',
    known: v.known === true,
  }));
}

// sampleVersionText 是一条样本的版本归属说明。三种状态分开：
// known=false → 判不了；known=true 且空 → 未定版本；否则是版本号。
export function sampleVersionText(sample) {
  if (!sample) return '判不了';
  if (sample.versionKnown !== true) return '判不了';
  return sample.version ? sample.version : '未定版本';
}

// filterStateText 说明交付指标的版本筛选当前是什么口径。
export function filterStateText(version, view) {
  if (!version) return '全部版本（未筛选）';
  if (!view || view.synced !== true) {
    return '已选 ' + version + '，但版本归属判不了：' + ((view && view.unknownReason) || '还没有同步里程碑');
  }
  const skipped = Number.isSafeInteger(view.skipped) ? view.skipped : 0;
  const base = '已选 ' + version + '（仓库 ' + (view.repo || '未知') + ' 的同步快照）';
  return skipped > 0 ? base + '；' + skipped + ' 个单元判不了归属，未计入' : base;
}