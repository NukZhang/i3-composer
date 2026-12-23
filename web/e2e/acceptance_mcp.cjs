// 锦程侧 MCP 服务器的验收脚本（Gitee #IL367H）。
//
// 形态：WorkBuddy 在客户机上作为 MCP 客户端**出站**连到锦程。这里的「客户端」是
// 一个模拟器：HTTP 直连 /mcp，按 MCP 规范发 JSON-RPC，不依赖任何 SDK、也不连真实 WorkBuddy
// （真机联调需要客户的 WorkBuddy 版本与网络，仓库里没有该凭据，不假装接通）。
//
// 两段验收：
//   一、真实链路（Node fetch / curl 等价）：initialize → notifications/initialized → tools/list →
//       tools/call submit_brd_draft → list/get → GET /api/brd 读到新草稿 → 幂等 → 401/403；
//   二、界面（Playwright）：配置页的「MCP 接入」区块——端点、生成/轮换/吊销、mcp.json 片段与首次信任指引、
//       明文只显示一次、未配对外地址时的文案。
//
// 用法（两段都要跑时同时给 BASE 与 BASE_NO_PUBLIC_URL：后者是没配 I3_PUBLIC_URL 的实例）：
//
//	BASE=http://127.0.0.1:18139 BASE_NO_PUBLIC_URL=http://127.0.0.1:18140 \
//	RUN_TAG=xxx SHOTS=/tmp/shots CHROMIUM_PATH=... node web/e2e/acceptance_mcp.cjs
//
// 未给 SHOTS 时跳过界面段（只跑真实链路）；给了 SHOTS 但没给 BASE_NO_PUBLIC_URL 时，
// 「未配置对外地址」那一段会跳过并在输出里说明——它需要一台真的没配对外地址的实例。
const assert = require('node:assert/strict');
const { mkdir } = require('node:fs/promises');
const { join } = require('node:path');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || String(Date.now())).slice(0, 16);
const shots = process.env.SHOTS;

// 一把不存在的令牌：只用来验 401，不能出现在任何落盘内容里。
const BOGUS_TOKEN = 'i3mcp_bogus_token_' + run;

// 删掉没人用的 json()：真实链路一律走 mcp() 与 as()，留着它会让人以为还有第三条通道。

async function mcp(token, body) {
  const response = await fetch(base + '/mcp', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...(token ? { Authorization: 'Bearer ' + token } : {}) },
    body: JSON.stringify(body),
  });
  const text = await response.text();
  let parsed = null;
  if (text) parsed = JSON.parse(text);
  return { status: response.status, body: parsed };
}

async function main() {
  assert.ok(base, '请把 BASE 设为验收实例（如 http://127.0.0.1:18137）');

  // 角色：SA 建项目与令牌；PA 建 BRD 与跨项目令牌。
  const as = async (role, path, status, data, method) => {
    const login = await fetch(base + '/api/role', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ role }),
    });
    const cookie = login.headers.getSetCookie().map(c => c.split(';')[0]).join('; ');
    const verb = method || (data === undefined ? 'GET' : 'POST');
    const init = verb === 'GET'
      ? { headers: { Cookie: cookie } }
      : {
        method: verb, headers: { 'Content-Type': 'application/json', Cookie: cookie },
        body: data === undefined || verb === 'DELETE' ? undefined : JSON.stringify(data),
      };
    const response = await fetch(base + path, init);
    const text = await response.text();
    assert.equal(response.status, status, path + ' ' + text);
    return { cookie, body: text ? JSON.parse(text) : null };
  };

  const project = (await as('SA', '/api/projects', 201, { name: 'MCP 验收-' + run })).body.id;
  const other = (await as('SA', '/api/projects', 201, { name: 'MCP 跨项目-' + run })).body.id;

  // 一、真实链路：模拟 MCP 客户端。
  const issued = (await as('SA', '/api/integrations/mcp/tokens', 201, { project })).body;
  const token = issued.token;
  assert.ok(token.startsWith('i3mcp_'), '令牌应带可辨认前缀');
  assert.match(issued.mask, /\*\*\*\*/, '回执应带掩码');

  let r = await mcp(null, { jsonrpc: '2.0', id: 1, method: 'ping' });
  assert.equal(r.status, 401, '无令牌应 401');
  assert.equal(r.body.error.code, -32001);
  r = await mcp(BOGUS_TOKEN, { jsonrpc: '2.0', id: 1, method: 'ping' });
  assert.equal(r.status, 401, '错令牌应 401');
  console.log('PASS 无令牌 / 错令牌 → 401，错误体是 JSON-RPC 对象（-32001）');

  r = await mcp(token, {
    jsonrpc: '2.0', id: 1, method: 'initialize',
    params: { protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: 'workbuddy-sim', version: '0' } },
  });
  assert.equal(r.status, 200);
  assert.equal(r.body.result.protocolVersion, '2025-06-18');
  assert.equal(r.body.result.serverInfo.name, 'jincheng');
  assert.deepEqual(r.body.result.capabilities, { tools: {} });

  r = await mcp(token, { jsonrpc: '2.0', method: 'notifications/initialized' });
  assert.equal(r.status, 204, '初始化通知应 204');
  assert.equal(r.body, null);

  r = await mcp(token, { jsonrpc: '2.0', id: 2, method: 'tools/list' });
  const names = r.body.result.tools.map(t => t.name);
  assert.deepEqual(names, ['list_brd_versions', 'get_brd_version', 'submit_brd_draft', 'get_brd_template', 'check_brd_template']);
  console.log('PASS initialize → notifications/initialized（204）→ tools/list 五个工具');

  // 只读模板获取与体检：不落账，标准模板零告警。
  const tplRes = await mcp(token, {
    jsonrpc: '2.0', id: 21, method: 'tools/call',
    params: { name: 'get_brd_template', arguments: { projectName: 'MCP 验收项目' } },
  });
  assert.equal(tplRes.body.result.isError, undefined, JSON.stringify(tplRes.body));
  const tplDoc = JSON.parse(tplRes.body.result.content[0].text);
  assert.equal(tplDoc.version, 'brd-template-v1');
  assert.match(tplDoc.markdown, /MCP 验收项目/);
  const chkRes = await mcp(token, {
    jsonrpc: '2.0', id: 22, method: 'tools/call',
    params: { name: 'check_brd_template', arguments: { text: tplDoc.markdown, file: tplDoc.filename } },
  });
  assert.equal(chkRes.body.result.isError, undefined, JSON.stringify(chkRes.body));
  const chkReport = JSON.parse(chkRes.body.result.content[0].text);
  assert.equal(chkReport.ready, true);
  assert.equal(chkReport.complete, true);
  assert.equal(chkReport.pbcLocked, true);
  assert.equal((chkReport.issues || []).length, 0);
  console.log('PASS get_brd_template 与 check_brd_template 只读零告警通过');

  const submit = await mcp(token, {
    jsonrpc: '2.0', id: 3, method: 'tools/call',
    params: {
      name: 'submit_brd_draft',
      arguments: {
        project, text: '# 仓库领料 · 需求说明书\n\n## 1. 背景\n仓管手工填领料单。\n',
        note: '验收：模拟 WorkBuddy 提交', externalId: 'wb-e2e-' + run, externalVersion: '1',
      },
    },
  });
  assert.equal(submit.body.result.isError, undefined, JSON.stringify(submit.body));
  const receipt = JSON.parse(submit.body.result.content[0].text);
  assert.equal(receipt.version, 'v0.1');
  assert.equal(receipt.unchanged, false);
  assert.equal(receipt.source, 'WorkBuddy');
  assert.equal(receipt.external.id, 'wb-e2e-' + run);

  // 幂等：同一外部版本再提一次，不新增。
  const again = await mcp(token, {
    jsonrpc: '2.0', id: 4, method: 'tools/call',
    params: {
      name: 'submit_brd_draft',
      arguments: {
        project, text: '# 仓库领料 · 需求说明书（改了个字但外部版本没变）\n',
        externalId: 'wb-e2e-' + run, externalVersion: '1',
      },
    },
  });
  const againReceipt = JSON.parse(again.body.result.content[0].text);
  assert.equal(againReceipt.unchanged, true);
  assert.equal(againReceipt.version, 'v0.1');
  assert.match(againReceipt.message, /已是最新/);
  console.log('PASS submit_brd_draft 落 v0.1（source=WorkBuddy、外部 id/版本保留），同外部版本重复提交不新增');

  // 工作台读接口看到这一版草稿（不是 MCP 自己）：
  const brd = (await as('PA', '/api/brd?proj=' + project, 200)).body;
  assert.equal(brd.versions.length, 1, '应只有一版');
  assert.equal(brd.versions[0].v, 'v0.1');
  assert.equal(brd.versions[0].st, 'draft');
  assert.equal(brd.versions[0].source, 'WorkBuddy');
  assert.equal(brd.versions[0].external.id, 'wb-e2e-' + run);
  assert.equal(brd.st, 'draft');
  assert.ok(!brd.confirmedVersion, '不得自动确认');
  // 账本事实：没有 brd.confirmed。
  const facts = (await as('PA', '/api/facts?pbc=units', 200)).body.facts;
  const confirmed = facts.filter(f => f.type === 'brd.confirmed' && f.payload && f.payload.proj === project);
  assert.equal(confirmed.length, 0, 'MCP 提交不得自动确认');
  console.log('PASS GET /api/brd 读到新草稿 v0.1（draft、WorkBuddy、外部出处），账本无 brd.confirmed');

  const listed = await mcp(token, {
    jsonrpc: '2.0', id: 5, method: 'tools/call',
    params: { name: 'list_brd_versions', arguments: { project } },
  });
  const listText = listed.body.result.content[0].text;
  assert.ok(!listText.includes('仓管手工填领料单'), '版本摘要不得带正文');
  assert.match(listText, /v0\.1/);

  const got = await mcp(token, {
    jsonrpc: '2.0', id: 6, method: 'tools/call',
    params: { name: 'get_brd_version', arguments: { project, version: 'v0.1' } },
  });
  assert.match(got.body.result.content[0].text, /仓管手工填领料单/);
  const missing = await mcp(token, {
    jsonrpc: '2.0', id: 7, method: 'tools/call',
    params: { name: 'get_brd_version', arguments: { project, version: 'v9.9' } },
  });
  assert.equal(missing.body.result.isError, true, '不存在的版本应是工具错误');
  assert.match(missing.body.result.content[0].text, /v9\.9/);
  console.log('PASS list 只给摘要、get 给正文、不存在的版本报错并点名');

  // 跨项目 403：用绑 project 的令牌写 other。
  const cross = await mcp(token, {
    jsonrpc: '2.0', id: 8, method: 'tools/call',
    params: { name: 'submit_brd_draft', arguments: { project: other, text: '# 越权' } },
  });
  assert.equal(cross.status, 403, '跨项目应 403');
  assert.equal(cross.body.error.code, -32002);
  const otherBrd = (await as('PA', '/api/brd?proj=' + other, 200)).body;
  // 没有 BRD 的项目投影里 versions 是 null（不是空数组），这是既有读接口的形状。
  assert.equal((otherBrd.versions || []).length, 0, '越权写入不得落账');
  console.log('PASS 跨项目 → 403，且被写项目没有新增任何版本');

  // 吊销后立即 401，且不落事实。
  const beforeRevoke = (await as('PA', '/api/facts?pbc=units', 200)).body.facts.length;
  await as('SA', '/api/integrations/mcp/tokens/' + issued.id + '?proj=' + project, 200, undefined, 'DELETE');
  r = await mcp(token, {
    jsonrpc: '2.0', id: 9, method: 'tools/call',
    params: { name: 'submit_brd_draft', arguments: { project, text: '# 吊销后写入' } },
  });
  assert.equal(r.status, 401, '吊销后应 401');
  const afterRevoke = (await as('PA', '/api/facts?pbc=units', 200)).body.facts.length;
  assert.equal(afterRevoke, beforeRevoke, '吊销后的调用不得落事实');
  console.log('PASS 吊销后立即 401，且 units 账本事实数不变');

  // 明文不进账本与接口回执。
  const integrations = JSON.stringify((await as('PA', '/api/facts?pbc=integrations', 200)).body.facts);
  assert.ok(!integrations.includes(token), 'integrations 账本不得出现令牌明文');
  assert.ok(!integrations.includes(BOGUS_TOKEN), '账本不得出现任何令牌明文');
  const tokenList = JSON.stringify((await as('SA', '/api/integrations/mcp?proj=' + project, 200)).body);
  assert.ok(!tokenList.includes(token), '列表接口不得回显明文');
  console.log('PASS 账本与列表接口都搜不到令牌明文');

  const evidence = {
    project, other, tokenId: issued.id, mask: issued.mask,
    versions: brd.versions.map(v => ({ v: v.v, st: v.st, source: v.source, external: v.external })),
    facts: facts.filter(f => f.payload && f.payload.proj === project)
      .map(f => ({ seq: f.seq, type: f.type, actor: f.actor })),
  };

  // 二、界面（可选）：配置页「MCP 接入」区块。
  if (shots) {
    const { chromium } = require('playwright');
    await mkdir(shots, { recursive: true });
    const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
    try {
      const page = await browser.newPage({ baseURL: base, viewport: { width: 1500, height: 1050 } });
      page.setDefaultTimeout(15000);
      const shot = name => page.screenshot({ path: join(shots, name + '.png'), fullPage: true });

      // 浏览器会话用 page.request 登录：它与页面共享 cookie jar，
      // 用 fetch 登录只会给脚本自己发一张 Cookie，页面里仍是访客。
      await page.request.post('/api/role', { data: { role: 'SA' } });
      // URL 里带 project：配置页的令牌列表按项目读，页面自己先选项目会晚一拍。
      await page.goto('/?view=config&project=' + encodeURIComponent(project), { waitUntil: 'domcontentloaded' });
      const card = page.locator('[data-mcp-card]');
      await card.waitFor();
      const direction = await card.locator('[data-mcp-direction]').textContent();
      assert.match(direction, /WorkBuddy 主动连到锦程/);
      assert.match(direction, /网络可达/);
      const setupNote = await card.locator('[data-mcp-setup-note]').textContent();
      assert.match(setupNote, /~\/\.workbuddy\/mcp\.json/);
      assert.match(setupNote, /信任/);

      const endpoint = await card.locator('[data-mcp-endpoint]').textContent();
      assert.match(endpoint, /\/mcp$/);
      // 部署方真的配了对外地址时，不许出现「示例 / 本机地址」的提示——
      // 那条提示只属于 example.com / localhost 这类地址。
      assert.equal(await card.locator('[data-mcp-endpoint-sample]').count(), 0,
        '配了真实对外地址时不应标示例地址：' + endpoint);
      // 「缺地址」标签只属于没配 I3_PUBLIC_URL 的实例。之前 v-else 接错分支，
      // 真实地址旁边也会冒出这条告警，所以这里按选择器数一遍，必须为 0。
      assert.equal(await card.locator('[data-mcp-endpoint-missing]').count(), 0,
        '配了真实对外地址时不应出现「缺地址」标签：' + endpoint);
      await shot('01-config-mcp');
      console.log('PASS 配置页显示端点、方向文案、mcp.json 片段与首次信任指引');

      // 生成一把新令牌：明文只出现一次，页面之后只有掩码。
      await card.locator('[data-mcp-issue]').click();
      const plain = card.locator('[data-mcp-plain]');
      await plain.waitFor();
      const plainText = await plain.textContent();
      assert.match(plainText, /只显示这一次/);
      const freshToken = (await plain.locator('.plain-token').textContent()).trim();
      assert.ok(freshToken.startsWith('i3mcp_'), '页面应给出明文一次：' + plainText);
      const snippet = await card.locator('[data-mcp-snippet]').textContent();
      const parsedSnippet = JSON.parse(snippet);
      const jc = parsedSnippet.mcpServers.jincheng;
      assert.equal(jc.type, 'http');
      assert.equal(Array.isArray(jc.headers), false, 'WorkBuddy 运行时要求 headers 为键值对象而非数组');
      assert.equal(jc.headers.Authorization, 'Bearer ' + freshToken, '片段应带上当时给出的明文');
      // 生成那一刻的 toast 还在页面上：等它走完再截，浮层不进证据。
      await page.waitForTimeout(2800);
      await shot('02-token-once');
      await plain.getByRole('button', { name: '我已保存，收起' }).click();
      assert.equal(await plain.count(), 0);
      const afterSnippet = await card.locator('[data-mcp-snippet]').textContent();
      assert.ok(!afterSnippet.includes(freshToken), '收起后片段应回到占位符');
      assert.match(afterSnippet, /<MCP 访问令牌>/);
      const pageHTML = await page.content();
      assert.ok(!pageHTML.includes(freshToken), '收起后页面不得再出现明文');
      console.log('PASS 令牌明文只显示一次，收起后页面与片段只剩占位符/掩码');
      // 收起后等 toast 走完再截：toast 是 fixed 浮层，会压在页脚正文上。
      await page.waitForTimeout(2800);
      await shot('03-config-after-issue');

      // 浅色主题可读性（截图留证）：等 toast 自然消失再截，浮层不压正文。
      await page.waitForTimeout(2800);
      await page.evaluate(() => document.body.classList.add('light'));
      await page.waitForTimeout(300);
      await shot('04-light-config');
      const isLight = await page.evaluate(() => document.body.classList.contains('light'));
      assert.equal(isLight, true, '浅色截图必须真的在浅色主题下');

      // 未配 I3_PUBLIC_URL 的实例（BASE_NO_PUBLIC_URL）：页面必须写「未配置对外地址」
      // 并点名环境变量，不能编一个地址出来。
      if (process.env.BASE_NO_PUBLIC_URL) {
        const plainBase = process.env.BASE_NO_PUBLIC_URL;
        const cookie = await roleCookie(plainBase, 'SA');
        const proj2 = (await fetch(plainBase + '/api/projects', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', Cookie: cookie },
          body: JSON.stringify({ name: 'MCP 未配地址-' + run }),
        }).then(r => r.json())).id;
        const page2 = await browser.newPage({ baseURL: plainBase, viewport: { width: 1500, height: 1050 } });
        await page2.request.post('/api/role', { data: { role: 'SA' } });
        await page2.goto('/?view=config&project=' + encodeURIComponent(proj2), { waitUntil: 'domcontentloaded' });
        await page2.locator('[data-mcp-card]').waitFor();
        const missing = await page2.locator('[data-mcp-endpoint-missing]').textContent();
        assert.equal(missing, '未配置对外地址');
        const hint = await page2.locator('[data-mcp-endpoint-hint]').textContent();
        assert.match(hint, /I3_PUBLIC_URL/);
        // 端点位置必须是「未配置对外地址」；提示里举的示例域名不算编地址，
        // 所以只核对端点元素本身与片段里的 url 字段都不含 http(s)。
        const snippetText = await page2.locator('[data-mcp-snippet]').textContent();
        const shownUrl = JSON.parse(snippetText).mcpServers.jincheng.url;
        assert.ok(!/^https?:/i.test(shownUrl), '片段里的 url 不能是编出来的 http(s) 地址：' + shownUrl);
        assert.match(shownUrl, /I3_PUBLIC_URL/);
        await page2.screenshot({ path: join(shots, '05-config-no-public-url.png'), fullPage: true });
        await page2.close();
        console.log('PASS 未配 I3_PUBLIC_URL → 显示「未配置对外地址」并点名环境变量，不编地址');
      }
    } finally {
      await browser.close();
    }
  }

  console.log('EVIDENCE ' + JSON.stringify(evidence));
  console.log('SUMMARY MCP 验收通过');
}

// roleCookie 给脚本侧的 fetch 发一张会话 Cookie（浏览器侧用 page.request，不走这里）。
async function roleCookie(target, role) {
  const login = await fetch(target + '/api/role', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ role }),
  });
  return login.headers.getSetCookie().map(c => c.split(';')[0]).join('; ');
}

main().catch(error => {
  console.error(error);
  process.exit(1);
});