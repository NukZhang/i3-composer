// 工作项统一五步（Gitee #IL2RJC）前端一致性单测。
//
// 盯的是「只有一处来源」这件事在跨端是否真的成立：
//   1. 后端 internal/domain/item_stage.go 的五步键顺序，必须与页面兜底步骤条完全一致；
//   2. 页面与派生函数不再产出第二套键名（admit / specify / implement / tag）；
//   3. 单步重跑与步骤记录都打在后端接口上，页面不自造判据。
// 运行：node --test web/test/fiveSteps.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { computeDefaultStep, deriveStep5Gate, deriveStep0NextAction } from '../src/derive.js';

const here = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.join(here, '..', 'src', rel), 'utf8');
const readRepo = (rel) => fs.readFileSync(path.join(here, '..', '..', rel), 'utf8');

// 从后端唯一来源里按定义顺序取出五步键：`Key: ItemStageXxx, Index: n, Name: "..."`
function backendStageKeys() {
  const go = readRepo('internal/domain/item_stage.go');
  const defs = go.slice(go.indexOf('var itemStageDefs = []ItemStageDef{'));
  const body = defs.slice(0, defs.indexOf('\n}\n'));
  const keys = [];
  const names = [];
  for (const line of body.split('\n')) {
    const key = line.match(/ItemStage(\w+),\s*Index:\s*(\d+)/);
    if (key) keys.push({ const: key[1], index: Number(key[2]) });
    const name = line.match(/Name:\s*"([^"]+)"/);
    if (name) names.push(name[1]);
  }
  // 常量名（Prepare/Clarify/Plan/Build/Verify）与阶段键一一对应，小写即是键。
  return keys.map((k, i) => ({ key: k.const.toLowerCase(), index: k.index, name: names[i] }));
}

test('五步定义前后端同源：后端 domain.ItemStages 的顺序与页面兜底步骤条一致', () => {
  const backend = backendStageKeys();
  assert.equal(backend.length, 5, '后端应定义五步');
  assert.deepEqual(backend.map((s) => s.key), ['prepare', 'clarify', 'plan', 'build', 'verify']);
  assert.deepEqual(backend.map((s) => s.index), [1, 2, 3, 4, 5]);

  const itemVue = readSrc('views/ItemView.vue');
  const fallback = itemVue.slice(itemVue.indexOf('const fallbackPipeline = ['), itemVue.indexOf('];', itemVue.indexOf('const fallbackPipeline = [')));
  const pageKeys = [...fallback.matchAll(/key:\s*'([a-z]+)'/g)].map((m) => m[1]);
  assert.deepEqual(pageKeys, backend.map((s) => s.key), '页面兜底步骤条的键必须与后端定义一致');
  const pageIndexes = [...fallback.matchAll(/index:\s*(\d+)/g)].map((m) => Number(m[1]));
  assert.deepEqual(pageIndexes, backend.map((s) => s.index), '页面步骤序号也必须一致');
  // 名字与说明由后端经 guidance.pipeline 下发，页面兜底只是占位，但也要写后端的中文名。
  assert.match(itemVue, /guidance\.value\?\.pipeline\?\.length \? guidance\.value\.pipeline : fallbackPipeline/);
});

test('页面与派生函数不再产出旧键：admit / specify / implement / tag 只出现在历史归类里', () => {
  const derive = readSrc('derive.js');
  // 派生函数的返回值只允许五步键。
  for (const legacy of ["return 'implement';", "return 'specify';", "return 'admit';", "return 'tag';"]) {
    assert.ok(!derive.includes(legacy), `derive.js 不应再返回旧键：${legacy}`);
  }
  for (const legacy of ["targetStep: 'specify'", "targetStep: 'admit'", "backStep: 'implement'", "backTargetStep: 'implement'", "backTargetStep: 'admit'"]) {
    assert.ok(!derive.includes(legacy), `derive.js 的跳转目标不应再用旧键：${legacy}`);
  }

  const itemVue = readSrc('views/ItemView.vue');
  // 面板分支只认五步键。
  const branches = [...itemVue.matchAll(/activeStep === '([a-z]+)'/g)].map((m) => m[1]);
  assert.deepEqual(branches, ['prepare', 'clarify', 'plan', 'build', 'verify'], `面板分支应正好是五步，实际 ${branches}`);
  // 页面不再自己维护第二套六步定义（旧的 6 段 fallback / 硬编码 implement 键）。
  assert.ok(!itemVue.includes('activeStep === \'implement\''), '页面不应再有 implement 面板分支');
  assert.ok(!/fallbackPipeline = \[\s*\{\s*key: 'admit'/.test(itemVue), '页面不应再以 admit 作为第一步');
});

test('computeDefaultStep 在全生命周期都只返回五步键', () => {
  const keys = new Set(['prepare', 'clarify', 'plan', 'build', 'verify']);
  const cases = [
    { item: { run: 'running' } },
    { item: { run: 'waiting' }, waitingForTag: true },
    { item: { run: 'tagged', tag: 'v1.0.1' } },
    { item: { run: 'idea' }, needsInputs: true },
    { item: { run: 'idea' }, pendingDecisionKind: 'ai_clarify' },
    { item: { run: 'idea', }, pendingDecisionKind: 'ai_plan_stale' },
    { item: { run: 'blocked' } },
    { item: { run: 'failed' } },
    { item: { run: 'idea' }, latestAISpec: true },
    { item: { run: 'idea' }, latestAISpec: true, latestAIPlan: true },
    { item: null },
  ];
  for (const c of cases) {
    const step = computeDefaultStep(c);
    assert.ok(keys.has(step), `状态 ${JSON.stringify(c)} 落点应为五步键，实际 ${step}`);
  }
  // 没有 spec 时落在 Prepare（同一个面板的 spec 半边），不再另起一格。
  assert.equal(computeDefaultStep({ item: { run: 'idea' } }), 'prepare');
  assert.equal(deriveStep0NextAction({ admitted: true, hasSpec: false })?.targetStep, 'prepare');
});

test('deriveStep5Gate 的前置跳转目标也归一为五步键', () => {
  const cases = [
    { item: { run: 'idea' }, needsInputs: true, want: 'prepare' },
    { item: { run: 'idea' }, pendingDecisionKind: 'ai_clarify', hasSpec: true, want: 'clarify' },
    { item: { run: 'idea' }, hasSpec: true, hasPlan: true, want: 'plan' },
    { item: { run: 'running' }, want: 'build' },
  ];
  for (const c of cases) {
    const gate = deriveStep5Gate({ ...c, hasUnit: true });
    assert.equal(gate.backTargetStep, c.want, `状态 ${JSON.stringify(c)} 的返回目标应为 ${c.want}`);
  }
  const rework = deriveStep5Gate({ item: { run: 'waiting' }, waitingForTag: true, reworkRunning: true, hasUnit: true });
  assert.equal(rework.gateBlock?.backStep, 'build');
});

test('单步重跑与步骤记录都走后端接口，页面不自造判据', () => {
  const apiJs = readSrc('api.js');
  assert.match(apiJs, /itemStages:\s*\(signal\)\s*=>\s*request\('\/api\/item-stages'/);
  assert.match(apiJs, /rerunItemStage:\s*\(id, stage, pbc\)\s*=>[\s\S]*\/stages\/'\s*\+\s*encodeURIComponent\(stage\)\s*\+\s*'\/run'/);

  const itemVue = readSrc('views/ItemView.vue');
  // 「谁做的 / 哪个模型 / 输入哪一版」直接读 guidance.stageRecords，不在页面猜。
  assert.match(itemVue, /const stageRecords = computed\(\(\) => guidance\.value\?\.stageRecords \|\| \[\]\)/);
  assert.match(itemVue, /data-testid="stage-record"/);
  assert.match(itemVue, /data-testid="stage-record-model"/);
  assert.match(itemVue, /data-testid="stage-record-input"/);
  // 没记模型/输入版本时如实显示「判不了」，不拿配置默认值补。
  assert.match(itemVue, /'未记录（判不了）'/);
  // Prepare 的两半（准入 + spec）在同一面板分开说。
  assert.match(itemVue, /const prepareAdmitHalf = computed\(\(\) => guidance\.value\?\.prepareAdmit/);
  assert.match(itemVue, /const prepareSpecHalf = computed\(\(\) => guidance\.value\?\.prepareSpec/);
  assert.match(itemVue, /data-testid="prepare-spec-half"/);
  // 每步都有重跑入口，且把后端拒绝理由原样展示（stage-rerun-note）。
  assert.match(itemVue, /data-testid="stage-rerun-btn"/);
  assert.match(itemVue, /data-testid="stage-rerun-note"/);
  assert.match(itemVue, /stageRerunNote\.value = e\.message/);
});

test('打 tag 前端闸感知 HEAD 上工作项的评审结论（Verify 未过不可打）', () => {
  const verifyVue = readSrc('views/VerifyView.vue');
  assert.match(verifyVue, /const itemReviews = computed\(\(\) => state\.value\?\.itemReviews \|\| \{\}\)/);
  assert.match(verifyVue, /item\.reviewVerdict === 'changes_requested'/);
  assert.match(verifyVue, /item\.reviewStale/);
  // 只拦「正等着打 tag」的项；历史无评审记录不拦。
  assert.match(verifyVue, /if \(!item \|\| !item\.readyForTag\) continue;/);
  // 拦阻理由要进入 tagReason，按钮据此不可用。
  assert.match(verifyVue, /if \(reviewBlock\.value\) return reviewBlock\.value;/);
});