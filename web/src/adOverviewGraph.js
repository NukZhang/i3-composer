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
  depends_on: '战略依赖',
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
  const externalApiMap = new Map();
  for (const e of listOf(data && data.entryEdges)) {
    const from = String(e.endpoint || '');
    const to = String(e.providerKey || '');
    if (!from || !to) continue;
    // 东西向外部后端系统集成（如 SAP 主数据同步、边缘网关上报）走左侧东西向集成列，不混入顶部南北向端行（#IL58CT）。
    if (e.direction === 'east_west') {
      const fromKey = 'ext:' + from;
      const key = fromKey + '\u0000' + to;
      if (!externalApiMap.has(key)) {
        externalApiMap.set(key, {
          kind: 'api', external: true, from: fromKey, fromName: from, to,
          items: [], labels: [], count: 0,
        });
      }
      const g = externalApiMap.get(key);
      g.items.push(e);
      g.labels.push(`${e.method || ''} ${e.path || ''}`.trim());
      g.count = g.items.length;
      continue;
    }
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
  const strategicRawMap = new Map();
  for (const d of listOf(data && data.deps)) {
    if (!d) continue;
    const from = String(d.fromKey || '');
    const to = String(d.toKey || '');
    if (!from || !to || from === to) continue;
    const key = from + '\u0000' + to;
    if (d.kind === 'api') {
      if (!apiMap.has(key)) {
        apiMap.set(key, { kind: 'api', from, to, items: [], labels: [], count: 0 });
      }
      const g = apiMap.get(key);
      g.items.push(d);
      g.labels.push(String(d.label || `${d.method || ''} ${d.path || ''}`.trim()));
      g.count = g.items.length;
    } else if (d.kind === 'depends_on') {
      if (!strategicRawMap.has(key)) {
        strategicRawMap.set(key, { kind: 'depends_on', from, to, items: [], labels: [], count: 0 });
      }
      const g = strategicRawMap.get(key);
      g.items.push(d);
      const lbl = String(d.label || '战略依赖').trim();
      if (lbl && !g.labels.includes(lbl)) g.labels.push(lbl);
      g.count = g.items.length;
    }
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
  // 阶段二详细 AD 已存在正式 api / event 边的一对 PBC 不再叠加宏观战略依赖线，避免画布叠线；
  // 宏观态或尚未产出详细跨 PBC 接口/事件的 PBC 对则完整保留战略依赖连线。
  const detailedPairs = new Set();
  for (const g of [...apiMap.values(), ...eventMap.values()]) {
    detailedPairs.add(g.from + '\u0000' + g.to);
    detailedPairs.add(g.to + '\u0000' + g.from);
  }
  const strategic = [...strategicRawMap.values()]
    .filter((g) => !detailedPairs.has(g.from + '\u0000' + g.to))
    .sort((a, b) => a.from.localeCompare(b.from) || a.to.localeCompare(b.to));
  return {
    entries: [...entryMap.values()],
    externalApis: [...externalApiMap.values()],
    apis: [...apiMap.values()],
    events: [...eventMap.values()],
    strategic,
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
// 版式对齐原型系统上下文画布：五列等宽 PBC 白底大卡（顶边 3px 橙线）、
// 端节点居中排在各自列上方、域内服务整行浅灰条、数据/中间件浅蓝块；
// 尺寸按 1200 世界宽度设计，1550×1000 桌面在隐藏右栏后可按 100% 原尺寸显示。
export function buildSystemGraph(data, options = {}) {
  const pbcs = listOf(data && data.pbcs);
  const names = new Map();
  for (const p of pbcs) names.set(p.key, p.name || p.id || p.key);
  const edges = groupSystemEdges(data);
  const pbcIndex = new Map();
  pbcs.forEach((p, i) => pbcIndex.set(p.key, i));

  // 端节点：按「主要调用域的平均列位置」排序，减少入口箭头交叉；同一份投影结果稳定。
  const entryGroups = edges.entries.slice();
  const epSeen = new Set();
  const rawEndpoints = [];
  const epTargets = new Map();
  for (const g of entryGroups) {
    if (!epSeen.has(g.from)) {
      epSeen.add(g.from);
      rawEndpoints.push(g.from);
    }
    if (!epTargets.has(g.from)) epTargets.set(g.from, []);
    const idx = pbcIndex.has(g.to) ? pbcIndex.get(g.to) : 99;
    epTargets.get(g.from).push(idx);
  }
  for (const ep of listOf(options.endpoints)) {
    if (ep && !epSeen.has(ep)) {
      epSeen.add(ep);
      rawEndpoints.push(String(ep));
    }
  }
  const endpointScore = (name) => {
    const list = epTargets.get(name) || [];
    if (!list.length) return 99;
    return list.reduce((a, b) => a + b, 0) / list.length;
  };
  const endpoints = rawEndpoints.sort((a, b) => {
    const d = endpointScore(a) - endpointScore(b);
    if (Math.abs(d) > 0.0001) return d;
    return a.localeCompare(b);
  });

  // 东西向外部后端集成系统（direction=east_west 且消费方非项目内 PBC）：独立排在 PBC 行左侧（西），
  // 蓝色东西向连线指向目标 PBC，不与顶部南北向端混排（#IL58CT）。
  const externalGroups = listOf(edges.externalApis);
  const extSeen = new Set();
  const extNames = [];
  for (const g of externalGroups) {
    if (g.fromName && !extSeen.has(g.fromName)) {
      extSeen.add(g.fromName);
      extNames.push(g.fromName);
    }
  }
  extNames.sort((a, b) => a.localeCompare(b));

  // 紧凑卡片尺寸（#IL5685）：多 PBC 时减少横向膨胀与空洞留白，同时保持节点不相交、边锚定边界。
  const cardW = pbcs.length >= 6 ? 184 : 204;
  const gap = 10;
  const padding = 14;
  const extW = extNames.length ? 164 : 0;
  const extH = 44;
  const extRowGap = 10;
  const extGap = extNames.length ? 46 : 0;
  const extSpanW = extW + extGap;
  const columns = Math.max(1, Math.min(5, pbcs.length || endpoints.length || 1));
  const contentW = pbcs.length
    ? pbcs.length * cardW + Math.max(0, pbcs.length - 1) * gap
    : columns * cardW + Math.max(0, columns - 1) * gap;
  const worldW = Math.max(680, padding * 2 + extSpanW + contentW);
  const pbcBandW = worldW - padding * 2 - extSpanW;
  const offsetX = padding + extSpanW + Math.max(0, (pbcBandW - contentW) / 2);
  const extColX = offsetX - extSpanW;
  const colCenter = (col) => offsetX + col * (cardW + gap) + cardW / 2;

  const perRow = Math.max(1, pbcs.length || columns);
  const rows = Math.max(1, Math.ceil(endpoints.length / perRow));
  const epW = Math.min(168, cardW - 14);
  const epH = 32;
  const epGap = 8;
  const epTop = 12;
  const endpointNodes = [];
  const endpointByName = new Map();
  endpoints.forEach((name, i) => {
    const row = Math.floor(i / perRow);
    const col = i % perRow;
    const rowCount = Math.min(perRow, endpoints.length - row * perRow);
    const rowSpan = rowCount * epW + Math.max(0, rowCount - 1) * 14;
    const rowStart = offsetX + (contentW - rowSpan) / 2;
    const cx = rowCount <= perRow && pbcs.length ? rowStart + col * (epW + 14) + epW / 2 : colCenter(col);
    const x = Math.round(cx - epW / 2);
    const y = epTop + row * (epH + epGap);
    const node = {
      id: 'endpoint:' + name, key: name, type: 'endpoint', name,
      x, y, w: epW, h: epH, cx: x + epW / 2, cy: y + epH / 2,
    };
    endpointNodes.push(node);
    endpointByName.set(name, node);
  });

  // PBC 卡片高度按域内服务/资源数量紧凑计算并统一样高，避免单服务卡片大片空白；
  // 宏观骨架态（服务=0、资源=0）需预留状态标签、2–3 行职责摘要、上下文标签与底部引导按钮空间。
  const svcStart = 50;
  const svcH = 24;
  const svcStep = 27;
  const resStartPad = 4;
  const resH = 22;
  const resStep = 23;
  let cardH = 132;
  for (const p of pbcs) {
    const svcs = listOf(p.components);
    const ress = [...listOf(p.datastores), ...listOf(p.middleware)];
    if (svcs.length === 0 && ress.length === 0) {
      const ctxCount = listOf(p.contextNames).length || (p.contextName || p.contextId ? 1 : 0);
      const macroH = ctxCount > 0 ? 182 : 162;
      cardH = Math.max(cardH, macroH);
      continue;
    }
    const h = svcStart + svcs.length * svcStep + resStartPad + ress.length * resStep + 28;
    cardH = Math.max(cardH, h);
  }
  const extStackH = extNames.length ? (extNames.length * extH + (extNames.length - 1) * extRowGap) : 0;
  cardH = Math.max(cardH, extStackH);
  const topArea = endpoints.length ? (epTop + rows * epH + (rows - 1) * epGap) : 0;
  const pbcY = endpoints.length ? (topArea + 36) : 14;
  const externalNodes = [];
  const externalByKey = new Map();
  const extStartY = Math.round(pbcY + (cardH - extStackH) / 2);
  extNames.forEach((name, i) => {
    const key = 'ext:' + name;
    const x = Math.round(extColX);
    const y = extStartY + i * (extH + extRowGap);
    const node = {
      id: 'external:' + name, key, type: 'external', name,
      x, y, w: extW, h: extH, cx: x + extW / 2, cy: y + extH / 2,
    };
    externalNodes.push(node);
    externalByKey.set(key, node);
  });
  const pbcNodes = [];
  const pbcByKey = new Map();
  pbcs.forEach((p, i) => {
    const x = Math.round(offsetX + i * (cardW + gap));
    const y = pbcY;
    const services = listOf(p.components).map((c, j) => ({
      id: 'service:' + (c.id || c.name || j),
      key: c.id || c.name || ('svc-' + j),
      type: 'service',
      name: c.name || c.id || '未登记服务',
      record: c,
      x: 10, y: svcStart + j * svcStep, w: cardW - 20, h: svcH,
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
      x: 10, y: svcStart + services.length * svcStep + resStartPad + j * resStep,
      w: cardW - 20, h: resH,
    }));
    const contextNames = listOf(p.contextNames).filter(Boolean);
    if (!contextNames.length && (p.contextName || p.contextId)) {
      contextNames.push(String(p.contextName || p.contextId));
    }
    const macroSkeleton = services.length === 0 && resources.length === 0;
    const node = {
      id: 'pbc:' + p.key, key: p.key, type: 'pbc', name: names.get(p.key) || p.key,
      index: i + 1, record: p, x, y, w: cardW, h: cardH,
      cx: x + cardW / 2, cy: y + cardH / 2,
      services, resources, contextNames, macroSkeleton,
    };
    pbcNodes.push(node);
    pbcByKey.set(p.key, node);
  });

  // 入口边：端底部 → PBC 顶部，端口按方向排序分散，弧线留在两行之间的空白区。
  const entryGroupsByTarget = entryGroups.filter((g) => endpointByName.has(g.from) && pbcByKey.has(g.to));
  const outByEp = new Map();
  const inByPbc = new Map();
  for (const g of entryGroupsByTarget) {
    addTo(outByEp, g.from, g);
    addTo(inByPbc, g.to, g);
  }
  for (const [name, list] of outByEp.entries()) {
    const node = endpointByName.get(name);
    list.sort((a, b) => (pbcByKey.get(a.to).cx - pbcByKey.get(b.to).cx) || a.to.localeCompare(b.to));
    list.forEach((g, i) => {
      const port = list.length === 1 ? node.cx : node.x + 18 + (i * (node.w - 36)) / (list.length - 1);
      g.startX = Math.round(port * 10) / 10;
      g.startY = node.y + node.h;
    });
  }
  for (const [key, list] of inByPbc.entries()) {
    const node = pbcByKey.get(key);
    list.sort((a, b) => (endpointByName.get(a.from).cx - endpointByName.get(b.from).cx) || a.from.localeCompare(b.from));
    list.forEach((g, i) => {
      const port = list.length === 1 ? node.cx : node.x + 18 + (i * (node.w - 36)) / (list.length - 1);
      g.endX = Math.round(port * 10) / 10;
      g.endY = node.y;
    });
  }

  // 东西向外部系统边：目标为最左 PBC 时直接水平连入左边框；目标为更右侧 PBC 时走下方东西向泳道避开中间卡片。
  const extDirectEdges = [];
  const extLaneEdges = [];
  for (const g of externalGroups) {
    if (!externalByKey.has(g.from) || !pbcByKey.has(g.to)) continue;
    if (pbcIndex.get(g.to) === 0) extDirectEdges.push(g);
    else extLaneEdges.push(g);
  }
  const bottomY = pbcY + cardH;
  const pbcEdges = [...edges.apis, ...edges.events, ...listOf(edges.strategic)].filter((g) => pbcByKey.has(g.from) && pbcByKey.has(g.to));
  const allLaneEdges = [...pbcEdges, ...extLaneEdges];
  for (const g of allLaneEdges) {
    const a = pbcByKey.get(g.from) || externalByKey.get(g.from);
    const b = pbcByKey.get(g.to);
    g.minX = Math.min(a.cx, b.cx);
    g.maxX = Math.max(a.cx, b.cx);
    g.startX = a.cx;
    g.startY = a.y + a.h;
    g.endX = b.cx;
    g.endY = bottomY;
  }
  // 同一节点多条出边/入边的锚点轻微错开，避免完全重叠在同一点。
  for (const node of pbcNodes) {
    const outs = pbcEdges.filter((g) => g.from === node.key).sort((a, b) => a.to.localeCompare(b.to));
    outs.forEach((g, i) => {
      const off = outs.length > 1 ? (i - (outs.length - 1) / 2) * 16 : 0;
      g.startX = Math.round((node.cx + off) * 10) / 10;
    });
    const ins = allLaneEdges.filter((g) => g.to === node.key).sort((a, b) => a.from.localeCompare(b.from));
    ins.forEach((g, i) => {
      const off = ins.length > 1 ? (i - (ins.length - 1) / 2) * 16 : 0;
      g.endX = Math.round((node.cx + off) * 10) / 10;
    });
  }
  const laneCount = assignLanes(allLaneEdges);
  const laneStep = 9;
  const firstLane = 15;
  const worldH = bottomY + firstLane + Math.max(1, laneCount) * laneStep + 14;

  const graphEdges = [];
  for (const g of entryGroupsByTarget) {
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
  // 水平直连的外部系统东西向集成边（左列 → 第 1 张 PBC 左边框）。
  if (extDirectEdges.length) {
    const targetNode = pbcByKey.get(extDirectEdges[0].to);
    extDirectEdges.sort((a, b) => externalByKey.get(a.from).cy - externalByKey.get(b.from).cy);
    const portTop = targetNode.y + 48;
    const portBottom = targetNode.y + targetNode.h - 26;
    extDirectEdges.forEach((g, i) => {
      const extNode = externalByKey.get(g.from);
      const x1 = extNode.x + extNode.w;
      const y1 = Math.round(extNode.cy * 10) / 10;
      const x2 = targetNode.x;
      const y2 = extDirectEdges.length === 1
        ? Math.max(portTop, Math.min(portBottom, y1))
        : Math.round((portTop + (i * (portBottom - portTop)) / (extDirectEdges.length - 1)) * 10) / 10;
      const midX = Math.round((x1 + x2) / 2);
      const d = `M ${x1} ${y1} C ${midX} ${y1} ${midX} ${y2} ${x2} ${y2}`;
      graphEdges.push({
        id: `ext-api:${g.from}->${g.to}`,
        kind: 'api', external: true, from: g.from, to: g.to,
        fromName: g.fromName, toName: names.get(g.to) || g.to,
        labels: g.labels, count: g.count, items: g.items,
        x1, y1, x2, y2, d,
        labelX: midX, labelY: Math.round((y1 + y2) / 2) - 6,
        label: `东西向集成 × ${g.count}`,
      });
    });
  }
  for (const g of allLaneEdges) {
    const laneY = firstLane + (g.lane || 0) * laneStep;
    const cy = Math.round(bottomY + laneY);
    const d = `M ${g.startX} ${g.startY} C ${g.startX} ${cy} ${g.endX} ${cy} ${g.endX} ${g.endY}`;
    graphEdges.push({
      id: `${g.external ? 'ext-api' : g.kind}:${g.from}->${g.to}`,
      kind: g.kind, external: !!g.external, from: g.from, to: g.to,
      fromName: g.fromName || names.get(g.from) || g.from, toName: names.get(g.to) || g.to,
      labels: g.labels, count: g.count, items: g.items,
      x1: g.startX, y1: g.startY, x2: g.endX, y2: g.endY, d,
      lane: g.lane || 0,
      labelX: Math.round((g.startX + g.endX) / 2),
      labelY: Math.round(cy),
      label: g.external
        ? `东西向集成 × ${g.count}`
        : (g.kind === 'depends_on' && g.labels.length === 1
          ? g.labels[0]
          : `${GRAPH_KIND_LABEL[g.kind] || g.kind} × ${g.count}`),
    });
  }

  return {
    width: worldW,
    height: worldH,
    endpointNodes,
    externalNodes,
    pbcNodes,
    edges: graphEdges,
    bottomY,
    pbcY,
    cardH,
  };
}

// graphEdgeAnchored 判一条边的起终点是否都落在对应节点矩形边界上（供单测与验收核对）。
export function graphEdgeAnchored(edge, layout) {
  const nodeFor = (ref) => {
    const node = layout.endpointNodes.find((n) => n.name === ref)
      || (layout.externalNodes || []).find((n) => n.key === ref || n.name === ref)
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
