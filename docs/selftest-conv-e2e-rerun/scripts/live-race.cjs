// 复核 /api/live 的 403 是不是「首屏在建签之前就发请求」的竞态（Gitee #IL46CO）。
//
// 两轮对比：
//   cold —— 无 Cookie 直接进 /conversation，角色 Cookie 由页面自己签发；
//   warm —— 先落到首页把角色 Cookie 签好，再进 /conversation。
// 除失败请求外，单独列出 /api/live 的每次状态码：修复前 cold 首帧必有一条 403，
// 修复后 cold 应当从第一条起就是 200。
const { chromium } = require('/Users/nukzhang/.hermes/hermes-agent/node_modules/playwright');
const BASE = process.env.BASE || 'http://127.0.0.1:18150';
const SID = process.env.SID;
const CHROME = process.env.CHROME || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';

async function run(label, preSign) {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true });
  // 冷启动必须是全新的浏览器上下文：复用 context 会带着上一轮的 Cookie，测不到竞态。
  const context = await browser.newContext();
  const page = await context.newPage();
  const fails = [];
  const live = [];
  page.on('response', (r) => {
    const pathname = new URL(r.url()).pathname;
    if (pathname === '/api/live') live.push(r.status() + ' /api/live');
    if (r.status() >= 400) fails.push(r.status() + ' ' + pathname);
  });
  if (preSign) {
    await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
    await page.evaluate(async () => {
      await fetch('/api/role', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ role: 'PA' }) });
    });
  }
  await page.goto(`${BASE}/conversation?session=${SID}&view=chat`, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('[data-testid="workspace-composer"]', { timeout: 30000 });
  await page.waitForTimeout(6000);
  console.log(label, 'live=' + JSON.stringify(live), 'fails=' + JSON.stringify(fails));
  await browser.close();
}

(async () => {
  await run('cold（直接进 /conversation，无 Cookie）', false);
  await run('warm（先签发角色 Cookie）', true);
})();
