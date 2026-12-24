import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  COMPANION_PANE_MIN_WIDTH,
  shouldCollapseCompanionPane,
  resolvePanelToggle,
  reconcilePanelsOnResize,
} from '../src/layout.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('shouldCollapseCompanionPane：低于 1560px（含 1280px / 1440px）返回 true，宽屏返回 false', () => {
  assert.equal(COMPANION_PANE_MIN_WIDTH, 1560);
  assert.equal(shouldCollapseCompanionPane(1280), true);
  assert.equal(shouldCollapseCompanionPane(1440), true);
  assert.equal(shouldCollapseCompanionPane(1559), true);
  assert.equal(shouldCollapseCompanionPane(1560), false);
  assert.equal(shouldCollapseCompanionPane(1680), false);
  assert.equal(shouldCollapseCompanionPane(Number.NaN), false);
});

test('resolvePanelToggle：中窄屏下 Super Agent 抽屉与右栏互斥展开，宽屏允许并存', () => {
  // 1280px / 1440px：打开抽屉自动收起右栏
  assert.deepEqual(
    resolvePanelToggle({ agentDrawerOpen: false, rpOpen: true }, 'agentDrawer', 1280),
    { agentDrawerOpen: true, rpOpen: false },
  );
  assert.deepEqual(
    resolvePanelToggle({ agentDrawerOpen: false, rpOpen: true }, 'agentDrawer', 1440),
    { agentDrawerOpen: true, rpOpen: false },
  );

  // 1280px：抽屉展开时手动打开右栏，自动收起抽屉，避免四栏同时展开压扁主区
  assert.deepEqual(
    resolvePanelToggle({ agentDrawerOpen: true, rpOpen: false }, 'rightPane', 1280),
    { agentDrawerOpen: false, rpOpen: true },
  );

  // 1680px：宽屏允许右栏与抽屉并存
  assert.deepEqual(
    resolvePanelToggle({ agentDrawerOpen: false, rpOpen: true }, 'agentDrawer', 1680),
    { agentDrawerOpen: true, rpOpen: true },
  );
  assert.deepEqual(
    resolvePanelToggle({ agentDrawerOpen: true, rpOpen: false }, 'rightPane', 1680),
    { agentDrawerOpen: true, rpOpen: true },
  );

  // 关闭任一面板不影响另一面板
  assert.deepEqual(
    resolvePanelToggle({ agentDrawerOpen: true, rpOpen: false }, 'agentDrawer', 1280),
    { agentDrawerOpen: false, rpOpen: false },
  );
});

test('reconcilePanelsOnResize：窗口从宽屏缩至 1440px 以下且双栏同时开启时优先保留抽屉并收起右栏', () => {
  assert.deepEqual(
    reconcilePanelsOnResize({ agentDrawerOpen: true, rpOpen: true }, 1440),
    { agentDrawerOpen: true, rpOpen: false },
  );
  assert.deepEqual(
    reconcilePanelsOnResize({ agentDrawerOpen: true, rpOpen: true }, 1280),
    { agentDrawerOpen: true, rpOpen: false },
  );
  assert.deepEqual(
    reconcilePanelsOnResize({ agentDrawerOpen: true, rpOpen: true }, 1680),
    { agentDrawerOpen: true, rpOpen: true },
  );
  assert.deepEqual(
    reconcilePanelsOnResize({ agentDrawerOpen: false, rpOpen: true }, 1280),
    { agentDrawerOpen: false, rpOpen: true },
  );
});

test('全局布局与 Super Agent 抽屉防横向溢出样式不变量（#IL29S2）', () => {
  const appCss = readSrc('styles/app.css');
  const appVue = readSrc('App.vue');
  const drawerVue = readSrc('components/SuperAgentDrawer.vue');
  const eventsVue = readSrc('components/ConversationEvents.vue');

  assert.match(appCss, /html,body\{[^}]*max-width:100%[^}]*overflow:hidden/);
  assert.match(appCss, /#app\{[^}]*max-width:100%[^}]*overflow:hidden/);
  assert.match(appCss, /\.body\{[^}]*min-width:0[^}]*max-width:100%[^}]*overflow:hidden/);
  assert.match(appCss, /\.stage\{[^}]*min-width:0[^}]*max-width:100%/);
  assert.match(appCss, /\.body\.drawer-open \.sidebar\{width:200px/);
  assert.match(appCss, /\.body\.drawer-open \.sidebar\{width:188px/);
  assert.match(appCss, /\.brand small\{display:none\}/);

  assert.match(appVue, /class="body"\s*:class="\{\s*'drawer-open':\s*S\.agentDrawerOpen\s*\}"/);
  assert.match(drawerVue, /width:\s*clamp\(320px,\s*27vw,\s*400px\)/);
  assert.match(drawerVue, /focus\(\{\s*preventScroll:\s*true\s*\}\)/);

  assert.match(eventsVue, /\.event-md :deep\(table\)\s*\{[^}]*max-width:\s*100%[^}]*overflow-x:\s*auto/s);
  assert.match(eventsVue, /\.event-md :deep\(pre\)\s*\{[^}]*max-width:\s*100%[^}]*overflow-x:\s*auto/s);
});

test('Backlog 列表水平双栏结构、外层滚动与防挤压样式不变量（#IL29S2）', () => {
  const buildVue = readSrc('views/BuildView.vue');
  const itemVue = readSrc('views/ItemView.vue');

  assert.match(buildVue, /class="bk-table-scroll"/);
  assert.match(buildVue, /\.bk-table-scroll\{[^}]*max-width:100%[^}]*overflow-x:auto/);
  assert.match(buildVue, /\.bk-story-title\{[^}]*display:flex[^}]*flex-wrap:nowrap[^}]*align-items:flex-start/);
  assert.match(buildVue, /\.bk-chevron-slot\{[^}]*flex:0 0 18px/);
  assert.match(buildVue, /\.bk-title-body\{[^}]*flex:1 1 auto[^}]*min-width:0[^}]*line-height:1\.45/);
  assert.match(buildVue, /\.bk-owner-text\{[^}]*text-overflow:ellipsis[^}]*white-space:nowrap/);
  assert.match(buildVue, /\.bk-row-ops\{[^}]*display:inline-flex[^}]*flex-wrap:nowrap/);
  assert.match(buildVue, /:title="ownerText\(s\.owner\)"/);
  assert.doesNotMatch(buildVue, /:global\([^)]+\)\s+\./);

  assert.match(itemVue, /class="subtasks-scroll"/);
  assert.match(itemVue, /\.subtasks-scroll\s*\{[^}]*max-width:\s*100%[^}]*overflow-x:\s*auto/);
  assert.match(itemVue, /\.step-md-body :deep\(table\)\s*\{[^}]*overflow-x:\s*auto/s);
  assert.doesNotMatch(itemVue, /:global\([^)]+\)\s+\./);
});

test('右栏默认收起，顶栏默认显示「显示右栏」且可正常展开/收起（#IL5RGN）', () => {
  const storeJs = readSrc('store.js');
  const appVue = readSrc('App.vue');

  assert.match(storeJs, /\brpOpen:\s*false\b/, '首次打开页面默认隐藏右栏');
  assert.match(appVue, /S\.rpOpen \? '隐藏右栏' : '显示右栏'/);
  assert.match(appVue, /<RightPane v-if="!focusedBacklog" v-show="S\.rpOpen" \/>/);

  const opened = resolvePanelToggle({ agentDrawerOpen: false, rpOpen: false }, 'rightPane', 1440);
  assert.deepEqual(opened, { agentDrawerOpen: false, rpOpen: true });
  const closed = resolvePanelToggle(opened, 'rightPane', 1440);
  assert.deepEqual(closed, { agentDrawerOpen: false, rpOpen: false });
});
