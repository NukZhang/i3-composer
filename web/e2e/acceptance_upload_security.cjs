// #17：用独立验收实例核对上传拒绝的 HTTP、制品版本与安全事实。
const assert = require('node:assert/strict');
const { randomUUID } = require('node:crypto');
const { mkdir, writeFile } = require('node:fs/promises');
const { join } = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE;
const shots = process.env.SHOTS;
const total = 7;
const auditPath = '/api/facts?pbc=@security-uploads';
const textType = 'text/plain; charset=utf-8';
const limit = 1024 * 1024;
let passed = 0;

function pass(message) {
  passed++;
  console.log('PASS ' + message);
}

async function main() {
  assert.ok(base, '请将 BASE 设为独立 Composer 验收实例');
  await requirePubsub(base);
  if (shots) await mkdir(shots, { recursive: true });

  const tag = randomUUID().slice(0, 8);
  const unit = 'upload-sec-' + tag;
  const projectName = '上传安全验收-' + tag;
  const textMarker = 'upload-security-text-' + tag;
  const sizeMarker = 'upload-security-size-' + tag;
  const unsupported = {
    name: 'unsupported-fixture-' + tag + '.txt',
    mimeType: 'text/plain',
    buffer: Buffer.from(textMarker),
  };
  const oversized = {
    name: 'oversized-fixture-' + tag + '.md',
    mimeType: 'text/markdown',
    buffer: Buffer.alloc(limit + 1, sizeMarker),
  };

  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(20_000);
    const request = page.request;
    const get = async path => {
      const response = await request.get(path);
      assert.equal(response.status(), 200, 'GET ' + path);
      return response.json();
    };
    const post = async (path, data, status) => {
      const response = await request.post(path, { data });
      assert.equal(response.status(), status, 'POST ' + path);
      return response.json();
    };
    const role = async name => {
      await post('/api/role', { role: name }, 200);
      assert.equal((await get('/api/inbox')).role, name);
    };
    const upload = (path, file) => request.post(path, { multipart: { file } });
    const rejected = async (response, status, reason) => {
      assert.equal(response.status(), status, new URL(response.url()).pathname);
      assert.match((await response.json()).error, reason);
    };

    await role('PA');
    const { id: projectId } = await post('/api/projects', { name: projectName }, 201);
    assert.ok(projectId);
    const registration = await post('/api/units', { id: unit, name: '上传安全 PBC', proj: projectId, kind: 'pbc' }, 201);
    assert.equal(registration.id, unit);
    assert.equal(registration.proj, projectId);
    assert.ok(Number.isSafeInteger(registration.registrySeq) && registration.registrySeq > 0);
    const scope = { projectId, unitId: unit, registrationSeq: registration.registrySeq };

    const guest = await browser.newPage({ baseURL: base });
    try {
      guest.setDefaultTimeout(20_000);
      const inbox = await guest.request.get('/api/inbox');
      assert.equal(inbox.status(), 200);
      const firstSession = await inbox.json();
      assert.equal(firstSession.role, 'BA');
      assert.equal(firstSession.signed, false);

      await guest.goto('/', { waitUntil: 'domcontentloaded' });
      const sidebar = guest.locator('.sidebar');
      await sidebar.locator(`[data-proj="${projectId}"]`).click();
      await sidebar.locator(`[data-unit="${unit}"]`).click();
      await guest.locator('.ptabs').getByText('AT', { exact: true }).click();
      await guest.getByRole('heading', { name: 'AT · 文档', exact: true }).waitFor();
      const hint = guest.getByTestId('markdown-upload-session-hint');
      const uploadButton = guest.getByRole('button', { name: '上传 .md', exact: true });
      await hint.waitFor();
      assert.equal(await uploadButton.count(), 0);
      assert.equal(await guest.getByRole('button', { name: '保存草稿', exact: true }).isEnabled(), true);

      const roleResponse = guest.waitForResponse(response =>
        new URL(response.url()).pathname === '/api/role' && response.request().method() === 'POST');
      await guest.locator('.rolebar .rolebtn.on').and(guest.getByRole('button', { name: 'BA', exact: true })).click();
      const confirmed = await roleResponse;
      assert.equal(confirmed.status(), 200);
      const session = await confirmed.json();
      assert.equal(session.role, 'BA');
      assert.equal(session.signed, true);
      await uploadButton.waitFor();
      assert.equal(await uploadButton.isEnabled(), true);
      await hint.waitFor({ state: 'hidden' });
      const signedInbox = await guest.request.get('/api/inbox');
      assert.equal(signedInbox.status(), 200);
      assert.equal((await signedInbox.json()).signed, true);
    } finally {
      await guest.close();
    }
    pass('无签名 BA 可保存草稿，点击同一个 BA 角色按钮确认后开放 AT 上传');

    const unitLedger = '/api/facts?pbc=' + encodeURIComponent(unit);
    const prdUpload = '/api/artifacts/upload?pbc=' + encodeURIComponent(unit) + '&artifact=prd';
    const prdVersions = '/api/artifacts/versions?pbc=' + encodeURIComponent(unit) + '&artifact=prd';
    const prototypeUpload = '/api/prototype-imports?pbc=' + encodeURIComponent(unit);
    const brd = '/api/brd?proj=' + encodeURIComponent(projectId);
    const brdUpload = '/api/projects/' + encodeURIComponent(projectId) + '/brd/uploads';
    const beforeUnit = (await get(unitLedger)).facts;
    const beforePRD = await get(prdVersions);
    const beforeBRD = await get(brd);
    assert.ok(beforeUnit.some(fact => fact.type === 'unit.created'));
    assert.ok(Array.isArray(beforePRD.versions));

    await rejected(await upload(prototypeUpload, unsupported), 400, /原型文件格式不受支持/);
    assert.deepEqual((await get(unitLedger)).facts, beforeUnit);
    pass('原型拒绝不支持的纯文本，单元未新增制品事实');

    await rejected(await upload(prdUpload, unsupported), 400, /只接受 \.md 文件/);
    assert.deepEqual(await get(prdVersions), beforePRD);
    pass('PRD 拒绝不支持的文件类型，版本线保持原样');

    await rejected(await upload(prdUpload, oversized), 413, /不能超过 1 MiB/);
    assert.deepEqual(await get(prdVersions), beforePRD);
    assert.deepEqual((await get(unitLedger)).facts, beforeUnit);
    pass('超过 1 MiB 的 PRD 收到 413，版本与单元事实保持原样');

    await role('BA');
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.sidebar .trow.sub').filter({ hasText: projectName }).click();
    await page.getByRole('button', { name: '打开 BRD', exact: true }).click();
    const chooser = page.waitForEvent('filechooser');
    await page.getByRole('button', { name: '上传 Markdown', exact: true }).click();
    const uiResponse = page.waitForResponse(response =>
      new URL(response.url()).pathname === brdUpload && response.request().method() === 'POST');
    await (await chooser).setFiles(unsupported);
    const brdReason = /请选择一个 \.md 或 \.markdown 文件/;
    await rejected(await uiResponse, 400, brdReason);
    const rejection = page.locator('#toast .tst.err').filter({ hasText: brdReason });
    await rejection.waitFor();
    if (shots) {
      // 只截拒绝提示，不截项目、文件内容或审计页面。
      await rejection.screenshot({ path: join(shots, 'upload-security-brd-rejected.png'), animations: 'disabled' });
    }
    assert.deepEqual(await get(brd), beforeBRD);
    pass('BRD 选择器展示服务端拒绝原因，项目未新增版本');

    for (const name of ['BA', 'PA', 'DA']) {
      await role(name);
      assert.equal((await request.get(auditPath)).status(), 403, name);
    }
    const unsigned = await browser.newContext({ baseURL: base });
    try {
      assert.equal((await unsigned.request.get(auditPath)).status(), 403, 'unsigned session');
    } finally {
      await unsigned.close();
    }
    pass('只有签名 SA 会话可读安全账本，其他角色和无签名会话均拒绝');

    await role('SA');
    const audit = await request.get(auditPath);
    assert.equal(audit.status(), 200);
    const raw = await audit.text();
    for (const marker of [unsupported.name, oversized.name, textMarker, sizeMarker]) {
      assert.ok(!raw.includes(marker), '安全审计响应包含文件名或正文');
    }
    const events = JSON.parse(raw).facts.filter(fact => fact.payload?.projectId === projectId);
    events.sort((a, b) => a.seq - b.seq);
    const expected = [
      ['PA', { ...scope, target: 'prototype', rule: 'prototype-format', mediaType: textType }],
      ['PA', { ...scope, target: 'prd', rule: 'markdown-format', mediaType: textType }],
      ['PA', { ...scope, target: 'prd', rule: 'size-limit' }],
      ['BA', { projectId, target: 'brd', rule: 'markdown-upload' }],
    ];
    assert.equal(events.length, expected.length);
    for (const [index, event] of events.entries()) {
      assert.equal(event.type, 'security.upload.rejected');
      assert.ok(Number.isSafeInteger(event.seq) && event.seq > (events[index - 1]?.seq ?? 0));
      assert.ok(event.at && Number.isFinite(Date.parse(event.at)), '拒绝事实缺少有效时间');
      assert.equal(event.actor, expected[index][0]);
      assert.deepEqual(event.payload, expected[index][1]);
    }
    if (shots) {
      await writeFile(join(shots, 'upload-security-facts.json'), JSON.stringify(events, null, 2) + '\n');
    }
    pass('SA 可逐条核对拒绝事实的角色、归属和规则，响应不含文件名或正文');
  } finally {
    await browser.close();
  }
}

main().catch(error => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => console.log('SUMMARY ' + passed + '/' + total + ' passed'));
