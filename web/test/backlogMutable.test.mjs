// Backlog 工作项「未开始可修改/删除 vs 已开始严格只读」前端判定单测（#IL29M9）。
// 运行：node --test web/test/backlogMutable.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { isBacklogItemMutable } from '../src/derive.js';

const baseStory = (overrides = {}) => ({
  id: 'US-01',
  t: '未开始 Story',
  kind: 'Story',
  pbc: 'fee',
  run: 'idea',
  st: 'todo',
  step: 0,
  steps: [
    { k: 'artifacts', st: 'todo' },
    { k: 'converge', st: 'todo' },
    { k: 'commit', st: 'todo' },
    { k: 'test', st: 'todo' },
    { k: 'review', st: 'todo' },
    { k: 'build', st: 'todo' },
    { k: 'tag', st: 'todo', human: true },
  ],
  ...overrides,
});

const baseTask = (overrides = {}) => ({
  id: 'T-011',
  t: '未开始子任务',
  kind: 'Task',
  parent: 'US-01',
  pbc: 'fee',
  run: 'idea',
  st: 'todo',
  step: 0,
  ...overrides,
});

test('未开始 Story / Task 及仅含前置 Spec 讨论记录的工作项允许修改和删除', () => {
  const story = baseStory();
  const task = baseTask();
  assert.equal(isBacklogItemMutable(story, [story, task]), true);
  assert.equal(isBacklogItemMutable(task, [story, task]), true);

  // run/st 为空字符串也视为未开始
  assert.equal(isBacklogItemMutable({ id: 'US-02', kind: 'Story', run: '', st: '', step: 0 }), true);

  // 仅包含前置 Spec 讨论 / 澄清 / 方案记录但尚未启动执行仍允许修改删除
  const withPreExecNotes = baseStory({
    notes: [
      { action: 'note', text: '补充业务背景' },
      { action: 'ai_specify', text: '# spec' },
      { action: 'clarify_answer', text: '按方案 A' },
      { action: 'ai_plan', text: '# plan' },
    ],
  });
  assert.equal(isBacklogItemMutable(withPreExecNotes), true);
});

test('所有已开始 run 状态均严格返回 false（只读）', () => {
  for (const run of ['running', 'waiting', 'verified', 'tagged', 'blocked', 'failed', 'published', 'paused']) {
    const it = baseStory({ run });
    assert.equal(isBacklogItemMutable(it), false, `run=${run} 应为只读`);
  }
});

test('st / step / tag / version / blocked / failed / 非 todo 步骤 / 实时评审或交付记录均严格返回 false', () => {
  assert.equal(isBacklogItemMutable(baseStory({ st: 'doing' })), false);
  assert.equal(isBacklogItemMutable(baseStory({ st: 'done' })), false);
  assert.equal(isBacklogItemMutable(baseStory({ step: 1 })), false);
  assert.equal(isBacklogItemMutable(baseStory({ tag: 'v1.0.0' })), false);
  assert.equal(isBacklogItemMutable(baseStory({ version: '1.0.1' })), false);
  assert.equal(isBacklogItemMutable(baseStory({ blocked: '等待接口确认' })), false);
  assert.equal(isBacklogItemMutable(baseStory({ failed: '构建失败' })), false);
  assert.equal(isBacklogItemMutable(baseStory({ reviewRunning: true })), false);
  assert.equal(isBacklogItemMutable(baseStory({ reworkRunning: true })), false);
  assert.equal(isBacklogItemMutable(baseStory({ status: { readOnly: true } })), false);

  // 实时 AI 代码评审将 review 步置为 doing（对应后端 applyLiveReviewState）
  const liveReview = baseStory({
    steps: [
      { k: 'artifacts', st: 'todo' },
      { k: 'review', st: 'doing' },
    ],
  });
  assert.equal(isBacklogItemMutable(liveReview), false);

  // 含 AI 交付/评审/整改历史记录
  for (const action of ['run_started', 'ai_review', 'ai_review_skipped', 'ai_rework_progress', 'ai_rework_patched', 'ai_rework_passed', 'ai_rework_error', 'ai_rework_limit']) {
    assert.equal(isBacklogItemMutable(baseStory({ notes: [{ action, text: 'record' }] })), false, `action=${action} 应为只读`);
  }

  // 空对象/null 安全返回 false
  assert.equal(isBacklogItemMutable(null), false);
  assert.equal(isBacklogItemMutable(undefined), false);
});

test('父子联动：父 Story 名下存在任意已开始子任务则父 Story 只读；父 Story 已开始则其子任务也只读', () => {
  const unstartedStory = baseStory({ id: 'US-10' });
  const unstartedChild = baseTask({ id: 'T-101', parent: 'US-10' });
  const startedChild = baseTask({ id: 'T-102', parent: 'US-10', st: 'doing', run: 'running' });

  // 未开始父 Story + 已开始子任务 -> 父 Story 不可改删
  assert.equal(isBacklogItemMutable(unstartedStory, [unstartedStory, unstartedChild, startedChild]), false);
  // 同一列表中另一个未开始子任务仍可独立判断（其父未开始、自身未开始）
  assert.equal(isBacklogItemMutable(unstartedChild, [unstartedStory, unstartedChild, startedChild]), true);

  // 已开始父 Story + 看似未开始的子任务 -> 子任务也不可改删
  const startedStory = baseStory({ id: 'US-20', run: 'running', st: 'doing' });
  const childUnderStarted = baseTask({ id: 'T-201', parent: 'US-20' });
  assert.equal(isBacklogItemMutable(childUnderStarted, [startedStory, childUnderStarted]), false);

  // 不同交付单元的同名父项不互相干扰
  const otherUnitStartedChild = baseTask({ id: 'T-999', parent: 'US-10', pbc: 'other', run: 'tagged', st: 'done' });
  assert.equal(isBacklogItemMutable(unstartedStory, [unstartedStory, unstartedChild, otherUnitStartedChild]), true);
});
