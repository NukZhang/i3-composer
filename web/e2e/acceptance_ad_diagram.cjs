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

    // 2. 进方案页的 AD：系统层图必须画出来。
    await page.goto(`/?view=plan&unit=${unit}&project=${proj}&artifact=ad`, { waitUntil: 'domcontentloaded' });
    // Gitee #IL4HNO：方案 · AD 默认是 PBC AD；原有设计视图移到页内「治理」子页，能力保留。
    await page.locator('[data-testid="ad-unit-tab-governance"]').click();
    const card = page.locator('[data-testid="ad-design"]');
    await card.waitFor();
    await card.locator('[data-testid="ad-tab-system"]').click();
    const diag = card.locator('[data-testid="ad-system-diagram"]');
    await diag.locator('svg').waitFor();

    // 计数字样来自同一份图源：3 个 PBC、3 个端、2 条东西向、2 条事件。
    const sysText = (await card.locator('[data-testid="ad-system-text"]').textContent()).trim();
    assert.match(sysText, /3 个 PBC/, sysText);
    assert.match(sysText, /3 个端/, sysText);
    assert.match(sysText, /2 条东西向/, sysText);
    assert.match(sysText, /2 条事件/, sysText);

    // 3. 端节点：三个中文角色各是一个节点（原先三个都塌成 end____）。
    const nodeInfo = await diag.evaluate((el) => [...el.querySelectorAll('svg g.node')].map((g) => ({
      id: g.getAttribute('id') || '',
      text: (g.textContent || '').trim(),
      pbc: g.getAttribute('data-ad-pbc') || '',
      cursor: g.style.cursor || '',
    })));
    const endNodes = nodeInfo.filter((n) => /-flowchart-end_\d+-\d+$/.test(n.id));
    assert.equal(endNodes.length, 3, '三个端要画成三个节点：' + JSON.stringify(endNodes));
    for (const who of ['承包商', '质检员', '监理方']) {
      assert.ok(endNodes.some((n) => n.text === who), '端节点缺 ' + who + '：' + JSON.stringify(endNodes));
    }
    console.log('PASS 三个中文端各成一个节点：' + endNodes.map((n) => n.text).join('、'));

    // 4. 东西向与事件：图源里有，渲染后的边也在（边数与图源一致）。
    const src = await card.locator('.ad-pre').first().textContent();
    assert.ok(src.includes('GET /api/dispatch/pending'), '东西向接口要进图源：\n' + src);
    assert.ok(src.includes('repair.submitted'), '事件 topic 要进图源：\n' + src);
    const edgePaths = await diag.evaluate((el) => el.querySelectorAll('svg .flowchart-link').length);
    assert.ok(edgePaths >= 2 + 2 + 3, '渲染后的边数不对：' + edgePaths);
    // 事件边真的画成了边：渲染后的边标签里有 topic（pub / sub 分写时也必须画出来）。
    const labels = await diag.evaluate((el) => [...el.querySelectorAll('svg .edgeLabel')]
      .map((l) => (l.textContent || '').trim()));
    for (const topic of ['repair.submitted', 'repair.dispatched']) {
      assert.ok(labels.some((t) => t.includes(topic)), '渲染后的边标签缺 ' + topic + '：' + JSON.stringify(labels));
    }
    await shot('01-system-diagram');
    console.log('PASS 东西向与事件进系统图，渲染出 ' + edgePaths + ' 条边，事件标签：' + labels.filter((t) => t.includes('repair.')).join('、'));

    // 5. 点 PBC 节点下钻：必须切到 PBC 下钻并选中该 PBC。
    const pbcNode = diag.locator('svg g.node[data-ad-pbc="PBC-002"]').first();
    await pbcNode.waitFor();
    assert.equal(await pbcNode.evaluate((g) => g.style.cursor), 'pointer', 'PBC 节点要有可点光标');
    await pbcNode.click();
    await page.waitForFunction(() => {
      const on = document.querySelector('[data-testid="ad-design"] .ad-tab.on');
      return on && on.textContent.trim() === 'PBC 下钻';
    });
    const pbcTitle = (await card.locator('[data-testid="ad-pbc-title"]').textContent()).trim();
    assert.ok(pbcTitle.startsWith('派单调度'), '点 PBC-002 应选中「派单调度」：' + pbcTitle);
    await shot('02-pbc-after-node-click');
    console.log('PASS 点 PBC 节点切到 PBC 下钻：' + pbcTitle.slice(0, 20));

    // 6. 四色概念：四个节点填色互不相同。
    await card.locator('[data-testid="ad-tab-concept"]').click();
    const concept = card.locator('[data-testid="ad-concept-diagram"]');
    await concept.locator('svg').waitFor();
    const fills = await concept.evaluate((el) => [...el.querySelectorAll('svg g.node')].map((g) => {
      const r = g.querySelector('rect');
      const m = r && /fill:([^;!]+)/.exec(r.getAttribute('style') || '');
      return { text: (g.textContent || '').trim(), fill: m ? m[1].trim() : '' };
    }));
    const distinct = new Set(fills.map((f) => f.fill).filter(Boolean));
    assert.equal(fills.length, 4, '四个概念要画四个节点：' + JSON.stringify(fills));
    assert.equal(distinct.size, 4, '四色填色必须互不相同：' + JSON.stringify(fills));
    await shot('03-concept-colors');
    console.log('PASS 四色概念填色互不相同：' + fills.map((f) => f.text + '=' + f.fill).join(' / '));

    assert.deepEqual(errors, [], '页面不应有脚本错误：' + errors.join(' | '));
    console.log('ALL PASS 系统图与原型对齐（东西向、事件、端节点、四色、点节点下钻）');
  } finally {
    await browser.close();
  }
}

main().catch((e) => {
  console.error('FAIL', e && e.message);
  process.exit(1);
});
