// 由隔离试点提供可信合成网关和真实运行时，浏览器请求不拦截、不替换响应。
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');

const {
  BASE, SHOTS, CHROMIUM_PATH, CONVERSATION_PROJECT,
  CONVERSATION_AUTH, CONVERSATION_FIRST, CONVERSATION_QUEUE, CONVERSATION_STEER, CONVERSATION_ERROR,
  CONVERSATION_OTHER_AUTH, CONVERSATION_AUDITOR_AUTH, CONVERSATION_DIRECT_BFF,
} = process.env;

(async () => {
  assert.ok(BASE && new URL(BASE).hostname === '127.0.0.1');
  assert.ok(SHOTS && CONVERSATION_PROJECT && CONVERSATION_AUTH && CONVERSATION_FIRST &&
    CONVERSATION_QUEUE && CONVERSATION_STEER && CONVERSATION_ERROR);
  assert.ok(CONVERSATION_OTHER_AUTH && CONVERSATION_AUDITOR_AUTH && CONVERSATION_DIRECT_BFF &&
    new URL(CONVERSATION_DIRECT_BFF).hostname === '127.0.0.1');
  fs.mkdirSync(SHOTS, { recursive: true });
  const browser = await chromium.launch({ executablePath: CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 },
      extraHTTPHeaders: { Authorization: CONVERSATION_AUTH } });
    page.setDefaultTimeout(25000);
    const errors = [];
    const writes = [];
    const eventReads = [];
    const oldTurns = [];
    page.on('pageerror', error => errors.push(error.message));
    page.on('request', request => {
      const url = new URL(request.url());
      if (url.pathname.endsWith('/events')) eventReads.push(url.searchParams.get('after'));
      if (/\/api\/sessions\/[^/]+\/turns$/.test(url.pathname)) oldTurns.push(url.pathname);
      if (request.method() === 'POST' && url.pathname.endsWith('/messages')) writes.push(request.postDataJSON());
    });
    const signed = await page.request.post(BASE + '/api/role', { data: { role: 'BA' } });
    assert.equal(signed.status(), 200);
    await page.goto(BASE);
    const expectedLink = '/conversation?' + new URLSearchParams({ project: CONVERSATION_PROJECT });
    await page.locator(`a[href="${expectedLink}"]`).click();
    assert.equal(new URL(page.url()).searchParams.get('project'), CONVERSATION_PROJECT);
    // 入口默认落在看板；Project 会话入口要显式切到「对话」视图才能新建 Goal。
    await page.getByRole('group', { name: '工作台视图' }).getByRole('button', { name: '对话' }).click();
    const goalPath = '/api/projects/' + encodeURIComponent(CONVERSATION_PROJECT) + '/goals';
    const creation = page.waitForResponse(r => new URL(r.url()).pathname === goalPath);
    await page.getByRole('button', { name: '新建 Goal' }).click();
    const created = await creation;
    assert.equal(created.status(), 201);
    const session = await created.json();
    assert.equal(session.binding.projectId, CONVERSATION_PROJECT);
    const goal = page.getByRole('complementary', { name: 'SuperAgent 与 Goal' });
    await goal.getByText(session.binding.goalId, { exact: true }).waitFor();
    await goal.getByText(session.binding.dispatchId, { exact: true }).waitFor();
    assert.equal(new URL(page.url()).searchParams.get('session'), session.id);
    const endpoint = '/api/dispatches/' + session.binding.dispatchId + '/messages';
    const panel = page.getByRole('region', { name: 'SuperAgent 转录' });
    const editor = page.getByRole('textbox', { name: '发给 SuperAgent' });
    const queue = page.getByRole('button', { name: '排队', exact: true });
    const steer = page.getByRole('button', { name: '插话', exact: true });
    const send = page.getByRole('button', { name: '发送', exact: true });
    const post = async text => {
      await editor.fill(text);
      const response = page.waitForResponse(r => new URL(r.url()).pathname === endpoint && r.request().method() === 'POST');
      await send.click();
      return response;
    };
    await editor.waitFor();
    assert.equal(await steer.isDisabled(), true);
    assert.equal(await queue.getAttribute('aria-pressed'), 'true');
    const first = await post(CONVERSATION_FIRST);
    assert.equal(first.status(), 202);
    const firstId = (await first.json()).messageId;
    await panel.getByText('SuperAgent 已开始处理', { exact: true }).waitFor();
    await page.waitForFunction(() => [...document.querySelectorAll('button')].some(b => b.textContent.trim() === '插话' && !b.disabled));

    const second = await post(CONVERSATION_QUEUE);
    assert.equal(second.status(), 202);
    const secondId = (await second.json()).messageId;
    await panel.getByText(CONVERSATION_QUEUE, { exact: true }).waitFor();
    assert.equal(await panel.locator(`[data-event-type="progress"][data-turn-id="${secondId}"]`).count(), 0);
    await page.screenshot({ path: path.join(SHOTS, '06-project-queue-dark.png'), animations: 'disabled' });

    await steer.click();
    assert.equal(await steer.getAttribute('aria-pressed'), 'true');
    const inserted = await post(CONVERSATION_STEER);
    assert.equal(inserted.status(), 200);
    const receipt = await inserted.json();
    assert.equal(receipt.turnId, firstId);
    assert.equal(receipt.state, 'steered');
    assert.equal(writes.length, 3);
    assert.equal(writes[2].expectedTurnId, firstId);
    await panel.getByText('原轮已消费', { exact: true }).waitFor();
    const firstReply = panel.locator(`[data-event-type="text"][data-turn-id="${firstId}"]`).getByText('CEDAR', { exact: true });
    await firstReply.waitFor();
    await panel.locator(`[data-event-type="text"][data-turn-id="${secondId}"] .event-message:not(.human)`).waitFor();
    await page.getByText('原轮已变化，请重新选择发送方式。', { exact: true }).waitFor();
    await editor.fill('用于验证旧轮不可发送的合成草稿');
    assert.equal(await send.isDisabled(), true);
    assert.equal(writes.length, 3);
    await editor.fill('');
    await page.getByRole('button', { name: '切换到浅色' }).click();
    await page.screenshot({ path: path.join(SHOTS, '07-project-steer-light.png'), animations: 'disabled' });
    const eventCount = await panel.locator('[data-event-type]').count();
    await page.reload();
    await panel.getByText('原轮已消费', { exact: true }).waitFor();
    assert.equal(await panel.locator('[data-event-type]').count(), eventCount);
    assert.equal(await steer.isDisabled(), true);
    assert.equal(await page.locator('body.light').count(), 1);
    await page.getByText('Worker 作业尚未接入。', { exact: true }).waitFor();
    await page.getByText('当前会话未关联 Git 基线。', { exact: true }).waitFor();
    assert.equal(await panel.locator('[data-event-type="tool"], [data-event-type="artifact"], [data-event-type="decision"]').count(), 0);
    assert.ok(eventReads.some(Boolean));
    assert.deepEqual(oldTurns, []);
    const failure = await post(CONVERSATION_ERROR);
    assert.equal(failure.status(), 202);
    const failureId = (await failure.json()).messageId;
    const errorEvent = panel.locator(`[data-event-type="error"][data-turn-id="${failureId}"]`).getByText(/判不了.*SESSION_DRAFT_FAILED/);
    await errorEvent.waitFor();
    await page.setViewportSize({ width: 390, height: 844 });
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth === window.innerWidth), true);
    await errorEvent.scrollIntoViewIfNeeded();
    await page.screenshot({ path: path.join(SHOTS, '08-project-error-mobile.png'), animations: 'disabled' });

    const eventsPath = `/api/sessions/${session.id}/events`;
    const before = await page.request.get(BASE + eventsPath);
    assert.equal(before.status(), 200);
    assert.match(before.headers()['cache-control'], /private.*no-store/);
    const publicFacts = await page.request.get(BASE + '/api/facts?' + new URLSearchParams({ pbc: `@session/${session.id}` }));
    assert.equal(publicFacts.status(), 403);
    const direct = await page.request.get(CONVERSATION_DIRECT_BFF + eventsPath);
    assert.equal(direct.status(), 403);

    const other = await browser.newContext({ extraHTTPHeaders: { Authorization: CONVERSATION_OTHER_AUTH } });
    const auditor = await browser.newContext({ extraHTTPHeaders: { Authorization: CONVERSATION_AUDITOR_AUTH } });
    try {
      assert.equal((await other.request.post(BASE + '/api/role', { data: { role: 'BA' } })).status(), 200);
      assert.equal((await auditor.request.post(BASE + '/api/role', { data: { role: 'DA' } })).status(), 200);
      const otherRead = await other.request.get(BASE + eventsPath);
      const otherSend = await other.request.post(BASE + endpoint, {
        data: { messageId: 'denied-owner', text: '无权提交的合成输入', mode: 'queue' },
      });
      assert.equal(otherRead.status(), 403);
      assert.equal(otherSend.status(), 403);

      const auditPage = await auditor.newPage();
      await auditPage.goto(page.url());
      await auditPage.getByText('当前身份仅可查看消息状态。').first().waitFor();
      assert.equal(await auditPage.getByText(CONVERSATION_FIRST, { exact: true }).count(), 0);
      assert.equal(await auditPage.getByRole('textbox', { name: '发给 SuperAgent' }).count(), 0);
      const auditEvents = await auditor.request.get(BASE + eventsPath);
      assert.equal(auditEvents.status(), 200);
      const metadata = await auditEvents.json();
      assert.deepEqual(metadata.capabilities.sendModes, []);
      assert.ok(metadata.events.some(event => event.type === 'text'));
      assert.ok(metadata.events.every(event => event.data.text === undefined));
    } finally {
      await other.close();
      await auditor.close();
    }
    const after = await page.request.get(BASE + eventsPath);
    assert.deepEqual(await after.json(), await before.json());
    const localState = await page.evaluate(() => JSON.stringify({ local: { ...localStorage }, session: { ...sessionStorage } }));
    assert.ok(![CONVERSATION_FIRST, CONVERSATION_QUEUE, CONVERSATION_STEER, CONVERSATION_ERROR].some(input => localState.includes(input)));
    assert.deepEqual(errors, []);
    const observed = { sessionId: session.id, firstId, secondId, steerId: receipt.messageId, eventCount, failureId,
      unauthorizedRead: 403, unauthorizedWrite: 403, directRead: 403, publicFactsRead: 403,
      authorizedNoStore: true, auditorMetadataOnly: true, deniedRequestsChangedEvents: false };
    fs.writeFileSync(path.join(SHOTS, 'browser-project.json'), JSON.stringify(observed, null, 2) + '\n');
    console.log('✓ 正式入口的 Goal 绑定、队列后续轮、原轮插话、授权事件游标、失败提示、双主题及私有边界');
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
