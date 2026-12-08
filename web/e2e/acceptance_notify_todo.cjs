// ISS-11「通知改为待办」验收：等你拍板 / 知会你两区，以及「拍板后消失」。
//
// 判据是「页面拿到的列表来自后端投影」：
//   - L2 出现在「等你拍板」并带动作与证据；
//   - 在本页拍板成功后，重新读到的列表里没有它，页面也立刻不再显示；
//   - 在别处（对话工作台）拍板后，本页不需要本地删除这条，一次重读就让它消失。
//
// 这条用例用 Vite 夹具独立挂载 NotifyView，后端由 page.route 模拟。
// 真实 BFF 的同一套语义由 internal/bff/decision_todos_test.go 核对（账本事实层面）。
//
// 用法：NODE_PATH=<playwright 安装目录> node acceptance_notify_todo.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');

const CHROME = process.env.CHROMIUM_PATH ||
  '/Users/nukzhang/Library/Caches/ms-playwright/chromium-1217/chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing';
const SHOTS = process.env.SHOTS || path.join('/tmp', 'i3-notify-shots');
const PORT = Number(process.env.NOTIFY_FIXTURE_PORT || 18434);

const digest = (label) => 'sha256:' + require('node:crypto').createHash('sha256').update(label).digest('hex');

// 后端状态：模拟会话账本投影出来的两份待办。
function backend() {
  return {
    decisions: [
      {
        id: 'D-L2-1', level: 'L2', state: 'waiting', question: '能不能打 tag v1.0.0',
        evidence: [{ kind: 'diff', id: 'diff-9f2a', digest: digest('diff-9f2a') }],
        requestedAt: '2026-12-08T06:10:00Z', requestedBy: 'superagent',
        dispatchId: 'super-AAAAAAAAAAAAAAAAAAAAAAAAAA', sessionId: 'AAAAAAAAAAAAAAAAAAAAAAAAAA',
        projectId: 'p1', projectName: '对账平台', goalId: 'goal-AAAAAAAAAAAAAAAAAAAAAAAAAA',
        conversationHref: '/conversation?project=p1&session=AAAAAAAAAAAAAAAAAAAAAAAAAA',
      },
      {
        id: 'D-L1-1', level: 'L1', state: 'waiting', question: '已生成代码草稿',
        evidence: [], requestedAt: '2026-12-08T06:00:00Z', requestedBy: 'superagent',
        timeoutMinutes: 10,
        dispatchId: 'super-AAAAAAAAAAAAAAAAAAAAAAAAAA', sessionId: 'AAAAAAAAAAAAAAAAAAAAAAAAAA',
        projectId: 'p1', projectName: '对账平台', goalId: 'goal-AAAAAAAAAAAAAAAAAAAAAAAAAA',
        conversationHref: '/conversation?project=p1&session=AAAAAAAAAAAAAAAAAAAAAAAAAA',
      },
    ],
  };
}

// projection 把模拟账本按 level + state 分成 waiting / informing：
// 与 internal/bff/decision_todos.go 同一条判据（只回等待中的 L2 / L1）。
function projection(state) {
  const rows = state.decisions
    .filter((d) => d.state === 'waiting')
    .map((d) => ({ ...d, blocking: d.level === 'L2', informing: d.level === 'L1', auto: false }));
  return {
    at: new Date().toISOString(),
    reading: 'read',
    waiting: rows.filter((d) => d.blocking),
    informing: rows.filter((d) => d.informing),
  };
}

async function notifyFixture() {
  const { createServer } = await import('vite');
  const fixtureID = 'virtual:notify-fixture';
  return createServer({
    root: path.resolve(__dirname, '..'),
    server: { host: '127.0.0.1', port: PORT, strictPort: true, hmr: false },
    plugins: [{
      name: 'notify-fixture',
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
          import NotifyView from '/src/views/NotifyView.vue';
          import { S } from '/src/store.js';
          import '/src/styles/app.css';
          // 夹具直接挂载通知页：签名会话与动作位来自真实 store 的同一份字段。
          S.roleSigned = true;
          S.role = 'SA';
          S.acts = ['view', 'decideDecision'];
          S.pbcId = 'fee';
          // 站内通知区仍要保留：L1 与既有通知归「知会你」，回执证据不能因为改造而消失。
          S.notifications = [{
            id: 'fact/fee/hash-1', at: '12-08 14:06', type: 'tag.created', unit: 'fee', text: 'fee · 打了 tag v1.0.0',
          }];
          createApp(NotifyView).mount('#app');`;
      },
    }],
  });
}

(async () => {
  fs.mkdirSync(SHOTS, { recursive: true });
  const state = backend();
  const server = await notifyFixture();
  await server.listen();
  const browser = await chromium.launch({ executablePath: CHROME });
  const reads = [];
  const writes = [];
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(15000);
    await page.route('**/api/**', async (route) => {
      const request = route.request();
      const endpoint = new URL(request.url()).pathname;
      if (request.method() === 'GET' && endpoint === '/api/decisions') {
        reads.push(projection(state));
        return route.fulfill({ json: projection(state) });
      }
      if (request.method() === 'POST' && /^\/api\/dispatches\/.+\/decisions\/.+\/resolve$/.test(endpoint)) {
        const body = request.postDataJSON();
        writes.push({ endpoint, ...body });
        const id = endpoint.split('/')[5];
        const target = state.decisions.find((d) => d.id === id);
        if (!target || target.state !== 'waiting' || target.level !== 'L2') {
          return route.fulfill({ status: 409, json: { error: '决策已不在等待状态' } });
        }
        assert.ok(body.reason && body.reason.trim(), '拍板必须写明理由');
        target.state = 'resolved';
        target.resolution = body.resolution;
        target.reason = body.reason;
        return route.fulfill({ json: { dispatchId: target.dispatchId, decision: { ...target, blocking: false } } });
      }
      return route.continue();
    });
    await page.goto(`http://127.0.0.1:${PORT}/`);

    const waiting = page.getByRole('region', { name: '等你拍板' });
    const informing = page.getByRole('region', { name: '知会你' });
    const row = (id) => page.locator(`[data-decision="${id}"]`);
    await row('D-L2-1').waitFor();
    assert.equal(await waiting.getByText('能不能打 tag v1.0.0', { exact: true }).count(), 1);
    // 证据：种类、标识与内容摘要都来自决策记录，不是一个手工拼的链接。
    assert.equal(await row('D-L2-1').getByText(/差异证据/).count(), 1);
    assert.equal(await row('D-L2-1').getByText(/diff-9f2a/).count(), 1);
    // 出处：对话工作台，带 project 与 session。
    const href = await row('D-L2-1').getByRole('link', { name: /到对话工作台核对证据/ }).getAttribute('href');
    assert.equal(href, '/conversation?project=p1&session=AAAAAAAAAAAAAAAAAAAAAAAAAA');
    // L1 在「知会你」，只读、没有拍板动作。
    assert.equal(await informing.getByText('已生成代码草稿', { exact: true }).count(), 1);
    assert.equal(await row('D-L1-1').getByRole('button', { name: '批准' }).count(), 0);
    // 站内通知原样保留（同一区内，不因分区改造丢掉回执证据）。
    assert.equal(await informing.getByRole('list', { name: '站内通知' }).getByText(/打了 tag v1\.0\.0/).count(), 1);
    assert.equal(await informing.getByRole('heading', { name: '站内通知', exact: true }).count(), 1);
    await page.screenshot({ path: path.join(SHOTS, '01-notify-two-zones.png') });
    console.log('PASS 两区取数：L2 进等你拍板（带证据与出处），L1 进知会你（只读），站内通知保留');

    // ---- 在本页拍板：成功后这一项消失，账本里也确实多了一条结论 ----
    const reason = row('D-L2-1').getByRole('textbox', { name: /拍板理由/ });
    assert.equal(await row('D-L2-1').getByRole('button', { name: '批准' }).isDisabled(), true);
    await reason.fill('差异已核对，影响面只有 fee 单元');
    await row('D-L2-1').getByRole('button', { name: '批准' }).click();
    await row('D-L2-1').waitFor({ state: 'detached' });
    assert.equal(await waiting.getByText('没有等你拍板的事。', { exact: true }).count(), 1);
    assert.deepEqual(writes.map((w) => [w.endpoint.split('/')[3], w.resolution, w.reason]), [
      ['super-AAAAAAAAAAAAAAAAAAAAAAAAAA', 'approved', '差异已核对，影响面只有 fee 单元'],
    ]);
    // 消失来自重读：把本地数组删掉不算数。
    assert.ok(reads.length >= 2, '拍板后应重新读取待办');
    assert.equal(reads[reads.length - 1].waiting.length, 0);
    await page.screenshot({ path: path.join(SHOTS, '02-notify-after-resolve.png') });
    console.log('PASS 本页拍板：落一条 resolve 后按后端重读，该项从等你拍板消失');

    // ---- 在别处拍板（对话工作台）：本页只靠重读同步 ----
    state.decisions.push({
      id: 'D-L2-2', level: 'L2', state: 'waiting', question: '预发能不能用真实账单数据',
      evidence: [{ kind: 'run', id: 'run-3f11', digest: digest('run-3f11') }],
      requestedAt: '2026-12-08T06:20:00Z', requestedBy: 'superagent',
      dispatchId: 'super-BBBBBBBBBBBBBBBBBBBBBBBBBB', sessionId: 'BBBBBBBBBBBBBBBBBBBBBBBBBB',
      projectId: 'p1', projectName: '对账平台', goalId: 'goal-BBBBBBBBBBBBBBBBBBBBBBBBBB',
      conversationHref: '/conversation?project=p1&session=BBBBBBBBBBBBBBBBBBBBBBBBBB',
    });
    const beforeExternal = reads.length;
    await page.getByRole('button', { name: '刷新', exact: true }).click();
    await row('D-L2-2').waitFor();
    // 另一处（对话工作台）落下结论：本页没有收到任何推送，也不允许自己删一条。
    state.decisions.find((d) => d.id === 'D-L2-2').state = 'resolved';
    await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
    await row('D-L2-2').waitFor({ state: 'detached' });
    assert.ok(reads.length > beforeExternal + 1, '页签可见变化时应重新读取待办');
    assert.equal(await waiting.getByText('没有等你拍板的事。', { exact: true }).count(), 1);
    console.log('PASS 别处拍板：可见时重读后端数据，本页对应项同步消失（不做本地删除）');

    // ---- 读不到不是没有：后端如实回 unavailable 时，页面说原因而不是「没有待办」 ----
    await page.unroute('**/api/decisions*');
    await page.route('**/api/decisions', (route) => route.fulfill({
      json: { at: new Date().toISOString(), reading: 'unavailable', reason: '项目会话试点未启用：本部署没有会话账本，也就没有待拍板。', waiting: [], informing: [] },
    }));
    await page.getByRole('button', { name: '刷新', exact: true }).click();
    await waiting.getByText(/项目会话试点未启用/).waitFor();
    assert.equal(await waiting.getByText('没有等你拍板的事。', { exact: true }).count(), 0);
    await page.screenshot({ path: path.join(SHOTS, '03-notify-unavailable.png') });
    console.log('PASS 读不到如实说原因：不把「没有会话账本」显示成「没有等你拍板的事」');
  } finally {
    await browser.close();
    await server.close();
  }
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
