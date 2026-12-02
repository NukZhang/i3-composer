// 在真实 Dapr 与隔离账本上核对「修改并确认 Backlog」（US-018 / #160）。
// 断言数：8。依赖顺序：无——自己建项目、单元与五类输入。
const assert = require('node:assert/strict');
const { withBacklog } = require('./backlog_fixture.cjs');

// 两条 Story 都挂了验收用例，所以核对清单里只该剩下「还没确认」这件事本身：
// 这样「确认前有阻塞待确认项」（第 2 条）可以单独由 AT 里那条口径建立。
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

withBacklog({ name: 'edits', prd, at }, async ({
  page, role, request, lock, generate, generationURL, waitGeneration, open, openGeneration, facts, screenshot, saveFacts,
}) => {
  const unitPath = '/api/projects/' + request.project + '/units/' + request.unit;
  const generationPrefix = unitPath + '/backlog-generations/';
  const snapshot = await lock();
  const job = await waitGeneration((await generate(snapshot)).id);
  assert.equal(job.status, 'generated', job.error);
  const url = generationURL(job.id);
  const conflict = (job.draft.conflicts || [])[0];
  assert.ok(conflict, JSON.stringify(job.draft.conflicts));

  // —— 还没确认：详情说未确认，核对清单点名那条阻塞待确认项；发起执行被拦下。
  const initial = await request('GET', url);
  assert.equal(initial.draft.confirmed, false);
  assert.equal(initial.draft.saved, false);
  assert.equal(initial.draft.check.eligible, false);
  assert.ok(initial.draft.check.blocking.includes(conflict.id), JSON.stringify(initial.draft.check));
  assert.ok(initial.draft.check.issues.some(issue => issue.category === 'blocking' && issue.reason.includes(conflict.id)));
  // 建单走 /api/tasks（需求池建 Story，归 BA），run 走 /api/items/{id}/run；
  // 补验收人/合规背责人，让自有硬项先过硬，拦截只因「未确认 + 阻塞待确认项」。
  const create = (title, accept) => request('POST', '/api/tasks?pbc=' + request.unit, {
    title, accept, data: ['fee.claim.order'], acceptBy: 'BA 验收', complyBy: 'SA 合规',
  }, 201);
  await role('BA');
  const item = (await create('超期领料冻结', ['当领料单超期 7 天，则领料被冻结（冻结期限）'])).id;
  await role('DA');
  const rejected = await request('POST', `/api/items/${item}/run?pbc=${request.unit}`, undefined, 400);
  assert.match(rejected.error, /还没有确认/);
  assert.match(rejected.error, new RegExp(conflict.id));
  await role('PA');
  const ledger = await facts();
  assert.equal(ledger.filter(fact => fact.type === 'item.run.started' && fact.payload && fact.payload.id === item).length, 0);
  pass('未确认的草稿不能发起执行，拒绝逐项点名阻塞待确认项');

  // —— 修订并保存：多一条修订事实，当前版本变了，生成结果本身不改写。
  const edited = await request('POST', generationPrefix + encodeURIComponent(job.id) + '/edits', {
    edit: { stories: { 'US-002': { title: '打印小票', priority: 'P0' } } },
  });
  assert.equal(edited.state, 'saved');
  assert.ok(edited.revision > 0, JSON.stringify(edited));
  const story = edited.draft.stories.find(candidate => candidate.id === 'US-002');
  assert.equal(story.title, '打印小票');
  assert.equal(story.priority, 'P0');
  const editAfter = await facts();
  // /api/facts 按新到旧返回：不能按「前 N 条」切，直接按类型数这一条修订事实。
  const editFacts = editAfter.filter(fact => fact.type === 'backlog.generation.edited');
  assert.equal(editFacts.length, 1, JSON.stringify(editFacts));
  assert.equal(editFacts[0].actor, 'PA');
  const generation = await request('GET', url);
  assert.equal(generation.draft.stories.find(candidate => candidate.id === 'US-002').title, '打印小票');
  pass('保存修订落一条修订事实，当前版本是修订后的草稿');

  // —— 确认前逐项列出问题、状态不变：待确认项没答复时确认不生效。
  const blockedConfirm = await request('POST', generationPrefix + encodeURIComponent(job.id) + '/confirmation');
  assert.equal(blockedConfirm.confirmed, false, JSON.stringify(blockedConfirm));
  assert.equal(blockedConfirm.state, 'blocked');
  assert.match(blockedConfirm.error, /不能确认/);
  assert.ok(blockedConfirm.check.issues.length >= 1);
  assert.equal((await facts()).filter(fact => fact.type === 'backlog.generation.confirmed').length, 0);
  pass('核对不过时确认不落事实，逐项列出问题且状态不变');

  // —— 页面：编辑框、保存状态与核对清单可见；改一处显示未保存，保存后显示已保存。
  await open();
  await openGeneration(job.id);
  const panel = page.getByRole('region', { name: 'Backlog 草稿生成', exact: true });
  const section = panel.getByTestId('backlog-edits');
  await section.waitFor();
  await section.getByTestId('backlog-edits-check-pending').waitFor();
  await section.getByTestId('backlog-edits-issues-blocking').getByText(new RegExp(conflict.id)).waitFor();
  assert.match(await section.getByTestId('backlog-edits-saved').textContent(), /已保存/);
  await section.getByTestId('backlog-edit-story-value-US-002').fill('交接可追溯');
  await section.getByTestId('backlog-edits-saved').getByText(/未保存 1 处改动/).waitFor();
  await screenshot(section, '01-edits-unsaved.png');
  pass('页面编辑框可用，改动后标「未保存」');

  // —— 答复阻塞待确认项后清单只差「确认」：确认成功并锁住版本与输入快照。
  await request('POST', generationPrefix + encodeURIComponent(job.id) + '/conflicts/' + encodeURIComponent(conflict.id) + '/answer',
    { text: '以 PRD 为准：超期 7 天冻结' });
  // 界面上的保存按钮走同一张修订表：先存掉「交接可追溯」，再确认。
  await section.getByTestId('backlog-edits-save').click();
  await section.getByTestId('backlog-edits-notice').getByText(/已保存/).waitFor();
  await section.getByTestId('backlog-edits-confirm').click();
  // 等确认这一跳真的落定再读服务端：确认是异步请求，早读会读到「未确认」。
  await section.getByTestId('backlog-edits-notice').getByText(/已确认/).waitFor();
  const confirmed = await request('GET', url);
  assert.equal(confirmed.draft.confirmed, true);
  assert.equal(confirmed.draft.confirmedCurrent, true);
  assert.equal(confirmed.draft.confirmedBy, 'PA');
  assert.equal(confirmed.draft.confirmedSnapshot.seq, job.snapshotSeq);
  assert.equal(confirmed.draft.confirmedSnapshot.hash, job.snapshotHash);
  assert.equal(confirmed.draft.stories.find(candidate => candidate.id === 'US-002').value, '交接可追溯');
  // 确认标签要等后台刷新把新草稿拉回来才更新，先等它显示「已确认」再断言。
  await section.getByTestId('backlog-edits-confirmed').getByText(/已确认/).waitFor();
  assert.match(await section.getByTestId('backlog-edits-confirmed').textContent(), /已确认/);
  await screenshot(section, '02-edits-confirmed.png');
  pass('核对通过后确认，锁住草稿版本与输入快照');

  // —— 确认后再改一版：执行要等新版本再确认。先验「确认失效」，再验「重新确认可跑」，
  // 因为一旦真跑起来，流水线会重写制品，让后续请求先命中「输入已变化」而不是本条口径。
  await role('PA');
  const revised = await request('POST', generationPrefix + encodeURIComponent(job.id) + '/edits', {
    edit: { stories: { 'US-002': { priority: 'P1' } } },
  });
  assert.ok(revised.revision > confirmed.draft.revision);
  const afterEdit = await request('GET', url);
  assert.equal(afterEdit.draft.confirmed, true);
  assert.equal(afterEdit.draft.confirmedCurrent, false);
  await role('DA');
  const again = await request('POST', `/api/items/${item}/run?pbc=${request.unit}`, undefined, 400);
  assert.match(again.error, /又保存了修订/);
  await role('PA');
  pass('确认后又改一版，执行要等新版本再确认');

  // —— 重新确认新版本后即可执行。
  const reconfirm = await request('POST', generationPrefix + encodeURIComponent(job.id) + '/confirmation');
  assert.equal(reconfirm.confirmed, true, JSON.stringify(reconfirm));
  await role('DA');
  const released = await request('POST', `/api/items/${item}/run?pbc=${request.unit}`, undefined, 202);
  assert.match(released.instance, new RegExp(item));
  await role('PA');
  pass('重新确认新版本后，同一工作项可以发起执行');

  // —— 修订挂到不存在的 Story 上被拒、越权被拒，账本都不变。
  // 前一步的发起已让流水线在后台写事实，不能拿「总条数不变」当证据；
  // 直接查这三笔被拒的请求有没有各自落下对应的 edited/confirmed 事实。
  const unknown = await request('POST', generationPrefix + encodeURIComponent(job.id) + '/edits', {
    edit: { stories: { 'US-404': { title: '不存在的故事' } } },
  }, 400);
  assert.match(unknown.error, /US-404/);
  await role('DA');
  await request('POST', generationPrefix + encodeURIComponent(job.id) + '/edits', {
    edit: { stories: { 'US-002': { title: '越权修改' } } },
  }, 403);
  await request('POST', generationPrefix + encodeURIComponent(job.id) + '/confirmation', undefined, 403);
  await role('PA');
  const afterRejections = await facts();
  const isEdited = fact => fact.type === 'backlog.generation.edited';
  assert.equal(afterRejections.filter(fact => isEdited(fact) && fact.actor === 'DA').length, 0, 'DA 的越权修订不该落账');
  assert.equal(afterRejections.filter(fact => isEdited(fact) && JSON.stringify(fact.payload?.edit || {}).includes('US-404')).length, 0, '改到不存在对象的修订不该落账');
  assert.equal(afterRejections.filter(fact => fact.type === 'backlog.generation.confirmed' && fact.actor === 'DA').length, 0, 'DA 的越权确认不该落账');
  pass('改到不存在的对象与越权写入都被拒，账本无对应事实');

  // —— 历史生成记录只读：只有另起一次「不同输入快照」的生成，旧记录才退到历史。
  // 同快照重发会命中确定性的生成实例号、被去重成同一条，所以先换一版 AD 再锁定。
  await role('PA');
  await request('POST', '/api/artifacts?pbc=' + request.unit, { artifact: 'ad', text: '# 领料设计 v2\n保留领料单号，按单号登记。' }, 201);
  const snapshot2 = await lock();
  const another = await generate(snapshot2);
  assert.ok(another.id && another.id !== job.id, JSON.stringify(another));
  await waitGeneration(another.id);
  const list = await request('GET', unitPath + '/backlog-generations');
  assert.equal(list.generations[0].id, another.id);
  const historical = await request('POST', generationPrefix + encodeURIComponent(job.id) + '/confirmation', undefined, 409);
  assert.match(historical.error, /尚无可操作的草稿|历史草稿只读/);
  await request('POST', generationPrefix + encodeURIComponent(job.id) + '/edits', {
    edit: { stories: { 'US-002': { title: '旧版本' } } },
  }, 409);
  pass('最新一轮之后的旧生成记录不可修订、不可确认');

  const finalFacts = await facts();
  saveFacts({
    job: { id: job.id, snapshotSeq: job.snapshotSeq, snapshotHash: job.snapshotHash },
    conflict: { id: conflict.id, rule: conflict.rule },
    edit: { fact: { seq: editFacts[0].seq, type: editFacts[0].type, actor: editFacts[0].actor }, revision: edited.revision },
    blockedConfirm: { state: blockedConfirm.state, issues: blockedConfirm.check.issues },
    confirmed: {
      revision: confirmed.draft.revision, by: confirmed.draft.confirmedBy, at: confirmed.draft.confirmedAt,
      snapshot: confirmed.draft.confirmedSnapshot,
      fact: (await facts()).filter(fact => fact.type === 'backlog.generation.confirmed').map(fact => ({ seq: fact.seq, actor: fact.actor, at: fact.at })),
    },
    afterEdit: { revision: afterEdit.draft.revision, confirmedCurrent: afterEdit.draft.confirmedCurrent },
    item,
    itemRunStarted: finalFacts.filter(fact => fact.type === 'item.run.started' && fact.payload && fact.payload.id === item).length,
    facts: finalFacts.slice(-6),
  });
}).catch(error => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => console.log(`SUMMARY ${passed}/9 passed`));
