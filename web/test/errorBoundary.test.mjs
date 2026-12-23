// ErrorBoundary 组件与页面接入回归测试（Gitee #IL5F7T）。
// 运行：node --test web/test/errorBoundary.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import * as Vue from 'vue';
import { compileScript, parse } from 'vue/compiler-sfc';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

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

  return {
    root: new ElementNode('root'),
    renderer,
    textOf,
    findByTestId,
  };
}

function compileSFC(filename, source, deps = {}) {
  const { descriptor, errors } = parse(source, { filename });
  assert.equal(errors.length, 0, `${filename} 解析失败：${errors.map((e) => e.message).join('; ')}`);
  const compiled = compileScript(descriptor, {
    id: filename.replace(/[^a-zA-Z0-9]/g, '_'),
    inlineTemplate: true,
  });

  // 把 ESM import 改写成从 __modules 解构，便于在 node:test 里直接挂载真实 SFC。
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

const ErrorBoundary = compileSFC('ErrorBoundary.vue', readSrc('components/ErrorBoundary.vue'));

test('ErrorBoundary 捕获渲染抛错后展示中文兜底卡片而非白屏，并保留 console.error 与恢复能力', async () => {
  const host = createMemoryHost();
  const shouldThrow = Vue.ref(true);
  const resetKey = Vue.ref('proj-a|unit-1|edit|ad');
  let reloadCalls = 0;

  const BrokenChild = Vue.defineComponent({
    name: 'BrokenChild',
    setup() {
      return () => {
        if (shouldThrow.value) {
          throw new ReferenceError('objectNames is not defined');
        }
        return Vue.h('div', { 'data-testid': 'healthy-content' }, '南北向接口内容已恢复');
      };
    },
  });

  const Harness = Vue.defineComponent({
    setup() {
      return () => Vue.h(
        ErrorBoundary,
        {
          resetKey: resetKey.value,
          scope: '方案与架构内容区',
          onReload: () => { reloadCalls += 1; },
        },
        { default: () => Vue.h(BrokenChild) },
      );
    },
  });

  const logged = [];
  const origConsoleError = console.error;
  console.error = (...args) => logged.push(args);
  const app = host.renderer.createApp(Harness);
  try {
    app.mount(host.root);
    await Vue.nextTick();

    // 1) 子组件抛错后不能白屏：必须展示错误兜底卡片、摘要与操作按钮
    const fallback = host.findByTestId(host.root, 'error-boundary');
    assert.ok(fallback, '子组件抛错时必须渲染错误边界兜底卡片，不能渲染为空白');
    const cardText = host.textOf(fallback);
    assert.match(cardText, /方案与架构内容区加载异常/);
    assert.match(cardText, /缓存|渲染/);
    assert.match(cardText, /ReferenceError: objectNames is not defined/);

    const retryBtn = host.findByTestId(host.root, 'error-boundary-retry');
    const reloadBtn = host.findByTestId(host.root, 'error-boundary-reload');
    assert.ok(retryBtn, '应提供「重试」按钮');
    assert.ok(reloadBtn, '应提供「强制刷新页面」按钮');
    assert.equal(host.textOf(retryBtn), '重试');
    assert.equal(host.textOf(reloadBtn), '强制刷新页面');

    // 2) 必须保留 console.error 输出完整错误对象便于排查
    assert.ok(
      logged.some((args) => args.some((a) => a instanceof ReferenceError && /objectNames/.test(a.message))),
      '捕获异常后应通过 console.error 输出原始错误对象',
    );

    // 3) 点击「强制刷新页面」触发刷新回调
    reloadBtn.listeners.click();
    assert.equal(reloadCalls, 1, '点击强制刷新按钮应触发页面刷新');

    // 4) 故障消除后点击「重试」恢复正常内容渲染
    shouldThrow.value = false;
    retryBtn.listeners.click();
    await Vue.nextTick();
    assert.equal(host.findByTestId(host.root, 'error-boundary'), null, '点击重试恢复后不应再显示兜底卡片');
    const healthy = host.findByTestId(host.root, 'healthy-content');
    assert.ok(healthy, '重试后应重新挂载并渲染正常内容');
    assert.equal(host.textOf(healthy), '南北向接口内容已恢复');

    // 5) 再次触发异常后切换 resetKey（如切换项目/单元/页签/路由），自动清除错误并恢复
    shouldThrow.value = true;
    await Vue.nextTick();
    assert.ok(host.findByTestId(host.root, 'error-boundary'), '再次抛错时应重新拦截并展示兜底卡片');

    shouldThrow.value = false;
    resetKey.value = 'proj-a|unit-2|edit|prd';
    await Vue.nextTick();
    assert.equal(host.findByTestId(host.root, 'error-boundary'), null, 'resetKey 变化后应自动重置错误状态');
    assert.ok(host.findByTestId(host.root, 'healthy-content'), 'resetKey 变化后应渲染新内容');
  } finally {
    console.error = origConsoleError;
    app.unmount();
  }
});

test('ErrorBoundary 同样拦截子组件生命周期（onMounted）抛错且不锁死后续切换', async () => {
  const host = createMemoryHost();
  const mode = Vue.ref('boom');
  const resetKey = Vue.ref('view:plan|unit:iot');

  const LifecycleChild = Vue.defineComponent({
    setup() {
      Vue.onMounted(() => {
        if (mode.value === 'boom') {
          throw new Error('mounted crash');
        }
      });
      return () => Vue.h('div', { 'data-testid': 'lifecycle-ok' }, '生命周期正常');
    },
  });

  const Harness = Vue.defineComponent({
    setup() {
      return () => Vue.h(
        ErrorBoundary,
        { resetKey: resetKey.value, scope: '工作台主视图' },
        { default: () => Vue.h(LifecycleChild) },
      );
    },
  });

  const origConsoleError = console.error;
  console.error = () => {};
  const app = host.renderer.createApp(Harness);
  try {
    app.mount(host.root);
    await Vue.nextTick();
    const fallback = host.findByTestId(host.root, 'error-boundary');
    assert.ok(fallback, 'onMounted 异常也必须由错误边界拦截');
    assert.match(host.textOf(fallback), /mounted crash/);

    mode.value = 'ok';
    resetKey.value = 'view:projects|unit:';
    await Vue.nextTick();
    assert.equal(host.findByTestId(host.root, 'error-boundary'), null);
    assert.equal(host.textOf(host.findByTestId(host.root, 'lifecycle-ok')), '生命周期正常');
  } finally {
    console.error = origConsoleError;
    app.unmount();
  }
});

test('PlanView 与 App 均接入 ErrorBoundary 并绑定切换重置键', () => {
  const planView = readSrc('views/PlanView.vue');
  const appVue = readSrc('App.vue');

  assert.match(planView, /import ErrorBoundary from '\.\.\/components\/ErrorBoundary\.vue'/);
  assert.match(planView, /<ErrorBoundary\s+:reset-key="errorResetKey"[\s\S]*?<PBCADPanel[\s\S]*?<\/ErrorBoundary>/);
  assert.match(planView, /S\.projId[\s\S]*?S\.pbcId[\s\S]*?S\.planTab[\s\S]*?S\.editArt/);

  assert.match(appVue, /import ErrorBoundary from '\.\/components\/ErrorBoundary\.vue'/);
  assert.match(appVue, /<ErrorBoundary\s+:reset-key="viewResetKey"[\s\S]*?<component\s+v-else\s+:is="current"\s*\/>[\s\S]*?<\/ErrorBoundary>/);
  assert.match(appVue, /S\.view[\s\S]*?S\.projId[\s\S]*?S\.pbcId/);
});
