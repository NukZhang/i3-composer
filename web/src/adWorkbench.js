import { buildTableCnNameMap, deriveTableRelations } from './adPhysical.js';

// 整体 AD 与 PBC AD 的展示层纯函数（Gitee #IL4HNO）。
//
// 所有判定读服务端视图（/api/projects/{id}/ad-overview 与 /api/artifacts/ad-design），
// 这里只做分组、筛选、摆图与「缺失写未登记/判不了」的文案，不替服务端猜值。

export const UNKNOWN_TEXT = '判不了';

export function listOf(v) {
  return Array.isArray(v) ? v : [];
}

export function sourceText(source) {
  switch (source) {
    case 'structure': return '单元已确认结构';
    case 'draft': return '单元结构草稿（未确认）';
    case 'design_draft': return '分阶段设计快照（只读草案）';
    default: return source ? String(source) : UNKNOWN_TEXT;
  }
}

export function overviewSummary(ov) {
  if (!ov) return { available: false, text: UNKNOWN_TEXT, reason: '' };
  const s = ov.summary || {};
  const parts = [];
  if (s.pbcs != null) parts.push(`${s.pbcs} 个 PBC`);
  if (s.endpoints != null) parts.push(`${s.endpoints} 个端`);
  if (s.edges != null) parts.push(`${s.edges} 条依赖`);
  if (s.concepts != null) parts.push(`${s.concepts} 个概念`);
  if (s.sequences != null) parts.push(`${s.sequences} 条跨域时序`);
  if (s.checks != null) parts.push(`${s.checks} 项检查${s.blocking ? `（${s.blocking} 阻断）` : ''}`);
  return {
    available: !!ov.available,
    text: parts.length ? parts.join(' · ') : UNKNOWN_TEXT,
    reason: ov.reason || '',
    summary: s,
  };
}

export function overviewPBCs(ov) {
  return listOf(ov && ov.pbcs);
}

export function overviewEntryEdges(ov) {
  return listOf(ov && ov.entryEdges);
}

export function overviewDependencies(ov) {
  return listOf(ov && ov.dependencies);
}

export function overviewEventFlows(ov) {
  return listOf(ov && ov.eventFlows);
}

export function overviewConcepts(ov) {
  return listOf(ov && ov.concepts);
}

export function overviewConceptRelations(ov) {
  return listOf(ov && ov.conceptRelations);
}

export function overviewSequences(ov) {
  return listOf(ov && ov.sequences);
}

export function overviewChecks(ov) {
  return listOf(ov && ov.checks);
}

export function overviewSources(ov) {
  return listOf(ov && ov.sources);
}

export function checkSeverityText(severity) {
  switch (severity) {
    case 'block': return '阻断';
    case 'confirm': return '待确认';
    case 'warn': return '提示';
    default: return severity || UNKNOWN_TEXT;
  }
}

// pbcGroupsOf 取设计视图里的 PBC 分组；没有 PBC 声明但契约里有对象时，合成一个
// 「本单元」分组，让 8 个分区仍能展示真实结构，而不是全部空白。
export function pbcGroupsOf(view) {
  const groups = listOf(view && view.pbcGroups);
  if (groups.length) return groups;
  const design = (view && view.design) || null;
  if (!design) return [];
  const hasAnything = ['components', 'aggregates', 'tables', 'apis', 'events', 'datastores', 'middleware', 'pbcs']
    .some((k) => listOf(design[k]).length);
  if (!hasAnything && !listOf(view && view.concepts).length) return [];
  const pbcs = listOf(design.pbcs);
  if (pbcs.length) {
    // 有 PBC 但 pbcGroups 为空（极少见）：按声明补齐卡片，不猜归属。
    return pbcs.map((p) => ({
      pbc: {
        ...p, aggregateCount: 0, tableCount: 0, apiCount: 0, eventCount: 0,
      },
      components: listOf(design.components).filter((c) => c.ownerPbcId === p.id),
      aggregates: listOf(design.aggregates).filter((a) => a.pbcId === p.id),
      tables: listOf(design.tables).filter((t) => t.pbcId === p.id),
      domainServices: [], commands: [],
      apis: listOf(design.apis).filter((a) => a.providerPbcId === p.id),
      events: listOf(design.events).filter((e) => e.producerPbcId === p.id || listOf(e.consumers).includes(p.id)),
      datastores: listOf(design.datastores).filter((d) => d.ownerPbcId === p.id),
      middleware: listOf(design.middleware).filter((m) => m.ownerPbcId === p.id),
      sequences: listOf(design.pbcSequences).filter((s) => s.pbcId === p.id),
    }));
  }
  return [{
    pbc: {
      id: '', name: '本单元（未登记 PBC）', responsibility: '',
      aggregateCount: listOf(design.aggregates).length,
      tableCount: listOf(design.tables).length,
      apiCount: listOf(design.apis).length,
      eventCount: listOf(design.events).length,
    },
    components: listOf(design.components),
    aggregates: listOf(design.aggregates),
    tables: listOf(design.tables),
    domainServices: listOf(design.domainServices),
    commands: listOf(design.commands),
    apis: listOf(design.apis),
    events: listOf(design.events),
    datastores: listOf(design.datastores),
    middleware: listOf(design.middleware),
    sequences: listOf(design.pbcSequences),
  }];
}

export function activePBCGroup(view, pbcId) {
  const groups = pbcGroupsOf(view);
  if (!groups.length) return null;
  return groups.find((g) => (g.pbc || {}).id === pbcId) || groups[0];
}

// touchesPBC 判一条接口/事件是否属于或触及当前 PBC。
function matchesPBC(pbcId, candidates) {
  if (!pbcId) return true;
  return listOf(candidates).includes(pbcId);
}

// pbcArchitecture 给 PBC 架构四区拓扑：北向入口 / 东西向依赖 / 服务组件 / 南向基础设施。
export function pbcArchitecture(view, pbcId) {
  const group = activePBCGroup(view, pbcId);
  const apis = (view && view.apis) || {};
  const events = (view && view.events) || {};
  const pbc = (group && group.pbc) || {};
  const id = pbc.id || pbcId || '';
  const northSouth = listOf(apis.northSouth).filter(
    (a) => !id || a.providerPbcId === id,
  );
  const eastWest = listOf(apis.eastWest).filter(
    (a) => !id || a.providerPbcId === id || matchesPBC(id, a.consumers),
  );
  const subscriptions = listOf(events.subscribed).filter(
    (e) => !id || matchesPBC(id, e.consumers),
  );
  const publications = listOf(events.published).filter(
    (e) => !id || e.producerPbcId === id,
  );
  return {
    pbc,
    known: !!group,
    northSouth,
    eastWest,
    subscriptions,
    publications,
    components: listOf(group && group.components),
    datastores: listOf(group && group.datastores),
    middleware: listOf(group && group.middleware),
    aggregates: listOf(group && group.aggregates),
    tables: listOf(group && group.tables),
  };
}

const FIELD_REF_RE = /^([A-Za-z][A-Za-z0-9_]*)Id$/;

function normRefName(s) {
  return String(s || '').replace(/[-_\s]/g, '').toLowerCase();
}

// domainModel 生成 PBC 领域模型的关系图数据：
//   - 每个聚合一组（聚合根 + 实体/值对象/领域事件/跨聚合引用）；
//   - internal 实线：聚合根 → 聚合内实体 / 值对象；
//   - event 领域事件：聚合 → 领域事件；
//   - reference 虚线：实体字段里的 <对象>Id 命中另一个聚合的根/名称/实体名时，
//     画跨聚合 ID 引用（不推断数据库外键）。
export function domainModel(view, pbcId) {
  const group = activePBCGroup(view, pbcId);
  const aggregates = listOf(group && group.aggregates);
  const groups = [];
  const edges = [];
  const index = new Map();
  aggregates.forEach((agg, ai) => {
    const key = agg.id || `agg-${ai}`;
    const aggregateKey = key;
    const rootName = agg.root || agg.name || key;
    const objects = [];
    const root = {
      key: `${aggregateKey}#root`, id: agg.id || '', label: rootName, sub: '聚合根', type: 'root', aggregateKey,
      record: agg,
    };
    objects.push(root);
    listOf(agg.entities).forEach((ent, ei) => {
      if (ent.name === rootName && objects.length === 1) return;
      const okey = ent.id || `${key}#ent-${ei}`;
      objects.push({
        key: okey, id: ent.id || '', label: ent.name || ent.id || '未命名实体', sub: '实体',
        type: 'entity', aggregateKey, record: ent, fields: listOf(ent.fields),
      });
      edges.push({
        from: root.key, to: okey, label: '包含', kind: 'internal', aggregateKey,
        record: { kind: 'entity', aggregate: agg, item: ent },
      });
    });
    listOf(agg.valueObjects).forEach((vo, vi) => {
      const okey = vo.id || `${key}#vo-${vi}`;
      objects.push({
        key: okey, id: vo.id || '', label: vo.name || vo.id || '未命名值对象', sub: '值对象',
        type: 'value', aggregateKey, record: vo, fields: listOf(vo.fields),
      });
      edges.push({
        from: root.key, to: okey, label: '持有', kind: 'internal', aggregateKey,
        record: { kind: 'value', aggregate: agg, item: vo },
      });
    });
    listOf(agg.domainEvents).forEach((ev, ei) => {
      const okey = ev.id || `${key}#ev-${ei}`;
      objects.push({
        key: okey, id: ev.id || '', label: ev.name || ev.topic || ev.id || '领域事件', sub: '领域事件',
        type: 'event', aggregateKey, record: ev,
      });
      edges.push({
        from: root.key, to: okey, label: '发布', kind: 'event', aggregateKey,
        record: { kind: 'domainEvent', aggregate: agg, item: ev },
      });
    });
    listOf(agg.commands).forEach((c, ci) => {
      const okey = c.id || `${key}#cmd-${ci}`;
      objects.push({
        key: okey, id: c.id || '', label: c.name || c.id || '命令', sub: '命令',
        type: 'command', aggregateKey, record: c,
      });
      // 命令是外部输入动作，箭头方向应从命令指向聚合根，而非由聚合根反向指向命令。
      edges.push({
        from: okey, to: root.key, label: '触发', kind: 'internal', aggregateKey,
        record: { kind: 'command', aggregate: agg, item: c },
      });
    });
    const item = {
      aggregate: agg, key, root, objects,
      label: agg.name || agg.id || '未命名聚合', sub: rootName,
    };
    groups.push(item);
    index.set(aggregateKey, item);
    if (agg.name) index.set(`name:${normRefName(agg.name)}`, item);
    if (rootName) index.set(`name:${normRefName(rootName)}`, item);
    listOf(agg.entities).forEach((ent) => {
      if (ent.name) index.set(`name:${normRefName(ent.name)}`, item);
    });
    if (agg.id) index.set(`id:${agg.id}`, item);
  });

  // 跨聚合 ID 引用：实体字段 <X>Id / <X>_id 命中另一聚合。
  aggregates.forEach((agg, ai) => {
    const key = agg.id || `agg-${ai}`;
    const refs = [];
    listOf(agg.entities).forEach((ent) => {
      listOf(ent.fields).forEach((f) => {
        const m = FIELD_REF_RE.exec(String(f.name || ''));
        if (!m) return;
        const target = index.get(`name:${normRefName(m[1])}`);
        if (!target || target.key === key || refs.some((r) => r.toKey === target.key && r.field === f.name)) return;
        refs.push({ toKey: target.key, toLabel: target.label, field: f.name });
        edges.push({
          from: `${key}#root`, to: `${target.key}#root`, label: `${f.name} ID 引用`,
          kind: 'reference', aggregateKey: key, targetAggregateKey: target.key,
          field: f.name, fromLabel: agg.name || agg.id, toLabel: target.label,
        });
      });
    });
    const g = index.get(key);
    if (g) g.references = refs;
  });

  return { groups, edges, aggregates };
}

export function filterDomainEdges(edges, filter) {
  const all = listOf(edges);
  if (!filter || filter === 'all') return all;
  if (filter === 'internal') return all.filter((e) => e.kind === 'internal');
  if (filter === 'reference') return all.filter((e) => e.kind === 'reference');
  if (filter === 'event') return all.filter((e) => e.kind === 'event');
  return all;
}

// aggregateTrace 汇总一个聚合的关联契约/表/AT 追溯（只按稳定引用，不按名称猜）。
export function aggregateTrace(view, pbcId, aggregate) {
  if (!aggregate) return { tables: [], apis: [], events: [], at: [], missing: ['未选择聚合'] };
  const group = activePBCGroup(view, pbcId);
  const design = (view && view.design) || {};
  const aggID = aggregate.id || '';
  const tables = listOf(group && group.tables).filter(
    (t) => (aggID && t.aggregateId === aggID) || (!aggID && false),
  );
  const eventTopics = new Set(listOf(aggregate.domainEvents).map((e) => e.topic).filter(Boolean));
  const events = listOf(group && group.events).filter(
    (e) => e.topic && eventTopics.has(e.topic),
  );
  const traces = listOf(design.traceLinks);
  const linkedIDs = new Set([aggID, ...tables.map((t) => t.id).filter(Boolean)].filter(Boolean));
  const linkedScenarios = new Set();
  for (const l of traces) {
    const from = String(l.fromType || '');
    const to = String(l.toType || '');
    if ((from === 'aggregate' || from === 'acceptanceScenario') && linkedIDs.has(l.fromId) && to === 'acceptanceScenario') {
      linkedScenarios.add(l.toId);
    }
    if (to === 'aggregate' && linkedIDs.has(l.toId) && from === 'acceptanceScenario') {
      linkedScenarios.add(l.fromId);
    }
    if (to === 'aggregate' && linkedIDs.has(l.toId) && (from === 'api' || from === 'table' || from === 'event')) {
      linkedIDs.add(l.fromId);
    }
  }
  const at = listOf(design.acceptanceScenarios).filter((s) => linkedScenarios.has(s.id));
  const apis = listOf(group && group.apis).filter((a) => a.id && linkedIDs.has(a.id));
  const missing = [];
  if (!tables.length) missing.push('未登记关联表');
  if (!apis.length) missing.push('未登记关联接口');
  if (!events.length) missing.push('未登记关联事件');
  if (!at.length) missing.push('没有直接映射的 AT 场景');
  return { tables, apis, events, at, missing };
}

// physicalModel 取本 PBC 的聚合与表；refs 从表字段的 FK 标记/名称给出可见关联（不猜外键）。
export function physicalModel(view, pbcId) {
  const group = activePBCGroup(view, pbcId);
  const aggregates = listOf(group && group.aggregates);
  const tables = listOf(group && group.tables);
  const byAggregate = aggregates.map((a) => ({
    aggregate: a,
    tables: tables.filter((t) => t.aggregateId === (a.id || '')),
  }));
  const orphan = tables.filter((t) => !t.aggregateId || !aggregates.some((a) => a.id === t.aggregateId));
  const designTables = listOf(view && view.design && view.design.tables);
  const projectTables = listOf(view && view.project && view.project.projectTables);
  const allTables = [...designTables, ...projectTables];
  const relations = deriveTableRelations(tables, allTables);
  const designEntities = listOf(view && view.design && view.design.entities);
  const tableCnNames = buildTableCnNameMap(tables, { aggregates, entities: designEntities });
  return { aggregates, tables, byAggregate, orphan, relations, tableCnNames };
}

export function apiList(view, pbcId, direction) {
  const group = activePBCGroup(view, pbcId);
  const pbc = (group && group.pbc) || {};
  const id = pbc.id || pbcId || '';
  const apis = (view && view.apis) || {};
  const own = listOf(apis[direction] || []).filter(
    (a) => !id || a.providerPbcId === id || (direction === 'eastWest' && matchesPBC(id, a.consumers)),
  );
  const unlabeled = listOf(apis.unlabeled || []).filter(
    (a) => !id || a.providerPbcId === id || matchesPBC(id, a.consumers),
  );
  return { items: own, unlabeled, pbc, known: !!view && !!(apis.northSouth || apis.eastWest) };
}

function formatContractValue(val) {
  if (val == null) return '';
  if (typeof val === 'string') return val.trim();
  if (typeof val === 'number' || typeof val === 'boolean') return String(val);
  try {
    return JSON.stringify(val);
  } catch {
    return String(val);
  }
}

export function findApiSpec(view, api) {
  if (!view || !api) return null;
  const specs = listOf(view.design && view.design.apiSpecs);
  if (!specs.length) return null;
  const endpoint = `${api.method || ''} ${api.path || ''}`.trim();
  return specs.find((s) => (api.id && (s.apiId === api.id || s.id === api.id))
    || (endpoint && s.apiId === endpoint)
    || (api.path && s.path === api.path && (!api.method || !s.method || s.method === api.method))) || null;
}

export function findEventSpec(view, ev) {
  if (!view || !ev) return null;
  const specs = listOf(view.design && view.design.eventSpecs);
  if (!specs.length) return null;
  return specs.find((s) => (ev.topic && s.topic === ev.topic)
    || (ev.id && (s.eventId === ev.id || s.id === ev.id))) || null;
}

// apiTrace 只按 design.traceLinks 中的稳定 ID 汇总与该接口相关的需求、聚合、表和验收用例，不按名称猜。
export function apiTrace(view, pbcId, api) {
  const empty = { requirements: [], aggregates: [], tables: [], at: [] };
  if (!view || !api || !api.id) return empty;
  const design = view.design || {};
  const traces = listOf(design.traceLinks);
  if (!traces.length) return empty;
  const reqIds = new Set();
  const aggIds = new Set();
  const tblIds = new Set();
  const ucIds = new Set();
  const atIds = new Set();
  const aid = api.id;
  for (const l of traces) {
    if (!l) continue;
    const fType = String(l.fromType || '');
    const tType = String(l.toType || '');
    if (fType === 'api' && l.fromId === aid) {
      if (tType === 'requirement') reqIds.add(l.toId);
      if (tType === 'aggregate') aggIds.add(l.toId);
      if (tType === 'table') tblIds.add(l.toId);
      if (tType === 'useCase') ucIds.add(l.toId);
      if (tType === 'acceptanceScenario') atIds.add(l.toId);
    } else if (tType === 'api' && l.toId === aid) {
      if (fType === 'requirement') reqIds.add(l.fromId);
      if (fType === 'aggregate') aggIds.add(l.fromId);
      if (fType === 'table') tblIds.add(l.fromId);
      if (fType === 'useCase') ucIds.add(l.fromId);
      if (fType === 'acceptanceScenario') atIds.add(l.fromId);
    }
  }
  // 若接口通过 requirement 关联到聚合/表/用例，沿显式 traceLinks 展开一跳（仅同需求真实登记的引用）。
  if (reqIds.size) {
    for (const l of traces) {
      if (!l) continue;
      if (l.fromType === 'requirement' && reqIds.has(l.fromId)) {
        if (l.toType === 'aggregate') aggIds.add(l.toId);
        if (l.toType === 'table') tblIds.add(l.toId);
        if (l.toType === 'useCase') ucIds.add(l.toId);
        if (l.toType === 'acceptanceScenario') atIds.add(l.toId);
      }
    }
  }
  if (ucIds.size) {
    for (const l of traces) {
      if (!l) continue;
      if (l.fromType === 'useCase' && ucIds.has(l.fromId) && l.toType === 'acceptanceScenario') {
        atIds.add(l.toId);
      }
    }
  }
  const group = activePBCGroup(view, pbcId);
  const reqPool = listOf(design.requirements);
  const aggPool = listOf((group && group.aggregates) || design.aggregates);
  const tblPool = listOf((group && group.tables) || design.tables);
  const atPool = listOf(design.acceptanceScenarios);
  return {
    requirements: reqPool.filter((r) => r && r.id && reqIds.has(r.id)),
    aggregates: aggPool.filter((a) => a && a.id && aggIds.has(a.id)),
    tables: tblPool.filter((t) => t && t.id && tblIds.has(t.id)),
    at: atPool.filter((s) => s && s.id && atIds.has(s.id)),
  };
}

export function filterCatalogItems(items, query, kind = 'api') {
  const list = listOf(items);
  const q = String(query || '').trim().toLowerCase();
  if (!q) return list;
  return list.filter((item) => {
    if (!item) return false;
    const fields = kind === 'event'
      ? [item.name, item.topic, item.id, item.payload, ...listOf(item.consumers)]
      : [item.name, item.method, item.path, item.id, item.request, item.response, ...listOf(item.consumers)];
    return fields.some((f) => String(f || '').toLowerCase().includes(q));
  });
}

export function apiDetailRows(api, resolveName = null, extra = null) {
  if (!api) return [];
  const directionText = api.direction === 'north_south' ? '南北向'
    : api.direction === 'east_west' ? '东西向' : '未标方向';
  const fmt = (id) => {
    const raw = String(id || '').trim();
    if (!raw) return '';
    if (typeof resolveName === 'function') {
      const name = String(resolveName(raw) || '').trim();
      if (name && name !== raw) return `${name}（${raw}）`;
    }
    return raw;
  };
  const consumers = listOf(api.consumers).map(fmt).filter(Boolean).join('、');
  const providers = [api.providerPbcId, api.providerComponentId].map(fmt).filter(Boolean).join(' / ');
  const errors = listOf(api.errors)
    .map((e) => {
      if (typeof e === 'string') return e.trim();
      if (!e) return '';
      const code = e.code != null ? String(e.code).trim() : '';
      const meaning = e.meaning ? String(e.meaning).trim() : '';
      return [code, meaning].filter(Boolean).join(' ');
    })
    .filter(Boolean)
    .join('、');
  const spec = (extra && extra.apiSpec) || null;
  const authVal = formatContractValue(api.auth || (spec && (spec.auth || spec.authPolicy)));
  const idempVal = formatContractValue(api.idempotency || (spec && (spec.idempotency || spec.idempotencyKey)));
  const rows = [
    { label: '名称', value: api.name || '未登记' },
    { label: '方法与路径', value: `${api.method || '—'} ${api.path || ''}`.trim(), mono: true },
    { label: '调用方 / 消费方', value: consumers || '未登记' },
    { label: '实现方', value: providers || '未登记' },
    { label: '方向', value: directionText },
    { label: '请求 Schema', value: formatContractValue(api.request) || formatContractValue(api.schema) || '未登记' },
    { label: '响应 Schema', value: formatContractValue(api.response) || '未登记' },
    { label: '错误码', value: errors || '未登记' },
    { label: '鉴权', value: authVal || '未登记（契约无此字段）' },
    { label: '幂等', value: idempVal || '未登记（契约无此字段）' },
    { label: '契约版本', value: api.version || '未登记' },
  ];
  const trace = (extra && extra.trace) || null;
  if (trace) {
    if (listOf(trace.aggregates).length) {
      rows.push({
        label: '关联聚合',
        value: trace.aggregates.map((a) => `${a.name || a.id}（${a.id}）`).join('、'),
      });
    }
    if (listOf(trace.tables).length) {
      rows.push({
        label: '关联物理表',
        value: trace.tables.map((t) => (t.cnName ? `${t.cnName}（${t.name || t.id}）` : (t.name || t.id))).join('、'),
      });
    }
    if (listOf(trace.at).length) {
      rows.push({
        label: '关联验收用例',
        value: trace.at.slice(0, 6).map((s) => `${s.id} ${s.name || ''}`.trim()).join('；')
          + (trace.at.length > 6 ? ` 等 ${trace.at.length} 条` : ''),
      });
    }
  }
  return rows;
}

export function eventList(view, pbcId) {
  const group = activePBCGroup(view, pbcId);
  const id = ((group && group.pbc) || {}).id || pbcId || '';
  const events = (view && view.events) || {};
  const touch = (e) => !id || e.producerPbcId === id || matchesPBC(id, e.consumers);
  return {
    published: listOf(events.published).filter(touch),
    subscribed: listOf(events.subscribed).filter(touch),
    unlabeled: listOf(events.unlabeled).filter(touch),
    known: !!view && !!events,
  };
}

export function eventDetailRows(ev, resolveName = null, extra = null) {
  if (!ev) return [];
  const fmt = (id) => {
    const raw = String(id || '').trim();
    if (!raw) return '';
    if (typeof resolveName === 'function') {
      const name = String(resolveName(raw) || '').trim();
      if (name && name !== raw) return `${name}（${raw}）`;
    }
    return raw;
  };
  const producers = [ev.producerPbcId, ev.producerComponentId].map(fmt).filter(Boolean).join(' / ');
  const consumers = listOf(ev.consumers).map(fmt).filter(Boolean).join('、');
  const spec = (extra && extra.eventSpec) || null;
  const deliveryParts = [];
  if (spec) {
    if (spec.retryPolicy) deliveryParts.push(`重试：${spec.retryPolicy}`);
    if (spec.idempotencyKey) deliveryParts.push(`幂等键：${spec.idempotencyKey}`);
    if (spec.orderingKey) deliveryParts.push(`保序键：${spec.orderingKey}`);
    if (spec.dlqTopic) deliveryParts.push(`死信：${spec.dlqTopic}`);
  }
  return [
    { label: '事件名称', value: ev.name || ev.id || '未登记' },
    { label: 'Topic', value: ev.topic || '未登记', mono: true },
    { label: '方向', value: ev.direction === 'sub' || ev.direction === 'subscribe' || ev.direction === '订阅' ? '订阅' : ev.direction ? '发布' : '未标方向' },
    { label: 'Payload', value: formatContractValue(ev.payload) || '未登记' },
    { label: '生产者', value: producers || '未登记' },
    { label: '消费者', value: consumers || '未登记' },
    { label: '投递策略', value: deliveryParts.join(' · ') || '未登记（契约无此字段）' },
    { label: '契约版本', value: ev.version || '未登记' },
  ];
}

export function sequenceList(view, pbcId) {
  const group = activePBCGroup(view, pbcId);
  const pbc = (group && group.pbc) || {};
  const id = pbc.id || pbcId || '';
  const all = listOf(view && view.sequences && view.sequences.pbc);
  const items = id ? all.filter((s) => s.pbcId === id) : all;
  return { items, known: !!view && !!view.sequences };
}

// designCheckRows 汇总设计检查：服务端校验诊断 + 未登记块 + 归属/必填/索引/订阅对应
// 等可确定性判出的缺口。缺失如实写「未登记」，不编造通过结论。
export function designCheckRows(view, pbcId) {
  if (!view) return { known: false, rows: [], text: UNKNOWN_TEXT };
  const group = activePBCGroup(view, pbcId);
  const pbc = (group && group.pbc) || {};
  const rows = [];
  const add = (r) => rows.push({ severity: 'warn', ...r });
  const validation = (view.validation && listOf(view.validation.issues)) || [];
  for (const i of validation) {
    add({
      code: i.code || 'VALIDATION', path: i.path || '', severity: i.severity || 'warn',
      text: i.text || '', source: '服务端校验', blocks: listOf(i.blocks),
    });
  }
  const cov = (view.coverage && listOf(view.coverage.missing)) || [];
  for (const block of cov) {
    add({ code: 'UI_COVERAGE_MISSING', path: `structure.${block}`, severity: 'warn', text: `未登记设计块：${block}`, source: '覆盖报告' });
  }
  if (!group) {
    add({ code: 'UI_PBC_MISSING', path: 'pbcs', severity: 'warn', text: '未登记 PBC（判不了）', source: '归属' });
  }
  const comps = listOf(group && group.components);
  const aggs = listOf(group && group.aggregates);
  const tables = listOf(group && group.tables);
  const apis = listOf(group && group.apis);
  const events = listOf(group && group.events);
  if (group && !comps.length) add({ code: 'UI_NO_COMPONENT', path: 'components', severity: 'warn', text: '未登记服务组件', source: '必填项' });
  for (const c of comps) {
    if (!String(c.name || '').trim()) add({ code: 'UI_REQUIRED_MISSING', path: `components/${c.id || '?'}.name`, severity: 'block', text: '组件缺少名称', source: '必填项', targetKind: 'service', targetId: c.id || '' });
    if (!String(c.ownerPbcId || '').trim() && String(pbc.id || '').trim()) add({ code: 'UI_OWNER_MISSING', path: `components/${c.id || '?'}.ownerPbcId`, severity: 'block', text: `组件 ${c.name || c.id} 未归属 PBC`, source: '归属', targetKind: 'service', targetId: c.id || '' });
  }
  for (const a of aggs) {
    if (!String(a.name || '').trim()) add({ code: 'UI_REQUIRED_MISSING', path: `aggregates/${a.id || '?'}.name`, severity: 'block', text: '聚合缺少名称', source: '必填项', targetKind: 'aggregate', targetId: a.id || '' });
    if (!String(a.root || '').trim()) add({ code: 'UI_AGGREGATE_ROOT_MISSING', path: `aggregates/${a.id || '?'}.root`, severity: 'block', text: `聚合 ${a.name || a.id} 缺少聚合根`, source: '必填项', targetKind: 'aggregate', targetId: a.id || '' });
    if (!String(a.pbcId || '').trim() && String(pbc.id || '').trim()) add({ code: 'UI_OWNER_MISSING', path: `aggregates/${a.id || '?'}.pbcId`, severity: 'block', text: `聚合 ${a.name || a.id} 未归属 PBC`, source: '归属', targetKind: 'aggregate', targetId: a.id || '' });
  }
  for (const t of tables) {
    if (!String(t.name || '').trim()) add({ code: 'UI_REQUIRED_MISSING', path: `tables/${t.id || '?'}.name`, severity: 'block', text: '表缺少表名', source: '必填项', targetKind: 'table', targetId: t.id || '' });
    if (!String(t.aggregateId || '').trim()) add({ code: 'UI_TABLE_AGGREGATE_MISSING', path: `tables/${t.id || '?'}.aggregateId`, severity: 'block', text: `表 ${t.name || t.id} 未关联聚合`, source: '归属', targetKind: 'table', targetId: t.id || '' });
    if (!listOf(t.columns).length) add({ code: 'UI_REQUIRED_MISSING', path: `tables/${t.id || '?'}.columns`, severity: 'warn', text: `表 ${t.name || t.id} 未登记字段`, source: '必填项', targetKind: 'table', targetId: t.id || '' });
    const colNames = new Set(listOf(t.columns).map((c) => String(c.name || '').trim()).filter(Boolean));
    for (const idx of listOf(t.indexes)) {
      for (const col of listOf(idx.columns)) {
        if (!colNames.has(String(col).trim())) {
          add({ code: 'UI_INDEX_COLUMN_MISSING', path: `tables/${t.id || '?'}.indexes/${idx.name || '?'}`, severity: 'warn', text: `表 ${t.name || t.id} 索引 ${idx.name || ''} 引用不存在的列 ${col}`, source: '索引字段', targetKind: 'table', targetId: t.id || '' });
        }
      }
    }
  }
  for (const a of apis) {
    for (const [field, label] of [['method', '方法'], ['path', '路径'], ['name', '名称']]) {
      if (!String(a[field] || '').trim()) add({ code: 'UI_REQUIRED_MISSING', path: `apis/${a.id || '?'}.${field}`, severity: 'block', text: `接口 ${a.name || a.id || ''} 缺少${label}`, source: '必填项', targetKind: 'api', targetId: a.id || '' });
    }
    if (!String(a.providerPbcId || '').trim() && String(pbc.id || '').trim()) add({ code: 'UI_OWNER_MISSING', path: `apis/${a.id || '?'}.providerPbcId`, severity: 'warn', text: `接口 ${a.name || a.id} 未写提供方 PBC`, source: '归属', targetKind: 'api', targetId: a.id || '' });
    if (!String(a.schema || '').trim() && !(String(a.request || '').trim() && String(a.response || '').trim())) {
      add({ code: 'UI_CONTRACT_SHAPE', path: `apis/${a.id || '?'}.schema`, severity: 'warn', text: `接口 ${a.name || a.id} 请求/响应契约结构不完整`, source: '契约结构', targetKind: 'api', targetId: a.id || '' });
    }
  }
  for (const e of events) {
    if (!String(e.topic || '').trim()) add({ code: 'UI_REQUIRED_MISSING', path: `events/${e.id || '?'}.topic`, severity: 'block', text: '事件缺少 topic', source: '必填项', targetKind: 'event', targetId: e.id || '' });
    if (!String(e.direction || '').trim()) add({ code: 'UI_REQUIRED_MISSING', path: `events/${e.id || '?'}.direction`, severity: 'warn', text: `事件 ${e.topic || e.id} 未标方向`, source: '必填项', targetKind: 'event', targetId: e.id || '' });
    if (!String(e.payload || '').trim()) add({ code: 'UI_REQUIRED_MISSING', path: `events/${e.id || '?'}.payload`, severity: 'warn', text: `事件 ${e.topic || e.id} 未登记 payload`, source: '必填项', targetKind: 'event', targetId: e.id || '' });
    if (e.direction === 'pub' || e.direction === 'publish' || e.direction === '发布') {
      if (!String(e.producerPbcId || '').trim() && String(pbc.id || '').trim()) add({ code: 'UI_OWNER_MISSING', path: `events/${e.id || '?'}.producerPbcId`, severity: 'warn', text: `发布事件 ${e.topic || e.id} 未写生产者 PBC`, source: '归属', targetKind: 'event', targetId: e.id || '' });
    }
  }
  // 订阅对应事件：订阅条目的 topic 必须能找到发布条目。
  for (const e of events) {
    const dir = String(e.direction || '').toLowerCase();
    if (['sub', 'subscribe', '订阅'].includes(dir)) {
      const hasPub = events.some((x) => x.topic === e.topic && ['pub', 'publish', '发布'].includes(String(x.direction || '').toLowerCase()));
      if (!hasPub) add({ code: 'UI_EVENT_NO_PUBLISHER', path: `events/${e.id || '?'}.topic`, severity: 'block', text: `订阅事件 ${e.topic || e.id} 找不到对应发布事件`, source: '订阅对应事件', targetKind: 'event', targetId: e.id || '' });
    }
  }
  // 无主资源（服务端分组出来的）：全局保留一条，避免静默丢失。
  const unowned = (view && view.unowned) || {};
  if (listOf(unowned.datastores).length || listOf(unowned.middleware).length) {
    add({ code: 'UI_RESOURCE_NO_OWNER', path: 'unowned', severity: 'block', text: '存在无主数据或中间件资源', source: '归属' });
  }
  const blocking = rows.filter((r) => r.severity === 'block').length;
  return {
    known: true,
    rows,
    blocking,
    text: rows.length ? `${rows.length} 项待补齐${blocking ? `（${blocking} 项阻断）` : ''}` : '没有发现设计缺口',
  };
}

// topologyForOverview 把整体 AD 的入口边与依赖按 PBC key 分组，供页面卡片/连线使用。
export function overviewGraph(ov) {
  const pbcs = overviewPBCs(ov);
  const names = new Map(pbcs.map((p) => [p.key, p.name || p.id || p.key]));
  const entryEdges = overviewEntryEdges(ov).map((e) => ({
    ...e, providerName: e.providerName || names.get(e.providerKey) || e.providerKey,
  }));
  const deps = overviewDependencies(ov).map((d) => ({
    ...d,
    fromName: d.fromName || names.get(d.fromKey) || d.fromKey,
    toName: d.toName || names.get(d.toKey) || d.toKey,
  }));
  const flows = overviewEventFlows(ov).map((f) => ({
    ...f,
    producerName: f.producerName || names.get(f.producerKey) || f.producerKey,
    consumerName: f.consumerName || names.get(f.consumerKey) || f.consumerKey,
  }));
  return { pbcs, names, entryEdges, deps, flows };
}

// ---------- 分阶段设计运行状态与候选 PBC 绑定（Gitee #IL4IIE） ----------
//
// 所有状态、错误摘要、建议与动作可用性都读服务端下发的 designRun/actions；
// 这里只做摆法、默认值与「缺字段显示判不了」，不重新判定权限或运行结果。

const DESIGN_RUN_TONE = {
  not_started: 't-gray',
  running: 't-info',
  blocked: 't-warn',
  done: 't-ok',
  failed: 't-err',
  canceled: 't-gray',
};

export function designRunStatus(run) {
  if (!run || !run.status) {
    return { status: 'not_started', label: '未开始', tone: 't-gray', stage: '', stageText: '' };
  }
  const status = run.status;
  return {
    status,
    label: run.statusText || status,
    tone: DESIGN_RUN_TONE[status] || 't-gray',
    stage: run.stage || '',
    stageText: run.stageText || (run.stage ? '阶段 ' + run.stage : ''),
  };
}

// designRunStages 把阶段记录摆成表格行；没有记录时返回空列表（显示「尚无阶段记录」）。
export function designRunStages(run) {
  return listOf(run && run.stages).map((s, i) => ({
    key: `${s.stage || '?'}-${s.seq || i}-${s.state || ''}`,
    stage: s.stage || '',
    label: s.label || '',
    state: s.state || '',
    stateText: s.stateText || s.state || '判不了',
    at: s.at || '',
    detail: s.detail || '',
    model: s.model || '',
    configuredModel: s.configuredModel || '',
    actualModel: s.actualModel || s.model || '',
    fallbackUsed: !!s.fallbackUsed,
    fallbackReason: s.fallbackReason || '',
    tokens: s.tokens || 0,
    modelAttempts: s.modelAttempts || 0,
    corrections: s.corrections || 0,
    attempt: s.attempt || 0,
    issueCount: s.issueCount != null ? s.issueCount : listOf(s.issues).length,
    issues: listOf(s.issues),
  }));
}

export function designRunModeMeta(run) {
  const mode = (run && run.mode) || '';
  switch (mode) {
    case 'macro':
      return { mode, label: '项目宏观 AD（A–B 拆解 PBC）', shortLabel: '宏观战略 A–B', tone: 't-info' };
    case 'pbc_detail':
      return { mode, label: 'PBC 详细 AD（C–F）', shortLabel: 'PBC 详细 C–F', tone: 't-accent' };
    case 'full':
      return { mode, label: '快速全量 AD（A–F）', shortLabel: '全量 A–F', tone: 't-gray' };
    default:
      return { mode: '', label: '', shortLabel: '', tone: 't-gray' };
  }
}

// designRunDetailRows 是运行详情的键值行：版本、时间、模型、错误摘要与建议。
export function designRunDetailRows(run) {
  if (!run) return [];
  const rows = [];
  const add = (label, value) => {
    if (value !== undefined && value !== null && String(value).trim() !== '') {
      rows.push({ label, value: String(value) });
    }
  };
  const status = designRunStatus(run);
  const modeMeta = designRunModeMeta(run);
  add('运行状态', status.label + (run.voided ? '（已作废）' : ''));
  add('设计模式', run.modeLabel || modeMeta.label);
  add('当前阶段', run.stage ? (run.stageText || status.stageText) : '');
  add('关联 BRD 版本', [run.brdVersion, run.brdDigest ? shortDigest(run.brdDigest) : ''].filter(Boolean).join(' · '));
  add('当前最新 BRD', [run.currentBrdVersion, run.currentBrdDigest ? shortDigest(run.currentBrdDigest) : ''].filter(Boolean).join(' · '));
  add('模型', run.model);
  if (run.fallbackUsed && run.fallbackNotice) {
    add('模型回退', run.fallbackNotice);
  }
  add('规范版本', run.specVersion);
  add('技能版本', run.skillVersion);
  add('输入指纹', run.inputFingerprint ? shortDigest(run.inputFingerprint) : '');
  add('复用来源', run.deterministicReuse && run.reusedFromRunId
    ? `确定性复用自 ${run.reusedFromRunId}（输入指纹一致，产出 100% 相同）`
    : '');
  add('开始时间', run.startedAt);
  add('结束时间', run.finishedAt);
  add('错误摘要', run.errorSummary);
  add('可操作建议', run.suggestion);
  return rows;
}

function shortDigest(d) {
  const s = String(d || '');
  if (s.startsWith('sha256:') && s.length > 19) return s.slice(0, 19) + '…';
  return s;
}

export function designRunActions(out) {
  const a = (out && out.actions) || {};
  return {
    writable: !!a.writable,
    canStart: !!a.canStart,
    canResume: !!a.canResume,
    canCancel: !!a.canCancel,
    resumeStage: a.resumeStage || '',
    startBrdVersion: a.startBrdVersion || '',
    reason: a.reason || {},
  };
}

// designRunStartBody 构造发起/续跑请求体：续跑复用运行固定的 BRD 版本与范围，
// 发起用服务端给的最新版本；resumeFrom 只给失败阶段。
export function designRunStartBody(run, actions, opts = {}) {
  const a = actions || {};
  if (opts.resume && a.canResume) {
    const body = {
      brdVersion: (run && run.brdVersion) || a.startBrdVersion || '',
      scope: (run && run.scope) || 'system',
      resumeFrom: a.resumeStage || (run && run.stage) || '',
    };
    if (run && run.mode) body.mode = run.mode;
    return body;
  }
  const body = {
    brdVersion: a.startBrdVersion || (run && run.currentBrdVersion) || '',
    scope: 'system',
  };
  if (opts.mode) body.mode = opts.mode;
  if (opts.forceRegenerate) body.forceRegenerate = true;
  return body;
}

export function overviewCandidates(out) {
  return listOf(out && out.candidates);
}

// overviewCandidateOf 按卡片 key / PBC ID 找候选信息；没有时返回 null。
export function overviewCandidateOf(out, card) {
  if (!card) return null;
  const list = overviewCandidates(out);
  return list.find((c) => (card.key && c.key === card.key) || (card.id && c.pbcId === card.id)) || null;
}

// designRunStageLabel 是阶段的中文标签（服务端没给时退回阶段字母）。
export function designRunStageLabel(stage) {
  const map = {
    A: 'BRD 归一', B: '业务本体与 DDD 战略模型', C: '战术模型',
    D: '技术投影', E: 'AT 推导', F: '整体收敛',
  };
  return map[stage] || (stage ? '阶段 ' + stage : '判不了');
}

// candidateBindBody 构造显式绑定请求：总是带 confirm=true；有未绑定的同名/指定
// 已有单元时带上 unitId（只关联、不新建、不覆盖）。
export function candidateBindBody(candidate, extra = {}) {
  const c = candidate || {};
  const body = {
    runId: c.runId || '',
    pbcId: c.pbcId || '',
    confirm: true,
    ...extra,
  };
  if (!c.bound && c.unitId && !body.unitId) body.unitId = c.unitId;
  if (!body.unitName && extra.unitName) body.unitName = extra.unitName;
  return body;
}

// candidateBindText 把绑定回执翻成一句可读提示。
export function candidateBindText(res) {
  if (!res) return '';
  const unit = res.unitName || res.unitId || '交付单元';
  if (res.macroBound) {
    return res.alreadyBound
      ? `已绑定交付单元：${unit}（待补齐 PRD / AT 后生成详细 AD）`
      : `已绑定交付单元：${unit}（未生成 AD 草稿；请补齐 PRD / AT 后生成详细 AD）`;
  }
  if (res.isMacroSkeleton || res.stageScope === 'macro_skeleton') {
    return `已绑定 PBC 战略骨架：${unit}（待补齐 PRD / AT 后生成详细 AD）`;
  }
  if (!res.adVersion) {
    return `已绑定交付单元：${unit}（待补齐 PRD / AT 后生成详细 AD）`;
  }
  const ver = 'AD ' + res.adVersion;
  const prefix = res.alreadyBound ? '已绑定到' : '已绑定并写入草稿：';
  return `${prefix} ${unit} · ${ver}（未确认、未授权）`;
}

// ---------- 两段式 AD：PBC 级详细 AD 上游就绪、阶段进度与防脑裂漂移（Gitee #IL5UIB） ----------

export function pbcDesignInputChips(pbcDesign) {
  const inputs = (pbcDesign && pbcDesign.inputs) || {};
  const specs = [
    { key: 'macroAd', fallbackLabel: '项目宏观 AD', optional: true },
    { key: 'prd', fallbackLabel: '本 PBC PRD', optional: false },
    { key: 'at', fallbackLabel: '本 PBC AT', optional: true },
    { key: 'proto', fallbackLabel: '本 PBC 原型', optional: true },
  ];
  return specs.map(({ key, fallbackLabel, optional }) => {
    const item = inputs[key] || {};
    const ready = !!item.ready;
    const isOpt = item.optional != null ? !!item.optional : optional;
    let stateText = ready ? (item.version ? `✓ ${item.version}` : '✓ 就绪') : (isOpt ? '可选' : '待补');
    if (key === 'macroAd' && ready) stateText = '✓ 已就绪';
    if (key === 'prd' && ready && item.version) stateText = `✓ v${item.version}`;
    if (key === 'at' && ready && item.version) stateText = `✓ v${item.version}`;
    if (key === 'proto') {
      stateText = ready ? (item.version ? `✓ ${item.version}（已纳入参考）` : '✓ 已纳入参考') : '未上传（可选）';
    }
    const tone = ready ? 't-ok' : (isOpt ? 't-gray' : 't-warn');
    return {
      key,
      label: item.label || fallbackLabel,
      ready,
      optional: isOpt,
      version: item.version || '',
      stateText,
      detail: item.detail || '',
      tone,
    };
  });
}

const PBC_DETAIL_STAGE_STEPS = [
  { key: 'C', stage: 'C', label: 'C 领域聚合' },
  { key: 'D1', stage: 'D', label: 'D1 物理模型与组件' },
  { key: 'D2', stage: 'D', label: 'D2 接口与事件时序' },
  { key: 'E', stage: 'E', label: 'E 用例/AT 对齐' },
  { key: 'F', stage: 'F', label: 'F ADR 决策' },
];

export function pbcDesignStageSteps(pbcDesign) {
  const run = (pbcDesign && pbcDesign.run) || null;
  const stages = listOf(run && run.stages);
  const doneSet = new Set(stages.filter((s) => s.state === 'finished').map((s) => s.stage));
  const failSet = new Set(stages.filter((s) => s.state === 'failed').map((s) => s.stage));
  const curStage = (run && run.stage) || '';
  const status = (run && run.status) || 'not_started';
  return PBC_DETAIL_STAGE_STEPS.map((step) => {
    let state = 'pending';
    if (status === 'done' || doneSet.has(step.stage)) {
      state = 'done';
    } else if (status === 'blocked' && (curStage === step.stage || failSet.has(step.stage))) {
      state = 'failed';
    } else if (status === 'running' && curStage === step.stage) {
      state = 'running';
    }
    return { ...step, state };
  });
}

export function pbcDetailStartBody(pbcDesign, opts = {}) {
  const unitId = (pbcDesign && pbcDesign.unitId) || opts.unitId || '';
  const body = {
    scope: 'pbc:' + unitId,
    mode: 'pbc_detail',
  };
  if (opts.allowSkipPrd) body.allowSkipPrd = true;
  if (opts.forceRegenerate) body.forceRegenerate = true;
  if (opts.resume && pbcDesign && pbcDesign.canResume) {
    body.resumeFrom = pbcDesign.resumeStage || (pbcDesign.run && pbcDesign.run.stage) || '';
    if (pbcDesign.run && pbcDesign.run.brdVersion) body.brdVersion = pbcDesign.run.brdVersion;
  }
  return body;
}

export function upstreamDriftBanner(drift) {
  if (!drift || !drift.stale) {
    return { stale: false, headline: '', reasons: [] };
  }
  const reasons = listOf(drift.reasons).filter(Boolean);
  const changed = [];
  if (drift.prdStale) changed.push('PRD');
  if (drift.atStale) changed.push('AT');
  if (drift.protoStale) changed.push('原型');
  if (drift.brdStale) changed.push('BRD');
  if (drift.macroAdStale) changed.push('宏观 AD');
  const label = changed.length ? changed.join(' / ') : 'PRD / AT';
  const headline = drift.protoStale && !drift.prdStale && !drift.atStale
    ? '上游原型已更新，当前详细 AD 可能与最新原型设计不一致，建议重新生成或复核'
    : `上游 ${label} 已更新，当前详细 AD 可能与最新需求或原型不一致，建议重新生成或复核`;
  return {
    stale: true,
    headline,
    reasons,
  };
}

/**
 * 判定 PBCADPanel 是否允许发起 GET /api/artifacts/ad-design。
 * 单元状态未同步到当前 props.unit 或仍在加载中时，严禁抢跑请求 ad-design，彻底消除切单元 404 与「判不了」闪现。
 */
export function resolveUnitADLoadAction({ previewSource, unit, state, stateStatus } = {}) {
  if (previewSource && previewSource.project && previewSource.pbcId) {
    return 'preview';
  }
  if (!unit) {
    return 'clear';
  }
  if (!state || state.pbc !== unit) {
    return stateStatus === 'error' ? 'state-error' : 'wait';
  }
  const adVersions = state.versions && state.versions.ad;
  if (!Array.isArray(adVersions) || adVersions.length === 0) {
    return 'no-ad';
  }
  return 'load';
}

/**
 * 判定分阶段 AD / PBC 详细 AD 运行提示横幅形态：
 * - running / queued / pending：绝不展示红字「生成阻塞」；若有阶段中间校验/自动修复信息，以温和中性提示呈现；
 * - blocked / failed：展示「生成阻塞」告警与具体错误摘要；
 * - 其他状态（done / not_started / canceled 等）：不展示。
 */
export function pbcRunBannerState(run) {
  if (!run || typeof run !== 'object') {
    return { kind: 'none', headline: '', detail: '' };
  }
  const status = String(run.status || run.state || '').trim().toLowerCase();
  const detail = String(run.errorSummary || run.detail || '').trim();
  const stages = listOf(run.stages);
  const hasCorrection = stages.some((s) => s && (s.state === 'corrected' || Number(s.corrections || 0) > 0));

  if (status === 'running' || status === 'queued' || status === 'pending') {
    if (detail || hasCorrection) {
      return {
        kind: 'recovering',
        headline: '阶段校验发现待收敛项，正在自动修复中…',
        detail,
      };
    }
    return { kind: 'none', headline: '', detail: '' };
  }
  if (status === 'blocked' || status === 'failed') {
    if (detail) {
      return {
        kind: 'blocked',
        headline: '生成阻塞：',
        detail,
      };
    }
  }
  return { kind: 'none', headline: '', detail: '' };
}
