// 团队工作空间首页（Gitee #IL2RJE）展示层与契约单测。
// 运行：node --test web/test/workspaceHome.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  workspaceUseLabel,
  workspaceVisibilityMeta,
  workspaceSummaryCards,
  normalizeAgentRows,
  normalizeIssueRows,
  normalizeReleaseRows,
  formatMemberRow,
  formatMemberHistoryRow,
  normalizeIntegrationSlots,
  createMemberForm,
  canSubmitMemberForm,
  buildAddMemberPayload,
} from '../src/workspaceHome.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const webSrc = (rel) => fs.readFileSync(path.join(__dirname, '..', 'src', rel), 'utf8');

test('workspaceVisibilityMeta 与 workspaceUseLabel 准确区分私有/共享/公开与用途', () => {
  assert.equal(workspaceUseLabel('team'), '团队空间');
  assert.equal(workspaceUseLabel('org'), '客户/园区');
  assert.equal(workspaceVisibilityMeta({ private: true }).label, '私有');
  assert.equal(workspaceVisibilityMeta({ private: true }).isPrivate, true);
  assert.equal(workspaceVisibilityMeta({ shared: true }).label, '共享');
  assert.equal(workspaceVisibilityMeta({}).label, '公开');
  assert.equal(workspaceVisibilityMeta(null).label, '判不了');
});

test('workspaceSummaryCards 缺失或 unknown 时显式显示「判不了」，绝不判绿', () => {
  const emptyCards = workspaceSummaryCards(null);
  assert.equal(emptyCards.length, 4);
  for (const c of emptyCards) {
    assert.equal(c.value, '判不了');
    assert.equal(c.unknown, true);
    assert.notEqual(c.tone, 't-ok');
  }

  const unknownHome = {
    workspace: { id: 'w1', name: '新团队' },
    members: [{ kind: 'human', id: 'PA' }],
    agentActivity: { unknown: true, statusText: '判不了', reason: '暂无执行记录', items: [] },
    issues: { unknown: true, statusText: '判不了', reason: '暂无单元', items: [] },
    releases: { unknown: true, statusText: '判不了', reason: '暂无发布批次', batches: [] },
  };
  const cards = workspaceSummaryCards(unknownHome);
  assert.equal(cards[0].value, '1');
  assert.equal(cards[0].sub, '人 1 · Agent 0');
  for (const c of cards.slice(1)) {
    assert.equal(c.value, '判不了');
    assert.equal(c.unknown, true);
    assert.notEqual(c.tone, 't-ok');
  }
});

test('normalizeAgentRows 合并 /api/workers/activity 实时在跑状态并保留「判不了」语义', () => {
  const missing = normalizeAgentRows(null);
  assert.equal(missing.unknown, true);
  assert.equal(missing.statusText, '判不了');

  const home = {
    agentActivity: {
      source: 'ledger + /api/workers/activity',
      unknown: false,
      items: [
        { agentId: 'x-fe', name: 'X-全栈工程师', agentScope: 'platform', status: 'idle', statusText: '空闲', running: false },
        { agentId: 'x-ba', name: 'X-业务分析工程师', agentScope: 'platform', status: 'unknown', statusText: '判不了', unknown: true, reason: '无记录' },
        { agentId: 'qa-agent', name: '交付质检 Agent', agentScope: 'delivery', status: 'published', statusText: '已发布 · 放量 100%' },
      ],
    },
  };
  const live = {
    items: [
      {
        agentId: 'x-fe',
        running: true,
        activeCount: 1,
        effectiveModel: 'gpt-5',
        currentTask: { running: true, unit: 'fee', unitName: '收费缴费', storyId: 'US-1', stage: 'build' },
      },
    ],
  };
  const res = normalizeAgentRows(home, live);
  assert.equal(res.unknown, false);
  assert.equal(res.runningCount, 1);
  assert.equal(res.unknownCount, 1);
  assert.equal(res.items[0].status, 'running');
  assert.equal(res.items[0].statusText, '运行中');
  assert.equal(res.items[0].currentTask.storyId, 'US-1');
  assert.equal(res.items[1].unknown, true);
  assert.equal(res.items[1].statusText, '判不了');
  assert.notEqual(res.items[1].tone, 't-ok');
  assert.equal(res.items[2].tone, 't-ok');
});

test('normalizeIssueRows 按阻塞、仓库 Issue、Ginloop 内创建筛选并保留「判不了」', () => {
  assert.equal(normalizeIssueRows(null).statusText, '判不了');
  const home = {
    issues: {
      unknown: false,
      statusText: '3 条待办',
      totalItems: 5,
      pendingCount: 3,
      blockedCount: 1,
      repoIssueCount: 1,
      items: [
        { id: 'US-1', blocked: '等待确认', source: { kind: 'issue', number: '12' } },
        { id: 'US-2', source: null },
        { id: 'US-3', status: { phase: 'doing' } },
      ],
    },
  };
  assert.equal(normalizeIssueRows(home, 'all').items.length, 3);
  assert.equal(normalizeIssueRows(home, 'blocked').items.map((x) => x.id).join(','), 'US-1');
  assert.equal(normalizeIssueRows(home, 'issue').items.map((x) => x.id).join(','), 'US-1');
  assert.equal(normalizeIssueRows(home, 'i3').items.map((x) => x.id).join(','), 'US-2,US-3');
});

test('normalizeReleaseRows 区分生效/失败/回滚并在缺失时返回「判不了」', () => {
  const empty = normalizeReleaseRows({ releases: { unknown: true, reason: '账本中暂无发布批次' } });
  assert.equal(empty.unknown, true);
  assert.equal(empty.statusText, '判不了');

  const populated = normalizeReleaseRows({
    releases: {
      unknown: false,
      status: 'failed',
      statusText: '最近批次失败',
      totalCount: 3,
      activeCount: 1,
      failedCount: 1,
      rolledbackCount: 1,
      batches: [
        { id: 'b3', status: 'failed', reason: '健康检查失败' },
        { id: 'b2', status: 'rolledback' },
        { id: 'b1', status: 'active' },
      ],
      recentFailures: [{ id: 'b3', status: 'failed', reason: '健康检查失败' }],
    },
  });
  assert.equal(populated.unknown, false);
  assert.equal(populated.batches[0].statusLabel, '失败');
  assert.equal(populated.batches[0].tone, 't-err');
  assert.equal(populated.batches[1].statusLabel, '已回滚');
  assert.equal(populated.batches[1].tone, 't-warn');
  assert.equal(populated.batches[2].statusLabel, '已生效');
  assert.equal(populated.batches[2].tone, 't-ok');
});

test('formatMemberRow、formatMemberHistoryRow 与成员表单构建校验', () => {
  const human = formatMemberRow({ kind: 'human', id: 'BA', name: 'BA 业务', access: 'viewer' });
  assert.equal(human.isHuman, true);
  assert.equal(human.accessLabel, '只读');

  const agent = formatMemberRow({ kind: 'agent', id: 'qa-agent', name: '质检 Agent', agentScope: 'delivery' });
  assert.equal(agent.isHuman, false);
  assert.equal(agent.kindLabel, '交付 Agent');

  const evAdd = formatMemberHistoryRow({ seq: 5, action: 'added', actor: 'PA', kind: 'human', memberId: 'BA', memberName: 'BA 业务', access: 'member', note: '入组' });
  assert.equal(evAdd.actionLabel, '新增成员');
  assert.match(evAdd.summary, /BA 业务/);

  const evDel = formatMemberHistoryRow({ seq: 6, action: 'removed', actor: 'PA', kind: 'agent', memberId: 'x-fe', memberName: 'X-全栈工程师', agentScope: 'platform' });
  assert.equal(evDel.actionLabel, '移除成员');
  assert.match(evDel.summary, /X-全栈工程师/);

  const evVis = formatMemberHistoryRow({ seq: 7, action: 'visibility', actor: 'PA', private: true });
  assert.equal(evVis.actionLabel, '可见性变更');
  assert.match(evVis.summary, /私有/);

  const f = createMemberForm('human');
  assert.equal(canSubmitMemberForm(f), false);
  f.id = 'ba';
  f.access = 'admin';
  f.note = ' 负责人 ';
  assert.equal(canSubmitMemberForm(f), true);
  assert.deepEqual(buildAddMemberPayload(f), { kind: 'human', id: 'BA', role: 'BA', access: 'admin', note: '负责人' });

  const af = createMemberForm('agent');
  af.id = 'x-fe';
  assert.deepEqual(buildAddMemberPayload(af), { kind: 'agent', id: 'x-fe' });
});

test('normalizeIntegrationSlots 保证未接入工具显式标注「未接入」且无半截按钮', () => {
  const slots = normalizeIntegrationSlots({
    integrations: [
      { id: 'gitlab', name: 'GitLab 工作空间集成', status: 'not_integrated', integrated: false, capabilities: ['群组发现'], note: '未接入' },
      { id: 'im_notify', name: 'IM 协作', status: 'not_integrated', integrated: false, note: '未接入' },
    ],
  });
  assert.equal(slots.length, 2);
  for (const s of slots) {
    assert.equal(s.integrated, false);
    assert.equal(s.statusText, '未接入');
    assert.equal(s.actionable, false);
    assert.notEqual(s.tone, 't-ok');
  }
});

test('团队工作空间视图、侧栏入口、API 契约与明暗主题样式不变量（#IL2RJE）', () => {
  const view = webSrc('views/WorkspaceView.vue');
  const sidebar = webSrc('components/Sidebar.vue');
  const app = webSrc('App.vue');
  const apiJs = webSrc('api.js');
  const storeJs = webSrc('store.js');

  for (const anchor of [
    'data-testid="workspace-view"',
    'data-testid="workspace-summary"',
    'data-testid="workspace-agents"',
    'data-testid="workspace-issues"',
    'data-testid="workspace-releases"',
    'data-testid="workspace-integrations"',
    'data-testid="workspace-members"',
    'data-testid="workspace-member-history"',
  ]) {
    assert.ok(view.includes(anchor), `WorkspaceView.vue 缺少锚点 ${anchor}`);
  }
  assert.ok(view.includes('判不了'), 'WorkspaceView.vue 必须显式展示「判不了」');
  assert.ok(view.includes('未接入'), 'WorkspaceView.vue 必须显式标注「未接入」');
  // 集成位区域不得出现半截不可用按钮。
  const integBlock = view.slice(
    view.indexOf('data-testid="workspace-integrations"'),
    view.indexOf('data-testid="workspace-members"'),
  );
  assert.ok(!/<button\b/i.test(integBlock), '外部工具集成位不得包含半截按钮');
  // 样式使用 CSS 变量以兼容明/暗双主题，不写死背景/字色 hex。
  const styleBlock = view.slice(view.indexOf('<style'));
  assert.ok(!/#[0-9a-fA-F]{3,6}\b/.test(styleBlock), 'WorkspaceView 样式必须使用主题 CSS 变量而非硬编码颜色');

  assert.ok(sidebar.includes('openWorkspace('), 'Sidebar.vue 必须提供进入团队工作空间首页的入口');
  assert.ok(app.includes('workspace: WorkspaceView'), 'App.vue 必须注册 WorkspaceView');
  assert.ok(apiJs.includes('/api/workspaces/') && apiJs.includes('/members') && apiJs.includes('/home'), 'api.js 必须暴露工作空间首页与成员接口');
  assert.ok(storeJs.includes("workspace: 'workspace'"), 'store.js 必须注册 workspace 视图路由映射');
});
