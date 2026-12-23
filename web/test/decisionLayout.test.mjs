// 决策卡「驳回/批准」被列表底边裁掉（Gitee #IL46B8 / #IL4914）的可回归部分。
// 运行：node --test web/test/decisionLayout.test.mjs
//
// 这里钉住「能被纯函数与结构不变量证明」的那部分：
//   - 列表底部留白的两个 CSS 属性必须由同一个常量派生、且同时下发；
//   - 选项按钮与「驳回」收敛在同一 .decision-action-bar 动作栏且卡内吸底（sticky bottom: 0），
//     列表高度保持 34dvh 不挤压下方转录与输入框，选项引导与说明排在动作栏之后；
//   - 多张待拍板卡时由纯函数派生标题栏快速切换项，点击仅滚动列表本身。
// 真实可视性——三档视口（1440×1000 / 1440×900 / 1280×800）下按钮是否完整落在
// .decisions-list 可视区内——由 web/e2e/acceptance_decision_layout_il4914.cjs
// 驱动真实 Chromium 量 getBoundingClientRect() 证明。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  DECISION_LIST_BOTTOM_PAD, decisionChanges, decisionListBottomSpacing,
  pendingDecisionJumpItems,
} from '../src/decision.js';

test.after(() => decisionChanges?.close());

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('列表底部留白：内边距与滚动吸附取同一个值', () => {
  const spacing = decisionListBottomSpacing();
  assert.equal(spacing.paddingBottom, DECISION_LIST_BOTTOM_PAD + 'px');
  // 两个属性必须相等：只加内边距不加 scroll-padding-block-end 时，
  // 「滚动到元素」仍会把最后半行留在可视区外——这正是本缺陷的兜底路径。
  assert.equal(spacing.scrollPaddingBlockEnd, spacing.paddingBottom);
  assert.ok(DECISION_LIST_BOTTOM_PAD > 0, '留白必须为正，否则等于没留');
});

test('组件把留白交给同一次样式下发，不在模板里另写一份数字', () => {
  const vue = readSrc('components/ConversationDecisions.vue');
  assert.match(vue, /decisionListBottomSpacing/);
  // 列表节点挂上这份样式；样式表里不再出现写死的 padding-bottom / scroll-padding。
  assert.match(vue, /class="decisions-list"[\s\S]{0,120}:style="listStyle"/);
  const styleBlock = vue.slice(vue.indexOf('<style scoped>'));
  assert.doesNotMatch(styleBlock, /scroll-padding-block-end\s*:/);
  assert.doesNotMatch(styleBlock, /\.decisions-list\s*\{[^}]*padding\s*:\s*0 0/);
});

test('动作行排在选项说明与引导句之前：卡高过列表时先被切的是说明（#IL46B8 / #IL4914）', () => {
  const vue = readSrc('components/ConversationDecisions.vue');
  const actionsAt = vue.indexOf('data-testid="decision-reject-btn"');
  const hintAt = vue.indexOf('class="small muted decision-options-hint"');
  const descsAt = vue.indexOf('class="small muted decision-option-desc"');
  assert.ok(actionsAt > 0 && hintAt > 0 && descsAt > 0, '动作行、引导句与说明都应存在');
  assert.ok(actionsAt < hintAt,
    '选项引导句必须在动作栏之后，避免在 1280×800 下把驳回按钮推到列表底边外');
  assert.ok(actionsAt < descsAt,
    '批准/驳回按钮必须在选项说明之前，否则列表封顶时被切掉的会是按钮');
});

test('多选项卡把选项与驳回收敛进同一动作栏并卡内吸底，列表维持 34dvh（#IL4914）', () => {
  const vue = readSrc('components/ConversationDecisions.vue');
  const barMatch = vue.match(/<div[\s\S]*?class="decision-action-bar"[\s\S]*?<\/div>/);
  assert.ok(barMatch, '应存在统一动作栏 .decision-action-bar');
  const bar = barMatch[0];
  assert.match(bar, /class="btn small primary decision-option-btn"/);
  assert.match(bar, /data-testid="decision-approve-btn"/);
  assert.match(bar, /data-testid="decision-reject-btn"/);

  const styleBlock = vue.slice(vue.indexOf('<style scoped>'));
  assert.match(styleBlock, /\.decisions-list\s*\{[^}]*max-height:\s*34dvh/s);
  assert.match(styleBlock, /\.decision-action-bar\s*\{[^}]*position:\s*sticky;[^}]*bottom:\s*0;/s);
  assert.match(styleBlock, /\.decision-action-bar\.has-options\s+\.decision-reject-btn\s*\{[^}]*margin-left:\s*auto;/s);
});

test('pendingDecisionJumpItems：仅收录待拍板 L2 项，按序编号并优先使用动作中文名（#IL4914）', () => {
  assert.deepEqual(pendingDecisionJumpItems(null), []);
  assert.deepEqual(pendingDecisionJumpItems([]), []);
  const items = pendingDecisionJumpItems(
    [
      { id: 'DEC-1', level: 'L2', blocking: true, actionKind: 'create_release', question: '发布到哪个环境？' },
      { id: 'DEC-2', level: 'L2', blocking: false, actionKind: 'tag_unit', question: '已打 tag' },
      { id: 'DEC-3', level: 'L1', blocking: true, actionKind: 'create_release', question: 'L1 不进入 L2 列表' },
      { id: 'DEC-4', level: 'L2', blocking: true, question: '没有 actionKind 时回退 ID' },
    ],
    (kind) => ({ create_release: '发起项目级发布' }[kind] || kind),
  );
  assert.deepEqual(items, [
    { id: 'DEC-1', index: 1, label: '发起项目级发布', title: '发布到哪个环境？' },
    { id: 'DEC-4', index: 2, label: 'DEC-4', title: '没有 actionKind 时回退 ID' },
  ]);
});

test('多卡快速切换仅在多张待拍板卡时显示，且只滚动 .decisions-list 自身（#IL4914）', () => {
  const vue = readSrc('components/ConversationDecisions.vue');
  assert.match(vue, /v-if="pendingJumpItems\.length > 1"[\s\S]{0,180}data-testid="decisions-jump-bar"/);
  assert.match(vue, /function scrollToDecision\(id\)/);
  assert.match(vue, /listEl\.scrollTo\(/);
});
