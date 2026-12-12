// User Story DAG 依赖编排、波次分层与 Merge Queue 状态派生纯函数（#IL2A4A）。
// 所有函数保持无副作用与零 DOM 依赖，便于在 Node 单测与 Vue 组件中直接复用。

import { isBacklogItemMutable } from './derive.js';

export const DEFAULT_MAX_PARALLEL = 3;
export const MIN_MAX_PARALLEL = 1;
export const MAX_MAX_PARALLEL = 5;

const EMPTY_PLACEHOLDERS = new Set(['-', '—', '无', 'none', 'n/a', 'null']);

// Merge Queue 状态徽标映射：与 Phase 2B（#IL2A49）、#IL2AFA 及 #IL2AG0 后端状态机严格对齐。
export const MERGE_QUEUE_STATUS_MAP = Object.freeze({
  running: Object.freeze({
    status: 'running',
    label: '执行中',
    tone: 't-info',
    canTriggerMerge: false,
    actionLabel: '',
  }),
  reworking: Object.freeze({
    status: 'reworking',
    label: 'AI 自动修复中',
    tone: 't-warn',
    canTriggerMerge: false,
    actionLabel: '',
  }),
  queued: Object.freeze({
    status: 'queued',
    label: '排队中',
    tone: 't-gray',
    canTriggerMerge: false,
    actionLabel: '',
  }),
  rebasing: Object.freeze({
    status: 'rebasing',
    label: 'Rebase 中',
    tone: 't-info',
    canTriggerMerge: false,
    actionLabel: '',
  }),
  testing: Object.freeze({
    status: 'testing',
    label: '复测中',
    tone: 't-info',
    canTriggerMerge: false,
    actionLabel: '',
  }),
  awaiting_approval: Object.freeze({
    status: 'awaiting_approval',
    label: '待审批合入',
    tone: 't-warn',
    canTriggerMerge: true,
    actionLabel: '合入 main',
  }),
  merging: Object.freeze({
    status: 'merging',
    label: '合入中',
    tone: 't-info',
    canTriggerMerge: false,
    actionLabel: '',
  }),
  merged: Object.freeze({
    status: 'merged',
    label: '已合入 main',
    tone: 't-ok',
    canTriggerMerge: false,
    actionLabel: '',
  }),
  conflict: Object.freeze({
    status: 'conflict',
    label: '冲突待处理',
    tone: 't-err',
    canTriggerMerge: true,
    actionLabel: '重试合并',
  }),
  failed: Object.freeze({
    status: 'failed',
    label: '合入失败',
    tone: 't-err',
    canTriggerMerge: false,
    actionLabel: '',
  }),
});

/**
 * 解析前置依赖输入：支持中英文逗号、顿号、分号、空格与换行分隔，
 * 自动大小写无关去重，并剔除指向自身的自引用。
 *
 * @param {string|string[]|null|undefined} raw
 * @param {string} [selfId]
 * @param {string[]|null} [knownIds] 可选同单元已知 Story ID 列表，用于还原规范大小写
 * @returns {string[]}
 */
export function parseDependsOnInput(raw, selfId = '', knownIds = null) {
  const chunks = Array.isArray(raw)
    ? raw.flatMap((entry) => String(entry ?? '').split(/[,，、;；\s]+/))
    : String(raw ?? '').split(/[,，、;；\s]+/);

  const selfUpper = String(selfId || '').trim().toUpperCase();
  const knownByUpper = new Map();
  if (Array.isArray(knownIds)) {
    for (const kid of knownIds) {
      const clean = String(kid || '').trim();
      if (clean && !knownByUpper.has(clean.toUpperCase())) {
        knownByUpper.set(clean.toUpperCase(), clean);
      }
    }
  }

  const seen = new Set();
  const out = [];
  for (const part of chunks) {
    const token = String(part || '').trim();
    if (!token || EMPTY_PLACEHOLDERS.has(token.toLowerCase())) continue;
    const upper = token.toUpperCase();
    if (selfUpper && upper === selfUpper) continue;
    if (seen.has(upper)) continue;
    seen.add(upper);
    if (knownByUpper.has(upper)) {
      out.push(knownByUpper.get(upper));
    } else if (/^us-[a-z0-9-]+$/i.test(token)) {
      out.push(upper);
    } else {
      out.push(token);
    }
  }
  return out;
}

/**
 * 将前置依赖列表格式化为逗号分隔文本（如 `US-13, US-14`）。
 */
export function formatDependsOnInput(deps, selfId = '') {
  return parseDependsOnInput(deps, selfId).join(', ');
}

/**
 * 在编辑弹窗中快捷勾选/取消勾选一个同单元 Story 依赖并返回格式化文本。
 */
export function toggleDependsOnId(raw, targetId, selfId = '', knownIds = null) {
  const cleanTarget = String(targetId || '').trim();
  const current = parseDependsOnInput(raw, selfId, knownIds);
  if (!cleanTarget) return current.join(', ');
  const targetUpper = cleanTarget.toUpperCase();
  if (selfId && targetUpper === String(selfId).trim().toUpperCase()) {
    return current.join(', ');
  }
  const idx = current.findIndex((id) => id.toUpperCase() === targetUpper);
  if (idx >= 0) {
    current.splice(idx, 1);
  } else {
    current.push(cleanTarget);
  }
  return current.join(', ');
}

/**
 * 构造 Backlog 行内紧凑依赖徽标文案，超出显示条数时用 `+N` 收敛防止横向溢出。
 */
export function formatDependsOnBadge(deps, maxVisible = 2) {
  const items = parseDependsOnInput(deps);
  if (!items.length) return { text: '', title: '', items: [] };
  const limit = Math.max(1, Number(maxVisible) || 2);
  const visible = items.slice(0, limit);
  const extra = items.length - visible.length;
  const text = `依赖 ${visible.join(', ')}${extra > 0 ? ` +${extra}` : ''}`;
  return {
    text,
    title: `前置依赖：${items.join(', ')}`,
    items,
  };
}

/**
 * 规范化合入策略（默认全自动合入 main）。
 */
export function normalizeMergeMode(mode) {
  return String(mode || '').trim().toLowerCase() === 'manual' ? 'manual' : 'auto';
}

export function mergeModeMeta(mode) {
  const normalized = normalizeMergeMode(mode);
  if (normalized === 'manual') {
    return {
      mode: 'manual',
      label: '人工审批合并',
      shortLabel: '人工审批合并',
      nextMode: 'auto',
      tone: 't-warn',
      desc: 'PR 就绪后停留在「待审批合入」，需人工点击合入 main',
    };
  }
  return {
    mode: 'auto',
    label: '全自动合入 main',
    shortLabel: '全自动合入 main',
    nextMode: 'manual',
    tone: 't-ok',
    desc: '测试绿 + AI 评审通过 + Rebase 干净即自动 squash 合入 main 并清理分支',
  };
}

/**
 * 规范化无人干预自动修复开关（默认开启 true，仅显式 false 时关闭）。
 */
export function normalizeAutoRework(value) {
  return value === false ? false : true;
}

export function autoReworkMeta(enabled) {
  const on = normalizeAutoRework(enabled);
  if (!on) {
    return {
      enabled: false,
      label: '自动 AI 修复：已关闭',
      shortLabel: '自动 AI 修复：关',
      nextEnabled: true,
      tone: 't-gray',
      desc: 'AI 代码评审需修改时暂停，等待人工介入查看 review.md',
    };
  }
  return {
    enabled: true,
    label: '自动 AI 修复：已开启',
    shortLabel: '自动 AI 修复',
    nextEnabled: false,
    tone: 't-ok',
    desc: '无人干预：AI 评审需修改时自动改码、跑测并复审（最多 3 轮），通过后直达人工最终验证',
  };
}

/**
 * 映射 Merge Queue 单条记录的状态徽标、色调及是否允许人工触发合并/重试。
 */
export function mergeQueueStatusMeta(status) {
  const key = String(status || '').trim().toLowerCase();
  if (Object.hasOwn(MERGE_QUEUE_STATUS_MAP, key)) {
    return MERGE_QUEUE_STATUS_MAP[key];
  }
  return {
    status: key || 'unknown',
    label: key ? `状态：${key}` : '排队中',
    tone: 't-gray',
    canTriggerMerge: false,
    actionLabel: '',
  };
}

/**
 * 将后端返回的 Merge Queue 记录规范化为统一结构，兼容字段别名。
 */
export function normalizeMergeQueueEntry(raw) {
  if (!raw || typeof raw !== 'object') return null;
  const storyId = String(raw.storyId || raw.itemId || raw.id || '').trim();
  if (!storyId) return null;
  const status = String(raw.status || raw.state || 'queued').trim().toLowerCase();
  const hasExplicitBranch = Object.hasOwn(raw, 'branch') || Object.hasOwn(raw, 'headBranch');
  const branch = hasExplicitBranch
    ? String(raw.branch ?? raw.headBranch ?? '').trim()
    : `i3/story/${storyId}`;
  const worktreePath = String(raw.worktreePath || '').trim();
  const prUrl = String(raw.prUrl || raw.reviewUrl || raw.webUrl || raw.url || '').trim();
  const prNumber = raw.prNumber ?? raw.reviewNumber ?? raw.number ?? '';
  const conflictFiles = Array.isArray(raw.conflictFiles)
    ? raw.conflictFiles.map((f) => String(f || '').trim()).filter(Boolean)
    : (Array.isArray(raw.conflicts) ? raw.conflicts.map((f) => String(f || '').trim()).filter(Boolean) : []);
  const error = String(raw.error || raw.reason || raw.message || '').trim();
  const mergeCommit = String(raw.mergeCommit || raw.mergeCommitSha || raw.commit || '').trim();
  const updatedAt = String(raw.updatedAt || raw.at || '').trim();
  const meta = mergeQueueStatusMeta(status);
  return {
    storyId,
    branch,
    worktreePath,
    status: meta.status,
    meta,
    prUrl,
    prNumber: prNumber === '' || prNumber === null || prNumber === undefined ? '' : String(prNumber),
    conflictFiles,
    error,
    mergeCommit,
    updatedAt,
  };
}

export function normalizeMergeQueue(list) {
  if (!Array.isArray(list)) return [];
  return list.map(normalizeMergeQueueEntry).filter(Boolean);
}

/**
 * 构建 Story ID → Merge Queue 规范化记录索引。
 */
export function indexMergeQueueByStory(list) {
  const index = Object.create(null);
  for (const entry of normalizeMergeQueue(list)) {
    index[entry.storyId] = entry;
    const upper = entry.storyId.toUpperCase();
    if (!index[upper]) index[upper] = entry;
  }
  return index;
}

export function findMergeQueueEntry(index, storyId) {
  if (!index || !storyId) return null;
  const key = String(storyId).trim();
  return index[key] || index[key.toUpperCase()] || null;
}

/**
 * 判断单条 Story 在前端投影中是否已处于完成态（与后端 storyItemIsDone 口径保持一致）：
 * 已打 tag、或 run 为 waiting / verified / tagged / published，或在非运行/非阻断态下 st === 'done'。
 */
export function isStoryItemDone(item) {
  if (!item || typeof item !== 'object') return false;
  if (String(item.tag || '').trim() !== '') return true;
  const run = String(item.run || '').trim().toLowerCase();
  if (run === 'waiting' || run === 'verified' || run === 'tagged' || run === 'published') {
    return true;
  }
  if (run === '' || run === 'idea') {
    return String(item.st || '').trim().toLowerCase() === 'done';
  }
  return false;
}

/**
 * 过滤 DAG 分析返回的 missingDeps 告警行（纵深防御 #IL2D9H）：
 * 若某前置依赖 ID 在当前单元 Story 列表中已处于完成态，不将其视为缺失前置依赖；
 * 仅保留未完成或账本中不存在的依赖，避免编排弹窗误报黄色缺失告警。
 */
export function filterMissingDepEntries(missingDeps, unitItems = []) {
  if (!missingDeps || typeof missingDeps !== 'object') return [];
  const doneUpper = new Set();
  if (Array.isArray(unitItems)) {
    for (const it of unitItems) {
      if (!it || !it.id) continue;
      if (it.kind && String(it.kind).trim().toLowerCase() !== 'story') continue;
      if (isStoryItemDone(it)) {
        doneUpper.add(String(it.id).trim().toUpperCase());
      }
    }
  }
  const rows = [];
  for (const [storyId, deps] of Object.entries(missingDeps)) {
    if (!Array.isArray(deps) || !deps.length) continue;
    const unresolved = deps
      .map((dep) => String(dep || '').trim())
      .filter((dep) => dep && !doneUpper.has(dep.toUpperCase()));
    if (unresolved.length) {
      rows.push({ storyId, deps: unresolved });
    }
  }
  return rows;
}

/**
 * 判断某条 Merge Queue 记录是否为已过期的无 PR「合入失败」残留（#IL2D9H）：
 * 当对应 Story 已进入待打 tag / 已验证 / 已打 tag / 已发布等完成态，
 * 且该记录既无有效 PR 链接/编号也无冲突文件清单时，不再展示误导性的红色「合入失败」徽标。
 */
export function isStaleFailedMergeEntry(entry, storyItem) {
  if (!entry || entry.status !== 'failed') return false;
  const hasPR = Boolean(String(entry.prUrl || '').trim())
    || (String(entry.prNumber || '').trim() !== '' && Number(entry.prNumber) > 0);
  const hasConflicts = Array.isArray(entry.conflictFiles) && entry.conflictFiles.length > 0;
  if (hasPR || hasConflicts) return false;
  return isStoryItemDone(storyItem);
}

/**
 * 规范化 Merge Queue 列表并隐藏针对已完成 Story 的过期无 PR「合入失败」条目。
 */
export function filterVisibleMergeQueue(list, unitItems = []) {
  const itemByUpper = new Map();
  if (Array.isArray(unitItems)) {
    for (const it of unitItems) {
      if (it && it.id) itemByUpper.set(String(it.id).trim().toUpperCase(), it);
    }
  }
  return normalizeMergeQueue(list).filter((entry) => {
    const story = itemByUpper.get(entry.storyId.toUpperCase()) || null;
    return !isStaleFailedMergeEntry(entry, story);
  });
}

/**
 * 约束并发上限到 1~5 区间，默认 3。
 */
export function clampMaxParallel(value, fallback = DEFAULT_MAX_PARALLEL) {
  const num = Number(value);
  if (!Number.isFinite(num)) return fallback;
  const rounded = Math.trunc(num);
  if (rounded < MIN_MAX_PARALLEL) return MIN_MAX_PARALLEL;
  if (rounded > MAX_MAX_PARALLEL) return MAX_MAX_PARALLEL;
  return rounded;
}

/**
 * 生成拓扑波次标题文案。
 */
export function waveHeading(waveIndex) {
  const n = Math.max(1, Math.trunc(Number(waveIndex) || 1));
  const detail = n === 1
    ? '立即独立 Worktree 并行'
    : '等待前置合入 main 后自动接续';
  return {
    index: n,
    label: `Wave ${n}`,
    detail,
    heading: `Wave ${n} · ${detail}`,
  };
}

/**
 * 将后端 StoryDAGPlan 的 waves 映射为可视化分组，补齐节点标题与显式依赖列表。
 */
export function buildWaveGroups(plan, itemLookup = null) {
  if (!plan || !Array.isArray(plan.waves) || !plan.waves.length) return [];

  const nodeByUpper = new Map();
  if (Array.isArray(plan.nodes)) {
    for (const node of plan.nodes) {
      if (node && node.id) nodeByUpper.set(String(node.id).toUpperCase(), node);
    }
  }

  const itemByUpper = new Map();
  if (Array.isArray(itemLookup)) {
    for (const it of itemLookup) {
      if (it && it.id) itemByUpper.set(String(it.id).toUpperCase(), it);
    }
  } else if (itemLookup && typeof itemLookup === 'object') {
    for (const [k, v] of Object.entries(itemLookup)) {
      if (v && v.id) itemByUpper.set(String(v.id).toUpperCase(), v);
      else if (k) itemByUpper.set(String(k).toUpperCase(), v);
    }
  }

  return plan.waves
    .filter((ids) => Array.isArray(ids) && ids.length > 0)
    .map((ids, idx) => {
      const meta = waveHeading(idx + 1);
      const stories = ids.map((rawId) => {
        const id = String(rawId || '').trim();
        const upper = id.toUpperCase();
        const node = nodeByUpper.get(upper) || null;
        const item = itemByUpper.get(upper) || null;
        const dependsOn = parseDependsOnInput(node?.dependsOn || item?.dependsOn || [], id);
        return {
          id: node?.id || item?.id || id,
          title: String(node?.title || item?.t || item?.title || '').trim(),
          dependsOn,
          data: Array.isArray(node?.data) ? node.data : (Array.isArray(item?.data) ? item.data : []),
          done: Boolean(node?.done),
          running: Boolean(node?.running),
          status: String(node?.status || '').trim(),
        };
      });
      return {
        ...meta,
        storyIds: stories.map((s) => s.id),
        stories,
      };
    });
}

/**
 * 筛选当前单元中可勾选批量并行交付的「未开始 Story」列表。
 * 复用 derive.js 的 isBacklogItemMutable，与后端 ItemSelfUnstarted + 父子联动口径一致。
 */
export function getSelectableUnstartedStories(items, allItems = items) {
  if (!Array.isArray(items) || !items.length) return [];
  const scope = Array.isArray(allItems) && allItems.length ? allItems : items;
  return items.filter((item) => item && item.kind === 'Story' && isBacklogItemMutable(item, scope));
}

/**
 * 映射 Story DAG 批次整体状态徽标。
 */
export function batchStatusMeta(status) {
  switch (String(status || '').trim().toLowerCase()) {
    case 'running':
      return { status: 'running', label: '执行中', tone: 't-info' };
    case 'completed':
      return { status: 'completed', label: '已完成', tone: 't-ok' };
    case 'blocked':
      return { status: 'blocked', label: '已受阻', tone: 't-err' };
    default:
      return { status: 'idle', label: '空闲', tone: 't-gray' };
  }
}

/**
 * 将活跃批次的 startedIds / queuedIds / completedIds / blockedIds 拆解为紧凑分组列表，
 * 供弹窗直观展示每条 Story 的当前归属。
 */
export function buildBatchStoryGroups(batch) {
  if (!batch || typeof batch !== 'object') return [];
  const cleanIds = (list) => (Array.isArray(list)
    ? list.map((id) => String(id || '').trim()).filter(Boolean)
    : []);
  return [
    { key: 'started', label: '进行中', tone: 't-info', ids: cleanIds(batch.startedIds) },
    { key: 'queued', label: '排队中', tone: 't-gray', ids: cleanIds(batch.queuedIds) },
    { key: 'completed', label: '已完成', tone: 't-ok', ids: cleanIds(batch.completedIds) },
    { key: 'blocked', label: '受阻', tone: 't-err', ids: cleanIds(batch.blockedIds) },
  ].filter((g) => g.ids.length > 0);
}

/**
 * 判断错误是否为旧后端尚未提供 Story DAG 接口（404/405/501），用于静默降级不报红错。
 */
export function isStoryDagUnsupportedError(err) {
  const status = Number(err?.status || err?.httpStatus || 0);
  return status === 404 || status === 405 || status === 501;
}
