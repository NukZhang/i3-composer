import test from 'node:test';
import assert from 'node:assert/strict';
import { parseBacklogMarkdown } from '../src/backlog-md.js';

test('parseBacklogMarkdown parses bold labels, synonyms, multi-line lists, subheadings, and colon/dash story headers', () => {
  const md = `# 项目视图与评审管理 · Backlog

## US-10：项目视图与评审筛选 [5pt] @x-fe
- **验收标准**：
  - 当进入项目视图，则应展示全部未归档项目及评审计数
  - 当按状态筛选评审单，则仅返回匹配状态的记录
- **涉及库表**：\`project_view\`, \`review_record\`
- **验收人**：**BA 业务**
- **合规人**：SA 系统

### 任务拆解
- [ ] T-101：项目视图聚合查询接口 [3pt] @x-fe
- [x] T-102: 评审筛选栏组件 [2pt] @x-ui

## US-11: 评审详情与驳回留痕 [3pt] @x-fe
### 验收准则
- AC-11-01：当审核人驳回评审，则落失败事实且不撤销原 tag
### 数据范围
- review_decision
- review_comment
#### 子任务
- [ ] T-111 驳回接口与事实落账 [3pt] @x-fe

## US-12 - 批量导出评审清单 [2pt] @x-qa
- **AC**：当点击导出，则返回带 UTF-8 BOM 的 CSV 文件
- **库表范围**：
  - review_record
  - export_job
- **验收人**：产品负责人
- **合规背责人**：安全架构师

\`\`\`markdown
## US-99 围栏里的示例不应解析 [1pt]
- [ ] T-999 示例任务 [1pt]
\`\`\`

## 架构补充说明
- 普通说明条目不应挂入 US-12
`;

  const rep = parseBacklogMarkdown(md);
  assert.deepEqual(rep.errors, []);
  assert.equal(rep.stories, 3);
  assert.equal(rep.tasks, 3);
  assert.equal(rep.looseTasks, 0);

  const byId = new Map(rep.items.map((it) => [it.id, it]));
  const us10 = byId.get('US-10');
  assert.equal(us10.title, '项目视图与评审筛选');
  assert.equal(us10.accept.length, 2);
  assert.deepEqual(us10.data, ['project_view', 'review_record']);
  assert.equal(us10.acceptBy, 'BA 业务');
  assert.equal(us10.complyBy, 'SA 系统');

  assert.equal(byId.get('T-101').parent, 'US-10');
  assert.equal(byId.get('T-101').title, '项目视图聚合查询接口');
  assert.equal(byId.get('T-102').parent, 'US-10');
  assert.equal(byId.get('T-102').done, true);

  const us11 = byId.get('US-11');
  assert.equal(us11.title, '评审详情与驳回留痕');
  assert.equal(us11.accept.length, 1);
  assert.deepEqual(us11.data, ['review_decision', 'review_comment']);
  assert.equal(byId.get('T-111').parent, 'US-11');

  const us12 = byId.get('US-12');
  assert.equal(us12.title, '批量导出评审清单');
  assert.equal(us12.accept.length, 1);
  assert.deepEqual(us12.data, ['review_record', 'export_job']);
  assert.equal(us12.acceptBy, '产品负责人');
  assert.equal(us12.complyBy, '安全架构师');

  assert.equal(byId.has('US-99'), false);
});

test('parseBacklogMarkdown diff detects data, acceptBy, and complyBy updates', () => {
  const existing = [
    {
      id: 'US-10',
      t: '项目视图',
      pt: 5,
      st: 'todo',
      run: 'idea',
      owner: 'x-fe',
      parent: '',
      accept: ['当进入项目视图，则展示项目列表'],
      data: ['project_view'],
      acceptBy: 'BA 业务',
      complyBy: 'SA 系统',
    },
  ];

  const unchangedMd = `## US-10 项目视图 [5pt] @x-fe
- 验收口径：当进入项目视图，则展示项目列表
- 数据范围：project_view
- 验收人：BA 业务
- 合规背责人：SA 系统
`;
  assert.equal(parseBacklogMarkdown(unchangedMd, existing).diff[0].change, 'same');

  const dataUpdatedMd = `## US-10 项目视图 [5pt] @x-fe
- 验收口径：当进入项目视图，则展示项目列表
- **数据范围**：project_view, review_record
- 验收人：BA 业务
- 合规背责人：SA 系统
`;
  assert.equal(parseBacklogMarkdown(dataUpdatedMd, existing).diff[0].change, 'update');

  const ownerUpdatedMd = `## US-10 项目视图 [5pt] @x-fe
- 验收口径：当进入项目视图，则展示项目列表
- 数据范围：project_view
- **验收人**：PMO 负责人
- **合规人**：安全负责人
`;
  assert.equal(parseBacklogMarkdown(ownerUpdatedMd, existing).diff[0].change, 'update');

  // 默认准入补齐也会触发增量更新预览
  const withDefaultsMd = `## US-10 项目视图 [5pt] @x-fe
- 验收口径：当进入项目视图，则展示项目列表
`;
  const withDefaults = parseBacklogMarkdown(withDefaultsMd, existing, {
    defaultData: ['project_view', 'review_record'],
    defaultAcceptBy: 'BA 业务',
    defaultComplyBy: 'SA 系统',
  });
  assert.equal(withDefaults.diff[0].change, 'update');
});
