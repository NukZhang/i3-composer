import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('彻底删除相关 Vue 组件严守 EasyList 广告拦截防碰撞门禁且仅用语义主题变量 (#IL7NK9)', () => {
  const forbiddenEasyListClasses = [
    'ad-detail', 'ad-field', 'ad-bar', 'ad-grid', 'ad-row', 'ad-table', 'ad-tabs',
    'ad-box', 'ad-card', 'ad-panel', 'ad-header', 'ad-body', 'ad-footer', 'ad-wrap',
    'popup-mask', 'popup-box', 'popup-modal', 'banner-box', 'banner-warn',
  ];

  const files = [
    'components/ResourceDeleteModal.vue',
    'components/Sidebar.vue',
    'views/ProjectsView.vue',
  ];

  for (const rel of files) {
    const src = readSrc(rel);
    const noComments = src.replace(/<!--[\s\S]*?-->/g, '').replace(/\/\*[\s\S]*?\*\//g, '');
    for (const cls of forbiddenEasyListClasses) {
      const classAttrRe = new RegExp(`class="[^"]*\\b${cls}\\b`);
      const cssSelRe = new RegExp(`\\.${cls}(?![A-Za-z0-9_-])`);
      assert.doesNotMatch(noComments, classAttrRe, `${rel} 禁止使用 EasyList 冲突类名 class="${cls}"`);
      assert.doesNotMatch(noComments, cssSelRe, `${rel} 禁止使用 EasyList 冲突选择器 .${cls}`);
    }
  }

  // ResourceDeleteModal.vue 样式块不得硬编码十六进制色值，必须走 app.css 双主题语义变量。
  const modalSrc = readSrc('components/ResourceDeleteModal.vue');
  const styleMatch = modalSrc.match(/<style[^>]*>([\s\S]*?)<\/style>/);
  assert.ok(styleMatch, 'ResourceDeleteModal.vue 应包含样式块');
  assert.doesNotMatch(styleMatch[1], /#[0-9a-fA-F]{3,8}\b/, 'ResourceDeleteModal.vue 禁止硬编码色值，需适配亮暗双主题');
  assert.match(modalSrc, /class="row check-row purge-check-row"/, '复选框应沿用 check-row 左对齐规范');
});

test('Sidebar 侧边栏更多菜单使用 Teleport 到 body + position:fixed，且 ProjectsView 接入统一彻底删除弹窗 (#IL7NK9)', () => {
  const sidebar = readSrc('components/Sidebar.vue');
  assert.match(sidebar, /<Teleport to="body">/, 'Sidebar 更多菜单必须 Teleport 到 body 避免被 overflow-x 裁切');
  assert.match(sidebar, /\.sb-more-menu\s*\{[\s\S]*?position:\s*fixed;/, '.sb-more-menu 必须使用 position: fixed');
  assert.match(sidebar, /sb-more-proj-/, '项目行应提供更多操作按钮');
  assert.match(sidebar, /sb-more-unit-/, '单元行应提供更多操作按钮');
  assert.match(sidebar, /sb-purge-badge-proj-/, '项目清理失败/清理中应常驻徽标');
  assert.match(sidebar, /sb-purge-badge-unit-/, '单元清理失败/清理中应常驻徽标');

  const projectsView = readSrc('views/ProjectsView.vue');
  assert.match(projectsView, /project-header-delete-btn/, 'ProjectsView 头部应提供删除项目按钮');
  assert.doesNotMatch(projectsView, /window\.prompt\(\s*'作废单元/, 'ProjectsView 单元删除应替换原生 window.prompt 为统一结构化弹窗');

  const appVue = readSrc('App.vue');
  assert.match(appVue, /import ResourceDeleteModal from '\.\/components\/ResourceDeleteModal\.vue'/);
  assert.match(appVue, /<ResourceDeleteModal\s*\/>/);

  const iconsJs = readSrc('icons.js');
  assert.match(iconsJs, /\bmore:\s*'/);
  assert.match(iconsJs, /\btrash:\s*'/);
});

test('store 彻底删除切态逻辑同步切离已删对象，杜绝删后 404 抢跑请求 (#IL7NK9)', async () => {
  const { S, switchAwayFromDeletedUnit, switchAwayFromDeletedProject } = await import('../src/store.js');

  // 1) 删除单 PBC：同项目有兄弟单元时平滑切至兄弟单元
  S.projects = [
    { id: 'p-1', name: '项目一', ws: 'ws-1', archived: false },
    { id: 'p-2', name: '项目二', ws: 'ws-1', archived: false },
  ];
  S.units = [
    { id: 'u-a', name: 'PBC A', proj: 'p-1', kind: 'pbc' },
    { id: 'u-b', name: 'PBC B', proj: 'p-1', kind: 'pbc' },
    { id: 'u-c', name: 'PBC C', proj: 'p-2', kind: 'pbc' },
  ];
  S.projId = 'p-1';
  S.wsId = 'ws-1';
  S.pbcId = 'u-a';
  S.itemId = 'US-1';
  S.view = 'item';

  switchAwayFromDeletedUnit('u-a', 'p-1');
  assert.equal(S.pbcId, 'u-b', '应同步切换到同项目下一个存活单元 u-b');
  assert.equal(S.view, 'plan', 'item 视图在当前单元被删后应切回 plan');
  assert.equal(S.itemId, '', '指向已删单元的 itemId 应清空');
  assert.ok(!S.units.some((u) => u.id === 'u-a'), '本地 units 列表应先剔除已删单元');

  // 2) 删除项目下最后一个 PBC：无兄弟单元时清空 pbcId 并回到 projects 视图
  S.view = 'plan';
  switchAwayFromDeletedUnit('u-b', 'p-1');
  assert.equal(S.pbcId, '', '无兄弟单元时 pbcId 应清空');
  assert.equal(S.view, 'projects', '阶段页在无单元时应切回 projects 视图');

  // 3) 删除整个项目：优先切至同工作空间下一个存活项目并重置关联会话状态
  S.projId = 'p-1';
  S.agentSessionId = 'SESS-DEL';
  S.agentDrawerOpen = true;
  switchAwayFromDeletedProject('p-1');
  assert.equal(S.projId, 'p-2', '应切至下一个存活项目 p-2');
  assert.equal(S.pbcId, 'u-c', '应切至新项目的首个单元 u-c');
  assert.equal(S.view, 'projects');
  assert.equal(S.agentSessionId, '', '已删项目的会话 ID 应清空');
  assert.equal(S.agentDrawerOpen, false);

  // 4) 删除最后一个存活项目：优雅落入空态 projects
  switchAwayFromDeletedProject('p-2');
  assert.equal(S.projId, '');
  assert.equal(S.pbcId, '');
  assert.equal(S.view, 'projects');
});
