// 项目首页「项目概览」与 BRD/交付单元卡片去重收口单测（Gitee #IL5SKY）。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  overviewDisplayMode,
  overviewHeaderMeta,
  resolveOverviewNextAction,
  shouldShowFallbackEmptyBRDCard,
} from '../src/projectViewState.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('overviewDisplayMode 准确区分 loading / error / empty(状态A) / active(状态A\'/B/C/D)', () => {
  assert.equal(overviewDisplayMode(null, ''), 'loading');
  assert.equal(overviewDisplayMode(null, '网络错误'), 'error');
  assert.equal(overviewDisplayMode({ brd: null, units: [] }, '500'), 'error');
  // 状态 A：无 BRD、无交付单元
  assert.equal(overviewDisplayMode({ brd: null, units: [] }, ''), 'empty');
  assert.equal(overviewDisplayMode({}, ''), 'empty');
  // 状态 A'：无 BRD、已有单元
  assert.equal(overviewDisplayMode({ brd: null, units: [{ id: 'u1' }] }, ''), 'active');
  // 状态 B/C：有 BRD、无单元
  assert.equal(overviewDisplayMode({ brd: { v: '0.1' }, units: [] }, ''), 'active');
  // 状态 D：有 BRD 且有单元
  assert.equal(overviewDisplayMode({ brd: { v: '1.0', confirmedVersion: '1.0' }, units: [{ id: 'u1' }] }, ''), 'active');
});

test('shouldShowFallbackEmptyBRDCard：正常态由项目概览提供唯一「新建 BRD」入口，仅概览异常时兜底', () => {
  // 状态 A（空项目正常态）：不渲染重复的「还没有 BRD」卡片
  assert.equal(shouldShowFallbackEmptyBRDCard({ hasBRD: false, overviewMode: 'empty' }), false);
  // 状态 A'（无 BRD 但已有单元）：由项目概览 .ov-next 承接，不重复渲染
  assert.equal(shouldShowFallbackEmptyBRDCard({ hasBRD: false, overviewMode: 'active' }), false);
  // 概览加载中：不先闪出空态卡造成双卡抖动
  assert.equal(shouldShowFallbackEmptyBRDCard({ hasBRD: false, overviewMode: 'loading' }), false);
  // 概览接口报错：兜底显示，避免用户失去新建 BRD 入口
  assert.equal(shouldShowFallbackEmptyBRDCard({ hasBRD: false, overviewMode: 'error' }), true);
  // 状态 B/C/D（已有 BRD）：始终不显示空态卡
  for (const overviewMode of ['loading', 'empty', 'active', 'error']) {
    assert.equal(shouldShowFallbackEmptyBRDCard({ hasBRD: true, overviewMode }), false);
  }
});

test('overviewHeaderMeta：0 个单元时不展示无意义的「制品就绪 0/0」，有单元时保持原口径', () => {
  assert.equal(overviewHeaderMeta({ counts: { units: 0, artifacts: 5, ready: 0 }, units: [] }), '0 个单元');
  assert.equal(overviewHeaderMeta({ units: [] }), '0 个单元');
  assert.equal(
    overviewHeaderMeta({ counts: { units: 2, artifacts: 5, ready: 7 }, units: [{ id: 'u1' }, { id: 'u2' }] }),
    '2 个单元 · 制品就绪 7/10',
  );
});

test('resolveOverviewNextAction：全状态下一步映射正确且遵循权限，状态 C 触发新建单元而非空跳', () => {
  assert.deepEqual(resolveOverviewNextAction({ action: 'create_brd' }, { canCreateBrd: true }), {
    kind: 'emit',
    event: 'create-brd',
    disabled: false,
  });
  assert.deepEqual(resolveOverviewNextAction({ action: 'create_brd' }, { canCreateBrd: false }), {
    kind: 'emit',
    event: 'create-brd',
    disabled: true,
  });
  assert.deepEqual(resolveOverviewNextAction({ action: 'confirm_brd' }), {
    kind: 'view',
    view: 'brd',
    disabled: false,
  });
  assert.deepEqual(resolveOverviewNextAction({ action: 'create_unit' }, { canCreateUnit: true }), {
    kind: 'emit',
    event: 'create-unit',
    disabled: false,
  });
  assert.deepEqual(resolveOverviewNextAction({ action: 'create_unit' }, { canCreateUnit: false }), {
    kind: 'emit',
    event: 'create-unit',
    disabled: true,
  });
  assert.deepEqual(resolveOverviewNextAction({ action: 'fill_artifacts', unit: 'fee' }), {
    kind: 'view',
    view: 'plan',
    unit: 'fee',
    disabled: false,
  });
  assert.deepEqual(resolveOverviewNextAction({ action: 'start_delivery', unit: 'fee' }), {
    kind: 'view',
    view: 'plan',
    unit: 'fee',
    disabled: false,
  });
  assert.deepEqual(resolveOverviewNextAction({ action: 'tag', unit: 'fee' }), {
    kind: 'view',
    view: 'build',
    unit: 'fee',
    disabled: false,
  });
  assert.deepEqual(resolveOverviewNextAction({ action: 'release' }), {
    kind: 'view',
    view: 'orch',
    unit: '',
    disabled: false,
  });
  assert.deepEqual(resolveOverviewNextAction({ action: 'done' }), {
    kind: 'none',
    disabled: false,
  });
});

test('源码契约：空项目正常态主内容区仅存在 1 个「+ 新建 BRD」主按钮且无重复文案（#IL5SKY）', () => {
  const overviewSrc = readSrc('components/ProjectOverview.vue');
  const projectsSrc = readSrc('views/ProjectsView.vue');
  const stripComments = (src) => src.replace(/<!--[\s\S]*?-->/g, '').replace(/\/\/[^\n]*/g, '');
  const overviewTemplate = stripComments(overviewSrc.slice(overviewSrc.indexOf('<template>')));
  const projectsTemplate = stripComments(projectsSrc.slice(projectsSrc.indexOf('<template>')));

  // 1. ProjectOverview 统一承接待起步态唯一「+ 新建 BRD」，且走父级 create-brd（调用 startBRD）
  assert.match(overviewTemplate, /data-testid="project-overview-empty"/);
  assert.match(overviewTemplate, /data-testid="overview-create-brd"/);
  assert.match(overviewTemplate, /@click="emit\('create-brd'\)"/);
  assert.equal((overviewTemplate.match(/新建 BRD/g) || []).length, 1, 'ProjectOverview 模板中应仅 1 处「新建 BRD」按钮文案');
  assert.doesNotMatch(overviewTemplate, /BRD 是这个项目唯一的入口/, '不应重复出现冗余提示文案');
  assert.doesNotMatch(overviewSrc, /S\.view\s*=\s*'projects'/, '状态 C 点击下一步不应再执行原地空跳');
  assert.match(overviewTemplate, /v-if="units\.length" class="ov-units"/, '0 单元时不渲染空 .ov-units 容器');

  // 2. ProjectsView 正常态不再无条件渲染「还没有 BRD」，仅在概览失败兜底时渲染
  assert.doesNotMatch(projectsTemplate, /<div v-if="!hasBRD" class="card"/, '不应再无条件渲染第二张「还没有 BRD」卡片');
  assert.match(projectsTemplate, /v-else-if="showFallbackEmptyBRD"/);
  assert.match(projectsTemplate, /@create-brd="newBRD"/);
  assert.match(projectsTemplate, /@create-unit="focusCreateUnit"/);
  assert.match(projectsTemplate, /@mode-change="overviewMode = \$event"/);
  assert.doesNotMatch(projectsTemplate, /BRD 是这个项目唯一的入口/);

  // 3. 保留「还没有交付单元」的次按钮「手动新建」以兼容既有 E2E 选择器
  assert.match(projectsTemplate, /手动新建/);
});
