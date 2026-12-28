// 原型页加载态与 iframe 渲染遮罩判定纯函数（Gitee #IL6QMF）。

/**
 * 严格区分「正在加载单元与原型数据」与「确实尚未上传任何原型」，
 * 杜绝切单元过渡期渲染死板空卡片与空版本线。
 *
 * @returns {'loading' | 'error' | 'ready' | 'empty'}
 */
export function resolvePrototypeViewState({ loading = false, loadError = false, selected = null } = {}) {
  if (selected) return 'ready';
  if (loading) return 'loading';
  if (loadError) return 'error';
  return 'empty';
}

/**
 * 判定交互式 HTML 预览 iframe 是否需要叠加轻量加载遮罩。
 */
export function shouldShowNativeFrameMask({ interactive = false, selectedSeq = null, loadedSeq = null } = {}) {
  if (!interactive || selectedSeq == null) return false;
  return loadedSeq !== selectedSeq;
}
