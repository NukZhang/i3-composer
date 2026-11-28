// v3.2 全链路验收：四阶段 → 打 tag 进池 → 项目级发布编排（批次）→ 整批回滚。
//
// 判据仍然是账本事实，不是页面文案：
//   - 交付：item.verified（机器五步跑完，没有 deploy.succeeded）
//   - 打 tag：tag.created（HEAD 上，payload 带 digest）
//   - 发布：release.batch.created（锁 tag/digest；PBC 真起进程，Agent 无 URL）
//   - 回滚：release.batch.rolledback，且部署进程真的停了
//
// 用法：BASE=http://127.0.0.1:8080 RUN_TAG=v32 node acceptance_v32.cjs
//
// 断言数：57。依赖顺序：必须第一棒——第 2 段断言项目下只有 4 个种子单元，
// 别的套件建过单元之后再跑必红（不是产品缺陷，是这条脚本的前提）。
const { chromium } = require('playwright');
const fs = require('fs');
const path = require('path');

const CHROME = '/Users/nukzhang/Library/Caches/ms-playwright/chromium-1217/chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing';
const BASE = process.env.BASE || 'http://127.0.0.1:8080';
const SHOTS = process.env.SHOTS || path.join(__dirname, '../../docs/selftest-v32/shots');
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

(async () => {
  fs.mkdirSync(SHOTS, { recursive: true });
  const browser = await chromium.launch({ executablePath: CHROME });
  const ctx = await browser.newContext({ viewport: { width: 1500, height: 950 } });
  // 截图统一用明主题：正文是白底黑字，贴进文档和文章里不会变成一块黑屏。
  // 在应用启动前写入偏好，App.vue 挂载时按它加 body.light。
  await ctx.addInitScript(() => {
    try {
      localStorage.setItem('i3-theme', 'light');
    } catch {
      /* 忽略 */
    }
  });
  const page = await ctx.newPage();
  const pageErrors = [];
  const httpErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  page.on('console', (m) => { if (m.type() === 'error') pageErrors.push('console: ' + m.text()); });
  page.on('response', (r) => { if (r.status() >= 400) httpErrors.push(r.status() + ' ' + r.url()); });

  // 回滚前记一笔本机时钟：之后要判断「地址还应答」是不是 SIGKILL 刚过、内核还没收端口。
  let tRollback = 0;
  // 「进程停没停」用 Node 侧的新连接判：它不是页面的一部分，没有浏览器缓存/连接的干扰。
  // #41 自测遇过：浏览器里的 fetch 对已停掉的地址仍回 200（缓存/HTTP 缓存语义），
  // Node 侧 0.6s 就是连不上——用浏览器判会把「已经停了」判成「没停」。
  // 部署进程的 /healthz 正文是 JSON；别的东西（浏览器错误页、代理回答、别的服务）不是。
  // 只比 200 会把「端口被别的进程占着」误判成「我们的部署还活着」（#41 自测遇过：地址回 200，正文却不是 JSON）。
  const probeSvc = async (url) => {
    let ctl; let timer;
    try {
      ctl = new AbortController();
      timer = setTimeout(() => ctl.abort(), 1500);
      const r = await fetch(url + '/healthz', { cache: 'no-store', signal: ctl.signal });
      const txt = await r.text();
      let json = false;
      try { JSON.parse(txt); json = true; } catch { json = false; }
      return { code: r.status, json, server: r.headers.get('server') || '', body: txt.slice(0, 60) };
    } catch (e) {
      return { code: 0, err: String(e && e.message || e).slice(0, 60) };
    } finally {
      clearTimeout(timer);
    }
  };
  const api = (p, opts) => page.evaluate(async ([x, o]) => {
    const r = await fetch(x, o || {});
    return { code: r.status, body: await r.json().catch(() => null) };
  }, [p, opts]);
  // postJSON 带请求体：checkDecide 读 body 里的判定结论，没有 body 会 400。
  const postJSON = (p, body) => api(p, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  });
  const role = async (r) => {
    await page.click('.rolebtn:has-text("' + r + '")');
    await page.waitForTimeout(400);
  };
  let shotNo = 0;
  const shot = async (name) => {
    const file = String(++shotNo).padStart(2, '0') + '-' + name + '.png';
    await page.screenshot({ path: path.join(SHOTS, file), fullPage: false });
    return file;
  };

  await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
  await page.waitForTimeout(1500);

  // ---- 1. 侧栏：四阶段，发布编排入口在项目行 ----
  await page.evaluate(() => {
    const rows = Array.from(document.querySelectorAll('.sidebar .trow'));
    const p = rows.find((x) => x.textContent.includes('收费与工单数字化'));
    if (p) p.click();
  });
  await page.waitForTimeout(900);
  const stages = await page.evaluate(() => Array.from(document.querySelectorAll('.sidebar .trow.sub2')).map((x) => x.textContent.trim()));
  check('1 单元只有四个阶段（方案/原型/构建/验证）', stages.length === 4 && !stages.includes('发布'), stages);
  const ico = await page.evaluate(() => !!document.querySelector('.sidebar .orch-ico'));
  check('1 项目行有「发布编排」图标', ico);
  await shot('侧栏四阶段');

  // ---- 2. 发布编排页：编排链 / 就绪检查 / 勾选 ----
  await page.locator('.sidebar .orch-ico').first().click();
  await page.waitForTimeout(1200);
  const orch = (await api('/api/projects/p1/orch')).body;
  const ready = orch.units.filter((u) => u.ready).length;
  const blocked = orch.units.filter((u) => !u.ready).length;
  check('2 编排链列出项目下全部单元', orch.units.length === 4, orch.units.map((u) => u.id + ':' + u.kind));
  check('2 就绪 / 阻塞与账本一致（种子 2 就绪 2 阻塞）', ready === 2 && blocked === 2, { ready, blocked });
  check('2 页面渲染 4 张单元卡', await page.locator('.orch-card').count() === 4, await page.locator('.orch-card').count());
  await shot('发布编排');

  // 勾选：只选 Agent → 2 个；全不选 → 按钮禁用
  await page.evaluate(() => { const b = Array.from(document.querySelectorAll('.stage button')).find((x) => x.textContent.startsWith('只 Agent')); if (b) b.click(); });
  await page.waitForTimeout(500);
  const selCount = await page.evaluate(() => document.querySelectorAll('.orch-card:not(.off)').length);
  check('2 筛选「只 Agent」后选中 2 个单元', selCount === 2, selCount);
  await page.evaluate(() => { const b = Array.from(document.querySelectorAll('.stage button')).find((x) => x.textContent.startsWith('全部')); if (b) b.click(); });
  await page.waitForTimeout(400);

  // ---- 3. 批次发布：qa + dun 一起上，锁两个 tag；Agent 无 URL ----
  await role('SA');
  await page.evaluate(() => {
    const cards = Array.from(document.querySelectorAll('.orch-card'));
    for (const c of cards) {
      const name = c.textContent;
      if (!name.includes('交付质检 Agent') && !name.includes('催缴策略')) c.click();
    }
  });
  await page.waitForTimeout(400);
  const rel = await api('/api/projects/p1/orch/release', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ env: 'SIT', mode: 'full', units: ['qa', 'dun'] }),
  });
  check('3 SA 发布混合批次返回 201', rel.code === 201, rel.body && rel.body.id);
  const batch = rel.body || {};
  check('3 批次锁住两个 tag', (batch.units || []).length === 2 && batch.units.every((u) => u.tag), batch.units && batch.units.map((u) => u.name + ' ' + u.tag));
  const pbcUnit = (batch.units || []).find((u) => u.binary);
  const agUnit = (batch.units || []).find((u) => !u.binary);
  check('3 PBC 真部署（有 URL），Agent 产物没有进程（无 URL）',
    !!(pbcUnit && pbcUnit.url) && !(agUnit && agUnit.url), { pbc: pbcUnit && pbcUnit.url, agent: agUnit && agUnit.url });
  let health = null;
  if (pbcUnit && pbcUnit.url) {
    const r = await fetch(pbcUnit.url + '/healthz');
    health = r.status;
  }
  check('3 部署地址 /healthz 真的 200', health === 200, health);
  // 批次是账本外的东西：靠 /api/health 之外的一条「有变化」通知驱动重拉，
  // 给它几秒，而不是写死 400ms。
  const seen = await waitFor(
    () => page.evaluate((id) => document.querySelector('.stage').textContent.includes(id), batch.id),
    8000, 400,
  );
  check('3 页面历史批次里出现该批次', !!seen, batch.id);
  await shot('批次发布后');

  // ---- 4. 整批回滚：进程真的停了 ----
  const rb = await api('/api/projects/p1/orch/rollback', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id: batch.id, note: '验收回滚' }),
  });
  check('4 整批回滚返回 200', rb.code === 200 && rb.body.status === 'rolledback', rb.body);
  tRollback = Date.now();
  if (pbcUnit && pbcUnit.url) {
    // SIGKILL 不会让进程自己释放端口：内核异步回收它的 fd，几十毫秒内还可能应答一次
    // （#41 自测遇过：600ms 仍读到 200）。这里等到「不再 200」为止，上限 5s，
    // 超时才判失败并带上最终状态——不是一读到 200 就断言。
    await new Promise((r) => setTimeout(r, 600));
    let after = { code: 0 };
    const end = Date.now() + 5000;
    for (;;) {
      after = await probeSvc(pbcUnit.url);
      if (!(after.code === 200 && after.json) || Date.now() > end) break;
      await new Promise((r) => setTimeout(r, 300));
    }
    check('4 回滚后部署进程真的停了', !(after.code === 200 && after.json), { http: after, msAfterRollback: Date.now() - tRollback });
  }
  // #41 / #29：回滚之后账本不再说「部署成功」，批次状态与进程状态分开说
  const depAfter = ((await api('/api/state?pbc=' + pbcUnit.id)).body || {}).deploys || [];
  // 只看批次里那个单元的部署：本批次的 success 必须已被撤销，且每条都带批次号。
  // 不要求「一条 success 都没有」——别的批次/账号里的历史部署不归这条断言管，而它只应该
  // 在「这条部署本该被撤销却还写着 success」时失败。
  const mine = depAfter.filter((d) => d.batch === batch.id);
  check('4 回滚后单元账本里没有仍算数的部署（旧 success 被撤销）',
    mine.length > 0 && !mine.some((d) => d.status === 'success'),
    depAfter.map((d) => d.status + ' ' + d.url + ' @' + d.batch));
  check('4 部署事实能被批次认领（带 batch 号）',
    depAfter.every((d) => d.batch), depAfter.map((d) => d.batch));
  const orchAfter = ((await api('/api/projects/p1/orch')).body || {});
  const bi = (orchAfter.batches || []).findIndex((x) => x.id === batch.id);
  check('4 编排接口给出批次进程是否在线（回滚后不在线）', bi >= 0 && orchAfter.live[bi] === false,
    { live: orchAfter.live && orchAfter.live[bi], status: bi >= 0 && orchAfter.batches[bi].status });
  // #29：批次回滚后，里面上过线的单元行也要撤销——不能只改批次状态、单元还写着 deployed。
  const rbUnits = bi >= 0 ? orchAfter.batches[bi].units.filter((u) => u.binary) : [];
  check('4 批次回滚后单元行不再是 deployed', rbUnits.length > 0 && rbUnits.every((u) => u.status === 'rolledback'),
    rbUnits.map((u) => u.id + ':' + u.status));

  const rb2 = await api('/api/projects/p1/orch/rollback', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id: batch.id }),
  });
  check('4 重复回滚被拒（批次已经回滚过）', rb2.code === 400, rb2.body);

  // ---- 5. 未打 tag 的单元进不了批次 ----
  // #23：灰度还没接，接口必须拒绝——不能再「收下但行为与全量一样」。
  {
    const gray = await api('/api/projects/p1/orch/release', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ env: 'SIT', mode: 'gray', units: [pbcUnit && pbcUnit.id] }),
    });
    check('4.2 灰度放量未开放：mode=gray 被拒绝且点名', gray.code === 400 && /灰度/.test(gray.body.error), gray.body);
  }
  const relFee = await api('/api/projects/p1/orch/release', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ env: 'SIT', mode: 'full', units: ['fee'] }),
  });
  check('5 未打 tag 的单元被拦，且点名', relFee.code === 400 && /还没打 tag/.test(relFee.body.error) && /收费缴费/.test(relFee.body.error), relFee.body);

  // #29：同单元再发一次，新批次在线、旧地址已死——账本状态与进程状态分开说。
  {
    const rel1 = await api('/api/projects/p1/orch/release', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ env: '预发', mode: 'full', units: [pbcUnit && pbcUnit.id] }),
    });
    const okURL = rel1.code === 201 ? ((rel1.body.units || [])[0] || {}).url : '';
    const o2 = ((await api('/api/projects/p1/orch')).body || {});
    const i2 = (o2.batches || []).findIndex((x) => x.id === (rel1.body && rel1.body.id));
    check('5.1 同单元再发一次，新批次 live=true', !!okURL && i2 >= 0 && o2.live[i2] === true,
      { code: rel1.code, okURL, live: o2.live && o2.live[i2] });
    const newFacts = ((((await api('/api/state?pbc=' + pbcUnit.id)).body || {}).deploys) || []);
    // 同一账本跑过多轮时，这个单元身上会有前面几轮的部署事实（各自带批次号）。
    // 只认「最后两条」：上一轮发的那条（已被本轮换版本收掉，仍记 success 但进程不在）
    // 与本轮这条；判据是「两个不同的批次号、后一条是 success 且归本轮批次」（#61）。
    const tail = newFacts.slice(-2);
    const ids = new Set(tail.map((d) => d.batch));
    check('5.1 两条部署事实分别归两个批次（后一条 success 并带新批次号）',
      tail.length === 2 && ids.size === 2 && tail[1].status === 'success' &&
        tail[1].batch === rel1.body.id,
      { facts: newFacts.map((d) => d.status + '@' + d.batch), batch: rel1.body && rel1.body.id });
  }

  // ---- 6. 打 tag 的前置：验收没全过就打不动 ----
  const tagFee = await api('/api/units/fee/tag', { method: 'POST' });
  check('6 验收未全过的单元打不了 tag（点名还差几条）', tagFee.code === 400 && /还差/.test(tagFee.body.error), tagFee.body);
  const tagDunx = await api('/api/units/dunx/tag', { method: 'POST' });
  check('6 话术 Agent 打不了 tag（评测/验收未过）', tagDunx.code === 400 && /还差/.test(tagDunx.body.error), tagDunx.body);

  // ---- 7. 新单元全链路：建单元 → 交付（五步）→ verified → 打 tag → 进池 ----
  await role('PA');
  const unitID = 'v32x' + RUN;
  const cu = await api('/api/units', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id: unitID, name: '验收单元' + RUN, kind: 'pbc', proj: 'p1' }),
  });
  check('7 PA 建单元（只剩 pbc / agent 两种）', cu.code === 201, cu.body);
  const cuHy = await api('/api/units', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id: 'hy' + RUN, name: '组合单元', kind: 'hybrid', proj: 'p1' }),
  });
  check('7 hybrid 被拒（一个单元只有一个 tag）', cuHy.code === 400 && /不再支持 hybrid/.test(cuHy.body.error), cuHy.body);

  await role('BA');
  const t = await api('/api/tasks?pbc=' + unitID, {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      title: '验收单元 · 首次交付', type: 'new', env: 'test', mode: 'fast',
      // 入口准入要的硬输入：可断言的验收口径 / 数据范围 / 验收人 / 合规背责人。
      accept: ['当业主提交缴费单，则应生成幂等键且重复提交不重复入账'],
      data: ['fee.bill.amount'], acceptBy: 'BA 业务', complyBy: 'SA 系统',
    }),
  });
  const itemID = t.body && t.body.id;
  check('7 BA 建工作项', t.code === 201 && !!itemID, itemID);

  await role('DA');
  const run = await api(`/api/items/${itemID}/run?pbc=${unitID}`, { method: 'POST' });
  check('7 DA 发起交付', run.code === 202, run.body && run.body.instance);
  const verified = await waitFor(async () => {
    const st = (await api(`/api/state?pbc=${unitID}`)).body;
    const it = st && st.items && st.items[itemID];
    return it && it.run === 'verified' ? it : null;
  }, 180000, 1500);
  check('7 五步跑完，停在「打 tag」', !!verified && verified.step === 5, verified && { run: verified.run, step: verified.step });
  const facts = (await api(`/api/items/${itemID}?pbc=${unitID}`)).body.facts || [];
  const ft = facts.map((f) => f.type);
  check('7 账本有 test.run / build.succeeded，且没有 deploy.succeeded', ft.includes('test.run') && ft.includes('build.succeeded') && !ft.includes('deploy.succeeded'), ft);
  const tf = facts.find((f) => f.type === 'test.run');
  const bf = facts.find((f) => f.type === 'build.succeeded');
  check('7 测试是真跑出来的', !!tf && tf.payload.total > 0, tf && tf.payload);
  check('7 digest 是 sha256 内容摘要', !!bf && /^sha256:[0-9a-f]{64}$/.test(bf.payload.digest), bf && bf.payload.digest);

  // 验证页截图：交付物卡（打 tag 前）
  await page.evaluate((id) => {
    const rows = Array.from(document.querySelectorAll('.sidebar .trow'));
    const p = rows.find((x) => x.textContent.includes('收费与工单数字化'));
    if (p) p.click();
  }, null);
  await page.waitForTimeout(700);
  await page.evaluate((name) => {
    const rows = Array.from(document.querySelectorAll('.sidebar .trow'));
    const p = rows.find((x) => x.textContent.trim().startsWith(name));
    if (p) p.click();
  }, '验收单元' + RUN);
  await page.waitForTimeout(600);
  await page.evaluate(() => { const s = Array.from(document.querySelectorAll('.sidebar .trow.sub2')).find((x) => x.textContent.trim().startsWith('验证')); if (s) s.click(); });
  await page.waitForTimeout(900);
  await shot('打tag前');

  // 验收清单必须真的进账本、绑在这一版提交上（#70）。以前这里什么都不查：
  // AT 正文写着 AC-1..AC-5，账本里 checks 是 null，tag 闸整段被跳过。
  const stBefore = (await api(`/api/state?pbc=${unitID}`)).body || {};
  const checks70 = stBefore.checks || [];
  const headNo70 = ((stBefore.commits || [])[0] || {}).no;
  check('7 交付后账本里有验收清单（AT 的 AC 落成 check.defined）',
    checks70.length >= 5 && checks70.every((c) => c.st === 'todo'),
    { total: checks70.length, st: checks70.map((c) => c.st) });
  check('7 清单绑定在 HEAD 这个提交上',
    !!headNo70 && checks70.every((c) => c.commit === headNo70),
    { head: headNo70, commits: checks70.map((c) => c.commit) });
  // 拿 SA 身份试打 tag：权限是对的，挡它的是「还没验」。
  await role('SA');
  const early = await api(`/api/units/${unitID}/tag`, { method: 'POST' });
  check('7 清单还没验就点打 tag → 400 点名还差几条',
    early.code === 400 && /还差 \d+ 条验收/.test((early.body || {}).error || ''), early.body);

  // BA 逐条验过（人验的，机器代替不了）：清单从 todo 走到 pass。
  await role('BA');
  const decided = [];
  for (const c of checks70) {
    const one = await postJSON(`/api/checks/${c.id}/decide?pbc=${unitID}`, { st: 'pass' });
    decided.push({ id: c.id, code: one.code });
  }
  check('7 BA 逐条判定通过（AC-1..AC-5）',
    decided.length === checks70.length && decided.every((d) => d.code === 200 || d.code === 201), decided);

  await role('SA');
  const tag = await api(`/api/units/${unitID}/tag`, { method: 'POST' });
  check('7 SA 打 tag 进池', tag.code === 201 && !!tag.body.tag, tag.body);
  const tag2 = await api(`/api/units/${unitID}/tag`, { method: 'POST' });
  check('7 重复打 tag 被拒', tag2.code === 400, tag2.body);
  const unitNow = ((await api('/api/units')).body.units || []).find((u) => u.id === unitID);
  check('7 单元 HEAD 上有 tag', !!unitNow && unitNow.headTag === tag.body.tag, unitNow && { head: unitNow.head, headTag: unitNow.headTag });
  const orch2 = (await api('/api/projects/p1/orch')).body;
  const ou = (orch2.units || []).find((u) => u.id === unitID);
  check('7 打 tag 后编排里就绪', !!ou && ou.ready === true, ou && { ready: ou.ready, reason: ou.reason });
  await page.waitForTimeout(400);
  await shot('打tag后');

  // ---- 8. Backlog（v3.2）：版本下拉 / 工作项在前 / story-task 分层 / 文档收起 ----
  await page.evaluate(() => {
    const rows = Array.from(document.querySelectorAll('.sidebar .trow'));
    const p = rows.find((x) => x.textContent.trim().startsWith('收费缴费'));
    if (p) p.click();
  });
  await page.waitForTimeout(700);
  await page.evaluate(() => { const s = Array.from(document.querySelectorAll('.sidebar .trow.sub2')).find((x) => x.textContent.trim().startsWith('构建')); if (s) s.click(); });
  await page.waitForTimeout(600);
  await page.evaluate(() => { const t = Array.from(document.querySelectorAll('.ptab')).find((x) => x.textContent.includes('Backlog')); if (t) t.click(); });
  await page.waitForTimeout(800);
  const bk = await page.evaluate(() => ({
    sel: !!document.querySelector('.ws select'),
    stories: document.querySelectorAll('.backlog-tb .bk-story').length,
    tasks: document.querySelectorAll('.backlog-tb .bk-task').length,
    docCollapsed: document.body.textContent.includes('文档默认收起'),
    order: (() => {
      const tb = document.querySelector('.backlog-tb');
      const doc = document.querySelector('.stage').textContent;
      return tb && doc.indexOf('工作项') < doc.indexOf('Backlog 文档');
    })(),
  }));
  check('8 Backlog 有版本下拉', bk.sel);
  check('8 story / task 分层渲染', bk.stories >= 3 && bk.tasks >= 3, { stories: bk.stories, tasks: bk.tasks });
  check('8 工作项在工作项表里、文档默认收起且在后面', bk.docCollapsed && bk.order, bk);
  await shot('Backlog');

  // ---- 9. Agent 工厂：平台员工与交付产物分开 ----
  await page.evaluate(() => { const b = Array.from(document.querySelectorAll('.rolebtn')).find((x) => x.textContent.includes('Agent 工厂')); if (b) b.click(); });
  await page.waitForTimeout(1000);
  const fac = await page.evaluate(() => document.querySelector('.stage').textContent);
  const agents = (await api('/api/agents')).body.agents;
  const workers = agents.filter((a) => !a.product).length;
  const products = agents.filter((a) => a.product).length;
  check('9 平台员工 5 名 / 交付产物 2 个', workers === 5 && products === 2, { workers, products });
  check('9 页面上没有「质检工程师 / 催缴专员」这类错位命名',
    !/质检工程师|催缴专员|UI设计师|业务分析员/.test(fac), fac.slice(0, 80));
  await shot('Agent工厂');

  // ---- 10. 项目页只剩两种构成 ----
  await page.evaluate(() => {
    const rows = Array.from(document.querySelectorAll('.sidebar .trow'));
    const p = rows.find((x) => x.textContent.includes('收费与工单数字化'));
    if (p) p.click();
  });
  await page.waitForTimeout(900);
  const proj = await page.evaluate(() => document.querySelector('.stage').textContent);
  check('10 项目页只有 PBC / Agent 两组，没有「PBC + Agent」', !proj.includes('PBC + Agent'), proj.slice(0, 120));

  // ---- 11. 回放：按 tag 打下去的那一刻重算投影 ----
  // 「凭什么能发」要能当场核对：闸是当时算的那组，不是今天的账本重算一遍。
  const rp = await api(`/api/units/${unitID}/replay?tag=${encodeURIComponent(tag.body.tag)}`);
  check('11 已打 tag 的单元可回放（200）', rp.code === 200, rp.body && rp.body.tag);
  check('11 回放停在打 tag 的那次提交', rp.code === 200 && rp.body.commit === tag.body.commit, rp.body && { commit: rp.body.commit, tagCommit: tag.body.commit });
  check('11 回放带出当时那组闸（五条，含「判不了」）',
    rp.code === 200 && (rp.body.gates || []).length === 5 && rp.body.gates.some((g) => g.unknown)
      && rp.body.gates.some((g) => g.key === 'spec'),
    rp.body && rp.body.gates);
  check('11 回放窗口右端是 tag.created 的 seq', rp.code === 200 && (rp.body.facts || []).some((f) => f.seq === rp.body.seq && f.type === 'tag.created'), rp.body && { seq: rp.body.seq });
  // 证据先于凭据落账：闸那条紧挨着 tag 那条。
  const tagFacts = (await api(`/api/facts?pbc=${unitID}`)).body.facts.map((f) => f.type);
  check('11 账本里 gate.evaluated 紧挨着 tag.created', tagFacts.indexOf('tag.created') >= 0 && tagFacts[tagFacts.indexOf('tag.created') + 1] === 'gate.evaluated', tagFacts.slice(0, 4));
  const rpBad = await api(`/api/units/${unitID}/replay?tag=v9.9.9`);
  check('11 不存在的 tag 回放被 400 拒绝并列出可选', rpBad.code === 400 && /v9\.9\.9/.test(rpBad.body.error), rpBad.body);
  const rpNone = await api('/api/units/nothing-here/replay');
  check('11 不存在的单元回放 404', rpNone.code === 404, rpNone.body);
  // 种子基线（dun v2.0.0）老账本没落闸：如实说没有，不拿今天补。
  const rpSeed = await api('/api/units/dun/replay?tag=v2.0.0');
  check('11 老基线回放 200 且如实说明「当时没记录闸门」',
    rpSeed.code === 200 && !rpSeed.body.gates && /没有记录/.test(rpSeed.body.gatesNote || ''),
    rpSeed.body && { gates: rpSeed.body.gates, note: rpSeed.body.gatesNote });

  // 界面：验证页交付物卡下面出现回放证据区。
  await page.evaluate((id) => {
    const rows = Array.from(document.querySelectorAll('.sidebar .trow'));
    const p = rows.find((x) => x.textContent.includes('收费与工单数字化'));
    if (p) p.click();
  }, null);
  await page.waitForTimeout(700);
  // 按 data-unit 精确点：同一账本上跑过多轮时同名单元不止一行，按名字会点进别人的账（#61）。
  await page.evaluate((id) => {
    const el = document.querySelector('.sidebar [data-unit="' + id + '"]');
    if (el) el.click();
  }, unitID);
  await page.waitForTimeout(600);
  await page.evaluate(() => { const s = Array.from(document.querySelectorAll('.sidebar .trow.sub2')).find((x) => x.textContent.trim().startsWith('验证')); if (s) s.click(); });
  // 等回放证据区真出现（切单元会重拉投影），别把渲染慢读成「没有回放」。
  await page.waitForSelector('.replay-box', { timeout: 5000 }).catch(() => {});
  const rpUI = await page.evaluate(() => {
    const box = document.querySelector('.replay-box');
    return box ? { text: box.textContent.trim().slice(0, 200), chips: box.querySelectorAll('.replay-gates .tag').length } : null;
  });
  check('11 验证页显示回放证据区（tag 与五闸）', !!rpUI && rpUI.text.includes(tag.body.tag) && rpUI.chips === 5, rpUI);
  if (rpUI) {
    await page.evaluate(() => { const b = Array.from(document.querySelectorAll('.replay-box button')).find((x) => x.textContent.includes('看依据')); if (b) b.click(); });
    await page.waitForTimeout(400);
  }
  await shot('回放');

  // ---- 12. 健康度 ----
  const realErrors = pageErrors.filter((e) => !/Failed to load resource/.test(e));
  check('页面无 JS 异常', realErrors.length === 0, realErrors.slice(0, 3));
  const unexpected = httpErrors.filter((e) => !e.endsWith('/favicon.ico') && !/events\//.test(e)
    && !/\/api\/units/.test(e) && !/orch\/release/.test(e) && !/orch\/rollback/.test(e));
  check('无意外 HTTP 错误（脚本自造的 400 除外）', unexpected.length === 0, unexpected.slice(0, 5));

  fs.writeFileSync(path.join(SHOTS, 'summary.json'), JSON.stringify({
    run: RUN, orch: { ready, blocked }, batch, unit: unitID, tag: tag.body && tag.body.tag,
  }, null, 2));
  await browser.close();
  const failed = results.filter((r) => !r.ok);
  console.log('SUMMARY ' + (results.length - failed.length) + '/' + results.length + ' passed');
  console.log('SHOTS ' + SHOTS);
  process.exit(failed.length ? 1 : 0);
})().catch((e) => { console.error('FATAL', e); process.exit(2); });
