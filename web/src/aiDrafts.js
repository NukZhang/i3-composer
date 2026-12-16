// 单元级 AI 生成草稿的展示层纯函数（Gitee #IL2RJF）。
//
// 判断全在服务端：来源（source）、状态（st）、是否过期（stale）都由
// /api/state 的 aiDrafts 带下来，这里只把结论换成给人看的一句话。
// 页面不自己拿 DF 和版本线再算一遍过期——两套口径迟早会不一致。

// AI 生成来源的固定值，与 internal/domain/artifact.go 的 SourceAIDraft 一字不差。
export const AI_DRAFT_SOURCE = 'AI 生成';

// aiDraftRow 取某个制品最新一版 AI 草稿的读时状态；没有就返回 null。
//
// 只认最新一版：更早的 AI 草稿已经被新版本取代（superseded），
// 在版本线上它有自己的「已被覆盖」标，不需要再挂一条过期提示。
export function aiDraftRow(rows, artifact) {
  const list = Array.isArray(rows) ? rows : [];
  return list.find((r) => r && r.artifact === artifact) || null;
}

// rowForVersion 取「这一版」的读时状态：服务端只给每个制品最新一版 AI 草稿算
// 未确认 / 过期，历史版本不套用最新版那一行（否则旧版本会被标成「已过期」）。
export function rowForVersion(rows, version) {
  if (!version) return null;
  const row = aiDraftRow(rows, version.t);
  if (!row || row.version !== version.v) return null;
  return row;
}

// isAIDraft 判这一版是不是 AI 生成的草稿。来源字段是唯一判据。
export function isAIDraft(version) {
  return !!version && version.source === AI_DRAFT_SOURCE;
}

// versionTag 是版本线上一个 AI 版本的标记：未确认 / 已接受 / 已过期。
//
// tone 用 app.css 的 tag 样式名（t-warn / t-ok / t-err / t-gray），
// 深色与 body.light 都由 token 负责，页面不写死颜色。
export function versionTag(version, row) {
  if (!isAIDraft(version)) return null;
  if (row && row.stale) {
    return { text: 'AI 生成 · 已过期', tone: 't-err', title: row.text || '' };
  }
  if ((row && row.confirmed) || (version && version.st === 'accepted')) {
    return { text: 'AI 生成 · 已确认', tone: 't-ok', title: '' };
  }
  if (version && version.st === 'superseded') {
    return { text: 'AI 生成 · 已被覆盖', tone: 't-gray', title: '' };
  }
  return { text: 'AI 生成 · 未确认', tone: 't-warn', title: '人工确认后才进入准入与执行' };
}

// staleText 是「基于 X，当前 Y，已过期 · 请重新生成」这句话。
//
// 服务端已经拼好（row.text），这里只兜底：读不到服务端结论时返回空串，
// 页面就不显示过期提示，而不是按版本号自己猜一个。
export function staleText(row) {
  if (!row || !row.stale) return '';
  return row.text || '已过期 · 请重新生成';
}

// runText 是生成进度的展示文案。
//
// 不造百分比：服务端只给阶段与真实错误，页面就只显示阶段；
// 没有阶段时显示「生成中…」。
export function runText(status) {
  if (!status) return '';
  if (status.running) return status.stage || '生成中…';
  if (status.error) return status.error;
  return status.stage || '';
}

// aiDraftBlockedReason 说明现在为什么不能生成。
//
// 判据与接口一致：BRD 必须已确认、AD/AT 还要上游已确认、模型网关要配好。
// 返回空串表示可以生成；返回的每一句都能直接显示，不需要页面再拼。
//
// stateReady=false（还没读到 /api/state）时单独说「正在读取」，不能直接说
// 「未配置模型」——投影是异步到的，那样会把「还没读到」显示成「没有」。
export function aiDraftBlockedReason({ signed, canWrite, stateReady, modelConfigured, artifact, brd, versions, running }) {
  if (!signed) return '未签会话不能生成制品';
  if (!canWrite) return '当前会话没有写这份制品的权限';
  if (stateReady === false) return '正在读取单元现状…';
  if (running) return '正在生成，完成后再试';
  if (!modelConfigured) return '未配置 AI 模型网关，无法生成';
  if (!brd) return '还没有已确认的 BRD，不能生成';
  const accepted = (t) => {
    const line = (versions && versions[t]) || [];
    for (let i = line.length - 1; i >= 0; i -= 1) {
      if (line[i].st === 'accepted') return line[i].v;
    }
    return '';
  };
  if (artifact === 'ad' && !accepted('prd')) return '生成 AD 需要先有已确认的 PRD';
  if (artifact === 'at') {
    if (!accepted('prd')) return '生成 AT 需要先有已确认的 PRD';
    if (!accepted('ad')) return '生成 AT 还需要已确认的 AD';
  }
  return '';
}

// aiDraftBody 拼请求体：只带当前锁定的输入版本与可选补充要求。
//
// brdVersion 必填；AD / AT 带 prdVersion，AT 再带 adVersion。
// 版本一律取「已确认」的那一版，与接口的核对口径一致。
export function aiDraftBody({ artifact, confirmedBRD, versions, note }) {
  const accepted = (t) => {
    const line = (versions && versions[t]) || [];
    for (let i = line.length - 1; i >= 0; i -= 1) {
      if (line[i].st === 'accepted') return line[i].v;
    }
    return '';
  };
  const body = { brdVersion: confirmedBRD || '' };
  if (artifact === 'ad' || artifact === 'at') body.prdVersion = accepted('prd');
  if (artifact === 'at') body.adVersion = accepted('ad');
  const text = String(note || '').trim();
  if (text) body.note = text;
  return body;
}
