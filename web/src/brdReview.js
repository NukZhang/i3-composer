// BRD 评审的展示层纯函数（Gitee #IL2RJ8）。
//
// 这里只做「把服务端结论摆成页面能读的样子」：分级徽标、条目分组、失效提示、
// 确认理由是否必填。判定本身（这一版有没有评审、评审是否失效、能不能确认）
// 永远以服务端投影与接口回执为准，前端不按「最新」猜。

export const BRD_VERDICTS = {
  pass: { text: '通过', tone: 't-ok' },
  suggest: { text: '有建议', tone: 't-warn' },
  block: { text: '有阻断项', tone: 't-err' },
};

export const BRD_REVIEW_CATEGORIES = [
  { key: 'completeness', label: '完备性缺项' },
  { key: 'conflict', label: '与现有系统的事实冲突' },
  { key: 'terminology', label: '术语与口径不一致' },
];

// 没接知识库时的固定说法。能力标志由服务端给出，页面照抄，不许自己编一句「已比对」。
export const BRD_KB_NOTICE = '未接知识库，未做跨系统比对';

// 评审范围的页面说法：服务端 scope 是稳定标识（document+repo / document+repo+kb），
// 页面把它翻成人话，方便人一眼看出这一轮到底比了什么。
export function brdReviewScopeText(scope) {
  switch (scope) {
    case 'document+repo':
      return '本轮范围：文档内完备性检查 + 仓库内已有 AD/Backlog 口径比对（未做跨系统比对）';
    case 'document+repo+kb':
      return '本轮范围：文档内完备性检查 + 仓库内已有 AD/Backlog 口径比对 + 知识库跨系统比对';
    default:
      return '';
  }
}

export function brdVerdictMeta(verdict) {
  return BRD_VERDICTS[verdict] || { text: '未评审', tone: 't-gray' };
}

// groupBRDReviewItems 把条目按三类分组；认不出的类别归到「其他」而不是丢掉，
// 否则页面上会少掉模型给出的意见。
export function groupBRDReviewItems(items) {
  const list = Array.isArray(items) ? items : [];
  const groups = BRD_REVIEW_CATEGORIES.map((c) => ({
    key: c.key,
    label: c.label,
    items: list.filter((it) => it && it.category === c.key),
  }));
  const known = new Set(groups.map((g) => g.key));
  const other = list.filter((it) => it && !known.has(it.category));
  if (other.length) groups.push({ key: 'other', label: '其他', items: other });
  return groups.filter((g) => g.items.length > 0);
}

// brdReviewHeadline 说明「这一版评审过没有、结论是什么、还作不作数」。
//
// stale 是服务端的读时判定：评审的版本不是当前最新版。此时旧结论原样展示，
// 但必须写明「需重评」，不能让人把它当成这一版的结论。
export function brdReviewHeadline({ review, stale, current, version } = {}) {
  if (!review) {
    return { text: '这一版还没有评审', tone: 't-gray', stale: false };
  }
  const meta = brdVerdictMeta(review.verdict);
  const reviewed = review.v || version || '';
  if (stale) {
    return {
      text: `需重评：上次评审的是 ${reviewed}，当前最新版本是 ${current || '—'}`,
      tone: 't-warn',
      stale: true,
      verdict: review.verdict,
      verdictText: meta.text,
    };
  }
  return {
    text: `已评审 ${reviewed}：${meta.text}（${(review.items || []).length} 条意见）`,
    tone: meta.tone,
    stale: false,
    verdict: review.verdict,
    verdictText: meta.text,
  };
}

// brdKnowledgeNotice 只输出服务端承认过的比对范围。knowledgeBase=false 时
// 一律写「未接知识库，未做跨系统比对」——这一条是这一版验收的硬要求。
export function brdKnowledgeNotice({ knowledgeBase, knowledgeNote } = {}) {
  if (knowledgeBase) {
    return { text: knowledgeNote || '已接入知识库，本轮做了跨系统比对', tone: 't-info', integrated: true };
  }
  const note = (knowledgeNote || '').includes('未做跨系统比对') ? knowledgeNote : BRD_KB_NOTICE;
  return { text: note, tone: 't-gray', integrated: false };
}

// brdConfirmNeedsReason：这一版评审结论是有阻断项时，确认必须写理由。
// 未评审、通过、有建议都不强制——评审只给意见，不能把确认卡死。
export function brdConfirmNeedsReason(review) {
  return !!review && review.verdict === 'block' && !review.stale;
}

// brdConfirmReasonError 与服务端的拒绝口径对齐：需要理由而没写，就别发请求。
export function brdConfirmReasonError(review, reason) {
  if (!brdConfirmNeedsReason(review)) return '';
  if (!String(reason || '').trim()) return '这一版评审结论为有阻断项，请填写确认理由';
  if ([...String(reason).trim()].length > 1000) return '确认理由不能超过 1000 字';
  return '';
}

// brdReviewCanRun：只有当前最新版本、正文未改动、且没有在跑的评审，才能发起评审。
// 对历史版本评审出来的意见没人会用，服务端也会拒。
export function brdReviewCanRun({ canEdit, dirty, running, version, current, hasText } = {}) {
  return !!(canEdit && !dirty && !running && version && version === current && hasText);
}