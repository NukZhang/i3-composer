// 从连接器拉 BRD 的展示层纯函数单测（Gitee #IL2RJ7）。
// 运行：node --test web/test/connectorPull.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { brdPullCanRun, pullKindLabel, pullResult } from '../src/connectorPull.js';

test('拉取成功：说明新增了哪一版、来源与外部 id/版本', () => {
  const out = pullResult({
    v: 'v0.2', source: 'WorkBuddy',
    external: { id: 'brd-1', version: '7', updatedAt: '2026-12-15T10:00:00Z' },
  });
  assert.equal(out.tone, 't-ok');
  assert.match(out.text, /已从WorkBuddy拉取，新增草稿 v0\.2/);
  assert.match(out.detail, /brd-1/);
  assert.match(out.detail, /版本 7/);
  assert.match(out.detail, /2026-12-15T10:00:00Z/);
});

test('幂等：同外部版本再拉时写「已是最新，未新增」，不说成新增也不说成失败', () => {
  const out = pullResult({
    unchanged: true, v: 'v0.2', source: 'WorkBuddy',
    external: { id: 'brd-1', version: '7' },
  });
  assert.equal(out.text, '已是最新，未新增');
  assert.equal(out.tone, 't-gray');
  assert.match(out.detail, /本地 v0\.2/);
});

test('冲突：点名当前本地版本，并写明未覆盖', () => {
  const out = pullResult({
    conflict: true, localVersion: 'v0.3', localExternal: { version: '8' },
    external: { id: 'brd-1', version: '7' },
  });
  assert.equal(out.tone, 't-err');
  assert.match(out.text, /未覆盖/);
  assert.match(out.detail, /v0\.3/);
  assert.match(out.detail, /本次拉取是 7/);
});

test('失败分类：逐项有中文标签，认不出的说「未分类」而不是猜成网络问题', () => {
  assert.match(pullKindLabel('unauthorized'), /凭据/);
  assert.match(pullKindLabel('notfound'), /不存在/);
  assert.match(pullKindLabel('timeout'), /超时/);
  assert.match(pullKindLabel('not_utf8'), /UTF-8/);
  assert.match(pullKindLabel('empty'), /为空/);
  assert.equal(pullKindLabel('weird'), '未分类的失败');
});

test('拉取入口的启用条件：需要签名会话、项目、连接器与非空文档标识', () => {
  assert.equal(brdPullCanRun({ canRead: true, project: 'p', connectorId: 'c', documentId: 'd' }), true);
  assert.equal(brdPullCanRun({ canRead: true, project: 'p', connectorId: 'c', documentId: '  ' }), false);
  assert.equal(brdPullCanRun({ canRead: false, project: 'p', connectorId: 'c', documentId: 'd' }), false);
  assert.equal(brdPullCanRun({ canRead: true, project: 'p', connectorId: '', documentId: 'd' }), false);
  assert.equal(brdPullCanRun({ canRead: true, project: 'p', connectorId: 'c', documentId: 'd', busy: true }), false);
});