// 在真实 Dapr 和隔离验收账本上核对 Story 工作台与历史快照。
const assert = require('node:assert/strict');
const { mkdirSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const tag = (process.env.RUN_TAG || Date.now().toString(36)).replace(/[^a-z0-9]/gi, '').slice(0, 12).toLowerCase();
const shots = process.env.SHOTS;
const pbc = 'story-' + tag;
const projectName = 'Backlog Story 专项 ' + tag;
const expectedSnippet = [
  '## US-002 审核领料',
  '作为库管主管，我希望审核领料，以便阻止未经批准的出库。',
  '- Priority: P2',
  '- Depends on: US-001',
  '- Acceptance: AC-009',
].join('\n');
const prd = [
  '# 库存领料要求',
  '## US-001 登记领料',
  '作为仓管员，我希望登记领料，以便追踪库存。',
  '- Priority: P1',
  '',
  expectedSnippet,
  '- Task: 校验领料审批权限',
].join('\n');
// 普通正文可锁定。保留 AT，验证空 Story 来自 PRD 解析结果，且独立用例仍可展示。
const replacementPrd = '领料申请须保留单号与申请日期。库存管理员每天盘点余量，差异由审核人员复核。';
const acceptanceTest = [
  '# 领料验收',
  '## AC-002 审核通过',
  'Story: US-002',
  'Given 仓库已有待审核的领料单',
  'When 库管主管通过审核',
  'Then 领料单记为已审核',
].join('\n');
let passed = 0;

async function json(response, expected) {
  const status = response.status();
  const body = await response.text();
  assert.equal(status, expected, `HTTP ${status}，预期 ${expected}：${body}`);
  return JSON.parse(body);
}

function pass(label) {
  passed++;
  console.log('PASS ' + label);
}

const label = ({ id, title }) => `${id} ${title}`;

function assertSource(entry, snapshot, kind, startLine, endLine) {
  const pin = snapshot.pins.find(input => input.kind === kind);
  assert(pin, `快照缺少 ${kind} 锁定来源`);
  const { version, sourceSeq, digest } = pin;
  assert.deepEqual(entry.sources.find(source => source.kind === kind), {
    kind, version, sourceSeq, digest, startLine, endLine,
  });
  return pin;
}

(async () => {
  await requirePubsub(base);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(30000);
    const panel = page.getByRole('region', { name: 'Backlog 草稿生成', exact: true });
    const draft = panel.getByRole('region', { name: 'Backlog 草稿', exact: true });
    const storyTable = draft.getByRole('table', { name: 'Story 列表', exact: true });
    const storyRows = storyTable.locator('tbody').getByRole('row');
    const historyTable = panel.getByRole('table', { name: '生成历史', exact: true });
    const snippet = draft.locator('pre[aria-label="锁定来源段落"]');
    const heading = (entry) => page.getByRole('heading', { name: label(entry), exact: true });
    const storyDetail = (entry) => draft.getByRole('article').filter({ has: heading(entry) });
    const storyButton = (entry) => storyRows.getByRole('button', { name: entry.title });
    const request = async (method, path, data, expected = 200) => {
      return json(await page.request.fetch(new URL(path, base).href, { method, data }), expected);
    };
    const upload = async (path, name, mimeType, content) => {
      return json(await page.request.post(new URL(path, base).href, {
        multipart: { file: { name, mimeType, buffer: Buffer.from(content) } },
      }), 201);
    };
    const role = async (name) => {
      const button = page.locator('.rolebar').getByRole('button', { name, exact: true });
      await button.click();
      await page.locator('.rolebar .rolebtn.on').and(button).waitFor();
      assert.equal((await request('GET', '/api/inbox')).role, name);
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
    await request('POST', '/api/units', { id: pbc, name: '领料审核 PBC', proj: project, kind: 'pbc' }, 201);
    const unitPath = `/api/projects/${project}/units/${pbc}`;
    const inputsPath = unitPath + '/backlog-inputs';
    const generationsPath = unitPath + '/backlog-generations';
    const save = (kind, content) => request('POST', '/api/artifacts?pbc=' + pbc, { artifact: kind, text: content }, 201);
    const readGeneration = (id) => request('GET', generationsPath + '/' + encodeURIComponent(id));
    const readLockedPRD = (snapshot) => request('GET', `${inputsPath}/${snapshot.seq}/prd`);
    const generate = async () => {
      const ready = await request('GET', inputsPath);
      assert.equal(ready.ready, true, JSON.stringify(ready));
      const snapshot = await request('POST', inputsPath, { token: ready.token }, 201);
      assert.equal(snapshot.by, 'PA');
      const binding = { snapshotSeq: snapshot.seq, snapshotHash: snapshot.hash };
      const submitted = await request('POST', generationsPath, binding, 202);
      assert(submitted.id, '生成接口没有返回 Dapr 实例号');
      const deadline = Date.now() + 30000;
      let detail = await readGeneration(submitted.id);
      while (detail.status === 'queued' && Date.now() < deadline) {
        await delay(400);
        detail = await readGeneration(submitted.id);
      }
      assert.equal(detail.status, 'generated', detail.error || JSON.stringify(detail));
      assert.equal(detail.id, submitted.id);
      assert.equal(detail.snapshotSeq, binding.snapshotSeq);
      assert.equal(detail.snapshotHash, binding.snapshotHash);
      assert.equal(detail.by, 'PA');
      assert(detail.draft, '已生成的任务缺少草稿');
      return { snapshot, detail };
    };

    await role('BA');
    await upload('/api/projects/' + project + '/brd/uploads', 'brd.md', 'text/markdown', '# 仓库领料\n跟踪出库。');
    await save('at', acceptanceTest);
    // PRD 归 PA（#143/#178），AT、BRD 归 BA。
    await role('PA');
    const savedPRD = await save('prd', prd);
    await save('ad', '# 领料设计\n按领料单号登记与审核。');
    await upload('/api/prototype-deliveries?pbc=' + pbc, 'prototype.html', 'text/html', '<!doctype html><h1>领料审核</h1>');
    const first = await generate();
    const { stories, tasks, tests, gaps, emptyReason } = first.detail.draft;
    assert.deepEqual(stories.map(({ id, title }) => [id, title]), [
      ['US-001', '登记领料'],
      ['US-002', '审核领料'],
    ]);
    assert.deepEqual(tasks.map(({ id, storyId, title }) => [id, storyId, title]), [
      ['US-002-T1', 'US-002', '校验领料审批权限'],
    ]);
    assert.deepEqual(tests.map(({ id, title, storyIds }) => [id, title, storyIds]), [
      ['AC-002', '审核通过', ['US-002']],
    ]);
    const [registration, approval] = stories;
    const [task] = tasks;
    const [test] = tests;
    assert.deepEqual(registration.dependsOn, []);
    assert.deepEqual(registration.acceptanceIds, []);
    assert.deepEqual(approval.dependsOn, [registration.id]);
    assert.deepEqual(approval.acceptanceIds, [test.id]);
    const pending = { storyId: approval.id, testId: 'AC-009', reason: 'PRD 引用的验收编号在当前 AT 中缺失' };
    const unrelatedGap = { storyId: registration.id, testId: '', reason: 'Story 缺少完整且明确关联的验收测试' };
    assert.deepEqual(gaps, [pending, unrelatedGap]);
    assert.equal(emptyReason, '');
    const firstPRDPin = assertSource(approval, first.snapshot, 'prd', 6, 10);
    assert.equal(firstPRDPin.version, savedPRD.version);
    assertSource(task, first.snapshot, 'prd', 11, 11);
    assertSource(test, first.snapshot, 'at', 2, 6);
    pass('真实生成返回两条 Story、依赖、关联任务、双向 AT 和待确认项');

    await page.reload();
    await page.locator('.sidebar .trow.sub').filter({ hasText: projectName }).click();
    await page.locator(`.sidebar [data-unit="${pbc}"]`).click();
    await page.locator('.ptabs').getByRole('button', { name: 'Backlog', exact: true }).click();

    const verifyStoryRows = async () => {
      await storyTable.waitFor();
      for (const story of stories) {
        const row = storyRows.filter({ has: page.getByRole('button', { name: story.title }) });
        await storyButton(story).waitFor();
        const text = await row.innerText();
        for (const field of [story.id, story.title, story.role, story.capability, story.value, story.priority, '草稿',
          story.acceptanceIds.join('、') || '未关联']) {
          assert(text.includes(field), `列表缺少 ${story.id} 的字段 ${field}`);
        }
      }
      assert.equal(await storyRows.count(), stories.length);
    };
    const selectApproval = async () => {
      await storyDetail(registration).waitFor();
      assert.equal(await storyDetail(approval).count(), 0);
      await storyButton(approval).click();
      const selected = storyDetail(approval);
      const heading = selected.getByRole('heading', { name: label(approval), exact: true });
      await heading.waitFor();
      assert.equal(await heading.evaluate(element => element === document.activeElement), true);
      assert.equal(await storyDetail(registration).count(), 0);
      return selected;
    };
    await verifyStoryRows();
    await screenshot(storyTable, '01-story-list.png');
    const selected = await selectApproval();
    const group = (name) => selected.getByText(name, { exact: true }).locator('..');
    await group('关联任务').getByText(label(task), { exact: true }).waitFor();
    await group('关联 Test List').getByText(label(test), { exact: true }).waitFor();
    await group('依赖 Story').getByText(label(registration), { exact: true }).waitFor();
    await group('待确认项').getByText(`${pending.testId} ${pending.reason}`, { exact: true }).waitFor();
    assert(!(await group('待确认项').innerText()).includes(unrelatedGap.reason));
    pass('列表显示两条真实 Story，点击第二条后专用详情只显示该条的关系和待确认项');

    await role('PA');
    const savedReplacement = await save('prd', replacementPrd);
    const second = await generate();
    const secondPRDPin = second.snapshot.pins.find(input => input.kind === 'prd');
    assert(secondPRDPin, '第二份快照缺少可用 PRD');
    assert.equal(secondPRDPin.version, savedReplacement.version);
    assert.notEqual(secondPRDPin.version, firstPRDPin.version);
    assert.notEqual(secondPRDPin.digest, firstPRDPin.digest);
    assert(secondPRDPin.sourceSeq > firstPRDPin.sourceSeq);
    assert(second.snapshot.seq > first.snapshot.seq);
    assert.notEqual(second.snapshot.hash, first.snapshot.hash);
    assert.notEqual(second.detail.id, first.detail.id);
    const oldSource = await readLockedPRD(first.snapshot);
    const newSource = await readLockedPRD(second.snapshot);
    assert.deepEqual(oldSource, { ...firstPRDPin, text: prd });
    assert.deepEqual(newSource, { ...secondPRDPin, text: replacementPrd });
    const emptyDraft = second.detail.draft;
    assert.deepEqual(emptyDraft.stories, []);
    assert.deepEqual(emptyDraft.tasks, []);
    assert.match(emptyDraft.emptyReason, /PRD.*Story/);
    assert.deepEqual(emptyDraft.tests.map(({ id, storyIds }) => [id, storyIds]), [[test.id, []]]);
    const outsideScope = { storyId: approval.id, testId: test.id, reason: 'AT 引用的 Story 不在当前 Backlog 范围' };
    assert.deepEqual(emptyDraft.gaps, [outsideScope]);
    pass('非空 PRD 新版本可锁定并完成生成，后端返回真实的 Story 空态和独立 AT');

    const history = (await request('GET', generationsPath)).generations;
    assert.deepEqual(history.map(job => job.id), [second.detail.id, first.detail.id]);
    const finalFacts = (await request('GET', '/api/facts?pbc=' + pbc)).facts;
    for (const [{ snapshot, detail }, [storyCount, taskCount, testCount], lockedPRD] of [
      [first, [2, 1, 1], oldSource],
      [second, [0, 0, 1], newSource],
    ]) {
      const { draft: body, workers, progress, ...summary } = detail;
      assert.deepEqual(history.find(job => job.id === detail.id), summary);
      assert.deepEqual([summary.storyCount, summary.taskCount, summary.testCount], [storyCount, taskCount, testCount]);
      assert.deepEqual(progress.artifacts, [
        { kind: 'stories', count: storyCount }, { kind: 'tasks', count: taskCount }, { kind: 'tests', count: testCount },
      ]);
      const lockFact = finalFacts.find(fact => fact.seq === snapshot.seq);
      assert.equal(lockFact.type, 'backlog.inputs.locked');
      assert.equal(lockFact.actor, snapshot.by);
      assert.deepEqual(lockFact.payload, { projectId: project, unitId: pbc, registrySeq: snapshot.registrySeq });
      const sourceFact = finalFacts.find(fact => fact.seq === lockedPRD.sourceSeq);
      assert.equal(sourceFact.type, 'artifact.drafted');
      assert.equal(sourceFact.actor, 'PA');
      assert.equal(sourceFact.payload.t, 'prd');
      assert.equal(sourceFact.payload.v, lockedPRD.version);
      assert.equal(sourceFact.payload.md, lockedPRD.text);
      const generationFacts = finalFacts.filter(fact => fact.payload?.id === detail.id)
        .sort((left, right) => left.seq - right.seq);
      assert.deepEqual(generationFacts.map(fact => fact.type), [
        'backlog.generation.requested',
        'backlog.generation.progressed', 'backlog.generation.progressed',
        'backlog.generation.progressed', 'backlog.generation.progressed',
        'backlog.generation.finished',
      ]);
      const requested = generationFacts[0];
      const completed = generationFacts.at(-1);
      assert.deepEqual(generationFacts.slice(1, -1).map(fact => fact.payload.stage), ['plan', 'plan', 'checks', 'checks']);
      assert.equal(requested.actor, detail.by);
      assert.deepEqual(requested.payload, {
        id: detail.id, projectId: project, unitId: pbc, registrySeq: snapshot.registrySeq,
        snapshotSeq: detail.snapshotSeq, snapshotHash: detail.snapshotHash, workflowVersion: 2,
      });
      assert.equal(completed.actor, 'i3-backlog');
      assert.deepEqual(completed.payload.workers, workers);
      assert.deepEqual(workers, ['PA', 'DA']);
      assert.equal(body.stories.length, storyCount);
      assert(snapshot.seq < requested.seq && requested.seq < completed.seq);
    }
    pass('两条生成摘要、输入版本和完成结果与同一单元的事实流一致');

    await panel.getByRole('button', { name: '刷新生成记录', exact: true }).click();
    const openGeneration = async ({ snapshot, detail }) => {
      const button = historyTable.getByRole('button', { name: detail.id, exact: true });
      const row = historyTable.getByRole('row').filter({
        has: page.getByRole('button', { name: detail.id, exact: true }),
      });
      await row.getByText(snapshot.hash, { exact: true }).waitFor();
      await button.click();
      await row.getByText('已生成', { exact: true }).waitFor();
    };
    const verifyEmptyStory = async () => {
      await draft.getByText(emptyDraft.emptyReason, { exact: true }).waitFor();
      await draft.getByRole('heading', { name: label(test), exact: true }).waitFor();
      assert.equal(await storyTable.count(), 0);
      assert.equal(await snippet.count(), 0);
      assert.equal(await draft.getByRole('article').count(), 1, '空态草稿只应保留独立 AT');
      assert.equal(await draft.getByText('这份草稿没有可拆出的 Story。', { exact: true }).count(), 0);
    };
    await openGeneration(second);
    await verifyEmptyStory();
    await screenshot(draft, '02-empty-story-list.png');
    pass('空态显示服务端原因，Story 表格和详情消失，独立 AT 仍可见');

    await openGeneration(first);
    await verifyStoryRows();
    assert.equal(await draft.getByText(emptyDraft.emptyReason, { exact: true }).count(), 0);
    assert.equal(await draft.getByText(new RegExp(outsideScope.reason)).count(), 0);
    const historicalDetail = await selectApproval();
    await historicalDetail.getByRole('button', { name: /^查看来源.*\bPRD\b/ }).click();
    const historicalSnippet = historicalDetail.locator('pre[aria-label="锁定来源段落"]');
    await historicalSnippet.waitFor();
    const renderedSnippet = await historicalSnippet.textContent();
    assert.equal(renderedSnippet, expectedSnippet);
    const ref = approval.sources.find(source => source.kind === 'prd');
    assert.equal(renderedSnippet, oldSource.text.split('\n').slice(ref.startLine - 1, ref.endLine).join('\n'));
    await screenshot(historicalDetail, '03-historical-story-source.png');
    await screenshot(historyTable, '04-generation-history.png');
    await openGeneration(second);
    await verifyEmptyStory();

    if (shots) {
      const evidence = { project, pbc, first, second, history, oldSource, newSource, renderedSnippet, finalFacts };
      writeFileSync(join(shots, 'facts.json'), JSON.stringify(evidence, null, 2) + '\n');
    }
    pass('切换历史只显示所选代的行，替换 PRD 后仍逐字显示锁定的旧段落');
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => console.log(`SUMMARY ${passed}/6 passed`));
