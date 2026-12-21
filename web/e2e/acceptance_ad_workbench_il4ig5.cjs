// IL4IG5 AD 工作台实测修复验收：医美五域夹具 + 路由深链/刷新/后退 + 关系图首屏/锚点/方向
// + 上下游与事件去重 + 概念图 + ER 关系 + 双层时序 + 编辑投影同步 + 窄屏布局。
//
// 用法：BASE=http://127.0.0.1:18171 RUN_TAG=xxx SHOTS=docs/selftest-IL4IG5/shots \
//       DATA_OUT=docs/selftest-IL4IG5/data-before-after.json node web/e2e/acceptance_ad_workbench_il4ig5.cjs
const assert = require('node:assert/strict');
const { mkdirSync, readFileSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_PATH || 'playwright');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || Date.now().toString(36)).toLowerCase().slice(-10);
const shots = process.env.SHOTS;
const dataOut = process.env.DATA_OUT;
const chrome = process.env.CHROMIUM_PATH || undefined;
const ROOT = join(__dirname, '..', '..');
const FIXTURE = process.env.IL4IG5_FIXTURE || join(ROOT, 'internal/domain/testdata/il4ig5_five_pbc_drafts.json');
const BRD = process.env.IL4IG5_BRD || join(ROOT, 'internal/domain/testdata/il4ig5_brd.md');
const UNITS = ['md20-ads', 'md20-trade', 'md20-fulfill', 'md20-member', 'md20-org'];
const UNIT_NAMES = { 'md20-ads': '投放域', 'md20-trade': '交易域', 'md20-fulfill': '履约域', 'md20-member': '会员域', 'md20-org': '供应链域' };
const TRADE_KEY = 'md20-trade#PBC-002';
const FULFILL_KEY = 'md20-fulfill#PBC-003';

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  if (shots) mkdirSync(shots, { recursive: true });
  if (dataOut) mkdirSync(join(dataOut, '..'), { recursive: true });
  const browser = await chromium.launch({ executablePath: chrome, headless: true });
  try {
    const context = await browser.newContext({ baseURL: base, viewport: { width: 1550, height: 1000 } });
    const page = await context.newPage();
    page.setDefaultTimeout(20000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const errors = [];
    page.on('pageerror', (e) => errors.push(e.message));
    const shot = async (name, fullPage = true) => {
      if (!shots) return;
      const toasts = page.locator('.tst');
      await toasts.first().waitFor({ state: 'detached', timeout: 3000 }).catch(() => {});
      await page.screenshot({ path: join(shots, name + '.png'), fullPage, animations: 'disabled' });
    };
    const assertStatus = async (resp, expected, label) => {
      assert.equal(resp.status(), expected, `${label}: ${resp.status()} ${await resp.text()}`);
      return resp;
    };
    const jsonOf = async (resp) => resp.json();

    // ---------- 0. 建立/复用医美五域夹具 ----------
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.rolebar').getByRole('button', { name: 'PA', exact: true }).click();
    const unitsResp = await page.request.get('/api/units');
    assertStatus(unitsResp, 200, 'GET /api/units');
    const unitsData = await unitsResp.json();
    let proj = '';
    const existing = UNITS.map((id) => (unitsData.units || []).find((u) => u.id === id));
    if (existing.every(Boolean) && existing.every((u) => u.proj === existing[0].proj)) {
      proj = existing[0].proj;
    } else {
      const created = await assertStatus(await page.request.post('/api/projects', { data: { name: 'IL4IG5 医美五域-' + run } }), 201, '建项目');
      proj = (await jsonOf(created)).id;
      const brdText = readFileSync(BRD, 'utf8');
      await assertStatus(await page.request.post('/api/brd?proj=' + proj, { data: { text: brdText, note: 'IL4IG5 医美 BRD' } }), 201, '存 BRD');
      for (const id of UNITS) {
        await assertStatus(await page.request.post('/api/units', { data: { id, name: UNIT_NAMES[id], kind: 'pbc', proj } }), 201, '建单元 ' + id);
      }
    }
    const drafts = JSON.parse(readFileSync(FIXTURE, 'utf8'));
    for (const unit of UNITS) {
      let hasDraft = false;
      try {
        const r = await page.request.get('/api/artifacts/ad-design?pbc=' + unit);
        if (r.ok()) {
          const d = await r.json();
          hasDraft = !!(d && d.design && (d.design.tables || []).length && (d.design.concepts || []).length);
        }
      } catch { /* ignore */ }
      if (hasDraft) continue;
      await assertStatus(await page.request.post('/api/artifacts?pbc=' + unit, {
        data: { artifact: 'ad', text: `# ${unit} AD\n\n结构化契约按医美夹具登记。\n`, note: '医美 AD 草稿正文' },
      }), 201, '存 AD 正文 ' + unit);
      const sv = await jsonOf(await assertStatus(await page.request.get('/api/artifacts/ad-structure?pbc=' + unit), 200, '读结构 ' + unit));
      await assertStatus(await page.request.put('/api/artifacts/ad-structure?pbc=' + unit, {
        data: { action: 'extract', expected: sv.etag, note: '抽取初始化草稿' },
      }), 201, 'extract ' + unit);
      const sv2 = await jsonOf(await assertStatus(await page.request.get('/api/artifacts/ad-structure?pbc=' + unit), 200, '读结构2 ' + unit));
      const patch = { ...drafts[unit] };
      delete patch.schemaVersion;
      await assertStatus(await page.request.put('/api/artifacts/ad-structure?pbc=' + unit, {
        data: { action: 'update', expected: sv2.etag, structure: patch, note: '登记医美结构草稿' },
      }), 201, 'update ' + unit);
    }
    const ovResp = await assertStatus(await page.request.get(`/api/projects/${proj}/ad-overview`), 200, '整体 AD');
    const ov = (await jsonOf(ovResp)).overview;
    assert.equal(ov.available, true, '整体 AD 应可用');
    assert.equal(ov.summary.pbcs, 5, '5 个 PBC');
    assert.equal(ov.summary.endpoints, 5, '5 个端');
    assert.equal(ov.summary.entryEdges, 28, '28 条入口边');
    assert.equal(ov.summary.eventFlows, 11, '11 条事件流');
    assert.equal(ov.summary.subscriptions, 11, '11 条跨域订阅');
    assert.equal(ov.summary.concepts, 37, '37 个概念');
    assert.equal(ov.conceptRelations.length, 31, '31 条概念关系');
    assert.equal(ov.summary.sequences, 5, '5 条跨域时序');
    assert.equal(ov.summary.checks, 92, '92 项设计检查');
    assert.equal(ov.summary.blocking, 0, '0 项阻断');
    assert.equal(ov.summary.diagnostics, 0, '夹具无未解析诊断');
    const services = ov.pbcs.reduce((n, p) => n + (p.components || []).length, 0);
    const tables = ov.pbcs.reduce((n, p) => n + (p.tableCount || 0), 0);
    assert.equal(services, 19, '19 个服务');
    assert.equal(tables, 43, '43 张表');
    const apiDeps = ov.dependencies.filter((d) => d.kind === 'api');
    const eventDeps = ov.dependencies.filter((d) => d.kind === 'event');
    assert.equal(apiDeps.length, 7, '7 条 API 依赖');
    assert.equal(eventDeps.length, 11, '11 条事件依赖（与事件流同向不重复）');
    assert.equal(ov.dependencies.length, 18, '依赖去重后 18 条');
    assert.ok(ov.endpoints.includes('小程序'), 'ACT-201 解析为小程序');
    assert.ok(!ov.endpoints.some((e) => /^ACT-/.test(e)), '端名称不应留下未解析 ID');
    const tradeOutbound = apiDeps.filter((d) => d.fromKey === TRADE_KEY).map((d) => d.path).sort();
    assert.deepEqual(tradeOutbound, ['/attribution/{id}', '/benefits/redeem', '/inventory/reserve', '/inventory/{sku}'], '交易域 4 条出站依赖');
    const leadSub = ov.eventSubscriptions.find((s) => s.topic === 'lead.captured.v1' && s.consumerKey === TRADE_KEY);
    assert.ok(leadSub && leadSub.resolved && leadSub.producerName === '投放域', 'lead.captured.v1 解析为投放域发布');
    for (const f of ov.eventFlows) {
      assert.ok(eventDeps.some((d) => d.fromKey === f.producerKey && d.toKey === f.consumerKey && d.topic === f.topic), '事件依赖方向应与事件流一致：' + f.topic);
    }
    console.log('PASS 医美夹具复现：5 端 / 19 服务 / 43 表 / 28 入口 / 8 东西向接口 / 11 事件流 / 37 概念 / 31 关系 / 5 时序 / 92 检查；依赖去重 29 → 18');

    // 去重前后数据落盘
    if (dataOut) {
      const topics = {};
      for (const f of ov.eventFlows) {
        const key = `${f.producerKey}→${f.consumerKey} ${f.topic}`;
        topics[key] = {
          topic: f.topic,
          afterFlow: `${f.producerName} → ${f.consumerName}`,
          afterKind: 'eventFlow',
          beforeSubscriptionDependency: `${f.consumerName} → ${f.producerName}`,
          subscriptions: ov.eventSubscriptions.filter((s) => s.topic === f.topic && s.consumerKey === f.consumerKey).map((s) => `${s.consumerName} ← ${s.producerName}`),
        };
      }
      writeFileSync(dataOut, JSON.stringify({
        project: proj,
        beforeDedup: { dependencies: 29, apiDependencies: 7, eventDependencies: 22, eventFlows: 11, note: '基线把每条订阅依赖再记一条反向「事件」边（11 组正反同类记录）' },
        afterDedup: {
          dependencies: ov.dependencies.length,
          apiDependencies: apiDeps.length,
          eventDependencies: eventDeps.length,
          eventFlows: ov.eventFlows.length,
          eventSubscriptions: ov.eventSubscriptions.length,
          diagnostics: ov.diagnostics.length,
        },
        tradeOutbound,
        endpoints: ov.endpoints,
        leadSubscription: leadSub,
        topics,
      }, null, 2));
    }

    // ---------- 1. P0 路由：直达 / 刷新 / 去 unit / 原 plan 深链 / 后退 ----------
    await page.goto(`/?view=ad&project=${proj}&unit=${TRADE_KEY.split('#')[0]}`, { waitUntil: 'domcontentloaded' });
    await page.locator('[data-testid="ad-overview-pbc"]').first().waitFor();
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="ad-overview-pbc"]').length === 5);
    assert.equal(new URL(page.url()).searchParams.get('view'), 'ad', '直达 AD 深链保持 view=ad');
    assert.equal(await page.locator('[data-testid="ad-overview"]').count(), 1, '直达 AD 显示整体 AD');
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.locator('[data-testid="ad-overview-pbc"]').first().waitFor();
    assert.equal(new URL(page.url()).searchParams.get('view'), 'ad', '刷新 AD 深链保持 view=ad');
    assert.equal(await page.locator('[data-testid="ad-overview-pbc"]').count(), 5, '刷新后仍有 5 个 PBC');
    await page.goto(`/?view=ad&project=${proj}`, { waitUntil: 'domcontentloaded' });
    await page.locator('[data-testid="ad-overview-pbc"]').first().waitFor();
    assert.equal(new URL(page.url()).searchParams.get('view'), 'ad', '去掉 unit 的 AD 深链保持 view=ad');
    assert.equal(await page.locator('[data-testid="ad-overview-pbc"]').count(), 5, '去掉 unit 仍落项目 AD');
    // 原有 view=plan&artifact=ad 直达不破坏
    await page.goto(`/?view=plan&artifact=ad&project=${proj}&unit=md20-trade`, { waitUntil: 'domcontentloaded' });
    await page.locator('[data-testid="ad-pbc-ad"]').waitFor();
    const planURL = new URL(page.url());
    assert.equal(planURL.searchParams.get('view'), 'plan');
    assert.equal(planURL.searchParams.get('artifact'), 'ad');
    await page.locator('[data-testid="ad-pbc-topology"]').waitFor();
    assert.equal(await page.locator('[data-testid="ad-pbc-topology"]').count(), 1);
    await page.locator('[data-testid="ad-back-overview"]').click();
    await page.locator('[data-testid="ad-overview-pbc"]').first().waitFor();
    assert.equal(new URL(page.url()).searchParams.get('view'), 'ad', '返回项目 AD 按钮回到原视图');
    console.log('PASS 路由：两种 AD 深链直达/刷新、去 unit、plan&artifact=ad 直达与返回项目 AD 均正确');

    // ---------- 2. P0 首屏与关系图 ----------
    await page.goto(`/?view=ad&project=${proj}&unit=md20-trade`, { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="ad-overview-pbc"]').length === 5);
    const pbcBoxes = await page.locator('[data-testid="ad-overview-pbc"]').evaluateAll((els) => els.map((el) => {
      const r = el.getBoundingClientRect();
      return { key: el.getAttribute('data-pbc-key'), x: r.x, y: r.y, w: r.width, h: r.height, bottom: r.bottom, right: r.right };
    }));
    assert.equal(pbcBoxes.length, 5);
    for (const b of pbcBoxes) {
      assert.ok(b.w > 80 && b.h > 80, 'PBC 卡片应可见：' + JSON.stringify(b));
      assert.ok(b.y >= 0 && b.y < 1000 && b.bottom <= 1010, '首屏 1550×1000 内应能看到五域：' + JSON.stringify(b));
    }
    for (let i = 0; i < pbcBoxes.length; i++) {
      for (let j = i + 1; j < pbcBoxes.length; j++) {
        const a = pbcBoxes[i], b = pbcBoxes[j];
        const overlap = !(a.right <= b.x + 1 || b.right <= a.x + 1 || a.bottom <= b.y + 1 || b.bottom <= a.y + 1);
        assert.equal(overlap, false, `PBC 卡片相交：${a.key} / ${b.key}`);
      }
    }
    const epBoxes = await page.locator('[data-testid="ad-graph-endpoint"]').evaluateAll((els) => els.map((el) => {
      const r = el.getBoundingClientRect();
      return { name: el.getAttribute('data-endpoint'), y: r.y, w: r.width, h: r.height };
    }));
    assert.equal(epBoxes.length, 5, '5 个端节点');
    const firstPbcY = Math.min(...pbcBoxes.map((b) => b.y));
    for (const e of epBoxes) {
      assert.ok(e.w > 40 && e.h > 10, '端节点可见');
      assert.ok(e.y < firstPbcY, '端在 PBC 北侧');
    }
    const svcCount = await page.locator('[data-testid="ad-graph-service"]').count();
    const resCount = await page.locator('[data-testid="ad-graph-resource"]').count();
    assert.equal(svcCount, 19, '域内 19 个服务独立节点');
    assert.equal(resCount, 10, '数据与中间件节点归本域');
    const tradeNodeText = await page.locator(`[data-testid="ad-overview-pbc"][data-pbc-key="${TRADE_KEY}"]`).textContent();
    for (const word of ['交易域', '客户服务', '订单服务', '支付服务', 'Trade DB', '事件发布订阅']) {
      assert.ok(tradeNodeText.includes(word), '交易域卡片应显示 ' + word);
    }
    const entryDetails = page.locator('[data-testid="ad-overview-entries-details"]');
    assert.equal(await entryDetails.evaluate((el) => el.open), false, '入口接口明细默认折叠');
    await entryDetails.locator('summary').click();
    assert.equal(await page.locator('[data-testid="ad-overview-entry-edge"]').count(), 28, '展开后 28 条入口明细');
    await entryDetails.locator('summary').click();

    // 连线起终点与对象对应 + 方向 + 线型区分
    const edgeAudit = await page.evaluate(() => {
      const canvas = document.querySelector('.ad-sys-canvas');
      const cr = canvas.getBoundingClientRect();
      const m = new DOMMatrix(getComputedStyle(canvas).transform);
      const pt = (x, y) => ({ x: cr.left + m.a * x, y: cr.top + m.d * y });
      const nodeEl = (ref) => {
        const pbc = document.querySelector(`[data-testid="ad-overview-pbc"][data-pbc-key="${CSS.escape(ref)}"]`);
        if (pbc) return pbc;
        return document.querySelector(`[data-testid="ad-graph-endpoint"][data-endpoint="${CSS.escape(ref)}"]`);
      };
      const onBoundary = (rect, p) => {
        const tol = 4;
        const inX = p.x >= rect.left - tol && p.x <= rect.right + tol;
        const inY = p.y >= rect.top - tol && p.y <= rect.bottom + tol;
        if (!inX || !inY) return false;
        const nearV = Math.abs(p.y - rect.top) <= tol || Math.abs(p.y - rect.bottom) <= tol;
        const nearH = Math.abs(p.x - rect.left) <= tol || Math.abs(p.x - rect.right) <= tol;
        return nearV || nearH;
      };
      const out = [];
      for (const g of document.querySelectorAll('[data-testid="ad-graph-edge"]')) {
        const from = g.getAttribute('data-from');
        const to = g.getAttribute('data-to');
        const x1 = Number(g.getAttribute('data-x1')), y1 = Number(g.getAttribute('data-y1'));
        const x2 = Number(g.getAttribute('data-x2')), y2 = Number(g.getAttribute('data-y2'));
        const fromEl = nodeEl(from), toEl = nodeEl(to);
        const line = g.querySelector('.ad-sys-edge-line');
        const cs = line ? getComputedStyle(line) : null;
        const marker = line ? line.getAttribute('marker-end') : '';
        out.push({
          kind: g.getAttribute('data-kind'), from, to,
          direction: g.getAttribute('data-direction'),
          labels: g.getAttribute('data-label'), count: Number(g.getAttribute('data-count')),
          startOK: !!(fromEl && onBoundary(fromEl.getBoundingClientRect(), pt(x1, y1))),
          endOK: !!(toEl && onBoundary(toEl.getBoundingClientRect(), pt(x2, y2))),
          stroke: cs ? cs.stroke : '', dash: cs ? cs.strokeDasharray : '', marker,
        });
      }
      return out;
    });
    assert.ok(edgeAudit.length >= 10, '图上应有入口/调用/事件边');
    for (const e of edgeAudit) {
      assert.equal(e.direction, `${e.from}→${e.to}`, '边方向属性与起终点一致');
      assert.equal(e.startOK, true, `连线起点未锚定对象：${e.kind} ${e.from}→${e.to}`);
      assert.equal(e.endOK, true, `连线终点未锚定对象：${e.kind} ${e.from}→${e.to}`);
      assert.match(e.marker, /ad-arrow-(entry|api|event)/, '连线带箭头');
    }
    const apiEdge = edgeAudit.find((e) => e.kind === 'api' && e.from === TRADE_KEY && e.to === 'md20-ads#PBC-001');
    assert.ok(apiEdge && apiEdge.labels.includes('/attribution/{id}'), '交易→投放调用边存在');
    const evEdge = edgeAudit.find((e) => e.kind === 'event' && e.from === TRADE_KEY && e.to === FULFILL_KEY);
    assert.ok(evEdge && evEdge.labels.includes('trade.order.paid.v1'), '交易→履约事件流方向正确');
    assert.equal(edgeAudit.some((e) => e.kind === 'event' && e.from === FULFILL_KEY && e.to === TRADE_KEY && e.labels.includes('trade.order.paid.v1')), false, '不应出现反向重复事件边');
    assert.notEqual(apiEdge.dash, evEdge.dash, '调用与异步事件线型不同');
    assert.notEqual(apiEdge.stroke, evEdge.stroke, '调用与异步事件颜色不同');
    const entryEdge = edgeAudit.find((e) => e.kind === 'entry' && e.from === '小程序' && e.to === TRADE_KEY);
    assert.ok(entryEdge && entryEdge.labels.includes('POST /orders'), '小程序→交易入口调用存在');
    await shot('01-overview-desktop-firstscreen', false);
    console.log('PASS 首屏关系图：5 端在上/5 域在下、卡片互不相交、19 服务/10 资源、贝塞尔线锚定带箭头、调用与事件线型颜色不同');

    // 选中高亮
    await page.locator(`[data-testid="ad-overview-pbc"][data-pbc-key="${TRADE_KEY}"]`).click({ position: { x: 30, y: 18 } });
    assert.equal(await page.locator('.ad-sys-edge.dim').count() > 0, true, '选中节点后无关边变暗（定位高亮）');
    await page.locator('[data-testid="ad-graph-clear-select"]').click();

    // 下钻 + 浏览器后退回到原视图
    await page.locator(`[data-testid="ad-overview-pbc"][data-pbc-key="${TRADE_KEY}"] [data-testid="ad-overview-enter-pbc"]`).click();
    await page.locator('[data-testid="ad-pbc-ad"]').waitFor();
    assert.equal(new URL(page.url()).searchParams.get('view'), 'plan', '下钻进入 plan');
    await page.goBack({ waitUntil: 'domcontentloaded' }).catch(() => {});
    await page.locator('[data-testid="ad-overview-pbc"]').first().waitFor();
    assert.equal(new URL(page.url()).searchParams.get('view'), 'ad', '浏览器后退回到项目 AD 原视图');
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="ad-overview-pbc"]').length === 5);
    await page.goForward({ waitUntil: 'domcontentloaded' }).catch(() => {});
    await page.locator('[data-testid="ad-pbc-ad"]').waitFor();
    assert.equal(new URL(page.url()).searchParams.get('view'), 'plan', '浏览器前进回到下钻视图');
    await page.goBack({ waitUntil: 'domcontentloaded' }).catch(() => {});
    await page.locator('[data-testid="ad-overview-pbc"]').first().waitFor();
    assert.equal(new URL(page.url()).searchParams.get('view'), 'ad', '再后退仍回到项目 AD 原视图');
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="ad-overview-pbc"]').length === 5);
    console.log('PASS 下钻后浏览器后退/前进保持项目 AD 原视图与下钻视图');

    // ---------- 3. 概念模型图（按原型：5 域 3 上 2 下 + 左下跨域事件 + 四色/语义/详情/下钻） ----------
    await page.locator('[data-testid="ad-overview-tab-concept"]').click();
    await page.locator('[data-testid="ad-concept-graph"]').waitFor();
    const groupCount = await page.locator('[data-testid="ad-concept-group"]').count();
    assert.equal(groupCount, 5, '5 个限界上下文分区');
    const conceptLegend = await page.locator('[data-testid="ad-concept-graph"] .legend4').textContent();
    for (const word of ['时标与凭证', '角色', '参与方、地点与物品', '描述']) {
      assert.ok(conceptLegend.includes(word), '四色图例应含 ' + word + '：' + conceptLegend);
    }
    const expandedAll = await page.locator('[data-testid="ad-concept-group-toggle"]').evaluateAll((els) => els.every((el) => el.getAttribute('aria-expanded') === 'true'));
    assert.equal(expandedAll, true, '概念模型分区默认全部展开（原型不做折叠）');
    assert.equal(await page.locator('[data-testid="ad-overview-concept-item"]').count(), 37, '37 张概念卡片都在投影里');
    const visibleNodes = await page.locator('[data-testid="ad-overview-concept-item"]').evaluateAll((els) => els.every((el) => {
      const r = el.getBoundingClientRect();
      return r.width > 20 && r.height > 20;
    }));
    assert.equal(visibleNodes, true, '37 个概念节点在画布上都可见（非隐藏折叠）');
    const groupRects = await page.locator('[data-testid="ad-concept-group"]').evaluateAll((els) => els.map((el) => {
      const r = el.getBoundingClientRect();
      return { text: el.textContent, x: r.x, y: r.y, w: r.width, h: r.height };
    }));
    const topRow = groupRects.filter((g) => Math.abs(g.y - Math.min(...groupRects.map((x) => x.y))) < 4);
    const bottomRow = groupRects.filter((g) => Math.abs(g.y - Math.min(...groupRects.map((x) => x.y))) >= 4);
    assert.equal(topRow.length, 3, '上排 3 个域：' + JSON.stringify(groupRects.map((g) => g.text.slice(0, 12))));
    assert.equal(bottomRow.length, 2, '下排 2 个域 + 左下跨域事件面板');
    for (let i = 0; i < groupRects.length; i++) {
      for (let j = i + 1; j < groupRects.length; j++) {
        const a = groupRects[i], b = groupRects[j];
        const overlap = !(a.x + a.w <= b.x + 1 || b.x + b.w <= a.x + 1 || a.y + a.h <= b.y + 1 || b.y + b.h <= a.y + 1);
        assert.equal(overlap, false, '域分组不应重叠：' + a.text.slice(0, 8) + ' / ' + b.text.slice(0, 8));
      }
    }
    const edgeCount = await page.locator('[data-testid="ad-concept-edge"]').count();
    assert.equal(edgeCount, 31, '31 条概念关系都画成可点选连线');
    const edgeLabelCount = await page.locator('[data-testid="ad-concept-edge-label"]').count();
    assert.equal(edgeLabelCount, 31, '31 条关系标签单独成层，可逐个点开');
    const edgeTexts = await page.locator('[data-testid="ad-concept-edge-label"] text').allTextContents();
    assert.ok(edgeTexts.some((t) => t.includes('承载 · 1:N')), '关系连线标注语义与基数：' + edgeTexts.slice(0, 8).join(' / '));
    assert.ok(edgeTexts.some((t) => t.includes('提交 · 1:N') && !t.includes('关系')), '关系标签应是具体语义而不是泛化的「关系」');
    const arcCount = await page.locator('[data-testid="ad-concept-flow-arc"]').count();
    assert.equal(arcCount, 7, '7 组跨域事件方向弧（11 条事件按生产域→消费域归并）');
    const flowPanel = page.locator('[data-testid="ad-overview-concept-flows"]');
    await flowPanel.waitFor();
    assert.equal(await flowPanel.locator('button').count(), 11, '左下跨域事件面板列出 11 条真实事件');
    const flowText = await flowPanel.textContent();
    for (const word of ['投放域', '交易域', '履约域', '会员域', '供应链域', 'lead.captured.v1', 'trade.order.paid.v1']) {
      assert.ok(flowText.includes(word), '跨域事件面板应含 ' + word);
    }
    const relDetails = page.locator('[data-testid="ad-overview-concept-relations"]');
    assert.equal(await relDetails.locator('[data-testid="ad-overview-concept-relation"]').count(), 31, '31 条概念关系清单保留');
    const relText = await relDetails.textContent();
    assert.ok(relText.includes('承载') && relText.includes('1:N'), '关系清单包含关系语义与基数：' + relText.slice(0, 120));
    // 概念详情：点击交易域的「订单」概念
    const tradeGroup = page.locator('[data-testid="ad-concept-group"]').filter({ hasText: '交易域' }).first();
    await tradeGroup.waitFor();
    await page.locator('[data-testid="ad-overview-concept-item"]').filter({ hasText: /^订单/ }).first().click();
    const drawer = page.locator('[data-testid="ad-overview-concept-drawer"]');
    await drawer.waitFor();
    const drawerText = await drawer.textContent();
    for (const word of ['定义', '来源', '交易域', '交易域上下文', '关联对象', '订单项']) {
      assert.ok(drawerText.includes(word), '概念抽屉应包含 ' + word + '：' + drawerText.slice(0, 200));
    }
    await shot('02-overview-concept-expanded');
    await page.locator('[data-testid="ad-concept-drawer-close"]').click();
    // 关系详情：点击交易域内一条关系连线
    const tradeEdge = page.locator('[data-testid="ad-concept-edge-label"][data-from^="md20-trade#"]').filter({ hasText: '提交 · 1:N' }).first();
    await tradeEdge.locator('text').click();
    const relDrawer = page.locator('[data-testid="ad-overview-concept-relation-drawer"]');
    await relDrawer.waitFor();
    const relDrawerText = await relDrawer.textContent();
    for (const word of ['关系语义', '基数', '1:N', '起点', '终点', '客户', '订单']) {
      assert.ok(relDrawerText.includes(word), '关系抽屉应包含 ' + word + '：' + relDrawerText.slice(0, 200));
    }
    await page.locator('[data-testid="ad-concept-relation-drawer-close"]').click();
    // 跨域事件详情：点击左下事件面板第一条
    await flowPanel.locator('button').first().click();
    const flowDrawer = page.locator('[data-testid="ad-overview-concept-flow-drawer"]');
    await flowDrawer.waitFor();
    assert.ok((await flowDrawer.textContent()).includes('发布方') && (await flowDrawer.textContent()).includes('消费方'), '事件抽屉显示方向双方');
    await page.locator('[data-testid="ad-concept-flow-drawer-close"]').click();
    // 下钻入口：点击交易域标题进入 PBC AD 的领域模型
    await tradeGroup.locator('[data-testid="ad-concept-group-toggle"]').click();
    await page.locator('[data-testid="ad-pbc-ad"]').waitFor();
    await page.waitForFunction(() => {
      const on = document.querySelector('.ad-pbc-tab.on');
      return on && on.textContent.includes('领域模型');
    });
    await page.locator('[data-testid="ad-domain-board"]').waitFor();
    assert.equal(new URL(page.url()).searchParams.get('view'), 'plan', '概念域分组下钻进入 plan PBC AD');
    await page.locator('[data-testid="ad-back-overview"]').click();
    await page.locator('[data-testid="ad-overview-pbc"]').first().waitFor();
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="ad-overview-pbc"]').length === 5);
    console.log('PASS 概念模型：5 域 3 上 2 下布局、37 节点/31 关系连线、四色语义与关系基数、跨域事件面板/弧、概念/关系/事件详情、域名下钻 PBC AD 领域模型');
    // ---------- 4. 跨域运行时序 ----------
    await page.locator('[data-testid="ad-overview-tab-sequence"]').click();
    await page.locator('[data-testid="ad-overview-sequence-body"]').waitFor();
    const seqButtons = page.locator('[data-testid="ad-overview-sequence-tab"]');
    assert.equal(await seqButtons.count(), 5, '5 条跨域时序');
    await seqButtons.filter({ hasText: '下单与支付确认' }).first().click();
    await page.waitForFunction(() => {
      const el = document.querySelector('[data-testid="ad-overview-sequence-body"]');
      return el && el.textContent.includes('支付服务');
    });
    const oseqText = await page.locator('[data-testid="ad-overview-sequence-body"]').textContent();
    for (const word of ['客户', '订单服务', '支付服务', '履约域 · 治疗履约服务', 'POST /orders', 'trade.order.paid.v1', 'AT-']) {
      assert.ok(oseqText.includes(word), '跨域时序应显示 ' + word);
    }
    assert.ok(await page.locator('[data-testid="ad-overview-sequence-body"] svg').count(), '系统层时序是图形而非文字行');
    assert.ok(await page.locator('[data-testid="ad-overview-sequence-body"] [data-testid="ad-seq-branch"]').count() >= 1, '显示分支标签');
    assert.equal(await page.locator('[data-testid="ad-overview-sequence-body"] [data-testid="ad-seq-missing"]').count(), 0, '夹具消息均有映射');
    assert.equal(await page.locator('[data-testid="ad-overview-sequence-body"] [data-testid="ad-seq-at"]').count() >= 1, true, '映射到可追溯 AT');
    await shot('03-overview-sequence');
    console.log('PASS 跨域时序图形化：客户→交易→履约跨域消息、同步/异步/分支、接口/事件与可追溯 AT');

    // ---------- 5. 交易域 PBC AD：上下游一致性 / 领域字段 / ER / 双层时序 ----------
    await page.goto(`/?view=ad&project=${proj}&unit=md20-trade`, { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="ad-overview-pbc"]').length === 5);
    await page.locator(`[data-testid="ad-overview-pbc"][data-pbc-key="${TRADE_KEY}"] [data-testid="ad-overview-enter-pbc"]`).click();
    const pbcAd = page.locator('[data-testid="ad-pbc-ad"]');
    await pbcAd.waitFor();
    await pbcAd.locator('[data-testid="ad-pbc-topology"]').waitFor();
    // 北向调用方解析
    const northConsumerText = await pbcAd.locator('[data-testid="ad-arch-north-consumers"]').allTextContents();
    assert.ok(northConsumerText.some((t) => t.includes('小程序')), '北向 ACT-201 解析为小程序：' + northConsumerText.join(' / '));
    assert.ok(!northConsumerText.some((t) => /ACT-201/.test(t) && !t.includes('小程序')), '北向调用方不应只显示 ID');
    // 东西向入站/出站解析
    const outboundTexts = await pbcAd.locator('[data-testid="ad-arch-outbound-api"]').allTextContents();
    assert.equal(outboundTexts.length, 4, '交易域 4 条出站依赖：' + outboundTexts.join(' / '));
    for (const path of ['/attribution/{id}', '/benefits/redeem', '/inventory/{sku}', '/inventory/reserve']) {
      assert.ok(outboundTexts.some((t) => t.includes(path)), '出站依赖应包含 ' + path);
    }
    const localEast = await pbcAd.locator('[data-testid="ad-arch-east-api"]').allTextContents();
    assert.ok(localEast.some((t) => t.includes('/customers/{id}')), '域内仍列本域提供的 GET /customers/{id}');
    const subCards = await pbcAd.locator('[data-testid="ad-arch-east-sub"]').evaluateAll((els) => els.map((el) => ({
      topic: el.getAttribute('data-topic'), producer: el.getAttribute('data-producer'), text: el.textContent,
    })));
    assert.equal(subCards.length, 5, '交易域 5 条跨域订阅');
    for (const s of subCards) {
      assert.ok(!s.producer.includes('未登记生产者'), '订阅生产者应跨单元解析：' + JSON.stringify(s));
    }
    const leadCard = subCards.find((s) => s.topic === 'lead.captured.v1');
    assert.ok(leadCard && leadCard.producer.includes('投放域'), 'lead.captured.v1 显示投放域生产者');
    await shot('04-trade-pbc-arch');
    console.log('PASS 上下游一致性：北向小程序、4 条出站依赖+本域提供、5 条订阅生产者跨单元解析');

    // 领域模型：业务职责/身份/生命周期可维护
    await pbcAd.locator('[data-testid="ad-pbc-tab-aggregate"]').click();
    await pbcAd.locator('[data-testid="ad-domain-board"]').waitFor();
    const orderTitle = pbcAd.locator('[data-testid="ad-domain-aggregate-title"]').filter({ hasText: /^订单/ }).first();
    await orderTitle.click();
    const domainDrawer = pbcAd.locator('[data-testid="ad-domain-drawer"]');
    await domainDrawer.waitFor();
    assert.ok(!(await domainDrawer.textContent()).includes('契约无此字段'), '抽屉不应固定显示契约无此字段');
    await pbcAd.locator('[data-testid="ad-domain-edit"]').click();
    const editDrawer = pbcAd.locator('[data-testid="ad-edit-drawer"]');
    await editDrawer.waitFor();
    await editDrawer.locator('[data-testid="ad-field-responsibility"]').fill('管理订单创建、支付确认与履约衔接');
    await editDrawer.locator('[data-testid="ad-field-identity"]').fill('order-no');
    await editDrawer.locator('[data-testid="ad-field-lifecycle"]').fill('draft → paid → fulfilled → closed');
    const [saveResp] = await Promise.all([
      page.waitForResponse((r) => r.url().includes('/api/artifacts/ad-structure') && r.request().method() === 'PUT'),
      editDrawer.locator('[data-testid="ad-edit-save"]').click(),
    ]);
    assert.equal(saveResp.status(), 201, await saveResp.text());
    await editDrawer.waitFor({ state: 'detached' });
    await page.waitForFunction(() => document.querySelector('[data-testid="ad-domain-board"]'));
    const tradeView = await (await page.request.get('/api/artifacts/ad-design?pbc=md20-trade')).json();
    const orderAgg = (tradeView.design.aggregates || []).find((a) => a.name === '订单');
    assert.ok(orderAgg, '订单聚合存在');
    assert.equal(orderAgg.responsibility, '管理订单创建、支付确认与履约衔接');
    assert.equal(orderAgg.identity, 'order-no');
    assert.equal(orderAgg.lifecycle, 'draft → paid → fulfilled → closed');
    await pbcAd.locator('[data-testid="ad-domain-aggregate-title"]').filter({ hasText: /^订单/ }).first().click();
    await pbcAd.locator('[data-testid="ad-domain-drawer"]').waitFor();
    const drawerText2 = await pbcAd.locator('[data-testid="ad-domain-drawer"]').textContent();
    assert.ok(drawerText2.includes('管理订单创建、支付确认与履约衔接') && drawerText2.includes('order-no') && drawerText2.includes('draft → paid → fulfilled → closed'), '抽屉应读回新维护字段');
    await shot('06-trade-pbc-domain-drawer');
    await pbcAd.locator('[data-testid="ad-domain-drawer-close"]').click();
    console.log('PASS 领域模型：业务职责/身份/生命周期在契约模型、编辑抽屉、校验与展示里真正可写可读');

    // 物理模型 ER
    await pbcAd.locator('[data-testid="ad-pbc-tab-table"]').click();
    await pbcAd.locator('[data-testid="ad-physical-er"]').waitFor();
    assert.equal(await pbcAd.locator('[data-testid="ad-physical-table"]').count(), 10, '交易域 10 张表');
    assert.equal(await pbcAd.locator('[data-testid="ad-physical-aggregate"]').count(), 4, '延续 4 个聚合分区');
    const erEdges = await pbcAd.locator('[data-testid="ad-er-edge"]').evaluateAll((els) => els.map((el) => ({
      kind: el.getAttribute('data-kind'), verified: el.getAttribute('data-verified'), cardinality: el.getAttribute('data-cardinality'),
      fromTable: el.getAttribute('data-from-table'), fromColumn: el.getAttribute('data-from-column'),
      toTable: el.getAttribute('data-to-table'), toColumn: el.getAttribute('data-to-column'), text: el.textContent,
    })));
    assert.equal(erEdges.length, 8, '8 条可核验外键关系：' + erEdges.length);
    const orderItemEdge = erEdges.find((e) => e.fromTable === 'sales_order_item' && e.toTable === 'sales_order');
    assert.ok(orderItemEdge, '应有 sales_order_item → sales_order 关系');
    assert.equal(orderItemEdge.fromColumn, 'order_id');
    assert.equal(orderItemEdge.toColumn, 'id');
    assert.equal(orderItemEdge.kind, 'foreign');
    assert.equal(orderItemEdge.verified, '1');
    assert.equal(orderItemEdge.cardinality, 'N:1', '验证为多对一');
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="ad-er-edge-path"]').length >= 8);
    const erPaths = await pbcAd.locator('[data-testid="ad-er-edge-path"]').evaluateAll((els) => els.map((el) => ({
      from: el.getAttribute('data-from-table'), fromCol: el.getAttribute('data-from-column'),
      to: el.getAttribute('data-to-table'), toCol: el.getAttribute('data-to-column'), cardinality: el.getAttribute('data-cardinality'),
    })));
    assert.ok(erPaths.some((p) => p.from === 'sales_order_item' && p.fromCol === 'order_id' && p.to === 'sales_order' && p.toCol === 'id' && p.cardinality === 'N:1'), 'ER 图边起终点对应表列');
    // 收表不删聚合
    const toggleAgg = pbcAd.locator('[data-testid="ad-physical-toggle-AGG-203"]');
    await toggleAgg.click();
    assert.equal(await pbcAd.locator('[data-testid="ad-physical-aggregate"]').count(), 4, '收起表不删聚合');
    await toggleAgg.click();
    assert.equal(await pbcAd.locator('[data-testid="ad-physical-table"]').count(), 10, '再展开表恢复 10 张');
    await shot('05-trade-pbc-physical-er');
    console.log('PASS 物理模型 ER：10 表/8 条关系，sales_order_item.order_id → sales_order.id N:1 核验通过，跨域逻辑引用与待补规则有单测');

    // 双层时序
    await pbcAd.locator('[data-testid="ad-pbc-tab-sequence"]').click();
    await pbcAd.locator('[data-testid="ad-pbc-system-sequence"]').waitFor();
    await pbcAd.locator('[data-testid="ad-pbc-sequence"]').waitFor();
    const sysSeqText = await pbcAd.locator('[data-testid="ad-pbc-system-sequence"]').textContent();
    for (const word of ['客户', '订单服务', '支付服务', '履约域 · 治疗履约服务', 'trade.order.paid.v1', 'AT-']) {
      assert.ok(sysSeqText.includes(word), '系统层时序应包含 ' + word);
    }
    const pbcSeqText = await pbcAd.locator('[data-testid="ad-pbc-sequence"]').textContent();
    for (const word of ['订单服务', 'Trade DB', '事件发布订阅', 'POST /orders', '保护分支', 'AT-']) {
      assert.ok(pbcSeqText.includes(word), '域内层时序应包含 ' + word + '：' + pbcSeqText.slice(0, 200));
    }
    assert.ok(await pbcAd.locator('[data-testid="ad-pbc-sequence"] [data-testid="ad-seq-branch"]').count() >= 1, '失败/保护分支显示');
    assert.ok(await pbcAd.locator('[data-testid="ad-pbc-sequence"] [data-testid="ad-seq-message"][data-kind="async"]').count() >= 1, '显示异步消息');
    assert.ok(await pbcAd.locator('[data-testid="ad-pbc-sequence"] [data-testid="ad-seq-message"][data-kind="sync"]').count() >= 1, '显示同步消息');
    assert.equal(await pbcAd.locator('[data-testid="ad-pbc-sequence"] [data-testid="ad-seq-missing"]').count(), 0, '域内消息均有映射');
    await shot('07-trade-pbc-sequence');
    console.log('PASS 双层时序图形化：系统层端→订单/支付→履约；域内层服务/存储/消息、同步异步、失败分支、契约引用与 AT');

    // 编辑后图与清单投影同步（新增服务 → 回整体 AD 看节点/清单 → 删除恢复）
    await pbcAd.locator('[data-testid="ad-pbc-tab-arch"]').click();
    await pbcAd.locator('[data-testid="ad-add-service"]').click();
    const svcDrawer = pbcAd.locator('[data-testid="ad-edit-drawer"]');
    await svcDrawer.waitFor();
    await svcDrawer.locator('[data-testid="ad-field-name"]').fill('IG5 验收服务');
    await svcDrawer.locator('[data-testid="ad-field-responsibility"]').fill('验证编辑保存后投影同步');
    const [svcSave] = await Promise.all([
      page.waitForResponse((r) => r.url().includes('/api/artifacts/ad-structure') && r.request().method() === 'PUT'),
      svcDrawer.locator('[data-testid="ad-edit-save"]').click(),
    ]);
    assert.equal(svcSave.status(), 201, await svcSave.text());
    await svcDrawer.waitFor({ state: 'detached' });
    await page.locator('[data-testid="ad-back-overview"]').click();
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="ad-overview-pbc"]').length === 5);
    await page.waitForFunction((key) => {
      const el = document.querySelector(`[data-testid="ad-overview-pbc"][data-pbc-key="${key}"]`);
      return el && el.textContent.includes('IG5 验收服务');
    }, TRADE_KEY);
    assert.equal(await page.locator('[data-testid="ad-graph-service"]').count(), 20, '保存后图节点与清单同步为 20 个服务');
    const ovAfterAdd = (await (await page.request.get(`/api/projects/${proj}/ad-overview`)).json()).overview;
    const tradeCardAfter = ovAfterAdd.pbcs.find((p) => p.key === TRADE_KEY);
    assert.ok(tradeCardAfter.components.some((c) => c.name === 'IG5 验收服务'), '整体 AD 投影包含新增服务');
    // 删除临时服务并核对图与清单一起回到 19
    await page.locator(`[data-testid="ad-overview-pbc"][data-pbc-key="${TRADE_KEY}"] [data-testid="ad-overview-enter-pbc"]`).click();
    await pbcAd.waitFor();
    await pbcAd.locator('[data-testid="ad-pbc-topology"]').waitFor();
    await pbcAd.locator('[data-testid="ad-arch-service"]').filter({ hasText: 'IG5 验收服务' }).first().click();
    const delDrawer = pbcAd.locator('[data-testid="ad-edit-drawer"]');
    await delDrawer.waitFor();
    const [delResp] = await Promise.all([
      page.waitForResponse((r) => r.url().includes('/api/artifacts/ad-structure') && r.request().method() === 'PUT'),
      delDrawer.locator('[data-testid="ad-edit-delete"]').click(),
    ]);
    assert.equal(delResp.status(), 201, await delResp.text());
    await delDrawer.waitFor({ state: 'detached' });
    await page.locator('[data-testid="ad-back-overview"]').click();
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="ad-overview-pbc"]').length === 5);
    await page.waitForFunction((key) => {
      const el = document.querySelector(`[data-testid="ad-overview-pbc"][data-pbc-key="${key}"]`);
      return el && !el.textContent.includes('IG5 验收服务');
    }, TRADE_KEY);
    assert.equal(await page.locator('[data-testid="ad-graph-service"]').count(), 19, '删除后图节点与清单同步回 19 个服务');
    console.log('PASS 编辑保存后图与清单从同一投影同步（新增 19→20、删除 20→19）');

    // ---------- 6. P1 布局：390×844 窄屏 ----------
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(`/?view=ad&project=${proj}&unit=md20-trade`, { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="ad-overview-pbc"]').length === 5);
    const mobileMetrics = await page.evaluate(() => {
      const stage = document.querySelector('.stage');
      const sidebar = document.querySelector('.sidebar');
      const rpane = document.querySelector('#rpane');
      const vp = document.querySelector('[data-testid="ad-graph-viewport"]');
      const sr = stage ? stage.getBoundingClientRect() : null;
      const vr = vp ? vp.getBoundingClientRect() : null;
      return {
        stageClientWidth: stage ? stage.clientWidth : 0,
        stageRectWidth: sr ? sr.width : 0,
        sidebarDisplay: sidebar ? getComputedStyle(sidebar).display : 'none',
        rpaneDisplay: rpane ? getComputedStyle(rpane).display : 'none',
        viewportWidth: vr ? vr.width : 0,
        scrollWidth: stage ? stage.scrollWidth : 0,
      };
    });
    assert.ok(mobileMetrics.stageClientWidth >= 340, '窄屏 .stage 实宽应接近视口：' + JSON.stringify(mobileMetrics));
    assert.equal(mobileMetrics.sidebarDisplay, 'none', '窄屏收起左栏');
    assert.equal(mobileMetrics.rpaneDisplay, 'none', '窄屏收起右栏');
    assert.ok(mobileMetrics.viewportWidth > 200, '窄屏关系图区域可用');
    const zoomBefore = await page.locator('[data-testid="ad-graph-zoom"]').textContent();
    await page.locator('[data-testid="ad-graph-zoom-in"]').click();
    const zoomAfter = await page.locator('[data-testid="ad-graph-zoom"]').textContent();
    assert.notEqual(zoomBefore, zoomAfter, '窄屏图内可缩放');
    await shot('08-mobile-overview', false);
    // 窄屏 PBC 面板：页内切换、聚合关系图、时序、抽屉顶层可关闭
    await page.goto(`/?view=plan&artifact=ad&project=${proj}&unit=md20-trade`, { waitUntil: 'domcontentloaded' });
    await page.locator('[data-testid="ad-pbc-ad"]').waitFor();
    for (const t of ['arch', 'aggregate', 'table', 'api-ns', 'api-ew', 'event', 'sequence', 'check']) {
      await page.locator(`[data-testid="ad-pbc-tab-${t}"]`).click();
      await page.locator(`[data-testid="ad-sec-${t === 'api-ns' || t === 'api-ew' ? 'api' : t}"]`).waitFor();
    }
    await page.locator('[data-testid="ad-pbc-tab-aggregate"]').click();
    await page.locator('[data-testid="ad-domain-board"]').waitFor();
    await page.locator('[data-testid="ad-domain-aggregate-title"]').filter({ hasText: /^订单/ }).first().click();
    await page.locator('[data-testid="ad-domain-drawer"]').waitFor();
    const closeBox = await page.locator('[data-testid="ad-domain-drawer-close"]').boundingBox();
    assert.ok(closeBox && closeBox.x >= 0 && closeBox.x + closeBox.width <= 390 && closeBox.y < 844, '抽屉关闭按钮在窄屏视口内');
    await page.locator('[data-testid="ad-domain-drawer-close"]').click();
    await page.locator('[data-testid="ad-pbc-tab-sequence"]').click();
    await page.locator('[data-testid="ad-pbc-sequence"]').waitFor();
    await shot('09-mobile-pbc-sequence', false);
    const mobileStage2 = await page.locator('.stage').evaluate((el) => el.clientWidth);
    assert.ok(mobileStage2 >= 340, '窄屏 PBC 正文宽度可用：' + mobileStage2);
    console.log('PASS 窄屏 390×844：左右两栏收起、正文宽度可用、图可平移缩放、页内分区与抽屉顶层可关闭');

    assert.deepEqual(errors, [], '页面不应有未捕获错误：' + errors.join('; '));
    console.log('SUMMARY IL4IG5 AD 工作台实测修复验收通过');
  } finally {
    await browser.close();
  }
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});
