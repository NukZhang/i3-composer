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

test('彻底删除弹窗移除名称确认输入框，保留影响清单与托管仓库复选框门禁 (#IL7NOQ)', async () => {
  const modalSrc = readSrc('components/ResourceDeleteModal.vue');

  // 1) 已彻底移除名称文本输入框、文案、状态与冗余样式
  assert.doesNotMatch(modalSrc, /purge-confirm-input/, '弹窗不应再渲染名称确认输入框');
  assert.doesNotMatch(modalSrc, /\bconfirmInput\b/, '弹窗不应保留 confirmInput 输入状态');
  assert.doesNotMatch(modalSrc, /\bnameMatched\b/, '弹窗不应保留 nameMatched 校验状态');
  assert.doesNotMatch(modalSrc, /以确认彻底删除/, '弹窗不应保留名称输入引导文案');
  assert.doesNotMatch(modalSrc, /type="text"/, '彻底删除确认弹窗不应包含任何文本输入框');
  assert.doesNotMatch(modalSrc, /\.purge-confirm-label/, '不应残留已废弃的 .purge-confirm-label 样式');
  assert.doesNotMatch(modalSrc, /\bconfirmName\b/, '调用 deleteProject / purgeUnit 时不再传递 confirmName');

  // 2) 保留影响清单、拦截提示与托管仓复选框，且无托管仓时不渲染空容器
  assert.match(modalSrc, /data-testid="purge-plan-summary"/, '应保留影响规模概览');
  assert.match(modalSrc, /data-testid="purge-managed-repos"/, '应保留托管 GitLab 仓库清单');
  assert.match(modalSrc, /data-testid="purge-external-repos"/, '应保留外部仓库保护说明');
  assert.match(modalSrc, /data-testid="purge-incoming-deps"/, '应保留跨 PBC 蓝图入边依赖警告');
  assert.match(modalSrc, /data-testid="purge-blocked-box"/, '应保留共享项目/远端发布拦截提示');
  assert.match(modalSrc, /v-if="!plan\.blocked && hasManagedRepos"\s+class="purge-confirm-area"/, '无托管仓时不应渲染空的 .purge-confirm-area 容器');
  assert.match(modalSrc, /data-testid="purge-confirm-repos"/, '应保留托管仓永久销毁复选框');
  assert.match(modalSrc, /我已知晓将一并永久删除上述/, '应保留托管仓永久销毁告知文案');

  // 3) 确认门禁与请求体纯函数行为校验
  const { canSubmitResourceDelete, buildResourceDeleteBody } = await import('../src/resourceDelete.js');

  assert.equal(canSubmitResourceDelete({ phase: 'loading', plan: { blocked: false, managedRepos: [] } }), false, '加载态禁止提交');
  assert.equal(canSubmitResourceDelete({ phase: 'confirm', plan: null }), false, '无预检计划禁止提交');
  assert.equal(
    canSubmitResourceDelete({ phase: 'confirm', plan: { blocked: true, managedRepos: [] }, confirmDeleteRepos: false }),
    false,
    '远端活跃发布或共享项目拦截时禁止提交',
  );
  assert.equal(
    canSubmitResourceDelete({ phase: 'confirm', plan: { blocked: false, managedRepos: [] }, confirmDeleteRepos: false }),
    true,
    '无托管仓且未被拦截时直接允许点击确认删除按钮',
  );
  assert.equal(
    canSubmitResourceDelete({
      phase: 'confirm',
      plan: { blocked: false, managedRepos: [{ repo: 'i3-products/pbc-order' }] },
      confirmDeleteRepos: false,
    }),
    false,
    '存在托管 GitLab 仓时未勾选复选框不得解锁确认按钮',
  );
  assert.equal(
    canSubmitResourceDelete({
      phase: 'confirm',
      plan: { blocked: false, managedRepos: [{ repo: 'i3-products/pbc-order' }] },
      confirmDeleteRepos: true,
    }),
    true,
    '存在托管 GitLab 仓时勾选复选框即可解锁确认按钮',
  );

  const projNoReposBody = buildResourceDeleteBody({
    targetType: 'project',
    plan: { managedRepos: [] },
    confirmDeleteRepos: false,
    wasConfirm: true,
  });
  assert.equal('confirmName' in projNoReposBody, false, '项目删除请求体不应包含 confirmName');
  assert.deepEqual(projNoReposBody, { confirmDeleteRepos: false, forceSkipFailedExternal: false });

  const unitManagedBody = buildResourceDeleteBody({
    targetType: 'unit',
    plan: { managedRepos: [{ repo: 'i3-products/u1' }], createdSeq: 42 },
    confirmDeleteRepos: true,
    wasConfirm: true,
  });
  assert.equal('confirmName' in unitManagedBody, false, 'PBC 删除请求体不应包含 confirmName');
  assert.deepEqual(unitManagedBody, { confirmDeleteRepos: true, forceSkipFailedExternal: false, createdSeq: 42 });

  const retryManagedBody = buildResourceDeleteBody({
    targetType: 'project',
    plan: { managedRepos: [{ repo: 'i3-products/u1' }] },
    confirmDeleteRepos: false,
    wasConfirm: false,
  });
  assert.equal('confirmName' in retryManagedBody, false, '失败重试请求体不应包含 confirmName');
  assert.deepEqual(retryManagedBody, { confirmDeleteRepos: true, forceSkipFailedExternal: false });
});
