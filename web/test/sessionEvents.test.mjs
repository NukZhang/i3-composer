// sessionEvents 单测（Gitee #IL4912）：系统消息标题按服务端下发的 systemKind 分族。
// 运行：node --test web/test/sessionEvents.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { DEFAULT_SYSTEM_LABEL, systemSpeakerLabel } from '../src/sessionEvents.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));

test('流水线终态与决策结论的标题分得开', () => {
  assert.equal(systemSpeakerLabel({ systemKind: 'item.run.verified' }), '系统 · 流水线跑完');
  assert.equal(systemSpeakerLabel({ systemKind: 'item.run.blocked' }), '系统 · 流水线受阻');
  // 决策结论沿用原来的标题：老账本里只有这一族，不能因为新增一族就把旧标题改掉。
  assert.equal(systemSpeakerLabel({ systemKind: 'decision.approved' }), DEFAULT_SYSTEM_LABEL);
});

test('出处缺失或未知时回落成决策结论，不猜别的', () => {
  assert.equal(systemSpeakerLabel({}), DEFAULT_SYSTEM_LABEL);
  assert.equal(systemSpeakerLabel(undefined), DEFAULT_SYSTEM_LABEL);
  assert.equal(systemSpeakerLabel({ systemKind: 'item.run.whatever' }), DEFAULT_SYSTEM_LABEL);
  assert.equal(DEFAULT_SYSTEM_LABEL, '系统 · 决策结论');
});

test('组件用同一份判定，不在模板里另写一套', () => {
  const vue = fs.readFileSync(path.resolve(__dirname, '../src/components/ConversationEvents.vue'), 'utf8');
  assert.match(vue, /systemSpeakerLabel\(event\.data\)/);
  // 模板里不再写死「决策结论」这个字符串：改标题只改模块一处。
  const template = vue.slice(vue.indexOf('<template>'));
  assert.doesNotMatch(template, /系统 · 决策结论/);
});
