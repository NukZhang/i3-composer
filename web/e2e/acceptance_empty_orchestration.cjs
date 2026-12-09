const assert = require('node:assert/strict');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || Date.now().toString(36)).slice(-12);
const shots = process.env.SHOTS;

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  await requirePubsub(base);
  if (shots) mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 980 } });
    page.setDefaultTimeout(10000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const errors = [];
    page.on('pageerror', error => errors.push(error.message));
    const stage = page.locator('main.stage');
    const loading = stage.getByText('正在读取编排…', { exact: true });
    const failure = page.locator('#toast .err').filter({ hasText: '拉取编排失败' });
    const shot = async name => {
      if (shots) await page.screenshot({ path: join(shots, name + '.png'), animations: 'disabled' });
    };

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    const pa = page.locator('.rolebar').getByRole('button', { name: 'PA', exact: true });
    await pa.click();
    await page.locator('.rolebar .rolebtn.on').getByText('PA', { exact: true }).waitFor();
    await page.locator('.sb-add').click();
    const modal = page.locator('#modal');
    const projectName = '空编排验收-' + run;
    await modal.getByLabel('项目名称', { exact: true }).fill(projectName);
    const [created] = await Promise.all([
      page.waitForResponse(response => new URL(response.url()).pathname === '/api/projects' && response.request().method() === 'POST'),
      modal.getByRole('button', { name: '创建项目', exact: true }).click(),
    ]);
    assert.equal(created.status(), 201);
    const { id } = await created.json();
    await stage.getByRole('heading', { name: '项目 · ' + projectName, exact: true }).waitFor();
    const facts = await page.request.get('/api/facts?pbc=projects');
    assert.equal(facts.status(), 200);
    const project = (await facts.json()).facts.find(fact => fact.type === 'project.created' && fact.payload.id === id);
    assert.equal(project?.actor, 'PA');
    console.log('FACT', JSON.stringify({ project: id, seq: project.seq, type: project.type, actor: project.actor }));

    const path = '/api/projects/' + id + '/orch';
    const row = page.locator(`.sidebar [data-proj="${id}"]`);
    const openOrch = async () => {
      const [response] = await Promise.all([
        page.waitForResponse(new URL(path, base).href),
        row.getByTitle(/^发布编排 · /).click(),
      ]);
      assert.equal(response.status(), 200);
      return response.json();
    };
    const expectEmpty = async name => {
      await Promise.race([
        stage.getByText('这个项目还没有交付单元。', { exact: true }).waitFor(),
        failure.first().waitFor(),
      ]);
      await shot(name);
      assert.equal(await failure.count(), 0, (await failure.allTextContents()).join(' | '));
      assert.equal(await loading.isVisible(), false);
      assert.equal(await stage.getByText('还没有发布过批次。', { exact: true }).isVisible(), true);
      assert.equal(await stage.getByRole('button', { name: '发布本批次（0 个单元）' }).isDisabled(), true);
      assert.deepEqual(errors, []);
    };

    const empty = await openOrch();
    console.log('API', JSON.stringify(empty));
    await expectEmpty('01-empty');
    assert.deepEqual(empty, { proj: id, units: [], batches: [], live: [], envs: ['SIT', 'UAT', '预发', '生产'] });
    console.log('PASS PA 从项目行进入发布编排，三个集合为空数组，页面显示空态');

    // 仅在浏览器里替换同一接口的集合，模拟旧服务返回的 null。
    await row.click();
    const legacyPayload = { ...empty, units: null, batches: null, live: null };
    const orchURL = new URL(path, base).href;
    await page.route(orchURL, route => route.fulfill({ json: legacyPayload }));
    assert.deepEqual(await openOrch(), legacyPayload);
    await expectEmpty('02-legacy-null');
    await page.unrouteAll({ behavior: 'wait' });
    console.log('PASS 旧接口返回 null，仍显示空态且无异常');

    await row.click();
    const unitID = 'orch-' + run;
    const unitName = '编排验收单元';
    const unit = await page.request.post('/api/units', { data: { id: unitID, name: unitName, kind: 'pbc', proj: id } });
    assert.equal(unit.status(), 201);
    await row.getByTitle('发布编排 · 1 待交付').waitFor();
    const nonempty = await openOrch();
    assert.deepEqual(nonempty.units.map(u => [u.id, u.ready]), [[unitID, false]]);
    assert.deepEqual([nonempty.batches, nonempty.live], [[], []]);
    const card = stage.locator('.orch-card').filter({ hasText: unitName });
    await card.getByText('☑', { exact: true }).waitFor();
    assert.equal(await stage.getByRole('button', { name: '发布本批次（1 个单元）' }).isDisabled(), true);
    await card.click();
    await card.getByText('未勾选', { exact: true }).waitFor();
    assert.deepEqual(errors, []);
    assert.equal(await failure.count(), 0);
    await shot('03-nonempty');
    console.log('PASS 非空项目显示未就绪单元，默认勾选，允许取消勾选');
    console.log('SUMMARY 3/3 passed');
  } finally {
    await browser.close();
  }
}

main().catch(error => {
  console.error('FATAL', error);
  process.exitCode = 1;
});
