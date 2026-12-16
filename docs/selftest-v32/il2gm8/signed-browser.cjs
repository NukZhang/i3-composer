const assert = require('node:assert/strict');
const { chromium } = require('playwright');

async function run() {
  const browser = await chromium.launch({ executablePath: '/usr/bin/chromium', args: ['--no-sandbox'] });
  const origin = 'http://signed-story:8080';
  const route = '/api/pbc02/projects';
  const original = process.env.IL2GM8_TARGET === 'original';
  const empty = process.env.IL2GM8_EMPTY_TABLE === 'true';
  const ids = empty ? [] : Array.from({length:original?6:2},(_,i)=>'P'+(i+1));
  try {
    const health = await browser.newContext();
    for (let attempt = 0; attempt < 30; attempt++) {
      const response = await health.request.get(`${origin}/healthz`, { timeout: 1000 }).catch(() => null);
      if (response?.ok()) break;
      if (attempt === 29) throw new Error('隔离应用未在期限内启动');
      await new Promise(resolve => setTimeout(resolve, 1000));
    }
    assert.equal((await health.request.get(origin+route)).status(),401);
    await health.close();
    for (const role of empty ? ['R-03'] : ['R-01', 'R-02', 'R-03']) {
      const context = await browser.newContext();
      try {
        const page = await context.newPage();
        await page.goto(origin);
        await page.getByLabel('用户名').fill(`qa-${role}`);
        await page.getByLabel('密码').fill(process.env.IL2GM8_SIGNED_PASSWORD);
        const identity = page.waitForResponse(r => r.url() === `${origin}/api/auth/me`);
        const list = page.waitForResponse(r => r.url() === `${origin}${route}`);
        await page.getByRole('button', { name: '登录' }).click();
        const who = await identity;
        assert.equal(who.status(), 200);
        assert.deepEqual(await who.json(), { username: `qa-${role}`, role });
        const result = await list;
        await page.getByText(`qa-${role} · ${role}`, { exact: true }).waitFor();
        if (role === 'R-01') {
          assert.equal(result.status(), 403);
          await page.getByRole('alert').getByText('当前会话无权查看此清单').waitFor();
          assert.equal(await page.locator('table').count(), 0);
        } else {
          assert.equal(result.status(), 200);
          const rows = await result.json();
          assert.deepEqual(rows.map(r => original ? r.application_id : r.id), ids);
          await page.locator('table').waitFor();
          assert.equal(await page.getByRole('columnheader').count(), 6);
          assert.deepEqual(await page.locator('tbody tr td:first-child').allTextContents(), ids);
          if (original) {
            assert.equal(await page.locator('table').count(),1);
            assert.deepEqual(await page.locator('th').allTextContents(),['编号','项目名称','立项部门','项目负责人','项目状态','提交时间']);
            for (const [i,id] of ids.entries()) {
              const n=i+1;
              const values=[id,'合成项目'+n,'部门'+n,'负责人'+n,'待评审','2026-12-01 09:00:0'+n];
              assert.deepEqual(['application_id','project_name','department','owner','status','submitted_at'].map(k=>rows[i][k]),values);
              assert.deepEqual(await page.locator('tbody tr').nth(i).locator('td').allTextContents(),values);
            }
          }
          if (empty) await page.getByText('暂无可见记录').waitFor();
        }
        if (original) await page.screenshot({path:'/shots/original-'+role+(empty?'-empty':'')+'.png'});
        if (original && role === 'R-02' && !empty) {
          const reload = page.waitForResponse(r => r.url() === origin + route);
          await page.getByRole('button', { name: '刷新' }).click();
          assert.equal((await reload).status(), 200);
          await page.locator('tbody tr').last().waitFor();
          await page.getByRole('button', { name: '退出' }).click();
          await page.getByLabel('用户名').fill('qa-R-01');
          await page.getByLabel('密码').fill(process.env.IL2GM8_SIGNED_PASSWORD);
          const denied = page.waitForResponse(r => r.url() === origin + route);
          await page.getByRole('button', { name: '登录' }).click();
          assert.equal((await denied).status(), 403);
          await page.getByRole('alert').getByText('当前会话无权查看此清单').waitFor();
          assert.equal(await page.locator('table').count(), 0);
          assert.equal(await page.getByText('合成项目1').count(), 0);
          console.log('Chromium R-02 refresh 200, logout, R-01 403, no previous rows');
        }
        console.log(`Chromium ${role}: me=200 list=${result.status()} emptyTable=${empty}`);
      } finally {
        await context.close();
      }
    }
  } finally {
    await browser.close();
  }
}

run().catch(error => { console.error(error.message); process.exitCode = 1; });
