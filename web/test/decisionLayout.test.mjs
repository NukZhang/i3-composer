// 决策卡「驳回/批准」被列表底边裁掉（Gitee #IL46B8）的可回归部分。
// 运行：node --test web/test/decisionLayout.test.mjs
//
// 这里只钉住「能被纯函数证明」的那部分：列表底部留白的两个 CSS 属性必须由同一个
// 常量派生、且同时下发（只给其中一个，滚到底仍会露半行）；动作行在模板里排在
// 选项说明之前（说明可以被切，按钮不行）。真实可视性——三档视口下按钮有没有
// 完整落在 .decisions-list 的可视区里——由 Playwright 量真实页面证明，
// 不在这里用模板字符串匹配冒充。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  DECISION_LIST_BOTTOM_PAD, decisionChanges, decisionListBottomSpacing,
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

test('动作行排在选项说明之前：卡高过列表时先被切的是说明', () => {
  const vue = readSrc('components/ConversationDecisions.vue');
  const actionsAt = vue.indexOf('data-testid="decision-reject-btn"');
  const descsAt = vue.indexOf('class="small muted decision-option-desc"');
  assert.ok(actionsAt > 0 && descsAt > 0, '两段都应存在');
  assert.ok(actionsAt < descsAt,
    '批准/驳回按钮必须在选项说明之前，否则列表封顶时被切掉的会是按钮');
});
