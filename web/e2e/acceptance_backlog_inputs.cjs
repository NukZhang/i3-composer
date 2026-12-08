// 用隔离账本验收 Backlog 输入预检、锁定和历史。
const assert = require('node:assert/strict');
const { createHash } = require('node:crypto');
const { mkdirSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const tag = (process.env.RUN_TAG || Date.now().toString(36)).replace(/[^a-z0-9]/gi, '').slice(0, 12).toLowerCase();
const shots = process.env.SHOTS;
const pbc = 'pins-' + tag;
const neighbor = 'neighbor-' + tag;
const projectName = 'Backlog 输入专项 ' + tag;
const digest = (text) => 'sha256:' + createHash('sha256').update(text).digest('hex');
let passed = 0;

(async () => {
  await requirePubsub(base);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(25000);
    const pass = (label) => {
      passed++;
      console.log('PASS ' + label);
    };
    const panel = page.getByRole('region', { name: 'Backlog 前置检查' });
    const lock = panel.getByRole('button', { name: '锁定输入快照' });
    const row = (name) => panel.getByRole('row').filter({ has: page.getByRole('rowheader', { name, exact: true }) });
    const request = async (method, path, data, expected = 200) => {
      const response = await page.request.fetch(base + path, { method, data });
      assert.equal(response.status(), expected, await response.text());
      return response.json();
    };
    const role = async (name) => {
      const button = page.locator('.rolebar').getByRole('button', { name, exact: true });
      await button.click();
      await page.locator('.rolebar .rolebtn.on').and(button).waitFor();
    };
    const openInputs = async (unit) => {
      await page.locator(`.sidebar [data-unit="${unit}"]`).click();
      await page.locator('.ptabs').getByRole('button', { name: 'Backlog', exact: true }).click();
      await panel.getByRole('rowheader', { name: '项目 BRD' }).waitFor();
    };
    const screenshot = async (file) => {
      if (!shots) return;
      mkdirSync(shots, { recursive: true });
      await page.locator('#toast .tst').first().waitFor({ state: 'hidden' });
      await panel.screenshot({ path: join(shots, file), animations: 'disabled' });
    };

    await page.goto(base);
    await role('PA');
    const { id: project } = await request('POST', '/api/projects', { name: projectName }, 201);
    const inputPath = (unit) => `/api/projects/${project}/units/${unit}/backlog-inputs`;
    const mainPath = inputPath(pbc);
    await request('POST', '/api/units', { id: pbc, name: '输入 PBC', proj: project, kind: 'pbc' }, 201);
    await request('POST', '/api/units', { id: neighbor, name: '相邻 PBC', proj: project, kind: 'pbc' }, 201);
    await page.reload();
    await page.locator('.sidebar .trow.sub').filter({ hasText: projectName }).click();
    await openInputs(pbc);

    const missing = await request('GET', mainPath);
    assert.equal(missing.inputs.length, 5);
    assert(missing.inputs.every(input => input.status === 'missing' && input.reason && input.location));
    assert(await lock.isDisabled());
    await row('项目 BRD').getByRole('button', { name: '打开 BRD' }).click();
    await page.getByRole('heading', { name: new RegExp(projectName) }).waitFor();
    await openInputs(pbc);
    await screenshot('01-missing.png');
    pass('五类缺项、处理入口和锁定禁用状态');

    const contents = {
      brd: '# 领料项目需求\n登记领料流程。',
      prd: '# 领料需求\n按单据登记。',
      ad: '# 设计\n按单据编号查询。',
      at: '# AC-01\nGiven 已登记 When 查询 Then 返回编号。',
      proto: '<!doctype html><h1>领料登记</h1>',
    };
    const save = (kind, text) => request('POST', '/api/artifacts?pbc=' + pbc, { artifact: kind, text }, 201);
    await role('BA');
    const brdUploaded = await page.request.post(base + '/api/projects/' + project + '/brd/uploads', {
      multipart: { file: { name: 'brd.md', mimeType: 'text/markdown', buffer: Buffer.from('\uFEFF' + contents.brd) } },
    });
    assert.equal(brdUploaded.status(), 201, await brdUploaded.text());
    const brd = await brdUploaded.json();
    const confirmBRD = (version) => request('POST', '/api/projects/' + project + '/brd/versions/' + version + '/confirm', {});
    await confirmBRD(brd.v);
    await save('at', contents.at);
    await role('PA');
    await save('prd', contents.prd);
    await save('prd', '无效\u0000正文');
    await row('PRD').getByText('无效', { exact: true }).waitFor();
    const invalid = await request('GET', mainPath);
    assert.equal(invalid.inputs.find(input => input.kind === 'prd').status, 'invalid');
    assert.equal(invalid.ready, false);
    pass('最新 PRD 无效时阻止锁定');
    await screenshot('02-invalid-latest.png');
    await save('prd', contents.prd);
    await save('ad', contents.ad);
    const upload = await page.request.post(base + '/api/prototype-deliveries?pbc=' + pbc, {
      multipart: { file: { name: 'prototype.html', mimeType: 'text/html', buffer: Buffer.from(contents.proto) } },
    });
    assert.equal(upload.status(), 201, await upload.text());
    await row('原型').getByText(digest(contents.proto), { exact: true }).waitFor();
    const ready = await request('GET', mainPath);
    assert.equal(ready.ready, true);
    assert.deepEqual(Object.fromEntries(ready.inputs.map(input => [input.kind, input.digest])),
      Object.fromEntries(Object.entries(contents).map(([kind, text]) => [kind, digest(text)])));

    await role('BA');
    const denied = await fetch(new URL(mainPath, page.url()), {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ token: ready.token, role: 'PA' }),
    });
    assert.equal(denied.status, 403);
    const [response] = await Promise.all([
      page.waitForResponse(r => new URL(r.url()).pathname === mainPath && r.request().method() === 'POST'),
      lock.click(),
    ]);
    assert.equal(response.status(), 201, await response.text());
    const first = await response.json();
    await panel.getByText('与最新输入一致').waitFor();
    const locked = await request('GET', mainPath);
    assert.equal(locked.snapshots[0].seq, first.seq);
    assert.match(first.hash, /^sha256:[0-9a-f]{64}$/);
    assert.equal(locked.snapshots[0].hash, first.hash);
    assert.deepEqual(locked.snapshots[0].pins, first.pins);
    assert.deepEqual(Object.fromEntries(first.pins.map(pin => [pin.kind, pin.digest])),
      Object.fromEntries(Object.entries(contents).map(([kind, text]) => [kind, digest(text)])));
    const firstDetails = panel.locator(`[data-snapshot="${first.seq}"]`);
    await firstDetails.locator('summary').click();
    await screenshot('03-locked.png');
    pass('BA 从方案页锁定五类最新草稿和真实哈希，匿名写入被拒');

    await role('BA');
    const newBRD = await request('POST', '/api/brd?proj=' + project, { text: '# 替换后的项目需求' }, 201);
    await confirmBRD(newBRD.v);
    await save('at', '# AC-02\nGiven 已登记 When 查询 Then 返回状态。');
    await firstDetails.getByText('输入已变化').waitFor();
    await firstDetails.getByRole('button', { name: '查看 项目 BRD 原文' }).click();
    await firstDetails.locator('pre').filter({ hasText: contents.brd }).waitFor();
    const changed = await request('GET', mainPath);
    assert.equal(changed.snapshots[0].freshness, 'changed');
    assert.deepEqual(changed.snapshots[0].changed, ['brd', 'at']);
    assert.equal(changed.snapshots[0].hash, first.hash);
    assert.deepEqual(changed.snapshots[0].pins, first.pins);
    const old = await request('GET', mainPath + '/' + first.seq + '/brd');
    assert.equal(old.text, contents.brd);
    assert.equal(old.digest, digest(old.text));
    await screenshot('04-inputs-changed.png');

    await openInputs(neighbor);
    const neighborInputs = await request('GET', inputPath(neighbor));
    assert.deepEqual(neighborInputs.snapshots, []);
    assert.equal(neighborInputs.inputs.find(input => input.kind === 'brd').status, 'ready');
    assert(neighborInputs.inputs.filter(input => input.kind !== 'brd').every(input => input.status === 'missing'));
    await request('GET', inputPath(neighbor) + '/' + first.seq + '/brd', undefined, 404);
    const ledger = await request('GET', '/api/facts?pbc=' + pbc + '&limit=100');
    const lockFacts = ledger.facts.filter(fact => fact.type === 'backlog.inputs.locked');
    assert.equal(lockFacts.length, 1);
    assert.equal(lockFacts[0].seq, first.seq);
    assert.equal(lockFacts[0].actor, 'BA');
    assert.equal(lockFacts[0].payload.projectId, project);
    assert.equal(lockFacts[0].payload.unitId, pbc);
    if (shots) {
      writeFileSync(join(shots, 'facts.json'), JSON.stringify({ missing, invalid, ready, first, locked, changed, old, neighborInputs, lockFacts }, null, 2) + '\n');
    }
    pass('历史原文、快照哈希和 pins 保持原样，项目 BRD 与 PBC 制品隔离');
  } finally {
    await browser.close();
  }
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => console.log(`SUMMARY ${passed}/4 passed`));
