// sessionClient.js 摘要清洗与工作台导航归一化单测（#IL275V）。
// 运行：node --test web/test/sessionClient.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { plainSnippet } from '../src/sessionClient.js';
import { S, navigateWorkbench } from '../src/store.js';

test('plainSnippet 剥离常见 Markdown 标记并保留正常文本与下划线标识符', () => {
  assert.equal(
    plainSnippet('### 项目概览\n- **单元**：`pbc02-project-review`（HEAD `1.0.7`）\n> 当前已打 Tag：**v1.0.2**'),
    '项目概览 单元：pbc02-project-review（HEAD 1.0.7） 当前已打 Tag：v1.0.2',
  );
  // 后端截断导致的未闭合 ** / ` 也必须清洗干净
  assert.equal(
    plainSnippet('已查询到 **项目管理（p3a3d）** 的现状，最新提交 `1.0.7，详情见 **未闭合'),
    '已查询到 项目管理（p3a3d） 的现状，最新提交 1.0.7，详情见 未闭合',
  );
  // 保留工具名/标识符中的单下划线，剥离双下划线与链接语法
  assert.equal(
    plainSnippet('调用 `get_unit_state` 后，查看 [工作项 US-01](/?view=item) 的 __关键指标__'),
    '调用 get_unit_state 后，查看 工作项 US-01 的 关键指标',
  );
  assert.equal(plainSnippet(''), '');
  assert.equal(plainSnippet(null), '');
});

test('navigateWorkbench 携带 itemId 且视图泛指 build/unit/backlog/空 时统一路由至 item 详情页', () => {
  S.projects = [{ id: 'p3a3d', name: '项目管理', ws: 'w1' }];
  S.units = [{ id: 'pbc02-project-review', name: '项目评审', proj: 'p3a3d', head: '1.0.7' }];
  S.inbox = [{ id: 'US-01', pbc: 'pbc02-project-review' }];

  for (const rawView of ['build', 'unit', 'backlog', '', 'item']) {
    S.view = 'home';
    S.itemId = '';
    navigateWorkbench(
      { view: rawView, projectId: 'p3a3d', unitId: 'pbc02-project-review', itemId: 'US-01' },
      { skipRefresh: true },
    );
    assert.equal(S.view, 'item', `view=${rawView} 应归一化为 item`);
    assert.equal(S.itemId, 'US-01');
    assert.equal(S.pbcId, 'pbc02-project-review');
  }

  // 明确指向非工作项页面（如 verify）时保留原视图
  S.view = 'home';
  navigateWorkbench(
    { view: 'verify', projectId: 'p3a3d', unitId: 'pbc02-project-review', itemId: 'US-01' },
    { skipRefresh: true },
  );
  assert.equal(S.view, 'verify');
});
