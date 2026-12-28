// PlanView 初始化顺序与 TDZ 回归测试（Gitee #IL3GBJ B1）。
//
// 曾发缺陷：PlanView.vue 中 watch(..., { immediate: true }) 在 setup 期间同步调用
// backToLatest()，而后者写入的 const readStructure 声明在 watch 之后，导致每次点侧栏
// 进入单元都抛 ReferenceError: Cannot access '...' before initialization。
//
// 本测试同时从两层钉住不变量：
//  1. 源码声明顺序：每个 immediate watch 同步触发路径写入/读取的 const/let 绑定，
//     必须先于该 watch 声明；
//  2. 真实编译执行：用 vue/compiler-sfc 编译 PlanView.vue 的 <script setup> 并在
//     Vue effectScope 中运行 setup()，确认进入单元（含冷加载 S.state=null、PRD/AD 切换、
//     跨单元切换）零异常；同时用内存反例把 readStructure 挪回 watch 之后，证明测试真能捕获 TDZ。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { computed, effectScope, reactive, ref, watch } from 'vue';
import { compileScript, parse } from 'vue/compiler-sfc';
import * as derive from '../src/derive.js';
import * as adStructure from '../src/adStructure.js';
import * as aiDrafts from '../src/aiDrafts.js';
import { icon } from '../src/icons.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const planViewPath = path.resolve(__dirname, '../src/views/PlanView.vue');
const planViewSource = fs.readFileSync(planViewPath, 'utf8');

function extractScriptSetup(source) {
  const { descriptor, errors } = parse(source, { filename: 'PlanView.vue' });
  assert.equal(errors.length, 0, `PlanView.vue 解析失败：${errors.map((e) => e.message).join('; ')}`);
  assert.ok(descriptor.scriptSetup, 'PlanView.vue 应包含 <script setup>');
  return descriptor;
}

// 把 compileScript 产出的 ESM 模块剥离 import/export 后在当前测试上下文执行 setup()。
function runCompiledPlanViewSetup(source, { S, api, refresh = async () => {}, toast = () => {} }) {
  const descriptor = extractScriptSetup(source);
  const compiled = compileScript(descriptor, {
    id: 'plan-view-init-test',
    inlineTemplate: false,
  });

  // 去掉顶层 import 声明，把 export default 改写为 return，其余 setup 代码原样执行。
  const body = compiled.content
    .replace(/^\s*import[\s\S]*?from\s+['"][^'"]+['"];?\s*$/gm, '')
    .replace(/export\s+default\s+/, 'return ');

  const factory = new Function(
    '__deps',
    `
    const {
      computed, onUnmounted, ref, watch,
      PageHeader, DocmostEditor, PBCADPanel, ErrorBoundary,
      S, refresh, currentUnit, unitKind, currentAgent, toast,
      api, icon,
      latest, findVer, drafts, staleList, kindCls, kindText, PLAN_ARTS, ART, nextCommitNo, nextTag,
      authorityMeta, dddLayerMeta, conflictText, countsText, dependencyState, directionText, issuesOf, methodBadge, structureTitle,
      aiDraftBlockedReason, aiDraftBody, aiDraftRow, rowForVersion, runText, staleText, versionTag,
    } = __deps;
    ${body}
    `,
  );

  const comp = factory({
    computed,
    onUnmounted: () => {},
    ref,
    watch,
    PageHeader: {},
    DocmostEditor: {},
    PBCADPanel: {},
    ErrorBoundary: {},
    S,
    refresh,
    currentUnit: () => ({ id: S.pbcId, name: S.pbcId || 'fee', kind: 'pbc', tags: [] }),
    unitKind: () => 'pbc',
    currentAgent: () => null,
    toast,
    api,
    icon,
    ...derive,
    ...adStructure,
    ...aiDrafts,
  });

  const scope = effectScope();
  try {
    return scope.run(() => comp.setup({}, { expose() {} }));
  } finally {
    scope.stop();
  }
}

test('PlanView.vue 源码顺序：所有 immediate watch 依赖的响应式声明必须先于 watch 出现', () => {
  const descriptor = extractScriptSetup(planViewSource);
  const script = descriptor.scriptSetup.content;

  // 1) 第一个 immediate watch：同步调用 backToLatest()，写入 reading / readText / readMeta / readStructure
  const firstWatchIdx = script.indexOf('backToLatest();');
  assert.ok(firstWatchIdx > 0, 'PlanView 应保留切换制品/单元时调用 backToLatest() 的 watch');

  for (const decl of [
    'const versions =',
    'const text = ref(',
    'const note = ref(',
    'const dirty = ref(',
    'const reading = ref(',
    'const readText = ref(',
    'const readMeta = ref(',
    'const readStructure = ref(',
  ]) {
    const idx = script.indexOf(decl);
    assert.ok(idx >= 0, `缺少声明：${decl}`);
    assert.ok(
      idx < firstWatchIdx,
      `${decl}（pos=${idx}）必须先于调用 backToLatest() 的 immediate watch（pos=${firstWatchIdx}）声明`,
    );
  }

  // 2) 第二个 immediate watch：同步调用 loadADStructure()，访问 isAD / adStruct / adStructError
  const secondWatchIdx = script.indexOf('() => { loadADStructure(); }');
  assert.ok(secondWatchIdx > 0, 'PlanView 应保留拉取 AD 结构的 immediate watch');

  for (const decl of [
    'const adStruct = ref(',
    'const adStructError = ref(',
    'const isAD = computed(',
  ]) {
    const idx = script.indexOf(decl);
    assert.ok(idx >= 0, `缺少声明：${decl}`);
    assert.ok(
      idx < secondWatchIdx,
      `${decl}（pos=${idx}）必须先于调用 loadADStructure() 的 immediate watch（pos=${secondWatchIdx}）声明`,
    );
  }
});

test('PlanView setup 真实执行：冷加载进入单元、PRD/AD 切换、换单元均不抛 ReferenceError', async () => {
  const adCalls = [];
  const S = reactive({
    view: 'plan',
    projId: 'p1',
    pbcId: 'fee',
    editArt: 'prd',
    planTab: 'edit',
    selCommit: '',
    tick: 0,
    roleSigned: true,
    acts: ['prd', 'acceptProto', 'acceptAT'],
    state: null, // 冷加载：/api/state 尚未返回
    brd: null,
    adPbcTab: '',
  });
  const api = {
    adStructure: async (pbc) => {
      adCalls.push(pbc);
      return { version: '1.0.1', resolution: null };
    },
    adStructureOfVersion: async () => ({ resolution: null }),
  };

  // 场景 1：冷加载（S.state = null）进入 PRD 方案页
  const bindingsPrd = runCompiledPlanViewSetup(planViewSource, { S, api });
  assert.equal(bindingsPrd.reading.value, '');
  assert.equal(bindingsPrd.readStructure.value, null);
  assert.equal(bindingsPrd.text.value, '');

  // 场景 2：带已有投影进入 AD 方案页（同时触发两个 immediate watch）
  S.editArt = 'ad';
  S.pbcId = 'insp';
  S.state = {
    pbc: 'insp',
    versions: {
      prd: [{ v: '1.0.1', md: '# PRD', st: 'accepted' }],
      ad: [{ v: '1.0.1', md: '# AD', st: 'accepted' }],
    },
    commits: [{ no: '1.0.1', tree: { prd: '1.0.1', ad: '1.0.1' } }],
    gates: { all: [] },
    ai: { configured: false, running: {} },
    aiDrafts: [],
  };
  const bindingsAd = runCompiledPlanViewSetup(planViewSource, { S, api });
  assert.equal(bindingsAd.text.value, '# AD');
  assert.equal(bindingsAd.readStructure.value, null);
  assert.ok(adCalls.includes('insp'), 'AD 模式下应正常触发 loadADStructure 拉取');
});

test('反例自证：若将 readStructure 挪回 immediate watch 之后，编译执行立即复现 ReferenceError', () => {
  const declLine = 'const readStructure = ref(null);';
  assert.ok(planViewSource.includes(declLine), 'PlanView.vue 应包含 readStructure 声明');
  // 模拟回归：从 watch 前移走 readStructure，放到 loadReadStructure 之前（即原 IL3GBJ 缺陷位置）
  const broken = planViewSource
    .replace(declLine, '')
    .replace('async function loadReadStructure()', `${declLine}\nasync function loadReadStructure()`);

  const S = reactive({
    projId: 'p1',
    pbcId: 'fee',
    editArt: 'prd',
    planTab: 'edit',
    selCommit: '',
    tick: 0,
    roleSigned: true,
    acts: [],
    state: null,
    brd: null,
    adPbcTab: '',
  });
  assert.throws(
    () => runCompiledPlanViewSetup(broken, { S, api: { adStructure: async () => ({}) } }),
    (err) => err instanceof ReferenceError && /readStructure.*before initialization/i.test(err.message),
    '回归反例必须抛出 ReferenceError: Cannot access readStructure before initialization',
  );
});
