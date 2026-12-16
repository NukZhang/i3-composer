// 版本视图的展示层口径（Gitee #IL2RJH）。
//
// 这组用例只钉口径，不启浏览器：
//   - 同步状态分三句：未接入同步（没绑定）/ 未接入同步但尚未读取 / 某次读取；
//   - 计数判不了时每一格都是「判不了」，并带缺证据原因；
//   - 交付指标的版本筛选说明里，判不了归属的单元要单独计数；
//   - 版本视图不新增一级菜单：入口就在交付指标页里。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  SYNC_NOTE,
  filterStateText,
  sampleVersionText,
  syncStateText,
  versionCount,
  versionFilterOptions,
  versionProgress,
} from '../src/versionView.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('没绑定仓库：明说「未接入同步」并交代缺哪一环', () => {
  const state = syncStateText({ repo: '', synced: false, binding: '项目 p1 还没有绑定仓库，读不到里程碑' });
  assert.equal(state.text, '未接入同步');
  assert.equal(state.synced, false);
  assert.match(state.detail, /还没有绑定仓库/);
});

test('有绑定但没同步过：是「未接入同步（尚未读取）」，不是 0 条', () => {
  const state = syncStateText({ repo: 'space/repo', synced: false });
  assert.equal(state.text, '未接入同步（尚未读取）');
  assert.match(state.detail, /space\/repo/);
  assert.match(state.detail, /不做后台轮询/);
});

test('同步过的数据要写明来自哪次读取', () => {
  const state = syncStateText({ repo: 'space/repo', synced: true, readAt: '2026-12-16T03:40:00Z' });
  assert.equal(state.synced, true);
  assert.match(state.text, /2026-12-16 03:40:00 UTC/);
  assert.match(state.detail, /space\/repo/);
  assert.equal(syncStateText(null).text, '判不了');
});

test('判不了的版本每一格都写判不了，并带服务端给的原因', () => {
  const row = versionCount({ label: '3.0', known: false, unknownReason: '仓库里没有标题为 3.0 的里程碑' });
  assert.equal(row.known, false);
  assert.match(row.reason, /没有标题为 3\.0/);
  for (const cell of row.cells) assert.equal(cell.value, '判不了', cell.label);
});

test('已知的版本按六项计数展示；缺一项也不拿 0 顶替', () => {
  const row = versionCount({ label: '1.0', known: true, total: 9, done: 1, inProgress: 2, notStarted: 6, blocked: 0, cancelled: 1 });
  const byId = Object.fromEntries(row.cells.map((c) => [c.id, c.value]));
  assert.deepEqual(byId, { total: '9', done: '1', inProgress: '2', notStarted: '6', blocked: '0', cancelled: '1' });
  const partial = versionCount({ label: '1.0', known: true, total: 3 });
  assert.equal(partial.cells.find((c) => c.id === 'done').value, '判不了');
  assert.equal(versionProgress({ known: true, total: 0, done: 0 }), '范围内还没有 issue');
  assert.equal(versionProgress({ known: true, total: 4, done: 1 }), '1 / 4');
  assert.equal(versionProgress({ known: false }), '判不了');
});

test('版本筛选只列服务端给的版本，判不了的标注出来而不是消失', () => {
  const options = versionFilterOptions({ versions: [
    { label: '1.0', known: true },
    { label: '3.0', known: false },
  ] });
  assert.deepEqual(options.map((o) => o.value), ['1.0', '3.0']);
  assert.equal(options[1].label, '3.0（判不了）');
  assert.deepEqual(versionFilterOptions(null), []);
});

test('样本的版本归属三种状态分开：判不了 / 未定版本 / 版本号', () => {
  assert.equal(sampleVersionText({}), '判不了');
  assert.equal(sampleVersionText({ versionKnown: true, version: '' }), '未定版本');
  assert.equal(sampleVersionText({ versionKnown: true, version: '2.0' }), '2.0');
  assert.equal(sampleVersionText({ versionKnown: true, version: '1.0 / 2.0' }), '1.0 / 2.0');
  assert.equal(sampleVersionText(null), '判不了');
});

test('筛选说明：没同步时写判不了，同步后写仓库与判不了归属的单元数', () => {
  assert.equal(filterStateText('', null), '全部版本（未筛选）');
  assert.match(filterStateText('1.0', { synced: false, unknownReason: '还没有同步' }), /判不了/);
  const synced = filterStateText('1.0', { synced: true, repo: 'space/repo', skipped: 2 });
  assert.match(synced, /space\/repo/);
  assert.match(synced, /2 个单元判不了归属/);
});

test('版本视图落在交付指标页里，不新建一级菜单', () => {
  const view = readSrc('views/DeliveryMetricsView.vue');
  assert.match(view, /import \{ api \} from '\.\.\/api\.js'/);
  assert.match(view, /api\.versions\(/);
  assert.match(view, /api\.syncVersions\(/);
  // 入口按钮就在这一页，文案固定；同步是显式动作，代码里没有定时器。
  assert.match(view, /同步版本数据/);
  assert.doesNotMatch(view, /setInterval|setTimeout\(.*refresh/);
  const app = readSrc('App.vue');
  assert.doesNotMatch(app, /versionView|VersionView/);
  const sidebar = readSrc('components/Sidebar.vue');
  assert.doesNotMatch(sidebar, /版本视图|roadmap/);
});

test('同步失败显示服务端原文，不吞成「暂无数据」', () => {
  const view = readSrc('views/DeliveryMetricsView.vue');
  assert.match(view, /syncError\.value = e\.message/);
  assert.match(view, /同步失败。\{\{ syncError \}\}/);
  assert.equal(SYNC_NOTE.includes('不做后台轮询'), true);
});