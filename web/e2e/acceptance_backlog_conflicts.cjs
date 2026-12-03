// 在真实 Dapr 与隔离账本上核对「集中处理待确认项」（US-017 / #159）。
// 断言数：7。依赖顺序：无——自己建项目、单元与五类输入。
const assert = require('node:assert/strict');
const { withBacklog } = require('./backlog_fixture.cjs');

// 断言总数写在一处：pass 数与分母对不上时 SUMMARY 能自己露出来，比数错分母更难瞒。
const TOTAL = 7;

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

async function suite({
  page, panel, role, request, lock, generate, generationURL, waitGeneration, open, openGeneration, facts, screenshot, saveFacts,
}) {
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
  // 建单是 BA 的动作（backlog），锁输入与生成是 PA 的；这里先切回 BA。
  // 发起执行前还要有验收人与合规背责人，一并写上，免得被准入挡住看不到真正要核的拦截理由。
  await role('BA');
  const create = (title, accept) => request('POST', '/api/tasks?pbc=' + request.unit, {
    title, accept, data: ['fee.claim.order'], acceptBy: 'BA 仓管验收人', complyBy: 'SA 合规背责人',
  }, 201);
  const blockedItem = (await create('超期领料冻结', ['当领料单超期 7 天，则领料被冻结（冻结期限）'])).id;
  const unrelated = (await create('打印凭条', ['当领料已完成 1 次，则打印凭条留痕'])).id;
  await role('DA');
  // 被拒的响应体是错误信封（{error}），理由在 error 字段里。
  const refused = await request('POST', `/api/items/${blockedItem}/run?pbc=${request.unit}`, undefined, 400);
  const reasons = String(refused.message || refused.error || '');
  assert.match(reasons, new RegExp(conflict.id));
  assert.match(reasons, /冻结期限/);
  await role('PA');
  const ledger = await facts();
  const since = ledger.filter(fact => fact.type === 'item.run.started' && fact.payload && fact.payload.id === blockedItem);
  assert.equal(since.length, 0, '被拦下的发起不该落 item.run.started');
  const rejected = ledger.filter(fact => fact.type === 'item.admit.rejected' && fact.payload && fact.payload.id === blockedItem);
  assert.equal(rejected.length, 1, JSON.stringify(ledger.slice(-4)));
  assert.ok(rejected[0].seq > 0 && rejected[0].payload.by === 'DA', JSON.stringify(rejected[0]));
  assert.match(rejected[0].payload.reasons.join('\n'), new RegExp(conflict.id));
  pass('阻塞项未答复时发起执行被拦下，理由点名冲突且不留执行事实');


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
  // at 是账本事实的写入时刻（RFC3339，全局同一口径），答复文字里的「答复人 + 文字」
  // 由 payload 给出；页面上展示的时间另有格式，不在这一条里核。
  assert.match(answerFacts[0].at, /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}/);
  assert.equal(answerFacts[0].actor, 'PA');
  const prdAfter = await request('GET', `${unitPath}/backlog-inputs/${snapshotSeq}/prd`);
  assert.equal(prdAfter.text, prdBefore.text, '答复不该改写原上传的 PRD');
  assert.equal(prdAfter.version, prdBefore.version);
  pass('答复记录答复人、时间与文字，原上传 PRD 未被改写');

  // —— 答复之后：冲突关闭（投影里 status=closed、reason 带裁决原文）。
  //
  // 先核这条，再核「确认后放行」：确认那一版是 PA 的动作，会刷新草稿详情，
  // 页面上的「已答复」区块正是靠这次刷新才有内容，顺序反了就等不到。
  const closed = await request('GET', generationURL(job.id));
  const closedConflict = (closed.draft.conflicts || []).find(item => item.id === conflict.id);
  assert.equal(closedConflict.status, 'closed');
  assert.match(closedConflict.reason, /以 PRD 为准/);
  await draft.getByTestId('backlog-conflict-closed-' + conflict.id).waitFor();
  await screenshot(draft.getByTestId('backlog-conflicts'), '02-conflict-closed.png');
  pass('答复后待确认项关闭，页面归到已答复');

  // —— 确认这一版之后，没有口径冲突的那条与点名的这条都能发起。
  //
  // 顺序要紧：#160 之后未确认的 Backlog 草稿同样会拦下执行，所以「不影响无关工作项」
  // 要在确认之后才说得清——不然被拦下的理由会混进「草稿还没确认」。
  const confirmed = await request('POST', generationURL(job.id) + '/confirmation');
  assert.equal(confirmed.confirmed, true, JSON.stringify(confirmed));
  await role('DA');
  const started = await request('POST', `/api/items/${unrelated}/run?pbc=${request.unit}`, undefined, 202);
  assert.match(started.instance, new RegExp(unrelated));
  await role('PA');
  pass('答复并确认后，与口径无关的工作项照常发起');

  await role('DA');
  // 上一条发起刚写进账本，读口可能还没跟上（head CAS 回 409 retryable）；
  // 这不是用例要核的东西，按服务端说的「重试」重试几次。
  const release = () => request('POST', `/api/items/${blockedItem}/run?pbc=${request.unit}`, undefined, [202, 409]);
  let released = await release();
  for (let i = 0; i < 10 && !released.instance; i++) {
    await new Promise(resolve => setTimeout(resolve, 300));
    released = await release();
  }
  assert.match(String(released.instance || ''), new RegExp(blockedItem));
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
}

// 体面收尾：用例体抛错也要打印 SUMMARY，不能只剩一条未处理拒绝。
// （withBacklog 返回的是 promise，早先漏了 await，进程直接退出，连一行结果都没有。）
withBacklog({ name: 'conflicts', prd, at }, suite).catch(error => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => console.log(`SUMMARY ${passed}/${TOTAL} passed`));
