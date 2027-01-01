import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const dir = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(dir, '../src', rel), 'utf8');

test('P0-1: PBCADPanel 提供完整 AD 结构确认 / 对象级确认 / 撤销确认 / 授权 / 评测入口且严守 EasyList 护栏 (#IL7LQF)', () => {
  const pbcAd = readSrc('components/PBCADPanel.vue');
  const planView = readSrc('views/PlanView.vue');

  // 1) 顶部治理条与契约区具备确认结构、授权认可、撤销授权、对象级确认、撤销确认、AD 评测入口
  assert.match(pbcAd, /data-testid="ad-pbc-governance"/);
  assert.match(pbcAd, /data-testid="ad-structure-confirm"/);
  assert.match(pbcAd, /data-testid="ad-pbc-authorize"/);
  assert.match(pbcAd, /data-testid="ad-pbc-revoke"/);
  assert.match(pbcAd, /data-testid="ad-confirm-objects"/);
  assert.match(pbcAd, /data-testid="ad-revoke-confirm"/);
  assert.match(pbcAd, /data-testid="ad-open-eval"/);
  assert.match(pbcAd, /data-testid="ad-sec-eval"/);
  assert.match(pbcAd, /data-testid="ad-evaluation-loading"/);
  assert.match(pbcAd, /data-testid="ad-evaluation-submit"/);
  assert.match(pbcAd, /data-testid="ad-pbc-gov-reason"/);
  assert.match(pbcAd, /data-testid="ad-contract-auth-reason"/);

  // 2) PlanView 中不再残留被包裹在 v-if="!isAD" 内的死模板 <div v-if="isAD" class="card ad-struct">
  assert.doesNotMatch(planView, /<div v-if="isAD" class="card ad-struct"/);

  // 3) 严守 EasyList 广告拦截防碰撞门禁
  const noComments = pbcAd.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '');
  for (const cls of ['ad-detail', 'ad-field', 'ad-bar', 'ad-grid', 'ad-row', 'ad-table', 'ad-tabs', 'ad-box', 'ad-drawer']) {
    assert.doesNotMatch(noComments, new RegExp(`class="[^"]*\\b${cls}\\b`), `PBCADPanel 模板禁用 class="${cls}"`);
    assert.doesNotMatch(noComments, new RegExp(`\\.${cls}(?![A-Za-z0-9_-])`), `PBCADPanel 样式禁用 .${cls}`);
  }
});

test('P0-2 & P2-1: BuildView 挂载 BacklogInputs / BacklogGenerations / BacklogEdits / BacklogCoverage 并区分手动导入态 (#IL7LQF)', () => {
  const buildVue = readSrc('views/BuildView.vue');
  const genVue = readSrc('components/BacklogGenerations.vue');
  const covVue = readSrc('components/BacklogCoverage.vue');
  const apiJs = readSrc('api.js');

  assert.match(buildVue, /import BacklogInputs from '\.\.\/components\/BacklogInputs\.vue'/);
  assert.match(buildVue, /import BacklogGenerations from '\.\.\/components\/BacklogGenerations\.vue'/);
  assert.match(buildVue, /import BacklogEdits from '\.\.\/components\/BacklogEdits\.vue'/);
  assert.match(buildVue, /import BacklogCoverage from '\.\.\/components\/BacklogCoverage\.vue'/);
  assert.match(buildVue, /<BacklogInputs[\s\S]*?<BacklogGenerations/);
  assert.match(buildVue, /data-testid="backlog-imported-only"/);
  assert.match(genVue, /<BacklogCoverage/);
  assert.match(covVue, /data-testid="backlog-coverage"/);
  assert.match(covVue, /data-testid="backlog-coverage-loading"/);
  assert.match(apiJs, /backlogCoverage:\s*\(/);
});

test('P0-3 & P2-2: BuildView 通用 PBC 启动预览卡片与 PlanView 接受草稿即时回显 (#IL7LQF)', () => {
  const buildVue = readSrc('views/BuildView.vue');
  const planView = readSrc('views/PlanView.vue');
  const apiJs = readSrc('api.js');

  assert.doesNotMatch(buildVue, /通用示例未配置可操作的业务预览。/);
  assert.match(buildVue, /data-testid="pbc-preview-card"/);
  assert.match(buildVue, /startGenericPreview/);
  assert.match(buildVue, /stopGenericPreview/);
  assert.match(apiJs, /stopPBCTest:/);

  // PlanView acceptDraft 成功后立即更新本地 versions 状态再刷新单元投影
  assert.match(planView, /entry\.st = j\?\.st \|\| 'accepted'/);
});
