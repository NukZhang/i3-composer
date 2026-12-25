// PBC AD「PBC 架构」边界系统图（#IL57G6 南北向垂直 + 东西向水平布局；#IL5SQA 按 API 与事件汇总连线）。
//
// 信息分组与空间语义：
//   - 本 PBC 居中且有明确边界：服务组件、数据库与中间件（含 Redis 等）都在边界内；
//   - 南北向（端 / 角色 → 本 PBC 服务）：调用端排在边界正上方（北），每个角色归并为 1 条橙色实线（徽标 API · N）；
//   - 东西向（PBC 服务间交互及外部后端系统集成）：调用本 PBC 的上游 PBC / 外部系统在左侧（西），
//     本 PBC 依赖的下游 PBC / 外部系统在右侧（东）；存在接口时每个节点归并为 1 条蓝色实线（徽标 API · N）；
//   - 跨域事件（发布 / 订阅）：当外部节点与本 PBC 存在跨域事件时，独立绘制 1 条虚线（徽标 事件 · M），
//     箭头由发布方指向订阅方（双向事件用双端箭头）；即使外部节点无东西向 API 也纳入画布展示；
//   - 完整逐条接口与事件保留在 rawEdges / events 中，点击节点或连线在画布下方展开明细并聚焦对应区块。
import { activePBCGroup, listOf, pbcArchitecture } from './adWorkbench.js';

function apiKey(a) {
  if (!a) return '';
  return a.id || `${a.method || ''} ${a.path || ''}`.trim() || a.name || '';
}
function apiLabel(a) {
  if (!a) return '未登记接口';
  const name = String(a.name || '').trim();
  if (name) return name;
  const path = String(a.path || '').trim();
  if (path) return path;
  const label = String(a.label || '').trim();
  if (label) return label;
  const id = String(a.id || '').trim();
  return id || '未登记接口';
}
function pickActorName(view, id, actorName) {
  const key = String(id || '').trim();
  if (!key) return '';
  if (typeof actorName === 'function') {
    try {
      const n = actorName(key);
      if (n && n !== key) return n;
    } catch { /* fallthrough to local resolve */ }
  }
  const p = (view && view.project) || {};
  if (p.actorNames && p.actorNames[key]) return p.actorNames[key];
  const design = (view && view.design) || {};
  for (const a of listOf(design.actors)) {
    if (a && a.id === key && a.name) return a.name;
  }
  for (const g of listOf(view && view.pbcGroups)) {
    const pb = (g && g.pbc) || {};
    if (pb.id && (pb.id === key || `${pb.id}` === key) && pb.name) return pb.name;
  }
  const tail = key.includes('#') ? key.slice(key.lastIndexOf('#') + 1) : '';
  if (tail) {
    for (const g of listOf(view && view.pbcGroups)) {
      const pb = (g && g.pbc) || {};
      if (pb.id === tail && pb.name) return pb.name;
    }
  }
  return key;
}
function isPbcLike(id) {
  const s = String(id || '');
  return /(^|[^A-Za-z])PBC[-_]?\d+/i.test(s) || /#PBC-/i.test(s) || /^pbc[-_]/i.test(s);
}

// ---------- 节点与事件归属归一化工具（汇总连线与下方明细面板共用同一套匹配口径） ----------

function isUnknownText(s) {
  const t = String(s || '').trim().toLowerCase();
  return !t || t.startsWith('未登记') || t.startsWith('unknown:') || t === 'unknown';
}

function addNormalizedTokens(set, raw) {
  const s = String(raw || '').trim();
  if (!s || isUnknownText(s)) return;
  const low = s.toLowerCase();
  set.add(low);
  if (low.startsWith('caller:')) {
    const rest = low.slice(7).trim();
    if (rest && !isUnknownText(rest)) set.add(rest);
  }
  if (low.includes('#')) {
    const idx = low.lastIndexOf('#');
    const head = low.slice(0, idx).trim();
    const tail = low.slice(idx + 1).trim();
    if (head && !isUnknownText(head)) set.add(head);
    if (tail && !isUnknownText(tail)) set.add(tail);
  }
}

function buildNodeTokenSet(node) {
  const set = new Set();
  if (!node || node.kind === 'unknown') return set;
  addNormalizedTokens(set, node.key);
  addNormalizedTokens(set, node.name);
  for (const id of listOf(node.ids)) addNormalizedTokens(set, id);
  return set;
}

function peerTokensOfEvent(row) {
  const set = new Set();
  if (!row) return set;
  const flow = row.flow || {};
  const ev = row.event || {};
  if (row.direction === 'out') {
    for (const v of [row.consumerKey, row.consumerName, flow.consumerKey, flow.consumerId, flow.consumerUnit, flow.consumerName]) {
      addNormalizedTokens(set, v);
    }
  } else {
    for (const v of [row.producerKey, row.producerName, ev.producerPbcId, ev.producerComponentId, flow.producerKey, flow.producerId, flow.producerUnit, flow.producerName]) {
      addNormalizedTokens(set, v);
    }
  }
  return set;
}

function eventMatchesNode(row, node, nodeTokens) {
  if (!row || !node) return false;
  if (node.kind === 'unknown') {
    if (row.direction === 'in') return !row.resolved || isUnknownText(row.producerKey || row.producerName);
    return isUnknownText(row.consumerKey || row.consumerName);
  }
  if (!nodeTokens.size) return false;
  const peerTokens = peerTokensOfEvent(row);
  for (const t of peerTokens) {
    if (nodeTokens.has(t)) return true;
  }
  return false;
}

function compareByIdThenLabel(a, b) {
  const ai = String(a.apiId || a.eventId || '');
  const bi = String(b.apiId || b.eventId || '');
  if (ai && bi && ai !== bi) return ai.localeCompare(bi, undefined, { numeric: true });
  if (ai && !bi) return -1;
  if (!ai && bi) return 1;
  return String(a.name || a.path || a.topic || '').localeCompare(String(b.name || b.path || b.topic || ''));
}

function deduplicateNodeApiEdges(rawList) {
  const out = [];
  const seen = new Set();
  for (const e of rawList) {
    if (!e) continue;
    const apiObj = e.api || null;
    const depObj = e.dep || null;
    const directionKind = e.kind === 'north' ? 'north' : (e.kind === 'outbound' ? 'east-out' : 'east-in');
    const apiId = e.apiId || (apiObj && apiObj.id) || (depObj && depObj.apiId) || '';
    const method = e.method || (apiObj && apiObj.method) || (depObj && depObj.method) || '';
    const path = e.path || (apiObj && apiObj.path) || (depObj && depObj.path) || '';
    const name = (apiObj && apiObj.name) || e.label || path || apiId || '未登记接口';
    const dedupeKey = `${directionKind}|${apiId || `${method} ${path}` || name}`;
    if (seen.has(dedupeKey)) continue;
    seen.add(dedupeKey);
    out.push(e);
  }
  return out;
}

function deduplicateNodeEventRows(rows) {
  const out = [];
  const seen = new Set();
  for (const row of rows) {
    if (!row) continue;
    const dedupeKey = `${row.direction}|${row.topic || ''}|${row.producerKey || row.producerName || ''}|${row.consumerKey || row.consumerName || ''}`;
    if (seen.has(dedupeKey)) continue;
    seen.add(dedupeKey);
    out.push(row);
  }
  return out;
}

function buildSummaryEdges(pbcName, callers, externals, rawEdges, allEventRows) {
  const summaryEdges = [];

  const summarizeNode = (peerGroup, node) => {
    const nodeKey = `${peerGroup}:${node.key}`;
    const channel = peerGroup === 'caller' ? 'north' : 'east';
    const isUnknown = node.kind === 'unknown';

    // 1) 汇总该节点的全部 API
    const matchedApis = rawEdges.filter((e) => {
      if (!e) return false;
      if (peerGroup === 'caller') return e.kind === 'north' && e.fromKey === node.key;
      return e.kind !== 'north' && (e.fromKey === node.key || e.toKey === node.key);
    });
    const dedupApis = deduplicateNodeApiEdges(matchedApis);
    if (dedupApis.length > 0) {
      let inCount = 0;
      let outCount = 0;
      const serviceKeys = new Set();
      for (const e of dedupApis) {
        if (e.kind === 'outbound') outCount++;
        else inCount++;
        if (e.toSide === 'service' && e.toKey) serviceKeys.add(e.toKey);
      }
      const flowDirection = peerGroup === 'caller'
        ? 'in'
        : (inCount > 0 && outCount > 0 ? 'both' : (outCount > 0 ? 'out' : 'in'));
      const bidirectional = flowDirection === 'both';
      const directionKind = peerGroup === 'caller'
        ? 'north'
        : (flowDirection === 'both' ? 'east-both' : (flowDirection === 'out' ? 'east-out' : 'east-in'));
      const fromName = flowDirection === 'out' ? pbcName : node.name;
      const toName = flowDirection === 'out' ? node.name : pbcName;
      const direction = bidirectional
        ? `${node.name} ↔ ${pbcName}`
        : `${fromName} → ${toName}`;
      const preview = dedupApis.slice(0, 3).map((e) => e.label || e.path || e.apiId).filter(Boolean).join('、');
      const more = dedupApis.length > 3 ? ` 等 ${dedupApis.length} 条` : '';
      const testid = peerGroup === 'caller'
        ? 'ad-arch-north-api'
        : (flowDirection === 'out' ? 'ad-arch-outbound-api' : 'ad-arch-east-api');
      summaryEdges.push({
        id: `summary:${channel}:api:${node.key}`,
        kind: 'api',
        channel,
        directionKind,
        flowDirection,
        bidirectional,
        testid,
        nodeKey,
        peerGroup,
        peerKey: node.key,
        peerName: node.name,
        count: dedupApis.length,
        inCount,
        outCount,
        label: `API · ${dedupApis.length}`,
        fromName,
        toName,
        direction,
        previewText: preview ? `${preview}${more}` : '',
        title: `${direction} · ${dedupApis.length} 条接口${preview ? `（${preview}${more}）` : ''} · 点击查看全部接口明细`,
        serviceKeys: [...serviceKeys],
        unknown: isUnknown,
        items: dedupApis,
      });
    }

    // 2) 汇总该节点的全部跨域事件
    const nodeTokens = buildNodeTokenSet(node);
    const matchedEvents = deduplicateNodeEventRows(
      allEventRows.filter((row) => eventMatchesNode(row, node, nodeTokens)),
    );
    // 未登记外部节点仅在显式匹配到未解析事件且不制造冗余噪音时展示；实名节点有事件必画虚线。
    if (matchedEvents.length > 0 && !isUnknown) {
      let inCount = 0;
      let outCount = 0;
      for (const r of matchedEvents) {
        if (r.direction === 'out') outCount++;
        else inCount++;
      }
      const flowDirection = inCount > 0 && outCount > 0 ? 'both' : (outCount > 0 ? 'out' : 'in');
      const bidirectional = flowDirection === 'both';
      const directionKind = flowDirection === 'both'
        ? 'event-both'
        : (flowDirection === 'out' ? 'event-out' : 'event-in');
      // 事件流向：发布方 → 订阅方。out 表示本 PBC 发布给外部节点，in 表示外部节点发布给本 PBC。
      const fromName = flowDirection === 'out' ? pbcName : node.name;
      const toName = flowDirection === 'out' ? node.name : pbcName;
      const direction = bidirectional
        ? `${node.name} ↔ ${pbcName}`
        : `${fromName} → ${toName}`;
      const preview = matchedEvents.slice(0, 3).map((r) => r.name || r.topic).filter(Boolean).join('、');
      const more = matchedEvents.length > 3 ? ` 等 ${matchedEvents.length} 条` : '';
      const testid = flowDirection === 'out'
        ? 'ad-arch-event-out-edge'
        : (flowDirection === 'in' ? 'ad-arch-event-in-edge' : 'ad-arch-event-edge');
      summaryEdges.push({
        id: `summary:${channel}:event:${node.key}`,
        kind: 'event',
        channel,
        directionKind,
        flowDirection,
        bidirectional,
        testid,
        nodeKey,
        peerGroup,
        peerKey: node.key,
        peerName: node.name,
        count: matchedEvents.length,
        inCount,
        outCount,
        label: `事件 · ${matchedEvents.length}`,
        fromName,
        toName,
        direction,
        previewText: preview ? `${preview}${more}` : '',
        title: `${direction} · ${matchedEvents.length} 条跨域事件${preview ? `（${preview}${more}）` : ''} · 点击查看全部事件明细`,
        serviceKeys: [],
        unknown: false,
        items: matchedEvents,
      });
    }
  };

  for (const c of callers) summarizeNode('caller', c);
  for (const ext of externals) summarizeNode('ext', ext);
  return summaryEdges;
}

export function buildPbcArchModel(view, pbcId, actorName) {
  const arch = pbcArchitecture(view, pbcId);
  const group = activePBCGroup(view, pbcId);
  const pbc = arch.pbc || {};
  const pbcKey = pbc.id || pbcId || '';
  const pbcName = pbc.name || pbc.id || '本 PBC';
  const project = (view && view.project) || {};
  const unit = (view && view.unit) || '';
  const localKey = (project.pbcKeys && pbcKey && project.pbcKeys[pbcKey]) || (unit && pbcKey ? `${unit}#${pbcKey}` : '');
  const selfIds = new Set([
    pbc.id, pbc.name, unit, localKey,
    project.pbcKeys && pbc.id ? project.pbcKeys[pbc.id] : '',
  ].filter(Boolean).map((x) => String(x).toLowerCase()));
  const isSelfRef = (ref) => {
    const s = String(ref || '').trim().toLowerCase();
    return !!s && (selfIds.has(s) || s === String(pbc.id || '').toLowerCase());
  };

  const services = listOf(arch.components).map((c, i) => ({
    key: c.id || c.name || `svc-${i}`,
    id: c.id || '',
    name: c.name || c.id || '未登记服务',
    type: c.type || 'service',
    port: c.port || 0,
    responsibility: c.responsibility || '',
    record: c,
  }));
  const serviceById = new Map(services.map((s) => [s.id || s.key, s]));
  const resources = [
    ...listOf(arch.datastores).map((d, i) => ({ key: d.id || d.name || `dst-${i}`, kind: 'datastore', name: d.name || d.id || '未登记数据存储', record: d })),
    ...listOf(arch.middleware).map((m, i) => ({ key: m.id || m.name || `mw-${i}`, kind: 'middleware', name: m.name || m.id || '未登记中间件', record: m })),
  ];
  const serviceForApi = (a) => {
    const cid = a && a.providerComponentId;
    if (!cid) return '';
    if (serviceById.has(cid)) return serviceById.get(cid).key;
    const hit = services.find((s) => s.id === cid || s.name === cid);
    return hit ? hit.key : '';
  };

  const callers = new Map();
  const externals = new Map();
  const addCaller = (id, nameHint) => {
    const key = id ? `caller:${id}` : 'unknown:caller';
    if (!callers.has(key)) {
      const name = id ? (nameHint || pickActorName(view, id, actorName) || id) : '未登记调用方';
      callers.set(key, { key, name, kind: id ? 'actor' : 'unknown', ids: id ? [id] : [] });
    }
    return callers.get(key);
  };
  const addExternal = (key, name, kind) => {
    const canonical = key || `ext:${name || 'unknown'}`;
    let hit = externals.get(canonical);
    if (!hit && kind !== 'unknown') {
      const candTokens = new Set();
      addNormalizedTokens(candTokens, canonical);
      addNormalizedTokens(candTokens, name);
      if (candTokens.size) {
        for (const n of externals.values()) {
          if (n.kind === 'unknown') continue;
          const nt = buildNodeTokenSet(n);
          for (const t of candTokens) {
            if (nt.has(t)) { hit = n; break; }
          }
          if (hit) break;
        }
      }
    }
    if (!hit) {
      hit = { key: canonical, name: name || '未登记外部系统', kind: kind || 'system', ids: [] };
      externals.set(canonical, hit);
    }
    if (key && !hit.ids.includes(key)) hit.ids.push(key);
    return hit;
  };

  const edgeMap = new Map();
  const addEdge = (e) => {
    if (!e || !e.label) return null;
    if (edgeMap.has(e.id)) return edgeMap.get(e.id);
    edgeMap.set(e.id, e);
    return e;
  };
  const eventsIn = [];
  const eventsOut = [];

  // ---------- 北向：调用端 / 外部系统 → 本 PBC 服务 ----------
  for (const a of arch.northSouth) {
    const consumers = listOf(a.consumers).filter((c) => String(c || '').trim());
    const list = consumers.length ? consumers : [''];
    for (const c of list) {
      const caller = c ? addCaller(c) : addCaller('', '');
      const serviceId = serviceForApi(a);
      const name = apiLabel(a);
      addEdge({
        id: `north:${apiKey(a)}:${caller.key}`,
        kind: 'north', testid: 'ad-arch-north-api',
        fromSide: 'left', fromKey: caller.key,
        toSide: 'service', toKey: serviceId,
        api: a, apiId: a.id || '', apiKey: apiKey(a),
        method: a.method || '', path: a.path || '',
        label: name,
        title: `${caller.name} → ${pbcName} · ${a.method || ''} ${a.path || ''}（${a.name || '未登记名称'}）`,
        direction: `${caller.name} → ${pbcName}`,
        fromName: caller.name, toName: pbcName,
        consumerText: caller.name,
        local: true,
      });
    }
  }

  // ---------- 东西向：PBC / 系统 ↔ 本 PBC ----------
  const localEast = listOf(arch.eastWest);
  const projectInbound = listOf(project.inboundApis);
  const projectOutbound = listOf(project.outboundApis);
  const findLocalForDep = (dep) => localEast.find((a) => (dep.apiId && a.id === dep.apiId)
    || (dep.method === a.method && dep.path === a.path))
    || listOf(arch.northSouth).find((a) => (dep.apiId && a.id === dep.apiId)
      || (dep.method === a.method && dep.path === a.path))
    || null;
  const inboundCovered = new Set();
  for (const d of projectInbound) {
    if (!d) continue;
    const localApi = findLocalForDep(d);
    if (localApi) inboundCovered.add(apiKey(localApi));
    const fromKey = d.fromKey || d.fromName || '';
    const fromName = d.fromName || pickActorName(view, fromKey, actorName) || fromKey || '未登记调用方';
    if (fromKey && isSelfRef(fromKey)) continue;
    const node = addExternal(fromKey || `inbound:${fromName}`, fromName, 'pbc');
    const api = localApi || { id: d.apiId || '', name: '', method: d.method || '', path: d.path || '', label: d.label || '' };
    const serviceId = serviceForApi(api);
    const name = apiLabel(api);
    addEdge({
      id: `inbound:${d.apiId || apiKey(api)}:${node.key}:${d.path || ''}`,
      kind: 'inbound', testid: 'ad-arch-inbound-api',
      fromSide: 'right', fromKey: node.key,
      toSide: 'service', toKey: serviceId,
      api: localApi, dep: d, apiId: d.apiId || (localApi && localApi.id) || '',
      apiKey: apiKey(api),
      method: d.method || (localApi && localApi.method) || '', path: d.path || (localApi && localApi.path) || '',
      label: name,
      title: `${fromName} → ${pbcName} · ${d.method || ''} ${d.path || ''}（${name}）`,
      direction: `${fromName} → ${pbcName}`,
      fromName, toName: pbcName,
      local: !!localApi,
      externalDetail: !localApi,
    });
  }
  for (const a of localEast) {
    if (!a) continue;
    const provider = String(a.providerPbcId || '');
    if (provider && pbc.id && provider !== pbc.id) {
      // 提供方在别的 PBC：本 PBC 是调用方，画「本 PBC → 外部提供方」。
      const pName = pickActorName(view, provider, actorName) || provider;
      const node = addExternal(provider, pName, 'pbc');
      const name = apiLabel(a);
      addEdge({
        id: `outbound-local:${apiKey(a)}:${node.key}`,
        kind: 'outbound', testid: 'ad-arch-outbound-api',
        fromSide: 'boundary',
        toSide: 'right', toKey: node.key,
        api: a, apiId: a.id || '', apiKey: apiKey(a),
        method: a.method || '', path: a.path || '',
        label: name,
        title: `${pbcName} → ${node.name} · ${a.method || ''} ${a.path || ''}（${a.name || '未登记名称'}）`,
        direction: `${pbcName} → ${node.name}`,
        fromName: pbcName, toName: node.name,
        local: true, externalDetail: true,
      });
      continue;
    }
    if (inboundCovered.has(apiKey(a))) continue;
    const consumers = listOf(a.consumers).filter((c) => String(c || '').trim() && !isSelfRef(c));
    const serviceId = serviceForApi(a);
    const name = apiLabel(a);
    if (!consumers.length) {
      const node = addExternal('unknown:external', '未登记外部调用方', 'unknown');
      addEdge({
        id: `east-unknown:${apiKey(a)}`,
        kind: 'east', testid: 'ad-arch-east-api',
        fromSide: 'right', fromKey: node.key,
        toSide: 'service', toKey: serviceId,
        api: a, apiId: a.id || '', apiKey: apiKey(a),
        method: a.method || '', path: a.path || '',
        label: name,
        title: `未登记外部调用方 → ${pbcName} · ${a.method || ''} ${a.path || ''}（${a.name || '未登记名称'}）`,
        direction: `未登记外部调用方 → ${pbcName}`,
        fromName: node.name, toName: pbcName,
        local: true,
      });
    } else {
      for (const c of consumers) {
        const cName = pickActorName(view, c, actorName) || c;
        const node = addExternal(c, cName, isPbcLike(c) ? 'pbc' : 'system');
        addEdge({
          id: `east:${apiKey(a)}:${node.key}`,
          kind: 'east', testid: 'ad-arch-east-api',
          fromSide: 'right', fromKey: node.key,
          toSide: 'service', toKey: serviceId,
          api: a, apiId: a.id || '', apiKey: apiKey(a),
          method: a.method || '', path: a.path || '',
          label: name,
          title: `${node.name} → ${pbcName} · ${a.method || ''} ${a.path || ''}（${a.name || '未登记名称'}）`,
          direction: `${node.name} → ${pbcName}`,
          fromName: node.name, toName: pbcName,
          consumerId: c, local: true,
        });
      }
    }
  }
  for (const d of projectOutbound) {
    if (!d) continue;
    if (d.toKey && isSelfRef(d.toKey)) continue;
    const toKey = d.toKey || d.toName || '';
    const toName = d.toName || pickActorName(view, toKey, actorName) || toKey || '未登记提供方';
    const node = addExternal(toKey || `outbound:${toName}`, toName, 'pbc');
    const name = apiLabel({ name: d.name, path: d.path, label: d.label, id: d.apiId });
    addEdge({
      id: `outbound:${d.apiId || d.path || d.label}:${node.key}`,
      kind: 'outbound', testid: 'ad-arch-outbound-api',
      fromSide: 'boundary',
      toSide: 'right', toKey: node.key,
      dep: d, apiId: d.apiId || '',
      method: d.method || '', path: d.path || '',
      label: name,
      title: `${pbcName} → ${toName} · ${d.method || ''} ${d.path || ''}（${d.label || name}）`,
      direction: `${pbcName} → ${toName}`,
      fromName: pbcName, toName,
      local: false, externalDetail: true,
    });
  }

  // ---------- 跨域事件：订阅（外部 → 本 PBC） / 发布流向（本 PBC → 外部） ----------
  const resolveProducer = (topic) => {
    const subs = listOf(project.subscriptions);
    const hit = subs.find((x) => x && x.topic === topic && x.resolved && (!localKey || !x.consumerKey || x.consumerKey === localKey))
      || subs.find((x) => x && x.topic === topic && x.resolved);
    if (hit) return { producerKey: hit.producerKey || '', producerName: hit.producerName || hit.producerKey || '' };
    const flow = listOf(project.eventFlows).find((f) => f && f.topic === topic && (!localKey || f.producerKey !== localKey));
    if (flow) return { producerKey: flow.producerKey || '', producerName: flow.producerName || flow.producerKey || '' };
    const pub = listOf(view && view.events && view.events.published).find((e) => e && e.topic === topic && e.producerPbcId && e.producerPbcId !== pbc.id);
    if (pub) {
      const key = (unit && pub.producerPbcId && !String(pub.producerPbcId).includes('#')) ? `${unit}#${pub.producerPbcId}` : pub.producerPbcId;
      const name = pickActorName(view, pub.producerPbcId, actorName) || pub.producerPbcId;
      return { producerKey: key, producerName: name };
    }
    return null;
  };
  const pubByTopic = new Map();
  for (const e of listOf(view && view.events && view.events.published)) {
    if (e && e.topic && !pubByTopic.has(e.topic)) pubByTopic.set(e.topic, e);
  }
  const seenIn = new Set();
  const pushIn = (row) => {
    const t = String(row.topic || '').trim().toLowerCase();
    const pk = String(row.producerKey || '').trim().toLowerCase();
    const pn = String(row.producerName || '').trim().toLowerCase();
    const keys = [
      `${t}|k:${pk}`,
      pk.includes('#') ? `${t}|t:${pk.slice(pk.lastIndexOf('#') + 1)}` : '',
      pn && !pn.startsWith('未登记') ? `${t}|n:${pn}` : '',
    ].filter(Boolean);
    if (keys.some((k) => seenIn.has(k))) return;
    for (const k of keys) seenIn.add(k);
    eventsIn.push(row);
  };
  for (const e of arch.subscriptions) {
    if (!e) continue;
    const prov = resolveProducer(e.topic);
    const pKey = prov ? prov.producerKey : '';
    const pName = prov ? (prov.producerName || pKey) : '未登记生产者（判不了）';
    const flow = listOf(project.eventFlows).find((f) => f && f.topic === e.topic
      && (!localKey || !f.consumerKey || f.consumerKey === localKey)
      && (!pKey || f.producerKey === pKey)) || null;
    pushIn({
      id: `sub:${e.id || e.topic}`, direction: 'in',
      topic: e.topic || '', name: e.name || e.topic || '未登记事件', event: e, flow,
      producerName: pName, producerKey: pKey,
      consumerName: pbcName, consumerKey: localKey, resolved: !!prov,
    });
  }
  for (const s of listOf(project.subscriptions)) {
    if (!s || !s.topic) continue;
    if (localKey && s.consumerKey && s.consumerKey !== localKey) continue;
    if (!localKey && s.unit && unit && s.unit !== unit) continue;
    if (s.producerKey && isSelfRef(s.producerKey)) continue;
    const flow = listOf(project.eventFlows).find((f) => f && f.topic === s.topic
      && (!s.producerKey || f.producerKey === s.producerKey)
      && (!localKey || !f.consumerKey || f.consumerKey === localKey)) || null;
    const pKey = s.producerKey || (flow && flow.producerKey) || '';
    const pName = s.producerName || (flow && flow.producerName) || (pKey ? pickActorName(view, pKey, actorName) : '') || '未登记生产者（判不了）';
    pushIn({
      id: `sub-proj:${s.eventId || s.topic}:${pKey || pName}`, direction: 'in',
      topic: s.topic, name: s.name || (flow && flow.name) || s.topic,
      event: null, flow: flow || s,
      producerName: pName, producerKey: pKey,
      consumerName: pbcName, consumerKey: localKey, resolved: !!(s.resolved || pKey),
    });
  }
  for (const f of listOf(project.eventFlows)) {
    if (!f || !f.topic || !f.consumerKey) continue;
    const matchesLocal = (localKey && f.consumerKey === localKey)
      || (!localKey && f.consumerUnit && unit && f.consumerUnit === unit)
      || isSelfRef(f.consumerKey);
    if (!matchesLocal) continue;
    if (f.producerKey && isSelfRef(f.producerKey)) continue;
    const pKey = f.producerKey || '';
    const pName = f.producerName || (pKey ? pickActorName(view, pKey, actorName) : '') || '未登记生产者（判不了）';
    pushIn({
      id: `sub-flow:${f.eventId || f.topic}:${pKey || pName}`, direction: 'in',
      topic: f.topic, name: f.name || f.topic,
      event: null, flow: f,
      producerName: pName, producerKey: pKey,
      consumerName: pbcName, consumerKey: localKey, resolved: !!pKey,
    });
  }
  const seenOut = new Set();
  const pushOut = (topic, consumerKey, consumerName, flow) => {
    const t = String(topic || '').trim().toLowerCase();
    const ck = String(consumerKey || '').trim().toLowerCase();
    const cn = String(consumerName || '').trim().toLowerCase();
    const keys = [
      `${t}|k:${ck || cn}`,
      ck.includes('#') ? `${t}|t:${ck.slice(ck.lastIndexOf('#') + 1)}` : '',
      cn && !cn.startsWith('未登记') ? `${t}|n:${cn}` : '',
    ].filter(Boolean);
    if (keys.some((k) => seenOut.has(k))) return;
    for (const k of keys) seenOut.add(k);
    const cKey = consumerKey || '';
    const cName = consumerName || cKey || '未登记消费方';
    const localEvent = pubByTopic.get(topic) || null;
    eventsOut.push({
      id: `outflow:${topic}:${cKey || cName}`, direction: 'out',
      topic: topic || '', name: (localEvent && localEvent.name) || topic || '未登记事件',
      event: localEvent, flow: flow || null,
      producerName: pbcName, producerKey: localKey,
      consumerName: cName, consumerKey: cKey,
    });
  };
  for (const f of listOf(project.eventFlows)) {
    if (!f || !f.producerKey) continue;
    if (localKey && f.producerKey !== localKey) continue;
    if (!localKey && f.producerUnit && unit && f.producerUnit !== unit) continue;
    if (f.consumerKey && isSelfRef(f.consumerKey)) continue;
    if (f.consumerKey && localKey && f.consumerKey === localKey) continue;
    pushOut(f.topic, f.consumerKey, f.consumerName, f);
  }
  for (const pub of arch.publications) {
    if (!pub || !pub.topic) continue;
    const subs = listOf(view && view.events && view.events.subscribed)
      .filter((s) => s && s.topic === pub.topic && listOf(s.consumers).length);
    for (const s of subs) {
      for (const c of listOf(s.consumers)) {
        if (!c || isSelfRef(c) || c === pbc.id) continue;
        const cName = pickActorName(view, c, actorName) || c;
        pushOut(pub.topic, c, cName, null);
      }
    }
    for (const c of listOf(pub.consumers)) {
      if (!c || isSelfRef(c) || c === pbc.id) continue;
      const cName = pickActorName(view, c, actorName) || c;
      pushOut(pub.topic, c, cName, null);
    }
  }

  // ---------- 零遗漏：仅存在跨域事件、没有东西向 API 的实名外部 PBC / 系统也纳入画布节点 ----------
  const allEventRows = [...eventsIn, ...eventsOut];
  const matchesExistingPeer = (row) => {
    for (const c of callers.values()) {
      if (c.kind !== 'unknown' && eventMatchesNode(row, c, buildNodeTokenSet(c))) return true;
    }
    for (const ext of externals.values()) {
      if (ext.kind !== 'unknown' && eventMatchesNode(row, ext, buildNodeTokenSet(ext))) return true;
    }
    return false;
  };
  for (const row of allEventRows) {
    if (!row || matchesExistingPeer(row)) continue;
    const flow = row.flow || {};
    const ev = row.event || {};
    if (row.direction === 'in') {
      const pKey = String(row.producerKey || flow.producerKey || ev.producerPbcId || '').trim();
      const pNameRaw = String(row.producerName || flow.producerName || '').trim();
      if (isUnknownText(pKey) && isUnknownText(pNameRaw)) continue;
      if ((pKey && isSelfRef(pKey)) || (pNameRaw && isSelfRef(pNameRaw))) continue;
      const pName = (!isUnknownText(pNameRaw) ? pNameRaw : '') || (pKey ? pickActorName(view, pKey, actorName) : '') || pKey;
      const kind = (isPbcLike(pKey) || pKey.includes('#') || flow.producerId || flow.producerUnit) ? 'pbc' : 'system';
      addExternal(pKey || `event-in:${pName}`, pName, kind);
    } else {
      const cKey = String(row.consumerKey || flow.consumerKey || '').trim();
      const cNameRaw = String(row.consumerName || flow.consumerName || '').trim();
      if (isUnknownText(cKey) && isUnknownText(cNameRaw)) continue;
      if ((cKey && isSelfRef(cKey)) || (cNameRaw && isSelfRef(cNameRaw))) continue;
      const cName = (!isUnknownText(cNameRaw) ? cNameRaw : '') || (cKey ? pickActorName(view, cKey, actorName) : '') || cKey;
      const kind = (isPbcLike(cKey) || cKey.includes('#') || flow.consumerId || flow.consumerUnit) ? 'pbc' : 'system';
      addExternal(cKey || `event-out:${cName}`, cName, kind);
    }
  }

  const callerList = [...callers.values()].sort((a, b) => (a.kind === 'unknown') - (b.kind === 'unknown'));
  const externalList = [...externals.values()].sort((a, b) => (a.kind === 'unknown') - (b.kind === 'unknown'));
  const rawEdges = [...edgeMap.values()];
  const summaryEdges = buildSummaryEdges(pbcName, callerList, externalList, rawEdges, allEventRows);

  return {
    known: !!group,
    pbc, pbcId: pbcKey, pbcName, localKey, unit,
    services, resources,
    callers: callerList,
    externals: externalList,
    rawEdges,
    edges: summaryEdges,
    events: { inbound: eventsIn, outbound: eventsOut },
    eventRows: allEventRows,
    diagnostics: listOf(project.diagnostics),
    unowned: (view && view.unowned) || null,
  };
}

const GEOM = {
  width: 960,
  pad: 20,
  topPad: 18,
  northW: 168,
  northH: 46,
  northGapX: 18,
  northGapY: 74,
  leftW: 168,
  boundW: 460,
  rightW: 168,
  gap: 156,
  nodeGap: 16,
  serviceW: 208,
  serviceH: 44,
  serviceGap: 12,
  resH: 30,
  resGap: 8,
  labelMaxW: 112,
  labelH: 22,
};
const BOUND_HEADER = 40;
const BOUND_PAD = 14;

function textWidth(text) {
  let w = 0;
  for (const ch of String(text || '')) w += /[\u4e00-\u9fff]/.test(ch) ? 11.5 : 7;
  return w;
}
function cubicPoint(p0, c1, c2, p1, t) {
  const u = 1 - t;
  return {
    x: u * u * u * p0.x + 3 * u * u * t * c1.x + 3 * u * t * t * c2.x + t * t * t * p1.x,
    y: u * u * u * p0.y + 3 * u * u * t * c1.y + 3 * u * t * t * c2.y + t * t * t * p1.y,
  };
}
function cubicTangent(p0, c1, c2, p1, t) {
  const u = 1 - t;
  return {
    x: 3 * u * u * (c1.x - p0.x) + 6 * u * t * (c2.x - c1.x) + 3 * t * t * (p1.x - c2.x),
    y: 3 * u * u * (c1.y - p0.y) + 6 * u * t * (c2.y - c1.y) + 3 * t * t * (p1.y - c2.y),
  };
}
function boxHits(box, blockers, pad = 6) {
  for (const b of blockers) {
    if (box.x < b.x + b.w + pad && box.x + box.w > b.x - pad && box.y < b.y + b.h + pad && box.y + box.h > b.y - pad) return true;
  }
  return false;
}
function boxScore(box, blockers) {
  let score = 0;
  for (const b of blockers) {
    const ox = Math.max(0, Math.min(box.x + box.w, b.x + b.w + 4) - Math.max(box.x, b.x - 4));
    const oy = Math.max(0, Math.min(box.y + box.h, b.y + b.h + 4) - Math.max(box.y, b.y - 4));
    if (ox > 0 && oy > 0) score += ox * oy + 100;
  }
  return score;
}

// 一维保序约束投影：尽量贴近各连线自然对齐位置，同时保证相邻端口间最小间距不重合、不交叉。
function distributePorts(idealValues, minVal, maxVal, minGap) {
  const n = idealValues.length;
  if (!n) return [];
  if (n === 1) return [Math.max(minVal, Math.min(maxVal, idealValues[0]))];
  const span = Math.max(0, maxVal - minVal);
  const gap = Math.min(minGap, span / (n - 1));
  const vals = idealValues.map((v) => Math.max(minVal, Math.min(maxVal, v)));
  for (let i = 1; i < n; i++) {
    if (vals[i] < vals[i - 1] + gap) vals[i] = vals[i - 1] + gap;
  }
  if (vals[n - 1] > maxVal) {
    vals[n - 1] = maxVal;
    for (let i = n - 2; i >= 0; i--) {
      if (vals[i] > vals[i + 1] - gap) vals[i] = vals[i + 1] - gap;
    }
  }
  if (vals[0] < minVal) {
    vals[0] = minVal;
    for (let i = 1; i < n; i++) {
      if (vals[i] < vals[i - 1] + gap) vals[i] = vals[i - 1] + gap;
    }
  }
  return vals;
}

function externalSubtitle(n) {
  if (n.kind === 'unknown') return '未登记（判不了）';
  if (n.kind === 'system') return '外部系统（东西向集成）';
  if (!n.hasApi && n.hasEvent) {
    if (n.hasEventIn && !n.hasEventOut) return '事件发布方 PBC';
    if (!n.hasEventIn && n.hasEventOut) return '事件订阅方 PBC';
    return '事件协作 PBC';
  }
  if (n.hasApiIn && n.hasApiOut) return '协作 PBC（东西向双向）';
  return n.side === 'west' ? '调用方 PBC（东西向入）' : '依赖方 PBC（东西向出）';
}

export function layoutPbcArch(model) {
  const g = GEOM;
  const services = model.services || [];
  const resources = model.resources || [];
  const callers = model.callers || [];
  const externals = model.externals || [];
  const summaryEdges = model.edges || [];

  // ---------- 统计每个外部节点的 API / 事件连接方向，确定西侧（上游入）与东侧（下游出）归属 ----------
  const extStats = new Map();
  const ensureStat = (key) => {
    if (!extStats.has(key)) {
      extStats.set(key, {
        hasApi: false, hasApiIn: false, hasApiOut: false,
        hasEvent: false, hasEventIn: false, hasEventOut: false,
        edgeCount: 0,
      });
    }
    return extStats.get(key);
  };
  for (const e of summaryEdges) {
    if (e.peerGroup !== 'ext' || !e.peerKey) continue;
    const st = ensureStat(e.peerKey);
    st.edgeCount += 1;
    if (e.kind === 'api') {
      st.hasApi = true;
      if (e.flowDirection === 'in' || e.flowDirection === 'both') st.hasApiIn = true;
      if (e.flowDirection === 'out' || e.flowDirection === 'both') st.hasApiOut = true;
    } else if (e.kind === 'event') {
      st.hasEvent = true;
      if (e.flowDirection === 'in' || e.flowDirection === 'both') st.hasEventIn = true;
      if (e.flowDirection === 'out' || e.flowDirection === 'both') st.hasEventOut = true;
    }
  }

  const westRaw = [];
  const eastRaw = [];
  const extSideOf = new Map(); // extKey -> 'west' | 'east'
  for (const n of externals) {
    const st = extStats.get(n.key) || {
      hasApi: false, hasApiIn: false, hasApiOut: false,
      hasEvent: false, hasEventIn: false, hasEventOut: false,
      edgeCount: 0,
    };
    let side = 'east';
    if (st.hasApi) {
      side = (st.hasApiIn && !st.hasApiOut) ? 'west' : 'east';
    } else if (st.hasEvent) {
      side = (st.hasEventIn && !st.hasEventOut) ? 'west' : 'east';
    }
    const enriched = { ...n, ...st, side };
    enriched.subtitle = externalSubtitle(enriched);
    extSideOf.set(n.key, side);
    if (side === 'west') westRaw.push(enriched);
    else eastRaw.push(enriched);
  }

  // 按实际服务与资源数量动态收缩边界宽度：单服务撑满边界宽度，双资源并排。
  const svcCols = services.length <= 1 ? 1 : 2;
  const resCols = resources.length <= 1 ? 1 : 2;
  const boundW = svcCols === 1 ? (resources.length <= 1 ? 290 : 368) : g.boundW;
  const serviceW = svcCols === 1 ? (boundW - BOUND_PAD * 2) : g.serviceW;

  const hasNorth = callers.length > 0;
  const hasWest = westRaw.length > 0;
  const hasEast = eastRaw.length > 0;
  const westW = hasWest ? g.leftW : 0;
  const eastW = hasEast ? g.rightW : 0;
  const westGap = hasWest ? g.gap : 0;
  const eastGap = hasEast ? g.gap : 0;
  const midSpanW = westW + westGap + boundW + eastGap + eastW;
  const northRowW = hasNorth ? (callers.length * g.northW + Math.max(0, callers.length - 1) * g.northGapX) : 0;
  const totalW = Math.max(540, midSpanW + g.pad * 2, northRowW + g.pad * 2);

  const midStartX = Math.round((totalW - midSpanW) / 2);
  const westX = midStartX;
  const boundX = westX + westW + westGap;
  const eastX = boundX + boundW + eastGap;

  // ---------- 边界内部：服务 + 数据/中间件 ----------
  const svcRows = Math.ceil(services.length / svcCols);
  const svcTopRel = BOUND_HEADER + 14;
  // 空服务态为「未登记服务组件」预留独立行高，避免与下方「未登记数据与中间件」或资源区标题重叠（#IL5VF2）。
  const svcBottomRel = services.length
    ? svcTopRel + svcRows * g.serviceH + Math.max(0, svcRows - 1) * g.serviceGap
    : BOUND_HEADER + 38;
  const resHeadingRel = svcBottomRel + (resources.length ? 12 : 0);
  const resTopRel = resHeadingRel + 20;
  const resRows = Math.ceil(resources.length / resCols);
  const resBottomRel = resources.length
    ? resTopRel + resRows * g.resH + Math.max(0, resRows - 1) * g.resGap
    : svcBottomRel + 24;
  const contentH = Math.max(resBottomRel + BOUND_PAD, services.length || resources.length ? 0 : BOUND_HEADER + 76);

  // 汇总边后每个外部节点最多 2 条线（API + 事件）：单线节点 52px，双线节点 64px 保证充足垂直错位。
  const nodeHeight = (edgeCount) => (edgeCount >= 2 ? 64 : 52);
  const westNodes = westRaw.map((n) => ({ ...n, w: g.leftW, h: nodeHeight(n.edgeCount) }));
  const eastNodes = eastRaw.map((n) => ({ ...n, w: g.rightW, h: nodeHeight(n.edgeCount) }));
  const stackHeight = (nodes) => nodes.reduce((s, n) => s + n.h, 0) + Math.max(0, nodes.length - 1) * g.nodeGap;

  const westSummaryCount = westNodes.reduce((s, n) => s + Math.max(1, n.edgeCount), 0);
  const eastSummaryCount = eastNodes.reduce((s, n) => s + Math.max(1, n.edgeCount), 0);
  const maxSideEdges = Math.max(westSummaryCount, eastSummaryCount, 0);
  const boundaryH = Math.max(contentH, BOUND_HEADER + 32 + Math.max(0, maxSideEdges - 1) * 28 + 20);
  const northBandH = hasNorth ? (g.northH + g.northGapY) : 0;
  const midBandH = Math.max(boundaryH, stackHeight(westNodes), stackHeight(eastNodes), 148);
  const height = g.topPad + northBandH + midBandH + g.topPad;

  const midTopY = g.topPad + northBandH;
  const boundY = Math.round(midTopY + (midBandH - boundaryH) / 2);
  const boundary = { x: boundX, y: boundY, w: boundW, h: boundaryH };

  // 北向调用端居中排在 PBC 边界正上方（不超出画布边界）。
  const northIdealStart = Math.round(boundX + (boundW - northRowW) / 2);
  const northStartX = Math.max(g.pad, Math.min(totalW - g.pad - northRowW, northIdealStart));
  const northNodes = callers.map((n, i) => ({
    ...n,
    side: 'north',
    x: northStartX + i * (g.northW + g.northGapX),
    y: g.topPad,
    w: g.northW,
    h: g.northH,
  }));

  // 东西向节点居中排在左右两列。
  let wy = Math.round(midTopY + (midBandH - stackHeight(westNodes)) / 2);
  for (const n of westNodes) { n.x = westX; n.y = wy; wy += n.h + g.nodeGap; }
  let ey = Math.round(midTopY + (midBandH - stackHeight(eastNodes)) / 2);
  for (const n of eastNodes) { n.x = eastX; n.y = ey; ey += n.h + g.nodeGap; }

  // 服务与资源绝对位置。
  const svcNodes = services.map((s, i) => {
    const col = i % svcCols;
    const row = Math.floor(i / svcCols);
    return {
      ...s,
      x: boundX + BOUND_PAD + col * (serviceW + g.serviceGap),
      y: boundY + svcTopRel + row * (g.serviceH + g.serviceGap),
      w: serviceW, h: g.serviceH,
      rx: BOUND_PAD + col * (serviceW + g.serviceGap),
      ry: svcTopRel + row * (g.serviceH + g.serviceGap),
    };
  });
  const resW = resCols === 1 ? (boundW - BOUND_PAD * 2) : (boundW - BOUND_PAD * 2 - 12) / 2;
  const resNodes = resources.map((r, i) => {
    const col = i % resCols;
    const row = Math.floor(i / resCols);
    return {
      ...r,
      x: boundX + BOUND_PAD + col * (resW + 12),
      y: boundY + resTopRel + row * (g.resH + g.resGap),
      w: resW, h: g.resH,
      rx: BOUND_PAD + col * (resW + 12),
      ry: resTopRel + row * (g.resH + g.resGap),
    };
  });

  const northMap = new Map(northNodes.map((n) => [n.key, n]));
  const westMap = new Map(westNodes.map((n) => [n.key, n]));
  const eastMap = new Map(eastNodes.map((n) => [n.key, n]));

  // ---------- 汇总连线端口分配：API 在上/左，事件在下/右，保证同节点双线严格分离且永不交叉 ----------
  const effective = summaryEdges.map((raw) => {
    const e = { ...raw };
    if (e.peerGroup === 'caller') {
      e.layoutAxis = 'north';
    } else {
      e.layoutAxis = extSideOf.get(e.peerKey) || 'east';
    }
    return e;
  });

  const kindOrder = (e) => (e.kind === 'api' ? 0 : 1);

  // 1) 南北向汇总边（上方节点下边框 ↔ 本 PBC 边界上边框）
  const northEdges = effective.filter((e) => e.layoutAxis === 'north');
  const northByPeer = new Map();
  for (const e of northEdges) {
    if (!northByPeer.has(e.peerKey)) northByPeer.set(e.peerKey, []);
    northByPeer.get(e.peerKey).push(e);
  }
  const northOrderList = [];
  for (const n of northNodes) {
    const list = (northByPeer.get(n.key) || []).sort((a, b) => kindOrder(a) - kindOrder(b));
    list.forEach((e, i) => {
      e._nodeX = list.length === 1 ? (n.x + n.w / 2) : (n.x + n.w * (i === 0 ? 0.34 : 0.66));
      e._nodeY = n.y + n.h;
      e._pairSibling = list.length > 1;
      e._pairIndex = i;
      northOrderList.push(e);
    });
  }
  const northBoundXs = distributePorts(
    northOrderList.map((e) => e._nodeX),
    boundary.x + 36,
    boundary.x + boundary.w - 36,
    56,
  );
  northOrderList.forEach((e, i) => {
    const bx = northBoundXs[i];
    const by = boundary.y;
    if (e.flowDirection === 'out') {
      e.sx = bx; e.sy = by;
      e.tx = e._nodeX; e.ty = e._nodeY;
    } else {
      e.sx = e._nodeX; e.sy = e._nodeY;
      e.tx = bx; e.ty = by;
    }
  });

  // 2) 西侧汇总边（西侧节点右边框 ↔ 本 PBC 边界左边框）
  const westEdges = effective.filter((e) => e.layoutAxis === 'west');
  const westByPeer = new Map();
  for (const e of westEdges) {
    if (!westByPeer.has(e.peerKey)) westByPeer.set(e.peerKey, []);
    westByPeer.get(e.peerKey).push(e);
  }
  const westOrderList = [];
  for (const n of westNodes) {
    const list = (westByPeer.get(n.key) || []).sort((a, b) => kindOrder(a) - kindOrder(b));
    list.forEach((e, i) => {
      e._nodeX = n.x + n.w;
      e._nodeY = list.length === 1 ? (n.y + n.h / 2) : (n.y + n.h * (i === 0 ? 0.26 : 0.74));
      e._pairSibling = list.length > 1;
      e._pairIndex = i;
      westOrderList.push(e);
    });
  }
  const westBoundYs = distributePorts(
    westOrderList.map((e) => e._nodeY),
    boundY + BOUND_HEADER + 18,
    boundY + boundaryH - 18,
    28,
  );
  westOrderList.forEach((e, i) => {
    const bx = boundary.x;
    const by = westBoundYs[i];
    if (e.flowDirection === 'out') {
      // 本 PBC → 西侧节点（例如本 PBC 发布事件给左侧调用方 PBC）
      e.sx = bx; e.sy = by;
      e.tx = e._nodeX; e.ty = e._nodeY;
    } else {
      // 西侧节点 → 本 PBC（含双向）
      e.sx = e._nodeX; e.sy = e._nodeY;
      e.tx = bx; e.ty = by;
    }
  });

  // 3) 东侧汇总边（本 PBC 边界右边框 ↔ 东侧节点左边框）
  const eastEdges = effective.filter((e) => e.layoutAxis === 'east');
  const eastByPeer = new Map();
  for (const e of eastEdges) {
    if (!eastByPeer.has(e.peerKey)) eastByPeer.set(e.peerKey, []);
    eastByPeer.get(e.peerKey).push(e);
  }
  const eastOrderList = [];
  for (const n of eastNodes) {
    const list = (eastByPeer.get(n.key) || []).sort((a, b) => kindOrder(a) - kindOrder(b));
    list.forEach((e, i) => {
      e._nodeX = n.x;
      e._nodeY = list.length === 1 ? (n.y + n.h / 2) : (n.y + n.h * (i === 0 ? 0.26 : 0.74));
      e._pairSibling = list.length > 1;
      e._pairIndex = i;
      eastOrderList.push(e);
    });
  }
  const eastBoundYs = distributePorts(
    eastOrderList.map((e) => e._nodeY),
    boundY + BOUND_HEADER + 18,
    boundY + boundaryH - 18,
    28,
  );
  eastOrderList.forEach((e, i) => {
    const bx = boundary.x + boundary.w;
    const by = eastBoundYs[i];
    if (e.flowDirection === 'in') {
      // 东侧节点 → 本 PBC（例如东侧下游 PBC 发布事件给本 PBC 订阅）
      e.sx = e._nodeX; e.sy = e._nodeY;
      e.tx = bx; e.ty = by;
    } else {
      // 本 PBC → 东侧节点（含双向）
      e.sx = bx; e.sy = by;
      e.tx = e._nodeX; e.ty = e._nodeY;
    }
  });

  // ---------- 曲线生成与紧凑徽标零重叠放置 ----------
  const blockersBase = [boundary, ...northNodes, ...westNodes, ...eastNodes];
  const placedLabels = [];
  const boundaryCenterY = boundY + boundaryH / 2;

  const laidEdges = effective.map((e) => {
    const sx = Number.isFinite(e.sx) ? e.sx : boundary.x;
    const sy = Number.isFinite(e.sy) ? e.sy : boundaryCenterY;
    const tx = Number.isFinite(e.tx) ? e.tx : boundary.x + boundary.w;
    const ty = Number.isFinite(e.ty) ? e.ty : boundaryCenterY;
    let c1, c2;
    if (e.layoutAxis === 'north') {
      const dy = (ty - sy) * 0.48;
      c1 = { x: sx, y: sy + dy };
      c2 = { x: tx, y: ty - dy };
    } else {
      const dx = (tx - sx) * 0.45;
      c1 = { x: sx + dx, y: sy };
      c2 = { x: tx - dx, y: ty };
    }
    const d = `M ${sx.toFixed(1)} ${sy.toFixed(1)} C ${c1.x.toFixed(1)} ${c1.y.toFixed(1)} ${c2.x.toFixed(1)} ${c2.y.toFixed(1)} ${tx.toFixed(1)} ${ty.toFixed(1)}`;
    const label = e.label || '';
    const lw = Math.min(g.labelMaxW, Math.ceil(textWidth(label) + 20));
    const lh = g.labelH;

    // 同节点存在 API + 事件双线时，略微错开 t 锚点让左右视觉层次更轻盈，同时严格经过碰撞盒检测。
    let ts;
    if (e.layoutAxis === 'north') {
      ts = e._pairSibling
        ? (e._pairIndex === 0 ? [0.44, 0.56, 0.36, 0.64, 0.5] : [0.58, 0.42, 0.66, 0.34, 0.5])
        : [0.5, 0.42, 0.58, 0.34, 0.66];
    } else {
      // 东西向边可能反向（sx > tx），按走廊从左到右统一语义错开。
      const isLeftToRight = sx <= tx;
      if (e._pairSibling) {
        const apiPref = isLeftToRight ? 0.42 : 0.58;
        const evPref = isLeftToRight ? 0.58 : 0.42;
        const first = e._pairIndex === 0 ? apiPref : evPref;
        ts = [first, 0.5, 1 - first, 0.34, 0.66, 0.28, 0.72];
      } else {
        ts = [0.5, 0.42, 0.58, 0.35, 0.65, 0.28, 0.72];
      }
    }
    const shifts = e.layoutAxis === 'north'
      ? [0, 12, -12, 24, -24]
      : [0, -10, 10, -20, 20];

    const clampBox = (cx, cy) => {
      const clampedCx = Math.max(g.pad + lw / 2, Math.min(totalW - g.pad - lw / 2, cx));
      const clampedCy = Math.max(g.topPad + lh / 2, Math.min(height - g.topPad - lh / 2, cy));
      return { x: clampedCx - lw / 2, y: clampedCy - lh / 2, w: lw, h: lh, cx: clampedCx, cy: clampedCy };
    };

    let best = null;
    for (const t of ts) {
      const p0 = { x: sx, y: sy };
      const p1 = { x: tx, y: ty };
      const pt = cubicPoint(p0, c1, c2, p1, t);
      const tan = cubicTangent(p0, c1, c2, p1, t);
      const tl = Math.hypot(tan.x, tan.y) || 1;
      const nx = -tan.y / tl;
      const ny = tan.x / tl;
      for (const sh of shifts) {
        const b = clampBox(pt.x + nx * sh, pt.y + ny * sh);
        if (!boxHits(b, blockersBase, 6) && !boxHits(b, placedLabels, 6)) {
          best = { x: b.cx, y: b.cy, box: { x: b.x, y: b.y, w: b.w, h: b.h } };
          break;
        }
      }
      if (best) break;
    }
    if (!best) {
      let minScore = Infinity;
      for (const t of ts) {
        const p0 = { x: sx, y: sy };
        const p1 = { x: tx, y: ty };
        const pt = cubicPoint(p0, c1, c2, p1, t);
        const b = clampBox(pt.x, pt.y);
        const sc = boxScore(b, blockersBase) + boxScore(b, placedLabels);
        if (sc < minScore) {
          minScore = sc;
          best = { x: b.cx, y: b.cy, box: { x: b.x, y: b.y, w: b.w, h: b.h } };
        }
      }
    }
    placedLabels.push(best.box);
    const cleaned = { ...e };
    delete cleaned._nodeX;
    delete cleaned._nodeY;
    delete cleaned._pairSibling;
    delete cleaned._pairIndex;
    return {
      ...cleaned,
      sx, sy, tx, ty, d,
      labelX: Math.round(best.x), labelY: Math.round(best.y),
      labelW: lw,
      labelH: lh,
    };
  });

  return {
    width: totalW,
    height,
    leftX: westX, rightX: eastX, boundX,
    leftW: westW, rightW: eastW, boundW,
    boundary,
    northNodes,
    westNodes,
    eastNodes,
    // 保留旧字段名供兼容引用：leftNodes 对应调用端，rightNodes 对应全部东西向节点。
    leftNodes: northNodes,
    rightNodes: [...westNodes, ...eastNodes],
    services: svcNodes,
    resources: resNodes,
    resourcesTopY: boundY + resHeadingRel,
    rawEdges: model.rawEdges || [],
    edges: laidEdges,
    events: model.events,
    eventRows: model.eventRows,
    diagnostics: model.diagnostics,
    pbcName: model.pbcName,
    known: model.known,
    edgeCount: laidEdges.length,
  };
}

// ---------- 选中节点对应的全部接口与事件明细（纯函数，与画布节点/连线 100% 对齐） ----------

// selectPbcArchNodeDetails 根据选中的画布节点键（'caller:<key>' 或 'ext:<key>'）
// 返回该节点的类型元数据、关联全部接口列表及关联全部事件列表。
export function selectPbcArchNodeDetails(layout, nodeKey) {
  if (!layout || !nodeKey) return null;
  const rawKey = String(nodeKey).trim();
  const idx = rawKey.indexOf(':');
  if (idx <= 0) return null;
  const groupKind = rawKey.slice(0, idx);
  const id = rawKey.slice(idx + 1);
  if (!id) return null;

  let node = null;
  let typeLabel = '';
  let category = '';

  if (groupKind === 'caller') {
    node = listOf(layout.northNodes).find((n) => n && n.key === id) || null;
    if (!node) return null;
    typeLabel = node.kind === 'unknown' ? '未登记调用方（判不了）' : '调用端 / 角色（南北向）';
    category = 'north';
  } else if (groupKind === 'ext') {
    const west = listOf(layout.westNodes).find((n) => n && n.key === id) || null;
    const east = west ? null : (listOf(layout.eastNodes).find((n) => n && n.key === id) || null);
    node = west || east;
    if (!node) return null;
    if (node.kind === 'unknown') {
      typeLabel = '未登记（判不了）';
      category = 'unknown';
    } else if (node.kind === 'system') {
      typeLabel = '外部系统（东西向集成）';
      category = 'system';
    } else if (!node.hasApi && node.hasEvent) {
      typeLabel = west ? '事件发布方 PBC（跨域事件）' : '事件订阅方 PBC（跨域事件）';
      category = west ? 'west' : 'east';
    } else if (west) {
      typeLabel = '调用方 PBC（东西向入）';
      category = 'west';
    } else {
      typeLabel = '下游依赖（东西向出）';
      category = 'east';
    }
  } else {
    return null;
  }

  // 1) 关联全部接口：读取完整原始逐条 API，不因画布汇总或顶部筛选开关而丢失真实契约。
  const sourceEdges = listOf(layout.rawEdges && layout.rawEdges.length ? layout.rawEdges : layout.edges);
  const apis = [];
  const seenApi = new Set();
  for (const e of sourceEdges) {
    if (!e || e.kind === 'event' || e.kind === 'event-in' || e.kind === 'event-out' || e.kind === 'api') continue;
    const hit = groupKind === 'caller'
      ? (e.kind === 'north' && e.fromKey === id)
      : (e.kind !== 'north' && (e.fromKey === id || e.toKey === id));
    if (!hit) continue;
    const apiObj = e.api || null;
    const depObj = e.dep || null;
    const directionKind = e.kind === 'north' ? 'north' : (e.kind === 'outbound' ? 'east-out' : 'east-in');
    const directionLabel = e.kind === 'north' ? '南北向' : (e.kind === 'outbound' ? '东西向出' : '东西向入');
    const apiId = e.apiId || (apiObj && apiObj.id) || (depObj && depObj.apiId) || '';
    const method = e.method || (apiObj && apiObj.method) || (depObj && depObj.method) || '';
    const path = e.path || (apiObj && apiObj.path) || (depObj && depObj.path) || '';
    const name = (apiObj && apiObj.name) || e.label || path || apiId || '未登记接口';
    const dedupeKey = `${directionKind}|${apiId || `${method} ${path}` || name}`;
    if (seenApi.has(dedupeKey)) continue;
    seenApi.add(dedupeKey);
    apis.push({
      id: e.id,
      apiId,
      name,
      method,
      path,
      directionKind,
      directionLabel,
      fromName: e.fromName || '',
      toName: e.toName || '',
      api: apiObj,
      dep: depObj,
      edge: e,
    });
  }
  apis.sort(compareByIdThenLabel);

  // 2) 关联全部事件：覆盖本 PBC 发布的事件与本 PBC 订阅的事件。
  const nodeTokens = buildNodeTokenSet(node);
  const evContainer = layout.events || {};
  const allEventRows = [...listOf(evContainer.outbound), ...listOf(evContainer.inbound)];
  const events = [];
  const seenEv = new Set();
  for (const row of allEventRows) {
    if (!eventMatchesNode(row, node, nodeTokens)) continue;
    const dedupeKey = `${row.direction}|${row.topic || ''}|${row.producerKey || row.producerName || ''}|${row.consumerKey || row.consumerName || ''}`;
    if (seenEv.has(dedupeKey)) continue;
    seenEv.add(dedupeKey);
    const evObj = row.event || null;
    const flowObj = row.flow || null;
    const producerName = row.producerName || (flowObj && flowObj.producerName) || '未登记';
    const consumerName = row.consumerName || (flowObj && flowObj.consumerName) || '未登记';
    events.push({
      id: row.id,
      eventId: (evObj && evObj.id) || (flowObj && flowObj.eventId) || '',
      direction: row.direction === 'out' ? 'out' : 'in',
      directionLabel: row.direction === 'out' ? '发布' : '订阅',
      name: row.name || row.topic || '未登记事件',
      topic: row.topic || '',
      producerName,
      consumerName,
      flowText: `${producerName} → ${consumerName}`,
      event: evObj,
      flow: flowObj,
      row,
    });
  }
  events.sort(compareByIdThenLabel);

  return {
    nodeKey: rawKey,
    groupKind,
    id,
    name: node.name || id,
    kind: node.kind || '',
    side: node.side || '',
    category,
    typeLabel,
    apis,
    events,
  };
}
