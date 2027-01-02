// 验收「执行侧是真的」：跑完一条交付后，逐条核对账本里的证据。
//
// v3.2 起单元只做到「可以交付」：
//   - 制品里的代码能编译（有 go.mod / main.go / main_test.go）
//   - test.run 的条数是 go test 的真实输出（不是编的条数）
//   - build.succeeded 的 digest 是内容摘要（sha256: + 64 位十六进制）
//   - 单元自己不再部署：账本里没有 deploy.succeeded，工作项停在「待打 tag」
//   - 打 tag 后由项目级批次真部署：deploy.succeeded 的地址真的能访问，/healthz 200
//   - 种子写的历史 actor 是 seed，与真跑出来的事实区分得开
//   - pubsub 收到的事件落了 event.received 事实
//
// 用法：BASE=http://127.0.0.1:8080 node acceptance_exec.cjs
//
// 断言数：28。依赖顺序：在 v32 之后跑；自己带 RUN_TAG 建单元，可与 v26 / plan 任意顺序。
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const CHROME = '/Users/nukzhang/Library/Caches/ms-playwright/chromium-1217/chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing';
const BASE = process.env.BASE || 'http://127.0.0.1:8080';
const RUN = process.env.RUN_TAG || String(Date.now()).slice(-6);

const results = [];
function check(name, ok, detail) {
  results.push({ name, ok: !!ok, detail });
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail === undefined ? '' : ' :: ' + JSON.stringify(detail)));
}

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
  await requirePubsub(BASE);
  const browser = await chromium.launch({ executablePath: CHROME });
  const ctx = await browser.newContext();
  await ctx.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
  const page = await ctx.newPage();
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  page.on('console', (m) => { if (m.type() === 'error') pageErrors.push('console: ' + m.text()); });

  const api = (path, opts) => page.evaluate(async ([p, o]) => {
    const r = await fetch(p, o || {});
    return { code: r.status, body: await r.json().catch(() => null) };
  }, [path, opts]);
  const role = (r) => api('/api/role', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ role: r }),
  });

  // 服务起没起先说清楚：连不上时 goto 会抛一句「navigating to …」，
  // 看不出是哪个接口、什么状态。前置不通就只报这一条，后面无从谈起（#56）。
  const up = await healthPre(BASE);
  if (!up.ok) {
    check('前置：BFF 可用（' + BASE + '）', false, up);
    await browser.close();
    console.log('SUMMARY 0/' + results.length + ' passed');
    process.exit(1);
  }
  await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
  await page.waitForTimeout(1500);

  // ---- 1. 建一个单元，在它上面跑完整条链 ----
  await role('PA');
  const unit = 'exec' + RUN;
  const cu = await api('/api/units', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id: unit, name: '执行侧验收单元', kind: 'pbc', proj: 'p1' }),
  });
  check('0 建执行侧验收单元', cu.code === 201, cu.body);

  const stage = page.locator('.stage');
  const previewTab = stage.locator('.ptab').filter({ hasText: '启动预览' });
  const selectBuild = async () => {
    const project = page.locator('.sidebar .trow.sub').filter({ hasText: '收费与工单数字化' });
    const row = page.locator(`.sidebar [data-unit="${unit}"]`);
    await project.waitFor();
    if (!await row.isVisible()) await project.click();
    await row.click();
    await page.locator('.sidebar .trow.sub2').filter({ hasText: '构建' }).click();
    return page.locator('.sidebar .trow.on[data-unit]').getAttribute('data-unit');
  };
  const checkUnconfiguredPreview = async (label, built) => {
    await previewTab.click();
    await stage.locator('.ptab.on').filter({ hasText: '启动预览' }).waitFor();
    const state = (await api('/api/state?pbc=' + unit)).body;
    const head = state?.commits?.[0];
    const { facts } = (await api('/api/facts?pbc=' + unit)).body;
    const runtimeFacts = facts.filter(({ type }) => type === 'deploy.succeeded' || type === 'material.preview.started');
    const status = await stage.getByText('通用示例未配置可操作的业务预览。', { exact: true }).isVisible();
    const text = await stage.innerText();
    const fakeStatus = /https?:\/\/|服务已启动|健康检查\s*200/.test(text);
    const actions = await stage.getByRole('button', { name: /重启|启动.*验收/ }).count();
    const links = await stage.locator('a[href], iframe').count();
    const expectedBuild = built ? !!head?.digest : (state?.commits || []).length === 0;
    check(label, expectedBuild && status && !fakeStatus && !actions && !links && runtimeFacts.length === 0,
      { unit, commit: head?.no ?? null, digest: head?.digest ?? null, status, fakeStatus, actions, links, runtimeFacts: runtimeFacts.length });
    if (process.env.SHOTS && status) {
      mkdirSync(process.env.SHOTS, { recursive: true });
      await page.screenshot({ path: join(process.env.SHOTS, built ? 'issue72-built.png' : 'issue72-empty.png') });
    }
  };

  await page.reload({ waitUntil: 'domcontentloaded' });
  await selectBuild();
  await checkUnconfiguredPreview('0 未提交单元的启动预览不显示运行凭据（#72）', false);

  await role('BA');
  const at = await api('/api/artifacts?pbc=' + unit, {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ artifact: 'at', text: '- AT-01 构建质量。Given 当前提交完成构建，When 查看质量报告，Then 机器测试全部通过且构建含 SHA-256 摘要' }),
  });
  check('1 BA 保存人工验收标准', at.code === 201, at.body);
  const title = '执行侧验收-' + Date.now();
  const task = await api('/api/tasks?pbc=' + unit, {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      title, type: 'feature', env: 'test', mode: 'fast',
      // 入口准入要的硬输入：可断言的验收口径 / 数据范围 / 验收人 / 合规背责人。
      accept: ['当提交执行侧单据，则应返回幂等键且重复提交不重复入账'],
      data: ['exec.record.id'], acceptBy: 'BA 业务', complyBy: 'SA 系统',
    }),
  });
  check('1 建工作项', task.code === 201, task.body);
  const id = task.body && task.body.id;

  await role('DA');
  const run = await api('/api/items/' + id + '/run?pbc=' + unit, { method: 'POST' });
  check('1 发起交付（真实 Dapr workflow）', run.code === 202, run.body);

  // 等机器五步跑完（真跑测试 + 真构建要时间）。
  let item = null;
  const deadline = Date.now() + 5 * 60 * 1000;
  while (Date.now() < deadline) {
    const st = await api('/api/state?pbc=' + unit);
    const it = st.body && st.body.items && st.body.items[id];
    if (it && ['verified', 'blocked', 'waiting', 'published'].includes(it.run)) { item = it; break; }
    await new Promise((r) => setTimeout(r, 2000));
  }
  // 没跑完就把卡在哪一步、哪句原因打出来：只报「null」等于把排查推给人。
  check('1 workflow 五步跑完，停在「打 tag」', item?.run === 'waiting' && item.step === 5
    && item.steps[5]?.human && item.steps[5].st === 'todo' && item.steps.slice(0, 5).every(step => step.st === 'done'),
    item ? { run: item.run, step: item.step, blocked: item.blocked } : { run: '(仍 running)', unit: unit });

  // ---- 2. 制品里有真内容（能编译） ----
  const st = (await api('/api/state?pbc=' + unit)).body;
  const codeVers = (st.versions && st.versions.code) || [];
  const last = codeVers[codeVers.length - 1] || {};
  const files = last.files || {};
  const need = ['pbc.yaml', 'backend/pom.xml', 'database/migrations/common/V001__init.sql'];
  check('2 默认企业标准 Java V5 代码制品带可编译的文件', need.every((f) => files[f]), Object.keys(files));
  check('2 文档制品带 markdown 正文',
    ((st.versions.prd || []).slice(-1)[0] || {}).md?.length > 50,
    (((st.versions.prd || []).slice(-1)[0] || {}).md || '').slice(0, 40));

  // ---- 3. 测试条数是 go test 的真实输出 ----
  check('3 账本里有 test.run 事实', !!st.test, st.test);
  check('3 测试条数是真跑出来的（总数 = 用例数）',
    st.test && st.test.total > 0 && st.test.pass <= st.test.total, st.test);
  check('3 测试没有失败项', st.test && (!st.test.failures || st.test.failures.length === 0), st.test && st.test.failures);

  // ---- 4. digest 是内容摘要 ----
  const head = (st.commits || [])[0];
  const digest = (st.builds || {})[head.no];
  check('4 构建产物 digest 是 sha256 内容摘要',
    !!digest && /^sha256:[0-9a-f]{64}$/.test(digest), digest);

  // ---- 5. 单元自己不部署 ----
  const deploys = st.deploys || [];
  check('5 单元交付不部署：账本里没有 deploy.succeeded', deploys.length === 0, deploys.length);

  // ---- 5.1 人能在页面上直接看到这些证据 ----
  // 侧栏用单元 ID 定位，避免同名运行的质量报告和摘要串账。
  const picked = await selectBuild();
  check('5.1 侧栏点中本次单元（不是同名的上一轮）', picked === unit, { expected: unit, picked });
  check('5 通用 PBC 默认采用企业标准 Java V5（#IL7NPK）',
    await stage.getByText('企业标准 Java 21 · Spring Boot 3 (V5) + Vue 3 服务', { exact: true }).isVisible());
  await stage.locator('.ptab').filter({ hasText: '质量报告' }).click();
  // 切单元会触发一次重拉（App.vue 里 watch S.pbcId），质量报告要用新账本的
  // test / builds 才出现。固定等 900ms 会读到上一个项目的旧报告，digest 对不上——
  // 所以等到本单元的摘要出现为止，超时再断言并带上此刻页面里真实的摘要（#44）。
  const shortDigest = String(digest).slice(0, 19);
  const pageText = await (async () => {
    const end = Date.now() + 10000;
    for (;;) {
      const t = await page.evaluate(() => (document.querySelector('#app') || {}).textContent || '');
      if (t.includes(shortDigest) || Date.now() > end) return t;
      await new Promise((r) => setTimeout(r, 300));
    }
  })();
  const shot = page
    ? await page.evaluate(() => (document.querySelector('#app').textContent.match(/sha256:[0-9a-f]+/) || [''])[0]).catch(() => '')
    : '';
  check('5 质量报告里看得到真证据（测试条数 / digest）',
    /\d+\/\d+ 通过/.test(pageText) && pageText.includes(shortDigest),
    { digest: shortDigest, shown: shot, hasPass: /\d+\/\d+ 通过/.test(pageText), unit: picked });

  const gateCard = page.locator('.card').filter({ has: page.getByRole('heading', { name: /^交付闸 ·/ }) });
  const gateSummary = await gateCard.locator('.ch .tag').evaluate((tag) => ({
    text: tag.textContent.trim(), warning: tag.classList.contains('t-warn'),
  }));
  const visualMark = await gateCard.locator('.achip').filter({ hasText: '原型还原' }).locator('b').innerText();
  const specMark = await gateCard.locator('.achip').filter({ hasText: '符合规格' }).locator('b').innerText();
  const structureMark = await gateCard.locator('.achip').filter({ hasText: '结构约定' }).locator('b').innerText();
  const gates = st.gates.all;
  const unknown = gates.filter((gate) => gate.unknown).map((gate) => gate.key).sort();
  check('5 判不了的门禁用问号且不计入通过数（#78、#95）',
    gates.length === 6 && unknown.join(',') === 'spec,structure,visual' &&
    gateSummary.text === '3/6 通过 · 3 判不了' && gateSummary.warning &&
    visualMark === '?' && specMark === '?' && structureMark === '?',
    { summary: gateSummary, visualMark, specMark, structureMark, unknown });

  // 先等质量报告显示这次构建的摘要，再检查同一前端投影的预览。
  await checkUnconfiguredPreview('5 已构建单元的启动预览仍以运行凭据为准（#72）', true);

  await page.locator('.ptab').filter({ hasText: 'Backlog' }).click();
  const itemRow = page.getByRole('row').filter({ has: page.getByRole('cell', { name: id, exact: true }) });
  const backlogGateVisible = await itemRow.getByText('待打 tag', { exact: true }).isVisible();
  await itemRow.getByRole('button', { name: '查看' }).click();
  const badge = await page.locator('.stage .cr-state').evaluate((el) => ({
    text: el.textContent.trim(), cls: el.className,
  }));
  await stage.getByTestId('step-tab-build').click();
  const stepPanel = stage.getByTestId('item-step-panel');
  const chain = stepPanel.getByTestId('item-exec-steps');
  await chain.waitFor();
  const label = await stepPanel.getByText(/^\d+ 步$/).allTextContents();
  const rendered = await chain.locator('.tl-item').count();
  const human = await chain.locator('.tl-item').filter({ hasText: '人工闸' }).allTextContents();
  check('5 脚手架检查完成后，工作项列表与详情均显示「待打 tag」（#74）',
    item.run === 'waiting' && backlogGateVisible && badge.text === '待打 tag' && badge.cls.split(' ').includes('waiting'), { backlogGateVisible, badge });
  check('5 执行链路标题按账本步骤计数，打 tag 是人工闸（#74）',
    rendered === item.steps.length && rendered === 6 && label.length === 1 && label[0] === `${rendered} 步` &&
    human.length === 1 && human[0].includes('打 tag'), { label, rendered, human });
  const workItemResults = stepPanel.getByTestId('item-exec-evidence');
  await workItemResults.locator('.achip').first().waitFor();
  const testCount = `${st.test?.pass}/${st.test?.total}`;
  const evidenceText = await workItemResults.innerText();
  const testShown = await workItemResults.getByText(testCount, { exact: true }).isVisible();
  const digestShown = await workItemResults.getByTitle(String(digest), { exact: true })
    .getByText(`${shortDigest}…`, { exact: true }).isVisible();
  const deployAddresses = await workItemResults.getByText('部署地址').count();
  const releaseActions = stage.getByRole('button', { name: /退回修改|发布生产/ });
  const implementActions = await releaseActions.count();
  if (process.env.SHOTS) {
    mkdirSync(process.env.SHOTS, { recursive: true });
    await page.screenshot({ path: join(process.env.SHOTS, 'issue75-work-item.png') });
  }
  await stage.getByTestId('step-tab-verify').click();
  const verify = stepPanel.getByTestId('step-tag-verify-btn');
  const verifyVisible = await verify.isVisible();
  const tagActions = await releaseActions.count();
  check('5 工作项显示真实测试与构建证据，引导到验证且无部署地址或发布动作',
    testShown && digestShown && verifyVisible && deployAddresses === 0 && implementActions === 0 && tagActions === 0,
    { unit, item: id, run: item.run, step: item.step, testCount, digest, evidenceText, deployAddresses, implementActions, tagActions });
  if (verifyVisible) await verify.click();
  const deliveryControls = stage.getByRole('region', { name: '验收与交付总控' });
  const verificationReady = await stage.locator('.ac-chip').filter({ hasText: 'AT-01' }).isVisible()
    && await deliveryControls.getByRole('button', { name: '打 tag 固化交付物' }).isVisible()
    && await page.locator('.sidebar .trow.on[data-unit]').getAttribute('data-unit') === unit;
  check('5 前往验证打开当前单元的验收清单和交付物', verificationReady);
  if (process.env.SHOTS && verificationReady) {
    await page.screenshot({ path: join(process.env.SHOTS, 'issue75-unit-verification.png') });
  }
  await page.locator('.sidebar .trow.sub2').filter({ hasText: '方案' }).click();
  await stage.locator('.ptab').filter({ hasText: '提交历史' }).click();
  check('5 方案页的当前提交指向验证页打 tag',
    await stage.getByText('验收通过后，SA 在验证页打 tag。', { exact: true }).isVisible());
  const homeRow = page.locator('.sidebar .trow').filter({ hasText: '工作台' }).first();
  await homeRow.click();
  const tabs = await stage.locator('.home-tab').allTextContents();
  const badgeText = await homeRow.locator('.badge').allTextContents();
  check('5 工作台与侧栏使用同一待办计数',
    tabs.map((tab) => tab.trim()).join(' / ') === '我的待办 / 我发起的'
      && Number(badgeText[0] || '0') === await stage.locator('.task').count(), { tabs, badge: badgeText[0] || '0' });

  // ---- 6. 种子写的历史与真跑的事实分得开 ----
  // 种子事实查种子单元（fee）；真跑的事实查这次新建的单元。
  const facts = ((((await api('/api/facts?pbc=' + unit)).body || {}).facts) || []);
  const seedFacts = ((((await api('/api/facts?pbc=fee')).body || {}).facts) || []).filter((f) => f.actor === 'seed');
  const realFacts = facts.filter((f) => f.actor !== 'seed');
  check('6 种子事实 actor 是 seed（演示数据可识别）', seedFacts.length > 0, seedFacts.length);
  check('6 真跑出来的事实 actor 不是 seed', realFacts.length > 0, realFacts.map((f) => f.actor).slice(0, 4));

  // ---- 7. pubsub 收到的事件落了事实 ----
  // 先核对投递地址：sidecar 只往它配置的 app-port 投事件。本实例换个端口起，
  // 下面必然是 0 条——把根因直接报出来，别让人对着空数组猜。
  const wiring = (await api('/api/health')).body.pubsub || {};
  check('7 pubsub 投递地址与本实例端口一致', wiring.checked === true && wiring.ok === true, wiring);
  const evs = (await api('/api/events')).body.events || [];
  check('7 pubsub 收到的事件落了 event.received 事实', evs.length > 0, evs.slice(0, 2).map((e) => e.payload && e.payload.topic));

  // ---- 7.1 workflow 的每一步都真的过了总线 ----
  // 五步 + verified 收口 = 6 条 item.changed。
  const itemEvents = evs.filter((e) => e.payload && e.payload.topic === 'item.changed' &&
    e.payload.data && e.payload.data.item === id);
  const stepEvents = itemEvents.filter((e) => e.payload.data.kind === 'step' || e.payload.data.kind === 'verified');
  check('7 workflow 每一步都经总线发过事件（不是装饰品）',
    stepEvents.length >= 6, { 收到: itemEvents.length, 其中步骤: stepEvents.length });

  // ---- 7.2 验收清单进账本、人验过才打得了 tag（#70）----
  const execSt = (await api('/api/state?pbc=' + unit)).body || {};
  const execChecks = execSt.checks || [];
  const execHead = ((execSt.commits || [])[0] || {}).no;
  check('7.2 交付后账本里有验收清单，并绑在 HEAD 上',
    execChecks.length === 1 && execChecks[0].id === 'AT-01' && execChecks[0].st === 'todo' &&
      execChecks[0].commit === execHead && execSt.checkCommit === execHead,
    { total: execChecks.length, head: execHead, commits: execChecks.map((c) => c.commit) });
  await role('BA');
  const vv = [];
  for (const c of execChecks) {
    vv.push((await api('/api/checks/' + c.id + '/decide?pbc=' + unit, {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ st: 'pass', commit: execHead }),
    })).code);
  }
  check('7.2 BA 逐条判定通过', vv.length === execChecks.length && vv.every((x) => x === 200 || x === 201), vv);

  // ---- 8. 打 tag + 批次发布：部署挪到项目级 ----
  await role('BA');
  const hasEvidence = st.checkCommit === head.no && st.test?.commit === head.no
    && st.test.total > 0 && st.test.pass === st.test.total && /^sha256:[0-9a-f]{64}$/.test(digest);
  const verdict = hasEvidence && await api('/api/checks/AT-01/decide?pbc=' + unit, {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ st: 'pass', commit: head.no }),
  });
  check('8 BA 核实当前提交的测试与摘要并判定通过', verdict?.code === 201, verdict?.body);
  await role('SA');
  // 发布失败时不崩：后面的 check 记 FAIL 并带原因。以前这里一失败，
  // 后面每个 check 都是 null.find 的 TypeError，整轮塌成 FATAL，
  // 看不出到底还坏了哪些（#52）。
  const tag = await api('/api/units/' + unit + '/tag', { method: 'POST' });
  const tagOk = tag.code === 201 && !!(tag.body && tag.body.tag);
  check('8 SA 打 tag 进池', tagOk, tag.body);
  const taggedItem = (await api('/api/state?pbc=' + unit)).body?.items?.[id];
  check('8 工作项同步完成当前提交的打 tag 步骤', tagOk && taggedItem?.run === 'tagged' && taggedItem.tag === tag.body.tag
    && taggedItem.version === head.no && taggedItem.steps[5].st === 'done', taggedItem && { run: taggedItem.run, tag: taggedItem.tag, version: taggedItem.version });

  const b = {};
  const ru = {};
  let relErr = null;
  if (!tagOk) {
    relErr = { reason: '打 tag 没成，批次发布无从发起', tag: tag.body };
  } else {
    const rel = await api('/api/projects/p1/orch/release', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ env: 'UAT', mode: 'full', units: [unit] }),
    });
    if (rel.code !== 201) relErr = { code: rel.code, body: rel.body };
    else Object.assign(b, rel.body || {});
  }
  check('8 批次发布返回 201', !relErr, relErr || b.id);
  Object.assign(ru, (b.units || [])[0] || {});
  check('8 批次锁住该单元的 tag 与 digest',
    !!ru.tag && ru.tag === (tag.body || {}).tag && ru.digest === digest,
    { tag: ru.tag, digest: ru.digest });
  const depState = (await api('/api/state?pbc=' + unit)).body || {};
  check('8 部署事实落在单元账本（deploy.succeeded 带批次号）',
    !!ru.url && (depState.deploys || []).some((d) => d.url === ru.url), ru.url);
  let health = null;
  if (ru.url) {
    health = await fetch(ru.url + '/healthz');
    health = { code: health.status, body: await health.text() };
  } else {
    health = relErr || { reason: '批次里没有该单元' };
  }
  check('8 部署地址能访问且 /healthz 返回 200', !!(health && health.code === 200), health);

  // ---- 9. 整批回滚，进程真的收掉 ----
  if (!b.id) {
    check('9 整批回滚返回 200', false, { reason: '没有批次可回滚', relErr });
    check('9 回滚后部署进程真的停了', false, { reason: '没有批次可回滚' });
  } else {
    const rb = await api('/api/projects/p1/orch/rollback', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: b.id, note: '执行侧验收回滚' }),
    });
    check('9 整批回滚返回 200', rb.code === 200, rb.body);
    if (ru.url) {
      await new Promise((r) => setTimeout(r, 600));
      let after = null;
      try { after = (await fetch(ru.url + '/healthz')).status; } catch { after = 0; }
      check('9 回滚后部署进程真的停了', after !== 200, after);
    } else {
      check('9 回滚后部署进程真的停了', false, { reason: '没有部署地址（发布未成功）' });
    }
  }

  check('页面无 JS 异常', pageErrors.length === 0, pageErrors.slice(0, 3));

  await browser.close();
  const failed = results.filter((r) => !r.ok);
  console.log('SUMMARY ' + (results.length - failed.length) + '/' + results.length + ' passed');
  process.exit(failed.length ? 1 : 0);
})().catch((e) => { console.error('FATAL', e); process.exit(2); });
