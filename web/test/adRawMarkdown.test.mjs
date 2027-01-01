// 原始 AD Markdown 查看/下载抽屉与仓库文件导航测试（Gitee #IL7KX4）。
// 运行：node --test web/test/adRawMarkdown.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

const buildViewSource = readSrc('views/BuildView.vue');
const pbcAdPanelSource = readSrc('components/PBCADPanel.vue');

test('BuildView 正确识别 docs/ad-contract.json 与 docs/project-ad.md 元数据并支持跳转', () => {
  assert.match(buildViewSource, /p === 'docs\/ad-contract\.json'[\s\S]*?target:\s*'plan\/ad'/);
  assert.match(buildViewSource, /p === 'docs\/project-ad\.md'[\s\S]*?target:\s*'ad-overview'/);
  assert.match(buildViewSource, /target === 'ad-overview'[\s\S]*?前往项目级整体 AD 视图查看/);
  assert.match(buildViewSource, /if \(target === 'ad-overview' \|\| target === 'adOverview'\)\s*\{\s*S\.view = 'ad';/);
});

test('PBCADPanel 提供原始 Markdown 抽屉与一键下载，并严守三态与 .arch-* 类名约定', () => {
  // 1) 顶栏入口按钮与抽屉结构
  assert.match(pbcAdPanelSource, /data-testid="pbc-ad-raw-md-btn"/);
  assert.match(pbcAdPanelSource, /data-testid="pbc-ad-raw-md-drawer"/);
  assert.match(pbcAdPanelSource, /data-testid="pbc-ad-raw-md-loading"/);
  assert.match(pbcAdPanelSource, /data-testid="pbc-ad-raw-md-empty"/);
  assert.match(pbcAdPanelSource, /data-testid="pbc-ad-raw-md-content"/);
  assert.match(pbcAdPanelSource, /data-testid="pbc-ad-raw-md-download"/);

  // 2) 下载文件名格式为 ad-<unit>-<v>.md，且支持回退读取 unitRepoFiles 的 docs/ad.md
  assert.match(pbcAdPanelSource, /return `ad-\$\{safeUnit\}-\$\{safeVer\}\.md`;/);
  assert.match(pbcAdPanelSource, /api\.artifactVersions\(props\.unit,\s*'ad',\s*ver\)/);
  assert.match(pbcAdPanelSource, /api\.unitRepoFiles\(props\.unit\)/);
  assert.match(pbcAdPanelSource, /repoFiles\['docs\/ad\.md'\]/);

  // 3) 抽屉显式互斥三态（v-if="rawMdLoading" / v-else-if="rawMdError || !rawMdText" / v-else）
  assert.match(pbcAdPanelSource, /v-if="rawMdLoading"[\s\S]*?v-else-if="rawMdError \|\| !rawMdText"[\s\S]*?v-else/);

  // 4) 严守 EasyList 护栏：新增抽屉仅使用 .arch-md-* / .arch-drawer*，不引入 .ad-* 隐藏碰撞类名
  assert.match(pbcAdPanelSource, /class="arch-drawer arch-md-drawer"/);
  assert.match(pbcAdPanelSource, /\.arch-md-pre\s*\{/);
  const noComments = pbcAdPanelSource
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/<!--[\s\S]*?-->/g, '');
  for (const cls of ['ad-detail', 'ad-field', 'ad-bar', 'ad-grid', 'ad-row', 'ad-table', 'ad-tabs', 'ad-box', 'ad-drawer']) {
    assert.doesNotMatch(noComments, new RegExp(`class="[^"]*\\b${cls}\\b`), `禁止 EasyList 冲突类名 class="${cls}"`);
    assert.doesNotMatch(noComments, new RegExp(`\\.${cls}(?![A-Za-z0-9_-])`), `禁止 EasyList 冲突选择器 .${cls}`);
  }
});
