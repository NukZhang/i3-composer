// #IL1SNH：在真实构建页验证工程文档的文件面板与代码草稿。
const assert = require('node:assert/strict');
const { mkdirSync, readFileSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const run = (process.env.RUN_TAG || Date.now().toString(36)).toLowerCase().replace(/[^a-z0-9]/g, '').slice(0, 12);
const unit = 'markdown-' + run;
const query = '?pbc=' + unit;
const shots = process.env.SHOTS;

const doc = [
  '# 工程架构',
  '',
  '> 文档随交付单元同步到仓库。',
  '',
  '- **服务层**校验订单',
  '- 数据层保存订单',
  '',
  '```mermaid',
  'flowchart LR',
  '    Browser["浏览器"] -->|"同源 API"| Spring["Spring Boot 3"]',
  '    Spring -->|"JDBC"| DB["达梦 DM8"]',
  '```',
  '',
  '```go',
  'func main() {}',
  '```',
  '',
  '<details>仓库原生 HTML</details>',
  '',
  '| ApplicationComponent | DeploymentEnvironment | ServiceEndpoint | ObservabilityDashboard | PersistenceConfiguration |',
  '| --- | --- | --- | --- | --- |',
  '| checkout | development | internal | metrics | sqlite |',
  '',
  ...Array.from({ length: 32 }, (_, i) => '部署步骤 ' + (i + 1)),
  '',
].join('\n');
const editablePath = 'guide.MARKDOWN';
const original = '# 开发指南\n\n按工程约定构建。\n';
const revised = '# 草稿指南\n\n- 保留未保存的编辑。\n';
const goSource = 'package main\n\nfunc main() {}\n';

(async () => {
  await requirePubsub(base);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({
      baseURL: base,
      viewport: { width: 1440, height: 960 },
      permissions: ['clipboard-read', 'clipboard-write'],
    });
    page.setDefaultTimeout(10000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));

    async function request(method, path, status, data) {
      const response = await page.request.fetch(path, { method, data });
      assert.equal(response.status(), status, method + ' ' + path);
      return response.json();
    }

    async function shot(name, area) {
      if (!shots) return;
      mkdirSync(shots, { recursive: true });
      await area.screenshot({ path: join(shots, name), animations: 'disabled' });
    }

    await request('POST', '/api/role', 200, { role: 'DA' });
    const { id: project } = await request('POST', '/api/projects', 201, { name: 'Markdown 工程 ' + run });
    await request('POST', '/api/units', 201, { id: unit, name: '订单服务', proj: project, kind: 'pbc' });
    await request('POST', '/api/artifacts' + query, 201, { artifact: 'ad', text: doc });
    const initial = await request('POST', '/api/artifacts' + query, 201, {
      artifact: 'code', files: { [editablePath]: original, 'main.go': goSource },
    });

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.sidebar [data-proj="' + project + '"]').click();
    await page.locator('.sidebar [data-unit="' + unit + '"]').click();
    await page.locator('.sidebar .trow.sub2').filter({ hasText: '构建' }).click();
    await page.locator('.ptab').filter({ hasText: '源码与流水线' }).click();

    const repo = page.getByTestId('code-ide');
    const tree = repo.getByTestId('code-file-tree');
    const card = repo.getByTestId('code-blob-card');
    const file = (name) => tree.getByText(name, { exact: true });
    const preview = card.getByRole('article', { name: 'Markdown 预览' });
    const modes = card.getByRole('group', { name: 'Markdown 显示方式' });
    const previewMode = modes.getByRole('button', { name: '预览', exact: true });
    const sourceMode = modes.getByRole('button', { name: '源码', exact: true });
    const editor = card.getByRole('textbox', { name: '源码内容' });
    const edit = repo.getByRole('button', { name: '编辑源码' });
    const save = page.getByRole('button', { name: '保存为草稿' });

    await file('ad.md').click();
    await preview.getByRole('heading', { name: '工程架构', exact: true }).waitFor({ timeout: 5000 });
    const mermaidBlock = preview.locator('.md-mermaid[data-mermaid-block="rendered"]').first();
    await mermaidBlock.locator('svg').waitFor({ timeout: 10000 });
    assert.equal(await mermaidBlock.getAttribute('data-mermaid-theme'), 'light');
    assert.ok((await mermaidBlock.locator('svg').boundingBox()).width > 80, 'Mermaid 流程图应渲染为可见 SVG');
    await mermaidBlock.getByRole('button', { name: '源码', exact: true }).click();
    assert.ok((await mermaidBlock.locator('.md-mermaid-src code').textContent()).includes('flowchart LR'));
    await mermaidBlock.getByRole('button', { name: '图表', exact: true }).click();
    await mermaidBlock.locator('svg').waitFor({ timeout: 5000 });
    assert.equal(await previewMode.getAttribute('aria-pressed'), 'true');
    assert.ok(await repo.getByTestId('repo-doc-readonly-badge').isVisible());
    const table = preview.getByRole('table');
    assert.equal(await table.getByRole('columnheader').count(), 5);
    assert.equal(await preview.getByRole('listitem').count(), 2);
    assert.equal(await preview.locator('b').textContent(), '服务层');
    assert.equal(await preview.locator('blockquote').textContent(), '文档随交付单元同步到仓库。');
    assert.equal(await preview.locator('pre code').textContent(), 'func main() {}');
    assert.ok(await preview.getByText('<details>仓库原生 HTML</details>', { exact: true }).isVisible());
    assert.equal(await preview.locator('details').count(), 0);
    const lightBackground = await preview.evaluate((el) => getComputedStyle(el).backgroundColor);
    await shot('01-engineering-doc-light.png', repo);

    await page.getByRole('button', { name: '切换到深色' }).click();
    await page.waitForFunction(() => document.querySelector('.md-mermaid')?.getAttribute('data-mermaid-theme') === 'dark', null, { timeout: 10000 });
    const hideRightBtn = page.getByRole('button', { name: '隐藏右栏' });
    if (await hideRightBtn.isVisible().catch(() => false)) {
      await hideRightBtn.click();
    }
    await page.setViewportSize({ width: 690, height: 960 });
    assert.notEqual(await preview.evaluate((el) => getComputedStyle(el).backgroundColor), lightBackground);
    assert.ok((await preview.boundingBox()).width >= 300, '窄窗正文应有可读宽度');
    await table.scrollIntoViewIfNeeded();
    assert.ok(await table.evaluate((el) => {
      el.scrollLeft = el.scrollWidth;
      return el.scrollLeft > 0;
    }), '窄窗宽表格应可横向滚动到末列');
    assert.ok(await preview.evaluate((el) => {
      el.scrollTop = el.scrollHeight;
      const last = el.lastElementChild.getBoundingClientRect();
      return el.scrollWidth <= el.clientWidth && el.scrollTop > 0 && last.bottom <= el.getBoundingClientRect().bottom;
    }), '长文档末尾应可见，宽表格不应撑开正文');
    await preview.evaluate((el) => { el.scrollTop = 0; });
    await shot('02-engineering-doc-dark-narrow.png', card);
    await page.setViewportSize({ width: 1440, height: 960 });
    const showRightBtn = page.getByRole('button', { name: '显示右栏' });
    if (await showRightBtn.isVisible().catch(() => false)) {
      await showRightBtn.click();
    }
    await page.getByRole('button', { name: '切换到浅色' }).click();
    console.log('PASS 工程文档默认预览，渲染常用 Markdown，HTML 为文本，明暗主题和窄窗长文档可读');

    async function checkRawFile(name, text) {
      await card.getByRole('button', { name: /^(复制|已复制)$/ }).click();
      await page.waitForFunction(async (expected) => await navigator.clipboard.readText() === expected, text);
      const [download] = await Promise.all([
        page.waitForEvent('download'),
        card.getByRole('button', { name: '下载', exact: true }).click(),
      ]);
      assert.equal(download.suggestedFilename(), name);
      assert.deepEqual(readFileSync(await download.path()), Buffer.from(text));
    }

    await checkRawFile('ad.md', doc);
    await sourceMode.click();
    assert.equal(await editor.inputValue(), doc);
    assert.equal(await sourceMode.getAttribute('aria-pressed'), 'true');
    assert.equal(await editor.isEditable(), false);
    assert.equal(await edit.count(), 0);
    assert.equal(await card.getByRole('button', { name: '删除此文件' }).count(), 0);
    await shot('03-engineering-doc-source.png', repo);
    await file('README.md').click();
    await preview.getByRole('heading', { name: '订单服务', exact: false }).waitFor();
    assert.ok(await repo.getByTestId('repo-doc-readonly-badge').isVisible());
    assert.equal(await repo.getByTestId('repo-doc-jump-edit').count(), 0);
    console.log('PASS 工程文档源码只读，复制与下载返回原文，选择 README 恢复预览');

    await file(editablePath).click();
    await preview.getByRole('heading', { name: '开发指南', exact: true }).waitFor();
    assert.equal(await repo.getByTestId('repo-doc-readonly-badge').count(), 0);
    await edit.click();
    assert.ok(await editor.evaluate((el) => document.activeElement === el));
    assert.equal(await editor.inputValue(), original);
    await editor.fill(revised);
    await previewMode.click();
    await preview.getByRole('heading', { name: '草稿指南', exact: true }).waitFor();
    await sourceMode.click();
    assert.equal(await editor.inputValue(), revised);
    await checkRawFile(editablePath, revised);

    await file('main.go').click();
    assert.equal(await modes.count(), 0);
    assert.equal(await editor.inputValue(), goSource);
    assert.equal(await editor.isEditable(), true);
    await file(editablePath).click();
    await preview.getByRole('heading', { name: '草稿指南', exact: true }).waitFor();
    const readCode = async () => (await request('GET', '/api/state' + query, 200)).versions.code.at(-1);
    assert.equal((await readCode()).v, initial.version);
    await shot('04-unsaved-markdown-preview.png', repo);
    const [saved] = await Promise.all([
      page.waitForResponse((response) => response.url().endsWith('/api/artifacts' + query) && response.request().method() === 'POST'),
      save.click(),
    ]);
    assert.equal(saved.status(), 201);
    const { version } = await saved.json();
    const persisted = await readCode();
    assert.equal(persisted.v, version);
    assert.deepEqual(persisted.files, { [editablePath]: revised, 'main.go': goSource });
    await page.waitForFunction(() => Array.from(document.querySelectorAll('button'))
      .some((button) => button.textContent.trim() === '保存为草稿' && button.disabled));
    const { facts } = await request('GET', '/api/facts' + query, 200);
    const codeDrafts = facts.filter(({ type, payload }) => type === 'artifact.drafted' && payload.t === 'code');
    assert.deepEqual(codeDrafts.map(({ actor, payload }) => [actor, payload.v]), [
      ['DA', version], ['DA', initial.version],
    ]);
    console.log('PASS 大写扩展名默认预览，切换和选文件保留未保存内容，普通源码可编辑，草稿写回账本');

    await file('ad.md').click();
    await repo.getByTestId('repo-doc-jump-edit').click();
    const documentEditor = page.locator('[aria-label="AD 正文"][contenteditable="true"]');
    await documentEditor.getByRole('heading', { name: '工程架构', exact: true }).waitFor();
    console.log('PASS 只读工程文档仍可跳转到对应方案编辑器');
  } finally {
    await browser.close();
  }
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
