// 版本视图与交付指标版本维度的界面验收（Gitee #IL2RJH）。
//
// 外部仓库是一个本地 GitLab 桩（本文件里起在 127.0.0.1，可切 403）：
// 它回答里程碑列表与 issue 列表，issue 带 milestone 标题。真 Gitee 的里程碑
// 由人工建（见 PR 说明），这里不假装在同一轮里跑真平台——验收的是页面与接口
// 对「有 milestone / 无 milestone / 标题不规范 / 同步失败」这几种证据的处理。
//
// 与其它专项脚本同一写法：BASE 指向独立验收实例，RUN_TAG 区分本轮数据。
const assert = require('node:assert/strict');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { createServer } = require('node:http');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || Date.now().toString(36)).slice(-8);
const shots = process.env.SHOTS;
const STUB_PORT = Number(process.env.STUB_PORT || 18112);
const TOKEN = 'stub-token-do-not-leak';

const repo = 'group/demo-' + run;
const milestones = [
  { title: '1.0', description: '快速开发与部署企业应用', state: 'active', due_date: '2027-03-31', web_url: 'http://stub/m/1' },
  { title: '2.0', description: '企业集成与员工应用沙箱', state: 'active', due_date: '2027-06-30', web_url: 'http://stub/m/2' },
  { title: '3.0', description: 'ITSM 与 PLANNER', state: 'active', due_date: '2027-12-31', web_url: 'http://stub/m/3' },
  { title: '1.0-beta', description: '预演', state: 'active', due_date: '', web_url: 'http://stub/m/4' },
];
const issues = [
  { iid: 101, title: '已完成的需求', state: 'closed', updated_at: 'r1', web_url: 'http://stub/issues/101', labels: [], milestone: { title: '1.0' } },
  { iid: 102, title: '进行中的需求', state: 'opened', updated_at: 'r2', web_url: 'http://stub/issues/102', labels: [], assignees: [{ username: 'ba' }], milestone: { title: '1.0' } },
  { iid: 103, title: '未开工的需求', state: 'opened', updated_at: 'r3', web_url: 'http://stub/issues/103', labels: [], milestone: { title: '1.0' } },
  { iid: 104, title: '被阻断的需求', state: 'opened', updated_at: 'r4', web_url: 'http://stub/issues/104', labels: ['P0-阻断'], milestone: { title: '2.0' } },
  { iid: 105, title: '没打里程碑的需求', state: 'opened', updated_at: 'r5', web_url: 'http://stub/issues/105', labels: [] },
  { iid: 106, title: '标题不规范的里程碑', state: 'opened', updated_at: 'r6', web_url: 'http://stub/issues/106', labels: [], milestone: { title: '1.0-beta' } },
];

let stubStatus = 0;

function startStub() {
  return new Promise((resolve, reject) => {
    const server = createServer((req, res) => {
      const url = decodeURIComponent(req.url.split('?')[0]);
      const send = (status, body) => { res.writeHead(status, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(body)); };
      if (req.headers['private-token'] !== TOKEN) return send(401, { message: 'token invalid' });
      if (stubStatus) return send(stubStatus, { message: 'denied by validation stub' });
      if (url === '/api/v4/user') return send(200, { username: 'stub' });
      if (url === '/api/v4/projects/' + repo) {
        return send(200, { default_branch: 'main', empty_repo: false });
      }
      if (url.endsWith('/repository/branches/main')) return send(200, { commit: { id: 'sha-main' } });
      if (url.endsWith('/repository/tree')) return send(200, []);
      if (url.endsWith('/milestones')) return send(200, milestones);
      if (url.endsWith('/issues')) return send(200, issues);
      return send(404, { message: 'not found' });
    });
    server.once('error', reject);
    server.listen(STUB_PORT, '127.0.0.1', () => resolve(server));
  });
}

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  await requirePubsub(base);
  if (shots) mkdirSync(shots, { recursive: true });
  const stubServer = await startStub();
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1500, height: 1050 } });
    page.setDefaultTimeout(15000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const pageErrors = [];
    page.on('pageerror', error => pageErrors.push(error.message));
    async function json(path, status, data) {
      const response = data === undefined ? await page.request.get(path) : await page.request.post(path, { data });
      assert.equal(response.status(), status, path + ' ' + (await response.text()));
      return response.json();
    }
    const shot = name => shots && page.screenshot({ path: join(shots, name + '.png'), fullPage: true });
    const stage = page.locator('main.stage');

    // 1) SA 建凭据与项目，PA 绑仓库：版本视图的仓库来自项目绑定。
    await json('/api/role', 200, { role: 'SA' });
    const cred = await json('/api/integrations/git-credentials', 201, {
      provider: 'gitlab', baseUrl: 'http://127.0.0.1:' + STUB_PORT, token: TOKEN,
    });
    assert.ok(!JSON.stringify(cred).includes(TOKEN), '凭据回执不得回显 token');
    const project = await json('/api/projects', 201, { name: '版本验收-' + run });
    const bound = await json('/api/projects/' + project.id + '/repo', 200, {
      provider: 'gitlab', repo, branch: 'main', credentialId: cred.id,
    });
    assert.equal(bound.repo.repo, repo);
    console.log('PASS 绑定仓库：版本视图的仓库来自项目绑定');

    // 2) 还没同步：页面显示「未接入同步（尚未读取）」，三个版本都在、都写判不了。
    await page.goto('/?view=metrics&projectId=' + project.id, { waitUntil: 'domcontentloaded' });
    await stage.getByRole('heading', { name: '交付指标', exact: true }).waitFor();
    const source = stage.locator('[data-testid="versions-source"]');
    await source.waitFor();
    assert.match(await source.textContent(), /未接入同步（尚未读取）/);
    for (const label of ['1.0', '2.0', '3.0']) {
      const card = stage.locator('[data-testid="version-card-' + label + '"]');
      await card.waitFor();
      assert.match(await card.textContent(), /判不了/, label + ' 未同步时应判不了');
    }
    await shot('01-unsynced');
    console.log('PASS 未同步时显示「未接入同步」，三个版本都判不了（不是 0 条）');

    // 3) 点「同步版本数据」：一次显式读取，卡片给出真实计数。
    await page.request.post('/api/projects/' + project.id + '/repo', {
      data: { provider: 'gitlab', repo, branch: 'main', credentialId: cred.id },
    });
    await stage.locator('[data-testid="versions-sync"]').click();
    await page.waitForResponse(r => r.url().includes('/api/versions/sync') && r.request().method() === 'POST');
    await stage.locator('[data-testid="version-card-1.0"]').getByText('已完成', { exact: true }).waitFor();
    const one = await stage.locator('[data-testid="version-card-1.0"]').textContent();
    assert.match(one, /范围内\s*3/);
    assert.match(one, /已完成\s*1/);
    assert.match(one, /进行中\s*1/);
    assert.match(one, /未开始\s*1/);
    const two = await stage.locator('[data-testid="version-card-2.0"]').textContent();
    assert.match(two, /阻塞\s*1/);
    assert.match(two, /#104/, '阻塞项要逐个点名');
    await stage.locator('[data-testid="versions-unclassified"]').waitFor();
    assert.match(await stage.locator('[data-testid="versions-unclassified"]').textContent(), /1\.0-beta/);
    assert.match(await source.textContent(), /数据来自/);
    await shot('02-synced');
    console.log('PASS 显式同步后：每版计数与阻塞项点名，标题不规范的里程碑单列');

    // 4) 版本筛选：选 1.0 后说明里写仓库与未读快照；选项来自服务端给的版本。
    const filter = stage.locator('[data-testid="delivery-version-filter"]');
    const options = await filter.locator('option').allTextContents();
    assert.deepEqual(options.slice(0, 4), ['全部版本', '1.0', '2.0', '3.0']);
    await filter.selectOption('1.0');
    await stage.locator('[data-testid="delivery-version-note"]').getByText(/已选 1\.0/).waitFor();
    await shot('03-filtered');
    console.log('PASS 交付指标可按版本筛选，说明写明快照来自哪个仓库');

    // 5) 同步失败：403 原文回显，卡片保留上次成功读取的结果，不落假数据。
    stubStatus = 403;
    const failed = await page.request.post('/api/versions/sync', { data: { project: project.id } });
    assert.equal(failed.status(), 502);
    assert.match(await failed.text(), /HTTP 403/);
    await stage.locator('[data-testid="versions-sync"]').click();
    const errorLine = stage.locator('[data-testid="versions-sync-error"]');
    await errorLine.waitFor();
    assert.match(await errorLine.textContent(), /HTTP 403/);
    assert.match(await errorLine.textContent(), /上次成功读取/);
    assert.match(await stage.locator('[data-testid="version-card-1.0"]').textContent(), /范围内\s*3/);
    await shot('04-sync-failed');
    console.log('PASS 同步失败回显平台原文（HTTP 403），并保留上次成功读取的结果');
    stubStatus = 0;

    assert.deepEqual(pageErrors, [], '页面不得有未捕获异常');
    console.log('SUMMARY 5/5 passed');
  } finally {
    await browser.close();
    stubServer.close();
  }
}

main().catch((error) => {
  console.error('FAIL', error.message);
  process.exit(1);
});