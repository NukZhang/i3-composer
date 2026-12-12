// 工作台响应式面板互斥与断点判断（#IL275V / #IL29S2）：
// 窄中屏下右栏（RightPane）与 Super Agent 抽屉互斥展开，避免四栏并行挤爆主工作区。
export const COMPANION_PANE_MIN_WIDTH = 1560;

export function shouldCollapseCompanionPane(viewportWidth) {
  return Number.isFinite(viewportWidth) && viewportWidth < COMPANION_PANE_MIN_WIDTH;
}

export function resolvePanelToggle(state, target, viewportWidth) {
  const curDrawer = Boolean(state?.agentDrawerOpen);
  const curRightPane = Boolean(state?.rpOpen);
  const narrow = shouldCollapseCompanionPane(viewportWidth);

  if (target === 'agentDrawer') {
    const nextDrawer = !curDrawer;
    return {
      agentDrawerOpen: nextDrawer,
      rpOpen: nextDrawer && narrow ? false : curRightPane,
    };
  }
  if (target === 'rightPane') {
    const nextRightPane = !curRightPane;
    return {
      agentDrawerOpen: nextRightPane && narrow ? false : curDrawer,
      rpOpen: nextRightPane,
    };
  }
  return { agentDrawerOpen: curDrawer, rpOpen: curRightPane };
}

export function reconcilePanelsOnResize(state, viewportWidth) {
  const curDrawer = Boolean(state?.agentDrawerOpen);
  const curRightPane = Boolean(state?.rpOpen);
  if (curDrawer && curRightPane && shouldCollapseCompanionPane(viewportWidth)) {
    return { agentDrawerOpen: true, rpOpen: false };
  }
  return { agentDrawerOpen: curDrawer, rpOpen: curRightPane };
}
