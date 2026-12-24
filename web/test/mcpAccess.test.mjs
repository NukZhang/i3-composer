// MCP 接入展示层纯函数单测（Gitee #IL367H）。
// 运行：node --test web/test/mcpAccess.test.mjs
//
// 这组用例只钉口径，不起浏览器：
//   - 没配 I3_PUBLIC_URL 就是「未配置对外地址」，不能拿 host 拼一个出来；
//   - 令牌明文只在生成那一刻给一次，之后只有掩码；
//   - 方向文案必须写清「WorkBuddy 主动连到锦程」。
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  MCP_CLIENT_SETUP_NOTE,
  MCP_DIRECTION_NOTE,
  canManageTokens,
  canReadTokens,
  configSnippet,
  endpointState,
  isSampleEndpoint,
  tokenLastProjectState,
  tokenPlainOnce,
  tokenRowState,
  tokenScopeState,
} from '../src/mcpAccess.js';

test('端点：配了 I3_PUBLIC_URL 给完整地址', () => {
  const s = endpointState({ endpoint: 'https://i3.example.com/mcp', mcpPath: '/mcp' });
  assert.equal(s.known, true);
  assert.equal(s.text, 'https://i3.example.com/mcp');
});

test('端点：示例域或本机回环要标「示例 / 本机地址」，值照实显示不自己换', () => {
  for (const endpoint of [
    'https://i3.example.com/mcp',
    'https://example.org/mcp',
    'http://127.0.0.1:8080/mcp',
    'http://localhost/mcp',
  ]) {
    const s = endpointState({ endpoint, mcpPath: '/mcp', publicUrl: endpoint });
    assert.equal(s.known, true);
    assert.equal(s.sample, true, endpoint + ' 应标为示例/本机地址');
    assert.equal(s.text, endpoint, '显示的值就是部署方配的，不替换');
    assert.match(s.hint, /不能直接给客户机用/);
  }
  const real = endpointState({ endpoint: 'https://jincheng.acme.com/mcp', mcpPath: '/mcp' });
  assert.equal(real.sample, false);
  assert.equal(real.hint, 'MCP 端点路径：/mcp');
  assert.equal(isSampleEndpoint('not a url'), false);
});

test('端点：没配对外地址时显示「未配置对外地址」并点名环境变量，不编地址', () => {
  const s = endpointState({ endpoint: '', publicUrl: '', publicUrlEnv: 'I3_PUBLIC_URL', mcpPath: '/mcp' });
  assert.equal(s.known, false);
  assert.equal(s.text, '未配置对外地址');
  assert.match(s.hint, /I3_PUBLIC_URL/);
  assert.ok(!s.text.includes('http'), '未配置时不得出现任何拼出来的地址');
});

test('端点：路径被覆盖时提示里用实际路径', () => {
  const s = endpointState({ endpoint: 'https://jincheng.acme.com/api/v1/mcp', mcpPath: '/api/v1/mcp' });
  assert.equal(s.hint, 'MCP 端点路径：/api/v1/mcp');
  // 示例域也照样给出路径，只是后面再接一句「不能直接给客户机用」。
  const sample = endpointState({ endpoint: 'https://i3.example.com/api/v1/mcp', mcpPath: '/api/v1/mcp' });
  assert.match(sample.hint, /MCP 端点路径：\/api\/v1\/mcp/);
  assert.match(sample.hint, /不能直接给客户机用/);
});

test('令牌行：有效与已吊销分开，吊销带吊销人与时间', () => {
  const ok = tokenRowState({ mask: 'i3mc****abcd', by: 'SA', at: '12-16 10:00' });
  assert.equal(ok.tone, 't-ok');
  assert.equal(ok.label, '有效');
  assert.match(ok.detail, /SA/);
  const revoked = tokenRowState({ revoked: true, revokedBy: 'SA', revokedAt: '12-16 11:00' });
  assert.equal(revoked.tone, 't-err');
  assert.equal(revoked.label, '已吊销');
  assert.match(revoked.detail, /11:00/);
  assert.equal(tokenRowState(null).label, '判不了');
});

test('明文只给一次：生成与轮换的文案分别说清，且都带掩码', () => {
  const created = tokenPlainOnce({ token: 'i3mcp_abc', mask: 'i3mc****bc', rotated: false });
  assert.equal(created.token, 'i3mcp_abc');
  assert.match(created.text, /只显示这一次/);
  assert.match(created.text, /i3mc\*\*\*\*bc/);

  // 提示要直接说「复制」，而不是让人照着屏幕抄：O/0、I/l 抄错只会得到 401。
  assert.match(created.hint, /复制令牌/);
  assert.match(created.hint, /O\/0|I\/l/);

  const rotated = tokenPlainOnce({ token: 'i3mcp_new', mask: 'i3mc****ew', rotated: true });
  assert.match(rotated.text, /轮换/);
  assert.match(rotated.text, /旧令牌立即失效/);

  assert.equal(tokenPlainOnce({}), null, '没有明文时不给出提示');
});

test('配置片段：headers 必须是键值对象（非数组），有明文时拼完整头，没有时用占位符', () => {
  const withToken = JSON.parse(configSnippet({ endpoint: 'https://i3.example.com/mcp', token: 'i3mcp_abc' }));
  assert.equal(withToken.mcpServers.jincheng.type, 'http');
  assert.equal(withToken.mcpServers.jincheng.url, 'https://i3.example.com/mcp');
  assert.equal(Array.isArray(withToken.mcpServers.jincheng.headers), false, 'WorkBuddy 运行时要求 headers 为键值对象而非数组');
  assert.deepEqual(withToken.mcpServers.jincheng.headers, {
    Authorization: 'Bearer i3mcp_abc',
  });

  const placeholder = JSON.parse(configSnippet({ endpoint: '', mcpPath: '/mcp' }));
  assert.match(placeholder.mcpServers.jincheng.url, /I3_PUBLIC_URL/);
  assert.ok(!/^https?:/i.test(placeholder.mcpServers.jincheng.url), '未配地址时片段里不得出现带 scheme 的地址');
  assert.equal(Array.isArray(placeholder.mcpServers.jincheng.headers), false);
  assert.equal(placeholder.mcpServers.jincheng.headers.Authorization, 'Bearer <MCP 访问令牌>');
});

test('方向文案：WorkBuddy 主动连到锦程，且写明网络可达', () => {
  assert.match(MCP_DIRECTION_NOTE, /WorkBuddy 主动连到锦程/);
  assert.match(MCP_DIRECTION_NOTE, /出站/);
  assert.match(MCP_DIRECTION_NOTE, /网络可达/);
  assert.match(MCP_DIRECTION_NOTE, /不要求客户机开入向端口/);
});

test('客户端配置指引：点名 ~/.workbuddy/mcp.json、项目级 .mcp.json 区别与首次信任确认', () => {
  assert.match(MCP_CLIENT_SETUP_NOTE, /~\/\.workbuddy\/mcp\.json/);
  assert.match(MCP_CLIENT_SETUP_NOTE, /\.mcp\.json/);
  assert.match(MCP_CLIENT_SETUP_NOTE, /连接器 → 自定义连接器 → MCP 服务管理/);
  assert.match(MCP_CLIENT_SETUP_NOTE, /信任/);
});

test('权限：生成/轮换/吊销只对签名 SA + 配置权限开放，读列表给 PA / SA', () => {
  assert.equal(canManageTokens({ signed: true, role: 'SA', acts: ['config'] }), true);
  assert.equal(canManageTokens({ signed: true, role: 'PA', acts: ['config'] }), false);
  assert.equal(canManageTokens({ signed: false, role: 'SA', acts: ['config'] }), false);
  assert.equal(canManageTokens({ signed: true, role: 'SA', acts: [] }), false);
  assert.equal(canReadTokens({ signed: true, role: 'PA' }), true);
  assert.equal(canReadTokens({ signed: true, role: 'SA' }), true);
  assert.equal(canReadTokens({ signed: true, role: 'BA' }), false);
  assert.equal(canReadTokens({ signed: false, role: 'PA' }), false);
});

test('权限范围与最近推送项目展示：区分全项目、存量单项目与归档失效态', () => {
  const allScope = tokenScopeState({ scope: 'all', proj: '' });
  assert.equal(allScope.isAll, true);
  assert.equal(allScope.label, '全项目');

  const legacyScope = tokenScopeState({ proj: 'p1', projName: '悦府物业' });
  assert.equal(legacyScope.isAll, false);
  assert.equal(legacyScope.label, '单项目');
  assert.equal(legacyScope.detail, '悦府物业');

  const archivedLegacy = tokenScopeState({ scope: 'project', proj: 'p2', projName: '旧项目', projArchived: true });
  assert.match(archivedLegacy.detail, /已归档/);

  const neverPushed = tokenLastProjectState({ scope: 'all' });
  assert.equal(neverPushed.text, '未推送');
  assert.equal(neverPushed.stale, false);

  const activeLast = tokenLastProjectState({
    scope: 'all',
    lastProject: 'p1',
    lastProjectName: 'GinSpace 园区版',
    lastProjectValid: true,
    lastPushedAt: '12-24 14:20',
  });
  assert.equal(activeLast.text, 'GinSpace 园区版');
  assert.match(activeLast.sub, /12-24 14:20/);
  assert.equal(activeLast.stale, false);

  const staleLast = tokenLastProjectState({
    scope: 'all',
    lastProject: 'p9',
    lastProjectName: '已归档项目',
    lastProjectValid: false,
    lastProjectArchived: true,
  });
  assert.match(staleLast.text, /已失效/);
  assert.equal(staleLast.stale, true);

  const fixedSingle = tokenLastProjectState({ scope: 'project', proj: 'p1', projName: '悦府物业' });
  assert.equal(fixedSingle.text, '固定：悦府物业');
});