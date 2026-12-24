// 整体 AD / PBC AD 展示层纯函数单测（Gitee #IL4HNO）。
// 运行：node --test web/test/adWorkbench.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  activePBCGroup,
  aggregateTrace,
  apiDetailRows,
  apiList,
  designCheckRows,
  domainModel,
  eventDetailRows,
  eventList,
  filterDomainEdges,
  overviewGraph,
  overviewSummary,
  pbcArchitecture,
  pbcGroupsOf,
  physicalModel,
  sequenceList,
  sourceText,
} from '../src/adWorkbench.js';

function designView() {
  const design = {
    pbcs: [
      { id: 'PBC-001', name: '报修受理', responsibility: '受理报修' },
      { id: 'PBC-002', name: '派单调度', responsibility: '派单' },
    ],
    components: [
      { id: 'CMP-001', name: '报修服务', ownerPbcId: 'PBC-001', port: 8080 },
      { id: 'CMP-002', name: '调度服务', ownerPbcId: 'PBC-002' },
    ],
    aggregates: [
      {
        id: 'AGG-001', name: '报修单', root: '报修单', pbcId: 'PBC-001',
        entities: [
          { id: 'ENT-001', name: '报修单', fields: [{ name: 'id', type: 'bigint' }] },
          { id: 'ENT-002', name: '报修明细', fields: [{ name: 'orderId', type: 'bigint' }] },
        ],
        valueObjects: [{ id: 'VO-001', name: '地址' }],
        commands: [{ id: 'CMD-001', name: '提交报修' }],
        invariants: [{ id: 'INV-001', statement: '必须填写地址' }],
        stateMachine: [{ id: 'ST-001', from: 'draft', to: 'submitted' }],
        domainEvents: [{ id: 'DEV-001', name: '报修已提交', topic: 'repair.submitted' }],
      },
      {
        id: 'AGG-002', name: '派单', root: '派单', pbcId: 'PBC-002',
        entities: [{ id: 'ENT-003', name: '派单', fields: [{ name: 'id', type: 'bigint' }] }],
        domainEvents: [{ id: 'DEV-002', name: '派单完成', topic: 'repair.dispatched' }],
      },
      {
        id: 'AGG-003', name: 'Order', root: 'Order', pbcId: 'PBC-001',
        entities: [{ id: 'ENT-004', name: 'Order', fields: [{ name: 'id', type: 'bigint' }] }],
      },
    ],
    tables: [
      { id: 'TBL-001', name: 'repair_order', aggregateId: 'AGG-001', pbcId: 'PBC-001', columns: [{ id: 'COL-001', name: 'id', type: 'bigint', primaryKey: true }], indexes: [{ id: 'IDX-001', name: 'idx_missing', columns: ['state'] }] },
      { id: 'TBL-002', name: 'dispatch_order', aggregateId: 'AGG-002', pbcId: 'PBC-002', columns: [] },
    ],
    apis: [
      { id: 'API-001', name: '提交报修', method: 'POST', path: '/api/repair/submit', direction: 'north_south', providerPbcId: 'PBC-001', consumers: ['承包商'], request: '{"id":"string"}', response: '{"ok":"boolean"}', errors: [{ code: '400', meaning: 'bad' }] },
      { id: 'API-002', name: '取待派单', method: 'GET', path: '/api/dispatch/pending', direction: 'east_west', providerPbcId: 'PBC-002', consumers: ['PBC-001'], request: 'q', response: 'r', schema: 'openapi#x' },
      { id: 'API-003', name: '未知方向', method: 'GET', path: '/api/x', providerPbcId: 'PBC-001' },
    ],
    events: [
      { id: 'EVT-001', topic: 'repair.submitted', direction: 'pub', producerPbcId: 'PBC-001', consumers: ['PBC-002'], payload: 'id' },
      { id: 'EVT-002', topic: 'repair.dispatched', direction: 'pub', producerPbcId: 'PBC-002', payload: 'id' },
      { id: 'EVT-003', topic: 'repair.ghost', direction: 'sub', consumers: ['PBC-001'], payload: 'id' },
      { id: 'EVT-004', topic: 'repair.unlabeled', producerPbcId: 'PBC-001' },
    ],
    datastores: [{ id: 'DST-001', name: '报修库', ownerPbcId: 'PBC-001' }],
    middleware: [{ id: 'MW-001', name: '事件总线', ownerPbcId: 'PBC-001' }],
    pbcSequences: [{ id: 'PSEQ-001', name: '报修提交', pbcId: 'PBC-001', messages: [{ id: 'MSG-001', from: 'CMP-001', to: 'DST-001', kind: 'sync', ref: 'POST /api/repair/submit' }] }],
    traceLinks: [
      { fromType: 'acceptanceScenario', fromId: 'AT-001', toType: 'aggregate', toId: 'AGG-001' },
      { fromType: 'acceptanceScenario', fromId: 'AT-001', toType: 'table', toId: 'TBL-001' },
    ],
    acceptanceScenarios: [{ id: 'AT-001', name: '重复提交被拒绝' }],
  };
  const pbcGroups = design.pbcs.map((p) => ({
    pbc: { ...p, aggregateCount: design.aggregates.filter((a) => a.pbcId === p.id).length, tableCount: design.tables.filter((t) => t.pbcId === p.id).length, apiCount: design.apis.filter((a) => a.providerPbcId === p.id).length, eventCount: design.events.filter((e) => e.producerPbcId === p.id || (e.consumers || []).includes(p.id)).length },
    components: design.components.filter((c) => c.ownerPbcId === p.id),
    aggregates: design.aggregates.filter((a) => a.pbcId === p.id),
    tables: design.tables.filter((t) => t.pbcId === p.id),
    apis: design.apis.filter((a) => a.providerPbcId === p.id),
    events: design.events.filter((e) => e.producerPbcId === p.id || (e.consumers || []).includes(p.id)),
    datastores: design.datastores.filter((d) => d.ownerPbcId === p.id),
    middleware: design.middleware.filter((m) => m.ownerPbcId === p.id),
    sequences: design.pbcSequences.filter((s) => s.pbcId === p.id),
  }));
  return {
    design,
    pbcGroups,
    apis: {
      northSouth: design.apis.filter((a) => a.direction === 'north_south'),
      eastWest: design.apis.filter((a) => a.direction === 'east_west'),
      unlabeled: design.apis.filter((a) => !a.direction),
    },
    events: {
      published: design.events.filter((e) => e.direction === 'pub'),
      subscribed: design.events.filter((e) => e.direction === 'sub'),
      unlabeled: design.events.filter((e) => !e.direction),
    },
    unowned: { datastores: [], middleware: [] },
    sequences: { system: [], pbc: design.pbcSequences },
    coverage: { missing: ['metrics'] },
    validation: { issues: [{ code: 'REF_TARGET_MISSING', path: 'tables[0].aggregateId', severity: 'block', text: '引用了不存在的聚合' }] },
  };
}

test('overviewSummary 文案与不可用原因', () => {
  assert.equal(sourceText('structure'), '单元已确认结构');
  assert.equal(sourceText('design_draft'), '分阶段设计快照（只读草案）');
  assert.equal(overviewSummary(null).available, false);
  const s = overviewSummary({ available: true, summary: { pbcs: 2, endpoints: 1, edges: 3, concepts: 4, sequences: 1, checks: 2, blocking: 1 } });
  assert.equal(s.available, true);
  assert.match(s.text, /2 个 PBC/);
  assert.match(s.text, /2 项检查（1 阻断）/);
});

test('pbcGroupsOf 在没有 PBC 声明时用真实契约合成一组，而不是空白', () => {
  const g = pbcGroupsOf({ design: { components: [{ id: 'CMP-1', name: '唯一服务' }], aggregates: [], tables: [], apis: [], events: [] } });
  assert.equal(g.length, 1);
  assert.equal(g[0].components.length, 1);
  assert.equal(pbcGroupsOf(null).length, 0);
});

test('pbcArchitecture 四区拓扑按 PBC 过滤', () => {
  const view = designView();
  const a = pbcArchitecture(view, 'PBC-001');
  assert.equal(a.pbc.name, '报修受理');
  assert.equal(a.northSouth.length, 1);
  assert.equal(a.eastWest.length, 1);
  assert.equal(a.subscriptions.length, 1);
  assert.equal(a.components.length, 1);
  assert.equal(a.datastores.length, 1);
  assert.equal(a.middleware.length, 1);
  const b = pbcArchitecture(view, 'PBC-002');
  assert.equal(b.components[0].name, '调度服务');
  assert.equal(b.eastWest[0].providerPbcId, 'PBC-002');
});

test('domainModel 区分聚合内关系、领域事件与跨聚合 ID 引用，并支持筛选', () => {
  const view = designView();
  const m = domainModel(view, 'PBC-001');
  assert.equal(m.groups.length, 2);
  const refs = filterDomainEdges(m.edges, 'reference');
  assert.equal(refs.length, 1, JSON.stringify(refs));
  assert.equal(refs[0].field, 'orderId');
  assert.equal(refs[0].toLabel, 'Order');
  assert.ok(filterDomainEdges(m.edges, 'event').some((e) => e.label === '发布'));
  assert.ok(filterDomainEdges(m.edges, 'internal').some((e) => e.label === '包含'));
  const cmdEdge = m.edges.find((e) => e.record && e.record.kind === 'command');
  assert.ok(cmdEdge, '应包含命令边');
  assert.equal(cmdEdge.from, 'CMD-001', '命令边起点应为命令本身（输入动作指向聚合根）');
  assert.equal(cmdEdge.to, 'AGG-001#root', '命令边终点应为聚合根');
  assert.equal(filterDomainEdges(m.edges, 'all').length, m.edges.length);
});

test('aggregateTrace 只按稳定引用给出表/AT/事件追溯', () => {
  const view = designView();
  const agg = view.design.aggregates[0];
  const tr = aggregateTrace(view, 'PBC-001', agg);
  assert.equal(tr.tables.length, 1);
  assert.equal(tr.tables[0].name, 'repair_order');
  assert.equal(tr.at.length, 1);
  assert.equal(tr.at[0].id, 'AT-001');
  assert.equal(tr.events.length, 1);
  assert.equal(tr.events[0].topic, 'repair.submitted');
  assert.ok(tr.missing.includes('未登记关联接口'));
});

test('physicalModel 按聚合分组表，未关联聚合的表单列', () => {
  const view = designView();
  const p = physicalModel(view, 'PBC-001');
  assert.equal(p.tables.length, 1);
  assert.equal(p.byAggregate.length, 2);
  assert.equal(p.byAggregate[1].aggregate.id, 'AGG-003');
  assert.equal(p.byAggregate[0].tables[0].name, 'repair_order');
  assert.equal(p.orphan.length, 0);
  const p2 = physicalModel({ design: { tables: [{ id: 'T', name: 't', pbcId: 'X' }] }, pbcGroups: [{ pbc: { id: 'X' }, tables: [{ id: 'T', name: 't' }], aggregates: [] }] }, 'X');
  assert.equal(p2.orphan.length, 1);
});

test('apiList / apiDetailRows / eventList / eventDetailRows 如实标注未登记字段', () => {
  const view = designView();
  const ns = apiList(view, 'PBC-001', 'northSouth');
  assert.equal(ns.items.length, 1);
  assert.equal(ns.unlabeled.length, 1);
  const rows = apiDetailRows(ns.items[0]);
  assert.ok(rows.some((r) => r.label === '幂等' && r.value.includes('未登记')));
  const ev = eventList(view, 'PBC-001');
  assert.equal(ev.published.length, 1);
  assert.equal(ev.subscribed.length, 1);
  assert.equal(ev.unlabeled.length, 1);
  const erows = eventDetailRows(ev.published[0]);
  assert.ok(erows.some((r) => r.label === '投递策略' && r.value.includes('未登记')));
  assert.ok(sequenceList(view, 'PBC-001').items.length === 1);
});

test('designCheckRows 汇总归属/必填/索引/订阅对应事件与服务端诊断', () => {
  const view = designView();
  const c = designCheckRows(view, 'PBC-001');
  assert.equal(c.known, true);
  const codes = c.rows.map((r) => r.code);
  assert.ok(codes.some((x) => x === 'REF_TARGET_MISSING'), '服务端校验诊断要保留');
  assert.ok(codes.includes('UI_COVERAGE_MISSING'), '未登记块要保留');
  assert.ok(codes.includes('UI_INDEX_COLUMN_MISSING'), '索引引用不存在的列要报');
  assert.ok(codes.includes('UI_EVENT_NO_PUBLISHER'), '订阅找不到发布事件要报');
  assert.equal(c.blocking > 0, true);
  assert.equal(designCheckRows(null, '').known, false);
});

test('overviewGraph 把整体 AD 的入口边/依赖/事件流向映射成显示名', () => {
  const ov = {
    pbcs: [{ key: 'u1#PBC-001', name: '报修受理' }, { key: 'u1#PBC-002', name: '派单调度' }],
    entryEdges: [{ endpoint: '承包商', providerKey: 'u1#PBC-001', method: 'POST', path: '/api/repair' }],
    dependencies: [{ kind: 'api', fromKey: 'u1#PBC-001', toKey: 'u1#PBC-002', label: 'GET /x' }],
    eventFlows: [{ topic: 't', producerKey: 'u1#PBC-001', consumerKey: 'u1#PBC-002' }],
  };
  const g = overviewGraph(ov);
  assert.equal(g.entryEdges[0].providerName, '报修受理');
  assert.equal(g.deps[0].fromName, '报修受理');
  assert.equal(g.deps[0].toName, '派单调度');
  assert.equal(g.flows[0].consumerName, '派单调度');
});


test('无 consumers 的南北向接口保留在 PBC 北向列表，未登记端入口边可展示', () => {
  const view = designView();
  view.apis.northSouth.push({
    id: 'API-009', name: '未写消费方接口', method: 'GET', path: '/api/open',
    direction: 'north_south', providerPbcId: 'PBC-001', consumers: [],
  });
  const arch = pbcArchitecture(view, 'PBC-001');
  assert.equal(arch.northSouth.length, 2);
  assert.deepEqual(arch.northSouth[1].consumers, []);
  const g = overviewGraph({
    pbcs: [{ key: 'u1#PBC-001', name: '报修受理' }],
    endpoints: ['未登记端（契约未写消费方）'],
    entryEdges: [{
      endpoint: '未登记端（契约未写消费方）', providerKey: 'u1#PBC-001',
      method: 'GET', path: '/api/open', unregisteredConsumer: true,
    }],
  });
  assert.equal(g.entryEdges.length, 1);
  assert.equal(g.entryEdges[0].endpoint, '未登记端（契约未写消费方）');
  assert.equal(g.entryEdges[0].providerName, '报修受理');
  assert.equal(g.entryEdges[0].unregisteredConsumer, true);
});

test('apiDetailRows 支持映射调用方与实现方名称，避免只展示原始 ID（#IL5BHL）', () => {
  const rows = apiDetailRows(
    {
      name: '维护空间台账', method: 'POST', path: '/api/v1/spaces',
      direction: 'north_south', consumers: ['ACT-012'],
      providerPbcId: 'PBC-001', providerComponentId: 'CMP-001',
    },
    (id) => ({ 'ACT-012': '管理工作台', 'PBC-001': '设备与物联域', 'CMP-001': '设备与物联服务' }[id] || id),
  );
  assert.equal(rows.find((r) => r.label === '调用方 / 消费方').value, '管理工作台（ACT-012）');
  assert.equal(rows.find((r) => r.label === '实现方').value, '设备与物联域（PBC-001） / 设备与物联服务（CMP-001）');
});
