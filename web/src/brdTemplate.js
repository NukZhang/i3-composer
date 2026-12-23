// BRD 标准模板解析与缺失提醒展示层纯函数（Gitee #IL5685）。
//
// 所有解析统计、缺失章节与诊断均由服务端（GET /api/brd 的 templateCheck 或 POST /api/brd/check）
// 计算下发，前端只做徽标、标签与提醒列表整理，不在前端硬编码后端诊断码。

export function brdTemplateBadge(report) {
  if (!report) {
    return { text: '未检查', tone: 't-gray' };
  }
  const missReq = Array.isArray(report.missingRequired) ? report.missingRequired : [];
  const missRec = Array.isArray(report.missingRecommended) ? report.missingRecommended : [];
  if (!report.ready) {
    return {
      text: missReq.length ? `缺少必需内容（${missReq.length} 项）` : '存在解析阻断',
      tone: 't-err',
    };
  }
  if (missRec.length > 0) {
    return {
      text: `建议补齐（缺 ${missRec.length} 项推荐内容）`,
      tone: 't-warn',
    };
  }
  if (report.complete) {
    return {
      text: report.pbcLocked ? '模板完整 · 已锁定 PBC' : '模板完整',
      tone: 't-ok',
    };
  }
  const alerts = brdTemplateAlertItems(report).filter((a) => a.tone !== 't-gray');
  if (alerts.length > 0) {
    return { text: `存在解析提醒（${alerts.length} 条）`, tone: 't-warn' };
  }
  return { text: report.pbcLocked ? '模板完整 · 已锁定 PBC' : '模板完整', tone: 't-ok' };
}

export function brdTemplateSectionTone(sec) {
  if (!sec) return 't-gray';
  if (sec.status === 'ok') return 't-ok';
  if (sec.status === 'optional_missing') return 't-gray';
  return sec.level === 'required' ? 't-err' : 't-warn';
}

export function brdTemplateSectionLabel(sec) {
  if (!sec) return '判不了';
  if (sec.status === 'ok') return `已识别 ${sec.count || 0}`;
  if (sec.status === 'optional_missing') return '未填写（可选）';
  if (sec.status === 'empty') return sec.level === 'required' ? '为空或格式不符（必需）' : '为空或格式不符（推荐）';
  return sec.level === 'required' ? '缺失（必需）' : '缺失（推荐）';
}

export function brdTemplateCountSummary(report) {
  const c = report?.counts;
  if (!c) return '';
  return [
    `角色 ${c.actors || 0}`,
    `外部系统/端 ${c.externalSystems || 0}`,
    `锁定 PBC ${c.pbcBoundaries || 0}`,
    `需求 ${c.requirements || 0}`,
    `场景 ${c.scenarios || 0}`,
    `规则 ${c.businessRules || 0}`,
    `待确认 ${c.openQuestions || 0}`,
  ].join(' · ');
}

// brdTemplateAlertItems 整理「明确缺失与格式提醒」列表：
// 1. 先列出缺失/为空/可选未填的标准章节（含具体修复建议）；
// 2. 再附上路径未在缺失章节列表重复出现过的解析诊断（如角色歧义、未登记执行者、未知章节、来源异常等）。
export function brdTemplateAlertItems(report) {
  if (!report) return [];
  const items = [];
  const sections = Array.isArray(report.sections) ? report.sections : [];
  const coveredPaths = new Set();
  for (const sec of sections) {
    if (!sec || sec.status === 'ok') continue;
    if (sec.key) coveredPaths.add(sec.key);
    const tone = sec.status === 'optional_missing'
      ? 't-gray'
      : (sec.level === 'required' ? 't-err' : 't-warn');
    items.push({
      key: 'sec-' + sec.key,
      tone,
      badge: brdTemplateSectionLabel(sec),
      title: `${sec.title}（${sec.heading}）`,
      text: sec.message || '',
      guidance: sec.guidance || '',
    });
  }
  const issues = Array.isArray(report.issues) ? report.issues : [];
  for (let i = 0; i < issues.length; i++) {
    const it = issues[i];
    if (!it || coveredPaths.has(it.path)) continue;
    const tone = it.severity === 'block' ? 't-err' : 't-warn';
    items.push({
      key: `iss-${it.code || 'x'}-${i}`,
      tone,
      badge: it.code || '提示',
      title: it.path || '解析提醒',
      text: it.text || '',
      guidance: it.hint || '',
    });
  }
  return items;
}
