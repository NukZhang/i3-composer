const assert = require('node:assert/strict');
const fs = require('node:fs');
const { chromium, request } = require('playwright');

const base = 'http://127.0.0.1:18797';
const project = 'il1o7n-demo';
const goalsPath = '/api/projects/' + project + '/goals';
const itemDecisionsPath = '/api/item-decisions';
const input = '请整理合成演示的验收口径。';
const reply = '本机 Docker 合成模型回复';

async function openPublicTimeline(context, credentials, signal) {
  const session = (await context.cookies(base)).find(cookie => cookie.name === 'i3_sess');
  assert.ok(session);
  const basic = Buffer.from(credentials.username + ':' + credentials.password).toString('base64');
  const response = await fetch(base + '/api/timeline/stream', {
    headers: { Authorization: 'Basic ' + basic, Cookie: session.name + '=' + session.value },
    signal: AbortSignal.any([signal, AbortSignal.timeout(60000)]),
  });
  assert.equal(response.status, 200);
  assert.match(response.headers.get('content-type'), /^text\/event-stream/);
  const hello = 'event: hello\ndata: {}';
  const keepalive = ': keepalive';
  const frames = [];
  let onFrame;
  const ended = (async () => {
    let buffer = '';
    for await (const chunk of response.body.pipeThrough(new TextDecoderStream())) {
      buffer += chunk;
      const split = buffer.split('\n\n');
      buffer = split.pop();
      for (const frame of split) {
        frames.push(frame);
        onFrame?.(frame);
      }
    }
    throw new Error('公开 SSE 提前关闭');
  })();
  // 浏览器流程较早失败时，finally 会关闭连接，不必等到 SSE 的收尾断言。
  ended.catch(() => {});
  const waitFor = expected => Promise.race([ended, new Promise(resolve => {
    onFrame = frame => { if (frame === expected) resolve(); };
  })]);
  await waitFor(hello);
  return async () => {
    // 私有回复已回读，继续等当前连接上的下一次心跳。
    await waitFor(keepalive);
    assert.ok(frames.every(frame => frame === hello || frame === keepalive), '公开 SSE 含非心跳事件');
    return { connectedBeforeGoal: true, heartbeatAfterReply: true, privateEvents: 0 };
  };
}

async function run() {
  const credentials = {
    username: 'demo', password: fs.readFileSync(0, 'utf8').trim(), origin: base,
  };
  const shots = process.env.SHOTS;
  const resume = process.argv[2] === 'resume';
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  const timelineAbort = new AbortController();
  try {
    const auth = { baseURL: base, httpCredentials: credentials };
    const context = await browser.newContext({ ...auth, viewport: { width: 1360, height: 850 } });
    const noSession = await request.newContext(auth);
    const page = await context.newPage();
    const external = new Set();
    const itemDecisionsStatuses = [];
    const itemDecisionsConsoleErrors = [];
    const liveStatuses = [];
    const liveConsoleErrors = [];
    const pageErrors = [];
    context.on('request', r => {
      if (new URL(r.url()).origin !== base) external.add(new URL(r.url()).origin);
    });
    page.on('response', response => {
      if (response.request().method() !== 'GET') return;
      const path = new URL(response.url()).pathname;
      if (path === itemDecisionsPath) itemDecisionsStatuses.push(response.status());
      if (path === '/api/live') liveStatuses.push(response.status());
    });
    page.on('console', message => {
      if (message.type() !== 'error' || !message.location().url.startsWith(base + '/api/')) return;
      const path = new URL(message.location().url).pathname;
      if (path === itemDecisionsPath) itemDecisionsConsoleErrors.push(message.text());
      if (path === '/api/live') liveConsoleErrors.push(message.text());
    });
    page.on('pageerror', error => pageErrors.push(error.message));
    const signed = page.waitForResponse(r => r.url() === base + '/api/role' && r.request().method() === 'POST');
    const workbench = await page.goto(base);
    assert.equal(workbench.status(), 200);
    const signResponse = await signed;
    assert.equal(signResponse.status(), 200);
    assert.equal((await signResponse.json()).signed, true);
    assert.equal((await signResponse.json()).role, 'BA');

    const link = page.getByRole('link', { name: '打开对话工作台' });
    await page.waitForFunction(() => document.querySelector('.conversation-link')?.search === '?project=il1o7n-demo');
    await page.getByText('本机合成对话演示', { exact: true }).first().waitFor();
    const itemDecisions = await context.request.get(itemDecisionsPath);
    assert.equal(itemDecisions.status(), 204);
    assert.equal((await itemDecisions.body()).length, 0);
    const unsignedItemDecisions = await fetch(base + itemDecisionsPath);
    assert.equal(unsignedItemDecisions.status, 401);
    const itemDecisionsPost = await context.request.post(itemDecisionsPath, { headers: { Origin: base }, data: {} });
    assert.equal(itemDecisionsPost.status(), 403);
    const checkPublicTimeline = resume ? null : await openPublicTimeline(context, credentials, timelineAbort.signal);
    let summary;
    if (resume) {
      await page.goto(base + fs.readFileSync(shots + '/session-path.txt', 'utf8'));
    } else {
      await link.click();
      const created = page.waitForResponse(r => r.url() === base + goalsPath && r.request().method() === 'POST');
      await page.getByRole('button', { name: '新建 Goal' }).click();
      const createdResponse = await created;
      assert.equal(createdResponse.status(), 201);
      summary = await createdResponse.json();
      assert.equal(summary.binding.projectId, project);
      const accepted = page.waitForResponse(r =>
        r.url() === base + '/api/dispatches/' + summary.binding.dispatchId + '/messages');
      await page.getByRole('textbox', { name: '发给 SuperAgent' }).fill(input);
      await page.getByRole('button', { name: '发送', exact: true }).click();
      assert.equal((await accepted).status(), 202);
    }
    const transcript = page.getByRole('region', { name: 'SuperAgent 转录' });
    await transcript.getByText(input, { exact: true }).waitFor();
    await transcript.getByText(reply, { exact: true }).waitFor();
    await page.reload();
    await transcript.getByText(reply, { exact: true }).waitFor();
    const current = new URL(page.url());
    const id = current.searchParams.get('session');
    if (summary) assert.equal(id, summary.id);
    const session = '/api/sessions/' + id;
    const events = session + '/events';
    const call = context.request;
    const projection = await call.get(session + '?project=' + project);
    assert.equal(projection.status(), 200);
    const persisted = await projection.json();
    assert.equal(persisted.id, id);
    assert.equal(persisted.turnCount, 1);
    assert.match(persisted.draftVersion, /^sha256:[0-9a-f]{64}$/);
    const version = page.locator('.agent-card code');
    assert.equal(await version.getAttribute('title'), persisted.draftVersion);
    assert.equal(await version.textContent(), persisted.draftVersion.slice(0, 19) + '…');
    const goal = (await (await call.get(goalsPath + '?session=' + id)).json()).goals[0];
    assert.equal(goal.id, persisted.binding.goalId);
    assert.equal(goal.conversationHref, current.pathname + current.search);
    const pageEvents = await call.get(events);
    assert.equal(pageEvents.status(), 200);
    assert.match(pageEvents.headers()['cache-control'], /private, no-store/);
    const history = await pageEvents.json();
    assert.equal(history.sessionId, id);
    assert.equal(history.dispatchId, persisted.binding.dispatchId);
    assert.deepEqual(history.events.filter(e => e.type === 'text').map(e => e.data.text), [input, reply]);

    const anonymous = await fetch(base);
    assert.equal(anonymous.status, 401);
    const noCookie = await noSession.get(events);
    assert.equal(noCookie.status(), 403);
    const wrongProject = await call.post('/api/projects/other/goals', {
      headers: { Origin: base }, data: { requestId: 'outside-scope' },
    });
    assert.equal(wrongProject.status(), 403);
    assert.equal((await wrongProject.json()).error, '权限不足');
    const crossOrigin = await call.post(goalsPath, {
      headers: { Origin: 'http://localhost:18797' }, data: { requestId: 'outside-origin' },
    });
    assert.equal(crossOrigin.status(), 403);
    const wrongRole = await call.post('/api/role', { headers: { Origin: base }, data: { role: 'PA' } });
    assert.equal(wrongRole.status(), 403);
    const injected = await call.get(events, { headers: {
      'X-I3-Session-Key': 'fixture-claimed-key', 'X-I3-Session-Principal': 'fixture-other', 'X-I3-Session-Role': 'SA',
    } });
    assert.equal(injected.status(), 200);
    assert.deepEqual(await injected.json(), history);
    const genericFacts = await call.get('/api/facts?pbc=' + encodeURIComponent('@session/' + id));
    assert.equal(genericFacts.status(), 403);
    assert.equal(external.size, 0);
    const publicTimeline = await checkPublicTimeline?.();
    assert.ok(itemDecisionsStatuses.length > 0, '工作台没有发出工作项决策 GET');
    assert.ok(itemDecisionsStatuses.every(status => status === 204));
    assert.deepEqual(itemDecisionsConsoleErrors, []);
    assert.deepEqual(pageErrors, []);

    if (!resume) {
      fs.writeFileSync(shots + '/session-path.txt', current.pathname + current.search, { mode: 0o600 });
      fs.writeFileSync(shots + '/draft-version.txt', persisted.draftVersion, { mode: 0o600 });
    } else {
      assert.equal(persisted.draftVersion, fs.readFileSync(shots + '/draft-version.txt', 'utf8'));
    }
    await page.screenshot({ path: shots + '/conversation.png', maskColor: '#505761',
      mask: [page.locator('.binding-details code').nth(1), page.locator('.binding-details code').nth(2)] });
    console.log(JSON.stringify({
      role: 'BA', project, ...(resume ? { restored: true } : { goalCreated: 201, messageAccepted: 202 }),
      sameSessionAndDispatch: true, persistedTurns: 1, privateEvents: 200, responseMarkedSynthetic: true,
      workbench: workbench.status(), pageErrors: pageErrors.length,
      itemDecisions: {
        authorized: itemDecisions.status(), bodyBytes: 0, anonymous: unsignedItemDecisions.status,
        post: itemDecisionsPost.status(), pageStatuses: itemDecisionsStatuses, consoleErrors: itemDecisionsConsoleErrors.length,
      },
      live: { pageStatuses: liveStatuses, consoleErrors: liveConsoleErrors.length },
      draftVersion: persisted.draftVersion, draftVersionMatchesUI: true, publicTimeline,
      anonymous: 401, missingSignedCookie: 403, wrongProject: 403, wrongRole: 403, crossOrigin: 403,
      clientIdentityHeadersDiscarded: true, genericFacts: 403, externalBrowserOrigins: 0,
    }, null, 2));
  } finally {
    timelineAbort.abort();
    await browser.close();
  }
}

run().catch(err => { console.error(err); process.exitCode = 1; });
