const assert = require('node:assert/strict');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require('playwright');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const shots = process.env.SHOTS;
const manualDraft = [
  '# 访客登记 BRD',
  '## 4. 关键规则',
  '访客须出示预约凭证。',
  '## 5. 验收口径',
  '已登记访客可以按编号查询。',
].join('\n');

let passed = 0;

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(8_000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.sidebar .trow.sub').filter({ hasText: '收费与工单数字化' }).click();
    await page.getByRole('button', { name: '打开 BRD', exact: true }).click();
    const editor = page.locator('#brd-ed');
    const snapshot = async () => {
      const response = await page.request.get('/api/brd?proj=p1');
      assert.equal(response.status(), 200);
      return response.json();
    };
    const saved = await snapshot();
    const mutations = [];
    page.on('request', (request) => {
      if (request.method() !== 'GET' && request.method() !== 'HEAD') mutations.push(new URL(request.url()).pathname);
    });
    const preview = page.getByRole('button', { name: '预览待确认事项模板', exact: true });
    const append = page.getByRole('button', { name: '追加到草稿', exact: true });
    const undo = page.getByRole('button', { name: '撤销模板插入', exact: true });
    const previewPanel = page.getByRole('region', { name: '待确认事项模板', exact: true });

    await editor.fill(manualDraft);
    await preview.click();
    await previewPanel.waitFor();
    const template = await previewPanel.locator('pre').textContent();
    assert.match(template, /^## 待确认事项\n/);
    assert.equal(await editor.inputValue(), manualDraft);
    if (shots) {
      mkdirSync(shots, { recursive: true });
      await page.screenshot({ path: join(shots, 'issue122-template-preview.png') });
    }
    await page.getByRole('button', { name: '取消预览', exact: true }).click();
    await previewPanel.waitFor({ state: 'hidden' });
    assert.equal(await editor.inputValue(), manualDraft);
    passed++;
    console.log('PASS 模板可预览及取消，已有草稿章节原样保留');

    await preview.click();
    await append.click();
    const inserted = manualDraft + '\n\n' + template;
    assert.equal(await editor.inputValue(), inserted);
    await editor.fill('前置说明\n' + inserted);
    await editor.fill('前置说明\n' + inserted + '\n\n补充约定');
    await undo.click();
    assert.equal(await editor.inputValue(), '前置说明\n' + manualDraft + '\n\n补充约定');
    passed++;
    console.log('PASS 追加保留关键规则及后续章节，撤销仅移除模板并保留前后新增内容');

    await preview.click();
    await append.click();
    const customised = (await editor.inputValue()).replace('量化口径', '每月按预约编号汇总');
    await editor.fill(customised);
    assert.equal(await undo.isDisabled(), true);
    assert.equal(await editor.inputValue(), customised);
    assert.deepEqual(await snapshot(), saved);
    assert.deepEqual(mutations, []);
    passed++;
    console.log('PASS 修改过的模板不被清空，预览、追加和撤销均不写账本');

    await page.getByRole('button', { name: 'PA', exact: true }).click();
    await page.getByText('无权编辑 BRD（BA 专属）', { exact: false }).waitFor();
    assert.equal(await preview.isDisabled(), true);
    assert.equal(await editor.isEditable(), false);
    assert.deepEqual(await snapshot(), saved);
    passed++;
    console.log('PASS 非 BA 角色无法通过模板修改草稿');
  } finally {
    await browser.close();
  }
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => console.log('SUMMARY ' + passed + '/4 passed'));
