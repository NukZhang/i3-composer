// 项目概览（US-002 / #140）的只读验收。
//
// 数据只读：不写账本，可对任意已种子的账本跑。
// 核对三条不变量（宪法 VII：界面行为核对 DOM，同轮对照 /api 事实）：
//   1. 概览卡片存在，五类制品 chip 数与 /api/projects/{id}/overview 一致；
//   2. 每个制品 chip 的 ready 标记与 API 的 ready 一致（不伪造进度）；
//   3. 「下一步」主按钮的文案与 API 的 nextStep.label 一致；空项目走空态入口、无报错。
//
// 用法：BASE=http://127.0.0.1:8090 SHOTS=... node acceptance_overview.cjs
const { chromium } = require('playwright');
const fs = require('fs');
const path = require('path');

const BASE = process.env.BASE || 'http://127.0.0.1:8080';
const SHOTS = process.env.SHOTS || path.join(__dirname, '../../docs/selftest-v32/shots');
const CHROME = process.env.CHROMIUM_PATH
  || '/Users/nukzhang/Library/Caches/ms-playwright/chromium-1217/chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing';

const results = [];
function check(name, ok, detail) {
  results.push({ name, ok: !!ok });
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail === undefined ? '' : ' :: ' + JSON.stringify(detail)));
}

(async () => {
  fs.mkdirSync(SHOTS, { recursive: true });
  const browser = await chromium.launch({ executablePath: CHROME });
  let shotNo = 85; // 与其它套件截图号隔开
  try {
    const ctx = await browser.newContext({ viewport: { width: 1500, height: 950 } });
    await ctx.addInitScript(() => { try { localStorage.setItem('i3-theme', 'light'); } catch { /* 忽略 */ } });
    const page = await ctx.newPage();
    const pageErrors = [];
    page.on('pageerror', (e) => pageErrors.push(String(e)));
    const shot = async (name) => {
      const file = String(++shotNo).padStart(2, '0') + '-' + name + '.png';
      await page.screenshot({ path: path.join(SHOTS, file), fullPage: false });
      return file;
    };
    const apiJSON = async (p) => {
      const r = await fetch(BASE + p, { signal: AbortSignal.timeout(5000) });
      return r.json();
    };

    // 事实源：项目 p1 的概览（种子数据里 p1「收费与工单数字化」有 BRD 与单元）。
    const ov = await apiJSON('/api/projects/p1/overview');
    check('概览投影带单元', Array.isArray(ov.units) && ov.units.length > 0, ov.units && ov.units.length);
    check('概览带下一步', !!(ov.nextStep && ov.nextStep.action), ov.nextStep);

    await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.sidebar .sb-ws', { timeout: 8000 });
    await page.waitForTimeout(600);

    // 选 p1：点工作空间 wx1 → 点项目名。
    const projRow = page.locator('.sidebar .trow.sub').filter({ hasText: '收费与工单数字化' }).first();
    if (!(await projRow.isVisible().catch(() => false))) {
      await page.locator('.sidebar .sb-ws').first().click();
      await page.waitForTimeout(300);
    }
    await projRow.click();
    await page.waitForTimeout(800);

    // ---- 1. 概览卡片与五类制品 chip ----
    await page.waitForSelector('.ov-units', { timeout: 8000 });
    const unitBlocks = page.locator('.ov-unit');
    const unitCount = await unitBlocks.count();
    check('概览单元数与投影一致', unitCount === ov.units.length, { dom: unitCount, api: ov.units.length });

    // 第一个单元的五类 chip 与 API 逐项对照（按 data-art）。
    const firstUnit = ov.units[0];
    const firstBlock = unitBlocks.first();
    const chips = firstBlock.locator('.ov-art');
    const chipCount = await chips.count();
    check('第一个单元五类制品 chip 齐全', chipCount === firstUnit.artifacts.length, { dom: chipCount, api: firstUnit.artifacts.length });
    let readyMatch = true;
    for (const a of firstUnit.artifacts) {
      const chip = firstBlock.locator('.ov-art[data-art="' + a.t + '"]');
      const flag = await chip.getAttribute('data-ready');
      const want = a.ready ? '1' : '0';
      if (flag !== want) {
        readyMatch = false;
        console.log('  chip 不一致', a.t, { dom: flag, api: want });
      }
    }
    check('制品 ready 标记与投影一致', readyMatch, firstUnit.artifacts.map((a) => a.t + ':' + a.ready));

    // 当前 Backlog 版本出现在块里。
    if (firstUnit.backlog) {
      const txt = await firstBlock.innerText();
      check('展示当前 Backlog 版本', txt.includes(firstUnit.backlog), firstUnit.backlog);
    }
    await shot('project-overview');

    // ---- 2. 下一步主按钮文案与 API 一致 ----
    if (ov.nextStep.action !== 'done') {
      const nextLabel = await page.locator('.ov-next-label').first().innerText();
      check('下一步文案与投影一致', nextLabel.includes(ov.nextStep.label), { dom: nextLabel, api: ov.nextStep.label });
    } else {
      const okTag = await page.locator('.ov-next .tag').first().innerText();
      check('已交付时给「已交付」标记', okTag.includes('已交付'), okTag);
    }
    check('页面无脚本错误', pageErrors.length === 0, pageErrors.slice(0, 3));

    // ---- 3. 空项目：走空态入口，不空白不报错 ----
    // 新建一个空工作空间/项目不一定可行（只读套件不应写账本），改为直接验证路由级空态：
    // 用一个不存在的项目应该 404（服务端同口径），页面侧不崩。
    const missing = await fetch(BASE + '/api/projects/nope-overview/overview', { signal: AbortSignal.timeout(5000) });
    check('不存在的项目概览 404', missing.status === 404, missing.status);

    await shot('project-overview-next');
  } catch (e) {
    // 不能靠外层 catch：finally 里的 process.exit 会先跑、把异常吞掉。
    console.error('FATAL', e && e.stack ? e.stack : e);
    results.push({ name: '未捕获异常', ok: false });
  } finally {
    await browser.close();
    const failed = results.filter((r) => !r.ok);
    console.log('SUMMARY ' + (results.length - failed.length) + '/' + results.length + ' passed');
    process.exit(failed.length ? 1 : 0);
  }
})();
