// IL14FB：用独立实例的会话角色与项目事实核对仓库卡片的重新读取权限。
// BASE=http://127.0.0.1:19560 SHOTS=/tmp/il14fb CHROMIUM_PATH=/path/to/chromium node web/e2e/acceptance_repo_baseline_permission.cjs
const assert = require('node:assert/strict');
const { once } = require('node:events');
const { mkdirSync } = require('node:fs');
const http = require('node:http');
const { join } = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const BASE = process.env.BASE;
const SHOTS = process.env.SHOTS;
const COMMIT = 'bff005abc123';
const REPO = '/api/v4/projects/group%2Fpermission';

async function run() {
  assert.ok(BASE && SHOTS, '请指定独立验收实例 BASE 和截图目录 SHOTS');
  await requirePubsub(BASE);
  mkdirSync(SHOTS, { recursive: true });

  // 初读失败时项目绑定已经落账，正好核对两种角色的空状态。
  let available = false;
  const gitlab = http.createServer((req, res) => {
    const route = req.url.split('?')[0];
    res.setHeader('Content-Type', 'application/json');
    if (route === REPO + '/repository/commits') {
      res.statusCode = available ? 200 : 503;
      res.end(JSON.stringify(available ? [{ id: COMMIT }] : { message: '临时仓库暂不可用' }));
    } else if (route === REPO + '/repository/tree') {
      res.end(JSON.stringify([{ path: 'README.md', type: 'blob' }]));
    } else {
      res.statusCode = 404;
      res.end('{}');
    }
  });
  gitlab.listen(0, '127.0.0.1');
  await once(gitlab, 'listening');
  let browser;
  try {
    browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
    page.setDefaultTimeout(10000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const post = (path, data) => page.request.post(BASE + path, { data });
    const role = async (name) => {
      const response = await post('/api/role', { role: name });
      assert.equal(response.status(), 200);
      return response.json();
    };

    await role('SA');
    const credential = await post('/api/integrations/git-credentials', {
      provider: 'gitlab', baseUrl: 'http://127.0.0.1:' + gitlab.address().port, token: 'glpat-local-il14fb',
    });
    assert.equal(credential.status(), 201, await credential.text());
    const { id: credentialId } = await credential.json();
    assert.ok((await role('PA')).acts.includes('pbc'));
    const created = await post('/api/projects', {
      name: '仓库权限验收 ' + Date.now(),
      repo: { provider: 'gitlab', repo: 'group/permission', branch: 'main', credentialId },
    });
    assert.equal(created.status(), 201, await created.text());
    const project = await created.json();
    assert.match(project.repoBaselineError, /503/);
    available = true;

    const path = '/api/projects/' + project.id + '/repo/baseline';
    const facts = async () => {
      const response = await page.request.get(BASE + '/api/facts?pbc=projects');
      assert.equal(response.status(), 200);
      return (await response.json()).facts.filter((fact) => fact.type === 'project.repo.baseline' && fact.payload.id === project.id);
    };

    assert.ok(!(await role('BA')).acts.includes('pbc'));
    const before = await facts();
    assert.equal((await page.request.get(BASE + path)).status(), 403);
    const rejected = await post(path, {});
    assert.equal(rejected.status(), 403, await rejected.text());
    assert.deepEqual(await facts(), before);
    console.log('PASS BA 直发 GET / POST 均返回 403，项目基线事实数 ' + before.length + ' → ' + before.length);

    const browserRequests = [];
    page.on('request', (request) => {
      if (new URL(request.url()).pathname === path) browserRequests.push(request.method());
    });
    await page.goto(BASE + '/');
    await page.locator(`.sidebar [data-proj="${project.id}"]`).click();
    const panel = page.getByTestId('repo-flow-panel');
    const refresh = panel.getByTestId('repo-refresh-btn');
    await panel.getByTestId('repo-identity').getByText('group/permission').waitFor();
    await page.screenshot({ path: join(SHOTS, 'ba.png') });
    assert.equal(await refresh.count(), 0, 'BA 看到「重新读取」按钮');
    await panel.getByText('当前角色没有现状读取权限。').waitFor();
    assert.deepEqual(browserRequests, []);
    console.log('PASS BA 能查看仓库绑定，页面没有重新读取按钮，也没有请求现状接口');

    await page.getByRole('button', { name: 'PA', exact: true }).click();
    await panel.getByText('暂无现状结论。点击「重新读取」获取。').waitFor();
    assert.ok(await refresh.isEnabled());
    const [refreshed] = await Promise.all([
      page.waitForResponse((response) => new URL(response.url()).pathname === path && response.request().method() === 'POST'),
      refresh.click(),
    ]);
    assert.equal(refreshed.status(), 200, await refreshed.text());
    assert.equal((await refreshed.json()).baseline.commit, COMMIT);
    await panel.getByTestId('repo-baseline').getByText(COMMIT, { exact: true }).waitFor();
    const after = await facts();
    assert.equal(after.length, before.length + 1);
    assert.equal(after.at(-1).actor, 'PA');
    assert.equal(after.at(-1).payload.commit, COMMIT);
    await panel.locator('[data-testid="repo-refresh-btn"]:enabled').waitFor();
    await page.screenshot({ path: join(SHOTS, 'pa.png') });
    console.log('PASS PA 点击重新读取返回 200，追加项目基线事实 ' + JSON.stringify(after.at(-1)));

    await page.getByRole('button', { name: 'BA', exact: true }).click();
    await panel.getByText('当前角色没有现状读取权限。').waitFor();
    assert.equal(await refresh.count(), 0);
    assert.equal(browserRequests.filter((method) => method === 'POST').length, 1);
    console.log('PASS 从 PA 切回 BA 后，重新读取入口收起');
  } finally {
    await browser?.close();
    gitlab.close();
  }
}

run().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
