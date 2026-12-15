// Agent 工厂「当前任务」与「和这位说话」的纯函数单测（Gitee #IL2RJ3）。
// 运行：node --test web/test/agentFactory.test.mjs
//
// 这组用例只钉口径，不起浏览器：
//   - 读不到就是「判不了」，不能被当成「没有任务」；
//   - 单元/工作项/阶段三格各判各的，缺哪格只有那格写判不了；
//   - 对话链接必须显式带 agentId，否则服务端会按 SuperAgent 落账。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  DELIVERY_STAGES,
  UNKNOWN_TEXT,
  agentConversationHref,
  agentSessionLabel,
  canStartAgentConversation,
  currentTaskFields,
  productAgentCurrentTask,
  sessionBelongsToAgent,
  workerCurrentTask,
} from '../src/agentFactory.js';
import { mergeWorkerActivity } from '../src/workerFactory.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('workerCurrentTask：在途任务三段齐全时照实给出，running 透传', () => {
  const task = workerCurrentTask({
    currentTask: {
      running: true,
      unit: 'fee',
      unitName: '收费服务',
      storyId: 'US-07',
      stage: '测试执行',
      startedAt: '2026-12-15T10:00:00Z',
    },
  });
  assert.equal(task.known, true);
  assert.equal(task.running, true);
  assert.deepEqual(task.fields, { unit: '收费服务', story: 'US-07', stage: '测试执行' });
  assert.equal(task.text, '收费服务 · US-07 · 测试执行');
});

test('workerCurrentTask：无字段、unknown 或旧后端未给 currentTask 都显示「判不了」', () => {
  // 1) 服务端明确说判不了：沿用它的原因，不自己编一句。
  const unknown = workerCurrentTask({ currentTask: { unknown: true, reason: '账本里还没有这一位的执行记录' } });
  assert.equal(unknown.known, false);
  assert.equal(unknown.reason, '账本里还没有这一位的执行记录');
  assert.deepEqual(unknown.fields, { unit: UNKNOWN_TEXT, story: UNKNOWN_TEXT, stage: UNKNOWN_TEXT });

  // 2) 旧后端没有 currentTask 字段：同样是判不了，而不是「空闲」。
  const legacy = workerCurrentTask({ running: false, activeTasks: [] });
  assert.equal(legacy.known, false);
  assert.match(legacy.reason, /未提供当前任务字段/);
  assert.equal(legacy.fields.unit, UNKNOWN_TEXT);

  // 3) 三格全空但没有 unknown：仍判不了（空值不是证据）。
  const empty = workerCurrentTask({ currentTask: { running: false } });
  assert.equal(empty.known, false);
});

test('workerCurrentTask：缺哪格只有那格判不了，不拿别的格子顶替', () => {
  const task = workerCurrentTask({
    currentTask: { running: false, unit: 'fee', stage: '构建产物', finishedAt: '2026-12-15T10:05:00Z' },
  });
  assert.equal(task.known, true);
  assert.equal(task.running, false);
  assert.equal(task.fields.unit, 'fee');
  assert.equal(task.fields.story, UNKNOWN_TEXT, '工作项缺失时要写判不了，不能用单元名顶');
  assert.equal(task.fields.stage, '构建产物');

  // 单元名读不到但单元 ID 有据：显示 ID，不整格判不了。
  const named = workerCurrentTask({ currentTask: { unit: 'fee', storyId: 'US-01', stage: 'x', reason: '单元名称读不到' } });
  assert.equal(named.fields.unit, 'fee');
  assert.equal(named.reason, '单元名称读不到');
});

test('currentTaskFields：任何入参都能直接渲染成三格字符串', () => {
  assert.deepEqual(currentTaskFields(workerCurrentTask({ currentTask: { unknown: true } })),
    { unit: UNKNOWN_TEXT, story: UNKNOWN_TEXT, stage: UNKNOWN_TEXT });
  assert.deepEqual(currentTaskFields(null), { unit: UNKNOWN_TEXT, story: UNKNOWN_TEXT, stage: UNKNOWN_TEXT });
});

test('mergeWorkerActivity 把 currentTask 合并进 worker，旧响应不带时保持 undefined', () => {
  const workers = [{ id: 'x-qa', n: 'X-测试工程师', worker: {} }];
  const merged = mergeWorkerActivity(workers, {
    items: [{ agentId: 'x-qa', currentTask: { running: true, unit: 'fee', storyId: 'US-07', stage: '测试执行' } }],
  });
  assert.deepEqual(merged[0].worker.currentTask, { running: true, unit: 'fee', storyId: 'US-07', stage: '测试执行' });

  const legacy = mergeWorkerActivity(workers, { items: [{ agentId: 'x-qa', running: false }] });
  assert.equal(legacy[0].worker.currentTask, undefined, '旧响应不该被补出一个假的当前任务');
  assert.equal(workerCurrentTask(legacy[0].worker).known, false);
});

test('productAgentCurrentTask：交付 Agent 报所属单元与五阶段进度，工作项判不了', () => {
  assert.deepEqual(DELIVERY_STAGES, ['方案', '原型', '构建', '验证', '发布']);

  const running = productAgentCurrentTask(
    { id: 'dun-agent', n: '催缴话术 Agent', st: ['done', 'done', 'doing', 'todo', 'todo'] },
    { id: 'dun', name: '催缴话术 Agent' },
  );
  assert.equal(running.known, true);
  assert.deepEqual(running.fields, { unit: '催缴话术 Agent', story: UNKNOWN_TEXT, stage: '构建' });

  const delivered = productAgentCurrentTask(
    { st: ['done', 'done', 'done', 'done', 'done'] }, { id: 'x', name: '质检 Agent' },
  );
  assert.equal(delivered.fields.stage, '已交付');

  // 没有 doing 时停在已完成的最后一步，不编一个「当前阶段」。
  const stalled = productAgentCurrentTask({ st: ['done', 'done', 'todo', 'todo', 'todo'] }, { id: 'x', name: 'U' });
  assert.equal(stalled.fields.stage, '原型已完成');

  // 既没挂单元也没有阶段投影：整行判不了。
  const loose = productAgentCurrentTask({ st: [] }, null);
  assert.equal(loose.known, false);
  assert.match(loose.reason, /还没挂到交付单元/);
  assert.equal(loose.fields.unit, UNKNOWN_TEXT);
});

test('agentConversationHref 显式带 agentId，超级 Agent 也不省', () => {
  const href = agentConversationHref('x-fe');
  const url = new URL(href, 'http://localhost');
  assert.equal(url.pathname, '/conversation');
  assert.equal(url.searchParams.get('view'), 'chat');
  assert.equal(url.searchParams.get('agentId'), 'x-fe');
  assert.equal(url.searchParams.get('project'), null, '具体 Agent 只开无项目绑定的会话');

  const withSession = new URL(agentConversationHref('x-fe', { session: 'ABC' }), 'http://localhost');
  assert.equal(withSession.searchParams.get('session'), 'ABC');
  assert.equal(agentSessionLabel('superagent'), 'SuperAgent');
  assert.equal(agentSessionLabel('x-fe', 'X-全栈工程师'), 'X-全栈工程师');
  assert.equal(agentSessionLabel('x-fe', ''), 'x-fe', '名字读不到时退回 ID，不编名字');
});

test('sessionBelongsToAgent 只认服务端回执的 agentId', () => {
  assert.equal(sessionBelongsToAgent({ agentId: 'x-fe' }, 'x-fe'), true);
  assert.equal(sessionBelongsToAgent({ agentId: 'superagent' }, 'x-fe'), false);
  assert.equal(sessionBelongsToAgent({}, 'x-fe'), false);
  assert.equal(sessionBelongsToAgent({ agentId: 'x-fe' }, ''), false);
});

test('canStartAgentConversation：无 id 或已停用就不给入口', () => {
  assert.equal(canStartAgentConversation({ id: 'x-fe' }), true);
  assert.equal(canStartAgentConversation({ id: 'x-fe', worker: { enabled: false } }), false);
  assert.equal(canStartAgentConversation({ id: '' }), false);
  assert.equal(canStartAgentConversation(null), false);
});

test('工厂页与 Agent 详情页都挂了当前任务三段与对话入口（源码不变量）', () => {
  const workers = readSrc('views/WorkersView.vue');
  assert.match(workers, /worker-current-task-/);
  assert.match(workers, /agent-current-task-/);
  assert.match(workers, /worker-converse-btn-/);
  assert.match(workers, /agent-converse-btn-/);
  const agent = readSrc('views/AgentView.vue');
  assert.match(agent, /agent-converse-btn/);
  assert.match(agent, /agent-current-task/);
  // 入口不新增页面/路由：只复用既有的 /conversation 与 agentId 参数。
  assert.doesNotMatch(workers, /views\/[A-Z][A-Za-z]+Factory/);
});

test('对话工作台按 agentId 建会话并把当事人写进页头（源码不变量）', () => {
  const workspace = readSrc('views/ConversationWorkspace.vue');
  assert.match(workspace, /targetAgentId/);
  assert.match(workspace, /agentId: targetAgentId\.value/);
  assert.match(workspace, /conversationTitle/);
  // URL 指定了当事人就先补名字：页头第一帧就该说清是谁，不能先显示 ID 再跳成名字。
  assert.match(workspace, /resolveAgentName\(targetAgentId\.value\)/);
  // 带 agentId 进来时直接新建，不自动选中历史里的第一条——那可能是跟另一位说的话。
  assert.match(workspace, /targetAgentId\.value && targetAgentId\.value !== 'superagent'[\s\S]{0,160}await createSession\(\)/);
  const client = readSrc('sessionClient.js');
  assert.match(client, /if \(agentId && !projectId\) body\.agentId = agentId;/);
});