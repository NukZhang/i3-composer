// 浏览器测试夹具只在本文件启动的 Vite 进程中提供 Worker，转录和 Git 证据。
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');

const base = process.env.BASE || 'http://127.0.0.1:18432';
const shots = process.env.SHOTS || path.join('/tmp', 'i3-conversation-shots');
const sessionID = 'AAAAAAAAAAAAAAAAAAAAAAAAAA';
const sessionURL = `/api/sessions/${sessionID}`;
const cases = [];

function pass(name) {
  cases.push(name);
  console.log(`✓ ${name}`);
}

async function workersFixture() {
  const { createServer } = await import('vite');
  const fixtureID = 'virtual:conversation-fixture';
  return createServer({
    root: path.resolve(__dirname, '..'),
    server: { host: '127.0.0.1', port: 18433, strictPort: true, hmr: false },
    plugins: [{
      name: 'conversation-fixture',
      transformIndexHtml: {
        order: 'pre',
        handler(html) {
          return html.replace('/src/main.js', `/@id/${fixtureID}`);
        },
      },
      resolveId(id) {
        if (id === fixtureID) return '\0' + id;
      },
      load(id) {
        if (id !== '\0' + fixtureID) return;
        return `
          import { createApp } from 'vue';
          import Workspace from '/src/views/ConversationWorkspace.vue';
          import '/src/styles/app.css';
          createApp(Workspace, {
            workers: [{ id: 'worker-fixture', name: '验收 Worker', status: '等待复核',
              transcript: '夹具转录：发现一处边界条件。', evidence: '夹具证据：go test ./internal/store/...' }],
            gitBaseline: '夹具 Git worktree：fixture-worktree',
          }).mount('#app');`;
      },
    }],
  });
}

async function sessionFixture(page) {
  const turns = [];
  const sent = [];
  const summary = { id: sessionID, agentId: 'superagent', draftVersion: 'sha256:' + 'a'.repeat(64) };
  const controls = { rejectOnce: false, loseReply: false, unreadable: false, forbidWrite: false };
  await page.route('**/api/sessions**', async route => {
    const request = route.request();
    const endpoint = new URL(request.url()).pathname;
    const headers = await request.allHeaders();
    assert.equal(Object.keys(headers).some(name => name.startsWith('x-i3-session-')), false);
    if (request.method() === 'GET' && endpoint === sessionURL) return route.fulfill({ json: summary });
    if (request.method() === 'GET' && endpoint === `${sessionURL}/turns`) {
      if (controls.unreadable) {
        return route.fulfill({ status: 503, json: { unknown: true, error: '判不了，会话转录缺失或摘要不符' } });
      }
      return route.fulfill({ json: { turns } });
    }
    assert.equal(request.method(), 'POST');
    assert.match(headers['content-type'], /^application\/json/);
    if (endpoint === '/api/sessions') {
      assert.deepEqual(request.postDataJSON(), {});
      return route.fulfill({ status: 201, json: summary });
    }
    assert.equal(endpoint, `${sessionURL}/turns`);
    const { turnId, input } = request.postDataJSON();
    assert.match(turnId, /^[a-z0-9_-]{1,64}$/i);
    sent.push({ turnId, input });
    if (controls.forbidWrite) return route.fulfill({ status: 403, json: { error: '无权限' } });
    if (controls.rejectOnce) {
      controls.rejectOnce = false;
      return route.fulfill({ status: 409, json: { error: '账本正在被其他操作更新，请刷新后重试' } });
    }
    const record = {
      seq: turns.length + 2,
      turnId,
      transcript: { version: 1, input, reply: `夹具回复 ${turns.length + 1}` },
    };
    turns.push(record);
    if (controls.loseReply) {
      controls.loseReply = false;
      return route.abort('connectionreset');
    }
    return route.fulfill({ json: record });
  });
  return { controls, sent };
}

async function productionRoute(browser) {
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  try {
    await page.goto(base);
    await page.getByRole('link', { name: '打开对话工作台' }).click();
    assert.equal(new URL(page.url()).pathname, '/conversation');
    // 工作台默认落在看板；对话本体仍是同一个路由，由视图切换（或 ?view=chat）进入。
    await page.locator('.board-cols').waitFor();
    await page.getByRole('group', { name: '工作台视图' }).getByRole('button', { name: '对话' }).click();
    await page.getByRole('heading', { name: '与 SuperAgent 的对话' }).waitFor();
    assert.equal(await page.locator('.mods, .sidebar, .rpane, textarea').count(), 0);
    for (const text of ['Worker 作业尚未接入。', '当前会话未关联 Git 基线。']) {
      await page.getByText(text, { exact: true }).waitFor();
    }
    await page.getByRole('heading', { name: 'Goal', exact: true }).waitFor();
    await page.screenshot({ path: path.join(shots, '01-dark-empty.png') });
    await page.getByRole('button', { name: '切换到浅色' }).click();
    await page.reload();
    await page.locator('body.light .conversation-card').waitFor();
    await page.screenshot({ path: path.join(shots, '02-light-empty.png') });
    await page.getByRole('link', { name: '返回交付工作台' }).click();
    await page.locator('body.light .mods').waitFor();
    await page.getByRole('button', { name: /^Agent 工厂/ }).click();
    await page.getByRole('heading', { name: 'Agent 工厂' }).waitFor();
    const legacy = await page.request.post(`${base}/api/agents/x-ba/work`, { data: { task: '验证旧派工入口' } });
    assert.equal(legacy.status(), 503);
    assert.equal((await legacy.json()).error, '平台员工尚未配置模型');
    pass('独立入口、返回、双主题刷新与旧 Agent 工厂导航');

    await page.goto(`${base}/conversation?view=chat`);
    const refused = page.waitForResponse(r => new URL(r.url()).pathname === '/api/sessions');
    await page.getByRole('button', { name: '新建会话' }).click();
    assert.equal((await refused).status(), 403);
    await page.getByRole('alert').filter({ hasText: '新建会话被拒绝' }).waitFor();
    assert.equal(await page.locator('textarea').count(), 0);
    pass('真实 BFF 无可信试点时拒绝新建会话');

    const { controls, sent } = await sessionFixture(page);
    await page.getByRole('button', { name: '新建会话' }).click();
    const editor = page.getByRole('textbox', { name: '发给 SuperAgent' });
    const transcript = page.getByRole('region', { name: 'SuperAgent 转录' });
    const send = page.getByRole('button', { name: '发送', exact: true });
    await editor.fill('夹具第一轮');
    await send.click();
    await transcript.getByText('夹具回复 1', { exact: true }).waitFor();
    assert.equal(new URL(page.url()).searchParams.get('session'), sessionID);
    await page.reload();
    await transcript.getByText('夹具第一轮', { exact: true }).waitFor();
    controls.rejectOnce = true;
    await editor.fill('夹具冲突轮次');
    await send.click();
    const retry = page.getByRole('button', { name: '重试发送' });
    await retry.waitFor();
    assert.equal(await transcript.getByText('夹具冲突轮次').count(), 0);
    await retry.click();
    await transcript.getByText('夹具回复 2', { exact: true }).waitFor();
    assert.deepEqual(sent[2], sent[1]);
    controls.loseReply = true;
    await editor.fill('夹具已提交但回执中断');
    await send.click();
    await transcript.getByText('夹具回复 3', { exact: true }).waitFor();
    assert.equal(sent.length, 4);
    assert.equal(await retry.count(), 0);
    const stored = await page.evaluate(() => ({ local: { ...localStorage }, session: { ...sessionStorage } }));
    assert.doesNotMatch(JSON.stringify(stored), /夹具|AAAAAAAA/);
    await page.screenshot({ path: path.join(shots, '03-session-fixture.png') });
    pass('会话 API 夹具验证创建、重载、续轮、冲突重试与回执恢复');

    controls.forbidWrite = true;
    await editor.fill('夹具只读身份');
    await send.click();
    await page.getByRole('alert').filter({ hasText: '发送消息被拒绝' }).waitFor();
    assert.equal(await send.isDisabled(), true);
    assert.equal(await transcript.getByText('夹具只读身份').count(), 0);
    controls.unreadable = true;
    await page.getByRole('button', { name: '刷新会话' }).click();
    await transcript.getByRole('alert').filter({ hasText: '判不了' }).waitFor();
    assert.equal(await transcript.locator('li').count(), 0);
    assert.equal(await editor.count(), 0);
    pass('会话 API 夹具验证只读拒绝和转录证据不可用');
  } finally {
    await page.close();
  }
}

async function workerInteraction(browser) {
  const server = await workersFixture();
  await server.listen();
  const page = await browser.newPage({ viewport: { width: 390, height: 844 } });
  try {
    const { sent } = await sessionFixture(page);
    const writes = [];
    page.on('request', request => {
      const endpoint = new URL(request.url()).pathname;
      if (endpoint.startsWith('/api/') && request.method() !== 'GET') writes.push(endpoint);
    });
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/conversation?session=${sessionID}`);
    const editor = page.getByRole('textbox', { name: '发给 SuperAgent' });
    await editor.fill('保留原草稿');
    const context = page.getByRole('complementary', { name: 'Worker 作业与证据' });
    await page.getByRole('link', { name: 'Worker 与证据' }).click();
    await context.getByRole('button', { name: /验收 Worker/ }).click();
    await context.getByText('夹具转录：发现一处边界条件。', { exact: true }).waitFor();
    await context.getByText(/go test/).waitFor();
    await context.getByText(/fixture-worktree/).waitFor();
    assert.equal(await context.locator('input, textarea, [contenteditable], form').count(), 0);
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth === window.innerWidth), true);
    await context.screenshot({ path: path.join(shots, '04-mobile-worker-fixture.png') });
    await context.getByRole('button', { name: '让 SuperAgent 调整' }).click();
    assert.equal(await editor.inputValue(), '保留原草稿\n请让验收 Worker：');
    assert.equal(await editor.evaluate(el => document.activeElement === el), true);
    assert.deepEqual(writes, []);
    await page.screenshot({ path: path.join(shots, '05-mobile-prefill-fixture.png') });
    await page.getByRole('button', { name: '发送', exact: true }).click();
    await page.getByText('夹具回复 1', { exact: true }).waitFor();
    assert.deepEqual(writes, [`${sessionURL}/turns`]);
    assert.equal(sent.length, 1);
    assert.equal(sent[0].input, '保留原草稿\n请让验收 Worker：');
    pass('窄屏 Worker、证据和 Git 基线只读，调整保留草稿且仅预填，用户显式发送');
  } finally {
    await page.close();
    await server.close();
  }
}

(async () => {
  fs.mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    await productionRoute(browser);
    await workerInteraction(browser);
    fs.writeFileSync(path.join(shots, 'browser-checks.json'), JSON.stringify({ cases }, null, 2) + '\n');
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
