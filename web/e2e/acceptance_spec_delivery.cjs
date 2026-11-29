// #90 / #92：用浏览器操作规格和验收表单，从账本核对提交、测试和结构证据。
const assert = require('node:assert/strict');
const { randomBytes } = require('node:crypto');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const shots = process.env.SHOTS;
const run = process.env.RUN_TAG || Date.now().toString(36);
const unit = `spec90-${run.toLowerCase().replace(/[^a-z0-9]/g, '').slice(0, 10)}-${randomBytes(3).toString('hex')}`;
const title = `访客登记与查询 ${unit}`;
const query = `?pbc=${unit}`;
const statePath = `/api/state${query}`;
const tagPath = `/api/units/${unit}/tag`;
const caseIDs = ['AC-01', 'AC-02', 'AC-03', 'AC-04'];
const trace = caseIDs.map((id, i) => ({
  id, task: `T-0${i + 1}`, implementation: 'internal/httpapi/handler.go', test: `TestAC0${i + 1}`,
}));
const traceRows = trace.map(({ id, task, implementation, test }) => [id, task, implementation, test]);

async function json(response, expected) {
  const body = await response.text();
  assert.ok([expected].flat().includes(response.status()),
    `${response.url()} 返回 ${response.status()}，预期 ${expected}：${body.slice(0, 1200)}`);
  return JSON.parse(body);
}

async function clickPost(page, button, path, status) {
  const url = new URL(path, base).href;
  const [response] = await Promise.all([
    page.waitForResponse((res) => res.url() === url && res.request().method() === 'POST'),
    button.click(),
  ]);
  return { body: await json(response, status), request: response.request().postDataJSON() };
}

async function screenshot(page, name, anchor) {
  if (!shots) return;
  await anchor.evaluate((el) => el.scrollIntoView({ block: 'start', behavior: 'instant' }));
  await page.screenshot({ path: join(shots, `issue90-${name}.png`), animations: 'disabled' });
}

async function waitForStage(read, round, stage) {
  let current;
  for (const deadline = Date.now() + 120_000; Date.now() < deadline; await delay(500)) {
    ({ current } = await read());
    if (current?.round === round && current.stage === stage) return current;
    assert.notEqual(current?.stage, 'blocked', `第 ${round} 轮等待 ${stage} 受阻：${current?.reason}`);
  }
  assert.fail(`第 ${round} 轮未达到 ${stage}：${JSON.stringify(current)}`);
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
    const button = (name) => page.getByRole('button', { name, exact: true });
    const switchRole = async (role) => {
      const { body } = await clickPost(page, page.locator('.rolebar').getByRole('button', { name: role, exact: true }), '/api/role', 200);
      assert.equal(body.role, role);
      await page.locator('.rolebar .rolebtn.on').and(button(role)).waitFor();
    };

    // 建单与准入输入用 API 准备，后续规格、决定和人工验收走页面。
    await post('/api/role', 200, { role: 'PA' });
    await post('/api/units', 201, { id: unit, name: '规格交付专项 ' + unit, kind: 'pbc', proj: 'p1' });
    await post('/api/role', 200, { role: 'BA' });
    const { id } = await post(`/api/tasks${query}`, 201, {
      title, type: 'new', env: 'test', mode: 'fast',
      accept: ['当访客提交允许的通行类型，则应返回编号并可按编号查询'],
      data: ['visitor.name', 'visitor.kind'], acceptBy: 'BA 访客验收岗', complyBy: 'SA 访客合规岗',
    });
    const itemPath = `/api/items/${encodeURIComponent(id)}`;
    const specPath = `${itemPath}/spec-delivery${query}`;
    const itemFacts = async () => (await get(itemPath + query)).facts;
    const readSpec = () => get(specPath);
    const panel = page.locator('section.spec-delivery');
    const stage = (name) => panel.locator('.ch').getByText(name, { exact: true }).waitFor();
    const field = (name) => panel.locator(`[name="${name}"]`);
    const history = panel.getByLabel('历史版本');
    const openItem = async () => {
      await page.locator('.sidebar .trow.sub').filter({ hasText: '收费与工单数字化' }).click();
      await page.getByRole('row').filter({ has: page.getByRole('cell', { name: unit, exact: true }) })
        .getByRole('cell', { name: id, exact: true }).click();
      await panel.getByRole('heading', { name: '规格交付', exact: true }).waitFor();
    };
    const chooseHistory = async (state) => {
      await history.selectOption(`${state.round}:${state.revision}:${state.stage}`);
      await panel.getByText('历史只读', { exact: true }).waitFor();
    };
    const showTrace = async () => {
      const table = panel.getByRole('table');
      if (!await table.isVisible()) await panel.getByText('场景追踪（4）', { exact: true }).click();
      await table.waitFor();
      assert.deepEqual(await table.locator('tbody tr').evaluateAll((rows) => rows.map((row) =>
        Array.from(row.cells).slice(0, 4).map((cell) => cell.textContent.trim()))), traceRows);
    };
    const act = async (name, action) => {
      const { body, request } = await clickPost(page, panel.getByRole('button', { name, exact: true }), specPath, 200);
      assert.equal(request.action, action);
      return body.current;
    };
    const save = () => act('保存业务规格', 'save');
    const start = async () => {
      const { body } = await clickPost(page, button(/^(发起直通|重新发起)$/), `${itemPath}/run${query}`, 202);
      assert.ok(body.instance, 'Dapr 没有返回实例编号');
      return body.instance;
    };
    const assertNoMachineWrites = async () => {
      const draft = await get(statePath);
      assert.equal(draft.commits?.length ?? 0, 0);
      const structure = draft.gates.all.find(({ key }) => key === 'structure');
      assert.equal(structure?.unknown, true);
      assert.match(structure.detail, /判不了/);
      const facts = await itemFacts();
      for (const type of ['test.run', 'build.succeeded', 'item.verified']) {
        assert.ok(!facts.some((fact) => fact.type === type), `批准前出现 ${type}`);
      }
    };
    const answer = async (prompt, control, value) => {
      await panel.locator('.clarification li').filter({ hasText: prompt })
        .getByRole('button', { name: '填写答案', exact: true }).click();
      assert.ok(await control.evaluate((el) => el === document.activeElement), `${prompt} 未聚焦对应输入`);
      await control.fill(value);
    };
    const verified = async (round) => {
      const result = await waitForStage(readSpec, round, 'verified');
      await stage('机器验证完成');
      assert.deepEqual(result.trace, trace.map((entry) => ({ ...entry, result: '通过' })));
      const view = await get(statePath);
      const head = view.commits[0];
      assert.equal(head.no, result.commit);
      assert.match(head.digest, /^sha256:[0-9a-f]{64}$/);
      assert.deepEqual([view.test.id, view.test.commit, view.test.pass, view.test.total], [id, head.no, 4, 4]);
      assert.deepEqual([...view.test.passed].sort(), trace.map(({ test }) => test));
      const files = view.versions.code.find(({ v }) => v === head.tree.code)?.files;
      assert.ok(files?.[trace[0].implementation]);
      for (const name of ['cmd/service/main.go', 'internal/domain/service.go', 'internal/filestore/repository.go', 'README.md']) {
        assert.ok(files[name], '缺少制品 ' + name);
      }
      assert.ok(!files['main.go']);
      const architecture = view.gates.all.find(({ key }) => key === 'structure');
      assert.equal(architecture?.ok, true);
      assert.notEqual(architecture.unknown, true);
      const facts = await itemFacts();
      const committed = facts.find(({ type, payload }) => type === 'commit.created' && payload.no === head.no);
      assert.ok(committed, '找不到选中提交的事实');
      assert.deepEqual([view.specHead.commit, view.specHead.architecture, view.specHead.structure], [head.no, 'go-layered-v1', {}]);
      console.log('PASS #92 结构证据随提交落账', JSON.stringify({ unit, id, round, commit: head.no,
        seq: committed.seq, result: view.specHead.structure, gate: architecture }));
      assert.equal(view.checkCommit, head.no);
      assert.deepEqual(view.checks.map(({ id, n, g, w, t, st, commit }) => [id, n, g, w, t, st, commit]),
        result.spec.scenarios.map(({ id, title, given, when, then }) => [id, title, given, when, then, 'todo', head.no]));
      const tested = facts.find(({ type, payload }) => type === 'test.run' && payload.commit === head.no);
      const built = facts.find(({ type, payload }) => type === 'build.succeeded' && payload.commit === head.no);
      const done = facts.find(({ type, payload }) => type === 'item.verified' && payload.version === head.no);
      assert.ok(tested && built && done, `提交 ${head.no} 缺少测试、构建或验证事实`);
      assert.deepEqual([tested.payload.pass, tested.payload.total, built.payload.digest], [4, 4, head.digest]);
      assert.ok(tested.seq < built.seq && built.seq < done.seq, '测试、构建与验证事实顺序有误');
      await showTrace();
      console.log('PASS 规格场景、机器结果与当前提交一致', JSON.stringify({ unit, id, round, commit: head.no,
        digest: head.digest, testSeq: tested.seq, buildSeq: built.seq, verifiedSeq: done.seq, trace: result.trace }));
      return { result, head };
    };
    const verifyTrace = page.getByRole('region', { name: '规格追踪', exact: true });
    const openRuntime = async (commit) => {
      await button('前往验证').click();
      await switchRole('BA');
      await verifyTrace.getByText(`提交 ${commit}`, { exact: false }).waitFor();
      await verifyTrace.getByRole('listitem').filter({ hasText: / · 通过$/ }).nth(traceRows.length - 1).waitFor();
      const text = await verifyTrace.getByRole('listitem').allTextContents();
      assert.deepEqual(text.map((row) => row.trim().replace(/\s+/g, ' ')),
        traceRows.map((row) => row.join(' → ') + ' · 通过'));
      const summary = page.getByText(`运行验收实例 · ${commit}`, { exact: true });
      await summary.click();
      const runtime = page.locator('details').filter({ has: summary });
      const execute = async (name, action, expected, input) => {
        const { body, request } = await clickPost(page, runtime.getByRole('button', { name, exact: true }),
          `/api/units/${unit}/spec-preview`, 200);
        assert.deepEqual(request, { action, commit, ...input });
        assert.deepEqual([body.commit, body.status], [commit, expected], JSON.stringify(body));
        await runtime.getByRole('status').filter({ hasText: `HTTP ${expected}` }).waitFor();
        return body.result;
      };
      return {
        summary,
        async register(fields, status) {
          await runtime.getByLabel('登记字段（JSON）').fill(JSON.stringify(fields));
          return execute('登记', 'register', status, { fields });
        },
        async lookup(recordId, status) {
          await runtime.getByLabel('登记编号').fill(recordId);
          return execute('查询', 'lookup', status, { recordId });
        },
      };
    };
    const passManualChecks = async (commit) => {
      for (const caseID of caseIDs) {
        const chip = page.locator('.ac-chip').filter({ hasText: caseID });
        await chip.click();
        const { request } = await clickPost(page, button('通过'), `/api/checks/${caseID}/decide${query}`, 201);
        assert.deepEqual([request.commit, request.st], [commit, 'pass']);
        await chip.and(page.locator('.pass')).waitFor();
      }
      const { checkCommit, checks } = await get(statePath);
      assert.equal(checkCommit, commit);
      assert.deepEqual(checks.map(({ id, commit, st }) => [id, commit, st]),
        caseIDs.map((id) => [id, commit, 'pass']));
    };

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await openItem();
    await stage('可启用规格交付');
    await panel.getByRole('button', { name: '填入访客申请示例', exact: true }).click();
    await field('entity').fill('访客通行专项申请');
    await field('fields.1.values').fill('');
    await field('scenarios.3.then').fill('');
    const draft = await save();
    assert.deepEqual([draft.round, draft.stage], [1, 'draft']);
    assert.deepEqual(draft.questions.map(({ key }) => key), ['fields.1.values', 'scenarios.3.then']);
    assert.deepEqual(draft.spec.scenarios.slice(2).map(({ lookupExisting }) => lookupExisting), [true, false]);
    await stage('待 DA 发起');
    await assertNoMachineWrites();

    await switchRole('DA');
    const firstInstance = await start();
    const clarification = await waitForStage(readSpec, 1, 'clarification');
    assert.equal(clarification.instance, firstInstance);
    await stage('待业务澄清');
    assert.equal(await panel.getByRole('button', { name: '填写答案', exact: true }).count(), 0);
    await switchRole('BA');
    await panel.getByRole('heading', { name: '业务澄清（2）', exact: true }).waitFor();
    await screenshot(page, '01-clarification', panel.locator('.ch'));
    await answer('字段 kind 允许哪些值？', field('fields.1.values'), '访客\n承包商');
    await answer('AC-04 预期的业务结果是什么？', field('scenarios.3.then'), '返回查无记录');
    const submitClarification = '提交澄清答案';
    const review = await act(submitClarification, 'save');
    assert.equal(review.stage, 'review');
    assert.equal(review.questions?.length ?? 0, 0);
    await stage('待方案确认');
    assert.equal(await panel.getByRole('button', { name: '确认技术方案', exact: true }).count(), 0);
    await assertNoMachineWrites();
    console.log('PASS BA 直接提交澄清答案', JSON.stringify({ unit, id, control: submitClarification,
      fromRevision: clarification.revision, toRevision: review.revision, stage: review.stage }));

    await switchRole('DA');
    await panel.getByText('退回 BA', { exact: true }).click();
    const reason = '请明确使用本地文件存储';
    await panel.getByLabel('退回原因').fill(reason);
    const returned = await act('退回方案', 'return');
    assert.deepEqual([returned.stage, returned.reason], ['returned', reason]);
    await stage('方案已退回');
    const stale = await post(specPath, 409, { action: 'approve', revision: review.revision });
    assert.match(stale.error, /版本.*更新|版本.*过期/);
    assert.equal((await readSpec()).current.revision, returned.revision);
    await screenshot(page, '02-returned', panel.locator('.ch'));
    await panel.getByText('调整存储并重出方案', { exact: true }).click();
    await panel.getByLabel('存储方式').selectOption('file');
    const revised = await act('重出方案', 'revise');
    assert.deepEqual([revised.stage, revised.storage], ['review', 'file']);
    await stage('待方案确认');
    await panel.getByText('Go 标准库 · HTTP · 文件存储', { exact: true }).waitFor();
    await chooseHistory(returned);
    await panel.getByText(reason, { exact: true }).waitFor();
    await history.selectOption('');
    await assertNoMachineWrites();
    await screenshot(page, '03-revised', panel.locator('.ch'));
    assert.equal((await act('确认技术方案', 'approve')).approvedBy, 'DA');
    const first = await verified(1);
    await screenshot(page, '04-round-one-trace', panel.getByText('场景追踪（4）', { exact: true }));

    const original = await openRuntime(first.head.no);
    const oldFields = { name: '访客甲', kind: '访客' };
    const oldRecord = await original.register(oldFields, 201);
    assert.ok(oldRecord.id);
    assert.deepEqual(oldRecord.fields, oldFields);
    await original.register({ ...oldFields, kind: '临时访客' }, 400);
    assert.deepEqual(await original.lookup(oldRecord.id, 200), oldRecord);
    await original.lookup('00000000000000000000000000000000', 404);
    await original.lookup(oldRecord.id, 200);
    await screenshot(page, '05-round-one-runtime', original.summary);

    // 旧提交已有对应的人工验收，后续拒绝必须出自轮次保护。
    await passManualChecks(first.head.no);
    await screenshot(page, '06-manual-acceptance', page.locator('.ac-bar'));

    await openItem();
    await switchRole('DA');
    const reopened = await act('开启新轮次', 'reopen');
    assert.deepEqual([reopened.round, reopened.stage, reopened.commit ?? ''], [2, 'draft', '']);
    await stage('待 DA 发起');
    await chooseHistory(first.result);
    await stage('机器验证完成');
    await showTrace();
    assert.equal(await panel.getByRole('button', { name: '开启新轮次', exact: true }).count(), 0);
    await screenshot(page, '07-previous-round', panel.locator('.ch'));
    await history.selectOption('');
    await switchRole('SA');
    assert.equal((await get(statePath)).commits[0].no, first.head.no);
    const denied = await post(tagPath, [400, 409]);
    assert.match(denied.error, /规格.*轮次.*(?:重开|尚未完成)/);
    assert.ok(!(await get(`/api/facts${query}`)).facts.some(({ type }) => type === 'tag.created'));
    await page.locator('.sidebar .trow.sub2').filter({ hasText: '验证' }).click();
    await verifyTrace.getByText(/规格.*轮次.*(?:重开|尚未完成)/).waitFor();
    assert.ok(await button('打 tag 固化交付物').isDisabled());
    await screenshot(page, '08-old-round-tag-guard', verifyTrace);
    console.log('PASS 重开后旧提交打 tag 被拒绝', JSON.stringify({ unit, id, commit: first.head.no, reason: denied.error }));

    await button('查看规格工作项').click();
    await switchRole('BA');
    await field('fields.1.values').fill('临时访客\n承包商');
    await field('scenarios.0.input.kind').fill('临时访客');
    await field('scenarios.1.input.kind').fill('访客');
    await field('scenarios.2.input.kind').fill('临时访客');
    const updated = await save();
    assert.deepEqual(updated.spec.fields[1].values, ['临时访客', '承包商']);
    assert.deepEqual(updated.spec.scenarios.slice(2).map(({ lookupExisting }) => lookupExisting), [true, false]);
    console.log('PASS BA 保存第二轮业务规格', JSON.stringify({ unit, id, control: '保存业务规格',
      round: updated.round, revision: updated.revision, values: updated.spec.fields[1].values }));
    await switchRole('DA');
    const secondInstance = await start();
    assert.notEqual(secondInstance, firstInstance);
    await waitForStage(readSpec, 2, 'review');
    await stage('待方案确认');
    await act('确认技术方案', 'approve');
    const second = await verified(2);
    assert.notEqual(second.head.no, first.head.no);
    assert.notEqual(second.head.digest, first.head.digest);
    await screenshot(page, '09-round-two-trace', panel.getByText('场景追踪（4）', { exact: true }));
    const changed = await openRuntime(second.head.no);
    await changed.register(oldFields, 400);
    const newFields = { ...oldFields, kind: '临时访客' };
    const newRecord = await changed.register(newFields, 201);
    assert.ok(newRecord.id && newRecord.id !== oldRecord.id);
    assert.deepEqual(newRecord.fields, newFields);
    assert.deepEqual(await changed.lookup(oldRecord.id, 200), oldRecord);
    assert.deepEqual(await changed.lookup(newRecord.id, 200), newRecord);
    await screenshot(page, '10-round-two-runtime', changed.summary);
    console.log('PASS 第二轮新提交执行新枚举并保留历史记录', JSON.stringify({ unit, id, round: second.result.round,
      instance: secondInstance, previousCommit: first.head.no, commit: second.head.no, digest: second.head.digest }));

    await passManualChecks(second.head.no);
    await screenshot(page, '11-round-two-manual-acceptance', page.locator('.ac-bar'));
    await switchRole('SA');
    const { body: tagged } = await clickPost(page, button('打 tag 固化交付物'), tagPath, 201);
    assert.deepEqual([tagged.unit, tagged.commit, tagged.digest, tagged.pooled], [unit, second.head.no, second.head.digest, true]);
    assert.ok(tagged.tag);
    const tagBadge = page.getByText(`${tagged.tag} 已交付`, { exact: true });
    await tagBadge.waitFor();
    const { commits, gateEvals } = await get(statePath);
    assert.equal(commits[0].tag, tagged.tag);
    assert.equal(commits.find(({ no }) => no === first.head.no)?.tag ?? '', '');
    const gateEval = gateEvals.find(({ tag }) => tag === tagged.tag);
    assert.ok(gateEval, '缺少打 tag 时的门禁快照');
    assert.deepEqual([gateEval.by, gateEval.commit, gateEval.checks],
      ['SA', second.head.no, { total: 4, pass: 4, fail: 0, todo: 0 }]);
    assert.equal(gateEval.gates.find(({ key }) => key === 'structure')?.ok, true);
    const tagFacts = (await get(`/api/facts${query}`)).facts.filter(({ type }) => type === 'tag.created');
    assert.deepEqual(tagFacts.map(({ actor }) => actor), ['SA']);
    await screenshot(page, '12-round-two-tag', tagBadge);
    await page.locator('.sidebar .trow.sub2').filter({ hasText: '构建' }).click();
    await page.locator('.ptab').filter({ hasText: '质量报告' }).click();
    const structureChip = page.locator('.achip').filter({ hasText: '结构约定' });
    assert.equal(await structureChip.locator('b').innerText(), '✓');
    if (shots) {
      const report = page.locator('.card').filter({ has: page.getByRole('heading', { name: /^交付闸 ·/ }) });
      await report.screenshot({ path: join(shots, 'issue92-structure-gate.png'), animations: 'disabled' });
    }
    console.log('SUMMARY #90 / #92 规格交付与结构闸浏览器验收通过', JSON.stringify({ unit, id,
      first: first.head.no, second: second.head.no, tag: tagged.tag, tagSeq: tagFacts[0].seq }));
  } finally {
    await browser.close();
  }
})().catch((error) => {
  console.error('FATAL', error);
  process.exitCode = 1;
});
