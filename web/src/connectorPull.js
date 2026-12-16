// 从连接器拉 BRD 的展示层纯函数（Gitee #IL2RJ7）。
//
// 只钉口径，不启浏览器：
//   - 幂等回执说「已是最新，未新增」，不写成「失败」也不写成「新增了一版」；
//   - 冲突回执必须点名当前本地版本，不能只说「冲突」；
//   - 失败按稳定 kind 分组，但展示一律用服务端原文，不发明措辞。

// 失败分类的中文提示。不可识别的 kind 就说「未分类」，而不猜成网络问题。
const PULL_KIND_LABEL = {
  unauthorized: '凭据无效或已过期',
  forbidden: '凭据无权读取该文档',
  notfound: '外部文档不存在',
  timeout: '连接超时',
  network: '网络不通',
  invalid_json: '返回的不是契约描述的 JSON',
  not_utf8: '返回内容不是 UTF-8',
  empty: '文档正文为空',
  too_large: '文档超过大小上限',
  bad_contract: '不符合拉取契约',
  status: '外部服务报错',
};

export function pullKindLabel(kind) {
  return PULL_KIND_LABEL[kind] || '未分类的失败';
}

// pullResult 把一次拉取的三种结局归一成 { tone, text, detail }：
//   - unchanged=true：已是最新，没新增；
//   - 201/新增：新增了哪一版、来源与外部版本；
//   - 409 冲突：点名本地版本，说明没有覆盖。
export function pullResult(response) {
  if (!response) return { tone: 't-gray', text: '没有回执', detail: '' };
  if (response.unchanged) {
    const ext = response.external || {};
    return {
      tone: 't-gray',
      text: '已是最新，未新增',
      detail: `本地 ${response.v || '—'} 已对应外部文档 ${ext.id || '—'} 版本 ${ext.version || '—'}。`,
    };
  }
  if (response.conflict) {
    const local = response.localExternal || {};
    return {
      tone: 't-err',
      text: '本地已有更新的草稿，未覆盖',
      detail: `当前本地版本 ${response.localVersion || '—'}（外部版本 ${local.version || '—'}）；` +
        `本次拉取是 ${(response.external || {}).version || '—'}，请先确认或刷新后再决定。`,
    };
  }
  const ext = response.external || {};
  const when = ext.updatedAt ? ` · 外部更新于 ${ext.updatedAt}` : ' · 外部未提供更新时间';
  return {
    tone: 't-ok',
    text: `已从${response.source || '连接器'}拉取，新增草稿 ${response.v || '—'}`,
    detail: `外部文档 ${ext.id || '—'} 版本 ${ext.version || '—'}${when}`,
  };
}

// brdPullCanRun：显式动作的前提——有签名、有项目、有可选连接器，且没在拉取中。
export function brdPullCanRun({ canRead, project, connectorId, documentId, busy } = {}) {
  return !!(canRead && project && connectorId && String(documentId || '').trim() && !busy);
}