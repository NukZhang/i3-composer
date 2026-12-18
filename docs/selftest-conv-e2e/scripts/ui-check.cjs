// 对话工作台 UI 验收：决策卡渲染、多选项卡点选、系统消息样式、拍板后自动续跑。
// 只驱动真实页面（/conversation?session=…）与真实接口，不做任何账本写入。
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('/Users/nukzhang/.hermes/hermes-agent/node_modules/playwright');

const BASE = process.env.BASE || 'http://127.0.0.1:18120';
const SID = process.env.SID;
const SHOTS = process.env.SHOTS || '/tmp/conve2e/shots';
const CHROME = process.env.CHROME || '/Users/nukzhang/Library/Caches/ms-playwright/chromium-1217/chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing';

const results = [];
function check(name, ok, detail) {
  results.push({ name, ok: !!ok, detail });
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail === undefined ? '' : ' :: ' + JSON.stringify(detail)));
}

async function waitFor(fn, ms = 30000, step = 400) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    const v = await fn();
    if (v) return v;
    await new Promise((r) => setTimeout(r, step));
  }
  return null;
}

(async () => {
  fs.mkdirSync(SHOTS, { recursive: true });
  const browser = await chromium.launch({ executablePath: CHROME, headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  const consoleErrors = [];
  const failedRequests = [];
  page.on('console', (m) => { if (m.type() === 'error') consoleErrors.push(m.text()); });
  page.on('pageerror', (e) => consoleErrors.push(String(e)));
  page.on('response', (r) => { if (r.status() >= 400) failedRequests.push(r.status() + ' ' + new URL(r.url()).pathname); });

  // 冷启动竞态单独取证（见 ui-cold-start.cjs）；这里按真实用户路径先落到工作台再进对话。
  await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
  await page.evaluate(async () => {
    await fetch('/api/role', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ role: 'PA' }) });
  });
  await page.goto(`${BASE}/conversation?session=${SID}&view=chat`, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('[data-testid="workspace-composer"]', { timeout: 30000 });

  // 1) 多选项卡：四个环境按钮都在。
  const opts = ['sit', 'uat', 'staging', 'prod'];
  const present = {};
  for (const k of opts) present[k] = !!(await page.$(`[data-testid="decision-option-${k}"]`));
  check('发布卡把四个环境都渲染成选项按钮', opts.every((k) => present[k]), present);

  // 2) 系统消息按「系统 · 决策结论」显示。
  const systemLabel = await page.locator('text=系统 · 决策结论').count();
  check('决策结论显示为「系统 · 决策结论」', systemLabel > 0, { count: systemLabel });
  const picked = await page.locator('text=选中：UAT').count();
  check('已拍板的卡显示「选中：UAT」', picked > 0, { count: picked });

  await page.screenshot({ path: path.join(SHOTS, '01-release-card-options.png'), fullPage: true });

  // 3) 点选「SIT」：提交 + 真实执行 + 自动续跑，不需要再发一句话。
  const sitBtn = await page.$('[data-testid="decision-option-sit"]');
  check('待拍板的多选项卡可点选', !!sitBtn);
  if (sitBtn) {
    await sitBtn.click();
    const continued = await waitFor(async () => {
      const text = await page.locator('body').innerText();
      return text.includes('选中：SIT（sit）') && text.includes('发布批次已按你选的环境创建');
    }, 45000);
    check('点选 SIT 后落结论并自动续跑（页面未再发消息）', !!continued);
    const execText = await page.locator('[data-testid="decision-exec-result"]').last().innerText().catch(() => '');
    check('卡片显示真实执行结果', /SIT/.test(execText), { execText: execText.slice(0, 160) });
  }
  await page.screenshot({ path: path.join(SHOTS, '02-after-auto-continue.png'), fullPage: true });

  const modelText = await page.locator('[data-testid="model-static"]').innerText().catch(() => '');
  check('页面显示本轮模型', /fixture-model/.test(modelText), { modelText });
  check('页面无脚本错误', consoleErrors.length === 0, consoleErrors.slice(0, 3));
  check('页面无失败请求', failedRequests.length === 0, failedRequests.slice(0, 5));

  fs.writeFileSync(path.join(SHOTS, 'ui-result.json'), JSON.stringify(results, null, 2));
  await browser.close();
  const failed = results.filter((r) => !r.ok).length;
  console.log(`\n${results.length - failed}/${results.length} passed`);
  process.exit(failed ? 1 : 0);
})().catch((e) => {
  console.error('UI 验收异常：', e);
  process.exit(2);
});
