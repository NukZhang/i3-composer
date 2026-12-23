// PBC AD「PBC 架构」边界系统图（原型还原 / 借鉴治理系统层）。
//
// 信息分组：
//   - 本 PBC 有明确边界：服务组件、数据库与中间件（含 Redis 等）都在边界内；
//   - 北向调用端 / 外部系统在边界外左侧；
//   - 东西向依赖的 PBC / 系统在边界外右侧；
//   - 每条北向 / 东西向连线对应一个真实接口，线上只显示接口名；
//     同一对系统之间的多个接口分配独立端口与标签位置，逐个可辨认、可点开；
//   - 跨域事件用虚线连到真实生产 / 消费方，并在下方列表逐条列出 topic；
//   - 没有调用方 / 提供方 / 生产者的数据不猜测，画成「未登记（判不了）」节点。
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
  for (const e of arch.subscriptions) {
    if (!e) continue;
    const prov = resolveProducer(e.topic);
    const pKey = prov ? prov.producerKey : '';
    const pName = prov ? (prov.producerName || pKey) : '未登记生产者（判不了）';
    const row = {
      id: `sub:${e.id || e.topic}`, direction: 'in',
      topic: e.topic || '', name: e.name || e.topic || '未登记事件', event: e,
      producerName: pName, producerKey: pKey,
      consumerName: pbcName, resolved: !!prov,
    };
    eventsIn.push(row);
  }
  const outRows = [];
  const seenOut = new Set();
  const pushOut = (topic, consumerKey, consumerName, flow) => {
    const dedupe = `${topic}|${consumerKey || consumerName}`;
    if (seenOut.has(dedupe)) return;
    seenOut.add(dedupe);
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
  pad: 14,
  topPad: 18,
  leftW: 164,
  boundW: 460,
  rightW: 164,
  gap: 136,
  nodeGap: 12,
  serviceW: 208,
  serviceH: 44,
  serviceGap: 12,
  resH: 30,
  resGap: 8,
  labelMaxW: 130,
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
  const hasLeft = (model.callers || []).length > 0;
  const hasRight = (model.externals || []).length > 0;
  // 按实际服务与资源数量动态收缩边界宽度：单服务始终撑满边界宽度，杜绝单服务偏居左侧、
  // 右侧箭头穿越空白区的问题；双资源自动双列并排（#IL5685）。
  const svcCols = services.length <= 1 ? 1 : 2;
  const resCols = resources.length <= 1 ? 1 : 2;
  const boundW = svcCols === 1 ? (resources.length <= 1 ? 290 : 368) : g.boundW;
  const serviceW = svcCols === 1 ? (boundW - BOUND_PAD * 2) : g.serviceW;
  const leftW = hasLeft ? g.leftW : 0;
  const rightW = hasRight ? g.rightW : 0;
  const leftGap = hasLeft ? g.gap : 0;
  const rightGap = hasRight ? g.gap : 0;
  const leftX = g.pad;
  const boundX = leftX + leftW + leftGap;
  const rightX = boundX + boundW + rightGap;
  const totalW = Math.max(540, rightX + rightW + g.pad);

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

  // 端口计数：每个外部节点高度按连线条数展开，避免多接口挤在一起。
  const leftEdgeCount = new Map();
  const rightEdgeCount = new Map();
  for (const e of model.edges) {
    if (e.fromSide === 'left') leftEdgeCount.set(e.fromKey, (leftEdgeCount.get(e.fromKey) || 0) + 1);
    if (e.fromSide === 'right') rightEdgeCount.set(e.fromKey, (rightEdgeCount.get(e.fromKey) || 0) + 1);
    if (e.toSide === 'right') rightEdgeCount.set(e.toKey, (rightEdgeCount.get(e.toKey) || 0) + 1);
  }
  const nodeHeight = (count) => Math.max(44, 18 + Math.max(1, count) * 18);
  const leftNodes = model.callers.map((n) => ({ ...n, w: g.leftW, h: nodeHeight(leftEdgeCount.get(n.key) || 0) }));
  const rightNodes = model.externals.map((n) => ({ ...n, w: g.rightW, h: nodeHeight(rightEdgeCount.get(n.key) || 0) }));
  const stackHeight = (nodes) => nodes.reduce((s, n) => s + n.h, 0) + Math.max(0, nodes.length - 1) * g.nodeGap;

  const boundaryEdges = model.edges.filter((e) => e.fromSide === 'boundary' || e.toSide === 'boundary');
  const boundaryH = Math.max(contentH, 72 + Math.max(0, boundaryEdges.length - 1) * 18);
  const height = Math.max(boundaryH, stackHeight(leftNodes), stackHeight(rightNodes), 164) + g.topPad * 2;
  const boundY = Math.round((height - boundaryH) / 2);
  const boundary = { x: boundX, y: boundY, w: boundW, h: boundaryH };

  // 分开摆放，保证左右列各自水平对齐。
  let ly = Math.round((height - stackHeight(leftNodes)) / 2);
  for (const n of leftNodes) { n.x = leftX; n.y = ly; ly += n.h + g.nodeGap; }
  let ry = Math.round((height - stackHeight(rightNodes)) / 2);
  for (const n of rightNodes) { n.x = rightX; n.y = ry; ry += n.h + g.nodeGap; }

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
  const leftMap = new Map(leftNodes.map((n) => [n.key, n]));
  const rightMap = new Map(rightNodes.map((n) => [n.key, n]));
  const boundaryCenterY = boundY + boundaryH / 2;

  // ---------- 端口分配 ----------
  const edges = model.edges.map((e) => ({ ...e }));
  // 目标服务缺失时退回到边界（并在右侧/左侧边进入），不伪造组件。
  const effective = edges.map((e) => {
    if (e.toSide === 'service' && (!e.toKey || !serviceMap.has(e.toKey))) {
      const side = e.fromSide === 'left' ? 'left' : 'right';
      return { ...e, toSide: 'boundary', toBoundarySide: side };
    }
    return e;
  });
  const spread = (y0, hgt, i, k) => {
    if (k <= 1) return y0 + hgt / 2;
    const span = Math.min(hgt - 16, (k - 1) * 15);
    return y0 + hgt / 2 + (i - (k - 1) / 2) * (span / (k - 1));
  };
  const byFromLeft = new Map();
  const byRight = new Map();
  const byServiceLeft = new Map();
  const byServiceRight = new Map();
  const boundRight = [];
  const boundLeft = [];
  for (const e of effective) {
    if (e.fromSide === 'left') {
      if (!byFromLeft.has(e.fromKey)) byFromLeft.set(e.fromKey, []);
      byFromLeft.get(e.fromKey).push(e);
    }
    if (e.fromSide === 'right') {
      if (!byRight.has(e.fromKey)) byRight.set(e.fromKey, []);
      byRight.get(e.fromKey).push(e);
    }
    if (e.toSide === 'right') {
      if (!byRight.has(e.toKey)) byRight.set(e.toKey, []);
      byRight.get(e.toKey).push(e);
    }
    if (e.toSide === 'service') {
      const map = e.fromSide === 'left' ? byServiceLeft : byServiceRight;
      if (!map.has(e.toKey)) map.set(e.toKey, []);
      map.get(e.toKey).push(e);
    }
    if (e.fromSide === 'boundary' || (e.toSide === 'boundary' && (!e.toBoundarySide || e.toBoundarySide === 'right'))) {
      boundRight.push(e);
    }
    if (e.toSide === 'boundary' && e.toBoundarySide === 'left') boundLeft.push(e);
  }
  const otherY = (e) => {
    if (e.fromSide === 'right' && rightMap.has(e.fromKey)) return rightMap.get(e.fromKey).y;
    if (e.toSide === 'right' && rightMap.has(e.toKey)) return rightMap.get(e.toKey).y;
    if (e.toSide === 'service' && serviceMap.has(e.toKey)) return serviceMap.get(e.toKey).y;
    return boundaryCenterY;
  };
  // 左侧节点：右边界出线，按目标高度排序分散。
  for (const [key, list] of byFromLeft.entries()) {
    const node = leftMap.get(key);
    if (!node) continue;
    list.sort((a, b) => {
      const ay = a.toSide === 'service' && serviceMap.has(a.toKey) ? serviceMap.get(a.toKey).y : boundY;
      const by = b.toSide === 'service' && serviceMap.has(b.toKey) ? serviceMap.get(b.toKey).y : boundY;
      return ay - by || a.id.localeCompare(b.id);
    });
    list.forEach((e, i) => {
      e.sx = node.x + node.w;
      e.sy = spread(node.y, node.h, i, list.length);
    });
  }
  // 右侧外部节点：左边界进出线，按另一端高度排序分散；同一节点多条线各占端口。
  for (const [key, list] of byRight.entries()) {
    const node = rightMap.get(key);
    if (!node) continue;
    list.sort((a, b) => {
      const ay = a.fromSide === 'right' ? otherY(a) : boundaryCenterY;
      const by = b.fromSide === 'right' ? otherY(b) : boundaryCenterY;
      return ay - by || a.id.localeCompare(b.id);
    });
    list.forEach((e, i) => {
      const y = spread(node.y, node.h, i, list.length);
      if (e.fromSide === 'right') { e.sx = node.x; e.sy = y; }
      if (e.toSide === 'right') { e.tx = node.x; e.ty = y; }
    });
  }
  // 服务端口：左侧进入（北向）走服务左边框，右侧进入（东西向/入站）走服务右边框。
  for (const [key, list] of byServiceLeft.entries()) {
    const svc = serviceMap.get(key);
    list.sort((a, b) => (leftMap.get(a.fromKey)?.y || 0) - (leftMap.get(b.fromKey)?.y || 0) || a.id.localeCompare(b.id));
    list.forEach((e, i) => {
      e.tx = svc.x;
      e.ty = spread(svc.y, svc.h, i, list.length);
    });
  }
  for (const [key, list] of byServiceRight.entries()) {
    const svc = serviceMap.get(key);
    list.sort((a, b) => (rightMap.get(a.fromKey)?.y || 0) - (rightMap.get(b.fromKey)?.y || 0) || a.id.localeCompare(b.id));
    list.forEach((e, i) => {
      e.tx = svc.x + svc.w;
      e.ty = spread(svc.y, svc.h, i, list.length);
    });
  }
  // 边界右边界端口：统一沿边界右侧排序分散。
  boundRight.sort((a, b) => {
    const ay = otherY(a); const by = otherY(b);
    return ay - by || a.kind.localeCompare(b.kind) || a.id.localeCompare(b.id);
  });
  boundRight.forEach((e, i) => {
    const top = boundY + 48;
    const bottom = boundY + boundaryH - 16;
    const y = boundRight.length <= 1 ? (top + bottom) / 2 : top + (i * (bottom - top)) / (boundRight.length - 1);
    if (e.fromSide === 'boundary') { e.sx = boundary.x + boundary.w; e.sy = y; }
    if (e.toSide === 'boundary') { e.tx = boundary.x + boundary.w; e.ty = y; }
  });
  boundLeft.forEach((e, i) => {
    const top = boundY + 48;
    const bottom = boundY + boundaryH - 16;
    const y = boundLeft.length <= 1 ? (top + bottom) / 2 : top + (i * (bottom - top)) / (boundLeft.length - 1);
    e.tx = boundary.x; e.ty = y;
  });

  // ---------- 曲线与标签避让 ----------
  const blockersBase = [boundary, ...leftNodes, ...rightNodes];
  const placedLabels = [];
  const laidEdges = effective.map((e, ord) => {
    const sx = Number.isFinite(e.sx) ? e.sx : boundary.x;
    const sy = Number.isFinite(e.sy) ? e.sy : boundaryCenterY;
    const tx = Number.isFinite(e.tx) ? e.tx : boundary.x + boundary.w;
    const ty = Number.isFinite(e.ty) ? e.ty : boundaryCenterY;
    const c1 = { x: sx + (tx - sx) * 0.46, y: sy };
    const c2 = { x: tx - (tx - sx) * 0.46, y: ty };
    const d = `M ${sx.toFixed(1)} ${sy.toFixed(1)} C ${c1.x.toFixed(1)} ${c1.y.toFixed(1)} ${c2.x.toFixed(1)} ${c2.y.toFixed(1)} ${tx.toFixed(1)} ${ty.toFixed(1)}`;
    const label = e.label || '';
    const lw = Math.min(g.labelMaxW, textWidth(label) + 14);
    const lh = g.labelH;
    // 北向线从调用方（左侧）进入边界，标签靠近调用方一侧并按序号错开，避免所有标签
    // 堆在同一列、难以看出属于哪条线；东西向/出站线仍放在中间走廊。
    const baseTs = e.kind === 'north'
      ? [0.34, 0.46, 0.26, 0.54, 0.18, 0.62, 0.1, 0.7]
      : [0.5, 0.42, 0.58, 0.34, 0.66, 0.27, 0.73, 0.2, 0.8];
    const rot = ord % baseTs.length;
    const ts = [...baseTs.slice(rot), ...baseTs.slice(0, rot)];
    const shifts = [11, -11, 17, -17, 24, -24, 31, -31, 0];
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
      // 都挤时取重叠面积最小的位置。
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
    leftX, rightX, boundX,
    leftW, rightW, boundW,
    boundary,
    leftNodes,
    rightNodes,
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
