// IL4IG5 图形视图与语义纯函数单测。
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  buildSystemGraph,
  graphEdgeAnchored,
  groupSystemEdges,
  pbcCardsIntersect,
} from '../src/adOverviewGraph.js';
import {
  conceptGroupsOf,
  layoutConceptBoard,
  layoutConceptGroup,
  parseRelationKind,
  conceptRelationsOf,
} from '../src/adConceptGraph.js';
import { deriveTableRelations } from '../src/adPhysical.js';
import {
  pbcSequenceModel,
  overviewSequenceModel,
  findMessageObject,
  traceATsFor,
  branchIsFailure,
} from '../src/adSequence.js';
import { buildPbcArchModel, layoutPbcArch } from '../src/adPbcArch.js';
import { erPathHitsAnyBox, routeErEdges } from '../src/adErRouter.js';

function sampleOverview() {
  return {
    pbcs: [
      { key: 'u1#PBC-001', name: '投放域', unit: 'u1', components: [{ id: 'CMP-001', name: '投放服务' }], datastores: [{ id: 'DST-001', name: '投放库' }], middleware: [{ id: 'MW-001', name: '事件总线' }] },
      { key: 'u1#PBC-002', name: '交易域', unit: 'u1', components: [{ id: 'CMP-002', name: '订单服务' }, { id: 'CMP-003', name: '支付服务' }], datastores: [{ id: 'DST-002', name: '交易库' }], middleware: [] },
      { key: 'u1#PBC-003', name: '履约域', unit: 'u1', components: [{ id: 'CMP-004', name: '履约服务' }], datastores: [], middleware: [] },
    ],
    entryEdges: [
      { endpoint: '小程序', providerKey: 'u1#PBC-002', method: 'POST', path: '/orders', providerName: '交易域' },
      { endpoint: '小程序', providerKey: 'u1#PBC-002', method: 'POST', path: '/refunds', providerName: '交易域' },
      { endpoint: '平台管理端', providerKey: 'u1#PBC-001', method: 'POST', path: '/leads', providerName: '投放域' },
    ],
    deps: [
      { kind: 'api', fromKey: 'u1#PBC-002', toKey: 'u1#PBC-001', label: 'GET /attribution/{id}' },
      { kind: 'api', fromKey: 'u1#PBC-002', toKey: 'u1#PBC-001', label: 'GET /x' },
      { kind: 'event', fromKey: 'u1#PBC-002', toKey: 'u1#PBC-003', label: 'trade.order.paid.v1' },
    ],
    flows: [
      { topic: 'trade.order.paid.v1', producerKey: 'u1#PBC-002', consumerKey: 'u1#PBC-003' },
      { topic: 'trade.promise.confirmed.v1', producerKey: 'u1#PBC-002', consumerKey: 'u1#PBC-003' },
    ],
  };
}

test('系统关系图：分组聚合入口/调用/事件，起终点锚定节点边界且节点不相交', () => {
  const data = sampleOverview();
  const groups = groupSystemEdges(data);
  assert.equal(groups.entries.length, 2);
  assert.equal(groups.apis.length, 1);
  assert.equal(groups.apis[0].count, 2);
  assert.equal(groups.events.length, 1);
  assert.equal(groups.events[0].count, 2);

  const layout = buildSystemGraph(data, { endpoints: ['小程序', '平台管理端'] });
  assert.equal(layout.endpointNodes.length, 2);
  assert.equal(layout.pbcNodes.length, 3);
  // 五端/域位置：端在北、PBC 在南。
  for (const ep of layout.endpointNodes) {
    for (const p of layout.pbcNodes) {
      assert.ok(ep.y + ep.h < p.y, '端应在 PBC 之上');
    }
  }
  // PBC 卡片互不相交。
  for (let i = 0; i < layout.pbcNodes.length; i++) {
    for (let j = i + 1; j < layout.pbcNodes.length; j++) {
      assert.equal(pbcCardsIntersect(layout.pbcNodes[i], layout.pbcNodes[j]), false, `卡片 ${i}/${j} 相交`);
    }
  }
  // 域内服务独立节点、资源归本域。
  const trade = layout.pbcNodes.find((n) => n.key === 'u1#PBC-002');
  assert.equal(trade.services.length, 2);
  assert.equal(trade.services[0].name, '订单服务');
  assert.equal(trade.resources.length, 1);
  const ads = layout.pbcNodes.find((n) => n.key === 'u1#PBC-001');
  assert.equal(ads.resources.length, 2);

  // 每条边两端都锚定对应节点矩形边界，且方向数据正确。
  for (const e of layout.edges) {
    assert.equal(graphEdgeAnchored(e, layout), true, `边未锚定：${e.id}`);
  }
  const api = layout.edges.find((e) => e.kind === 'api');
  assert.equal(api.from, 'u1#PBC-002');
  assert.equal(api.to, 'u1#PBC-001');
  assert.equal(api.fromName, '交易域');
  assert.equal(api.toName, '投放域');
  const ev = layout.edges.find((e) => e.kind === 'event');
  assert.equal(ev.from, 'u1#PBC-002');
  assert.equal(ev.to, 'u1#PBC-003');
  assert.equal(ev.labels.includes('trade.order.paid.v1'), true);
  // 调用与事件边分属不同 kind/样式。
  assert.notEqual(api.kind, ev.kind);
  // 全部边数据都不穿卡片：边起点/终点在卡片外边界，入口边停留在两行之间。
  for (const e of layout.edges) {
    if (e.kind === 'entry') {
      assert.ok(e.y1 < e.y2, '入口边应自上而下');
    }
  }
});

test('PBC 双向调用与多消费事件各自保留独立边', () => {
  const data = {
    pbcs: [{ key: 'a', name: '甲' }, { key: 'b', name: '乙' }],
    entryEdges: [],
    deps: [
      { kind: 'api', fromKey: 'a', toKey: 'b', label: 'GET /b' },
      { kind: 'api', fromKey: 'b', toKey: 'a', label: 'GET /a' },
    ],
    flows: [
      { topic: 't1', producerKey: 'a', consumerKey: 'b' },
      { topic: 't2', producerKey: 'b', consumerKey: 'a' },
    ],
  };
  const groups = groupSystemEdges(data);
  assert.equal(groups.apis.length, 2);
  assert.equal(groups.events.length, 2);
  const layout = buildSystemGraph(data);
  assert.equal(layout.edges.filter((e) => e.kind === 'api').length, 2);
  assert.equal(layout.edges.filter((e) => e.kind === 'event').length, 2);
  // 正反方向的边分配不同泳道或不同端点，不叠成一条。
  const apiEdges = layout.edges.filter((e) => e.kind === 'api');
  assert.notEqual(apiEdges[0].d, apiEdges[1].d);
  for (const e of layout.edges) assert.equal(graphEdgeAnchored(e, layout), true);
});

test('概念图：四色语义、限界上下文分区、关系名与基数拆分、关联对象可查', () => {
  const concepts = [
    { key: 'u#CON-1', id: 'CON-1', name: '客户', color: 'role', contextId: 'CTX-1', contextName: '交易上下文', unit: 'u', unitName: '交易域', definition: '客户定义' },
    { key: 'u#CON-2', id: 'CON-2', name: '订单', color: 'moment_interval', contextId: 'CTX-1', contextName: '交易上下文', unit: 'u', unitName: '交易域' },
    { key: 'u#CON-3', id: 'CON-3', name: '投放渠道', color: 'party_place_thing', contextId: 'CTX-2', contextName: '投放上下文', unit: 'u', unitName: '投放域' },
  ];
  const relations = [
    { id: 'R1', fromKey: 'u#CON-1', toKey: 'u#CON-2', fromName: '客户', toName: '订单', kind: '提交 · 1:N' },
    { id: 'R2', fromKey: 'u#CON-3', toKey: 'u#CON-1', fromName: '投放渠道', toName: '客户', kind: '获取 · N:M' },
  ];
  const parsed = parseRelationKind('提交 · 1:N');
  assert.equal(parsed.name, '提交');
  assert.equal(parsed.cardinality, '1:N');
  assert.equal(parseRelationKind('处理').cardinality, '基数未登记');
  const model = conceptGroupsOf(concepts, relations);
  assert.equal(model.groups.length, 2);
  const trade = model.groups.find((g) => g.contextName === '交易上下文');
  assert.equal(trade.concepts.length, 2);
  assert.equal(trade.colorCounts.role, 1);
  assert.equal(trade.colorCounts.moment_interval, 1);
  assert.equal(trade.internalRelations.length, 1);
  assert.equal(trade.crossRelations.length, 1);
  const layout = layoutConceptGroup(trade);
  assert.equal(layout.nodes.length, 2);
  assert.equal(layout.edges.length, 1);
  assert.equal(layout.edges[0].cardinality, '1:N');
  const related = conceptRelationsOf('u#CON-1', relations);
  assert.equal(related.length, 2);
  assert.ok(related.some((x) => x.otherName === '订单' && x.dir === 'out'));
  assert.ok(related.some((x) => x.otherName === '投放渠道' && x.dir === 'in'));
});

test('物理模型 ER：核验列证据得到 sales_order_item.order_id → sales_order.id N:1，缺证据标待补，跨域标逻辑引用', () => {
  const tables = [
    {
      id: 'TBL-1', name: 'sales_order', aggregateId: 'A1', columns: [
        { id: 'c1', name: 'id', type: 'bigint', primaryKey: true },
        { id: 'c2', name: 'customer_id', type: 'bigint' },
      ], constraints: [{ id: 'pk1', name: 'pk_sales_order', kind: 'primary' }],
    },
    {
      id: 'TBL-2', name: 'sales_order_item', aggregateId: 'A2', columns: [
        { id: 'c3', name: 'id', type: 'bigint', primaryKey: true },
        { id: 'c4', name: 'order_id', type: 'bigint' },
      ],
      constraints: [{ id: 'fk1', name: 'fk_sales_order_item__sales_order', kind: 'foreign' }],
    },
    {
      id: 'TBL-3', name: 'lost_table', aggregateId: 'A2', columns: [{ id: 'c5', name: 'id', type: 'bigint', primaryKey: true }],
      constraints: [{ id: 'fk2', name: 'fk_lost_table__ghost_table', kind: 'foreign' }],
    },
  ];
  const rels = deriveTableRelations(tables);
  const mo = rels.find((r) => r.fromTable === 'sales_order_item' && r.toTable === 'sales_order');
  assert.ok(mo, JSON.stringify(rels));
  assert.equal(mo.fromColumn, 'order_id');
  assert.equal(mo.toColumn, 'id');
  assert.equal(mo.kind, 'foreign');
  assert.equal(mo.cardinality, 'N:1');
  assert.equal(mo.verified, true);
  const pending = rels.find((r) => r.fromTable === 'lost_table');
  assert.ok(pending);
  assert.equal(pending.kind, 'pending');
  assert.equal(pending.cardinality, '待补');
  assert.equal(pending.verified, false);
  assert.ok(pending.missing.length > 0);
  // 跨 PBC 表：标逻辑引用而不是跨库外键。
  const otherPbcTables = [...tables, {
    id: 'TBL-9', name: 'other_table', aggregateId: 'A9', columns: [{ id: 'c9', name: 'id', type: 'bigint', primaryKey: true }],
  }];
  const cross = deriveTableRelations([{
    id: 'TBL-8', name: 'cross_ref', aggregateId: 'A8', columns: [
      { id: 'c8', name: 'id', type: 'bigint', primaryKey: true },
      { id: 'c9', name: 'other_table_id', type: 'bigint' },
    ],
    constraints: [{ id: 'fk8', name: 'fk_cross_ref__other_table', kind: 'foreign' }],
  }], otherPbcTables);
  assert.equal(cross[0].kind, 'logical');
  assert.equal(cross[0].logical, true);
  assert.equal(cross[0].verified, true);
});

test('时序图：同步/异步、失败分支、契约引用与可追溯 AT；缺映射提示不补造', () => {
  const design = {
    components: [{ id: 'CMP-1', name: '订单服务' }, { id: 'CMP-2', name: '支付服务' }],
    actors: [{ id: 'ACT-1', name: '客户' }],
    datastores: [{ id: 'DST-1', name: '交易库' }],
    middleware: [{ id: 'MW-1', name: '事件总线' }],
    apis: [{ id: 'API-1', name: '创建订单', method: 'POST', path: '/orders' }],
    events: [{ id: 'EVT-1', name: '支付确认', topic: 'trade.payment.confirmed.v1' }],
    acceptanceScenarios: [{ id: 'AT-201', name: '重复支付只记一次账' }, { id: 'AT-202', name: '超时拒绝' }],
    traceLinks: [
      { fromType: 'acceptanceScenario', fromId: 'AT-201', toType: 'api', toId: 'API-1' },
      { fromType: 'acceptanceScenario', fromId: 'AT-202', toType: 'aggregate', toId: 'AGG-1' },
      { fromType: 'event', fromId: 'EVT-1', toType: 'aggregate', toId: 'AGG-1' },
    ],
  };
  const seq = {
    id: 'PSEQ-1', name: '下单与支付', pbcId: 'PBC-1',
    messages: [
      { id: 'm1', from: 'ACT-1', to: 'CMP-1', kind: 'sync', ref: 'POST /orders' },
      { id: 'm2', from: 'CMP-2', to: 'CMP-1', kind: 'async', ref: 'trade.payment.confirmed.v1' },
      { id: 'm3', from: 'CMP-1', to: 'ACT-1', kind: 'sync', ref: 'POST /orders', branch: '保护分支 · 重复支付通知只记一次账' },
      { id: 'm4', from: 'CMP-1', to: 'MW-1', kind: 'async', ref: 'unknown.event.v1' },
    ],
  };
  const model = pbcSequenceModel(seq, { design });
  assert.equal(model.participants.length, 4);
  assert.equal(model.messages[0].fromName, '客户');
  assert.equal(model.messages[0].toName, '订单服务');
  assert.equal(model.messages[0].objectId, 'API-1');
  assert.deepEqual(model.messages[0].ats.map((a) => a.id), ['AT-201']);
  assert.equal(model.messages[1].objectType, 'event');
  assert.equal(model.messages[1].kind, 'async');
  assert.deepEqual(model.messages[1].ats.map((a) => a.id), ['AT-202'], '事件应沿 event→aggregate 找到 AT');
  assert.equal(model.messages[2].failureBranch, true);
  assert.equal(branchIsFailure('保护分支 · 重复支付通知只记一次账'), true);
  assert.equal(branchIsFailure('成功'), false);
  assert.equal(model.messages[3].missing, true);
  assert.equal(model.messages[3].ats.length, 0);
  assert.match(model.messages[3].missingReason, /找不到引用/);
  assert.equal(model.missingCount, 1);
  // 整体 AD 服务端详情渲染为同一模型。
  const ovModel = overviewSequenceModel({
    names: { ACT: '客户', SVC: '订单服务' },
    messages: [{ id: 'm1', from: 'ACT', to: 'SVC', kind: 'sync', ref: 'POST /orders', branch: '拒绝' }],
    details: [{ index: 0, messageId: 'm1', ref: 'POST /orders', objectType: 'api', objectId: 'API-1', objectName: '创建订单', ats: [{ id: 'AT-1', name: '创建订单' }] }],
  });
  assert.equal(ovModel.messages[0].fromName, '客户');
  assert.equal(ovModel.messages[0].failureBranch, true);
  assert.equal(ovModel.messages[0].ats[0].id, 'AT-1');
  assert.equal(findMessageObject(design, 'nope').missing, true);
  assert.equal(traceATsFor(design, 'api', 'API-1')[0].id, 'AT-201');
});

test('概念图：域数量超过 5 时按 3 列网格顺延，分组不重叠且事件面板不与分组抢位', () => {
  const concepts = [];
  const relations = [];
  for (let i = 1; i <= 6; i++) {
    concepts.push({ key: `u#CON-${i}`, id: `CON-${i}`, name: `对象${i}`, color: 'description', contextId: `CTX-${i}`, contextName: `上下文${i}`, unit: 'u', unitName: `域${i}` });
  }
  relations.push({ id: 'R1', fromKey: 'u#CON-1', toKey: 'u#CON-2', fromName: '对象1', toName: '对象2', kind: '使用 · 1:N' });
  const { groups, flowPanel } = layoutConceptBoard(concepts, relations, {
    flows: [{ producerKey: 'u#PBC-1', consumerKey: 'u#PBC-2', topic: 't', producerName: '域1', consumerName: '域2' }],
    pbcs: concepts.map((c, i) => ({ key: `u#PBC-${i + 1}`, unit: 'u', contextId: c.contextId, name: c.unitName })),
  });
  assert.equal(groups.length, 6, '六个上下文都得到分组');
  const key = (g) => g.col + ',' + g.row;
  assert.equal(new Set(groups.map(key)).size, groups.length, '分组槽位唯一');
  for (let i = 0; i < groups.length; i++) {
    for (let j = i + 1; j < groups.length; j++) {
      const a = groups[i], b = groups[j];
      const overlap = !(a.x + a.w <= b.x + 1 || b.x + b.w <= a.x + 1 || a.y + a.h <= b.y + 1 || b.y + b.h <= a.y + 1);
      assert.equal(overlap, false, `${a.unitName} 与 ${b.unitName} 不应重叠`);
    }
  }
  const panelHit = groups.some((g) => flowPanel && !(g.x + g.w <= flowPanel.x + 1 || flowPanel.x + flowPanel.w <= g.x + 1 || g.y + g.h <= flowPanel.y + 1 || flowPanel.y + flowPanel.h <= g.y + 1));
  assert.equal(panelHit, false, '跨域事件面板不应压住任何域分组');
  assert.ok(flowPanel.y > Math.max(...groups.map((g) => g.y)), '多域时事件面板排在分组下方');
});

test('时序图末列自调用不裁剪右边缘且参与者框完全落在画布内', () => {
  const design = {
    components: [{ id: 'CMP-1', name: '空间租户服务' }],
    actors: [{ id: 'ACT-1', name: '使用方' }],
    apis: [{ id: 'API-1', name: '创建空间', method: 'POST', path: '/api/space' }],
  };
  const seq = {
    id: 'SSEQ-1', name: '空间登记',
    messages: [
      { id: 'm1', from: 'ACT-1', to: 'CMP-1', kind: 'sync', ref: 'POST /api/space' },
      { id: 'm2', from: 'CMP-1', to: 'CMP-1', kind: 'async', ref: 'POST /api/space', branch: '登记租赁合同' },
    ],
  };
  const model = pbcSequenceModel(seq, { design });
  for (const p of model.participants) {
    assert.ok(p.x >= 0, `参与者 ${p.name} 左边界不应越界：${p.x}`);
    assert.ok(p.x + p.w <= model.width, `参与者 ${p.name} 右边界不应越界：${p.x + p.w} > ${model.width}`);
  }
  const selfMsg = model.messages[1];
  assert.equal(selfMsg.self, true);
  assert.ok(selfMsg.x1 + 160 <= model.width, `末列自调用右侧应留足标注宽度：x1=${selfMsg.x1} width=${model.width}`);
  assert.ok(selfMsg.y - model.messages[0].y >= 55, '带映射标注的消息应动态拉高行距避免叠行');
});

test('PBC 架构图：南北向仅放端/角色在边界上方，主数据同步等外部系统与 PBC 放东西向左右两侧（#IL57G6 / #IL58CT）', () => {
  const view = {
    unit: 'u-iot',
    pbcGroups: [{
      pbc: { id: 'PBC-001', name: '设备与物联域' },
      components: [{ id: 'CMP-001', name: '设备与物联服务', type: 'service', port: 8081 }],
      datastores: [{ id: 'DST-001', name: '设备与物联库' }],
      middleware: [{ id: 'MW-001', name: '事件总线' }],
      events: [],
    }],
    apis: {
      northSouth: [
        { id: 'API-011', name: '维护空间与设备台账', method: 'POST', path: '/api/v1/spaces', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-012'] },
      ],
      eastWest: [
        { id: 'API-01', name: '同步设备主数据', method: 'POST', path: '/api/v1/devices/sync', direction: 'east_west', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-011'] },
        { id: 'API-02', name: '查询空间与设备', method: 'GET', path: '/api/v1/spaces', direction: 'east_west', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['PBC-002'] },
      ],
    },
    design: {
      actors: [
        { id: 'ACT-011', name: 'SAP PM 主数据系统', kind: 'system' },
        { id: 'ACT-012', name: '管理工作台', kind: 'system' },
      ],
    },
    project: {
      pbcKeys: { 'PBC-001': 'u-iot#PBC-001' },
      inboundApis: [{ apiId: 'API-02', fromKey: 'u-maint#PBC-002', fromName: '维护与安全域', method: 'GET', path: '/api/v1/spaces' }],
      outboundApis: [{ apiId: 'API-99', toKey: 'u-base#PBC-009', toName: '平台底座', method: 'GET', path: '/api/v1/tenants', label: '校验租户' }],
    },
  };
  const model = buildPbcArchModel(view, 'PBC-001');
  const layout = layoutPbcArch(model);
  assert.equal(layout.northNodes.length, 1);
  assert.equal(layout.northNodes[0].name, '管理工作台');
  assert.equal(layout.westNodes.length, 2);
  const sapNode = layout.westNodes.find((n) => n.name === 'SAP PM 主数据系统');
  assert.ok(sapNode && sapNode.kind === 'system', 'SAP 主数据系统应归入西侧东西向外部系统节点');
  assert.equal(layout.eastNodes.length, 1);
  // 南北向调用端在 PBC 边界正上方。
  assert.ok(layout.northNodes[0].y + layout.northNodes[0].h < layout.boundary.y, '南北向端应在 PBC 边界正上方');
  // 东西向上游 PBC 与外部集成系统在西侧（左），下游 PBC 在东侧（右）。
  for (const w of layout.westNodes) {
    assert.ok(w.x + w.w < layout.boundary.x, '西侧东西向节点应在边界左侧');
  }
  assert.ok(layout.eastNodes[0].x > layout.boundary.x + layout.boundary.w, '下游依赖方 PBC 应在东侧');
  // 南北向边自上而下，东西向边水平流向（按节点汇总为 API · N）。
  const northEdge = layout.edges.find((e) => e.kind === 'api' && e.channel === 'north');
  const sapEdge = layout.edges.find((e) => e.kind === 'api' && e.channel === 'east' && e.fromName === 'SAP PM 主数据系统');
  const inEdge = layout.edges.find((e) => e.kind === 'api' && e.directionKind === 'east-in' && e.fromName === '维护与安全域');
  const outEdge = layout.edges.find((e) => e.kind === 'api' && e.directionKind === 'east-out');
  assert.ok(northEdge && northEdge.label === 'API · 1' && northEdge.sy < northEdge.ty, '南北向汇总连线应自上而下进入边界');
  assert.ok(sapEdge && sapEdge.label === 'API · 1' && sapEdge.sx < sapEdge.tx, '主数据同步汇总连线应从西侧水平向右连入');
  assert.ok(inEdge && inEdge.label === 'API · 1' && inEdge.sx < inEdge.tx, '西侧上游 PBC 汇总连线应水平向右连入');
  assert.ok(outEdge && outEdge.label === 'API · 1' && outEdge.sx < outEdge.tx, '东侧下游 PBC 汇总连线应水平向右连出');
});

test('系统上下文图：东西向外部集成系统独立排在 PBC 左侧，不混入顶部南北向端行（#IL58CT）', () => {
  const data = {
    pbcs: [
      { key: 'u1#PBC-001', id: 'PBC-001', name: '设备与物联域', components: [{ id: 'CMP-1', name: '设备服务' }], datastores: [{ id: 'DST-1', name: '设备库' }], middleware: [] },
      { key: 'u2#PBC-002', id: 'PBC-002', name: '维护与安全域', components: [{ id: 'CMP-2', name: '运维服务' }], datastores: [{ id: 'DST-2', name: '运维库' }], middleware: [] },
    ],
    entryEdges: [
      { endpoint: '管理工作台', providerKey: 'u1#PBC-001', method: 'POST', path: '/api/v1/spaces', direction: 'north_south' },
      { endpoint: 'SAP PM 主数据系统', providerKey: 'u1#PBC-001', method: 'POST', path: '/api/v1/devices/sync', direction: 'east_west' },
    ],
    deps: [{ kind: 'api', fromKey: 'u2#PBC-002', toKey: 'u1#PBC-001', label: 'GET /api/v1/spaces' }],
    flows: [],
  };
  const layout = buildSystemGraph(data, { endpoints: ['管理工作台'] });
  assert.deepEqual(layout.endpointNodes.map((n) => n.name), ['管理工作台']);
  assert.deepEqual(layout.externalNodes.map((n) => n.name), ['SAP PM 主数据系统']);
  const sap = layout.externalNodes[0];
  const pbc0 = layout.pbcNodes[0];
  assert.ok(sap.x + sap.w < pbc0.x, '外部系统节点应在最左 PBC 左侧');
  assert.ok(sap.y >= layout.pbcY && sap.y + sap.h <= layout.pbcY + layout.cardH, '外部系统节点应与 PBC 行对齐而非顶部南北向行');
  const extEdge = layout.edges.find((e) => e.external);
  assert.ok(extEdge && extEdge.kind === 'api' && extEdge.x1 < extEdge.x2, '外部系统应通过东西向边水平连入目标 PBC');
  for (const e of layout.edges) {
    assert.ok(graphEdgeAnchored(e, layout), `边 ${e.id} 必须锚定在起终点边界`);
  }
});

test('概念图：自适应紧凑尺寸不拉空单概念卡、>5 上下文无空洞，跨上下文边直连真实概念节点（#IL58MJ）', () => {
  const concepts = [
    ...Array.from({ length: 7 }, (_, i) => ({
      key: `u1#CON-A${i + 1}`, id: `CON-A${i + 1}`, name: `资产${i + 1}`, color: 'party_place_thing',
      contextId: 'CTX-1', contextName: '空间与资产上下文', unit: 'u1', unitName: '设备与物联域',
    })),
    { key: 'u1#CON-B1', id: 'CON-B1', name: '物模型', color: 'description', contextId: 'CTX-2', contextName: '物联接入上下文', unit: 'u1', unitName: '设备与物联域' },
    { key: 'u1#CON-B2', id: 'CON-B2', name: '遥测数据', color: 'moment_interval', contextId: 'CTX-2', contextName: '物联接入上下文', unit: 'u1', unitName: '设备与物联域' },
    { key: 'u1#CON-C1', id: 'CON-C1', name: '运行告警', color: 'moment_interval', contextId: 'CTX-3', contextName: '告警上下文', unit: 'u1', unitName: '设备与物联域' },
    { key: 'u2#CON-D1', id: 'CON-D1', name: '维修工单', color: 'moment_interval', contextId: 'CTX-4', contextName: '工单上下文', unit: 'u2', unitName: '维护与安全域' },
    { key: 'u2#CON-E1', id: 'CON-E1', name: '隐患', color: 'moment_interval', contextId: 'CTX-5', contextName: '巡检隐患上下文', unit: 'u2', unitName: '维护与安全域' },
    { key: 'u3#CON-F1', id: 'CON-F1', name: '能耗数据', color: 'moment_interval', contextId: 'CTX-6', contextName: '计量能耗上下文', unit: 'u3', unitName: '能碳管理域' },
    { key: 'u3#CON-G1', id: 'CON-G1', name: '租户账单', color: 'moment_interval', contextId: 'CTX-7', contextName: '账单碳核算上下文', unit: 'u3', unitName: '能碳管理域' },
  ];
  const relations = [
    { id: 'R1', fromKey: 'u1#CON-A7', toKey: 'u1#CON-B1', fromName: '资产7', toName: '物模型', kind: 'described_by' },
    { id: 'R2', fromKey: 'u1#CON-B2', toKey: 'u1#CON-C1', fromName: '遥测数据', toName: '运行告警', kind: 'triggers' },
    { id: 'R3', fromKey: 'u1#CON-C1', toKey: 'u2#CON-D1', fromName: '运行告警', toName: '维修工单', kind: 'triggers' },
    { id: 'R4', fromKey: 'u3#CON-F1', toKey: 'u3#CON-G1', fromName: '能耗数据', toName: '租户账单', kind: 'supports' },
  ];
  const board = layoutConceptBoard(concepts, relations, {
    flows: [{ producerKey: 'u1#PBC-1', consumerKey: 'u2#PBC-2', topic: 'alarm.raised', producerName: '设备域', consumerName: '维护域' }],
    pbcs: [
      { key: 'u1#PBC-1', unit: 'u1', contextId: 'CTX-1', name: '设备与物联域' },
      { key: 'u2#PBC-2', unit: 'u2', contextId: 'CTX-4', name: '维护与安全域' },
      { key: 'u3#PBC-3', unit: 'u3', contextId: 'CTX-6', name: '能碳管理域' },
    ],
  });
  const gBig = board.groups.find((g) => g.contextId === 'CTX-1');
  const gSingle = board.groups.find((g) => g.contextId === 'CTX-3');
  assert.ok(gSingle.h < gBig.h, `单概念卡片不应被 7 概念卡片拉高：single=${gSingle.h}, big=${gBig.h}`);
  assert.ok(gSingle.w < gBig.w, `单概念卡片宽度应紧凑缩小：single=${gSingle.w}, big=${gBig.w}`);
  // 第二行第一列不应出现空洞：row 1 必须存在 col=0 的分组。
  assert.ok(board.groups.some((g) => g.row === 1 && g.col === 0), '超过 5 个上下文时第 2 行第 1 列不得留白空洞');
  // 跨上下文边必须从真实起点概念边界出发、落到真实终点概念边界，且不退化成 14px 短钩。
  assert.equal(board.crossEdges.length, 4);
  for (const e of board.crossEdges) {
    const a = board.nodeByKey.get(e.fromConceptKey);
    const b = board.nodeByKey.get(e.toConceptKey);
    assert.ok(a && b, '跨上下文边必须绑定真实概念节点');
    const onRect = (n, x, y) => x >= n.x - 1 && x <= n.x + n.w + 1 && y >= n.y - 1 && y <= n.y + n.h + 1;
    assert.ok(onRect(a, e.x1, e.y1), `${e.id} 起点必须落在起点概念节点边界上`);
    assert.ok(onRect(b, e.x2, e.y2), `${e.id} 终点必须落在终点概念节点边界上`);
    assert.ok(Math.hypot(e.x2 - e.x1, e.y2 - e.y1) > 40, `${e.id} 跨上下文连线应具备清晰跨度而非压缩短钩`);
  }
});

test('物理模型 ER 零遮挡路由：同列跨表绕外走廊不穿中间表、跨多列不穿中间列卡片且胶囊互不重叠（#IL58PJ）', () => {
  // 还原设备与物联域 3 列 5 表布局：左列 3 张表（space_asset / lease_contract / device），中列 telemetry_data，右列 alarm。
  const boxes = [
    { key: 'TBL-001', name: 'space_asset', x: 60, y: 60, w: 220, h: 76 },
    { key: 'TBL-002', name: 'lease_contract', x: 60, y: 170, w: 220, h: 76 },
    { key: 'TBL-003', name: 'device', x: 60, y: 280, w: 220, h: 76 },
    { key: 'TBL-004', name: 'telemetry_data', x: 360, y: 60, w: 220, h: 76 },
    { key: 'TBL-005', name: 'alarm', x: 660, y: 60, w: 220, h: 76 },
  ];
  const relations = [
    { id: 'r-self', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-001', fromTable: 'space_asset', fromColumn: 'parent_id', toTableId: 'TBL-001', toTable: 'space_asset', toColumn: 'id' },
    { id: 'r-lease', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-002', fromTable: 'lease_contract', fromColumn: 'space_asset_id', toTableId: 'TBL-001', toTable: 'space_asset', toColumn: 'id' },
    { id: 'r-dev', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-003', fromTable: 'device', fromColumn: 'space_asset_id', toTableId: 'TBL-001', toTable: 'space_asset', toColumn: 'id' },
    { id: 'r-tel', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-004', fromTable: 'telemetry_data', fromColumn: 'device_id', toTableId: 'TBL-003', toTable: 'device', toColumn: 'id' },
    { id: 'r-alarm', verified: true, kind: 'foreign', cardinality: 'N:1', fromTableId: 'TBL-005', fromTable: 'alarm', fromColumn: 'device_id', toTableId: 'TBL-003', toTable: 'device', toColumn: 'id' },
  ];
  const edges = routeErEdges(boxes, relations);
  assert.equal(edges.length, 5);
  for (const e of edges) {
    if (e.self) continue;
    const hit = erPathHitsAnyBox(e.points, boxes, new Set([e.fromTableKey, e.toTableKey]), 2);
    assert.equal(hit, false, `ER 边 ${e.id}（${e.fromTable}→${e.toTable}）不得穿过任何其他表卡片：${JSON.stringify(e.points)}`);
  }
  // 核对 device -> space_asset 绕到了左列外侧，而非穿过 lease_contract。
  const devEdge = edges.find((e) => e.id === 'r-dev');
  assert.ok(devEdge.points.some((p) => p.x < 55 || p.x > 285), '同列跨表必须沿列外侧走廊绕行');
  // 核对基数胶囊彼此不重叠，也不压住任何表卡片。
  const pills = edges.map((e) => ({ id: e.id, x: e.labelX - e.pillW / 2, y: e.labelY - 9, w: e.pillW, h: 18 }));
  for (let i = 0; i < pills.length; i++) {
    for (let j = i + 1; j < pills.length; j++) {
      const a = pills[i], b = pills[j];
      const ov = a.x < b.x + b.w && a.x + a.w > b.x && a.y < b.y + b.h && a.y + a.h > b.y;
      assert.equal(ov, false, `基数胶囊 ${a.id} 与 ${b.id} 不应重叠`);
    }
  }
});
