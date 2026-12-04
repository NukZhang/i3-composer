// #IL0GEU / US-022：浏览并保存人工代码修改。
// 覆盖三条验收标准：
//   1. 选文件能看到源码、路径、行数与当前版本；
//   2. 未保存时离开 / 切页签要明示，未保存内容不进入构建；
//   3. 保存后生成新版本，记录修改者与文件差异，并让旧测试、镜像与预览失效。
const assert = require('node:assert/strict');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const run = (process.env.RUN_TAG || Date.now().toString(36)).toLowerCase().replace(/[^a-z0-9]/g, '').slice(0, 12);

const unit = 'manual-' + run;
const shots = process.env.SHOTS;

const files = {
  'go.mod': 'module example.org/manual\n\ngo 1.22\n',
  'main.go': 'package main\n\nfunc main() {}\n',
};

(async () => {
  await requirePubsub(base);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(45000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const request = async (method, path, code, data) => {
      const response = await page.request.fetch(path, { method, data });
      const body = await response.json();
      if (code !== undefined) assert.equal(response.status(), code, path + ' ' + JSON.stringify(body));
      return body;
    };
    const post = (path, code, data) => request('POST', path, code, data);
    const get = (path) => request('GET', path, 200);
    const role = (name) => post('/api/role', 200, { role: name });
    const shot = async (name) => {
      if (!shots) return;
      mkdirSync(shots, { recursive: true });
      await page.screenshot({ path: join(shots, name), animations: 'disabled' });
    };

    await role('PA');
    const { id: projectId } = await post('/api/projects', 201, { name: '人工代码草稿 ' + run });
    await post('/api/units', 201, { id: unit, name: '人工代码草稿', proj: projectId, kind: 'pbc' });

    // 用目录导入落第一版代码草稿（基线是空：还没有提交）。
    const folder = join(process.env.SHOTS || '/tmp', 'il0geu-src');
    mkdirSync(folder, { recursive: true });
    for (const [name, body] of Object.entries(files)) {
      require('node:fs').writeFileSync(join(folder, name), body);
    }
    await page.goto(base, { waitUntil: 'domcontentloaded' });
    // 构建页的源码编辑归 DA（build 动作）；PA 只负责建项目与单元。
    await role('DA');
    await page.goto(base, { waitUntil: 'domcontentloaded' });
    await page.locator('.sidebar [data-proj="' + projectId + '"]').click();
    await page.locator('.sidebar [data-unit="' + unit + '"]').click();
    await page.locator('.sidebar .trow.sub2').filter({ hasText: '构建' }).click();
    await page.locator('.ptab').filter({ hasText: '源码与流水线' }).click();
    await page.getByTestId('code-source-folder').setInputFiles(folder);
    const replace = page.getByRole('button', { name: '替换文件树' });
    const save = page.getByRole('button', { name: '保存为草稿' });
    await Promise.race([
      replace.waitFor(),
      page.waitForFunction(() => Array.from(document.querySelectorAll('button'))
        .some((b) => b.textContent.trim() === '保存为草稿' && !b.disabled)),
    ]);
    if (await replace.isVisible()) await replace.click();
    const [saved] = await Promise.all([
      page.waitForResponse((r) => r.url().includes('/api/artifacts') && r.request().method() === 'POST'),
      save.click(),
    ]);
    assert.equal(saved.status(), 201, await saved.text());

    // AC1：文件树、路径、行数、当前版本都在。
    await page.locator('.source-file-list').getByText('main.go').click();
    await page.getByText(/当前版本|CODE/).first().waitFor();
    assert.match(await page.locator('.ed-bar').textContent(), /main\.go/);
    assert.match(await page.locator('.ed-bar').textContent(), /4 行|3 行/);

    const state = await get('/api/state?pbc=' + unit);
    const first = state.versions.code[state.versions.code.length - 1];
    assert.equal(first.source, '手动编辑');
    assert.equal(first.by, 'DA', '保存后应记录修改者角色');

    // AC2：改了但不保存就切页签 → 弹确认；取消则留在原页签，内容还在。
    let dialog = null;
    page.once('dialog', async (d) => {
      dialog = { type: d.type(), message: d.message() };
      await d.dismiss();
    });
    await page.locator('textarea[aria-label="源码内容"]').fill('package main\n\nfunc main() { println("x") }\n');
    await page.locator('.ptab').filter({ hasText: '质量报告' }).click();
    await delay(400);
    assert.ok(dialog, '未保存时切换页签应弹确认');
    assert.match(dialog.message, /未保存/);
    assert.ok(await page.locator('textarea[aria-label="源码内容"]').isVisible(), '取消后应留在源码页签');
    await shot('01-unsaved-confirm.png');

    // 未保存内容不进构建：服务端仍是上一版草稿。
    const still = await get('/api/state?pbc=' + unit);
    assert.equal(still.versions.code[still.versions.code.length - 1].v, first.v);

    // 第二版：只改 main.go，基线是第一版草稿。
    await page.locator('textarea[aria-label="源码内容"]').fill('package main\n\nfunc main() {}\n\nfunc greet() string { return "hi" }\n');
    const [second] = await Promise.all([
      page.waitForResponse((r) => r.url().includes('/api/artifacts') && r.request().method() === 'POST'),
      save.click(),
    ]);
    assert.equal(second.status(), 201, await second.text());
    const after = await get('/api/state?pbc=' + unit);
    const latest = after.versions.code[after.versions.code.length - 1];
    assert.equal(latest.base, first.v, '第二版应记录基线');
    assert.deepEqual(latest.changed, ['main.go'], JSON.stringify(latest.changed));

    // AC3：新草稿让测试、镜像与预览失效，页面看得见。
    assert.ok(after.invalidated, '新草稿应标注旧证据失效');
    assert.deepEqual([after.invalidated.tests, after.invalidated.builds, after.invalidated.preview], [true, true, true]);
    assert.equal(after.invalidated.draft, latest.v);
    await page.getByTestId('source-invalidated').waitFor();
    assert.match(await page.getByTestId('source-invalidated').textContent(), /旧证据已失效/);
    await shot('02-source-invalidated.png');

    // 预览页同样不说旧镜像还能代表当前代码。
    await page.locator('.ptab').filter({ hasText: '启动预览' }).click();
    await page.getByTestId('source-invalidated').waitFor();

    console.log('PASS 人工代码草稿记录修改者、基线与文件差异，并让旧证据失效', JSON.stringify({
      unit, first: first.v, latest: latest.v, by: latest.by, base: latest.base, changed: latest.changed,
      invalidated: after.invalidated,
    }));
    console.log('SUMMARY Manual code draft 3/3');
  } finally {
    const cleanup = new AbortController();
    try {
      await Promise.race([browser.close(), delay(10000, undefined, { signal: cleanup.signal })]);
    } finally { cleanup.abort(); }
  }
})().catch((error) => {
  console.error(error);
  process.exit(1);
});
