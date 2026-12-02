const assert = require('node:assert/strict');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || '138').slice(0, 16);
const shots = process.env.SHOTS;
const projectsPath = '/api/projects';

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  await requirePubsub(base);
  if (shots) mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  let releaseStaleList;
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1400, height: 960 } });
    page.setDefaultTimeout(30000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const facts = async () => {
      const response = await page.request.get('/api/facts?pbc=projects');
      assert.equal(response.status(), 200);
      return (await response.json()).facts;
    };
    const before = await facts();
    const denied = await page.request.post(projectsPath, {
      data: { name: '未登录不应创建', role: 'PA' },
      headers: { 'Idempotency-Key': run + '-denied' },
    });
    assert.equal(denied.status(), 403);
    assert.deepEqual(await facts(), before);
    console.log('PASS 未签发 PA 会话时拒绝创建且没有事实');

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.rolebar').getByRole('button', { name: 'PA', exact: true }).click();
    await page.locator('.rolebar .rolebtn.on').filter({ hasText: /^PA$/ }).waitFor();
    await page.locator('.sb-add').click();
    const modal = page.locator('#modal');
    const name = modal.getByLabel('项目名称', { exact: true });
    const submit = modal.getByRole('button', { name: '创建项目', exact: true });
    const alert = modal.getByRole('alert');
    const requests = [];
    let captureStaleList;
    // 前端读项目列表会带 ?archived=1（#231），匹配要覆盖查询串。
    await page.route('**/api/projects*', async route => {
      const request = route.request();
      if (request.method() === 'GET') {
        if (!captureStaleList) return route.continue();
        const captured = captureStaleList;
        captureStaleList = null;
        const response = await route.fetch();
        const paused = new Promise(done => { releaseStaleList = done; });
        captured(await response.json());
        await paused;
        return route.fulfill({ response, headers: { ...response.headers(), 'x-i3-acceptance': 'stale-list' } });
      }
      if (request.method() !== 'POST') return route.continue();
      const response = await route.fetch();
      if (response.status() !== 201) return route.fulfill({ response });
      const result = await response.json();
      requests.push({
        key: request.headers()['idempotency-key'],
        payload: request.postDataJSON(),
        status: response.status(),
        result,
      });
      // 服务端已经落账，模拟浏览器没收到第一个响应。
      if (requests.length === 1) await route.abort('failed');
      else await route.fulfill({ response });
    });

    for (const [value, message] of [
      ['', '请输入项目名称'],
      [' 　', '请输入项目名称'],
      ['界'.repeat(41), '项目名称不能超过 40 字'],
    ]) {
      await name.fill(value);
      await submit.click();
      await alert.waitFor();
      assert.equal(await alert.innerText(), message);
      assert.equal(await name.getAttribute('aria-invalid'), 'true');
      assert.equal(await name.getAttribute('aria-describedby'), await alert.getAttribute('id'));
    }
    if (shots) await page.screenshot({ path: join(shots, '01-name-validation.png'), animations: 'disabled' });
    assert.equal(requests.length, 0);
    assert.deepEqual(await facts(), before);
    console.log('PASS 空值、纯空格、41 个字均在字段旁显示原因且没有落账');

    const projectName = '创建验收-' + run;
    const isPost = r => r.url() === new URL(projectsPath, base).href && r.method() === 'POST';
    // U+0085 由服务端判为空白，用来验证返回的字段错误也能就地显示。
    const rejected = page.waitForResponse(r => isPost(r.request()));
    await name.fill('\u0085');
    await submit.click();
    const invalid = await rejected;
    assert.equal(invalid.status(), 400);
    assert.equal((await invalid.json()).field, 'name');
    await alert.waitFor();
    assert.equal(await alert.innerText(), '请输入项目名称');
    assert.deepEqual(await facts(), before);
    console.log('PASS 服务端返回的名称错误也显示在字段旁且没有落账');

    const stale = new Promise(done => { captureStaleList = done; });
    // 从已打开的表单触发一次后台同步，保留创建前读到的项目列表。
    await page.locator('.rolebar').getByRole('button', { name: 'PA', exact: true }).evaluate(button => button.click());
    assert.ok(!(await stale).projects.some(p => p.name === projectName));
    await name.fill(projectName);
    assert.equal(await alert.count(), 0);
    const first = page.waitForEvent('requestfailed', isPost);
    await submit.click();
    await first;
    assert.equal(requests[0].status, 201);
    assert.ok(requests[0].key);
    assert.equal(await modal.isVisible(), true);
    const accepted = page.waitForResponse(r => isPost(r.request()));
    await submit.click();
    assert.equal((await accepted).status(), 201);

    const overview = page.getByRole('heading', { name: '项目 · ' + projectName, exact: true });
    await overview.waitFor();
    // 先确认 UI 已消费创建成功结果，再让旧列表返回并完成渲染。
    const staleResponse = page.waitForResponse(r => r.headers()['x-i3-acceptance'] === 'stale-list');
    releaseStaleList();
    await (await staleResponse).finished();
    await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))));
    assert.equal(await overview.isVisible(), true);
    assert.equal(requests.length, 2);
    assert.deepEqual(requests[1], requests[0]);
    assert.equal(await modal.isVisible(), false);
    const { id } = requests[1].result;
    assert.ok(id);
    if (shots) await page.screenshot({ path: join(shots, '02-project-overview.png'), animations: 'disabled' });
    console.log('PASS 首次响应丢失后复用原键和编号，旧项目列表返回后仍进入新项目概览');

    const projected = await page.request.get(projectsPath);
    assert.equal(projected.status(), 200);
    const entries = (await projected.json()).projects.filter(p => p.name === projectName);
    assert.deepEqual(entries.map(p => [p.id, p.owner]), [[id, 'PA']]);
    const newest = await facts();
    const advanced = newest.filter(f => f.seq > (before[0]?.seq || 0));
    assert.equal(advanced.length, 1);
    assert.deepEqual([advanced[0].type, advanced[0].actor], ['project.created', 'PA']);
    console.log('PASS 相同请求只落一条项目创建事实，服务端记录创建者', JSON.stringify({
      project: id, actor: advanced[0].actor, seq: advanced[0].seq,
    }));
    console.log('SUMMARY project create 5/5');
  } finally {
    releaseStaleList?.();
    await browser.close();
  }
}

main().catch(error => {
  console.error('FATAL', error);
  process.exitCode = 1;
});
