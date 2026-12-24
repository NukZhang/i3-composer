// 轨迹 tab 与全宽轨迹页的只读验收（#136）。
//
// 数据只读：不写账本，可在任意时刻对任意账本跑。
// 前提：当前项目 p1 有种子单元与事实（fee 有提交/验收/缺陷站点）。
//
// 核对三条不变量（宪法 VII：界面行为核对 DOM，同轮对照 /api 事实）：
//   1. 右栏「轨迹」tab 的站点数与 /api/units/{id}/trace 的投影一致；
//   2. 点开一个站点，读到的事实原文（seq 与该条 fact 的 payload）与 /api/facts?pbc= 里同 seq 的那条一致；
//   3. 全宽轨迹页合并多本账，线路数与 /api/projects/{id}/trace 一致，过滤只调暗不删行。
//
// 用法：BASE=http://127.0.0.1:8083 SHOTS=... node acceptance_trace.cjs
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
  let shotNo = 80; // 与其它套件的截图号隔开，便于辨认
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

    // 事实源：fee 单元的轨迹投影与原始事实流（含 payload）。同轮对照，不缓存旧值。
    const unitId = 'fee';
    const trace = await apiJSON('/api/units/' + unitId + '/trace?limit=200');
    const facts = await apiJSON('/api/facts?pbc=' + unitId + '&limit=200');
    check('单元轨迹投影有站点', Array.isArray(trace.stations) && trace.stations.length > 0, trace.stations && trace.stations.length);
    check('/api/facts 带 payload 原文', facts.facts.every((f) => f.payload !== undefined), facts.facts[0] && Object.keys(facts.facts[0]));

    await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
    // 等第一次投影加载完成（侧栏出现工作空间行）。
    await page.waitForSelector('.sidebar .sb-ws', { timeout: 8000 });
    await page.waitForTimeout(600);

    // 选 p1：点工作空间 wx1 → 点项目「收费与工单数字化」。
    // 工作空间名由 /api/projects 提供；只点项目名（不是发布编排图标）。
    const projRow = page.locator('.sidebar .trow.sub').filter({ hasText: '收费与工单数字化' }).first();
    if (!(await projRow.isVisible().catch(() => false))) {
      const wsRow = page.locator('.sidebar .sb-ws').first();
      await wsRow.click();
      await page.waitForTimeout(300);
    }
    await projRow.click();
    await page.waitForTimeout(700);

    // 选 fee 单元（点单元名，不是阶段）。
    const unitRow = page.locator('.sidebar .trow.sub[data-unit="fee"]').first();
    await unitRow.click();
    await page.waitForTimeout(600);

    // ---- 1. 右栏「轨迹」tab（右栏默认隐藏，先手动展开） ----
    const showRightBtn = page.getByRole('button', { name: '显示右栏', exact: true });
    if (await showRightBtn.isVisible().catch(() => false)) {
      await showRightBtn.click();
    }
    await page.locator('.rp-tab').filter({ hasText: '轨迹' }).click();
    await page.waitForFunction(() => document.querySelectorAll('.trace-list .tr-row').length > 0, null, { timeout: 8000 });
    const rowCount = await page.locator('.trace-list .tr-row').count();
    check('轨迹 tab 站点数与投影一致', rowCount === trace.stations.length, { dom: rowCount, api: trace.stations.length });

    const metaText = await page.locator('.tp-meta').first().innerText();
    check('轨迹 tab 标出站点数', metaText.includes(String(trace.stations.length)), metaText);
    await shot('trace-tab');

    // ---- 2. 点开一个「提交」站点，核对 seq 与 payload 原文 ----
    const commitStation = trace.stations.find((s) => s.kind === 'commit') || trace.stations[0];
    const factForSeq = facts.facts.find((f) => f.seq === commitStation.seq);
    check('所选站点能在 /api/facts 里找到同 seq 的事实', !!factForSeq, { seq: commitStation.seq, type: factForSeq && factForSeq.type });
    // 点开对应站点：按站点标题定位到那一行（标题在投影与 DOM 里一致）。
    await page.locator('.trace-list .tr-row').filter({ hasText: commitStation.title }).first().click();
    await page.waitForTimeout(300);
    const detail = page.locator('.tr-detail').first();
    const detailText = await detail.innerText();
    check('展开详情里有该 seq', detailText.includes('#' + commitStation.seq), detailText.slice(0, 100));
    if (factForSeq) {
      check('展开详情里的 actor 与事实一致', detailText.includes(factForSeq.actor), { actor: factForSeq.actor, detail: detailText.slice(0, 100) });
      // 至少要读到原文里的一个值（digest 或 no），证明 detail 真展示了 payload 而非空壳。
      const vals = Object.values(factForSeq.payload || {}).filter((v) => typeof v === 'string' && v.length > 3);
      const shown = vals.some((v) => detailText.includes(v));
      check('展开详情展示了事实原文内容（payload）', shown, { tried: vals.slice(0, 4) });
    }
    await shot('trace-station-open');

    // ---- 3. 展开到全宽轨迹页，核对线路数 + 过滤只调暗 ----
    await page.locator('.tp-headrow button').click(); // 「展开」
    await page.waitForFunction(() => document.querySelectorAll('.tv-row').length > 0, null, { timeout: 8000 });
    const proj = await apiJSON('/api/projects/p1/trace?limit=400');
    const rowsBefore = await page.locator('.tv-row').count();
    check('全宽轨迹站点数与项目投影一致', rowsBefore === proj.stations.length, { dom: rowsBefore, api: proj.stations.length });
    const lineTags = await page.locator('.tv-lineover').count();
    check('全宽轨迹线路数与项目投影一致', lineTags === proj.lines.length, { dom: lineTags, api: proj.lines.length });
    await shot('trace-full');

    // 点「提交」过滤：提交类站点保持不调暗，其它类别被调暗，但行数不变。
    await page.locator('.chip').filter({ hasText: '提交' }).first().click();
    await page.waitForTimeout(300);
    const rowsAfter = await page.locator('.tv-row').count();
    const dimmedCount = await page.locator('.tv-row.dim').count();
    check('过滤不删行', rowsAfter === rowsBefore, { before: rowsBefore, after: rowsAfter });
    check('过滤把非提交类站点调暗', dimmedCount > 0, { dimmed: dimmedCount });
    await shot('trace-filter');

    check('页面无脚本错误', pageErrors.length === 0, pageErrors.slice(0, 3));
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
