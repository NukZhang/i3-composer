// 项目级整体 AD 系统关系图的纯布局函数（Gitee #IL4IG5）。
//
// 页面只做渲染与交互；节点位置、锚点、贝塞尔控制点都在这里确定性算出：
//   - 五端在北（顶部一行），五域（PBC）在南（下方一行）；域内服务独立节点、
//     数据与中间件归本域卡片；
//   - 入口调用：端底部 → PBC 顶部；PBC 间调用 / 异步事件：PBC 底部走下方泳道；
//   - 同一对对象的多条关系按端口分散，PBC 间边按区间着色分配泳道，避免重叠；
//   - 边的起终点都取在节点矩形边界上，不会悬空、也不会穿过节点卡片。
// 不使用自由拖拽布局：同一份服务端投影永远得到同一张图。

export const GRAPH_KIND_LABEL = {
  entry: '入口调用',
  api: '调用',
  event: '异步事件',
};

function listOf(v) {
  return Array.isArray(v) ? v : [];
}

function addTo(map, key, value) {
  if (!map.has(key)) map.set(key, []);
  map.get(key).push(value);
}

// groupSystemEdges 把入口边、PBC 间 API 依赖、事件流按「端点对」归并成图上的边。
// 同一条入口的多个接口不重复画 28 条线：聚合为一条线，明细在选中/展开后列出。
export function groupSystemEdges(data) {
  const entryMap = new Map();
  for (const e of listOf(data && data.entryEdges)) {
    const from = String(e.endpoint || '');
    const to = String(e.providerKey || '');
    if (!from || !to) continue;
    const key = from + '\u0000' + to;
    if (!entryMap.has(key)) {
      entryMap.set(key, { kind: 'entry', from, to, items: [], labels: [], count: 0 });
    }
    const g = entryMap.get(key);
    g.items.push(e);
    g.labels.push(`${e.method || ''} ${e.path || ''}`.trim());
    g.count = g.items.length;
  }
  const apiMap = new Map();
  for (const d of listOf(data && data.deps)) {
    if (!d || d.kind !== 'api') continue;
    const from = String(d.fromKey || '');
    const to = String(d.toKey || '');
    if (!from || !to || from === to) continue;
    const key = from + '\u0000' + to;
    if (!apiMap.has(key)) {
      apiMap.set(key, { kind: 'api', from, to, items: [], labels: [], count: 0 });
    }
    const g = apiMap.get(key);
    g.items.push(d);
    g.labels.push(String(d.label || `${d.method || ''} ${d.path || ''}`.trim()));
    g.count = g.items.length;
  }
  const eventMap = new Map();
  for (const f of listOf(data && data.flows)) {
    const from = String(f.producerKey || '');
    const to = String(f.consumerKey || '');
    if (!from || !to || from === to) continue;
    const key = from + '\u0000' + to;
    if (!eventMap.has(key)) {
      eventMap.set(key, { kind: 'event', from, to, items: [], labels: [], count: 0 });
    }
    const g = eventMap.get(key);
    g.items.push(f);
    g.labels.push(String(f.topic || ''));
    g.count = g.items.length;
  }
  return {
    entries: [...entryMap.values()],
    apis: [...apiMap.values()],
    events: [...eventMap.values()],
  };
}

function assignLanes(edges) {
  const sorted = [...edges].sort((a, b) => {
    if (a.minX !== b.minX) return a.minX - b.minX;
    if (a.maxX !== b.maxX) return a.maxX - b.maxX;
    return (a.kind + a.from + a.to).localeCompare(b.kind + b.from + b.to);
  });
  const laneEnds = [];
  let next = 0;
  for (const e of sorted) {
    let lane = -1;
    for (let i = 0; i < laneEnds.length; i++) {
      if (laneEnds[i] <= e.minX - 8) {
        lane = i;
        break;
      }
    }
    if (lane < 0) {
      lane = laneEnds.length;
      laneEnds.push(0);
    }
    laneEnds[lane] = e.maxX;
    e.lane = lane;
    next = Math.max(next, lane + 1);
  }
  return next;
}

// buildSystemGraph 返回可确定性渲染的节点与边。
export function buildSystemGraph(data, options = {}) {
  const pbcs = listOf(data && data.pbcs);
  const names = new Map();
  for (const p of pbcs) names.set(p.key, p.name || p.id || p.key);
  const edges = groupSystemEdges(data);

  const endpoints = [];
  const epSeen = new Set();
  for (const g of edges.entries) {
    if (!epSeen.has(g.from)) {
      epSeen.add(g.from);
      endpoints.push(g.from);
    }
  }
  for (const ep of listOf(options.endpoints)) {
    if (ep && !epSeen.has(ep)) {
      epSeen.add(ep);
      endpoints.push(String(ep));
    }
  }
  endpoints.sort((a, b) => a.localeCompare(b));

  const perRow = Math.max(1, Math.min(5, endpoints.length || 1));
  const rows = Math.max(1, Math.ceil(endpoints.length / perRow));
  const cardW = 200;
  const gap = 20;
  const padding = 20;
  const worldW = Math.max(760, padding * 2 + pbcs.length * cardW + Math.max(0, pbcs.length - 1) * gap);
  const epW = 150;
  const epH = 40;
  const rowH = 54;
  const topArea = rows * rowH + 10;
  const pbcY = topArea + 44;

  const endpointNodes = [];
  const endpointByName = new Map();
  endpoints.forEach((name, i) => {
    const row = Math.floor(i / perRow);
    const rowCount = Math.min(perRow, endpoints.length - row * perRow);
    const col = i % perRow;
    const usable = worldW - padding * 2;
    const step = rowCount > 1 ? usable / (rowCount - 1) : 0;
    const cx = rowCount > 1 ? padding + col * step : worldW / 2;
    const x = Math.round(Math.min(worldW - padding - epW, Math.max(padding, cx - epW / 2)));
    const y = padding + row * rowH;
    const node = {
      id: 'endpoint:' + name, key: name, type: 'endpoint', name,
      x, y, w: epW, h: epH, cx: x + epW / 2, cy: y + epH / 2,
    };
    endpointNodes.push(node);
    endpointByName.set(name, node);
  });

  // PBC 卡片高度按域内服务/资源数量统一取最大值，保证一行卡片顶边对齐、互不相交。
  let cardH = 190;
  for (const p of pbcs) {
    const svcs = listOf(p.components);
    const ress = [...listOf(p.datastores), ...listOf(p.middleware)];
    const h = 64 + Math.max(1, svcs.length) * 24 + (ress.length ? 16 + ress.length * 20 : 0) + 8;
    cardH = Math.max(cardH, h);
  }
  const pbcNodes = [];
  const pbcByKey = new Map();
  pbcs.forEach((p, i) => {
    const x = padding + i * (cardW + gap);
    const y = pbcY;
    const services = listOf(p.components).map((c, j) => ({
      id: 'service:' + (c.id || c.name || j),
      key: c.id || c.name || ('svc-' + j),
      type: 'service',
      name: c.name || c.id || '未登记服务',
      record: c,
      x: 8, y: 58 + j * 24, w: cardW - 16, h: 20,
    }));
    const resources = [
      ...listOf(p.datastores).map((d) => ({ kind: 'datastore', record: d })),
      ...listOf(p.middleware).map((m) => ({ kind: 'middleware', record: m })),
    ].map((r, j) => ({
      id: 'resource:' + (r.record.id || r.record.name || j),
      key: r.record.id || r.record.name || ('res-' + j),
      type: 'resource',
      resKind: r.kind,
      name: r.record.name || r.record.id || '未登记资源',
      record: r.record,
      x: 8, y: 58 + Math.max(1, services.length) * 24 + 16 + j * 20, w: cardW - 16, h: 18,
    }));
    const node = {
      id: 'pbc:' + p.key, key: p.key, type: 'pbc', name: names.get(p.key) || p.key,
      record: p, x, y, w: cardW, h: cardH, cx: x + cardW / 2, cy: y + cardH / 2,
      services, resources,
    };
    pbcNodes.push(node);
    pbcByKey.set(p.key, node);
  });

  // 入口边：端底部 → PBC 顶部，端口按方向排序分散，弧线留在两行之间的空白区。
  const entryGroups = edges.entries.filter((g) => endpointByName.has(g.from) && pbcByKey.has(g.to));
  const outByEp = new Map();
  const inByPbc = new Map();
  for (const g of entryGroups) {
    addTo(outByEp, g.from, g);
    addTo(inByPbc, g.to, g);
  }
  for (const [name, list] of outByEp.entries()) {
    const node = endpointByName.get(name);
    list.sort((a, b) => (pbcByKey.get(a.to).cx - pbcByKey.get(b.to).cx) || a.to.localeCompare(b.to));
    list.forEach((g, i) => {
      const port = list.length === 1 ? node.cx : node.x + 16 + (i * (node.w - 32)) / (list.length - 1);
      g.startX = Math.round(port * 10) / 10;
      g.startY = node.y + node.h;
    });
  }
  for (const [key, list] of inByPbc.entries()) {
    const node = pbcByKey.get(key);
    list.sort((a, b) => (endpointByName.get(a.from).cx - endpointByName.get(b.from).cx) || a.from.localeCompare(b.from));
    list.forEach((g, i) => {
      const port = list.length === 1 ? node.cx : node.x + 14 + (i * (node.w - 28)) / (list.length - 1);
      g.endX = Math.round(port * 10) / 10;
      g.endY = node.y;
    });
  }

  // PBC 间边：从底部走下方泳道，按横跨区间着色分配泳道，避免叠在一起或穿过卡片。
  const pbcEdges = [...edges.apis, ...edges.events].filter((g) => pbcByKey.has(g.from) && pbcByKey.has(g.to));
  const bottomY = pbcY + cardH;
  for (const g of pbcEdges) {
    const a = pbcByKey.get(g.from);
    const b = pbcByKey.get(g.to);
    g.minX = Math.min(a.cx, b.cx);
    g.maxX = Math.max(a.cx, b.cx);
    g.startX = a.cx;
    g.startY = bottomY;
    g.endX = b.cx;
    g.endY = bottomY;
  }
  // 同一节点多条出边/入边的锚点轻微错开，避免完全重叠在同一点。
  for (const node of pbcNodes) {
    const outs = pbcEdges.filter((g) => g.from === node.key).sort((a, b) => a.to.localeCompare(b.to));
    outs.forEach((g, i) => {
      const off = outs.length > 1 ? (i - (outs.length - 1) / 2) * 14 : 0;
      g.startX = Math.round((node.cx + off) * 10) / 10;
    });
    const ins = pbcEdges.filter((g) => g.to === node.key).sort((a, b) => a.from.localeCompare(b.from));
    ins.forEach((g, i) => {
      const off = ins.length > 1 ? (i - (ins.length - 1) / 2) * 14 : 0;
      g.endX = Math.round((node.cx + off) * 10) / 10;
    });
  }
  const laneCount = assignLanes(pbcEdges);
  const laneStep = 20;
  const firstLane = 30;
  const worldH = bottomY + firstLane + Math.max(1, laneCount) * laneStep + 18;

  const graphEdges = [];
  for (const g of entryGroups) {
    const dy = g.endY - g.startY;
    const mid = g.startY + dy * 0.5;
    const d = `M ${g.startX} ${g.startY} C ${g.startX} ${Math.round(mid)} ${g.endX} ${Math.round(mid)} ${g.endX} ${g.endY}`;
    graphEdges.push({
      id: `${g.kind}:${g.from}->${g.to}`,
      kind: g.kind, from: g.from, to: g.to,
      fromName: g.from, toName: names.get(g.to) || g.to,
      labels: g.labels, count: g.count, items: g.items,
      x1: g.startX, y1: g.startY, x2: g.endX, y2: g.endY, d,
      labelX: Math.round((g.startX + g.endX) / 2), labelY: Math.round(mid),
    });
  }
  for (const g of pbcEdges) {
    const laneY = firstLane + (g.lane || 0) * laneStep;
    const cy = Math.round(bottomY + laneY);
    const d = `M ${g.startX} ${g.startY} C ${g.startX} ${cy} ${g.endX} ${cy} ${g.endX} ${g.endY}`;
    graphEdges.push({
      id: `${g.kind}:${g.from}->${g.to}`,
      kind: g.kind, from: g.from, to: g.to,
      fromName: names.get(g.from) || g.from, toName: names.get(g.to) || g.to,
      labels: g.labels, count: g.count, items: g.items,
      x1: g.startX, y1: g.startY, x2: g.endX, y2: g.endY, d,
      lane: g.lane || 0,
      labelX: Math.round((g.startX + g.endX) / 2),
      labelY: Math.round(bottomY + laneY),
      label: `${GRAPH_KIND_LABEL[g.kind] || g.kind} × ${g.count}`,
    });
  }

  return {
    width: worldW,
    height: worldH,
    endpointNodes,
    pbcNodes,
    edges: graphEdges,
    bottomY,
    pbcY,
    cardH,
  };
}

// graphEdgeAnchored 判一条边的起终点是否都落在对应节点矩形边界上（供单测与验收核对）。
export function graphEdgeAnchored(edge, layout) {
  const nodeFor = (ref, role) => {
    const node = layout.endpointNodes.find((n) => n.name === ref)
      || layout.pbcNodes.find((n) => n.key === ref);
    if (node) return node;
    return null;
  };
  const fromNode = nodeFor(edge.from);
  const toNode = nodeFor(edge.to);
  if (!fromNode || !toNode) return false;
  const onBoundary = (node, x, y) => {
    const eps = 0.2;
    const withinX = x >= node.x - eps && x <= node.x + node.w + eps;
    const withinY = y >= node.y - eps && y <= node.y + node.h + eps;
    if (!withinX || !withinY) return false;
    const nearVertical = Math.abs(y - node.y) <= eps || Math.abs(y - (node.y + node.h)) <= eps;
    const nearHorizontal = Math.abs(x - node.x) <= eps || Math.abs(x - (node.x + node.w)) <= eps;
    return nearVertical || nearHorizontal;
  };
  return onBoundary(fromNode, edge.x1, edge.y1) && onBoundary(toNode, edge.x2, edge.y2);
}

// pbcCardsIntersect 判两张 PBC 卡片是否相交（验收断言用：布局必须互不相交）。
export function pbcCardsIntersect(a, b) {
  return !(a.x + a.w <= b.x || b.x + b.w <= a.x || a.y + a.h <= b.y || b.y + b.h <= a.y);
}
