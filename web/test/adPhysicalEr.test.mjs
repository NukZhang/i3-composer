// 物理模型表中文名解析、ER 零重叠通道路由与 PBCADPanel 聚焦交互单测（Gitee #IL5SRM）。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import * as Vue from 'vue';
import { compileScript, parse } from 'vue/compiler-sfc';
import { buildTableCnNameMap, deriveTableRelations, resolveTableCnName } from '../src/adPhysical.js';
import { erPathHitsAnyBox, erPillRect, routeErEdges } from '../src/adErRouter.js';
import { icon } from '../src/icons.js';
import * as adSequence from '../src/adSequence.js';
import * as adErRouter from '../src/adErRouter.js';
import * as adDesign from '../src/adDesign.js';
import * as adDomainFlow from '../src/adDomainFlow.js';
import * as adWorkbench from '../src/adWorkbench.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const pbcAdPanelSource = fs.readFileSync(
  path.resolve(__dirname, '../src/components/PBCADPanel.vue'),
  'utf8',
);

test('物理表中文名解析：严格按 显式字段 → 领域实体 → comment 短名 → 词根兜底 优先级生效', () => {
  const aggregates = [
    {
      id: 'AGG-001',
      name: '空间与租户聚合',
      entities: [
        { id: 'ENT-001', name: '空间节点' },
        { id: 'ENT-002', name: '在租合同' },
      ],
    },
    {
      id: 'AGG-002',
      name: '设备台账聚合',
      entities: [
        { id: 'ENT-003', name: '设备台账' },
        { id: 'ENT-004', name: '设备分类特性模板' },
        { id: 'ENT-005', name: '设备调拨单' },
        { id: 'ENT-006', name: '设备报废单' },
      ],
    },
  ];

  // 1) 显式 cnName / displayName / label 最高优先，覆盖实体与兜底
  assert.equal(
    resolveTableCnName({ id: 'TBL-001', name: 'space_node', cnName: '自定义空间树', aggregateId: 'AGG-001', comment: '用于存储空间节点信息表' }, { aggregates }),
    '自定义空间树',
  );
  assert.equal(
    resolveTableCnName({ id: 'TBL-001', name: 'space_node', label: '园区空间主档', aggregateId: 'AGG-001' }, { aggregates }),
    '园区空间主档',
  );

  // 2) 多实体少表聚合内按语义词根精准对齐，不被编号误配（复现 pbc-2260a75b 真实场景）
  assert.equal(
    resolveTableCnName({ id: 'TBL-003', name: 'device_transfer_order', aggregateId: 'AGG-002' }, { aggregates }),
    '设备调拨单',
  );
  assert.equal(
    resolveTableCnName({ id: 'TBL-004', name: 'device_scrap_order', aggregateId: 'AGG-002' }, { aggregates }),
    '设备报废单',
  );
  assert.equal(
    resolveTableCnName({ id: 'TBL-002', name: 'lease_contract', aggregateId: 'AGG-001' }, { aggregates }),
    '在租合同',
  );

  // 3) 表自带 comment / purpose 提炼简洁中文短名（无实体匹配时）
  assert.equal(
    resolveTableCnName({ id: 'TBL-099', name: 'custom_ledger_x', comment: '用于存储电梯年度维保台账数据表，按租户隔离。' }, {}),
    '电梯年度维保台账',
  );

  // 4) 存量历史表无 cnName / comment / 聚合实体时，常见表名走精准中文兜底
  const legacyTables = [
    ['space_node', '空间节点'],
    ['lease_contract', '租赁合同'],
    ['device', '设备台账'],
    ['device_category', '设备分类'],
    ['spare_part', '备件台账'],
    ['special_equipment', '特种设备'],
    ['thing_model', '物模型'],
    ['collection_data', '采集数据'],
    ['operation_alarm', '运行告警'],
    ['alarm_rule', '告警规则'],
    ['audit_log', '审计日志'],
  ];
  const map = buildTableCnNameMap(legacyTables.map(([name], i) => ({ id: `TBL-${i + 1}`, name })));
  for (const [name, expected] of legacyTables) {
    assert.equal(map[name], expected, `存量表 ${name} 兜底中文名应为 ${expected}`);
  }

  // 5) 无法识别的冷僻表名返回空字符串，不编造
  assert.equal(resolveTableCnName({ id: 'TBL-999', name: 'qx_foobar_baz' }, {}), '');
});

test('ER 路由器（11 表 12 关系真实拓扑）：走廊轨道零重合、端口分散、自环不打架、基数胶囊零重叠且不被他线压盖', () => {
  // 还原 pbc-568187ef 3 列 11 表 12 条关系真实几何布局（列间表格净距 150px，卡间竖距 44px）
  const boxes = [
    // Col 0: AGG-001 + AGG-004
    { key: 'TBL-001', name: 'space_node', x: 98, y: 80, w: 250, h: 92 },
    { key: 'TBL-002', name: 'lease_contract', x: 98, y: 216, w: 250, h: 92 },
    { key: 'TBL-009', name: 'operation_alarm', x: 98, y: 410, w: 250, h: 92 },
    { key: 'TBL-010', name: 'alarm_rule', x: 98, y: 546, w: 250, h: 92 },
    // Col 1: AGG-002 + AGG-014
    { key: 'TBL-003', name: 'device', x: 498, y: 80, w: 250, h: 108 },
    { key: 'TBL-004', name: 'device_category', x: 498, y: 232, w: 250, h: 92 },
    { key: 'TBL-005', name: 'spare_part', x: 498, y: 368, w: 250, h: 92 },
    { key: 'TBL-006', name: 'special_equipment', x: 498, y: 504, w: 250, h: 92 },
    { key: 'TBL-030', name: 'audit_log', x: 498, y: 686, w: 250, h: 92 },
    // Col 2: AGG-003
    { key: 'TBL-007', name: 'thing_model', x: 898, y: 80, w: 250, h: 92 },
    { key: 'TBL-008', name: 'collection_data', x: 898, y: 216, w: 250, h: 92 },
  ];
  const relations = [
    { id: 'r1', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-001', fromTable: 'space_node', fromColumn: 'parent_id', toTableId: 'TBL-001', toTable: 'space_node', toColumn: 'id' },
    { id: 'r2', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-002', fromTable: 'lease_contract', fromColumn: 'space_node_id', toTableId: 'TBL-001', toTable: 'space_node', toColumn: 'id' },
    { id: 'r3', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-003', fromTable: 'device', fromColumn: 'device_category_id', toTableId: 'TBL-004', toTable: 'device_category', toColumn: 'id' },
    { id: 'r4', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-003', fromTable: 'device', fromColumn: 'space_node_id', toTableId: 'TBL-001', toTable: 'space_node', toColumn: 'id' },
    { id: 'r5', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-004', fromTable: 'device_category', fromColumn: 'parent_id', toTableId: 'TBL-004', toTable: 'device_category', toColumn: 'id' },
    { id: 'r6', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-005', fromTable: 'spare_part', fromColumn: 'device_id', toTableId: 'TBL-003', toTable: 'device', toColumn: 'id' },
    { id: 'r7', verified: true, kind: 'foreign', cardinality: '1:1', fromTableId: 'TBL-006', fromTable: 'special_equipment', fromColumn: 'device_id', toTableId: 'TBL-003', toTable: 'device', toColumn: 'id' },
    { id: 'r8', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-007', fromTable: 'thing_model', fromColumn: 'device_category_id', toTableId: 'TBL-004', toTable: 'device_category', toColumn: 'id' },
    { id: 'r9', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-008', fromTable: 'collection_data', fromColumn: 'device_id', toTableId: 'TBL-003', toTable: 'device', toColumn: 'id' },
    { id: 'r10', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-009', fromTable: 'operation_alarm', fromColumn: 'device_id', toTableId: 'TBL-003', toTable: 'device', toColumn: 'id' },
    { id: 'r11', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-009', fromTable: 'operation_alarm', fromColumn: 'alarm_rule_id', toTableId: 'TBL-010', toTable: 'alarm_rule', toColumn: 'id' },
    { id: 'r12', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-010', fromTable: 'alarm_rule', fromColumn: 'device_category_id', toTableId: 'TBL-004', toTable: 'device_category', toColumn: 'id' },
  ];

  const edges = routeErEdges(boxes, relations);
  assert.equal(edges.length, 12);

  // 1) 任意非自环边绝不穿过其他表卡片
  for (const e of edges) {
    if (e.self) continue;
    assert.equal(
      erPathHitsAnyBox(e.points, boxes, new Set([e.fromTableKey, e.toTableKey]), 2),
      false,
      `边 ${e.id} (${e.fromTable}→${e.toTable}) 不得穿过表卡片`,
    );
  }

  // 2) 任意两条边在 Y 区间有交集的竖直段必须分配不同 X 轨道（间隔 >= 14px），杜绝重叠成粗线！
  const vertSegs = [];
  for (const e of edges) {
    for (let i = 0; i + 1 < e.points.length; i++) {
      const a = e.points[i], b = e.points[i + 1];
      if (Math.abs(a.x - b.x) < 0.5 && Math.abs(b.y - a.y) > 8) {
        vertSegs.push({ edgeId: e.id, self: e.self, x: a.x, yMin: Math.min(a.y, b.y), yMax: Math.max(a.y, b.y) });
      }
    }
  }
  for (let i = 0; i < vertSegs.length; i++) {
    for (let j = i + 1; j < vertSegs.length; j++) {
      const u = vertSegs[i], v = vertSegs[j];
      if (u.edgeId === v.edgeId) continue;
      const yOverlap = Math.min(u.yMax, v.yMax) - Math.max(u.yMin, v.yMin) > 2;
      if (!yOverlap) continue;
      const dx = Math.abs(u.x - v.x);
      assert.ok(dx >= 14, `竖直段 ${u.edgeId} (x=${u.x}) 与 ${v.edgeId} (x=${v.x}) 在重叠 Y 区间间距不足：${dx}px`);
    }
  }

  // 3) 同一张表同一侧的端口（含自环与跨表端口）必须分散，间距 >= 14px
  const portsByBoxSide = new Map();
  const boxMap = new Map(boxes.map((b) => [b.key, b]));
  const recordPort = (boxKey, pt, edgeId) => {
    const b = boxMap.get(boxKey);
    let side = '';
    if (Math.abs(pt.x - b.x) < 1) side = 'left';
    else if (Math.abs(pt.x - (b.x + b.w)) < 1) side = 'right';
    else if (Math.abs(pt.y - b.y) < 1) side = 'top';
    else if (Math.abs(pt.y - (b.y + b.h)) < 1) side = 'bottom';
    const k = `${boxKey}:${side}`;
    if (!portsByBoxSide.has(k)) portsByBoxSide.set(k, []);
    portsByBoxSide.get(k).push({ coord: side === 'left' || side === 'right' ? pt.y : pt.x, edgeId });
  };
  for (const e of edges) {
    recordPort(e.fromTableKey, e.points[0], e.id);
    recordPort(e.toTableKey, e.points[e.points.length - 1], e.id);
  }
  for (const [sideKey, pts] of portsByBoxSide.entries()) {
    const sorted = [...pts].sort((a, b) => a.coord - b.coord);
    for (let i = 1; i < sorted.length; i++) {
      const gap = sorted[i].coord - sorted[i - 1].coord;
      assert.ok(gap >= 14, `端口 ${sideKey} 发生堆叠：${sorted[i - 1].edgeId}@${sorted[i - 1].coord} 与 ${sorted[i].edgeId}@${sorted[i].coord} 仅隔 ${gap}px`);
    }
  }

  // 4) space_node 自环走干净左侧（不与右侧 device→space_node 抢出口）
  const selfSpace = edges.find((e) => e.id === 'r1');
  assert.equal(selfSpace.self, true);
  assert.ok(selfSpace.points[1].x < 98, `space_node 自环应走空闲左侧而非与右侧跨表线争道，实际 x=${selfSpace.points[1].x}`);

  // 5) 全部基数胶囊彼此 0 重叠、不压表卡片、不被其他连线横穿
  const rects = edges.map((e) => ({ id: e.id, ...erPillRect(e, 18) }));
  for (let i = 0; i < rects.length; i++) {
    const a = rects[i];
    for (const b of boxes) {
      const hitBox = a.x < b.x + b.w + 2 && a.x + a.w > b.x - 2 && a.y < b.y + b.h + 2 && a.y + a.h > b.y - 2;
      assert.equal(hitBox, false, `基数胶囊 ${a.id} 不得压盖表卡片 ${b.name}`);
    }
    for (let j = i + 1; j < rects.length; j++) {
      const b = rects[j];
      const ov = a.x < b.x + b.w + 2 && a.x + a.w > b.x - 2 && a.y < b.y + b.h + 2 && a.y + a.h > b.y - 2;
      assert.equal(ov, false, `基数胶囊 ${a.id} 与 ${b.id} 不得重叠`);
    }
    // 核对不被其他边的折线段横穿
    for (const other of edges) {
      if (other.id === a.id) continue;
      const hitLine = erPathHitsAnyBox(other.points, [{ key: a.id, x: a.x, y: a.y, w: a.w, h: a.h }], new Set(), 1);
      assert.equal(hitLine, false, `基数胶囊 ${a.id} 不应被其他连线 ${other.id} 横穿`);
    }
  }
});

test('ER 路由器（2 列布局右外走廊自环 + 多条绕行竖线）：自环胶囊绝不被外走廊竖线压盖', () => {
  const boxes = [
    { key: 'TBL-001', name: 'space_node', x: 98, y: 80, w: 360, h: 92 },
    { key: 'TBL-003', name: 'device', x: 590, y: 80, w: 360, h: 108 },
    { key: 'TBL-004', name: 'device_category', x: 590, y: 232, w: 360, h: 92 },
    { key: 'TBL-005', name: 'spare_part', x: 590, y: 368, w: 360, h: 92 },
    { key: 'TBL-006', name: 'special_equipment', x: 590, y: 504, w: 360, h: 92 },
  ];
  const relations = [
    { id: 'r-cat-self', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-004', fromTable: 'device_category', fromColumn: 'parent_id', toTableId: 'TBL-004', toTable: 'device_category', toColumn: 'id' },
    { id: 'r-spare', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-005', fromTable: 'spare_part', fromColumn: 'device_id', toTableId: 'TBL-003', toTable: 'device', toColumn: 'id' },
    { id: 'r-spec', verified: true, kind: 'foreign', cardinality: '1:1', fromTableId: 'TBL-006', fromTable: 'special_equipment', fromColumn: 'device_id', toTableId: 'TBL-003', toTable: 'device', toColumn: 'id' },
  ];
  const edges = routeErEdges(boxes, relations);
  const selfEdge = edges.find((e) => e.id === 'r-cat-self');
  const selfRect = erPillRect(selfEdge, 18);
  for (const other of edges) {
    if (other.id === selfEdge.id) continue;
    const hit = erPathHitsAnyBox(other.points, [{ key: 'self-pill', ...selfRect }], new Set(), 2);
    assert.equal(hit, false, `外走廊竖线 ${other.id} 不得压盖自环胶囊：pill=${JSON.stringify(selfRect)} pts=${JSON.stringify(other.points)}`);
  }
});

function createMemoryHost() {
  class Node {
    constructor(type) {
      this.type = type;
      this.parentNode = null;
      this.childNodes = [];
    }
  }
  class ElementNode extends Node {
    constructor(tag) {
      super('element');
      this.tag = tag;
      this.props = {};
      this.listeners = {};
    }
    getAttribute(k) { return this.props[k] ?? null; }
    getBoundingClientRect() { return { left: 0, top: 0, width: 250, height: 92 }; }
    addEventListener() {}
    removeEventListener() {}
    get options() { return []; }
  }
  class TextNode extends Node {
    constructor(text) {
      super('text');
      this.text = String(text ?? '');
    }
  }
  class CommentNode extends Node {
    constructor(text) {
      super('comment');
      this.text = String(text ?? '');
    }
  }
  const renderer = Vue.createRenderer({
    createElement: (tag) => new ElementNode(tag),
    createText: (text) => new TextNode(text),
    createComment: (text) => new CommentNode(text),
    setText: (node, text) => { node.text = String(text ?? ''); },
    setElementText: (el, text) => { el.childNodes = text === '' ? [] : [new TextNode(text)]; },
    insert: (child, parent, anchor) => {
      if (child.parentNode) {
        const oldIdx = child.parentNode.childNodes.indexOf(child);
        if (oldIdx >= 0) child.parentNode.childNodes.splice(oldIdx, 1);
      }
      child.parentNode = parent;
      if (anchor) {
        const idx = parent.childNodes.indexOf(anchor);
        if (idx >= 0) { parent.childNodes.splice(idx, 0, child); return; }
      }
      parent.childNodes.push(child);
    },
    insertStaticContent: (content, parent, anchor) => {
      const node = new TextNode(content);
      node.parentNode = parent;
      if (anchor) {
        const idx = parent.childNodes.indexOf(anchor);
        if (idx >= 0) { parent.childNodes.splice(idx, 0, node); return [node, node]; }
      }
      parent.childNodes.push(node);
      return [node, node];
    },
    remove: (child) => {
      const parent = child.parentNode;
      if (!parent) return;
      const idx = parent.childNodes.indexOf(child);
      if (idx >= 0) parent.childNodes.splice(idx, 1);
      child.parentNode = null;
    },
    patchProp: (el, key, _prev, next) => {
      if (key.startsWith('on') && key.length > 2) {
        const ev = key.slice(2).toLowerCase();
        if (typeof next === 'function') el.listeners[ev] = next;
        else delete el.listeners[ev];
      } else if (next == null) {
        delete el.props[key];
      } else {
        el.props[key] = next;
      }
    },
    parentNode: (node) => node.parentNode,
    nextSibling: (node) => {
      const parent = node.parentNode;
      if (!parent) return null;
      const idx = parent.childNodes.indexOf(node);
      return idx >= 0 ? (parent.childNodes[idx + 1] || null) : null;
    },
  });
  const textOf = (node) => {
    if (!node) return '';
    if (node.type === 'text') return node.text;
    if (node.type === 'element') return node.childNodes.map(textOf).join('');
    return '';
  };
  const findAllByTestId = (node, id, out = []) => {
    if (!node || node.type !== 'element') return out;
    if (node.props['data-testid'] === id) out.push(node);
    for (const c of node.childNodes) findAllByTestId(c, id, out);
    return out;
  };
  const findByTestId = (node, id) => findAllByTestId(node, id)[0] || null;
  return { root: new ElementNode('root'), renderer, textOf, findByTestId, findAllByTestId };
}

function compileSFC(filename, source, deps = {}) {
  const { descriptor, errors } = parse(source, { filename });
  assert.equal(errors.length, 0, `${filename} 解析失败：${errors.map((e) => e.message).join('; ')}`);
  const compiled = compileScript(descriptor, {
    id: filename.replace(/[^a-zA-Z0-9]/g, '_'),
    inlineTemplate: true,
  });
  let depIndex = 0;
  const code = compiled.content
    .replace(/import\s+(\{[\s\S]*?\}|\*\s+as\s+\w+|\w+)\s+from\s+['"]([^'"]+)['"];?/g, (_m, binding, spec) => {
      const modVar = `__m${depIndex++}`;
      const lookup = `const ${modVar} = __load(${JSON.stringify(spec)});`;
      const trimmed = binding.trim();
      if (trimmed.startsWith('{')) return `${lookup}\nconst ${trimmed.replace(/\bas\b/g, ':')} = ${modVar};`;
      if (trimmed.startsWith('*')) return `${lookup}\nconst ${trimmed.replace(/^\*\s+as\s+/, '')} = ${modVar};`;
      return `${lookup}\nconst ${trimmed} = (${modVar} && 'default' in ${modVar}) ? ${modVar}.default : ${modVar};`;
    })
    .replace(/export\s+default\s+/, 'return ');
  const factory = new Function('__load', code);
  return factory((spec) => {
    if (spec === 'vue') return Vue;
    if (spec in deps) return deps[spec];
    throw new Error(`未提供测试依赖：${spec}`);
  });
}

async function flushPromises() {
  for (let i = 0; i < 6; i++) {
    await Promise.resolve();
    await Vue.nextTick();
  }
}

test('PBCADPanel 物理模型页签：展示中文表名 + 英文表名，点击卡片聚焦高亮，点击「明细 ›」打开编辑抽屉含中文名称', async () => {
  const host = createMemoryHost();
  const capturedErrors = [];
  const stubComp = Vue.defineComponent({ render: () => Vue.h('div', { class: 'stub' }) });

  const mockResponse = {
    version: 'v1.0',
    source: 'structure',
    confirmed: true,
    etag: 'etag-1',
    actions: {},
    pbcGroups: [{
      pbc: { id: 'PBC-001', name: '设备管理域' },
      aggregates: [
        { id: 'AGG-001', name: '空间与租户聚合', pbcId: 'PBC-001', entities: [{ id: 'ENT-001', name: '空间节点' }] },
        { id: 'AGG-002', name: '设备台账聚合', pbcId: 'PBC-001', entities: [{ id: 'ENT-003', name: '设备' }, { id: 'ENT-004', name: '设备分类' }] },
      ],
      tables: [
        {
          id: 'TBL-001', name: 'space_node', aggregateId: 'AGG-001', pbcId: 'PBC-001',
          columns: [{ id: 'c1', name: 'id', type: 'uuid', primaryKey: true }, { id: 'c2', name: 'parent_id', type: 'uuid' }],
          constraints: [{ id: 'fk1', name: 'fk_space_node__space_node', kind: 'foreign_key', columns: ['parent_id'], refTable: 'space_node', refColumns: ['id'], cardinality: 'N:1' }],
        },
        {
          id: 'TBL-003', name: 'device', aggregateId: 'AGG-002', pbcId: 'PBC-001',
          columns: [{ id: 'c3', name: 'id', type: 'uuid', primaryKey: true }, { id: 'c4', name: 'space_node_id', type: 'uuid' }],
          constraints: [{ id: 'fk2', name: 'fk_device__space_node', kind: 'foreign_key', columns: ['space_node_id'], refTable: 'space_node', refColumns: ['id'], cardinality: 'N:1' }],
        },
        {
          id: 'TBL-004', name: 'device_category', aggregateId: 'AGG-002', pbcId: 'PBC-001',
          columns: [{ id: 'c5', name: 'id', type: 'uuid', primaryKey: true }],
          constraints: [],
        },
      ],
      components: [],
      apis: [],
      events: [],
    }],
    design: { tables: [], aggregates: [] },
  };

  const PBCADPanel = compileSFC('PBCADPanel.vue', pbcAdPanelSource, {
    '../store.js': {
      S: Vue.reactive({
        projId: 'pf78b',
        pbcId: 'pbc-568187ef',
        tick: 0,
        stateStatus: 'ready',
        state: { pbc: 'pbc-568187ef', versions: { ad: [{ v: '1.0.1' }] } },
      }),
      refresh: async () => {},
      refreshUnit: async () => {},
      toast: () => {},
    },
    '../api.js': { api: { adDesign: async () => mockResponse } },
    '../icons.js': { icon },
    './ADSequenceDiagram.vue': { default: stubComp },
    './PBCArchGraph.vue': { default: stubComp },
    '../adSequence.js': adSequence,
    '../adErRouter.js': adErRouter,
    '../adDesign.js': adDesign,
    '../adDomainFlow.js': adDomainFlow,
    '../adWorkbench.js': adWorkbench,
  });

  const app = host.renderer.createApp(Vue.defineComponent({
    setup() {
      return () => Vue.h(PBCADPanel, { unit: 'pbc-568187ef', project: 'pf78b', initialTab: 'table' });
    },
  }));
  app.config.errorHandler = (err) => capturedErrors.push(err);

  try {
    app.mount(host.root);
    await flushPromises();
    assert.deepEqual(capturedErrors, [], `挂载不应抛错：${capturedErrors.map((e) => e.stack || e.message).join('; ')}`);

    const cards = host.findAllByTestId(host.root, 'ad-physical-table');
    assert.equal(cards.length, 3, `text=${host.textOf(host.root).slice(0, 200)}`);
    const devCard = cards.find((c) => c.props['data-table-name'] === 'device');
    const spaceCard = cards.find((c) => c.props['data-table-name'] === 'space_node');
    const catCard = cards.find((c) => c.props['data-table-name'] === 'device_category');
    assert.ok(devCard && spaceCard && catCard);

    // 验证中文表名与英文表名同时呈现
    assert.equal(host.textOf(host.findByTestId(spaceCard, 'ad-physical-table-cn')), '空间节点');
    assert.equal(host.textOf(host.findByTestId(spaceCard, 'ad-physical-table-en')), 'space_node');
    assert.equal(host.textOf(host.findByTestId(devCard, 'ad-physical-table-cn')), '设备');
    assert.equal(host.textOf(host.findByTestId(devCard, 'ad-physical-table-en')), 'device');
    assert.equal(host.textOf(host.findByTestId(catCard, 'ad-physical-table-cn')), '设备分类');

    // 点击 device 表卡片聚焦高亮：出现聚焦条，device 获得 hot，无关表 device_category 淡化
    devCard.listeners.click({ stopPropagation() {} });
    await flushPromises();
    const focusBar = host.findByTestId(host.root, 'ad-er-focus-bar');
    assert.ok(focusBar, '点击表卡片应出现聚焦提示条');
    assert.match(host.textOf(focusBar), /设备（device）/);
    assert.match(String(devCard.props.class || ''), /\bhot\b/);
    assert.match(String(catCard.props.class || ''), /\bdim\b/);

    // 点击「明细 ›」按钮打开表编辑抽屉，且包含中文名称字段与标题展示
    const detailBtn = host.findByTestId(devCard, 'ad-physical-table-detail');
    assert.ok(detailBtn, '应渲染「明细 ›」按钮');
    detailBtn.listeners.click({ stopPropagation() {} });
    await flushPromises();
    const editDrawer = host.findByTestId(host.root, 'ad-edit-drawer');
    assert.ok(editDrawer, '点击「明细 ›」应打开编辑抽屉');
    assert.match(host.textOf(editDrawer), /设备/);
    assert.ok(host.findByTestId(editDrawer, 'ad-field-cnName'), '编辑抽屉应包含中文名称输入框');

    assert.deepEqual(capturedErrors, [], `不应抛出未捕获异常：${capturedErrors.map((e) => e.message).join('; ')}`);
  } finally {
    app.unmount();
  }
});
