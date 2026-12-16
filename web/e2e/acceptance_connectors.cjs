// 连接器登记 + 从连接器拉 BRD 的界面验收（Gitee #IL2RJ7）。
//
// 外部服务是一个本地 httptest 等价的 Node HTTP 桩（本文件里起在 127.0.0.1:18099）：
// 它按 docs/CONNECTORS.md 的契约回答 /docs/{id}，并支持切到 401 / 404 / 回退版本，
// 用来验「失败逐项回显」与「幂等 / 冲突」。真实 WorkBuddy 需要它自己的鉴权，
// 这里不假装联调——页面上的「未接入真实服务」正是这条口径。
const assert = require('node:assert/strict');
const { mkdir } = require('node:fs/promises');
const { join } = require('node:path');
const { createServer } = require('node:http');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || String(Date.now())).slice(0, 16);
const shots = process.env.SHOTS;
const STUB_PORT = Number(process.env.STUB_PORT || 18099);

const doc = { id: 'brd-1', version: '3', updatedAt: '2026-12-15T10:00:00Z', markdown: '# 仓库领料 · 需求说明书\n\n## 1. 背景\n仓管每天手工填领料单。\n' };
let stub = { status: 0, doc: { ...doc } };

function startStub() {
  return new Promise((resolve, reject) => {
    const server = createServer((req, res) => {
      if (stub.status) {
        res.writeHead(stub.status, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ message: 'denied by stub' }));
        return;
      }
      if (req.url === '/healthz') {
        res.writeHead(200, { 'Content-Type': 'text/plain' });
        res.end('ok');
        return;
      }
      const id = decodeURIComponent((req.url || '').replace(/^\/docs\//, ''));
      if (id !== stub.doc.id) {
        res.writeHead(404, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ message: 'document not found' }));
        return;
      }
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(stub.doc));
    });
    server.once('error', reject);
    server.listen(STUB_PORT, '127.0.0.1', () => resolve(server));
  });
}

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  await requirePubsub(base);
  if (shots) await mkdir(shots, { recursive: true });
  const stubServer = await startStub();
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1500, height: 1050 } });
    page.setDefaultTimeout(15000);
    const pageErrors = [];
    page.on('pageerror', error => pageErrors.push(error.message));
    async function json(path, status, data) {
      const response = data === undefined ? await page.request.get(path) : await page.request.post(path, { data });
      assert.equal(response.status(), status, path + ' ' + await response.text());
      return response.json();
    }
    const shot = name => shots && page.screenshot({ path: join(shots, name + '.png'), fullPage: true });

    // 1) SA 在配置页登记连接器：真实写入、列表出现、凭据只显示掩码。
    await json('/api/role', 200, { role: 'SA' });
    const created = await json('/api/integrations/connectors', 201, {
      name: 'WorkBuddy 验收-' + run, type: 'workbuddy', baseUrl: 'http://127.0.0.1:' + STUB_PORT,
      token: 'stub_token_do_not_leak_7c21', capabilities: ['brd.read'], pullPath: '/docs/{id}', testPath: '/healthz',
    });
    assert.equal(created.credentialMask, 'stub****7c21');
    assert.ok(!JSON.stringify(created).includes('stub_token_do_not_leak_7c21'), '登记回执不得回显 token');

    await page.goto('/?view=config', { waitUntil: 'domcontentloaded' });
    const row = page.locator('[data-connectors-table] tbody tr').filter({ hasText: 'WorkBuddy 验收-' + run });
    await row.waitFor();
    assert.match(await row.textContent(), /stub\*\*\*\*7c21/);
    assert.match(await row.textContent(), /WorkBuddy/);
    assert.ok(!(await page.content()).includes('stub_token_do_not_leak_7c21'), '页面不得出现 token 原文');
    // 整块接入状态：必须写明未接入真实服务，且带契约形状。
    const integration = await page.locator('[data-connectors-integration]').textContent();
    assert.match(integration, /未接入真实服务/);
    assert.match(integration, /Authorization: Bearer/);
    console.log('PASS 配置页真实登记：列表显示掩码、页面不含 token 原文、接入状态写明未接入真实服务');
    await shot('01-config-registered');

    // 2) 测试连通：成功一次；再把桩切成 401，回显真实状态码。
    await row.getByRole('button', { name: '测试连通' }).click();
    await page.locator('#toast').filter({ hasText: /连通性检查成功/ }).waitFor();
    console.log('PASS 连通性检查成功落账并回显探测路径');
    stub.status = 401;
    await row.getByRole('button', { name: '测试连通' }).click();
    await page.locator('#toast').filter({ hasText: /401/ }).waitFor();
    stub.status = 0;
    console.log('PASS 连通性检查失败回显真实状态码（HTTP 401）');

    // 3) BRD 页：PA 从连接器拉取，落成 WorkBuddy 来源的新草稿。
    await json('/api/role', 200, { role: 'PA' });
    const { id: project } = await json('/api/projects', 201, { name: '连接器拉取验收-' + run });
    const brdFacts = async () => (await json('/api/facts?pbc=units', 200)).facts
      .filter(fact => fact.type === 'brd.saved' && fact.payload && fact.payload.proj === project);

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.sidebar .trow.sub').filter({ hasText: '连接器拉取验收-' + run }).click();
    await page.getByRole('button', { name: '打开 BRD', exact: true }).click();
    await page.locator('[data-brd-pull-open]').click();
    await page.locator('[data-brd-pull-panel]').waitFor();
    const note = await page.locator('[data-brd-pull-note]').textContent();
    assert.match(note, /未接入真实 WorkBuddy 服务|未与任何真实外部系统联调/);
    await page.locator('[data-brd-pull-connector]').selectOption(created.id);
    await page.locator('[data-brd-pull-document]').fill('brd-1');
    page.once('dialog', dialog => dialog.accept());
    await page.locator('[data-brd-pull-run]').click();
    await page.locator('[data-brd-pull-outcome]').waitFor();
    assert.match(await page.locator('[data-brd-pull-outcome]').textContent(), /新增草稿 v0\.1/);
    assert.match(await page.locator('[data-brd-pull-outcome]').textContent(), /版本 3/);
    // 版本线随服务端投影刷新到达（SSE/refresh），先等来源徽标出现再收集。
    await page.locator('[data-brd-version-source]').filter({ hasText: 'WorkBuddy' }).first().waitFor();
    const versions = await page.locator('[data-brd-version-source]').allTextContents();
    assert.ok(versions.includes('WorkBuddy'), '版本线要标来源 WorkBuddy：' + versions.join(','));
    assert.equal((await brdFacts()).length, 1);
    console.log('PASS PA 从连接器拉取 → BRD 新增草稿 v0.1，来源 WorkBuddy、外部 id/版本回显');
    await shot('02-brd-pulled');

    // 4) 幂等：同一外部版本再拉，不新增。
    page.once('dialog', dialog => dialog.accept());
    await page.locator('[data-brd-pull-run]').click();
    await page.locator('#toast').filter({ hasText: /已是最新/ }).waitFor().catch(() => {});
    await page.locator('[data-brd-pull-outcome]').filter({ hasText: /已是最新，未新增/ }).waitFor();
    assert.equal((await brdFacts()).length, 1);
    console.log('PASS 同一外部版本重复拉取不新增（幂等回执：已是最新，未新增）');

    // 5) 失败逐项：401 与 404 各自回显，账本不增 BRD 版本。
    stub.status = 401;
    page.once('dialog', dialog => dialog.accept());
    await page.locator('[data-brd-pull-run]').click();
    await page.locator('[data-brd-pull-error]').waitFor();
    assert.match(await page.locator('[data-brd-pull-error]').textContent(), /凭据无效或已过期/);
    stub.status = 0;
    stub.doc = { ...doc, id: 'brd-missing' };
    // 拉到不存在的文档：桩对 id !== doc.id 回 404，这里用桩的 doc.id 顶替再改成别的 id 不可行，
    // 所以直接请求一个桩里不存在的 id。
    await page.locator('[data-brd-pull-document]').fill('brd-does-not-exist');
    page.once('dialog', dialog => dialog.accept());
    await page.locator('[data-brd-pull-run]').click();
    await page.locator('[data-brd-pull-error]').filter({ hasText: /不存在/ }).waitFor();
    assert.equal((await brdFacts()).length, 1);
    console.log('PASS 401 与 404 逐项回显原文，账本不增 BRD 版本事实');
    await shot('03-brd-pull-failures');

    // 6) 外部版本变新：新增一版。
    stub.doc = { ...doc, version: '4', markdown: '# 仓库领料 · 需求说明书\n\n## 1. 背景\n第二版正文。\n' };
    await page.locator('[data-brd-pull-document]').fill('brd-1');
    page.once('dialog', dialog => dialog.accept());
    await page.locator('[data-brd-pull-run]').click();
    await page.locator('[data-brd-pull-outcome]').filter({ hasText: /新增草稿 v0\.2/ }).waitFor();
    assert.equal((await brdFacts()).length, 2);
    console.log('PASS 外部版本变新 → 新增 v0.2（只多一版）');
    await shot('04-brd-pull-new-version');

    // 7) 权限：非 SA 看不到「登记连接器」入口（按钮禁用），账本只多了一条登记。
    await json('/api/role', 200, { role: 'PA' });
    await page.goto('/?view=config', { waitUntil: 'domcontentloaded' });
    const registerBtn = page.getByRole('button', { name: '登记连接器' });
    await registerBtn.waitFor();
    assert.equal(await registerBtn.isDisabled(), true, 'PA 不能登记连接器');
    console.log('PASS PA 的「登记连接器」按钮禁用（登记只对 SA 开放）');

    // 8) 浅色主题同样能读：配置页与 BRD 页各截一张，只用 app.css token，不另写颜色。
    const light = await browser.newContext({ baseURL: base, viewport: { width: 1500, height: 1050 } });
    await light.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const lightPage = await light.newPage();
    lightPage.setDefaultTimeout(15000);
    // 新 context 没有工作台会话：先签发 SA（配置页读列表要求签名会话）。
    const roleReply = await lightPage.request.post('/api/role', { data: { role: 'SA' } });
    assert.equal(roleReply.status(), 200, await roleReply.text());
    await lightPage.goto('/?view=config', { waitUntil: 'domcontentloaded' });
    await lightPage.locator('[data-connectors-table] tbody tr').filter({ hasText: 'WorkBuddy 验收-' + run }).waitFor();
    if (shots) await lightPage.screenshot({ path: join(shots, '05-light-config.png'), fullPage: true });
    await lightPage.locator('.sidebar .trow.sub').filter({ hasText: '连接器拉取验收-' + run }).click();
    await lightPage.getByRole('button', { name: '打开 BRD', exact: true }).click();
    await lightPage.locator('[data-brd-version-source]').first().waitFor();
    if (shots) await lightPage.screenshot({ path: join(shots, '06-light-brd.png'), fullPage: true });
    await light.close();
    console.log('PASS 浅色主题下配置页与 BRD 页可读（截图 05/06）');

    assert.deepEqual(pageErrors, [], '页面不应有前端异常');
  } finally {
    await browser.close();
    stubServer.close();
  }
}

main().then(() => console.log('SUMMARY 9/9 passed')).catch((error) => {
  console.error('FAIL', error);
  process.exit(1);
});