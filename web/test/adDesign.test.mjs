// AD 设计视图的展示层纯函数（Gitee #IL48ZS 阶段 P8）。
// 运行：node --test web/test/adDesign.test.mjs
//
// 七组断言，每组都盖正常 / 空 / 判不了三态：
//   - 图源首行必须是合法 mermaid 语法（flowchart / erDiagram / sequenceDiagram）；
//   - 分组只按服务端字段，空方向单独成组，不替人猜；
//   - 判不了必须显式 unknown，不能用空数组冒充「没有」。
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  apiGroups,
  authorizationSummary,
  conceptColorText,
  conceptDiagram,
  coverageRows,
  diffRows,
  drawerPatch,
  erDiagram,
  eventGroups,
  gateSummary,
  grantRows,
  riskTable,
  runSummary,
  sequenceSource,
  severityText,
  sourceNote,
  stageProgress,
  systemDiagram,
  traceTable,
} from '../src/adDesign.js';

const MERMAID_HEAD = /^(flowchart|graph|erDiagram|sequenceDiagram)\b/;

// sampleView 是一份服务端视图的形状（字段名与 domain.ADDesignWorkbenchView 一致）。
function sampleView() {
  return {
    unit: 'bpa',
    version: '1.0.2',
    source: 'structure',
    authority: 'structure',
    authorityText: '以结构化契约为准',
    confirmed: true,
    legacy: false,
    schemaVersion: 2,
    coverage: {
      schemaVersion: 2,
      legacy: false,
      blocks: [
        { name: 'pbcs', count: 2, present: true },
        { name: 'aggregates', count: 1, present: true },
        { name: 'tables', count: 1, present: true },
        { name: 'concepts', count: 0, present: false },
      ],
      missing: ['concepts'],
    },
    authorization: { unit: 'bpa', authorized: true, source: 'grant', adVersion: '1.0.2', digest: 'sha256:x' },
    grants: [
      { grantId: 'ADG-bpa-1', adVersion: '1.0.2', by: 'PA', at: '12-18 10:00', revoked: true,
        revocation: { reason: 'content-changed' }, superseded: true, supersededBy: 'ADG-bpa-2' },
      { grantId: 'ADG-bpa-2', adVersion: '1.0.2', by: 'PA', at: '12-18 11:00' },
    ],
    strategic: { domains: [], subdomains: [], boundedContexts: [], contextMappings: [], pbcs: [] },
    concepts: [
      { id: 'CON-001', name: '验收单', color: 'party_place_thing' },
      { id: 'CON-002', name: '验收结论' },
    ],
    conceptRelations: [{ id: 'CREL-001', fromConceptId: 'CON-001', toConceptId: 'CON-002', kind: 'has' }],
    pbcGroups: [
      {
        pbc: { id: 'PBC-001', name: '验收', responsibility: '负责验收', aggregateCount: 1, tableCount: 1 },
        components: [{ id: 'CMP-001', name: '验收服务', ownerPbcId: 'PBC-001' }],
        aggregates: [{ id: 'AGG-001', name: '验收单', root: '验收单', pbcId: 'PBC-001' }],
        tables: [{
          id: 'TBL-001', name: 'acceptance', pbcId: 'PBC-001',
          columns: [{ id: 'COL-001', name: 'id', type: 'bigint', primaryKey: true }],
        }],
        domainServices: [],
        commands: [],
        apis: [],
        events: [],
        datastores: [{ id: 'DST-001', name: '验收库' }],
        middleware: [],
        sequences: [],
      },
      {
        pbc: { id: 'PBC-002', name: '通知' },
        components: [{ id: 'CMP-002', name: '通知服务', ownerPbcId: 'PBC-002' }],
        aggregates: [],
        tables: [],
        domainServices: [],
        commands: [],
        apis: [],
        events: [],
        datastores: [],
        middleware: [],
        sequences: [],
      },
    ],
    ungrouped: { valueObjects: [], domainServices: [], commands: [], invariants: [], stateTransitions: [], domainEvents: [] },
    unowned: { datastores: [{ id: 'DST-009', name: '无主库' }], middleware: [] },
    apis: {
      northSouth: [{
        id: 'API-001', name: '提交验收', method: 'POST', path: '/api/accept',
        providerPbcId: 'PBC-001', consumers: ['PBC-002'], schema: 'openapi.yaml#/x',
        errors: [{ code: '409', meaning: '重复提交' }],
      }],
      eastWest: [],
      unlabeled: [{ id: 'API-002', method: 'GET', path: '/api/accept/status', providerPbcId: 'PBC-001' }],
    },
    events: {
      published: [{ id: 'EVT-001', topic: 'accept.submitted', direction: 'pub', producerPbcId: 'PBC-001', consumers: ['PBC-002'] }],
      subscribed: [],
      unlabeled: [{ id: 'EVT-002', topic: 'notice.sent' }],
    },
    design: {
      components: [{ id: 'CMP-001', name: '验收服务' }],
      pbcs: [{ id: 'PBC-001', name: '验收' }],
      actors: [{ id: 'ACT-001', name: '承包商' }],
      datastores: [{ id: 'DST-001', name: '验收库' }],
      middleware: [],
    },
    sequences: {
      system: [{ id: 'SSEQ-001', name: '提交验收', messages: [{ id: 'MSG-001', from: 'ACT-001', to: 'CMP-001', kind: 'sync', ref: 'POST /api/accept' }] }],
      pbc: [{ id: 'PSEQ-001', name: '域内提交', pbcId: 'PBC-001', messages: [{ id: 'MSG-002', from: 'CMP-001', to: 'DST-001', kind: 'async' }] }],
    },
    at: {
      scenarios: [{ id: 'AT-001', name: '重复提交被拒绝', given: '已提交一次', when: '再次提交', then: '返回 409' }],
      risks: [
        { kind: 'permission', label: '权限 / 租户隔离', applicable: true, covered: true, evidence: ['AT-001'] },
        { kind: 'illegal_state', label: '非法状态迁移', applicable: true, covered: false, missing: [{ path: 'aggregates[0]', text: '缺场景' }] },
        { kind: 'idempotency', label: '幂等 / 重复提交', applicable: false, reason: '设计里没有幂等口径' },
        { kind: 'async_retry', label: '异步、重试与补偿', applicable: true, waived: true, reason: '本单元没有异步失败路径（PA）' },
      ],
      traceRows: [
        { requirement: 'REQ-001 提交', useCases: 'UC-001', scenarios: 'AT-001', resources: 'AGG-001、TBL-001', gaps: [] },
        { requirement: 'REQ-002 查看', useCases: '缺口', scenarios: '缺口', resources: '缺口', gaps: ['useCases', 'scenarios', 'resources'] },
      ],
      traceAvailable: true,
    },
    validation: {
      issues: [
        { code: 'PBC_NO_RESPONSIBILITY', path: 'pbcs[1]', severity: 'block', blocks: ['confirm', 'authorize', 'codegen'], text: 'PBC 没写职责' },
        { code: 'AT_SCENARIO_NO_REFERENCE', path: 'acceptanceScenarios[0]', severity: 'warn', text: '场景没回指' },
      ],
      authorizeBlocking: [
        { code: 'PBC_NO_RESPONSIBILITY', path: 'pbcs[1]', severity: 'block', blocks: ['confirm', 'authorize', 'codegen'], text: 'PBC 没写职责' },
      ],
      gates: { draft: 0, confirm: 1, authorize: 1, codegen: 1 },
    },
  };
}

// ---------- 图源 ----------

test('systemDiagram：首行是 flowchart，端在边界外、PBC 内各服务是独立节点', () => {
  const d = systemDiagram(sampleView());
  assert.ok(d.ok, d.text);
  const lines = d.source.split('\n');
  assert.match(lines[0], MERMAID_HEAD);
  assert.ok(lines[0].startsWith('flowchart'), lines[0]);
  // 端的节点在「系统边界」subgraph 之外：它出现在 end 之后。
  const endIdx = lines.indexOf('  end');
  const endNode = lines.findIndex((l) => l.includes('(["端"])'));
  assert.ok(endNode > endIdx, '端应画在系统边界外：\n' + d.source);
  // 两个 PBC 的服务各自是节点（不合成一个框）。
  assert.ok(d.source.includes('验收服务') && d.source.includes('通知服务'), d.source);
  assert.ok(d.source.includes('无主资源'), '无主资源要单独列出：\n' + d.source);
});

test('systemDiagram：没有 PBC 也没有接口时显式判不了', () => {
  const d = systemDiagram({ pbcGroups: [], apis: { northSouth: [], eastWest: [], unlabeled: [] } });
  assert.equal(d.ok, false);
  assert.equal(d.unknown, 'unknown');
  assert.equal(d.source, '');
  assert.equal(systemDiagram(null).unknown, 'unknown');
});

test('conceptDiagram：首行 flowchart，颜色只按 color 上色，空值标未定色', () => {
  const d = conceptDiagram(sampleView());
  assert.ok(d.ok, d.text);
  assert.match(d.source.split('\n')[0], MERMAID_HEAD);
  assert.ok(d.source.includes('未定色'), d.source);
  assert.ok(d.source.includes('classDef'), '有颜色的概念要出 classDef：\n' + d.source);
  assert.ok(d.text.includes('1 个未定色'), d.text);
  // 没有概念时判不了。
  const empty = conceptDiagram({ concepts: [] });
  assert.equal(empty.ok, false);
  assert.equal(empty.unknown, 'unknown');
});

test('erDiagram：首行 erDiagram，只出这个 PBC 的表', () => {
  const view = sampleView();
  const d = erDiagram(view, 'PBC-001');
  assert.ok(d.ok, d.text);
  assert.equal(d.source.split('\n')[0], 'erDiagram');
  assert.ok(d.source.includes('acceptance'), d.source);
  // 没有表的 PBC 与不存在的 PBC 都判不了。
  assert.equal(erDiagram(view, 'PBC-002').ok, false);
  assert.equal(erDiagram(view, 'PBC-404').unknown, 'unknown');
  assert.equal(erDiagram(null, 'PBC-001').ok, false);
});

test('sequenceSource：系统 / 域内都出 sequenceDiagram，参与者换成名字', () => {
  const view = sampleView();
  const sys = sequenceSource(view.sequences.system[0], 'system', view);
  assert.ok(sys.ok, sys.text);
  assert.equal(sys.source.split('\n')[0], 'sequenceDiagram');
  assert.ok(sys.source.includes('承包商'), sys.source);
  const pbc = sequenceSource(view.sequences.pbc[0], 'pbc', view);
  assert.ok(pbc.ok, pbc.text);
  assert.ok(pbc.source.includes('-->>'), 'async 用虚线箭头：\n' + pbc.source);
  // 没有消息时判不了。
  assert.equal(sequenceSource({ id: 'SSEQ-9', messages: [] }, 'system', view).ok, false);
  assert.equal(sequenceSource(null, 'system', view).unknown, 'unknown');
});

// ---------- 分组 ----------

test('apiGroups：空方向单独成组，不替人猜', () => {
  const g = apiGroups(sampleView());
  assert.equal(g.known, true);
  assert.equal(g.northSouth.length, 1);
  assert.equal(g.eastWest.length, 0);
  assert.equal(g.unlabeled.length, 1);
  const none = apiGroups({});
  assert.equal(none.known, false);
  assert.equal(none.unknown, 'unknown');
  assert.deepEqual(none.northSouth, []);
});

test('eventGroups：发布 / 订阅 / 未标方向三组', () => {
  const g = eventGroups(sampleView());
  assert.equal(g.published.length, 1);
  assert.equal(g.subscribed.length, 0);
  assert.equal(g.unlabeled.length, 1);
  assert.equal(eventGroups(null).known, false);
});

// ---------- 表格与结论 ----------

test('riskTable：适用 / 覆盖 / 豁免 / 缺口四态都有，缺口语义来自服务端', () => {
  const t = riskTable(sampleView().at.risks);
  assert.equal(t.known, true);
  const verdicts = t.rows.map((r) => r.verdict);
  assert.deepEqual(verdicts, ['已覆盖', '缺口', '不适用', '豁免']);
  assert.equal(t.rows[1].gapCount, 1);
  assert.ok(t.text.includes('1 类缺口'), t.text);
  const none = riskTable([]);
  assert.equal(none.known, false);
  assert.equal(none.unknown, 'unknown');
});

test('traceTable：没有需求时判不了，缺口列原文保留', () => {
  const t = traceTable(sampleView());
  assert.equal(t.known, true);
  assert.equal(t.rows.length, 2);
  assert.deepEqual(t.rows[1].gaps, ['useCases', 'scenarios', 'resources']);
  const unavailable = traceTable({ at: { traceAvailable: false, traceRows: [] } });
  assert.equal(unavailable.known, false);
  assert.ok(unavailable.text.includes('判不了'), unavailable.text);
  assert.equal(traceTable(null).unknown, 'unknown');
});

test('gateSummary：三道闸阻断数 + 阻断/提示分组', () => {
  const g = gateSummary(sampleView().validation);
  assert.equal(g.known, true);
  assert.deepEqual(g.gates.map((x) => x.key), ['confirm', 'authorize', 'codegen']);
  assert.equal(g.gates[1].count, 1);
  assert.equal(g.blocking.length, 1);
  assert.equal(g.warnings.length, 1);
  assert.equal(g.draftBlocking, 0);
  const none = gateSummary(null);
  assert.equal(none.known, false);
  assert.equal(none.unknown, 'unknown');
});

test('severityText 只翻展示名，不按 code 判规则', () => {
  assert.equal(severityText('block'), '阻断');
  assert.equal(severityText('confirm'), '待确认');
  assert.equal(severityText('warn'), '提示');
  assert.equal(severityText(''), '—');
});

// ---------- 授权 / 来源 / 覆盖 ----------

test('authorizationSummary：已授权 / 迁移口径 / 未授权三态', () => {
  const ok = authorizationSummary(sampleView());
  assert.equal(ok.state, '已授权');
  assert.equal(ok.legacy, false);
  const legacy = authorizationSummary({ authorization: { authorized: true, source: 'legacy', legacy: true } });
  assert.equal(legacy.state, '已授权（迁移口径）');
  assert.equal(legacy.legacy, true);
  const no = authorizationSummary({ authorization: { authorized: false, reason: '这一版没有被授权' } });
  assert.equal(no.state, '未授权');
  assert.equal(no.detail, '这一版没有被授权');
  assert.equal(authorizationSummary(null).unknown, 'unknown');
});

test('grantRows：被撤销与被取代都要看得见', () => {
  const rows = grantRows(sampleView().grants);
  assert.equal(rows[0].state, '已撤销');
  assert.equal(rows[0].revokeReason, 'content-changed');
  assert.equal(rows[1].state, '当前有效');
  assert.deepEqual(grantRows(null), []);
});

test('sourceNote：结构 / 草稿 / 预填三种来源都说清确认状态', () => {
  assert.equal(sourceNote(sampleView()).confirmed, true);
  assert.equal(sourceNote({ source: 'draft' }).text, '未确认草稿');
  assert.equal(sourceNote({ source: 'preview' }).confirmed, false);
  assert.equal(sourceNote(null).tone, 't-gray');
});

test('coverageRows：缺失块单独列出，不把「没写」说成「写了 0 条」', () => {
  const c = coverageRows(sampleView());
  assert.equal(c.known, true);
  assert.equal(c.present.length, 3);
  assert.equal(c.missing.length, 1);
  assert.equal(c.missing[0].name, 'concepts');
  assert.equal(coverageRows({}).known, false);
  assert.equal(coverageRows(null).unknown, 'unknown');
});

test('conceptColorText：空颜色显示未定色', () => {
  assert.equal(conceptColorText('role'), '角色');
  assert.equal(conceptColorText(''), '未定色');
  assert.equal(conceptColorText('rainbow'), '未定色');
});

// ---------- 差异与阶段 ----------

test('diffRows：按块摆行，子对象挂在父条目上，三态都有', () => {
  const diff = {
    blocks: ['pbcs'],
    byBlock: {
      pbcs: [{
        kind: 'modified', block: 'pbcs', id: 'PBC-001', key: 'id:PBC-001', path: 'pbcs[0]',
        changes: [{ field: 'name', before: '验收', after: '验收（改名）' }],
        children: [{ kind: 'added', block: 'pbcs', id: 'PBC-009', key: 'id:PBC-009', path: 'pbcs[0].children[0]' }],
      }],
    },
    added: 1, removed: 0, modified: 1,
  };
  const d = diffRows(diff);
  assert.equal(d.known, true);
  assert.equal(d.rows.length, 2);
  assert.equal(d.rows[1].depth, 1);
  assert.equal(d.rows[0].changes[0].after, '验收（改名）');
  assert.ok(d.text.includes('修改 1'), d.text);
  assert.equal(diffRows(null).unknown, 'unknown');
});

test('stageProgress：A–F 六阶段，续跑以最后一条记录为准', () => {
  const p = stageProgress({
    stages: [
      { stage: 'A', state: 'finished', at: '10:00' },
      { stage: 'B', state: 'failed', at: '10:01' },
      { stage: 'B', state: 'finished', at: '10:05', corrections: 1 },
    ],
  });
  assert.equal(p.length, 6);
  assert.equal(p[0].state, 'done');
  assert.equal(p[1].state, 'done');
  assert.equal(p[1].corrections, 1);
  assert.equal(p[2].state, 'pending');
  assert.equal(stageProgress(null).every((x) => x.state === 'pending'), true);
});

test('runSummary：blocked 能重试、running 能取消', () => {
  const blocked = runSummary({ run: { state: 'blocked', stage: 'C' }, detail: '阶段 C 有阻断' });
  assert.equal(blocked.canResume, true);
  assert.equal(blocked.canCancel, false);
  assert.equal(blocked.text, '停在阻断阶段');
  const running = runSummary({ run: { state: 'running', stage: 'B' } });
  assert.equal(running.canCancel, true);
  assert.equal(running.canResume, false);
  assert.equal(runSummary(null).unknown, 'unknown');
});

test('drawerPatch：只回传改过的字段，盖章字段永不回传', () => {
  const orig = { id: 'PBC-002', name: '通知', responsibility: '负责通知', decisionStatus: 'confirmed' };
  const body = { id: 'PBC-002', name: '通知（改名）', responsibility: '负责通知', decisionStatus: 'confirmed' };
  // 只改名字：patch 里只有 name（连带稳定 id），没改的字段不回传。
  const p = drawerPatch(body, orig, ['decisionStatus']);
  // id 没变也不回传；保存时页面单独特判把 id 带上（见 saveDrawer）。
  assert.deepEqual(Object.keys(p).sort(), ['name']);
  assert.equal(p.name, '通知（改名）');
  // 即使页面把 decisionStatus 带回来了，也不进 patch：撤销确认只有独立入口。
  assert.equal('decisionStatus' in drawerPatch({ ...body, decisionStatus: 'open' }, orig, ['decisionStatus']), false);
  // 数组按序列化后的文本比：内容没变就不回传，内容变了整体带上。
  const same = drawerPatch({ id: 'X', consumers: ['PBC-002'] }, { id: 'X', consumers: ['PBC-002'] }, []);
  assert.deepEqual(same, {});
  const diff = drawerPatch({ id: 'X', consumers: ['PBC-001'] }, { id: 'X', consumers: ['PBC-002'] }, []);
  assert.deepEqual(diff.consumers, ['PBC-001']);
  // 新增对象（没有 orig）：所有非盖章字段都算改动。
  const added = drawerPatch({ id: 'PBC-003', name: '新增' }, null, ['decisionStatus']);
  assert.deepEqual(added, { id: 'PBC-003', name: '新增' });
  assert.deepEqual(drawerPatch(null, orig, []), {});
});

// ---------- 决策记录（Gitee #IL48ZS T10） ----------
//
// 三组断言：四类覆盖的三态（已记录 / 有缺口 / 判不了）、决策行的字段翻中文、
// 变化影响的三态（有 / 没有变化 / 判不了）。断言只读服务端字段，不自己判规则。

import {
  decisionCoverage,
  decisionImpact,
  decisionRows,
  decisionStatusText,
} from '../src/adDesign.js';

function decisionSample() {
  return {
    items: [
      {
        id: 'ADR-001', kind: 'pbc_boundary', title: '验收独立成 PBC', status: 'accepted',
        choice: '独立验收 PBC', rationale: '角色分离要求边界独立',
        affects: ['PBC-001'],
        options: [{ name: '并入', pros: ['对象少'], cons: ['权限混'] }],
      },
      { id: 'ADR-002', kind: 'sync_async', title: '提交走异步', status: 'superseded', supersededBy: 'ADR-003' },
    ],
    coverage: {
      available: true, decisions: 2,
      kinds: [
        { kind: 'pbc_boundary', label: 'PBC 边界', recorded: 1, missing: [] },
        { kind: 'aggregate_consistency', label: '聚合一致性边界', recorded: 0, missing: ['AGG-001'] },
        { kind: 'sync_async', label: '同步 / 异步选择', recorded: 1, missing: [] },
        { kind: 'data_ownership', label: '数据所有权', recorded: 0, missing: [], unjudged: '没有登记表或数据存储，判不了数据所有权决策' },
      ],
    },
    impact: {
      available: true, changedDecisions: ['ADR-002'], affectedObjects: ['AGG-001'], scenarios: ['AT-001'],
    },
    validation: [],
  };
}

test('decisionRows 把状态与四类翻成中文，受影响对象原样保留', () => {
  const rows = decisionRows(decisionSample().items);
  assert.equal(rows.length, 2);
  assert.equal(rows[0].kindLabel, 'PBC 边界');
  assert.equal(rows[0].statusLabel, '已采纳');
  assert.deepEqual(rows[0].affects, ['PBC-001']);
  assert.equal(rows[0].options[0].name, '并入');
  assert.equal(rows[1].supersededBy, 'ADR-003');
  assert.equal(decisionStatusText('superseded'), '已被取代');
  assert.equal(decisionStatusText(''), '未定');
  assert.equal(decisionStatusText('weird'), 'weird');
});

test('decisionCoverage 区分「有缺口」「判不了」与「全部已记录」', () => {
  const cov = decisionCoverage(decisionSample());
  assert.equal(cov.known, true);
  assert.equal(cov.rows.length, 4);
  assert.equal(cov.rows[1].verdict, '有缺口');
  assert.equal(cov.rows[3].verdict, '判不了');
  assert.match(cov.text, /1 类缺口/);

  const unknown = decisionCoverage({
    coverage: { available: false, kinds: [{ kind: 'pbc_boundary', recorded: 0, missing: [], unjudged: '没有登记 PBC' }] },
  });
  assert.equal(unknown.known, false);
  assert.equal(unknown.unknown, 'unknown');
  assert.equal(unknown.rows[0].verdict, '判不了');

  const none = decisionCoverage(null);
  assert.equal(none.known, false);
  assert.match(none.text, /判不了/);
});

test('decisionImpact 三态：有变化 / 没有变化 / 判不了', () => {
  const hit = decisionImpact(decisionSample());
  assert.equal(hit.known, true);
  assert.deepEqual(hit.scenarios, ['AT-001']);
  assert.match(hit.text, /1 条 AT 场景需复核/);

  const quiet = decisionImpact({
    impact: { available: true, changedDecisions: [], scenarios: [], reason: '决策记录没有变化' },
  });
  assert.equal(quiet.known, true);
  assert.equal(quiet.text, '决策记录没有变化');

  const unknown = decisionImpact({ impact: { available: false, reason: '没有上一份已确认的 AD 快照' } });
  assert.equal(unknown.known, false);
  assert.equal(unknown.unknown, 'unknown');
  assert.match(unknown.text, /没有上一份/);

  const missing = decisionImpact(null);
  assert.equal(missing.known, false);
});
