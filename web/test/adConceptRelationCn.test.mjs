// 概念模型关系中文化映射与防遮挡布局单测（Gitee #IL5SWV）。
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  CONCEPT_RELATION_CN_MAP,
  formatRelationLabel,
  hasChineseText,
  layoutConceptBoard,
  normalizeRelationVerb,
  parseRelationKind,
  translateRelationVerb,
} from '../src/adConceptGraph.js';
import { conceptDiagram } from '../src/adDesign.js';

// 从本机 18 个现有项目（含 pf78b / p7e69 / p572f / p359f / p90fc 等）及 31 个 PBC 单元实测提取的全部 100 个英文关系谓词。
const LIVE_PROJECT_ENGLISH_RELATIONS = [
  'contains', 'converts_to', 'signs', 'triggers', 'requires', 'generates', 'produces', 'leases',
  'governed_by', 'escalates_to', 'references', 'aggregates_to', 'executes', 'classified_by',
  'uses', 'governs', 'mounts', 'finds', 'records', 'calculates', 'converted_to', 'hosts',
  'calculated_with', 'based_on', 'marks', 'creates', 'locks', 'bills', 'mounted_at', 'identifies',
  'feeds', 'supports', 'associated_with', 'generated_by', 'detected_in', 'derived_from',
  'specializes', 'manages', 'handles', 'performs', 'approves', 'occupied_by', 'covered_by',
  'special_type_of', 'connected_to', 'assigned_to', 'mitigates', 'performed_by', 'responds_to',
  'measured_by', 'feeds_into', 'applies', 'activates', 'located_in', 'is_a', 'defines',
  'billed_to', 'used_in', 'normalized_by', 'tagged_with', 'raised_by', 'bills_to', 'binds',
  'described_by', 'marked_by', 'scheduled_for', 'registers', 'connects', 'sent_to',
  'interpreted_by', 'assigns', 'pauses', 'follows', 'includes', 'uses_template', 'issued_as',
  'managed_by', 'practices', 'followed_by', 'measures', 'calibrates', 'reads', 'aggregates',
  'calculated_by', 'adjusts', 'audits', 'publishes', 'supervises', 'fulfills', 'submits',
  'reviews', 'prepares', 'monitors', 'leased_by', 'classifies', 'describes', 'installs',
  'settled_by', 'computes', 'qualifies',
];

// 常见通用 DDD / 概念建模英文谓词。
const COMMON_DDD_RELATIONS = [
  'has', 'belongs_to', 'owns', 'notifies', 'collects', 'syncs', 'depends_on', 'maps_to',
  'verifies', 'tracks', 'validates', 'checks', 'stores', 'holds', 'dispatches', 'reconciles',
];

test('全量实测词表：本机 18 个项目的 100 个英文关系词与常见 DDD 词 100% 翻译为中文且无遗漏', () => {
  for (const verb of [...LIVE_PROJECT_ENGLISH_RELATIONS, ...COMMON_DDD_RELATIONS]) {
    const parsed = parseRelationKind(verb);
    assert.equal(parsed.hasCn, true, `英文关系词 ${verb} 未命中中文词典`);
    assert.equal(parsed.isTranslated, true, `英文关系词 ${verb} 应标记为已翻译`);
    assert.equal(hasChineseText(parsed.name), true, `${verb} 翻译结果应包含汉字，实际：${parsed.name}`);
    assert.equal(parsed.compactLabel, parsed.name);
    assert.equal(parsed.bilingualLabel, `${parsed.name} (${verb})`);
  }
  assert.ok(Object.keys(CONCEPT_RELATION_CN_MAP).length >= 160);
});

test('核心关系词映射精准度核对（截图及核心场景）', () => {
  const expected = {
    contains: '包含',
    signs: '签署',
    leased_by: '承租',
    hosts: '承载',
    classifies: '分类',
    specializes: '特化',
    describes: '描述',
    qualifies: '限定',
    triggers: '触发',
    governs: '约束',
    converts_to: '转为',
    generates: '生成',
    produces: '产生',
    escalates_to: '升级为',
    requires: '需要',
    installs: '安装',
    identifies: '识别',
  };
  for (const [en, cn] of Object.entries(expected)) {
    assert.equal(translateRelationVerb(en), cn, `${en} 应映射为 ${cn}`);
  }
});

test('归一化能力：大小写、空格、连字符、斜杠、驼峰与动词原形/单三变体均能准确映射', () => {
  assert.equal(normalizeRelationVerb('  CONTAINS  '), 'contains');
  assert.equal(normalizeRelationVerb('leased-by'), 'leased_by');
  assert.equal(normalizeRelationVerb('Leased By'), 'leased_by');
  assert.equal(normalizeRelationVerb('convertsTo'), 'converts_to');
  assert.equal(normalizeRelationVerb('ESCALATES-TO'), 'escalates_to');

  assert.equal(parseRelationKind('CONTAINS').name, '包含');
  assert.equal(parseRelationKind('leased-by').name, '承租');
  assert.equal(parseRelationKind('convertsTo').bilingualLabel, '转为 (convertsTo)');
  assert.equal(parseRelationKind('triggers · 1:N').compactLabel, '触发 · 1:N');
  assert.equal(parseRelationKind('triggers · 1:N').bilingualLabel, '触发 (triggers) · 1:N');
  assert.equal(parseRelationKind('classify').name, '分类');
  assert.equal(parseRelationKind('verify').name, '核验');
});

test('显式中文优先与已含汉字不重复展示括号', () => {
  const cnExplicit = parseRelationKind({ kind: 'hosts', cnLabel: '宿主机承载' });
  assert.equal(cnExplicit.name, '宿主机承载');
  assert.equal(cnExplicit.compactLabel, '宿主机承载');
  assert.equal(cnExplicit.bilingualLabel, '宿主机承载 (hosts)');

  const cnOnly = parseRelationKind('末端挂载 · 1:N');
  assert.equal(cnOnly.name, '末端挂载');
  assert.equal(cnOnly.cardinality, '1:N');
  assert.equal(cnOnly.isTranslated, false);
  assert.equal(cnOnly.compactLabel, '末端挂载 · 1:N');
  assert.equal(cnOnly.bilingualLabel, '末端挂载 · 1:N');

  const alreadyBilingual = parseRelationKind('包含 (contains)');
  assert.equal(alreadyBilingual.isTranslated, false);
  assert.equal(alreadyBilingual.bilingualLabel, '包含 (contains)');
});

test('未知英文词与空值优雅回退不报错', () => {
  const unknown = parseRelationKind('x_custom_relation');
  assert.equal(unknown.hasCn, false);
  assert.equal(unknown.isTranslated, false);
  assert.equal(unknown.name, 'x_custom_relation');
  assert.equal(unknown.compactLabel, 'x_custom_relation');
  assert.equal(unknown.bilingualLabel, 'x_custom_relation');

  const empty = parseRelationKind('');
  assert.equal(empty.name, '关系');
  assert.equal(empty.cardinality, '基数未登记');
  assert.equal(formatRelationLabel(null, 'compact'), '关系');
  assert.equal(formatRelationLabel({ label: 'monitors' }, 'bilingual'), '监测 (monitors)');
});

test('概念图布局：组内展示简洁中文不压盖节点，跨上下文胶囊展示双语且零重叠不裁切', () => {
  const concepts = [
    { key: 'u1#CON-1', id: 'CON-1', name: '租户', color: 'role', contextId: 'CTX-1', contextName: '租户与空间上下文', unit: 'u1', unitName: '设备管理域' },
    { key: 'u1#CON-2', id: 'CON-2', name: '园区', color: 'party_place_thing', contextId: 'CTX-1', contextName: '租户与空间上下文', unit: 'u1', unitName: '设备管理域' },
    { key: 'u1#CON-3', id: 'CON-3', name: '楼宇', color: 'party_place_thing', contextId: 'CTX-1', contextName: '租户与空间上下文', unit: 'u1', unitName: '设备管理域' },
    { key: 'u1#CON-4', id: 'CON-4', name: '楼层', color: 'party_place_thing', contextId: 'CTX-1', contextName: '租户与空间上下文', unit: 'u1', unitName: '设备管理域' },
    { key: 'u1#CON-5', id: 'CON-5', name: '房间', color: 'party_place_thing', contextId: 'CTX-1', contextName: '租户与空间上下文', unit: 'u1', unitName: '设备管理域' },
    { key: 'u1#CON-6', id: 'CON-6', name: '在租合同', color: 'moment_interval', contextId: 'CTX-1', contextName: '租户与空间上下文', unit: 'u1', unitName: '设备管理域' },
    { key: 'u1#CON-7', id: 'CON-7', name: '设备', color: 'party_place_thing', contextId: 'CTX-2', contextName: '设备台账上下文', unit: 'u1', unitName: '设备管理域' },
    { key: 'u1#CON-8', id: 'CON-8', name: '设备分类', color: 'description', contextId: 'CTX-2', contextName: '设备台账上下文', unit: 'u1', unitName: '设备管理域' },
    { key: 'u2#CON-9', id: 'CON-9', name: '运行告警', color: 'moment_interval', contextId: 'CTX-3', contextName: '告警上下文', unit: 'u2', unitName: '维护管理域' },
    { key: 'u2#CON-10', id: 'CON-10', name: '巡检异常', color: 'moment_interval', contextId: 'CTX-4', contextName: '巡检上下文', unit: 'u2', unitName: '维护管理域' },
    { key: 'u2#CON-11', id: 'CON-11', name: '工单', color: 'moment_interval', contextId: 'CTX-5', contextName: '工单上下文', unit: 'u2', unitName: '维护管理域' },
  ];
  const relations = [
    { id: 'R1', fromKey: 'u1#CON-2', toKey: 'u1#CON-3', fromName: '园区', toName: '楼宇', kind: 'contains' },
    { id: 'R2', fromKey: 'u1#CON-3', toKey: 'u1#CON-4', fromName: '楼宇', toName: '楼层', kind: 'contains' },
    { id: 'R3', fromKey: 'u1#CON-4', toKey: 'u1#CON-5', fromName: '楼层', toName: '房间', kind: 'contains' },
    { id: 'R4', fromKey: 'u1#CON-5', toKey: 'u1#CON-6', fromName: '房间', toName: '在租合同', kind: 'leased_by' },
    { id: 'R5', fromKey: 'u1#CON-1', toKey: 'u1#CON-6', fromName: '租户', toName: '在租合同', kind: 'signs' },
    { id: 'R6', fromKey: 'u1#CON-8', toKey: 'u1#CON-7', fromName: '设备分类', toName: '设备', kind: 'classifies' },
    { id: 'CX1', fromKey: 'u1#CON-5', toKey: 'u1#CON-7', fromName: '房间', toName: '设备', kind: 'hosts' },
    { id: 'CX2', fromKey: 'u2#CON-9', toKey: 'u2#CON-11', fromName: '运行告警', toName: '工单', kind: 'converts_to' },
    { id: 'CX3', fromKey: 'u2#CON-10', toKey: 'u2#CON-11', fromName: '巡检异常', toName: '工单', kind: 'converts_to' },
  ];

  const board = layoutConceptBoard(concepts, relations);
  assert.equal(board.edges.length, 6);
  assert.equal(board.crossEdges.length, 3);

  // 组内边标签为简洁中文。
  const byId = new Map(board.edges.map((e) => [e.id, e]));
  assert.equal(byId.get('R3').labelText, '包含');
  assert.equal(byId.get('R4').labelText, '承租');
  assert.equal(byId.get('R5').labelText, '签署');
  assert.equal(byId.get('R6').labelText, '分类');

  // 跨上下文胶囊为双语中文 + 英文，宽度充足且互不重叠、不出画布边界。
  const cxById = new Map(board.crossEdges.map((e) => [e.id, e]));
  assert.equal(cxById.get('x:CX1').labelText, '承载 (hosts)');
  assert.equal(cxById.get('x:CX2').labelText, '转为 (converts_to)');
  assert.equal(cxById.get('x:CX3').labelText, '转为 (converts_to)');
  assert.ok(cxById.get('x:CX2').labelW >= 95, `双语胶囊宽度应足够容纳文本，实际=${cxById.get('x:CX2').labelW}`);

  const pills = board.crossEdges.map((e) => ({
    id: e.id,
    x: e.labelX - e.labelW / 2,
    y: e.labelY - e.labelH / 2,
    w: e.labelW,
    h: e.labelH,
  }));
  for (const p of pills) {
    assert.ok(p.x >= 0 && p.x + p.w <= board.width, `胶囊 ${p.id} 水平越界`);
    assert.ok(p.y >= 0 && p.y + p.h <= board.height, `胶囊 ${p.id} 垂直越界`);
    for (const g of board.groups) {
      const hitHeader = p.x < g.x + g.w && p.x + p.w > g.x && p.y < g.y + 38 && p.y + p.h > g.y;
      assert.equal(hitHeader, false, `跨上下文胶囊 ${p.id} 不应压盖分组 ${g.contextName} 标题栏`);
    }
  }
  for (let i = 0; i < pills.length; i++) {
    for (let j = i + 1; j < pills.length; j++) {
      const a = pills[i], b = pills[j];
      const overlap = a.x < b.x + b.w && a.x + a.w > b.x && a.y < b.y + b.h && a.y + a.h > b.y;
      assert.equal(overlap, false, `跨上下文胶囊 ${a.id} 与 ${b.id} 不应重叠`);
    }
  }
});

test('ADDesignPanel Mermaid 概念图同步使用中文双语关系标签', () => {
  const diagram = conceptDiagram({
    concepts: [
      { id: 'CON-001', name: '楼层', color: 'party_place_thing' },
      { id: 'CON-002', name: '房间', color: 'party_place_thing' },
    ],
    conceptRelations: [
      { id: 'CREL-001', fromConceptId: 'CON-001', toConceptId: 'CON-002', kind: 'contains' },
    ],
  });
  assert.equal(diagram.ok, true);
  assert.ok(diagram.source.includes('包含 (contains)'), diagram.source);
});
