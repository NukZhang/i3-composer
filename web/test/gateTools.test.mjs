import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

// 四个「人的确认闸门」（Gitee #IL41ZO）在对话工作台上的呈现不变量。
//
// 页面不消费工具名本身，只消费 actionKind 与证据里的 toolName：
//   - 决策卡的标题与载荷字段必须认得四个新 actionKind，否则卡片会显示成裸英文；
//   - 事件流里的人话标签要认得四个工具名，否则显示成「工具 · confirm_brd」。
// 这里钉住这两张表，避免以后改工具名时页面悄悄退化成英文键。
const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

const TOOLS = ['confirm_brd', 'accept_artifact', 'lock_backlog_inputs', 'propose_release'];
const ACTION_KINDS = ['confirm_brd', 'accept_artifact', 'lock_backlog_inputs', 'create_release'];

test('决策卡认得四个闸门的 actionKind，并给出中文标题', () => {
  const vue = readSrc('components/ConversationDecisions.vue');
  for (const kind of ACTION_KINDS) {
    assert.match(vue, new RegExp(`^\\s*${kind}: '[^']+',`, 'm'), `决策卡缺少 actionKind ${kind} 的标题`);
  }
  // 发布沿用既有 create_release 这个 actionKind（前端一直预留的就是它）。
  assert.match(vue, /create_release: '发起项目级发布'/);
});

test('决策卡把发布与接受相关的载荷字段摊开给人看', () => {
  const vue = readSrc('components/ConversationDecisions.vue');
  for (const field of ["'版本'", "'环境'", "'方式'", "'单元清单'"]) {
    assert.ok(vue.includes(field), `决策卡缺少载荷字段 ${field}`);
  }
  // 项目字段兼容工具回执里的 proj（发布与确认 BRD 用的是 proj）。
  assert.match(vue, /p\.projectId \|\| p\.project \|\| p\.proj/);
});

test('事件流认得四个闸门工具名', () => {
  const vue = readSrc('components/ConversationEvents.vue');
  for (const tool of TOOLS) {
    assert.match(vue, new RegExp(`^\\s*${tool}: '[^']+',`, 'm'), `事件流缺少工具标签 ${tool}`);
  }
});

// 「确认 Backlog」与「工作项存在」之间的接线（Gitee #IL46D0）。
// 页面要给出「按本版生成工作项」的入口，并如实摊开逐条结果：
// 事件流认得新工具名，BacklogEdits 认得 created / skipped / failed 三种状态。
test('对话事件流认得按草稿生成工作项的工具名', () => {
  const vue = readSrc('components/ConversationEvents.vue');
  assert.match(vue, /^\s*materialize_backlog_items: '[^']+',/m, '事件流缺少 materialize_backlog_items 标签');
});

test('对话事件流认得查询 Backlog 生成进度的工具名', () => {
  const vue = readSrc('components/ConversationEvents.vue');
  assert.match(vue, /^\s*get_backlog_generation: '[^']+',/m, '事件流缺少 get_backlog_generation 标签');
});

test('BacklogEdits 有「按本版生成工作项」入口并展示逐条结论', () => {
  const vue = readSrc('components/BacklogEdits.vue');
  assert.match(vue, /data-testid="backlog-materialize"/, '缺少生成入口');
  assert.match(vue, /data-testid="backlog-materialize-report"/, '缺少逐条结果区域');
  // 三种状态都要有对应的中文标签，failed 不能被静默吞掉。
  for (const label of ["'新建'", "'跳过'", "'失败'"]) {
    assert.ok(vue.includes(label), `逐条结果缺少状态 ${label}`);
  }
  // 生成前必须已确认：按钮的显示条件要带上 confirmedCurrent。
  assert.match(vue, /canMaterialize = computed\(\(\) =>[^;]*confirmedCurrent/);
});
