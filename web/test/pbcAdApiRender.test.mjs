// PBCADPanel 南北向/东西向接口渲染回归测试（Gitee #IL5F7T）。
// 曾发缺陷：PBCADPanel.vue 的 resolveEntityName 误调未定义函数 objectNames()，导致点击
// 「南北向接口 / 东西向接口」渲染 apiDetailRows 时抛出 ReferenceError。
// 本测试真实编译并挂载 PBCADPanel.vue，验证 api-ns 与 api-ew 均可正常渲染 apiDetailRows 且零异常。
// 运行：node --test web/test/pbcAdApiRender.test.mjs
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

  function findByTestId(node, id) {
    if (!node || node.type !== 'element') return null;
    if (node.props['data-testid'] === id) return node;
    for (const child of node.childNodes) {
      const hit = findByTestId(child, id);
      if (hit) return hit;
    }
    return null;
  }

  return { root: new ElementNode('root'), renderer, textOf, findByTestId };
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

function buildIotAdDesignResponse() {
  const design = {
    actors: [
      { id: 'ACT-OPS', name: '运维工程师' },
      { id: 'EXT-ERP', name: '外部主数据平台' },
    ],
    pbcs: [
      { id: 'PBC-IOT', name: '设备与物联域', responsibility: '设备台账与物联遥测采集' },
      { id: 'PBC-WO', name: '工单调度域', responsibility: '告警转工单' },
    ],
    components: [
      { id: 'CMP-IOT-API', name: '设备网关服务', ownerPbcId: 'PBC-IOT', port: 8081 },
    ],
    aggregates: [
      {
        id: 'AGG-DEV',
        name: '设备台账',
        root: '设备',
        pbcId: 'PBC-IOT',
        entities: [{ id: 'ENT-DEV', name: '设备', fields: [{ name: 'id', type: 'bigint' }] }],
      },
    ],
    tables: [],
    apis: [
      {
        id: 'API-NS-001',
        name: '上报设备心跳',
        method: 'POST',
        path: '/api/iot/devices/heartbeat',
        direction: 'north_south',
        providerPbcId: 'PBC-IOT',
        consumers: ['ACT-OPS'],
        request: '{"deviceId":"string","ts":"number"}',
        response: '{"accepted":"boolean"}',
        errors: [{ code: '400', meaning: '设备编号缺失' }],
        schema: 'openapi#/paths/heartbeat',
      },
      {
        id: 'API-EW-001',
        name: '同步设备主数据',
        method: 'GET',
        path: '/internal/iot/devices/snapshot',
        direction: 'east_west',
        providerPbcId: 'PBC-IOT',
        consumers: ['PBC-WO', 'EXT-ERP'],
        request: '{"since":"string"}',
        response: '{"items":"Device[]"}',
        errors: [{ code: '503', meaning: '物联网关不可用' }],
      },
    ],
    events: [],
    datastores: [{ id: 'DST-IOT', name: '设备时序库', ownerPbcId: 'PBC-IOT' }],
    middleware: [],
    pbcSequences: [],
    traceLinks: [],
    acceptanceScenarios: [],
  };
  const pbcGroups = [
    {
      pbc: { ...design.pbcs[0], aggregateCount: 1, tableCount: 0, apiCount: 2, eventCount: 0 },
      components: design.components,
      aggregates: design.aggregates,
      tables: [],
      apis: design.apis,
      events: [],
      datastores: design.datastores,
      middleware: [],
      sequences: [],
    },
  ];
  return {
    version: '1.0.2',
    status: 'accepted',
    source: 'structure',
    design,
    pbcGroups,
    apis: {
      northSouth: [design.apis[0]],
      eastWest: [design.apis[1]],
      unlabeled: [],
    },
    events: { published: [], subscribed: [], unlabeled: [] },
    unowned: { datastores: [], middleware: [] },
    sequences: { system: [], pbc: [] },
    coverage: { missing: [] },
    validation: { issues: [] },
    authorization: { authorized: true },
    grants: [],
    actions: { canAuthorize: false, canRevokeAuthorization: true, canRollback: false },
    project: {
      actorNames: { 'ACT-OPS': '运维工程师', 'EXT-ERP': '外部主数据平台' },
      pbcNames: { 'PBC-IOT': '设备与物联域', 'PBC-WO': '工单调度域' },
      subscriptions: [],
      eventFlows: [],
    },
  };
}

async function flushPromises() {
  for (let i = 0; i < 6; i++) {
    await Promise.resolve();
    await Vue.nextTick();
  }
}

test('PBCADPanel 源码不再误调 objectNames，保留 seqNameMap', () => {
  assert.doesNotMatch(pbcAdPanelSource, /\bobjectNames\s*\(/, 'PBCADPanel.vue 不应残留未定义的 objectNames() 调用');
  assert.match(pbcAdPanelSource, /function\s+resolveEntityName[\s\S]*?seqNameMap\(\)/);
});

test('PBCADPanel 切换到 api-ns 与 api-ew 正确渲染 apiDetailRows 且无未捕获异常', async () => {
  const host = createMemoryHost();
  const capturedErrors = [];
  const stubComp = Vue.defineComponent({ render: () => Vue.h('div', { class: 'stub' }) });

  const PBCADPanel = compileSFC('PBCADPanel.vue', pbcAdPanelSource, {
    '../store.js': {
      S: Vue.reactive({
        projId: 'proj-iot',
        pbcId: 'iot-unit',
        tick: 0,
        stateStatus: 'ready',
        state: { pbc: 'iot-unit', versions: { ad: [{ v: '1.0.1' }] } },
      }),
      refresh: async () => {},
      refreshUnit: async () => {},
      toast: () => {},
    },
    '../api.js': {
      api: {
        adDesign: async () => buildIotAdDesignResponse(),
        adDesignCandidate: async () => buildIotAdDesignResponse(),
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
        unit: 'iot-unit',
        project: 'proj-iot',
        readonly: false,
      });
    },
  }));
  app.config.errorHandler = (err) => {
    capturedErrors.push(err);
  };

  try {
    app.mount(host.root);
    await flushPromises();

    // 1) 切换到南北向接口（api-ns）
    const nsTab = host.findByTestId(host.root, 'ad-pbc-tab-api-ns');
    assert.ok(nsTab, '应渲染「南北向接口」页签按钮');
    nsTab.listeners.click();
    await flushPromises();

    const nsDetail = host.findByTestId(host.root, 'ad-api-detail');
    assert.ok(nsDetail, '切到 api-ns 后应渲染接口详情区 ad-api-detail');
    const nsText = host.textOf(nsDetail);
    assert.match(nsText, /上报设备心跳/);
    assert.match(nsText, /POST \/api\/iot\/devices\/heartbeat/);
    assert.match(nsText, /运维工程师（ACT-OPS）/);
    assert.match(nsText, /设备与物联域（PBC-IOT）/);
    assert.match(nsText, /\{"deviceId":"string","ts":"number"\}/);
    assert.match(nsText, /\{"accepted":"boolean"\}/);
    assert.match(nsText, /400 设备编号缺失/);

    // 2) 切换到东西向接口（api-ew）
    const ewTab = host.findByTestId(host.root, 'ad-pbc-tab-api-ew');
    assert.ok(ewTab, '应渲染「东西向接口」页签按钮');
    ewTab.listeners.click();
    await flushPromises();

    const ewDetail = host.findByTestId(host.root, 'ad-api-detail');
    assert.ok(ewDetail, '切到 api-ew 后应渲染接口详情区 ad-api-detail');
    const ewText = host.textOf(ewDetail);
    assert.match(ewText, /同步设备主数据/);
    assert.match(ewText, /\/internal\/iot\/devices\/snapshot/);
    assert.match(ewText, /工单调度域（PBC-WO）/);
    assert.match(ewText, /外部主数据平台（EXT-ERP）/);
    assert.match(ewText, /物联网关不可用/);

    assert.deepEqual(capturedErrors, [], `切换 api-ns / api-ew 不得抛出未捕获异常，实际：${capturedErrors.map((e) => e.message).join('; ')}`);
  } finally {
    app.unmount();
  }
});
