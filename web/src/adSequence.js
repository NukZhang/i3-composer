// 时序图模型（Gitee #IL4IG5）：把系统层 / 域内层时序消息解析为可画图的参与者与消息。
// 每条消息映射到契约里的接口或事件，并沿 traceLinks 找可追溯 AT；找不到映射就标 missing，
// 不补造链路。

function listOf(v) {
  return Array.isArray(v) ? v : [];
}

function normAPI(method, path) {
  const m = String(method || '').trim().toUpperCase();
  const p = String(path || '').trim();
  return m && p ? `${m} ${p}` : '';
}

function splitRef(ref) {
  const s = String(ref || '').trim().replace(/^`|`$/g, '');
  const parts = s.split(/\s+/).filter(Boolean);
  if (parts.length >= 2) return normAPI(parts[0], parts.slice(1).join(' '));
  return s;
}

export function designNameMaps(design) {
  const names = new Map();
  const kinds = new Map();
  const add = (list, kind) => {
    for (const x of listOf(list)) {
      if (!x || !x.id) continue;
      names.set(x.id, x.name || x.id);
      kinds.set(x.id, kind);
    }
  };
  add(design && design.components, 'service');
  add(design && design.pbcs, 'pbc');
  add(design && design.actors, 'actor');
  add(design && design.datastores, 'datastore');
  add(design && design.middleware, 'middleware');
  add(design && design.aggregates, 'aggregate');
  return { names, kinds };
}

export function findMessageObject(design, ref) {
  const raw = String(ref || '').trim();
  if (!design || !raw) return { missing: true, reason: raw ? '没有结构化契约，无法映射' : '消息没有登记接口或事件引用' };
  const norm = splitRef(raw);
  const api = listOf(design.apis).find((a) => a && (
    normAPI(a.method, a.path) === norm || String(a.name || '').trim() === raw || String(a.id || '') === raw
  ));
  if (api) return { missing: false, objectType: 'api', objectId: api.id || '', objectName: api.name || `${api.method} ${api.path}` };
  const ev = listOf(design.events).find((e) => e && (
    String(e.topic || '').trim() === raw || String(e.name || '').trim() === raw || String(e.id || '') === raw
  ));
  if (ev) return { missing: false, objectType: 'event', objectId: ev.id || '', objectName: ev.name || ev.topic || ev.id };
  return { missing: true, reason: `契约里找不到引用「${raw}」对应的接口或事件` };
}

export function traceATsFor(design, objectType, objectId) {
  if (!design || !objectId) return [];
  const names = new Map(listOf(design.acceptanceScenarios).map((s) => [s.id, s.name || s.id]));
  const seen = new Set();
  const out = [];
  const add = (id) => {
    if (!id || seen.has(id)) return;
    seen.add(id);
    out.push({ id, name: names.get(id) || id });
  };
  for (const l of listOf(design.traceLinks)) {
    if (!l) continue;
    if (l.fromType === 'acceptanceScenario' && l.toType === objectType && l.toId === objectId) add(l.fromId);
    if (l.toType === 'acceptanceScenario' && l.fromType === objectType && l.fromId === objectId) add(l.toId);
  }
  if (objectType === 'event' && !out.length) {
    const aggregates = new Set(listOf(design.traceLinks)
      .filter((l) => l && l.fromType === 'event' && l.fromId === objectId && l.toType === 'aggregate' && l.toId)
      .map((l) => l.toId));
    for (const l of listOf(design.traceLinks)) {
      if (!l) continue;
      if (l.fromType === 'acceptanceScenario' && l.toType === 'aggregate' && aggregates.has(l.toId)) add(l.fromId);
      if (l.toType === 'acceptanceScenario' && l.fromType === 'aggregate' && aggregates.has(l.fromId)) add(l.toId);
    }
  }
  out.sort((a, b) => a.id.localeCompare(b.id));
  return out;
}

export function branchIsFailure(branch) {
  return /拒绝|失败|保护|异常|错误|超限|不满足|冲突/.test(String(branch || ''));
}

// pbcSequenceModel 用本地设计视图解析域内时序（或系统层时序）。
export function pbcSequenceModel(seq, view, opts = {}) {
  const design = (view && view.design) || null;
  const maps = designNameMaps(design);
  const names = new Map(maps.names);
  const kinds = new Map(maps.kinds);
  if (opts.names) for (const [k, v] of Object.entries(opts.names)) names.set(k, v);
  const messages = listOf(seq && seq.messages).map((m, i) => {
    const resolved = findMessageObject(design, m.ref);
    const ats = resolved.missing ? [] : traceATsFor(design, resolved.objectType, resolved.objectId);
    return {
      index: i,
      id: m.id || `msg-${i}`,
      from: m.from || '',
      to: m.to || '',
      fromName: names.get(m.from) || m.from || '—',
      toName: names.get(m.to) || m.to || '—',
      kind: m.kind === 'async' ? 'async' : 'sync',
      ref: m.ref || '',
      branch: m.branch || '',
      failureBranch: branchIsFailure(m.branch),
      missing: resolved.missing,
      missingReason: resolved.reason || '',
      objectType: resolved.objectType || '',
      objectId: resolved.objectId || '',
      objectName: resolved.objectName || '',
      ats,
    };
  });
  return buildModel(messages, names, kinds, design);
}

// overviewSequenceModel 使用整体 AD 响应里服务端解析好的 message details。
export function overviewSequenceModel(seq) {
  const names = new Map(Object.entries((seq && seq.names) || {}));
  const details = listOf(seq && seq.details);
  const messages = listOf(seq && seq.messages).map((m, i) => {
    const d = details[i] || details.find((x) => x && x.messageId === m.id) || null;
    const missing = d ? !!d.missing : !m.ref;
    const ats = listOf(d && d.ats).map((a) => ({ id: a.id || '', name: a.name || a.id || '' }));
    return {
      index: i,
      id: m.id || `msg-${i}`,
      from: m.from || '',
      to: m.to || '',
      fromName: names.get(m.from) || m.from || '—',
      toName: names.get(m.to) || m.to || '—',
      kind: m.kind === 'async' ? 'async' : 'sync',
      ref: m.ref || '',
      branch: m.branch || '',
      failureBranch: branchIsFailure(m.branch),
      missing,
      missingReason: missing ? ((d && d.missingReason) || '契约里找不到引用对应的接口或事件') : '',
      objectType: (d && d.objectType) || '',
      objectId: (d && d.objectId) || '',
      objectName: (d && d.objectName) || '',
      ats,
    };
  });
  const kinds = new Map();
  for (const m of messages) {
    if (m.from && !kinds.has(m.from)) kinds.set(m.from, guessKind(m.from));
    if (m.to && !kinds.has(m.to)) kinds.set(m.to, guessKind(m.to));
  }
  return buildModel(messages, names, kinds, null);
}

function guessKind(id) {
  if (/^ACT-/.test(id)) return 'actor';
  if (/^CMP-/.test(id)) return 'service';
  if (/^DST-/.test(id)) return 'datastore';
  if (/^MW-/.test(id)) return 'middleware';
  if (/^PBC-/.test(id)) return 'pbc';
  return 'participant';
}

function buildModel(messages, names, kinds, design) {
  const order = [];
  const seen = new Set();
  for (const m of messages) {
    for (const id of [m.from, m.to]) {
      if (id && !seen.has(id)) {
        seen.add(id);
        order.push(id);
      }
    }
  }
  const participants = order.map((id, i) => ({
    id,
    index: i,
    name: names.get(id) || id,
    kind: (kinds && kinds.get(id)) || guessKind(id),
  }));
  const width = Math.max(560, participants.length * 132 + 60);
  const rowH = 46;
  const top = 12;
  const boxH = 34;
  const firstY = top + boxH + 34;
  const height = firstY + Math.max(1, messages.length) * rowH + 22;
  const pos = new Map();
  participants.forEach((p, i) => {
    const x = 40 + i * ((width - 80) / Math.max(1, participants.length - 1 || 1));
    p.cx = participants.length === 1 ? width / 2 : Math.round(x);
    p.x = Math.round(p.cx - 56);
    p.y = top;
    p.w = 112;
    p.h = boxH;
    pos.set(p.id, p);
  });
  const rows = messages.map((m, i) => {
    const y = firstY + i * rowH;
    const a = pos.get(m.from);
    const b = pos.get(m.to);
    return {
      ...m,
      y,
      x1: a ? a.cx : 40,
      x2: b ? b.cx : width - 40,
      self: m.from && m.from === m.to,
    };
  });
  const missingCount = rows.filter((r) => r.missing).length;
  return {
    design,
    participants,
    messages: rows,
    width,
    height,
    lifelineBottom: height - 12,
    missingCount,
    hasFailureBranch: rows.some((r) => r.failureBranch),
    hasAsync: rows.some((r) => r.kind === 'async'),
  };
}
