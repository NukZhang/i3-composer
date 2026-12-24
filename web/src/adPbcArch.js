// PBC AD「PBC 架构」边界系统图（#IL57G6 南北向垂直 + 东西向水平布局）。
//
// 信息分组与空间语义：
//   - 本 PBC 居中且有明确边界：服务组件、数据库与中间件（含 Redis 等）都在边界内；
//   - 南北向（端 / 角色 → 本 PBC 服务）：调用端排在边界正上方（北），橙色竖向箭头自上而下进入；
//   - 东西向（PBC 服务间交互及外部后端系统集成）：调用本 PBC 的上游 PBC / 外部集成系统在左侧（西）向右连入，
//     本 PBC 依赖的下游 PBC / 外部集成系统在右侧（东）向右连出，蓝色水平箭头表达东西向协作与集成；
//   - 每条连线对应一个真实接口，线上只显示接口名，可筛选、悬停聚焦并点击查看契约详情；
//   - 跨域事件在下方清单逐条列出真实 topic，不猜测缺失调用方。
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
  const serviceByKey = new Map(services.map((s) => [s.key, s]));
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
    if (!hit && name) {
      for (const n of externals.values()) {
        if (n.name === name && n.kind !== 'unknown' && kind !== 'unknown') { hit = n; break; }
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
    if (d.fromKey && isSelfRef(d.fromKey) === false && localKey && d.fromKey !== localKey
      && d.fromKey !== pbc.id && String(d.fromKey) !== String(unit)) {
      // 出站列表理论上只含本 PBC 出发的依赖；不匹配时仍保留数据，但按真实 fromName 说明。
    }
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
    // 同一设计视图内的发布事件：跨 PBC 订阅条目可能没有项目级 eventFlows，按 producerPbcId 找发布方。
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
  // 补齐项目级订阅与事件流中以本 PBC 为消费方的条目（防止本单元 events.subscribed 为空时漏掉已解析订阅）。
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
  const outRows = [];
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
    const row = {
      id: `outflow:${topic}:${cKey || cName}`, direction: 'out',
      topic: topic || '', name: (localEvent && localEvent.name) || topic || '未登记事件',
      event: localEvent, flow: flow || null,
      producerName: pbcName, producerKey: localKey,
      consumerName: cName, consumerKey: cKey,
    };
    eventsOut.push(row);
    outRows.push(row);
  };
  for (const f of listOf(project.eventFlows)) {
    if (!f || !f.producerKey) continue;
    if (localKey && f.producerKey !== localKey) continue;
    if (!localKey && f.producerUnit && unit && f.producerUnit !== unit) continue;
    if (f.consumerKey && isSelfRef(f.consumerKey)) continue;
    if (f.consumerKey && localKey && f.consumerKey === localKey) continue;
    pushOut(f.topic, f.consumerKey, f.consumerName, f);
  }
  // 同一设计视图里已登记的发布/订阅：补出跨 PBC 的发布流向（不造消费方）。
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
  const callerList = [...callers.values()].sort((a, b) => (a.kind === 'unknown') - (b.kind === 'unknown'));
  const externalList = [...externals.values()].sort((a, b) => (a.kind === 'unknown') - (b.kind === 'unknown'));
  return {
    known: !!group,
    pbc, pbcId: pbcKey, pbcName, localKey, unit,
    services, resources,
    callers: callerList,
    externals: externalList,
    edges: [...edgeMap.values()],
    events: { inbound: eventsIn, outbound: eventsOut },
    eventRows: [...eventsIn, ...eventsOut],
    diagnostics: listOf(project.diagnostics),
    unowned: (view && view.unowned) || null,
  };
}

const GEOM = {
  width: 960,
  pad: 18,
  topPad: 18,
  northW: 168,
  northH: 44,
  northGapX: 16,
  northGapY: 66,
  leftW: 164,
  boundW: 460,
  rightW: 164,
  gap: 134,
  nodeGap: 12,
  serviceW: 208,
  serviceH: 44,
  serviceGap: 12,
  resH: 30,
  resGap: 8,
  labelMaxW: 136,
  labelH: 20,
};
const BOUND_HEADER = 40;
const BOUND_PAD = 14;

function textWidth(text) {
  let w = 0;
  for (const ch of String(text || '')) w += /[\u4e00-\u9fff]/.test(ch) ? 10 : 6.2;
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
function boxHits(box, blockers, pad = 4) {
  for (const b of blockers) {
    if (box.x < b.x + b.w + pad && box.x + box.w > b.x - pad && box.y < b.y + b.h + pad && box.y + box.h > b.y - pad) return true;
  }
  return false;
}
function boxScore(box, blockers) {
  let score = 0;
  for (const b of blockers) {
    const ox = Math.max(0, Math.min(box.x + box.w, b.x + b.w + 2) - Math.max(box.x, b.x - 2));
    const oy = Math.max(0, Math.min(box.y + box.h, b.y + b.h + 2) - Math.max(box.y, b.y - 2));
    if (ox > 0 && oy > 0) score += ox * oy + 100;
  }
  return score;
}

export function layoutPbcArch(model) {
  const g = GEOM;
  const services = model.services || [];
  const resources = model.resources || [];
  const callers = model.callers || [];
  const externals = model.externals || [];

  // ---------- 东西向外部节点分侧：调用本 PBC 的上游 PBC 放西侧（左→中），本 PBC 依赖的下游（含双向）放东侧（中→右） ----------
  const extHasIn = new Set();
  const extHasOut = new Set();
  for (const e of model.edges || []) {
    if (e.kind === 'north') continue;
    if (e.fromSide === 'right' && e.fromKey) extHasIn.add(e.fromKey);
    if (e.toSide === 'right' && e.toKey) extHasOut.add(e.toKey);
  }
  const westRaw = [];
  const eastRaw = [];
  const extSideOf = new Map(); // extKey -> 'west' | 'east'
  for (const n of externals) {
    if (extHasIn.has(n.key) && !extHasOut.has(n.key)) {
      westRaw.push({ ...n, side: 'west' });
      extSideOf.set(n.key, 'west');
    } else {
      eastRaw.push({ ...n, side: 'east' });
      extSideOf.set(n.key, 'east');
    }
  }

  // 按实际服务与资源数量动态收缩边界宽度：单服务始终撑满边界宽度，杜绝单服务偏居左侧、
  // 箭头穿越空白区的问题；双资源自动双列并排（#IL5685 / #IL57G6）。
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
  const svcBottomRel = services.length
    ? svcTopRel + svcRows * g.serviceH + Math.max(0, svcRows - 1) * g.serviceGap
    : BOUND_HEADER + 14;
  const resHeadingRel = svcBottomRel + (resources.length ? 12 : 0);
  const resTopRel = resHeadingRel + 20;
  const resRows = Math.ceil(resources.length / resCols);
  const resBottomRel = resources.length
    ? resTopRel + resRows * g.resH + Math.max(0, resRows - 1) * g.resGap
    : svcBottomRel;
  const contentH = Math.max(resBottomRel + BOUND_PAD, services.length || resources.length ? 0 : BOUND_HEADER + 48);

  // 端口计数：东西向外部节点高度按连线条数展开，避免多接口挤在一起。
  const westEdgeCount = new Map();
  const eastEdgeCount = new Map();
  for (const e of model.edges || []) {
    if (e.kind === 'north') continue;
    const k = e.fromSide === 'right' ? e.fromKey : (e.toSide === 'right' ? e.toKey : '');
    if (!k) continue;
    const targetMap = extSideOf.get(k) === 'west' ? westEdgeCount : eastEdgeCount;
    targetMap.set(k, (targetMap.get(k) || 0) + 1);
  }
  const nodeHeight = (count) => Math.max(44, 18 + Math.max(1, count) * 18);
  const westNodes = westRaw.map((n) => ({ ...n, w: g.leftW, h: nodeHeight(westEdgeCount.get(n.key) || 0) }));
  const eastNodes = eastRaw.map((n) => ({ ...n, w: g.rightW, h: nodeHeight(eastEdgeCount.get(n.key) || 0) }));
  const stackHeight = (nodes) => nodes.reduce((s, n) => s + n.h, 0) + Math.max(0, nodes.length - 1) * g.nodeGap;

  const boundaryEdges = (model.edges || []).filter((e) => e.fromSide === 'boundary' || e.toSide === 'boundary');
  const boundaryH = Math.max(contentH, 72 + Math.max(0, boundaryEdges.length - 1) * 18);
  const northBandH = hasNorth ? (g.northH + g.northGapY) : 0;
  const midBandH = Math.max(boundaryH, stackHeight(westNodes), stackHeight(eastNodes), 144);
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

  // 东西向 PBC 节点居中排在左右两列。
  let wy = Math.round(midTopY + (midBandH - stackHeight(westNodes)) / 2);
  for (const n of westNodes) { n.x = westX; n.y = wy; wy += n.h + g.nodeGap; }
  let ey = Math.round(midTopY + (midBandH - stackHeight(eastNodes)) / 2);
  for (const n of eastNodes) { n.x = eastX; n.y = ey; ey += n.h + g.nodeGap; }

  // 服务与资源绝对位置（供渲染与连线锚点）。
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
  const serviceMap = new Map(svcNodes.map((s) => [s.key, s]));
  const northMap = new Map(northNodes.map((n) => [n.key, n]));
  const westMap = new Map(westNodes.map((n) => [n.key, n]));
  const eastMap = new Map(eastNodes.map((n) => [n.key, n]));
  const boundaryCenterY = boundY + boundaryH / 2;

  // ---------- 端口分配：北向走上边竖直进入，东西向走左右边水平进出 ----------
  const effective = (model.edges || []).map((raw) => {
    const e = { ...raw, serviceKey: raw.toSide === 'service' ? raw.toKey : '' };
    if (e.kind === 'north') {
      e.layoutAxis = 'north';
      return e;
    }
    const extKey = e.fromSide === 'right' ? e.fromKey : (e.toSide === 'right' ? e.toKey : '');
    const side = extSideOf.get(extKey) || 'east';
    e.layoutAxis = side; // 'west' | 'east'
    if (e.toSide === 'service' && (!e.toKey || !serviceMap.has(e.toKey))) {
      e.toSide = 'boundary';
      e.toBoundarySide = side;
    }
    return e;
  });

  const spread = (start, len, i, k) => {
    if (k <= 1) return start + len / 2;
    const span = Math.min(len - 20, (k - 1) * 18);
    return start + len / 2 + (i - (k - 1) / 2) * (span / (k - 1));
  };

  const byNorthFrom = new Map();
  const northTargets = [];
  const byWest = new Map();
  const byEast = new Map();
  const byServiceWest = new Map();
  const byServiceEast = new Map();
  const boundWest = [];
  const boundEast = [];

  for (const e of effective) {
    if (e.layoutAxis === 'north') {
      if (!byNorthFrom.has(e.fromKey)) byNorthFrom.set(e.fromKey, []);
      byNorthFrom.get(e.fromKey).push(e);
      northTargets.push(e);
      continue;
    }
    if (e.layoutAxis === 'west') {
      const k = e.fromSide === 'right' ? e.fromKey : e.toKey;
      if (!byWest.has(k)) byWest.set(k, []);
      byWest.get(k).push(e);
      if (e.toSide === 'service') {
        if (!byServiceWest.has(e.toKey)) byServiceWest.set(e.toKey, []);
        byServiceWest.get(e.toKey).push(e);
      } else if (e.fromSide === 'boundary' || e.toSide === 'boundary') {
        boundWest.push(e);
      }
      continue;
    }
    // east
    const k = e.fromSide === 'right' ? e.fromKey : e.toKey;
    if (!byEast.has(k)) byEast.set(k, []);
    byEast.get(k).push(e);
    if (e.toSide === 'service') {
      if (!byServiceEast.has(e.toKey)) byServiceEast.set(e.toKey, []);
      byServiceEast.get(e.toKey).push(e);
    } else if (e.fromSide === 'boundary' || e.toSide === 'boundary') {
      boundEast.push(e);
    }
  }

  // 1) 南北向：从北侧节点下边框出发，竖直落到 PBC 边界上边框（对齐目标服务 X，不遮挡标题文字）。
  for (const [key, list] of byNorthFrom.entries()) {
    const node = northMap.get(key);
    if (!node) continue;
    list.sort((a, b) => a.id.localeCompare(b.id));
    list.forEach((e, i) => {
      e.sx = spread(node.x, node.w, i, list.length);
      e.sy = node.y + node.h;
    });
  }
  northTargets.sort((a, b) => (a.sx || 0) - (b.sx || 0) || a.id.localeCompare(b.id));
  northTargets.forEach((e, i) => {
    const svc = e.serviceKey && serviceMap.has(e.serviceKey) ? serviceMap.get(e.serviceKey) : null;
    if (northTargets.length === 1 && northMap.has(e.fromKey)) {
      const ncx = northMap.get(e.fromKey).x + northMap.get(e.fromKey).w / 2;
      e.tx = Math.max(boundary.x + 28, Math.min(boundary.x + boundary.w - 28, ncx));
    } else if (svc && svcCols > 1) {
      e.tx = spread(svc.x, svc.w, i, northTargets.length);
    } else {
      e.tx = spread(boundary.x + 24, boundary.w - 48, i, northTargets.length);
    }
    e.ty = boundary.y;
  });

  // 2) 西侧上游 PBC：右边框向右出线 → 本 PBC 服务左边框（或边界左边框）。
  const otherY = (e) => {
    if (e.fromSide === 'right' && westMap.has(e.fromKey)) return westMap.get(e.fromKey).y;
    if (e.fromSide === 'right' && eastMap.has(e.fromKey)) return eastMap.get(e.fromKey).y;
    if (e.toSide === 'right' && eastMap.has(e.toKey)) return eastMap.get(e.toKey).y;
    if (e.toSide === 'service' && serviceMap.has(e.toKey)) return serviceMap.get(e.toKey).y;
    return boundaryCenterY;
  };
  for (const [key, list] of byWest.entries()) {
    const node = westMap.get(key);
    if (!node) continue;
    list.sort((a, b) => otherY(a) - otherY(b) || a.id.localeCompare(b.id));
    list.forEach((e, i) => {
      const y = spread(node.y, node.h, i, list.length);
      if (e.fromSide === 'right') { e.sx = node.x + node.w; e.sy = y; }
      if (e.toSide === 'right') { e.tx = node.x + node.w; e.ty = y; }
    });
  }
  for (const [key, list] of byServiceWest.entries()) {
    const svc = serviceMap.get(key);
    list.sort((a, b) => (westMap.get(a.fromKey)?.y || 0) - (westMap.get(b.fromKey)?.y || 0) || a.id.localeCompare(b.id));
    list.forEach((e, i) => {
      e.tx = svc.x;
      e.ty = spread(svc.y, svc.h, i, list.length);
    });
  }
  boundWest.sort((a, b) => otherY(a) - otherY(b) || a.id.localeCompare(b.id));
  boundWest.forEach((e, i) => {
    const top = boundY + 48;
    const bottom = boundY + boundaryH - 16;
    const y = boundWest.length <= 1 ? (top + bottom) / 2 : top + (i * (bottom - top)) / (boundWest.length - 1);
    if (e.fromSide === 'boundary') { e.sx = boundary.x; e.sy = y; }
    if (e.toSide === 'boundary') { e.tx = boundary.x; e.ty = y; }
  });

  // 3) 东侧下游 PBC：本 PBC 边界/服务右边框向右出线 → 东侧节点左边框。
  for (const [key, list] of byEast.entries()) {
    const node = eastMap.get(key);
    if (!node) continue;
    list.sort((a, b) => otherY(a) - otherY(b) || a.id.localeCompare(b.id));
    list.forEach((e, i) => {
      const y = spread(node.y, node.h, i, list.length);
      if (e.fromSide === 'right') { e.sx = node.x; e.sy = y; }
      if (e.toSide === 'right') { e.tx = node.x; e.ty = y; }
    });
  }
  for (const [key, list] of byServiceEast.entries()) {
    const svc = serviceMap.get(key);
    list.sort((a, b) => (eastMap.get(a.fromKey)?.y || 0) - (eastMap.get(b.fromKey)?.y || 0) || a.id.localeCompare(b.id));
    list.forEach((e, i) => {
      e.tx = svc.x + svc.w;
      e.ty = spread(svc.y, svc.h, i, list.length);
    });
  }
  boundEast.sort((a, b) => otherY(a) - otherY(b) || a.kind.localeCompare(b.kind) || a.id.localeCompare(b.id));
  boundEast.forEach((e, i) => {
    const top = boundY + 48;
    const bottom = boundY + boundaryH - 16;
    const y = boundEast.length <= 1 ? (top + bottom) / 2 : top + (i * (bottom - top)) / (boundEast.length - 1);
    if (e.fromSide === 'boundary') { e.sx = boundary.x + boundary.w; e.sy = y; }
    if (e.toSide === 'boundary') { e.tx = boundary.x + boundary.w; e.ty = y; }
  });

  // ---------- 曲线与标签避让 ----------
  const blockersBase = [boundary, ...northNodes, ...westNodes, ...eastNodes];
  const placedLabels = [];
  const laidEdges = effective.map((e, ord) => {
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
      const dx = (tx - sx) * 0.46;
      c1 = { x: sx + dx, y: sy };
      c2 = { x: tx - dx, y: ty };
    }
    const d = `M ${sx.toFixed(1)} ${sy.toFixed(1)} C ${c1.x.toFixed(1)} ${c1.y.toFixed(1)} ${c2.x.toFixed(1)} ${c2.y.toFixed(1)} ${tx.toFixed(1)} ${ty.toFixed(1)}`;
    const label = e.label || '';
    const lw = Math.min(g.labelMaxW, textWidth(label) + 14);
    const lh = g.labelH;
    const baseTs = e.layoutAxis === 'north'
      ? [0.48, 0.36, 0.6, 0.28, 0.68]
      : [0.5, 0.42, 0.58, 0.34, 0.66, 0.27, 0.73];
    const rot = ord % baseTs.length;
    const ts = [...baseTs.slice(rot), ...baseTs.slice(0, rot)];
    const shifts = e.layoutAxis === 'north'
      ? [0, 14, -14, 28, -28]
      : [11, -11, 18, -18, 26, -26, 0];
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
        const cx = pt.x + nx * sh;
        const cy = pt.y + ny * sh;
        const box = { x: cx - lw / 2, y: cy - lh / 2, w: lw, h: lh };
        if (!boxHits(box, blockersBase, 4) && !boxHits(box, placedLabels, 3)) {
          best = { x: cx, y: cy, box };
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
        const box = { x: pt.x - lw / 2, y: pt.y - lh / 2, w: lw, h: lh };
        const sc = boxScore(box, blockersBase) + boxScore(box, placedLabels);
        if (sc < minScore) { minScore = sc; best = { x: pt.x, y: pt.y, box }; }
      }
    }
    placedLabels.push(best.box);
    return {
      ...e,
      sx, sy, tx, ty, d,
      labelX: Math.round(best.x), labelY: Math.round(best.y),
      labelW: lw,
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
    // 保留旧字段名供兼容引用：leftNodes 对应调用端，rightNodes 对应全部东西向 PBC。
    leftNodes: northNodes,
    rightNodes: [...westNodes, ...eastNodes],
    services: svcNodes,
    resources: resNodes,
    resourcesTopY: boundY + resHeadingRel,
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

  // 1) 关联全部接口：直接对齐画布 edges，不因顶部筛选开关而丢失真实契约。
  const apis = [];
  const seenApi = new Set();
  for (const e of listOf(layout.edges)) {
    if (!e || e.kind === 'event-in' || e.kind === 'event-out') continue;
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
