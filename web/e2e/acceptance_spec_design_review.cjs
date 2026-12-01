// 所有业务操作走页面，通过只读接口核对批准版本与机器事实。
const assert = require('node:assert/strict');
const { createHash } = require('node:crypto');
const { mkdirSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:18129';
const shots = process.env.SHOTS;
const expectDSH = process.env.EXPECT_DSH === '1';
const run = (process.env.RUN_TAG || Date.now().toString(36)).replace(/[^a-z0-9]/gi, '').slice(0, 8).toLowerCase();
const project = '物资管理 · 规格评审 ' + run;
const unit = 'material-review-' + run;
const title = '材料登记与按编号查询';
const query = '?pbc=' + unit;
const statePath = '/api/state' + query;
const documents = [
  ['spec', '业务规格 · spec.md', /材料主数据登记/],
  ['plan', '开发计划 · plan.md', /文件存储/],
  ['dataModel', '数据模型 · data-model.md', /材料名称/],
  ['contracts', '接口契约 · contracts\/http.md', /POST \/records/],
  ['tasks', '实施任务 · tasks.md', /TestAC01/],
];

async function data(response, status) {
  const body = await response.text();
  assert.equal(response.status(), status, response.url() + ' ' + body.slice(0, 1000));
  return JSON.parse(body);
}

(async () => {
  await requirePubsub(base);
  if (shots) mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1600, height: 1100 } });
    page.setDefaultTimeout(30_000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const button = (name) => page.getByRole('button', { name, exact: true });
    const get = async (path) => data(await page.request.get(path), 200);
    const clickPost = async (control, path, status) => {
      const [response] = await Promise.all([
        page.waitForResponse((res) => res.url() === new URL(path, base).href && res.request().method() === 'POST'),
        control.click(),
      ]);
      return data(response, status);
    };
    const role = async (name) => {
      if (await page.locator('.rolebar .rolebtn.on').and(button(name)).count()) return;
      await clickPost(page.locator('.rolebar').getByRole('button', { name, exact: true }), '/api/role', 200);
      await page.locator('.rolebar .rolebtn.on').and(button(name)).waitFor();
    };
    const screenshot = async (name, anchor) => {
      if (!shots) return;
      await anchor.evaluate((el) => el.scrollIntoView({ block: 'start', behavior: 'instant' }));
      await page.screenshot({ path: join(shots, name + '.png'), animations: 'disabled' });
    };

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await role('PA');
    await page.locator('.sb-add').click();
    await page.getByPlaceholder('例如：门禁与访客改造').fill(project);
    const created = await clickPost(button('创建项目'), '/api/projects', 201);
    await page.locator('.sidebar .trow.sub').filter({ hasText: project }).click();
    await page.getByRole('button', { name: /手动新建|新建单元/ }).click();
    await page.getByPlaceholder('例如：gate').fill(unit);
    await page.getByPlaceholder('例如：门禁通行').fill('物资主数据');
    await clickPost(button('创建'), '/api/units', 201);
    await page.locator('[data-unit="' + unit + '"]').click();
    await button('发起变更').click();
    await role('BA');
    await page.locator('#cr-title').fill(title);
    await page.locator('.admit-fix textarea').fill('当登记有效材料时，则生成唯一编号并可按编号查询。');
    const admission = page.locator('.admit-fix input');
    await admission.nth(0).fill('material.name, material.kind');
    await admission.nth(1).fill('BA 物资验收岗');
    await admission.nth(2).fill('SA 物资合规岗');
    const { id } = await clickPost(button('提交并直通'), '/api/tasks' + query, 201);
    const itemPath = '/api/items/' + encodeURIComponent(id);
    const specPath = itemPath + '/spec-delivery' + query;
    await page.getByRole('row').filter({ hasText: title }).getByRole('cell', { name: id, exact: true }).click();
    const panel = page.locator('section.spec-delivery');
    const specToggle = panel.locator('.structured-spec > summary');
    const field = (name) => panel.locator('[name="' + name + '"]');
    const stageLabel = (name) => panel.locator('.ch').getByText(name, { exact: true }).waitFor();
    const act = async (name) => {
      const control = panel.getByRole('button', { name, exact: true });
      try {
        return (await clickPost(control, specPath, 200)).current;
      } catch (failure) {
        if (shots) await page.screenshot({ path: join(shots, 'failed-spec-action.png') });
        console.error('规格操作失败', name, (await panel.innerText()).slice(0, 900));
        throw failure;
      }
    };
    const facts = async () => (await get(itemPath + query)).facts;
    const waitForStage = async (stage) => {
      let current;
      for (const deadline = Date.now() + (expectDSH ? 660_000 : 420_000); Date.now() < deadline; await delay(1000)) {
        ({ current } = await get(specPath));
        if (current?.stage === stage) return current;
        assert.notEqual(current?.stage, 'blocked', current?.reason);
        assert.notEqual(current?.stage, 'failed', current?.reason);
      }
      assert.fail('未到达 ' + stage + ' ' + JSON.stringify(current));
    };
    const noMachineWrites = async () => {
      const view = await get(statePath);
      assert.equal(view.commits?.length ?? 0, 0);
      assert.equal(view.versions?.code?.length ?? 0, 0);
      assert.equal((await facts()).filter(({ type }) => ['commit.created', 'test.run', 'build.succeeded', 'item.verified'].includes(type)).length, 0);
    };
    const verifyDocuments = async (state) => {
      for (const [key, label, expected] of documents) {
        assert.match(state.docs[key], expected);
        const summary = panel.getByText(label, { exact: true });
        await summary.waitFor();
        const doc = summary.locator('..').locator('.delivery-doc');
        if (!await doc.isVisible()) await summary.click();
        assert.match(await doc.innerText(), expected);
        await summary.click();
      }
    };

    await stageLabel('可启用规格交付');
    const example = button('填入访客申请示例');
    for (let attempt = 0; attempt < 3 && !await field('fields.0.label').count(); attempt++) {
      await example.waitFor();
      const handle = await example.elementHandle();
      await page.waitForFunction(el => !el.disabled, handle);
      await example.press('Enter');
      await field('fields.0.label').waitFor({ timeout: 1500 }).catch(() => {});
    }
    await field('fields.0.label').waitFor();
    await field('entity').fill('材料主数据登记');
    await field('fields.0.label').fill('材料名称');
    await field('fields.1.label').fill('材料类别');
    await field('fields.1.values').fill('钢材\n辅材');
    const scenarios = [
      ['登记有效材料', '已有材料名称和允许的类别', '登记材料', '生成唯一编号并返回材料'],
      ['拒绝未知类别', '材料类别未定义', '尝试登记材料', '拒绝登记并指出类别错误'],
      ['凭编号查询材料', '已登记一条钢材', '使用登记编号查询', '返回原材料字段'],
      ['查询未知编号', '指定编号未登记', '使用该编号查询', '返回查无记录'],
    ];
    for (const [i, values] of scenarios.entries()) {
      for (const [j, key] of ['title', 'given', 'when', 'then'].entries()) {
        await field('scenarios.' + i + '.' + key).fill(values[j]);
      }
    }
    for (const i of [0, 1, 2]) {
      await field('scenarios.' + i + '.input.name').fill('热轧角钢');
      await field('scenarios.' + i + '.input.kind').fill(i === 1 ? '未分类' : '钢材');
    }
    const saved = await act('保存业务规格');
    assert.equal(saved.stage, 'draft');
    await role('DA');
    const started = await clickPost(button('发起直通'), itemPath + '/run' + query, 202);
    const review = await waitForStage('review');
    await stageLabel('待方案确认');
    assert.equal(await field('entity').isVisible(), false, '只读评审应默认收起规格表单');
    await specToggle.press('Enter');
    await field('entity').waitFor();
    assert.equal(await field('entity').inputValue(), '材料主数据登记');
    await specToggle.press('Enter');
    await field('entity').waitFor({ state: 'hidden' });
    await noMachineWrites();
    await verifyDocuments(review);
    await screenshot('01-before-approval', panel.locator('.ch'));

    await panel.getByText('退回 BA', { exact: true }).click();
    await panel.getByLabel('退回原因').fill('请将类别字段名称与材料字典统一。');
    const returned = await act('退回方案');
    assert.equal(returned.stage, 'returned');
    assert.equal(returned.coding, undefined);
    await noMachineWrites();
    await role('BA');
    await stageLabel('方案已退回');
    assert.equal(await field('entity').isVisible(), false, 'BA 打开已有规格时也应默认收起');
    await specToggle.getByText('展开', { exact: true }).waitFor();
    await specToggle.click();
    await specToggle.getByText('收起', { exact: true }).waitFor();
    const reloadRevision = panel.getByRole('button', { name: '载入最新修订', exact: true });
    if (await reloadRevision.isVisible()) {
      await reloadRevision.click();
      await reloadRevision.waitFor({ state: 'hidden' });
    }
    await field('fields.1.label').fill('材料大类');
    await specToggle.click();
    await field('fields.1.label').waitFor({ state: 'hidden' });
    await specToggle.click();
    assert.equal(await field('fields.1.label').inputValue(), '材料大类', '折叠后应保留未保存的输入');
    const revised = await act('保存业务规格');
    assert.equal(revised.stage, 'review');
    assert.ok(revised.revision > returned.revision);
    assert.match(revised.docs.dataModel, /材料大类/);
    assert.match(revised.docs.contracts, /材料大类/);
    await role('DA');
    await stageLabel('待方案确认');
    await verifyDocuments(revised);
    await noMachineWrites();

    const approved = await act('确认技术方案');
    assert.equal(approved.stage, 'approved');
    assert.deepEqual(approved.docs, revised.docs);
    const verified = await waitForStage('verified');
    await stageLabel('机器验证完成');
    const view = await get(statePath);
    assert.equal(view.specHead.commit, verified.commit);
    assert.equal(view.specHead.round, approved.round);
    assert.equal(view.specHead.revision, approved.revision);
    if (expectDSH) {
      assert.equal(approved.coding.engine, 'dsh-debian');
      assert.equal(approved.coding.session, undefined);
      assert.equal(view.commits[0].isolated, true);
      assert.match(view.commits[0].buildSandbox, /^i3-dsh-build-/);
      assert.match(view.test.sandbox, /^i3-dsh-test-/);
      assert.ok(view.test.pass >= 4);
      assert.equal(view.test.pass, view.test.total);
      assert.equal(verified.coding.engine, 'dsh-debian');
      assert.equal(verified.coding.model, 'deepseek-v4.1-flash');
      assert.match(verified.coding.session, /^session-/);
      assert.equal(verified.coding.designSha, 'sha256:' + createHash('sha256').update(JSON.stringify(approved.docs)).digest('hex'));
      assert.deepEqual(view.specHead.coding, verified.coding);
    } else {
      assert.deepEqual([view.test.pass, view.test.total], [4, 4]);
    }
    assert.deepEqual(verified.docs, approved.docs);
    const events = await facts();
    const event = (type) => events.find((fact) => fact.type === type);
    const approval = events.find(({ type, payload }) => type === 'item.spec-delivery' &&
      payload.action === 'approve');
    assert.ok(approval, '缺少批准事实');
    const committed = event('commit.created');
    const tested = event('test.run');
    const built = event('build.succeeded');
    const done = event('item.verified');
    if (expectDSH) {
      assert.match(verified.coding.sandbox, /^i3-dsh-implement-/);
      assert.match(tested.payload.sandbox, /^i3-dsh-test-/);
      assert.match(built.payload.sandbox, /^i3-dsh-build-/);
      assert.match(built.payload.digest, /^sha256:[a-f0-9]{64}$/);
      assert.deepEqual(['TestAC01', 'TestAC02', 'TestAC03', 'TestAC04'], tested.payload.passed.filter((name) => /^TestAC0[1-4]$/.test(name)).sort());
      if (shots) writeFileSync(join(shots, 'facts.json'), JSON.stringify(
        { unit, id, approval, commit: committed, test: tested, build: built, verified: done,
          approvedVersion: { round: approved.round, revision: approved.revision, approvedBy: approved.approvedBy, coding: approved.coding },
          verifiedVersion: { round: verified.round, revision: verified.revision, commit: verified.commit, coding: verified.coding, trace: verified.trace },
        }, null, 2) + '\n');
      console.log('PASS DSH 根据批准材料写代码，独立 Debian 自测及构建', JSON.stringify({
        coding: verified.coding, testSandbox: tested.payload.sandbox, buildSandbox: built.payload.sandbox, digest: built.payload.digest,
      }));
    }
    assert.ok(approval.seq < committed.seq && committed.seq < tested.seq && tested.seq < built.seq && built.seq < done.seq);
    console.log('PASS 页面创建、评审退回重提及批准后机器验证', JSON.stringify({
      project: created.id, unit, id, instance: started.instance, review: review.revision, returned: returned.revision,
      revised: revised.revision, approved: approved.revision, commit: verified.commit, digest: view.commits[0].digest,
      seq: { approval: approval.seq, commit: committed.seq, test: tested.seq, build: built.seq, verified: done.seq },
      pass: view.test.pass, total: view.test.total,
    }));

    const openBuild = () => page.locator('.sidebar .trow.sub2').filter({ hasText: /^\s*构建\s*$/ }).click();
    await openBuild();
    await page.locator('.ptab').getByText('源码与流水线', { exact: true }).click();
    await button('查看批准设计').waitFor();
    if (expectDSH) await page.getByText('DSH · deepseek-v4.1-flash', { exact: true }).waitFor();
    assert.equal(await page.getByText('这一版代码是怎么来的', { exact: true }).count(), 0);
    assert.equal(await page.getByText('代码里没有对应用例', { exact: true }).count(), 0);
    await screenshot('02-source-link', button('查看批准设计'));
    await button('查看批准设计').click();
    await panel.getByText('历史只读', { exact: true }).waitFor();
    assert.equal(await field('entity').isVisible(), false, '批准设计应默认收起结构化表单');
    assert.equal(await panel.getByLabel('历史版本').inputValue(), approved.round + ':' + approved.revision + ':approved');
    await verifyDocuments(approved);
    await screenshot('03-approved-design', panel.locator('.ch'));
    console.log('PASS 源码链接打开批准设计', JSON.stringify({ commit: verified.commit, revision: approved.revision }));

    await button('前往验证').click();
    await role('BA');
    if (expectDSH) {
      await page.getByText('测试与构建已在独立容器完成。此制品需在独立环境中运行。', { exact: true }).waitFor();
      const trace = page.getByRole('region', { name: '规格追踪' });
      assert.equal(await trace.locator('li').count(), 4);
      await screenshot('04-isolated-verification', trace);
    } else {
      const summary = page.getByText('运行验收实例 · ' + verified.commit, { exact: true });
      await summary.click();
      const runtime = page.locator('details').filter({ has: summary });
      const fields = { name: '热轧角钢', kind: '钢材' };
      await runtime.getByLabel('登记字段（JSON）').fill(JSON.stringify(fields));
      const registered = await clickPost(runtime.getByRole('button', { name: '登记', exact: true }), '/api/units/' + unit + '/spec-preview', 200);
      assert.equal(registered.status, 201);
      assert.ok(registered.result.id);
      await runtime.getByLabel('登记编号').fill(registered.result.id);
      const found = await clickPost(runtime.getByRole('button', { name: '查询', exact: true }), '/api/units/' + unit + '/spec-preview', 200);
      assert.equal(found.status, 200);
      assert.deepEqual(found.result.fields, fields);
      await runtime.getByRole('status').filter({ hasText: 'HTTP 200' }).waitFor();
      await screenshot('04-material-runtime', summary);
      console.log('PASS 页面登记和按编号查询', JSON.stringify({ register: registered.status, lookup: found.status, commit: found.commit }));
    }

    await role('DA');
    await page.locator('.sidebar .trow.sub').filter({ hasText: project }).click();
    await page.getByRole('row').filter({ hasText: title }).getByRole('cell', { name: id, exact: true }).click();
    const reopened = await act('开启新轮次');
    assert.equal(reopened.round, approved.round + 1);
    await openBuild();
    await page.locator('.ptab').getByText('源码与流水线', { exact: true }).click();
    await button('查看批准设计').click();
    await panel.getByText('历史只读', { exact: true }).waitFor();
    assert.equal(await panel.getByLabel('历史版本').inputValue(), approved.round + ':' + approved.revision + ':approved');
    console.log('PASS 重开后源码仍指向已批准的旧轮次 ' + approved.round + ':' + approved.revision);

  } finally {
    await browser.close();
  }
})().catch((error) => { console.error(error); process.exitCode = 1; });
