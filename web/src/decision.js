// 私有会话事实不经过公共 SSE。页签间只传重读信号，各入口按自己的权限重读投影。
export const decisionChanges = typeof BroadcastChannel === 'function'
  ? new BroadcastChannel('i3-decision-changes')
  : null;

export function decisionResolutionError(error) {
  if (error.status === 403) return '拍板被拒绝，当前身份没有拍板权限。';
  if (error.body?.code === 'SESSION_PROJECT_INACTIVE') return '项目暂不可用，恢复后才能拍板。';
  if (error.status === 404) return '找不到这条拍板事项，请刷新后核对。';
  if (error.status === 409) return '这条拍板已不在等待状态，可能已在别处拍过。';
  return '拍板提交失败，请核对当前结论后重试。' + (error.status ? error.message : '');
}
