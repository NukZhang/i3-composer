// 对已有在线通用 PBC SIT 批次复测。切换角色只更新当前浏览器会话。
const assert = require('node:assert/strict');
const { chromium } = require('playwright');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const project = process.env.SIT_PROJECT;
const batch = process.env.SIT_BATCH;

async function main() {
  assert(project && batch, '请设置 SIT_PROJECT（项目名）和 SIT_BATCH（在线批次号）');
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 920 } });
    await page.goto(base);
    await page.locator('.trow.sub').filter({ hasText: project }).locator('.orch-ico').click();
    const row = page.getByText(batch, { exact: true }).locator('..');
    const link = row.getByRole('link', { name: '打开 SIT 业务页面', exact: true });
    const notice = row.getByRole('alert');
    const choose = async (role) => {
      const session = page.waitForResponse((r) => new URL(r.url()).pathname === '/api/role' && r.request().method() === 'POST');
      await page.getByRole('button', { name: role, exact: true }).click();
      assert((await session).ok());
      await link.waitFor();
    };
    const denied = async (scenario) => {
      await link.click();
      await notice.getByText('请点击右上角的角色按钮，再打开 SIT 业务页面。', { exact: false }).waitFor({ timeout: 5000 });
      assert.equal(page.context().pages().length, 1, scenario + '不应留下错误标签');
      if (scenario === '首次进入' && process.env.SHOTS) {
        await row.screenshot({ path: require('node:path').join(process.env.SHOTS, 'sit-session-required.png') });
      }
      console.log('PASS', scenario);
    };
    const allowed = async (role) => {
      await choose(role);
      const popupReady = page.waitForEvent('popup');
      await link.click();
      const popup = await popupReady;
      await popup.getByRole('tab', { name: '材料字典', exact: true }).waitFor();
      await popup.locator('#table-zone[aria-busy="false"]').waitFor();
      await popup.getByRole('table', { name: '材料字典', exact: true }).getByRole('button', { name: '编辑', exact: true }).first().waitFor();
      assert.match(new URL(popup.url()).hostname, /\.pbc\.localhost$/);
      assert.equal(await popup.evaluate(() => window.opener), null);
      await notice.waitFor({ state: 'hidden' });
      await popup.close();
      console.log('PASS', role, '打开 SIT 业务页面');
    };

    const direct = await page.request.get(await link.getAttribute('href').then((href) => new URL(href, base).href), { maxRedirects: 0 });
    assert.equal(direct.status(), 403, '无签名会话仍须被服务端拒绝');
    await denied('首次进入');
    for (const role of ['BA', 'PA', 'DA', 'SA']) await allowed(role);
    await page.context().clearCookies({ name: 'i3_sess' });
    await denied('工作台已打开时会话失效');
    await allowed('SA');
  } finally {
    await browser.close();
  }
}

main().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
