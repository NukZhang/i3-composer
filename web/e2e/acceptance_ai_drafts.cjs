// 单元级 PRD / AD / AT 的 AI 生成草稿浏览器验收（Gitee #IL2RJF）。
//
// 判据是账本（artifact.drafted 的 source / st / df）、版本线接口与页面本身，
// 不是 toast 文案。断言数：16。依赖顺序：无——自己建项目、单元与 BRD，
// 不依赖种子账本有几版。
//
// 需要模型网关可用：本脚本按环境变量 I3_E2E_MODEL 判断，未配置时直接失败并说明，
// 不把「没配模型」写成「通过」。
//
// 用法：BASE=http://127.0.0.1:8080 CHROMIUM_PATH=... SHOTS=... node acceptance_ai_drafts.cjs
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require('playwright');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const shots = process.env.SHOTS;
const RUN = process.env.RUN_TAG || String(Date.now()).slice(-6);

let passed = 0;
let total = 0;
function check(name, ok, detail) {
  total += 1;
  if (ok) passed += 1;
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail === undefined ? '' : ' :: ' + JSON.stringify(detail)));
}

const brdText = (tag) => [
  '# 车位预约需求 ' + tag,
  '',
  '## 2. 目标',
  '业主在线预约访客车位，减少门岗手工登记。',
  '',
  '## 3. 范围',
  '- 车位查询',
  '- 预约与取消',
  '',
  '## 4. 关键规则',
  '- 同一车位同一时段只能有一条有效预约。',
].join('\n');

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  if (shots) mkdirSync(shots, { recursive: true });
  const shot = async (page, name) => {
    if (shots) await page.screenshot({ path: join(shots, name + '.png') });
  };
  const page = await browser.newPage({ baseURL: base, viewport: { width: 1475, height: 950 } });
  page.setDefaultTimeout(15000);
  await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  try {
    const api = (path, init) => page.evaluate(async ([p, o]) => {
      const r = await fetch(p, o || {});
      return { code: r.status, body: await r.json().catch(() => null) };
    }, [path, init]);
    const postJSON = (path, body) => api(path, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body || {}),
    });

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    // 角色是服务端会话。页面加载时会自动把访客会话签成当前角色，这是异步的：
    // 先等角色按钮变成可点（未签时 disabled），否则后续写请求会拿到 403。
    await page.waitForFunction(() => {
      const el = document.querySelector('.rolebtn');
      return !!el && !el.disabled;
    }, null, { timeout: 15000 });
    const beRole = async (role) => {
      const btn = page.locator('.rolebtn', { hasText: new RegExp('^' + role + '$') });
      if (((await btn.getAttribute('class')) || '').split(/\s+/).includes('on')) return;
      await btn.click();
      await page.locator('.rolebtn.on', { hasText: new RegExp('^' + role + '$') }).waitFor();
    };
    await beRole('BA');

    // ---- 0. 前置：模型网关。未配置时如实失败，不跑成「通过」 ----
    const health = await api('/api/health');
    check('0 账本与 sidecar 接线正常', health.code === 200 && health.body?.ok === true, health.body?.pubsub);
    const { body: projOut } = await postJSON('/api/projects', { name: 'AI 草稿验收 ' + RUN });
    const proj = projOut?.id;
    const unit = 'ai-' + RUN;
    const { code: unitCode } = await postJSON('/api/units', {
      id: unit, name: 'AI 草稿验收单元', kind: 'pbc', proj,
    });
    check('1 建出项目与单元', !!proj && unitCode === 201, { proj, unitCode });

    const { body: saved } = await postJSON('/api/brd?proj=' + proj, { text: brdText('A') });
    const brd = saved?.v;
    const { code: confirmCode } = await postJSON(
      '/api/projects/' + proj + '/brd/versions/' + brd + '/confirm', null);
    check('2 BRD 已保存并确认', !!brd && confirmCode === 200, { brd, confirmCode });

    const facts = async () => (await api('/api/facts?pbc=' + unit)).body?.facts || [];
    const prdV = async () => (await api('/api/artifacts/versions?pbc=' + unit + '&artifact=prd')).body?.versions || [];

    // ---- 1. 页面：PRD 上点「AI 生成草稿」 ----
    await page.goto('/?view=plan&project=' + encodeURIComponent(proj) + '&unit=' + encodeURIComponent(unit), { waitUntil: 'domcontentloaded' });
    // 用侧栏点进来，保证与人工操作同一条路径。
    await page.locator('.sidebar .trow').filter({ hasText: 'AI 草稿验收 ' + RUN }).click();
    await page.locator('.sidebar .trow').filter({ hasText: 'AI 草稿验收单元' }).click();
    await page.locator('.sidebar .trow.sub2').filter({ hasText: '方案' }).click();
    await page.locator('.ptabs').getByText('PRD', { exact: true }).click();
    await page.getByRole('heading', { name: 'PRD · 文档', exact: true }).waitFor();
    const btn = page.getByTestId('ai-draft-start');
    await btn.waitFor();
    check('3 PRD 编辑区出现「AI 生成草稿」按钮', await btn.isVisible());
    // 能否生成由 /api/state 的 ai 带下来，投影是异步到的：等按钮状态落定再断言，
    // 不拿「刚挂载那一刻」当成结论（否则会把「还没读到」读成「没配模型」）。
    await page.waitForFunction(() => {
      const el = document.querySelector('[data-testid="ai-draft-start"]');
      return el && (el.disabled === false || /未配置 AI 模型网关/.test(el.getAttribute('title') || ''));
    }, null, { timeout: 15000 });
    check('4 模型已配置时按钮可点（未配置会在 title 里说明）',
      (await btn.isEnabled()) || /未配置 AI 模型网关/.test((await btn.getAttribute('title')) || ''),
      { disabled: await btn.isDisabled(), title: await btn.getAttribute('title') });
    if (!(await btn.isEnabled())) {
      throw new Error('按钮不可点：' + (await btn.getAttribute('title')));
    }

    const before = await prdV();
    await btn.click();
    // 生成是异步的：等版本线里真的多出版本，不拿「点了」当成「落账了」。
    let after = [];
    for (let i = 0; i < 40; i += 1) {
      after = await prdV();
      if (after.length > before.length) break;
      await page.waitForTimeout(500);
    }
    await shot(page, '01-after-generate');
    check('5 版本线多了一版', after.length === before.length + 1, { before: before.length, after: after.length });

    // 账本摘要只留标量（df 是对象数组，在 /api/facts 摘要里会被裁掉），
    // 形状以版本线接口为准，来源以账本原文为准——两处各自证明一件事。
    const draftedFacts = (await facts()).filter((f) => f.type === 'artifact.drafted').map((f) => f.payload)
      .filter((p) => p.t === 'prd');
    const fact = draftedFacts[draftedFacts.length - 1] || {};
    const ver = (await prdV()).find((x) => x.v === fact.v) || {};
    check('6 账本来源是「AI 生成」且状态是 draft', fact.source === 'AI 生成' && fact.st === 'draft', fact);
    check('7 版本带输入快照（df 指向已确认 BRD）',
      Array.isArray(ver.df) && ver.df.some((d) => d.t === 'brd' && d.v === brd),
      ver.df);
    check('8 来源说明写清基于哪一版', /AI 生成 · 基于 BRD /.test(ver.note || ''), ver.note);

    // ---- 2. 页面：版本线上标「AI 生成 · 未确认」 ----
    const tag = page.getByTestId('ai-draft-tag').first();
    await tag.waitFor();
    check('9 版本线标出「AI 生成 · 未确认」', /AI 生成 · 未确认/.test(await tag.innerText()), await tag.innerText());

    // ---- 3. 未确认不进准入：发起执行要被点名拒绝 ----
    // 这条工作项自己没写验收口径，单元里只有一版 AI 生成的 PRD（草稿）：
    // 准入必须点名「AI 生成草稿 PRD 尚未确认」，而不是一句「没写验收口径」。
    const { body: taskOut } = await postJSON('/api/tasks?pbc=' + unit, {
      title: '车位预约查询', type: 'feature',
      data: ['parking.spot.id'], acceptBy: 'BA', complyBy: 'SA',
    });
    const item = taskOut?.id;
    const runItem = await postJSON('/api/items/' + item + '/run?pbc=' + unit, null);
    const runMsg = runItem.body?.error || '';
    check('10 准入拒绝 AI 草稿并点名', runItem.code === 400 && /AI 生成草稿/.test(runMsg) && /尚未确认/.test(runMsg),
      { code: runItem.code, error: runMsg.slice(0, 160) });
    const runFacts = (await facts()).filter((f) => f.type === 'item.run.started');
    check('11 被拒的发起没有落 item.run.started', runFacts.length === 0, runFacts.length);

    // ---- 4. BRD 出新的确认版：旧 AI 草稿读时标过期 ----
    const { body: saved2 } = await postJSON('/api/brd?proj=' + proj, { text: brdText('B') });
    const brd2 = saved2?.v;
    await postJSON('/api/projects/' + proj + '/brd/versions/' + brd2 + '/confirm', null);
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.locator('.sidebar .trow').filter({ hasText: 'AI 草稿验收 ' + RUN }).click();
    await page.locator('.sidebar .trow').filter({ hasText: 'AI 草稿验收单元' }).click();
    await page.locator('.sidebar .trow.sub2').filter({ hasText: '方案' }).click();
    await page.locator('.ptabs').getByText('PRD', { exact: true }).click();
    const stale = page.getByTestId('ai-draft-stale');
    await stale.waitFor();
    const staleText = await stale.innerText();
    await shot(page, '02-after-brd-reconfirm');
    check('12 BRD 换确认版后页面标「过期 · 请重新生成」', /已过期 · 请重新生成/.test(staleText), staleText);
    check('13 过期说明写清「基于哪一版、当前是哪一版」',
      staleText.includes(brd) && staleText.includes(brd2), { brd, brd2, staleText });
    const stillOne = (await prdV()).length;
    check('14 过期是读时判断：账本版本数不变', stillOne === after.length, { after: after.length, now: stillOne });

    check('页面没有脚本错误', pageErrors.length === 0, pageErrors.slice(0, 3));
  } catch (e) {
    check('脚本执行完成', false, String(e && e.message));
  } finally {
    await browser.close();
  }
  console.log(`\n${passed}/${total} 通过`);
  if (passed !== total) process.exitCode = 1;
})();
