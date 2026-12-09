// 同一个工作台会话完成登记、构建、验收与打 tag，并核对真实工作流和账本事实。
// 在 v32 之后运行，每轮使用新账本。
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');
const CHROME = '/Users/nukzhang/Library/Caches/ms-playwright/chromium-1217/chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing';
const RUN = process.env.RUN_TAG || String(Date.now()).slice(-6);

const results = [];
function check(name, ok, detail) {
  results.push({ name, ok: !!ok, detail });
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail === undefined ? '' : ' :: ' + JSON.stringify(detail)));
}
async function waitFor(fn, ms, step) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    const v = await fn();
    if (v) return v;
    await new Promise((r) => setTimeout(r, step || 800));
  }
  return null;
}
const api = (page, path, opts) =>
  page.evaluate(async ([p, o]) => {
    const r = await fetch(p, o || {});
    const text = await r.text();
    let body = null;
    try { body = JSON.parse(text); } catch { /* 非 JSON（空体 / HTML 错误页） */ }
    return { code: r.status, body, text: text.slice(0, 300) };
  }, [path, opts]);
// needCall 取一个必成功的接口：拿不到 2xx 就把「哪个接口、什么状态、返回了什么」
// 记成一条 FAIL，然后返回 null——调用方据此停在这一段，不让整轮塌成 TypeError（#56）。
const needCall = (res, what) => {
  if (res.code >= 200 && res.code < 300 && res.body) return res;
  check(what + '：接口可用', false, { code: res.code, body: res.text });
  return null;
};

// healthPre 先问 /api/health：连不上、以及「BFF 在但账本失联」（503 + degraded=dapr，见 #55）
// 都算前置不通，并且把 sidecar 的结论带出来——带着失联的账本跑整轮，每条 check 都会是假的。
async function healthPre(BASE) {
  let r;
  try { r = await fetch(BASE + '/api/health'); } catch (e) { return { ok: false, reason: '连不上，先起服务再跑' }; }
  let b = null;
  try { b = await r.json(); } catch { /* 非 JSON */ }
  const d = (b && b.dapr) || {};
  if (!r.ok || (b && b.ok === false) || d.ok === false) {
    return { ok: false, reason: 'BFF 在，但与账本失联（sidecar 连不上），先起 sidecar 再跑', code: r.status, dapr: d, health: b && { ok: b.ok } };
  }
  return { ok: true };
}

(async () => {
  const BASE = process.env.BASE || 'http://127.0.0.1:8080';
  await requirePubsub(BASE);
  const browser = await chromium.launch({ executablePath: CHROME });
  const ctx = await browser.newContext({ viewport: { width: 1440, height: 960 } });
  const page = await ctx.newPage();
  const pageErrors = [];
  const httpErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  page.on('console', (m) => { if (m.type() === 'error') pageErrors.push('console: ' + m.text()); });
  page.on('response', (r) => { if (r.status() >= 400) httpErrors.push(r.status() + ' ' + r.url()); });

  // 本服务起没起：连不上时别让页面落到 origin 的 SPA 兜底（那里 /api/* 返回的是 HTML，
  // 每种读都会被当成「接口可用」）。起不来就只报这一条，后面的 check 无从谈起（#56）。
  const up = await healthPre(BASE);
  if (!up.ok) {
    check('前置：BFF 可用（' + BASE + '）', false, up);
    await browser.close();
    console.log('SUMMARY 0/' + results.length + ' passed');
    process.exit(1);
  }
  await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
  const session = await waitFor(async () => {
    const { body } = await api(page, '/api/inbox');
    return body?.signed ? body : null;
  }, 45000, 500);
  check('0 首次打开自动签发 BA 会话，具备登记、构建、验收与打 tag 操作', session?.role === 'BA'
    && ['pbc', 'build', 'acceptAT', 'tag'].every((act) => session.acts.includes(act)), session?.acts);
  if (!session) throw new Error('工作台会话未建立');

  // ---- 0. 建一个干净单元（种子单元的验收清单还没全过，打不了 tag）----
  const unit = 'flow' + RUN;
  const cu = await api(page, '/api/units', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id: unit, name: '写路径验收单元', kind: 'pbc', proj: 'p1' }),
  });
  check('0 建写路径验收单元', cu.code === 201, cu.body);

  // ---- 1. 建任务（BA / backlog）----
  // 侧栏是「工作空间 → 项目 → 单元」：先点项目行、再点单元行。
  const projectRow = page.locator('.sidebar .trow.sub').filter({ hasText: '收费与工单数字化' });
  const unitRow = page.locator(`.sidebar [data-unit="${unit}"]`);
  if (!await unitRow.isVisible()) await projectRow.click({ timeout: 45000 });
  await unitRow.click({ timeout: 45000 });
  const title = '写路径验收-' + Date.now();
  // 通过 UI 建单：切到项目的需求池表单（后端按 pbc 参数建）。
  await page.evaluate(([u, t]) => {
    // 需求池的输入框在当前单元页；直接调接口更稳，UI 文本另外断言。
    return fetch('/api/tasks?pbc=' + u, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        title: t, type: 'new', env: 'test', mode: 'fast',
        // 入口准入要的硬输入：可断言的验收口径 / 数据范围 / 验收人 / 合规背责人。
        accept: ['当业主提交缴费单，则应生成幂等键且重复提交不重复入账'],
        data: ['fee.bill.amount'], acceptBy: 'BA 业务', complyBy: 'SA 系统',
      }),
    }).then((r) => r.status);
  }, [unit, title]);
  // 建任务失败就如实停在这一步：以前这里 created 为 null，下面每条 check
  // 都是 TypeError，整轮塌成 FATAL，前因反倒看不见了（#52）。
  const inbox = needCall(await api(page, '/api/inbox'), '读需求池');
  const created = inbox && (((inbox.body || {}).items) || []).find((x) => x.t === title);
  check('1 BA 建任务走真实接口', !!created && /^US-/.test(created.id), created && created.id);
  check('1 新项 run=idea 且六步链路齐全', !!created && created.run === 'idea' && created.steps.length === 6, created && created.run);
  if (!created) {
    check('后续 check 未执行', false, { reason: '建任务失败，后续没有对象可验', unit });
    await browser.close();
    const failed = results.filter((r) => !r.ok);
    console.log('SUMMARY ' + (results.length - failed.length) + '/' + results.length + ' passed');
    process.exit(failed.length ? 1 : 0);
  }

  const id = created.id;

  // 刷新后仍在 = 来自事实日志。
  //
  // 以前 reload 后固定等 1200ms 再读一次：测的其实是「1200ms 够不够」，而不只是
  // 「刷新后事实还在」——慢一点的机器上一次红一次绿（#58）。现在轮询到出现为止，
  // 并把「页面能从零渲染出这一项」也一起核对：只读接口的话，换个数据来源也能过。
  // /api/facts 只给「谁在何时写了哪类事实」，不带 payload，没法按 id 定位那一条；
  // 于是用「状态快照 + 事实条数」两样来核对「刷新前后读的是同一本账」。
  const beforeState = ((((await api(page, `/api/state?pbc=${unit}`)).body || {}).items || {})[id]) || null;
  const beforeFactCount = ((((await api(page, `/api/facts?pbc=${unit}`)).body || {}).facts) || []).length;
  await page.reload({ waitUntil: 'domcontentloaded' });
  const persisted = await waitFor(async () => {
    const items = ((((await api(page, '/api/inbox')).body || {}).items) || []);
    const it = items.find((x) => x.id === id);
    const st = ((((await api(page, `/api/state?pbc=${unit}`)).body || {}).items || {})[id]) || {};
    // 页面侧：刷新后从零渲染，侧栏与主区里都能读到本项目（页面不是在读前端内存）。
    const shown = await page.evaluate(() => {
      const sidebar = Array.from(document.querySelectorAll('.sidebar .trow')).some((x) => /收费与工单数字化/.test(x.textContent));
      return sidebar && /收费与工单数字化/.test((document.querySelector('#app') || {}).textContent || '');
    });
    return it && st && Object.keys(st).length && shown ? { it, st } : null;
  }, 45000, 500);
  check('1 刷新后仍在（事实日志而非前端内存）', !!persisted,
    persisted ? undefined : { reason: '45s 内 /api/inbox 没有这一项，或页面渲染不出本项目', id, unit });
  // 状态快照与事实条数都和刷新前一致：数据来自同一本事实日志，不是前端另存了一份，
  // 刷新也没有凭空多写事实（#58 建议的第二条）。
  const afterState = ((((await api(page, `/api/state?pbc=${unit}`)).body || {}).items || {})[id]) || null;
  const afterFactCount = ((((await api(page, `/api/facts?pbc=${unit}`)).body || {}).facts) || []).length;
  check('1 刷新前后状态一致且没有多写事实（读的是同一本账）',
    !!beforeState && JSON.stringify(beforeState) === JSON.stringify(afterState) && beforeFactCount === afterFactCount,
    { stSame: JSON.stringify(beforeState) === JSON.stringify(afterState), beforeFactCount, afterFactCount,
      before: beforeState && { run: beforeState.run, st: beforeState.st }, after: afterState && { run: afterState.run, st: afterState.st } });

  // 直接请求使用独立的访客上下文，浏览器的演示会话始终保留。
  const runPath = `/api/items/${id}/run?pbc=${unit}`;
  const denied = await fetch(BASE + runPath, { method: 'POST' });
  check('2 匿名发起交付被拒，账本无新增事实', denied.status === 403 &&
    (await api(page, `/api/facts?pbc=${unit}`)).body.facts.length === afterFactCount, denied.status);

  // ---- 2b. 入口准入：只写标题的项发起时被 400 挡在门口，且账本不留 run.started ----
  const bare = await api(page, `/api/tasks?pbc=${unit}`, {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ title: '只写了标题-' + Date.now(), type: 'feature', env: 'test', mode: 'fast' }),
  });
  const bareID = bare.body && bare.body.id;
  check('2b 建一条只有标题的工作项', bare.code === 201 && !!bareID, bareID);
  const bareRun = await api(page, `/api/items/${bareID}/run?pbc=${unit}`, { method: 'POST' });
  check('2b 准入不过的发起被 400 拒绝，并点名缺什么、找谁',
    bareRun.code === 400 && /目标可断言/.test((bareRun.body || {}).error) && /数据与权限/.test((bareRun.body || {}).error) && /责任人/.test((bareRun.body || {}).error), bareRun.body && bareRun.body.error);
  const bareFacts = ((((await api(page, `/api/facts?pbc=${unit}`)).body || {}).facts) || []).map((f) => f.type);
  check('2b 被拒的发起不落 item.run.started，只留 item.admit.rejected',
    !bareFacts.includes('item.run.started') && bareFacts.includes('item.admit.rejected'), bareFacts.filter((t) => /admit|run.started/.test(t)));

  // ---- 2c. 页面上把「缺什么 / 找谁 / 补哪」摊开，并就地补输入 ----
  // 被拒不是一个 toast 就完事：从下面几条理由里能直接读出要补什么、找谁要。
  await page.reload({ waitUntil: 'domcontentloaded' });
  // 项目页的需求池列的是本项目所有单元的工作项，点项目行就够了。
  await projectRow.click({ timeout: 45000 });
  const bareRow = page.locator('.stage').getByRole('row')
    .filter({ has: page.getByRole('cell', { name: bareID, exact: true }) })
    .filter({ has: page.getByRole('cell', { name: unit, exact: true }) });
  const rowHit = await bareRow.waitFor({ timeout: 45000 }).then(() => true, () => false);
  check('2c 被拒的工作项仍在需求池里（说明进过账本）', rowHit, bareID);
  if (rowHit) await bareRow.getByRole('cell', { name: bareID, exact: true }).click();
  const inputGate = page.locator('.stage .gate').filter({ hasText: '入口准入没过' });
  await inputGate.waitFor({ timeout: 45000 }).catch(() => {});
  const gateText = await page.evaluate(() => {
    const g = document.querySelector('.gate');
    return g ? g.textContent : '';
  });
  check('2c 被拒的工作项页面点名缺什么、找谁、补哪',
    /目标可断言/.test(gateText) && /找 BA 业务/.test(gateText) && /补一句验收口径/.test(gateText)
      && /数据与权限/.test(gateText) && /责任人/.test(gateText), gateText.slice(0, 160));

  // 准入被拒后自动展开补录。等到表单可用，避免点到随后变成「收起补录」的按钮。
  const form = inputGate.locator('.admit-fix');
  const accept = form.getByRole('textbox', { name: /^验收口径/ });
  await accept.waitFor({ timeout: 45000 });
  check('2c 默认会话自动展开补录表单', await accept.isEditable());
  const criterion = '当业主提交缴费单，则应生成幂等键且重复提交不重复入账';
  await accept.fill(criterion);
  await form.getByRole('textbox', { name: /^数据范围/ }).fill('fee.bill.amount');
  await form.getByRole('textbox', { name: '验收人', exact: true }).fill('BA 业务');
  await form.getByRole('textbox', { name: '合规背责人', exact: true }).fill('SA 系统');
  await form.getByRole('button', { name: '补进账本', exact: true }).click();
  const fixed = await waitFor(async () => {
    const { body } = await api(page, `/api/facts?pbc=${unit}`);
    return body?.facts?.find(({ type, payload }) => type === 'item.admit.inputs' && payload?.id === bareID);
  }, 8000, 500);
  const inputs = fixed?.payload;
  check('2c 补的四项落成事实 item.admit.inputs',
    inputs?.accept?.length === 1 && inputs.accept[0] === criterion
      && inputs.data?.length === 1 && inputs.data[0] === 'fee.bill.amount'
      && inputs.acceptBy === 'BA 业务' && inputs.complyBy === 'SA 系统', inputs);

  // 硬项补齐后发起：放行，但两个软项没补 → 账本记 waiver，页面挂黄条
  const nowRun = await api(page, `/api/items/${bareID}/run?pbc=${unit}`, { method: 'POST' });
  check('2c 硬项补齐后发起 202（不再被准入挡）', nowRun.code === 202, nowRun);
  const admitted = await api(page, `/api/items/${bareID}?pbc=${unit}`);
  const admit = ((admitted.body || {}).item || {}).admit;
  check('2c 放行带两条 waiver（软项没补，但不挡发起）',
    !!admit && admit.st === 'admitted' && (admit.waivers || []).length === 2, admit);
  const waiveText = await waitFor(() => page.evaluate(() => {
    const w = document.querySelector('.ws.warn');
    return w ? w.textContent : null;
  }), 15000, 800);
  check('2c 页面黄条列出 waived 的两项', !!waiveText && /范围边界/.test(waiveText) && /上下文齐备/.test(waiveText), waiveText && waiveText.slice(0, 120));

  const bareAtGate = await waitFor(async () => {
    const { body } = await api(page, `/api/state?pbc=${unit}`);
    const item = body.items[bareID];
    return item?.run === 'waiting' && item.step === 5 ? body : null;
  }, 90000, 1000);
  check('2c 未保存人工 AT 的提交也能完成机器五步', !!bareAtGate, bareAtGate?.commits[0]?.no);
  const noChecks = await api(page, `/api/units/${unit}/tag`, { method: 'POST' });
  check('2c 零条人工验收被打 tag 门禁拒绝',
    !!bareAtGate && !(bareAtGate.checks || []).length && noChecks.code === 400 && /没有验收清单/.test(noChecks.body.error),
    noChecks.body);

  const at = await api(page, `/api/artifacts?pbc=${unit}`, {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ artifact: 'at', text: '- AT-01 构建质量。Given 当前提交完成构建，When 查看质量报告，Then 机器测试全部通过且构建含 SHA-256 摘要' }),
  });
  check('2c BA 保存人工验收标准', at.code === 201, at.body);

  // ---- 3. 当前会话发起：真实 workflow 自动推进到「待打 tag」----
  const roleNow = (await api(page, `/api/overview?pbc=${unit}`)).body.role;
  check('3 刷新后仍使用默认 BA 会话', roleNow === 'BA', roleNow);
  await projectRow.click();
  const deliveryRow = page.locator('.stage').getByRole('row')
    .filter({ has: page.getByRole('cell', { name: id, exact: true }) })
    .filter({ has: page.getByRole('cell', { name: unit, exact: true }) });
  await deliveryRow.getByRole('cell', { name: id, exact: true }).click();

  const run = await api(page, `/api/items/${id}/run?pbc=${unit}`, { method: 'POST' });
  check('3 BA 发起返回 202（实例号绑定工作项）', run.code === 202 && String(run.body.instance || '').endsWith(id), run);

  // 实例在跑时再发一次：Dapr 实例号是锁，必须被拒。
  const rerun = await api(page, `/api/items/${id}/run?pbc=${unit}`, { method: 'POST' });
  check('3 运行中重复发起被 400 拒绝（Dapr 实例锁）', rerun.code === 400 && /已在执行中/.test((rerun.body || {}).error), rerun);

  // 不手动刷新：靠 SSE 通知 + 重拉，页面应自动推进
  const gateBadge = page.locator('.stage .cr-state').filter({ hasText: /^待打 tag$/ });
  const badgeVisible = await gateBadge.waitFor({ timeout: 90000 }).then(() => true, () => false);
  const atGate = (await api(page, `/api/state?pbc=${unit}`)).body.items[id];
  check('3 页面自动显示「待打 tag」（无需手动刷新）', badgeVisible && atGate?.run === 'waiting', atGate && { run: atGate.run, step: atGate.step });
  check('3 第六步是人工闸且未执行', atGate?.step === 5 && atGate.steps[5].st === 'todo' && atGate.steps[5].human === true, atGate?.steps[5]);
  check('3 前五步全部完成', atGate?.steps.slice(0, 5).every((step) => step.st === 'done'), atGate?.steps.map((s) => s.st));


  // ---- 4. 验收未完成时打 tag 仍被门禁拒绝 ----
  const before = (await api(page, `/api/state?pbc=${unit}`)).body.commits[0];
  const deny = await api(page, `/api/units/${unit}/tag`, { method: 'POST' });
  check('4 未完成验收打 tag 返回 400', deny.code === 400 && /验收/.test((deny.body || {}).error), deny);
  const afterDeny = (await api(page, `/api/state?pbc=${unit}`)).body.commits[0];
  check('4 门禁拒绝后当前提交仍未打 tag', !afterDeny.tag && afterDeny.no === before.no, { before: before.tag, after: afterDeny.tag });

  // ---- 4b. 验收：清单从 AT 进账本，人逐条判定（#70）----
  // 没有清单、没验完、验的是旧提交，`tagUnit` 一律拒绝——201 不能凭空拿到。
  const st1 = (await api(page, `/api/state?pbc=${unit}`)).body || {};
  const cs = st1.checks || [];
  const headNo = ((st1.commits || [])[0] || {}).no;
  check('4b 交付后账本里有验收清单，并绑在 HEAD 上',
    cs.length === 1 && cs[0].id === 'AT-01' && cs[0].st === 'todo' && cs[0].commit === headNo &&
      st1.checkCommit === headNo, { total: cs.length, head: headNo, st: cs.map((c) => c.st) });
  const ds = [];
  for (const c of cs) {
    ds.push((await api(page, `/api/checks/${c.id}/decide?pbc=${unit}`, {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ st: 'pass', commit: headNo }),
    })).code);
  }
  check('4b BA 逐条判定通过', ds.length === cs.length && ds.every((x) => x === 200 || x === 201), ds);

  // ---- 5. BA 打 tag → 进「发布编排」池 ----
  const st = (await api(page, `/api/state?pbc=${unit}`)).body;
  const hasEvidence = st.checkCommit === before.no && st.test?.commit === before.no
    && st.test.total > 0 && st.test.pass === st.test.total && /^sha256:[0-9a-f]{64}$/.test(before.digest);
  const verdict = hasEvidence && await api(page, `/api/checks/AT-01/decide?pbc=${unit}`, {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ st: 'pass', commit: before.no }),
  });
  check('5 BA 核实当前提交的测试与摘要并判定通过', verdict?.code === 201, verdict?.body);
  const ok = await api(page, `/api/units/${unit}/tag`, { method: 'POST' });
  check('5 BA 打 tag 返回 201', ok.code === 201 && !!(ok.body && ok.body.tag), ok.body);

  const unitNow = (((await api(page, '/api/units')).body || {}).units || []).find((u) => u.id === unit);
  check('5 单元 HEAD 上有 tag（进池）',
    !!unitNow && !!ok.body && unitNow.headTag === ok.body.tag, unitNow && { head: unitNow.head, headTag: unitNow.headTag });

  const { body: trail } = await api(page, `/api/facts?pbc=${unit}`);
  const humanFacts = trail.facts.filter((f) =>
    ['unit.created', 'item.created', 'item.run.started', 'check.decided', 'tag.created'].includes(f.type));
  check('5 登记、建单、发起、验收与打 tag 均以 BA 落账',
    ['unit.created', 'item.created', 'item.run.started', 'check.decided', 'tag.created']
      .every((type) => humanFacts.some((f) => f.type === type))
      && humanFacts.every((f) => f.actor === 'BA'), humanFacts.map(({ seq, type, actor }) => ({ seq, type, actor })));
  check('5 已完成的人工验收推进工作项', trail.facts.some((f) => f.type === 'item.verified'));
  if (process.env.SHOTS) {
    fs.mkdirSync(process.env.SHOTS, { recursive: true });
    await page.locator('.stage .cr-state').filter({ hasText: /^已打 tag$/ }).waitFor({ timeout: 15000 });
    await page.screenshot({ path: path.join(process.env.SHOTS, '单会话打tag.png') });
    fs.writeFileSync(path.join(process.env.SHOTS, 'facts.json'), JSON.stringify({
      unit, item: id, sessionRole: roleNow, tag: ok.body, test: st.test,
      checks: cs.map(({ id: checkID, commit }) => ({ id: checkID, commit })),
      facts: humanFacts, denied: { anonymousRun: denied.status, pendingAcceptance: deny.code },
    }, null, 2) + '\n');
  }

  // ---- 5b. 作废单元：账本只追加，删掉是一条 unit.removed 事实；id 作废后可重建（#40）----
  // 用另一个 id 走这一条，不动上面那个带 tag 的单元（作废它会挡住后续断言）。
  const gone = unit + 'x';
  const mk = await api(page, '/api/units', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id: gone, name: '作废验收单元', kind: 'pbc', proj: 'p1' }),
  });
  check('5b 建一个待作废的单元', mk.code === 201, mk.body);
  // createdSeq 是 CAS：作废只针对「列表里看到的那一版登记」，登记换过就 409（#40）。
  const rm = await api(page, `/api/units/${gone}?createdSeq=${mk.body?.registrySeq}`, { method: 'DELETE' });
  check('5b BA 作废单元返回 200', rm.code === 200, rm.body);
  const afterRm = (await api(page, '/api/units')).body || {};
  const stillThere = (afterRm.units || []).some((u) => u.id === gone);
  // 作废后的单元不再出现在 /api/units 的单元列表里，单元自己的事实链一条不动。
  check('5b 作废后不再列在单元里', !stillThere, { stillThere });
  const goneFacts = ((((await api(page, `/api/facts?pbc=units`)).body || {}).facts) || []).map((f) => f.type);
  check('5b 账本上留下的是 unit.removed 事实（不是物理删除）', goneFacts.includes('unit.removed'), goneFacts.slice(0, 6));
  const again = await api(page, '/api/units', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id: gone, name: '作废验收单元（重建）', kind: 'pbc', proj: 'p1' }),
  });
  check('5b 作废后的 id 可以重建（单元日志里没有历史作业）', again.code === 201, again.body);

  // ---- 6. 通知中心由事实派生 ----
  const notes = ((await api(page, '/api/notifications')).body || {}).notifications || [];
  check('6 通知中心出现该单元的 tag 事件', notes.some((n) => n.type === 'tag.created' && n.unit === unit), notes.slice(0, 2));

  // 注意：本脚本主动触发了准入与业务门禁，
  // 浏览器把它们记为资源加载错误；那不是页面的 JS 异常。
  const realErrors = pageErrors.filter((e) => !/Failed to load resource/.test(e));
  check('页面无 JS 异常', realErrors.length === 0, realErrors.slice(0, 3));
  const unexpected = httpErrors.filter(
    (e) => !e.endsWith('/favicon.ico') && !/\/api\/items\/US-\d+\/run/.test(e) && !/\/api\/units/.test(e),
  );
  check('除脚本主动触发的门禁外无 HTTP 错误', unexpected.length === 0, unexpected.slice(0, 5));

  await browser.close();
  const failed = results.filter((r) => !r.ok);
  console.log('SUMMARY ' + (results.length - failed.length) + '/' + results.length + ' passed');
  process.exit(failed.length ? 1 : 0);
})().catch((e) => { console.error('FATAL', e); process.exit(2); });
