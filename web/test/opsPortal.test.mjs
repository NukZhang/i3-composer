// 运营入口展示层与路由/门禁单测（Gitee #IL2RJ6）。
// 运行：node --test web/test/opsPortal.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  OPS_AUDIT_FILTERS,
  advanceProdGateState,
  auditCategoryMeta,
  buildOrchTargetForUnit,
  diffRoleActs,
  envRowDisplay,
  filterAuditRecords,
  filterPPCUnits,
  groupActCatalog,
  itsmPlaceholderState,
  ppcRuntimeDisplay,
  ppcStateDisplay,
  prodReleaseGateState,
} from '../src/opsPortal.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('PPC 单元发布态与运行态：已上线 / 待发布 / 有依赖未上线 / 判不了，缺证据不判绿', () => {
  assert.deepEqual(ppcStateDisplay({ releaseState: 'online', releaseStateText: '已上线' }), {
    text: '已上线', tone: 't-ok', state: 'online',
  });
  assert.deepEqual(ppcStateDisplay({ releaseState: 'pending', releaseStateText: '待发布' }), {
    text: '待发布', tone: 't-info', state: 'pending',
  });
  assert.deepEqual(ppcStateDisplay({ releaseState: 'blocked_dep', releaseStateText: '有依赖未上线' }), {
    text: '有依赖未上线', tone: 't-warn', state: 'blocked_dep',
  });
  const unknownState = ppcStateDisplay(null);
  assert.equal(unknownState.text, '判不了');
  assert.notEqual(unknownState.tone, 't-ok');

  assert.equal(ppcRuntimeDisplay({ runtimeHealth: 'ok' }).tone, 't-ok');
  assert.equal(ppcRuntimeDisplay({ runtimeHealth: 'dead', runtimeReason: '进程退出' }).tone, 't-err');
  const unknownRt = ppcRuntimeDisplay({ runtimeHealth: 'unknown', runtimeReason: '执行侧未接入' });
  assert.equal(unknownRt.text, '判不了');
  assert.notEqual(unknownRt.tone, 't-ok');
  assert.match(unknownRt.reason, /执行侧未接入/);
});

test('各环境发布概况：缺失证据或未知健康显式标「判不了」，绝不判绿', () => {
  const empty = envRowDisplay({ env: '生产', health: 'unknown', reason: '账本里这个环境没有发布批次' });
  assert.equal(empty.healthText, '判不了');
  assert.notEqual(empty.healthTone, 't-ok');
  assert.match(empty.reason, /没有发布批次/);
  assert.equal(empty.statusText, '未发布');

  const ok = envRowDisplay({ env: 'SIT', health: 'ok', status: 'active', batchId: 'REL-1' });
  assert.equal(ok.healthText, '在线');
  assert.equal(ok.healthTone, 't-ok');

  const missing = envRowDisplay(null);
  assert.equal(missing.healthText, '判不了');
  assert.notEqual(missing.healthTone, 't-ok');
});

test('高风险生产发布门禁：非生产放行，生产未授权禁用并写明原因，已授权放行', () => {
  assert.equal(prodReleaseGateState('SIT', { allowed: false, reason: '无权' }).blocked, false);
  assert.equal(prodReleaseGateState('UAT', null).blocked, false);

  const blocked = prodReleaseGateState('生产', {
    allowed: false,
    reason: '生产发布需要单独授权：当前角色 BA 未获得本项目生产发布授权',
  });
  assert.equal(blocked.blocked, true);
  assert.match(blocked.reason, /单独授权/);

  const fallbackBlocked = prodReleaseGateState('生产', null);
  assert.equal(fallbackBlocked.blocked, true);
  assert.match(fallbackBlocked.reason, /单独授权/);

  const allowed = prodReleaseGateState('生产', {
    allowed: true, scope: 'project', target: '角色 DA', grantBy: 'SA',
  });
  assert.equal(allowed.blocked, false);
  assert.match(allowed.grantSummary, /已获得生产发布单独授权/);
  assert.match(allowed.grantSummary, /角色 DA/);

  // 晋级到生产遵循同一门禁
  assert.equal(advanceProdGateState('预发', { allowed: false }).blocked, false);
  assert.equal(advanceProdGateState('生产', { allowed: false, reason: '未授权' }).blocked, true);
  assert.equal(advanceProdGateState('生产', { allowed: true }).blocked, false);
});

test('PPC 单元跳转现有发布编排页（不另建发布页）', () => {
  assert.deepEqual(buildOrchTargetForUnit('p1', { id: 'fee', name: '收费缴费' }), {
    projId: 'p1', pbcId: 'fee', view: 'orch',
  });
  assert.deepEqual(buildOrchTargetForUnit('p1', null), {
    projId: 'p1', pbcId: '', view: 'orch',
  });
});

test('权限矩阵分组、差异计算与审计筛选', () => {
  const { groups, highRisk } = groupActCatalog([
    { act: 'view', label: '查看', group: '基础访问', highRisk: false },
    { act: 'tag', label: '打标', group: '交付与发布', highRisk: false },
    { act: 'prodRelease', label: '生产发布', group: '高风险动作', highRisk: true },
  ]);
  assert.equal(groups.length, 2);
  assert.equal(highRisk.length, 1);
  assert.equal(highRisk[0].act, 'prodRelease');
  assert.ok(!groups.some((g) => g.items.some((i) => i.act === 'prodRelease')));

  assert.deepEqual(diffRoleActs(['view', 'brd'], ['view', 'tag']), {
    added: ['tag'], removed: ['brd'], changed: true,
  });
  assert.deepEqual(diffRoleActs(['view'], ['view']), {
    added: [], removed: [], changed: false,
  });

  const audits = [
    { id: '1', category: 'permission' },
    { id: '2', category: 'prod_release' },
    { id: '3', category: 'member' },
    { id: '4', category: 'integration' },
    { id: '5', category: 'project_config' },
    { id: '6', category: 'worker_config' },
  ];
  assert.equal(OPS_AUDIT_FILTERS.length, 5);
  assert.equal(filterAuditRecords(audits, 'all').length, 6);
  assert.equal(filterAuditRecords(audits, 'auth').length, 2);
  assert.equal(filterAuditRecords(audits, 'member').length, 1);
  assert.equal(filterAuditRecords(audits, 'integration').length, 1);
  assert.equal(filterAuditRecords(audits, 'project').length, 2);
  assert.equal(auditCategoryMeta('prod_release').label, '生产发布授权');

  const ppc = [
    { id: 'a', releaseState: 'online' },
    { id: 'b', releaseState: 'pending' },
    { id: 'c', releaseState: 'blocked_dep' },
  ];
  assert.equal(filterPPCUnits(ppc, 'all').length, 3);
  assert.equal(filterPPCUnits(ppc, 'blocked_dep').length, 1);
});

test('ITSM 预留位置显式标注「未实现」，无半截可操作按钮', () => {
  const placeholder = itsmPlaceholderState(null);
  assert.equal(placeholder.implemented, false);
  assert.equal(placeholder.statusText, '未实现');
  assert.ok(placeholder.reservedModules.length >= 4);
  for (const m of placeholder.reservedModules) {
    assert.equal(m.status, '未实现');
  }

  // 源码级防退化校验：OpsView 的 ITSM 区块内不允许出现任何 <button> 或 <a> 可点击假入口。
  const opsView = readSrc('views/OpsView.vue');
  const itsmSection = opsView.slice(opsView.indexOf('data-testid="ops-itsm-placeholder"'));
  assert.ok(itsmSection.length > 0, 'OpsView 缺少 ITSM 预留区块');
  assert.match(itsmSection, /data-testid="ops-itsm-status"/);
  assert.doesNotMatch(itsmSection, /<button\b|<a\b|<form\b|<input\b/i, 'ITSM 预留区块不得包含半截可交互按钮或表单');
});

test('侧栏、顶栏与路由已解锁「运营」模块，且编排页接入生产发布门禁', () => {
  const sidebar = readSrc('components/Sidebar.vue');
  assert.doesNotMatch(sidebar, /grayModule\('运营'\)/, '侧栏运营不应再被 grayModule 锁死');
  assert.match(sidebar, /go\('ops'\)[\s\S]*?运营/);

  const app = readSrc('App.vue');
  assert.doesNotMatch(app, /grayModule\('运营'\)/, '顶栏运营不应再被 grayModule 锁死');
  assert.match(app, /ops:\s*OpsView/);
  assert.match(app, /S\.view = 'ops'[^>]*>运营</);

  const store = readSrc('store.js');
  assert.match(store, /ops:\s*'ops'/);
  assert.match(store, /ops:\s*'运营'/);

  const opsView = readSrc('views/OpsView.vue');
  for (const id of [
    'ops-release-overview',
    'ops-ppc-units',
    'ops-permissions',
    'ops-prod-release-auth',
    'ops-role-matrix',
    'ops-permission-history',
    'ops-config-audits',
    'ops-itsm-placeholder',
  ]) {
    assert.ok(opsView.includes(`data-testid="${id}"`), `OpsView 缺少区块 ${id}`);
  }

  const orchView = readSrc('views/OrchView.vue');
  assert.match(orchView, /prodGate\.blocked/);
  assert.match(orchView, /data-testid="orch-prod-auth-blocked"/);
  assert.match(orchView, /advanceProdGate\(b\)\.blocked/);
  assert.match(orchView, /data-testid="advance-prod-blocked-reason"/);
});
