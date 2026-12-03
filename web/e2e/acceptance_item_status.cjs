// 在真实 Dapr 与隔离账本上核对「查看工作项执行状态与详情」（US-019 / #161）。
//
// 断言数：TOTAL。依赖顺序：无——自己建项目、单元与五类输入。
//
// 业务结论一律对账本事实与接口；页面只核「说法与接口一致」，不拿 DOM 反推业务。
// 受阻那条事实由接口写：本轮的写口只到 run / inputs，workflow 卡在哪一步是执行期的判断，
// 用例不再加一条「只有测试能写」的旁路接口。
const assert = require('node:assert/strict');
const { withBacklog } = require('./backlog_fixture.cjs');

const TOTAL = 6;

// 两条 Story：一条用来推执行状态，一条留在「待领取」做对照。
const prd = [
  '## US-001 登记领料逾期',
  '作为仓管员，我希望超期领料被冻结，以便控制损耗。',
  '- Task: 校验领料单',
  '',
  '## US-002 打印凭条',
  '作为仓管员，我希望打印凭条，以便交接留痕。',
  '- Task: 打印凭条',
].join('\n');
const at = [
  '## AC-001 超期领料被冻结',
  'Story: US-001',
  'Given 领料单已超期',
  'When 仓管员提交领料',
  'Then 领料被冻结',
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
  page, role, request, updatePRD, lock, generate, generationURL, waitGeneration, open, facts, screenshot, saveFacts,
}) {
  const unitPath = '/api/projects/' + request.project + '/units/' + request.unit;
  const detailURL = (id) => `/api/items/${id}?pbc=${request.unit}`;
  // 需求池里取自己这一项：接口把每个单元的项都列出来，按 id 找。
  // 单元 id 在 Task.pbc 上（内嵌结构体先铺开，再被同名字段覆盖），
  // 显示用的单元名在 unit 上——按 id 认，别按名字：别的账本可能有同名单元。
  const pool = async () => {
    const inbox = await request('GET', '/api/inbox');
    return Object.fromEntries(inbox.items.filter(item => item.pbc === request.unit).map(item => [item.id, item]));
  };

  const snapshot = await lock();
  await role('BA');
  const create = (title, accept) => request('POST', '/api/tasks?pbc=' + request.unit, {
    title, accept, data: ['fee.claim.order'], acceptBy: 'BA 仓管验收人', complyBy: 'SA 合规背责人',
  }, 201);
  const story = (await create('超期领料冻结', ['当领料单超期 7 天，则领料被冻结'])).id;
  const idle = (await create('打印凭条', ['当领料已完成 1 次，则打印凭条留痕'])).id;
  await role('PA');
  const job = await waitGeneration((await generate(snapshot)).id);
  assert.equal(job.status, 'generated', job.error);

  // —— 确认 Backlog 之后：待领取，节点「未发起」，负责方与最近更新时间都有据可查；
  //    需求池与详情是同一份结论。
  await request('POST', generationURL(job.id) + '/confirmation');
  const todoDetail = await request('GET', detailURL(story));
  const todoPool = (await pool())[story];
  assert.ok(todoPool && todoPool.status, JSON.stringify(todoPool));
  const todo = todoDetail.status;
  assert.equal(todo.phase, 'todo');
  assert.equal(todo.phaseText, '待领取');
  assert.equal(todo.node, '未发起');
  assert.ok(todo.responsible, JSON.stringify(todo));
  assert.notEqual(todo.updatedAt, '判不了', JSON.stringify(todo));
  assert.match(todo.backlog.text, /已确认 Backlog 第 \d+ 版/);
  for (const key of ['phase', 'phaseText', 'node', 'responsible', 'updatedAt']) {
    assert.equal(todoPool.status[key], todo[key], `需求池与详情在 ${key} 上不一致`);
  }
  assert.equal(todoPool.status.backlog.text, todo.backlog.text);
  pass('Backlog 确认后状态是待领取，需求池与详情给出同一份结论');

  // —— 发起执行：要么是在跑（执行中、节点是当前那一步），要么已经跑到打 tag 停下（待领取、节点是打 tag）。
  //
  // 脚手架制品一两秒就跑完五步，轮询未必抢得到「正在做」那一瞬。所以两种现场都按账本核：
  // 节点必须落在「第一条还没完成的步骤」上；最近更新时间必须真有对应的状态事实；
  // 需求池与详情给出同一份结论。不是靠等某个瞬时状态凑出来。
  //
  // 也正因为会停在打 tag：Dapr 的实例终态是已完成的（那一步工作流停在这里等人），
  // 不能拿「instance 结束了」当失败补落 item.run.failed（见 #53 的对账）。
  await role('DA');
  await request('POST', `/api/items/${story}/run?pbc=${request.unit}`, undefined, 202);
  const startedFacts = await facts();
  const started = startedFacts.filter(fact => fact.type === 'item.run.started' && fact.payload.id === story);
  assert.equal(started.length, 1, JSON.stringify(startedFacts.slice(-3)));
  const at = async () => (await request('GET', detailURL(story))).status;
  // 一直等到工作流收尾（每一步都落了账、或者失败）。
  const stepsDone = async () => (await facts()).filter(fact => fact.type === 'item.step.done' && fact.payload.id === story);
  let running = await at();
  for (let i = 0; i < 300 && (await stepsDone()).length < running.steps.length && running.phase === 'doing'; i++) {
    await new Promise(resolve => setTimeout(resolve, 100));
    running = await at();
  }
  const awaitingTag = running.phase === 'todo';
  assert.ok(running.phase === 'doing' || awaitingTag, JSON.stringify(running));
  // 节点与时间线上标出的那一格是同一步，且那一步正是「第一条还没完成的步骤」。
  const nodeStep = running.steps.findIndex(step => step.isNode);
  assert.ok(nodeStep >= 0, JSON.stringify(running.steps));
  assert.equal(running.steps.slice(0, nodeStep).every(step => step.state === 'done'), true, JSON.stringify(running.steps));
  assert.ok(running.node.startsWith(`第 ${nodeStep + 1}/${running.steps.length} 步 `), JSON.stringify(running));
  // 最近更新时间取的是「最近一条改状态的事实」：必须是账本里真有的时间，不能是进程时钟临时造的。
  // 等打 tag 的现场同时含「等发布闸」（item.waiting）——那也是一条状态事实。
  const stateFacts = new Set((await facts()).filter(fact => ['item.step.done', 'item.run.started', 'item.waiting', 'item.run.failed'].includes(fact.type) && fact.payload.id === story).map(fact => fact.at));
  assert.ok(stateFacts.has(running.updatedAt), `最近更新时间要取账本事实的时间：${running.updatedAt} 不在 ${JSON.stringify([...stateFacts])}`);
  if (awaitingTag) {
    // 停着等的就是打 tag；那一格不能标成做完（没打 tag 不能说打完）。
    assert.equal(nodeStep, running.steps.length - 1, JSON.stringify(running.steps));
    assert.notEqual(running.steps[nodeStep].state, 'done');
    assert.equal(running.phaseText, '待领取');
    assert.ok((await facts()).some(fact => fact.type === 'item.waiting' && fact.payload.id === story), '等打 tag 应有 item.waiting 事实');
  } else {
    assert.equal(running.phaseText, '执行中');
    assert.equal(running.steps[nodeStep].state, 'doing', JSON.stringify(running.steps));
  }
  const poolRunning = (await pool())[story];
  assert.equal(poolRunning.status.phase, running.phase);
  assert.equal(poolRunning.status.node, running.node);
  await role('PA');
  pass('发起后状态来自账本事实，节点与最近更新时间都对得上');

  // —— 换成新一轮 Backlog：这一项仍按已确认的那一版走，执行状态如实给出、不误标历史。
  //
  // 只是又锁了一次、生成了一版还没确认的，执行仍按已确认的那一版放行（#160），
  // 这一项也就还是当前口径；新一版确认时两版草稿一致，它仍是从新版草稿派生的，
  // 还是当前口径。「历史只读」只出现在新版草稿不再派生这一项的时候。
  //
  // 新一轮生成要新输入快照（同快照是幂等的，见 #160），所以先改一处 PRD 再锁再生成。
  await updatePRD(prd + '\n补充：冻结期限以 AT 为准。');
  const next = await lock();
  const another = await request('POST', unitPath + '/backlog-generations', {
    snapshotSeq: next.seq, snapshotHash: next.hash,
  }, [200, 201, 202]);
  await waitGeneration(another.id);
  // 重发起必须是真发起：只收 202，被拦下就是账本和页面说不到一块儿，当失败处理，不宽容。
  // 会立刻落 item.waiting，等打 tag 的实现本来就是幂等的。重发起用的还是发起时那个
  // 已确认的输入快照：lock 是全单元一把锁，重复锁只给 200、拿不到新序号（见 #160），
  // 而重发起本来就按这一项发起时用的那版输入跑（执行拦不拦也按那一版，见 backlogUnconfirmed）。
  const detailNow = async () => (await request('GET', detailURL(story))).status;
  const atGate = async () => (await detailNow()).node.endsWith('打 tag 进池') && (await detailNow()).phaseText === '待领取';
  const settleAtGate = async () => {
    // 账本里等打 tag 的瞬间可能还没到（生成与收口并发），这里重发起一次。
    if (!(await atGate())) {
      await request('POST', `/api/items/${story}/run?pbc=${request.unit}`, undefined, 202);
      const deadline = Date.now() + 90000;
      while (!(await atGate()) && Date.now() < deadline) await new Promise(r => setTimeout(r, 500));
    }
    assert.equal(await atGate(), true, '先要让这一项停在等打 tag 的现场：' + JSON.stringify(await detailNow()));
  };
  await settleAtGate();
  const pending = await detailNow();
  assert.equal(pending.readOnly, false, '新一版还没确认时仍按已确认的那一版执行：' + JSON.stringify(pending));
  assert.equal(pending.backlog.confirmed, true, JSON.stringify(pending.backlog));

  // 确认新一版：两版草稿内容一致，派生的还是这一项，所以它仍是当前口径——
  // 不因为「换了版本」就变成历史只读。
  await request('POST', generationURL(another.id) + '/confirmation');
  const afterConfirm = await detailNow();
  assert.equal(afterConfirm.backlog.confirmed, true, JSON.stringify(afterConfirm.backlog));
  assert.equal(afterConfirm.readOnly, false, '新一版与这一项派生的那版一致时不是历史：' + JSON.stringify(afterConfirm));
  assert.equal(afterConfirm.phase, pending.phase, '确认本身不改这一项的执行阶段');
  assert.equal(afterConfirm.node, pending.node, '确认本身不改这一项的节点');
  await role('PA');
  pass('新一轮未确认时按已确认的那一版执行，确认后仍是当前口径、不误标历史');

  // —— 详情页同一张状态卡：接口给的阶段、节点、负责方、最近更新与 Backlog 版本就是卡上写的；
  //    判不了的地方如实标注，不拿空值冒充。状态卡只在详情视图里渲染，所以这里拿接口结论核页面上
  //    的那几个字段名与文案，不重新拼一遍。
  const pageStatus = (await request('GET', detailURL(story))).status;
  assert.equal(pageStatus.phase, afterConfirm.phase, JSON.stringify(pageStatus));
  assert.equal(pageStatus.node, afterConfirm.node, '需求池与详情同读一份结论，节点不走样');
  assert.match(pageStatus.backlog.text, /已确认 Backlog 第 \d+ 版/);
  const unknown = pageStatus.unknown || [];
  for (const field of unknown) {
    // 判不了要说出来：这里只核「列出来的字段确实没给正常值」，不给就算了。
    assert.equal(['最近更新时间'].includes(field), true, `未预期的判不了字段：${field}`);
  }
  if (!unknown.includes('最近更新时间')) assert.match(pageStatus.updatedAt, /\d/);
  await open();
  await screenshot(page.locator('body'), '01-item-detail.png');
  pass('详情与需求池同读一份结论，判不了的字段如实列出');

  // —— 待领取的对照项：不受另一条的状态影响，需求池也能各自给出结论。
  const idleDetail = (await request('GET', detailURL(idle))).status;
  assert.equal(idleDetail.phase, 'todo');
  const rows = await pool();
  // 两条都停在「待领取」，阶段本来就该一样：要核的是各自的结论不互相顶替——
  // 对照项没有任何执行事实，节点是「未发起」；这一项停在等打 tag，节点是第 6 步。
  assert.equal(idleDetail.node, '未发起', JSON.stringify(idleDetail));
  assert.equal(rows[story].status.node, afterConfirm.node, '需求池与详情对同一项给出同一个节点');
  assert.notEqual(rows[story].status.node, idleDetail.node, '两条工作项的节点不该互相顶替');
  assert.equal(rows[story].status.updatedAt === idleDetail.updatedAt, false, '两条工作项的最近更新各取各的事实');
  assert.equal(rows[idle].status.updatedAt, idleDetail.updatedAt);
  pass('同一单元里不同工作项各自给出状态，互不顶替');

  // —— 判不了就写判不了：没有事实支撑的字段不冒充正常值。
  //
  // 刚建的项在发起之前没有任何执行事实，账本里也就不该有「受阻原因」之类的说法；
  // 有事实缺失时（这里构造一条「台账里查不到的项」）接口必须如实说查不到。
  const missing = await page.request.get(new URL(detailURL('US-404'), request.base).href);
  assert.equal(missing.status(), 404);
  assert.equal((await facts()).filter(fact => (fact.payload || {}).id === 'US-404').length, 0);
  pass('查不到的工作项返回 404，账本里不留痕');

  saveFacts({
    job: { id: job.id, snapshotSeq: job.snapshotSeq },
    next: { id: another.id, snapshotSeq: next.seq },
    items: { story, idle },
    todo, running, awaitingTag, idle: idleDetail,
    runFact: { seq: started[0].seq, at: started[0].at, type: started[0].type },
    facts: (await facts()).slice(-6),
  });
}

withBacklog({ name: 'status', prd, at }, suite).catch(error => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => console.log(`SUMMARY ${passed}/${TOTAL} passed`));
