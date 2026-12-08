// 用配置真实 Dapr 的隔离验收账本验证 Backlog 生成。
const assert = require('node:assert/strict');
const { mkdirSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const tag = (process.env.RUN_TAG || Date.now().toString(36)).replace(/[^a-z0-9]/gi, '').slice(0, 12).toLowerCase();
const shots = process.env.SHOTS;
const pbc = 'backlog-' + tag;
const projectName = 'Backlog 生成专项 ' + tag;
const prd = [
  '# 领料需求',
  '## US-001 登记领料',
  '作为仓管员，我希望登记领料，以便追踪库存。',
  '- Task: 校验领料单',
].join('\n');
const acceptanceTest = [
  '# 领料验收',
  '## AC-001 登记成功',
  'Story: US-001',
  'Given 仓库已有领料单',
  'When 仓管员登记领料',
  'Then 系统保存领料记录',
].join('\n');
let passed = 0;

async function json(response, expected) {
  const status = response.status();
  const body = await response.text();
  assert([expected].flat().includes(status), `HTTP ${status}，预期 ${expected}：${body}`);
  return JSON.parse(body);
}

function pass(label) {
  passed++;
  console.log('PASS ' + label);
}

(async () => {
  await requirePubsub(base);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(30000);
    const inputs = page.getByRole('region', { name: 'Backlog 前置检查' });
    const panel = page.getByRole('region', { name: 'Backlog 草稿生成' });
    const generate = panel.getByRole('button', { name: '生成 Backlog 草稿' });
    const request = async (method, path, data, expected = 200) => {
      const response = await page.request.fetch(new URL(path, base).href, { method, data });
      return json(response, expected);
    };
    const upload = async (path, name, mimeType, text) => {
      const response = await page.request.post(new URL(path, base).href, {
        multipart: { file: { name, mimeType, buffer: Buffer.from(text) } },
      });
      return json(response, 201);
    };
    const role = async (name) => {
      const button = page.locator('.rolebar').getByRole('button', { name, exact: true });
      await button.click();
      await page.locator('.rolebar .rolebtn.on').and(button).waitFor();
      const session = await request('GET', '/api/inbox');
      assert.equal(session.role, name);
      assert.ok(session.acts.includes('generateBacklog'));
    };
    const openBacklog = async () => {
      await page.locator('.sidebar .trow.sub').filter({ hasText: projectName }).click();
      await page.locator(`.sidebar [data-unit="${pbc}"]`).click();
      await page.locator('.ptabs').getByRole('button', { name: 'Backlog', exact: true }).click();
      await inputs.getByRole('rowheader', { name: '项目 BRD' }).waitFor();
    };
    const screenshot = async (locator, filename) => {
      if (!shots) return;
      mkdirSync(shots, { recursive: true });
      await page.locator('#toast .tst').first().waitFor({ state: 'hidden' });
      await locator.screenshot({ path: join(shots, filename), animations: 'disabled' });
    };

    await page.goto(base);
    await role('PA');
    const { id: project } = await request('POST', '/api/projects', { name: projectName }, 201);
    await request('POST', '/api/units', { id: pbc, name: '领料登记 PBC', proj: project, kind: 'pbc' }, 201);
    const unitPath = `/api/projects/${project}/units/${pbc}`;
    const inputsPath = unitPath + '/backlog-inputs';
    const generationsPath = unitPath + '/backlog-generations';
    const facts = async (ledger = pbc) => (await request('GET', '/api/facts?pbc=' + ledger)).facts;
    const ledgers = () => Promise.all([facts(), facts('units')]);
    const save = (kind, text) => request('POST', '/api/artifacts?pbc=' + pbc, { artifact: kind, text }, 201);
    const lock = ({ token }) => request('POST', inputsPath, { token }, 201);
    const payload = (snapshot) => ({ snapshotSeq: snapshot.seq, snapshotHash: snapshot.hash });

    await role('BA');
    const brd = await upload('/api/projects/' + project + '/brd/uploads', 'brd.md', 'text/markdown', '# 仓库领料\n追踪库存。');
    await request('POST', '/api/projects/' + project + '/brd/versions/' + brd.v + '/confirm', {});
    await save('at', acceptanceTest);
    await role('PA');
    await save('prd', prd);
    await save('ad', '# 领料设计\n以领料单号登记。');
    await upload('/api/prototype-deliveries?pbc=' + pbc, 'prototype.html', 'text/html', '<!doctype html><h1>领料登记</h1>');
    const ready = await request('GET', inputsPath);
    assert.equal(ready.ready, true);
    assert.deepEqual(ready.snapshots, []);

    await page.reload();
    await openBacklog();
    await generate.waitFor();
    assert(await generate.isDisabled());
    const beforePrelock = await ledgers();
    const prelock = await request('POST', generationsPath, { snapshotSeq: 1, snapshotHash: ready.token }, 409);
    assert.deepEqual(await ledgers(), beforePrelock);
    await screenshot(panel, '01-needs-lock.png');
    pass('未锁定时界面禁用，PA 直调返回 409 且账本无变化');

    const first = await lock(ready);
    const enabledGenerate = panel.locator('button:enabled').and(generate);
    await enabledGenerate.waitFor();
    await role('PA');
    await save('prd', prd + '\n\n领料记录需保留。');
    const firstSnapshot = inputs.locator(`[data-snapshot="${first.seq}"]`);
    await firstSnapshot.getByText('输入已变化').waitFor();
    await generate.waitFor();
    assert(await generate.isDisabled());
    const beforeStale = await ledgers();
    const stale = await request('POST', generationsPath, payload(first), 409);
    assert.deepEqual(await ledgers(), beforeStale);
    await screenshot(inputs, '02-stale-snapshot.png');
    pass('输入更新后界面禁用，旧快照直调返回 409 且账本无变化');

    const [lockResponse] = await Promise.all([
      page.waitForResponse(res => new URL(res.url()).pathname === inputsPath && res.request().method() === 'POST'),
      inputs.getByRole('button', { name: '锁定输入快照' }).click(),
    ]);
    const locked = await json(lockResponse, 201);
    assert.match(locked.hash, /^sha256:[0-9a-f]{64}$/);
    assert.notEqual(locked.hash, first.hash);
    await enabledGenerate.waitFor();
    const [lockedFacts, lockedRegistry] = await ledgers();
    assert(lockedFacts.some(fact => fact.type === 'backlog.inputs.locked' && fact.seq === locked.seq && fact.actor === 'PA'));
    await role('BA');
    await enabledGenerate.waitFor();
    const rejection = await fetch(new URL(generationsPath, page.url()), {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ...payload(locked), role: 'PA' }),
    });
    assert.equal(rejection.status, 403);
    const forbidden = await rejection.json();
    assert.deepEqual(await ledgers(), [lockedFacts, lockedRegistry]);
    assert.deepEqual((await request('GET', generationsPath)).generations, []);
    pass('BA 有生成入口，匿名请求附带角色仍被拒且账本无变化');

    const isGenerationPost = (req) => new URL(req.url()).pathname === generationsPath && req.method() === 'POST';
    // 在第一条浏览器请求发出后立刻重发，覆盖同快照的去重。
    const [uiResponse, replay] = await Promise.all([
      page.waitForResponse(res => isGenerationPost(res.request())),
      page.waitForRequest(isGenerationPost).then(req => {
        assert.deepEqual(req.postDataJSON(), payload(locked));
        return request('POST', generationsPath, payload(locked), [200, 201, 202]);
      }),
      generate.click(),
    ]);
    const submitted = await json(uiResponse, [200, 201, 202]);
    assert(submitted.id);
    assert.equal(replay.id, submitted.id);
    for (const generation of [submitted, replay]) {
      assert.equal(generation.snapshotSeq, locked.seq);
      assert.equal(generation.snapshotHash, locked.hash);
      assert.equal(generation.by, 'BA');
    }
    pass('页面提交当前快照，两条生成请求返回同一任务');

    const detailPath = generationsPath + '/' + encodeURIComponent(submitted.id);
    let detail;
    const deadline = Date.now() + 30000;
    do {
      detail = await request('GET', detailPath);
      if (detail.status !== 'queued') break;
      assert.equal(detail.draft, undefined);
      await delay(400);
    } while (Date.now() < deadline);
    assert.equal(detail.status, 'generated', detail.error || JSON.stringify(detail));
    assert.equal(detail.id, submitted.id);
    assert.equal(detail.snapshotSeq, locked.seq);
    assert.equal(detail.snapshotHash, locked.hash);
    assert(detail.draft, '已生成的任务缺少草稿');
    const { stories, tasks, tests } = detail.draft;
    assert.equal(detail.storyCount, stories.length);
    assert.equal(detail.taskCount, tasks.length);
    assert.equal(detail.testCount, tests.length);
    const story = stories.find(entry => entry.title === '登记领料');
    const test = tests.find(entry => entry.title === '登记成功');
    const task = tasks.find(entry => entry.title === '校验领料单');
    assert(story && test && task, '缺少预期的 Story、Task 或 AT');
    assert(story.acceptanceIds.includes(test.id));
    assert(test.storyIds.includes(story.id));
    assert.equal(task.storyId, story.id);
    assert.match(test.given, /仓库已有领料单/);
    assert.match(test.when, /仓管员登记领料/);
    assert.match(test.then, /系统保存领料记录/);
    for (const [entry, kind] of [[story, 'prd'], [test, 'at']]) {
      const pin = locked.pins.find(input => input.kind === kind);
      const source = entry.sources.find(ref => ref.kind === kind);
      assert(source, `缺少 ${kind} 来源`);
      assert.equal(source.version, pin.version);
      assert.equal(source.sourceSeq, pin.sourceSeq);
      assert.equal(source.digest, pin.digest);
      assert(source.startLine > 0 && source.endLine >= source.startLine);
    }
    const history = await request('GET', generationsPath);
    assert.equal(history.generations.length, 1);
    assert.equal(history.generations[0].id, detail.id);
    assert.equal(history.generations[0].status, 'generated');
    assert.equal(history.generations[0].snapshotHash, locked.hash);
    assert.equal(history.generations[0].draft, undefined);
    const finalFacts = await facts();
    const generationFacts = finalFacts.filter(fact => fact.payload?.id === detail.id);
    const reservation = generationFacts.find(fact => fact.type === 'backlog.generation.requested');
    assert(reservation, '账本缺少生成预约事实');
    assert.equal(reservation.actor, 'BA');
    assert.equal(reservation.payload.snapshotSeq, locked.seq);
    assert.equal(reservation.payload.snapshotHash, locked.hash);
    assert.equal(generationFacts.filter(fact => fact.type === 'backlog.generation.finished').length, 1);
    pass('真实结果含 Story、任务、AT 双向映射及对应锁定来源，历史只返回一条摘要');

    const draft = panel.getByRole('region', { name: 'Backlog 草稿' });
    await draft.getByRole('heading', { name: /登记领料/ }).waitFor();
    await draft.getByRole('heading', { name: /校验领料单/ }).waitFor();
    await draft.getByRole('heading', { name: /登记成功/ }).waitFor();
    const storyEntry = draft.getByRole('article').filter({ has: page.getByRole('heading', { name: /登记领料/ }) });
    await storyEntry.getByText(test.id, { exact: true }).waitFor();
    await screenshot(draft, '03-generated-draft.png');
    await page.reload();
    await openBacklog();
    const historyRow = panel.getByRole('row').filter({ hasText: detail.id });
    await historyRow.getByRole('button', { name: detail.id, exact: true }).click();
    await historyRow.getByText(locked.hash, { exact: true }).waitFor();
    await firstSnapshot.getByText('输入已变化').waitFor();
    await inputs.locator(`[data-snapshot="${locked.seq}"]`).getByText('与最新输入一致').waitFor();
    await draft.getByRole('heading', { name: /登记领料/ }).waitFor();
    await screenshot(panel.getByRole('table', { name: '生成历史' }), '04-generation-history.png');
    if (shots) {
      const evidence = { prelock, stale, forbidden, first, locked, submitted, replay, detail, history, generationFacts, finalFacts };
      writeFileSync(join(shots, 'facts.json'), JSON.stringify(evidence, null, 2) + '\n');
    }
    pass('重新打开 Backlog 可查看生成历史、锁定哈希及原草稿');
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => console.log(`SUMMARY ${passed}/6 passed`));
