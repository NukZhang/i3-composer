// 问题跟踪：缺陷 / Issue 的待办归口与来源筛选口径（Gitee #IL2RJ4）。
//
// 这组用例只钉口径，不启浏览器：
//   - 「我的待办」按归口算：验收修复项、来源 issue 的指派、无人认领各说各的；
//   - 来源已关闭的条目仍可见，但不是等人的待办；
//   - 需求池来源列的筛选按来源与同步状态，不按文案猜。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  ISSUE_SOURCE_FILTERS,
  myTodoOf,
  sourceFilterMatches,
  sourceLabel,
  sourceStateLabel,
  todoKindOf,
} from '../src/store.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

const item = (overrides = {}) => ({
  id: 'US-07',
  pbc: 'fee',
  t: '修复：金额不对',
  st: 'todo',
  run: 'idea',
  owner: 'DA',
  source: null,
  repair: null,
  ...overrides,
});

test('修复项进提缺陷的人的待办，并写明修完重验哪一条', () => {
  const it = item({ repair: { defect: 'BUG-118', check: 'AT-01' } });
  assert.equal(todoKindOf(it), 'defect');
  assert.match(myTodoOf(it).note, /BUG-118/);
  assert.match(myTodoOf(it).note, /AT-01/);
});

test('来源 issue 指派了谁，这条就进谁的待办；指派为空时归负责方', () => {
  const assigned = item({ source: { kind: 'issue', number: '42', state: 'open', assignees: ['BA'] } });
  assert.equal(todoKindOf(assigned), 'assignee');
  assert.equal(myTodoOf(assigned).assignee, 'BA');

  const unassigned = item({ source: { kind: 'issue', number: '42', state: 'open', assignees: [] } });
  assert.equal(todoKindOf(unassigned), 'issue');
  assert.equal(myTodoOf(unassigned).assignee, '');
});

test('来源已关闭：仍可见，但不是等人的待办，也不撤交付历史', () => {
  const closed = item({ run: 'published', tag: '1.0.2', st: 'done', source: { kind: 'issue', number: '42', state: 'closed' } });
  assert.equal(sourceStateLabel(closed.source), '来源已关闭');
  // 已发布 + 来源关闭：不进我的待办（两侧都不在等）；归口回到工作项负责方，
  // 不再冒充「有人要处理这条 issue」。
  assert.equal(todoKindOf(closed), 'owner');
  assert.equal(myTodoOf(closed).pending, false);
  assert.equal(closed.tag, '1.0.2');
});

test('没有负责方的工作项归「无人认领」，不当成某个人的待办', () => {
  const it = item({ owner: '—' });
  assert.equal(todoKindOf(it), 'unowned');
  assert.equal(myTodoOf(it).owner, '—');
});

test('已收口的档（待打 tag / 已验 / 已发布）不算我的待办', () => {
  for (const run of ['waiting', 'verified', 'tagged', 'published']) {
    assert.equal(myTodoOf(item({ run })).pending, false, run);
  }
  assert.equal(myTodoOf(item({ run: 'running' })).pending, true);
});

test('需求池来源列：i3 本机 / GitLab / GitHub 各自可辨认，关闭单独说', () => {
  assert.equal(sourceLabel(null), 'Ginloop 内创建');
  assert.equal(sourceLabel({ kind: 'issue', provider: 'gitlab', number: '42', url: 'https://x/-/issues/42' }), '#42');
  assert.equal(sourceLabel({ kind: 'issue', provider: 'github', number: '7', url: 'https://x/issues/7' }), '#7');
  assert.equal(sourceStateLabel({ kind: 'issue', provider: 'gitlab', state: 'closed' }), '来源已关闭');
  assert.equal(sourceStateLabel({ kind: 'issue', provider: 'gitlab', state: 'open' }), '');
});

test('来源筛选：只看仓库来源 / 只看本机 / 只看已关闭，彼此独立且可叠加', () => {
  const issue = { kind: 'issue', provider: 'gitlab', number: '1', state: 'open' };
  const closed = { kind: 'issue', provider: 'github', number: '2', state: 'closed' };
  const local = null;

  assert.deepEqual(ISSUE_SOURCE_FILTERS.map((f) => f.key), ['all', 'issue', 'i3', 'closed']);
  assert.ok(sourceFilterMatches(issue, 'issue'));
  assert.ok(sourceFilterMatches(closed, 'issue'));
  assert.ok(!sourceFilterMatches(local, 'issue'));
  assert.ok(sourceFilterMatches(local, 'i3'));
  assert.ok(sourceFilterMatches(closed, 'closed'));
  assert.ok(!sourceFilterMatches(issue, 'closed'));
  assert.ok(sourceFilterMatches(local, 'all'));
});
// 落位（Gitee #IL2RJ4 主人确认）：不新建「问题跟踪」页面、不新增菜单。
// 统一视角只落在两处现有视图上——这里用源码断言把落位钉住，防止后续被改成新页面。
test('需求池来源列按来源筛选，且不新增菜单或页面', () => {
  const projects = readSrc('views/ProjectsView.vue');
  assert.match(projects, /ISSUE_SOURCE_FILTERS/);
  assert.match(projects, /sourceFilterMatches\(x\.source, sourceFilter\.value\)/);
  assert.match(projects, /data-testid="'pool-source-' \+ x\.id"/);
  // 不出现独立的「问题跟踪」入口
  const app = readSrc('App.vue');
  const store = readSrc('store.js');
  assert.ok(!/问题跟踪/.test(app), '不应新增「问题跟踪」页面');
  assert.ok(!/issue.?tracking.?view|tracking:/.test(store), '不应新增问题跟踪视图');
});

test('工作台「我的待办」标出来源与归口，不另开列表', () => {
  const home = readSrc('views/HomeView.vue');
  assert.match(home, /todoKindOfItem/);
  assert.match(home, /todo-source-link/);
  const store = readSrc('store.js');
  assert.match(store, /if \(todo\.for === 'assignee'\)/);
});

// 需求池来源列的筛选是「组件里对服务端来源摘要做过滤」，这里把同一套判据在
// 一组行上跑一遍：换筛选只改可见行，不改行的来源结论。
test('需求池来源列筛选：切换筛选只改可见行，行上的来源结论不变', () => {
  const rows = [
    { id: 'US-01', source: { kind: 'issue', provider: 'gitlab', repo: 'g/p', number: '11', state: 'open' } },
    { id: 'US-02', source: { kind: 'issue', provider: 'github', repo: 'o/r', number: '7', state: 'closed' } },
    { id: 'US-03', source: null },
    { id: 'US-04', source: { kind: 'issue', provider: 'gitlab', repo: 'g/p', number: '12', state: 'closed' } },
  ];
  const visible = (key) => rows.filter((x) => sourceFilterMatches(x.source, key)).map((x) => x.id);
  assert.deepEqual(visible('all'), ['US-01', 'US-02', 'US-03', 'US-04']);
  assert.deepEqual(visible('issue'), ['US-01', 'US-02', 'US-04']);
  assert.deepEqual(visible('i3'), ['US-03']);
  assert.deepEqual(visible('closed'), ['US-02', 'US-04']);
  // 行上的来源结论与筛选无关：筛到「仓库 Issue」时本机那条只是不显示，不是变成仓库来源。
  assert.equal(sourceLabel(rows[2].source), 'Ginloop 内创建');
  assert.equal(sourceStateLabel(rows[1].source), '来源已关闭');
});

test('来源列组件写明提供方，并沿用来源摘要里的链接与关闭状态', () => {
  const component = readSrc('components/ItemIssueSource.vue');
  assert.match(component, /PROVIDERS = \{ gitlab: 'GitLab', github: 'GitHub'/);
  assert.match(component, /data-testid="issue-source-provider"/);
  assert.match(component, /来源已关闭/);
  assert.match(component, /Ginloop 内创建/);
});
