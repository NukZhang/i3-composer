// 私有会话事实不经过公共 SSE。页签间只传重读信号，各入口按自己的权限重读投影。
export const decisionChanges = typeof BroadcastChannel === 'function'
  ? new BroadcastChannel('i3-decision-changes')
  : null;

export function decisionResolutionError(error) {
  if (error.status === 403) return '拍板被拒绝，当前身份没有拍板权限。';
  if (error.body?.code === 'SESSION_PROJECT_INACTIVE') return '项目暂不可用，恢复后才能拍板。';
  if (error.status === 404) return '找不到这条拍板事项，请刷新后核对。';
  if (error.status === 409) return '这条拍板已不在等待状态，可能已在别处拍过。';
  if (error.body?.code === 'DECISION_OPTION_INVALID') return '选中的选项无效，请刷新后重新选择。';
  return '拍板提交失败，请核对当前结论后重试。' + (error.status ? error.message : '');
}

// ---------- 多选项决策卡（Gitee #IL41ZX） ----------

// decisionOptions 取一张卡的可选项列表。
// 没有 options 字段（老账本）时返回空数组：调用方据此渲染原来的两个按钮。
export function decisionOptions(decision) {
  const options = decision?.options;
  return Array.isArray(options) ? options.filter((o) => o && o.key) : [];
}

// optionTestId 是选项按钮的定位标识。键是 optionKey 而不是按钮序号：
// 选项重排或改画法时，按「哪个选项」定位的页面测试不用跟着改。
export function optionTestId(key) {
  return 'decision-option-' + key;
}

// resolvePayload 拼拍板请求体。optionKey 只在真的选了某一项时才带：
// 老卡没有选项，多带一个空串会让服务端按「老卡带 optionKey」拒绝。
export function resolvePayload(decision, resolution, reason, optionKey = '') {
  const payload = { resolution, reason };
  if (resolution === 'approved' && optionKey) payload.optionKey = optionKey;
  return payload;
}
