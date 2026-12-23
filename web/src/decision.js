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

// ---------- 决策列表底部的留白与动作区不变量（Gitee #IL46B8 / #IL4914） ----------
//
// 缺陷背景：列表 `max-height: 34dvh; overflow: auto`（1280×800 下仅 272px）。
// 1) IL46B8 把动作行移到选项说明之前并统一底部留白后，1440 两档已归零，但 1280×800
//    因中栏变窄（366px）题干多折一行（+18px），且多选项卡把「驳回」单独另起一行
//    （+32px），加上选项提示句（+23px），仍把「驳回」推到列表底边外 14px；
//    长选项/带确认说明的高卡甚至会溢出 90px+。
// 2) 多张待拍板卡并存时，34dvh 只装得下第一张，后续待拍板卡落在折线以下且缺少快速定位入口。
//
// 修法三层，列表高度维持 34dvh 不挤压下方转录区与输入框：
//   1. 动作行收敛与卡内紧凑节奏：多选项卡把「驳回」并入同一 flex-wrap 动作栏（右侧分色
//      隔离防误触），选项引导句并入按钮后的说明区；标准四环境发布卡在 1280×800 下自然
//      高度即可完全落入 272px 可视区内（无遮挡、无需滚动）。
//   2. 兜底吸底：`.decision-action-bar` 在卡内使用 `position: sticky; bottom: 0`（受限于
//      所属 `.decision-form`，绝不覆盖其它卡片），即使出现超长题干 + 多行长选项，主要
//      按钮与「驳回」默认仍完整可见（overflow == 0），滚动后自然脱粘显示下方选项说明。
//   3. 多卡导航：待拍板卡 > 1 张时在标题行同排渲染快速跳转胶囊（不增标题行高），点选
//      直接把对应卡片滚入 `.decisions-list` 顶部，同时保留底部留白确保滚到底不漏边。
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

// pendingDecisionJumpItems 生成多张待拍板卡时的快速切换项（Gitee #IL4914）。
// 仅在存在多张待拍板（L2 且 blocking）卡时供标题栏展示，不改变单卡形态。
export function pendingDecisionJumpItems(decisions, labelOf = (kind) => kind) {
  if (!Array.isArray(decisions)) return [];
  return decisions
    .filter((d) => d && d.blocking && (!d.level || d.level === 'L2'))
    .map((d, idx) => ({
      id: d.id,
      index: idx + 1,
      label: (d.actionKind && labelOf(d.actionKind)) || d.id,
      title: d.question || d.id,
    }));
}
