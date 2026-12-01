// 在独立验收实例上创建两个项目，用 DOM、原件和同一轮事实流对照验收 #142。
const assert = require('node:assert/strict');
const { mkdir, readFile } = require('node:fs/promises');
const { join } = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || String(Date.now())).slice(0, 16);
const shots = process.env.SHOTS;
const filename = '需求原件.markdown';
const original = Buffer.from('\ufeff# 项目需求\r\n\r\n保留尾部空格  \r\n', 'utf8');
const editorText = '# 项目需求\n\n保留尾部空格  \n';
const limit = 1024 * 1024;
let passed = 0;

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  await requirePubsub(base);
  if (shots) await mkdir(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(20_000);
    const pageErrors = [];
    page.on('pageerror', error => pageErrors.push(error.message));

    async function json(path, status, data) {
      const response = data === undefined ? await page.request.get(path) : await page.request.post(path, { data });
      assert.equal(response.status(), status, path);
      return response.json();
    }
    async function uploadViaAPI(path, name, buffer) {
      return page.request.post(path, { multipart: { file: { name, mimeType: 'text/markdown', buffer } } });
    }
    const takeShot = name => shots && page.screenshot({ path: join(shots, 'issue142-' + name + '.png') });

    await json('/api/role', 200, { role: 'PA' });
    const name = 'BRD上传验收-' + run;
    const { id } = await json('/api/projects', 201, { name });
    const { id: other } = await json('/api/projects', 201, { name: 'BRD隔离验收-' + run });
    await json('/api/role', 200, { role: 'BA' });
    const root = '/api/projects/' + id + '/brd';
    const uploadPath = root + '/uploads';
    const currentPath = '/api/brd?proj=' + id;
    const facts = async () => (await json('/api/facts?pbc=units', 200)).facts
      .filter(fact => fact.type === 'brd.saved' && fact.payload.proj === id)
      .reverse();
    assert.deepEqual(await facts(), []);

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.sidebar .trow.sub').filter({ hasText: name }).click();
    await page.getByRole('button', { name: '打开 BRD', exact: true }).click();
    const upload = page.getByRole('button', { name: '上传 Markdown', exact: true });
    const editor = page.locator('#brd-ed');
    await upload.and(page.locator('button:enabled')).waitFor();
    assert.equal(await upload.isEnabled(), true);
    const uploaded = page.waitForResponse(r => new URL(r.url()).pathname === uploadPath && r.request().method() === 'POST');
    await page.locator('#brd-file').setInputFiles({ name: filename, mimeType: 'text/markdown', buffer: original });
    assert.equal((await uploaded).status(), 201);
    await page.getByText('v0.1 · 草稿随提交进入制品树', { exact: true }).waitFor();
    await editor.and(page.locator('textarea:not([readonly]):enabled')).waitFor();
    assert.equal(await editor.inputValue(), editorText);
    assert.equal(await editor.isEditable(), true);
    const first = await json(currentPath, 200);
    assert.equal(first.versions[0].file, filename);
    assert.equal(first.versions[0].by, 'BA');
    assert.equal(first.versions[0].text, undefined);
    await takeShot('uploaded');

    const prefix = '# 最大正文\n';
    const pathological = prefix + '<'.repeat(limit - Buffer.byteLength(prefix));
    assert.equal(Buffer.byteLength(pathological), limit);
    const save = page.getByRole('button', { name: '保存为草稿', exact: true });
    await editor.fill(pathological);
    await page.getByPlaceholder('保存说明（可选）').fill('  手填说明  ');
    const saved = page.waitForResponse(r => r.url().endsWith(currentPath) && r.request().method() === 'POST');
    await save.click();
    assert.equal((await saved).status(), 201, '1 MiB 的 < 正文必须能越过实际 Dapr 请求限制');
    await page.getByText('v0.2 · 草稿随提交进入制品树', { exact: true }).waitFor();
    const current = await json(currentPath, 200);
    assert.equal(current.text.length, pathological.length);
    assert.ok(current.text === pathological, '从 Dapr 重放的编辑正文必须完整');
    let written = await facts();
    assert.deepEqual(written.map(f => [f.payload.v, f.actor, f.payload.file || '']), [
      ['v0.1', 'BA', filename], ['v0.2', 'BA', ''],
    ]);
    assert.equal(written[1].payload.note, '  手填说明  ');
    for (const fact of written) {
      assert.equal(fact.payload.text, undefined);
      assert.equal(fact.payload.textBase64, undefined);
    }
    passed++;
    console.log('PASS 上传与恰好 1 MiB 编辑分别落链', JSON.stringify(written));

    await editor.fill('# 尚未保存');
    const external = await json(currentPath, 201, { text: '# 外部版本', note: '另一个客户端保存' });
    assert.equal(external.v, 'v0.3');
    await page.getByText('v0.3 · 草稿随提交进入制品树', { exact: true }).waitFor();
    assert.equal(await editor.inputValue(), '# 尚未保存');
    assert.equal((await json(currentPath, 200)).text, '# 外部版本');
    written = await facts();
    await page.getByRole('button', { name: 'v0.1', exact: true }).click();
    const originalLink = page.getByRole('link', { name: '下载原件', exact: true });
    await originalLink.waitFor();
    assert.equal(await editor.inputValue(), editorText);
    assert.equal(await editor.isEditable(), false);
    assert.equal(await save.isDisabled(), true);
    const downloadEvent = page.waitForEvent('download');
    await originalLink.click();
    const download = await downloadEvent;
    assert.equal(download.suggestedFilename(), filename);
    assert.deepEqual(await readFile(await download.path()), original);
    await takeShot('history');
    await page.getByRole('button', { name: '回到最新', exact: true }).click();
    assert.equal(await editor.inputValue(), '# 尚未保存');
    assert.deepEqual(await facts(), written);
    passed++;
    console.log('PASS 历史只读、原件逐字节可取回，并保留未保存的最新草稿');

    await save.click();
    await page.getByText('v0.4 · 草稿随提交进入制品树', { exact: true }).waitFor();
    await page.getByText('未保存', { exact: true }).waitFor({ state: 'hidden' });
    assert.equal(await editor.inputValue(), '# 尚未保存');
    assert.equal((await json(currentPath, 200)).text, '# 尚未保存');
    written = await facts();
    assert.deepEqual(written.map(f => f.payload.v), ['v0.1', 'v0.2', 'v0.3', 'v0.4']);
    assert.equal(written.at(-1).payload.note, '保存 BRD 草稿');
    passed++;
    console.log('PASS 外部保存保留未保存正文，本次保存更新编辑器和审计说明');

    assert.equal((await uploadViaAPI(uploadPath, 'invalid.docx', original)).status(), 400);
    assert.equal((await uploadViaAPI(uploadPath, filename, Buffer.alloc(limit + 1, 97))).status(), 413);
    await json(currentPath, 413, { text: pathological + '<' });
    assert.equal((await page.request.get('/api/projects/' + other + '/brd/versions/v0.1/original')).status(), 404);
    const anonymous = new FormData();
    anonymous.append('file', new Blob([original]), filename);
    assert.equal((await fetch(new URL(uploadPath, base), { method: 'POST', body: anonymous })).status, 403);
    assert.equal((await fetch(new URL(currentPath, base), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ text: '# anonymous' }),
    })).status, 403);

    await page.getByRole('button', { name: 'DA', exact: true }).click();
    await page.getByText('无权编辑 BRD（BA 专属）', { exact: false }).waitFor();
    assert.equal(await upload.isVisible(), false);
    assert.equal(await save.isDisabled(), true);
    assert.equal((await uploadViaAPI(uploadPath, filename, original)).status(), 403);
    await json(currentPath, 403, { text: '# policy denied', role: 'BA' });
    assert.deepEqual(await facts(), written);
    assert.deepEqual(pageErrors, []);
    passed++;
    console.log('PASS 错误格式、超限、跨项目、匿名和越权请求均未新增事实');
  } finally {
    await browser.close();
  }
}

main().catch(error => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => console.log('SUMMARY ' + passed + '/4 passed'));
