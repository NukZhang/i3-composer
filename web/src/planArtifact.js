// 方案页 PRD / AT 工具栏与 AT 实时解析状态徽标纯函数（Gitee #IL5X7M）。

/**
 * 拼出统一标准模板下载链接（GET /api/templates/{kind}）。
 */
export function templateDownloadHref(artifact, name = '') {
  const kind = String(artifact || '').trim().toLowerCase();
  if (kind !== 'brd' && kind !== 'prd' && kind !== 'at') return '';
  const trimmed = String(name || '').trim();
  if (!trimmed) return `/api/templates/${kind}`;
  const param = kind === 'brd' ? 'projectName' : 'unitName';
  return `/api/templates/${kind}?${param}=${encodeURIComponent(trimmed)}`;
}

/**
 * 方案页是否展示「接受此草稿」按钮。
 * 仅对已签名且具备写权限的角色、选中 PRD 或 AT、非历史阅读态、且最新版本处于 draft 状态时展示。
 */
export function canShowAcceptDraft({ signed, canWrite, artifact, reading, latest } = {}) {
  const art = String(artifact || '').trim().toLowerCase();
  if (!signed || !canWrite) return false;
  if (art !== 'prd' && art !== 'at') return false;
  if (reading) return false;
  return Boolean(latest && latest.v && latest.st === 'draft');
}

/**
 * 「接受此草稿」按钮不可点击时的明确原因；空串表示可点。
 * 两段式 AD 流程中，接受 AT 仅要求已有已接受的 PRD（不再要求先有已接受的 AD）。
 */
export function acceptDraftDisabledReason({ dirty, accepting, artifact, prdAccepted } = {}) {
  if (accepting) return '正在接受当前草稿…';
  if (dirty) return '当前编辑器有未保存修改，请先「保存草稿」后再接受';
  if (String(artifact || '').trim().toLowerCase() === 'at' && prdAccepted === false) {
    return '接受 AT 之前需要先有已接受的 PRD，请先在 PRD 页接受草稿';
  }
  return '';
}

function compactIssueHint(issue) {
  if (!issue) return '';
  const text = String(issue.text || '').trim();
  if (!text) return '';
  // 取分号/句号前最核心的一句，控制徽标保持单行紧凑
  const firstClause = text.split(/[；;。]/)[0].trim();
  if (firstClause.length <= 36) return firstClause;
  return firstClause.slice(0, 35) + '…';
}

/**
 * 将后端 POST /api/artifacts/at/check（domain.AnalyzeATTemplate）的报告规整为顶部紧凑状态徽标模型。
 */
export function summarizeATCheck(report) {
  if (!report || typeof report !== 'object') {
    return {
      state: 'idle',
      tone: 't-gray',
      text: '',
      count: 0,
      blockingCount: 0,
      issues: [],
      blocking: [],
      warnings: [],
    };
  }
  const issues = Array.isArray(report.issues) ? report.issues : [];
  const blocking = issues.filter((i) => i && i.severity === 'block');
  const warnings = issues.filter((i) => i && i.severity !== 'block');
  const checks = Number(report.counts?.checks || 0);

  if (report.ready && checks > 0) {
    return {
      state: 'ok',
      tone: 't-ok',
      text: `✓ 已识别 ${checks} 条可用验收用例`,
      count: checks,
      blockingCount: 0,
      issues,
      blocking,
      warnings,
      format: report.format || '',
    };
  }

  const blockCount = blocking.length || (checks === 0 ? Math.max(issues.length, 1) : issues.length);
  const lead = compactIssueHint(blocking[0] || warnings[0]);
  const detail = lead ? `（${lead}）` : '';
  return {
    state: 'blocked',
    tone: 't-err',
    text: `⚠ 验收解析未通过：共 ${blockCount} 项阻断${detail}`,
    count: checks,
    blockingCount: blockCount,
    issues,
    blocking,
    warnings,
    format: report.format || '',
  };
}
