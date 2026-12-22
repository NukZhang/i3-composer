// 新建交付单元草稿的项目作用域、字段清理与回执隔离单测（Gitee #IL4SYR）。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  buildUnitCreatePayload,
  canSubmitUnitDraft,
  createUnitDraft,
  isActiveUnitDraft,
} from '../src/unitDraft.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('createUnitDraft：无项目时不建草稿，有项目时所有字段均为初始值且绑定当前项目', () => {
  assert.equal(createUnitDraft(''), null);
  assert.equal(createUnitDraft('   '), null);
  assert.deepEqual(createUnitDraft('alpha'), {
    proj: 'alpha',
    saving: false,
    fields: {
      id: '',
      name: '',
      kind: 'pbc',
      agentId: '',
      profile: '',
      responsibility: '',
    },
  });
});

test('canSubmitUnitDraft：草稿归属、提交中与当前项目必须一致，阻止跨项目与连点提交', () => {
  const draft = createUnitDraft('alpha');
  assert.equal(canSubmitUnitDraft(null, 'alpha'), false);
  assert.equal(canSubmitUnitDraft(draft, 'alpha'), true);
  assert.equal(canSubmitUnitDraft(draft, 'beta'), false);
  assert.equal(canSubmitUnitDraft(draft, ''), false);
  draft.saving = true;
  assert.equal(canSubmitUnitDraft(draft, 'alpha'), false);
});

test('buildUnitCreatePayload：切换构成时清理另一构成遗留字段，并锁定草稿归属项目', () => {
  const pbcDraft = createUnitDraft('alpha');
  pbcDraft.fields.id = 'order';
  pbcDraft.fields.name = '订单服务';
  pbcDraft.fields.kind = 'pbc';
  pbcDraft.fields.responsibility = '处理订单';
  pbcDraft.fields.profile = 'material-inbound';
  // 先切过 Agent 再切回 PBC 遗留的 agentId 必须被清掉。
  pbcDraft.fields.agentId = 'bot-a';

  assert.deepEqual(buildUnitCreatePayload(pbcDraft), {
    id: 'order',
    name: '订单服务',
    kind: 'pbc',
    agentId: '',
    profile: 'material-inbound',
    responsibility: '处理订单',
    proj: 'alpha',
  });

  const agentDraft = createUnitDraft('beta');
  agentDraft.fields.id = 'qa-bot';
  agentDraft.fields.name = '质检助手';
  agentDraft.fields.kind = 'agent';
  agentDraft.fields.agentId = 'bot-a';
  agentDraft.fields.profile = 'material-inbound';
  agentDraft.fields.responsibility = '旧职责';

  assert.deepEqual(buildUnitCreatePayload(agentDraft), {
    id: 'qa-bot',
    name: '质检助手',
    kind: 'agent',
    agentId: 'bot-a',
    profile: '',
    responsibility: '',
    proj: 'beta',
  });
});

test('isActiveUnitDraft：仅当前活跃草稿实例允许被异步回执关闭或弹错', () => {
  const first = createUnitDraft('alpha');
  const reopened = createUnitDraft('alpha');
  assert.equal(isActiveUnitDraft(first, first), true);
  assert.equal(isActiveUnitDraft(null, first), false);
  assert.equal(isActiveUnitDraft(reopened, first), false);
  assert.equal(isActiveUnitDraft(first, null), false);
});

test('ProjectsView 保持同步切项目清空草稿与模板项目归属守卫（#IL4SYR）', () => {
  const src = readSrc('views/ProjectsView.vue');
  assert.match(src, /watch\(\(\) => S\.projId,\s*\(\) => \{\s*unitDraft\.value = null;\s*\},\s*\{\s*flush:\s*'sync'\s*\}\)/);
  assert.match(src, /v-if="unitDraft && unitDraft\.proj === S\.projId"/);
  assert.match(src, /canSubmitUnitDraft\(draft, S\.projId\)/);
  assert.match(src, /buildUnitCreatePayload\(draft\)/);
  assert.match(src, /isActiveUnitDraft\(unitDraft\.value, draft\)/);
});
