// PBC AD 南北向/东西向接口与事件清单点击切换详情回归测试（Gitee #IL6RAQ）。
// 覆盖：
// 1. 默认收起全局右栏（S.rpOpen = false）下，南北向接口、东西向接口、事件清单点击任意条目即时更新页内详情；
// 2. 默认选中首条、点击切换高亮态（.on / aria-current）、点击后详情容器 scrollTop 归零；
// 3. 目录筛选、未标方向接口/事件可点击、eventSpecs 投递策略与 traceLinks 关联追溯真实展示；
// 4. 样式不变量：.arch-catalog 视口限高 + .arch-directory / .arch-detail 独立滚动，防止长列表右侧大片空白；
// 5. EasyList 广告拦截防碰撞门禁（#IL6X80）：严禁在模板与样式中使用 .ad-detail / .ad-field / .ad-bar / .ad-grid / .ad-row / .ad-table / .ad-tabs 等命中全局隐藏规则的类名。
// 运行：node --test web/test/adApiClickDetail.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import * as Vue from 'vue';
import { compileScript, parse } from 'vue/compiler-sfc';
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
const adDesignPanelSource = fs.readFileSync(
  path.resolve(__dirname, '../src/components/ADDesignPanel.vue'),
  'utf8',
);
const appCssSource = fs.readFileSync(
  path.resolve(__dirname, '../src/styles/app.css'),
  'utf8',
);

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
      this.scrollTop = 0;
    }
    addEventListener() {}
    removeEventListener() {}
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
    setElementText: (el, text) => {
      el.childNodes = text === '' ? [] : [new TextNode(text)];
    },
    insert: (child, parent, anchor) => {
      if (child.parentNode) {
        const oldIdx = child.parentNode.childNodes.indexOf(child);
        if (oldIdx >= 0) child.parentNode.childNodes.splice(oldIdx, 1);
      }
      child.parentNode = parent;
      if (anchor) {
        const idx = parent.childNodes.indexOf(anchor);
        if (idx >= 0) {
          parent.childNodes.splice(idx, 0, child);
          return;
        }
      }
      parent.childNodes.push(child);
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

  function textOf(node) {
    if (!node) return '';
    if (node.type === 'text') return node.text;
    if (node.type === 'element') return node.childNodes.map(textOf).join('');
    return '';
  }

  function findAllByTestId(node, id, out = []) {
    if (!node || node.type !== 'element') return out;
    if (node.props['data-testid'] === id) out.push(node);
    for (const child of node.childNodes) findAllByTestId(child, id, out);
    return out;
  }

  function findByTestId(node, id) {
    return findAllByTestId(node, id)[0] || null;
  }

  function hasClass(node, cls) {
    const raw = node && node.props && node.props.class;
    if (typeof raw === 'string') return raw.split(/\s+/).includes(cls);
    return false;
  }

  return { root: new ElementNode('root'), renderer, textOf, findByTestId, findAllByTestId, hasClass };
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
      if (trimmed.startsWith('{')) {
        const destructured = trimmed.replace(/\bas\b/g, ':');
        return `${lookup}\nconst ${destructured} = ${modVar};`;
      }
      if (trimmed.startsWith('*')) {
        const name = trimmed.replace(/^\*\s+as\s+/, '');
        return `${lookup}\nconst ${name} = ${modVar};`;
      }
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

function buildDeviceDomainAdDesign() {
  const nsList = [
    {
      id: 'API-001',
      name: '查询设备台账列表',
      method: 'GET',
      path: '/api/assets',
      direction: 'north_south',
      providerPbcId: 'PBC-002',
      providerComponentId: 'CMP-001',
      consumers: ['ACT-001', 'ACT-011'],
      request: '分页、筛选、关键字',
      response: '设备台账12列分页数据',
    },
    {
      id: 'API-005',
      name: '发起设备调拨',
      method: 'POST',
      path: '/api/assets/{assetCode}/transfer',
      direction: 'north_south',
      providerPbcId: 'PBC-002',
      providerComponentId: 'CMP-001',
      consumers: ['ACT-001'],
      request: '调出/调入组织与空间、生效日期、原因',
      response: '调拨单号与审批状态',
      errors: [{ code: 'E_ASSET_TRANSFER_IN_PROGRESS', meaning: '同一设备同时只允许一个在途调拨或报废流程' }],
    },
    ...Array.from({ length: 10 }, (_, idx) => ({
      id: `API-1${String(idx + 1).padStart(2, '0')}`,
      name: `运行监测接口 ${idx + 1}`,
      method: idx % 2 === 0 ? 'GET' : 'PUT',
      path: `/api/run/metrics/${idx + 1}`,
      direction: 'north_south',
      providerPbcId: 'PBC-002',
      providerComponentId: 'CMP-002',
      consumers: ['ACT-001'],
      request: `参数 ${idx + 1}`,
      response: `结果 ${idx + 1}`,
    })),
  ];
  const ewList = [
    {
      id: 'API-008',
      name: '拉取主数据差异',
      method: 'POST',
      path: '/api/assets/sync-diff',
      direction: 'east_west',
      providerPbcId: 'PBC-002',
      providerComponentId: 'CMP-001',
      consumers: ['ACT-018'],
      request: '拉取说明与来源系统',
      response: '新增/修改/同名冲突差异清单',
    },
    {
      id: 'API-040',
      name: '接收物联测点数据',
      method: 'POST',
      path: '/api/run/telemetry',
      direction: 'east_west',
      providerPbcId: 'PBC-002',
      providerComponentId: 'CMP-002',
      consumers: ['ACT-016'],
      request: '测点数据与质量码',
      response: '接收结果与拒收计数',
      errors: [{ code: 'E_TELEMETRY_DEVICE_DISABLED', meaning: '设备停用后仍上报数据拒收并计数' }],
    },
  ];
  const unlabeledApis = [
    {
      id: 'API-999',
      name: '历史未标方向接口',
      method: 'GET',
      path: '/api/legacy/ping',
      providerPbcId: 'PBC-002',
      providerComponentId: 'CMP-001',
    },
  ];
  const pubEvents = [
    {
      id: 'EVT-001',
      name: '设备已创建',
      topic: 'asset.created',
      direction: 'pub',
      payload: '设备编码、KKS、分类、空间节点',
      producerPbcId: 'PBC-002',
      producerComponentId: 'CMP-001',
      consumers: ['PBC-003'],
    },
    {
      id: 'EVT-003',
      name: '设备已调拨',
      topic: 'asset.transferred',
      direction: 'pub',
      payload: '设备编码、调出/调入组织与空间',
      producerPbcId: 'PBC-002',
      producerComponentId: 'CMP-001',
      consumers: ['PBC-003'],
    },
  ];
  const subEvents = [
    {
      id: 'EVT-010',
      name: '工单已闭环',
      topic: 'wo.closed',
      direction: 'sub',
      payload: '工单编号、设备编码、完成时间',
      producerPbcId: 'PBC-003',
      consumers: ['PBC-002'],
    },
  ];
  const design = {
    actors: [
      { id: 'ACT-001', name: '园区管理员' },
      { id: 'ACT-011', name: '数字化专员' },
      { id: 'ACT-016', name: '物联接入域' },
      { id: 'ACT-018', name: '主数据平台' },
    ],
    pbcs: [
      { id: 'PBC-002', name: '设备与运行域', responsibility: '设备台账与运行监测' },
      { id: 'PBC-003', name: '维护与安全域', responsibility: '工单与巡检' },
    ],
    components: [
      { id: 'CMP-001', name: '设备台账服务', ownerPbcId: 'PBC-002', port: 8081 },
      { id: 'CMP-002', name: '运行管理服务', ownerPbcId: 'PBC-002', port: 8082 },
    ],
    aggregates: [
      { id: 'AGG-001', name: '设备台账聚合', root: '设备', pbcId: 'PBC-002' },
    ],
    tables: [
      { id: 'TBL-001', name: 'asset_device', cnName: '设备台账表', aggregateId: 'AGG-001', pbcId: 'PBC-002', columns: [] },
    ],
    apis: [...nsList, ...ewList, ...unlabeledApis],
    events: [...pubEvents, ...subEvents],
    apiSpecs: [
      { id: 'ASPC-005', apiId: 'API-005', auth: 'RBAC(asset:transfer)', idempotencyKey: 'assetCode+requestId' },
    ],
    eventSpecs: [
      {
        id: 'ESPC-003',
        topic: 'asset.transferred',
        direction: 'pub',
        producerPbcId: 'PBC-002',
        retryPolicy: '指数退避3次',
        idempotencyKey: 'assetCode+transferId',
        orderingKey: 'assetCode',
        dlqTopic: 'asset.transferred.dlq',
      },
    ],
    requirements: [{ id: 'REQ-004', title: '设备调拨管理' }],
    acceptanceScenarios: [{ id: 'AT-005', name: '在途调拨拦截重复发起' }],
    traceLinks: [
      { fromType: 'requirement', fromId: 'REQ-004', toType: 'api', toId: 'API-005' },
      { fromType: 'requirement', fromId: 'REQ-004', toType: 'aggregate', toId: 'AGG-001' },
      { fromType: 'requirement', fromId: 'REQ-004', toType: 'table', toId: 'TBL-001' },
      { fromType: 'requirement', fromId: 'REQ-004', toType: 'useCase', toId: 'UC-005' },
      { fromType: 'useCase', fromId: 'UC-005', toType: 'acceptanceScenario', toId: 'AT-005' },
    ],
    datastores: [],
    middleware: [],
    pbcSequences: [],
  };
  return {
    version: '1.0.2',
    status: 'draft',
    source: 'draft',
    stageScope: 'pbc_detail',
    design,
    pbcGroups: [
      {
        pbc: { ...design.pbcs[0], aggregateCount: 1, tableCount: 1, apiCount: design.apis.length, eventCount: design.events.length },
        components: design.components,
        aggregates: design.aggregates,
        tables: design.tables,
        apis: design.apis,
        events: design.events,
        datastores: [],
        middleware: [],
        sequences: [],
      },
    ],
    apis: { northSouth: nsList, eastWest: ewList, unlabeled: unlabeledApis },
    events: { published: pubEvents, subscribed: subEvents, unlabeled: [] },
    unowned: { datastores: [], middleware: [] },
    sequences: { system: [], pbc: [] },
    coverage: { missing: [] },
    validation: { issues: [] },
    authorization: { authorized: false },
    grants: [],
    actions: { canAuthorize: true, canRevokeAuthorization: false, canRollback: false },
    project: {
      actorNames: { 'ACT-001': '园区管理员', 'ACT-011': '数字化专员', 'ACT-016': '物联接入域', 'ACT-018': '主数据平台' },
      pbcNames: { 'PBC-002': '设备与运行域', 'PBC-003': '维护与安全域' },
      subscriptions: [],
      eventFlows: [],
    },
  };
}

test('PBCADPanel 样式保证主从分栏双栏独立滚动与窄屏限高，并杜绝 EasyList 广告拦截类名碰撞 (#IL6X80)', () => {
  assert.match(pbcAdPanelSource, /\.arch-catalog\s*\{[\s\S]*?display:\s*flex;[\s\S]*?max-height:\s*clamp\(/);
  assert.match(pbcAdPanelSource, /\.arch-directory\s*\{[\s\S]*?min-height:\s*0;[\s\S]*?overflow-y:\s*auto;/);
  assert.match(pbcAdPanelSource, /\.arch-detail\s*\{[\s\S]*?min-height:\s*0;[\s\S]*?overflow-y:\s*auto;/);
  assert.match(pbcAdPanelSource, /@media\s*\(max-width:\s*820px\)[\s\S]*?\.arch-directory\s*\{[\s\S]*?max-height:\s*220px;/);

  // EasyList easylist_general_hide.txt 精确命中的全局元素隐藏类名门禁（##.<class> -> display:none !important）
  const forbiddenEasyListClasses = [
    'ad-detail',
    'ad-field',
    'ad-bar',
    'ad-grid',
    'ad-row',
    'ad-table',
    'ad-tabs',
    'ad-box',
    'ad-drawer',
  ];
  for (const [name, src] of [
    ['PBCADPanel.vue', pbcAdPanelSource],
    ['ADDesignPanel.vue', adDesignPanelSource],
    ['app.css', appCssSource],
  ]) {
    const noComments = src
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/<!--[\s\S]*?-->/g, '');
    for (const cls of forbiddenEasyListClasses) {
      const classAttrRe = new RegExp(`class="[^"]*\\b${cls}\\b`);
      const cssSelRe = new RegExp(`\\.${cls}(?![A-Za-z0-9_-])`);
      assert.doesNotMatch(noComments, classAttrRe, `${name} 模板禁止使用命中 EasyList 隐藏规则的 class="${cls}"`);
      assert.doesNotMatch(noComments, cssSelRe, `${name} 样式禁止使用命中 EasyList 隐藏规则的选择器 .${cls}`);
    }
  }
});

test('adWorkbench 纯函数：apiDetailRows/eventDetailRows/apiTrace/filterCatalogItems 覆盖规格、追溯与容错', () => {
  const view = buildDeviceDomainAdDesign();
  const api5 = view.apis.northSouth[1];
  const trace = adWorkbench.apiTrace(view, 'PBC-002', api5);
  assert.equal(trace.aggregates.length, 1);
  assert.equal(trace.tables.length, 1);
  assert.equal(trace.at.length, 1);

  const spec = adWorkbench.findApiSpec(view, api5);
  assert.equal(spec.auth, 'RBAC(asset:transfer)');
  const rows = adWorkbench.apiDetailRows(api5, (id) => ({ 'ACT-001': '园区管理员' }[id] || id), { apiSpec: spec, trace });
  assert.ok(rows.some((r) => r.label === '鉴权' && r.value === 'RBAC(asset:transfer)'));
  assert.ok(rows.some((r) => r.label === '幂等' && r.value === 'assetCode+requestId'));
  assert.ok(rows.some((r) => r.label === '关联聚合' && r.value.includes('设备台账聚合')));
  assert.ok(rows.some((r) => r.label === '关联物理表' && r.value.includes('设备台账表')));
  assert.ok(rows.some((r) => r.label === '关联验收用例' && r.value.includes('AT-005')));

  // 字符串错误项与对象请求体容错，不输出 undefined 或 [object Object]
  const safeRows = adWorkbench.apiDetailRows({
    name: '容错接口',
    method: 'POST',
    path: '/api/safe',
    request: { a: 1 },
    errors: ['E_RAW_STR', { code: 'E_OBJ', meaning: '对象错误' }],
  });
  assert.ok(safeRows.some((r) => r.label === '请求 Schema' && r.value === '{"a":1}'));
  assert.ok(safeRows.some((r) => r.label === '错误码' && r.value === 'E_RAW_STR、E_OBJ 对象错误'));

  const ev3 = view.events.published[1];
  const evSpec = adWorkbench.findEventSpec(view, ev3);
  const evRows = adWorkbench.eventDetailRows(ev3, (id) => ({ 'PBC-002': '设备与运行域', 'CMP-001': '设备台账服务', 'PBC-003': '维护与安全域' }[id] || id), { eventSpec: evSpec });
  assert.ok(evRows.some((r) => r.label === '生产者' && r.value === '设备与运行域（PBC-002） / 设备台账服务（CMP-001）'));
  assert.ok(evRows.some((r) => r.label === '消费者' && r.value === '维护与安全域（PBC-003）'));
  assert.ok(evRows.some((r) => r.label === '投递策略' && r.value.includes('重试：指数退避3次') && r.value.includes('死信：asset.transferred.dlq')));

  assert.equal(adWorkbench.filterCatalogItems(view.apis.northSouth, '调拨', 'api').length, 1);
  assert.equal(adWorkbench.filterCatalogItems(view.events.published, 'transferred', 'event').length, 1);
});

test('默认收起全局右栏（rpOpen=false）时点击南北向/东西向接口与事件清单即时切换页内详情并重置滚动位置', async () => {
  const host = createMemoryHost();
  const capturedErrors = [];
  const stubComp = Vue.defineComponent({ render: () => Vue.h('div', { class: 'stub' }) });

  const PBCADPanel = compileSFC('PBCADPanel.vue', pbcAdPanelSource, {
    '../store.js': {
      S: Vue.reactive({
        projId: 'pb77f',
        pbcId: 'pbc-2d63df9e',
        rpOpen: false, // 明确模拟默认隐藏全局右栏
        tick: 0,
        stateStatus: 'ready',
        state: { pbc: 'pbc-2d63df9e', versions: { ad: [{ v: '1.0.2' }] } },
      }),
      refresh: async () => {},
      refreshUnit: async () => {},
      toast: () => {},
    },
    '../api.js': {
      api: {
        adDesign: async () => buildDeviceDomainAdDesign(),
        adOverviewCandidate: async () => buildDeviceDomainAdDesign(),
      },
    },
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
      return () => Vue.h(PBCADPanel, {
        unit: 'pbc-2d63df9e',
        project: 'pb77f',
        readonly: false,
      });
    },
  }));
  app.config.errorHandler = (err) => capturedErrors.push(err);

  try {
    app.mount(host.root);
    await flushPromises();

    // 1) 切到「南北向接口」：默认选中首条 API-001 并高亮
    host.findByTestId(host.root, 'ad-pbc-tab-api-ns').listeners.click();
    await flushPromises();

    let nsItems = host.findAllByTestId(host.root, 'ad-api-item');
    assert.equal(nsItems.length, 13, '应渲染 12 条南北向 + 1 条未标方向可点击条目');
    assert.equal(host.hasClass(nsItems[0], 'on'), true, '默认首条接口应高亮');
    assert.equal(nsItems[0].props['aria-current'], 'true');

    let detail = host.findByTestId(host.root, 'ad-api-detail');
    assert.equal(detail.props['data-api'], 'API-001');
    assert.match(host.textOf(detail), /查询设备台账列表/);
    assert.match(host.textOf(detail), /GET \/api\/assets/);

    // 模拟详情面板已滚动，再点击第 2 条（POST 发起设备调拨）
    detail.scrollTop = 320;
    nsItems[1].listeners.click();
    await flushPromises();

    nsItems = host.findAllByTestId(host.root, 'ad-api-item');
    assert.equal(host.hasClass(nsItems[0], 'on'), false, '切换后旧条目应取消高亮');
    assert.equal(host.hasClass(nsItems[1], 'on'), true, '点击的新条目应立即高亮');
    detail = host.findByTestId(host.root, 'ad-api-detail');
    assert.equal(detail.props['data-api'], 'API-005');
    assert.equal(detail.scrollTop, 0, '切换条目后详情面板应重置 scrollTop=0');
    const api5Text = host.textOf(detail);
    assert.match(api5Text, /发起设备调拨/);
    assert.match(api5Text, /POST \/api\/assets\/\{assetCode\}\/transfer/);
    assert.match(api5Text, /E_ASSET_TRANSFER_IN_PROGRESS/);
    assert.match(api5Text, /设备台账聚合/);
    assert.match(api5Text, /设备台账表/);
    assert.match(api5Text, /AT-005/);

    // 目录筛选：输入「调拨」只保留匹配条目，详情区依然可读
    const searchInput = host.findByTestId(host.root, 'ad-api-search');
    assert.ok(searchInput, '超过 6 条接口时应显示目录筛选框');
    searchInput.listeners.input({ target: { value: '调拨' } });
    await flushPromises();
    assert.equal(host.findAllByTestId(host.root, 'ad-api-item').length, 1);
    searchInput.listeners.input({ target: { value: '' } });
    await flushPromises();
    nsItems = host.findAllByTestId(host.root, 'ad-api-item');

    // 点击未标方向接口也可查看详情
    nsItems[nsItems.length - 1].listeners.click();
    await flushPromises();
    detail = host.findByTestId(host.root, 'ad-api-detail');
    assert.equal(detail.props['data-api'], 'API-999');
    assert.match(host.textOf(detail), /历史未标方向接口/);

    // 2) 切到「东西向接口」：默认选中 API-008，点击切换到 API-040
    host.findByTestId(host.root, 'ad-pbc-tab-api-ew').listeners.click();
    await flushPromises();

    let ewItems = host.findAllByTestId(host.root, 'ad-api-item');
    assert.ok(ewItems.length >= 2);
    detail = host.findByTestId(host.root, 'ad-api-detail');
    assert.equal(detail.props['data-api'], 'API-008');
    assert.match(host.textOf(detail), /拉取主数据差异/);

    ewItems[1].listeners.click();
    await flushPromises();
    detail = host.findByTestId(host.root, 'ad-api-detail');
    assert.equal(detail.props['data-api'], 'API-040');
    assert.match(host.textOf(detail), /接收物联测点数据/);
    assert.match(host.textOf(detail), /E_TELEMETRY_DEVICE_DISABLED/);

    // 3) 切到「事件清单」：默认选中 EVT-001，点击切换到 EVT-003 与订阅事件 EVT-010
    host.findByTestId(host.root, 'ad-pbc-tab-event').listeners.click();
    await flushPromises();

    let evItems = host.findAllByTestId(host.root, 'ad-event-item');
    assert.equal(evItems.length, 3);
    assert.equal(host.hasClass(evItems[0], 'on'), true);
    let evDetail = host.findByTestId(host.root, 'ad-event-detail');
    assert.equal(evDetail.props['data-topic'], 'asset.created');

    evDetail.scrollTop = 210;
    evItems[1].listeners.click();
    await flushPromises();
    evDetail = host.findByTestId(host.root, 'ad-event-detail');
    assert.equal(evDetail.props['data-topic'], 'asset.transferred');
    assert.equal(evDetail.scrollTop, 0, '切换事件后详情面板应重置 scrollTop=0');
    const ev3Text = host.textOf(evDetail);
    assert.match(ev3Text, /设备已调拨/);
    assert.match(ev3Text, /重试：指数退避3次/);
    assert.match(ev3Text, /死信：asset\.transferred\.dlq/);

    evItems[2].listeners.click();
    await flushPromises();
    evDetail = host.findByTestId(host.root, 'ad-event-detail');
    assert.equal(evDetail.props['data-topic'], 'wo.closed');
    assert.match(host.textOf(evDetail), /工单已闭环/);

    assert.deepEqual(capturedErrors, [], `全流程切换不得有未捕获异常：${capturedErrors.map((e) => e.message).join('; ')}`);
  } finally {
    app.unmount();
  }
});

test('三态互斥：hasUnitAD=true 且 ad-design 加载中仅展示骨架屏，严禁闪现「尚未生成 PBC 详细 AD」卡片；切单元即时清旧态', async () => {
  const host = createMemoryHost();
  const capturedErrors = [];
  const stubComp = Vue.defineComponent({ render: () => Vue.h('div', { class: 'stub' }) });

  let resolveAdDesign;
  const storeState = Vue.reactive({
    projId: 'p0f03',
    pbcId: 'pbc-77a790af',
    rpOpen: false,
    tick: 0,
    stateStatus: 'ready',
    state: {
      pbc: 'pbc-77a790af',
      versions: { ad: [{ v: '1.0.1', st: 'draft' }] },
      pbcDesign: {
        unitId: 'pbc-77a790af',
        pbcId: 'PBC-002',
        pbcName: '设备与运行域',
        macroBound: true,
        pbcResponsibility: '设备全生命周期台账与运行监测',
        pbcBoundary: '对外提供设备查询与调拨契约，不处理工单派发',
        canGenerate: true,
        inputs: { prd: { ready: true, version: '1.0.1' } },
      },
    },
  });
  const activeUnit = Vue.ref('pbc-77a790af');

  const PBCADPanel = compileSFC('PBCADPanel.vue', pbcAdPanelSource, {
    '../store.js': { S: storeState, refresh: async () => {}, refreshUnit: async () => {}, toast: () => {} },
    '../api.js': {
      api: {
        adDesign: () => new Promise((res) => { resolveAdDesign = res; }),
        adOverviewCandidate: async () => buildDeviceDomainAdDesign(),
      },
    },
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
      return () => Vue.h(PBCADPanel, {
        unit: activeUnit.value,
        project: 'p0f03',
        readonly: false,
      });
    },
  }));
  app.config.errorHandler = (err) => capturedErrors.push(err);

  try {
    app.mount(host.root);
    await flushPromises();

    // 状态 A（加载中）：已有 AD 1.0.1 且 ad-design 尚未返回
    const loadingBox = host.findByTestId(host.root, 'ad-pbc-loading');
    assert.ok(loadingBox, 'hasUnitAD=true 且 ad-design 加载中时必须展示骨架屏');
    assert.match(host.textOf(loadingBox), /正在加载 PBC 详细 AD 结构视图（AD 1\.0\.1）/);
    const loadingTag = host.findByTestId(host.root, 'ad-pbc-loading-tag');
    assert.ok(loadingTag, '顶栏应展示轻量「正在加载 AD 1.0.1…」徽标');
    assert.match(host.textOf(loadingTag), /正在加载 AD 1\.0\.1/);
    assert.equal(host.findByTestId(host.root, 'ad-pbc-macro-skeleton-tag'), null, '加载中严禁误显示「已绑定宏观边界 · 待生成详细 AD」');
    assert.equal(host.findByTestId(host.root, 'pbc-ad-two-stage'), null, '加载中严禁误闪现「尚未生成 PBC 详细 AD」卡片');
    assert.equal(host.findByTestId(host.root, 'pbc-ad-generate-detail'), null, '加载中严禁出现「基于 PRD / AT 生成 PBC 详细 AD」按钮');

    // 接口返回 → 状态 C（已加载完整详细 AD）
    resolveAdDesign(buildDeviceDomainAdDesign());
    await flushPromises();
    assert.equal(host.findByTestId(host.root, 'ad-pbc-loading'), null, '加载完成后骨架屏应收起');
    assert.equal(host.findByTestId(host.root, 'pbc-ad-two-stage'), null, '已有详细 AD 时不展示未生成引导卡');
    assert.ok(host.findByTestId(host.root, 'ad-pbc-tab-api-ns'), '应渲染完整 8 页签详细 AD');

    // 切换到另一已有 AD 的单元 → 立即切回状态 A 骨架屏，不残留旧单元也不闪「尚未生成」
    storeState.state = {
      pbc: 'pbc-other',
      versions: { ad: [{ v: '2.0.0', st: 'accepted' }] },
      pbcDesign: { unitId: 'pbc-other', pbcName: '维护与安全域', macroBound: true, canGenerate: true },
    };
    activeUnit.value = 'pbc-other';
    await flushPromises();
    assert.ok(host.findByTestId(host.root, 'ad-pbc-loading'), '切换单元后在新 ad-design 返回前应立即显示骨架屏');
    assert.equal(host.findByTestId(host.root, 'pbc-ad-two-stage'), null, '切换单元加载中严禁闪现「尚未生成」卡片');
    assert.equal(host.findByTestId(host.root, 'ad-pbc-tab-api-ns'), null, '切换单元后严禁残留旧单元的 8 页签');

    // 状态 B（确实无 AD 版本）→ 展示阶段二引导卡且边界文案为「对外边界：」（非「非职责边界：」）
    storeState.state = {
      pbc: 'pbc-empty',
      versions: { ad: [] },
      pbcDesign: {
        unitId: 'pbc-empty',
        pbcId: 'PBC-004',
        pbcName: '能碳管理域',
        macroBound: true,
        pbcResponsibility: '能耗统计与碳排核算',
        pbcBoundary: '仅消费设备计量遥测，不直接控制设备',
        canGenerate: true,
        inputs: { prd: { ready: true, version: '1.0.1' } },
      },
    };
    activeUnit.value = 'pbc-empty';
    await flushPromises();
    assert.equal(host.findByTestId(host.root, 'ad-pbc-loading'), null);
    assert.ok(host.findByTestId(host.root, 'ad-pbc-macro-skeleton-tag'));
    const stage2 = host.findByTestId(host.root, 'pbc-ad-two-stage');
    assert.ok(stage2, '明确无 AD 版本时应展示阶段二引导卡');
    const stage2Text = host.textOf(stage2);
    assert.match(stage2Text, /对外边界：仅消费设备计量遥测/);
    assert.doesNotMatch(stage2Text, /非职责边界：/);

    assert.deepEqual(capturedErrors, [], `三态切换不得有未捕获异常：${capturedErrors.map((e) => e.message).join('; ')}`);
  } finally {
    app.unmount();
  }
});

// 基于测试环境 p0f03/pbc-52e84a0f（物联接入域）与 p0f03/pbc-77a790af（设备与运行域）只读采集的真实结构样本
function buildP0f03Sample(unitKey) {
  if (unitKey === 'pbc-52e84a0f') {
    const nsApis = [
      { id: 'API-001', name: '注册设备', method: 'POST', path: '/api/iot/devices', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '设备标识、名称、类型、协议、接入地址、采集周期、认证方式、功能位置KKS', response: '设备ID、状态已注册-未认证、密钥一次性返回', errors: [{ code: 'E_DEVICE_DUPLICATE', meaning: '设备标识在租户内已存在' }] },
      { id: 'API-002', name: '查询接入台账', method: 'GET', path: '/api/iot/devices', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '分页、关键字', response: '设备接入台账列表' },
      { id: 'API-003', name: '批量补关联业务设备', method: 'POST', path: '/api/iot/devices/batch-link', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '映射清单', response: '补关联结果' },
      { id: 'API-004', name: '重置设备密钥', method: 'POST', path: '/api/iot/devices/{deviceId}/secret/reset', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '设备ID', response: '新密钥' },
      { id: 'API-005', name: '停用设备', method: 'POST', path: '/api/iot/devices/{deviceId}/disable', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '设备ID、停用原因', response: '设备状态停用' },
      { id: 'API-006', name: '下线设备', method: 'POST', path: '/api/iot/devices/{deviceId}/offline', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '设备ID', response: '下线结果' },
      { id: 'API-007', name: '查询认证失败记录', method: 'GET', path: '/api/iot/devices/auth-failures', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '时间范围', response: '失败记录列表' },
    ];
    const ewApis = [
      { id: 'API-031', name: '设备数据上报', method: 'POST', path: '/api/iot/ingest/telemetry', direction: 'east_west', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-016'], request: '设备标识、测点数据、质量码、时间戳', response: '写入结果' },
    ];
    const pubEvents = [
      { id: 'EVT-001', name: '设备已注册', topic: 'iot.device.registered', direction: 'pub', producerPbcId: 'PBC-001', producerComponentId: 'CMP-001', consumers: ['PBC-002'], payload: '设备ID、设备标识、功能位置KKS、协议、注册时间' },
    ];
    return {
      unit: 'pbc-52e84a0f',
      version: '1.0.4',
      stageScope: 'pbc_detail',
      pbcGroups: [{ pbc: { id: 'PBC-001', name: '物联接入域' }, components: [{ id: 'CMP-001', name: 'iot-ingest-service' }], aggregates: [], tables: [], apis: [...nsApis, ...ewApis], events: pubEvents, sequences: [] }],
      apis: { northSouth: nsApis, eastWest: ewApis, unlabeled: [] },
      events: { published: pubEvents, subscribed: [], unlabeled: [] },
      apiSpecs: [],
      eventSpecs: [],
      traceLinks: [],
      unowned: { datastores: [], middleware: [] },
      sequences: { system: [], pbc: [] },
      coverage: { missing: [] },
      validation: { issues: [] },
      authorization: { authorized: false },
      grants: [],
      actions: { canAuthorize: true, canRevokeAuthorization: false, canRollback: false },
      project: { actorNames: { 'ACT-001': '园区管理员', 'ACT-016': '园区边缘网关' }, pbcNames: { 'PBC-001': '物联接入域', 'PBC-002': '设备与运行域' }, subscriptions: [], eventFlows: [] },
    };
  }
  const nsApis = [
    { id: 'API-001', name: '查询设备台账列表', method: 'GET', path: '/api/asset/list', direction: 'north_south', providerPbcId: 'PBC-002', providerComponentId: 'CMP-001', consumers: ['ACT-001', 'ACT-011'], request: '分页、筛选、关键字', response: '设备台账12列分页数据', errors: [{ code: 'E_FORBIDDEN', meaning: '无数据权限' }] },
    { id: 'API-002', name: '新增设备', method: 'POST', path: '/api/asset', direction: 'north_south', providerPbcId: 'PBC-002', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '设备台账字段', response: '资产编码' },
    { id: 'API-003', name: '编辑设备', method: 'PUT', path: '/api/asset/{assetCode}', direction: 'north_south', providerPbcId: 'PBC-002', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '变更字段', response: '更新结果' },
    { id: 'API-004', name: '查询设备详情', method: 'GET', path: '/api/asset/{assetCode}', direction: 'north_south', providerPbcId: 'PBC-002', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: 'assetCode', response: '台账详情' },
    { id: 'API-005', name: '发起设备调拨', method: 'POST', path: '/api/asset/{assetCode}/transfer', direction: 'north_south', providerPbcId: 'PBC-002', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '调出/调入部门、位置节点、生效日期、原因', response: '调拨单号与审批状态', errors: [{ code: 'E_ASSET_IN_TRANSFER', meaning: '设备已有在途调拨流程' }] },
    { id: 'API-006', name: '发起设备报废', method: 'POST', path: '/api/asset/{assetCode}/scrap', direction: 'north_south', providerPbcId: 'PBC-002', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '报废原因', response: '报废单号' },
    { id: 'API-007', name: '批量导入设备', method: 'POST', path: '/api/asset/import', direction: 'north_south', providerPbcId: 'PBC-002', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: 'Excel 模板', response: '导入汇总' },
  ];
  const pubEvents = [
    { id: 'EVT-001', name: '设备主数据变更事件', topic: 'asset.changed', direction: 'pub', producerPbcId: 'PBC-002', producerComponentId: 'CMP-001', payload: '设备编码、变更类型、变更原因、操作人' },
  ];
  return {
    unit: 'pbc-77a790af',
    version: '1.0.1',
    stageScope: 'pbc_detail',
    pbcGroups: [{ pbc: { id: 'PBC-002', name: '设备与运行域' }, components: [{ id: 'CMP-001', name: '设备台账服务' }], aggregates: [], tables: [], apis: nsApis, events: pubEvents, sequences: [] }],
    apis: { northSouth: nsApis, eastWest: [], unlabeled: [] },
    events: { published: pubEvents, subscribed: [], unlabeled: [] },
    apiSpecs: [],
    eventSpecs: [],
    traceLinks: [],
    unowned: { datastores: [], middleware: [] },
    sequences: { system: [], pbc: [] },
    coverage: { missing: [] },
    validation: { issues: [] },
    authorization: { authorized: false },
    grants: [],
    actions: { canAuthorize: true, canRevokeAuthorization: false, canRollback: false },
    project: { actorNames: { 'ACT-001': '园区管理员', 'ACT-011': '数字化专员' }, pbcNames: { 'PBC-002': '设备与运行域' }, subscriptions: [], eventFlows: [] },
  };
}

test('测试环境 p0f03 真实数据样本（物联接入域 & 设备与运行域）：详情节点改用 arch-detail 避免 EasyList 隐藏且内容完整 (#IL6X80)', async () => {
  const host = createMemoryHost();
  const capturedErrors = [];
  const stubComp = Vue.defineComponent({ render: () => Vue.h('div', { class: 'stub' }) });
  const activeUnit = Vue.ref('pbc-52e84a0f');
  const storeState = Vue.reactive({
    projId: 'p0f03',
    pbcId: 'pbc-52e84a0f',
    role: 'BA',
    rpOpen: false,
    tick: 0,
    stateStatus: 'ready',
    state: { pbc: 'pbc-52e84a0f', versions: { ad: [{ v: '1.0.4' }] } },
  });

  const PBCADPanel = compileSFC('PBCADPanel.vue', pbcAdPanelSource, {
    '../store.js': { S: storeState, refresh: async () => {}, refreshUnit: async () => {}, toast: () => {} },
    '../api.js': { api: { adDesign: async (u) => buildP0f03Sample(u) } },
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
      return () => Vue.h(PBCADPanel, { unit: activeUnit.value, project: 'p0f03', readonly: false });
    },
  }));
  app.config.errorHandler = (err) => capturedErrors.push(err);

  try {
    app.mount(host.root);
    await flushPromises();

    // 图 1：物联接入域 -> 南北向接口 -> 筛选框存在 + 点击第 5 条 POST 停用设备
    host.findByTestId(host.root, 'ad-pbc-tab-api-ns').listeners.click();
    await flushPromises();
    assert.ok(host.findByTestId(host.root, 'ad-api-search'), '超过 6 条南北向接口应显示筛选框');
    const nsItems = host.findAllByTestId(host.root, 'ad-api-item');
    assert.equal(nsItems.length, 7);
    nsItems[4].listeners.click();
    await flushPromises();
    const detail1 = host.findByTestId(host.root, 'ad-api-detail');
    assert.ok(detail1, '图 1 详情容器必须渲染');
    assert.equal(host.hasClass(detail1, 'arch-detail'), true, '详情容器必须使用 arch-detail 而非 ad-detail');
    assert.equal(host.hasClass(detail1, 'ad-detail'), false, '详情容器严禁带有 ad-detail 类名');
    assert.match(host.textOf(detail1), /停用设备/);
    assert.match(host.textOf(detail1), /POST \/api\/iot\/devices\/\{deviceId\}\/disable/);

    // 图 2 & 图 3：切换到设备与运行域（pbc-77a790af）
    storeState.pbcId = 'pbc-77a790af';
    storeState.state = { pbc: 'pbc-77a790af', versions: { ad: [{ v: '1.0.1' }] } };
    activeUnit.value = 'pbc-77a790af';
    await flushPromises();
    const detail2 = host.findByTestId(host.root, 'ad-api-detail');
    assert.ok(detail2 && host.hasClass(detail2, 'arch-detail') && !host.hasClass(detail2, 'ad-detail'));
    assert.match(host.textOf(detail2), /查询设备台账列表/);
    assert.match(host.textOf(detail2), /GET \/api\/asset\/list/);

    host.findByTestId(host.root, 'ad-pbc-tab-event').listeners.click();
    await flushPromises();
    const detail3 = host.findByTestId(host.root, 'ad-event-detail');
    assert.ok(detail3 && host.hasClass(detail3, 'arch-detail') && !host.hasClass(detail3, 'ad-detail'));
    assert.match(host.textOf(detail3), /设备主数据变更事件/);
    assert.match(host.textOf(detail3), /asset\.changed/);

    assert.deepEqual(capturedErrors, []);
  } finally {
    app.unmount();
  }
});
