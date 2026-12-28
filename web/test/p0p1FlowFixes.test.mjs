// P0-2 / P1-3 / P1-4 前端流程与体验修复单测（Gitee #IL6QMF）。
// 运行：node --test web/test/p0p1FlowFixes.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createRequire } from 'node:module';
import * as Vue from 'vue';
import { parse, compileScript, compileTemplate } from '@vue/compiler-sfc';
import * as adWorkbench from '../src/adWorkbench.js';
import * as adDesign from '../src/adDesign.js';
import * as adDomainFlow from '../src/adDomainFlow.js';
import * as adSequence from '../src/adSequence.js';
import * as adErRouter from '../src/adErRouter.js';
import { icon } from '../src/icons.js';
import { S, refresh, refreshUnit } from '../src/store.js';
import { resolvePrototypeViewState, shouldShowNativeFrameMask } from '../src/prototypeView.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');
const require = createRequire(import.meta.url);
const flushPromises = () => new Promise((r) => setTimeout(r, 10));

function compileSFC(filename, source, moduleMap) {
  const { descriptor } = parse(source, { filename });
  const id = 'p0p1-test-id';
  const script = compileScript(descriptor, { id, inlineTemplate: false });
  const tpl = compileTemplate({
    id,
    filename,
    source: descriptor.template.content,
    compilerOptions: { bindingMetadata: script.bindings, hoistStatic: false },
  });
  const resolveImport = (spec) => {
    if (spec === 'vue') return Vue;
    if (spec in moduleMap) return moduleMap[spec];
    throw new Error(`未映射的依赖：${spec}`);
  };
  const rewriteESM = (code, exportDefault) => {
    let idx = 0;
    let body = code.replace(/import\s+([\s\S]*?)\s+from\s+['"]([^'"]+)['"];?/g, (_, clause, spec) => {
      const m = `__m${idx++}`;
      const c = clause.trim();
      if (c.startsWith('* as ')) {
        return `const ${c.slice(5).trim()} = __req(${JSON.stringify(spec)});`;
      }
      if (c.startsWith('{')) {
        const mapped = c.replace(/\s+as\s+/g, ': ');
        return `const ${mapped} = __req(${JSON.stringify(spec)});`;
      }
      if (c.includes('{')) {
        const [defName, rest] = c.split(',');
        const mapped = rest.trim().replace(/\s+as\s+/g, ': ');
        return `const ${m} = __req(${JSON.stringify(spec)}); const ${defName.trim()} = ${m}.default ?? ${m}; const ${mapped} = ${m};`;
      }
      return `const ${m} = __req(${JSON.stringify(spec)}); const ${c} = ${m}.default ?? ${m};`;
    });
    if (exportDefault) {
      body = body.replace(/export\s+default\s+/, 'return ');
    } else {
      body = body.replace(/export\s+function\s+render\b/, 'function render') + '\nreturn render;';
    }
    return new Function('__req', body)(resolveImport);
  };
  const comp = rewriteESM(script.content, true);
  comp.render = rewriteESM(tpl.code, false);
  return comp;
}

function createMemoryHost() {
  const makeNode = (type, tag) => ({
    type,
    tag,
    props: {},
    children: [],
    text: '',
    parent: null,
    options: [],
    addEventListener: () => {},
    removeEventListener: () => {},
  });
  const insert = (child, parent, anchor) => {
    if (child.parent) remove(child);
    child.parent = parent;
    const i = anchor ? parent.children.indexOf(anchor) : -1;
    if (i >= 0) parent.children.splice(i, 0, child);
    else parent.children.push(child);
  };
  const remove = (child) => {
    const p = child.parent;
    if (!p) return;
    const i = p.children.indexOf(child);
    if (i >= 0) p.children.splice(i, 1);
    child.parent = null;
  };
  const renderer = Vue.createRenderer({
    createElement: (tag) => makeNode('el', tag),
    createText: (text) => ({ type: 'text', text: String(text), parent: null }),
    createComment: (text) => ({ type: 'comment', text: String(text), parent: null }),
    setText: (node, text) => { node.text = String(text); },
    setElementText: (el, text) => { el.children = [{ type: 'text', text: String(text), parent: el }]; },
    patchProp: (el, key, _prev, next) => {
      if (next == null) delete el.props[key];
      else el.props[key] = next;
    },
    insert,
    remove,
    insertStaticContent: (content, parent, anchor) => {
      const n = { type: 'text', text: String(content), parent: null };
      insert(n, parent, anchor);
      return [n, n];
    },
    parentNode: (node) => node.parent,
    nextSibling: (node) => {
      const p = node.parent;
      if (!p) return null;
      const i = p.children.indexOf(node);
      return i >= 0 ? (p.children[i + 1] || null) : null;
    },
  });
  const findByTestId = (root, id) => {
    if (!root) return null;
    if (root.type === 'el' && root.props['data-testid'] === id) return root;
    for (const c of root.children || []) {
      const found = findByTestId(c, id);
      if (found) return found;
    }
    return null;
  };
  const textOf = (node) => {
    if (!node) return '';
    if (node.type === 'text') return node.text;
    return (node.children || []).map(textOf).join('');
  };
  return { renderer, root: makeNode('el', 'root'), findByTestId, textOf };
}

test('[P0-2] resolveUnitADLoadAction 在单元状态未就绪或无 AD 时严禁触发 adDesign', () => {
  assert.equal(adWorkbench.resolveUnitADLoadAction({ unit: 'u2', state: null, stateStatus: 'loading' }), 'wait');
  assert.equal(adWorkbench.resolveUnitADLoadAction({ unit: 'u2', state: { pbc: 'u1', versions: { ad: [{ v: '1.0.1' }] } }, stateStatus: 'ready' }), 'wait');
  assert.equal(adWorkbench.resolveUnitADLoadAction({ unit: 'u2', state: { pbc: 'u2', versions: { ad: [] } }, stateStatus: 'ready' }), 'no-ad');
  assert.equal(adWorkbench.resolveUnitADLoadAction({ unit: 'u2', state: { pbc: 'u2', versions: { ad: [{ v: '1.0.1' }] } }, stateStatus: 'ready' }), 'load');
  assert.equal(adWorkbench.resolveUnitADLoadAction({ unit: 'u2', state: null, stateStatus: 'error' }), 'state-error');
  assert.equal(adWorkbench.resolveUnitADLoadAction({ previewSource: { project: 'p1', pbcId: 'PBC-001' } }), 'preview');
});

test('[P0-2] PBCADPanel 在 S.state.pbc !== props.unit 时绝不发 api.adDesign，展示清爽加载态且无「判不了」', async () => {
  const host = createMemoryHost();
  const stubComp = Vue.defineComponent({ render: () => Vue.h('div', { class: 'stub' }) });
  const adDesignCalls = [];
  const storeState = Vue.reactive({
    projId: 'proj-1',
    pbcId: 'u-new',
    tick: 0,
    stateStatus: 'loading',
    state: { pbc: 'u-old', versions: { ad: [{ v: '1.0.1' }] } },
  });

  const PBCADPanel = compileSFC('PBCADPanel.vue', readSrc('components/PBCADPanel.vue'), {
    '../store.js': { S: storeState, refresh: async () => {}, refreshUnit: async () => {}, toast: () => {} },
    '../api.js': {
      api: {
        adDesign: async (u) => {
          adDesignCalls.push(u);
          throw new Error('不存在：' + u + ' 还没有 AD 版本');
        },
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
      return () => Vue.h(PBCADPanel, { unit: 'u-new', project: 'proj-1' });
    },
  }));
  try {
    app.mount(host.root);
    await flushPromises();
    assert.deepEqual(adDesignCalls, [], '单元状态尚未切到 u-new 时严禁调用 api.adDesign');
    assert.ok(host.findByTestId(host.root, 'ad-pbc-loading'), '应展示正在加载单元状态提示');
    assert.equal(host.findByTestId(host.root, 'ad-pbc-error'), null, '严禁闪现黄色「判不了」告警');

    // /api/state?pbc=u-new 返回，确认无 AD 版本：仍严禁调用 api.adDesign，切到阶段二引导卡
    storeState.state = {
      pbc: 'u-new',
      versions: { ad: [] },
      pbcDesign: { unitId: 'u-new', macroBound: true, inputs: { prd: { ready: true, version: '1.0.1' } }, canGenerate: true },
    };
    storeState.stateStatus = 'ready';
    await flushPromises();
    assert.deepEqual(adDesignCalls, [], '确认无 AD 版本后仍严禁调用 api.adDesign');
    assert.equal(host.findByTestId(host.root, 'ad-pbc-loading'), null);
    assert.equal(host.findByTestId(host.root, 'ad-pbc-error'), null);
    assert.ok(host.findByTestId(host.root, 'pbc-ad-two-stage'));
  } finally {
    app.unmount();
  }
});

test('[P0-2] store.js 并发快速切换单元时丢弃过期旧响应，绝不发生串单元', async () => {
  const origFetch = globalThis.fetch;
  const resolvers = new Map();
  globalThis.fetch = (url) => new Promise((resolve) => {
    const u = String(url);
    if (u.includes('/api/state?pbc=')) {
      const pbc = new URL(u, 'http://localhost').searchParams.get('pbc');
      resolvers.set(pbc, () => resolve(new Response(JSON.stringify({ pbc, versions: { prd: [{ v: '1.0.1', st: 'accepted' }] }, commits: [] }), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      })));
      return;
    }
    resolve(new Response(JSON.stringify({ facts: [] }), {
      status: 200,
      headers: { 'content-type': 'application/json' },
    }));
  });

  try {
    S.roleSigned = true;
    S.pbcId = 'unit-alpha';
    const p1 = refreshUnit();
    // 连续快速切换到 unit-beta，此时 unit-alpha 尚未返回
    S.pbcId = 'unit-beta';
    const p2 = refreshUnit();

    // 先让 unit-beta 返回，再让滞后的 unit-alpha 返回
    resolvers.get('unit-beta')?.();
    await p2;
    assert.equal(S.state?.pbc, 'unit-beta');
    assert.equal(S.stateStatus, 'ready');

    resolvers.get('unit-alpha')?.();
    await p1;
    assert.equal(S.state?.pbc, 'unit-beta', '滞后的 unit-alpha 响应绝不能覆盖已切到的 unit-beta');
  } finally {
    globalThis.fetch = origFetch;
  }
});

test('[P1-4] pbcRunBannerState 与 PBCADPanel 在 running 自动修复期不显红字生成阻塞，仅 blocked/failed 显示', async () => {
  const runningState = adWorkbench.pbcRunBannerState({
    status: 'running',
    errorSummary: 'AT_REQUIREMENT_UNCOVERED：正在修正中',
  });
  assert.equal(runningState.kind, 'recovering');
  assert.match(runningState.headline, /自动修复中/);

  const queuedState = adWorkbench.pbcRunBannerState({
    status: 'queued',
    errorSummary: '排队中诊断',
  });
  assert.equal(queuedState.kind, 'recovering');

  const blockedState = adWorkbench.pbcRunBannerState({
    status: 'blocked',
    errorSummary: '阶段 E 经 2 轮定点修正仍有阻断项',
  });
  assert.equal(blockedState.kind, 'blocked');
  assert.equal(blockedState.headline, '生成阻塞：');

  const host = createMemoryHost();
  const stubComp = Vue.defineComponent({ render: () => Vue.h('div', { class: 'stub' }) });
  const storeState = Vue.reactive({
    projId: 'proj-1',
    pbcId: 'u-iot',
    tick: 0,
    stateStatus: 'ready',
    state: {
      pbc: 'u-iot',
      versions: { ad: [] },
      pbcDesign: {
        unitId: 'u-iot',
        macroBound: true,
        inputs: { prd: { ready: true, version: '1.0.1' } },
        run: {
          runId: 'run-1',
          status: 'running',
          stage: 'E',
          errorSummary: 'AT_REQUIREMENT_UNCOVERED：中间校验待收敛',
          stages: [{ stage: 'E', state: 'corrected', corrections: 1 }],
        },
        canCancel: true,
      },
    },
  });

  const PBCADPanel = compileSFC('PBCADPanel.vue', readSrc('components/PBCADPanel.vue'), {
    '../store.js': { S: storeState, refresh: async () => {}, refreshUnit: async () => {}, toast: () => {} },
    '../api.js': { api: { adDesign: async () => ({}) } },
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
      return () => Vue.h(PBCADPanel, { unit: 'u-iot', project: 'proj-1' });
    },
  }));
  try {
    app.mount(host.root);
    await flushPromises();
    assert.ok(host.findByTestId(host.root, 'pbc-ad-run-recovering'), 'running + 中间校验应显示中性自动修复提示');
    assert.equal(host.findByTestId(host.root, 'pbc-ad-run-error'), null, 'running 状态严禁显示红字生成阻塞');
    assert.doesNotMatch(host.textOf(host.root), /生成阻塞：/);

    // 切到真正 blocked 状态后，显示红字生成阻塞条
    storeState.state = {
      ...storeState.state,
      pbcDesign: {
        ...storeState.state.pbcDesign,
        canResume: true,
        resumeStage: 'E',
        run: {
          ...storeState.state.pbcDesign.run,
          status: 'blocked',
          errorSummary: '阶段 E 经 2 轮定点修正仍有阻断项',
        },
      },
    };
    await flushPromises();
    assert.equal(host.findByTestId(host.root, 'pbc-ad-run-recovering'), null);
    const errEl = host.findByTestId(host.root, 'pbc-ad-run-error');
    assert.ok(errEl, 'blocked 状态应展示红字生成阻塞横幅');
    assert.match(host.textOf(errEl), /生成阻塞：.*阶段 E 经 2 轮定点修正仍有阻断项/);
  } finally {
    app.unmount();
  }
});

test('[P1-3] ImportedPrototype 支持 .zip 上传与孤立 HTML 相对资源未内联提示', () => {
  const src = readSrc('components/ImportedPrototype.vue');
  assert.match(src, /accept="\.html,\.zip/);
  assert.match(src, /accept="\.png,\.jpeg,\.jpg,\.pdf,\.html,\.htm,\.zip/);
  assert.match(src, /data-testid="prototype-upload-formats"/);
  assert.match(src, /支持 \.html \/ \.zip \/ 图片 \/ PDF/);
  assert.match(src, /data-testid="prototype-relative-assets-warning"/);
  assert.match(src, /relativeAssetsWarning/);
});

test('[原型加载体验] resolvePrototypeViewState 与 shouldShowNativeFrameMask 严格区分加载态、空态与渲染遮罩', () => {
  assert.equal(resolvePrototypeViewState({ loading: true, loadError: false, selected: null }), 'loading');
  assert.equal(resolvePrototypeViewState({ loading: false, loadError: true, selected: null }), 'error');
  assert.equal(resolvePrototypeViewState({ loading: false, loadError: false, selected: null }), 'empty');
  assert.equal(resolvePrototypeViewState({ loading: true, loadError: false, selected: { seq: 3 } }), 'ready');

  assert.equal(shouldShowNativeFrameMask({ interactive: true, selectedSeq: 3, loadedSeq: null }), true);
  assert.equal(shouldShowNativeFrameMask({ interactive: true, selectedSeq: 4, loadedSeq: 3 }), true);
  assert.equal(shouldShowNativeFrameMask({ interactive: true, selectedSeq: 4, loadedSeq: 4 }), false);
  assert.equal(shouldShowNativeFrameMask({ interactive: false, selectedSeq: 4, loadedSeq: null }), false);
});

test('[原型加载体验] ImportedPrototype 在加载中展示骨架屏而非空卡片，就绪后 iframe 叠加渲染遮罩并在 @load 后淡入', async () => {
  const origWindow = globalThis.window;
  globalThis.window = { addEventListener: () => {}, removeEventListener: () => {} };
  const host = createMemoryHost();
  const stubPreview = Vue.defineComponent({ render: () => Vue.h('div', { class: 'stub-preview' }) });
  const storeState = Vue.reactive({ pbcId: 'u-proto', acts: ['acceptProto'] });
  const propsRef = Vue.reactive({
    unit: 'u-proto',
    imports: [],
    annotations: [],
    canWrite: true,
    canUploadDelivery: true,
    loading: true,
    loadError: false,
  });

  const ImportedPrototype = compileSFC('ImportedPrototype.vue', readSrc('components/ImportedPrototype.vue'), {
    './PrototypeImportPreview.vue': { default: stubPreview },
    '../api.js': {
      MAX_PROTOTYPE_IMPORT_BYTES: 20 * 1024 * 1024,
      api: { nativePrototypeURL: (u, seq) => `/api/prototype-imports/${seq}/native?pbc=${u}` },
    },
    '../store.js': { S: storeState, currentUnit: () => ({ id: 'u-proto', registrySeq: 1 }), refresh: async () => {}, refreshUnit: async () => {}, toast: () => {} },
    '../prototypeView.js': { resolvePrototypeViewState, shouldShowNativeFrameMask },
  });

  const app = host.renderer.createApp(Vue.defineComponent({
    setup() {
      return () => Vue.h(ImportedPrototype, { ...propsRef });
    },
  }));
  try {
    app.mount(host.root);
    await flushPromises();
    assert.ok(host.findByTestId(host.root, 'prototype-loading-skeleton'), '加载中必须展示骨架屏');
    assert.equal(host.findByTestId(host.root, 'prototype-empty-guide'), null, '加载中严禁显示尚未上传空态');

    // 数据返回并包含交互式 HTML 导入：骨架屏消失，出现 iframe 渲染遮罩，触发 @load 后遮罩消失
    propsRef.loading = false;
    propsRef.imports = [{ seq: 7, fileName: 'park.html', mediaType: 'text/html', by: 'PA', at: '2026-12-28 20:00' }];
    await flushPromises();
    assert.equal(host.findByTestId(host.root, 'prototype-loading-skeleton'), null);
    assert.ok(host.findByTestId(host.root, 'prototype-native-loading'), 'iframe 初次加载应叠加渲染遮罩');
    const iframe = host.findByTestId(host.root, 'prototype-native-frame');
    assert.ok(iframe && typeof iframe.props.onLoad === 'function', 'iframe 必须绑定 @load 处理');
    iframe.props.onLoad();
    await flushPromises();
    assert.equal(host.findByTestId(host.root, 'prototype-native-loading'), null, 'iframe @load 触发后应平滑收起渲染遮罩');

    // 切换到新版本后重新叠加渲染遮罩，新 iframe @load 触发后再次淡入
    propsRef.imports = [
      { seq: 8, fileName: 'park-v2.html', mediaType: 'text/html', by: 'PA', at: '2026-12-28 20:10' },
      { seq: 7, fileName: 'park.html', mediaType: 'text/html', by: 'PA', at: '2026-12-28 20:00' },
    ];
    propsRef.preferredSeq = 8;
    // 清空上一版本模拟：换用新 seq 后选中的是 seq=8（因 lastSeq 仍为 7，改由新版本列表测试：移除旧 seq 切到 8）
    propsRef.imports = [{ seq: 8, fileName: 'park-v2.html', mediaType: 'text/html', by: 'PA', at: '2026-12-28 20:10' }];
    await flushPromises();
    assert.ok(host.findByTestId(host.root, 'prototype-native-loading'), '切换到其他原型版本应重新叠加渲染遮罩');
    host.findByTestId(host.root, 'prototype-native-frame').props.onLoad();
    await flushPromises();
    assert.equal(host.findByTestId(host.root, 'prototype-native-loading'), null, '新版本 @load 触发后应收起渲染遮罩');
  } finally {
    app.unmount();
    globalThis.window = origWindow;
  }
});

test('[原型加载体验] ProtoView 切单元立即优先 refreshUnit 并展示版本线骨架屏', () => {
  const src = readSrc('views/ProtoView.vue');
  assert.match(src, /refreshUnit\(\)/);
  assert.match(src, /data-testid="prototype-versions-skeleton"/);
  assert.match(src, /data-testid="prototype-unitbar-loading"/);
  assert.match(src, /正在加载原型与版本信息/);
});

test('[P0-2] store.js 冷启动无默认 fee 单元时不抢跑 /api/state?pbc=fee 且无未捕获拒绝', async () => {
  const origFetch = globalThis.fetch;
  const requestedUrls = [];
  globalThis.fetch = async (url) => {
    const u = String(url);
    requestedUrls.push(u);
    if (u.startsWith('/api/projects')) {
      return new Response(JSON.stringify({ projects: [{ id: 'p1', name: 'P1', ws: 'ws1' }], workspaces: [{ id: 'ws1', name: 'WS' }] }), {
        status: 200, headers: { 'content-type': 'application/json' },
      });
    }
    if (u.startsWith('/api/units')) {
      return new Response(JSON.stringify({ units: [{ id: 'u-alpha', name: 'Alpha', proj: 'p1', kind: 'pbc' }], removed: [] }), {
        status: 200, headers: { 'content-type': 'application/json' },
      });
    }
    if (u.startsWith('/api/state?pbc=u-alpha')) {
      return new Response(JSON.stringify({ pbc: 'u-alpha', versions: {}, commits: [] }), {
        status: 200, headers: { 'content-type': 'application/json' },
      });
    }
    if (u.startsWith('/api/state?pbc=fee')) {
      return new Response(JSON.stringify({ error: '不存在：单元 fee 不存在' }), {
        status: 404, headers: { 'content-type': 'application/json' },
      });
    }
    return new Response(JSON.stringify({ items: [], agents: [], notifications: [], facts: [] }), {
      status: 200, headers: { 'content-type': 'application/json' },
    });
  };

  try {
    S.roleSigned = true;
    S.units = [];
    S.projects = [];
    S.projId = '';
    S.pbcId = 'fee';
    await refresh();
    assert.equal(S.pbcId, 'u-alpha');
    assert.equal(S.state?.pbc, 'u-alpha');
    assert.equal(requestedUrls.some((u) => u.includes('/api/state?pbc=fee')), false, '冷启动无 fee 单元时不应抢跑请求 /api/state?pbc=fee');
  } finally {
    globalThis.fetch = origFetch;
  }
});
