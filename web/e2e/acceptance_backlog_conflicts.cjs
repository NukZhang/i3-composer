// 在真实 Dapr 与隔离账本上核对「集中处理待确认项」（US-017 / #159）。
// 断言数：8。依赖顺序：无——自己建项目、单元与五类输入。
const assert = require('node:assert/strict');
const { withBacklog } = require('./backlog_fixture.cjs');

// PRD 与 AT 对同一条规则写了两套口径：冻结期限 7 天 vs 10 天。
// US-002 不受影响，用来证明拦截只落在点到这条口径的工作项上。
const prd = [
  '## US-001 登记领料逾期',
  '作为仓管员，我希望超期领料被冻结，以便控制损耗。',
  '冻结期限：7 天',
  '- Task: 校验领料单',
  '',
  '## US-002 打印凭条',
  '作为仓管员，我希望打印凭条，以便交接留痕。',
].join('\n');
const at = [
  '## AC-001 超期领料被冻结',
  'Story: US-001',
  'Given 领料单已超期',
  'When 仓管员提交领料',
  'Then 领料被冻结',
  '冻结期限：10 天',
  '',
  '## AC-002 打印成功',
  'Story: US-002',
  'Given 已领料',
  'When 打印凭条',
  'Then 留痕',
].join('\n');

let passed = 0;
function pass(label) {
  passed++;
  console.log('PASS ' + label);
}

withBacklog({ name: 'conflicts', prd, at }, async ({
  page, panel, role, request, lock, generate, generationURL, waitGeneration, open, openGeneration, facts, screenshot, saveFacts,
}) => {
  const unitPath = '/api/projects/' + request.project + '/units/' + request.unit;
  const snapshot = await lock();
  const job = await waitGeneration((await generate(snapshot)).id);
  assert.equal(job.status, 'generated', job.error);

  // —— 生成结果里带一条阻塞待确认项，双方原文与受影响 Story 都在。
  const detail = await request('GET', generationURL(job.id));
  const conflicts = detail.draft.conflicts || [];
  assert.equal(conflicts.length, 1, JSON.stringify(detail.draft));
  const [conflict] = conflicts;
  assert.equal(conflict.blocking, true);
  assert.equal(conflict.status, 'open');
  assert.equal(conflict.rule, '冻结期限');
  assert.equal(conflict.prd.text, '冻结期限：7 天');
  assert.equal(conflict.at.text, '冻结期限：10 天');
  assert.deepEqual(conflict.storyIds, ['US-001']);
  pass('生成 Backlog 时形成阻塞冲突项，带双方原文与受影响 Story');

  // —— 未答复就发起执行：拦下并点名，账本里不留 item.run.started。
  const create = (title, accept) => request('POST', '/api/items?pbc=' + request.unit, { title, accept, data: ['fee.claim.order'] }, 201);
  const blockedItem = (await create('超期领料冻结', ['当领料单超期 7 天，则领料被冻结（冻结期限）'])).id;
  const unrelated = (await create('打印凭条', ['当领料已完成 1 次，则打印凭条留痕'])).id;
  await role('DA');
  await request('POST', `/api/items/${blockedItem}/run?pbc=${request.unit}`, undefined, 400).then(error => {
    assert.match(error.message, new RegExp(conflict.id));
    assert.match(error.message, /冻结期限/);
  });
  await role('PA');
  const ledger = await facts();
  const since = ledger.filter(fact => fact.type === 'item.run.started' && fact.payload && fact.payload.id === blockedItem);
  assert.equal(since.length, 0, '被拦下的发起不该落 item.run.started');
  const rejected = ledger.filter(fact => fact.type === 'item.admit.rejected' && fact.payload && fact.payload.id === blockedItem);
  assert.equal(rejected.length, 1, JSON.stringify(ledger.slice(-4)));
  assert.ok(rejected[0].seq > 0 && rejected[0].payload.by === 'DA', JSON.stringify(rejected[0]));
  assert.match(rejected[0].payload.reasons.join('\n'), new RegExp(conflict.id));
  pass('阻塞项未答复时发起执行被拦下，理由点名冲突且不留执行事实');

  // —— 与这次执行无关的工作项不被牵连。
  await role('DA');
  const started = await request('POST', `/api/items/${unrelated}/run?pbc=${request.unit}`, undefined, 202);
  assert.match(started.instance, new RegExp(unrelated));
  await role('PA');
  pass('与验收口径无关的工作项照常发起');

  // —— 页面：阻塞提示与双方原文可见，答复人当场写裁决。
  await open();
  await openGeneration(job.id);
  const draft = panel.getByRole('region', { name: 'Backlog 草稿', exact: true });
  const section = draft.getByTestId('backlog-conflicts');
  await section.getByTestId('backlog-conflicts-blocking').waitFor();
  const entry = section.getByTestId('backlog-conflict-' + conflict.id);
  await entry.getByText('冻结期限：7 天', { exact: true }).waitFor();
  await entry.getByText('冻结期限：10 天', { exact: true }).waitFor();
  assert.match(await section.getByTestId('backlog-conflicts-blocking').textContent(), /1 条阻塞/);
  await screenshot(section, '01-conflict-blocking.png');
  pass('页面显示阻塞提示与双方原文段落');

  // —— 答复：记录答复人、时间与文字；原上传文件不改写，只多一条事实。
  const snapshotSeq = job.snapshotSeq;
  const prdBefore = await request('GET', `${unitPath}/backlog-inputs/${snapshotSeq}/prd`);
  await entry.getByTestId('conflict-answer-input-' + conflict.id).fill('以 PRD 为准：超期 7 天冻结，AT 的 10 天改为 7 天');
  await entry.getByTestId('conflict-answer-save-' + conflict.id).click();
  await entry.waitFor({ state: 'detached' });
  const answered = await facts();
  const answerFacts = answered.filter(fact => fact.type === 'backlog.conflict.answered');
  assert.equal(answerFacts.length, 1, JSON.stringify(answered.slice(-3)));
  assert.equal(answerFacts[0].payload.id, conflict.id);
  assert.equal(answerFacts[0].payload.by, 'PA');
  assert.match(answerFacts[0].payload.text, /以 PRD 为准/);
  assert.match(answerFacts[0].at, /\d{2}-\d{2} \d{2}:\d{2}/);
  const prdAfter = await request('GET', `${unitPath}/backlog-inputs/${snapshotSeq}/prd`);
  assert.equal(prdAfter.text, prdBefore.text, '答复不该改写原上传的 PRD');
  assert.equal(prdAfter.version, prdBefore.version);
  pass('答复记录答复人、时间与文字，原上传 PRD 未被改写');

  // —— 答复之后：冲突关闭，执行放行。
  const closed = await request('GET', generationURL(job.id));
  const closedConflict = (closed.draft.conflicts || []).find(item => item.id === conflict.id);
  assert.equal(closedConflict.status, 'closed');
  assert.match(closedConflict.reason, /以 PRD 为准/);
  await draft.getByTestId('backlog-conflict-closed-' + conflict.id).waitFor();
  await screenshot(draft.getByTestId('backlog-conflicts'), '02-conflict-closed.png');
  pass('答复后待确认项关闭，页面归到已答复');

  await role('DA');
  const released = await request('POST', `/api/items/${blockedItem}/run?pbc=${request.unit}`, undefined, 202);
  assert.match(released.instance, new RegExp(blockedItem));
  const finalFacts = await facts();
  assert.equal(finalFacts.filter(fact => fact.type === 'item.run.started' && fact.payload.id === blockedItem).length, 1);
  pass('同一工作项在答复后可以发起执行');

  saveFacts({
    job: { id: job.id, snapshotSeq: job.snapshotSeq },
    conflict,
    closedConflict,
    answer: answerFacts[0].payload,
    answerFact: { seq: answerFacts[0].seq, at: answerFacts[0].at, actor: answerFacts[0].actor },
    rejected: rejected[0],
    prd: { before: prdBefore, after: prdAfter },
    items: { blockedItem, unrelated },
    facts: finalFacts.slice(-8),
  });
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => console.log(`SUMMARY ${passed}/8 passed`));
