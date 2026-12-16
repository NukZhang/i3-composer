// 发布环境状态与晋级验收（Gitee #IL2RJ0）。
//
// 判据与其它专项脚本同一写法：账本事实 + 页面 DOM。
//   - 入口：侧栏项目行的 layers 图标与构建页新增的「发布」tab 到的是同一页（发布编排）；
//   - 汇总：GET /api/projects/{id}/release-envs 每个环境一行；没发过的环境 health=unknown 且给原因；
//   - 晋级：从 active 批次晋级到下一档，新批次记录 sourceBatch，锁定的 tag/digest 不变；
//   - 不可晋级：来源不是 active、混入非来源单元、越权，都被拒且不落事实。
//
// 用法：BASE=http://127.0.0.1:18090 RUN_TAG=r1 SHOTS=/tmp/shots node acceptance_release_envs.cjs
// 依赖 seed 演示数据（项目 p1 的 dun 已打 tag）：没有可发布单元时脚本会在第 3 段明确 SKIP 并继续。
const assert = require('node:assert/strict');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_PATH || 'playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || Date.now().toString(36)).slice(-12);
const shots = process.env.SHOTS;

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  await requirePubsub(base);
  if (shots) mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  const results = [];
  const check = (name, ok, detail) => {
    results.push({ name, ok: !!ok });
    console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail === undefined ? '' : ' :: ' + JSON.stringify(detail)));
  };
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 980 } });
    page.setDefaultTimeout(15000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const errors = [];
    page.on('pageerror', (e) => errors.push(e.message));
    const stage = page.locator('main.stage');
    const shot = async (name) => {
      if (shots) await page.screenshot({ path: join(shots, name + '.png'), animations: 'disabled' });
    };
    const api = (path, opts) => page.evaluate(async ([p, o]) => {
      const r = await fetch(p, o || {});
      return { code: r.status, body: await r.json().catch(() => null) };
    }, [path, opts]);
    const post = (path, body) => api(path, {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
    });
    const role = async (r) => {
      await page.goto('/', { waitUntil: 'domcontentloaded' });
      await page.locator('.rolebar').getByRole('button', { name: r, exact: true }).click();
      await page.locator('.rolebar .rolebtn.on').getByText(r, { exact: true }).waitFor();
    };

    await role('SA');

    // ---- 1. 侧栏图标：同一页、同一份投影 ----
    const projects = await api('/api/projects');
    assert.equal(projects.code, 200);
    const proj = (projects.body.projects || [])[0];
    assert.ok(proj, '验收实例里至少有一个项目');
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.locator(`.sidebar [data-proj="${proj.id}"]`).click();
    const row = page.locator(`.sidebar [data-proj="${proj.id}"]`);
    const [orchResp] = await Promise.all([
      page.waitForResponse((r) => new URL(r.url()).pathname === `/api/projects/${proj.id}/orch`),
      row.locator('.orch-ico').click(),
    ]);
    assert.equal(orchResp.status(), 200);
    await stage.getByTestId('orch-envs').waitFor();
    check('1 侧栏 layers 图标进入发布编排并渲染环境汇总', await stage.getByText('各环境在跑什么', { exact: true }).isVisible());

    // ---- 2. 环境汇总：每个环境一行；没发过的写「判不了」并给原因 ----
    const summary = await api('/api/projects/' + proj.id + '/release-envs');
    check('2 汇总接口返回四个环境', summary.code === 200 && summary.body.envs.length === 4, summary.body.envs && summary.body.envs.map((e) => e.env));
    const rows = stage.locator('[data-testid="orch-envs"] .orch-env-row[data-env]');
    check('2 页面渲染四个环境行', (await rows.count()) === 4, await rows.count());
    const unknownRows = (summary.body.envs || []).filter((e) => e.health === 'unknown');
    check('2 没有批次的环境判不了并给原因', unknownRows.every((e) => e.reason), unknownRows.map((e) => [e.env, e.reason]));
    check('2 health 只取 ok/dead/unknown', (summary.body.envs || []).every((e) => ['ok', 'dead', 'unknown'].includes(e.health)),
      (summary.body.envs || []).map((e) => e.health));
    if (unknownRows.length) {
      const firstUnknown = unknownRows[0];
      await rows.filter({ hasText: firstUnknown.env }).first().getByText('判不了', { exact: true }).waitFor();
      check('2 页面把 unknown 显式写成「判不了」', true, firstUnknown.env);
    }
    await shot('01-env-summary');

    // ---- 3. 构建页「发布」tab：与侧栏同一路由、同一投影 ----
    const unit = (await api('/api/units')).body.units.find((u) => u.proj === proj.id);
    if (unit) {
      // 回到单元上下文：侧栏先选单元，再进构建页。
      await page.locator(`.sidebar [data-unit="${unit.id}"]`).click().catch(() => {});
      await page.evaluate(() => { window.location.hash = ''; });
      const buildBtn = page.locator('.sidebar .trow.sub2').filter({ hasText: '构建' });
      if (await buildBtn.count()) {
        await buildBtn.first().click();
        const tab = page.getByTestId('build-release-tab');
        if (await tab.count()) {
          await tab.click();
          await stage.getByTestId('orch-envs').waitFor();
          check('3 构建页「发布」tab 到的是发布编排（不新增页面）', await stage.getByText('各环境在跑什么', { exact: true }).isVisible());
          await shot('02-from-build-tab');
        } else {
          check('3 构建页有「发布」tab', false, '未找到 data-testid=build-release-tab');
        }
      } else {
        console.log('SKIP 3 当前项目没有可打开构建页的单元');
      }
    }

    // ---- 4. 晋级：从 active 批次搬到下一档，锁定与来源都进账 ----
    const ready = (await api('/api/projects/' + proj.id + '/orch')).body.units.filter((u) => u.ready);
    if (!ready.length) {
      console.log('SKIP 4 没有已打 tag 的单元，跳过真实晋级（seed 演示数据未写入）');
    } else {
      const target = ready[0];
      const rel = await post(`/api/projects/${proj.id}/orch/release`, { env: 'SIT', mode: 'full', units: [target.id] });
      check('4 先发到 SIT', rel.code === 201, rel.body && rel.body.error);
      if (rel.code === 201) {
        const src = rel.body;
        // 页面刷新后历史批次行出现「晋级到 UAT」。
        await page.reload({ waitUntil: 'domcontentloaded' });
        await page.locator(`.sidebar [data-proj="${proj.id}"]`).click();
        await row.locator('.orch-ico').click();
        await stage.getByTestId('orch-envs').waitFor();
        const srcRow = stage.locator('.row').filter({ hasText: src.id }).first();
        const advBtn = srcRow.getByTestId('advance-batch');
        await advBtn.waitFor();
        check('4 批次行给出「晋级到 UAT」', (await advBtn.textContent()).includes('晋级到 UAT'), await advBtn.textContent());

        page.once('dialog', (d) => d.accept());
        const [advResp] = await Promise.all([
          page.waitForResponse((r) => r.url().includes('/orch/advance') && r.request().method() === 'POST'),
          advBtn.click(),
        ]);
        const adv = await advResp.json();
        check('4 页面按钮晋级成功并落到下一档', advResp.status() === 201 && adv.env === 'UAT', { status: advResp.status(), body: adv });
        check('4 新批次记录来源批次', adv.sourceBatch === src.id, adv.sourceBatch);
        const sameTag = (adv.units || []).every((u, i) => u.tag === src.units[i].tag && u.digest === src.units[i].digest);
        check('4 锁定的 tag / digest 与来源批次一致（不是重新取 HEAD）', sameTag, { src: src.units.map((u) => [u.tag, u.digest]), adv: (adv.units || []).map((u) => [u.tag, u.digest]) });
        await stage.getByTestId('orch-envs').waitFor();
        await shot('03-advanced');

        // 汇总里 UAT 现在指向这一批，且健康是执行侧给的结论。
        const sum2 = await api('/api/projects/' + proj.id + '/release-envs');
        const uat = (sum2.body.envs || []).find((e) => e.env === 'UAT');
        check('4 汇总里 UAT 指向晋级批次', uat && uat.batchId === adv.id, uat);
        check('4 晋级批次的健康不是凭账本猜绿', uat && ['ok', 'dead', 'unknown'].includes(uat.health) && (uat.health !== 'unknown' || uat.reason), uat);

        // 不可晋级：混入非来源单元被拒。
        const bad = await post(`/api/projects/${proj.id}/orch/advance`, { from: src.id, to: '预发', units: [target.id, 'not-in-batch'] });
        check('4 混入非来源单元的晋级被拒', bad.code === 400 && String(bad.body && bad.body.error).includes('不在来源批次'), bad);
      }
    }

    // ---- 5. 被拒的晋级不落事实：不存在的批次 404、未签名 403 ----
    const before = (await api('/api/projects/' + proj.id + '/orch')).body.batches.length;
    const missing = await post(`/api/projects/${proj.id}/orch/advance`, { from: 'REL-does-not-exist', to: 'UAT' });
    check('5 不存在的来源批次被拒（不静默成功）', missing.code === 404, missing);
    // 清掉会话 Cookie 再发同一请求：发布动作要 ActTag，未签名一律 403。
    await page.context().clearCookies();
    const unsigned = await post(`/api/projects/${proj.id}/orch/advance`, { from: 'REL-1', to: 'UAT' });
    check('5 未签名会话晋级被拒 403', unsigned.code === 403, unsigned);
    await role('SA');
    const after = (await api('/api/projects/' + proj.id + '/orch')).body.batches.length;
    check('5 被拒的晋级没有落批次', before === after, { before, after });

    check('无页面异常', errors.length === 0, errors);
    await shot('04-final');
    const failed = results.filter((r) => !r.ok);
    console.log(`SUMMARY ${results.length - failed.length}/${results.length} passed`);
    if (failed.length) process.exitCode = 1;
  } finally {
    await browser.close();
  }
}

main().catch((error) => {
  console.error('FATAL', error);
  process.exitCode = 1;
});
