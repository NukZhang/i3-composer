// 对可信合成网关后的正式 BFF 验收。Playwright 只暂停真实写请求，按顺序制造竞争和归档窗口。
const assert = require('node:assert/strict');
const { createHash } = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');

const { BASE, SHOTS, CHROMIUM_PATH, DECISION_PROJECT, DECISION_AUTHOR_AUTH, DECISION_AUDITOR_AUTH,
  DECISION_OTHER_AUTH } = process.env;
const digest = 'sha256:' + createHash('sha256').update('IL1GE1 synthetic check').digest('hex');
const snapshot = { requests: [], results: [] };

async function expectStatus(response, status) {
  assert.equal(response.status(), status, await response.text());
  return response.json();
}

async function pauseWrite(page, url) {
  let release;
  let received;
  const held = new Promise(resolve => { release = resolve; });
  const started = new Promise(resolve => { received = resolve; });
  await page.route(url, async route => {
    received(route.request().postDataJSON());
    await held;
    await route.continue();
  }, { times: 1 });
  return { started, release };
}

(async () => {
  assert.equal(new URL(BASE).hostname, '127.0.0.1');
  assert.ok(SHOTS && DECISION_PROJECT && DECISION_AUTHOR_AUTH && DECISION_AUDITOR_AUTH && DECISION_OTHER_AUTH);
  fs.mkdirSync(SHOTS, { recursive: true });
  const browser = await chromium.launch({ executablePath: CHROMIUM_PATH });
  try {
    const context = async (authorization, role) => {
      const ctx = await browser.newContext({ viewport: { width: 1440, height: 960 },
        extraHTTPHeaders: { Authorization: authorization } });
      await expectStatus(await ctx.request.post(BASE + '/api/role', { data: { role } }), 200);
      return ctx;
    };
    const author = await context(DECISION_AUTHOR_AUTH, 'BA');
    const auditor = await context(DECISION_AUDITOR_AUTH, 'SA');
    const other = await context(DECISION_OTHER_AUTH, 'BA');
    const project = BASE + '/api/projects/' + encodeURIComponent(DECISION_PROJECT);
    const create = async requestId => expectStatus(await author.request.post(project + '/goals', { data: { requestId } }), 201);
    const session = await create('il1ge1-conversation');
    const sibling = await create('il1ge1-sibling');
    const decisions = goal => BASE + '/api/dispatches/' + goal.binding.dispatchId + '/decisions';
    const endpoint = decisions(session);
    const resolve = id => endpoint + '/' + id + '/resolve';
    const record = async (url, id, question, level = 'L2') => {
      await expectStatus(await author.request.post(url, { data: {
        id, question, level, evidence: [{ id: 'il1ge1-synthetic', kind: 'check', digest }],
      } }), 201);
    };
    const approve = 'D-approve';
    const race = 'D-race';
    const failure = 'D-failure';
    await record(endpoint, approve, '合成验收：确认检查结果');
    await record(endpoint, race, '合成验收：处理并行拍板');
    await record(endpoint, failure, '合成验收：核对项目状态');
    await record(endpoint, 'D-info', '合成验收：仅知会', 'L1');
    await record(decisions(sibling), approve, '另一会话的同号合成事项');
    snapshot.sessionId = session.id;
    snapshot.siblingId = sibling.id;

    const conversation = BASE + '/conversation?' + new URLSearchParams({ project: DECISION_PROJECT, session: session.id });
    const page = await auditor.newPage();
    const notify = await auditor.newPage();
    // 用隐藏页签口径验证提交后的重读，排除通知页可见时轮询和切回页签触发的重读。
    await notify.addInitScript(() => Object.defineProperty(document, 'visibilityState', { get: () => 'hidden' }));
    const errors = [];
    for (const tab of [page, notify]) {
      tab.setDefaultTimeout(15000);
      tab.on('pageerror', error => errors.push(error.message));
    }
    page.on('request', request => {
      if (request.method() === 'POST' && request.url().startsWith(endpoint + '/')) {
        snapshot.requests.push(new URL(request.url()).pathname.split('/').at(-2));
      }
    });
    await notify.goto(BASE);
    await notify.locator('.trow').filter({ hasText: '通知中心' }).click();
    const todo = (id, goal = session) => notify.locator(`[data-decision="${id}"][data-session="${goal.id}"]`);
    await todo(approve).waitFor();
    await todo(approve, sibling).waitFor();
    await page.goto(conversation);
    const panel = page.getByRole('region', { name: '会话拍板' });
    const row = id => panel.locator(`[data-decision="${id}"]`);
    const button = (item, name = '批准') => item.getByRole('button', { name, exact: true });
    const reason = item => item.getByRole('textbox', { name: /拍板理由/ });
    await row(approve).waitFor();
    assert.equal(await row('D-info').count(), 0);
    assert.equal(await panel.getByText('另一会话的同号合成事项').count(), 0);
    assert.equal(await page.getByRole('textbox', { name: '发给 SuperAgent' }).count(), 0);
    const approval = row(approve);
    await reason(approval).fill('   ');
    assert.equal(await button(approval).isDisabled(), true);
    await reason(approval).press('Enter');
    assert.deepEqual(snapshot.requests, []);
    await reason(approval).fill('  合成检查已核对  ');
    await page.screenshot({ path: path.join(SHOTS, '01-waiting.png') });

    const held = await pauseWrite(page, resolve(approve));
    const receipt = page.waitForResponse(resolve(approve));
    await button(approval).click();
    assert.deepEqual(await held.started, { resolution: 'approved', reason: '合成检查已核对' });
    await approval.getByText('正在落账…').waitFor();
    assert.equal(await button(approval).isDisabled(), true);
    await button(approval).evaluate(element => element.click());
    held.release();
    await expectStatus(await receipt, 200);
    await approval.getByText('批准 · SA · 合成检查已核对', { exact: true }).waitFor();
    await todo(approve).waitFor({ state: 'detached' });
    assert.equal(await todo(approve, sibling).count(), 1);
    await page.screenshot({ path: path.join(SHOTS, '02-resolved.png') });
    await notify.screenshot({ path: path.join(SHOTS, '03-notify-synced.png') });
    await page.reload();
    await approval.getByText('批准 · SA · 合成检查已核对', { exact: true }).waitFor();
    assert.equal(await button(approval).count(), 0);
    assert.deepEqual(snapshot.requests, [approve]);
    console.log('PASS 审计角色可批准本人会话，理由必填且只提交一次，已打开的隐藏通知页同步，本会话和同号事项互不串单，刷新仍显示结论。');

    const competing = row(race);
    await reason(competing).fill('这是较晚的合成结论');
    const stale = await pauseWrite(page, resolve(race));
    const staleReceipt = page.waitForResponse(resolve(race));
    await button(competing).click();
    await stale.started;
    await reason(todo(race)).fill('另一入口先落下合成结论');
    const winning = notify.waitForResponse(resolve(race));
    await button(todo(race), '驳回').click();
    await expectStatus(await winning, 200);
    stale.release();
    assert.equal((await expectStatus(await staleReceipt, 409)).code, 'DECISION_CLOSED');
    await competing.getByRole('alert').getByText(/已不在等待状态/).waitFor();
    await competing.getByText('驳回 · SA · 另一入口先落下合成结论', { exact: true }).waitFor();
    console.log('PASS 两个入口并发时保留先落账的结论，后一个收到 DECISION_CLOSED 并显示已处理。');

    const pending = row(failure);
    await reason(pending).fill('可重试的合成拍板理由');
    const blocked = await pauseWrite(page, resolve(failure));
    const rejected = page.waitForResponse(resolve(failure));
    await button(pending, '驳回').click();
    await blocked.started;
    await expectStatus(await author.request.post(project + '/archive', { data: {} }), 200);
    blocked.release();
    assert.equal((await expectStatus(await rejected, 409)).code, 'SESSION_PROJECT_INACTIVE');
    await pending.getByRole('alert').getByText(/项目暂不可用/).waitFor();
    await pending.getByText('待拍板', { exact: true }).waitFor();
    await button(pending).waitFor({ state: 'detached' });
    await page.screenshot({ path: path.join(SHOTS, '04-project-inactive.png') });
    const stillWaiting = await expectStatus(await author.request.get(endpoint), 200);
    assert.equal(stillWaiting.canResolve, false);
    assert.equal(stillWaiting.decisions.find(d => d.id === failure).state, 'waiting');
    await expectStatus(await author.request.post(project + '/restore', { data: {} }), 200);
    await page.getByRole('button', { name: '刷新会话' }).click();
    await reason(pending).waitFor();
    assert.equal(await reason(pending).inputValue(), '可重试的合成拍板理由');

    const denied = await other.newPage();
    denied.setDefaultTimeout(15000);
    await denied.goto(conversation);
    await denied.getByRole('alert').getByText(/当前身份拥有会话权限/).waitFor();
    assert.equal(await denied.getByRole('region', { name: '会话拍板' }).count(), 0);
    assert.equal((await other.request.get(endpoint)).status(), 403);
    assert.equal((await other.request.post(resolve(failure), {
      data: { resolution: 'rejected', reason: '无权主体的合成结论' },
    })).status(), 403);
    assert.deepEqual((await expectStatus(await author.request.get(endpoint), 200)).decisions, stillWaiting.decisions);
    await denied.screenshot({ path: path.join(SHOTS, '05-forbidden.png') });
    const retry = page.waitForResponse(resolve(failure));
    await button(pending, '驳回').click();
    await expectStatus(await retry, 200);
    await pending.getByText('驳回 · SA · 可重试的合成拍板理由', { exact: true }).waitFor();
    assert.equal(await pending.getByRole('alert').count(), 0);
    assert.deepEqual(snapshot.requests, [approve, race, failure, failure]);
    assert.deepEqual(errors, []);
    snapshot.results = (await expectStatus(await author.request.get(endpoint), 200)).decisions;
    fs.writeFileSync(path.join(SHOTS, 'decision-projection.json'), JSON.stringify(snapshot, null, 2) + '\n');
    console.log('PASS 真实归档失败回执保留待办和理由，恢复后可重试；另一个主体读写均被拒且投影一致。');
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
