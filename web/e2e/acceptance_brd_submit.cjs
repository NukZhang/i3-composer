// 用浏览器提交实际保存的版本，并按项目核对后续输入与事实。
const assert = require('node:assert/strict');
const { mkdir } = require('node:fs/promises');
const { join } = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || String(Date.now())).slice(0, 16);
const shots = process.env.SHOTS;

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  await requirePubsub(base);
  if (shots) await mkdir(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(5000);
    const pageErrors = [];
    page.on('pageerror', error => pageErrors.push(error.message));
    async function json(path, status, data) {
      const response = data === undefined ? await page.request.get(path) : await page.request.post(path, { data });
      assert.equal(response.status(), status, path + ' ' + await response.text());
      return response.json();
    }
    const shot = name => shots && page.screenshot({ path: join(shots, name + '.png') });
    await json('/api/role', 200, { role: 'PA' });
    const name = 'BRD提交验收-' + run;
    const { id } = await json('/api/projects', 201, { name });
    const { id: other } = await json('/api/projects', 201, { name: 'BRD提交隔离-' + run });
    const root = '/api/projects/' + id + '/brd';
    const current = '/api/brd?proj=' + id;
    const overview = '/api/projects/' + id + '/overview';
    const submitPath = version => root + '/versions/' + version + '/confirm';
    const facts = async () => (await json('/api/facts?pbc=units', 200)).facts
      .filter(fact => fact.type.startsWith('brd.') && fact.payload.proj === id)
      .reverse();
    await json('/api/role', 200, { role: 'BA' });
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.sidebar .trow.sub').filter({ hasText: name }).click();
    await page.getByRole('button', { name: '打开 BRD', exact: true }).click();
    await page.getByRole('button', { name: '上传 Markdown', exact: true }).and(page.locator('button:enabled')).waitFor();
    const uploaded = page.waitForResponse(r => new URL(r.url()).pathname === root + '/uploads' && r.request().method() === 'POST');
    await page.locator('#brd-file').setInputFiles({
      name: '提交验收.md', mimeType: 'text/markdown', buffer: Buffer.from('# 第一份待确认需求\n'),
    });
    assert.equal((await uploaded).status(), 201);
    const editor = page.locator('#brd-ed');
    await page.waitForFunction(() => document.querySelector('#brd-ed')?.value.includes('第一份待确认需求'));
    await page.getByTestId('md-mode-source').click();
    await shot('01-uploaded-draft');
    const submit = page.getByRole('button', { name: '提交确认', exact: true });
    await submit.waitFor();
    assert.equal((await json(overview, 200)).nextStep.action, 'confirm_brd');
    assert.deepEqual((await facts()).map(f => f.type), ['brd.saved']);

    const confirmVersion = async (version, accept = true) => {
      const dialogPromise = page.waitForEvent('dialog');
      const click = submit.click();
      const dialog = await dialogPromise;
      assert.ok(dialog.message().includes(version), dialog.message());
      if (!accept) {
        await dialog.dismiss();
        await click;
        return;
      }
      const response = page.waitForResponse(r => new URL(r.url()).pathname === submitPath(version) && r.request().method() === 'POST');
      await dialog.accept();
      await click;
      assert.equal((await response).status(), 200);
      await page.getByText('已确认 ' + version + ' · 后续流程使用此版本', { exact: true }).waitFor();
    };
    await confirmVersion('v0.1', false);
    assert.deepEqual((await facts()).map(f => f.type), ['brd.saved']);
    await confirmVersion('v0.1');
    assert.equal((await json(overview, 200)).nextStep.action, 'create_unit');
    assert.equal((await json(current, 200)).confirmedVersion, 'v0.1');
    assert.equal((await json('/api/brd?proj=' + other, 200)).confirmedVersion, undefined);
    assert.equal(await submit.isDisabled(), true);
    await shot('02-confirmed');

    await json('/api/role', 200, { role: 'PA' });
    const { id: unit } = await json('/api/units', 201, { name: '确认后的交付单元', proj: id, kind: 'pbc' });
    await json('/api/role', 200, { role: 'BA' });
    const inputs = '/api/projects/' + id + '/units/' + unit + '/backlog-inputs';
    const readBRDInput = async () => (await json(inputs, 200)).inputs.find(row => row.kind === 'brd');
    const firstConfirmedInput = await readBRDInput();
    assert.equal(firstConfirmedInput.status, 'ready');
    assert.equal(firstConfirmedInput.version, 'v0.1');

    const save = page.getByRole('button', { name: '保存为草稿', exact: true });
    await editor.fill('# 修改后的需求');
    assert.equal(await submit.isDisabled(), true);
    const saved = page.waitForResponse(r => r.url().endsWith(current) && r.request().method() === 'POST');
    await save.click();
    assert.equal((await saved).status(), 201);
    await submit.and(page.locator('button:enabled')).waitFor();
    assert.equal((await json(current, 200)).confirmedVersion, 'v0.1');
    assert.deepEqual(await readBRDInput(), firstConfirmedInput);
    await page.getByRole('button', { name: 'v0.1', exact: true }).click();
    await page.getByRole('link', { name: '下载原件', exact: true }).waitFor();
    assert.equal(await submit.isDisabled(), true);
    assert.equal(await editor.isEditable(), false);
    await shot('03-confirmed-history');
    await page.getByRole('button', { name: '回到最新', exact: true }).click();
    assert.equal(await editor.inputValue(), '# 修改后的需求');
    await confirmVersion('v0.2');
    const secondConfirmedInput = await readBRDInput();
    assert.equal(secondConfirmedInput.status, 'ready');
    assert.equal(secondConfirmedInput.version, 'v0.2');

    await json(submitPath('v0.1'), 200, {});
    await json(submitPath('v0.2'), 200, {});
    await json('/api/projects/' + other + '/brd/versions/v0.2/confirm', 404, {});
    await json('/api/role', 200, { role: 'PA' });
    await json(submitPath('v0.2'), 200, { role: 'BA' });
    const written = await facts();
    assert.deepEqual(written.map(f => [f.type, f.payload.v, f.actor]), [
      ['brd.saved', 'v0.1', 'BA'], ['brd.confirmed', 'v0.1', 'BA'],
      ['brd.saved', 'v0.2', 'BA'], ['brd.confirmed', 'v0.2', 'BA'],
    ]);
    assert.equal(firstConfirmedInput.sourceSeq, written[1].seq);
    assert.equal(secondConfirmedInput.sourceSeq, written[3].seq);
    assert.deepEqual(pageErrors, []);
    console.log('PASS 上传与保存保持草稿，只有手动确认推进后续步骤', JSON.stringify(written));
    console.log('PASS 取消、未保存、历史、跨角色重复提交与项目隔离');
    console.log('PASS 下游输入只在再次确认时切换', JSON.stringify([firstConfirmedInput, secondConfirmedInput]));
  } finally {
    await browser.close();
  }
}

main().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
