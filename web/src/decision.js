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

// ---------- 决策列表底部的留白（Gitee #IL46B8） ----------
//
// 缺陷：列表 `max-height: 34dvh; overflow: auto`，带四个环境选项的发布卡比它高，
// 卡里的动作行（批准 / 选项 / 驳回）落到列表可视区之外（三档视口分别被切掉
// 14 / 48 / 101px，只露出一条红边），同一张卡上的选项按钮却完整可见。
//
// 修法两层，都不动卡内布局、也不用绝对定位（那会盖住别的卡）：
//   1. 模板顺序：动作行排在选项说明之前。说明是补充信息，按钮是必须点得到的操作；
//      列表封顶时先被切掉的应该是说明，不该是「驳回」（选项按钮的 title 里也有说明）。
//      这一条让发布卡在三档视口下动作行都直接落在列表可视区内。
//   2. 列表底部留白：内边距与 scroll-padding-block-end 取同一个值。卡片再高一点、
//      必须滚动时，滚到底能完整露出最后一张卡的动作行与卡片下边缘。
//
// 为什么不把列表直接撑高到装下整张卡：列表每高一寸，都是转录区让出来的。
// 1280×800 上转录区已经压到 180px 下限，再撑就把输入框（含「发送」）顶出视口，
// 等于把「驳回看不见」换成「发送看不见」。列表高度维持 34dvh 不动。
//
// 为什么常量放在这里而不是写死在 CSS 里：padding-bottom 与 scroll-padding-block-end
// 必须相等——只加内边距不加滚动吸附，「滚动到元素」时仍会把最后半行留在视口外；
// 两处分开写迟早改漏一处。这里给一个出处，组件下发，单测钉住两者相等。
export const DECISION_LIST_BOTTOM_PAD = 10;

// decisionListBottomSpacing 返回列表底部留白的样式对象（视觉留白 + 滚动吸附）。
export function decisionListBottomSpacing() {
  const pad = DECISION_LIST_BOTTOM_PAD + 'px';
  return { paddingBottom: pad, scrollPaddingBlockEnd: pad };
}
