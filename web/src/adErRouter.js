// 物理模型 ER 图零遮挡正交路由器（#IL58PJ）。
//
// 纯函数模块：输入当前渲染出的表卡片矩形与已核验外键/逻辑引用关系，输出每条关系的
// 平滑圆角 SVG 路径、起止鸦脚基数标记与避让后的基数胶囊坐标。
// 约束：
//   1. 同列跨表（中间隔着其他表，如 device → space_asset 隔着 lease_contract）沿列外侧走廊绕行，绝不穿过中间表；
//   2. 相邻列走 68px 列间走廊并按端口错开；
//   3. 跨多列（如 alarm → device 隔着 telemetry_data）优先走完全无阻挡的 L 走廊或顶/底外走廊，
//      所有路径均做线段-矩形碰撞核验；
//   4. 基数胶囊（1:1 / N:1 / 1:N）避开全部表卡片与已放置胶囊。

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

function pathLength(pts) {
  let len = 0;
  for (let i = 0; i + 1 < pts.length; i++) {
    len += Math.hypot(pts[i + 1].x - pts[i].x, pts[i + 1].y - pts[i].y);
  }
  return len;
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

export function roundedOrthoPath(rawPts, radius = 10) {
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

function placePill(pts, pillW, pillH, boxes, placedPills) {
  const segs = [];
  for (let i = 0; i + 1 < pts.length; i++) {
    const a = pts[i], b = pts[i + 1];
    const len = Math.hypot(b.x - a.x, b.y - a.y);
    if (len >= 12) segs.push({ a, b, len });
  }
  // 优先放在较长的走廊段中点，避免贴在表卡片进出口处。
  segs.sort((x, y) => y.len - x.len);
  const candidates = [];
  for (const s of segs) {
    const dx = s.b.x - s.a.x;
    const dy = s.b.y - s.a.y;
    const nx = -dy / s.len;
    const ny = dx / s.len;
    for (const t of [0.5, 0.36, 0.64, 0.25, 0.75]) {
      const bx = s.a.x + dx * t;
      const by = s.a.y + dy * t;
      for (const sh of [0, 14, -14, 24, -24]) {
        candidates.push({ x: Math.round(bx + nx * sh), y: Math.round(by + ny * sh) });
      }
    }
  }
  for (const c of candidates) {
    const rect = { x: c.x - pillW / 2, y: c.y - pillH / 2, w: pillW, h: pillH };
    const hitBox = boxes.some((b) => rectsOverlap(rect, b, 3));
    const hitPill = placedPills.some((p) => rectsOverlap(rect, p, 3));
    if (!hitBox && !hitPill) {
      placedPills.push(rect);
      return c;
    }
  }
  const mid = segs[0]
    ? { x: Math.round((segs[0].a.x + segs[0].b.x) / 2), y: Math.round((segs[0].a.y + segs[0].b.y) / 2) }
    : { x: Math.round(pts[0].x), y: Math.round(pts[0].y) };
  placedPills.push({ x: mid.x - pillW / 2, y: mid.y - pillH / 2, w: pillW, h: pillH });
  return mid;
}

// routeErEdges 计算所有物理模型 ER 边的零遮挡路径与基数胶囊位置。
export function routeErEdges(boxes, relations) {
  const list = Array.isArray(boxes) ? boxes.map((b) => ({ ...b, cx: b.x + b.w / 2, cy: b.y + b.h / 2 })) : [];
  const boxByKey = new Map();
  for (const b of list) {
    boxByKey.set(b.key, b);
    if (b.name && !boxByKey.has(b.name)) boxByKey.set(b.name, b);
  }
  const globalMinX = list.length ? Math.min(...list.map((b) => b.x)) : 0;
  const globalMaxX = list.length ? Math.max(...list.map((b) => b.x + b.w)) : 0;
  const globalMinY = list.length ? Math.min(...list.map((b) => b.y)) : 0;
  const globalMaxY = list.length ? Math.max(...list.map((b) => b.y + b.h)) : 0;

  // 按中心 X 聚类识别逻辑列，便于同列外侧走廊与跨列走廊计算。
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
    for (const b of c.boxes) colOfBox.set(b.key, idx);
  });

  const laneUsage = new Map();
  const nextLane = (key) => {
    const n = laneUsage.get(key) || 0;
    laneUsage.set(key, n + 1);
    return n;
  };
  const portUsage = new Map();
  const spreadPort = (box, side, totalHint = 1) => {
    const pk = `${box.key}:${side}`;
    const idx = portUsage.get(pk) || 0;
    portUsage.set(pk, idx + 1);
    const step = idx === 0 ? 0 : (idx % 2 === 1 ? 1 : -1) * Math.ceil(idx / 2) * 14;
    if (side === 'left' || side === 'right') {
      const y = Math.max(box.y + 14, Math.min(box.y + box.h - 14, box.cy + step));
      return { x: side === 'left' ? box.x : box.x + box.w, y };
    }
    const x = Math.max(box.x + 22, Math.min(box.x + box.w - 22, box.cx + step));
    return { x, y: side === 'top' ? box.y : box.y + box.h };
  };

  const placedPills = [];
  const results = [];

  for (const r of Array.isArray(relations) ? relations : []) {
    if (!r || !r.verified) continue;
    const fromKey = r.fromTableId || r.fromTable;
    const toKey = r.toTableId || r.toTable;
    const A = boxByKey.get(fromKey) || boxByKey.get(r.fromTable);
    const B = boxByKey.get(toKey) || boxByKey.get(r.toTable);
    if (!A || !B) continue;

    const ends = erCardEnds(r.cardinality);
    const pillW = Math.max(32, ends.label.length * 7.5 + 14);
    const pillH = 18;
    const ignore = new Set([A.key, B.key]);

    if (A.key === B.key) {
      // 自引用外键（如 space_asset.parent_id → space_asset.id）：右侧紧凑回环。
      const selfIdx = nextLane(`self:${A.key}`);
      const sx = A.x + A.w;
      const sy = A.y + Math.min(22, A.h * 0.3);
      const tx = A.x + A.w;
      const ty = A.y + Math.max(A.h - 16, A.h * 0.72);
      const loopX = sx + 28 + selfIdx * 18;
      const d = `M ${sx} ${sy} C ${loopX} ${sy - 10} ${loopX} ${ty + 10} ${tx} ${ty}`;
      const pill = { x: Math.round(loopX + 2), y: Math.round((sy + ty) / 2) };
      placedPills.push({ x: pill.x - pillW / 2, y: pill.y - pillH / 2, w: pillW, h: pillH });
      results.push({
        id: r.id, d, sx, sy, tx, ty, kind: r.kind, cardinality: ends.label,
        startMany: ends.startMany, endMany: ends.endMany,
        fromTableKey: A.key, toTableKey: B.key,
        fromTable: r.fromTable, toTable: r.toTable, fromColumn: r.fromColumn, toColumn: r.toColumn,
        labelX: pill.x, labelY: pill.y, pillW,
        points: [{ x: sx, y: sy }, { x: loopX, y: (sy + ty) / 2 }, { x: tx, y: ty }],
        self: true,
      });
      continue;
    }

    const colA = colOfBox.get(A.key) ?? 0;
    const colB = colOfBox.get(B.key) ?? 0;
    const candidates = [];
    const addCandidate = (rawPts, bonus = 0) => {
      const pts = cleanPolyline(rawPts);
      if (pts.length < 2) return;
      const blocked = erPathHitsAnyBox(pts, list, ignore, 3);
      candidates.push({ pts, blocked, score: (blocked ? 100000 : 0) + pathLength(pts) + bonus });
    };

    if (colA === colB) {
      // 同列：先试直连；若中间隔着其他表（如 device → space_asset 隔着 lease_contract），
      // 走该列外侧左/右走廊彻底绕开中间表。
      const down = B.cy >= A.cy;
      const pA = spreadPort(A, down ? 'bottom' : 'top');
      const pB = spreadPort(B, down ? 'top' : 'bottom');
      const midX = (pA.x + pB.x) / 2;
      addCandidate([pA, { x: midX, y: pA.y }, { x: midX, y: pB.y }, pB], -20);

      const cluster = colClusters[colA];
      const leftLane = nextLane(`col-left:${colA}`);
      const leftX = cluster.minX - 24 - leftLane * 16;
      const aL = { x: A.x, y: A.cy };
      const bL = { x: B.x, y: B.cy };
      addCandidate([aL, { x: leftX, y: aL.y }, { x: leftX, y: bL.y }, bL], colA === 0 ? -10 : 5);

      const rightLane = nextLane(`col-right:${colA}`);
      const rightX = cluster.maxX + 24 + rightLane * 16;
      const aR = { x: A.x + A.w, y: A.cy };
      const bR = { x: B.x + B.w, y: B.cy };
      addCandidate([aR, { x: rightX, y: aR.y }, { x: rightX, y: bR.y }, bR], 10);
    } else if (Math.abs(colA - colB) === 1) {
      // 相邻列：走两列之间的宽走廊（约 68px），左右边框正交圆角连接，绝不穿过卡片。
      const goRight = colB > colA;
      const leftCol = colClusters[Math.min(colA, colB)];
      const rightCol = colClusters[Math.max(colA, colB)];
      const gapLeft = leftCol.maxX;
      const gapRight = rightCol.minX;
      const gapMid = (gapLeft + gapRight) / 2;
      const gLane = nextLane(`gap:${leftCol.index}-${rightCol.index}`);
      const laneShift = gLane === 0 ? 0 : (gLane % 2 === 1 ? 1 : -1) * Math.ceil(gLane / 2) * 12;
      const gx = Math.max(gapLeft + 10, Math.min(gapRight - 10, gapMid + laneShift));
      const pA = spreadPort(A, goRight ? 'right' : 'left');
      const pB = spreadPort(B, goRight ? 'left' : 'right');
      addCandidate([pA, { x: gx, y: pA.y }, { x: gx, y: pB.y }, pB], -30);
    } else {
      // 跨多列（中间隔着 1+ 列，如 alarm → device 隔着 telemetry_data）：
      // 依次评估 L 型无遮挡走廊、中间列下方走廊、顶走廊与最底外走廊，必选零穿卡路径。
      const goRight = colB > colA;
      const loCol = Math.min(colA, colB);
      const hiCol = Math.max(colA, colB);
      const midBoxes = list.filter((b) => {
        const ci = colOfBox.get(b.key);
        return ci > loCol && ci < hiCol;
      });
      const bSide = goRight ? 'left' : 'right';
      const aSide = goRight ? 'right' : 'left';
      const pBFace = spreadPort(B, bSide);
      const pAFace = spreadPort(A, aSide);

      // 1) L 型单弯：A 底部/顶部直下或直上到 B 所在水平线，再水平直入 B（当中间列更短时极其清爽！）
      const aDownToB = pBFace.y > A.y + A.h + 12;
      const aUpToB = pBFace.y < A.y - 12;
      if (aDownToB) {
        addCandidate([{ x: A.cx, y: A.y + A.h }, { x: A.cx, y: pBFace.y }, pBFace], -40);
      } else if (aUpToB) {
        addCandidate([{ x: A.cx, y: A.y }, { x: A.cx, y: pBFace.y }, pBFace], -40);
      }
      const bDownToA = pAFace.y > B.y + B.h + 12;
      const bUpToA = pAFace.y < B.y - 12;
      if (bDownToA) {
        addCandidate([pAFace, { x: B.cx, y: pAFace.y }, { x: B.cx, y: B.y + B.h }], -35);
      } else if (bUpToA) {
        addCandidate([pAFace, { x: B.cx, y: pAFace.y }, { x: B.cx, y: B.y }], -35);
      }

      // 2) 中间列下方走廊：从 A 经邻近列间隙下到中间列最底之下，水平穿过后再进 B 的邻近列间隙。
      const aGutterCol = goRight ? colClusters[colA] : colClusters[colA - 1];
      const aGutterNext = goRight ? colClusters[colA + 1] : colClusters[colA];
      const bGutterCol = goRight ? colClusters[colB - 1] : colClusters[colB];
      const bGutterNext = goRight ? colClusters[colB] : colClusters[colB + 1];
      const aGutterX = (aGutterCol.maxX + aGutterNext.minX) / 2;
      const bGutterX = (bGutterCol.maxX + bGutterNext.minX) / 2;

      const midMaxY = midBoxes.length ? Math.max(...midBoxes.map((b) => b.y + b.h)) : Math.max(A.y + A.h, B.y + B.h);
      const botLane = nextLane('cross-bot');
      const belowMidY = midMaxY + 26 + botLane * 18;
      addCandidate([
        { x: A.cx, y: A.y + A.h },
        { x: A.cx, y: belowMidY },
        { x: bGutterX, y: belowMidY },
        { x: bGutterX, y: pBFace.y },
        pBFace,
      ], 0);
      addCandidate([
        pAFace,
        { x: aGutterX, y: pAFace.y },
        { x: aGutterX, y: belowMidY },
        { x: bGutterX, y: belowMidY },
        { x: bGutterX, y: pBFace.y },
        pBFace,
      ], 10);

      // 3) 顶部无遮挡走廊（所有表上方）
      const topLane = nextLane('cross-top');
      const topY = globalMinY - 26 - topLane * 18;
      addCandidate([
        { x: A.cx, y: A.y },
        { x: A.cx, y: topY },
        { x: B.cx, y: topY },
        { x: B.cx, y: B.y },
      ], -10);
      addCandidate([
        pAFace,
        { x: aGutterX, y: pAFace.y },
        { x: aGutterX, y: topY },
        { x: bGutterX, y: topY },
        { x: bGutterX, y: pBFace.y },
        pBFace,
      ], 15);

      // 4) 画布最底外走廊（终极兜底，保证 100% 零碰撞）
      const outerBotY = globalMaxY + 26 + botLane * 18;
      addCandidate([
        pAFace,
        { x: aGutterX, y: pAFace.y },
        { x: aGutterX, y: outerBotY },
        { x: bGutterX, y: outerBotY },
        { x: bGutterX, y: pBFace.y },
        pBFace,
      ], 30);
    }

    candidates.sort((x, y) => x.score - y.score);
    const chosen = candidates[0];
    const pts = chosen.pts;
    const first = pts[0];
    const last = pts[pts.length - 1];
    const pill = placePill(pts, pillW, pillH, list, placedPills);
    results.push({
      id: r.id,
      d: roundedOrthoPath(pts, 10),
      sx: first.x, sy: first.y, tx: last.x, ty: last.y,
      kind: r.kind, cardinality: ends.label,
      startMany: ends.startMany, endMany: ends.endMany,
      fromTableKey: A.key, toTableKey: B.key,
      fromTable: r.fromTable, toTable: r.toTable, fromColumn: r.fromColumn, toColumn: r.toColumn,
      labelX: pill.x, labelY: pill.y, pillW,
      points: pts,
      blocked: chosen.blocked,
    });
  }

  return results;
}
