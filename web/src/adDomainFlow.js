import { activePBCGroup, listOf } from './adWorkbench.js';

// PBC 领域模型三段式过程化视图纯函数（Gitee #IL5TCT）。
//
// 设计原则：
// 1. 按人类理解业务的自然动线组织每个聚合：
//    ① 谁来触发（输入动作 / 命令，左 → 中）
//    ② 聚合核心与中间过程（聚合根、状态流转、核心规则/不变量、内部实体/值对象、领域服务、外部 ID 引用）
//    ③ 产出结果（领域事件，中 → 右，含下游订阅方）
// 2. 所有节点、规则、状态机、四色分类、接口与事件订阅均来自服务端真实 AD 视图，不编造缺失字段。
// 3. 因果链路优先读取模型显式关联（ruleIds、stateMachine、topic、接口名）；
//    对存量未显式建边的命令↔事件/对象，提供通用中英文词根关联并在元信息中明确标为「关联链路」（inferred），
//    仅用于辅助理解与高亮，不改写原始契约数据。

export const DOMAIN_FOUR_COLORS = [
  { key: 'moment_interval', label: '时标与凭证', shortLabel: '时标/凭证', toneClass: 'tone0', hex: '#dc6797' },
  { key: 'role', label: '角色', shortLabel: '角色', toneClass: 'tone1', hex: '#edab36' },
  { key: 'party_place_thing', label: '参与方、地点与物品', shortLabel: '参与方/物', toneClass: 'tone2', hex: '#40a473' },
  { key: 'description', label: '描述', shortLabel: '描述', toneClass: 'tone3', hex: '#489ada' },
];

const COLOR_MAP = new Map(DOMAIN_FOUR_COLORS.map((c) => [c.key, c]));

const EN_ID_REF_RE = /^([A-Za-z][A-Za-z0-9_]*)Id$/;
const CN_ID_REF_RE = /^(.+?)(?:ID|Id|_id)$/;

// 通用停用词：仅剥离极少数无区分度的虚词前缀，保留「提交/完成/审批/发布」等真实业务动词。
const GENERIC_PREFIX_RE = /^(开展|执行|进行|维护|管理|处理|配置|制定|编制|记录|查看|接收|关联|所属|当前|源|原|目标)/;
const GENERIC_VERB_STOP = new Set([
  '管理', '维护', '配置', '处理', '操作', '信息', '记录', '数据', '任务', '单据', '状态', '结果', '规则', '版本', '服务', '系统', '账单', '报表',
]);

function normKey(s) {
  return String(s || '').replace(/[-_\s]/g, '').toLowerCase();
}

function trimAggSuffix(s) {
  return String(s || '').replace(/聚合$/, '').trim();
}

function buildNameLookup(view) {
  const map = new Map();
  const design = (view && view.design) || {};
  const project = (view && view.project) || {};
  if (project.actorNames && typeof project.actorNames === 'object') {
    for (const [k, v] of Object.entries(project.actorNames)) {
      if (k && v) map.set(k, v);
    }
  }
  for (const list of [design.actors, design.pbcs, design.components, design.aggregates]) {
    for (const item of listOf(list)) {
      if (item && item.id && item.name && !map.has(item.id)) {
        map.set(item.id, item.name);
      }
    }
  }
  return map;
}

function buildConceptLookup(view) {
  const byName = new Map();
  const byNorm = new Map();
  const all = [
    ...listOf(view && view.concepts),
    ...listOf(view && view.design && view.design.concepts),
  ];
  for (const c of all) {
    if (!c || !c.name) continue;
    if (!byName.has(c.name)) byName.set(c.name, c);
    const nk = normKey(c.name);
    if (nk && !byNorm.has(nk)) byNorm.set(nk, c);
  }
  return {
    find(name, fallbackName = '') {
      const n1 = String(name || '').trim();
      const n2 = trimAggSuffix(fallbackName);
      if (n1 && byName.has(n1)) return byName.get(n1);
      if (n1 && byNorm.has(normKey(n1))) return byNorm.get(normKey(n1));
      if (n2 && byName.has(n2)) return byName.get(n2);
      if (n2 && byNorm.has(normKey(n2))) return byNorm.get(normKey(n2));
      return null;
    },
  };
}

function buildRuleLookup(view) {
  const map = new Map();
  const rules = listOf(view && view.design && view.design.businessRules);
  for (const r of rules) {
    if (r && r.id) map.set(r.id, r);
  }
  return map;
}

function buildEventMetaLookup(view, group, names) {
  const byTopic = new Map();
  const byName = new Map();
  const flows = listOf(view && view.project && view.project.eventFlows);
  const allEvents = [
    ...listOf(group && group.events),
    ...listOf(view && view.events && view.events.published),
    ...listOf(view && view.events && view.events.subscribed),
    ...listOf(view && view.design && view.design.events),
  ];
  for (const ev of allEvents) {
    if (!ev) continue;
    const consumers = new Set();
    for (const c of listOf(ev.consumers)) {
      const resolved = names.get(c) || c;
      if (resolved) consumers.add(resolved);
    }
    if (ev.topic) {
      for (const f of flows) {
        if (f && f.topic === ev.topic && f.consumerName) consumers.add(f.consumerName);
      }
    }
    const meta = {
      record: ev,
      payload: ev.payload || '',
      consumers: [...consumers],
    };
    if (ev.topic && !byTopic.has(ev.topic)) byTopic.set(ev.topic, meta);
    if (ev.name && !byName.has(ev.name)) byName.set(ev.name, meta);
  }
  for (const f of flows) {
    if (!f || !f.topic) continue;
    if (!byTopic.has(f.topic)) {
      byTopic.set(f.topic, {
        record: null,
        payload: f.payload || '',
        consumers: f.consumerName ? [f.consumerName] : [],
      });
    } else if (f.consumerName) {
      const existing = byTopic.get(f.topic);
      if (!existing.consumers.includes(f.consumerName)) existing.consumers.push(f.consumerName);
    }
  }
  return { byTopic, byName };
}

function extractBigrams(text) {
  const clean = String(text || '')
    .replace(/[已将被了与和及的]/g, '')
    .replace(/[^a-zA-Z0-9\u4e00-\u9fa5]/g, '')
    .toLowerCase();
  const set = new Set();
  if (!clean) return set;
  // 中文两字词元 + 英文单词
  const enWords = clean.match(/[a-z0-9]{2,}/g) || [];
  for (const w of enWords) set.add(w);
  const zh = clean.replace(/[a-z0-9]/g, '');
  if (zh.length === 1) {
    set.add(zh);
  } else {
    for (let i = 0; i < zh.length - 1; i++) {
      const bg = zh.slice(i, i + 2);
      if (!GENERIC_VERB_STOP.has(bg)) set.add(bg);
    }
  }
  return set;
}

function stripCoreNoun(text, coreTerms) {
  let out = String(text || '').trim();
  // 按长度降序剥离核心名词，避免短词抢先切碎长词（如先剥「巡检异常」再剥「巡检」）。
  const sorted = [...coreTerms].filter((t) => t && t.length >= 2).sort((a, b) => b.length - a.length);
  for (const t of sorted) {
    out = out.split(t).join('');
  }
  return out.replace(/[已将被了的]/g, '').replace(GENERIC_PREFIX_RE, '').trim();
}

function stemOverlapScore(textA, textB, coreTerms = []) {
  const a = String(textA || '').trim();
  const b = String(textB || '').trim();
  if (!a || !b) return 0;
  if (a === b) return 12;
  const stemA = stripCoreNoun(a, coreTerms);
  const stemB = stripCoreNoun(b, coreTerms);
  if (stemA && stemB) {
    if (stemA === stemB) return 10;
    if (stemA.length >= 2 && stemB.includes(stemA)) return 8;
    if (stemB.length >= 2 && stemA.includes(stemB)) return 8;
  }
  const bgA = extractBigrams(stemA);
  const bgB = extractBigrams(stemB);
  let shared = 0;
  for (const x of bgA) {
    if (bgB.has(x)) shared++;
  }
  if (shared >= 2) return 7;
  if (shared === 1) return 5;
  // 剥离后的双字动作首字匹配（如 完工 vs 完成 -> 完），仅限两个词都很短时
  if (stemA.length >= 2 && stemB.length >= 2 && stemA.length <= 3 && stemB.length <= 3 && stemA[0] === stemB[0] && /[\u4e00-\u9fa5]/.test(stemA[0])) {
    return 4;
  }
  return 0;
}

function splitLifecycle(lifecycle) {
  const raw = String(lifecycle || '').trim();
  if (!raw) return [];
  return raw.split(/[\/→\->,，、|]+/).map((s) => s.trim()).filter(Boolean);
}

function resolveCrossRefs(agg, aggKey, intraIndex, externalIndex) {
  const refs = [];
  const seen = new Set();
  const ownNames = new Set([
    normKey(agg.name),
    normKey(trimAggSuffix(agg.name)),
    normKey(agg.root),
    ...listOf(agg.entities).map((e) => normKey(e && e.name)),
  ].filter(Boolean));

  for (const ent of listOf(agg.entities)) {
    for (const f of listOf(ent && ent.fields)) {
      const fname = String((f && f.name) || '').trim();
      if (!fname || normKey(fname) === 'id') continue;

      let candidateRaw = '';
      const enMatch = EN_ID_REF_RE.exec(fname);
      if (enMatch) {
        candidateRaw = enMatch[1];
      } else {
        const cnMatch = CN_ID_REF_RE.exec(fname);
        if (cnMatch) candidateRaw = cnMatch[1];
      }
      if (!candidateRaw) continue;

      // 剥离“关联 / 所属 / 目标 / 原”等常见前缀后再匹配聚合名/根名
      const cleaned = candidateRaw.replace(/^(关联|所属|目标|源|原)/, '').trim();
      const candidates = [candidateRaw, cleaned].filter(Boolean).map(normKey);
      if (candidates.some((c) => ownNames.has(c))) continue;

      let hit = null;
      let external = false;
      for (const c of candidates) {
        if (intraIndex.has(c)) {
          const target = intraIndex.get(c);
          if (target.key !== aggKey) {
            hit = target;
            external = false;
            break;
          }
        }
      }
      if (!hit) {
        for (const c of candidates) {
          if (externalIndex.has(c)) {
            const target = externalIndex.get(c);
            if (target.key !== aggKey) {
              hit = target;
              external = true;
              break;
            }
          }
        }
      }
      if (!hit) continue;

      const dedup = `${hit.key}::${fname}`;
      if (seen.has(dedup)) continue;
      seen.add(dedup);

      refs.push({
        id: `${aggKey}#ref-${refs.length}`,
        field: fname,
        sourceEntity: (ent && ent.name) || agg.root || '',
        toKey: hit.key,
        toLabel: hit.label,
        targetPbcName: hit.pbcName || '',
        external,
        kind: 'reference',
        aggregateKey: aggKey,
        targetAggregateKey: hit.key,
      });
    }
  }
  return refs;
}

function matchApiForCommand(cmdName, apis, names) {
  if (!cmdName) return null;
  const target = String(cmdName).trim();
  const exact = apis.find((a) => a && String(a.name || '').trim() === target);
  const hit = exact || apis.find((a) => {
    const an = String((a && a.name) || '').trim();
    return an && (an.includes(target) || target.includes(an));
  });
  if (!hit) return null;
  const actors = listOf(hit.consumers).map((c) => names.get(c) || c).filter(Boolean);
  return {
    id: hit.id || '',
    name: hit.name || '',
    method: hit.method || '',
    path: hit.path || '',
    actors,
    raw: hit,
  };
}

// buildDomainFlowModel 把服务端 ad-design 视图组织成三段式过程化领域模型。
export function buildDomainFlowModel(view, pbcId) {
  const group = activePBCGroup(view, pbcId);
  const pbc = (group && group.pbc) || {};
  const aggregatesRaw = listOf(group && group.aggregates);
  const groupApis = listOf(group && group.apis);
  const names = buildNameLookup(view);
  const concepts = buildConceptLookup(view);
  const ruleLookup = buildRuleLookup(view);
  const eventMeta = buildEventMetaLookup(view, group, names);

  // 构建同 PBC 与跨 PBC 聚合索引，用于准确识别跨聚合 ID 引用
  const intraIndex = new Map();
  const externalIndex = new Map();
  const registerAgg = (map, agg, key, pbcName) => {
    const entry = { key, label: agg.name || agg.id || key, pbcName };
    const keys = [
      agg.name,
      trimAggSuffix(agg.name),
      agg.root,
      ...listOf(agg.entities).map((e) => e && e.name),
    ];
    for (const k of keys) {
      const nk = normKey(k);
      if (nk && !map.has(nk)) map.set(nk, entry);
    }
  };
  aggregatesRaw.forEach((agg, ai) => {
    const key = agg.id || `agg-${ai}`;
    registerAgg(intraIndex, agg, key, pbc.name || '');
  });
  const allDesignAggs = listOf(view && view.design && view.design.aggregates);
  const currentPbcId = pbc.id || pbcId || '';
  for (const agg of allDesignAggs) {
    if (!agg || (currentPbcId && agg.pbcId === currentPbcId)) continue;
    const key = agg.id || agg.name || '';
    if (!key) continue;
    registerAgg(externalIndex, agg, key, names.get(agg.pbcId) || agg.pbcId || '外部域');
  }

  const colorCounts = { moment_interval: 0, role: 0, party_place_thing: 0, description: 0 };
  const aggregates = [];
  const crossAggregateRefs = [];

  aggregatesRaw.forEach((agg, ai) => {
    const key = agg.id || `agg-${ai}`;
    const rootName = agg.root || agg.name || key;
    const aggName = agg.name || agg.id || '未命名聚合';
    const coreTerms = [aggName, trimAggSuffix(aggName), rootName].filter(Boolean);

    // 1. 聚合根与内部实体/值对象
    const rawEntities = listOf(agg.entities);
    const rootEntityRecord = rawEntities.find((e) => e && e.name === rootName) || null;
    const rootConcept = concepts.find(rootName, aggName);
    const rootColor = rootConcept && COLOR_MAP.has(rootConcept.color) ? rootConcept.color : '';
    if (rootColor) colorCounts[rootColor]++;

    const root = {
      key: `${key}#root`,
      id: agg.id || '',
      label: rootName,
      sub: '聚合根',
      type: 'root',
      aggregateKey: key,
      record: agg,
      entityRecord: rootEntityRecord,
      responsibility: agg.responsibility || (rootEntityRecord && rootEntityRecord.responsibility) || '',
      identity: agg.identity || (rootEntityRecord && rootEntityRecord.identity) || '',
      lifecycle: agg.lifecycle || (rootEntityRecord && rootEntityRecord.lifecycle) || '',
      fields: listOf(rootEntityRecord && rootEntityRecord.fields),
      color: rootColor,
      colorLabel: rootColor ? COLOR_MAP.get(rootColor).label : '',
      toneClass: rootColor ? COLOR_MAP.get(rootColor).toneClass : '',
      concept: rootConcept,
    };

    const entities = [];
    rawEntities.forEach((ent, ei) => {
      if (!ent) return;
      if (ent.name === rootName && ei === 0) return;
      if (ent.name === rootName && rootEntityRecord === ent) return;
      const eKey = ent.id || `${key}#ent-${ei}`;
      const concept = concepts.find(ent.name);
      const color = concept && COLOR_MAP.has(concept.color) ? concept.color : '';
      if (color) colorCounts[color]++;
      entities.push({
        key: eKey,
        id: ent.id || '',
        label: ent.name || ent.id || '未命名实体',
        sub: '实体',
        relationLabel: '包含',
        type: 'entity',
        aggregateKey: key,
        record: ent,
        responsibility: ent.responsibility || '',
        identity: ent.identity || '',
        lifecycle: ent.lifecycle || '',
        fields: listOf(ent.fields),
        color,
        colorLabel: color ? COLOR_MAP.get(color).label : '',
        toneClass: color ? COLOR_MAP.get(color).toneClass : '',
        concept,
        linkedCommands: [],
      });
    });

    const valueObjects = [];
    listOf(agg.valueObjects).forEach((vo, vi) => {
      if (!vo) return;
      const vKey = vo.id || `${key}#vo-${vi}`;
      const concept = concepts.find(vo.name);
      const color = concept && COLOR_MAP.has(concept.color) ? concept.color : '';
      if (color) colorCounts[color]++;
      valueObjects.push({
        key: vKey,
        id: vo.id || '',
        label: vo.name || vo.id || '未命名值对象',
        sub: '值对象',
        relationLabel: '持有',
        type: 'value',
        aggregateKey: key,
        record: vo,
        responsibility: vo.responsibility || '',
        fields: listOf(vo.fields),
        color,
        colorLabel: color ? COLOR_MAP.get(color).label : '',
        toneClass: color ? COLOR_MAP.get(color).toneClass : '',
        concept,
        linkedCommands: [],
      });
    });

    // 2. 核心规则（不变量）、状态流转、领域服务
    const invariants = listOf(agg.invariants).map((inv, ii) => {
      const iKey = (inv && inv.id) || `${key}#inv-${ii}`;
      const ruleIds = listOf(inv && inv.ruleIds);
      const rules = ruleIds.map((rid) => ruleLookup.get(rid) || { id: rid, statement: '' });
      return {
        key: iKey,
        id: (inv && inv.id) || '',
        statement: (inv && (inv.statement || inv.name || inv.id)) || '未登记规则',
        ruleIds,
        rules,
        type: 'invariant',
        aggregateKey: key,
        record: inv,
        linkedCommands: [],
      };
    });

    const stateTransitions = listOf(agg.stateMachine).map((sm, si) => {
      const sKey = (sm && sm.id) || `${key}#st-${si}`;
      const ruleId = (sm && sm.ruleId) || '';
      return {
        key: sKey,
        id: (sm && sm.id) || '',
        from: (sm && sm.from) || '?',
        to: (sm && sm.to) || '?',
        event: (sm && sm.event) || '',
        ruleId,
        rule: ruleId ? (ruleLookup.get(ruleId) || { id: ruleId, statement: '' }) : null,
        type: 'stateTransition',
        aggregateKey: key,
        record: sm,
        linkedCommands: [],
        linkedEvents: [],
      };
    });

    const lifecycleSteps = splitLifecycle(root.lifecycle);

    const domainServices = listOf(agg.domainServices).map((dsv, di) => ({
      key: (dsv && dsv.id) || `${key}#dsv-${di}`,
      id: (dsv && dsv.id) || '',
      label: (dsv && (dsv.name || dsv.id)) || '领域服务',
      sub: '领域服务',
      type: 'domainService',
      aggregateKey: key,
      record: dsv,
      linkedEvents: [],
      linkedCommands: [],
    }));

    // 3. 左栏：输入动作（命令）
    const commands = listOf(agg.commands).map((c, ci) => {
      const cKey = (c && c.id) || `${key}#cmd-${ci}`;
      const label = (c && (c.name || c.id)) || '命令';
      const ruleIds = listOf(c && c.ruleIds);
      const rules = ruleIds.map((rid) => ruleLookup.get(rid) || { id: rid, statement: '' });
      const matchedApi = matchApiForCommand(label, groupApis, names);
      return {
        key: cKey,
        id: (c && c.id) || '',
        seq: ci + 1,
        label,
        sub: '命令',
        type: 'command',
        aggregateKey: key,
        record: c,
        ruleIds,
        rules,
        matchedApi,
        actors: matchedApi ? matchedApi.actors : [],
        linkedTransitions: [],
        linkedInvariants: [],
        linkedEvents: [],
        linkedObjects: [],
      };
    });

    // 4. 右栏：输出结果（领域事件）
    const events = listOf(agg.domainEvents).map((ev, ei) => {
      const eKey = (ev && ev.id) || `${key}#ev-${ei}`;
      const label = (ev && (ev.name || ev.topic || ev.id)) || '领域事件';
      const topic = (ev && ev.topic) || '';
      const meta = (topic && eventMeta.byTopic.get(topic)) || eventMeta.byName.get(label) || null;
      return {
        key: eKey,
        id: (ev && ev.id) || '',
        label,
        topic,
        sub: '领域事件',
        type: 'event',
        aggregateKey: key,
        record: ev,
        payload: (meta && meta.payload) || (ev && ev.payload) || '',
        consumers: (meta && meta.consumers) || [],
        eventRecord: (meta && meta.record) || null,
        linkedCommands: [],
        linkedServices: [],
        linkedTransitions: [],
      };
    });

    // 5. 跨聚合 ID 引用（同 PBC 与外部 PBC 分开标识）
    const references = resolveCrossRefs(agg, key, intraIndex, externalIndex);
    for (const r of references) crossAggregateRefs.push(r);

    // 6. 构建端到端因果链路映射（显式引用优先，语义词根次之并标注 source='inferred'）
    const addLink = (arr, item) => {
      if (!arr.some((x) => x.key === item.key)) arr.push(item);
    };

    // 剥离聚合及实体共有名词（避免仅因共享实体名如「巡检异常」就把不同动词误连到同一事件）
    const entityNames = [rootName, ...entities.map((e) => e.label), ...valueObjects.map((v) => v.label)].filter(Boolean);
    const actionCoreTerms = [...new Set([...coreTerms, ...entityNames])];
    const specificEntityOf = (text) => {
      const t = String(text || '');
      const sorted = [...entityNames].filter((n) => n.length >= 2).sort((a, b) => b.length - a.length);
      return sorted.find((n) => t.includes(n)) || '';
    };

    // 6a. 命令 ↔ 不变量（显式 ruleIds 共享，或动作词根匹配）
    for (const cmd of commands) {
      for (const inv of invariants) {
        const sharedRules = cmd.ruleIds.filter((r) => inv.ruleIds.includes(r));
        if (sharedRules.length) {
          addLink(cmd.linkedInvariants, { key: inv.key, label: inv.statement, source: 'explicit', reason: `共享规则 ${sharedRules.join('、')}` });
          addLink(inv.linkedCommands, { key: cmd.key, label: cmd.label, source: 'explicit', reason: `共享规则 ${sharedRules.join('、')}` });
        } else if (stemOverlapScore(cmd.label, inv.statement, actionCoreTerms) >= 5) {
          addLink(cmd.linkedInvariants, { key: inv.key, label: inv.statement, source: 'inferred', reason: '关联链路' });
          addLink(inv.linkedCommands, { key: cmd.key, label: cmd.label, source: 'inferred', reason: '关联链路' });
        }
      }
    }

    // 6b. 命令 ↔ 状态流转（stateMachine.event 精确/动作词根匹配，避免跨实体误配）
    for (const sm of stateTransitions) {
      let bestCmd = null;
      let bestScore = 0;
      for (const cmd of commands) {
        const score = stemOverlapScore(cmd.label, sm.event, actionCoreTerms);
        const bonus = (sm.ruleId && cmd.ruleIds.includes(sm.ruleId) && score >= 5) ? 2 : 0;
        const total = score + bonus;
        if (total >= 5 && total > bestScore) {
          bestScore = total;
          bestCmd = cmd;
        }
      }
      if (bestCmd) {
        const src = bestCmd.label === sm.event ? 'explicit' : 'inferred';
        addLink(bestCmd.linkedTransitions, { key: sm.key, label: `${sm.from} → ${sm.to}`, event: sm.event, source: src });
        addLink(sm.linkedCommands, { key: bestCmd.key, label: bestCmd.label, source: src });
      }
    }

    // 6c. 状态流转 ↔ 领域事件（目标状态 to 或触发词命中事件名，如 待验收→已完成 命中 工单已完成）
    for (const sm of stateTransitions) {
      for (const ev of events) {
        const toScore = stemOverlapScore(sm.to, ev.label, actionCoreTerms);
        const evScore = stemOverlapScore(sm.event, ev.label, actionCoreTerms);
        if (Math.max(toScore, evScore) >= 5) {
          addLink(sm.linkedEvents, { key: ev.key, label: ev.label, source: 'inferred' });
          addLink(ev.linkedTransitions, { key: sm.key, label: `${sm.from} → ${sm.to}`, source: 'inferred' });
        }
      }
    }

    // 6d. 命令 ↔ 领域事件（先算直接动作词根匹配，再结合状态机传导；同事件仅取最优匹配，防止多实体串连）
    for (const ev of events) {
      const evEntity = specificEntityOf(ev.label);
      const scored = [];
      for (const cmd of commands) {
        const cmdEntity = specificEntityOf(cmd.label);
        // 若命令与事件各自明确指向本聚合内的不同实体（如「能耗报表」vs「碳排放报表」），不误连。
        if (evEntity && cmdEntity && evEntity !== cmdEntity) continue;
        let score = stemOverlapScore(cmd.label, ev.label, actionCoreTerms);
        let reason = '关联链路';
        // 状态机传导：命令 → 状态流转(to) → 事件
        for (const lt of cmd.linkedTransitions) {
          const sm = stateTransitions.find((x) => x.key === lt.key);
          if (sm && sm.linkedEvents.some((x) => x.key === ev.key)) {
            if (score < 7) {
              score = 7;
              reason = `经状态流转 ${sm.from}→${sm.to}`;
            }
          }
        }
        if (score >= 5) scored.push({ cmd, score, reason });
      }
      if (scored.length) {
        const maxScore = Math.max(...scored.map((s) => s.score));
        for (const s of scored) {
          if (s.score >= Math.max(5, maxScore - 2)) {
            addLink(s.cmd.linkedEvents, { key: ev.key, label: ev.label, source: 'inferred', reason: s.reason });
            addLink(ev.linkedCommands, { key: s.cmd.key, label: s.cmd.label, source: 'inferred', reason: s.reason });
          }
        }
      }
    }

    // 6e. 命令 ↔ 内部实体 / 值对象
    const internalObjects = [...entities, ...valueObjects];
    for (const cmd of commands) {
      for (const obj of internalObjects) {
        const byName = cmd.label.includes(obj.label) || obj.label.includes(cmd.label);
        const byResp = obj.responsibility ? stemOverlapScore(cmd.label, obj.responsibility, actionCoreTerms) >= 5 : false;
        const byStem = stemOverlapScore(cmd.label, obj.label, coreTerms) >= 7;
        if (byName || byResp || byStem) {
          addLink(cmd.linkedObjects, { key: obj.key, label: obj.label, type: obj.type, source: byName ? 'explicit' : 'inferred' });
          addLink(obj.linkedCommands, { key: cmd.key, label: cmd.label, source: byName ? 'explicit' : 'inferred' });
        }
      }
    }

    // 6f. 领域服务 ↔ 领域事件 / 命令
    for (const dsv of domainServices) {
      for (const ev of events) {
        if (stemOverlapScore(dsv.label, ev.label, actionCoreTerms) >= 5) {
          addLink(dsv.linkedEvents, { key: ev.key, label: ev.label, source: 'inferred' });
          addLink(ev.linkedServices, { key: dsv.key, label: dsv.label, source: 'inferred' });
        }
      }
      for (const cmd of commands) {
        if (stemOverlapScore(dsv.label, cmd.label, actionCoreTerms) >= 7) {
          addLink(dsv.linkedCommands, { key: cmd.key, label: cmd.label, source: 'inferred' });
        }
      }
    }

    const aggColors = new Set();
    if (rootColor) aggColors.add(rootColor);
    for (const o of internalObjects) {
      if (o.color) aggColors.add(o.color);
    }

    aggregates.push({
      key,
      id: agg.id || '',
      name: aggName,
      rootName,
      responsibility: root.responsibility,
      identity: root.identity,
      lifecycle: root.lifecycle,
      raw: agg,
      root,
      commands,
      entities,
      valueObjects,
      invariants,
      stateTransitions,
      lifecycleSteps,
      domainServices,
      events,
      references,
      colors: [...aggColors],
      counts: {
        commands: commands.length,
        entities: entities.length,
        valueObjects: valueObjects.length,
        internalObjects: entities.length + valueObjects.length,
        invariants: invariants.length,
        stateTransitions: stateTransitions.length,
        domainServices: domainServices.length,
        events: events.length,
        references: references.length,
      },
    });
  });

  return {
    pbc,
    aggregates,
    colorCounts,
    crossAggregateRefs,
    totalCounts: {
      aggregates: aggregates.length,
      commands: aggregates.reduce((s, a) => s + a.counts.commands, 0),
      internalObjects: aggregates.reduce((s, a) => s + a.counts.internalObjects, 0),
      events: aggregates.reduce((s, a) => s + a.counts.events, 0),
      references: crossAggregateRefs.length,
    },
  };
}

// computeAggregateFlowPaths 计算单个聚合左右两侧 SVG 汇聚/发散曲线路径。
// 约定：
// - 左连接槽（输入动作 → 聚合核心）：起点在 x=0，终点在 x=gutterW-3（箭头始终向右指向中栏聚合核心）；
// - 右连接槽（聚合核心 → 领域事件）：起点在 x=0，终点在 x=gutterW-3（橙色虚线箭头向右指向右栏事件）；
// - 传入 DOM 实测坐标时精准贴合每张卡片中点；未传入（单测/首帧）时按确定性默认高度算出零重叠曲线。
export function computeAggregateFlowPaths(aggFlow, metrics = {}) {
  const gutterW = Math.max(40, Number(metrics.gutterW) || 56);
  const commands = listOf(aggFlow && aggFlow.commands);
  const events = listOf(aggFlow && aggFlow.events);

  const defaultLeftH = Math.max(120, commands.length * 52 + 24);
  const defaultRightH = Math.max(120, events.length * 64 + 24);
  const defaultCenterH = Math.max(180, defaultLeftH, defaultRightH);

  const stageHeight = Math.max(120, Number(metrics.stageHeight) || defaultCenterH);
  const centerTop = Number.isFinite(metrics.centerTop) ? metrics.centerTop : 16;
  const centerHeight = Math.max(80, Number(metrics.centerHeight) || (stageHeight - 32));
  const centerMid = centerTop + centerHeight / 2;

  const spreadTargets = (count) => {
    if (count <= 0) return [];
    if (count === 1) return [centerMid];
    const maxSpan = Math.min(centerHeight * 0.68, (count - 1) * 26);
    const start = centerMid - maxSpan / 2;
    const step = maxSpan / (count - 1);
    return Array.from({ length: count }, (_, i) => start + i * step);
  };

  const defaultCenters = (count, itemH) => {
    if (count <= 0) return [];
    const total = count * itemH;
    const top = Math.max(16, (stageHeight - total) / 2);
    return Array.from({ length: count }, (_, i) => top + i * itemH + itemH / 2);
  };

  const leftYs = Array.isArray(metrics.leftCenters) && metrics.leftCenters.length === commands.length
    ? metrics.leftCenters
    : defaultCenters(commands.length, 50);
  const rightYs = Array.isArray(metrics.rightCenters) && metrics.rightCenters.length === events.length
    ? metrics.rightCenters
    : defaultCenters(events.length, 64);

  const leftTargets = spreadTargets(commands.length);
  const rightSources = spreadTargets(events.length);

  const startX = 2;
  const endX = gutterW - 4;
  const cp1 = Math.round(gutterW * 0.44);
  const cp2 = Math.round(gutterW * 0.56);

  const leftEdges = commands.map((cmd, idx) => {
    const y1 = Math.round(leftYs[idx] * 10) / 10;
    const y2 = Math.round(leftTargets[idx] * 10) / 10;
    const d = Math.abs(y2 - y1) < 1.5
      ? `M ${startX} ${y1} L ${endX} ${y2}`
      : `M ${startX} ${y1} C ${cp1} ${y1}, ${cp2} ${y2}, ${endX} ${y2}`;
    return {
      id: `edge-cmd-${cmd.key}`,
      fromKey: cmd.key,
      toKey: aggFlow.root.key,
      fromX: startX,
      fromY: y1,
      toX: endX,
      toY: y2,
      d,
      kind: 'internal',
      className: 'solid command',
      dashed: false,
      label: cmd.label,
    };
  });

  const rightEdges = events.map((ev, idx) => {
    const y1 = Math.round(rightSources[idx] * 10) / 10;
    const y2 = Math.round(rightYs[idx] * 10) / 10;
    const d = Math.abs(y2 - y1) < 1.5
      ? `M ${startX} ${y1} L ${endX} ${y2}`
      : `M ${startX} ${y1} C ${cp1} ${y1}, ${cp2} ${y2}, ${endX} ${y2}`;
    return {
      id: `edge-ev-${ev.key}`,
      fromKey: aggFlow.root.key,
      toKey: ev.key,
      fromX: startX,
      fromY: y1,
      toX: endX,
      toY: y2,
      d,
      kind: 'event',
      className: 'event',
      dashed: true,
      label: ev.label,
    };
  });

  return {
    width: gutterW,
    height: Math.round(stageHeight),
    leftEdges,
    rightEdges,
  };
}

// filterAggregateFlow 返回关系筛选与四色筛选下的显隐/柔化标记。
export function filterAggregateFlow(aggFlow, { relationFilter = 'all', colorFilter = '' } = {}) {
  const showCommands = relationFilter === 'all' || relationFilter === 'internal';
  const showEvents = relationFilter === 'all' || relationFilter === 'event';
  const showReferences = relationFilter === 'all' || relationFilter === 'reference';

  const colorMatchedKeys = new Set();
  if (colorFilter) {
    if (aggFlow.root && aggFlow.root.color === colorFilter) colorMatchedKeys.add(aggFlow.root.key);
    for (const e of listOf(aggFlow.entities)) {
      if (e.color === colorFilter) colorMatchedKeys.add(e.key);
    }
    for (const v of listOf(aggFlow.valueObjects)) {
      if (v.color === colorFilter) colorMatchedKeys.add(v.key);
    }
  }

  return {
    showCommands,
    showEvents,
    showReferences,
    dimLeftColumn: !showCommands,
    dimRightColumn: !showEvents,
    emphasizeReferences: relationFilter === 'reference',
    colorActive: !!colorFilter,
    colorMatchedKeys,
    aggregateMatchesColor: !colorFilter || colorMatchedKeys.size > 0,
  };
}

// resolveCausalHighlight 计算当用户悬停或选中某个元素时，整条端到端因果链上的高亮集合与人话解读。
export function resolveCausalHighlight(aggFlow, activeKey) {
  if (!aggFlow || !activeKey) {
    return { activeKey: '', highlightedKeys: new Set(), highlightedEdgeIds: new Set(), narrative: '' };
  }
  const keys = new Set([activeKey]);
  const edges = new Set();
  const rootKey = aggFlow.root.key;

  const cmd = aggFlow.commands.find((c) => c.key === activeKey);
  if (cmd) {
    keys.add(rootKey);
    edges.add(`edge-cmd-${cmd.key}`);
    for (const inv of cmd.linkedInvariants) keys.add(inv.key);
    for (const sm of cmd.linkedTransitions) keys.add(sm.key);
    for (const obj of cmd.linkedObjects) keys.add(obj.key);
    for (const ev of cmd.linkedEvents) {
      keys.add(ev.key);
      edges.add(`edge-ev-${ev.key}`);
    }
    const actorPart = cmd.actors.length ? `（${cmd.actors.join('、')}${cmd.matchedApi ? ' · ' + cmd.matchedApi.method + ' ' + cmd.matchedApi.path : ''}）` : '';
    const midParts = [];
    if (cmd.linkedTransitions.length) midParts.push(cmd.linkedTransitions.map((t) => t.label).join('、'));
    if (cmd.linkedInvariants.length) midParts.push(`守 ${cmd.linkedInvariants.length} 条规则`);
    if (cmd.linkedObjects.length) midParts.push(`更新 ${cmd.linkedObjects.map((o) => o.label).join('、')}`);
    const midText = midParts.length ? `${aggFlow.rootName}[${midParts.join(' · ')}]` : `${aggFlow.rootName}校验并更新状态`;
    const evText = cmd.linkedEvents.length
      ? `发布「${cmd.linkedEvents.map((e) => e.label).join('、')}」`
      : '更新聚合内状态（无直接对应事件）';
    return {
      activeKey,
      highlightedKeys: keys,
      highlightedEdgeIds: edges,
      narrative: `因果链路：输入「${cmd.label}」${actorPart} → ${midText} → ${evText}`,
    };
  }

  const ev = aggFlow.events.find((e) => e.key === activeKey);
  if (ev) {
    keys.add(rootKey);
    edges.add(`edge-ev-${ev.key}`);
    for (const lc of ev.linkedCommands) {
      keys.add(lc.key);
      edges.add(`edge-cmd-${lc.key}`);
      const cObj = aggFlow.commands.find((x) => x.key === lc.key);
      if (cObj) {
        for (const inv of cObj.linkedInvariants) keys.add(inv.key);
      }
    }
    for (const ls of ev.linkedServices) keys.add(ls.key);
    for (const lt of ev.linkedTransitions) keys.add(lt.key);
    const srcParts = [];
    if (ev.linkedCommands.length) srcParts.push(`由「${ev.linkedCommands.map((c) => c.label).join('、')}」触发`);
    if (ev.linkedServices.length) srcParts.push(`经「${ev.linkedServices.map((s) => s.label).join('、')}」监测`);
    const srcText = srcParts.length ? srcParts.join('，') : `由聚合核心「${aggFlow.rootName}」处理后产生`;
    const subText = ev.consumers.length ? ` → 通知 ${ev.consumers.join('、')}` : '';
    return {
      activeKey,
      highlightedKeys: keys,
      highlightedEdgeIds: edges,
      narrative: `事件溯源：「${ev.label}」${srcText}${subText}`,
    };
  }

  const sm = aggFlow.stateTransitions.find((s) => s.key === activeKey);
  if (sm) {
    keys.add(rootKey);
    for (const lc of sm.linkedCommands) {
      keys.add(lc.key);
      edges.add(`edge-cmd-${lc.key}`);
    }
    for (const le of sm.linkedEvents) {
      keys.add(le.key);
      edges.add(`edge-ev-${le.key}`);
    }
    const trigger = sm.event ? `因「${sm.event}」` : '';
    return {
      activeKey,
      highlightedKeys: keys,
      highlightedEdgeIds: edges,
      narrative: `状态流转：「${aggFlow.rootName}」从 ${sm.from} ${trigger}流转至 ${sm.to}`,
    };
  }

  const inv = aggFlow.invariants.find((i) => i.key === activeKey);
  if (inv) {
    keys.add(rootKey);
    for (const lc of inv.linkedCommands) {
      keys.add(lc.key);
      edges.add(`edge-cmd-${lc.key}`);
    }
    const cmdsText = inv.linkedCommands.length
      ? `（约束动作：${inv.linkedCommands.map((c) => c.label).join('、')}）`
      : '';
    return {
      activeKey,
      highlightedKeys: keys,
      highlightedEdgeIds: edges,
      narrative: `核心规则：${inv.statement}${cmdsText}`,
    };
  }

  const obj = [...aggFlow.entities, ...aggFlow.valueObjects].find((o) => o.key === activeKey);
  if (obj) {
    keys.add(rootKey);
    for (const lc of obj.linkedCommands) {
      keys.add(lc.key);
      edges.add(`edge-cmd-${lc.key}`);
    }
    const rel = obj.type === 'entity' ? '由聚合根包含管理' : '由聚合根持有的值对象';
    const cmdsText = obj.linkedCommands.length ? `，关联动作：${obj.linkedCommands.map((c) => c.label).join('、')}` : '';
    return {
      activeKey,
      highlightedKeys: keys,
      highlightedEdgeIds: edges,
      narrative: `内部对象：「${obj.label}」${rel}${cmdsText}`,
    };
  }

  const dsv = aggFlow.domainServices.find((s) => s.key === activeKey);
  if (dsv) {
    keys.add(rootKey);
    for (const le of dsv.linkedEvents) {
      keys.add(le.key);
      edges.add(`edge-ev-${le.key}`);
    }
    for (const lc of dsv.linkedCommands) {
      keys.add(lc.key);
      edges.add(`edge-cmd-${lc.key}`);
    }
    const evText = dsv.linkedEvents.length ? `，产出事件：${dsv.linkedEvents.map((e) => e.label).join('、')}` : '';
    return {
      activeKey,
      highlightedKeys: keys,
      highlightedEdgeIds: edges,
      narrative: `协同领域服务：「${dsv.label}」协助「${aggFlow.rootName}」处理跨对象/时限规则${evText}`,
    };
  }

  if (activeKey === rootKey) {
    for (const c of aggFlow.commands) {
      keys.add(c.key);
      edges.add(`edge-cmd-${c.key}`);
    }
    for (const e of aggFlow.events) {
      keys.add(e.key);
      edges.add(`edge-ev-${e.key}`);
    }
    for (const o of [...aggFlow.entities, ...aggFlow.valueObjects, ...aggFlow.invariants, ...aggFlow.stateTransitions, ...aggFlow.domainServices]) {
      keys.add(o.key);
    }
    return {
      activeKey,
      highlightedKeys: keys,
      highlightedEdgeIds: edges,
      narrative: `聚合核心：「${aggFlow.rootName}」接收 ${aggFlow.counts.commands} 个输入动作，守 ${aggFlow.counts.invariants} 条规则，发布 ${aggFlow.counts.events} 个领域事件`,
    };
  }

  return { activeKey, highlightedKeys: keys, highlightedEdgeIds: edges, narrative: '' };
}

// buildNodeDetailStory 为详情抽屉构造人话过程说明与上下游因果列表。
export function buildNodeDetailStory(aggFlow, kind, item) {
  if (!aggFlow) return null;
  const findByIdOrName = (list) => {
    if (!item) return null;
    return list.find((x) => (item.id && x.id === item.id) || (item.name && x.label === item.name) || (item.statement && x.statement === item.statement) || x.record === item) || null;
  };

  if (kind === 'command') {
    const cmd = findByIdOrName(aggFlow.commands);
    if (!cmd) return null;
    return {
      roleBadge: '① 输入动作（命令）',
      roleExplain: `外部角色或上游接口向「${aggFlow.name}」发起的业务操作指令，由聚合根「${aggFlow.rootName}」统一受理与校验。`,
      upstream: cmd.matchedApi
        ? [`接口：${cmd.matchedApi.method} ${cmd.matchedApi.path}（${cmd.matchedApi.name}）`, ...(cmd.actors.length ? [`调用角色：${cmd.actors.join('、')}`] : [])]
        : ['调用方：按业务流程触发（未在当前投影中绑定具体接口）'],
      processing: [
        ...(cmd.linkedTransitions.map((t) => `状态推进：${t.label}${t.event ? '（' + t.event + '）' : ''}`)),
        ...(cmd.linkedInvariants.map((i) => `规则校验：${i.label}（${i.source === 'explicit' ? i.reason : '关联链路'}）`)),
        ...(cmd.linkedObjects.map((o) => `涉及内部对象：${o.label}`)),
      ],
      downstream: cmd.linkedEvents.length
        ? cmd.linkedEvents.map((e) => `触发事件：${e.label}（${e.reason || '关联链路'}）`)
        : ['仅更新本聚合内部状态，未直接关联对外事件'],
      rules: cmd.rules.filter((r) => r.statement || r.id),
      concept: aggFlow.root.concept || null,
    };
  }

  if (kind === 'domainEvent' || kind === 'event') {
    const ev = findByIdOrName(aggFlow.events);
    if (!ev) return null;
    return {
      roleBadge: '③ 输出结果（领域事件）',
      roleExplain: `「${aggFlow.name}」完成业务校验与状态更新后对外广播的既成事实，用于解耦通知其他聚合或外部 PBC。`,
      upstream: [
        ...(ev.linkedCommands.map((c) => `触发命令：${c.label}（${c.reason || '关联链路'}）`)),
        ...(ev.linkedServices.map((s) => `协同领域服务：${s.label}（关联链路）`)),
        ...(ev.linkedTransitions.map((t) => `对应状态流转：${t.label}`)),
      ],
      processing: [
        `发布主体：聚合核心「${aggFlow.rootName}」`,
        `Topic：${ev.topic || '未登记'}`,
        ...(ev.payload ? [`Payload：${ev.payload}`] : []),
      ],
      downstream: ev.consumers.length
        ? ev.consumers.map((c) => `下游订阅方：${c}`)
        : ['当前项目视图中暂无已登记的外部 PBC 订阅方'],
      rules: [],
      concept: aggFlow.root.concept || null,
    };
  }

  if (kind === 'entity' || kind === 'value') {
    const list = kind === 'entity' ? aggFlow.entities : aggFlow.valueObjects;
    const obj = findByIdOrName(list);
    if (!obj) return null;
    return {
      roleBadge: kind === 'entity' ? '② 内部对象 · 实体（包含）' : '② 内部对象 · 值对象（持有）',
      roleExplain: kind === 'entity'
        ? `归属于「${aggFlow.name}」边界内的子实体，由聚合根「${aggFlow.rootName}」统一维护生命周期与一致性。`
        : `归属于「${aggFlow.name}」的值对象，用于封装一组不可变业务属性或凭证证据，随聚合根整体读写。`,
      upstream: obj.linkedCommands.length
        ? obj.linkedCommands.map((c) => `关联输入动作：${c.label}`)
        : [`经聚合根「${aggFlow.rootName}」统一访问与更新`],
      processing: [
        ...(obj.responsibility ? [`业务职责：${obj.responsibility}`] : []),
        ...(obj.fields.length ? [`包含 ${obj.fields.length} 个属性字段`] : []),
      ],
      downstream: [`随聚合根「${aggFlow.rootName}」事务边界整体持久化`],
      rules: [],
      concept: obj.concept || null,
    };
  }

  if (kind === 'invariant') {
    const inv = findByIdOrName(aggFlow.invariants);
    if (!inv) return null;
    return {
      roleBadge: '② 中间过程 · 核心规则（不变量）',
      roleExplain: `「${aggFlow.name}」每次受理命令时必须强制守住的业务底线，违反时直接拒绝变更。`,
      upstream: inv.linkedCommands.length
        ? inv.linkedCommands.map((c) => `受约束动作：${c.label}（${c.source === 'explicit' ? c.reason : '关联链路'}）`)
        : [`作用于聚合「${aggFlow.name}」全局一致性边界`],
      processing: [`约束内容：${inv.statement}`],
      downstream: ['校验通过后方可推进聚合状态并发布领域事件'],
      rules: inv.rules.filter((r) => r.statement || r.id),
      concept: aggFlow.root.concept || null,
    };
  }

  if (kind === 'stateTransition') {
    const sm = findByIdOrName(aggFlow.stateTransitions);
    if (!sm) return null;
    return {
      roleBadge: '② 中间过程 · 状态流转',
      roleExplain: `描述聚合核心「${aggFlow.rootName}」在合法业务动作触发后的状态跃迁路径。`,
      upstream: sm.linkedCommands.length
        ? sm.linkedCommands.map((c) => `触发命令：${c.label}`)
        : (sm.event ? [`触发动作：${sm.event}`] : ['未登记触发动作']),
      processing: [`状态跃迁：${sm.from} → ${sm.to}`],
      downstream: sm.linkedEvents.length
        ? sm.linkedEvents.map((e) => `关联领域事件：${e.label}`)
        : ['更新聚合核心状态'],
      rules: sm.rule ? [sm.rule] : [],
      concept: aggFlow.root.concept || null,
    };
  }

  if (kind === 'domainService') {
    const dsv = findByIdOrName(aggFlow.domainServices);
    if (!dsv) return null;
    return {
      roleBadge: '② 中间过程 · 协同领域服务',
      roleExplain: `当业务逻辑涉及跨对象协调、周期预警或超时升级而不宜硬塞进单一实体时，由领域服务协助聚合核心完成。`,
      upstream: dsv.linkedCommands.length
        ? dsv.linkedCommands.map((c) => `关联命令：${c.label}`)
        : [`围绕聚合核心「${aggFlow.rootName}」提供协同计算/监测能力`],
      processing: [`服务名称：${dsv.label}`],
      downstream: dsv.linkedEvents.length
        ? dsv.linkedEvents.map((e) => `产出领域事件：${e.label}`)
        : ['回写或校验聚合核心状态'],
      rules: [],
      concept: aggFlow.root.concept || null,
    };
  }

  // 默认：聚合整体（root / aggregate）
  return {
    roleBadge: '② 聚合核心（聚合根）',
    roleExplain: `「${aggFlow.name}」以「${aggFlow.rootName}」作为唯一对外入口：左侧接收 ${aggFlow.counts.commands} 个输入动作，中间按 ${aggFlow.counts.invariants} 条规则与状态流转维护内部数据，右侧对外发布 ${aggFlow.counts.events} 个领域事件。`,
    upstream: aggFlow.commands.length
      ? aggFlow.commands.map((c) => `${c.seq}. ${c.label}${c.actors.length ? '（' + c.actors.join('、') + '）' : ''}`)
      : ['未登记输入动作'],
    processing: [
      ...(aggFlow.responsibility ? [`核心职责：${aggFlow.responsibility}`] : []),
      ...(aggFlow.lifecycle ? [`生命周期：${aggFlow.lifecycle}`] : []),
      ...(aggFlow.counts.internalObjects ? [`内部包含 ${aggFlow.counts.entities} 个子实体、${aggFlow.counts.valueObjects} 个值对象`] : ['仅聚合根独立维护状态']),
      ...(aggFlow.counts.invariants ? [`守护 ${aggFlow.counts.invariants} 条核心业务规则`] : []),
    ],
    downstream: aggFlow.events.length
      ? aggFlow.events.map((e) => `${e.label}${e.consumers.length ? ' → 通知 ' + e.consumers.join('、') : ''}`)
      : ['无对外发布领域事件'],
    rules: [],
    concept: aggFlow.root.concept || null,
  };
}
