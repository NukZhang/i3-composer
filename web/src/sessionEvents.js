// sessionEvents.js —— 对话事件流里「系统消息」的展示口径（Gitee #IL4912）。
//
// 系统消息现在有两族：决策结论（#IL41ZH，kind=decision.*）与流水线终态
// （#IL4912，kind=item.run.verified / item.run.blocked）。两族的落账形状一样
// （speaker=system、弱化样式、不冒充用户发言），但标题必须分得开：把「机器跑完了」
// 标成「决策结论」，看的人会以为那是某个人点过的一次拍板。
//
// 判据只看服务端下发的 systemKind，不在页面上猜正文。

const SYSTEM_LABELS = {
  'item.run.verified': '系统 · 流水线跑完',
  'item.run.blocked': '系统 · 流水线受阻',
};

export const DEFAULT_SYSTEM_LABEL = '系统 · 决策结论';

// systemSpeakerLabel 给出 speaker=system 那一条的标题。
// 未知或缺失的出处一律回落到「决策结论」——旧账本里的系统消息本来就只有这一族。
export function systemSpeakerLabel(data) {
  const kind = data?.systemKind;
  return SYSTEM_LABELS[kind] || DEFAULT_SYSTEM_LABEL;
}
