// 使用隔离试点的可信合成网关，浏览器不拦截任何业务请求。
const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const { BASE, SHOTS, CHROMIUM_PATH, GOAL_OWNER_AUTH, GOAL_OTHER_AUTH } = process.env;
const project = 'p1';
const unit = 'fee';
const title = '核对账单金额';
const intent = '想优化一下账单，先讨论要解决的问题。';

async function json(response, status) {
  const body = await response.text();
  assert.equal(response.status(), status, body);
  return JSON.parse(body);
}

(async () => {
  assert.ok(BASE && new URL(BASE).hostname === '127.0.0.1' && SHOTS && GOAL_OWNER_AUTH && GOAL_OTHER_AUTH);
  await requirePubsub(BASE);
  fs.mkdirSync(SHOTS, { recursive: true });
  const browser = await chromium.launch({ executablePath: CHROMIUM_PATH });
  try {
    const owner = await browser.newContext({ viewport: { width: 1440, height: 900 }, extraHTTPHeaders: { Authorization: GOAL_OWNER_AUTH } });
    const other = await browser.newContext({ extraHTTPHeaders: { Authorization: GOAL_OTHER_AUTH } });
    const guest = await browser.newContext();
    for (const ctx of [owner, other]) await json(await ctx.request.post(BASE + '/api/role', { data: { role: 'BA' } }), 200);
    const page = await owner.newPage();
    const errors = [];
    page.on('pageerror', error => errors.push(error.message));
    page.on('console', msg => {
      if (msg.type() === 'error' && /Error:/.test(msg.text())) errors.push(msg.text());
    });
    const get = route => owner.request.get(BASE + route);
    const facts = async () => (await json(await get('/api/facts?pbc=' + unit), 200)).facts;
    const creationCount = rows => rows.filter(f => f.type === 'item.created').length;
    const before = creationCount(await facts());
    assert.ok(before > 0, '需要完成初始化的新演示环境');
    // 工作台默认落在看板，「新建 Goal」在对话视图里，带 view=chat 进入。
    await page.goto(BASE + '/conversation?' + new URLSearchParams({ project, view: 'chat' }));
    const create = page.waitForResponse(r => new URL(r.url()).pathname.endsWith('/goals') && r.request().method() === 'POST');
    await page.getByRole('button', { name: '新建 Goal' }).click();
    const session = await json(await create, 201);
    const { dispatchId, goalId } = session.binding;
    const goals = `/api/projects/${project}/goals`;
    const materialize = `${goals}/${session.id}/backlog`;
    const read = `${goals}?session=${session.id}`;
    const post = (ctx, route, data) => ctx.request.post(BASE + route, { data });
    const byGoal = async () => (await json(await get(read), 200)).goals[0];
    const goalCard = page.getByRole('region', { name: 'Goal 交付需求' });
    await page.getByRole('textbox', { name: '发给 SuperAgent' }).fill(intent);
    const message = page.waitForResponse(r => new URL(r.url()).pathname.endsWith('/messages'));
    await page.getByRole('button', { name: '发送', exact: true }).click();
    await json(await message, 202);
    await page.getByRole('region', { name: 'SuperAgent 转录' }).locator('.event-message:not(.human)').waitFor();
    await goalCard.getByText('尚未创建需求。', { exact: true }).waitFor();
    const initial = await byGoal();
    assert.equal(initial.id, goalId);
    assert.equal(initial.item, undefined);
    assert.equal(creationCount(await facts()), before);
    await page.screenshot({ path: path.join(SHOTS, '01-goal-only.png'), animations: 'disabled' });

    const input = { unitId: unit, dispatchId, title, accept: ['当打开账单则显示金额'], data: ['fee.bill.amount'],
      acceptBy: '业务验收', complyBy: '合规审查' };
    for (const [ctx, route, data] of [
      [guest, materialize, input], [other, materialize, input],
      [owner, materialize.replace('/p1/', '/other-project/'), input],
      [owner, materialize, { ...input, unitId: 'other-project-unit' }],
      [owner, materialize, { ...input, dispatchId: 'super-other' }],
    ]) await json(await post(ctx, route, data), 403);
    assert.equal(creationCount(await facts()), before);

    await goalCard.getByRole('button', { name: '确认需求意图' }).click();
    await goalCard.getByLabel('交付单元').selectOption(unit);
    await goalCard.getByLabel('需求标题').fill(input.title);
    await goalCard.getByLabel('验收口径').fill('先优化一下');
    await goalCard.getByLabel('数据范围').fill(input.data[0]);
    await goalCard.getByLabel('验收人', { exact: true }).fill(input.acceptBy);
    await goalCard.getByLabel('合规背责人').fill(input.complyBy);
    await goalCard.getByRole('button', { name: '确认并创建需求' }).click();
    await goalCard.getByRole('alert').getByText('请补齐建单所需信息').waitFor();
    assert.equal(creationCount(await facts()), before);
    await page.screenshot({ path: path.join(SHOTS, '02-clarification.png'), animations: 'disabled' });
    await goalCard.getByLabel('验收口径').fill(input.accept[0]);
    const created = page.waitForResponse(r => new URL(r.url()).pathname === materialize && r.request().method() === 'POST');
    await goalCard.getByRole('button', { name: '确认并创建需求' }).click();
    const { id } = await json(await created, 201);
    const retry = await Promise.all(Array.from({ length: 5 }, async () => json(await post(owner, materialize, input), 200)));
    assert.deepEqual(retry.map(r => r.id), Array(5).fill(id));
    assert.equal(creationCount(await facts()), before + 1);
    await goalCard.getByRole('link', { name: `查看需求 ${id}` }).click();
    const detail = `/api/items/${id}?pbc=${unit}`;
    const backlink = page.getByRole('link', { name: '在对话台继续', exact: true });
    await backlink.waitFor();
    const itemBefore = await json(await get(detail), 200);
    assert.equal(itemBefore.status.phaseText, '待领取');
    assert.equal(itemBefore.facts.filter(f => f.type === 'item.created').length, 1);
    assert.equal(new URL(BASE + itemBefore.conversationHref).searchParams.get('session'), session.id);
    const publicItem = await json(await other.request.get(BASE + detail), 200);
    assert.equal(publicItem.conversationHref, undefined);
    assert.ok(!JSON.stringify(publicItem).includes(session.id));
    assert.ok(!JSON.stringify(publicItem).includes(intent));
    assert.equal((await other.request.get(BASE + read)).status(), 403);
    await page.screenshot({ path: path.join(SHOTS, '03-item-backlink.png'), animations: 'disabled' });

    await backlink.click();
    assert.equal(new URL(page.url()).searchParams.get('session'), session.id);
    await goalCard.getByRole('link', { name: `查看需求 ${id}` }).waitFor();
    const decisionPath = `/api/dispatches/${dispatchId}/decisions`;
    const evidence = itemBefore.facts.find(f => f.type === 'item.created');
    const digest = 'sha256:' + crypto.createHash('sha256').update(JSON.stringify(evidence)).digest('hex');
    const decision = await json(await post(owner, decisionPath, {
      id: 'goal-acceptance', level: 'L2', question: '是否采用这版验收口径', evidence: [{ kind: 'check', id: 'item-created', digest }],
    }), 201);
    assert.equal(decision.decision.state, 'waiting');
    const running = await json(await post(owner, `/api/items/${id}/run?pbc=${unit}`, {}), 202);
    assert.ok(running.instance);
    await page.goto(BASE + '/');
    const projectRow = page.locator(`.sidebar [data-proj="${project}"]`);
    await projectRow.waitFor();
    await projectRow.click();
    const overview = page.getByRole('region', { name: '项目 Goal' });
    const row = overview.getByRole('listitem').filter({ hasText: title });
    await row.getByText('待拍板 1', { exact: true }).waitFor();
    await row.getByText('活跃作业 0', { exact: true }).waitFor();
    let currentItem;
    for (let i = 0; i < 120; i++) {
      currentItem = await json(await get(detail), 200);
      if (currentItem.facts.some(f => f.type === 'item.waiting')) break;
      await new Promise(resolve => setTimeout(resolve, 500));
    }
    assert.ok(currentItem.facts.some(f => f.type === 'item.waiting'));
    const current = await byGoal();
    assert.equal(current.item.progress, currentItem.status.phaseText);
    assert.equal(current.item.node, currentItem.status.node);
    assert.ok(currentItem.facts.some(f => f.type === 'item.run.started'));
    assert.notEqual(current.item.node, itemBefore.status.node);
    await row.getByText(`${current.item.progress} · ${current.item.node}`, { exact: true }).waitFor();
    await page.screenshot({ path: path.join(SHOTS, '04-project-goal.png'), animations: 'disabled' });
    const resolved = await json(await post(owner, decisionPath + '/goal-acceptance/resolve', { resolution: 'approved', reason: '已核对' }), 200);
    assert.equal(resolved.decision.state, 'resolved');
    await row.getByText('待拍板 0', { exact: true }).waitFor();
    const final = await byGoal();
    await row.getByRole('link', { name: title }).click();
    assert.equal(new URL(page.url()).searchParams.get('session'), session.id);
    assert.deepEqual(errors, []);
    // 证据只保存展示结论、公开工作项事实类型和计数。省略私有标识及转录。
    fs.writeFileSync(path.join(SHOTS, 'facts.json'), JSON.stringify({
      item: id, beforeCreates: before, afterCreates: creationCount(await facts()),
      beforeRun: itemBefore.status.phaseText, progress: current.item.progress, node: current.item.node,
      itemFacts: currentItem.facts.map(({ seq, type, actor }) => ({ seq, type, actor })),
      pendingDecisions: [initial.pendingDecisions, current.pendingDecisions, final.pendingDecisions],
    }, null, 2) + '\n');
    console.log('PASS Goal、需求池建单与重放、权限、双向跳转、交付与拍板投影');
  } finally {
    await browser.close();
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
