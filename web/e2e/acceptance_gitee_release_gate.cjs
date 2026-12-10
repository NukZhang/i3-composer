const assert = require('node:assert/strict');
const { join } = require('node:path');
const { chromium } = require('playwright');

// 由 TestGiteeReleaseGateAtOriginalEndpoint 启动，复用同轮合成账本和真实 BFF 路由。
(async () => {
  assert.ok(process.env.BASE && process.env.SHOTS);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ baseURL: process.env.BASE, viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(15000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.rolebar').getByRole('button', { name: 'SA', exact: true }).click();
    const row = page.locator('.sidebar [data-proj="gitee-gate"]');
    await row.getByTitle(/^发布编排 · /).click();
    const stage = page.locator('main.stage');
    await stage.getByRole('heading', { name: '发布编排', exact: true }).waitFor();
    await stage.locator('select').filter({ has: page.getByRole('option', { name: '生产', exact: true }) }).selectOption('生产');
    await stage.getByRole('button', { name: /发布本批次/ }).click();
    const [response] = await Promise.all([
      page.waitForResponse(r => new URL(r.url()).pathname === '/api/projects/gitee-gate/orch/release' && r.request().method() === 'POST'),
      stage.getByRole('button', { name: '发布', exact: true }).click(),
    ]);
    assert.equal(response.status(), 400);
    const body = await response.json();
    assert.equal(body.gate.key, 'git-review');
    assert.equal(body.gate.unknown, true);
    await page.getByText(/判不了：Gitee 交付评审缺少当前项目、仓库与分支的授权/).waitFor();
    await stage.getByText('还没有发布过批次。', { exact: true }).waitFor();
    await page.screenshot({ path: join(process.env.SHOTS, 'gitee-production-blocked.png'), animations: 'disabled' });
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
