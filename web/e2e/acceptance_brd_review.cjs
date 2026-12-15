// BRD 评审 Agent 的界面验收（Gitee #IL2RJ8）：
// 发起评审 → 结构化意见按三档分级展示 → 版本出新版后显示「需重评」→
// 有阻断项时确认必须写理由、理由进账本；同时核对页面写明「未接知识库，未做跨系统比对」。
//
// 模型用本机合成桩（I3_AGENT_BASE_URL 指向的 /chat/completions），不接真实模型；
// 评审结论由桩按「有阻断项」回，三条意见各占一个类别，便于核对分组。
const assert = require('node:assert/strict');
const { mkdir } = require('node:fs/promises');
const { join } = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || String(Date.now())).slice(0, 16);
const shots = process.env.SHOTS;

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  await requirePubsub(base);
  if (shots) await mkdir(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 1000 } });
    page.setDefaultTimeout(10000);
    const pageErrors = [];
    page.on('pageerror', error => pageErrors.push(error.message));
    async function json(path, status, data) {
      const response = data === undefined ? await page.request.get(path) : await page.request.post(path, { data });
      assert.equal(response.status(), status, path + ' ' + await response.text());
      return response.json();
    }
    const shot = name => shots && page.screenshot({ path: join(shots, name + '.png'), fullPage: true });
    const role = async (r) => json('/api/role', 200, { role: r });

    await role('PA');
    const name = 'BRD评审验收-' + run;
    const { id: project } = await json('/api/projects', 201, { name });
    const current = '/api/brd?proj=' + project;
    const root = '/api/projects/' + project + '/brd/versions/';
    const reviewPath = version => root + version + '/review';
    const facts = async () => (await json('/api/facts?pbc=units', 200)).facts
      .filter(fact => fact.payload && fact.payload.proj === project && fact.type.startsWith('brd.'));

    await role('BA');
    await json('/api/brd?proj=' + project, 201, {
      text: '# 仓库领料 · 需求说明书\n\n## 1. 背景\n仓管每天手工填领料单。\n\n## 2. 目标\n提升效率。\n\n## 3. 范围\n- 领料单新建\n- 出库单打印\n\n## 4. 关键规则\n单人复核。\n',
      note: '评审验收夹具',
    });

    // 1) 打开 BRD 页：还没有评审时页面直说「这一版还没有评审」。
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.sidebar .trow.sub').filter({ hasText: name }).click();
    await page.getByRole('button', { name: '打开 BRD', exact: true }).click();
    await page.getByRole('button', { name: '发起评审', exact: true }).and(page.locator('button:enabled')).waitFor();
    await page.locator('[data-brd-review-empty]').waitFor();
    assert.match(await page.locator('[data-brd-review-headline]').textContent(), /这一版还没有评审/);
    // 知识库没接：页面必须写明只做了文档内检查与仓库内文档比对。
    const scope = await page.locator('[data-brd-review-scope]').textContent();
    assert.match(scope, /未接知识库/);
    assert.match(scope, /未做跨系统比对/);
    assert.match(scope, /文档内完备性检查 \+ 仓库内已有 AD\/Backlog 口径比对/);
    await shot('01-unreviewed');

    // 2) 发起评审：受理后页面轮询到结论，按三档徽标 + 三类分组展示。
    const started = page.waitForResponse(r => new URL(r.url()).pathname === reviewPath('v0.1') && r.request().method() === 'POST');
    await page.getByRole('button', { name: '发起评审', exact: true }).click();
    assert.equal((await started).status(), 202);
    await page.locator('[data-brd-review-headline]').filter({ hasText: '已评审 v0.1：有阻断项（3 条意见）' }).waitFor({ timeout: 30000 });
    const groups = page.locator('.brd-review-group');
    assert.equal(await groups.count(), 3);
    await page.getByText('完备性缺项（1）', { exact: true }).waitFor();
    await page.getByText('与现有系统的事实冲突（1）', { exact: true }).waitFor();
    await page.getByText('术语与口径不一致（1）', { exact: true }).waitFor();
    await page.getByText('## 2. 目标', { exact: true }).waitFor();
    await page.getByText(/依据：只写「提升效率」/).waitFor();
    await shot('02-reviewed-block');

    // 落账核对：一条 brd.reviewed，带版本、三档结论、条目、模型与知识库未接标注。
    const allFacts = await facts();
    const reviewed = allFacts.find(f => f.type === 'brd.reviewed');
    assert.ok(reviewed, '账本里应有 brd.reviewed');
    assert.equal(reviewed.payload.v, 'v0.1');
    assert.equal(reviewed.payload.verdict, 'block');
    // /api/facts 的摘要只留标量（对象数组会被省略），条目明细从评审读取接口核对。
    assert.equal(reviewed.payload.knowledgeBase, false);
    assert.match(reviewed.payload.knowledgeNote, /未做跨系统比对/);
    assert.equal(reviewed.payload.scope, 'document+repo');
    assert.equal(reviewed.payload.model, 'mock-brd-review');
    // 条目明细以读取接口为准：模型回的三条意见一条不能少，按三类各一条。
    const readBack = await json(reviewPath('v0.1'), 200);
    assert.equal(readBack.review.items.length, 3);
    assert.deepEqual(readBack.review.items.map(it => it.category),
      ['completeness', 'conflict', 'terminology']);
    assert.equal(readBack.review.knowledgeBase, false);
    assert.equal(readBack.stale, false);

    // 3) 有阻断项：确认必须写理由。空着点确认 → 页面拦下，账本里没有确认事实。
    const confirm = page.getByRole('button', { name: '提交确认', exact: true });
    await page.locator('[data-brd-confirm-reason]').waitFor();
    assert.equal(await confirm.isEnabled(), true, '理由缺失由请求前的校验拦，不靠禁用按钮');
    const beforeConfirm = (await facts()).filter(f => f.type === 'brd.confirmed').length;
    await confirm.click();
    await page.locator('[data-brd-confirm-reason] [role="alert"]').filter({ hasText: '这一版评审结论为有阻断项，请填写确认理由' }).waitFor();
    assert.equal((await facts()).filter(f => f.type === 'brd.confirmed').length, beforeConfirm);
    await shot('03-confirm-needs-reason');

    // 带理由确认：对话框提示会记录在案，成功后理由随确认事实落账。
    await page.locator('#brd-confirm-reason').fill('阻断项已与业务方口头确认，先按现口径发布，下一版补双人复核');
    const dialogPromise = page.waitForEvent('dialog');
    const click = confirm.click();
    const dialog = await dialogPromise;
    assert.match(dialog.message(), /有阻断项/);
    assert.match(dialog.message(), /理由会随确认记录在案/);
    const confirmed = page.waitForResponse(r => new URL(r.url()).pathname === root + 'v0.1/confirm' && r.request().method() === 'POST');
    await dialog.accept();
    await click;
    assert.equal((await confirmed).status(), 200);
    await page.getByText('已确认 v0.1 · 后续流程使用此版本', { exact: true }).waitFor();
    const confirmedFact = (await facts()).find(f => f.type === 'brd.confirmed');
    assert.equal(confirmedFact.payload.reason, '阻断项已与业务方口头确认，先按现口径发布，下一版补双人复核');
    await page.getByText(/确认理由：阻断项已与业务方口头确认/).waitFor();
    await shot('04-confirmed-with-reason');

    // 4) 出新版本：旧评审按「需重评」显示（读时判定），旧事实一个字不改。
    const reviewBefore = JSON.stringify((await json(reviewPath('v0.1'), 200)).review);
    await json('/api/brd?proj=' + project, 201, { text: '# 仓库领料 · 第二版\n\n## 2. 目标\n领料平均耗时从 8 分钟降到 2 分钟。\n', note: '新版覆盖旧评审' });
    await page.getByText('需重评', { exact: true }).first().waitFor();
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.locator('[data-brd-review-headline]').filter({ hasText: /需重评：上次评审的是 v0\.1，当前最新版本是 v0\.2/ }).waitFor();
    await page.locator('[data-brd-review-stale]').waitFor();
    const afterNew = await json(reviewPath('v0.1'), 200);
    assert.equal(afterNew.stale, true);
    assert.equal(JSON.stringify(afterNew.review), reviewBefore, '新版本不得改写旧评审事实');
    // 旧评审在新版页面上仍可读，但不再被当成这一版的结论；确认理由块收起。
    assert.equal(await page.locator('[data-brd-confirm-reason]').count(), 0);
    await shot('05-stale-after-new-version');

    // 5) 对新版重评：失效解除，页面显示新版结论。
    const reStarted = page.waitForResponse(r => new URL(r.url()).pathname === reviewPath('v0.2') && r.request().method() === 'POST');
    await page.getByRole('button', { name: /对当前草稿发起评审|重新评审/, exact: false }).first().click();
    assert.equal((await reStarted).status(), 202);
    await page.locator('[data-brd-review-headline]').filter({ hasText: '已评审 v0.2：有阻断项（3 条意见）' }).waitFor({ timeout: 30000 });
    assert.equal(await page.locator('[data-brd-review-stale]').count(), 0);
    const versions = (await json(current, 200)).versions;
    assert.equal(versions.find(v => v.v === 'v0.1').confirmReason, '阻断项已与业务方口头确认，先按现口径发布，下一版补双人复核');
    await shot('06-rereviewed');

    assert.deepEqual(pageErrors, []);
    console.log('SUMMARY 6/6 passed');
  } finally {
    await browser.close();
  }
}

main().catch(error => {
  console.error(error);
  process.exit(1);
});