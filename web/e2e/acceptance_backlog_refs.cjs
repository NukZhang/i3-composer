// 在真实 Dapr 与隔离账本上核对「工作项回到锁定原文」与 Test List（#157、#158）。
const assert = require('node:assert/strict');
const { withBacklog } = require('./backlog_fixture.cjs');

const prd = [
  '## US-001 登记领料',
  '作为仓管员，我希望登记领料，以便追踪库存。',
  '- Acceptance: AC-001',
  '- Task: 校验领料单',
  '',
  '## US-002 打印凭条',
  '作为仓管员，我希望打印凭条，以便交接留痕。',
].join('\n');
const at = [
  '## AC-001 登记成功',
  'Story: US-001',
  'Given 仓库已有领料单',
  'When 仓管员登记领料',
  'Then 系统保存领料记录',
].join('\n');
let passed = 0;
function pass(label) {
  passed++;
  console.log('PASS ' + label);
}

const refPath = (base, job, ref) => {
  const q = new URLSearchParams({
    generation: job.id, snapshotSeq: String(job.snapshotSeq), kind: ref.kind,
    v: ref.version, digest: ref.digest, startLine: String(ref.startLine), endLine: String(ref.endLine),
  });
  return base + '/backlog-ref?' + q.toString();
};

withBacklog({ name: 'refs', prd, at }, async ({
  page, panel, role, request, lock, generate, generationURL, waitGeneration, open, facts, screenshot, saveFacts,
}) => {
  const unitPath = '/api/projects/' + request.project + '/units/' + request.unit;
  const snapshot = await lock();
  const job = await waitGeneration((await generate(snapshot)).id);
  assert.equal(job.status, 'generated', job.error);
  const prdPin = snapshot.pins.find(pin => pin.kind === 'prd');
  const atPin = snapshot.pins.find(pin => pin.kind === 'at');

  // —— Test List（#157）：每条带编号、关联 Story、依据与 Given/When/Then。
  const list = await request('GET', generationURL(job.id) + '/tests');
  assert.equal(list.confirmable, true, JSON.stringify(list));
  assert.deepEqual(list.staleStories, []);
  assert.equal(list.tests.length, 1);
  const [test] = list.tests;
  assert.equal(test.id, 'AC-001');
  assert.deepEqual(test.storyIds, ['US-001']);
  assert.deepEqual([test.given, test.when, test.then], ['仓库已有领料单', '仓管员登记领料', '系统保存领料记录']);
  assert.deepEqual(test.sources.map(source => source.kind), ['at']);
  assert.equal(test.sources[0].version, atPin.version);
  pass('Test List 返回编号、关联 Story、AT 依据与 Given/When/Then');

  // —— 工作项回到锁定段落（#158）：按锁定快照逐行回读。
  const detail = await request('GET', generationURL(job.id));
  const story = detail.draft.stories.find(entry => entry.id === 'US-002');
  const task = detail.draft.tasks.find(entry => entry.id === 'US-001-T1');
  assert(story && task, JSON.stringify(detail.draft));
  const storyRef = story.sources.find(source => source.kind === 'prd');
  const taskRef = task.sources.find(source => source.kind === 'prd');
  const storyView = await request('GET', refPath(unitPath, job, storyRef));
  assert.equal(storyView.stale, false);
  assert.equal(storyView.version, prdPin.version);
  assert.equal(storyView.digest, prdPin.digest);
  assert.equal(storyView.text, prd.split('\n').slice(storyRef.startLine - 1, storyRef.endLine).join('\n'));
  assert.match(storyView.text, /US-002 打印凭条/);
  const taskView = await request('GET', refPath(unitPath, job, taskRef));
  assert.equal(taskView.text, '校验领料单');
  pass('Story 与 Task 的来源都读回锁定快照里的原文段落');

  // —— 换版后仍按锁定快照回读，不拿新正文顶替。
  await role('BA');
  await request('POST', '/api/artifacts?pbc=' + request.unit, { artifact: 'prd', text: '# 完全换掉的需求\n只剩一句。\n' }, 201);
  await role('PA');
  const again = await request('GET', refPath(unitPath, job, storyRef));
  assert.equal(again.stale, false);
  assert.equal(again.version, prdPin.version);
  assert.equal(again.text, storyView.text);
  pass('PRD 换版后仍读回生成时锁定的那一版');

  // —— 参数边界：末行早于首行、未知类别回 400；别的生成任务回 404。
  const path = refPath(unitPath, job, storyRef);
  const replaced = (from, to) => path.replace(from, to);
  for (const broken of [
    replaced('kind=prd', 'kind=nope'),
    replaced('endLine=' + storyRef.endLine, 'endLine=' + (storyRef.startLine - 1)),
    replaced('snapshotSeq=' + job.snapshotSeq, 'snapshotSeq=x'),
  ]) {
    await request('GET', broken, undefined, 400);
  }
  await request('GET', replaced('generation=' + encodeURIComponent(job.id), 'generation=nope'), undefined, 404);
  pass('参数不合法回 400，未知生成任务回 404');

  // —— 页面：Backlog 面板里点击 Story 来源与 Test List 依据，读到同一段锁定原文。
  await open();
  const draft = panel.getByRole('region', { name: 'Backlog 草稿', exact: true });
  const storyRows = draft.getByRole('table', { name: 'Story 列表', exact: true }).locator('tbody').getByRole('row');
  await storyRows.filter({ hasText: 'US-002' }).getByRole('button', { name: /US-002/ }).click();
  const pre = draft.locator('pre[aria-label="锁定来源段落"]');
  await pre.waitFor();
  assert.equal(await pre.textContent(), storyView.text);
  await screenshot(draft, '01-story-locked-source.png');

  const tests = draft.getByTestId('backlog-tests');
  await tests.getByTestId('backlog-test-AC-001').waitFor();
  await tests.getByText('仓库已有领料单', { exact: true }).waitFor();
  await tests.getByText('系统保存领料记录', { exact: true }).waitFor();
  await tests.getByTestId('test-source-AC-001-0').click();
  const testPre = tests.locator('pre[aria-label="用例依据段落"]');
  await testPre.waitFor();
  assert.equal(await testPre.textContent(), at);
  await screenshot(tests, '02-test-list.png');
  pass('页面 Story 来源与 Test List 依据都显示锁定原文');

  // —— 引用失效：直接篡改版本号，页面与接口都判「判不了」，不显示正文。
  const tampered = replaced('v=' + encodeURIComponent(storyRef.version), 'v=0.0.1');
  const stale = await request('GET', tampered);
  assert.equal(stale.stale, true);
  assert.equal(stale.text, '');
  assert.match(stale.reason, /来源引用失效/);
  pass('版本对不上时报失效且不返回正文');

  saveFacts({
    job: { id: job.id, snapshotSeq: job.snapshotSeq },
    prdPin, atPin,
    storyView, taskView, test, facts: (await facts()).slice(-6),
  });
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => console.log(`SUMMARY ${passed}/6 passed`));
