// 分批放量验收（Gitee #IL2RJ2）。
//
// 判据与其它专项脚本同一写法：账本事实 + 页面 DOM。
//   - 页面：「方式」下拉里灰度可选，选出后展开分批参数（每批占比、批间间隔、失败策略）；
//   - 账本：mode=gray 落成 release.batch.created（带分批计划 canary），
//     每条 release.batch.progress 带 batchIndex，放量比例由这些事实算出；
//   - 拒绝：没有分批参数的 gray 明确 400 + 原因，账本不增批次；
//   - 历史口径：早年那些「选了灰度但一次性全上」的记录（没有 canaryStatus）显示「早年灰度未分批」，
//     不冒充成已分批；有分批证据的显示「分批 · 已放量 N/M（P%）」与逐批结果；
//   - 回滚：分批批次同样只能整批回。
//
// 用法：BASE=http://127.0.0.1:18130 RUN_TAG=r1 SHOTS=/tmp/shots node acceptance_canary.cjs
//
// 依赖演示账本（项目 p1 的 qa / dun 已就绪），本机进程部署、不配远端目标。
// 演示账本里凑不出「两个都带可执行产物的已就绪单元」时，分批的每一批里只有一批真起进程
// （另一批是定义制品）——放量比例按可执行单元算，脚本会如实打印这一点，不把它写成两批都部署。
const assert = require('node:assert/strict');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_PATH || 'playwright');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || Date.now().toString(36)).slice(-12);
const shots = process.env.SHOTS;

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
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

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.rolebar').getByRole('button', { name: 'SA', exact: true }).click();
    await page.locator('.rolebar .rolebtn.on').getByText('SA', { exact: true }).waitFor();

    // 1. 页面：灰度可选，选出后展开分批参数。
    await page.goto('/?view=release&project=p1', { waitUntil: 'domcontentloaded' });
    await stage.getByRole('heading', { name: '发布编排', exact: true }).waitFor();
    const modeSelect = page.locator('[data-testid="orch-mode"]');
    await modeSelect.waitFor();
    const grayOption = modeSelect.locator('option[value="gray"]');
    check('1 方式下拉里灰度可选（本机进程部署）', (await grayOption.count()) === 1 && !(await grayOption.isDisabled()),
      await grayOption.textContent());
    await modeSelect.selectOption('gray');
    await page.locator('[data-testid="orch-canary"]').waitFor();
    check('1.1 选灰度后展开分批参数（每批占比 / 批间隔 / 失败策略）',
      (await page.locator('[data-testid="canary-percent-0"]').count()) === 1 &&
        (await page.locator('[data-testid="canary-interval"]').count()) === 1 &&
        (await page.locator('[data-testid="canary-onfailure"]').count()) === 1);
    // 参数校验在页面就能看见：把第二批也设成 50% 时按钮禁用并说明原因。
    await page.locator('[data-testid="canary-percent-1"]').fill('50');
    await page.locator('[data-testid="canary-error"]').waitFor();
    check('1.2 占比不递增时页面给出原因并禁用发布',
      /递增/.test(await page.locator('[data-testid="canary-error"]').textContent()) &&
        (await stage.getByRole('button', { name: /发布本批次/ }).isDisabled()));
    await page.locator('[data-testid="canary-percent-1"]').fill('100');
    await page.locator('[data-testid="canary-summary"]').waitFor();
    await shot('01-canary-params');

    // 2. 接口：没有分批参数的 gray 被拒且不落批次（不能收下但行为与全量一样）。
    const orch = await api('/api/projects/p1/orch');
    const before = ((orch.body || {}).batches || []).length;
    const noPlan = await post('/api/projects/p1/orch/release', { env: 'UAT', mode: 'gray', units: ['dun', 'qa'] });
    check('2 没有分批参数的 gray 被拒且点名分批', noPlan.code === 400 && /灰度分批/.test(noPlan.body.error || ''), noPlan.body);
    const after = await api('/api/projects/p1/orch');
    check('2.1 被拒绝的 gray 不在账本里留批次', ((after.body || {}).batches || []).length === before,
      { before, after: ((after.body || {}).batches || []).length });

    // 3. 可发布的单元：按就绪情况挑两批。演示账本里通常只有 dun 一个可执行 PBC。
    const ready = ((orch.body || {}).units || []).filter((u) => u.ready);
    if (ready.length < 2) {
      console.log('SKIP 演示账本里已就绪的单元不足两个，分批放量第 3–6 段未运行');
      console.log('SUMMARY ' + results.filter((r) => r.ok).length + '/' + results.length + ' passed, 1 skipped');
      if (results.some((r) => !r.ok)) process.exitCode = 1;
      return;
    }
    // 第一批放可执行的那个（真起进程、真过健康门禁），后面那批放剩下的（定义制品）。
    const binaries = ready.filter((u) => u.binary);
    const others = ready.filter((u) => !u.binary);
    const first = binaries[0] || ready[0];
    const rest = ready.filter((u) => u.id !== first.id);
    const batches = [{ units: [first.id] }, ...rest.map((u) => ({ units: [u.id] }))];
    console.log('PLAN ' + JSON.stringify({ ready: ready.map((u) => u.id + (u.binary ? ':bin' : ':def')), batches }));

    // 4. 真分批：按批起进程，账本要有分批计划与带 batchIndex 的进度事实。
    const rel = await post('/api/projects/p1/orch/release', {
      env: 'UAT', mode: 'gray', units: [first.id, ...rest.map((u) => u.id)],
      canary: { batches, intervalSeconds: 0, onFailure: 'stop' },
    });
    check('4.1 分批灰度发布返回 201', rel.code === 201, rel.body && (rel.body.error || rel.body.id));
    const batch = rel.body || {};
    const cst = batch.canaryStatus || {};
    const execTotal = binaries.length;
    check('4.2 放量比例由进度事实算出（可执行单元全上线）',
      cst.known === true && cst.total === execTotal && cst.deployed === execTotal &&
        cst.percent === 100, { execTotal, cst });
    check('4.3 逐批状态：第一批 deployed，其余按定义制品/未开始如实标',
      (cst.batches || []).length === batches.length && cst.batches[0].status === 'deployed' &&
        cst.batches.slice(1).every((b) => b.status === 'defined' || b.status === 'deployed'), cst.batches);
    const facts = await page.request.get('/api/facts?pbc=releases');
    const progress = (await facts.json()).facts.filter(
      (f) => f.type === 'release.batch.progress' && f.payload.id === batch.id,
    );
    check('4.4 进度事实带 batchIndex，且只给真起进程的那一批',
      progress.length === execTotal && progress.every((f) => f.payload.batchIndex === 0),
      progress.map((f) => ({ unit: f.payload.unit, batchIndex: f.payload.batchIndex })));
    if (binaries.length) {
      const deployed = ((batch.units || []).find((u) => u.id === first.id) || {}).url;
      check('4.5 第一批真起了进程（有地址）', !!deployed, deployed);
    }

    // 5. 页面历史批次：显示「分批 · 已放量 N/M（P%）」与逐批结果。
    await page.reload({ waitUntil: 'domcontentloaded' });
    const row = stage.locator('.row').filter({ hasText: batch.id }).first();
    await row.waitFor();
    const modeTag = await row.locator('[data-testid="batch-mode"]').textContent();
    const want = `分批 · 已放量 ${cst.deployed}/${cst.total}（${cst.percent}%）`;
    check('5 历史批次显示分批放量比例', modeTag.trim() === want, { got: modeTag, want });
    const lines = await row.locator('[data-testid="batch-canary-lines"]').textContent();
    check('5.1 逐批结果列出每一批与状态', /第 1 批/.test(lines) && /已放量/.test(lines), lines);
    await shot('02-history-canary');

    // 6. 早年灰度：没有分批证据的老记录在页面上照实说「早年灰度未分批」，不冒充已分批。
    //    这里只在浏览器侧替换编排读接口的响应（账本不动），与 acceptance_empty_orchestration 同一手法。
    const orchURL = new URL('/api/projects/p1/orch', base).href;
    const legacy = JSON.parse(JSON.stringify(orch.body));
    legacy.batches = [{
      id: 'REL-LEGACY-01', proj: 'p1', env: '生产', mode: 'gray', status: 'active',
      by: 'SA', at: '11-25 10:00', units: [{ id: 'dun', name: '催缴策略', tag: 'v2.0.0', binary: true, url: 'http://127.0.0.1:1', status: 'deployed' }],
    }];
    legacy.live = [false];
    await page.route(orchURL, (route) => route.fulfill({ json: legacy }));
    await page.goto('/?view=release&project=p1', { waitUntil: 'domcontentloaded' });
    const legacyRow = stage.locator('.row').filter({ hasText: 'REL-LEGACY-01' }).first();
    await legacyRow.waitFor();
    const legacyTag = await legacyRow.locator('[data-testid="batch-mode"]').textContent();
    check('6 早年灰度显示「早年灰度未分批」', legacyTag.trim() === '早年灰度未分批', legacyTag);
    check('6.1 早年灰度不显示逐批结果', (await legacyRow.locator('[data-testid="batch-canary-lines"]').count()) === 0);
    await shot('03-legacy-gray');
    await page.unrouteAll({ behavior: 'wait' });

    // 7. 整批回滚：分批批次同样只能整批回。
    const rb = await post('/api/projects/p1/orch/rollback', { id: batch.id, note: '灰度验收回滚' });
    check('7 分批批次可整批回滚', rb.code === 200 && rb.body.status === 'rolledback', rb.body);
    const rbView = await api('/api/projects/p1/orch');
    const bi = (rbView.body.batches || []).findIndex((b) => b.id === batch.id);
    check('7.1 回滚后批次状态是 rolledback、进程不再算在线',
      bi >= 0 && rbView.body.batches[bi].status === 'rolledback' && rbView.body.live[bi] === false,
      { status: bi >= 0 && rbView.body.batches[bi].status, live: bi >= 0 && rbView.body.live[bi] });

    assert.deepEqual(errors, []);
    console.log('SUMMARY ' + results.filter((r) => r.ok).length + '/' + results.length + ' passed');
    if (results.some((r) => !r.ok)) process.exitCode = 1;
  } finally {
    await browser.close();
  }
}

main().catch((error) => {
  console.error('FATAL', error);
  process.exitCode = 1;
});
