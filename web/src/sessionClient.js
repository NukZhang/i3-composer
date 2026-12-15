// sessionClient.js —— 对话工作台会话列表/控制接口与时区准确的时间格式化工具。
// 独立于 api.js 与 conversationBoard.js，避免跨任务改动公共模块。

export class SessionClientError extends Error {
  constructor(message, status, body) {
    super(message);
    this.status = status;
    this.httpStatus = status;
    this.body = body;
  }
}

async function sessionFetch(path, opts = {}) {
  const init = {
    cache: 'no-store',
    headers: { 'Content-Type': 'application/json', ...(opts.headers || {}) },
    ...opts,
  };
  const res = await fetch(path, init);
  const text = await res.text();
  let body = null;
  if (text) {
    try {
      body = JSON.parse(text);
    } catch {
      body = null;
    }
  }
  if (!res.ok) {
    throw new SessionClientError(
      (body && body.error) || `请求失败（HTTP ${res.status}）`,
      res.status,
      body,
    );
  }
  return body;
}

// 列出当前项目的历史 Super Agent 会话（后端已在 #IL26FD 提供 GET /api/sessions）。
export function listSessions({ project = '', limit = 30 } = {}, signal) {
  const qs = new URLSearchParams();
  if (project) qs.set('project', project);
  if (limit) qs.set('limit', String(limit));
  const suffix = qs.toString() ? `?${qs.toString()}` : '';
  return sessionFetch(`/api/sessions${suffix}`, { signal });
}

// 原生模式下创建会话（带 projectId 时直接创建项目协调会话，不带时创建自由会话）。
// agentId 是「正在跟谁说话」（Gitee #IL2RJ3）：只有不带 projectId 时才生效——
// 项目协调会话由 SuperAgent 独占，服务端会按绑定身份拒绝其它 Agent。
export function createNativeSession({ projectId = '', title = '', requestId = '', agentId = '' } = {}) {
  const body = {};
  if (projectId) body.projectId = projectId;
  if (title) body.title = title;
  if (requestId) body.requestId = requestId;
  if (agentId && !projectId) body.agentId = agentId;
  return sessionFetch('/api/sessions', {
    method: 'POST',
    body: JSON.stringify(body),
  });
}

// 通过会话直连入口发送消息（支持携带 pageContext 注入当前项目/单元/工作项上下文）。
export function sendDirectSessionMessage(sessionId, payload) {
  return sessionFetch(`/api/sessions/${encodeURIComponent(sessionId)}/messages`, {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

// 取消正在运行的会话轮次。
export function cancelSessionRun(sessionId) {
  return sessionFetch(`/api/sessions/${encodeURIComponent(sessionId)}/cancel`, {
    method: 'POST',
    body: JSON.stringify({}),
  });
}

// ---------- 时区校准与相对时间格式化 ----------
// 服务端事实时间戳为带 Z 的 RFC3339（UTC），而旧短戳（如 MM-DD HH:mm）由服务端
// time.Now().Format("01-02 15:04") 生成：在 UTC 容器内它其实是 UTC，在本地 UTC+8 进程内
// 它则是本地时间。通过同一条记录的 (RFC3339, 短戳) 样本即可判定服务端短戳是否处于 UTC，
// 避免在 UTC 容器 + UTC+8 浏览器组合下固定偏移 8 小时。

let detectedServerShortStampMode = null; // null | 'utc' | 'local'

function pad2(n) {
  return String(n).padStart(2, '0');
}

function parseShortParts(text, now) {
  const fullMatch = /^(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2})(?::(\d{2}))?$/.exec(text);
  if (fullMatch) {
    return {
      year: Number(fullMatch[1]),
      month: Number(fullMatch[2]),
      day: Number(fullMatch[3]),
      hour: Number(fullMatch[4]),
      minute: Number(fullMatch[5]),
      second: Number(fullMatch[6] || '0'),
      hasYear: true,
    };
  }
  const shortMatch = /^(\d{2})-(\d{2})[ T](\d{2}):(\d{2})(?::(\d{2}))?$/.exec(text);
  if (shortMatch) {
    return {
      year: new Date(now).getFullYear(),
      month: Number(shortMatch[1]),
      day: Number(shortMatch[2]),
      hour: Number(shortMatch[3]),
      minute: Number(shortMatch[4]),
      second: Number(shortMatch[5] || '0'),
      hasYear: false,
    };
  }
  return null;
}

function toEpoch(parts, asUTC, now) {
  const build = (y) => (asUTC
    ? Date.UTC(y, parts.month - 1, parts.day, parts.hour, parts.minute, parts.second)
    : new Date(y, parts.month - 1, parts.day, parts.hour, parts.minute, parts.second).getTime());
  let stamp = build(parts.year);
  // 跨年短戳：无年份且落到当前时间 24 小时以后，说明属于上一年。
  if (!parts.hasYear && Number.isFinite(stamp) && stamp > now + 24 * 3600 * 1000) {
    stamp = build(parts.year - 1);
  }
  return stamp;
}

// 利用同条事实/工作项中成对出现的 RFC3339 与无时区短戳自动校准服务端短戳时区。
export function detectServerStampTimezone(pairs, now = Date.now()) {
  if (!Array.isArray(pairs) || !pairs.length) return detectedServerShortStampMode;
  // 浏览器本身就在 UTC 时不需要区分。
  if (new Date(now).getTimezoneOffset() === 0) return detectedServerShortStampMode;
  for (const pair of pairs) {
    const iso = String(pair?.iso || '').trim();
    const short = String(pair?.short || '').trim();
    if (!iso || !short) continue;
    if (!/(?:Z|[+-]\d{2}:?\d{2})$/i.test(iso)) continue;
    const isoEpoch = Date.parse(iso);
    const parts = parseShortParts(short, isoEpoch || now);
    if (!Number.isFinite(isoEpoch) || !parts) continue;
    const utcEpoch = toEpoch(parts, true, isoEpoch);
    const localEpoch = toEpoch(parts, false, isoEpoch);
    const utcDiff = Math.abs(utcEpoch - isoEpoch);
    const localDiff = Math.abs(localEpoch - isoEpoch);
    if (utcDiff <= 2 * 60 * 1000 && localDiff > 30 * 60 * 1000) {
      detectedServerShortStampMode = 'utc';
      return detectedServerShortStampMode;
    }
    if (localDiff <= 2 * 60 * 1000 && utcDiff > 30 * 60 * 1000) {
      detectedServerShortStampMode = 'local';
      return detectedServerShortStampMode;
    }
  }
  return detectedServerShortStampMode;
}

export function parseServerTimestamp(at, now = Date.now(), { forceLocal = false } = {}) {
  const text = String(at || '').trim();
  if (!text || text === '判不了' || text === '—') return NaN;
  // 明确带时区后缀的 ISO-8601（如 2026-12-11T08:11:00Z 或 +08:00）：浏览器原生精确解析为 UTC 纪元。
  if (/^\d{4}-\d{2}-\d{2}T.*(?:Z|[+-]\d{2}:?\d{2})$/i.test(text)) {
    return Date.parse(text);
  }
  const parts = parseShortParts(text, now);
  if (parts) {
    const asUTC = !forceLocal && detectedServerShortStampMode === 'utc';
    return toEpoch(parts, asUTC, now);
  }
  // 其余可解析格式退回 Date.parse。
  const fallback = Date.parse(text);
  return Number.isFinite(fallback) ? fallback : NaN;
}

export function formatLocalTime(at, now = Date.now(), { withYear = false } = {}) {
  const text = String(at || '').trim();
  if (!text || text === '判不了') return text || '—';
  const stamp = parseServerTimestamp(text, now);
  if (!Number.isFinite(stamp)) return text;
  const d = new Date(stamp);
  const nowYear = new Date(now).getFullYear();
  const datePart = (withYear || d.getFullYear() !== nowYear)
    ? `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`
    : `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
  return `${datePart} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

export function formatRelativeTime(at, now = Date.now()) {
  const text = String(at || '').trim();
  if (!text || text === '判不了') return text || '—';
  const stamp = parseServerTimestamp(text, now);
  if (!Number.isFinite(stamp)) return text;
  const delta = now - stamp;
  // 轻微时钟漂移（5 分钟内的未来时间）视作「刚刚」，更远的直接展示本地格式化时间。
  if (delta < -5 * 60 * 1000) return formatLocalTime(text, now);
  if (delta < 60 * 1000) return '刚刚';
  if (delta < 3600 * 1000) return `${Math.floor(delta / 60000)} 分钟前`;
  if (delta < 24 * 3600 * 1000) return `${Math.floor(delta / 3600000)} 小时前`;
  if (delta < 7 * 24 * 3600 * 1000) return `${Math.floor(delta / 86400000)} 天前`;
  return formatLocalTime(text, now);
}

// 剥离历史会话摘要中的常见 Markdown 标记与换行，供左栏单/双行预览干净展示（#IL275V）。
// 同时处理后端截断产生的未闭合 ** / __ / ` 标记，保留标识符内的单个下划线（如 get_unit_state）。
export function plainSnippet(text) {
  const raw = String(text || '');
  if (!raw.trim()) return '';
  return raw
    .replace(/```[a-zA-Z0-9_-]*\s*/g, ' ')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/^\s*\|?[\s:-]+\|[\s|:-]*$/gm, ' ')
    .replace(/^\s*(?:#{1,6}\s+|>\s*|[-*+]\s+)/gm, '')
    .replace(/(\*\*|__|~~|`)/g, '')
    .replace(/\*([^*\n]+)\*/g, '$1')
    .replace(/\|/g, ' ')
    .replace(/[\r\n\t]+/g, ' ')
    .replace(/\s{2,}/g, ' ')
    .trim();
}
