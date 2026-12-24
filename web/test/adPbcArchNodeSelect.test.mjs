// PBC 架构图选中节点（角色 / 东西向 PBC / 外部系统 / 下游依赖）展示全部接口与事件单测（#IL5RXN）。
// 运行：node --test web/test/adPbcArchNodeSelect.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import * as Vue from 'vue';
import { compileScript, parse } from 'vue/compiler-sfc';
import * as adPbcArch from '../src/adPbcArch.js';
import { buildPbcArchModel, layoutPbcArch, selectPbcArchNodeDetails } from '../src/adPbcArch.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const pbcArchGraphSource = fs.readFileSync(
  path.resolve(__dirname, '../src/components/PBCArchGraph.vue'),
  'utf8',
);

function buildDeviceIotView(overrides = {}) {
  const base = {
    unit: 'pbc-2260a75b',
    version: '1.0.1',
    etag: 'etag-1',
    pbcGroups: [{
      pbc: { id: 'PBC-001', name: '设备与物联域' },
      components: [
        { id: 'CMP-001', name: '设备与物联域服务', type: 'service', port: 8081 },
        { id: 'CMP-002', name: '设备导入作业', type: 'job' },
      ],
      datastores: [{ id: 'DST-001', name: '设备与物联域库' }],
      middleware: [
        { id: 'MW-001', name: '事件总线' },
        { id: 'MW-002', name: '缓存' },
      ],
    }],
    apis: {
      northSouth: [
        { id: 'API-001', name: '创建空间节点', method: 'POST', path: '/api/space/nodes', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-004'] },
        { id: 'API-002', name: '登记入驻企业合同', method: 'POST', path: '/api/space/contracts', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-004'] },
        { id: 'API-003', name: '创建设备台账', method: 'POST', path: '/api/device/assets', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-004'] },
        { id: 'API-004', name: '发起设备调拨', method: 'POST', path: '/api/device/transfers', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-004'] },
        { id: 'API-005', name: '发起设备报废', method: 'POST', path: '/api/device/scraps', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-004'] },
        { id: 'API-006', name: '发布物模型', method: 'POST', path: '/api/thing-models/publish', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-003'] },
        { id: 'API-011', name: '查看运行总览', method: 'GET', path: '/api/operations/overview', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-005'] },
      ],
      eastWest: [
        { id: 'API-009', name: '接收边缘补传数据', method: 'POST', path: '/api/edge/supplements', direction: 'east_west', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-022'] },
        { id: 'API-064', name: '同步企业主数据差异', method: 'POST', path: '/api/master-data/sync', direction: 'east_west', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-025'] },
        { id: 'API-065', name: '查询空间主数据', method: 'GET', path: '/api/space/nodes', direction: 'east_west', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001' },
        { id: 'API-066', name: '查询设备主数据', method: 'GET', path: '/api/device/assets', direction: 'east_west', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001' },
        { id: 'API-067', name: '查询测点数据', method: 'GET', path: '/api/operations/points', direction: 'east_west', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001' },
      ],
    },
    events: {
      published: [
        { id: 'EVT-001', name: '告警已转单', topic: 'alarm.converted', direction: 'pub', producerPbcId: 'PBC-001' },
        { id: 'EVT-003', name: '补传数据已接收', topic: 'edge.supplement.received', direction: 'pub', producerPbcId: 'PBC-001' },
      ],
      subscribed: [],
    },
    design: {
      actors: [
        { id: 'ACT-003', name: '数据治理员' },
        { id: 'ACT-004', name: '园区管理员' },
        { id: 'ACT-005', name: '运行值班员' },
        { id: 'ACT-022', name: '边缘采集网关' },
        { id: 'ACT-025', name: '企业主数据系统' },
      ],
    },
    project: {
      pbcKeys: { 'PBC-001': 'pbc-2260a75b#PBC-001' },
      actorNames: {
        'ACT-003': '数据治理员',
        'ACT-004': '园区管理员',
        'ACT-005': '运行值班员',
        'ACT-022': '边缘采集网关',
        'ACT-025': '企业主数据系统',
      },
      inboundApis: [
        { fromKey: 'pbc-07cb2a84#PBC-003', fromName: '能碳管理域', toKey: 'pbc-2260a75b#PBC-001', toName: '设备与物联域', method: 'GET', path: '/api/device/assets', apiId: 'API-066' },
        { fromKey: 'pbc-07cb2a84#PBC-003', fromName: '能碳管理域', toKey: 'pbc-2260a75b#PBC-001', toName: '设备与物联域', method: 'GET', path: '/api/operations/points', apiId: 'API-067' },
        { fromKey: 'pbc-07cb2a84#PBC-003', fromName: '能碳管理域', toKey: 'pbc-2260a75b#PBC-001', toName: '设备与物联域', method: 'GET', path: '/api/space/nodes', apiId: 'API-065' },
        { fromKey: 'pbc-8d54e312#PBC-002', fromName: '维护与安全域', toKey: 'pbc-2260a75b#PBC-001', toName: '设备与物联域', method: 'GET', path: '/api/device/assets', apiId: 'API-066' },
        { fromKey: 'pbc-8d54e312#PBC-002', fromName: '维护与安全域', toKey: 'pbc-2260a75b#PBC-001', toName: '设备与物联域', method: 'GET', path: '/api/space/nodes', apiId: 'API-065' },
      ],
      outboundApis: [],
      eventFlows: [
        {
          topic: 'alarm.converted',
          producerKey: 'pbc-2260a75b#PBC-001',
          producerId: 'PBC-001',
          producerName: '设备与物联域',
          consumerKey: 'pbc-8d54e312#PBC-002',
          consumerId: 'pbc-8d54e312#PBC-002',
          consumerName: '维护与安全域',
          eventId: 'EVT-001',
          payload: '告警ID与工单号',
        },
        {
          topic: 'edge.supplement.received',
          producerKey: 'pbc-2260a75b#PBC-001',
          producerId: 'PBC-001',
          producerName: '设备与物联域',
          consumerKey: 'pbc-07cb2a84#PBC-003',
          consumerId: 'pbc-07cb2a84#PBC-003',
          consumerName: '能碳管理域',
          eventId: 'EVT-003',
          payload: '补传记录ID与数据范围',
        },
      ],
      subscriptions: [],
    },
  };
  return { ...base, ...overrides };
}

test('selectPbcArchNodeDetails: 选中南北向角色返回全部南北向接口与 0/N 条事件', () => {
  const view = buildDeviceIotView();
  const layout = layoutPbcArch(buildPbcArchModel(view, 'PBC-001'));

  const parkAdmin = selectPbcArchNodeDetails(layout, 'caller:caller:ACT-004');
  assert.ok(parkAdmin, '应命中园区管理员节点');
  assert.equal(parkAdmin.name, '园区管理员');
  assert.equal(parkAdmin.typeLabel, '调用端 / 角色（南北向）');
  assert.equal(parkAdmin.apis.length, 5);
  assert.deepEqual(parkAdmin.apis.map((a) => a.apiId), ['API-001', 'API-002', 'API-003', 'API-004', 'API-005']);
  assert.ok(parkAdmin.apis.every((a) => a.directionLabel === '南北向' && a.fromName === '园区管理员' && a.toName === '设备与物联域'));
  assert.equal(parkAdmin.events.length, 0);

  const watcher = selectPbcArchNodeDetails(layout, 'caller:caller:ACT-005');
  assert.ok(watcher);
  assert.equal(watcher.name, '运行值班员');
  assert.deepEqual(watcher.apis.map((a) => a.apiId), ['API-011']);
  assert.equal(watcher.events.length, 0);
});

test('selectPbcArchNodeDetails: 选中东西向调用方 PBC 完整返回全部接口与发布事件且不串项', () => {
  const view = buildDeviceIotView();
  const layout = layoutPbcArch(buildPbcArchModel(view, 'PBC-001'));

  const carbon = selectPbcArchNodeDetails(layout, 'ext:pbc-07cb2a84#PBC-003');
  assert.ok(carbon, '应命中能碳管理域');
  assert.equal(carbon.name, '能碳管理域');
  assert.equal(carbon.typeLabel, '调用方 PBC（东西向入）');
  assert.deepEqual(carbon.apis.map((a) => a.apiId), ['API-065', 'API-066', 'API-067']);
  assert.ok(carbon.apis.every((a) => a.directionLabel === '东西向入'));
  assert.equal(carbon.events.length, 1);
  assert.equal(carbon.events[0].directionLabel, '发布');
  assert.equal(carbon.events[0].name, '补传数据已接收');
  assert.equal(carbon.events[0].topic, 'edge.supplement.received');
  assert.equal(carbon.events[0].flowText, '设备与物联域 → 能碳管理域');

  const maint = selectPbcArchNodeDetails(layout, 'ext:pbc-8d54e312#PBC-002');
  assert.ok(maint, '应命中维护与安全域');
  assert.equal(maint.name, '维护与安全域');
  assert.equal(maint.typeLabel, '调用方 PBC（东西向入）');
  assert.deepEqual(maint.apis.map((a) => a.apiId), ['API-065', 'API-066']);
  assert.equal(maint.events.length, 1);
  assert.equal(maint.events[0].directionLabel, '发布');
  assert.equal(maint.events[0].name, '告警已转单');
  assert.equal(maint.events[0].topic, 'alarm.converted');
  assert.equal(maint.events[0].flowText, '设备与物联域 → 维护与安全域');
});

test('selectPbcArchNodeDetails: 选中外部系统返回全部集成接口与关联事件', () => {
  const view = buildDeviceIotView();
  const layout = layoutPbcArch(buildPbcArchModel(view, 'PBC-001'));

  const edgeGw = selectPbcArchNodeDetails(layout, 'ext:ACT-022');
  assert.ok(edgeGw);
  assert.equal(edgeGw.name, '边缘采集网关');
  assert.equal(edgeGw.typeLabel, '外部系统（东西向集成）');
  assert.deepEqual(edgeGw.apis.map((a) => `${a.apiId}:${a.method}:${a.path}`), ['API-009:POST:/api/edge/supplements']);
  assert.equal(edgeGw.events.length, 0);

  const mdm = selectPbcArchNodeDetails(layout, 'ext:ACT-025');
  assert.ok(mdm);
  assert.equal(mdm.name, '企业主数据系统');
  assert.equal(mdm.typeLabel, '外部系统（东西向集成）');
  assert.deepEqual(mdm.apis.map((a) => `${a.apiId}:${a.method}:${a.path}`), ['API-064:POST:/api/master-data/sync']);
  assert.equal(mdm.events.length, 0);
});

test('selectPbcArchNodeDetails: 选中右侧下游依赖 PBC 返回东西向出接口与订阅事件（含项目级订阅回填）', () => {
  const carbonView = {
    unit: 'pbc-07cb2a84',
    version: '1.0.1',
    pbcGroups: [{
      pbc: { id: 'PBC-003', name: '能碳管理域' },
      components: [{ id: 'CMP-003', name: '能碳管理服务', type: 'service', port: 8083 }],
      datastores: [],
      middleware: [],
    }],
    apis: { northSouth: [], eastWest: [] },
    events: { published: [], subscribed: [] },
    project: {
      pbcKeys: { 'PBC-003': 'pbc-07cb2a84#PBC-003' },
      inboundApis: [],
      outboundApis: [
        { fromKey: 'pbc-07cb2a84#PBC-003', fromName: '能碳管理域', toKey: 'pbc-2260a75b#PBC-001', toName: '设备与物联域', method: 'GET', path: '/api/device/assets', label: '查询设备主数据', apiId: 'API-066' },
        { fromKey: 'pbc-07cb2a84#PBC-003', fromName: '能碳管理域', toKey: 'pbc-2260a75b#PBC-001', toName: '设备与物联域', method: 'GET', path: '/api/operations/points', label: '查询测点数据', apiId: 'API-067' },
      ],
      subscriptions: [
        {
          topic: 'edge.supplement.received',
          consumerKey: 'pbc-07cb2a84#PBC-003',
          consumerName: '能碳管理域',
          producerKey: 'pbc-2260a75b#PBC-001',
          producerId: 'PBC-001',
          producerName: '设备与物联域',
          eventId: 'EVT-003',
          resolved: true,
        },
      ],
      eventFlows: [
        {
          topic: 'edge.supplement.received',
          producerKey: 'pbc-2260a75b#PBC-001',
          producerId: 'PBC-001',
          producerName: '设备与物联域',
          consumerKey: 'pbc-07cb2a84#PBC-003',
          consumerName: '能碳管理域',
          eventId: 'EVT-003',
          payload: '补传记录ID与数据范围',
        },
      ],
    },
  };
  const layout = layoutPbcArch(buildPbcArchModel(carbonView, 'PBC-003'));
  assert.equal(layout.eastNodes.length, 1);
  const iotDownstream = selectPbcArchNodeDetails(layout, 'ext:pbc-2260a75b#PBC-001');
  assert.ok(iotDownstream, '应命中下游依赖设备与物联域');
  assert.equal(iotDownstream.typeLabel, '下游依赖（东西向出）');
  assert.deepEqual(iotDownstream.apis.map((a) => a.apiId), ['API-066', 'API-067']);
  assert.ok(iotDownstream.apis.every((a) => a.directionLabel === '东西向出'));
  assert.equal(iotDownstream.events.length, 1);
  assert.equal(iotDownstream.events[0].directionLabel, '订阅');
  assert.equal(iotDownstream.events[0].topic, 'edge.supplement.received');
  assert.equal(iotDownstream.events[0].flowText, '设备与物联域 → 能碳管理域');
  // 非法或空 key 返回 null
  assert.equal(selectPbcArchNodeDetails(layout, ''), null);
  assert.equal(selectPbcArchNodeDetails(layout, 'ext:non-existent'), null);
  assert.equal(selectPbcArchNodeDetails(layout, 'svc:CMP-003'), null);
});

// ---------- 组件挂载交互测试 ----------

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
  });
  function textOf(node) {
    if (!node) return '';
    if (node.type === 'text') return node.text;
    if (node.type === 'element') return node.childNodes.map(textOf).join('');
    return '';
  }
  function findAll(node, pred, out = []) {
    if (!node || node.type !== 'element') return out;
    if (pred(node)) out.push(node);
    for (const child of node.childNodes) findAll(child, pred, out);
    return out;
  }
  function findByTestId(node, id) {
    return findAll(node, (n) => n.props['data-testid'] === id)[0] || null;
  }
  function findAllByTestId(node, id) {
    return findAll(node, (n) => n.props['data-testid'] === id);
  }
  return { root: new ElementNode('root'), renderer, textOf, findByTestId, findAllByTestId, findAll };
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

test('PBCArchGraph 交互：点击节点展示全部接口与事件、支持点击跳转、取消选中与切换单元自动清空', async () => {
  const host = createMemoryHost();
  const PBCArchGraph = compileSFC('PBCArchGraph.vue', pbcArchGraphSource, {
    '../adPbcArch.js': adPbcArch,
  });
  const state = Vue.reactive({
    view: buildDeviceIotView(),
    pbcId: 'PBC-001',
  });
  const focusApis = [];
  const focusEvents = [];
  const noopEvt = { stopPropagation: () => {} };

  const app = host.renderer.createApp(Vue.defineComponent({
    setup() {
      return () => Vue.h(PBCArchGraph, {
        view: state.view,
        pbcId: state.pbcId,
        onFocusApi: (p) => focusApis.push(p),
        onFocusEvent: (p) => focusEvents.push(p),
      });
    },
  }));

  try {
    app.mount(host.root);
    await Vue.nextTick();

    // 1) 初始未选中态：显示提示条，不显示节点详情面板
    assert.ok(host.findByTestId(host.root, 'pbc-arch-inspector'));
    assert.equal(host.findByTestId(host.root, 'pbc-arch-node-panel'), null);

    // 2) 点击「园区管理员」
    const callers = host.findAllByTestId(host.root, 'ad-arch-caller');
    const parkAdminNode = callers.find((n) => n.props['data-caller'] === '园区管理员');
    assert.ok(parkAdminNode);
    parkAdminNode.listeners.click(noopEvt);
    await Vue.nextTick();

    const panel1 = host.findByTestId(host.root, 'pbc-arch-node-panel');
    assert.ok(panel1, '点击园区管理员后应展示节点接口与事件面板');
    assert.equal(host.textOf(host.findByTestId(panel1, 'pbc-arch-node-title')), '园区管理员');
    assert.equal(host.textOf(host.findByTestId(panel1, 'pbc-arch-node-counts')).trim(), '接口 5 条 · 事件 0 条');
    const apiRows1 = host.findAllByTestId(panel1, 'pbc-arch-node-api-item');
    assert.equal(apiRows1.length, 5);
    assert.ok(host.findByTestId(panel1, 'pbc-arch-node-events-empty'));

    // 点击其中一条接口触发 focus-api
    apiRows1[0].listeners.click(noopEvt);
    assert.equal(focusApis.length, 1);
    assert.equal(focusApis[0].api.id, 'API-001');

    // 3) 切换到「维护与安全域」
    const externals = host.findAllByTestId(host.root, 'ad-arch-external');
    const maintNode = externals.find((n) => n.props['data-external'] === '维护与安全域');
    assert.ok(maintNode);
    maintNode.listeners.click(noopEvt);
    await Vue.nextTick();

    const panel2 = host.findByTestId(host.root, 'pbc-arch-node-panel');
    assert.equal(host.textOf(host.findByTestId(panel2, 'pbc-arch-node-title')), '维护与安全域');
    assert.equal(host.textOf(host.findByTestId(panel2, 'pbc-arch-node-counts')).trim(), '接口 2 条 · 事件 1 条');
    const evRows2 = host.findAllByTestId(panel2, 'pbc-arch-node-event-item');
    assert.equal(evRows2.length, 1);
    assert.match(host.textOf(evRows2[0]), /告警已转单/);
    assert.match(host.textOf(evRows2[0]), /alarm\.converted/);
    evRows2[0].listeners.click(noopEvt);
    assert.equal(focusEvents.length, 1);
    assert.equal(focusEvents[0].event.topic, 'alarm.converted');

    // 4) 再次点击同一节点取消选中
    maintNode.listeners.click(noopEvt);
    await Vue.nextTick();
    assert.equal(host.findByTestId(host.root, 'pbc-arch-node-panel'), null);
    assert.ok(host.findByTestId(host.root, 'pbc-arch-inspector'));

    // 5) 选中「能碳管理域」后点击「清除选中」按钮恢复未选中态
    const carbonNode = externals.find((n) => n.props['data-external'] === '能碳管理域');
    carbonNode.listeners.click(noopEvt);
    await Vue.nextTick();
    assert.equal(host.textOf(host.findByTestId(host.root, 'pbc-arch-node-counts')).trim(), '接口 3 条 · 事件 1 条');
    host.findByTestId(host.root, 'pbc-arch-node-clear').listeners.click(noopEvt);
    await Vue.nextTick();
    assert.equal(host.findByTestId(host.root, 'pbc-arch-node-panel'), null);

    // 6) 同单元/同版本 SSE 刷新替换 view 引用时保留当前选中态；切换单元/版本后自动清空
    carbonNode.listeners.click(noopEvt);
    await Vue.nextTick();
    assert.ok(host.findByTestId(host.root, 'pbc-arch-node-panel'));
    state.view = buildDeviceIotView();
    await Vue.nextTick();
    assert.ok(host.findByTestId(host.root, 'pbc-arch-node-panel'), '同单元/同版本刷新 view 对象引用时不应误清空选中态');
    state.view = buildDeviceIotView({ unit: 'pbc-other', version: '2.0.0', etag: 'etag-2' });
    await Vue.nextTick();
    assert.equal(host.findByTestId(host.root, 'pbc-arch-node-panel'), null, '切换单元/版本后应自动清空选中态');
  } finally {
    app.unmount();
  }
});
