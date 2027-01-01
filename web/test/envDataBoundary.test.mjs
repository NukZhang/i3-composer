import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  DEFAULT_DATA_BOUNDARIES,
  normalizeDataScope,
  resolveDataBoundary,
} from '../src/envDataBoundary.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('normalizeDataScope：规范化 test / SIT 与其他环境标识', () => {
  assert.equal(normalizeDataScope(''), 'test');
  assert.equal(normalizeDataScope('test'), 'test');
  assert.equal(normalizeDataScope('TEST'), 'test');
  assert.equal(normalizeDataScope('sit'), 'SIT');
  assert.equal(normalizeDataScope('SIT'), 'SIT');
  assert.equal(normalizeDataScope('uat'), 'UAT');
});

test('resolveDataBoundary：验证环境（test）与 SIT 环境边界元信息清晰隔离', () => {
  const testInfo = resolveDataBoundary({ env: 'test', origin: 'http://u-1234567890ab.pbc.localhost:8080' });
  assert.equal(testInfo.scope, 'test');
  assert.equal(testInfo.tone, 'test');
  assert.equal(testInfo.isolatedFrom, 'SIT');
  assert.equal(testInfo.preservesAcrossDeploy, true);
  assert.equal(testInfo.stableOrigin, true);
  assert.equal(testInfo.origin, 'http://u-1234567890ab.pbc.localhost:8080');
  assert.match(testInfo.summary, /本机持久化数据/);
  assert.match(testInfo.summary, /浏览器会话/);
  assert.match(testInfo.summary, /SIT/);

  const sitInfo = resolveDataBoundary({ env: 'SIT', remoteProvider: 'ssh' });
  assert.equal(sitInfo.scope, 'SIT');
  assert.equal(sitInfo.tone, 'sit');
  assert.equal(sitInfo.isolatedFrom, 'test');
  assert.equal(sitInfo.preservesAcrossDeploy, true);
  assert.match(sitInfo.badge, /远端 SIT/);
  assert.match(sitInfo.summary, /独立持久化数据卷\/数据库/);
  assert.match(sitInfo.summary, /滚动快照/);
  assert.match(sitInfo.summary, /不共享本地验证环境数据/);

  // 后端返回自定义 dataBoundary 时优先采用服务端字段。
  const fromBackend = resolveDataBoundary({
    env: 'test',
    boundary: {
      ...DEFAULT_DATA_BOUNDARIES.test,
      storageBackend: '自定义本机目录',
      summary: '服务端自定义边界说明',
    },
    origin: ' http://u-abcdef123456.pbc.localhost:8188 ',
  });
  assert.equal(fromBackend.storageBackend, '自定义本机目录');
  assert.equal(fromBackend.summary, '服务端自定义边界说明');
  assert.equal(fromBackend.origin, 'http://u-abcdef123456.pbc.localhost:8188');
});

test('VerifyView / BuildView / OrchView 显式挂载数据隔离边界提示且符合主题与防溢出不变量（#IL2A1G）', () => {
  const noticeVue = readSrc('components/EnvDataBoundaryNotice.vue');
  const verifyVue = readSrc('views/VerifyView.vue');
  const buildVue = readSrc('views/BuildView.vue');
  const orchVue = readSrc('views/OrchView.vue');

  // 组件使用主题变量兼容亮/暗色模式，且约束横向防溢出。
  assert.match(noticeVue, /data-testid="env-data-boundary"/);
  assert.match(noticeVue, /--bg-info-soft/);
  assert.match(noticeVue, /--line-info/);
  assert.match(noticeVue, /--bg-ok-soft/);
  assert.match(noticeVue, /--line-ok/);
  assert.match(noticeVue, /max-width:\s*100%/);
  assert.match(noticeVue, /min-width:\s*0/);
  assert.match(noticeVue, /overflow-wrap:\s*anywhere/);

  // VerifyView 绑定后端 dataBoundary 与稳定预览域 origin。
  assert.match(verifyVue, /import EnvDataBoundaryNotice from '\.\.\/components\/EnvDataBoundaryNotice\.vue'/);
  assert.match(verifyVue, /<EnvDataBoundaryNotice[\s\S]*?:boundary="testApp\?\.dataBoundary \|\| null"[\s\S]*?:origin="testApp\?\.origin \|\| ''"/);

  // BuildView 启动预览页展示数据边界，未启动实例时不伪造 http:// 预览域，且通用 PBC 提供真实 testApp 启停卡片（#IL7LQF）。
  assert.match(buildVue, /import EnvDataBoundaryNotice from '\.\.\/components\/EnvDataBoundaryNotice\.vue'/);
  assert.match(buildVue, /<EnvDataBoundaryNotice[\s\S]*?:origin="reportState\?\.testApp\?\.url \? \(reportState\.testApp\.origin \|\| ''\) : ''"/);
  assert.match(buildVue, /data-testid="pbc-preview-card"/);
  assert.match(buildVue, /data-testid="pbc-preview-start"/);
  assert.match(buildVue, /data-testid="pbc-preview-open"/);
  assert.match(buildVue, /data-testid="pbc-preview-stop"/);

  // OrchView 展示 SIT 数据边界，且采用响应式防溢出网格以适配 Super Agent 抽屉。
  assert.match(orchVue, /import EnvDataBoundaryNotice from '\.\.\/components\/EnvDataBoundaryNotice\.vue'/);
  assert.match(orchVue, /<EnvDataBoundaryNotice[\s\S]*?:env="env"[\s\S]*?:remote-provider="selectedRemoteProvider"/);
  assert.match(orchVue, /class="orch-release-grid"\s*:class="\{\s*'drawer-open':\s*S\.agentDrawerOpen\s*\}"/);
  assert.match(orchVue, /\.orch-release-grid\s*\{[^}]*minmax\(0,\s*1fr\)/s);
  assert.match(orchVue, /\.orch-release-grid\.drawer-open\s*\{[^}]*minmax\(0,\s*1fr\)/s);
  assert.doesNotMatch(orchVue, /:global\([^)]+\)\s+\./);
});
