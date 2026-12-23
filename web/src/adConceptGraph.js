// 整体概念模型图布局（Gitee #IL4IG5 / 原型还原）。
//
// 与原型 ad-workbench（desk.html + diagram.js）的概念模型一致：
//   - 按 PBC 限界上下文分区，默认全部展开为「3 上 2 下」布局；
//   - 四色语义取自原型图例：时标与凭证 / 角色 / 参与方、地点与物品 / 描述；
//   - 分区内关系画实线并标注「关系语义 · 基数」，跨域事件在分区之间画虚线弧，
//     并在右下/左下的跨域事件面板逐条列出（点击可看详情）；
//   - 点击域名下钻 PBC AD，点击概念/关系看详情。
// 关系文字拆不出基数时明确写「基数未登记」，不凭空补。

export const CONCEPT_COLORS = [
  { value: 'moment_interval', label: '时标与凭证', tone: 'tone0' },
  { value: 'role', label: '角色', tone: 'tone1' },
  { value: 'party_place_thing', label: '参与方、地点与物品', tone: 'tone2' },
  { value: 'description', label: '描述', tone: 'tone3' },
];

export function conceptColorLabel(color) {
  const hit = CONCEPT_COLORS.find((c) => c.value === color);
  return hit ? hit.label : '未定色';
}

export function conceptTone(color) {
  const hit = CONCEPT_COLORS.find((c) => c.value === color);
  return hit ? hit.tone : 'tone-unknown';
}

export function parseRelationKind(kind) {
  const raw = String(kind == null ? '' : kind).trim();
  if (!raw) return { name: '关系', cardinality: '基数未登记', raw: '' };
  const m = /^(.*?)\s*[·•]\s*(.+)$/.exec(raw);
  if (m) return { name: m[1].trim() || '关系', cardinality: m[2].trim(), raw };
  return { name: raw, cardinality: '基数未登记', raw };
}

export function conceptGroupsOf(concepts, relations) {
  const list = Array.isArray(concepts) ? concepts : [];
  const rels = Array.isArray(relations) ? relations : [];
  const byKey = new Map();
  const groupOfConcept = new Map();
  for (const c of list) {
    const unit = String(c.unit || '');
    const ctx = String(c.contextId || c.domainId || '');
    const key = (unit || 'system') + '#' + (ctx || 'unassigned');
    if (!byKey.has(key)) {
      byKey.set(key, {
        key,
        unit,
        unitName: c.unitName || unit || '系统',
        contextId: c.contextId || '',
        contextName: c.contextName || '',
        domainName: c.domainName || '',
        label: c.contextName || c.domainName || c.unitName || c.contextId || '未登记上下文',
        concepts: [],
        colorCounts: { moment_interval: 0, role: 0, party_place_thing: 0, description: 0, unknown: 0 },
      });
    }
    const g = byKey.get(key);
    g.concepts.push(c);
    groupOfConcept.set(c.key, key);
    if (Object.prototype.hasOwnProperty.call(g.colorCounts, c.color)) g.colorCounts[c.color]++;
    else g.colorCounts.unknown++;
  }
  for (const g of byKey.values()) {
    const inside = new Set(g.concepts.map((c) => c.key));
    g.internalRelations = rels.filter((r) => inside.has(r.fromKey) && inside.has(r.toKey));
    g.crossRelations = rels.filter((r) => (inside.has(r.fromKey) || inside.has(r.toKey)) && !(inside.has(r.fromKey) && inside.has(r.toKey)));
  }
  // 保留输入顺序（服务端已按项目 PBC 顺序投影；不再按 key 字典序打乱域顺序）。
  return { groups: [...byKey.values()], relations: rels, groupOfConcept };
}

// 计算从一个矩形中心指向另一个矩形中心时，落在矩形边界上的两个端点。
export function borderEndpoints(a, b) {
  const acx = a.x + a.w / 2;
  const acy = a.y + a.h / 2;
  const bcx = b.x + b.w / 2;
  const bcy = b.y + b.h / 2;
  const dx = bcx - acx;
  const dy = bcy - acy;
  if (Math.abs(dx) < 0.001 && Math.abs(dy) < 0.001) {
    return { sx: acx, sy: acy, tx: bcx, ty: bcy };
  }
  const txScale = Math.abs(dx) < 0.001 ? Infinity : (a.w / 2) / Math.abs(dx);
  const tyScale = Math.abs(dy) < 0.001 ? Infinity : (a.h / 2) / Math.abs(dy);
  const tScale = Math.min(txScale, tyScale);
  const sx = acx + dx * tScale;
  const sy = acy + dy * tScale;
  const bxScale = Math.abs(dx) < 0.001 ? Infinity : (b.w / 2) / Math.abs(dx);
  const byScale = Math.abs(dy) < 0.001 ? Infinity : (b.h / 2) / Math.abs(dy);
  const bScale = Math.min(bxScale, byScale);
  return { sx, sy, tx: bcx - dx * bScale, ty: bcy - dy * bScale };
}

// 线段/二次贝塞尔是否穿过矩形（用于概念关系避让中间节点）。
function segHitsRect(x1, y1, x2, y2, r, pad = 3) {
  const left = r.x - pad, right = r.x + r.w + pad, top = r.y - pad, bottom = r.y + r.h + pad;
  if (Math.max(x1, x2) < left || Math.min(x1, x2) > right || Math.max(y1, y2) < top || Math.min(y1, y2) > bottom) return false;
  const dx = x2 - x1, dy = y2 - y1;
  const ts = [0, 1];
  if (Math.abs(dx) > 0.001) { ts.push((left - x1) / dx, (right - x1) / dx); }
  if (Math.abs(dy) > 0.001) { ts.push((top - y1) / dy, (bottom - y1) / dy); }
  for (const t of ts) {
    if (t < 0 || t > 1) continue;
    const x = x1 + dx * t, y = y1 + dy * t;
    if (x >= left && x <= right && y >= top && y <= bottom) return true;
  }
  return false;
}
function segCross(a, b, c, d) {
  const cross = (p, q, r) => (q.x - p.x) * (r.y - p.y) - (q.y - p.y) * (r.x - p.x);
  const o1 = cross(a, b, c), o2 = cross(a, b, d), o3 = cross(c, d, a), o4 = cross(c, d, b);
  return o1 * o2 < -0.0001 && o3 * o4 < -0.0001;
}
function textW(text) {
  // SVG 文字 10px：中文约 10px，其余字符（空格/符号/数字）约 3.8px。
  let w = 0;
  for (const ch of String(text || '').trimEnd()) w += /[\u4e00-\u9fff]/.test(ch) ? 10 : 3.8;
  return w;
}
function labelBox(lines) {
  const w = Math.ceil(Math.max(...lines.map(textW)) + 3);
  const h = 14 + (lines.length - 1) * 12;
  return { w, h };
}
// 标签放不进行列间隙时，把「关系语义 · 基数」拆成两行，宽度减半、不压概念节点。
function wrapRelationLabel(text, maxBoxW) {
  const raw = String(text || '');
  if (textW(raw) + 3 <= maxBoxW) return [raw];
  const m = /^(.*?)\s+·\s+(.+)$/.exec(raw);
  if (m) {
    const first = m[1].trim() + ' ';
    const second = '· ' + m[2].trim();
    if (textW(first) + 3 <= maxBoxW && textW(second) + 3 <= maxBoxW) return [first, second];
  }
  return [raw];
}
function labelOverlap(box, nodes, placed) {
  for (const n of nodes) {
    if (box.x < n.x + n.w + 1 && box.x + box.w > n.x - 1 && box.y < n.y + n.h + 1 && box.y + box.h > n.y - 1) return true;
  }
  for (const b of placed) {
    if (box.x < b.x + b.w + 2 && box.x + box.w > b.x - 2 && box.y < b.y + b.h + 2 && box.y + box.h > b.y - 2) return true;
  }
  return false;
}
function labelScore(box, nodes, placed) {
  let score = 0;
  for (const n of nodes) {
    const ox = Math.max(0, Math.min(box.x + box.w, n.x + n.w + 1) - Math.max(box.x, n.x - 1));
    const oy = Math.max(0, Math.min(box.y + box.h, n.y + n.h + 1) - Math.max(box.y, n.y - 1));
    if (ox > 0 && oy > 0) score += ox * oy + 200;
  }
  for (const b of placed) {
    const ox = Math.max(0, Math.min(box.x + box.w, b.x + b.w + 2) - Math.max(box.x, b.x - 2));
    const oy = Math.max(0, Math.min(box.y + box.h, b.y + b.h + 2) - Math.max(box.y, b.y - 2));
    if (ox > 0 && oy > 0) score += ox * oy + 100;
  }
  return score;
}

const BOARD = {
  pad: 18,
  gap: 56,
  rowGap: 52,
  cols: 3,
  maxRowW: 1180,
  headerH: 38,
  groupPad: 12,
  groupPadBottom: 12,
  nodeW: 86,
  nodeH: 40,
  nodeGapX: 48,
  nodeGapY: 32,
  nodeCols: 3,
  minGroupW: 176,
};

// 根据分组内概念数量自适应列数，减少单概念/少概念卡片的横向与纵向空白（#IL58MJ）。
// 既有 5 域原型映射仍沿用 3 列，确保原型槽位完全一致。
function colsForGroup(group) {
  const concepts = Array.isArray(group && group.concepts) ? group.concepts : [];
  if (slotHintFor(group || {})) return BOARD.nodeCols;
  const n = concepts.length;
  if (n <= 1) return 1;
  if (n === 2) return 2;
  if (n === 3) return 3;
  if (n === 4) return 2;
  if (n <= 6) return 3;
  return 4;
}

// 计算分组自然宽高：宽度贴合实际列数（保底容纳标题），高度贴合实际行数，避免被全局最高卡拉出大片空白。
function groupMetrics(group) {
  const concepts = Array.isArray(group && group.concepts) ? group.concepts : [];
  const cols = colsForGroup(group);
  const slots = assignConceptSlots(group, cols);
  const usedCols = Math.max(1, ...slots.map((s) => (s % cols) + 1));
  const usedRows = Math.max(1, ...slots.map((s) => Math.floor(s / cols) + 1));
  const innerW = usedCols * BOARD.nodeW + Math.max(0, usedCols - 1) * BOARD.nodeGapX;
  const innerH = usedRows * BOARD.nodeH + Math.max(0, usedRows - 1) * BOARD.nodeGapY;
  // 标题区估算：域名 + 上下文副标 + 概念数徽标，至少保留足够宽避免被压成省略号。
  const titleText = `${group && (group.unitName || group.label) ? (group.unitName || group.label) : ''} ${group && group.contextName ? group.contextName : ''}`;
  const titleNeedW = Math.min(260, Math.ceil(textW(titleText) * 1.15) + 74);
  const w = Math.max(BOARD.minGroupW, titleNeedW, BOARD.groupPad * 2 + innerW);
  const h = BOARD.headerH + BOARD.groupPad + innerH + BOARD.groupPadBottom;
  return { cols, slots, usedCols, usedRows, innerW, innerH, w, h };
}

// 把折线点集转为带圆角的 SVG 路径，并合并共线冗余点，让跨上下文走廊连线平滑且易追视。
function roundedPolylinePath(rawPts, radius = 10) {
  const dedup = [];
  for (const pt of rawPts) {
    if (!dedup.length || Math.hypot(pt.x - dedup[dedup.length - 1].x, pt.y - dedup[dedup.length - 1].y) > 0.8) {
      dedup.push(pt);
    }
  }
  const pts = [];
  for (let i = 0; i < dedup.length; i++) {
    if (i > 0 && i < dedup.length - 1) {
      const prev = pts[pts.length - 1];
      const cur = dedup[i];
      const next = dedup[i + 1];
      const sameX = Math.abs(prev.x - cur.x) < 0.8 && Math.abs(cur.x - next.x) < 0.8;
      const sameY = Math.abs(prev.y - cur.y) < 0.8 && Math.abs(cur.y - next.y) < 0.8;
      if (sameX || sameY) continue;
    }
    pts.push(dedup[i]);
  }
  if (!pts.length) return '';
  if (pts.length === 1) return `M ${pts[0].x.toFixed(1)} ${pts[0].y.toFixed(1)}`;
  const parts = [`M ${pts[0].x.toFixed(1)} ${pts[0].y.toFixed(1)}`];
  for (let i = 1; i < pts.length - 1; i++) {
    const p0 = pts[i - 1], p1 = pts[i], p2 = pts[i + 1];
    const d1 = Math.hypot(p1.x - p0.x, p1.y - p0.y);
    const d2 = Math.hypot(p2.x - p1.x, p2.y - p1.y);
    const r = Math.min(radius, d1 / 2, d2 / 2);
    if (r < 1) {
      parts.push(`L ${p1.x.toFixed(1)} ${p1.y.toFixed(1)}`);
      continue;
    }
    const bx = p1.x - ((p1.x - p0.x) / d1) * r;
    const by = p1.y - ((p1.y - p0.y) / d1) * r;
    const ax = p1.x + ((p2.x - p1.x) / d2) * r;
    const ay = p1.y + ((p2.y - p1.y) / d2) * r;
    parts.push(`L ${bx.toFixed(1)} ${by.toFixed(1)} Q ${p1.x.toFixed(1)} ${p1.y.toFixed(1)} ${ax.toFixed(1)} ${ay.toFixed(1)}`);
  }
  const last = pts[pts.length - 1];
  parts.push(`L ${last.x.toFixed(1)} ${last.y.toFixed(1)}`);
  return parts.join(' ');
}

// 原型五域的槽位顺序（行优先 3 列）：把核心概念按原型位置排好（例如线索正下方是归因触点、
// 履约单正下方是随访任务），降低关系线交叉；新增角色等概念再用贪心放到离关联对象最近的空槽。
const PROTOTYPE_SLOT_HINTS = [
  { keys: ['ads', '投放域'], slots: [0, 1, 2, 5, 4] },
  { keys: ['trade', '交易域'], slots: [0, 1, 4, 2, 5] },
  { keys: ['fulfill', '履约域'], slots: [0, 1, 2, 5, 3] },
  { keys: ['member', '会员域'], slots: [0, 1, 2, 5, 4, 3] },
  { keys: ['org', '供应链域'], slots: [0, 1, 2, 3, 4, 5] },
];
function slotHintFor(group) {
  const unit = String(group.unit || '').toLowerCase();
  const unitName = String(group.unitName || '');
  const tail = unit.split(/[-_/.]/).filter(Boolean).pop() || unit;
  const hit = PROTOTYPE_SLOT_HINTS.find((h) => h.keys.some((k) => k === tail || k === unitName || k === unit));
  return hit ? hit.slots : null;
}
function assignConceptSlots(group, colsOverride = 0) {
  const concepts = Array.isArray(group && group.concepts) ? group.concepts : [];
  const cols = colsOverride || colsForGroup(group);
  const hint = slotHintFor(group || {});
  const slots = new Array(concepts.length).fill(-1);
  if (!hint) {
    concepts.forEach((_, i) => { slots[i] = i; });
    return slots;
  }
  const used = new Set();
  for (let i = 0; i < Math.min(hint.length, concepts.length); i++) {
    slots[i] = hint[i];
    used.add(hint[i]);
  }
  const totalSlots = Math.max(Math.ceil(concepts.length / cols) * cols, ...hint) + 1;
  const rels = Array.isArray(group.internalRelations) ? group.internalRelations : [];
  for (let i = hint.length; i < concepts.length; i++) {
    const key = concepts[i].key;
    const connected = [];
    for (const r of rels) {
      if (r.fromKey === key) {
        const j = concepts.findIndex((c) => c.key === r.toKey);
        if (j >= 0 && slots[j] >= 0) connected.push(j);
      }
      if (r.toKey === key) {
        const j = concepts.findIndex((c) => c.key === r.fromKey);
        if (j >= 0 && slots[j] >= 0) connected.push(j);
      }
    }
    let pick = -1;
    let best = Infinity;
    for (let s = 0; s < totalSlots; s++) {
      if (used.has(s)) continue;
      const sr = Math.floor(s / cols), sc = s % cols;
      let score = s;
      if (connected.length) {
        score = Math.min(...connected.map((j) => {
          const js = slots[j], jr = Math.floor(js / cols), jc = js % cols;
          const dx = Math.abs(sc - jc), dy = Math.abs(sr - jr);
          return dx * dx + dy * dy + (dx === 0 ? 0 : 0.1);
        }));
      }
      if (score < best) { best = score; pick = s; }
    }
    if (pick < 0) {
      pick = 0;
      while (used.has(pick)) pick++;
    }
    slots[i] = pick;
    used.add(pick);
  }
  return slots;
}

// layoutConceptGroup 给一个分区内的概念节点与内部关系算出相对坐标（单测与局部复用）。
export function layoutConceptGroup(group) {
  const concepts = Array.isArray(group && group.concepts) ? group.concepts : [];
  const cols = colsForGroup(group);
  const slots = assignConceptSlots(group, cols);
  const nodes = concepts.map((c, i) => {
    const slot = slots[i] ?? i;
    const row = Math.floor(slot / cols);
    const col = slot % cols;
    const x = col * (BOARD.nodeW + BOARD.nodeGapX);
    const y = row * (BOARD.nodeH + BOARD.nodeGapY);
    return {
      key: c.key, concept: c,
      row, col,
      x, y, w: BOARD.nodeW, h: BOARD.nodeH,
      cx: x + BOARD.nodeW / 2, cy: y + BOARD.nodeH / 2,
    };
  });
  const nodeByKey = new Map(nodes.map((n) => [n.key, n]));
  const rows = Math.max(1, ...nodes.map((n) => n.row + 1));
  const usedCols = Math.max(1, ...nodes.map((n) => n.col + 1));
  const width = usedCols * BOARD.nodeW + Math.max(0, usedCols - 1) * BOARD.nodeGapX;
  const height = rows * BOARD.nodeH + Math.max(0, rows - 1) * BOARD.nodeGapY;
  const edges = (group && group.internalRelations ? group.internalRelations : [])
    .map((r, i) => {
      const a = nodeByKey.get(r.fromKey);
      const b = nodeByKey.get(r.toKey);
      if (!a || !b) return null;
      const meta = parseRelationKind(r.kind);
      const p = borderEndpoints(a, b);
      const mx = (p.sx + p.tx) / 2;
      const my = (p.sy + p.ty) / 2;
      return {
        id: r.id || `${r.fromKey}->${r.toKey}-${i}`,
        relation: r, ...meta,
        x1: p.sx, y1: p.sy, x2: p.tx, y2: p.ty,
        labelX: Math.round(mx), labelY: Math.round(my) + 3,
        d: `M ${p.sx.toFixed(1)} ${p.sy.toFixed(1)} L ${p.tx.toFixed(1)} ${p.ty.toFixed(1)}`,
      };
    })
    .filter(Boolean);
  return { width, height, nodes, edges };
}

// 原型的概念模型域位置：仅在 ≤5 域且含跨域事件时使用「3 上 2 下」并把左下 [0,1] 留给跨域事件面板；
// 超过 5 个上下文或无跨域事件时改按行宽紧凑流式排布，彻底消除 [0,1] 空洞与超宽裁切（#IL58MJ）。
const PROTOTYPE_PLACES = [[0, 0], [1, 0], [2, 0], [2, 1], [1, 1]];
function placeGroups(list, metricsList, reserveFlowSlot) {
  if (reserveFlowSlot && list.length <= PROTOTYPE_PLACES.length) {
    return list.map((_, i) => ({ col: PROTOTYPE_PLACES[i][0], row: PROTOTYPE_PLACES[i][1] }));
  }
  const out = [];
  let row = 0;
  let col = 0;
  let rowW = 0;
  for (let i = 0; i < list.length; i++) {
    const w = metricsList[i].w;
    const nextW = col === 0 ? w : (rowW + BOARD.gap + w);
    if (col > 0 && (nextW > BOARD.maxRowW || col >= 4)) {
      row++;
      col = 0;
      rowW = 0;
    }
    out.push({ col, row });
    rowW = col === 0 ? w : (rowW + BOARD.gap + w);
    col++;
  }
  return out;
}

// layoutConceptBoard 输出整张概念模型图：自适应紧凑分组卡片、绝对节点坐标、
// 组内关系边、概念级跨上下文走廊路由边与胶囊标签、跨域事件弧与面板位置。
export function layoutConceptBoard(concepts, relations, options = {}) {
  const flows = Array.isArray(options.flows) ? options.flows : [];
  const pbcs = Array.isArray(options.pbcs) ? options.pbcs : [];
  const { groups } = conceptGroupsOf(concepts, relations);
  // 按项目 PBC 顺序排列（没有 PBC 记录的组排在最后，保持输入顺序）。
  const order = new Map();
  pbcs.forEach((p, i) => {
    if (p && p.unit && !order.has('u:' + p.unit)) order.set('u:' + p.unit, i);
  });
  const sorted = groups.slice().sort((a, b) => {
    const oa = order.has('u:' + a.unit) ? order.get('u:' + a.unit) : 9999;
    const ob = order.has('u:' + b.unit) ? order.get('u:' + b.unit) : 9999;
    if (oa !== ob) return oa - ob;
    return 0;
  });

  const flowByKey = new Map();
  for (const f of flows) {
    const key = `${f.producerKey || ''}\u0000${f.consumerKey || ''}\u0000${f.topic || ''}`;
    if (!flowByKey.has(key)) flowByKey.set(key, f);
  }
  const flowList = [...flowByKey.values()].filter((f) => f && f.producerKey && f.consumerKey);
  const reserveFlowSlot = flows.length > 0 && sorted.length <= PROTOTYPE_PLACES.length;
  const metricsList = sorted.map((g) => groupMetrics(g));
  const slots = placeGroups(sorted, metricsList, reserveFlowSlot);

  // 计算每行高度与各卡片真实坐标：每张卡片保留自身紧致高度，每行行高由该行最高卡片决定，
  // 彻底避免被全局最大卡片拉出大片空白（#IL58MJ）。
  const rowsUsed = slots.reduce((m, s) => Math.max(m, s.row + 1), 0);
  const rowHeights = new Array(Math.max(1, rowsUsed)).fill(0);
  const rowColX = new Map();
  if (reserveFlowSlot) {
    // 5 域原型模式下按列对齐（[0,1] 给跨域事件面板）。
    const colWidths = [0, 0, 0];
    sorted.forEach((_, i) => {
      const { col, row } = slots[i];
      colWidths[col] = Math.max(colWidths[col], metricsList[i].w);
      rowHeights[row] = Math.max(rowHeights[row], metricsList[i].h);
    });
    // [0,1] 放 flowPanel，保底列宽 320。
    colWidths[0] = Math.max(colWidths[0], 320);
    let cx = BOARD.pad;
    for (let c = 0; c < 3; c++) {
      rowColX.set('proto:' + c, cx);
      cx += colWidths[c] + BOARD.gap;
    }
    rowColX.set('protoCol0W', colWidths[0]);
  } else {
    const rowItems = Array.from({ length: Math.max(1, rowsUsed) }, () => []);
    sorted.forEach((_, i) => {
      const { row } = slots[i];
      rowItems[row].push(i);
      rowHeights[row] = Math.max(rowHeights[row], metricsList[i].h);
    });
    for (let r = 0; r < rowItems.length; r++) {
      let cx = BOARD.pad;
      for (const idx of rowItems[r]) {
        rowColX.set('idx:' + idx, cx);
        cx += metricsList[idx].w + BOARD.gap;
      }
    }
  }

  const rowTops = [];
  const rowBottoms = [];
  let curY = BOARD.pad;
  for (let r = 0; r < Math.max(1, rowsUsed); r++) {
    rowTops.push(curY);
    const rh = rowHeights[r] || 110;
    rowBottoms.push(curY + rh);
    curY += rh + BOARD.rowGap;
  }

  const placedGroups = sorted.map((g, i) => {
    const { col, row } = slots[i];
    const m = metricsList[i];
    const x = reserveFlowSlot ? rowColX.get('proto:' + col) : rowColX.get('idx:' + i);
    const y = rowTops[row];
    return {
      ...g,
      x, y,
      w: m.w,
      h: m.h,
      cx: x + m.w / 2,
      cy: y + m.h / 2,
      col, row,
      nodeCols: m.cols,
      innerOffsetX: Math.round((m.w - m.innerW) / 2),
    };
  });
  const width = Math.max(
    520,
    ...placedGroups.map((g) => g.x + g.w + BOARD.pad),
  );

  // 节点（绝对坐标，内容区在分组卡片内水平居中）。
  const nodes = [];
  const edges = [];
  const nodeByKey = new Map();
  for (const g of placedGroups) {
    const local = layoutConceptGroup(g);
    const padLeft = Math.max(BOARD.groupPad, g.innerOffsetX || BOARD.groupPad);
    for (const n of local.nodes) {
      const abs = {
        ...n,
        groupKey: g.key,
        x: g.x + padLeft + n.x,
        y: g.y + BOARD.headerH + BOARD.groupPad + n.y,
      };
      abs.cx = abs.x + abs.w / 2;
      abs.cy = abs.y + abs.h / 2;
      nodes.push(abs);
      nodeByKey.set(abs.key, abs);
    }
  }
  // 组内关系：直线优先；穿过其他节点时沿行/列间隙或分组内边缘通道正交绕线，
  // 标签贴着各自连线放置（长标签折两行），不压节点、不压其他标签。
  for (const g of placedGroups) {
    const groupNodes = nodes.filter((n) => n.groupKey === g.key);
    const placedLabels = [];
    const rowsInGroup = Math.max(1, ...groupNodes.map((n) => n.row + 1));
    const colsInGroup = Math.max(1, ...groupNodes.map((n) => n.col + 1));
    const rowTop = (r) => g.y + BOARD.headerH + BOARD.groupPad + r * (BOARD.nodeH + BOARD.nodeGapY);
    const channelAbove = (r) => (r <= 0
      ? g.y + BOARD.headerH + BOARD.groupPad / 2
      : rowTop(r) - BOARD.nodeGapY / 2);
    const channelBelow = (r) => (r >= rowsInGroup - 1
      ? (rowTop(r) + BOARD.nodeH + g.y + g.h) / 2
      : rowTop(r) + BOARD.nodeH + BOARD.nodeGapY / 2);
    const padLeft = Math.max(BOARD.groupPad, g.innerOffsetX || BOARD.groupPad);
    const colGapRight = (c) => g.x + padLeft + (c + 1) * BOARD.nodeW + c * BOARD.nodeGapX + BOARD.nodeGapX / 2;

    const entries = [];
    for (const r of g.internalRelations || []) {
      const a = nodeByKey.get(r.fromKey);
      const b = nodeByKey.get(r.toKey);
      if (!a || !b) continue;
      const meta = parseRelationKind(r.kind);
      const labelText = meta.cardinality && meta.cardinality !== '基数未登记'
        ? `${meta.name} · ${meta.cardinality}` : meta.name;
      const p = borderEndpoints(a, b);
      const p0 = { x: p.sx, y: p.sy };
      const p1 = { x: p.tx, y: p.ty };
      const blockers = groupNodes.filter((n) => n.key !== a.key && n.key !== b.key);
      const straightBlocked = blockers.some((n) => segHitsRect(p0.x, p0.y, p1.x, p1.y, n));
      entries.push({ r, meta, labelText, a, b, p0, p1, straightBlocked });
    }
    // 直连边先入账，绕线选通道时避开已画出的直连线段。
    const drawnSegs = [];
    for (const e of entries) {
      if (!e.straightBlocked) drawnSegs.push({ a: e.p0, b: e.p1 });
    }

    for (const entry of entries) {
      const { r, meta, labelText, a, b, p0, p1, straightBlocked } = entry;
      let points = [p0, p1];
      if (straightBlocked) {
        const candidatePaths = [];
        const pushPath = (pts, pref = 0) => {
          const clean = pts.filter((pt, i) => i === 0 || Math.abs(pt.x - pts[i - 1].x) > 0.5 || Math.abs(pt.y - pts[i - 1].y) > 0.5);
          let score = pref;
          for (let i = 0; i + 1 < clean.length; i++) {
            for (const seg of drawnSegs) {
              if (segCross(clean[i], clean[i + 1], seg.a, seg.b)) score += 10;
            }
          }
          candidatePaths.push({ pts: clean, score });
        };
        if (a.col === b.col && a.row !== b.row && colsInGroup >= 2) {
          // 同列被中间节点挡住：从节点侧边绕到列间隙或分组边缘的竖直通道，不占用直连边的进出口。
          const sides = [];
          if (a.col === 0) {
            sides.push({ side: 'outer-left', x: g.x + BOARD.groupPad / 2, startX: a.x, endX: b.x });
          }
          if (a.col === colsInGroup - 1) {
            sides.push({ side: 'outer-right', x: g.x + g.w - BOARD.groupPad / 2, startX: a.x + a.w, endX: b.x + b.w });
          }
          if (a.col > 0) sides.push({ side: 'inner-left', x: colGapRight(a.col - 1), startX: a.x, endX: b.x });
          if (a.col < colsInGroup - 1) sides.push({ side: 'inner-right', x: colGapRight(a.col), startX: a.x + a.w, endX: b.x + b.w });
          for (const side of sides) {
            const pref = side.side.startsWith('outer') ? 0 : 2;
            pushPath([
              { x: side.startX, y: a.cy },
              { x: side.x, y: a.cy },
              { x: side.x, y: b.cy },
              { x: side.endX, y: b.cy },
            ], pref);
          }
        } else {
          // 其他遮挡：沿行/列间隙走正交折线，进出端口避开节点边框中心。
          const goDown = a.row === b.row ? a.row < rowsInGroup - 1 : b.row > a.row;
          const yA = goDown ? channelBelow(a.row) : channelAbove(a.row);
          const yB = a.row === b.row ? yA : (goDown ? channelAbove(b.row) : channelBelow(b.row));
          const ax = a.cx;
          const bx = b.cx;
          const startPt = { x: ax, y: goDown ? a.y + a.h : a.y };
          const entryPt = { x: bx, y: a.row === b.row ? (goDown ? b.y + b.h : b.y) : (goDown ? b.y : b.y + b.h) };
          if (Math.abs(yA - yB) < 0.5) {
            pushPath([startPt, { x: ax, y: yA }, { x: bx, y: yA }, entryPt]);
          } else {
            let sideX;
            if (colsInGroup >= 2) {
              const gapIndex = a.col === b.col
                ? (a.col < colsInGroup - 1 ? a.col : a.col - 1)
                : (b.col > a.col ? b.col - 1 : b.col);
              sideX = colGapRight(Math.max(0, Math.min(colsInGroup - 2, gapIndex)));
            } else {
              sideX = g.x + g.w - BOARD.groupPad / 2;
            }
            pushPath([
              startPt,
              { x: ax, y: yA },
              { x: sideX, y: yA },
              { x: sideX, y: yB },
              { x: bx, y: yB },
              entryPt,
            ]);
          }
        }
        candidatePaths.sort((x, y) => x.score - y.score);
        points = candidatePaths[0].pts;
        for (let i = 0; i + 1 < points.length; i++) drawnSegs.push({ a: points[i], b: points[i + 1] });
      }
      const d = points.map((pt, i) => `${i ? 'L' : 'M'} ${pt.x.toFixed(1)} ${pt.y.toFixed(1)}`).join(' ');

      // 标签候选：先贴着直线/折线找位置（行列间隙足够放下单行/两行标签），
      // 找不到再沿通道横向错开，始终留在本分组卡片内且不压节点、不压其他标签。
      const labelLines = wrapRelationLabel(labelText, BOARD.nodeGapX - 4);
      const { w: wLabel, h: hLabel } = labelBox(labelLines);
      const segs = [];
      for (let si = 0; si + 1 < points.length; si++) {
        const aPt = points[si], bPt = points[si + 1];
        const sdx = bPt.x - aPt.x, sdy = bPt.y - aPt.y;
        const slen = Math.hypot(sdx, sdy);
        if (slen >= 2) segs.push({ aPt, bPt, sdx, sdy, slen });
      }
      segs.sort((x, y) => y.slen - x.slen);
      const primary = [];
      const fallback = [];
      for (const { aPt, sdx, sdy, slen } of segs) {
        const snx = -sdy / slen, sny = sdx / slen;
        const ts = [0.5, 0.35, 0.65, 0.22, 0.78];
        const shifts = [0, 6, -6, 12, -12, 18, -18, 24, -24, 30, -30];
        for (const t of ts) {
          const base = { x: aPt.x + sdx * t, y: aPt.y + sdy * t };
          for (const sh of shifts) primary.push({ x: base.x + snx * sh, y: base.y + sny * sh });
        }
        for (const t of ts) {
          const base = { x: aPt.x + sdx * t, y: aPt.y + sdy * t };
          for (const sh of [0, 12, -12, 24, -24, 36, -36]) {
            const px = base.x + snx * sh, py = base.y + sny * sh;
            for (const xs of [0, 18, -18, 36, -36, 54, -54, 72, -72]) fallback.push({ x: px + xs, y: py });
          }
        }
      }
      const minX = g.x + 2, maxX = g.x + g.w - 2;
      const minY = g.y + BOARD.headerH + 2, maxY = g.y + g.h - 2;
      const boxAt = (cpt) => ({ x: cpt.x - wLabel / 2, y: cpt.y - hLabel / 2, w: wLabel, h: hLabel });
      const inside = (box) => box.x >= minX && box.x + box.w <= maxX && box.y >= minY && box.y + box.h <= maxY;
      const pickFree = (list) => {
        for (const cpt of list) {
          const box = boxAt(cpt);
          if (!inside(box) || labelOverlap(box, groupNodes, placedLabels)) continue;
          return cpt;
        }
        return null;
      };
      let labelPos = pickFree(primary) || pickFree(fallback);
      if (!labelPos) {
        let bestScore = Infinity;
        for (const cpt of [...primary, ...fallback]) {
          const box = boxAt(cpt);
          if (!inside(box)) continue;
          const sc = labelScore(box, groupNodes, placedLabels);
          if (sc < bestScore) { bestScore = sc; labelPos = cpt; }
        }
      }
      if (!labelPos) {
        const mid = points.length > 2
          ? { x: (points[1].x + points[2].x) / 2, y: (points[1].y + points[2].y) / 2 }
          : { x: (p0.x + p1.x) / 2, y: (p0.y + p1.y) / 2 };
        labelPos = mid;
      }
      placedLabels.push({ x: labelPos.x - wLabel / 2, y: labelPos.y - hLabel / 2, w: wLabel, h: hLabel });
      edges.push({
        id: r.id || `${r.fromKey}->${r.toKey}-${edges.length}`,
        relation: r, ...meta,
        x1: p0.x, y1: p0.y, x2: p1.x, y2: p1.y,
        d, labelText, labelLines,
        labelX: Math.round(labelPos.x),
        labelY: Math.round(labelPos.y) + 3 - (labelLines.length - 1) * 6,
        groupKey: g.key,
      });
    }
  }

  // 跨上下文概念关系（#IL58MJ）：直接连接真实起点概念节点与终点概念节点，
  // 沿卡片间宽走廊（列间隙 / 行间走廊）平滑正交绕行，严禁在窄缝挤成折钩或斜穿无关卡片，
  // 并为每条关系在开阔走廊处放置防碰撞的胶囊标签徽章。
  const groupByKey = new Map(placedGroups.map((g) => [g.key, g]));
  const rowCorridorY = (afterRow) => {
    if (afterRow < 0) return Math.max(8, BOARD.pad / 2);
    if (afterRow >= rowBottoms.length - 1) return rowBottoms[rowBottoms.length - 1] + BOARD.rowGap / 2;
    return (rowBottoms[afterRow] + rowTops[afterRow + 1]) / 2;
  };
  const nodesOfGroup = new Map();
  for (const g of placedGroups) nodesOfGroup.set(g.key, []);
  for (const n of nodes) {
    if (nodesOfGroup.has(n.groupKey)) nodesOfGroup.get(n.groupKey).push(n);
  }
  const corridorLaneCount = new Map();
  const allocLane = (key, step = 12) => {
    const idx = corridorLaneCount.get(key) || 0;
    corridorLaneCount.set(key, idx + 1);
    if (idx === 0) return 0;
    const ring = Math.ceil(idx / 2);
    return (idx % 2 === 1 ? 1 : -1) * ring * step;
  };
  const groupHorizontalBlocked = (gKey, node, xTarget, y) => {
    const list = nodesOfGroup.get(gKey) || [];
    const x1 = Math.min(node.cx, xTarget);
    const x2 = Math.max(node.cx, xTarget);
    return list.some((other) => other.key !== node.key && segHitsRect(x1, y, x2, y, other, 2));
  };
  const groupVerticalBlocked = (gKey, node, yTarget) => {
    const list = nodesOfGroup.get(gKey) || [];
    const y1 = Math.min(node.cy, yTarget);
    const y2 = Math.max(node.cy, yTarget);
    return list.some((other) => other.key !== node.key && segHitsRect(node.cx, y1, node.cx, y2, other, 2));
  };
  const sideExitY = (g, node) => {
    const below = node.y + node.h + Math.min(14, BOARD.nodeGapY / 2);
    if (below <= g.y + g.h - 4) return below;
    return Math.max(g.y + BOARD.headerH + 6, node.y - Math.min(14, BOARD.nodeGapY / 2));
  };
  const verticalBypassX = (g, node, preferRight) => {
    const padLeft = Math.max(BOARD.groupPad, g.innerOffsetX || BOARD.groupPad);
    if (preferRight) {
      const rightGap = node.x + node.w + BOARD.nodeGapX / 2;
      if (rightGap < g.x + g.w - 4) return rightGap;
      return g.x + g.w - 6;
    }
    const leftGap = node.x - BOARD.nodeGapX / 2;
    if (leftGap > g.x + padLeft / 2) return leftGap;
    return g.x + 6;
  };

  const crossEdges = [];
  const placedCrossLabels = [];
  let maxCrossCorridorY = rowBottoms.length ? rowBottoms[rowBottoms.length - 1] : 0;
  let maxCrossCorridorX = width;

  for (const r of Array.isArray(relations) ? relations : []) {
    const na = nodeByKey.get(r.fromKey);
    const nb = nodeByKey.get(r.toKey);
    const ga = na ? groupByKey.get(na.groupKey) : null;
    const gb = nb ? groupByKey.get(nb.groupKey) : null;
    if (!na || !nb || !ga || !gb || ga.key === gb.key) continue;

    const meta = parseRelationKind(r.kind);
    const labelText = meta.cardinality && meta.cardinality !== '基数未登记'
      ? `${meta.name} · ${meta.cardinality}` : meta.name;
    const pillW = Math.max(54, Math.ceil(textW(labelText) * 1.12) + 18);
    const pillH = 20;
    let pts = [];
    let labelAnchor = null;

    if (ga.row === gb.row && Math.abs(ga.col - gb.col) === 1) {
      const goRight = gb.x > ga.x;
      const gapXBase = goRight ? (ga.x + ga.w + gb.x) / 2 : (gb.x + gb.w + ga.x) / 2;
      const gapKey = `col:${ga.row}:${Math.min(ga.col, gb.col)}`;
      const gapX = gapXBase + allocLane(gapKey, 10);
      const aEdgeX = goRight ? na.x + na.w : na.x;
      const bEdgeX = goRight ? nb.x : nb.x + nb.w;
      const aBlocked = groupHorizontalBlocked(ga.key, na, goRight ? ga.x + ga.w : ga.x, na.cy);
      const bBlocked = groupHorizontalBlocked(gb.key, nb, goRight ? gb.x : gb.x + gb.w, nb.cy);

      const exitPts = aBlocked
        ? (() => {
            const ey = sideExitY(ga, na);
            const goDown = ey > na.cy;
            return [{ x: na.cx, y: goDown ? na.y + na.h : na.y }, { x: na.cx, y: ey }, { x: gapX, y: ey }];
          })()
        : [{ x: aEdgeX, y: na.cy }, { x: gapX, y: na.cy }];
      const enterPts = bBlocked
        ? (() => {
            const ey = sideExitY(gb, nb);
            const fromBelow = ey > nb.cy;
            return [{ x: gapX, y: ey }, { x: nb.cx, y: ey }, { x: nb.cx, y: fromBelow ? nb.y + nb.h : nb.y }];
          })()
        : [{ x: gapX, y: nb.cy }, { x: bEdgeX, y: nb.cy }];
      pts = [...exitPts, ...enterPts];
      const yA = exitPts[exitPts.length - 1].y;
      const yB = enterPts[0].y;
      labelAnchor = { x: gapXBase, y: (yA + yB) / 2 };
    } else if (ga.row === gb.row) {
      const laneKey = `row:${ga.row}`;
      const chY = rowCorridorY(ga.row) + allocLane(laneKey, 13);
      maxCrossCorridorY = Math.max(maxCrossCorridorY, chY + 14);
      const aVertBlocked = groupVerticalBlocked(ga.key, na, ga.y + ga.h);
      const bVertBlocked = groupVerticalBlocked(gb.key, nb, gb.y + gb.h);
      const aOutX = aVertBlocked ? verticalBypassX(ga, na, gb.x > ga.x) : na.cx;
      const bInX = bVertBlocked ? verticalBypassX(gb, nb, ga.x > gb.x) : nb.cx;
      if (aVertBlocked) pts.push({ x: gb.x > ga.x ? na.x + na.w : na.x, y: na.cy }, { x: aOutX, y: na.cy }, { x: aOutX, y: chY });
      else pts.push({ x: na.cx, y: na.y + na.h }, { x: na.cx, y: chY });
      pts.push({ x: bInX, y: chY });
      if (bVertBlocked) pts.push({ x: bInX, y: nb.cy }, { x: ga.x > gb.x ? nb.x + nb.w : nb.x, y: nb.cy });
      else pts.push({ x: nb.cx, y: nb.y + nb.h });
      labelAnchor = { x: (aOutX + bInX) / 2, y: chY };
    } else {
      const down = gb.row > ga.row;
      const rowDiff = Math.abs(gb.row - ga.row);
      const firstCorridorRow = down ? ga.row : ga.row - 1;
      const chY1 = rowCorridorY(firstCorridorRow) + allocLane(`row:${firstCorridorRow}`, 13);
      maxCrossCorridorY = Math.max(maxCrossCorridorY, chY1 + 14);

      const aExitY = down ? na.y + na.h : na.y;
      const aVertBlocked = groupVerticalBlocked(ga.key, na, down ? ga.y + ga.h : ga.y + BOARD.headerH);
      const aOutX = aVertBlocked ? verticalBypassX(ga, na, gb.cx >= ga.cx) : na.cx;
      const startPts = aVertBlocked
        ? [{ x: gb.cx >= ga.cx ? na.x + na.w : na.x, y: na.cy }, { x: aOutX, y: na.cy }, { x: aOutX, y: chY1 }]
        : [{ x: na.cx, y: aExitY }, { x: na.cx, y: chY1 }];

      const bEnterY = down ? nb.y : nb.y + nb.h;
      const bVertBlocked = groupVerticalBlocked(gb.key, nb, down ? gb.y + BOARD.headerH : gb.y + gb.h);
      const bInX = bVertBlocked ? verticalBypassX(gb, nb, ga.cx >= gb.cx) : nb.cx;

      if (rowDiff === 1) {
        const endPts = bVertBlocked
          ? [{ x: bInX, y: chY1 }, { x: bInX, y: nb.cy }, { x: ga.cx >= gb.cx ? nb.x + nb.w : nb.x, y: nb.cy }]
          : [{ x: nb.cx, y: chY1 }, { x: nb.cx, y: bEnterY }];
        pts = [...startPts, ...endPts];
        labelAnchor = { x: (aOutX + bInX) / 2, y: chY1 };
      } else {
        const lastCorridorRow = down ? gb.row - 1 : gb.row;
        const chY2 = rowCorridorY(lastCorridorRow) + allocLane(`row:${lastCorridorRow}`, 13);
        const outerX = width - BOARD.pad / 2 + 12 + Math.abs(allocLane('outer-right', 14));
        maxCrossCorridorX = Math.max(maxCrossCorridorX, outerX + 24);
        maxCrossCorridorY = Math.max(maxCrossCorridorY, chY2 + 14);
        const endPts = bVertBlocked
          ? [{ x: outerX, y: chY1 }, { x: outerX, y: chY2 }, { x: bInX, y: chY2 }, { x: bInX, y: nb.cy }, { x: ga.cx >= gb.cx ? nb.x + nb.w : nb.x, y: nb.cy }]
          : [{ x: outerX, y: chY1 }, { x: outerX, y: chY2 }, { x: nb.cx, y: chY2 }, { x: nb.cx, y: bEnterY }];
        pts = [...startPts, ...endPts];
        labelAnchor = { x: (aOutX + outerX) / 2, y: chY1 };
      }
    }

    let lx = Math.round(labelAnchor.x);
    let ly = Math.round(labelAnchor.y);
    const pillBox = (cx, cy) => ({ x: cx - pillW / 2, y: cy - pillH / 2, w: pillW, h: pillH });
    const pillBlocked = (box) => labelOverlap(box, nodes, placedCrossLabels);
    if (pillBlocked(pillBox(lx, ly))) {
      const tries = [[0, -22], [0, 22], [-34, 0], [34, 0], [0, -40], [0, 40], [-60, 0], [60, 0]];
      for (const [dx, dy] of tries) {
        if (!pillBlocked(pillBox(lx + dx, ly + dy))) {
          lx += dx;
          ly += dy;
          break;
        }
      }
    }
    placedCrossLabels.push(pillBox(lx, ly));

    const first = pts[0];
    const last = pts[pts.length - 1];
    crossEdges.push({
      id: 'x:' + (r.id || `${r.fromKey}->${r.toKey}`),
      relation: r,
      ...meta,
      fromConceptKey: na.key,
      toConceptKey: nb.key,
      fromGroupKey: ga.key,
      toGroupKey: gb.key,
      x1: first.x, y1: first.y,
      x2: last.x, y2: last.y,
      points: pts,
      d: roundedPolylinePath(pts, 10),
      labelText,
      labelX: lx,
      labelY: ly,
      labelW: pillW,
      labelH: pillH,
    });
  }

  // PBC 概览投影 key → 概念域分组 key（用 unit + contextId 对应）。
  const pbcGroupKey = new Map();
  const groupPbc = new Map();
  for (const p of pbcs) {
    if (!p) continue;
    const hit = placedGroups.find((g) => g.unit === (p.unit || '') && (!p.contextId || !g.contextId || p.contextId === g.contextId))
      || placedGroups.find((g) => g.unit === (p.unit || ''));
    if (hit) {
      pbcGroupKey.set(p.key || `${p.unit}#${p.id || ''}`, hit.key);
      if (!groupPbc.has(hit.key)) groupPbc.set(hit.key, p);
    }
  }

  // 跨域事件按「生产域 → 消费域」归并成一条虚线弧；事件面板逐条列出真实 topic。
  const arcMap = new Map();
  if (flows.length && placedGroups.length >= 2) {
    for (const f of flowList) {
      const aKey = pbcGroupKey.get(f.producerKey);
      const bKey = pbcGroupKey.get(f.consumerKey);
      if (!aKey || !bKey || aKey === bKey) continue;
      const pairKey = aKey + '->' + bKey;
      if (!arcMap.has(pairKey)) {
        arcMap.set(pairKey, {
          id: 'flow:' + pairKey, fromGroup: aKey, toGroup: bKey,
          fromName: f.producerName || (groupByKey.get(aKey) || {}).unitName || '',
          toName: f.consumerName || (groupByKey.get(bKey) || {}).unitName || '',
          flows: [],
        });
      }
      arcMap.get(pairKey).flows.push(f);
    }
  }
  const arcList = [...arcMap.values()];
  const crossRowArcs = arcList.filter((arc) => {
    const ga = groupByKey.get(arc.fromGroup), gb = groupByKey.get(arc.toGroup);
    return ga && gb && ga.row !== gb.row;
  });
  const laneSpan = Math.min(8, 20 / Math.max(1, crossRowArcs.length - 1));
  const laneOffsetOf = (arc) => {
    const idx = crossRowArcs.indexOf(arc);
    if (idx < 0) return 0;
    return (idx - (crossRowArcs.length - 1) / 2) * laneSpan;
  };
  const exitX = (ga, gb) => (gb.cx > ga.cx ? ga.x + ga.w * 0.72 : gb.cx < ga.cx ? ga.x + ga.w * 0.28 : ga.cx);
  const enterX = (ga, gb) => (ga.cx < gb.cx ? gb.x + gb.w * 0.28 : ga.cx > gb.cx ? gb.x + gb.w * 0.72 : gb.cx);
  const flowArcs = arcList.map((arc) => {
    const ga = groupByKey.get(arc.fromGroup);
    const gb = groupByKey.get(arc.toGroup);
    if (!ga || !gb) return null;
    const pts = [];
    if (ga.row === gb.row) {
      if (Math.abs(ga.col - gb.col) === 1) {
        const y = Math.min(ga.y + ga.h, gb.y + gb.h) - 14;
        const dir = gb.x > ga.x ? 1 : -1;
        const sx = dir > 0 ? ga.x + ga.w : ga.x;
        const tx = dir > 0 ? gb.x : gb.x + gb.w;
        pts.push({ x: sx, y }, { x: tx, y });
      } else {
        const chY = ga.row === 0 ? rowCorridorY(-1) : rowCorridorY(ga.row);
        const sx = exitX(ga, gb), tx = enterX(ga, gb);
        const sy = ga.row === 0 ? ga.y : ga.y + ga.h;
        const ty = ga.row === 0 ? gb.y : gb.y + gb.h;
        pts.push({ x: sx, y: sy }, { x: sx, y: chY }, { x: tx, y: chY }, { x: tx, y: ty });
      }
    } else {
      const midRow = Math.min(ga.row, gb.row);
      const down = gb.row > ga.row;
      const chY = rowCorridorY(midRow) + laneOffsetOf(arc);
      const sx = exitX(ga, gb), tx = enterX(ga, gb);
      const sy = down ? ga.y + ga.h : ga.y;
      const ty = down ? gb.y : gb.y + gb.h;
      pts.push({ x: sx, y: sy }, { x: sx, y: chY }, { x: tx, y: chY }, { x: tx, y: ty });
    }
    const d = roundedPolylinePath(pts, 8);
    const first = pts[0], last = pts[pts.length - 1];
    return { ...arc, d, x1: first.x, y1: first.y, x2: last.x, y2: last.y };
  }).filter(Boolean);

  const finalWidth = Math.max(width, maxCrossCorridorX);
  // 跨域事件面板：≤5 域原型时占左下 [0,1]；>5 域时紧凑横铺在所有分组下方（两列排布，避免拉长纵向空白）。
  let flowPanel = null;
  if (flows.length) {
    if (reserveFlowSlot) {
      const panelW = rowColX.get('protoCol0W') || 340;
      const panelY = rowTops[1] || (rowBottoms[0] + BOARD.rowGap);
      const noteH = Math.max(rowHeights[1] || 110, 36 + flows.length * 22 + 12);
      flowPanel = { x: BOARD.pad, y: panelY, w: panelW, h: noteH, wide: false };
    } else {
      const panelW = finalWidth - BOARD.pad * 2;
      const cols = panelW >= 780 ? 2 : 1;
      const panelRows = Math.ceil(flows.length / cols);
      const noteH = 34 + panelRows * 24 + 12;
      const baseBottom = Math.max(
        rowBottoms.length ? rowBottoms[rowBottoms.length - 1] : 0,
        maxCrossCorridorY,
      );
      flowPanel = { x: BOARD.pad, y: baseBottom + 24, w: panelW, h: noteH, wide: cols > 1 };
    }
  }
  let height = Math.max(
    BOARD.pad + (rowBottoms.length ? rowBottoms[rowBottoms.length - 1] : 120) + BOARD.pad,
    maxCrossCorridorY + BOARD.pad,
  );
  if (flowPanel) height = Math.max(height, flowPanel.y + flowPanel.h + BOARD.pad);

  return {
    width: finalWidth,
    height,
    groups: placedGroups,
    groupByKey,
    groupPbc,
    nodes,
    nodeByKey,
    edges,
    crossEdges,
    flowArcs,
    flows,
    flowPanel,
  };
}

export function conceptRelationsOf(conceptKey, relations) {
  const out = [];
  for (const r of Array.isArray(relations) ? relations : []) {
    if (r.fromKey === conceptKey) out.push({ dir: 'out', otherKey: r.toKey, otherName: r.toName || r.toKey, relation: r });
    if (r.toKey === conceptKey) out.push({ dir: 'in', otherKey: r.fromKey, otherName: r.fromName || r.fromKey, relation: r });
  }
  return out;
}
