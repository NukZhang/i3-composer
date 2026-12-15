import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

// 空对话建项目（Gitee #IL31O0）在对话工作台上的呈现不变量：
// 绑定前的单轮转录与绑定后的事件流要一起显示；补绑后左栏与 URL 要跟着新项目走。
const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('补绑会话同时呈现绑定前的单轮转录与绑定后的事件流', () => {
  const vue = readSrc('views/ConversationWorkspace.vue');
  assert.match(vue, /<template v-else-if="binding && events\.length">/);
  assert.match(vue, /<ol v-if="turns\.length" class="conversation-turns"/);
  assert.match(vue, /<ConversationEvents :events="events"/);
  assert.match(vue, /if \(summary\.rebound\) await loadReboundTurns\(summary\)/);
  // 补绑那一次刷新要重读左栏导航与历史会话，否则新项目不在侧栏。
  assert.match(vue, /if \(wasUnbound\) \{\s*\n\s*await loadNav\(\);/);
  assert.match(vue, /async function loadReboundTurns/);
});

test('空对话的输入提示与工具标签说明「对话内建项目」', () => {
  const vue = readSrc('views/ConversationWorkspace.vue');
  assert.match(vue, /帮我建个项目/);
  const events = readSrc('components/ConversationEvents.vue');
  for (const label of ['新建项目', '新建工作空间', '新建交付单元']) {
    assert.ok(events.includes(`'${label}'`), `工具标签缺少 ${label}`);
  }
  assert.match(events, /if \(target\.view === 'projects'\) return target\.projectId \? '查看项目 →'/);
});
