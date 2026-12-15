// 浏览器级验收（Gitee #IL2RJ3）：Agent 工厂卡片显示当前任务、可直接对话。
//
// 判据：
//   1. Agent 工厂页的平台员工卡片与交付 Agent 卡片都渲染「当前任务」三格；
//      读不到证据的格子如实写「判不了」，不拿别的字段顶。
//   2. 卡片上的「对话」入口可点，落到 /conversation?view=chat&agentId=<id>；
//   3. 页头写清「正在和谁说话」，发一句话能收到这一位的回复，回复落在同一条会话里。
//   4. SuperAgent 会话不受影响：页头仍是「与 SuperAgent 的对话」，输入框仍叫「发给 SuperAgent」。
//
// 模型是本机合成夹具（model-fixture.mjs），BFF 是真实进程 + 隔离 sidecar 与账本前缀。
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const BASE = process.env.BASE || 'http://127.0.0.1:8080';
const SHOTS = process.env.SHOTS || path.join(__dirname, '../../docs/selftest-IL2RJ3/shots');
const CHROMIUM = process.env.CHROMIUM_PATH ||
  '/Users/nukzhang/Library/Caches/ms-playwright/chromium-1217/chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing';
// 与其余验收脚本一致：优先用仓库内装的 playwright；本机没有时退到 npx 缓存里的那一份。
const { chromium } = require(process.env.PLAYWRIGHT_PATH || 'playwright');
fs.mkdirSync(SHOTS, { recursive: true });

const results = [];
function check(name, ok, detail) {
  results.push({ name, ok: !!ok, detail });
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail === undefined ? '' : ' :: ' + JSON.stringify(detail)));
}

(async () => {
  const browser = await chromium.launch({ executablePath: CHROMIUM });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
    page.setDefaultTimeout(30000);
    const errors = [];
    page.on('pageerror', (e) => errors.push(e.message));
    const signed = await page.request.post(BASE + '/api/role', { data: { role: 'PA' } });
    check('签发 PA 会话', signed.status() === 200, signed.status());

    // ── 1. Agent 工厂：卡片上的当前任务与对话入口 ──
    await page.goto(BASE + '/');
    await page.getByRole('button', { name: /Agent 工厂/ }).click();
    await page.locator('[data-testid="platform-workers-card"]').waitFor();

    const workersCard = page.locator('[data-testid="platform-workers-card"]');
    // 先在一位没跑过任务的员工卡上看「读不到证据」的口径：三格都写判不了。
    const opsCard = workersCard.locator('.wf-worker-card', { hasText: 'X-运维工程师' });
    const opsTask = opsCard.locator('[data-testid="worker-current-task-x-ops"]');
    await opsTask.waitFor();
    const opsTaskText = (await opsTask.innerText()).replace(/\s+/g, ' ').trim();
    check('平台员工卡片显示当前任务三格', /判不了/.test(opsTaskText), opsTaskText);
    check('读不到证据时三格都是判不了', (opsTaskText.match(/判不了/g) || []).length === 3, opsTaskText);
    const qaCard = workersCard.locator('.wf-worker-card', { hasText: 'X-测试工程师' });
    const qaConverse = qaCard.locator('[data-testid="worker-converse-btn-x-qa"]');
    check('平台员工卡片有对话入口', await qaConverse.count() === 1 && (await qaConverse.innerText()).includes('对话'));

    // 派一件带单元的任务，卡片要报出「在哪个单元·工作项·阶段」：单元有据显示名字，
    // 工作项这一格这一轮没有可比对的证据，仍如实写判不了。
    const dispatched = await page.request.post(BASE + '/api/agents/x-qa/work', {
      data: { task: '核对收费服务的验收标准是否覆盖退款', unit: 'fee' },
      headers: { Origin: BASE },
    });
    check('派发一件带单元的平台任务', dispatched.status() === 200, dispatched.status());
    const activity = await (await page.request.get(BASE + '/api/workers/activity')).json();
    const qaItem = (activity.items || []).find((i) => i.agentId === 'x-qa');
    check('接口报出当前任务落在收费缴费', qaItem?.currentTask?.unitName === '收费缴费', qaItem?.currentTask);
    await page.reload();
    await page.getByRole('button', { name: /Agent 工厂/ }).click();
    const qaTask = page.locator('[data-testid="worker-current-task-x-qa"]');
    await qaTask.waitFor();
    const qaTaskText = (await qaTask.innerText()).replace(/\s+/g, ' ').trim();
    check('跑过任务的卡片显示单元名', /收费缴费/.test(qaTaskText), qaTaskText);
    // 阶段沿用工卡既有说法（manual → 手动派发），不把内部 key 直接摆给用户看。
    check('阶段按既有口径显示', /手动派发/.test(qaTaskText), qaTaskText);
    check('工作项没有证据时仍写判不了', /判不了/.test(qaTaskText), qaTaskText);

    const productCard = page.locator('[data-testid="agent-current-task-dun-agent"]');
    await productCard.waitFor();
    const productText = (await productCard.innerText()).replace(/\s+/g, ' ').trim();
    // 交付 Agent 能核对所属单元与阶段；工作项没有可比对证据，那一格写「判不了」。
    check('交付 Agent 卡片显示单元与阶段', /催缴话术 Agent/.test(productText) && /(构建|验证)/.test(productText), productText);
    check('交付 Agent 的工作项如实判不了', /工作项\s*判不了/.test(productText), productText);
    const productConverse = page.locator('[data-testid="agent-converse-btn-dun-agent"]');
    check('交付 Agent 卡片有对话入口', await productConverse.count() === 1);

    const dunHref = await productConverse.getAttribute('href');
    check('对话入口带上 agentId', /agentId=dun-agent/.test(dunHref || ''), dunHref);
    await page.screenshot({ path: path.join(SHOTS, '01-factory-cards.png'), fullPage: true });

    // ── 2. 点卡片上的「对话」：落到对话工作台，页头写清当事人 ──
    await productConverse.click();
    await page.waitForURL(/\/conversation\?/);
    await page.locator('#conversation-title').waitFor();
    // 打开即新建一条与该 Agent 的会话（URL 不带 session 时才新建）。
    const created = page.waitForResponse((r) => /\/api\/sessions$/.test(new URL(r.url()).pathname) &&
      r.request().method() === 'POST');
    const createResp = await created;
    check('打开对话时新建会话', createResp.status() === 201, createResp.status());
    const createdBody = await createResp.json();
    check('会话归属落成卡片上那一位', createdBody.agentId === 'dun-agent', createdBody.agentId);

    const title = (await page.locator('#conversation-title').innerText()).trim();
    check('页头写清正在和谁说话', title === '与 催缴话术 Agent 的对话', title);
    const agentTag = page.locator('[data-testid="conversation-agent"]');
    check('页头当事人标签', (await agentTag.innerText()).trim() === '催缴话术 Agent');
    await page.screenshot({ path: path.join(SHOTS, '02-conversation-agent.png'), fullPage: true });

    // ── 3. 发一句话，收到这一位的回复 ──
    const input = page.getByRole('textbox', { name: '发给 催缴话术 Agent' });
    await input.waitFor();
    await input.fill('你现在在哪个单元、哪个工作项、哪个阶段？');
    const posted = page.waitForResponse((r) => /\/api\/sessions\/[^/]+\/turns$/.test(new URL(r.url()).pathname) &&
      r.request().method() === 'POST');
    await page.getByRole('button', { name: '发送', exact: true }).click();
    const turnResp = await posted;
    check('单轮提交 200', turnResp.status() === 200, turnResp.status());

    const reply = page.locator('.message-agent .message-text').last();
    await reply.waitFor();
    const replyText = (await reply.innerText()).trim();
    check('收到这一位的回复', replyText.length > 0 && /催缴话术 Agent/.test(replyText), replyText);
    const speaker = (await page.locator('.message-agent .message-author').last().innerText()).replace(/\s+/g, ' ').trim();
    check('气泡署名是这一位而不是 SuperAgent', /^催缴话术 Agent/.test(speaker) && !/SuperAgent/.test(speaker), speaker);
    await page.screenshot({ path: path.join(SHOTS, '03-conversation-reply.png'), fullPage: true });

    // 回复的落账口径：会话事实里的 agentId 仍是那一位，模型是夹具报的那一版。
    const readBack = await page.request.get(BASE + '/api/sessions/' + createdBody.id);
    const readBackBody = await readBack.json();
    check('服务端回读会话仍归属这一位', readBackBody.agentId === 'dun-agent', readBackBody.agentId);
    // 转录走专用读取接口（GET /api/sessions/{id} 只回摘要）。
    const turnsBody = await (await page.request.get(BASE + '/api/sessions/' + createdBody.id + '/turns')).json();
    const turns = turnsBody.turns || [];
    check('转录记下当轮模型', turns.length === 1 && turns[0].transcript?.model === 'fixture-model',
      turns.map((t) => t.transcript?.model));

    // ── 4. 平台员工的对话入口同样可用 ──
    await page.goto(BASE + '/');
    await page.getByRole('button', { name: /Agent 工厂/ }).click();
    const workersCard2 = page.locator('[data-testid="platform-workers-card"]');
    const qaConverse2 = workersCard2.locator('[data-testid="worker-converse-btn-x-qa"]');
    const createdQA = page.waitForResponse((r) => /\/api\/sessions$/.test(new URL(r.url()).pathname) &&
      r.request().method() === 'POST');
    await qaConverse2.click();
    await page.waitForURL(/agentId=x-qa/);
    check('平台员工对话入口带 agentId', new URL(page.url()).searchParams.get('agentId') === 'x-qa', page.url());
    const qaBody = await (await createdQA).json();
    check('平台员工会话归属落成 x-qa', qaBody.agentId === 'x-qa', qaBody.agentId);
    const qaTitle = (await page.locator('#conversation-title').innerText()).trim();
    check('平台员工对话页头写清当事人', qaTitle === '与 X-测试工程师 的对话', qaTitle);
    await page.screenshot({ path: path.join(SHOTS, '04-worker-converse.png'), fullPage: true });

    // ── 5. SuperAgent 路径不回归 ──
    await page.goto(BASE + '/conversation?view=chat');
    await page.locator('#conversation-title').waitFor();
    const superTitle = (await page.locator('#conversation-title').innerText()).trim();
    check('SuperAgent 对话页头不变', superTitle === '与 SuperAgent 的对话', superTitle);
    await page.getByRole('button', { name: /新建会话/ }).click();
    const superInput = page.getByRole('textbox', { name: '发给 SuperAgent' });
    await superInput.waitFor();
    await superInput.fill('你是哪一位？');
    const postedSuper = page.waitForResponse((r) => /\/api\/sessions\/[^/]+\/turns$/.test(new URL(r.url()).pathname) &&
      r.request().method() === 'POST');
    await page.getByRole('button', { name: '发送', exact: true }).click();
    check('SuperAgent 单轮仍 200', (await postedSuper).status() === 200);
    await page.screenshot({ path: path.join(SHOTS, '05-superagent.png'), fullPage: true });

    check('页面没有未捕获异常', errors.length === 0, errors);
  } finally {
    await browser.close();
  }
  const failed = results.filter((r) => !r.ok);
  console.log(`\n${results.length - failed.length}/${results.length} PASS`);
  if (failed.length) process.exitCode = 1;
})().catch((e) => {
  console.log('FAIL 脚本异常 :: ' + (e && e.stack || e));
  process.exitCode = 1;
});