// AD 系统图与原型对齐验收（Gitee #IL48ZS P8 复核）。
//
// 判据是真实渲染出来的 DOM，不是图源字符串：纯函数的单测只能证明图源里有这条边，
// 不能证明 mermaid 把它画出来了、节点 id 没被改写、点了真的会下钻。这里逐条核对：
//   1. 东西向接口进系统图（调用方 → 提供方）；
//   2. 事件流向进系统图（发布方 → 消费方，带 topic）；
//   3. 三个同字数中文端各成一个节点（原先把名字替换成下划线，三个端塌成一个）；
//   4. 四个概念节点填色互不相同（原先四色全填 #12161d）；
//   5. 点系统图里的 PBC 节点真的切到 PBC 下钻并选中该 PBC。
//
// 用法：BASE=http://127.0.0.1:18161 RUN_TAG=xxx SHOTS=... node acceptance_ad_diagram.cjs
const assert = require('node:assert/strict');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_PATH || 'playwright');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || Date.now().toString(36)).slice(-10);
const shots = process.env.SHOTS;
const chrome = process.env.CHROMIUM_PATH || undefined;

// 正文刻意不写结构化表格：结构只从契约区块来，避免「Markdown 预填」与契约重复登记同一接口。
const adMD = ['# 报修受理 · 技术设计', '', '本版正文不写结构化表格，结构由契约区块给出。', ''].join('\n');

const structure = {
  pbcs: [
    { id: 'PBC-001', name: '报修受理', responsibility: '受理报修单' },
    { id: 'PBC-002', name: '派单调度', responsibility: '派单' },
    { id: 'PBC-003', name: '归档通知', responsibility: '归档' },
  ],
  components: [
    { id: 'CMP-001', name: '报修服务', ownerPbcId: 'PBC-001' },
    { id: 'CMP-002', name: '调度服务', ownerPbcId: 'PBC-002' },
    { id: 'CMP-003', name: '通知服务', ownerPbcId: 'PBC-003' },
  ],
  apis: [
    { id: 'API-01', name: '提交报修', method: 'POST', path: '/api/repair/submit', direction: 'north_south', providerPbcId: 'PBC-001', consumers: ['承包商'] },
    { id: 'API-02', name: '验收查询', method: 'GET', path: '/api/repair/status', direction: 'north_south', providerPbcId: 'PBC-001', consumers: ['质检员'] },
    { id: 'API-03', name: '监理签认', method: 'POST', path: '/api/repair/sign', direction: 'north_south', providerPbcId: 'PBC-001', consumers: ['监理方'] },
    { id: 'API-04', name: '取待派工单', method: 'GET', path: '/api/dispatch/pending', direction: 'east_west', providerPbcId: 'PBC-002', consumers: ['PBC-001'] },
    { id: 'API-05', name: '归档回执', method: 'POST', path: '/api/archive/receipt', direction: 'east_west', providerPbcId: 'PBC-003', consumers: ['PBC-002'] },
  ],
  // 事件按契约允许的形状拆开写：pub 条目写生产者、sub 条目写消费者（见
  // internal/domain/ad_structure.go:89-90）。只按条目读的旧实现会一条事件边都画不出来。
  events: [
    { id: 'EVT-001', topic: 'repair.submitted', direction: 'pub', producerPbcId: 'PBC-001' },
    { id: 'EVT-002', topic: 'repair.submitted', direction: 'sub', consumers: ['PBC-002'] },
    { id: 'EVT-003', topic: 'repair.dispatched', direction: 'pub', producerPbcId: 'PBC-002' },
    { id: 'EVT-004', topic: 'repair.dispatched', direction: 'sub', consumers: ['PBC-003'] },
  ],
  concepts: [
    { id: 'CON-001', name: '报修单', color: 'role' },
    { id: 'CON-002', name: '现场', color: 'party_place_thing' },
    { id: 'CON-003', name: '报修说明', color: 'description' },
    { id: 'CON-004', name: '受理时刻', color: 'moment_interval' },
  ],
};

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  if (shots) mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: chrome, headless: true });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1500, height: 1000 } });
    page.setDefaultTimeout(15000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'dark'));
    const errors = [];
    page.on('pageerror', (e) => errors.push(e.message));
    const shot = async (name) => {
      if (!shots) return;
      await page.screenshot({ path: join(shots, name + '.png'), fullPage: true, animations: 'disabled' });
    };

    // 1. 签名会话 + 三个单元。写结构要 PA 权限，未签名一律 403。
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.rolebar').getByRole('button', { name: 'PA', exact: true }).click();
    const created = await page.request.post('/api/projects', { data: { name: 'AD 系统图-' + run } });
    assert.equal(created.status(), 201, await created.text());
    const { id: proj } = await created.json();
    const units = ['r' + run, 'd' + run, 'a' + run];
    const names = ['报修受理', '派单调度', '归档通知'];
    for (let i = 0; i < units.length; i++) {
      const r = await page.request.post('/api/units', { data: { id: units[i], name: names[i], kind: 'pbc', proj } });
      assert.equal(r.status(), 201, await r.text());
    }
    const unit = units[0];
    const saved = await page.request.post(`/api/artifacts?pbc=${unit}`, { data: { artifact: 'ad', text: adMD, note: '系统图验收正文' } });
    assert.equal(saved.status(), 201, await saved.text());
    const cur = await (await page.request.get(`/api/artifacts/ad-structure?pbc=${unit}`)).json();
    const wrote = await page.request.put(`/api/artifacts/ad-structure?pbc=${unit}`, {
      data: { action: 'update', expected: cur.version, note: '系统图验收结构', structure },
    });
    assert.equal(wrote.status(), 201, await wrote.text());
    console.log('PASS 项目、三个单元与 AD 契约通过真实接口建好');

    // 2. 进方案页的 AD：PBC AD 默认是 PBC 架构边界系统图；旧的治理/文档并列入口已移除。
    await page.goto(`/?view=plan&unit=${unit}&project=${proj}&artifact=ad`, { waitUntil: 'domcontentloaded' });
    const pbcAd = page.locator('[data-testid="ad-pbc-ad"]');
    await pbcAd.waitFor();
    assert.equal(await page.locator('[data-testid="ad-unit-tabs"]').count(), 0, 'PBC 下钻不再有治理/文档并列入口');
    assert.equal(await page.locator('[data-testid="ad-design"]').count(), 0, '不再渲染旧治理面板');
    const topo = pbcAd.locator('[data-testid="ad-pbc-topology"]');
    await topo.waitFor();
    const boundary = pbcAd.locator('[data-testid="ad-arch-boundary"]');
    await boundary.waitFor();
    assert.ok((await boundary.textContent()).includes('报修服务'), '本 PBC 服务节点应在边界内');
    // 3. 端节点：三个中文角色各自是边界外的独立节点（不再塌成一个）。
    const callers = await pbcAd.locator('[data-testid="ad-arch-caller"]').evaluateAll((els) => els.map((el) => el.getAttribute('data-caller')));
    assert.equal(callers.length, 3, '三个端各是独立外部节点：' + JSON.stringify(callers));
    for (const who of ['承包商', '质检员', '监理方']) {
      assert.ok(callers.includes(who), '北向调用端缺 ' + who + '：' + JSON.stringify(callers));
    }
    const northLabels = await pbcAd.locator('[data-testid="ad-arch-north-api"]').evaluateAll((els) => els.map((el) => ({
      text: (el.querySelector('.edge-text')?.textContent || '').trim(),
      from: el.getAttribute('data-from'),
      count: Number(el.getAttribute('data-count') || 0),
      label: el.getAttribute('data-label'),
    })));
    assert.equal(northLabels.length, 3, '3 个南北向角色各归并为 1 条 API 汇总连线');
    for (const who of ['承包商', '质检员', '监理方']) {
      const e = northLabels.find((x) => x.from === who);
      assert.ok(e && e.text === 'API · 1' && e.count === 1, '北向汇总连线应按角色显示 API · 1：' + JSON.stringify(northLabels));
    }
    console.log('PASS 三个中文端各成边界外节点，北向按角色汇总为 3 条 API · N 实线');

    // 4. 点汇总连线徽标在下方展开该节点全部接口明细并聚焦接口区，再点具体接口进详情并可返回。
    await pbcAd.locator('[data-testid="ad-arch-north-api"][data-from="承包商"]').first().click();
    const nodePanel = pbcAd.locator('[data-testid="pbc-arch-node-panel"]');
    await nodePanel.waitFor();
    assert.equal(await nodePanel.getAttribute('data-focus-section'), 'api', '点 API 线应聚焦下方接口区块');
    await nodePanel.locator('[data-testid="pbc-arch-node-api-item"]').filter({ hasText: '提交报修' }).first().click();
    const apiDetail = pbcAd.locator('[data-testid="ad-api-detail"]');
    await apiDetail.waitFor();
    const apiDetailText = await apiDetail.textContent();
    assert.ok(apiDetailText.includes('/api/repair/submit') && apiDetailText.includes('提交报修'), '接口详情应是提交报修 /api/repair/submit：' + apiDetailText.slice(0, 120));
    assert.ok(await pbcAd.locator('[data-testid="ad-arch-back"]').count(), '接口详情带返回 PBC 架构入口');
    await pbcAd.locator('[data-testid="ad-arch-back"]').click();
    await topo.waitFor();
    console.log('PASS 汇总连线联动下方接口明细进入正确接口详情并可返回 PBC 架构');

    // 5. 切到 PBC-002：东西向依赖 PBC 在边界外，方向按真实调用方→提供方；API 与事件按汇总实线/虚线区分。
    await pbcAd.locator('[data-testid="ad-pbc-select"]').filter({ hasText: '派单调度' }).first().click();
    await page.waitForFunction(() => {
      const h = document.querySelector('.ad-pbc-head h3');
      return h && h.textContent.includes('派单调度');
    });
    await topo.waitFor();
    assert.ok((await pbcAd.locator('[data-testid="ad-arch-boundary"]').textContent()).includes('调度服务'), '切到 PBC-002 后边界内应是调度服务');
    const externals = await pbcAd.locator('[data-testid="ad-arch-external"]').evaluateAll((els) => els.map((el) => el.getAttribute('data-external')));
    assert.ok(externals.includes('报修受理') && externals.includes('归档通知'), '东西向依赖 PBC 应在边界外：' + JSON.stringify(externals));
    const eastLabels = await pbcAd.locator('[data-testid="ad-arch-east-api"], [data-testid="ad-arch-outbound-api"]').evaluateAll((els) => els.map((el) => ({
      testid: el.getAttribute('data-testid'),
      text: (el.querySelector('.edge-text')?.textContent || '').trim(),
      from: el.getAttribute('data-from'),
      to: el.getAttribute('data-to'),
      label: el.getAttribute('data-label'),
    })));
    const repairIn = eastLabels.find((x) => x.from === '报修受理' && x.to === '派单调度');
    assert.ok(repairIn && repairIn.label.startsWith('API · '), '报修受理 -> 派单调度应生成东西向 API 汇总线：' + JSON.stringify(eastLabels));
    const archiveOut = eastLabels.find((x) => x.from === '派单调度' && x.to === '归档通知');
    assert.ok(archiveOut && archiveOut.label.startsWith('API · '), '派单调度 -> 归档通知应生成出站 API 汇总线：' + JSON.stringify(eastLabels));
    // 点东西向汇总连线展开节点明细，再点具体接口进详情并可返回。
    await pbcAd.locator('[data-testid="ad-arch-east-api"][data-from="报修受理"]').first().click();
    await nodePanel.waitFor();
    await nodePanel.locator('[data-testid="pbc-arch-node-api-item"]').filter({ hasText: '取待派工单' }).first().click();
    await apiDetail.waitFor();
    assert.ok((await apiDetail.textContent()).includes('/api/dispatch/pending'), '东西向接口详情应对应 POST/GET 路径');
    await pbcAd.locator('[data-testid="ad-arch-back"]').click();
    await topo.waitFor();
    // 事件流向：订阅/发布真实 topic 保留，点入事件详情可返回。
    const subRows = await pbcAd.locator('[data-testid="ad-arch-east-sub"]').evaluateAll((els) => els.map((el) => ({
      topic: el.getAttribute('data-topic'), producer: el.getAttribute('data-producer'), text: el.textContent,
    })));
    assert.ok(subRows.some((x) => x.topic === 'repair.submitted' && x.producer === '报修受理'), 'PBC-002 订阅 repair.submitted 应解析来自报修受理：' + JSON.stringify(subRows));
    const outRows = await pbcAd.locator('[data-testid="ad-arch-event-outbound"]').evaluateAll((els) => els.map((el) => ({
      topic: el.getAttribute('data-topic'), consumer: el.getAttribute('data-consumer'), text: el.textContent,
    })));
    assert.ok(outRows.some((x) => x.topic === 'repair.dispatched' && x.consumer === '归档通知'), 'PBC-002 发布 repair.dispatched 流向归档通知：' + JSON.stringify(outRows));
    await pbcAd.locator('[data-testid="ad-arch-east-sub"]').filter({ hasText: 'repair.submitted' }).first().click();
    const evDetail = pbcAd.locator('[data-testid="ad-event-detail"]');
    await evDetail.waitFor();
    assert.ok((await evDetail.textContent()).includes('repair.submitted'), '事件详情显示真实 topic');
    await pbcAd.locator('[data-testid="ad-arch-back"]').click();
    await topo.waitFor();
    await shot('01-pbc-boundary-diagram');
    console.log('PASS 东西向 PBC/系统在边界外、方向真实、事件 topic 保留、详情可返回');

    // 6. 四色概念：整体 AD 概念模型里四个概念颜色语义互不相同。
    await page.goto(`/?view=ad&project=${proj}`, { waitUntil: 'domcontentloaded' });
    await page.locator('[data-testid="ad-overview"]').waitFor();
    await page.locator('[data-testid="ad-overview-tab-concept"]').click();
    const concept = page.locator('[data-testid="ad-concept-graph"]');
    await concept.waitFor();
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="ad-overview-concept-item"]').length === 4);
    const fills = await concept.locator('[data-testid="ad-overview-concept-item"]').evaluateAll((els) => els.map((el) => {
      const cs = getComputedStyle(el);
      return { text: el.querySelector('b')?.textContent || el.textContent, color: el.getAttribute('data-color'), border: cs.borderLeftColor, bg: cs.backgroundColor };
    }));
    assert.equal(fills.length, 4, '四个概念要画四个节点：' + JSON.stringify(fills));
    assert.equal(new Set(fills.map((f) => f.border)).size, 4, '四个概念的色彩语义必须互不相同：' + JSON.stringify(fills));
    assert.equal(new Set(fills.map((f) => f.bg)).size, 4, '四个概念底色互不相同：' + JSON.stringify(fills));
    await shot('02-concept-colors');
    console.log('PASS 四色概念互不相同：' + fills.map((f) => f.text + '=' + f.border).join(' / '));

    assert.deepEqual(errors, [], '页面不应有脚本错误：' + errors.join(' | '));
    console.log('ALL PASS PBC 架构边界系统图与原型对齐（边界/端节点/东西向/事件/详情返回/四色）');
  } finally {
    await browser.close();
  }
}

main().catch((e) => {
  console.error('FAIL', e && e.message);
  process.exit(1);
});
