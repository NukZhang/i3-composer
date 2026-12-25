// MCP 接入展示层纯函数单测（Gitee #IL367H / #IL5Q0M / #IL5RGN）。
// 运行：node --test web/test/mcpAccess.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  DEFAULT_MCP_LOCAL_BASE_URL,
  DEFAULT_MCP_TEST_BASE_URL,
  MCP_QUICKSTART_FILENAME,
  buildMcpEnvironments,
  canManageTokens,
  canReadTokens,
  configSnippet,
  fetchMcpQuickstart,
  mcpQuickstartDownloadUrl,
  mcpQuickstartUrl,
  renderQuickstartMarkdown,
  resolveDefaultMcpEnv,
  selectedMcpEnv,
  tokenLastProjectState,
  tokenPlainOnce,
  tokenRowState,
  tokenScopeState,
} from '../src/mcpAccess.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('分环境预设：默认提供本地/测试环境/生产环境（未配置生产地址时待定），且路径遵循 mcpPath', () => {
  const envs = buildMcpEnvironments({ mcpPath: '/mcp' });
  assert.equal(envs.length, 3);
  assert.deepEqual(envs[0], {
    key: 'local',
    label: '本地',
    baseUrl: DEFAULT_MCP_LOCAL_BASE_URL,
    endpoint: 'http://127.0.0.1:8080/mcp',
    configured: true,
  });
  assert.deepEqual(envs[1], {
    key: 'test',
    label: '测试环境',
    baseUrl: DEFAULT_MCP_TEST_BASE_URL,
    endpoint: 'http://58.87.67.254:8080/mcp',
    configured: true,
  });
  assert.deepEqual(envs[2], {
    key: 'prod',
    label: '生产环境',
    baseUrl: '',
    endpoint: '',
    configured: false,
  });

  const customPath = buildMcpEnvironments({ mcpPath: '/api/v1/mcp', publicUrl: 'https://i3.acme.com/' });
  assert.equal(customPath[0].endpoint, 'http://127.0.0.1:8080/api/v1/mcp');
  assert.equal(customPath[1].endpoint, 'http://58.87.67.254:8080/api/v1/mcp');
  assert.equal(customPath[2].configured, true);
  assert.equal(customPath[2].baseUrl, 'https://i3.acme.com');
  assert.equal(customPath[2].endpoint, 'https://i3.acme.com/api/v1/mcp');
});

test('分环境预设：服务端显式配置本地或测试地址时不误填生产环境', () => {
  for (const nonProd of ['http://127.0.0.1:8080', 'http://localhost:8080', 'http://58.87.67.254:8080']) {
    const envs = buildMcpEnvironments({ publicUrl: nonProd, mcpPath: '/mcp' });
    assert.equal(envs[2].configured, false, `${nonProd} 不应填为生产环境`);
    assert.equal(envs[2].endpoint, '');
  }
});

test('智能默认环境选中：按当前访问地址匹配本地/测试/生产，兜底回落本地', () => {
  const envsNoProd = buildMcpEnvironments({ mcpPath: '/mcp' });
  assert.equal(resolveDefaultMcpEnv(envsNoProd, { hostname: '127.0.0.1', origin: 'http://127.0.0.1:8080' }), 'local');
  assert.equal(resolveDefaultMcpEnv(envsNoProd, { hostname: 'localhost', origin: 'http://localhost:8080' }), 'local');
  assert.equal(resolveDefaultMcpEnv(envsNoProd, { hostname: '58.87.67.254', origin: 'http://58.87.67.254:8080' }), 'test');
  assert.equal(resolveDefaultMcpEnv(envsNoProd, { hostname: 'unknown.internal', origin: 'http://unknown.internal:8080' }), 'local');

  const envsWithProd = buildMcpEnvironments({ publicUrl: 'https://i3.acme.com', mcpPath: '/mcp' });
  assert.equal(resolveDefaultMcpEnv(envsWithProd, { hostname: 'i3.acme.com', origin: 'https://i3.acme.com' }), 'prod');
  assert.equal(resolveDefaultMcpEnv(envsWithProd, { hostname: '127.0.0.1', origin: 'http://127.0.0.1:8080' }), 'local');
  assert.equal(resolveDefaultMcpEnv(envsWithProd, { hostname: '58.87.67.254', origin: 'http://58.87.67.254:8080' }), 'test');

  assert.equal(selectedMcpEnv(envsNoProd, 'test').endpoint, 'http://58.87.67.254:8080/mcp');
  assert.equal(selectedMcpEnv(envsNoProd, 'missing').key, 'local');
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

test('明文只给一次：极简提示且无冗余唠叨', () => {
  const created = tokenPlainOnce({ token: 'i3mcp_abc', mask: 'i3mc****bc', rotated: false });
  assert.equal(created.token, 'i3mcp_abc');
  assert.equal(created.text, '仅显示一次，请立即复制');
  assert.equal('hint' in created, false);

  const rotated = tokenPlainOnce({ token: 'i3mcp_new', mask: 'i3mc****ew', rotated: true });
  assert.match(rotated.text, /已轮换/);
  assert.match(rotated.text, /旧令牌立即失效/);
  assert.match(rotated.text, /仅显示一次/);

  assert.equal(tokenPlainOnce({}), null, '没有明文时不给出提示');
});

test('配置片段：可用环境输出真实完整地址与对象格式 headers，待定环境返回空串', () => {
  const localSnippet = JSON.parse(configSnippet({ endpoint: 'http://127.0.0.1:8080/mcp', token: 'i3mcp_abc' }));
  assert.equal(localSnippet.mcpServers.jincheng.type, 'http');
  assert.equal(localSnippet.mcpServers.jincheng.url, 'http://127.0.0.1:8080/mcp');
  assert.equal(Array.isArray(localSnippet.mcpServers.jincheng.headers), false, 'WorkBuddy 运行时要求 headers 为键值对象而非数组');
  assert.deepEqual(localSnippet.mcpServers.jincheng.headers, {
    Authorization: 'Bearer i3mcp_abc',
  });

  const testSnippet = JSON.parse(configSnippet({ endpoint: 'http://58.87.67.254:8080/mcp' }));
  assert.equal(testSnippet.mcpServers.jincheng.url, 'http://58.87.67.254:8080/mcp');
  assert.equal(testSnippet.mcpServers.jincheng.headers.Authorization, 'Bearer <MCP 访问令牌>');

  const pendingSnippet = configSnippet({ endpoint: '' });
  assert.equal(pendingSnippet, '', '未配置环境地址时不得输出无效占位符片段');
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

  const unitPushed = tokenLastProjectState({
    scope: 'all',
    lastProject: 'p1',
    lastProjectName: 'GinSpace 园区版',
    lastProjectValid: true,
    lastUnit: 'dev-pbc',
    lastUnitName: '设备与物联域',
    lastUnitValid: true,
    lastArtifact: 'prd',
    lastPushedAt: '12-25 09:20',
  });
  assert.equal(unitPushed.text, 'GinSpace 园区版');
  assert.equal(unitPushed.sub, 'PRD · 设备与物联域 · 12-25 09:20');
  assert.equal(unitPushed.stale, false);

  const unitRemoved = tokenLastProjectState({
    scope: 'all',
    lastProject: 'p1',
    lastProjectName: 'GinSpace 园区版',
    lastProjectValid: true,
    lastUnit: 'old-pbc',
    lastUnitName: '已作废域',
    lastUnitValid: false,
    lastArtifact: 'at',
  });
  assert.equal(unitRemoved.sub, 'AT · 已作废域（已移除）');
  assert.equal(unitRemoved.stale, true);

  const singleWithUnit = tokenLastProjectState({
    scope: 'project',
    proj: 'p1',
    projName: '悦府物业',
    lastUnit: 'fee',
    lastUnitName: '收费中心',
    lastUnitValid: true,
    lastArtifact: 'at',
    lastPushedAt: '12-25 09:30',
  });
  assert.equal(singleWithUnit.text, '固定：悦府物业');
  assert.equal(singleWithUnit.sub, 'AT · 收费中心 · 12-25 09:30');

  const protoPushed = tokenLastProjectState({
    scope: 'all',
    lastProject: 'p1',
    lastProjectName: 'GinSpace 园区版',
    lastProjectValid: true,
    lastUnit: 'pbc-03',
    lastUnitName: '能碳管理域',
    lastUnitValid: true,
    lastArtifact: 'proto',
    lastPushedAt: '12-25 14:00',
  });
  assert.equal(protoPushed.text, 'GinSpace 园区版');
  assert.equal(protoPushed.sub, '原型 · 能碳管理域 · 12-25 14:00');
  assert.equal(protoPushed.stale, false);
});

test('McpAccess.vue 精简文案与分环境交互不变量（#IL5RGN）', () => {
  const vue = readSrc('components/McpAccess.vue');
  // 去掉冗长解释与技术废话
  assert.doesNotMatch(vue, /JSON-RPC 2\.0 over HTTP POST/);
  assert.doesNotMatch(vue, /未配置对外地址/);
  assert.doesNotMatch(vue, /I3_PUBLIC_URL/);
  assert.doesNotMatch(vue, /不要照着屏幕抄/);
  assert.doesNotMatch(vue, /不要求客户机开入向端口/);
  assert.doesNotMatch(vue, /默认签发全项目令牌，明文只在生成那一刻出现一次/);
  // 保留分环境切换、待定标示与核心操作锚点
  assert.match(vue, /data-mcp-env-bar/);
  assert.match(vue, /:data-mcp-env="env\.key"/);
  assert.match(vue, /data-mcp-endpoint-pending/);
  assert.match(vue, /data-mcp-snippet/);
  assert.match(vue, /data-mcp-snippet-pending/);
  assert.match(vue, /data-mcp-download-skills/);
  assert.match(vue, /下载 Skill 套件/);
  assert.match(vue, /data-mcp-open-quickstart/);
  assert.match(vue, /快速开始指南/);
  assert.match(vue, /McpQuickstartModal/);
  assert.match(vue, /复制配置/);

  const modal = readSrc('components/McpQuickstartModal.vue');
  assert.match(modal, /data-mcp-quickstart-modal/);
  assert.match(modal, /data-mcp-quickstart-copy/);
  assert.match(modal, /data-mcp-quickstart-download/);
  assert.match(modal, /data-mcp-quickstart-close/);
  assert.match(modal, /下载文档 \(\.md\)/);
  assert.match(modal, /复制全文/);
});

test('快速开始指南：URL 构造、拉取封装与安全 Markdown 渲染（#IL5XXG）', async () => {
  assert.equal(MCP_QUICKSTART_FILENAME, 'jincheng-workbuddy-quickstart.md');
  assert.equal(mcpQuickstartUrl(), '/api/integrations/mcp/quickstart');
  assert.equal(mcpQuickstartUrl({ download: true }), '/api/integrations/mcp/quickstart?download=1');
  assert.equal(mcpQuickstartDownloadUrl(), '/api/integrations/mcp/quickstart?download=1');

  let calledUrl = '';
  const fetched = await fetchMcpQuickstart({
    fetchImpl: async (url) => {
      calledUrl = url;
      return { ok: true, status: 200, text: async () => '# 指南\n\n正文' };
    },
  });
  assert.equal(calledUrl, '/api/integrations/mcp/quickstart');
  assert.equal(fetched, '# 指南\n\n正文');

  await assert.rejects(
    () => fetchMcpQuickstart({
      fetchImpl: async () => ({
        ok: false,
        status: 500,
        text: async () => JSON.stringify({ error: '服务暂不可用' }),
      }),
    }),
    /服务暂不可用/,
  );

  // 即使遇到 GitHub 风格 [!TIP] / [!IMPORTANT] / [!NOTE]，渲染器也必须转成友好提示块而非裸字面量。
  const calloutHtml = renderQuickstartMarkdown(
    '> [!TIP]\n> 第一条提示\n\n> [!IMPORTANT]\n> 令牌仅显示一次\n\n> [!NOTE]\n> - 说明一\n> - 说明二',
  );
  assert.doesNotMatch(calloutHtml, /\[!(?:TIP|IMPORTANT|NOTE)\]/);
  assert.match(calloutHtml, /md-callout-tip/);
  assert.match(calloutHtml, /md-callout-important/);
  assert.match(calloutHtml, /md-callout-note/);
  assert.match(calloutHtml, /<ul><li>说明一<\/li><li>说明二<\/li><\/ul>/);

  // 真实仓库文档渲染结果不得裸露 [!TIP] 或 Mermaid 源码，且具备标题、表格、代码块与有序列表。
  const repoDoc = fs.readFileSync(path.resolve(__dirname, '../../docs/WORKBUDDY_QUICKSTART.md'), 'utf8');
  const html = renderQuickstartMarkdown(repoDoc);
  assert.doesNotMatch(html, /\[!(?:TIP|IMPORTANT|NOTE|WARNING)\]/);
  assert.doesNotMatch(html, /flowchart LR/);
  assert.doesNotMatch(html, /```mermaid/);
  assert.match(html, /<h1>WorkBuddy × 锦程（i3 Composer）快速开始指南<\/h1>/);
  assert.match(html, /<ol><li>/);
  assert.match(html, /<div class="md-table-wrap"><table>/);
  assert.match(html, /<pre><code>/);
  assert.match(html, /<hr>/);
  assert.match(html, /md-callout-tip/);
  assert.match(html, /md-callout-important/);
  assert.match(html, /md-callout-note/);
});
