// User Story DAG 依赖解析、波次分组、Merge Queue 状态映射及组件契约单测（#IL2A4A）。
// 运行：node --test web/test/storyDag.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  DEFAULT_MAX_PARALLEL,
  autoReworkMeta,
  batchStatusMeta,
  buildBatchStoryGroups,
  buildWaveGroups,
  clampMaxParallel,
  filterMissingDepEntries,
  filterVisibleMergeQueue,
  findMergeQueueEntry,
  formatDependsOnBadge,
  formatDependsOnInput,
  getSelectableUnstartedStories,
  indexMergeQueueByStory,
  isStaleFailedMergeEntry,
  isStoryDagUnsupportedError,
  isStoryItemDone,
  mergeModeMeta,
  mergeQueueStatusMeta,
  normalizeAutoRework,
  normalizeMergeMode,
  normalizeMergeQueue,
  parseDependsOnInput,
  toggleDependsOnId,
  waveHeading,
} from '../src/storyDag.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('parseDependsOnInput 与 formatDependsOnInput：支持多种分隔符、大小写无关去重与去自引用', () => {
  assert.deepEqual(
    parseDependsOnInput('US-13, us-14、US-13\n us-12；US-15  US-14', 'US-12'),
    ['US-13', 'US-14', 'US-15'],
  );
  assert.deepEqual(
    parseDependsOnInput(['US-01, US-02', 'us-01', 'US-03', '无', '—', 'none'], 'us-03'),
    ['US-01', 'US-02'],
  );
  // 传入同单元已知 ID 时保留其规范写法
  assert.deepEqual(
    parseDependsOnInput('story-alpha, STORY-ALPHA, story-beta', 'story-beta', ['Story-Alpha', 'Story-Beta']),
    ['Story-Alpha'],
  );
  assert.equal(formatDependsOnInput(['US-13', 'us-14', 'US-13', 'US-12'], 'US-12'), 'US-13, US-14');
  assert.equal(formatDependsOnInput('', 'US-12'), '');
});

test('toggleDependsOnId 与 formatDependsOnBadge：快捷勾选切换及行内紧凑徽标收敛', () => {
  const added = toggleDependsOnId('US-13', 'US-14', 'US-12');
  assert.equal(added, 'US-13, US-14');
  const removed = toggleDependsOnId(added, 'us-13', 'US-12');
  assert.equal(removed, 'US-14');
  // 忽略自引用
  assert.equal(toggleDependsOnId('US-14', 'US-12', 'US-12'), 'US-14');

  assert.deepEqual(formatDependsOnBadge([]), { text: '', title: '', items: [] });
  assert.deepEqual(formatDependsOnBadge(['US-13']), {
    text: '依赖 US-13',
    title: '前置依赖：US-13',
    items: ['US-13'],
  });
  assert.deepEqual(formatDependsOnBadge(['US-13', 'US-14', 'US-15'], 2), {
    text: '依赖 US-13, US-14 +1',
    title: '前置依赖：US-13, US-14, US-15',
    items: ['US-13', 'US-14', 'US-15'],
  });
});

test('mergeQueueStatusMeta：完整覆盖 10 类 Merge Queue 状态（含 running / reworking）与人工合并触发条件', () => {
  const cases = [
    ['running', '执行中', 't-info', false, ''],
    ['reworking', 'AI 自动修复中', 't-warn', false, ''],
    ['queued', '排队中', 't-gray', false, ''],
    ['rebasing', 'Rebase 中', 't-info', false, ''],
    ['testing', '复测中', 't-info', false, ''],
    ['awaiting_approval', '待审批合入', 't-warn', true, '合入 main'],
    ['merging', '合入中', 't-info', false, ''],
    ['merged', '已合入 main', 't-ok', false, ''],
    ['conflict', '冲突待处理', 't-err', true, '重试合并'],
    ['failed', '合入失败', 't-err', false, ''],
  ];
  for (const [status, label, tone, canTriggerMerge, actionLabel] of cases) {
    const meta = mergeQueueStatusMeta(status);
    assert.equal(meta.label, label, `status=${status}`);
    assert.equal(meta.tone, tone, `status=${status}`);
    assert.equal(meta.canTriggerMerge, canTriggerMerge, `status=${status}`);
    assert.equal(meta.actionLabel, actionLabel, `status=${status}`);
  }

  // 大小写兼容及未知状态降级
  assert.equal(mergeQueueStatusMeta('RUNNING').label, '执行中');
  assert.equal(mergeQueueStatusMeta('REWORKING').label, 'AI 自动修复中');
  assert.equal(mergeQueueStatusMeta('REWORKING').tone, 't-warn');
  assert.equal(mergeQueueStatusMeta('AWAITING_APPROVAL').canTriggerMerge, true);
  assert.equal(mergeQueueStatusMeta('custom_phase').tone, 't-gray');
  assert.equal(mergeQueueStatusMeta('custom_phase').canTriggerMerge, false);
});

test('normalizeAutoRework 与 autoReworkMeta：默认开启无人干预模式，显式 false 关闭', () => {
  assert.equal(normalizeAutoRework(undefined), true);
  assert.equal(normalizeAutoRework(null), true);
  assert.equal(normalizeAutoRework(true), true);
  assert.equal(normalizeAutoRework(false), false);

  const onMeta = autoReworkMeta(true);
  assert.equal(onMeta.enabled, true);
  assert.equal(onMeta.shortLabel, '自动 AI 修复');
  assert.equal(onMeta.nextEnabled, false);
  assert.equal(onMeta.tone, 't-ok');

  const offMeta = autoReworkMeta(false);
  assert.equal(offMeta.enabled, false);
  assert.equal(offMeta.nextEnabled, true);
  assert.equal(offMeta.tone, 't-gray');
});

test('batchStatusMeta 与 buildBatchStoryGroups：正确归类进行中/排队中/已完成/受阻 Story ID 明细', () => {
  assert.equal(batchStatusMeta('running').label, '执行中');
  assert.equal(batchStatusMeta('running').tone, 't-info');
  assert.equal(batchStatusMeta('completed').tone, 't-ok');
  assert.equal(batchStatusMeta('blocked').label, '已受阻');
  assert.equal(batchStatusMeta('blocked').tone, 't-err');
  assert.equal(batchStatusMeta('idle').tone, 't-gray');

  const groups = buildBatchStoryGroups({
    batchId: 'BATCH-1234',
    status: 'running',
    startedIds: ['US-14', 'US-15'],
    queuedIds: ['US-16'],
    completedIds: [],
    blockedIds: ['US-13'],
  });
  assert.deepEqual(
    groups.map((g) => [g.key, g.label, g.tone, g.ids]),
    [
      ['started', '进行中', 't-info', ['US-14', 'US-15']],
      ['queued', '排队中', 't-gray', ['US-16']],
      ['blocked', '受阻', 't-err', ['US-13']],
    ],
  );
  assert.deepEqual(buildBatchStoryGroups(null), []);
});

test('normalizeMergeQueue 与 indexMergeQueueByStory：规范化分支名、PR 链接与冲突文件清单', () => {
  const list = normalizeMergeQueue([
    {
      storyId: 'US-13',
      status: 'awaiting_approval',
      prUrl: 'https://gitee.com/org/repo/pulls/12',
      prNumber: 12,
    },
    {
      itemId: 'US-14',
      branch: 'i3/story/US-14',
      state: 'conflict',
      conflicts: ['web/src/App.vue', 'internal/bff/server.go'],
      reason: 'rebase conflict on main',
    },
    null,
  ]);
  assert.equal(list.length, 2);
  assert.equal(list[0].branch, 'i3/story/US-13');
  assert.equal(list[0].prNumber, '12');
  assert.equal(list[0].meta.canTriggerMerge, true);
  assert.deepEqual(list[1].conflictFiles, ['web/src/App.vue', 'internal/bff/server.go']);
  assert.equal(list[1].error, 'rebase conflict on main');

  const idx = indexMergeQueueByStory(list);
  assert.equal(findMergeQueueEntry(idx, 'US-13')?.prUrl, 'https://gitee.com/org/repo/pulls/12');
  assert.equal(findMergeQueueEntry(idx, 'us-14')?.status, 'conflict');
  assert.equal(findMergeQueueEntry(idx, 'US-99'), null);

  // running 条目保留显式分支与降级空分支+原因
  const runningList = normalizeMergeQueue([
    { storyId: 'US-15', branch: 'i3/story/US-15', worktreePath: '/tmp/wt/US-15', status: 'running' },
    { storyId: 'US-16', branch: '', status: 'running', error: '单元未绑定 Git 仓库，降级走常规交付工作流' },
  ]);
  assert.equal(runningList[0].status, 'running');
  assert.equal(runningList[0].meta.label, '执行中');
  assert.equal(runningList[0].branch, 'i3/story/US-15');
  assert.equal(runningList[0].worktreePath, '/tmp/wt/US-15');
  assert.equal(runningList[1].branch, '');
  assert.match(runningList[1].error, /未绑定 Git 仓库/);
});

test('buildWaveGroups 与 waveHeading：正确生成波次标题并关联 Story 标题与依赖', () => {
  assert.equal(waveHeading(1).heading, 'Wave 1 · 立即独立 Worktree 并行');
  assert.equal(waveHeading(2).heading, 'Wave 2 · 等待前置合入 main 后自动接续');

  const plan = {
    nodes: [
      { id: 'US-11', title: '基础账户模型', dependsOn: [] },
      { id: 'US-12', title: '通知模板配置', dependsOn: [] },
      { id: 'US-13', title: '账单生成与扣款', dependsOn: ['US-11'] },
    ],
    waves: [['US-11', 'US-12'], ['US-13']],
    hasCycle: false,
  };
  const groups = buildWaveGroups(plan, [{ id: 'US-13', t: '账单生成与扣款', dependsOn: ['US-11'] }]);
  assert.equal(groups.length, 2);
  assert.equal(groups[0].label, 'Wave 1');
  assert.equal(groups[0].detail, '立即独立 Worktree 并行');
  assert.deepEqual(groups[0].storyIds, ['US-11', 'US-12']);
  assert.equal(groups[1].label, 'Wave 2');
  assert.equal(groups[1].detail, '等待前置合入 main 后自动接续');
  assert.deepEqual(groups[1].stories[0].dependsOn, ['US-11']);
  assert.equal(groups[1].stories[0].title, '账单生成与扣款');
});

test('getSelectableUnstartedStories：仅筛选未开始且不含已启动子任务的 Story', () => {
  const items = [
    { id: 'US-01', t: '未开始 Story A', kind: 'Story', pbc: 'fee', run: 'idea', st: 'todo', step: 0 },
    { id: 'T-011', t: '未开始子任务', kind: 'Task', parent: 'US-01', pbc: 'fee', run: 'idea', st: 'todo', step: 0 },
    { id: 'US-02', t: '运行中 Story', kind: 'Story', pbc: 'fee', run: 'running', st: 'doing', step: 2 },
    { id: 'US-03', t: '子任务已开始的 Story', kind: 'Story', pbc: 'fee', run: 'idea', st: 'todo', step: 0 },
    { id: 'T-031', t: '已开始子任务', kind: 'Task', parent: 'US-03', pbc: 'fee', run: 'running', st: 'doing', step: 1 },
    { id: 'US-04', t: '已打 tag Story', kind: 'Story', pbc: 'fee', run: 'tagged', st: 'done', tag: 'v1.0.0' },
  ];
  const selectable = getSelectableUnstartedStories(items, items);
  assert.deepEqual(selectable.map((s) => s.id), ['US-01']);
});

test('mergeModeMeta、clampMaxParallel 与 isStoryDagUnsupportedError 边界校验', () => {
  assert.equal(normalizeMergeMode(''), 'auto');
  assert.equal(normalizeMergeMode('manual'), 'manual');
  assert.equal(mergeModeMeta('auto').label, '全自动合入 main');
  assert.equal(mergeModeMeta('auto').nextMode, 'manual');
  assert.equal(mergeModeMeta('manual').label, '人工审批合并');
  assert.equal(mergeModeMeta('manual').nextMode, 'auto');

  assert.equal(DEFAULT_MAX_PARALLEL, 3);
  assert.equal(clampMaxParallel(0), 1);
  assert.equal(clampMaxParallel(9), 5);
  assert.equal(clampMaxParallel(4), 4);
  assert.equal(clampMaxParallel('invalid'), 3);

  assert.equal(isStoryDagUnsupportedError({ status: 404 }), true);
  assert.equal(isStoryDagUnsupportedError({ status: 405 }), true);
  assert.equal(isStoryDagUnsupportedError({ httpStatus: 501 }), true);
  assert.equal(isStoryDagUnsupportedError({ status: 400 }), false);
  assert.equal(isStoryDagUnsupportedError({ status: 500 }), false);
});

test('前端 API 契约、关键测试锚点与响应式/主题不变量（#IL2A4A）', () => {
  const apiJs = readSrc('api.js');
  const buildVue = readSrc('views/BuildView.vue');
  const dagModal = readSrc('components/StoryDagModal.vue');
  const editModal = readSrc('components/BacklogItemEditModal.vue');

  // 1. 严格对齐 Story DAG / Merge Queue / Auto-Rework HTTP 契约
  assert.match(apiJs, /\/api\/units\/'\s*\+\s*encodeURIComponent\(unit\)\s*\+\s*'\/story-dag'/);
  assert.match(apiJs, /\/api\/units\/'\s*\+\s*encodeURIComponent\(unit\)\s*\+\s*'\/story-dag\/analyze'/);
  assert.match(apiJs, /\/api\/units\/'\s*\+\s*encodeURIComponent\(unit\)\s*\+\s*'\/story-dag\/batch'/);
  assert.match(apiJs, /\/api\/units\/'\s*\+\s*encodeURIComponent\(unit\)\s*\+\s*'\/merge-mode'/);
  assert.match(apiJs, /\/api\/units\/'\s*\+\s*encodeURIComponent\(unit\)\s*\+\s*'\/auto-rework'/);
  assert.match(apiJs, /updateUnitAutoRework\s*:/);
  assert.match(apiJs, /startStoryDAGBatch\s*:/);
  assert.match(apiJs, /\/api\/units\/'\s*\+\s*encodeURIComponent\(unit\)\s*\+\s*'\/merge-queue\/'\s*\+\s*encodeURIComponent\(storyId\)\s*\+\s*'\/merge'/);

  // 2. BuildView 顶部入口与行内依赖/队列展示，不破坏 PR #148 布局结构
  assert.match(buildVue, /data-testid="open-story-dag-btn"/);
  assert.match(buildVue, /data-testid="unit-merge-mode-toggle"/);
  assert.match(buildVue, /data-testid="unit-auto-rework-toggle"/);
  assert.match(buildVue, /:sibling-stories="stories"/);
  assert.match(buildVue, /<StoryDagModal[\s\S]*:open="storyDagOpen"/);
  assert.match(buildVue, /\.bk-story-meta\{[^}]*flex-wrap:wrap[^}]*max-width:100%/);

  // 3. StoryDagModal 关键区块、无人干预开关、响应式单栏收敛与零硬编码反色
  assert.match(dagModal, /data-testid="launch-story-batch-btn"/);
  assert.match(dagModal, /data-testid="story-dag-auto-rework"/);
  assert.match(dagModal, /无人干预：AI 评审不通过自动修复（最多 3 轮）/);
  assert.match(dagModal, /autoRework:\s*Boolean\(autoRework\.value\)/);
  assert.match(dagModal, /data-testid="story-dag-cycle-alert"/);
  assert.match(dagModal, /data-testid="story-dag-waves"/);
  assert.match(dagModal, /data-testid="story-dag-soft-conflicts"/);
  assert.match(dagModal, /data-testid="story-dag-merge-queue"/);
  assert.match(dagModal, /data-testid="story-dag-batch-groups"/);
  assert.match(dagModal, /data-testid="story-dag-batch-status"/);
  assert.match(dagModal, /batchBlockedIds/);
  assert.match(dagModal, /entry\.status === 'reworking'/);
  assert.match(dagModal, /sd-mq-warn/);
  assert.match(dagModal, /@media\s*\(max-width:\s*820px\)/);
  assert.match(dagModal, /overflow-x:\s*hidden/);
  assert.doesNotMatch(dagModal, /background:\s*#(?:fff|ffffff|000|000000)\b/i);

  // 3b. ItemView 无人干预模式提示条
  const itemVue = readSrc('views/ItemView.vue');
  assert.match(itemVue, /data-testid="unattended-auto-rework-notice"/);
  assert.match(itemVue, /无人干预模式已自动触发 AI 修复与复审/);

  // 4. BacklogItemEditModal 支持 dependsOn 编辑与提交透传
  assert.match(editModal, /data-testid="backlog-edit-dependsOn"/);
  assert.match(editModal, /payload\.dependsOn\s*=\s*parseDependsOnInput/);

  // 5. 防回归：BuildView 的 immediate watch 绝不在 storyDag 状态变量声明前触发（消除生产构建 TDZ）
  const watchIdx = buildVue.indexOf('watch(() => [S.pbcId, S.tick]');
  assert.ok(watchIdx > 0, 'BuildView 应包含 S.pbcId/S.tick watch');
  for (const decl of [
    'const storyDagState = ref(null)',
    'const switchingAutoRework = ref(false)',
    'let storyDagReqSeq = 0',
    'let storyDagAbort = null',
    'async function loadStoryDag()',
  ]) {
    const idx = buildVue.indexOf(decl);
    assert.ok(idx > 0 && idx < watchIdx, `${decl} 必须声明在 immediate watch 之前`);
  }

  // 6. 防回归：StoryDagModal 的复选框与单选框显式覆盖全局 input width:100%，防止挤压右侧文案
  assert.match(
    dagModal,
    /\.sd-story-opt input\[type="checkbox"\]\s*\{[^}]*width:\s*auto;[^}]*min-width:\s*14px;[^}]*height:\s*14px;[^}]*flex:\s*0 0 auto;/s,
  );
  assert.match(
    dagModal,
    /\.sd-auto-rework-card input\[type="checkbox"\]\s*\{[^}]*width:\s*auto;[^}]*min-width:\s*14px;[^}]*height:\s*14px;[^}]*flex:\s*0 0 auto;/s,
  );
  assert.match(
    dagModal,
    /\.sd-mode-card input\[type="radio"\]\s*\{[^}]*width:\s*auto;[^}]*min-width:\s*14px;[^}]*height:\s*14px;[^}]*flex:\s*0 0 auto;/s,
  );
  assert.match(
    dagModal,
    /\.sd-story-opt-body\s*\{[^}]*flex:\s*1;[^}]*min-width:\s*0;[^}]*white-space:\s*normal;[^}]*word-break:\s*break-word;/s,
  );
  assert.match(
    dagModal,
    /\.sd-mode-text\s*\{[^}]*flex:\s*1;[^}]*min-width:\s*0;[^}]*white-space:\s*normal;[^}]*word-break:\s*break-word;/s,
  );

  // 7. 防回归（#IL2D9H）：StoryDagModal 与 BuildView 均接入纵深防御过滤函数
  assert.match(dagModal, /filterMissingDepEntries\(/);
  assert.match(dagModal, /filterVisibleMergeQueue\(/);
  assert.match(buildVue, /isStaleFailedMergeEntry\(/);
});

test('filterMissingDepEntries（#IL2D9H）：已完成前置依赖不触发缺失告警，未完成或不存在依赖正常告警', () => {
  const unitItems = [
    { id: 'US-01', kind: 'Story', run: 'waiting', st: 'doing' },
    { id: 'US-02', kind: 'Story', run: 'verified', st: 'done' },
    { id: 'US-03', kind: 'Story', run: 'tagged', st: 'done', tag: 'v1.0.0' },
    { id: 'US-04', kind: 'Story', run: 'published', st: 'done', tag: 'v1.0.1' },
    { id: 'US-05', kind: 'Story', run: 'idea', st: 'done' },
    { id: 'US-06', kind: 'Story', run: 'idea', st: 'todo' },
    { id: 'US-07', kind: 'Story', run: 'blocked', st: 'done' },
    { id: 'US-08', kind: 'Story', run: 'running', st: 'doing' },
    { id: 'T-011', kind: 'Task', run: 'verified', st: 'done' },
  ];

  assert.equal(isStoryItemDone(unitItems[0]), true);
  assert.equal(isStoryItemDone(unitItems[1]), true);
  assert.equal(isStoryItemDone(unitItems[2]), true);
  assert.equal(isStoryItemDone(unitItems[3]), true);
  assert.equal(isStoryItemDone(unitItems[4]), true);
  assert.equal(isStoryItemDone(unitItems[5]), false);
  assert.equal(isStoryItemDone(unitItems[6]), false);
  assert.equal(isStoryItemDone(unitItems[7]), false);

  // 仅依赖已完成的 US-01 / US-02 / US-03 / US-04 / US-05（大小写无关）：全部过滤，不触发缺失告警。
  assert.deepEqual(
    filterMissingDepEntries({ 'US-10': ['us-01', 'US-02', 'US-03', 'US-04', 'US-05'] }, unitItems),
    [],
  );

  // 混合依赖：过滤已完成的 US-01，保留未完成的 US-06 / US-07 / US-08 与不存在的 US-99。
  assert.deepEqual(
    filterMissingDepEntries(
      {
        'US-11': ['US-01', 'US-06', 'US-07'],
        'US-12': ['US-08', 'US-99'],
      },
      unitItems,
    ),
    [
      { storyId: 'US-11', deps: ['US-06', 'US-07'] },
      { storyId: 'US-12', deps: ['US-08', 'US-99'] },
    ],
  );
});

test('isStaleFailedMergeEntry 与 filterVisibleMergeQueue（#IL2D9H）：已完成且无 PR 冲突时隐藏过期「合入失败」', () => {
  const unitItems = [
    { id: 'US-01', kind: 'Story', run: 'waiting', st: 'done' },
    { id: 'US-02', kind: 'Story', run: 'tagged', st: 'done', tag: 'v1.0.0' },
    { id: 'US-03', kind: 'Story', run: 'blocked', st: 'doing' },
    { id: 'US-04', kind: 'Story', run: 'verified', st: 'done' },
    { id: 'US-05', kind: 'Story', run: 'verified', st: 'done' },
  ];

  const queue = [
    // 过期无 PR failed（US-01 已待打 tag）-> 应隐藏
    { storyId: 'US-01', branch: '', status: 'failed', error: '旧阻断原因' },
    // 过期无 PR failed（US-02 已打 tag）-> 应隐藏
    { storyId: 'US-02', branch: '', status: 'failed', error: '旧阻断原因' },
    // 仍处于 blocked 状态的 failed -> 必须保留展示
    { storyId: 'US-03', branch: '', status: 'failed', error: '仍在受阻' },
    // 带有效 PR 的 failed -> 必须保留展示
    { storyId: 'US-04', branch: 'i3/story/US-04', status: 'failed', prNumber: 15, prUrl: 'https://gitlab.example.com/mr/15', error: '合并失败' },
    // 带冲突文件的 conflict -> 必须保留展示
    { storyId: 'US-05', branch: 'i3/story/US-05', status: 'conflict', conflicts: ['main.go'], error: '冲突' },
  ];

  const normalized = normalizeMergeQueue(queue);
  assert.equal(isStaleFailedMergeEntry(normalized[0], unitItems[0]), true);
  assert.equal(isStaleFailedMergeEntry(normalized[1], unitItems[1]), true);
  assert.equal(isStaleFailedMergeEntry(normalized[2], unitItems[2]), false);
  assert.equal(isStaleFailedMergeEntry(normalized[3], unitItems[3]), false);
  assert.equal(isStaleFailedMergeEntry(normalized[4], unitItems[4]), false);

  const visible = filterVisibleMergeQueue(queue, unitItems);
  assert.deepEqual(visible.map((e) => e.storyId), ['US-03', 'US-04', 'US-05']);
});
