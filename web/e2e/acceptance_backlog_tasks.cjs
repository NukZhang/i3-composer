// 用真实 PRD 解析、Dapr 生成和角色会话验收 Task 依赖。
const assert = require('node:assert/strict');
const { withBacklog, readJSON } = require('./backlog_fixture.cjs');

const storyPRD = [
  '## US-001 登记领料',
  '作为仓管员，我希望登记领料，以便追踪库存。',
  '- Acceptance: AC-001',
].join('\n');
const chainPRD = storyPRD + [
  '',
  '- Task: 人工核对库存 [id: US-001-T1] [type: 验证] [output: 对账记录] [responsible: manual] [owner: DA]',
  '- Task: 编写领料接口 [id: US-001-T2] [type: 实现] [output: HTTP 接口] [responsible: agent] [depends-on: US-001-T1]',
].join('\n');
const cyclePRD = storyPRD + [
  '',
  '- Task: 生成库存表 [id: US-001-T1] [responsible: agent] [depends-on: US-001-T2]',
  '- Task: 导入原始记录 [id: US-001-T2] [responsible: agent] [depends-on: US-001-T1]',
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

withBacklog({ name: 'tasks', prd: chainPRD, at }, async ({
  page, panel, role, updatePRD, request, lock, generate, generationURL, waitGeneration,
  open, openGeneration, facts, screenshot, saveFacts,
}) => {
  const generateDraft = async () => {
    const snapshot = await lock();
    const job = await waitGeneration((await generate(snapshot)).id);
    assert.equal(job.status, 'generated', job.error);
    return job;
  };
  const chain = await generateDraft();
  const taskURL = generationURL(chain.id) + '/tasks';
  const completionURL = taskURL + '/US-001-T1/completion';
  const agentURL = taskURL + '/US-001-T2/completion';
  const tasks = panel.getByRole('region', { name: 'Task 拆解与依赖', exact: true });
  const confirmation = tasks.getByTestId('backlog-task-confirmation');
  const card = (title) => tasks.getByRole('article').filter({ hasText: title });
  const human = card('人工核对库存');
  const engineer = card('编写领料接口');
  const save = human.getByRole('button', { name: '提交完成依据', exact: true });
  const startView = await request('GET', taskURL);

  assert(startView.latest && startView.confirmation.eligible);
  assert.equal(startView.tasks[0].id, 'US-001-T1');
  assert.equal(startView.tasks[0].storyId, 'US-001');
  assert.equal(startView.tasks[0].type, '验证');
  assert.equal(startView.tasks[0].output, '对账记录');
  assert.equal(startView.tasks[0].owner, 'DA');
  assert.equal(startView.tasks[0].responsibleType, 'manual');
  assert.equal(startView.tasks[1].status, 'blocked');
  assert.deepEqual(startView.tasks[1].waitingOn, ['US-001-T1']);

  await open();
  await tasks.waitFor();
  await human.getByText('对账记录', { exact: true }).waitFor();
  await confirmation.getByText('Task 计划校验通过', { exact: true }).waitFor();
  await engineer.getByText('等待依赖', { exact: true }).waitFor();
  await engineer.getByText(/US-001-T1/).first().waitFor();
  await save.waitFor();
  await screenshot(tasks, '01-blocked-by-manual-task.png');
  pass('Story 下列出人工、Agent Task 的类型、输出物、角色与依赖，未完成时下游受阻');

  const evidence = '核对领料单 L-107 与库存表，数量一致。';
  const beforeDenied = await facts();
  const anonymous = await fetch(new URL(completionURL, page.url()), {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ evidence, role: 'DA' }),
  });
  assert.equal(anonymous.status, 403);
  await role('BA');
  await request('POST', agentURL, { evidence }, 403);
  await request('POST', completionURL, { evidence: '  ' }, 400);
  assert.deepEqual(await facts(), beforeDenied);
  pass('越权、为 Agent 代签及空依据被拒，均未写入账本');

  await human.getByLabel('完成依据', { exact: true }).fill(evidence);
  const [completionResponse] = await Promise.all([
    page.waitForResponse((res) => new URL(res.url()).pathname === completionURL && res.request().method() === 'POST'),
    save.click(),
  ]);
  const completed = await readJSON(completionResponse, 201);
  const replay = await request('POST', completionURL, { evidence }, 200);
  assert.deepEqual(replay, completed);
  await human.getByText(evidence, { exact: true }).waitFor();
  await engineer.getByText('可开始', { exact: true }).waitFor();
  const after = await request('GET', taskURL);
  assert.equal(after.tasks[0].status, 'completed');
  assert.equal(after.tasks[0].completion.actor, 'BA');
  assert.equal(after.tasks[0].completion.evidence, evidence);
  assert.equal(after.tasks[1].status, 'ready');
  assert.deepEqual(after.tasks[1].waitingOn || [], []);
  const onLedger = (await facts()).filter((fact) => fact.type === 'backlog.task.completed');
  assert.equal(onLedger.length, 1);
  assert.equal(onLedger[0].seq, after.tasks[0].completion.seq);
  assert.equal(onLedger[0].actor, 'BA');
  await screenshot(tasks, '02-manual-evidence-unlocks.png');
  pass('BA 为分工给 DA 的人工任务提交依据后下游解锁，同一依据重发保留一条完成事实');

  await updatePRD(cyclePRD);
  const cycle = await generateDraft();
  const cycleURL = generationURL(cycle.id) + '/tasks';
  const cycleView = await request('GET', cycleURL);
  assert(cycleView.latest);
  assert.equal(cycleView.confirmation.eligible, false);
  const issue = cycleView.confirmation.issues.find(({ kind }) => kind === 'cycle');
  assert.deepEqual(issue.path, ['US-001-T1', 'US-001-T2', 'US-001-T1']);
  assert(cycleView.tasks.every((task) => task.status === 'blocked'));
  await openGeneration(cycle.id);
  await confirmation.getByText('Task 计划不可确认', { exact: true }).waitFor();
  await confirmation.getByText(/US-001-T1.*US-001-T2.*US-001-T1/).waitFor();
  await screenshot(tasks, '03-cycle-path.png');
  pass('新草稿的循环依赖阻断 Task 计划确认资格，页面给出完整环路');

  await role('DA');
  await openGeneration(chain.id);
  assert.equal((await request('GET', taskURL)).latest, false);
  await request('POST', completionURL, { evidence }, 409);
  await human.getByText(evidence, { exact: true }).waitFor();
  await confirmation.getByText('历史草稿 · 只读', { exact: true }).waitFor();
  assert.equal(await save.count(), 0);
  assert.equal((await facts()).filter((fact) => fact.type === 'backlog.task.completed').length, 1);
  saveFacts({ chainID: chain.id, cycleID: cycle.id, startView, after, cycleView, onLedger });
  pass('历史生成保留已提交证据并只读，新版本同号任务未串用旧事实');
}).then(() => console.log(`SUMMARY ${passed}/${passed} passed`)).catch((error) => {
  console.error('FATAL', error);
  process.exitCode = 1;
});
