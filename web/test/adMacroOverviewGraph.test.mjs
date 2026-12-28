// 宏观 AD 系统上下文总览图：战略依赖边渲染、去重、与详细边协调、宏观骨架卡片及回退状态单测（#IL6J17）。
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  buildSystemGraph,
  GRAPH_KIND_LABEL,
  graphEdgeAnchored,
  groupSystemEdges,
  pbcCardsIntersect,
} from '../src/adOverviewGraph.js';
import { designRunDetailRows, designRunStages } from '../src/adWorkbench.js';

test('宏观态系统上下文图：渲染 depends_on 战略依赖边、去重并填充宏观骨架卡片上下文信息', () => {
  const macroData = {
    pbcs: [
      { key: 'PBC-001', id: 'PBC-001', name: '物联接入域', source: 'design_draft', stageScope: 'macro_skeleton', responsibility: '负责设备接入认证与物模型归一', contextId: 'CTX-001', contextName: '物联接入上下文', contextNames: ['物联接入上下文'], components: [], datastores: [], middleware: [] },
      { key: 'PBC-002', id: 'PBC-002', name: '设备与运行域', source: 'design_draft', stageScope: 'macro_skeleton', responsibility: '负责空间与设备台账、运行总览与阈值告警', contextId: 'CTX-002', contextName: '设备台账上下文', contextNames: ['设备台账上下文', '运行监测上下文'], components: [], datastores: [], middleware: [] },
      { key: 'PBC-003', id: 'PBC-003', name: '维护与安全域', source: 'design_draft', stageScope: 'macro_skeleton', responsibility: '负责工单、巡检、作业许可与隐患治理', contextId: 'CTX-004', contextName: '维护工单上下文', contextNames: ['维护工单上下文'], components: [], datastores: [], middleware: [] },
      { key: 'PBC-004', id: 'PBC-004', name: '能碳管理域', source: 'design_draft', stageScope: 'macro_skeleton', responsibility: '负责计量抄表、账单分摊与碳核算', contextId: 'CTX-005', contextName: '能碳核算上下文', contextNames: ['能碳核算上下文'], components: [], datastores: [], middleware: [] },
    ],
    entryEdges: [],
    deps: [
      { kind: 'depends_on', fromKey: 'PBC-002', toKey: 'PBC-001', label: '战略依赖 · 客户/供应方' },
      { kind: 'depends_on', fromKey: 'PBC-002', toKey: 'PBC-001', label: '战略依赖 · 客户/供应方' }, // 同对重复应聚合
      { kind: 'depends_on', fromKey: 'PBC-003', toKey: 'PBC-002', label: '战略依赖 · 客户/供应方' },
      { kind: 'depends_on', fromKey: 'PBC-004', toKey: 'PBC-002', label: '战略依赖 · 防腐层' },
    ],
    flows: [],
  };

  assert.equal(GRAPH_KIND_LABEL.depends_on, '战略依赖');
  const groups = groupSystemEdges(macroData);
  assert.equal(groups.strategic.length, 3, '同对 PBC 战略依赖应去重归并');
  assert.deepEqual(groups.strategic[0].labels, ['战略依赖 · 客户/供应方']);

  const layout = buildSystemGraph(macroData, { endpoints: [] });
  assert.equal(layout.endpointNodes.length, 0);
  assert.equal(layout.pbcNodes.length, 4);
  assert.ok(layout.pbcY <= 20, `0 端宏观态顶部不应浪费空白行：pbcY=${layout.pbcY}`);
  assert.ok(layout.cardH >= 170, `宏观骨架卡片高度应容纳职责与上下文标签：cardH=${layout.cardH}`);

  for (const n of layout.pbcNodes) {
    assert.equal(n.macroSkeleton, true);
    assert.ok(n.contextNames.length >= 1, `${n.name} 应带限界上下文标签`);
  }
  for (let i = 0; i < layout.pbcNodes.length; i++) {
    for (let j = i + 1; j < layout.pbcNodes.length; j++) {
      assert.equal(pbcCardsIntersect(layout.pbcNodes[i], layout.pbcNodes[j]), false, '卡片不得相交');
    }
  }

  const strategicEdges = layout.edges.filter((e) => e.kind === 'depends_on');
  assert.equal(strategicEdges.length, 3, '画布应绘出全部 3 条跨 PBC 战略依赖边');
  for (const e of strategicEdges) {
    assert.equal(graphEdgeAnchored(e, layout), true, `战略依赖边未锚定卡片边界：${e.id}`);
    assert.ok(e.label.includes('战略依赖'), `边标签应可读：${e.label}`);
  }
});

test('详细态与战略依赖协调：已有 api/event 边的 PBC 对不叠画战略依赖线，仅有战略依赖的 PBC 对照常保留', () => {
  const data = {
    pbcs: [
      { key: 'u1#PBC-001', name: '域A', unit: 'u1', components: [{ id: 'C1', name: '服务A' }], datastores: [], middleware: [] },
      { key: 'u2#PBC-002', name: '域B', unit: 'u2', components: [{ id: 'C2', name: '服务B' }], datastores: [], middleware: [] },
      { key: 'u3#PBC-003', name: '域C', unit: 'u3', components: [{ id: 'C3', name: '服务C' }], datastores: [], middleware: [] },
    ],
    entryEdges: [],
    deps: [
      { kind: 'api', fromKey: 'u2#PBC-002', toKey: 'u1#PBC-001', label: 'GET /a' },
      { kind: 'depends_on', fromKey: 'u2#PBC-002', toKey: 'u1#PBC-001', label: '战略依赖 · 客户/供应方' },
      { kind: 'depends_on', fromKey: 'u3#PBC-003', toKey: 'u2#PBC-002', label: '战略依赖 · 防腐层' },
    ],
    flows: [],
  };

  const groups = groupSystemEdges(data);
  assert.equal(groups.apis.length, 1);
  assert.equal(groups.strategic.length, 1, '已存在 api 边的 u2->u1 不重复画战略依赖，u3->u2 保留');
  assert.equal(groups.strategic[0].from, 'u3#PBC-003');
  assert.equal(groups.strategic[0].to, 'u2#PBC-002');
});

test('分阶段设计运行状态透出模型回退元数据与详情行', () => {
  const run = {
    status: 'done',
    statusText: '完成',
    mode: 'macro',
    model: 'deepseek-v4.1-flash',
    fallbackUsed: true,
    fallbackNotice: '阶段 B 已从 deepseek-v4.1-flash 回退至 deepseek-flash（输出粒度可能偏精简）',
    stages: [
      {
        stage: 'B', state: 'finished', stateText: '已完成',
        model: 'deepseek-flash', configuredModel: 'deepseek-v4.1-flash', actualModel: 'deepseek-flash',
        fallbackUsed: true, fallbackReason: '主模型调用失败，重试后回退',
      },
    ],
  };
  const stages = designRunStages(run);
  assert.equal(stages[0].fallbackUsed, true);
  assert.equal(stages[0].configuredModel, 'deepseek-v4.1-flash');
  assert.equal(stages[0].actualModel, 'deepseek-flash');
  const rows = designRunDetailRows(run);
  assert.ok(rows.some((r) => r.label === '模型回退' && r.value.includes('deepseek-flash')));
});
