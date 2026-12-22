// 真实后端隔离验收（Gitee #IL4SYR）：
// 在独立干净的 i3-composer 实例上验证新建单元表单的项目切换隔离、同项目刷新保留、
// 取消重开、A→B→A 往返、旧请求异步返回隔离，以及真实 API 请求、账本事实与项目归属。
//
// 运行方式：
//   BASE=http://127.0.0.1:<port> RUN_TAG=<tag> CHROMIUM_PATH=... node web/e2e/acceptance_unit_draft_project_scope.cjs
const assert = require('node:assert/strict');
const { chromium } = require(process.env.PLAYWRIGHT_PATH || 'playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE;
const rawTag = (process.env.RUN_TAG || String(Date.now())).toLowerCase().replace(/[^a-z0-9]/g, '');
const runTag = (rawTag.slice(-6) || 'il4syr');

function deferred() {
  let resolve;
  const promise = new Promise(done => { resolve = done; });
  return { promise, resolve };
}

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  await requirePubsub(base);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  const activeDelays = [];
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(30000);
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    async function apiReq(path, expectedStatus, data) {
      const resp = data === undefined
        ? await page.request.get(path)
        : await page.request.post(path, { data });
      const body = await resp.json();
      assert.equal(resp.status(), expectedStatus, `${path} => HTTP ${resp.status()} ${JSON.stringify(body)}`);
      return body;
    }

    // 1. 准备两个干净隔离项目（A、B）并读取可用的交付 Agent 产物。
    await apiReq('/api/role', 200, { role: 'PA' });
    const projA = await apiReq('/api/projects', 201, { name: '草稿隔离甲-' + runTag });
    const projB = await apiReq('/api/projects', 201, { name: '草稿隔离乙-' + runTag });
    const agentsRes = await apiReq('/api/agents', 200);
    const productAgent = (agentsRes.agents || []).find(a => a.product);
    assert.ok(productAgent, '演示环境必须包含至少一个可交付的 Agent 产物');

    // 给项目 A 预建一个种子单元，使 A 走「新建单元」入口、空项目 B 走「手动新建」入口。
    const seedId = 'sa-' + runTag;
    await apiReq('/api/units', 201, { id: seedId, name: '甲基线单元', kind: 'pbc', proj: projA.id });
    const { facts: beforeFacts } = await apiReq('/api/facts?pbc=units&limit=200', 200);
    const baselineSeq = beforeFacts.reduce((m, f) => Math.max(m, f.seq || 0), 0);

    // 监听浏览器发往真实后端的所有 POST /api/units 请求与响应。
    const unitPosts = [];
    let holdNextPost = null;
    await page.route('**/api/units', async route => {
      const req = route.request();
      if (req.method() !== 'POST') return route.continue();
      const payload = req.postDataJSON();
      unitPosts.push(payload);
      const delay = holdNextPost;
      holdNextPost = null;
      if (!delay) return route.continue();
      const response = await route.fetch();
      delay.ready.resolve(response.status());
      await delay.release.promise;
      return route.fulfill({ response });
    });

    const name = page.locator('#new-unit-name');
    const id = page.locator('#new-unit-id');
    const responsibility = page.locator('#new-pbc-responsibility');
    const profile = page.locator('#pbc-profile');
    const form = page.locator('.card').filter({ has: name });
    const kind = form.locator('select').first();
    const agent = form.locator('select').last();
    const createBtn = form.getByRole('button', { name: '创建', exact: true });
    const cancelBtn = form.getByRole('button', { name: '取消', exact: true });

    async function switchTo(proj) {
      await page.locator(`[data-proj="${proj.id}"]`).first().click();
      await page.waitForURL(url => url.searchParams.get('project') === proj.id);
      assert.equal(await name.count(), 0, '切换项目必须立即关闭新建单元表单');
    }

    async function openBlank(proj, emptyProject = false) {
      const btnName = emptyProject ? '手动新建' : '新建单元';
      await page.getByRole('button', { name: btnName }).click();
      await form.getByText(`挂在项目「${proj.name}」下`, { exact: true }).waitFor();
      assert.deepEqual(
        await Promise.all([id, name, kind, responsibility, profile].map(x => x.inputValue())),
        ['', '', 'pbc', '', ''],
      );
      await kind.selectOption('agent');
      assert.equal(await agent.inputValue(), '');
      await kind.selectOption('pbc');
    }

    await page.goto(`/?view=projects&project=${encodeURIComponent(projA.id)}`, { waitUntil: 'domcontentloaded' });
    await page.locator(`[data-proj="${projA.id}"]`).first().waitFor();
    await switchTo(projA);

    // 2. 在 A 填写 PBC 草稿后切到 B（含 DOM 未刷新前的同步点击旧创建按钮）-> 关闭且 0 请求 -> B 打开全初始值。
    await openBlank(projA, false);
    await id.fill('leak-a-' + runTag);
    await name.fill('甲草稿不应落到乙');
    await responsibility.fill('仅属于甲的职责');
    await profile.selectOption('material-inbound');
    await createBtn.evaluate((button, targetId) => {
      document.querySelector(`[data-proj="${targetId}"]`).click();
      button.click();
    }, projB.id);
    await page.waitForURL(url => url.searchParams.get('project') === projB.id);
    assert.equal(await name.count(), 0);
    assert.deepEqual(unitPosts, [], '切换项目绝不能发出 POST /api/units');
    console.log('PASS 真实后端：A 填写 PBC 草稿切 B 立即关闭且 0 请求');

    // 3. 在 B 打开新建表单（空项目「手动新建」）核对 6 字段全初始值；同项目正常刷新保留输入；取消重开清零。
    await openBlank(projB, true);
    await id.fill('keep-b-' + runTag);
    await name.fill('乙同项目刷新保留');
    await responsibility.fill('乙职责保留');
    await profile.selectOption('material-inbound');
    const roleResp = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/role');
    await page.locator('.rolebtn', { hasText: 'PA' }).click();
    assert.equal((await roleResp).status(), 200);
    await page.waitForTimeout(150);
    assert.deepEqual(
      await Promise.all([id, name, kind, responsibility, profile].map(x => x.inputValue())),
      ['keep-b-' + runTag, '乙同项目刷新保留', 'pbc', '乙职责保留', 'material-inbound'],
    );
    await cancelBtn.click();
    await openBlank(projB, true);
    console.log('PASS 真实后端：B 初始值清空、同项目刷新保留输入、取消重开清零');

    // 4. B 主动新建 PBC 单元（并模拟连点创建按钮），验证仅发一次请求且真实落库归属 B，不含 A 草稿。
    const bPbcId = 'bp-' + runTag;
    await id.fill(bPbcId);
    await name.fill('乙真实服务');
    await responsibility.fill('乙服务职责');
    await profile.selectOption('material-inbound');
    const bCreatedResp = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/units');
    await createBtn.evaluate(btn => { btn.click(); btn.click(); });
    assert.equal((await bCreatedResp).status(), 201);
    await name.waitFor({ state: 'detached' });
    await page.locator('main').getByText('乙真实服务', { exact: false }).first().waitFor();
    assert.equal(unitPosts.length, 1);
    assert.equal(unitPosts[0].proj, projB.id);
    assert.equal(unitPosts[0].id, bPbcId);
    console.log('PASS 真实后端：B 主动新建仅发 1 次请求并成功落库到 B');

    // 5. A 填写 Agent 草稿 -> 切 B -> 再回 A（A→B→A 往返），验证草稿清空；随后在 A 创建 Agent 单元真实归属 A。
    await switchTo(projA);
    await openBlank(projA, false);
    await id.fill('ag-leak-' + runTag);
    await name.fill('甲Agent草稿');
    await kind.selectOption('agent');
    await agent.selectOption(productAgent.id);
    await switchTo(projB);
    await switchTo(projA);
    await openBlank(projA, false);
    const aAgentId = 'aa-' + runTag;
    await id.fill(aAgentId);
    await name.fill('甲真实助手');
    await kind.selectOption('agent');
    await agent.selectOption(productAgent.id);
    const aAgentResp = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/units');
    await createBtn.evaluate(btn => { btn.click(); btn.click(); });
    assert.equal((await aAgentResp).status(), 201);
    await name.waitFor({ state: 'detached' });
    await page.locator('main').getByText('甲真实助手', { exact: false }).first().waitFor();
    assert.equal(unitPosts.length, 2);
    assert.equal(unitPosts[1].proj, projA.id);
    assert.equal(unitPosts[1].kind, 'agent');
    assert.equal(unitPosts[1].agentId, productAgent.id);
    console.log('PASS 真实后端：A→B→A 往返重置并成功在 A 创建 Agent 单元');

    // 6. 真实后端延迟回执竞态：A 发起创建后未返回即切 B 并打开填新表单，A 的旧回执返回后不关闭/改写 B 表单，B 提交后各自落对项目。
    await openBlank(projA, false);
    const aSlowId = 'as-' + runTag;
    await id.fill(aSlowId);
    await name.fill('甲慢回执服务');
    await responsibility.fill('甲慢回执职责');
    const delay = { ready: deferred(), release: deferred() };
    activeDelays.push(delay);
    holdNextPost = delay;
    await createBtn.click();
    assert.equal(await delay.ready.promise, 201, '旧请求已真实在后端创建成功，等待放行响应');

    await switchTo(projB);
    await openBlank(projB, false);
    const bAfterSlowId = 'bs-' + runTag;
    await id.fill(bAfterSlowId);
    await name.fill('乙并行新服务');
    await responsibility.fill('乙并行职责');

    const slowDelivered = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/units');
    delay.release.resolve();
    assert.equal((await slowDelivered).status(), 201);
    await page.waitForTimeout(250);

    // 验证旧请求回执触发 refresh 后，B 的新表单仍打开、内容未改写、提交按钮可用。
    assert.deepEqual(
      await Promise.all([id, name, kind, responsibility, profile].map(x => x.inputValue())),
      [bAfterSlowId, '乙并行新服务', 'pbc', '乙并行职责', ''],
    );
    assert.equal(await createBtn.isEnabled(), true);

    const bAfterResp = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/units');
    await createBtn.click();
    assert.equal((await bAfterResp).status(), 201);
    await name.waitFor({ state: 'detached' });
    await page.locator('main').getByText('乙并行新服务', { exact: false }).first().waitFor();
    console.log('PASS 真实后端：旧请求异步回执不关闭不改写 B 新表单，双方均正常提交');

    // 7. 核对真实后端 /api/units 投影与 /api/facts?pbc=units 账本事实，确认零串项目、零草稿泄漏。
    const { units } = await apiReq('/api/units', 200);
    const byId = new Map(units.map(u => [u.id, u]));
    assert.equal(byId.has('leak-a-' + runTag), false, 'A 的未提交草稿绝不能出现在后端单元列表中');
    assert.equal(byId.has('keep-b-' + runTag), false, 'B 取消的草稿绝不能出现在后端单元列表中');
    assert.equal(byId.has('ag-leak-' + runTag), false, 'A 切走丢弃的 Agent 草稿绝不能出现在后端单元列表中');

    assert.equal(byId.get(bPbcId)?.proj, projB.id);
    assert.equal(byId.get(bPbcId)?.name, '乙真实服务');
    assert.equal(byId.get(bPbcId)?.profile, 'material-inbound');
    assert.equal(byId.get(bPbcId)?.responsibility, '乙服务职责');
    assert.equal(byId.get(bPbcId)?.agentId || '', '');

    assert.equal(byId.get(aAgentId)?.proj, projA.id);
    assert.equal(byId.get(aAgentId)?.kind, 'agent');
    assert.equal(byId.get(aAgentId)?.agentId, productAgent.id);

    assert.equal(byId.get(aSlowId)?.proj, projA.id);
    assert.equal(byId.get(bAfterSlowId)?.proj, projB.id);

    const { facts: afterFacts } = await apiReq('/api/facts?pbc=units&limit=200', 200);
    const createdFacts = afterFacts.filter(f => f.type === 'unit.created' && f.seq > baselineSeq);
    assert.equal(createdFacts.length, 4, '账本应精确新增 4 条 unit.created 事实');
    const factMap = new Map(createdFacts.map(f => [f.payload.id, f.payload]));
    assert.equal(factMap.get(bPbcId)?.proj, projB.id);
    assert.equal(factMap.get(bPbcId)?.agentId || '', '');
    assert.equal(factMap.get(aAgentId)?.proj, projA.id);
    assert.equal(factMap.get(aAgentId)?.agentId, productAgent.id);
    assert.equal(factMap.get(aSlowId)?.proj, projA.id);
    assert.equal(factMap.get(bAfterSlowId)?.proj, projB.id);
    assert.deepEqual(pageErrors, []);

    console.log('PASS 真实后端账本与投影核对完成', JSON.stringify({
      projA: projA.id,
      projB: projB.id,
      posts: unitPosts.map(p => ({ id: p.id, proj: p.proj, kind: p.kind })),
      createdFacts: createdFacts.map(f => ({ seq: f.seq, id: f.payload.id, proj: f.payload.proj, kind: f.payload.kind })),
    }));
  } finally {
    for (const d of activeDelays) d.release.resolve();
    await browser.close();
  }
}

main().catch(err => {
  console.error('FATAL', err);
  process.exitCode = 1;
});
