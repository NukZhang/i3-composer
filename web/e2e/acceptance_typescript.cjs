// 用真实浏览器、Dapr 和 Node.js 验收 TypeScript PBC。
const assert = require('node:assert/strict');
const { randomBytes } = require('node:crypto');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const shots = process.env.SHOTS;
const run = (process.env.RUN_TAG || 'local').toLowerCase().replace(/[^a-z0-9]/g, '').slice(0, 10);
const unit = `node24-${run}-${randomBytes(3).toString('hex')}`;
const query = `?pbc=${unit}`;
const statePath = '/api/state' + query;
const orchPath = '/api/projects/p1/orch';
const tagPath = `/api/units/${unit}/tag`;
const previewPath = `/api/units/${unit}/spec-preview`;
const input = { name: '林', kind: '访客' };
const samples = [
  ['登记允许的访客', '提供姓名与允许的类型', '登记访客', '返回登记编号', 'register', 201, input],
  ['拒绝未知类型', '类型不在允许列表', '请求登记', '返回输入错误', 'register', 400, { ...input, kind: '未知' }],
  ['查询已登记访客', '访客已经登记', '按编号查询', '返回已保存字段', 'lookup', 200, input, true],
  ['查询未知编号', '编号没有对应记录', '按编号查询', '返回查无记录', 'lookup', 404, {}, false],
];
const scenarios = samples.map(([title, given, when, then, action, expectedStatus, input, lookupExisting], index) => ({
  id: `AC-0${index + 1}`, title, given, when, then, action, expectedStatus, input, lookupExisting,
}));
const spec = {
  entity: '访客',
  fields: [
    { name: 'name', label: '姓名', kind: 'text', required: true },
    { name: 'kind', label: '类型', kind: 'enum', required: true, values: ['访客', '承包商'] },
  ],
  scenarios,
};
const evidence = (name, value) => console.log('PASS ' + name + ' ' + JSON.stringify(value));

async function json(response, expected) {
  const body = await response.text();
  assert.equal(response.status(), expected, `${response.url()} ${body.slice(0, 1200)}`);
  return JSON.parse(body);
}

async function until(read, stage) {
  let current;
  for (const deadline = Date.now() + 90_000; Date.now() < deadline; await delay(500)) {
    ({ current } = await read());
    if (current?.stage === stage) return current;
    assert.notEqual(current?.stage, 'blocked', JSON.stringify(current));
  }
  assert.fail('未达到 ' + stage + ' ' + JSON.stringify(current));
}

async function screenshot(page, file, locator) {
  if (!shots) return;
  await locator.evaluate((el) => el.scrollIntoView({ block: 'start', behavior: 'instant' }));
  await page.screenshot({ path: join(shots, 'issue91-98-' + file + '.png'), animations: 'disabled' });
}

(async () => {
  await requirePubsub(base);
  if (shots) mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 1040 } });
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const get = async (path) => json(await page.request.get(path), 200);
    const post = async (path, status, data) => json(await page.request.post(path, { data }), status);
    const role = (role) => post('/api/role', 200, { role });
    await role('BA');
    await post('/api/units', 201, { id: unit, name: 'Node.js 访客专项 ' + unit, kind: 'pbc', proj: 'p1' });
    const itemInput = {
      title: 'TypeScript 访客登记 ' + unit, type: 'new', env: 'test', mode: 'fast',
      accept: ['当访客提交允许的类型，则返回编号并可按编号查询'],
      data: ['visitor.name', 'visitor.kind'], acceptBy: 'BA 访客验收岗', complyBy: 'SA 访客合规岗',
    };
    const { id } = await post('/api/tasks' + query, 201, itemInput);
    const itemPath = '/api/items/' + encodeURIComponent(id);
    const specPath = itemPath + '/spec-delivery' + query;
    const read = () => get(specPath);
    const { current: draft } = await post(specPath, 200, { action: 'save', revision: 0, spec });
    assert.equal(draft.stage, 'draft');
    await post(itemPath + '/run' + query, 202);
    const review = await until(read, 'review');
    assert.equal(review.executor, 'go');

    const noSession = await fetch(new URL(specPath, base), {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action: 'stack', revision: review.revision, stack: 'typescript' }),
    });
    assert.equal(noSession.status, 403);
    assert.equal((await read()).current.revision, review.revision);
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.sidebar .trow.sub').filter({ hasText: '收费与工单数字化' }).click();
    await page.getByRole('row').filter({ has: page.getByRole('cell', { name: unit, exact: true }) })
      .getByRole('cell', { name: id, exact: true }).click();
    const panel = page.locator('section.spec-delivery');
    const approve = panel.getByRole('button', { name: '确认技术方案', exact: true });
    const clickDecision = async (target, action) => {
      const [response] = await Promise.all([
        page.waitForResponse((res) => res.url() === new URL(specPath, base).href && res.request().method() === 'POST'),
        target.click(),
      ]);
      assert.equal(response.request().postDataJSON().action, action);
      return (await json(response, 200)).current;
    };
    await panel.getByLabel('技术栈', { exact: true }).selectOption('typescript');
    assert.equal(await approve.isDisabled(), true);
    const updated = await clickDecision(panel.getByRole('button', { name: '更新技术方案' }), 'stack');
    const plan = updated.execution;
    assert.equal(updated.revision, review.revision + 1);
    assert.deepEqual([updated.stack, plan.executor, plan.runtime, plan.compiler, plan.types, plan.format],
      ['typescript', 'node24-typescript-v1', 'v24.22.3', '5.9.3', '24.10.1', 'node-zip-v1']);
    assert.match(plan.lockSha, /^sha256:[a-f0-9]{64}$/);
    assert.match(updated.docs.plan, /Node\.js 24 LTS/);
    await post(specPath, 409, { action: 'approve', revision: review.revision });
    assert.equal((await get(statePath)).commits?.length ?? 0, 0);
    await screenshot(page, 'plan', panel.locator('.da-actions'));
    const approved = await clickDecision(approve, 'approve');
    assert.deepEqual(approved.execution, plan);
    assert.equal(approved.approvedBy, 'BA');
    evidence('BA 选择技术栈，匿名请求和过期审批被拒', { unit, id, review: updated.revision, approval: approved.revision, plan });

    const done = await until(read, 'verified');
    const view = await get(statePath);
    const head = view.commits[0];
    assert.deepEqual(head.execution, plan);
    assert.equal(head.no, done.commit);
    assert.match(head.digest, /^sha256:[a-f0-9]{64}$/);
    assert.deepEqual([view.test.commit, view.test.pass, view.test.total, view.test.execution], [head.no, 4, 4, plan]);
    assert.deepEqual(view.test.passed, ['TestAC01', 'TestAC02', 'TestAC03', 'TestAC04']);
    assert.ok(done.trace.every(link => link.implementation === 'src/httpapi/handler.ts' && link.result === '通过'));
    const files = view.versions.code.find(({ v }) => v === head.tree.code).files;
    for (const file of ['src/main.ts', 'src/httpapi/handler.ts', 'src/domain/schema.ts', 'src/filestore/store.ts', 'test/scenarios.test.ts']) {
      assert.ok(files[file], '缺少生成文件 ' + file);
    }
    assert.equal(view.gates.all.find(({ key }) => key === 'spec').ok, true);
    assert.equal(view.gates.all.find(({ key }) => key === 'structure').unknown, true);
    const facts = (await get(itemPath + query)).facts;
    const tested = facts.find(({ type, payload }) => type === 'test.run' && payload.commit === head.no);
    const built = facts.find(({ type, payload }) => type === 'build.succeeded' && payload.commit === head.no);
    const verified = facts.find(({ type, payload }) => type === 'item.verified' && payload.version === head.no);
    assert.ok(tested && built && verified && tested.seq < built.seq && built.seq < verified.seq);
    assert.equal(built.payload.digest, head.digest);
    assert.match(tested.payload.sandbox, /^[a-f0-9]{64}$/);
    assert.equal(view.test.sandbox, tested.payload.sandbox);
    evidence('沙箱测试、构建与验证按顺序落账', { commit: head.no, digest: head.digest,
      testSeq: tested.seq, sandbox: tested.payload.sandbox, buildSeq: built.seq, verifiedSeq: verified.seq, cases: view.test.passed });

    await page.locator('.sidebar .trow.sub2').filter({ hasText: '构建' }).click();
    await page.locator('.ptab').filter({ hasText: '质量报告' }).click();
    const quality = page.locator('.card').filter({ has: page.getByRole('heading', { name: '测试与构建 · 提交 ' + head.no }) });
    await quality.getByText(head.digest, { exact: true }).waitFor();
    assert.match(await quality.innerText(), /Node\.js v24\.22\.3 · TypeScript 5\.9\.3/);
    assert.match(await quality.innerText(), /node-zip-v1/);
    await screenshot(page, 'quality-report', quality);
    evidence('质量报告显示实际工具链与部署包摘要', { digest: head.digest, format: plan.format });

    await role('BA');
    const registered = await post(previewPath, 200, { action: 'register', commit: head.no, fields: input });
    assert.equal(registered.status, 201);
    assert.deepEqual(registered.result.fields, input);
    const lookup = await post(previewPath, 200, { action: 'lookup', commit: head.no, recordId: registered.result.id });
    assert.deepEqual([lookup.status, lookup.result], [200, registered.result]);
    for (const { id: check } of scenarios) {
      await post('/api/checks/' + check + '/decide' + query, 201, { commit: head.no, st: 'pass' });
    }
    await role('SA');
    const tagged = await post(tagPath, 201);
    assert.deepEqual([tagged.commit, tagged.digest, tagged.pooled], [head.no, head.digest, true]);
    assert.ok(tagged.tag);
    const tag = (await get('/api/facts' + query)).facts.find(({ type }) => type === 'tag.created');
    evidence('真实预览与四条人工判定后打 tag', { tag: tagged.tag, tagSeq: tag.seq, commit: head.no });

    async function release() {
      const batch = await post(orchPath + '/release', 201, { env: 'SIT', mode: 'full', units: [unit] });
      const locked = batch.units[0];
      assert.deepEqual([locked.tag, locked.commit, locked.digest, locked.execution],
        [tagged.tag, head.no, head.digest, plan]);
      assert.equal((await fetch(locked.url + '/healthz')).status, 200);
      const health = await get(locked.healthUrl);
      assert.deepEqual([health.ok, health.commit, health.digest], [true, head.no, head.digest]);
      return { batch, locked };
    }
    async function rollback(batch, locked) {
      const stopped = await post(orchPath + '/rollback', 200, { id: batch.id, note: 'TypeScript 专项验收' });
      assert.equal(stopped.status, 'rolledback');
      await assert.rejects(fetch(locked.url + '/healthz'));
      const revoked = await page.request.get(locked.healthUrl);
      assert.equal(revoked.status(), 404);
    }
    const first = await release();
    const sitRecord = await fetch(first.locked.url + '/records', { method: 'POST', body: JSON.stringify(input) });
    assert.equal(sitRecord.status, 201);
    const persisted = await sitRecord.json();
    await rollback(first.batch, first.locked);
    const second = await release();
    const restored = await fetch(second.locked.url + '/records/' + persisted.id);
    assert.equal(restored.status, 200);
    assert.deepEqual(await restored.json(), persisted);
    await rollback(second.batch, second.locked);
    evidence('批次锁定执行方案，回滚后重发可查询原记录', {
      first: first.batch.id, second: second.batch.id, tag: tagged.tag, digest: head.digest, recovered: persisted.id,
    });

    await role('BA');
    const followup = await post('/api/tasks' + query, 201, { ...itemInput, title: '接续 TypeScript 规格', type: 'feature' });
    const followPath = '/api/items/' + encodeURIComponent(followup.id);
    const followSpec = followPath + '/spec-delivery' + query;
    const changedSpec = structuredClone(spec);
    changedSpec.fields[1].values.push('合作伙伴');
    changedSpec.scenarios[0].input.kind = '合作伙伴';
    const followDraft = await post(followSpec, 200, { action: 'save', revision: 0, spec: changedSpec });
    assert.equal(followDraft.current.stack, 'typescript');
    assert.deepEqual([followDraft.base.commit, followDraft.base.rules], [head.no, true]);
    await role('DA');
    await post(followPath + '/run' + query, 202);
    const next = await until(() => get(followSpec), 'review');
    await post(followSpec, 409, { action: 'stack', revision: next.revision, stack: 'go' });
    assert.deepEqual((await get(followSpec)).current.execution, plan);
    const { commit, code, draft: draftCode } = followDraft.base;
    await post(followSpec, 200, { action: 'approve', revision: next.revision, codeMode: 'increment',
      base: { commit, code, draft: draftCode } });
    const nextDone = await until(() => get(followSpec), 'verified');
    const nextView = await get(statePath);
    const nextHead = nextView.commits[0];
    assert.notEqual(nextHead.digest, head.digest);
    assert.deepEqual([nextHead.no, nextHead.execution, nextView.test.pass, nextView.test.total], [nextDone.commit, plan, 4, 4]);
    assert.deepEqual([...nextDone.codeChange.paths].sort(), ['src/domain/schema.ts', 'test/scenarios.test.ts']);
    await role('BA');
    const carried = await post(previewPath, 200, { action: 'lookup', commit: nextHead.no, recordId: registered.result.id });
    assert.deepEqual([carried.status, carried.result], [200, registered.result]);
    const changed = await post(previewPath, 200, { action: 'register', commit: nextHead.no, fields: changedSpec.scenarios[0].input });
    assert.equal(changed.status, 201);
    evidence('增量交付继承技术栈，更新规则并保留既有记录', { item: followup.id, baseCommit: head.no,
      commit: nextHead.no, digest: nextHead.digest, paths: nextDone.codeChange.paths });
    console.log('SUMMARY TypeScript 6/6');
  } finally {
    // SSE 连接仍可能在 Chromium 关闭时等待断开，专项进程的清理等待有上限。
    const cleanup = new AbortController();
    try {
      await Promise.race([browser.close(), delay(10_000, undefined, { signal: cleanup.signal })]);
    } finally {
      cleanup.abort();
    }
  }
})().then(() => process.exit(0), (error) => {
  console.error('FATAL', error);
  process.exit(1);
});
