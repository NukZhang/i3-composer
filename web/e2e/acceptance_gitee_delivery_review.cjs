const assert = require('node:assert/strict');
const { join } = require('node:path');
const { chromium } = require('playwright');

// 由 TestGiteeDeliveryReviewBrowser 启动。夹具控制端点与工作台共用同一轮账本。
(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ baseURL: process.env.BASE, viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(15000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.rolebar').getByRole('button', { name: 'SA', exact: true }).click();
    await page.locator('.sidebar [data-proj="gitee-fixture"]').click();
    const review = page.getByTestId('unit-review');
    const endpoint = '/api/units/gitee-app/review';
    await review.getByText('交付分支已就绪', { exact: true }).waitFor();
    assert.equal(await page.getByTestId('repo-sync').count(), 0);
    const [opened] = await Promise.all([
      page.waitForResponse(r => new URL(r.url()).pathname === endpoint && r.request().method() === 'POST'),
      review.getByTestId('review-open-btn').click(),
    ]);
    assert.equal(opened.status(), 201);
    assert.equal((await opened.json()).review.headSha, '1'.repeat(40));
    await review.getByText('可合并性判不了').waitFor();
    assert.equal(await review.getByTestId('review-number').getAttribute('href'), 'https://gitee.com/team/repo/pulls/8');
    await review.screenshot({ path: join(process.env.SHOTS, 'gitee-pr-open.png'), animations: 'disabled' });

    for (const [change, label] of [['merged', '已合并'], ['advanced', '判不了']]) {
      assert.equal((await page.request.post('/__fixture/' + change)).status(), 204);
      await review.getByTestId('review-refresh-btn').click();
      await review.getByTestId('review-state').getByText(label, { exact: true }).waitFor();
    }
    await review.getByText(/判不了平台上的最新状态/).waitFor();
    assert.equal(await review.getByText('已合并', { exact: true }).count(), 0);
    await review.screenshot({ path: join(process.env.SHOTS, 'gitee-pr-source-changed.png'), animations: 'disabled' });
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
