// 复核 /api/live 的 403 是不是「首屏在建签之前就发请求」的竞态。
const { chromium } = require('/Users/nukzhang/.hermes/hermes-agent/node_modules/playwright');
const BASE = process.env.BASE || 'http://127.0.0.1:18120';
const SID = process.env.SID;
const CHROME = '/Users/nukzhang/Library/Caches/ms-playwright/chromium-1217/chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing';

async function run(label, preSign) {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true });
  const page = await browser.newPage();
  const fails = [];
  page.on('response', (r) => { if (r.status() >= 400) fails.push(r.status() + ' ' + new URL(r.url()).pathname); });
  if (preSign) {
    await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
    await page.evaluate(async () => {
      await fetch('/api/role', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ role: 'PA' }) });
    });
  }
  await page.goto(`${BASE}/conversation?session=${SID}&view=chat`, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('[data-testid="workspace-composer"]', { timeout: 30000 });
  await page.waitForTimeout(4000);
  console.log(label, JSON.stringify(fails));
  await browser.close();
}

(async () => {
  await run('cold（直接进 /conversation，无 Cookie）', false);
  await run('warm（先签发角色 Cookie）', true);
})();
