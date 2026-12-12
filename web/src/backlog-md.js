// backlog-md.js —— 本地 backlog.md 解析预览与标准模板生成。
//
// 解析规则与后端 internal/domain/backlog_import.go 保持一致：
// 预览阶段先在浏览器实时给出条数、校验提醒与增量 Diff，真正落账由后端复验。

export const MAX_BACKLOG_IMPORT_BYTES = 1024 * 1024;

const RE_HEADING = /^(#{2,4})\s+(.+)$/;
const RE_STORY = /^((?:US|ST)-[A-Za-z0-9]+(?:[_-][A-Za-z0-9]+)*)(?:\s*[:：—–-]\s*|\s+)(.+)$/i;
const RE_TASK = /^[-*]\s*(?:\[([ xX])\]\s*)?((?:T|TASK)-[A-Za-z0-9]+(?:[_-][A-Za-z0-9]+)*)(?:\s*[:：—–-]\s*|\s+)(.+)$/i;
const RE_OWNER = /@([A-Za-z0-9_-]{1,32})\s*$/;
const RE_POINTS = /\[(\d+)\s*(?:pt|点)?\]\s*$/i;
const RE_STORY_FIELD = /^[-*]?\s*(?:\*{1,2}|_{1,2})?\s*(验收口径|验收标准|验收条件|验收准则|AC|数据范围|涉及库表|库表范围|验收人|合规(?:背责)?人)\s*(?:\*{1,2}|_{1,2})?\s*[：:]\s*(?:\*{1,2}|_{1,2})?\s*(.*)$/i;
const RE_NUMBERED_AC = /^[-*]\s*(?:\*{1,2}|_{1,2})?\s*((?:AC|AT|TC)-[A-Za-z0-9]+(?:[_-][A-Za-z0-9]+)*)\s*(?:\*{1,2}|_{1,2})?\s*[：:\s]+(.+)$/i;
const RE_LIST_ITEM = /^(?:[-*+]\s+|\d+[.)、]\s+)(.+)$/;

function cleanHeadingText(raw) {
  return String(raw || '').trim().replace(/\*\*/g, '').replace(/__/g, '').trim();
}

function cleanScalarFieldValue(raw) {
  return String(raw || '').trim().replace(/^[*_`]+|[*_`]+$/g, '').trim();
}

function classifyStorySubheading(heading) {
  const h = String(heading || '').trim();
  const lower = h.toLowerCase();
  if (/验收口径|验收标准|验收条件|验收准则/.test(h) || lower.includes('acceptance') || lower === 'ac') {
    return 'accept';
  }
  if (/数据范围|涉及库表|库表范围|数据表/.test(h)) {
    return 'data';
  }
  if (/任务|拆解/.test(h) || lower.includes('task')) {
    return 'tasks';
  }
  return '';
}

function classifyStoryFieldLabel(label) {
  const l = String(label || '').trim().toLowerCase();
  if (['验收口径', '验收标准', '验收条件', '验收准则', 'ac'].includes(l)) return 'accept';
  if (['数据范围', '涉及库表', '库表范围'].includes(l)) return 'data';
  if (l === '验收人') return 'acceptBy';
  if (l === '合规人' || l === '合规背责人') return 'complyBy';
  return '';
}

export function splitDataScopeList(raw) {
  return String(raw || '')
    .split(/[\n,，、;；]/)
    .map((s) => s.trim().replace(/^[`*_]+|[`*_]+$/g, '').trim())
    .filter(Boolean);
}

function splitMeta(raw) {
  let rest = String(raw || '').trim();
  let pt = 0;
  let owner = '';
  for (let i = 0; i < 2; i += 1) {
    const om = !owner && rest.match(RE_OWNER);
    if (om) {
      owner = om[1].trim();
      rest = rest.slice(0, om.index).trim();
      continue;
    }
    const pm = !pt && rest.match(RE_POINTS);
    if (pm) {
      pt = Number(pm[1]) || 0;
      rest = rest.slice(0, pm.index).trim();
      continue;
    }
    break;
  }
  return { title: rest.slice(0, 120), pt, owner };
}

function sameList(a, b) {
  const la = Array.isArray(a) ? a : [];
  const lb = Array.isArray(b) ? b : [];
  return la.length === lb.length && la.every((v, idx) => v === lb[idx]);
}

export function parseBacklogMarkdown(md, existingItems = [], defaults = {}) {
  const normalized = String(md || '').replace(/^\ufeff/, '').replace(/\r\n/g, '\n');
  const lines = normalized.split('\n');
  const items = [];
  const errors = [];
  const warnings = [];
  const openQuestions = [];
  const seen = new Map();

  if (!normalized.trim()) {
    return {
      items,
      diff: [],
      errors: ['Markdown 内容为空，请先选择本地 backlog.md 文件或粘贴内容'],
      warnings,
      openQuestions,
      stories: 0,
      tasks: 0,
      looseTasks: 0,
      totalPt: 0,
      lines: lines.length,
    };
  }

  let currentStory = null;
  let currentStoryLevel = 0;
  let sectionField = '';
  let inlineField = '';
  let inHumanSection = false;
  let inOpenSection = false;
  let fence = '';

  lines.forEach((raw, idx) => {
    const lineNo = idx + 1;
    const line = raw.trim();
    if (fence) {
      if (line.startsWith(fence)) fence = '';
      return;
    }
    if (line.startsWith('```') || line.startsWith('~~~')) {
      fence = line.slice(0, 3);
      inlineField = '';
      return;
    }
    if (!line) {
      inlineField = '';
      return;
    }

    const hm = line.match(RE_HEADING);
    if (hm) {
      const level = hm[1].length;
      const heading = cleanHeadingText(hm[2]);
      inlineField = '';
      if (/人负责|独立任务|人工任务/.test(heading)) {
        currentStory = null;
        currentStoryLevel = 0;
        sectionField = '';
        inHumanSection = true;
        inOpenSection = false;
        return;
      }
      if (/待确认|开放问题/.test(heading)) {
        currentStory = null;
        currentStoryLevel = 0;
        sectionField = '';
        inHumanSection = false;
        inOpenSection = true;
        return;
      }
      const sm = heading.match(RE_STORY);
      if (sm) {
        inHumanSection = false;
        inOpenSection = false;
        sectionField = '';
        const id = sm[1].toUpperCase();
        const { title, pt, owner } = splitMeta(sm[2]);
        if (!title) {
          errors.push(`第 ${lineNo} 行：Story ${id} 缺少标题`);
          return;
        }
        if (seen.has(id)) {
          errors.push(`第 ${lineNo} 行：工作项编号 ${id} 重复（首次出现在第 ${seen.get(id)} 行）`);
          return;
        }
        seen.set(id, lineNo);
        if (!pt) warnings.push(`第 ${lineNo} 行：Story ${id} 未标注估算点数（如 [5pt]）`);
        const story = {
          id, kind: 'Story', parent: '', title, pt, owner, done: false,
          accept: [], data: [], acceptBy: '', complyBy: '', line: lineNo,
        };
        items.push(story);
        currentStory = story;
        currentStoryLevel = level;
        return;
      }
      if (currentStory && level > currentStoryLevel) {
        sectionField = classifyStorySubheading(heading);
        return;
      }
      currentStory = null;
      currentStoryLevel = 0;
      sectionField = '';
      inHumanSection = false;
      inOpenSection = false;
      return;
    }

    if (inOpenSection) {
      if (line.startsWith('- ') || line.startsWith('* ')) {
        const q = line.slice(2).trim();
        if (q) openQuestions.push(q);
      }
      return;
    }

    const tm = line.match(RE_TASK);
    if (tm) {
      inlineField = '';
      const done = Boolean(tm[1] && tm[1].toLowerCase() === 'x');
      const id = tm[2].toUpperCase();
      const { title, pt, owner } = splitMeta(tm[3]);
      if (!title) {
        errors.push(`第 ${lineNo} 行：Task ${id} 缺少标题`);
        return;
      }
      if (seen.has(id)) {
        errors.push(`第 ${lineNo} 行：工作项编号 ${id} 重复（首次出现在第 ${seen.get(id)} 行）`);
        return;
      }
      seen.set(id, lineNo);
      if (!owner) warnings.push(`第 ${lineNo} 行：Task ${id} 未指定负责人（导入后记为待认领）`);
      items.push({
        id,
        kind: 'Task',
        parent: !inHumanSection && currentStory ? currentStory.id : '',
        title,
        pt,
        owner,
        done,
        accept: [],
        data: [],
        acceptBy: '',
        complyBy: '',
        line: lineNo,
      });
      return;
    }

    if (currentStory) {
      const fm = line.match(RE_STORY_FIELD);
      if (fm) {
        const field = classifyStoryFieldLabel(fm[1]);
        const val = fm[2].trim();
        if (field === 'accept') {
          if (val) {
            currentStory.accept.push(val);
            inlineField = '';
          } else {
            inlineField = 'accept';
          }
        } else if (field === 'data') {
          if (val) {
            currentStory.data.push(...splitDataScopeList(val));
            inlineField = '';
          } else {
            inlineField = 'data';
          }
        } else if (field === 'acceptBy') {
          inlineField = '';
          const who = cleanScalarFieldValue(val);
          if (who) currentStory.acceptBy = who;
        } else if (field === 'complyBy') {
          inlineField = '';
          const who = cleanScalarFieldValue(val);
          if (who) currentStory.complyBy = who;
        }
        return;
      }

      const acm = line.match(RE_NUMBERED_AC);
      if (acm) {
        const acText = acm[2].trim();
        if (acText) currentStory.accept.push(`${acm[1].toUpperCase()}：${acText}`);
        return;
      }

      const activeField = inlineField || sectionField;
      if (activeField === 'accept' || activeField === 'data') {
        const bm = line.match(RE_LIST_ITEM);
        if (bm) {
          const itemText = bm[1].trim();
          if (itemText) {
            if (activeField === 'accept') currentStory.accept.push(itemText);
            else currentStory.data.push(...splitDataScopeList(itemText));
          }
          return;
        }
        inlineField = '';
        if (sectionField === 'accept' && !line.startsWith('>') && !line.startsWith('|')) {
          currentStory.accept.push(line);
          return;
        }
        if (sectionField === 'data' && !line.startsWith('>') && !line.startsWith('|')) {
          currentStory.data.push(...splitDataScopeList(line));
        }
      }
    }
  });

  if (!items.length && !errors.length) {
    warnings.push('未识别到 US-xx / T-xxx 工作项条目，仍可仅保存为 Backlog 文档草稿');
  }

  let stories = 0;
  let tasks = 0;
  let looseTasks = 0;
  let totalPt = 0;
  for (const it of items) {
    totalPt += it.pt || 0;
    if (it.kind === 'Story') {
      stories += 1;
      if (!it.accept.length) {
        warnings.push(`第 ${it.line} 行：Story ${it.id} 尚未填写「验收口径」（发起交付前准入需要补齐）`);
      }
    } else if (it.parent) {
      tasks += 1;
    } else {
      looseTasks += 1;
    }
  }
  if (openQuestions.length) {
    warnings.push(`文档包含 ${openQuestions.length} 条待确认事项，建议在发起交付前由 BA 裁决`);
  }

  const defaultData = Array.isArray(defaults?.defaultData)
    ? defaults.defaultData.map((s) => String(s || '').trim()).filter(Boolean)
    : [];
  const defaultAcceptBy = String(defaults?.defaultAcceptBy || '').trim();
  const defaultComplyBy = String(defaults?.defaultComplyBy || '').trim();

  const prevMap = new Map((existingItems || []).map((x) => [x.id, x]));
  const diff = items.map((it) => {
    const effData = it.kind === 'Story' && !it.data.length && defaultData.length ? defaultData : it.data;
    const effAcceptBy = it.kind === 'Story' && !it.acceptBy && defaultAcceptBy ? defaultAcceptBy : it.acceptBy;
    const effComplyBy = it.kind === 'Story' && !it.complyBy && defaultComplyBy ? defaultComplyBy : it.complyBy;
    const prev = prevMap.get(it.id);
    if (!prev) return { ...it, change: 'add' };
    const prevSt = prev.st || 'todo';
    const prevRun = prev.run || '';
    if (prevSt !== 'todo' || (prevRun && prevRun !== 'idea')) {
      return { ...it, change: 'keep' };
    }
    const prevTitle = prev.t ?? prev.title ?? '';
    const prevParent = prev.parent || '';
    const prevOwner = prev.owner || '';
    const prevAcceptBy = prev.acceptBy || '';
    const prevComplyBy = prev.complyBy || '';
    const modified = prevTitle !== it.title || (prev.pt || 0) !== (it.pt || 0)
      || prevOwner !== it.owner || prevParent !== it.parent
      || (it.accept.length > 0 && !sameList(prev.accept, it.accept))
      || (effData.length > 0 && !sameList(prev.data, effData))
      || (effAcceptBy !== '' && prevAcceptBy !== effAcceptBy)
      || (effComplyBy !== '' && prevComplyBy !== effComplyBy);
    return { ...it, change: modified ? 'update' : 'same' };
  });

  return {
    items,
    diff,
    errors,
    warnings,
    openQuestions,
    stories,
    tasks,
    looseTasks,
    totalPt,
    lines: lines.length,
  };
}

export function backlogTemplate(unitName) {
  const name = (unitName || '当前单元').trim();
  return `# ${name} · Backlog

> 编写说明：使用 \`## US-xx 标题 [点数pt] @负责人\` 定义 Story，使用 \`- [ ] T-xxx 标题 [点数pt] @负责人\` 定义子 Task。

## US-01 核心业务列表与查询 [5pt] @x-fe
- 验收口径：当用户按条件筛选列表时，则应返回准确结果且分页一致。
- 数据范围：biz_item.id, biz_item.status
- 验收人：BA 业务
- 合规背责人：SA 系统
- [ ] T-011 列表查询接口与聚合逻辑 [3pt] @x-fe
- [ ] T-012 列表页与筛选栏交互 [2pt] @x-ui

## US-02 业务流转与状态留痕 [5pt] @x-fe
- 验收口径：当用户提交状态变更时，则应幂等落账并记录操作人与时间。
- 数据范围：biz_item.status, biz_audit.log
- [ ] T-021 状态流转接口与幂等校验 [3pt] @x-fe
- [ ] T-022 回归测试用例 [2pt] @x-qa

## 人负责的任务（不挂在 Story 下）
- [ ] T-101 确认业务口径与边界规则 [2pt] @BA
- [ ] T-102 准备外部接口鉴权凭据 [1pt] @SA
`;
}

export function downloadBacklogTemplate(unitName) {
  const content = backlogTemplate(unitName);
  const blob = new Blob([content], { type: 'text/markdown;charset=utf-8' });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = 'backlog-template.md';
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}
