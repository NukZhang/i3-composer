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
  const projectName = 'MCP 验收-' + run;
  const other = (await as('SA', '/api/projects', 201, { name: 'MCP 跨项目-' + run })).body.id;
  const otherName = 'MCP 跨项目-' + run;
  // 额外创建两个同名项目用于验证歧义拦截（AMBIGUOUS_PROJECT）。
  await as('SA', '/api/projects', 201, { name: 'MCP 同名项目-' + run });
  await as('SA', '/api/projects', 201, { name: 'MCP 同名项目-' + run });

  // 一、真实链路：模拟 MCP 客户端（平台级全项目令牌 + 存量单项目兼容）。
  const issued = (await as('SA', '/api/integrations/mcp/tokens', 201, { label: '验收平台令牌-' + run })).body;
  const token = issued.token;
  assert.ok(token.startsWith('i3mcp_'), '令牌应带可辨认前缀');
  assert.equal(issued.scope, 'all', '默认应签发平台级全项目令牌');
  assert.equal(issued.proj, '', '全项目令牌 proj 应为空');
  assert.match(issued.mask, /\*\*\*\*/, '回执应带掩码');

  // 同时签发一把存量风格单项目令牌用于兼容回归。
  const legacyIssued = (await as('SA', '/api/integrations/mcp/tokens', 201, { project })).body;
  const legacyToken = legacyIssued.token;
  assert.equal(legacyIssued.scope, 'project', '传 project 应兼容签发单项目令牌');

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
  assert.deepEqual(names, [
    'list_projects', 'list_brd_versions', 'get_brd_version', 'submit_brd_draft', 'get_brd_template', 'check_brd_template',
    'list_units', 'list_artifact_versions', 'get_artifact_version', 'submit_artifact_draft', 'get_artifact_template', 'check_artifact_template',
    'list_prototypes', 'submit_prototype',
  ]);
  console.log('PASS initialize → notifications/initialized（204）→ tools/list 十四个工具');

  // list_projects：平台级全项目令牌可见全部活跃项目；存量单项目令牌仅见绑定项目。
  const lpRes = await mcp(token, {
    jsonrpc: '2.0', id: 20, method: 'tools/call',
    params: { name: 'list_projects', arguments: {} },
  });
  assert.equal(lpRes.body.result.isError, undefined, JSON.stringify(lpRes.body));
  const lpDoc = JSON.parse(lpRes.body.result.content[0].text);
  assert.equal(lpDoc.tokenScope, 'all');
  assert.ok(lpDoc.projects.some(p => p.id === project && p.name === projectName), 'list_projects 应含项目 A');
  assert.ok(lpDoc.projects.some(p => p.id === other && p.name === otherName), 'list_projects 应含项目 B');

  const legacyLp = await mcp(legacyToken, {
    jsonrpc: '2.0', id: 201, method: 'tools/call',
    params: { name: 'list_projects', arguments: {} },
  });
  const legacyLpDoc = JSON.parse(legacyLp.body.result.content[0].text);
  assert.equal(legacyLpDoc.tokenScope, 'project');
  assert.equal(legacyLpDoc.projects.length, 1);
  assert.equal(legacyLpDoc.projects[0].id, project);
  console.log('PASS list_projects 发现已有项目，存量单项目令牌零越权泄漏');

  // 首次无参推送：尚无 lastProject → 返回 PROJECT_SELECTION_REQUIRED 引导，零落账。
  const firstNoProj = await mcp(token, {
    jsonrpc: '2.0', id: 202, method: 'tools/call',
    params: { name: 'submit_brd_draft', arguments: { text: '# 首次无参不应直接落账' } },
  });
  assert.equal(firstNoProj.body.result.isError, true, '首次无参应返回引导');
  const firstGuide = JSON.parse(firstNoProj.body.result.content[0].text);
  assert.equal(firstGuide.code, 'PROJECT_SELECTION_REQUIRED');
  assert.ok(firstGuide.projects.length >= 2);
  console.log('PASS 首次无参推送触发 PROJECT_SELECTION_REQUIRED 引导并返回已有项目列表');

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
  assert.equal(receipt.projectName, projectName);
  assert.equal(receipt.routedFrom, 'explicit');
  assert.equal(receipt.usedLastProject, false);
  assert.ok(receipt.message.includes(projectName), '回执必须醒目展示目标项目名称');
  assert.equal(receipt.unchanged, false);
  assert.equal(receipt.source, 'WorkBuddy');
  assert.equal(receipt.external.id, 'wb-e2e-' + run);

  // 幂等：同一外部版本再提一次（省略 project 走 A 方案沿用 lastProject），不新增且回执仍显项目名。
  const again = await mcp(token, {
    jsonrpc: '2.0', id: 4, method: 'tools/call',
    params: {
      name: 'submit_brd_draft',
      arguments: {
        text: '# 仓库领料 · 需求说明书（改了个字但外部版本没变）\n',
        externalId: 'wb-e2e-' + run, externalVersion: '1',
      },
    },
  });
  const againReceipt = JSON.parse(again.body.result.content[0].text);
  assert.equal(againReceipt.unchanged, true);
  assert.equal(againReceipt.version, 'v0.1');
  assert.equal(againReceipt.projectName, projectName);
  assert.equal(againReceipt.usedLastProject, true);
  assert.match(againReceipt.message, /已是最新/);
  assert.ok(againReceipt.message.includes(projectName), '幂等回执同样必须展示项目名称');
  console.log('PASS submit_brd_draft 落 v0.1 并记住 lastProject，A 方案自动沿用与幂等回执必显项目名');

  // 只读查项目 B（list_brd_versions）不得篡改 lastProject；之后无参推新版本仍落项目 A v0.2。
  await mcp(token, {
    jsonrpc: '2.0', id: 41, method: 'tools/call',
    params: { name: 'list_brd_versions', arguments: { project: otherName } },
  });
  const autoReuse = await mcp(token, {
    jsonrpc: '2.0', id: 42, method: 'tools/call',
    params: {
      name: 'submit_brd_draft',
      arguments: {
        text: '# 仓库领料 · 第二版\n\n沿用上次项目 A。',
        externalId: 'wb-e2e-' + run, externalVersion: '2',
      },
    },
  });
  const autoReceipt = JSON.parse(autoReuse.body.result.content[0].text);
  assert.equal(autoReceipt.project, project);
  assert.equal(autoReceipt.version, 'v0.2');
  assert.equal(autoReceipt.usedLastProject, true);
  console.log('PASS 只读他项不篡改 lastProject，后续无参推送自动沿用项目 A 落 v0.2');

  // 边界校验：不存在项目 → PROJECT_NOT_FOUND（不建项目）；同名歧义 → AMBIGUOUS_PROJECT。
  const notFound = await mcp(token, {
    jsonrpc: '2.0', id: 43, method: 'tools/call',
    params: { name: 'submit_brd_draft', arguments: { project: '不存在的测试项目-' + run, text: '# x' } },
  });
  assert.equal(notFound.body.result.isError, true);
  assert.equal(JSON.parse(notFound.body.result.content[0].text).code, 'PROJECT_NOT_FOUND');

  const ambig = await mcp(token, {
    jsonrpc: '2.0', id: 44, method: 'tools/call',
    params: { name: 'submit_brd_draft', arguments: { project: 'MCP 同名项目-' + run, text: '# x' } },
  });
  assert.equal(ambig.body.result.isError, true);
  assert.equal(JSON.parse(ambig.body.result.content[0].text).code, 'AMBIGUOUS_PROJECT');
  console.log('PASS 边界：PROJECT_NOT_FOUND（不建项目）与 AMBIGUOUS_PROJECT 拦截零落账');

  // 工作台读接口看到最新草稿（不是 MCP 自己）：
  const brd = (await as('PA', '/api/brd?proj=' + project, 200)).body;
  assert.equal(brd.versions.length, 2, '应有两版草稿');
  assert.equal(brd.versions[0].v, 'v0.1');
  assert.equal(brd.versions[0].source, 'WorkBuddy');
  assert.equal(brd.versions[1].v, 'v0.2');
  assert.equal(brd.versions[1].st, 'draft');
  assert.equal(brd.versions[0].external.id, 'wb-e2e-' + run);
  assert.equal(brd.st, 'draft');
  assert.ok(!brd.confirmedVersion, '不得自动确认');
  // 账本事实：没有 brd.confirmed。
  const facts = (await as('PA', '/api/facts?pbc=units', 200)).body.facts;
  const confirmed = facts.filter(f => f.type === 'brd.confirmed' && f.payload && f.payload.proj === project);
  assert.equal(confirmed.length, 0, 'MCP 提交不得自动确认');
  console.log('PASS GET /api/brd 读到新草稿 v0.1/v0.2（draft、WorkBuddy、外部出处），账本无 brd.confirmed');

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

  // 存量单项目令牌跨项目 403：用绑 project 的旧风格令牌写 other。
  const cross = await mcp(legacyToken, {
    jsonrpc: '2.0', id: 8, method: 'tools/call',
    params: { name: 'submit_brd_draft', arguments: { project: other, text: '# 越权' } },
  });
  assert.equal(cross.status, 403, '存量单项目令牌跨项目应 403');
  assert.equal(cross.body.error.code, -32002);
  const otherBrd = (await as('PA', '/api/brd?proj=' + other, 200)).body;
  // 没有 BRD 的项目投影里 versions 是 null（不是空数组），这是既有读接口的形状。
  assert.equal((otherBrd.versions || []).length, 0, '越权写入不得落账');
  console.log('PASS 存量单项目令牌跨项目 → 403，且被写项目没有新增任何版本');

  // === 交付单元级 PRD / AT 全流程验收（#IL5UHK） ===
  // 0 单元项目（other）尝试推 PRD → NO_UNITS_AVAILABLE
  const noUnitsRes = await mcp(token, {
    jsonrpc: '2.0', id: 50, method: 'tools/call',
    params: { name: 'submit_artifact_draft', arguments: { project: otherName, artifact: 'prd', text: '# PRD\n测试内容' } },
  });
  assert.equal(noUnitsRes.body.result.isError, true);
  assert.equal(JSON.parse(noUnitsRes.body.result.content[0].text).code, 'NO_UNITS_AVAILABLE');

  // 为 project 创建 2 个活跃 PBC 单元（含可触发歧义的前缀单元）以及 1 个将被作废的单元。
  const unitA = (await as('SA', '/api/units', 201, { proj: project, name: '设备与物联域', code: 'PBC-DEV', kind: 'pbc' })).body;
  const unitB = (await as('SA', '/api/units', 201, { proj: project, name: 'Portal-2026 园区版', code: 'PBC-P1', kind: 'pbc' })).body;
  await as('SA', '/api/units', 201, { proj: project, name: 'Portal-2026 商业版', code: 'PBC-P2', kind: 'pbc' });
  const unitDel = (await as('SA', '/api/units', 201, { proj: project, name: '待作废工单域', code: 'PBC-DEL', kind: 'pbc' })).body;
  // 为单单元项目（新建）验证 soleUnit=true 首次引导。
  const soleProj = (await as('SA', '/api/projects', 201, { name: 'MCP 单单元项目-' + run })).body.id;
  await as('SA', '/api/units', 201, { proj: soleProj, name: '唯一收费域', code: 'PBC-SOLE', kind: 'pbc' });

  const soleUnitGuide = await mcp(token, {
    jsonrpc: '2.0', id: 51, method: 'tools/call',
    params: { name: 'submit_artifact_draft', arguments: { project: soleProj, artifact: 'prd', text: '# 唯一单元 PRD' } },
  });
  assert.equal(soleUnitGuide.body.result.isError, true);
  const soleDoc = JSON.parse(soleUnitGuide.body.result.content[0].text);
  assert.equal(soleDoc.code, 'UNIT_SELECTION_REQUIRED');
  assert.equal(soleDoc.soleUnit, true);

  // list_units（全项目令牌正常列 4 个；单项目令牌跨项目 403）
  const luRes = await mcp(token, {
    jsonrpc: '2.0', id: 52, method: 'tools/call',
    params: { name: 'list_units', arguments: { project: projectName } },
  });
  assert.equal(luRes.body.result.isError, undefined, JSON.stringify(luRes.body));
  const luDoc = JSON.parse(luRes.body.result.content[0].text);
  assert.equal(luDoc.projectId, project);
  assert.equal(luDoc.total, 4);
  const legacyCrossUnit = await mcp(legacyToken, {
    jsonrpc: '2.0', id: 53, method: 'tools/call',
    params: { name: 'list_units', arguments: { project: soleProj } },
  });
  assert.equal(legacyCrossUnit.status, 403);

  // 歧义单元名 → AMBIGUOUS_UNIT；不存在单元 → UNIT_NOT_FOUND
  const ambigUnit = await mcp(token, {
    jsonrpc: '2.0', id: 54, method: 'tools/call',
    params: { name: 'submit_artifact_draft', arguments: { project: projectName, unit: 'Portal-2026', artifact: 'prd', text: '# x' } },
  });
  assert.equal(ambigUnit.body.result.isError, true);
  assert.equal(JSON.parse(ambigUnit.body.result.content[0].text).code, 'AMBIGUOUS_UNIT');

  const missingUnit = await mcp(token, {
    jsonrpc: '2.0', id: 55, method: 'tools/call',
    params: { name: 'submit_artifact_draft', arguments: { project: projectName, unit: '不存在的单元', artifact: 'prd', text: '# x' } },
  });
  assert.equal(missingUnit.body.result.isError, true);
  assert.equal(JSON.parse(missingUnit.body.result.content[0].text).code, 'UNIT_NOT_FOUND');

  // get_artifact_template & check_artifact_template（含 AT 陷阱诊断）
  const prdTpl = JSON.parse((await mcp(token, {
    jsonrpc: '2.0', id: 56, method: 'tools/call',
    params: { name: 'get_artifact_template', arguments: { artifact: 'prd', unitName: '设备与物联域' } },
  })).body.result.content[0].text);
  assert.equal(prdTpl.version, 'prd-template-v1');
  const atTpl = JSON.parse((await mcp(token, {
    jsonrpc: '2.0', id: 57, method: 'tools/call',
    params: { name: 'get_artifact_template', arguments: { artifact: 'at', unitName: '设备与物联域' } },
  })).body.result.content[0].text);
  assert.equal(atTpl.version, 'at-template-v1');

  const badATCheck = JSON.parse((await mcp(token, {
    jsonrpc: '2.0', id: 58, method: 'tools/call',
    params: { name: 'check_artifact_template', arguments: { artifact: 'at', text: '### AT-01 缺预期\n- Given：已登录\n- When：提交\n' } },
  })).body.result.content[0].text);
  assert.equal(badATCheck.ready, false);
  assert.ok((badATCheck.issues || []).some(i => i.code === 'AT_INCOMPLETE_GWT'));

  // 显式提交 PRD 草稿到 unitA（设备与物联域）
  const prdPush = await mcp(token, {
    jsonrpc: '2.0', id: 59, method: 'tools/call',
    params: {
      name: 'submit_artifact_draft',
      arguments: {
        project: projectName, unit: '设备与物联域', artifact: 'prd',
        text: prdTpl.markdown, file: 'device-prd.md', note: 'E2E 导入设备域 PRD',
        externalId: 'wb-prd-' + run, externalVersion: '1.0.0',
      },
    },
  });
  assert.equal(prdPush.body.result.isError, undefined, JSON.stringify(prdPush.body));
  const prdReceipt = JSON.parse(prdPush.body.result.content[0].text);
  assert.equal(prdReceipt.version, '1.0.1');
  assert.equal(prdReceipt.status, 'draft');
  assert.equal(prdReceipt.projectName, projectName);
  assert.equal(prdReceipt.unitName, '设备与物联域');
  assert.equal(prdReceipt.artifactLabel, 'PRD');
  assert.match(prdReceipt.artifactPageUrl, /view=plan.*artifact=prd/);
  assert.match(prdReceipt.detailAdPageUrl, /view=plan.*artifact=ad/);
  assert.ok(prdReceipt.message.includes(projectName) && prdReceipt.message.includes('设备与物联域'));

  // 幂等重复提交（留空 project & unit，自动沿用上次项目与单元）
  const prdDup = JSON.parse((await mcp(token, {
    jsonrpc: '2.0', id: 60, method: 'tools/call',
    params: {
      name: 'submit_artifact_draft',
      arguments: {
        artifact: 'prd', text: prdTpl.markdown,
        externalId: 'wb-prd-' + run, externalVersion: '1.0.0',
      },
    },
  })).body.result.content[0].text);
  assert.equal(prdDup.unchanged, true);
  assert.equal(prdDup.usedLastProject, true);
  assert.equal(prdDup.usedLastUnit, true);

  // 只读他单元（unitB）不得篡改 lastUnit，紧接着无参推 AT 仍落 unitA
  await mcp(token, {
    jsonrpc: '2.0', id: 61, method: 'tools/call',
    params: { name: 'list_artifact_versions', arguments: { project: projectName, unit: unitB.id, artifact: 'at' } },
  });
  const atPush = JSON.parse((await mcp(token, {
    jsonrpc: '2.0', id: 62, method: 'tools/call',
    params: {
      name: 'submit_artifact_draft',
      arguments: {
        artifact: 'at', text: atTpl.markdown,
        externalId: 'wb-at-' + run, externalVersion: '1.0.0',
      },
    },
  })).body.result.content[0].text);
  assert.equal(atPush.unitId, unitA.id);
  assert.equal(atPush.version, '1.0.1');
  assert.equal(atPush.usedLastProject, true);
  assert.equal(atPush.usedLastUnit, true);
  assert.equal(atPush.templateCheck.ready, true);
  assert.equal(atPush.templateCheck.counts.checks, 4);
  assert.match(atPush.artifactPageUrl, /view=plan.*artifact=at/);
  assert.match(atPush.detailAdPageUrl, /view=plan.*artifact=ad/);

  // 读回 AT 正文核对一致，且通过 /api/artifacts/versions 核对草稿已落账
  const gotAT = await mcp(token, {
    jsonrpc: '2.0', id: 63, method: 'tools/call',
    params: { name: 'get_artifact_version', arguments: { artifact: 'at', version: '1.0.1' } },
  });
  assert.equal(gotAT.body.result.content[0].text, atTpl.markdown);
  const unitATVers = (await as('PA', '/api/artifacts/versions?pbc=' + unitA.id + '&artifact=at', 200)).body.versions;
  assert.equal(unitATVers.length, 1);
  assert.equal(unitATVers[0].st, 'draft');
  assert.equal(unitATVers[0].source, 'WorkBuddy');

  // 作废 unitDel 后：先显式推一版到 unitDel 再作废 → 留空续查触发 LAST_UNIT_UNAVAILABLE
  await mcp(token, {
    jsonrpc: '2.0', id: 64, method: 'tools/call',
    params: { name: 'submit_artifact_draft', arguments: { project: projectName, unit: unitDel.id, artifact: 'prd', text: prdTpl.markdown } },
  });
  await as('SA', '/api/units/' + unitDel.id + '?createdSeq=' + unitDel.registrySeq, 200, undefined, 'DELETE');
  const lastUnitGone = await mcp(token, {
    jsonrpc: '2.0', id: 65, method: 'tools/call',
    params: { name: 'list_artifact_versions', arguments: { artifact: 'prd' } },
  });
  assert.equal(lastUnitGone.body.result.isError, true);
  assert.equal(JSON.parse(lastUnitGone.body.result.content[0].text).code, 'LAST_UNIT_UNAVAILABLE');

  // 恢复 unitA 作为最近记忆以便界面校验（显式推一版 AT 1.0.2）
  await mcp(token, {
    jsonrpc: '2.0', id: 66, method: 'tools/call',
    params: {
      name: 'submit_artifact_draft',
      arguments: {
        project: projectName, unit: unitA.id, artifact: 'at',
        text: atTpl.markdown, externalId: 'wb-at-' + run, externalVersion: '1.0.1',
      },
    },
  });
  console.log('PASS 交付单元 PRD/AT 两级路由、幂等、只读不改偏好、单单元引导、歧义/0单元/作废单元边界全部通过');

  // === 交付单元原型发现与导入验收（#IL5XCU） ===
  // 1. 路径穿越与非法扩展名安全拦截
  const badProtoPath = await mcp(token, {
    jsonrpc: '2.0', id: 67, method: 'tools/call',
    params: {
      name: 'submit_prototype',
      arguments: { project: projectName, unit: unitA.id, fileName: '../evil.html', html: '<html><body>x</body></html>' },
    },
  });
  assert.equal(badProtoPath.body.result.isError, true, '路径穿越必须拒绝');
  const badProtoExt = await mcp(token, {
    jsonrpc: '2.0', id: 68, method: 'tools/call',
    params: {
      name: 'submit_prototype',
      arguments: { project: projectName, unit: unitA.id, fileName: 'evil.exe', contentBase64: 'TVqQ' },
    },
  });
  assert.equal(badProtoExt.body.result.isError, true, '非法扩展名必须拒绝');

  // 2. 正常提交 HTML 原型（默认 deliver=true），验证回执字段与幂等重提
  const sampleProtoHTML = '<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>设备台账交互原型</title></head>' +
    '<body><h1>设备台账</h1><table><thead><tr><th>设备编号</th><th>在线状态</th></tr></thead></table>' +
    '<button>新增设备</button><button>批量巡检</button></body></html>';
  const protoPush = await mcp(token, {
    jsonrpc: '2.0', id: 69, method: 'tools/call',
    params: {
      name: 'submit_prototype',
      arguments: {
        project: projectName,
        unit: unitA.id,
        fileName: 'device-list.html',
        title: '设备台账',
        html: sampleProtoHTML,
        summary: 'E2E 推送设备台账交互原型',
        idempotencyKey: 'wb-proto-' + run,
      },
    },
  });
  assert.equal(protoPush.body.result.isError, undefined, JSON.stringify(protoPush.body));
  const protoReceipt = JSON.parse(protoPush.body.result.content[0].text);
  assert.equal(protoReceipt.delivered, true);
  assert.equal(protoReceipt.version, '1.0.1');
  assert.equal(protoReceipt.idempotent, false);
  assert.equal(protoReceipt.fileName, 'device-list.html');
  assert.equal(protoReceipt.projectName, projectName);
  assert.equal(protoReceipt.unitName, '设备与物联域');
  assert.match(protoReceipt.protoPageUrl, /view=proto/);
  assert.match(protoReceipt.detailAdPageUrl, /view=plan.*artifact=ad/);
  assert.ok(protoReceipt.nextStep && protoReceipt.nextStep.length > 0, '回执应含 nextStep');

  // 幂等重提（留空 project & unit 走自动沿用路由）
  const protoDup = JSON.parse((await mcp(token, {
    jsonrpc: '2.0', id: 70, method: 'tools/call',
    params: {
      name: 'submit_prototype',
      arguments: {
        fileName: 'device-list.html',
        html: sampleProtoHTML,
        idempotencyKey: 'wb-proto-' + run,
      },
    },
  })).body.result.content[0].text);
  assert.equal(protoDup.idempotent, true);
  assert.equal(protoDup.version, '1.0.1');
  assert.equal(protoDup.projectAutoResolved, true);
  assert.equal(protoDup.unitAutoResolved, true);

  // list_prototypes 查到刚导入的原型
  const protoList = JSON.parse((await mcp(token, {
    jsonrpc: '2.0', id: 71, method: 'tools/call',
    params: { name: 'list_prototypes', arguments: {} },
  })).body.result.content[0].text);
  assert.equal(protoList.total, 1);
  assert.equal(protoList.latestDeliveryVersion, '1.0.1');
  assert.equal(protoList.prototypes[0].fileName, 'device-list.html');

  // 验证 /api/integrations/mcp 最近推送已记录 lastArtifact="proto"
  const mcpMetaAfterProto = (await as('SA', '/api/integrations/mcp', 200)).body;
  const activeTokenRow = (mcpMetaAfterProto.tokens || []).find(t => t.id === issued.id);
  assert.ok(activeTokenRow, '应能查到刚使用的平台令牌');
  assert.equal(activeTokenRow.lastArtifact, 'proto', '最近推送类型应为 proto');
  assert.equal(activeTokenRow.lastUnit, unitA.id);

  // 验证 /api/state 的 pbcDesign.inputs.proto 已立即识别到通过 MCP 导入的原型（不再显示未上传）
  const stateAfterProto = (await as('PA', '/api/state?pbc=' + unitA.id, 200)).body;
  const protoUpstream = stateAfterProto.pbcDesign && stateAfterProto.pbcDesign.inputs && stateAfterProto.pbcDesign.inputs.proto;
  assert.ok(protoUpstream && protoUpstream.ready === true, '详细 AD 应立即识别 MCP 导入原型：' + JSON.stringify(protoUpstream));
  assert.match(protoUpstream.detail || '', /device-list\.html/);
  console.log('PASS submit_prototype / list_prototypes 交付、幂等、安全拒绝、最近推送(proto) 与详细 AD 原型识别全部通过');

  // 基础包与进阶包端点校验：标准模板下载、WorkBuddy 5 Skill 套件 zip 下载与 AT 实时解析体检。
  for (const kind of ['brd', 'prd', 'at']) {
    const tplResp = await fetch(base + '/api/templates/' + kind);
    assert.equal(tplResp.status, 200, 'GET /api/templates/' + kind + ' 应返回 200');
    assert.match(tplResp.headers.get('content-type') || '', /text\/markdown/);
  }
  const zipResp = await fetch(base + '/api/integrations/mcp/skills.zip');
  assert.equal(zipResp.status, 200, 'GET /api/integrations/mcp/skills.zip 应返回 200');
  assert.equal(zipResp.headers.get('content-type'), 'application/zip');
  const zipBytes = new Uint8Array(await zipResp.arrayBuffer());
  assert.equal(zipBytes[0], 0x50, 'zip 魔数应以 PK 开头');
  assert.equal(zipBytes[1], 0x4b, 'zip 魔数应以 PK 开头');
  const zipLatin = Buffer.from(zipBytes).toString('latin1');
  for (const skillName of ['i3-brd-composer/SKILL.md', 'i3-prd-composer/SKILL.md', 'i3-at-composer/SKILL.md', 'i3-proto-composer/SKILL.md', 'i3-project-sync/SKILL.md']) {
    assert.ok(zipLatin.includes(skillName), 'skills.zip 应包含 ' + skillName);
  }
  const atCheckResp = (await as('PA', '/api/artifacts/at/check', 200, { text: atTpl.markdown })).body;
  assert.equal(atCheckResp.ready, true);
  assert.equal(atCheckResp.counts.checks, 4);
  console.log('PASS /api/templates/{brd,prd,at}、/api/integrations/mcp/skills.zip（含 5 Skill）与 /api/artifacts/at/check 全部通过');

  // 轮换平台级令牌后保留 lastProject；吊销后立即 401 且不落事实。
  const rotated = (await as('SA', '/api/integrations/mcp/tokens', 201, { tokenId: issued.id })).body;
  const rotatedToken = rotated.token;
  assert.equal((await mcp(token, { jsonrpc: '2.0', id: 81, method: 'ping' })).status, 401, '轮换后旧令牌应 401');
  const lpAfterRotate = JSON.parse((await mcp(rotatedToken, {
    jsonrpc: '2.0', id: 82, method: 'tools/call',
    params: { name: 'list_projects', arguments: {} },
  })).body.result.content[0].text);
  assert.equal(lpAfterRotate.lastProject, project, '轮换后应保留 lastProject');
  console.log('PASS 轮换平台级令牌：旧令牌 401、新令牌可用且保留 lastProject');

  const beforeRevoke = (await as('PA', '/api/facts?pbc=units', 200)).body.facts.length;
  await as('SA', '/api/integrations/mcp/tokens/' + issued.id, 200, undefined, 'DELETE');
  r = await mcp(rotatedToken, {
    jsonrpc: '2.0', id: 9, method: 'tools/call',
    params: { name: 'submit_brd_draft', arguments: { project, text: '# 吊销后写入' } },
  });
  assert.equal(r.status, 401, '吊销后应 401');
  const afterRevoke = (await as('PA', '/api/facts?pbc=units', 200)).body.facts.length;
  assert.equal(afterRevoke, beforeRevoke, '吊销后的调用不得落事实');
  console.log('PASS 无 ?proj= 吊销后立即 401，且 units 账本事实数不变');

  // 明文不进账本与接口回执。
  const integrations = JSON.stringify((await as('PA', '/api/facts?pbc=integrations', 200)).body.facts);
  assert.ok(!integrations.includes(token) && !integrations.includes(rotatedToken), 'integrations 账本不得出现令牌明文');
  assert.ok(!integrations.includes(BOGUS_TOKEN), '账本不得出现任何令牌明文');
  const tokenList = JSON.stringify((await as('SA', '/api/integrations/mcp', 200)).body);
  assert.ok(!tokenList.includes(token) && !tokenList.includes(rotatedToken), '列表接口不得回显明文');
  console.log('PASS 账本与无 proj 全量列表接口都搜不到令牌明文');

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
      // 平台级 MCP 接入不再依赖 URL 带 ?project=：直接打开配置页即可查看与签发。
      await page.goto('/?view=config', { waitUntil: 'domcontentloaded' });
      const card = page.locator('[data-mcp-card]');
      await card.waitFor();

      // 默认按当前访问地址（127.0.0.1）选中「本地」环境，并支持切换测试/生产环境。
      assert.equal(await card.locator('[data-mcp-env="local"]').getAttribute('aria-pressed'), 'true');
      const localEp = (await card.locator('[data-mcp-endpoint]').textContent()).trim();
      assert.equal(localEp, 'http://127.0.0.1:8080/mcp');
      assert.equal(JSON.parse(await card.locator('[data-mcp-snippet]').textContent()).mcpServers.jincheng.url, 'http://127.0.0.1:8080/mcp');

      await card.locator('[data-mcp-env="test"]').click();
      assert.equal((await card.locator('[data-mcp-endpoint]').textContent()).trim(), 'http://58.87.67.254:8080/mcp');
      assert.equal(JSON.parse(await card.locator('[data-mcp-snippet]').textContent()).mcpServers.jincheng.url, 'http://58.87.67.254:8080/mcp');

      await card.locator('[data-mcp-env="prod"]').click();
      if (await card.locator('[data-mcp-endpoint]').count()) {
        const prodEp = (await card.locator('[data-mcp-endpoint]').textContent()).trim();
        assert.match(prodEp, /\/mcp$/);
      } else {
        assert.equal((await card.locator('[data-mcp-endpoint-pending]').textContent()).trim(), '待定');
      }
      await card.locator('[data-mcp-env="local"]').click();
      assert.equal(await card.locator('[data-mcp-download-skills]').count(), 1, '配置页应展示「下载 Skill 套件」按钮');
      await shot('01-config-mcp');
      console.log('PASS 配置页精简展示 MCP 接入并支持本地/测试/生产分环境切换联动');

      // 生成一把带备注的平台级新令牌：明文只出现一次，页面之后只有掩码，列表显示「全项目」。
      await card.locator('[data-mcp-label]').fill('界面验收 · WorkBuddy');
      await card.locator('[data-mcp-issue]').click();
      const plain = card.locator('[data-mcp-plain]');
      await plain.waitFor();
      const plainText = await plain.textContent();
      assert.match(plainText, /仅显示一次/);
      const freshToken = (await plain.locator('.plain-token').textContent()).trim();
      assert.ok(freshToken.startsWith('i3mcp_'), '页面应给出明文一次：' + plainText);
      const tableText = await card.locator('[data-mcp-tokens]').textContent();
      assert.match(tableText, /全项目/, '列表应标注全项目作用域');
      assert.match(tableText, /界面验收 · WorkBuddy/, '列表应展示备注');
      const snippet = await card.locator('[data-mcp-snippet]').textContent();
      const parsedSnippet = JSON.parse(snippet);
      const jc = parsedSnippet.mcpServers.jincheng;
      assert.equal(jc.type, 'http');
      assert.equal(jc.url, 'http://127.0.0.1:8080/mcp');
      assert.equal(Array.isArray(jc.headers), false, 'WorkBuddy 运行时要求 headers 为键值对象而非数组');
      assert.equal(jc.headers.Authorization, 'Bearer ' + freshToken, '片段应带上当时给出的明文');
      // 生成那一刻的 toast 还在页面上：等它走完再截，浮层不进证据。
      await page.waitForTimeout(2800);
      await shot('02-token-once');
      await plain.getByRole('button', { name: '收起' }).click();
      assert.equal(await plain.count(), 0);
      const afterSnippet = await card.locator('[data-mcp-snippet]').textContent();
      assert.ok(!afterSnippet.includes(freshToken), '收起后片段应回到占位符');
      assert.match(afterSnippet, /<MCP 访问令牌>/);
      const pageHTML = await page.content();
      assert.ok(!pageHTML.includes(freshToken), '收起后页面不得再出现明文');
      console.log('PASS 令牌明文只显示一次，收起后页面与片段只剩占位符/掩码');

      // 用刚签发的 freshToken 推送一次原型，刷新配置页核对「最近推送」显示「原型 · 设备与物联域」
      const uiProtoPush = await mcp(freshToken, {
        jsonrpc: '2.0', id: 901, method: 'tools/call',
        params: {
          name: 'submit_prototype',
          arguments: {
            project: projectName, unit: unitA.id, fileName: 'device-list.html',
            html: sampleProtoHTML, idempotencyKey: 'wb-proto-' + run,
          },
        },
      });
      assert.equal(uiProtoPush.body.result.isError, undefined, JSON.stringify(uiProtoPush.body));
      await page.reload({ waitUntil: 'domcontentloaded' });
      await card.waitFor();
      const recentPushText = await card.locator('[data-mcp-tokens]').textContent();
      assert.match(recentPushText, /原型\s*·\s*设备与物联域/, '配置页最近推送应显示原型与目标单元：' + recentPushText);
      console.log('PASS 配置页「最近推送」准确展示原型推送记录（原型 · 设备与物联域）');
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

      // 直达链接验证：打开回执 artifactPageUrl（PRD 与 AT）均应正确落在方案页并展示导入草稿。
      const prdRelPath = '/?view=plan&project=' + encodeURIComponent(project) + '&unit=' + encodeURIComponent(unitA.id) + '&artifact=prd';
      await page.goto(prdRelPath, { waitUntil: 'domcontentloaded' });
      await page.locator('.vline').first().waitFor();
      const prdPageText = await page.locator('body').textContent();
      assert.match(prdPageText, /设备与物联域/, '方案页应展示目标交付单元名');
      assert.match(prdPageText, /1\.0\.1/, '方案页应展示导入 PRD 草稿版本号');
      assert.match(prdPageText, /草稿/, '方案页应标示草稿状态');
      assert.equal(await page.locator('[data-testid="plan-download-template"]').count(), 1, 'PRD 页应展示「下载模板」');
      assert.equal(await page.locator('[data-testid="plan-accept-draft"]').count(), 1, 'PRD 草稿态应展示「接受此草稿」');
      await shot('04b-plan-prd-draft');

      const atRelPath = '/?view=plan&project=' + encodeURIComponent(project) + '&unit=' + encodeURIComponent(unitA.id) + '&artifact=at';
      await page.goto(atRelPath, { waitUntil: 'domcontentloaded' });
      await page.locator('.vline').first().waitFor();
      const atPageText = await page.locator('body').textContent();
      assert.match(atPageText, /1\.0\.2/, '方案页应展示最新 AT 草稿 1.0.2');
      assert.equal(await page.locator('[data-testid="plan-download-template"]').count(), 1, 'AT 页应展示「下载模板」');
      assert.equal(await page.locator('[data-testid="plan-accept-draft"]').count(), 1, 'AT 草稿态应展示「接受此草稿」');
      await page.locator('[data-testid="at-check-badge"]').waitFor();
      assert.match((await page.locator('[data-testid="at-check-badge"]').textContent()).trim(), /已识别 4 条可用验收用例/);
      await shot('04c-plan-at-draft');

      // 原型页直达链接验证：确认 MCP 推送的 HTML 原型正常加载预览且无报错。
      const protoRelPath = '/?view=proto&project=' + encodeURIComponent(project) + '&unit=' + encodeURIComponent(unitA.id);
      await page.goto(protoRelPath, { waitUntil: 'domcontentloaded' });
      await page.locator('iframe').first().waitFor({ timeout: 15000 });
      const protoPageText = await page.locator('body').textContent();
      assert.match(protoPageText, /device-list\.html/, '原型页应展示通过 MCP 导入的文件名');
      await shot('04d-proto-preview');
      console.log('PASS 方案页（PRD / AT）与原型页直达链接精准定位并渲染导入草稿与原型');

      // 未配 I3_PUBLIC_URL 的实例（BASE_NO_PUBLIC_URL）：生产环境应显示「待定」，本地/测试环境直接可用。
      if (process.env.BASE_NO_PUBLIC_URL) {
        const plainBase = process.env.BASE_NO_PUBLIC_URL;
        const page2 = await browser.newPage({ baseURL: plainBase, viewport: { width: 1500, height: 1050 } });
        await page2.request.post('/api/role', { data: { role: 'SA' } });
        await page2.goto('/?view=config', { waitUntil: 'domcontentloaded' });
        await page2.locator('[data-mcp-card]').waitFor();
        await page2.locator('[data-mcp-env="prod"]').click();
        assert.equal((await page2.locator('[data-mcp-endpoint-pending]').textContent()).trim(), '待定');
        assert.equal(await page2.locator('[data-mcp-snippet]').count(), 0);
        assert.match((await page2.locator('[data-mcp-snippet-pending]').textContent()).trim(), /待定/);
        await page2.screenshot({ path: join(shots, '05-config-no-public-url.png'), fullPage: true });
        await page2.close();
        console.log('PASS 未配 I3_PUBLIC_URL → 生产环境显示「待定」且不输出无效占位片段');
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