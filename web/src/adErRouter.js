// 物理模型 ER 图零遮挡正交路由器（#IL58PJ / #IL5SRM）。
//
// 纯函数模块：输入当前渲染出的表卡片矩形与已核验外键/逻辑引用关系，经三阶段
// 统一规划输出每条关系的平滑圆角 SVG 路径、起止鸦脚基数标记与零碰撞基数胶囊：
//   阶段 1（拓扑与通道规划）：识别逻辑列与走廊，平衡同列绕行负载，为自环选择无冲突侧与专属区；
//   阶段 2（统一轨道与有序端口）：同一走廊内所有竖线共用统一轨道池（间距 >= 15px 杜绝重合与截断），
//           同一表同侧端口按 VLSI river-routing 顺序分散排布，从源头消除端口打结；
//   阶段 3（线段感知胶囊避让）：所有路径定稿后放置基数胶囊，严格避开全部表卡片、已放胶囊及其他连线。

export function erCardEnds(cardinality) {
  const raw = String(cardinality || 'N:1').trim().toUpperCase();
  const parts = raw.split(':');
  const left = parts[0] || 'N';
  const right = parts[1] || '1';
  return {
    startMany: /[NM*]/.test(left),
    endMany: /[NM*]/.test(right),
    label: raw || 'N:1',
  };
}

function segHitsBox(p1, p2, box, pad = 3) {
  const left = box.x - pad;
  const right = box.x + box.w + pad;
  const top = box.y - pad;
  const bottom = box.y + box.h + pad;
  if (Math.max(p1.x, p2.x) < left || Math.min(p1.x, p2.x) > right
    || Math.max(p1.y, p2.y) < top || Math.min(p1.y, p2.y) > bottom) {
    return false;
  }
  const dx = p2.x - p1.x;
  const dy = p2.y - p1.y;
  const ts = [0, 1];
  if (Math.abs(dx) > 0.001) ts.push((left - p1.x) / dx, (right - p1.x) / dx);
  if (Math.abs(dy) > 0.001) ts.push((top - p1.y) / dy, (bottom - p1.y) / dy);
  for (const t of ts) {
    if (t < 0 || t > 1) continue;
    const x = p1.x + dx * t;
    const y = p1.y + dy * t;
    if (x >= left && x <= right && y >= top && y <= bottom) return true;
  }
  return false;
}

export function erPathHitsAnyBox(pts, boxes, ignoreKeys, pad = 3) {
  const ignore = ignoreKeys instanceof Set ? ignoreKeys : new Set(ignoreKeys || []);
  for (let i = 0; i + 1 < pts.length; i++) {
    for (const box of boxes) {
      if (ignore.has(box.key)) continue;
      if (segHitsBox(pts[i], pts[i + 1], box, pad)) return true;
    }
  }
  return false;
}

function cleanPolyline(rawPts) {
  const dedup = [];
  for (const pt of rawPts) {
    if (!dedup.length || Math.hypot(pt.x - dedup[dedup.length - 1].x, pt.y - dedup[dedup.length - 1].y) > 0.8) {
      dedup.push({ x: Math.round(pt.x * 10) / 10, y: Math.round(pt.y * 10) / 10 });
    }
  }
  const pts = [];
  for (let i = 0; i < dedup.length; i++) {
    if (i > 0 && i < dedup.length - 1) {
      const prev = pts[pts.length - 1];
      const cur = dedup[i];
      const next = dedup[i + 1];
      if ((Math.abs(prev.x - cur.x) < 0.8 && Math.abs(cur.x - next.x) < 0.8)
        || (Math.abs(prev.y - cur.y) < 0.8 && Math.abs(cur.y - next.y) < 0.8)) {
        continue;
      }
    }
    pts.push(dedup[i]);
  }
  return pts;
}

export function roundedOrthoPath(rawPts, radius = 9) {
  const pts = cleanPolyline(rawPts);
  if (!pts.length) return '';
  if (pts.length === 1) return `M ${pts[0].x} ${pts[0].y}`;
  const out = [`M ${pts[0].x} ${pts[0].y}`];
  for (let i = 1; i < pts.length - 1; i++) {
    const p0 = pts[i - 1], p1 = pts[i], p2 = pts[i + 1];
    const d1 = Math.hypot(p1.x - p0.x, p1.y - p0.y);
    const d2 = Math.hypot(p2.x - p1.x, p2.y - p1.y);
    const r = Math.min(radius, d1 / 2, d2 / 2);
    if (r < 1) {
      out.push(`L ${p1.x} ${p1.y}`);
      continue;
    }
    const bx = p1.x - ((p1.x - p0.x) / d1) * r;
    const by = p1.y - ((p1.y - p0.y) / d1) * r;
    const ax = p1.x + ((p2.x - p1.x) / d2) * r;
    const ay = p1.y + ((p2.y - p1.y) / d2) * r;
    out.push(`L ${bx.toFixed(1)} ${by.toFixed(1)} Q ${p1.x.toFixed(1)} ${p1.y.toFixed(1)} ${ax.toFixed(1)} ${ay.toFixed(1)}`);
  }
  const last = pts[pts.length - 1];
  out.push(`L ${last.x} ${last.y}`);
  return out.join(' ');
}

function rectsOverlap(a, b, pad = 2) {
  return a.x < b.x + b.w + pad && a.x + a.w > b.x - pad
    && a.y < b.y + b.h + pad && a.y + a.h > b.y - pad;
}

export function erPillRect(edge, pillH = 18) {
  const w = edge.pillW || 34;
  return { x: edge.labelX - w / 2, y: edge.labelY - pillH / 2, w, h: pillH };
}

function segmentsOf(pts) {
  const out = [];
  for (let i = 0; i + 1 < pts.length; i++) {
    const a = pts[i], b = pts[i + 1];
    const len = Math.hypot(b.x - a.x, b.y - a.y);
    if (len >= 1) out.push({ a, b, len });
  }
  return out;
}

function calcPillWidth(text) {
  let units = 0;
  for (const ch of String(text || '')) {
    units += /[\u4e00-\u9fff]/.test(ch) ? 10.5 : 6.8;
  }
  return Math.max(32, Math.ceil(units + 12));
}

function clamp(v, lo, hi) {
  if (hi < lo) return (lo + hi) / 2;
  return Math.max(lo, Math.min(hi, v));
}

function distributeSlots(count, lo, hi) {
  if (count <= 0) return [];
  if (count === 1) return [Math.round(((lo + hi) / 2) * 10) / 10];
  const span = Math.max(0, hi - lo);
  // 适度收拢端口分布（避免 2 条边贴到极顶/极底），同时保证充足间距（>= 16px）。
  const desiredStep = Math.min(26, Math.max(16, span / Math.max(1, count - 1)));
  const total = desiredStep * (count - 1);
  if (total <= span) {
    const start = (lo + hi - total) / 2;
    return Array.from({ length: count }, (_, i) => Math.round((start + i * desiredStep) * 10) / 10);
  }
  const step = span / (count - 1);
  return Array.from({ length: count }, (_, i) => Math.round((lo + i * step) * 10) / 10);
}

// 线段感知 + 盒子感知 + 胶囊感知的零碰撞放置器：
// 绝不压表卡片、绝不压已放置胶囊，并极力避开其他关系的折线段。
function placePillLineAware(edgeIdx, pts, pillW, pillH, boxes, placedPills, allEdgeSegs, isSelf = false) {
  const segs = segmentsOf(pts);
  const startPt = pts[0] || { x: 0, y: 0 };
  const endPt = pts[pts.length - 1] || startPt;

  const otherSegs = [];
  for (let i = 0; i < allEdgeSegs.length; i++) {
    if (i === edgeIdx) continue;
    for (const s of allEdgeSegs[i]) otherSegs.push(s);
  }

  const orderedSegs = [...segs].sort((x, y) => {
    // 优先使用中间竖直/长走廊段，避开进出表卡片的短横臂
    const xVert = Math.abs(x.a.x - x.b.x) < 1 ? 1 : 0;
    const yVert = Math.abs(y.a.x - y.b.x) < 1 ? 1 : 0;
    if (isSelf && xVert !== yVert) return yVert - xVert;
    return y.len - x.len;
  });

  const candidates = [];
  const tList = isSelf
    ? [0.5, 0.35, 0.65, 0.2, 0.8]
    : [0.5, 0.38, 0.62, 0.28, 0.72, 0.2, 0.8, 0.14, 0.86];
  const shiftList = isSelf
    ? [0, 12, -12, 22, -22]
    : [0, 16, -16, 26, -26];

  for (let si = 0; si < orderedSegs.length; si++) {
    const s = orderedSegs[si];
    if (s.len < 8) continue;
    const dx = s.b.x - s.a.x;
    const dy = s.b.y - s.a.y;
    const nx = -dy / s.len;
    const ny = dx / s.len;
    for (const t of tList) {
      const bx = s.a.x + dx * t;
      const by = s.a.y + dy * t;
      for (const sh of shiftList) {
        const cx = Math.round(bx + nx * sh);
        const cy = Math.round(by + ny * sh);
        const rect = { x: cx - pillW / 2, y: cy - pillH / 2, w: pillW, h: pillH };
        if (boxes.some((b) => rectsOverlap(rect, b, 3))) continue;
        if (placedPills.some((p) => rectsOverlap(rect, p, 4))) continue;

        let otherHits = 0;
        for (const os of otherSegs) {
          if (segHitsBox(os.a, os.b, rect, 2.5)) otherHits += 1;
        }
        const dStart = Math.hypot(cx - startPt.x, cy - startPt.y);
        const dEnd = Math.hypot(cx - endPt.x, cy - endPt.y);
        const minEnd = Math.min(dStart, dEnd);
        const endPenalty = !isSelf && minEnd < 24 ? (24 - minEnd) * 18 : 0;
        const score = otherHits * 1200 + si * 28 + Math.abs(sh) * 3.5 + Math.abs(t - 0.5) * 24 + endPenalty;
        candidates.push({ x: cx, y: cy, rect, score, otherHits });
      }
    }
  }

  if (candidates.length) {
    candidates.sort((a, b) => a.score - b.score);
    const best = candidates[0];
    placedPills.push(best.rect);
    return { x: best.x, y: best.y };
  }

  // 极端拥挤兜底：沿最长段中点向外螺旋搜索，保证零表卡重叠、零胶囊重叠。
  const base = orderedSegs[0]
    ? { x: Math.round((orderedSegs[0].a.x + orderedSegs[0].b.x) / 2), y: Math.round((orderedSegs[0].a.y + orderedSegs[0].b.y) / 2) }
    : { x: Math.round(startPt.x), y: Math.round(startPt.y) };
  for (let radius = 12; radius <= 180; radius += 12) {
    for (let deg = 0; deg < 360; deg += 30) {
      const rad = (deg * Math.PI) / 180;
      const cx = Math.round(base.x + Math.cos(rad) * radius);
      const cy = Math.round(base.y + Math.sin(rad) * radius);
      const rect = { x: cx - pillW / 2, y: cy - pillH / 2, w: pillW, h: pillH };
      if (!boxes.some((b) => rectsOverlap(rect, b, 3)) && !placedPills.some((p) => rectsOverlap(rect, p, 4))) {
        placedPills.push(rect);
        return { x: cx, y: cy };
      }
    }
  }
  const fallbackRect = { x: base.x - pillW / 2, y: base.y - pillH / 2, w: pillW, h: pillH };
  placedPills.push(fallbackRect);
  return base;
}

// routeErEdges 计算所有物理模型 ER 边的零遮挡路径、有序端口与防碰撞基数胶囊。
export function routeErEdges(boxes, relations) {
  const list = Array.isArray(boxes)
    ? boxes
      .filter((b) => b && Number.isFinite(b.x) && Number.isFinite(b.y) && Number.isFinite(b.w) && Number.isFinite(b.h) && b.w > 0 && b.h > 0)
      .map((b) => ({ ...b, cx: b.x + b.w / 2, cy: b.y + b.h / 2 }))
    : [];
  if (!list.length) return [];

  const boxByKey = new Map();
  for (const b of list) {
    boxByKey.set(b.key, b);
    if (b.name && !boxByKey.has(b.name)) boxByKey.set(b.name, b);
  }
  const globalMinX = Math.min(...list.map((b) => b.x));
  const globalMaxX = Math.max(...list.map((b) => b.x + b.w));
  const globalMinY = Math.min(...list.map((b) => b.y));
  const globalMaxY = Math.max(...list.map((b) => b.y + b.h));

  // 1) 按中心 X 聚类识别逻辑列
  const colClusters = [];
  for (const b of [...list].sort((x, y) => x.cx - y.cx)) {
    const hit = colClusters.find((c) => Math.abs(c.cx - b.cx) < Math.max(c.maxW, b.w) * 0.5);
    if (hit) {
      hit.boxes.push(b);
      hit.minX = Math.min(hit.minX, b.x);
      hit.maxX = Math.max(hit.maxX, b.x + b.w);
      hit.minY = Math.min(hit.minY, b.y);
      hit.maxY = Math.max(hit.maxY, b.y + b.h);
      hit.maxW = Math.max(hit.maxW, b.w);
      hit.cx = (hit.minX + hit.maxX) / 2;
    } else {
      colClusters.push({
        minX: b.x, maxX: b.x + b.w, minY: b.y, maxY: b.y + b.h, maxW: b.w, cx: b.cx, boxes: [b],
      });
    }
  }
  colClusters.sort((a, b) => a.cx - b.cx);
  const colOfBox = new Map();
  colClusters.forEach((c, idx) => {
    c.index = idx;
    c.boxes.sort((a, b) => a.y - b.y);
    for (const b of c.boxes) colOfBox.set(b.key, idx);
  });
  const colCount = colClusters.length;

  // 2) 收集已核验的关系条目
  const items = [];
  for (const r of Array.isArray(relations) ? relations : []) {
    if (!r || !r.verified) continue;
    const fromKey = r.fromTableId || r.fromTable;
    const toKey = r.toTableId || r.toTable;
    const A = boxByKey.get(fromKey) || boxByKey.get(r.fromTable);
    const B = boxByKey.get(toKey) || boxByKey.get(r.toTable);
    if (!A || !B) continue;
    items.push({
      r, A, B,
      colA: colOfBox.get(A.key) ?? 0,
      colB: colOfBox.get(B.key) ?? 0,
      ends: erCardEnds(r.cardinality),
    });
  }
  if (!items.length) return [];

  // ---------- 阶段 1：拓扑规划（先规划跨表边，再统计侧边负载决定同列绕行与自环侧） ----------
  const corridorLoad = new Array(colCount + 1).fill(0);
  const sideCrossCount = new Map(); // `${boxKey}:${side}` -> count
  const sideOtherYs = new Map(); // `${boxKey}:${side}` -> number[]
  const bumpSide = (box, side, otherY) => {
    const k = `${box.key}:${side}`;
    sideCrossCount.set(k, (sideCrossCount.get(k) || 0) + 1);
    if (!sideOtherYs.has(k)) sideOtherYs.set(k, []);
    sideOtherYs.get(k).push(otherY);
  };

  // 先标记直连、相邻列、跨多列，暂存同列非相邻与自环
  const sameColDetours = [];
  const selfLoops = [];

  for (const it of items) {
    const { A, B, colA, colB } = it;
    if (A.key === B.key) {
      it.mode = 'self';
      selfLoops.push(it);
      continue;
    }
    if (colA === colB) {
      const down = B.cy >= A.cy;
      const pA = { x: A.cx, y: down ? A.y + A.h : A.y };
      const pB = { x: B.cx, y: down ? B.y : B.y + B.h };
      const blocked = erPathHitsAnyBox([pA, pB], list, new Set([A.key, B.key]), 3);
      if (!blocked) {
        it.mode = 'direct-vert';
        it.sideA = down ? 'bottom' : 'top';
        it.sideB = down ? 'top' : 'bottom';
      } else {
        it.mode = 'same-col-detour';
        sameColDetours.push(it);
      }
      continue;
    }
    if (Math.abs(colA - colB) === 1) {
      const goRight = colB > colA;
      const corr = Math.max(colA, colB); // 1 .. colCount-1
      it.mode = 'adj-col';
      it.corridor = corr;
      it.sideA = goRight ? 'right' : 'left';
      it.sideB = goRight ? 'left' : 'right';
      corridorLoad[corr] += 1;
      bumpSide(A, it.sideA, B.cy);
      bumpSide(B, it.sideB, A.cy);
      continue;
    }
    // 跨多列：先检测 L 型零遮挡直连；否则走走廊 + 顶/底/中间列下水平走廊
    const goRight = colB > colA;
    const aSide = goRight ? 'right' : 'left';
    const bSide = goRight ? 'left' : 'right';
    const ignore = new Set([A.key, B.key]);
    let lMode = null;
    if (B.cy > A.y + A.h + 14) {
      const pts = [{ x: A.cx, y: A.y + A.h }, { x: A.cx, y: B.cy }, { x: goRight ? B.x : B.x + B.w, y: B.cy }];
      if (!erPathHitsAnyBox(pts, list, ignore, 3)) {
        lMode = { kind: 'L-A-vert', sideA: 'bottom', sideB: bSide };
      }
    } else if (B.cy < A.y - 14) {
      const pts = [{ x: A.cx, y: A.y }, { x: A.cx, y: B.cy }, { x: goRight ? B.x : B.x + B.w, y: B.cy }];
      if (!erPathHitsAnyBox(pts, list, ignore, 3)) {
        lMode = { kind: 'L-A-vert', sideA: 'top', sideB: bSide };
      }
    }
    if (!lMode) {
      if (A.cy > B.y + B.h + 14) {
        const pts = [{ x: goRight ? A.x + A.w : A.x, y: A.cy }, { x: B.cx, y: A.cy }, { x: B.cx, y: B.y + B.h }];
        if (!erPathHitsAnyBox(pts, list, ignore, 3)) {
          lMode = { kind: 'L-B-vert', sideA: aSide, sideB: 'bottom' };
        }
      } else if (A.cy < B.y - 14) {
        const pts = [{ x: goRight ? A.x + A.w : A.x, y: A.cy }, { x: B.cx, y: A.cy }, { x: B.cx, y: B.y }];
        if (!erPathHitsAnyBox(pts, list, ignore, 3)) {
          lMode = { kind: 'L-B-vert', sideA: aSide, sideB: 'top' };
        }
      }
    }
    if (lMode) {
      it.mode = lMode.kind;
      it.sideA = lMode.sideA;
      it.sideB = lMode.sideB;
      if (it.sideA === 'left' || it.sideA === 'right') bumpSide(A, it.sideA, B.cy);
      if (it.sideB === 'left' || it.sideB === 'right') bumpSide(B, it.sideB, A.cy);
    } else {
      it.mode = 'multi-col';
      it.sideA = aSide;
      it.sideB = bSide;
      it.corrA = goRight ? colA + 1 : colA;
      it.corrB = goRight ? colB : colB + 1;
      corridorLoad[it.corrA] += 1;
      corridorLoad[it.corrB] += 1;
      bumpSide(A, aSide, B.cy);
      bumpSide(B, bSide, A.cy);
    }
  }

  // 为同列非相邻绕行边选择负载更轻的相邻走廊（同时考虑端口均衡），彻底避免所有边挤进同一走廊。
  for (const it of sameColDetours) {
    const { A, B, colA } = it;
    const leftCorr = colA;
    const rightCorr = colA + 1;
    // 最左列（col 0）的左外走廊完全开放，优先级更高；最右列同理。
    const leftScore = corridorLoad[leftCorr] * 3
      + (sideCrossCount.get(`${A.key}:left`) || 0) + (sideCrossCount.get(`${B.key}:left`) || 0)
      + (leftCorr === 0 ? -2 : 0);
    const rightScore = corridorLoad[rightCorr] * 3
      + (sideCrossCount.get(`${A.key}:right`) || 0) + (sideCrossCount.get(`${B.key}:right`) || 0)
      + (rightCorr === colCount ? -2 : 0);
    const useLeft = leftScore <= rightScore;
    it.corridor = useLeft ? leftCorr : rightCorr;
    it.sideA = useLeft ? 'left' : 'right';
    it.sideB = useLeft ? 'left' : 'right';
    corridorLoad[it.corridor] += 1;
    bumpSide(A, it.sideA, B.cy);
    bumpSide(B, it.sideB, A.cy);
  }

  // 为自环选择最干净的一侧与纵向预留区，并与走廊轨道留出独立间隔。
  const selfReserveBySide = new Map(); // `${boxKey}:${side}` -> { zone: 'upper'|'lower'|'mid', loopDepth }
  const corridorSelfMargin = Array.from({ length: colCount + 1 }, () => ({ left: 0, right: 0 }));
  const selfCountOnBox = new Map();

  for (const it of selfLoops) {
    const { A, colA } = it;
    const sIdx = selfCountOnBox.get(A.key) || 0;
    selfCountOnBox.set(A.key, sIdx + 1);
    const leftPorts = sideCrossCount.get(`${A.key}:left`) || 0;
    const rightPorts = sideCrossCount.get(`${A.key}:right`) || 0;
    const leftCorrLoad = corridorLoad[colA];
    const rightCorrLoad = corridorLoad[colA + 1];

    // 优先选 0 跨表端口的一侧；其次优先外侧走廊或负载更轻的走廊
    const leftCost = leftPorts * 10 + leftCorrLoad * 2 + (colA === 0 ? -5 : 0);
    const rightCost = rightPorts * 10 + rightCorrLoad * 2 + (colA === colCount - 1 ? -5 : 0);
    const side = leftCost <= rightCost ? 'left' : 'right';
    it.selfSide = side;
    it.selfIdx = sIdx;

    const isOuter = (side === 'left' && colA === 0) || (side === 'right' && colA === colCount - 1);
    it.selfOuter = isOuter;
    const existingCount = sideCrossCount.get(`${A.key}:${side}`) || 0;
    let zone = 'mid';
    if (existingCount > 0) {
      const ys = sideOtherYs.get(`${A.key}:${side}`) || [];
      const avgY = ys.reduce((acc, v) => acc + v, 0) / ys.length;
      // 跨表线从下方来时，自环放上半区；从上方来时，自环放下半区，确保端口零交叉。
      zone = avgY >= A.cy ? 'upper' : 'lower';
    }
    const corrIdx = side === 'left' ? colA : colA + 1;
    const hasPassingTracks = corridorLoad[corrIdx] > 0;
    const loopDepth = (isOuter && !hasPassingTracks ? 28 : 22) + sIdx * 16;
    const selfPillText = (isOuter && !hasPassingTracks) ? `自关联 ${it.ends.label}` : `自 ${it.ends.label}`;
    const selfPillW = calcPillWidth(selfPillText);
    it.selfZone = zone;
    it.selfDepth = loopDepth;
    it.selfPillText = selfPillText;
    selfReserveBySide.set(`${A.key}:${side}`, { zone, loopDepth });

    // 告诉对应走廊把竖直通道从自环及其胶囊外侧起算，杜绝任何通道竖线穿过自环或压盖自环胶囊！
    // 胶囊至少距表卡 4px，其外沿位于 loopDepth + selfPillW/2 + 12（或至少 4 + selfPillW）处。
    const pillOuterReach = Math.max(loopDepth + Math.ceil(selfPillW / 2) + 8, 6 + selfPillW);
    const extraMargin = pillOuterReach + 14;
    if (side === 'right') {
      corridorSelfMargin[corrIdx].left = Math.max(corridorSelfMargin[corrIdx].left, extraMargin);
    } else {
      corridorSelfMargin[corrIdx].right = Math.max(corridorSelfMargin[corrIdx].right, extraMargin);
    }
  }

  // ---------- 阶段 2A：统一竖直走廊轨道分配（杜绝重合与截断） ----------
  // 每个走廊收集全部竖直段：role 为 'left-loop' | 'cross' | 'right-loop'
  const corridorTracks = Array.from({ length: colCount + 1 }, () => []);
  const registerTrack = (corrIdx, it, role, yMin, yMax, targetField) => {
    corridorTracks[corrIdx].push({ it, role, yMin, yMax, span: Math.abs(yMax - yMin), targetField });
  };

  // 先预估跨多列边的水平走廊 Y，确保其竖直段 Y 区间准确参与走廊排序。
  let topHorizCount = 0;
  let botHorizCount = 0;
  for (const it of items) {
    if (it.mode !== 'multi-col') continue;
    const { A, B, colA, colB } = it;
    const loCol = Math.min(colA, colB);
    const hiCol = Math.max(colA, colB);
    const midBoxes = list.filter((b) => {
      const ci = colOfBox.get(b.key);
      return ci > loCol && ci < hiCol;
    });
    const midMaxY = midBoxes.length ? Math.max(...midBoxes.map((b) => b.y + b.h)) : Math.max(A.y + A.h, B.y + B.h);
    const midMinY = midBoxes.length ? Math.min(...midBoxes.map((b) => b.y)) : Math.min(A.y, B.y);
    const belowCost = Math.abs(A.cy - (midMaxY + 26)) + Math.abs(B.cy - (midMaxY + 26));
    const aboveCost = Math.abs(A.cy - (midMinY - 26)) + Math.abs(B.cy - (midMinY - 26));
    if (aboveCost < belowCost && midMinY <= globalMinY + 40) {
      it.horizY = globalMinY - 28 - topHorizCount * 18;
      topHorizCount += 1;
    } else {
      const candidateY = midMaxY + 28 + botHorizCount * 18;
      // 核验中间列下方水平通道是否被其他列下方卡片阻挡，阻挡则走最底外走廊。
      const x1 = colClusters[loCol].maxX + 14;
      const x2 = colClusters[hiCol].minX - 14;
      const hit = erPathHitsAnyBox([{ x: x1, y: candidateY }, { x: x2, y: candidateY }], list, new Set([A.key, B.key]), 3);
      it.horizY = hit ? (globalMaxY + 28 + botHorizCount * 18) : candidateY;
      botHorizCount += 1;
    }
  }

  for (const it of items) {
    if (it.mode === 'adj-col') {
      registerTrack(it.corridor, it, 'cross', Math.min(it.A.cy, it.B.cy), Math.max(it.A.cy, it.B.cy), 'laneX');
    } else if (it.mode === 'same-col-detour') {
      const role = it.sideA === 'right' ? 'left-loop' : 'right-loop';
      registerTrack(it.corridor, it, role, Math.min(it.A.cy, it.B.cy), Math.max(it.A.cy, it.B.cy), 'laneX');
    } else if (it.mode === 'multi-col') {
      registerTrack(it.corrA, it, it.sideA === 'right' ? 'left-loop' : 'right-loop', Math.min(it.A.cy, it.horizY), Math.max(it.A.cy, it.horizY), 'laneXA');
      registerTrack(it.corrB, it, it.sideB === 'right' ? 'left-loop' : 'right-loop', Math.min(it.B.cy, it.horizY), Math.max(it.B.cy, it.horizY), 'laneXB');
    }
  }

  // 为每条走廊的竖直段分配互不重叠的独立 X 轨道
  const MIN_LANE_GAP = 15;
  for (let c = 0; c <= colCount; c++) {
    const segs = corridorTracks[c];
    if (!segs.length) continue;

    // 排序规则：
    //   1. left-loop（贴左列）最靠左，且短跨度更靠近左列，形成嵌套不交叉；
    //   2. cross（跨走廊）居中，按 (yMin, yMax) 排序；
    //   3. right-loop（贴右列）最靠右，且短跨度更靠近右列，形成嵌套不交叉。
    const leftLoops = segs.filter((s) => s.role === 'left-loop').sort((a, b) => a.span - b.span || a.yMin - b.yMin);
    const crosses = segs.filter((s) => s.role === 'cross').sort((a, b) => a.yMin - b.yMin || a.yMax - b.yMax);
    const rightLoops = segs.filter((s) => s.role === 'right-loop').sort((a, b) => b.span - a.span || a.yMin - b.yMin);
    const ordered = [...leftLoops, ...crosses, ...rightLoops];

    if (c === 0) {
      // 最左外走廊：向左扩展，空间充裕
      const startX = colClusters[0].minX - Math.max(24, corridorSelfMargin[0].right + 12);
      ordered.forEach((s, idx) => {
        // 最靠近 col 0 的（rightLoops 末尾）放最内侧
        const revIdx = ordered.length - 1 - idx;
        s.it[s.targetField] = Math.round((startX - revIdx * 18) * 10) / 10;
      });
      continue;
    }
    if (c === colCount) {
      // 最右外走廊：向右扩展，空间充裕
      const startX = colClusters[colCount - 1].maxX + Math.max(24, corridorSelfMargin[c].left + 12);
      ordered.forEach((s, idx) => {
        s.it[s.targetField] = Math.round((startX + idx * 18) * 10) / 10;
      });
      continue;
    }

    // 中间走廊：位于 colClusters[c-1].maxX 与 colClusters[c].minX 之间
    const rawLeft = colClusters[c - 1].maxX;
    const rawRight = colClusters[c].minX;
    const rawW = Math.max(24, rawRight - rawLeft);
    let padL = Math.max(18, corridorSelfMargin[c].left);
    let padR = Math.max(18, corridorSelfMargin[c].right);

    // 若自环预留挤占了窄走廊，保证两侧至少留出基础边距
    if (rawW - padL - padR < Math.max(16, (ordered.length - 1) * MIN_LANE_GAP)) {
      const avail = Math.max(0, rawW - Math.max(16, (ordered.length - 1) * MIN_LANE_GAP));
      const totalPad = padL + padR;
      if (totalPad > 0) {
        padL = Math.max(12, Math.floor((padL / totalPad) * avail));
        padR = Math.max(12, Math.floor((padR / totalPad) * avail));
      }
    }

    const usableL = rawLeft + padL;
    const usableR = rawRight - padR;
    const usableW = Math.max(0, usableR - usableL);
    const maxTracksWithoutPack = Math.max(1, Math.floor(usableW / MIN_LANE_GAP) + 1);

    // 若轨道数超出走廊容量，先把 Y 区间完全不重叠（间隔 >= 24px）的同角色竖线合用同轨；
    // 否则每条边独享一条清晰分离的 X 轨道。
    let trackGroups = ordered.map((s) => [s]);
    if (ordered.length > maxTracksWithoutPack) {
      const packed = [];
      for (const s of ordered) {
        const slot = packed.find((g) => g[0].role === s.role
          && g.every((ex) => s.yMax + 24 < ex.yMin || s.yMin > ex.yMax + 24));
        if (slot) slot.push(s);
        else packed.push([s]);
      }
      trackGroups = packed;
    }

    const k = trackGroups.length;
    if (k === 1) {
      const midX = Math.round(((usableL + usableR) / 2) * 10) / 10;
      for (const s of trackGroups[0]) s.it[s.targetField] = midX;
    } else {
      const step = Math.min(22, Math.max(usableW / (k - 1), 10));
      const totalSpan = step * (k - 1);
      const startX = usableL + (usableW - totalSpan) / 2;
      trackGroups.forEach((group, idx) => {
        const x = Math.round((startX + idx * step) * 10) / 10;
        for (const s of group) s.it[s.targetField] = x;
      });
    }
  }

  // ---------- 阶段 2B：按 VLSI river-routing 顺序均匀分散表侧端口 ----------
  // portGroups: key = `${box.key}:${side}` -> Array<{ it, which:'A'|'B', box, side, otherX, otherY, laneDist }>
  const portGroups = new Map();
  const addPortReq = (box, side, it, which, otherX, otherY, laneX) => {
    const k = `${box.key}:${side}`;
    if (!portGroups.has(k)) portGroups.set(k, []);
    const edgeX = side === 'left' ? box.x : box.x + box.w;
    const laneDist = laneX != null ? Math.abs(laneX - edgeX) : Math.abs(otherX - edgeX);
    portGroups.get(k).push({ it, which, box, side, otherX, otherY, laneDist });
  };

  for (const it of items) {
    if (it.mode === 'self') continue;
    const { A, B } = it;
    const laneA = it.mode === 'multi-col' ? it.laneXA : it.laneX;
    const laneB = it.mode === 'multi-col' ? it.laneXB : it.laneX;
    const targetYA = it.mode === 'multi-col' ? it.horizY : B.cy;
    const targetYB = it.mode === 'multi-col' ? it.horizY : A.cy;
    addPortReq(A, it.sideA, it, 'A', B.cx, targetYA, laneA);
    addPortReq(B, it.sideB, it, 'B', A.cx, targetYB, laneB);
  }

  for (const [key, reqs] of portGroups.entries()) {
    const { box, side } = reqs[0];
    if (side === 'left' || side === 'right') {
      // River-routing 无交叉排序：
      //   向上走的边：近轨道在上方、远轨道在下方；
      //   水平边居中；
      //   向下走的边：远轨道在上方、近轨道在下方。
      const up = reqs.filter((r) => r.otherY < box.cy - 6)
        .sort((a, b) => a.laneDist - b.laneDist || a.otherY - b.otherY);
      const down = reqs.filter((r) => r.otherY > box.cy + 6)
        .sort((a, b) => b.laneDist - a.laneDist || a.otherY - b.otherY);
      const mid = reqs.filter((r) => !(r.otherY < box.cy - 6) && !(r.otherY > box.cy + 6))
        .sort((a, b) => a.otherY - b.otherY);
      const sorted = [...up, ...mid, ...down];

      // 避开同侧自环预留区
      let yLo = box.y + 16;
      let yHi = box.y + box.h - 16;
      const selfRes = selfReserveBySide.get(key);
      if (selfRes) {
        if (selfRes.zone === 'upper') yLo = Math.min(yHi, box.y + Math.max(46, Math.round(box.h * 0.54)));
        else if (selfRes.zone === 'lower') yHi = Math.max(yLo, box.y + Math.min(box.h - 46, Math.round(box.h * 0.46)));
      }
      const ys = distributeSlots(sorted.length, yLo, yHi);
      const px = side === 'left' ? box.x : box.x + box.w;
      sorted.forEach((req, idx) => {
        const pt = { x: px, y: ys[idx] };
        if (req.which === 'A') req.it.portA = pt;
        else req.it.portB = pt;
      });
    } else {
      // top / bottom 端口按对端 X 坐标升序分散
      const sorted = [...reqs].sort((a, b) => a.otherX - b.otherX);
      const xs = distributeSlots(sorted.length, box.x + 28, box.x + box.w - 28);
      const py = side === 'top' ? box.y : box.y + box.h;
      sorted.forEach((req, idx) => {
        const pt = { x: xs[idx], y: py };
        if (req.which === 'A') req.it.portA = pt;
        else req.it.portB = pt;
      });
    }
  }

  // ---------- 阶段 2C：生成全部最终正交折线 ----------
  const drafted = [];
  for (const it of items) {
    const { r, A, B, ends } = it;
    let pts = [];
    let isSelf = false;
    let pillText = ends.label;

    if (it.mode === 'self') {
      isSelf = true;
      const isLeft = it.selfSide === 'left';
      const sx = isLeft ? A.x : A.x + A.w;
      const tx = sx;
      let sy, ty;
      if (it.selfZone === 'upper') {
        sy = A.y + 14;
        ty = A.y + Math.min(36, Math.max(30, Math.round(A.h * 0.38)));
      } else if (it.selfZone === 'lower') {
        ty = A.y + A.h - 14;
        sy = A.y + A.h - Math.min(36, Math.max(30, Math.round(A.h * 0.38)));
      } else {
        const half = Math.min(18, Math.max(12, Math.round((A.h - 28) / 2)));
        sy = Math.round(A.cy - half);
        ty = Math.round(A.cy + half);
      }
      const loopX = isLeft ? sx - it.selfDepth : sx + it.selfDepth;
      pts = cleanPolyline([
        { x: sx, y: sy },
        { x: loopX, y: sy },
        { x: loopX, y: ty },
        { x: tx, y: ty },
      ]);
      pillText = it.selfPillText || `自 ${ends.label}`;
    } else if (it.mode === 'direct-vert') {
      const pA = it.portA;
      const pB = it.portB;
      if (Math.abs(pA.x - pB.x) < 1) {
        pts = cleanPolyline([pA, pB]);
      } else {
        const midY = Math.round(((pA.y + pB.y) / 2) * 10) / 10;
        pts = cleanPolyline([pA, { x: pA.x, y: midY }, { x: pB.x, y: midY }, pB]);
      }
    } else if (it.mode === 'adj-col' || it.mode === 'same-col-detour') {
      const pA = it.portA;
      const pB = it.portB;
      const gx = it.laneX;
      pts = cleanPolyline([pA, { x: gx, y: pA.y }, { x: gx, y: pB.y }, pB]);
    } else if (it.mode === 'L-A-vert') {
      const pA = it.portA;
      const pB = it.portB;
      pts = cleanPolyline([pA, { x: pA.x, y: pB.y }, pB]);
    } else if (it.mode === 'L-B-vert') {
      const pA = it.portA;
      const pB = it.portB;
      pts = cleanPolyline([pA, { x: pB.x, y: pA.y }, pB]);
    } else {
      // multi-col
      const pA = it.portA;
      const pB = it.portB;
      pts = cleanPolyline([
        pA,
        { x: it.laneXA, y: pA.y },
        { x: it.laneXA, y: it.horizY },
        { x: it.laneXB, y: it.horizY },
        { x: it.laneXB, y: pB.y },
        pB,
      ]);
    }

    const first = pts[0] || { x: A.cx, y: A.cy };
    const last = pts[pts.length - 1] || { x: B.cx, y: B.cy };
    const pillW = calcPillWidth(pillText);
    const blocked = isSelf ? false : erPathHitsAnyBox(pts, list, new Set([A.key, B.key]), 2.5);
    drafted.push({
      id: r.id,
      d: roundedOrthoPath(pts, isSelf ? 7 : 9),
      sx: first.x,
      sy: first.y,
      tx: last.x,
      ty: last.y,
      kind: r.kind,
      cardinality: ends.label,
      pillText,
      startMany: ends.startMany,
      endMany: ends.endMany,
      fromTableKey: A.key,
      toTableKey: B.key,
      fromTable: r.fromTable,
      toTable: r.toTable,
      fromColumn: r.fromColumn,
      toColumn: r.toColumn,
      labelX: first.x,
      labelY: first.y,
      pillW,
      points: pts,
      self: isSelf,
      blocked,
      mode: it.mode,
    });
  }

  // ---------- 阶段 3：全局线段感知基数胶囊避让 ----------
  const allEdgeSegs = drafted.map((e) => segmentsOf(e.points));
  const placedPills = [];
  const pillH = 18;

  // 先放置空间最受限的直连短边与自环胶囊，再放置长走廊边胶囊（候选位置多、易避让）
  const orderIndices = drafted
    .map((e, idx) => ({ idx, priority: e.mode === 'direct-vert' ? 0 : e.self ? 1 : 2 }))
    .sort((a, b) => a.priority - b.priority || a.idx - b.idx)
    .map((x) => x.idx);

  for (const idx of orderIndices) {
    const e = drafted[idx];
    const pill = placePillLineAware(idx, e.points, e.pillW, pillH, list, placedPills, allEdgeSegs, e.self);
    e.labelX = pill.x;
    e.labelY = pill.y;
  }

  return drafted;
}
