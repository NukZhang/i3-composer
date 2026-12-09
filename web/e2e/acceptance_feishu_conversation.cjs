// 此夹具模拟网关已经验证操作者后的调用，输出只留在本地证据中。
const assert = require('node:assert/strict');
const { createHash } = require('node:crypto');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { chromium } = require('playwright');

const { BASE, SHOTS, CHROMIUM_PATH, RUN_TAG, FEISHU_FIXTURE_KEY_FILE } = process.env;
const subject = 'il1byt-fixture-owner';
const identities = {
  'Fixture author': { subject, role: 'BA' },
  'Fixture auditor': { subject, role: 'SA' },
  'Fixture other': { subject: 'il1byt-fixture-other', role: 'BA' },
};
const digest = 'sha256:' + createHash('sha256').update('IL1BYT local fixture').digest('hex');
const reply = '仅本地合成的 SuperAgent 回答';

async function startGateway(upstream) {
  const key = fs.readFileSync(FEISHU_FIXTURE_KEY_FILE, 'utf8').trim();
  assert.ok(key.startsWith('il1byt-local-only-') && key.length >= 32, '须使用本轮合成网关凭据');
  const server = http.createServer((req, res) => {
    const headers = Object.fromEntries(Object.entries(req.headers)
      .filter(([name]) => name !== 'authorization' && !name.startsWith('x-i3-session-')));
    const identity = Object.hasOwn(identities, req.headers.authorization) && identities[req.headers.authorization];
    if (identity) {
      headers['x-i3-session-key'] = key;
      headers['x-i3-session-principal'] = identity.subject;
      headers['x-i3-session-role'] = identity.role;
    }
    const target = http.request(upstream, { method: req.method, path: req.url, headers }, result => {
      res.writeHead(result.statusCode, result.headers);
      result.pipe(res);
    });
    target.on('error', () => {
      if (!res.headersSent) res.writeHead(502);
      res.end();
    });
    req.on('aborted', () => target.destroy());
    res.on('close', () => {
      if (!res.writableEnded) target.destroy();
    });
    req.pipe(target);
  });
  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', resolve);
  });
  return server;
}

function renderEvent(event, projection) {
  const { data, type } = event;
  // 夹具逐类选字段，校验网关仅凭私有 API 投影即可降级。
  switch (type) {
    case 'text':
      return data.speaker === 'superagent' && data.text ? { type, text: data.text } : null;
    case 'tool':
      return { type, name: data.name, state: data.state };
    case 'artifact':
      return { type, kind: data.kind, digest: data.digest };
    case 'decision': {
      const record = projection.decisions.find(decision => decision.id === data.decisionId);
      const actionable = data.level === 'L2' && data.state === 'requested' &&
        projection.canResolve && record?.blocking === true;
      return { type, id: data.decisionId, level: data.level, state: data.state, actionable };
    }
    case 'error':
      return { type, code: data.code, unknown: event.unknown === true };
    case 'progress':
    default:
      return null;
  }
}

async function expectStatus(response, status) {
  const text = await response.text();
  assert.equal(response.status(), status, text);
  return JSON.parse(text);
}

async function readEvents(client, url, after = '') {
  const events = [];
  for (let i = 0; i < 30; i++) {
    const query = new URLSearchParams({ limit: '2', after });
    const page = await expectStatus(await client.get(url + '?' + query), 200);
    events.push(...page.events);
    after = page.nextCursor;
    if (!page.hasMore) return { events, cursor: after };
  }
  throw new Error('合成会话事件游标未到达末页');
}

async function settledEvents(client, url) {
  for (let i = 0; i < 50; i++) {
    const page = await readEvents(client, url);
    if (page.events.some(event => event.type === 'error')) return page;
    await delay(200);
  }
  throw new Error('未收到合成失败轮次的事件');
}

async function run(browser, gatewayURL) {
  const context = async (authorization, role) => {
    const ctx = await browser.newContext({
      viewport: { width: 1440, height: 960 },
      extraHTTPHeaders: authorization ? { Authorization: authorization } : {},
    });
    if (role) await expectStatus(await ctx.request.post(gatewayURL + '/api/role', { data: { role } }), 200);
    return ctx;
  };
  const author = (await context('Fixture author', 'BA')).request;
  const auditor = (await context('Fixture auditor', 'SA')).request;
  const other = (await context('Fixture other', 'BA')).request;
  const unsigned = (await context('Fixture author')).request;
  const mismatched = (await context('Fixture author', 'DA')).request;
  const unmapped = (await context('Fixture unknown', 'BA')).request;
  const projectID = 'p1';
  const root = gatewayURL + '/api';
  const goals = root + '/projects/' + projectID + '/goals';
  const requestId = 'il1byt-' + RUN_TAG;
  const createGoal = (client, target = goals) => client.post(target, { data: { requestId } });

  for (const client of [unsigned, mismatched, unmapped, auditor]) {
    assert.equal((await createGoal(client)).status(), 403);
  }
  assert.equal((await createGoal(author, root + '/projects/invalid-project/goals')).status(), 403);
  const session = await expectStatus(await createGoal(author), 201);
  assert.deepEqual(await expectStatus(await createGoal(author), 200), session);
  const sibling = await expectStatus(await author.post(goals, { data: { requestId: requestId + '-sibling' } }), 201);

  const dispatch = root + '/dispatches/' + session.binding.dispatchId;
  const messages = dispatch + '/messages';
  const prompt = { messageId: 'fixture-message', text: 'IL1BYT 合成私有提问' };
  assert.equal((await auditor.post(messages, { data: prompt })).status(), 403);
  assert.equal((await other.post(messages, { data: prompt })).status(), 403);
  assert.equal((await author.post(root + '/dispatches/worker-fixture/messages', { data: prompt })).status(), 403);
  const receipt = await expectStatus(await author.post(messages, { data: prompt }), 202);
  assert.deepEqual(await expectStatus(await author.post(messages, { data: prompt }), 202), receipt);
  const changed = await expectStatus(await author.post(messages, { data: { ...prompt, text: '替换旧输入' } }), 409);
  assert.equal(changed.code, 'SESSION_MESSAGE_ID_CONFLICT');
  await expectStatus(await author.post(messages, { data: { messageId: 'fixture-error', text: 'fixture trigger unknown' } }), 202);

  const endpoint = dispatch + '/decisions';
  const record = { id: 'IL1BYT-decision', level: 'L2', question: '合成验收：确认 i3 决策',
    evidence: [{ id: 'il1byt-local', kind: 'check', digest }] };
  await expectStatus(await author.post(endpoint, { data: record }), 201);
  await expectStatus(await author.post(root + '/dispatches/' + sibling.binding.dispatchId + '/decisions', { data: record }), 201);
  const l1 = { ...record, id: 'IL1BYT-inform', level: 'L1' };
  await expectStatus(await author.post(endpoint, { data: l1 }), 201);
  const eventsURL = root + '/sessions/' + session.id + '/events';
  assert.equal((await other.get(eventsURL)).status(), 403);
  assert.equal((await other.get(endpoint)).status(), 403);
  const authorEvents = await settledEvents(author, eventsURL);
  const auditorEvents = await readEvents(auditor, eventsURL);
  assert.deepEqual(auditorEvents.events.map(event => event.id), authorEvents.events.map(event => event.id));
  assert.deepEqual(await readEvents(author, eventsURL, authorEvents.cursor), { events: [], cursor: authorEvents.cursor });
  assert.equal(authorEvents.events.filter(event => event.type === 'progress').length, 2);
  assert.equal(auditorEvents.events.filter(event => event.type === 'text' && 'text' in event.data).length, 0);
  assert.equal(authorEvents.events.filter(event => event.type === 'text' && event.data.text === prompt.text).length, 1);
  assert.equal(authorEvents.events.filter(event => event.type === 'text' && event.data.text === reply).length, 1);
  const projection = await expectStatus(await auditor.get(endpoint), 200);
  const render = events => events.map(event => renderEvent(event, projection)).filter(Boolean);
  const summaryFixtures = [
    { type: 'tool', data: { evidenceId: 'synthetic-tool', name: 'verification', state: 'completed', raw: 'private raw output' } },
    { type: 'artifact', data: { artifactId: 'synthetic-artifact', kind: 'report', digest, raw: 'private artifact body' } },
  ];
  const authorOutput = render(authorEvents.events);
  const auditorOutput = render(auditorEvents.events);
  const summaryOutput = render(summaryFixtures);
  assert.deepEqual(summaryOutput, [
    { type: 'tool', name: 'verification', state: 'completed' },
    { type: 'artifact', kind: 'report', digest },
  ]);
  assert.deepEqual(authorOutput.filter(event => event.type === 'text'), [{ type: 'text', text: reply }]);
  assert.equal(auditorOutput.some(event => event.type === 'text'), false);
  assert.ok(authorOutput.concat(auditorOutput).every(event => event.type !== 'progress'));
  assert.ok(auditorOutput.some(event => event.type === 'error' && event.unknown && event.code === 'SESSION_DRAFT_FAILED'));
  assert.deepEqual(auditorOutput.filter(event => event.type === 'decision').map(event => [event.id, event.actionable]),
    [[record.id, true], [l1.id, false]]);
  console.log('PASS 合成网关发起、同 ID 重试、项目和主体隔离、Worker 只读，六类事件按授权降级且进度静默。');

  const browserContext = await context('Fixture auditor', 'SA');
  const conversation = await browserContext.newPage();
  const notify = await browserContext.newPage();
  const query = new URLSearchParams({ project: projectID, session: session.id });
  await conversation.goto(gatewayURL + '/conversation?' + query);
  await notify.goto(gatewayURL);
  await notify.locator('.trow').filter({ hasText: '通知中心' }).click();
  const waiting = conversation.locator('[data-decision="' + record.id + '"]');
  const todo = goal => notify.locator('[data-decision="' + record.id + '"][data-session="' + goal.id + '"]');
  await waiting.getByText('待拍板', { exact: true }).waitFor();
  await todo(session).waitFor();
  await todo(sibling).waitFor();
  await notify.bringToFront();
  await conversation.screenshot({ path: path.join(SHOTS, '01-waiting.png') });

  const decision = { resolution: 'approved', reason: '本地合成客户端提交的结论' };
  const resolve = endpoint + '/' + record.id + '/resolve';
  for (const client of [other, unsigned, mismatched]) {
    assert.equal((await client.post(resolve, { data: decision })).status(), 403);
  }
  assert.deepEqual(await expectStatus(await auditor.get(endpoint), 200), projection);
  const accepted = await expectStatus(await auditor.post(resolve, { data: decision }), 200);
  assert.equal(accepted.decision.by, 'SA');
  assert.equal(accepted.decision.resolution, decision.resolution);
  assert.equal(accepted.decision.reason, decision.reason);
  for (const payload of [decision, { ...decision, resolution: 'rejected' }]) {
    assert.equal((await expectStatus(await auditor.post(resolve, { data: payload }), 409)).code, 'DECISION_CLOSED');
  }
  const after = await expectStatus(await auditor.get(endpoint), 200);
  assert.deepEqual(after.decisions.find(item => item.id === record.id), accepted.decision);
  const updatedEvents = (await readEvents(auditor, eventsURL, auditorEvents.cursor)).events;
  assert.equal(updatedEvents.length, 1);
  assert.deepEqual(renderEvent(updatedEvents[0], after), {
    type: 'decision', id: record.id, level: 'L2', state: 'resolved', actionable: false,
  });
  await waiting.getByText('批准 · SA · ' + decision.reason, { exact: true }).waitFor();
  await todo(session).waitFor({ state: 'detached' });
  assert.equal(await todo(sibling).count(), 1);
  await conversation.screenshot({ path: path.join(SHOTS, '02-conversation-synced.png') });
  await notify.screenshot({ path: path.join(SHOTS, '03-notify-synced.png') });
  const evidence = { sessionId: session.id, siblingId: sibling.id, authorOutput, auditorOutput,
    summaryOutput, after: accepted.decision, decisionEventsAfterResolve: updatedEvents.length };
  fs.writeFileSync(path.join(SHOTS, 'synthetic-evidence.json'), JSON.stringify(evidence, null, 2) + '\n');
  console.log('PASS 合成客户端拍板后，已打开的网页与通知中心同步，重复与冲突请求只见一条结论，同号会话保留待办。');
}

(async () => {
  const upstream = new URL(BASE);
  assert.equal(upstream.protocol, 'http:');
  assert.equal(upstream.hostname, '127.0.0.1');
  assert.ok(upstream.port && SHOTS && FEISHU_FIXTURE_KEY_FILE && /^[a-zA-Z0-9_-]{1,32}$/.test(RUN_TAG));
  fs.mkdirSync(SHOTS, { recursive: true });
  const server = await startGateway(upstream);
  try {
    const browser = await chromium.launch({ executablePath: CHROMIUM_PATH });
    try {
      await run(browser, 'http://127.0.0.1:' + server.address().port);
    } finally {
      await browser.close();
    }
  } finally {
    server.close();
    server.closeAllConnections();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
