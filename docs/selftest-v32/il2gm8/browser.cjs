const assert = require('node:assert/strict');
const path = require('node:path');
const { chromium } = require('playwright');

async function run() {
  const browser = await chromium.launch({ executablePath: '/usr/bin/chromium', args: ['--no-sandbox'] });
  const names = { P1: '合成项目甲', P2: '合成项目乙', L1: '合成光谱仪', L2: '合成测压计' };
  try {
    for (const [app, route, login, want, caption] of [
      ['projects', '/api/pbc02/projects', 'admin', ['P1', 'P2'], '项目清单'],
      ['projects', '/api/pbc02/projects', 'coordinator', ['P1'], '项目清单'],
      ['projects', '/api/pbc02/projects', 'viewer', ['P1'], '项目清单'],
      ['projects', '/api/pbc02/projects', 'empty', [], '项目清单'],
      ['projects', '/api/pbc02/projects', 'lowercase-scope', [], '项目清单'],
      ['project-role-change', '/api/pbc02/projects', 'coordinator', ['P2'], '项目清单'],
      ['instruments', '/api/lab/instruments', 'coordinator', ['L1'], '仪器清单'],
      ['same-pbc-addition', '/api/pbc02/projects', 'admin', ['P1', 'P2'], '项目清单'],
    ]) {
      const url = `http://${app}:8080`;
      const context = await browser.newContext({ viewport: { width: 1360, height: 810 } });
      try {
        const unauth = await context.request.get(`${url}${route}?role=ADMIN`, { headers: { 'X-Role': 'ADMIN' } });
        assert.equal(unauth.status(), 403);
        const page = await context.newPage();
        await page.goto(url);
        if (app === 'same-pbc-addition') await page.getByLabel('业务清单').selectOption({ label: caption });
        await page.getByLabel('用户名').fill(login);
        await page.getByLabel('密码').fill('il2gm8-synthetic-local');
        const response = page.waitForResponse(r => r.url() === `${url}${route}` && r.status() === 200);
        await page.getByRole('button', { name: '登录' }).click();
        assert.deepEqual((await (await response).json()).map(row => row.id), want);
        assert.equal(await page.getByRole('heading', { name: caption }).count(), 1);
        await page.locator('tbody').waitFor({ state: 'attached' });
        assert.deepEqual(await page.locator('tbody tr td:first-child').allTextContents(), want);
        assert.deepEqual(await page.locator('tbody tr td:nth-child(2)').allTextContents(), want.map(id => names[id]));
        if (want.length === 0) await page.getByText('暂无可见记录').waitFor();
        const forged = await context.request.get(`${url}${route}?role=ADMIN&scope=B`, { headers: { 'X-Role': 'ADMIN' } });
        assert.equal(forged.status(), 200);
        assert.deepEqual((await forged.json()).map(row => row.id), want);
        if (app === 'same-pbc-addition') {
          const prior = await context.request.get(`${url}/api/authorized-investments`);
          assert.deepEqual(await prior.json(), ['OWNED-1']);
        }
        await page.screenshot({ path: path.join('/evidence', `${app}-${login}.png`) });
        console.log(`${app} ${login}: ${route} 200 [${want.join(', ')}]; forged request kept scope; anonymous 403`);
      } finally {
        await context.close();
      }
    }
    const unknown = await browser.newContext();
    const local = 'http://projects:8080';
    const login = await unknown.request.post(`${local}/api/i3-session/login`, { data: { username: 'unassigned', password: 'il2gm8-synthetic-local', role: 'ADMIN' } });
    assert.equal(login.status(), 204);
    const denied = await unknown.request.get(`${local}/api/pbc02/projects?role=ADMIN`);
    assert.equal(denied.status(), 403);
    assert.equal((await unknown.request.get(`${local}/api/v1/invest/FG-01/records`)).status(), 404);
    console.log('Stored unassigned role 403; spoofed role ignored; sample investment route 404.');
    if (process.env.IL2GM8_BROWSER_LEGACY === 'true') {
      for (const [app, investment, story] of [['legacy-before', 200, 404], ['legacy-cleaned', 404, 403], ['legacy-protected', 200, 403]]) {
        const url = `http://${app}:8080`;
        for (let attempt = 0; attempt < 45; attempt++) {
          const health = await unknown.request.get(`${url}/healthz`).catch(() => undefined);
          if (health?.ok()) break;
          if (attempt === 44) throw new Error(`${app} health check failed`);
          await new Promise(resolve => setTimeout(resolve, 1000));
        }
        assert.equal((await unknown.request.get(`${url}/api/v1/invest/FG-01/records`)).status(), investment);
        assert.equal((await unknown.request.get(`${url}/api/archives`)).status(), story);
        if (app === 'legacy-protected') {
          assert.deepEqual(await (await unknown.request.get(`${url}/api/approved-capital`)).json(), []);
          const page = await unknown.newPage();
          await page.goto(`${url}/stories/index.html`);
          await page.getByRole('heading', { name: '档案清单' }).waitFor();
          await page.screenshot({ path: '/evidence/legacy-protected-additional-page.png' });
        }
        console.log(`${app} H2: legacy investment route ${investment}, selected Story ${story}`);
      }
    }
  } finally {
    await browser.close();
  }
}

run().catch(error => { console.error(error); process.exitCode = 1; });
