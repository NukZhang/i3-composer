// 在真实 Dapr 与隔离账本上核对「修改并确认 Backlog」（US-018 / #160）。
// 断言数：TOTAL。依赖顺序：无——自己建项目、单元与五类输入。
const assert = require('node:assert/strict');
const { withBacklog } = require('./backlog_fixture.cjs');

// 断言总数写在一处：pass 数与分母对不上时 SUMMARY 能自己露出来。
const TOTAL = 8;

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

async function main({
  page, role, request, updatePRD, lock, generate, generationURL, waitGeneration, open, openGeneration, facts, screenshot, saveFacts,
}) {
  const unitPath = '/api/projects/' + request.project + '/units/' + request.unit;
  const generationPrefix = unitPath + '/backlog-generations/';
  const snapshot = await lock();
  // 建单是 BA 的动作（backlog），锁输入与生成是 PA 的。
  // 建单落在锁输入之后、生成之前：核对清单按「本版草稿挂了几条工作项」判，草稿生成后再建单就不在清单里。
  await role('BA');
  // 建单时一并写上验收人与合规背责人：发起执行前这两项是硬门槛（admit.go），
  // 用例要核的是「确认前不发起、确认后能发起」，不该卡在责任人缺失上。
  const create = (title, accept) => request('POST', '/api/tasks?pbc=' + request.unit, {
    title, accept, data: ['fee.claim.order'], acceptBy: 'BA 仓管验收人', complyBy: 'SA 合规背责人',
  }, 201);
  const item = (await create('超期领料冻结', ['当领料单超期 7 天，则领料被冻结（冻结期限）'])).id;
  await role('PA');
  const job = await waitGeneration((await generate(snapshot)).id);
  // 生成的流水线在后台跑：列表里的 id 先返回，草稿要等终态才有。
  const detail = job.status === 'generated' ? job : await waitGeneration(job.id);
  assert.equal(detail.status, 'generated', detail.error);
  const url = generationURL(job.id);
  const conflict = (detail.draft.conflicts || [])[0];
  assert.ok(conflict, JSON.stringify(detail.draft.conflicts));

  // —— 还没确认：详情说未确认，核对清单点名那条阻塞待确认项；发起执行被拦下。
  const initial = await request('GET', url);
  assert.equal(initial.draft.confirmed, false);
  assert.equal(initial.draft.saved, false);
  assert.equal(initial.draft.check.eligible, false);
  assert.ok(initial.draft.check.blocking.includes(conflict.id), JSON.stringify(initial.draft.check));
  assert.ok(initial.draft.check.issues.some(issue => issue.category === 'blocking' && issue.reason.includes(conflict.id)));
  await role('DA');
  // 400 的响应体是错误信封（error / message），被拦下的理由就在 message 里。
  const rejected = await request('POST', `/api/items/${item}/run?pbc=${request.unit}`, undefined, 400);
  const reasons = String(rejected.message || rejected.error || '');
  assert.match(reasons, /还没有确认/);
  assert.match(reasons, new RegExp(conflict.id));
  await role('PA');
  const ledger = await facts();
  assert.equal(ledger.filter(fact => fact.type === 'item.run.started' && fact.payload && fact.payload.id === item).length, 0);
  pass('未确认的草稿不能发起执行，拒绝逐项点名阻塞待确认项');

  // —— 修订并保存：多一条修订事实，当前版本变了，生成结果本身不改写。
  const editBefore = await facts();
  const edited = await request('POST', generationPrefix + encodeURIComponent(job.id) + '/edits', {
    edit: { stories: { 'US-002': { title: '打印小票', priority: 'P0' } } },
  });
  assert.equal(edited.state, 'saved');
  assert.ok(edited.revision > 0, JSON.stringify(edited));
  const story = edited.draft.stories.find(candidate => candidate.id === 'US-002');
  assert.equal(story.title, '打印小票');
  assert.equal(story.priority, 'P0');
  const editAfter = await facts();
  // 修订单列一项数：同一段时间里许可准入被拒也会落事实（item.admit.rejected），
  // 所以这里只数 backlog.generation.edited，用其他事实的出现来判断位置是错的。
  const editFacts = editAfter.filter(fact => fact.type === 'backlog.generation.edited');
  const beforeEdits = editBefore.filter(fact => fact.type === 'backlog.generation.edited').length;
  assert.equal(editFacts.length, beforeEdits + 1, JSON.stringify(editAfter.map(fact => fact.type)));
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
  // 核对清单按类别分组列出（blocking / blocking-pending 等），阻塞待确认项就在 blocking 组里。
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
  // 答复待确认项会刷新草稿详情，「未保存 1 处改动」在刷新后可能已经不在了；
  // 这里等保存按钮真的可点再按，而不是等页面上某个字样出现。
  const saveBtn = section.getByTestId('backlog-edits-save');
  await saveBtn.waitFor();
  if (await saveBtn.isDisabled()) {
    await section.getByTestId('backlog-edit-story-value-US-002').fill('交接可追溯');
  }
  await section.getByLabel('操作意见', { exact: true }).fill('补充交接价值');
  await saveBtn.click();
  await section.getByTestId('backlog-edits-notice').waitFor();
  // 确认是 PA 的口径裁决：界面打开时是 BA 视角，按之前先切回 PA。
  // 切换视角会重新拉一遍投影，页面会退回去，走同一套开面板的动作再回来。
  await role('PA');
  await open();
  await openGeneration(job.id);
  const panel2 = page.getByRole('region', { name: 'Backlog 草稿生成', exact: true });
  const section2 = panel2.getByTestId('backlog-edits');
  await section2.waitFor();
  await section2.getByLabel('操作意见', { exact: true }).fill('核对待确认项及修订后确认');
  await section2.getByTestId('backlog-edits-confirm').click();
  // 「清单全绿」不等于「这一版已确认」：等的是确认标记，不是清单。
  await section.getByTestId('backlog-edits-confirmed').getByText(/已确认/).waitFor();
  const confirmed = await request('GET', url);
  assert.equal(confirmed.draft.confirmed, true);
  assert.equal(confirmed.draft.confirmedCurrent, true);
  assert.equal(confirmed.draft.confirmedBy, 'PA');
  assert.equal(confirmed.draft.confirmedSnapshot.seq, detail.snapshotSeq);
  assert.equal(confirmed.draft.confirmedSnapshot.hash, detail.snapshotHash);
  assert.equal(confirmed.draft.stories.find(candidate => candidate.id === 'US-002').value, '交接可追溯');
  assert.match(await section2.getByTestId('backlog-edits-confirmed').textContent(), /已确认/);
  await screenshot(section2, '02-edits-confirmed.png');
  pass('核对通过后确认，锁住草稿版本与输入快照');

  // —— 确认后可以执行；确认后再改一版，执行又等新版本确认。
  await role('DA');
  const released = await request('POST', `/api/items/${item}/run?pbc=${request.unit}`, undefined, 202);
  assert.match(released.instance, new RegExp(item));
  await role('PA');
  const revised = await request('POST', generationPrefix + encodeURIComponent(job.id) + '/edits', {
    edit: { stories: { 'US-002': { priority: 'P1' } } },
  });
  assert.ok(revised.revision > confirmed.draft.revision);
  const afterEdit = await request('GET', url);
  assert.equal(afterEdit.draft.confirmed, true);
  assert.equal(afterEdit.draft.confirmedCurrent, false);
  // 已经在跑的工作项不会因为再改一版 Backlog 就重开一轮（run=running 先拦）。
  // 这里要核的是「确认后又改了一版 ⇒ 当前版本不再算已确认」，所以换一条同单元、
  // 挂在同一份 Backlog 上的新工作项去发起：它会被这条修订拦下。
  await role('BA');
  const second = (await create('超期领料冻结（第二条）', ['当领料单超期 7 天，则领料被冻结（冻结期限）'])).id;
  await role('PA');
  await role('DA');
  const again = await request('POST', `/api/items/${second}/run?pbc=${request.unit}`, undefined, 400);
  assert.match(String(again.message || again.error || ''), /又保存了修订/);
  await role('PA');
  pass('确认后可执行；确认后又改一版，则要新版本再确认');

  // —— 修订挂到不存在的 Story 上被拒、越权被拒，账本都不变。
  // 刚启动的工作项仍会追加执行事实，只核对被拒请求可能改变的草稿事实。
  const draftDecisions = async () => (await facts()).filter(({ type, payload }) =>
    ['backlog.generation.edited', 'backlog.generation.confirmed', 'backlog.generation.rejected'].includes(type) &&
    payload.id === job.id);
  const beforeRejections = await draftDecisions();
  const unknown = await request('POST', generationPrefix + encodeURIComponent(job.id) + '/edits', {
    edit: { stories: { 'US-404': { title: '不存在的故事' } } },
  }, 400);
  assert.match(String(unknown.message || unknown.error || ''), /US-404/);
  await role('DA');
  await request('POST', generationPrefix + encodeURIComponent(job.id) + '/edits', {
    edit: { stories: { 'US-002': { title: '越权修改' } } },
  }, 403);
  await request('POST', generationPrefix + encodeURIComponent(job.id) + '/confirmation', undefined, 403);
  await role('PA');
  assert.deepEqual(await draftDecisions(), beforeRejections, '被拒的修订与越权确认都不该落账');
  pass('改到不存在的对象与越权写入都被拒，账本不变');

  // —— 历史生成记录只读：只有最近一轮能改能确认，更早的一轮只读。
  //
  // 同一份输入快照重复提交会复用已有的那一轮（幂等，见 backlog_generations.go），
  // 所以这里先改一处 PRD 再锁一次输入：新快照、新一轮，旧的那一轮才变成历史。
  // 列表顺序由投影给（按发起这条请求的事实序号倒排），「最近一轮」= 列表第一项。
  await updatePRD(prd + '\n补充：冻结期限以 AT 为准。');
  const next = await lock();
  const another = await request('POST', unitPath + '/backlog-generations', {
    snapshotSeq: next.seq, snapshotHash: next.hash,
  }, [200, 201, 202]);
  assert.ok(another.id && another.id !== job.id, JSON.stringify(another));
  await waitGeneration(another.id);
  const list = await request('GET', unitPath + '/backlog-generations');
  assert.equal(list.generations.length, 2, JSON.stringify(list.generations.map(g => g.id)));
  assert.equal(list.generations[0].id, another.id, JSON.stringify(list.generations.map(g => g.id)));
  const historical = await request('POST', generationPrefix + encodeURIComponent(job.id) + '/confirmation', undefined, 409);
  assert.match(String(historical.message || historical.error || ''), /尚无可操作的草稿|历史草稿只读/);
  await request('POST', generationPrefix + encodeURIComponent(job.id) + '/edits', {
    edit: { stories: { 'US-002': { title: '旧版本' } } },
  }, 409);
  pass('最新一轮之后的旧生成记录不可修订、不可确认');

  const finalFacts = await facts();
  saveFacts({
    job: { id: job.id, snapshotSeq: detail.snapshotSeq, snapshotHash: detail.snapshotHash },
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
}

(async () => {
  try {
    await withBacklog({ name: 'edits', prd, at }, main);
  } catch (error) {
    console.error(error);
    process.exitCode = 1;
  } finally {
    console.log(`SUMMARY ${passed}/${TOTAL} passed`);
  }
})();
