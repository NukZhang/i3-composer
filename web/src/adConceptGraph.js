// 整体概念模型图布局（Gitee #IL4IG5）。
// 按「单元 + 限界上下文」分区、按四色语义上色；关系名与基数从 relation.kind 拆出展示，
// 拆不出基数时明确写「基数未登记」，不凭空补。

export const CONCEPT_COLORS = [
  { value: 'role', label: '角色' },
  { value: 'party_place_thing', label: '人 / 地 / 物' },
  { value: 'description', label: '描述' },
  { value: 'moment_interval', label: '时刻 / 流程' },
];

export function conceptColorLabel(color) {
  const hit = CONCEPT_COLORS.find((c) => c.value === color);
  return hit ? hit.label : '未定色';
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
        colorCounts: { role: 0, party_place_thing: 0, description: 0, moment_interval: 0, unknown: 0 },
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
  const groups = [...byKey.values()].sort((a, b) => a.key.localeCompare(b.key));
  return { groups, relations: rels, groupOfConcept };
}

// layoutConceptGroup 给一个分区内的概念节点与内部关系算出固定坐标。
export function layoutConceptGroup(group) {
  const concepts = Array.isArray(group && group.concepts) ? group.concepts : [];
  const cols = Math.max(1, Math.min(3, concepts.length || 1));
  const nodeW = 156;
  const nodeH = 46;
  const gapX = 18;
  const gapY = 16;
  const pad = 14;
  const nodes = concepts.map((c, i) => {
    const row = Math.floor(i / cols);
    const col = i % cols;
    const x = pad + col * (nodeW + gapX);
    const y = pad + row * (nodeH + gapY);
    return {
      key: c.key, concept: c,
      x, y, w: nodeW, h: nodeH,
      cx: x + nodeW / 2, cy: y + nodeH / 2,
    };
  });
  const nodeByKey = new Map(nodes.map((n) => [n.key, n]));
  const rows = Math.max(1, Math.ceil(concepts.length / cols));
  const width = pad * 2 + cols * nodeW + Math.max(0, cols - 1) * gapX;
  const height = pad * 2 + rows * nodeH + Math.max(0, rows - 1) * gapY;
  const edges = (group && group.internalRelations ? group.internalRelations : [])
    .map((r, i) => {
      const a = nodeByKey.get(r.fromKey);
      const b = nodeByKey.get(r.toKey);
      if (!a || !b) return null;
      const meta = parseRelationKind(r.kind);
      // 从节点右/左边中点出发；同向边按序号轻微错开，避免完全重叠。
      const down = a.cy <= b.cy;
      const sx = a.cx <= b.cx ? a.x + a.w : a.x;
      const tx = a.cx <= b.cx ? b.x : b.x + b.w;
      const sy = a.cy + (down ? 6 : -6);
      const ty = b.cy + (down ? -6 : 6);
      const bend = (i % 3) * 8;
      const mx = (sx + tx) / 2;
      const my = (sy + ty) / 2 - 10 - bend;
      const d = `M ${sx} ${sy} Q ${mx} ${my} ${tx} ${ty}`;
      return {
        id: r.id || `${r.fromKey}->${r.toKey}-${i}`,
        relation: r, ...meta,
        x1: sx, y1: sy, x2: tx, y2: ty,
        labelX: Math.round(mx), labelY: Math.round(my),
        d,
      };
    })
    .filter(Boolean);
  return { width, height, nodes, edges };
}

export function conceptRelationsOf(conceptKey, relations) {
  const out = [];
  for (const r of Array.isArray(relations) ? relations : []) {
    if (r.fromKey === conceptKey) out.push({ dir: 'out', otherKey: r.toKey, otherName: r.toName || r.toKey, relation: r });
    if (r.toKey === conceptKey) out.push({ dir: 'in', otherKey: r.fromKey, otherName: r.fromName || r.fromKey, relation: r });
  }
  return out;
}
