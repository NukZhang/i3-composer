// PBC 领域模型三段式过程化视图、因果链路映射、SVG 曲线与 PBCADPanel 渲染交互单测（Gitee #IL5TCT）。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import * as Vue from 'vue';
import { compileScript, parse } from 'vue/compiler-sfc';
import {
  DOMAIN_FOUR_COLORS,
  buildDomainFlowModel,
  buildNodeDetailStory,
  computeAggregateFlowPaths,
  filterAggregateFlow,
  resolveCausalHighlight,
} from '../src/adDomainFlow.js';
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

function buildMaintenanceView() {
  const workOrderAgg = {
    id: 'AGG-005',
    name: '工单聚合',
    root: '工单',
    pbcId: 'PBC-002',
    responsibility: '工单全生命周期管理，四节点不可跳步',
    identity: '工单ID',
    lifecycle: '待派/在办/待验收/已完成',
    entities: [
      {
        id: 'ENT-011', name: '工单', responsibility: '维修作业流程凭证',
        fields: [
          { name: '工单ID', type: 'string', required: true },
          { name: '服务时限模板ID', type: 'string', required: true },
          { name: '设备ID', type: 'string' },
        ],
      },
      {
        id: 'ENT-012', name: '服务时限模板', responsibility: '多业态服务时限配置',
        fields: [{ name: '模板ID', type: 'string', required: true }, { name: '时限值', type: 'number' }],
      },
    ],
    valueObjects: [
      {
        id: 'VO-004', name: '工单证据', responsibility: '验收结果与照片证据',
        fields: [{ name: '验收结果', type: 'string' }, { name: '照片URL', type: 'string' }],
      },
    ],
    commands: [
      { id: 'CMD-020', name: '派发工单', ruleIds: ['RUL-005', 'RUL-006'] },
      { id: 'CMD-021', name: '接单', ruleIds: ['RUL-005'] },
      { id: 'CMD-022', name: '到场', ruleIds: ['RUL-005'] },
      { id: 'CMD-023', name: '完工', ruleIds: ['RUL-005'] },
      { id: 'CMD-024', name: '验收工单', ruleIds: ['RUL-005', 'RUL-006'] },
      { id: 'CMD-025', name: '配置服务时限模板', ruleIds: ['RUL-003'] },
    ],
    invariants: [
      { id: 'INV-011', statement: '工单四节点不可跳步', ruleIds: ['RUL-005'] },
      { id: 'INV-012', statement: '验收须附结果与照片', ruleIds: ['RUL-005'] },
      { id: 'INV-013', statement: '维修员不得验收本人处理的工单', ruleIds: ['RUL-006'] },
      { id: 'INV-014', statement: '单张工单不可改时限', ruleIds: ['RUL-003'] },
    ],
    stateMachine: [
      { id: 'ST-013', from: '待派', to: '在办', event: '派发工单', ruleId: 'RUL-005' },
      { id: 'ST-014', from: '在办', to: '待验收', event: '完工', ruleId: 'RUL-005' },
      { id: 'ST-015', from: '待验收', to: '已完成', event: '验收通过', ruleId: 'RUL-005' },
    ],
    domainServices: [
      { id: 'DSV-008', name: '工单时限预警服务' },
      { id: 'DSV-009', name: '工单超时升级服务' },
    ],
    domainEvents: [
      { id: 'DEV-010', name: '工单已派发', topic: 'workorder.dispatched' },
      { id: 'DEV-011', name: '工单已完成', topic: 'workorder.completed' },
      { id: 'DEV-012', name: '工单已超时', topic: 'workorder.timeout' },
    ],
  };

  const repairAgg = {
    id: 'AGG-006',
    name: '报修与回访聚合',
    root: '报修单',
    pbcId: 'PBC-002',
    responsibility: '租户扫码报修、评价与回访任务管理',
    entities: [
      {
        id: 'ENT-013', name: '报修单',
        fields: [
          { name: '报修单ID', type: 'string' },
          { name: '关联工单ID', type: 'string' },
        ],
      },
      { id: 'ENT-014', name: '回访任务', fields: [{ name: '回访任务ID', type: 'string' }] },
    ],
    commands: [
      { id: 'CMD-026', name: '提交报修', ruleIds: ['RUL-006'] },
      { id: 'CMD-027', name: '生成回访任务', ruleIds: [] },
    ],
    domainEvents: [
      { id: 'DEV-013', name: '报修单已提交', topic: 'repair.request.submitted' },
      { id: 'DEV-014', name: '回访任务已生成', topic: 'followup.task.created' },
    ],
  };

  const externalDeviceAgg = {
    id: 'AGG-002', name: '设备台账聚合', root: '设备', pbcId: 'PBC-001',
    entities: [{ id: 'ENT-002', name: '设备' }],
  };

  return {
    version: 'v0.1',
    source: 'draft',
    confirmed: false,
    etag: 'etag-dm-1',
    actions: { writable: true },
    concepts: [
      { id: 'CON-1', name: '工单', color: 'moment_interval', definition: '维修作业流程凭证' },
      { id: 'CON-2', name: '服务时限模板', color: 'description', definition: '多业态服务时限规则模板' },
      { id: 'CON-3', name: '报修单', color: 'moment_interval', definition: '租户提交的服务请求' },
    ],
    project: {
      actorNames: { 'ACT-003': '工程主管', 'ACT-004': '维修员' },
      eventFlows: [
        { topic: 'workorder.completed', producerName: '维护管理域', consumerName: '设备管理域', payload: '工单ID与验收结论' },
      ],
    },
    pbcGroups: [{
      pbc: { id: 'PBC-002', name: '维护管理域', responsibility: '工单与报修管理' },
      aggregates: [workOrderAgg, repairAgg],
      tables: [{ id: 'TBL-1', name: 'work_order', aggregateId: 'AGG-005' }],
      apis: [
        { id: 'API-011', name: '派发工单', method: 'POST', path: '/api/work-orders', direction: 'north_south', providerPbcId: 'PBC-002', consumers: ['ACT-003'] },
        { id: 'API-012', name: '验收工单', method: 'POST', path: '/api/work-orders/{id}/acceptance', direction: 'north_south', providerPbcId: 'PBC-002', consumers: ['ACT-003'] },
      ],
      events: [
        { id: 'EVT-008', name: '工单已完成', topic: 'workorder.completed', direction: 'pub', producerPbcId: 'PBC-002', payload: '工单ID与验收结论' },
      ],
      components: [],
      datastores: [],
      middleware: [],
      sequences: [],
    }],
    design: {
      pbcs: [
        { id: 'PBC-001', name: '设备管理域' },
        { id: 'PBC-002', name: '维护管理域' },
      ],
      aggregates: [workOrderAgg, repairAgg, externalDeviceAgg],
      businessRules: [
        { id: 'RUL-003', statement: 'R-03 服务时限按业态配置，单张工单不可修改。' },
        { id: 'RUL-005', statement: 'R-05 工单流转四节点不可跳步，验收需附照片。' },
        { id: 'RUL-006', statement: 'R-06 维修员不得验收本人处理的工单。' },
      ],
      tables: [{ id: 'TBL-1', name: 'work_order', aggregateId: 'AGG-005' }],
      traceLinks: [],
      acceptanceScenarios: [],
    },
  };
}

test('buildDomainFlowModel：三栏结构、四色映射、跨聚合引用（含外部域与中文ID）与下游订阅方', () => {
  const view = buildMaintenanceView();
  const model = buildDomainFlowModel(view, 'PBC-002');
  assert.equal(model.aggregates.length, 2);
  assert.equal(model.colorCounts.moment_interval, 2);
  assert.equal(model.colorCounts.description, 1);
  assert.equal(DOMAIN_FOUR_COLORS.length, 4);

  const wo = model.aggregates[0];
  assert.equal(wo.name, '工单聚合');
  assert.equal(wo.root.label, '工单');
  assert.equal(wo.root.color, 'moment_interval');
  assert.equal(wo.commands.length, 6);
  assert.equal(wo.commands[0].seq, 1);
  assert.deepEqual(wo.commands[0].actors, ['工程主管']);
  assert.equal(wo.commands[0].matchedApi.path, '/api/work-orders');

  // 内部实体与值对象归属于中栏且与聚合根去重
  assert.equal(wo.entities.length, 1);
  assert.equal(wo.entities[0].label, '服务时限模板');
  assert.equal(wo.entities[0].color, 'description');
  assert.equal(wo.valueObjects.length, 1);
  assert.equal(wo.valueObjects[0].label, '工单证据');

  // 外部跨 PBC 引用识别 设备ID -> 设备台账聚合（不把同聚合的 服务时限模板ID 误判为跨聚合引用）
  assert.equal(wo.references.length, 1);
  assert.equal(wo.references[0].field, '设备ID');
  assert.equal(wo.references[0].external, true);
  assert.equal(wo.references[0].toLabel, '设备台账聚合');
  assert.equal(wo.references[0].targetPbcName, '设备管理域');

  // 同 PBC 跨聚合中文 ID 引用：报修单.关联工单ID -> 工单聚合
  const repair = model.aggregates[1];
  assert.equal(repair.references.length, 1);
  assert.equal(repair.references[0].field, '关联工单ID');
  assert.equal(repair.references[0].external, false);
  assert.equal(repair.references[0].toLabel, '工单聚合');

  // 领域事件携带下游订阅方
  const evDone = wo.events.find((e) => e.label === '工单已完成');
  assert.deepEqual(evDone.consumers, ['设备管理域']);
});

test('因果链路映射与抗串连：派发→已派发、验收→已完成、超时服务→已超时、多实体报表不串连', () => {
  const model = buildDomainFlowModel(buildMaintenanceView(), 'PBC-002');
  const wo = model.aggregates[0];

  // 派发工单 -> 待派→在办 + RUL-005/RUL-006 不变量 + 工单已派发
  const cmdDispatch = wo.commands.find((c) => c.label === '派发工单');
  assert.ok(cmdDispatch.linkedTransitions.some((t) => t.label === '待派 → 在办'));
  assert.ok(cmdDispatch.linkedInvariants.some((i) => i.source === 'explicit' && i.label.includes('四节点不可跳步')));
  assert.ok(cmdDispatch.linkedEvents.some((e) => e.label === '工单已派发'));

  // 验收工单 -> 待验收→已完成 + 工单证据 + 工单已完成（经状态流转传导）
  const cmdAccept = wo.commands.find((c) => c.label === '验收工单');
  assert.ok(cmdAccept.linkedTransitions.some((t) => t.label === '待验收 → 已完成'));
  assert.ok(cmdAccept.linkedObjects.some((o) => o.label === '工单证据'));
  assert.ok(cmdAccept.linkedEvents.some((e) => e.label === '工单已完成'));

  // 领域服务 -> 工单已超时
  const evTimeout = wo.events.find((e) => e.label === '工单已超时');
  assert.ok(evTimeout.linkedServices.some((s) => s.label === '工单超时升级服务'));

  // 多实体并行报表命令不串连
  const reportView = {
    pbcGroups: [{
      pbc: { id: 'PBC-003', name: '能碳管理域' },
      aggregates: [{
        id: 'AGG-013', name: '能碳报表聚合', root: '能耗报表',
        entities: [{ id: 'E1', name: '能耗报表' }, { id: 'E2', name: '碳排放报表' }],
        commands: [{ id: 'C1', name: '出具能耗报表' }, { id: 'C2', name: '出具碳排放报表' }],
        domainEvents: [{ id: 'D1', name: '能耗报表已出具' }, { id: 'D2', name: '碳排放报表已出具' }],
      }],
    }],
  };
  const rm = buildDomainFlowModel(reportView, 'PBC-003').aggregates[0];
  assert.deepEqual(rm.commands[0].linkedEvents.map((e) => e.label), ['能耗报表已出具']);
  assert.deepEqual(rm.commands[1].linkedEvents.map((e) => e.label), ['碳排放报表已出具']);
});

test('computeAggregateFlowPaths：左栏命令箭头严格左→右，右栏事件箭头严格中→右，多命令端口均匀分布', () => {
  const wo = buildDomainFlowModel(buildMaintenanceView(), 'PBC-002').aggregates[0];
  const paths = computeAggregateFlowPaths(wo);

  assert.equal(paths.leftEdges.length, 6);
  assert.equal(paths.rightEdges.length, 3);
  for (const e of paths.leftEdges) {
    assert.ok(e.fromX < e.toX, `命令连线必须从左指向右：${e.fromX} -> ${e.toX}`);
    assert.equal(e.kind, 'internal');
    assert.equal(e.dashed, false);
  }
  for (const e of paths.rightEdges) {
    assert.ok(e.fromX < e.toX, `事件连线必须从聚合指向右栏事件：${e.fromX} -> ${e.toX}`);
    assert.equal(e.kind, 'event');
    assert.equal(e.dashed, true);
  }
  // 多个命令进入聚合核心的落点 Y 应严格递增分散，而非挤在同一点
  const toYs = paths.leftEdges.map((e) => e.toY);
  for (let i = 1; i < toYs.length; i++) {
    assert.ok(toYs[i] > toYs[i - 1], `命令入口端口应分散不挤点：${toYs.join(',')}`);
  }

  // 实测坐标传入时精准贴合
  const custom = computeAggregateFlowPaths(wo, {
    stageHeight: 400, centerTop: 40, centerHeight: 320,
    leftCenters: [50, 100, 150, 200, 250, 300],
    rightCenters: [100, 200, 300],
    gutterW: 60,
  });
  assert.equal(custom.leftEdges[0].fromY, 50);
  assert.equal(custom.rightEdges[2].toY, 300);
});

test('边界聚合（空命令、空事件、空子实体、空规则/状态机）安全降级无异常', () => {
  const sparseView = {
    pbcGroups: [{
      pbc: { id: 'PBC-X', name: '极简域' },
      aggregates: [{ id: 'AGG-EMPTY', name: '审计聚合', root: '审计记录' }],
    }],
  };
  const model = buildDomainFlowModel(sparseView, 'PBC-X');
  const agg = model.aggregates[0];
  assert.equal(agg.commands.length, 0);
  assert.equal(agg.events.length, 0);
  assert.equal(agg.entities.length, 0);
  assert.equal(agg.valueObjects.length, 0);
  assert.equal(agg.invariants.length, 0);
  const paths = computeAggregateFlowPaths(agg);
  assert.equal(paths.leftEdges.length, 0);
  assert.equal(paths.rightEdges.length, 0);
  const story = buildNodeDetailStory(agg, 'aggregate', agg.raw);
  assert.match(story.roleExplain, /审计记录/);
});

test('filterAggregateFlow 与 resolveCausalHighlight：关系筛选、四色筛选与因果叙事', () => {
  const wo = buildDomainFlowModel(buildMaintenanceView(), 'PBC-002').aggregates[0];

  const flRef = filterAggregateFlow(wo, { relationFilter: 'reference' });
  assert.equal(flRef.showCommands, false);
  assert.equal(flRef.showEvents, false);
  assert.equal(flRef.showReferences, true);

  const flDesc = filterAggregateFlow(wo, { relationFilter: 'all', colorFilter: 'description' });
  assert.equal(flDesc.aggregateMatchesColor, true);
  assert.equal(flDesc.colorMatchedKeys.has('ENT-012'), true);
  assert.equal(flDesc.colorMatchedKeys.has(wo.root.key), false);

  const hlCmd = resolveCausalHighlight(wo, 'CMD-020');
  assert.ok(hlCmd.highlightedKeys.has('CMD-020'));
  assert.ok(hlCmd.highlightedKeys.has(wo.root.key));
  assert.ok(hlCmd.highlightedKeys.has('ST-013'));
  assert.ok(hlCmd.highlightedKeys.has('INV-011'));
  assert.ok(hlCmd.highlightedKeys.has('DEV-010'));
  assert.ok(hlCmd.highlightedEdgeIds.has('edge-cmd-CMD-020'));
  assert.ok(hlCmd.highlightedEdgeIds.has('edge-ev-DEV-010'));
  assert.match(hlCmd.narrative, /派发工单.*待派 → 在办.*工单已派发/);

  const hlEv = resolveCausalHighlight(wo, 'DEV-011');
  assert.ok(hlEv.highlightedKeys.has('CMD-024'));
  assert.match(hlEv.narrative, /工单已完成.*验收工单.*设备管理域/);
});

// ---------- 内存渲染器编译并挂载 PBCADPanel.vue 验证真实三栏交互 ----------
function createMemoryHost() {
  const createEl = (tag) => {
    const el = {
      nodeType: 1, tag, props: {}, children: [], listeners: {}, parent: null,
      value: '',
      getBoundingClientRect: () => ({ left: 0, top: 0, width: 200, height: 48 }),
      addEventListener: (evt, fn) => { el.listeners[evt] = fn; },
      removeEventListener: (evt) => { delete el.listeners[evt]; },
    };
    if (tag === 'select') {
      Object.defineProperty(el, 'options', {
        get() {
          return el.children.filter((c) => c.tag === 'option').map((o) => ({
            value: o.props.value ?? '',
            selected: o.props.value === el.value,
            _value: o.props.value ?? '',
          }));
        },
      });
    }
    return el;
  };
  const createText = (text) => ({ nodeType: 3, text: String(text), parent: null });
  const createComment = (text) => ({ nodeType: 8, text: String(text || ''), parent: null });
  const insert = (child, parent, anchor) => {
    if (!parent) return;
    if (child.parent) remove(child);
    child.parent = parent;
    const idx = anchor ? parent.children.indexOf(anchor) : -1;
    if (idx >= 0) parent.children.splice(idx, 0, child);
    else parent.children.push(child);
  };
  const remove = (child) => {
    if (!child || !child.parent) return;
    const arr = child.parent.children;
    const idx = arr.indexOf(child);
    if (idx >= 0) arr.splice(idx, 1);
    child.parent = null;
  };
  const renderer = Vue.createRenderer({
    createElement: createEl,
    createText,
    createComment,
    setText: (node, text) => { node.text = String(text); },
    setElementText: (el, text) => { el.children = text ? [createText(text)] : []; },
    insert,
    remove,
    parentNode: (node) => node.parent,
    nextSibling: (node) => {
      if (!node || !node.parent) return null;
      const arr = node.parent.children;
      const idx = arr.indexOf(node);
      return idx >= 0 && idx + 1 < arr.length ? arr[idx + 1] : null;
    },
    patchProp: (el, key, _prev, next) => {
      if (key.startsWith('on') && key.length > 2) {
        const evt = key.slice(2).toLowerCase();
        if (next) el.listeners[evt] = next;
        else delete el.listeners[evt];
        return;
      }
      if (next == null || next === false) delete el.props[key];
      else el.props[key] = next;
    },
  });
  const root = createEl('root');
  const walk = (node, fn) => {
    fn(node);
    for (const c of node.children || []) walk(c, fn);
  };
  const findAll = (node, pred) => {
    const out = [];
    walk(node, (n) => { if (n.nodeType === 1 && pred(n)) out.push(n); });
    return out;
  };
  const textOf = (node) => {
    if (!node) return '';
    if (node.nodeType === 3) return node.text;
    return (node.children || []).map(textOf).join('');
  };
  return {
    renderer, root, textOf,
    findAllByTestId: (node, id) => findAll(node, (n) => n.props['data-testid'] === id),
    findByTestId: (node, id) => findAll(node, (n) => n.props['data-testid'] === id)[0] || null,
    findAll,
  };
}

function compileSFC(filename, source, modules) {
  const { descriptor } = parse(source, { filename });
  const compiled = compileScript(descriptor, {
    id: 'test-dm',
    inlineTemplate: true,
    templateOptions: { compilerOptions: { hoistStatic: false } },
  });
  const importMap = new Map();
  let idx = 0;
  let code = compiled.content.replace(
    /^\s*import\s+([\s\S]*?)\s+from\s+['"]([^'"]+)['"];?\s*$/gm,
    (_full, clause, spec) => {
      const modVar = `__mod_${idx++}`;
      importMap.set(modVar, spec);
      const trimmed = clause.trim();
      if (trimmed.startsWith('* as ')) return `const ${trimmed.slice(5).trim()} = ${modVar};`;
      if (trimmed.startsWith('{')) {
        const bindings = trimmed.slice(1, -1).split(',').map((s) => s.trim()).filter(Boolean)
          .map((part) => {
            const m = part.match(/^(\w+)\s+as\s+(\w+)$/);
            return m ? `${m[1]}: ${m[2]}` : part;
          }).join(', ');
        return `const { ${bindings} } = ${modVar};`;
      }
      return `const ${trimmed} = (${modVar} && ${modVar}.default) || ${modVar};`;
    },
  );
  code = code.replace(/export\s+default\s+/, 'return ');
  const paramNames = [...importMap.keys()];
  const paramValues = paramNames.map((k) => {
    const spec = importMap.get(k);
    if (spec === 'vue') return Vue;
    if (Object.prototype.hasOwnProperty.call(modules, spec)) return modules[spec];
    throw new Error(`未提供 mock 模块: ${spec}`);
  });
  return new Function(...paramNames, code)(...paramValues);
}

const flushPromises = () => new Promise((r) => setTimeout(r, 0));

test('PBCADPanel 领域模型页签：三栏呈现、方向校验、点击联动因果抽屉、四色/关系筛选与新增聚合', async () => {
  const host = createMemoryHost();
  const capturedErrors = [];
  const stubComp = Vue.defineComponent({ render: () => Vue.h('div', { class: 'stub' }) });
  const mockView = buildMaintenanceView();

  const PBCADPanel = compileSFC('PBCADPanel.vue', pbcAdPanelSource, {
    '../store.js': {
      S: Vue.reactive({
        projId: 'pf78b',
        pbcId: 'pbc-99cb90ec',
        tick: 0,
        stateStatus: 'ready',
        state: { pbc: 'pbc-99cb90ec', versions: { ad: [{ v: '1.0.1' }] } },
      }),
      refresh: async () => {},
      refreshUnit: async () => {},
      toast: () => {},
    },
    '../api.js': { api: { adDesign: async () => mockView } },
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
      return () => Vue.h(PBCADPanel, { unit: 'pbc-99cb90ec', project: 'pf78b', initialTab: 'aggregate' });
    },
  }));
  app.config.errorHandler = (err) => capturedErrors.push(err);

  try {
    app.mount(host.root);
    await flushPromises();
    assert.deepEqual(capturedErrors, [], `不应抛错：${capturedErrors.map((e) => e.message).join('; ')}`);

    // 1) 三栏节点与中间过程均可见
    assert.equal(host.findAllByTestId(host.root, 'ad-domain-agg-card').length, 2);
    assert.equal(host.findAllByTestId(host.root, 'ad-domain-node-command').length, 8);
    assert.equal(host.findAllByTestId(host.root, 'ad-domain-node-root').length, 2);
    assert.equal(host.findAllByTestId(host.root, 'ad-domain-node-entity').length, 2);
    assert.equal(host.findAllByTestId(host.root, 'ad-domain-node-value').length, 1);
    assert.equal(host.findAllByTestId(host.root, 'ad-domain-node-event').length, 5);
    assert.equal(host.findAllByTestId(host.root, 'ad-domain-state-step').length, 3);
    assert.equal(host.findAllByTestId(host.root, 'ad-domain-invariant').length, 4);
    assert.equal(host.findAllByTestId(host.root, 'ad-domain-service').length, 2);
    assert.equal(host.findAllByTestId(host.root, 'ad-domain-ref').length, 2);

    // 2) 左右连接槽箭头方向校验
    const leftEdges = host.findAll(host.root, (n) => n.tag === 'g' && n.props['data-direction'] === 'left-to-center');
    const rightEdges = host.findAll(host.root, (n) => n.tag === 'g' && n.props['data-direction'] === 'center-to-right');
    assert.equal(leftEdges.length, 8);
    assert.equal(rightEdges.length, 5);
    assert.ok(leftEdges.every((g) => Number(g.props['data-from-x']) < Number(g.props['data-to-x'])));
    assert.ok(rightEdges.every((g) => Number(g.props['data-from-x']) < Number(g.props['data-to-x'])));

    // 3) 点击命令「派发工单」弹出抽屉并展示因果过程与规则正文 + 聚合底部显示因果叙事
    const dispatchBtn = host.findAllByTestId(host.root, 'ad-domain-node-command').find((b) => host.textOf(b).includes('派发工单'));
    assert.ok(dispatchBtn);
    dispatchBtn.listeners.click();
    await flushPromises();
    const drawer = host.findByTestId(host.root, 'ad-domain-drawer');
    assert.ok(drawer, '点击命令应打开详情抽屉');
    const storyText = host.textOf(host.findByTestId(drawer, 'ad-domain-detail-story'));
    assert.match(storyText, /输入动作（命令）/);
    assert.match(storyText, /待派 → 在办/);
    assert.match(storyText, /工单已派发/);
    assert.match(storyText, /RUL-005/);
    const narrativeText = host.textOf(host.findAllByTestId(host.root, 'ad-domain-narrative')[0]);
    assert.match(narrativeText, /派发工单.*待派 → 在办.*工单已派发/);

    // 关闭抽屉并点击子实体「服务时限模板」，验证 E2E 兼容断言「领域对象定义」
    host.findByTestId(host.root, 'ad-domain-drawer-close').listeners.click();
    await flushPromises();
    const entBtn = host.findAllByTestId(host.root, 'ad-domain-node-entity')[0];
    entBtn.listeners.click();
    await flushPromises();
    assert.match(host.textOf(host.findByTestId(host.root, 'ad-domain-drawer')), /领域对象定义/);
    host.findByTestId(host.root, 'ad-domain-drawer-close').listeners.click();
    await flushPromises();

    // 4) 四色筛选联动：点击「描述」应命中 1 个对象并出现清除筛选按钮
    const descBtn = host.findAllByTestId(host.root, 'ad-domain-color-filter').find((b) => b.props['data-color'] === 'description');
    descBtn.listeners.click();
    await flushPromises();
    const clearBtn = host.findByTestId(host.root, 'ad-domain-color-clear');
    assert.ok(clearBtn);
    assert.match(host.textOf(clearBtn), /命中 1/);
    clearBtn.listeners.click();
    await flushPromises();

    // 5) 关系筛选：切到 reference 后仅保留 dashed reference 边
    const filterSel = host.findByTestId(host.root, 'ad-domain-relation-filter');
    const allEdgesBefore = host.findAll(host.root, (n) => n.tag === 'g' && String(n.props.class || '').includes('ad-edge')).length;
    filterSel.value = 'reference';
    assert.ok(filterSel.listeners.change, '关系筛选下拉应绑定 change 事件');
    filterSel.listeners.change({ target: filterSel });
    await flushPromises();
    const refEdgesAfter = host.findAll(host.root, (n) => n.tag === 'g' && String(n.props.class || '').includes('ad-edge')).length;
    assert.equal(refEdgesAfter, 2);
    assert.ok(refEdgesAfter < allEdgesBefore);

    // 6) 「＋ 新增聚合」按钮保留且可打开新增抽屉
    host.findByTestId(host.root, 'ad-add-aggregate').listeners.click();
    await flushPromises();
    assert.ok(host.findByTestId(host.root, 'ad-edit-drawer'), '点击新增聚合应打开编辑抽屉');
  } finally {
    app.unmount();
  }
});
