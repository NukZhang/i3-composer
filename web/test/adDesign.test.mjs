// AD 设计视图的展示层纯函数（Gitee #IL48ZS 阶段 P8）。
// 运行：node --test web/test/adDesign.test.mjs
//
// 七组断言，每组都盖正常 / 空 / 判不了三态：
//   - 图源首行必须是合法 mermaid 语法（flowchart / erDiagram / sequenceDiagram）；
//   - 分组只按服务端字段，空方向单独成组，不替人猜；
//   - 判不了必须显式 unknown，不能用空数组冒充「没有」。
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  apiGroups,
  authorizationSummary,
  conceptColorText,
  conceptDiagram,
  coverageRows,
  diffRows,
  diagramNodeKey,
  drawerPatch,
  mergeEventsByTopic,
  erDiagram,
  evaluationDimensions,
  evaluationReviewForm,
  evaluationRows,
  evaluationSummary,
  eventGroups,
  gateSummary,
  grantRows,
  riskTable,
  reviewSubmittable,
  runSummary,
  sequenceSource,
  severityText,
  sourceNote,
  stageProgress,
  systemDiagram,
  traceTable,
} from '../src/adDesign.js';

const MERMAID_HEAD = /^(flowchart|graph|erDiagram|sequenceDiagram)\b/;

// sampleView 是一份服务端视图的形状（字段名与 domain.ADDesignWorkbenchView 一致）。
function sampleView() {
  return {
    unit: 'bpa',
    version: '1.0.2',
    source: 'structure',
    authority: 'structure',
    authorityText: '以结构化契约为准',
    confirmed: true,
    legacy: false,
    schemaVersion: 2,
    coverage: {
      schemaVersion: 2,
      legacy: false,
      blocks: [
        { name: 'pbcs', count: 2, present: true },
        { name: 'aggregates', count: 1, present: true },
        { name: 'tables', count: 1, present: true },
        { name: 'concepts', count: 0, present: false },
      ],
      missing: ['concepts'],
    },
    authorization: { unit: 'bpa', authorized: true, source: 'grant', adVersion: '1.0.2', digest: 'sha256:x' },
    grants: [
      { grantId: 'ADG-bpa-1', adVersion: '1.0.2', by: 'PA', at: '12-18 10:00', revoked: true,
        revocation: { reason: 'content-changed' }, superseded: true, supersededBy: 'ADG-bpa-2' },
      { grantId: 'ADG-bpa-2', adVersion: '1.0.2', by: 'PA', at: '12-18 11:00' },
    ],
    strategic: { domains: [], subdomains: [], boundedContexts: [], contextMappings: [], pbcs: [] },
    concepts: [
      { id: 'CON-001', name: '验收单', color: 'party_place_thing' },
      { id: 'CON-002', name: '验收结论' },
    ],
    conceptRelations: [{ id: 'CREL-001', fromConceptId: 'CON-001', toConceptId: 'CON-002', kind: 'has' }],
    pbcGroups: [
      {
        pbc: { id: 'PBC-001', name: '验收', responsibility: '负责验收', aggregateCount: 1, tableCount: 1 },
        components: [{ id: 'CMP-001', name: '验收服务', ownerPbcId: 'PBC-001' }],
        aggregates: [{ id: 'AGG-001', name: '验收单', root: '验收单', pbcId: 'PBC-001' }],
        tables: [{
          id: 'TBL-001', name: 'acceptance', pbcId: 'PBC-001',
          columns: [{ id: 'COL-001', name: 'id', type: 'bigint', primaryKey: true }],
        }],
        domainServices: [],
        commands: [],
        apis: [],
        events: [],
        datastores: [{ id: 'DST-001', name: '验收库' }],
        middleware: [],
        sequences: [],
      },
      {
        pbc: { id: 'PBC-002', name: '通知' },
        components: [{ id: 'CMP-002', name: '通知服务', ownerPbcId: 'PBC-002' }],
        aggregates: [],
        tables: [],
        domainServices: [],
        commands: [],
        apis: [],
        events: [],
        datastores: [],
        middleware: [],
        sequences: [],
      },
    ],
    ungrouped: { valueObjects: [], domainServices: [], commands: [], invariants: [], stateTransitions: [], domainEvents: [] },
    unowned: { datastores: [{ id: 'DST-009', name: '无主库' }], middleware: [] },
    apis: {
      northSouth: [{
        id: 'API-001', name: '提交验收', method: 'POST', path: '/api/accept',
        providerPbcId: 'PBC-001', consumers: ['PBC-002'], schema: 'openapi.yaml#/x',
        errors: [{ code: '409', meaning: '重复提交' }],
      }],
      eastWest: [],
      unlabeled: [{ id: 'API-002', method: 'GET', path: '/api/accept/status', providerPbcId: 'PBC-001' }],
    },
    events: {
      published: [{ id: 'EVT-001', topic: 'accept.submitted', direction: 'pub', producerPbcId: 'PBC-001', consumers: ['PBC-002'] }],
      subscribed: [],
      unlabeled: [{ id: 'EVT-002', topic: 'notice.sent' }],
    },
    design: {
      components: [{ id: 'CMP-001', name: '验收服务' }],
      pbcs: [{ id: 'PBC-001', name: '验收' }],
      actors: [{ id: 'ACT-001', name: '承包商' }],
      datastores: [{ id: 'DST-001', name: '验收库' }],
      middleware: [],
    },
    sequences: {
      system: [{ id: 'SSEQ-001', name: '提交验收', messages: [{ id: 'MSG-001', from: 'ACT-001', to: 'CMP-001', kind: 'sync', ref: 'POST /api/accept' }] }],
      pbc: [{ id: 'PSEQ-001', name: '域内提交', pbcId: 'PBC-001', messages: [{ id: 'MSG-002', from: 'CMP-001', to: 'DST-001', kind: 'async' }] }],
    },
    at: {
      scenarios: [{ id: 'AT-001', name: '重复提交被拒绝', given: '已提交一次', when: '再次提交', then: '返回 409' }],
      risks: [
        { kind: 'permission', label: '权限 / 租户隔离', applicable: true, covered: true, evidence: ['AT-001'] },
        { kind: 'illegal_state', label: '非法状态迁移', applicable: true, covered: false, missing: [{ path: 'aggregates[0]', text: '缺场景' }] },
        { kind: 'idempotency', label: '幂等 / 重复提交', applicable: false, reason: '设计里没有幂等口径' },
        { kind: 'async_retry', label: '异步、重试与补偿', applicable: true, waived: true, reason: '本单元没有异步失败路径（PA）' },
      ],
      traceRows: [
        { requirement: 'REQ-001 提交', useCases: 'UC-001', scenarios: 'AT-001', resources: 'AGG-001、TBL-001', gaps: [] },
        { requirement: 'REQ-002 查看', useCases: '缺口', scenarios: '缺口', resources: '缺口', gaps: ['useCases', 'scenarios', 'resources'] },
      ],
      traceAvailable: true,
    },
    validation: {
      issues: [
        { code: 'PBC_NO_RESPONSIBILITY', path: 'pbcs[1]', severity: 'block', blocks: ['confirm', 'authorize', 'codegen'], text: 'PBC 没写职责' },
        { code: 'AT_SCENARIO_NO_REFERENCE', path: 'acceptanceScenarios[0]', severity: 'warn', text: '场景没回指' },
      ],
      authorizeBlocking: [
        { code: 'PBC_NO_RESPONSIBILITY', path: 'pbcs[1]', severity: 'block', blocks: ['confirm', 'authorize', 'codegen'], text: 'PBC 没写职责' },
      ],
      gates: { draft: 0, confirm: 1, authorize: 1, codegen: 1 },
    },
  };
}

// ---------- 图源 ----------

test('systemDiagram：首行是 flowchart，端在边界外、PBC 内各服务是独立节点', () => {
  const d = systemDiagram(sampleView());
  assert.ok(d.ok, d.text);
  const lines = d.source.split('\n');
  assert.match(lines[0], MERMAID_HEAD);
  assert.ok(lines[0].startsWith('flowchart'), lines[0]);
  // 端的节点在「系统边界」subgraph 之外：它出现在 end 之后。
  const endIdx = lines.indexOf('  end');
  const endNode = lines.findIndex((l) => l.includes('(["端"])'));
  assert.ok(endNode > endIdx, '端应画在系统边界外：\n' + d.source);
  // 两个 PBC 的服务各自是节点（不合成一个框）。
  assert.ok(d.source.includes('验收服务') && d.source.includes('通知服务'), d.source);
  assert.ok(d.source.includes('无主资源'), '无主资源要单独列出：\n' + d.source);
});

// 东西向协作（Gitee #IL48ZS P8 复核）：原型要求端在边界外、东西向协作单独可辨。
// 只断言「接口名进了图源」不够——两个 PBC 之间真的要有一条带方法与路径的边。
test('systemDiagram：东西向接口进系统图，带方法、路径与两端 PBC', () => {
  const v = sampleView();
  v.apis.eastWest = [{
    id: 'API-EW-1', name: '查通知', method: 'GET', path: '/api/notice/latest',
    providerPbcId: 'PBC-002', providerComponentId: 'CMP-002', consumers: ['PBC-001'],
  }];
  const d = systemDiagram(v);
  assert.ok(d.ok, d.text);
  assert.ok(d.source.includes('GET /api/notice/latest'), '东西向的接口名要进图源：\n' + d.source);
  // 调用方 PBC → 提供方服务：两端都得是图里已有的节点，不能凭空造。
  assert.match(
    d.source,
    /pbc_PBC_001\s+-\.->\|"GET \/api\/notice\/latest"\|/,
    '东西向要画成调用方 → 提供方的协作边：\n' + d.source,
  );
  assert.ok(d.text.includes('1 条东西向'), d.text);
});

// 事件流向（Gitee #IL48ZS P8 复核）：原型系统层有「事件流向 · N 条订阅」，
// 每条是发布方 → 消费方，虚线并带 topic。没有事件时保持原样，不画空框。
test('systemDiagram：事件画成带 topic 的虚线边，消费方按 consumers 展开', () => {
  const v = sampleView();
  v.events = {
    published: [{
      id: 'EVT-001', topic: 'accept.submitted', direction: 'pub',
      producerPbcId: 'PBC-001', consumers: ['PBC-002', 'PBC-003'],
    }],
    subscribed: [],
    unlabeled: [],
  };
  // PBC-003 也登记了，否则消费方端点不在图里，画不出边（那属于判不了，不是画空框）。
  v.pbcGroups.push({
    pbc: { id: 'PBC-003', name: '归档' }, components: [], aggregates: [], tables: [],
    domainServices: [], commands: [], apis: [], events: [], datastores: [], middleware: [], sequences: [],
  });
  const d = systemDiagram(v);
  assert.ok(d.ok, d.text);
  assert.match(
    d.source,
    /pbc_PBC_001\s+-\.->\|"accept\.submitted"\|\s+pbc_PBC_002/,
    '发布方 → 消费方要画虚线并带 topic：\n' + d.source,
  );
  assert.match(d.source, /pbc_PBC_001\s+-\.->\|"accept\.submitted"\|\s+pbc_PBC_003/, d.source);
  assert.ok(d.text.includes('2 条事件'), d.text);

  // 没有事件时不出现事件边，也不出现事件子图。
  const none = sampleView();
  none.events = { published: [], subscribed: [], unlabeled: [] };
  const nd = systemDiagram(none);
  assert.equal(nd.source.includes('accept.submitted'), false, nd.source);
  assert.equal(nd.text.includes('条事件'), false, '没有事件时计数里也不出现事件：' + nd.text);
});

// 事件按主题归并（Gitee #IL48ZS P8 复核 2）：契约允许生产者与消费者分写在同一主题的
// pub / sub 两条记录上——ad_structure.go:89-90「订阅条目的生产者由同主题的发布条目或
// 显式字段给出」，stages.md D 阶段「每个订阅主题必须有发布方」。按条目读时这种形状
// 一条边都画不出来，而校验并不阻断（EVENT_NO_PRODUCER 只在两处都没有时才算）。
function viewWithPBCs(events, ids = ['PBC-001', 'PBC-002', 'PBC-003']) {
  const v = sampleView();
  v.pbcGroups = ids.map((id, i) => ({
    pbc: { id, name: `PBC${i + 1}` },
    components: [], aggregates: [], tables: [], domainServices: [], commands: [],
    apis: [], events: [], datastores: [], middleware: [], sequences: [],
  }));
  v.apis = { northSouth: [], eastWest: [], unlabeled: [] };
  v.unowned = {};
  v.events = events;
  return v;
}

test('systemDiagram：同一主题的生产者与消费者分写在 pub / sub 两条条目上也能画出边', () => {
  const v = viewWithPBCs({
    published: [{ id: 'EVT-001', topic: 'order.created', direction: 'pub', producerPbcId: 'PBC-001' }],
    subscribed: [{ id: 'EVT-002', topic: 'order.created', direction: 'sub', consumers: ['PBC-002'] }],
    unlabeled: [],
  });
  const d = systemDiagram(v);
  assert.ok(d.ok, d.text);
  assert.match(
    d.source,
    /pbc_PBC_001\s+-\.->\|"order\.created"\|\s+pbc_PBC_002/,
    '生产者在 pub、消费者在 sub 时要按主题合成一条边：\n' + d.source,
  );
  assert.ok(d.text.includes('1 条事件'), d.text);
});

test('systemDiagram：一条 pub + 两条 sub（两个消费者）画出两条边', () => {
  const v = viewWithPBCs({
    published: [{ id: 'EVT-001', topic: 'order.created', direction: 'pub', producerPbcId: 'PBC-001' }],
    subscribed: [
      { id: 'EVT-002', topic: 'order.created', direction: 'sub', consumers: ['PBC-002'] },
      { id: 'EVT-003', topic: 'order.created', direction: 'sub', consumers: ['PBC-003'] },
    ],
    unlabeled: [],
  });
  const d = systemDiagram(v);
  assert.ok(d.ok, d.text);
  assert.match(d.source, /pbc_PBC_001\s+-\.->\|"order\.created"\|\s+pbc_PBC_002/, d.source);
  assert.match(d.source, /pbc_PBC_001\s+-\.->\|"order\.created"\|\s+pbc_PBC_003/, d.source);
  assert.ok(d.text.includes('2 条事件'), d.text);
});

test('systemDiagram：同主题 pub 与 sub 重复描述同一条边时只画一次', () => {
  const v = viewWithPBCs({
    published: [{ id: 'EVT-001', topic: 'order.created', direction: 'pub', producerPbcId: 'PBC-001', consumers: ['PBC-002'] }],
    subscribed: [{ id: 'EVT-002', topic: 'order.created', direction: 'sub', consumers: ['PBC-002'] }],
    unlabeled: [],
  });
  const d = systemDiagram(v);
  const edges = d.source.split('\n').filter((l) => l.includes('-.->|"order.created"'));
  assert.equal(edges.length, 1, '同一条边只画一次：\n' + d.source);
  assert.ok(d.text.includes('1 条事件'), d.text);
});

test('mergeEventsByTopic：按主题归并生产方与消费方，输出顺序与消费方去重都稳定', () => {
  const pub = [
    { topic: 'b.topic', producerPbcId: 'PBC-002' },
    { topic: 'a.topic', producerPbcId: 'PBC-001', consumers: ['PBC-002', 'PBC-002'] },
  ];
  const sub = [
    { topic: 'b.topic', consumers: ['PBC-001', 'PBC-003'] },
    { topic: 'a.topic', consumers: ['PBC-003'] },
  ];
  const out = mergeEventsByTopic(pub, sub);
  assert.deepEqual(out.map((x) => x.topic), ['b.topic', 'a.topic'], '顺序按主题首次出现');
  assert.deepEqual(out[0], { topic: 'b.topic', producer: 'PBC-002', consumers: ['PBC-001', 'PBC-003'] });
  assert.deepEqual(out[1].consumers, ['PBC-002', 'PBC-003'], '同名消费方只留一次');
  // 发布条目没写生产者时采信订阅条目上的显式字段（契约把两处都算「显式字段」）。
  assert.deepEqual(mergeEventsByTopic([], [{ topic: 'x', producerPbcId: 'PBC-001', consumers: ['PBC-002'] }]),
    [{ topic: 'x', producer: 'PBC-001', consumers: ['PBC-002'] }]);
  // 两处都没有生产者的主题：生产方为空，调用方据此不画边。
  assert.deepEqual(mergeEventsByTopic([], [{ topic: 'y', consumers: ['PBC-002'] }]),
    [{ topic: 'y', producer: '', consumers: ['PBC-002'] }]);
  // 只有主题、没有生产方也没有消费方的空条目：没有流向可画，不进结果；空输入同理。
  assert.deepEqual(mergeEventsByTopic([{ topic: 'z' }], []), []);
  assert.deepEqual(mergeEventsByTopic(null, null), []);
  // 主题按服务端口径 trim（ad_design_validate 用 strings.TrimSpace 对主题）：末尾空格
  // 不同的两个条目是同一个主题。发布条目与订阅条目本来就在两次循环里，拆开给。
  assert.deepEqual(mergeEventsByTopic([{ topic: ' q ', producerPbcId: 'PBC-001' }], [{ topic: 'q', consumers: ['PBC-002'] }]),
    [{ topic: 'q', producer: 'PBC-001', consumers: ['PBC-002'] }]);
});

test('systemDiagram：事件生产方或消费方没登记成 PBC 时不补节点、不画边', () => {
  // 生产方没登记：只有一条 sub 条目、没有同主题 pub，生产者判不了。
  const noProducer = viewWithPBCs({
    published: [],
    subscribed: [{ id: 'EVT-001', topic: 'order.created', direction: 'sub', consumers: ['PBC-002'] }],
    unlabeled: [],
  });
  // 生产方是本图之外的 PBC-404：同样不画。
  const ghostProducer = viewWithPBCs({
    published: [{ id: 'EVT-001', topic: 'order.created', direction: 'pub', producerPbcId: 'PBC-404' }],
    subscribed: [{ id: 'EVT-002', topic: 'order.created', direction: 'sub', consumers: ['PBC-002'] }],
    unlabeled: [],
  });
  // 消费方是没登记的 PBC-404：边画不出，也不能凭空补一个节点。
  const ghostConsumer = viewWithPBCs({
    published: [{ id: 'EVT-001', topic: 'order.created', direction: 'pub', producerPbcId: 'PBC-001' }],
    subscribed: [{ id: 'EVT-002', topic: 'order.created', direction: 'sub', consumers: ['PBC-404'] }],
    unlabeled: [],
  });
  for (const [name, v] of [['无生产者', noProducer], ['生产者不在图里', ghostProducer], ['消费者不在图里', ghostConsumer]]) {
    const d = systemDiagram(v);
    assert.ok(d.ok, name + '：' + d.text);
    assert.equal(d.source.includes('order.created'), false, name + '：不该画事件边\n' + d.source);
    assert.equal(d.source.includes('PBC-404'), false, name + '：不该凭空补节点\n' + d.source);
    assert.equal(d.text.includes('条事件'), false, name + '：计数里也不该出现事件：' + d.text);
  }
});

test('systemDiagram：没有 PBC 也没有接口时显式判不了', () => {
  const d = systemDiagram({ pbcGroups: [], apis: { northSouth: [], eastWest: [], unlabeled: [] } });
  assert.equal(d.ok, false);
  assert.equal(d.unknown, 'unknown');
  assert.equal(d.source, '');
  assert.equal(systemDiagram(null).unknown, 'unknown');
});

test('conceptDiagram：首行 flowchart，颜色只按 color 上色，空值标未定色', () => {
  const d = conceptDiagram(sampleView());
  assert.ok(d.ok, d.text);
  assert.match(d.source.split('\n')[0], MERMAID_HEAD);
  assert.ok(d.source.includes('未定色'), d.source);
  assert.ok(d.source.includes('classDef'), '有颜色的概念要出 classDef：\n' + d.source);
  assert.ok(d.text.includes('1 个未定色'), d.text);
  // 没有概念时判不了。
  const empty = conceptDiagram({ concepts: [] });
  assert.equal(empty.ok, false);
  assert.equal(empty.unknown, 'unknown');
});

// 端节点撞名（Gitee #IL48ZS P8 复核，明确缺陷）：nodeID 把非字母数字整段换成下划线，
// 三个同字数的中文角色（承包商 / 质检员 / 监理方）都塌成 end____，后两个端节点被
// `ends` 去重吃掉，图源里一名角色出现 0 次、边也少两条。
test('systemDiagram：三个同字数中文消费方各是一个端节点，名字与 id 都不塌成一个', () => {
  const v = sampleView();
  const roles = ['承包商', '质检员', '监理方'];
  v.apis.northSouth = roles.map((who, i) => ({
    id: `API-NS-${i + 1}`, method: 'POST', path: `/api/accept/${i + 1}`,
    providerPbcId: 'PBC-001', consumers: [who],
  }));
  v.apis.unlabeled = [];
  const d = systemDiagram(v);
  assert.ok(d.ok, d.text);
  // 端节点声明行：`  <id>(["名字"])`。
  const endNodes = d.source.split('\n')
    .map((l) => l.match(/^\s{2}(end_\S+?)\(\["(.*)"\]\)/))
    .filter(Boolean);
  assert.equal(endNodes.length, 3, '三个消费方要画三个端节点：\n' + d.source);
  const ids = endNodes.map((m) => m[1]);
  assert.equal(new Set(ids).size, 3, '端节点 id 必须互不相同：' + ids.join('、'));
  for (const who of roles) {
    assert.ok(d.source.includes(who), `端名 ${who} 要出现在图源里：\n` + d.source);
  }
  // 三条边各自指向一个端：不能有两条边共用同一个节点。
  const from = d.source.split('\n').filter((l) => /^\s{2}end_\S+ -->\|/.test(l));
  assert.equal(from.length, 3, d.source);
  assert.equal(new Set(from.map((l) => l.trim().split(' ')[0])).size, 3, d.source);
});

// 点节点下钻（Gitee #IL48ZS P8 复核缺陷 4）：mermaid 渲染后的节点 id 不能直接当业务 id，
// 必须能反查回图源里的节点，且只命中图源里真的有的节点。
test('systemDiagram / diagramNodeKey：渲染后的节点 id 能可逆地换回 PBC id', () => {
  const d = systemDiagram(sampleView());
  assert.ok(d.ok, d.text);
  assert.deepEqual(d.nodes.map((n) => n.key), ['PBC-001', 'PBC-002']);
  // 实测的渲染 id 形状：<renderId>-flowchart-<节点 id>-<序号>。
  assert.equal(diagramNodeKey('i3-mmd-7-flowchart-pbc_PBC_001-0', d.nodes), 'PBC-001');
  assert.equal(diagramNodeKey('i3-mmd-7-flowchart-pbc_PBC_002-1', d.nodes), 'PBC-002');
  // 不认识的节点、不是 flowchart 的 id、空值一律不命中（点不到不存在的对象）。
  assert.equal(diagramNodeKey('i3-mmd-7-flowchart-pbc_PBC_404-2', d.nodes), '');
  assert.equal(diagramNodeKey('end_0', d.nodes), '');
  assert.equal(diagramNodeKey('', d.nodes), '');
});

test('conceptDiagram：四色各一个概念时，四个 classDef 的填色互不相同', () => {
  const v = sampleView();
  v.concepts = [
    { id: 'CON-101', name: '责任人', color: 'role' },
    { id: 'CON-102', name: '现场', color: 'party_place_thing' },
    { id: 'CON-103', name: '验收意见', color: 'description' },
    { id: 'CON-104', name: '验收当天', color: 'moment_interval' },
  ];
  v.conceptRelations = [];
  const d = conceptDiagram(v);
  assert.ok(d.ok, d.text);
  const defs = d.source.split('\n').filter((l) => l.includes('classDef'));
  assert.equal(defs.length, 4, '四色各要一条 classDef：\n' + d.source);
  // 填色（fill:#xxxxxx 或 fill:var(--x)）必须四个都不同，否则等于单色。
  const fills = defs.map((l) => (l.match(/fill:([^,\s]+)/) || [])[1]);
  assert.equal(new Set(fills).size, 4, '四色填色互不相同：' + fills.join(' / '));
  for (const f of fills) assert.ok(f, '每条 classDef 都要写 fill：\n' + d.source);
  // conceptColorText 的展示名不受影响。
  assert.equal(conceptColorText('role'), '角色');
  assert.equal(conceptColorText(''), '未定色');
});

test('erDiagram：首行 erDiagram，只出这个 PBC 的表', () => {
  const view = sampleView();
  const d = erDiagram(view, 'PBC-001');
  assert.ok(d.ok, d.text);
  assert.equal(d.source.split('\n')[0], 'erDiagram');
  assert.ok(d.source.includes('acceptance'), d.source);
  // 没有表的 PBC 与不存在的 PBC 都判不了。
  assert.equal(erDiagram(view, 'PBC-002').ok, false);
  assert.equal(erDiagram(view, 'PBC-404').unknown, 'unknown');
  assert.equal(erDiagram(null, 'PBC-001').ok, false);
});

test('sequenceSource：系统 / 域内都出 sequenceDiagram，参与者换成名字', () => {
  const view = sampleView();
  const sys = sequenceSource(view.sequences.system[0], 'system', view);
  assert.ok(sys.ok, sys.text);
  assert.equal(sys.source.split('\n')[0], 'sequenceDiagram');
  assert.ok(sys.source.includes('承包商'), sys.source);
  const pbc = sequenceSource(view.sequences.pbc[0], 'pbc', view);
  assert.ok(pbc.ok, pbc.text);
  assert.ok(pbc.source.includes('-->>'), 'async 用虚线箭头：\n' + pbc.source);
  // 没有消息时判不了。
  assert.equal(sequenceSource({ id: 'SSEQ-9', messages: [] }, 'system', view).ok, false);
  assert.equal(sequenceSource(null, 'system', view).unknown, 'unknown');
});

// ---------- 分组 ----------

test('apiGroups：空方向单独成组，不替人猜', () => {
  const g = apiGroups(sampleView());
  assert.equal(g.known, true);
  assert.equal(g.northSouth.length, 1);
  assert.equal(g.eastWest.length, 0);
  assert.equal(g.unlabeled.length, 1);
  const none = apiGroups({});
  assert.equal(none.known, false);
  assert.equal(none.unknown, 'unknown');
  assert.deepEqual(none.northSouth, []);
});

test('eventGroups：发布 / 订阅 / 未标方向三组', () => {
  const g = eventGroups(sampleView());
  assert.equal(g.published.length, 1);
  assert.equal(g.subscribed.length, 0);
  assert.equal(g.unlabeled.length, 1);
  assert.equal(eventGroups(null).known, false);
});

// ---------- 表格与结论 ----------

test('riskTable：适用 / 覆盖 / 豁免 / 缺口四态都有，缺口语义来自服务端', () => {
  const t = riskTable(sampleView().at.risks);
  assert.equal(t.known, true);
  const verdicts = t.rows.map((r) => r.verdict);
  assert.deepEqual(verdicts, ['已覆盖', '缺口', '不适用', '豁免']);
  assert.equal(t.rows[1].gapCount, 1);
  assert.ok(t.text.includes('1 类缺口'), t.text);
  const none = riskTable([]);
  assert.equal(none.known, false);
  assert.equal(none.unknown, 'unknown');
});

test('traceTable：没有需求时判不了，缺口列原文保留', () => {
  const t = traceTable(sampleView());
  assert.equal(t.known, true);
  assert.equal(t.rows.length, 2);
  assert.deepEqual(t.rows[1].gaps, ['useCases', 'scenarios', 'resources']);
  const unavailable = traceTable({ at: { traceAvailable: false, traceRows: [] } });
  assert.equal(unavailable.known, false);
  assert.ok(unavailable.text.includes('判不了'), unavailable.text);
  assert.equal(traceTable(null).unknown, 'unknown');
});

test('gateSummary：三道闸阻断数 + 阻断/提示分组', () => {
  const g = gateSummary(sampleView().validation);
  assert.equal(g.known, true);
  assert.deepEqual(g.gates.map((x) => x.key), ['confirm', 'authorize', 'codegen']);
  assert.equal(g.gates[1].count, 1);
  assert.equal(g.blocking.length, 1);
  assert.equal(g.warnings.length, 1);
  assert.equal(g.draftBlocking, 0);
  const none = gateSummary(null);
  assert.equal(none.known, false);
  assert.equal(none.unknown, 'unknown');
});

test('severityText 只翻展示名，不按 code 判规则', () => {
  assert.equal(severityText('block'), '阻断');
  assert.equal(severityText('confirm'), '待确认');
  assert.equal(severityText('warn'), '提示');
  assert.equal(severityText(''), '—');
});

// ---------- 授权 / 来源 / 覆盖 ----------

test('authorizationSummary：已授权 / 迁移口径 / 未授权三态', () => {
  const ok = authorizationSummary(sampleView());
  assert.equal(ok.state, '已授权');
  assert.equal(ok.legacy, false);
  const legacy = authorizationSummary({ authorization: { authorized: true, source: 'legacy', legacy: true } });
  assert.equal(legacy.state, '已授权（迁移口径）');
  assert.equal(legacy.legacy, true);
  const no = authorizationSummary({ authorization: { authorized: false, reason: '这一版没有被授权' } });
  assert.equal(no.state, '未授权');
  assert.equal(no.detail, '这一版没有被授权');
  assert.equal(authorizationSummary(null).unknown, 'unknown');
});

test('grantRows：被撤销与被取代都要看得见', () => {
  const rows = grantRows(sampleView().grants);
  assert.equal(rows[0].state, '已撤销');
  assert.equal(rows[0].revokeReason, 'content-changed');
  assert.equal(rows[1].state, '当前有效');
  assert.deepEqual(grantRows(null), []);
});

test('sourceNote：结构 / 草稿 / 预填三种来源都说清确认状态', () => {
  assert.equal(sourceNote(sampleView()).confirmed, true);
  assert.equal(sourceNote({ source: 'draft' }).text, '未确认草稿');
  assert.equal(sourceNote({ source: 'preview' }).confirmed, false);
  assert.equal(sourceNote(null).tone, 't-gray');
});

test('coverageRows：缺失块单独列出，不把「没写」说成「写了 0 条」', () => {
  const c = coverageRows(sampleView());
  assert.equal(c.known, true);
  assert.equal(c.present.length, 3);
  assert.equal(c.missing.length, 1);
  assert.equal(c.missing[0].name, 'concepts');
  assert.equal(coverageRows({}).known, false);
  assert.equal(coverageRows(null).unknown, 'unknown');
});

test('conceptColorText：空颜色显示未定色', () => {
  assert.equal(conceptColorText('role'), '角色');
  assert.equal(conceptColorText(''), '未定色');
  assert.equal(conceptColorText('rainbow'), '未定色');
});

// ---------- 差异与阶段 ----------

test('diffRows：按块摆行，子对象挂在父条目上，三态都有', () => {
  const diff = {
    blocks: ['pbcs'],
    byBlock: {
      pbcs: [{
        kind: 'modified', block: 'pbcs', id: 'PBC-001', key: 'id:PBC-001', path: 'pbcs[0]',
        changes: [{ field: 'name', before: '验收', after: '验收（改名）' }],
        children: [{ kind: 'added', block: 'pbcs', id: 'PBC-009', key: 'id:PBC-009', path: 'pbcs[0].children[0]' }],
      }],
    },
    added: 1, removed: 0, modified: 1,
  };
  const d = diffRows(diff);
  assert.equal(d.known, true);
  assert.equal(d.rows.length, 2);
  assert.equal(d.rows[1].depth, 1);
  assert.equal(d.rows[0].changes[0].after, '验收（改名）');
  assert.ok(d.text.includes('修改 1'), d.text);
  assert.equal(diffRows(null).unknown, 'unknown');
});

test('stageProgress：A–F 六阶段，续跑以最后一条记录为准', () => {
  const p = stageProgress({
    stages: [
      { stage: 'A', state: 'finished', at: '10:00' },
      { stage: 'B', state: 'failed', at: '10:01' },
      { stage: 'B', state: 'finished', at: '10:05', corrections: 1 },
    ],
  });
  assert.equal(p.length, 6);
  assert.equal(p[0].state, 'done');
  assert.equal(p[1].state, 'done');
  assert.equal(p[1].corrections, 1);
  assert.equal(p[2].state, 'pending');
  assert.equal(stageProgress(null).every((x) => x.state === 'pending'), true);
});

test('runSummary：blocked 能重试、running 能取消', () => {
  const blocked = runSummary({ run: { state: 'blocked', stage: 'C' }, detail: '阶段 C 有阻断' });
  assert.equal(blocked.canResume, true);
  assert.equal(blocked.canCancel, false);
  assert.equal(blocked.text, '停在阻断阶段');
  const running = runSummary({ run: { state: 'running', stage: 'B' } });
  assert.equal(running.canCancel, true);
  assert.equal(running.canResume, false);
  assert.equal(runSummary(null).unknown, 'unknown');
});

test('drawerPatch：只回传改过的字段，盖章字段永不回传', () => {
  const orig = { id: 'PBC-002', name: '通知', responsibility: '负责通知', decisionStatus: 'confirmed' };
  const body = { id: 'PBC-002', name: '通知（改名）', responsibility: '负责通知', decisionStatus: 'confirmed' };
  // 只改名字：patch 里只有 name（连带稳定 id），没改的字段不回传。
  const p = drawerPatch(body, orig, ['decisionStatus']);
  // id 没变也不回传；保存时页面单独特判把 id 带上（见 saveDrawer）。
  assert.deepEqual(Object.keys(p).sort(), ['name']);
  assert.equal(p.name, '通知（改名）');
  // 即使页面把 decisionStatus 带回来了，也不进 patch：撤销确认只有独立入口。
  assert.equal('decisionStatus' in drawerPatch({ ...body, decisionStatus: 'open' }, orig, ['decisionStatus']), false);
  // 数组按序列化后的文本比：内容没变就不回传，内容变了整体带上。
  const same = drawerPatch({ id: 'X', consumers: ['PBC-002'] }, { id: 'X', consumers: ['PBC-002'] }, []);
  assert.deepEqual(same, {});
  const diff = drawerPatch({ id: 'X', consumers: ['PBC-001'] }, { id: 'X', consumers: ['PBC-002'] }, []);
  assert.deepEqual(diff.consumers, ['PBC-001']);
  // 新增对象（没有 orig）：所有非盖章字段都算改动。
  const added = drawerPatch({ id: 'PBC-003', name: '新增' }, null, ['decisionStatus']);
  assert.deepEqual(added, { id: 'PBC-003', name: '新增' });
  assert.deepEqual(drawerPatch(null, orig, []), {});
});

// ---------- 决策记录（Gitee #IL48ZS T10） ----------
//
// 三组断言：四类覆盖的三态（已记录 / 有缺口 / 判不了）、决策行的字段翻中文、
// 变化影响的三态（有 / 没有变化 / 判不了）。断言只读服务端字段，不自己判规则。

import {
  decisionCoverage,
  decisionImpact,
  decisionRows,
  decisionStatusText,
} from '../src/adDesign.js';

function decisionSample() {
  return {
    items: [
      {
        id: 'ADR-001', kind: 'pbc_boundary', title: '验收独立成 PBC', status: 'accepted',
        choice: '独立验收 PBC', rationale: '角色分离要求边界独立',
        affects: ['PBC-001'],
        options: [{ name: '并入', pros: ['对象少'], cons: ['权限混'] }],
      },
      { id: 'ADR-002', kind: 'sync_async', title: '提交走异步', status: 'superseded', supersededBy: 'ADR-003' },
    ],
    coverage: {
      available: true, decisions: 2,
      kinds: [
        { kind: 'pbc_boundary', label: 'PBC 边界', recorded: 1, missing: [] },
        { kind: 'aggregate_consistency', label: '聚合一致性边界', recorded: 0, missing: ['AGG-001'] },
        { kind: 'sync_async', label: '同步 / 异步选择', recorded: 1, missing: [] },
        { kind: 'data_ownership', label: '数据所有权', recorded: 0, missing: [], unjudged: '没有登记表或数据存储，判不了数据所有权决策' },
      ],
    },
    impact: {
      available: true, changedDecisions: ['ADR-002'], affectedObjects: ['AGG-001'], scenarios: ['AT-001'],
    },
    validation: [],
  };
}

test('decisionRows 把状态与四类翻成中文，受影响对象原样保留', () => {
  const rows = decisionRows(decisionSample().items);
  assert.equal(rows.length, 2);
  assert.equal(rows[0].kindLabel, 'PBC 边界');
  assert.equal(rows[0].statusLabel, '已采纳');
  assert.deepEqual(rows[0].affects, ['PBC-001']);
  assert.equal(rows[0].options[0].name, '并入');
  assert.equal(rows[1].supersededBy, 'ADR-003');
  assert.equal(decisionStatusText('superseded'), '已被取代');
  assert.equal(decisionStatusText(''), '未定');
  assert.equal(decisionStatusText('weird'), 'weird');
});

test('decisionCoverage 区分「有缺口」「判不了」与「全部已记录」', () => {
  const cov = decisionCoverage(decisionSample());
  assert.equal(cov.known, true);
  assert.equal(cov.rows.length, 4);
  assert.equal(cov.rows[1].verdict, '有缺口');
  assert.equal(cov.rows[3].verdict, '判不了');
  assert.match(cov.text, /1 类缺口/);

  const unknown = decisionCoverage({
    coverage: { available: false, kinds: [{ kind: 'pbc_boundary', recorded: 0, missing: [], unjudged: '没有登记 PBC' }] },
  });
  assert.equal(unknown.known, false);
  assert.equal(unknown.unknown, 'unknown');
  assert.equal(unknown.rows[0].verdict, '判不了');

  const none = decisionCoverage(null);
  assert.equal(none.known, false);
  assert.match(none.text, /判不了/);
});

test('decisionImpact 三态：有变化 / 没有变化 / 判不了', () => {
  const hit = decisionImpact(decisionSample());
  assert.equal(hit.known, true);
  assert.deepEqual(hit.scenarios, ['AT-001']);
  assert.match(hit.text, /1 条 AT 场景需复核/);

  const quiet = decisionImpact({
    impact: { available: true, changedDecisions: [], scenarios: [], reason: '决策记录没有变化' },
  });
  assert.equal(quiet.known, true);
  assert.equal(quiet.text, '决策记录没有变化');

  const unknown = decisionImpact({ impact: { available: false, reason: '没有上一份已确认的 AD 快照' } });
  assert.equal(unknown.known, false);
  assert.equal(unknown.unknown, 'unknown');
  assert.match(unknown.text, /没有上一份/);

  const missing = decisionImpact(null);
  assert.equal(missing.known, false);
});

// ---------- 评测（Gitee #IL48ZS T11） ----------
//
// 一条硬规则：页面不自己算总分。下面刻意让 dimensions 的得分之和与 record.total 对不上，
// 断言 evaluationSummary 用的是服务端 total，而不是把八维加起来——页面自己算就会露馅。

function evaluationSample() {
  return {
    unit: 'bpa',
    version: '1.0.2',
    etag: '1.0.2@abc#1',
    available: true,
    checks: [
      { id: 'COV-01', dimension: 'coverage', statement: '每条 BRD 需求都有承接', mode: 'program', evidence: 'ValidateADDesignStage(B)' },
      { id: 'STR-01', dimension: 'strategic', statement: '限界上下文边界讲得清', mode: 'review', evidence: '限界上下文与 PBC 的对应表' },
    ],
    dimensions: [
      { key: 'coverage', label: '需求覆盖', weight: 20, score: 20, passed: 5, effective: 5, total: 5 },
      { key: 'strategic', label: '战略设计', weight: 15, score: 7.5, passed: 1, effective: 2, total: 2 },
      { key: 'tactical', label: '战术设计', weight: 15, score: 0, passed: 0, effective: 0, total: 3, excluded: true },
    ],
    record: {
      id: 'EV-bpa-1',
      unit: 'bpa',
      caseId: 'case-001',
      binding: { adVersion: '1.0.2', adDigest: 'aaa', atVersion: 'AT-3', atDigest: 'bbb', brdVersion: 'B-2', brdDigest: 'ccc', grantId: 'G-1', authorizationDigest: 'ddd' },
      reviewer: { name: '李四', seat: 'SA', at: '2026-12-18 10:00:00', signed: true },
      // 服务端给的总分是 88.5：八维之和只有 27.5，页面若自己加就会显示 27.5。
      total: 88.5,
      totalRaw: 88.47,
      passed: false,
      items: [
        { checkId: 'COV-01', dimension: 'coverage', statement: '每条 BRD 需求都有承接', mode: 'program', verdict: 'pass', weight: 4, score: 4, evidence: ['REQ-001 @ requirements[0]'] },
        { checkId: 'STR-01', dimension: 'strategic', statement: '限界上下文边界讲得清', mode: 'review', verdict: 'fail', weight: 7.5, score: 0, evidence: ['ADR-002'], objects: ['PBC-002'], reason: '边界与需求冲突', correction: '拆出子域' },
        { checkId: 'TAC-01', dimension: 'tactical', statement: '聚合不变量写清', mode: 'program', verdict: 'unknown', weight: 5, score: 0, reason: '判不了：没有聚合' },
      ],
      blocking: [{ code: 'API_DIRECTION_MISSING', path: 'apis[0].direction', text: '接口没标方向', program: true }],
      unverified: ['TAC-01'],
      reasons: ['EVAL_SCORE_BELOW', 'EVAL_UNKNOWN_ITEMS'],
      at: '2026-12-18 10:00:00',
    },
    history: [],
    gate: { applicable: true, passed: false, detail: '88.50 分，低于 90', stale: [] },
    judgments: [
      { checkId: 'STR-01', verdict: 'fail', reason: '边界与需求冲突', evidence: ['ADR-002'] },
      { checkId: 'TAC-02', verdict: 'unknown' },
    ],
    unjudged: ['TAC-02'],
    canReview: true,
    reviewBlocked: '',
    summary: '不可构建：88.50 分，低于 90，另有 1 项未核实',
    designRunId: 'run-7',
    model: 'm-1',
    specVersion: 'v3.2',
    skillVersion: 'skill-2',
  };
}

test('evaluationSummary 只读服务端总分与结论，不自己加八维', () => {
  const sum = evaluationSummary(evaluationSample());
  assert.equal(sum.known, true);
  assert.equal(sum.total, 88.5, '页面必须用服务端 total，而不是把维度加起来');
  assert.equal(sum.passed, false);
  assert.equal(sum.state, '不可构建');
  assert.equal(sum.tone, 't-err');
  assert.equal(sum.blocking, 1);
  assert.deepEqual(sum.unverified, ['TAC-01']);
  assert.match(sum.detail, /88\.50/);

  // 通过时结论翻成「可构建」，total 仍是服务端的数。
  const ok = evaluationSample();
  ok.gate = { applicable: true, passed: true, stale: [] };
  ok.record.passed = true;
  ok.total = 92;
  ok.record.blocking = [];
  ok.record.unverified = [];
  const passed = evaluationSummary(ok);
  assert.equal(passed.state, '可构建');
  assert.equal(passed.tone, 't-ok');
  assert.equal(passed.total, 92);
});

test('evaluationSummary 判不了给 unknown，不显示 0 分', () => {
  const na = evaluationSummary({ available: false, reason: '旧五块契约不适用评测' });
  assert.equal(na.known, false);
  assert.equal(na.total, null, '判不了不能显示 0 分');
  assert.equal(na.state, '判不了');
  assert.match(na.detail, /旧五块/);

  const none = evaluationSummary(null);
  assert.equal(none.known, false);
  assert.equal(none.total, null);
  assert.equal(none.state, '判不了');
});

test('evaluationSummary 带出失效原因（失效横幅读服务端 stale）', () => {
  const stale = evaluationSample();
  stale.gate = {
    applicable: true,
    passed: false,
    stale: [{ code: 'EVAL_STALE_AD', recorded: 'aaa', current: 'zzz', detail: 'AD 结构摘要变了' }],
    detail: 'AD 结构摘要变了，评测失效',
  };
  const sum = evaluationSummary(stale);
  assert.equal(sum.known, true);
  assert.equal(sum.state, '不可构建');
  assert.equal(sum.stale.length, 1);
  assert.equal(sum.stale[0].code, 'EVAL_STALE_AD');
  assert.match(sum.detail, /EVAL_STALE_AD/);
});

test('evaluationDimensions 按服务端得分画条，整维判不了标 excluded', () => {
  const dims = evaluationDimensions(evaluationSample());
  assert.equal(dims.known, true);
  assert.equal(dims.rows.length, 3);
  assert.equal(dims.rows[0].score, 20);
  assert.equal(dims.rows[0].ratio, 1);
  assert.equal(dims.rows[1].score, 7.5);
  assert.equal(dims.rows[1].ratio, 0.5);
  assert.equal(dims.rows[2].excluded, true, '整维不适用要显式标出来');
  assert.match(dims.rows[2].text, /判不了/);

  const unknown = evaluationDimensions(null);
  assert.equal(unknown.known, false);
  assert.equal(unknown.unknown, 'unknown');
  assert.match(unknown.text, /判不了/);
});

test('evaluationRows 逐项表：未核实高亮、扣分按判定算、na 不扣', () => {
  const rows = evaluationRows(evaluationSample().record);
  assert.equal(rows.known, true);
  assert.equal(rows.rows.length, 3);
  assert.equal(rows.unknownCount, 1);
  assert.equal(rows.rows[0].verdictLabel, '通过');
  assert.equal(rows.rows[0].tone, 't-ok');
  assert.equal(rows.rows[1].verdictLabel, '不通过');
  assert.equal(rows.rows[1].deduction, 7.5);
  assert.deepEqual(rows.rows[1].objects, ['PBC-002']);
  assert.equal(rows.rows[2].verdict, 'unknown');
  assert.equal(rows.rows[2].tone, 't-warn', '未核实必须高亮成待办，不能当通过');
  assert.match(rows.text, /1 项未核实/);

  const na = evaluationRows({ items: [{ checkId: 'PHY-01', verdict: 'na', weight: 10, score: 0 }] });
  assert.equal(na.rows[0].deduction, 0, '不适用不在有效项里，不该算扣分');

  const none = evaluationRows(null);
  assert.equal(none.known, false);
  assert.match(none.text, /判不了/);
});

test('evaluationReviewForm 只给 review 项，判据从服务端清单取', () => {
  const form = evaluationReviewForm(evaluationSample());
  assert.equal(form.rows.length, 2);
  assert.equal(form.rows[0].checkId, 'STR-01');
  assert.equal(form.rows[0].statement, '限界上下文边界讲得清');
  assert.equal(form.rows[0].unjudged, false);
  assert.equal(form.rows[1].verdict, 'unknown');
  assert.equal(form.rows[1].unjudged, true, '未给结论的项要高亮');
  assert.deepEqual(form.unjudged, ['TAC-02']);
  assert.match(form.text, /2 项需评审/);
});

test('reviewSubmittable 不可构建/未签名/有未核实项时禁用按钮', () => {
  const view = evaluationSample();
  const form = evaluationReviewForm(view);
  assert.equal(reviewSubmittable(view, form).usable, false);
  assert.match(reviewSubmittable(view, form).reason, /1 项还没有结论/);
  assert.deepEqual(reviewSubmittable(view, form).pending, ['TAC-02']);

  // 结论补齐后可以提交。
  const filled = evaluationReviewForm(view);
  filled.rows[1].verdict = 'pass';
  assert.equal(reviewSubmittable(view, filled).usable, true);

  // 未签名会话：服务端 canReview=false，按钮灰掉并给出服务端的原因。
  const unsigned = evaluationSample();
  unsigned.canReview = false;
  unsigned.reviewBlocked = '当前会话没有签名';
  const blocked = reviewSubmittable(unsigned, filled);
  assert.equal(blocked.usable, false);
  assert.match(blocked.reason, /没有签名/);

  // 判不了的对象：不能提交，且原因不是「0 分」。
  const missing = reviewSubmittable({ available: false, reason: '旧五块契约' }, filled);
  assert.equal(missing.usable, false);
  assert.match(missing.reason, /没有可评测的对象/);
});

// ---------- 构建后反查（Gitee #IL48ZS T12） ----------

import {
  tracebackDimensions,
  tracebackRows,
  tracebackStatusText,
  tracebackSummary,
  tracebackTone,
} from '../src/adDesign.js';

// tracebackView 是一份服务端视图（字段名与 bff.adTracebackResponse 一致）。
function tracebackView() {
  return {
    unit: 'bpa',
    version: '1.0.2',
    codeVersion: '1.0.1',
    commitNo: '1.0.1',
    testCommit: '1.0.1',
    counts: { ok: 3, missing: 1, extra: 1, deviated: 0, unverified: 1, unknown: 1 },
    passed: false,
    summary: '反查不通过：缺 1、多 1、偏 0、未验证 1、判不了 1',
    gate: { applicable: true, passed: false, code: 'AD_TRACEBACK_BLOCKED', detail: '反查不通过：…' },
    dimensions: [
      { key: 'route', label: '路由', status: 'ok', compared: 1, locations: [{ file: 'router.go', symbol: 'POST /api/accept', kind: 'route' }] },
      { key: 'event', label: '发布与消费', status: 'missing', compared: 0, missing: ['accept.submitted'] },
      { key: 'permission', label: '权限', status: 'unknown', reason: '代码里没有可识别的鉴权落点，权限判不了（缺代码侧证据）' },
      { key: 'migration', label: '数据库迁移', status: 'extra', extra: ['audit_extra'] },
      { key: 'field', label: '字段 / DTO', status: 'ok', compared: 2, note: '1 个 v2 聚合内实体不在生成物里，未参与字段比对' },
    ],
    rows: [
      {
        requirementId: 'REQ-001', apiKeys: ['POST /api/accept'], tableIds: ['acceptance'],
        runtimeAssertions: ['AT-001'], unverifiedAssertions: ['AT-001'],
        status: 'missing', route: 'development',
        issues: [{ code: 'TRACEBACK_MISSING', path: 'events', text: '契约事件主题 accept.submitted 在代码里缺 consumer 接线' }],
      },
      { requirementId: 'REQ-002', apiKeys: ['GET /api/accept/status'], status: 'ok' },
      { requirementId: '', tableIds: ['audit_extra'], status: 'extra', route: 'design',
        issues: [{ code: 'TRACEBACK_EXTRA', path: 'tables', text: '代码建了表 audit_extra，但已授权契约里没有这张表（越界写库）' }] },
    ],
  };
}

test('tracebackSummary 直接读服务端计数与结论，不自己累加', () => {
  const s = tracebackSummary(tracebackView());
  assert.equal(s.known, true);
  assert.equal(s.state, '不通过');
  assert.equal(s.tone, 't-err');
  assert.equal(s.counts.missing, 1);
  assert.match(s.detail, /缺 1/);
  const missing = tracebackSummary(null);
  assert.equal(missing.known, false);
  assert.equal(missing.state, '判不了');
});

test('tracebackSummary：只有判不了的格时显示「判不了」，不显示「不通过」', () => {
  const v = tracebackView();
  v.counts = { ok: 4, missing: 0, extra: 0, deviated: 0, unverified: 0, unknown: 1 };
  v.gate = { applicable: true, passed: false, code: 'AD_TRACEBACK_BLOCKED' };
  const s = tracebackSummary(v);
  assert.equal(s.state, '判不了');
  assert.equal(s.tone, 't-gray');
});

test('tracebackSummary：旧契约不适用时给「不适用」', () => {
  const v = tracebackView();
  v.gate = { applicable: false, passed: true, detail: '不适用：旧五块契约不要求反查' };
  const s = tracebackSummary(v);
  assert.equal(s.state, '不适用');
  assert.equal(s.tone, 't-gray');
});

test('tracebackDimensions 逐维给状态与判不了的原因', () => {
  const d = tracebackDimensions(tracebackView());
  assert.equal(d.known, true);
  assert.equal(d.rows.length, 5);
  const perm = d.rows.find((r) => r.key === 'permission');
  assert.equal(perm.status, 'unknown');
  assert.match(perm.reason, /权限判不了/);
  const field = d.rows.find((r) => r.key === 'field');
  assert.match(field.note, /未参与字段比对/);
  assert.match(d.text, /1 维判不了/);
  assert.equal(tracebackDimensions(null).known, false);
});

test('tracebackRows 按需求分组，未挂需求的行单独成组', () => {
  const r = tracebackRows(tracebackView());
  assert.equal(r.known, true);
  assert.equal(r.groups.length, 3);
  assert.equal(r.groups[0].requirementId, 'REQ-001');
  const last = r.groups[r.groups.length - 1];
  assert.equal(last.requirementId, '');
  assert.equal(last.title, '未挂需求');
  assert.equal(last.rows[0].routeLabel, '回设计并重新授权');
  assert.equal(r.groups[0].rows[0].routeLabel, '回开发');
  assert.equal(tracebackRows(null).known, false);
});

test('状态文案与色调：unknown 不等于 ok', () => {
  assert.equal(tracebackStatusText('ok'), '对得上');
  assert.equal(tracebackStatusText('unknown'), '判不了');
  assert.equal(tracebackTone('ok'), 't-ok');
  assert.notEqual(tracebackTone('unknown'), 't-ok');
  assert.equal(tracebackTone('missing'), 't-err');
  assert.equal(tracebackTone('extra'), 't-warn');
});

// ---------- 三轮评测：案例登记与轮次表（Gitee #IL48ZS T13） ----------
//
// 四组断言：案例行（盲测 / 不是有效盲测 / 判不了）、轮次表（首轮 / 修正后 / 回归）、
// 判不了不补零（澄清次数）、以及「没有登记案例」时显式说清不算盲测。

import {
  CASE_KIND_LABELS,
  evalCaseBlindText,
  evalCaseRows,
  evalRoundRows,
  evalRoundSummary,
} from '../src/adDesign.js';

function evalCaseView() {
  return {
    unit: 'bpa',
    etag: 'cases#1',
    cases: [
      {
        case: {
          id: 'case-blind', name: '新行业盲测', kind: 'blind', source: '独立评审人',
          brdVersion: 'v1.0', brdDigest: 'sha256:abc', tuned: false,
          sealed: {
            digest: 'sha256:seal', sealedAt: '12-19 10:00', sealedBy: 'PA',
            items: [
              { id: 'SA-01', kind: 'critical_path', statement: 'a', expectation: 'b' },
              { id: 'SA-02', kind: 'rejection', statement: 'c', expectation: 'd' },
            ],
          },
        },
        version: 1, blind: true, validate: [],
        sentence: '案例 case-blind · 盲测 · 第 1 轮 · 不是回归',
        trace: {
          rounds: [{ round: 1, roundKnown: true, recordId: 'EV-1', score: 88.5, scoreKnown: true }],
          summary: '首轮 88.50 分 · 1 轮 · 缺陷 0 项 · 盲测 · 澄清判不了',
        },
      },
      {
        case: { id: 'case-half', name: '半份盲测', kind: 'blind', sealed: {
          items: [{ id: 'SA-01', kind: 'critical_path', statement: 'a', expectation: 'b' }],
        } },
        version: 1, blind: false,
        validate: [{ code: 'EVAL_CASE_SEAL_MISSING', path: 'sealed', severity: 'block', text: '缺拒绝/异常断言' }],
        trace: { rounds: [], summary: '判不了：案例 case-half 还没有评测记录' },
      },
      {
        case: { id: 'case-brd', name: '脱敏业务 BRD', kind: 'business_brd', tuned: true, tunedReason: '设计运行 run-1 用过' },
        version: 2, blind: false, validate: [],
        trace: { rounds: [], summary: '判不了：案例 case-brd 还没有评测记录' },
      },
    ],
    unregistered: ['case-legacy'],
    guidelines: [],
  };
}

test('evalCaseRows 摆案例：盲测 / 不是有效盲测 / 已用过，判定读服务端', () => {
  const r = evalCaseRows(evalCaseView());
  assert.equal(r.known, true);
  assert.equal(r.rows.length, 3);
  assert.equal(r.blind, 1);
  const blind = r.rows[0];
  assert.equal(blind.kindLabel, CASE_KIND_LABELS.blind);
  assert.equal(blind.blind, true);
  assert.equal(blind.sealed.complete, true);
  assert.equal(blind.sealed.critical, 1);
  assert.equal(blind.sealed.rejection, 1);
  // 封存不完整：服务端判 blind=false，页面写「不是有效盲测」，不自己判成盲测。
  const half = r.rows[1];
  assert.equal(half.blind, false);
  assert.equal(half.blindLabel, '不是有效盲测');
  assert.match(evalCaseBlindText(half), /不是有效盲测/);
  // 已用过的业务案例：不是盲测，原因来自服务端。
  const brd = r.rows[2];
  assert.equal(brd.tuned, true);
  assert.equal(brd.tunedReason, '设计运行 run-1 用过');
  assert.match(evalCaseBlindText(brd), /不是盲测/);
  assert.deepEqual(r.unregistered, ['case-legacy']);
});

test('evalCaseRows 没有登记时判不了，并说清「不算盲测」', () => {
  const r = evalCaseRows({ cases: [] });
  assert.equal(r.known, false);
  assert.match(r.text, /不算盲测/);
  assert.equal(evalCaseRows(null).known, false);
});

test('evalRoundRows 逐轮摆表：轮次判不了写 unknown，不按序补 1、2、3', () => {
  const r = evalRoundRows({
    rounds: [
      { round: 1, roundKnown: true, recordId: 'EV-1', score: 88.5, scoreKnown: true, passed: false,
        blind: 'yes', defects: ['ADR-02'], blocking: 1, interventions: 0, rework: false },
      { round: 0, roundKnown: false, recordId: 'EV-0', score: 90, scoreKnown: true, passed: true,
        blind: 'unknown', defects: [], blocking: 0, interventions: 1, rework: false },
    ],
  });
  assert.equal(r.known, true);
  assert.equal(r.rows.length, 2);
  assert.equal(r.rows[0].roundLabel, '第 1 轮');
  assert.equal(r.rows[0].blindLabel, '盲测');
  assert.deepEqual(r.rows[0].defects, ['ADR-02']);
  assert.equal(r.rows[1].round, null);
  assert.equal(r.rows[1].roundLabel, '轮次判不了');
  assert.equal(r.rows[1].blindLabel, '盲测判不了');
  assert.match(r.text, /1 轮未通过/);
  assert.equal(evalRoundRows(null).known, false);
});

test('evalRoundSummary 首轮 / 修正后 / 回归 / 澄清判不了', () => {
  const s = evalRoundSummary({
    rounds: [{ round: 1, roundKnown: true }, { round: 2, roundKnown: true }, { round: 3, roundKnown: true }],
    firstScore: 88.5, firstScoreKnown: true,
    latestScore: 94, latestScoreKnown: true,
    revised: [{ round: 2, recordId: 'EV-2', score: 93, scoreKnown: true, regression: false }],
    rework: 1, regression: true, regressionRounds: [3],
    blind: 'yes', defects: ['ADR-02'], interventions: 0,
    clarifications: 0, clarificationsKnown: false,
    clarificationsNote: '评测记录没有澄清字段：判不了',
    summary: '首轮 88.50 分 · 最新 94.00 分 · 3 轮 · 返工 1 次 · 含升级回归',
    unknown: ['clarifications'],
  });
  assert.equal(s.known, true);
  assert.equal(s.firstLabel, '88.50');
  assert.equal(s.latestLabel, '94.00');
  assert.equal(s.revised.length, 1);
  assert.equal(s.revised[0].scoreLabel, '93.00');
  assert.equal(s.rework, 1);
  assert.equal(s.regression, true);
  assert.deepEqual(s.regressionRounds, [3]);
  assert.equal(s.blindLabel, '盲测');
  // 澄清判不了：给 null，不给 0。
  assert.equal(s.clarifications, null);
  assert.match(s.clarificationNote, /判不了/);
  assert.deepEqual(s.unknown, ['clarifications']);
  // 没有轮次表：判不了，不编首轮分。
  const empty = evalRoundSummary(null);
  assert.equal(empty.known, false);
  assert.equal(empty.first, null);
});
