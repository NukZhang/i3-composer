// trace.js —— 轨迹的展示语汇（#136）。
//
// 数据全部来自 /api/*/trace 的只读投影和 /api/facts 的事实原文；这里只做「怎么画」：
// 站点符号、类别调暗、actor 的人/流水线、跳到哪一页。不另存一份状态（宪法 I）。
//
// 站点符号沿用 Trace Canvas（MIT）的语汇：idea○ / task□ / agent◆ / decision◉ / note•，
// 同时给每个账本 kind 一个稳定符号与配色，颜色只表示类别，不表示真假。

import { S } from './store.js';

// 每个站点 kind 的符号、类别、中文名。
// cls 决定颜色（styles/app.css 里的 .m-* / .e-*）；它不等于过滤类别——过滤只认 FILTER_CAT。
export const KIND = {
  artifact: { sym: '○', cls: 'art', name: '制品' },
  item:     { sym: '○', cls: 'item', name: '工作项' },
  commit:   { sym: '◆', cls: 'commit', name: '提交' },
  tag:      { sym: '◈', cls: 'commit', name: 'tag' },
  build:    { sym: '▣', cls: 'build', name: '构建' },
  test:     { sym: '✓', cls: 'test', name: '测试' },
  run:      { sym: '▶', cls: 'run', name: '发起' },
  step:     { sym: '·', cls: 'run', name: '步骤' },
  waiting:  { sym: '❙', cls: 'run', name: '等待' },
  blocked:  { sym: '⊘', cls: 'fail', name: '受阻' },
  failed:   { sym: '✕', cls: 'fail', name: '失败' },
  verified: { sym: '✔', cls: 'verify', name: '可交付' },
  check:    { sym: '☑', cls: 'verify', name: '验收' },
  gate:     { sym: '⛨', cls: 'verify', name: '闸门' },
  decision: { sym: '◉', cls: 'verify', name: '决定' },
  svc:      { sym: '◇', cls: 'verify', name: '服务验收' },
  defect:   { sym: '✗', cls: 'defect', name: '缺陷' },
  fixed:    { sym: '⤶', cls: 'defect', name: '修复' },
  publish:  { sym: '▲', cls: 'release', name: '发布' },
  release:  { sym: '⬢', cls: 'release', name: '批次' },
  deploy:   { sym: '☁', cls: 'release', name: '部署' },
};

export function kindOf(k) {
  return KIND[k] || { sym: '•', cls: 'art', name: k || '事实' };
}

// 过滤类别（#136 目标 4）：提交 / 构建 / 测试 / 验收 / 缺陷 / 发布。
export const FILTERS = [
  ['commit', '提交'],
  ['build', '构建'],
  ['test', '测试'],
  ['verify', '验收'],
  ['defect', '缺陷'],
  ['release', '发布'],
];

// 站点 kind → 过滤类别。未列出的（工作项、发起、步骤、等待、受阻、失败）不参与过滤：
// 它们是骨架，任何过滤下都保持原样亮着，线路才不会被打断。
export const FILTER_CAT = {
  commit: 'commit', tag: 'commit',
  build: 'build',
  test: 'test',
  verified: 'verify', check: 'verify', gate: 'verify', decision: 'verify', svc: 'verify',
  defect: 'defect', fixed: 'defect',
  publish: 'release', release: 'release', deploy: 'release',
};

// stationVisible：没选任何过滤时全亮；选了之后，只有带过滤类别且不在选中集合里的站点被调暗。
// 调暗 = 加 class，不删除行（照 Trace Canvas 的 Show）。
export function dimmed(station, active) {
  if (!active || !active.length) return false;
  const cat = FILTER_CAT[station.kind];
  if (!cat) return false;
  return !active.includes(cat);
}

const HUMAN = new Set(['BA', 'PA', 'DA', 'SA']);

// actorInfo 解析站点作者的人/流水线身份与显示串。
//
// 优先用 /api/facts 已经解析好的 actorRole / actorDisplay（#15）——前端不再猜格式；
// 该字段还没上线（origin/main 上 /api/facts 只有原始 actor）时，退回用原始串的角色段判断，
// 显示原串，如实说「没记主体」而不是编一个名字。
export function actorInfo(station, fact) {
  if (fact && fact.actorDisplay) {
    return { display: fact.actorDisplay, machine: !HUMAN.has(fact.actorRole) };
  }
  const raw = (fact && fact.actor) || station.actor || '';
  const role = raw.split(':')[0].trim();
  return { display: raw || '（未记）', machine: !HUMAN.has(role) };
}

// navTarget 决定一个站点能跳到哪：没有目标就不返回，页面据此不渲染按钮（不画死链）。
export function navTarget(st) {
  const k = st.kind;
  // 批次 / 部署 → 发布编排（项目级）。
  if (k === 'release' || k === 'deploy') {
    return S.projId ? { view: 'orch', label: '去发布编排' } : null;
  }
  // 验收 / 缺陷 / 修复 / 闸门 / 服务验收 / 决定 → 验证页（需要这条线路是某个单元）。
  if (['check', 'defect', 'fixed', 'gate', 'svc', 'decision'].includes(k)) {
    if (!st.line || st.line === 'releases') return null;
    return { view: 'verify', pbc: st.line, label: '去验证页' };
  }
  // 带工作项号的站点 → 工作项详情。
  if (st.item) {
    return { view: 'item', id: st.item, pbc: st.line, label: '打开工作项 ' + st.item };
  }
  return null;
}

// goStation 执行跳转。切换单元由 App.vue 的 watch(S.pbcId) 触发重拉，这里不自己刷新。
export function goStation(st) {
  const t = navTarget(st);
  if (!t) return;
  if (t.pbc) S.pbcId = t.pbc;
  if (t.id) S.itemId = t.id;
  S.view = t.view;
}
