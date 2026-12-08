// 用隔离账本验收按 PBC 上传交付原型和切换交互预览。
const assert = require('node:assert/strict');
const { createHash } = require('node:crypto');
const { mkdirSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const tag = (process.env.RUN_TAG || Date.now().toString(36)).replace(/[^a-z0-9]/gi, '').slice(0, 12).toLowerCase();
const shots = process.env.SHOTS;
const unit = 'delivery-' + tag;
const other = 'neighbor-' + tag;
const deliveryPath = '/api/prototype-deliveries';
const history = '[data-testid="prototype-import-select"]';
const frame = '[data-testid="prototype-native-frame"]';

function fixture(label) {
  return Buffer.from(`<!doctype html><html lang="zh-CN"><meta charset="utf-8">
<title>${label}</title><style>body { margin: 0; padding: 44px; color: #153144; font-family: sans-serif; background: #eff8fa }
section { padding: 30px; max-width: 550px; background: white; border-radius: 14px }
button { padding: 10px 18px; color: white; background: #126971; border: none; border-radius: 7px }</style>
<section><h1>${label}</h1><p id="delivery-status">等待确认</p>
<button type="button" onclick="document.getElementById('delivery-status').textContent='交互确认完成'">确认领料</button></section></html>`);
}

(async () => {
  await requirePubsub(base);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(45000);
    let passed = 0;
    function pass(label) {
      passed++;
      console.log('PASS ' + label);
    }
    const role = async (name) => {
      const button = page.locator('.rolebar').getByRole('button', { name, exact: true });
      await button.click();
      await page.locator('.rolebar .rolebtn.on').and(button).waitFor();
    };
    const post = async (path, data, status) => {
      const response = await page.request.post(base + path, { data });
      assert.equal(response.status(), status, await response.text());
      return response.json();
    };
    const get = async (path) => {
      const response = await page.request.get(base + path);
      assert.equal(response.status(), 200, await response.text());
      return response.json();
    };

    await page.goto(base);
    await role('PA');
    const projectName = '交付原型专项 ' + tag;
    const { id: project } = await post('/api/projects', { name: projectName }, 201);
    const createUnit = (id, name) => post('/api/units', { id, name, proj: project, kind: 'pbc' }, 201);
    await createUnit(unit, '领料 PBC');
    await createUnit(other, '相邻 PBC');
    await page.reload();
    await page.locator('.sidebar .trow.sub').filter({ hasText: projectName }).click();
    const openPrototype = async (id) => {
      await page.locator(`.sidebar [data-unit="${id}"]`).click();
      await page.locator('.sidebar .trow.sub2').filter({ hasText: '原型' }).click();
    };
    await openPrototype(unit);
    const uploadButton = page.getByRole('button', { name: '上传交付原型', exact: true });
    const upload = async (name, buffer) => {
      const [chooser] = await Promise.all([page.waitForEvent('filechooser'), uploadButton.click()]);
      const [response] = await Promise.all([
        page.waitForResponse(r => new URL(r.url()).pathname === deliveryPath && r.request().method() === 'POST'),
        chooser.setFiles({ name, mimeType: 'text/html', buffer }),
      ]);
      assert.equal(response.status(), 201, await response.text());
      return response.json();
    };

    const firstHTML = fixture('领料流程 · 第一版');
    const first = await upload('inventory-1.html', firstHTML);
    await page.frameLocator(frame).getByRole('heading', { name: '领料流程 · 第一版' }).waitFor();
    assert.equal(first.deliveryVersion, '1.0.1');
    assert.equal(first.digest, 'sha256:' + createHash('sha256').update(firstHTML).digest('hex'));
    pass('在 PBC 原型页单文件上传，原件摘要和新版本一致');

    const preview = page.frameLocator(frame);
    assert.equal(await page.locator(frame).getAttribute('sandbox'), 'allow-scripts allow-forms');
    await preview.getByRole('button', { name: '确认领料' }).click();
    await preview.getByText('交互确认完成').waitFor();
    pass('在隔离 iframe 内点击交互，页面结果真实更新');
    if (shots) {
      mkdirSync(shots, { recursive: true });
      await page.screenshot({ path: join(shots, '01-interactive-preview.png'), animations: 'disabled' });
    }

    const second = await upload('inventory-2.html', fixture('领料流程 · 第二版'));
    await preview.getByRole('heading', { name: '领料流程 · 第二版' }).waitFor();
    assert.equal(second.deliveryVersion, '1.0.2');
    await page.locator(history).selectOption(String(first.seq));
    await preview.getByRole('heading', { name: '领料流程 · 第一版' }).waitFor();
    pass('替换文件生成新版本，仍可在线打开旧原件');

    const bad = await page.request.post(base + deliveryPath + '?pbc=' + unit, {
      multipart: { file: { name: 'inventory.zip', mimeType: 'application/zip', buffer: Buffer.from('无效文件') } },
    });
    assert.equal(bad.status(), 400);
    assert.match((await bad.json()).error, /仅支持.*\.html/);
    const { facts } = await get('/api/facts?pbc=' + unit);
    const { protoImports } = await get('/api/state?pbc=' + unit);
    const protoFacts = facts.filter(f => f.type === 'prototype.imported' || f.type === 'artifact.drafted');
    assert.equal(protoFacts.length, 2);
    for (const source of [first, second]) {
      assert(protoFacts.some(f => f.type === 'artifact.drafted' && f.seq === source.seq && f.at === source.at &&
        f.payload.v === source.deliveryVersion && f.payload.prototypeImportSeq === source.seq));
      assert(protoImports.some(item => item.seq === source.seq && item.at === source.at &&
        item.deliveryVersion === source.deliveryVersion && item.projectId === project && item.digest === source.digest));
    }
    pass('拒绝原型包，账本只有两次合法上传且各自关联交付草稿');

    const review = await page.request.post(base + '/api/prototype-imports?pbc=' + unit, {
      multipart: { file: { name: 'review.html', mimeType: 'text/html', buffer: fixture('后上传的评审原型') } },
    });
    assert.equal(review.status(), 201);
    const reviewMeta = await review.json();
    await openPrototype(other);
    await page.locator(frame).waitFor({ state: 'detached' });
    const byOther = await page.request.get(base + '/api/prototype-imports/' + first.seq + '/native?pbc=' + other);
    assert.equal(byOther.status(), 404);
    pass('相邻 PBC 的界面和原件地址均按单元隔离');

    await openPrototype(unit);
    await preview.getByRole('heading', { name: '领料流程 · 第二版' }).waitFor();
    await page.locator(history).selectOption(String(reviewMeta.seq));
    await preview.getByRole('heading', { name: '后上传的评审原型' }).waitFor();
    pass('重开原型页默认预览交付版本，较新的评审原件可从历史打开');

    await page.locator(history).selectOption(String(second.seq));
    await role('BA');
    await preview.getByRole('heading', { name: '领料流程 · 第二版' }).waitFor();
    assert.equal(await uploadButton.isEnabled(), true);
    const guest = await browser.newContext();
    const unauthorized = await guest.request.post(base + deliveryPath + '?pbc=' + unit, {
      multipart: { file: { name: 'inventory-3.html', mimeType: 'text/html', buffer: firstHTML } },
    });
    assert.equal(unauthorized.status(), 403);
    await guest.close();
    pass('BA 可以预览与上传，直接匿名上传被拒绝');

    if (shots) writeFileSync(join(shots, 'facts.json'), JSON.stringify({ project, unit, other, origins: protoImports, facts: protoFacts }, null, 2) + '\n');
    console.log('SUMMARY ' + passed + '/' + passed + ' passed');
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
