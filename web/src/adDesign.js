// AD 设计视图的展示层纯函数（Gitee #IL48ZS 阶段 P8）。
//
// 一条硬规则（与 adStructure.js 同一条约定）：判断全部在服务端，这里只把结论换成
// 页面能画的东西——图源、分组、表格行。前端不重判「哪些问题算阻断」「哪道闸拦谁」，
// 也不按 issue code 写文案（web/test/adStructureCodes.test.mjs 会扫字面量）。
//
// 判不了的地方一律返回显式的 unknown：不返回空图、空表冒充「没有」。

import { parseRelationKind } from './adConceptGraph.js';

const UNKNOWN = 'unknown';

// 四色语义的展示文案。颜色值由服务端给（ADConcept* 常量），没给时显示「未定色」。
const CONCEPT_COLORS = [
  { value: 'role', label: '角色' },
  { value: 'party_place_thing', label: '人 / 地 / 物' },
  { value: 'description', label: '描述' },
  { value: 'moment_interval', label: '时刻 / 流程' },
];

// 四色的填色 / 描边。四组都是「深色底 + 浅色字」，明暗两套主题下都读得清：
// mermaid 的 classDef 只认字面颜色（`fill:var(--x)` 会直接解析失败），拿不到页面 token，
// 所以只能写死一组在两种主题里都成立的深色。四组色相分开（紫 / 青 / 琥珀 / 蓝），
// 不论并排还是缩略都分得清（复核缺陷 3：原先四色全填 #12161d，等于单色）。
//
// 边界：这四组是「暗底」配色，浅色主题下图仍是深底浅字——不是跟随主题，是有意为之：
// 跟随主题就得为两套各写一组，而 mermaid 一次只渲染一种主题；先保证四色在任何主题下
// 都互不相同、都读得清，比「浅色主题下也变浅底」更要紧。
const CONCEPT_STYLE = {
  role: { fill: '#3d3260', stroke: '#9c86e0' },
  party_place_thing: { fill: '#17453f', stroke: '#45ab9d' },
  description: { fill: '#4a3517', stroke: '#c69148' },
  moment_interval: { fill: '#1d3550', stroke: '#5f93d3' },
};
const CONCEPT_TEXT_COLOR = '#e8eef7';

// mermaid 节点文本要转义：括号与引号会让 flowchart 语法断掉。
function nodeText(text) {
  const s = String(text == null ? '' : text).trim();
  if (!s) return '';
  return s.replace(/"/g, "'").replace(/[<>{}[\]]/g, '');
}

function nodeID(prefix, raw, index) {
  const s = String(raw == null ? '' : raw).trim();
  const safe = s.replace(/[^A-Za-z0-9_]/g, '_');
  return safe ? `${prefix}_${safe}` : `${prefix}_${index}`;
}

// 端节点 id 只由「第几个不同消费方」决定，不拿名字拼。
//
// 为什么（Gitee #IL48ZS P8 复核缺陷 5）：nodeID 把名字里所有非字母数字都换成下划线，
// 「承包商」「质检员」「监理方」于是全部变成 end____，三个角色塌成一个节点、两条边被吃掉，
// 其中一个角色在图源里出现 0 次。中文名不可能靠字符替换得到可区分且可复现的 id；
// 用下标最稳：同一份输入（同样的接口顺序）永远得到同样的 end_0 / end_1 …，不做名字哈希。
// 同名消费方复用同一个节点，所以按「首次出现」分配，而不是按接口条数。
function endNodeIDs(apis) {
  const byName = new Map();
  const list = [];
  for (const a of apis) {
    const name = listOf(a.consumers)[0] || '端';
    if (!byName.has(name)) {
      const id = `end_${byName.size}`;
      byName.set(name, id);
      list.push({ id, name });
    }
  }
  return { byName, list };
}

// mergeEventsByTopic 把一个视图里的事件按主题归并成「生产方 → 消费方集合」。
//
// 为什么不在 systemDiagram 里就地读条目（Gitee #IL48ZS P8 复核 2）：契约把同一主题拆成
// 发布条目（写 producerPbcId）与订阅条目（写 consumers）是合法形状——ad_structure.go:89-90
// 明说「订阅条目的生产者由同主题的发布条目或显式字段给出」，stages.md D 阶段也要求
// 「每个订阅主题必须有发布方」。只按条目读时这种形状一条边都画不出来，而校验不阻断。
//
// 口径（本函数只做展示变换，不补对象、不猜方向）：
//   - 主题取 topic 原文（只 trim），不改大小写、不合并近似写法：主题是对外契约的键，
//     把它归一成「看起来一样」反而会把两个真不同的契约并成一条边。
//   - 生产方：该主题各条目上的 producerPbcId。发布条目优先；发布条目没写时，订阅条目上
//     的显式 producerPbcId 同样采信（字段注释把它列为「显式字段」）。两处都没有 → 生产方
//     为空，调用方据此不画边（判不了），不挑一个 PBC 顶上。
//   - 消费方：该主题各条目 consumers 的并集，按首次出现去重；等于生产方的自环在调用方剔除。
//   - 生产方与消费方都不写、只剩主题的空条目：不进结果（没有流向可画）。
// 输出的顺序按主题首次出现排，同一份输入永远得到同一组边（图源要可复现）。
export function mergeEventsByTopic(published, subscribed) {
  const order = [];
  const byTopic = new Map();
  const slot = (topic) => {
    // 只 trim：服务端校验用 strings.TrimSpace(topic) 对主题，页面跟着 trim 才不会把
    // 「末尾多个空格」的两个条目画成两条主题；大小写与近似写法不动。
    const key = String(topic == null ? '' : topic).trim();
    if (!byTopic.has(key)) {
      byTopic.set(key, { topic: key, pubProducer: '', subProducer: '', consumers: [], seen: new Set() });
      order.push(key);
    }
    return byTopic.get(key);
  };
  const addConsumers = (grp, list) => {
    for (const c of listOf(list)) {
      const s = String(c == null ? '' : c).trim();
      if (!s || grp.seen.has(s)) continue;
      grp.seen.add(s);
      grp.consumers.push(s);
    }
  };
  for (const e of listOf(published)) {
    const grp = slot(e && e.topic);
    const producer = String((e && e.producerPbcId) || '').trim();
    if (producer && !grp.pubProducer) grp.pubProducer = producer;
    addConsumers(grp, e && e.consumers);
  }
  for (const e of listOf(subscribed)) {
    const grp = slot(e && e.topic);
    const producer = String((e && e.producerPbcId) || '').trim();
    if (producer && !grp.subProducer) grp.subProducer = producer;
    addConsumers(grp, e && e.consumers);
  }
  const out = [];
  for (const key of order) {
    const grp = byTopic.get(key);
    const producer = grp.pubProducer || grp.subProducer;
    if (!producer && !grp.consumers.length) continue;
    out.push({ topic: grp.topic, producer, consumers: grp.consumers });
  }
  return out;
}

// diagramNodeKey 把 mermaid 渲染后的节点 id 换回我们给的节点 id，再查它对应的业务 id。
//
// 为什么需要：mermaid 渲染后的 `g.node` id 形如 `<renderId>-flowchart-<nodeId>-<序号>`，
// 不能直接当业务 id 用。这里用「同一条图源里的节点清单」反查，保证可逆：只有图源里
// 真有的节点才会命中，点不到不存在的对象。返回空串表示这个节点不是可下钻对象。
export function diagramNodeKey(renderedID, nodes) {
  const m = /-flowchart-(.+)-(\d+)$/.exec(String(renderedID || ''));
  if (!m) return '';
  const hit = listOf(nodes).find((n) => n && n.id === m[1]);
  return hit ? hit.key || '' : '';
}

function listOf(v) {
  return Array.isArray(v) ? v : [];
}

// sourceNote 是「这份视图取的是哪一份契约」的一句话，页面显示在分区标题旁。
export function sourceNote(view) {
  if (!view) return { text: '判不了', detail: '还没读到这一版 AD 的设计视图', tone: 't-gray' };
  if (view.source === 'structure') {
    return { text: '已确认结构', detail: view.authorityText || '', tone: 't-ok', confirmed: true };
  }
  if (view.source === 'draft') {
    return { text: '未确认草稿', detail: '这是落账了但还没确认的草稿；确认后才可能作为构建输入', tone: 't-warn', confirmed: false };
  }
  if (view.source === 'preview') {
    return { text: '正文预填（未确认）', detail: '这一版没有结构化区块，按 Markdown 正文现抽；抽取只是预填', tone: 't-warn', confirmed: false };
  }
  if (view.source === 'design_draft') {
    return { text: '设计草案（只读）', detail: '分阶段设计快照的候选 PBC 预览；显式确认绑定到交付单元后才可编辑', tone: 't-info', confirmed: false, readOnly: true };
  }
  return { text: '判不了', detail: `来源 ${view.source || '（空）'} 不认识`, tone: 't-gray' };
}

// coverageRows 把覆盖报告摆成「写了 / 判不了」两类。
//
// missing 非空就是判不了：页面不能把「这块没写」说成「这块写了 0 条」。
export function coverageRows(view) {
  const cov = (view && view.coverage) || null;
  if (!cov || !Array.isArray(cov.blocks)) {
    return { known: false, unknown: UNKNOWN, present: [], missing: [], text: '判不了：没有覆盖报告' };
  }
  const present = cov.blocks.filter((b) => b.present);
  const missing = cov.blocks.filter((b) => !b.present);
  return {
    known: true,
    present,
    missing,
    text: `${present.length} 块有内容 · ${missing.length} 块没写（判不了）`,
  };
}

// systemDiagram 生成系统层结构图：端在边界外、PBC 服务居中、数据与中间件在 PBC 内，
// 再加两类跨 PBC 的协作——东西向接口（调用方 → 提供方）与事件（发布方 → 消费方）。
//
// 为什么端在边界外：端与外部系统不是本系统所有，把它们画进 PBC 里会让人以为
// 它们由本 PBC 部署。这一点与原型的信息分组一致，不是装饰。
//
// 四类边分开画，不混成一种：
//   - 南北向：端 → 提供方 PBC，实线，标签是方法与路径；
//   - 东西向：调用方 PBC → 提供方 PBC，虚线，标签是方法与路径（原型：东西向协作）；
//   - 事件：发布方 PBC → 消费方 PBC，虚线，标签是 topic（原型：事件流向）；
//   - 资源：PBC → 数据 / 中间件，点线。
// 事件与东西向都只画「两端都登记过」的：消费方 / 调用方没登记成 PBC 时画不出边，
// 那属于判不了（事件分区里能逐条看到），不在这里凭空补一个节点。
export function systemDiagram(view) {
  if (!view) return { ok: false, unknown: UNKNOWN, source: '', text: '判不了：还没读到设计视图' };
  const groups = listOf(view.pbcGroups);
  const nsApis = (view.apis && (listOf(view.apis.northSouth).concat(listOf(view.apis.unlabeled)))) || [];
  const ewApis = (view.apis && listOf(view.apis.eastWest)) || [];
  const events = listOf(view.events && view.events.published)
    .concat(listOf(view.events && view.events.subscribed));
  if (!groups.length && !nsApis.length && !ewApis.length && !events.length) {
    return { ok: false, unknown: UNKNOWN, source: '', text: '判不了：这一版没有登记 PBC、接口或事件' };
  }
  const lines = ['flowchart LR'];
  lines.push('  subgraph boundary["系统边界"]');
  let n = 0;
  const pbcNode = new Map();
  // clickNodes 是「渲染后的节点 → 业务对象」的反查表：只放可下钻的 PBC 节点。
  const clickNodes = [];
  for (const g of groups) {
    const pbc = g.pbc || {};
    const id = nodeID('pbc', pbc.id, n++);
    if (pbc.id) {
      pbcNode.set(pbc.id, id);
      clickNodes.push({ id, key: pbc.id, kind: 'pbc' });
    }
    lines.push(`    ${id}["${nodeText(pbc.name || pbc.id || '未命名 PBC')}"]`);
    // PBC 内的独立服务各是一个节点：不合成一个框（原型的信息分组要求）。
    const comps = listOf(g.components);
    let ci = 0;
    for (const comp of comps) {
      const cid = nodeID('svc', comp.id || comp.name, ci++);
      lines.push(`    ${id} --> ${cid}["${nodeText(comp.name || comp.id || '服务')}"]`);
    }
    const ds = listOf(g.datastores);
    const mw = listOf(g.middleware);
    if (ds.length || mw.length) {
      lines.push(`    subgraph res_${id}["${nodeText(pbc.name || pbc.id)} 的数据与中间件"]`);
      let ri = 0;
      for (const d of ds) {
        const did = nodeID('ds', d.id || d.name, ri++);
        lines.push(`      ${did}[("${nodeText(d.name || d.id || '数据存储')}")]`);
        lines.push(`      ${id} -.-> ${did}`);
      }
      for (const m of mw) {
        const mid = nodeID('mw', m.id || m.name, ri++);
        lines.push(`      ${mid}[["${nodeText(m.name || m.id || '中间件')}"]]`);
        lines.push(`      ${id} -.-> ${mid}`);
      }
      lines.push('    end');
    }
  }
  // 南北向接口：端 → 提供方 PBC。端在边界 subgraph 之外（先关掉边界再画端）。
  const { byName: endByConsumer, list: ends } = endNodeIDs(nsApis);
  const edgeLines = [];
  for (const a of nsApis) {
    const provider = pbcNode.get(a.providerPbcId);
    if (!provider) continue;
    const consumer = listOf(a.consumers)[0] || '端';
    const eid = endByConsumer.get(consumer);
    edgeLines.push(`  ${eid} -->|"${nodeText(a.method || '')} ${nodeText(a.path || '')}"| ${provider}`);
  }
  lines.push('  end');
  for (const e of ends) lines.push(`  ${e.id}(["${nodeText(e.name)}"])`);

  // 东西向：调用方 → 提供方。原型把东西向放在系统图里，因为「跨 PBC 的协作」是
  // 系统层的结构事实，不是接口目录里的一个 tab 才看得见的细节。
  // 只画两端都登记过的：调用方是消费方 PBC，提供方由 providerPbcId 给。
  let ewDrawn = 0;
  for (const a of ewApis) {
    const provider = pbcNode.get(a.providerPbcId);
    if (!provider) continue;
    for (const caller of listOf(a.consumers)) {
      const from = pbcNode.get(caller);
      if (!from || from === provider) continue;
      edgeLines.push(`  ${from} -.->|"${nodeText(a.method || '')} ${nodeText(a.path || '')}"| ${provider}`);
      ewDrawn++;
    }
  }

  // 事件：按**主题**归并后再画（Gitee #IL48ZS P8 复核 2），口径见 mergeEventsByTopic。
  // 这里只负责「主题 → 每个消费方一条边」与两端是否存在：生产方或消费方没登记成 PBC 时
  // 不补节点、不画边（判不了）。未标方向的条目（events.unlabeled）不参与——方向判不了
  // 就不能当流向证据。seenEvent 防的是同一 (生产方, 主题, 消费方) 被重复画出（归并已去重，
  // 这是第二道，别再退回到「按条目读」）。
  const eventFlows = mergeEventsByTopic(
    listOf(view.events && view.events.published),
    listOf(view.events && view.events.subscribed),
  );
  const seenEvent = new Set();
  let evDrawn = 0;
  for (const grp of eventFlows) {
    const producer = pbcNode.get(grp.producer);
    if (!producer) continue;
    for (const to of grp.consumers) {
      const dst = pbcNode.get(to);
      if (!dst || dst === producer) continue;
      const key = `${producer}|${grp.topic}|${dst}`;
      if (seenEvent.has(key)) continue;
      seenEvent.add(key);
      edgeLines.push(`  ${producer} -.->|"${nodeText(grp.topic || '事件')}"| ${dst}`);
      evDrawn++;
    }
  }

  const unowned = view.unowned || {};
  const unDS = listOf(unowned.datastores);
  const unMW = listOf(unowned.middleware);
  if (unDS.length || unMW.length) {
    lines.push('  subgraph unowned["无主资源（不属于任何 PBC）"]');
    let ui = 0;
    for (const d of unDS) lines.push(`    ${nodeID('uds', d.id || d.name, ui++)}[("${nodeText(d.name || d.id)}")]`);
    for (const m of unMW) lines.push(`    ${nodeID('umw', m.id || m.name, ui++)}[["${nodeText(m.name || m.id)}"]]`);
    lines.push('  end');
  }
  lines.push(...edgeLines);
  return {
    ok: true,
    source: lines.join('\n'),
    // 计数只写真的画出来的：没有东西向 / 事件时不多出一截「0 条」，图也不多个空框。
    text: `${groups.length} 个 PBC · ${ends.length} 个端` +
      (ewDrawn ? ` · ${ewDrawn} 条东西向` : '') +
      (evDrawn ? ` · ${evDrawn} 条事件` : ''),
    // 可下钻节点：mermaid 渲染后的节点 id 反查用（见 diagramNodeKey）。
    nodes: clickNodes,
  };
}

// conceptDiagram 生成概念关系图。颜色只按服务端给的 color 上色；空值显示「未定色」。
export function conceptDiagram(view) {
  if (!view) return { ok: false, unknown: UNKNOWN, source: '', text: '判不了：还没读到设计视图' };
  const concepts = listOf(view.concepts);
  if (!concepts.length) {
    return { ok: false, unknown: UNKNOWN, source: '', text: '判不了：这一版没有登记概念' };
  }
  const byID = new Map();
  concepts.forEach((c, i) => {
    if (c && c.id) byID.set(c.id, nodeID('con', c.id, i));
  });
  const lines = ['flowchart LR'];
  let colors = 0;
  concepts.forEach((c, i) => {
    const id = byID.get(c.id) || nodeID('con', c.id, i);
    const color = String(c.color || '').trim();
    const label = color ? c.name || c.id : `${c.name || c.id}（未定色）`;
    lines.push(`  ${id}["${nodeText(label)}"]`);
    const known = CONCEPT_COLORS.find((x) => x.value === color);
    if (known) {
      lines.push(`  class ${id} ${nodeID('color', color, i)}`);
      colors++;
    }
  });
  const rels = listOf(view.conceptRelations);
  let relsDrawn = 0;
  for (const r of rels) {
    const from = byID.get(r.fromConceptId);
    const to = byID.get(r.toConceptId);
    if (!from || !to) continue;
    lines.push(`  ${from} -->|"${nodeText(parseRelationKind(r).bilingualLabel)}"| ${to}`);
    relsDrawn++;
  }
  // 四色分 classDef：只对真的出现的颜色下定义，颜色值来自服务端的枚举。
  // 每色一套自己的填色 / 描边（CONCEPT_STYLE）：四色同时出现时四个 classDef 必须互不相同，
  // 否则「四色」在图上只是一块颜色，看不出分类。只对出现的颜色下定义，不凭空补空定义。
  const present = new Set(concepts.map((c) => String(c.color || '').trim()).filter(Boolean));
  for (const color of CONCEPT_COLORS) {
    if (!present.has(color.value)) continue;
    const st = CONCEPT_STYLE[color.value];
    lines.push(
      `  classDef ${nodeID('color', color.value, 0)} ` +
      `fill:${st.fill},stroke:${st.stroke},stroke-width:1.5px,color:${CONCEPT_TEXT_COLOR}`,
    );
  }
  const uncolored = concepts.length - colors;
  return {
    ok: true,
    source: lines.join('\n'),
    text: `${concepts.length} 个概念 · ${relsDrawn} 条关系${uncolored ? ` · ${uncolored} 个未定色` : ''}`,
  };
}

// erDiagram 生成某个 PBC 的物理表关系图：只出这个 PBC 的表。
export function erDiagram(view, pbcId) {
  if (!view) return { ok: false, unknown: UNKNOWN, source: '', text: '判不了：还没读到设计视图' };
  const groups = listOf(view.pbcGroups);
  const group = groups.find((g) => (g.pbc || {}).id === pbcId);
  if (!group) return { ok: false, unknown: UNKNOWN, source: '', text: `判不了：没有 PBC ${pbcId || '（未选）'}` };
  const tables = listOf(group.tables);
  if (!tables.length) {
    return { ok: false, unknown: UNKNOWN, source: '', text: '判不了：这个 PBC 没有登记物理表' };
  }
  const lines = ['erDiagram'];
  const names = new Map();
  tables.forEach((t, i) => {
    const name = nodeID('t', t.name || t.id, i);
    names.set(t.id, name);
    lines.push(`  ${name} {`);
    for (const col of listOf(t.columns)) {
      const kind = col.type ? String(col.type).replace(/[^A-Za-z0-9_]/g, '_') : 'string';
      const mark = col.primaryKey ? ' PK' : '';
      lines.push(`    ${kind} ${nodeID('c', col.name, 0)}${mark}`);
    }
    lines.push('  }');
  });
  // 表间关系：同一 PBC 内按聚合根引用画（这里只有表自身的聚合归属，不猜外键）。
  return { ok: true, source: lines.join('\n'), text: `${tables.length} 张表` };
}

// sequenceSource 生成时序图源（kind=system|pbc）。
export function sequenceSource(seq, kind, view) {
  if (!seq) return { ok: false, unknown: UNKNOWN, source: '', text: '判不了：没有选中时序' };
  const messages = listOf(seq.messages);
  if (!messages.length) return { ok: false, unknown: UNKNOWN, source: '', text: '判不了：这条时序没有消息' };
  const labels = participantNames(view);
  const lines = ['sequenceDiagram'];
  const seen = new Set();
  for (const m of messages) {
    for (const p of [m.from, m.to]) {
      if (!p || seen.has(p)) continue;
      seen.add(p);
      lines.push(`  participant ${nodeID('p', p, 0)} as ${labels.get(p) || p}`);
    }
  }
  for (const m of messages) {
    const arrow = m.kind === 'async' ? '-->>' : '->>';
    const ref = m.ref ? `（${m.ref}）` : '';
    const branch = m.branch ? ` [${m.branch}]` : '';
    lines.push(`  ${nodeID('p', m.from, 0)}${arrow}${nodeID('p', m.to, 0)}: ${nodeText(m.id || '')}${ref}${branch}`);
  }
  return { ok: true, source: lines.join('\n'), text: `${messages.length} 条消息（${kind === 'pbc' ? '域内' : '系统'}时序）` };
}

// participantNames 把 ID 换成名字（概念/组件/PBC 都查一遍），查不到就原样显示 ID。
function participantNames(view) {
  const out = new Map();
  if (!view) return out;
  const design = view.design || {};
  for (const c of listOf(design.components)) if (c.id) out.set(c.id, c.name || c.id);
  for (const p of listOf(design.pbcs)) if (p.id) out.set(p.id, p.name || p.id);
  for (const a of listOf(design.actors)) if (a.id) out.set(a.id, a.name || a.id);
  for (const d of listOf(design.datastores)) if (d.id) out.set(d.id, d.name || d.id);
  for (const m of listOf(design.middleware)) if (m.id) out.set(m.id, m.name || m.id);
  return out;
}

// apiGroups 取按方向分好的接口；缺数据时三组都是空并标 unknown。
export function apiGroups(view) {
  const apis = (view && view.apis) || null;
  if (!apis) {
    return { known: false, unknown: UNKNOWN, northSouth: [], eastWest: [], unlabeled: [] };
  }
  return {
    known: true,
    northSouth: listOf(apis.northSouth),
    eastWest: listOf(apis.eastWest),
    unlabeled: listOf(apis.unlabeled),
  };
}

// eventGroups 取按发布/订阅分好的事件；空方向单独一组。
export function eventGroups(view) {
  const ev = (view && view.events) || null;
  if (!ev) {
    return { known: false, unknown: UNKNOWN, published: [], subscribed: [], unlabeled: [] };
  }
  return {
    known: true,
    published: listOf(ev.published),
    subscribed: listOf(ev.subscribed),
    unlabeled: listOf(ev.unlabeled),
  };
}

// riskTable 把四类高风险结论摆成展示行（适用 / 覆盖 / 豁免 / 缺口数）。
//
// 结论文案只按服务端给的布尔组合拼，不按 code 写文案。
export function riskTable(statuses) {
  const all = listOf(statuses);
  if (!all.length) {
    return { known: false, unknown: UNKNOWN, rows: [], text: '判不了：没有四类高风险结论' };
  }
  const rows = all.map((s) => {
    let verdict = '不适用';
    let tone = 't-gray';
    if (s.waived) {
      verdict = '豁免';
      tone = 't-info';
    } else if (s.covered) {
      verdict = '已覆盖';
      tone = 't-ok';
    } else if (s.applicable) {
      verdict = '缺口';
      tone = 't-warn';
    }
    return {
      kind: s.kind,
      label: s.label || s.kind,
      verdict,
      tone,
      applicable: !!s.applicable,
      covered: !!s.covered,
      waived: !!s.waived,
      reason: s.reason || '',
      evidence: listOf(s.evidence),
      missing: listOf(s.missing),
      gapCount: listOf(s.missing).length,
    };
  });
  const gaps = rows.filter((r) => r.verdict === '缺口').length;
  return { known: true, rows, text: `${rows.length} 类 · ${gaps} 类缺口` };
}

// traceRows 把追溯表摆成页面行；没有需求时说「判不了」而不是给空表。
export function traceTable(view) {
  const at = (view && view.at) || null;
  if (!at) return { known: false, unknown: UNKNOWN, rows: [], text: '判不了：还没读到 AT 结论' };
  if (at.traceAvailable === false) {
    return { known: false, unknown: UNKNOWN, rows: [], text: '判不了：这份设计没有登记需求，追溯表无从生成' };
  }
  const rows = listOf(at.traceRows).map((r) => ({
    requirement: r.requirement || '缺口',
    useCases: r.useCases || '缺口',
    scenarios: r.scenarios || '缺口',
    resources: r.resources || '缺口',
    gaps: listOf(r.gaps),
  }));
  return { known: true, rows, text: `${rows.length} 条需求` };
}

// gateSummary 把校验结论分成「三道闸阻断数 + 阻断 / 提示两组」。
//
// 分组只按服务端给的 severity 与 blocks：一条诊断拦不拦这道闸由 blocks 说，
// 严重度由 severity 说，前端不按 code 判。
export function gateSummary(validation) {
  if (!validation || !validation.gates) {
    return {
      known: false,
      unknown: UNKNOWN,
      gates: [],
      blocking: [],
      warnings: [],
      text: '判不了：服务端没有给出闸结论',
    };
  }
  const gates = ['confirm', 'authorize', 'codegen'].map((g) => ({
    key: g,
    label: g === 'confirm' ? '确认闸' : g === 'authorize' ? '授权闸' : '生成闸',
    count: Number(validation.gates[g] || 0),
  }));
  const blocking = listOf(validation.authorizeBlocking);
  const blockingKeys = new Set(blocking.map((i) => `${i.code}|${i.path}|${i.text}`));
  const warnings = listOf(validation.issues).filter((i) => !blockingKeys.has(`${i.code}|${i.path}|${i.text}`));
  const total = gates.reduce((n, g) => n + g.count, 0);
  return {
    known: true,
    gates,
    blocking,
    warnings,
    draftBlocking: Number(validation.gates.draft || 0),
    text: `${blocking.length} 条阻断 · ${warnings.length} 条提示 · 三道闸共 ${total} 处阻断`,
  };
}

// severityText 是严重度的展示名（值域来自服务端，不在这里判规则）。
export function severityText(severity) {
  if (severity === 'block') return '阻断';
  if (severity === 'confirm') return '待确认';
  if (severity === 'warn') return '提示';
  return String(severity || '—');
}

// blockTargets 把一条诊断的 blocks 翻成「拦哪几道闸」的短名。
export function blockTargets(blocks) {
  const names = { draft: '草稿', confirm: '确认', authorize: '授权', codegen: '生成' };
  return listOf(blocks).map((b) => names[b] || b);
}

// authorizationSummary 把授权结论与历史摆成页面要的三行。
export function authorizationSummary(view) {
  const auth = (view && view.authorization) || null;
  const grants = listOf(view && view.grants);
  if (!auth) {
    return { known: false, unknown: UNKNOWN, state: '判不了', tone: 't-gray', detail: '', grants };
  }
  if (auth.authorized) {
    return {
      known: true,
      state: auth.source === 'legacy' ? '已授权（迁移口径）' : '已授权',
      tone: auth.source === 'legacy' ? 't-warn' : 't-ok',
      detail: auth.source === 'legacy'
        ? '这个单元还没有任何授权事实：按「已确认即视为已授权」的迁移口径放行，可显式转严格口径'
        : `授权指向 AD ${auth.adVersion || '—'}（${auth.digest || '无摘要'}）`,
      legacy: !!auth.legacy,
      grants,
    };
  }
  return {
    known: true,
    state: '未授权',
    tone: 't-warn',
    detail: auth.reason || '没有有效授权',
    legacy: !!auth.legacy,
    grants,
  };
}

// grantRows 把授权历史摆成行：被撤销 / 被取代都要看得见。
export function grantRows(grants) {
  return listOf(grants).map((g) => ({
    grantId: g.grantId || '—',
    adVersion: g.adVersion || '—',
    by: g.by || '—',
    at: g.at || '—',
    revoked: !!g.revoked,
    revokeReason: (g.revocation && g.revocation.reason) || '',
    superseded: !!g.superseded,
    supersededBy: g.supersededBy || '',
    state: g.revoked ? '已撤销' : g.superseded ? '已被取代' : '当前有效',
  }));
}

// diffRows 把差异预览摆成行（只读展示 before/after 字段变化）。
//
// 结构照服务端给的 ADDesignDiff：按块分组，条目带 kind / path / changes / children。
// 子对象（聚合下的命令、表下的列）挂在父条目里，不另起一行冒充「父对象改了」。
export function diffRows(diff) {
  if (!diff || !diff.byBlock) {
    return { known: false, unknown: UNKNOWN, rows: [], text: '判不了：没有差异结果' };
  }
  const rows = [];
  const walk = (entry, block, depth) => {
    const changes = listOf(entry.changes).map((f) => ({
      field: f.field || '',
      before: f.before == null ? '' : f.before,
      after: f.after == null ? '' : f.after,
    }));
    rows.push({
      block,
      kind: entry.kind || 'unchanged',
      path: entry.path || '',
      id: entry.id || '',
      depth,
      changes,
    });
    for (const child of listOf(entry.children)) walk(child, block, depth + 1);
  };
  for (const block of Object.keys(diff.byBlock).sort()) {
    for (const entry of listOf(diff.byBlock[block])) walk(entry, block, 0);
  }
  const counts = { added: diff.added || 0, removed: diff.removed || 0, modified: diff.modified || 0 };
  return {
    known: true,
    rows,
    counts,
    text: `新增 ${counts.added} · 删除 ${counts.removed} · 修改 ${counts.modified}`,
  };
}

// stageProgress 把一次设计运行的阶段记录摆成进度条数据。
export function stageProgress(run) {
  const stages = ['A', 'B', 'C', 'D', 'E', 'F'];
  const records = listOf(run && run.stages);
  const byStage = new Map();
  for (const r of records) {
    if (!r || !r.stage) continue;
    // 同一阶段可能有多条（续跑重试）：以最后一条为准。
    byStage.set(r.stage, r);
  }
  return stages.map((s) => {
    const rec = byStage.get(s) || null;
    let state = 'pending';
    if (rec) {
      if (rec.state === 'finished') state = 'done';
      else if (rec.state === 'failed') state = 'failed';
      else if (rec.state === 'corrected') state = 'corrected';
      else state = 'other';
    }
    return {
      stage: s,
      state,
      at: (rec && rec.at) || '',
      corrections: (rec && rec.corrections) || 0,
      model: (rec && rec.model) || '',
      issues: listOf(rec && rec.issues),
    };
  });
}

// runSummary 是一次运行的头顶结论：状态、停在哪个阶段、能不能重试 / 取消。
export function runSummary(run) {
  if (!run) return { known: false, unknown: UNKNOWN, state: '判不了', tone: 't-gray', detail: '' };
  const r = run.run || run;
  const state = r.state || run.state || '';
  const stage = r.stage || run.stage || '';
  const tone = state === 'done' ? 't-ok' : state === 'blocked' ? 't-err' : state === 'running' ? 't-info' : 't-gray';
  const text = {
    running: '运行中',
    blocked: '停在阻断阶段',
    done: '已完成',
    failed: '失败',
    canceled: '已取消',
  }[state] || state || '判不了';
  return {
    known: true,
    state,
    stage,
    tone,
    text,
    // blocked 时服务端把失败原因写在 detail 里：原样显示，不改写。
    detail: run.detail || '',
    canResume: state === 'blocked' && !!stage,
    canCancel: state === 'running',
  };
}

// conceptColorText 是概念颜色的展示名；空值说「未定色」，不默认成任何一色。
export function conceptColorText(color) {
  const hit = CONCEPT_COLORS.find((c) => c.value === color);
  return hit ? hit.label : '未定色';
}

// drawerPatch 是抽屉的「只回传改过的字段」规则（Gitee #IL48ZS P8；PR !235 复核）。
//
// 页面打开抽屉时记下原值，保存时逐字段比对：变了的字段进 patch，没变的、以及盖章字段
// （stamp）一律不进去。服务端按字段级合并，没回传的字段保持原值；这样「只改一个字段」
// 不可能顺带把别的字段还原成打开时的样子。
//
// 为什么不在页面里直接 {...body}：那会把服务端下发的 decisionStatus 一起回传。
// 服务端现在会忽略它，但页面不该依赖这条保护——两边都收紧才叫不会出错。
export function drawerPatch(body, orig, stamp) {
  const skip = new Set(listOf(stamp));
  const out = {};
  for (const [k, v] of Object.entries(body || {})) {
    if (skip.has(k)) continue;
    const before = orig ? orig[k] : undefined;
    if (JSON.stringify(v) !== JSON.stringify(before)) out[k] = v;
  }
  return out;
}

// ---------- 决策记录（Gitee #IL48ZS T10） ----------
//
// 判定全部来自服务端 view.decisions：四类覆盖、结构诊断、变化牵动的 AT 场景。
// 这里只做展示变换：状态翻中文、四类摆成行、受影响对象排序稳定。
// 「判不了」必须是显式的——空数组不能被页面读成「没有要复核的场景」。

export const DECISION_KIND_LABELS = {
  pbc_boundary: 'PBC 边界',
  aggregate_consistency: '聚合一致性',
  sync_async: '同步 / 异步',
  data_ownership: '数据所有权',
};

export const DECISION_STATUS_LABELS = {
  proposed: '提议中',
  accepted: '已采纳',
  rejected: '已否决',
  superseded: '已被取代',
  confirmed: '已确认',
  open: '待定',
};

export function decisionStatusText(status) {
  if (!status) return '未定';
  return DECISION_STATUS_LABELS[status] || String(status);
}

// decisionRows 把一条决策摆成页面行：状态、四类、受影响对象、取代关系。
export function decisionRows(items) {
  return listOf(items).map((d) => ({
    id: d.id || '（无 ID）',
    title: d.title || '（未写标题）',
    kind: d.kind || '',
    kindLabel: d.kind ? DECISION_KIND_LABELS[d.kind] || d.kind : '未分类',
    status: d.status || '',
    statusLabel: decisionStatusText(d.status),
    choice: d.choice || '',
    rationale: d.rationale || '',
    affects: listOf(d.affects),
    supersededBy: d.supersededBy || '',
    options: listOf(d.options).map((o) => ({
      name: o.name || o.id || '（未命名方案）',
      pros: listOf(o.pros),
      cons: listOf(o.cons),
    })),
  }));
}

// decisionCoverage 把四类覆盖摆成行；available=false 时整块「判不了」并写原因。
export function decisionCoverage(decisions) {
  if (!decisions || !decisions.coverage) {
    return { known: false, unknown: UNKNOWN, rows: [], text: '判不了：服务端没有给出决策覆盖结论' };
  }
  const cov = decisions.coverage;
  const rows = listOf(cov.kinds).map((k) => ({
    kind: k.kind,
    label: k.label || DECISION_KIND_LABELS[k.kind] || k.kind,
    recorded: Number(k.recorded || 0),
    missing: listOf(k.missing),
    unjudged: k.unjudged || '',
    verdict: !k.unjudged && Number(k.recorded || 0) > 0 && listOf(k.missing).length === 0
      ? '已记录'
      : k.unjudged
        ? '判不了'
        : '有缺口',
  }));
  if (cov.available === false) {
    return { known: false, unknown: UNKNOWN, rows, text: '判不了：这份设计没有可判的四类对象' };
  }
  const gaps = rows.filter((r) => r.verdict === '有缺口').length;
  return {
    known: true,
    rows,
    text: `${rows.length} 类 · ${gaps} 类缺口 · 共 ${Number(cov.decisions || 0)} 条决策`,
  };
}

// decisionImpact 把「设计变化牵动哪些 AT 场景」摆成一句话 + 清单。
export function decisionImpact(decisions) {
  const impact = (decisions && decisions.impact) || null;
  if (!impact) {
    return { known: false, unknown: UNKNOWN, changed: [], affected: [], scenarios: [], text: '判不了：服务端没有给出决策变化结论' };
  }
  const changed = listOf(impact.changedDecisions);
  const scenarios = listOf(impact.scenarios);
  const affected = listOf(impact.affectedObjects);
  if (impact.available === false) {
    return {
      known: false, unknown: UNKNOWN, changed, affected, scenarios,
      text: impact.reason || '判不了：没有可比对的旧快照',
    };
  }
  const text = changed.length
    ? `${changed.length} 条决策有变化 · ${affected.length} 个对象受影响 · ${scenarios.length} 条 AT 场景需复核`
    : impact.reason || '决策记录没有变化';
  return { known: true, changed, affected, scenarios, text };
}

// ---------- 评测（Gitee #IL48ZS T11） ----------
//
// 一条硬规则：页面**不自己算总分**。分数、通过与否、失效原因全部读服务端给的
// evaluation 视图（GET /api/artifacts/ad-evaluation）：总分在 view.total，
// 每维得分在 view.dimensions[i].score，能不能构建在 view.gate.passed。
// 这里只做展示变换：把结论翻成页面能画的行与一句话，不重算比例、不重判阻断。

const EVAL_VERDICT_LABELS = {
  pass: '通过',
  fail: '不通过',
  unknown: '未核实',
  na: '不适用',
};

// evaluationSummary 把评测视图摆成横幅要的三段：总分 / 结论 / 失效原因。
//
// 四项都是服务端结论，这里一个数都不乘、不加：总分直接取 view.total，
// 能不能构建直接取 view.gate.passed。判不了（available=false）时给 unknown，
// 不显示 0 分——0 分是「评过了不及格」，与「评不了」是两件事。
export function evaluationSummary(view) {
  const ev = view || null;
  if (!ev) {
    return { known: false, unknown: UNKNOWN, total: null, passed: null, state: '判不了', tone: 't-gray', stale: [], detail: '' };
  }
  if (ev.available === false) {
    return {
      known: false, unknown: UNKNOWN, total: null, passed: null,
      state: '判不了', tone: 't-gray', stale: [], detail: ev.reason || '这一版没有可评测的对象',
    };
  }
  const gate = ev.gate || {};
  const stale = listOf(gate.stale).map((s) => ({
    code: s.code || '',
    detail: s.detail || '',
    recorded: s.recorded || '',
    current: s.current || '',
  }));
  const total = typeof ev.total === 'number' ? ev.total : (ev.record && typeof ev.record.total === 'number' ? ev.record.total : null);
  const passed = typeof gate.passed === 'boolean' ? gate.passed : (ev.record ? !!ev.record.passed : null);
  const blocking = listOf(ev.record && ev.record.blocking).length;
  const unverified = listOf(ev.record && ev.record.unverified);
  let state = '不可构建';
  let tone = 't-err';
  if (!gate.applicable) {
    state = '不适用';
    tone = 't-gray';
  } else if (passed) {
    state = '可构建';
    tone = 't-ok';
  }
  const pieces = [];
  if (total != null) pieces.push(`${total.toFixed(2)} 分`);
  if (gate.applicable) {
    pieces.push(`${blocking} 处阻断`);
    pieces.push(`${unverified.length} 项未核实`);
  }
  // 服务端 summary 不一定提失效（它先判分数）；失效原因补在后面，横幅照样显示，
  // 免得「89 分」的横幅盖住「这条记录已经过期」更要紧的那句。
  let detail = ev.summary || pieces.join(' · ');
  if (stale.length && !stale.some((s) => detail.includes(s.code))) {
    const line = '失效：' + stale.map((s) => s.code).join('、');
    detail = detail ? `${detail}；${line}` : line;
  }
  return {
    known: true,
    unknown: UNKNOWN,
    total,
    passed,
    state,
    tone,
    blocking,
    unverified,
    stale,
    detail,
  };
}

// evaluationDimensionRows 摆八维记分条：权重、得分、通过项/有效项、是否 excluded。
//
// 每维的 passed / effective / score 都是服务端算好的；这里只把 0 有效项
// （整维判不了）标成 excluded，不替它补分。
export function evaluationDimensions(view) {
  const ev = view || null;
  if (!ev || !Array.isArray(ev.dimensions)) {
    return { known: false, unknown: UNKNOWN, rows: [], text: '判不了：服务端没有给出八维得分' };
  }
  const rows = ev.dimensions.map((d) => {
    const effective = Number(d.effective || 0);
    const weight = Number(d.weight || 0);
    const score = Number(d.score || 0);
    const excluded = !!d.excluded || effective === 0;
    return {
      key: d.key || '',
      label: d.label || d.key || '',
      weight,
      score,
      passed: Number(d.passed || 0),
      effective,
      total: Number(d.total || 0),
      excluded,
      // 进度条只按服务端给的 score/weight 画；weight 为 0 时按 0 画，不除零。
      ratio: weight > 0 ? Math.max(0, Math.min(1, score / weight)) : 0,
      text: excluded
        ? `${d.label || d.key}：判不了（整维不适用，记 0 分）`
        : `${d.label || d.key}：${score.toFixed(2)} / ${weight}（通过 ${d.passed || 0} / 有效 ${effective}）`,
    };
  });
  return { known: true, rows, text: `${rows.length} 个维度` };
}

// evaluationRows 摆逐项表：核对项 ID、判据、判定、证据、扣分、问题对象、修正结果。
//
// 「扣分」= 这一项的权重减得分（fail 与 unknown 都扣满，na 不扣——它不在有效项里）。
// 这只是展示运算，不参与判定：判定看的是服务端给的 verdict 与 blocking。
export function evaluationRows(record) {
  const items = listOf(record && record.items);
  if (!items.length) {
    return { known: false, unknown: UNKNOWN, rows: [], text: '判不了：还没有评测记录' };
  }
  const rows = items.map((it) => {
    const verdict = it.verdict || UNKNOWN;
    const weight = Number(it.weight || 0);
    const score = Number(it.score || 0);
    return {
      checkId: it.checkId || '',
      dimension: it.dimension || '',
      statement: it.statement || '',
      mode: it.mode || '',
      verdict,
      verdictLabel: EVAL_VERDICT_LABELS[verdict] || verdict,
      tone: verdict === 'pass' ? 't-ok' : verdict === 'fail' ? 't-err' : verdict === 'na' ? 't-gray' : 't-warn',
      evidence: listOf(it.evidence),
      objects: listOf(it.objects),
      reason: it.reason || '',
      blocking: !!it.blocking,
      correction: it.correction || '',
      weight,
      score,
      deduction: verdict === 'na' ? 0 : weight - score,
    };
  });
  const unknownCount = rows.filter((r) => r.verdict === 'unknown').length;
  return { known: true, rows, unknownCount, text: `${rows.length} 个核对项 · ${unknownCount} 项未核实` };
}

// evaluationReviewForm 生成评审表单的初值：只给 review 项，未知项高亮。
//
// 初值来自服务端给的 judgments（上一次提交的判断原样带回），不回填任何倍数或分数。
export function evaluationReviewForm(view) {
  const ev = view || null;
  const unjudged = new Set(listOf(ev && ev.unjudged));
  // 判据文案从服务端的核对清单里取，页面不自带一份——两边漂移时页面会先露馅。
  const spec = new Map(listOf(ev && ev.checks).map((c) => [c.id || '', c]));
  const rows = listOf(ev && ev.judgments).map((j) => {
    const verdict = j.verdict || UNKNOWN;
    const c = spec.get(j.checkId || '') || {};
    return {
      checkId: j.checkId || '',
      dimension: c.dimension || '',
      statement: c.statement || '',
      mode: c.mode || '',
      verdict,
      reason: j.reason || '',
      evidence: listOf(j.evidence).join('；'),
      objects: listOf(j.objects).join('、'),
      blocking: !!j.blocking,
      correction: j.correction || '',
      unjudged: unjudged.has(j.checkId) || verdict === UNKNOWN,
    };
  });
  return {
    rows,
    unjudged: [...unjudged],
    text: rows.length ? `${rows.length} 项需评审 · ${[...unjudged].length} 项未给结论` : '判不了：没有 review 项',
  };
}

// reviewSubmittable 判「提交评审」按钮能不能点：只看服务端给的能力与表单完整性。
//
// 为什么在页面也要拦一次：未签名会话 / 不是人类席位时服务端会 403/400，
// 但那要等一次往返；按钮直接灰掉并给出原因，比让人点了才知道更清楚。
// 判定仍以服务端为准——这里返回的 usable 不改变任何分数。
export function reviewSubmittable(view, form) {
  const ev = view || null;
  if (!ev || ev.available === false) {
    return { usable: false, reason: '这一版没有可评测的对象' };
  }
  if (!ev.canReview) {
    return { usable: false, reason: ev.reviewBlocked || '当前会话不能落评测记录' };
  }
  const rows = listOf(form && form.rows);
  if (!rows.length) {
    return { usable: false, reason: '没有可提交的评审项' };
  }
  const unjudged = rows.filter((r) => !r.verdict || r.verdict === UNKNOWN);
  if (unjudged.length) {
    return { usable: false, reason: `${unjudged.length} 项还没有结论（未核实会计 0 分）`, pending: unjudged.map((r) => r.checkId) };
  }
  return { usable: true, reason: '' };
}

// ---------- 构建后反查（Gitee #IL48ZS T12） ----------
//
// 判定全部来自服务端 view（domain.BuildADTraceback 的矩阵）：行的状态、路由、
// 维度结论与计数都不在这里重算。这里只做展示变换：分组、染色、把「判不了」
// 摆成一句说清缺哪类证据的话。
//
// 一条硬规则：unknown 不是 ok。页面给 unknown 单独的灰色与文案，不并进「通过」。

export const TRACEBACK_STATUS_LABELS = {
  ok: '对得上',
  missing: '缺失',
  extra: '多余',
  deviated: '偏离',
  unverified: '未验证',
  unknown: '判不了',
};

// 状态 → 标签色调。ok 绿、missing / deviated 红、extra 琥珀、unverified 橙、unknown 灰。
const TRACEBACK_TONES = {
  ok: 't-ok',
  missing: 't-err',
  extra: 't-warn',
  deviated: 't-err',
  unverified: 't-warn',
  unknown: 't-gray',
};

export function tracebackStatusText(status) {
  if (!status) return '判不了';
  return TRACEBACK_STATUS_LABELS[status] || String(status);
}

export function tracebackTone(status) {
  return TRACEBACK_TONES[status] || 't-gray';
}

// tracebackSummary 把反查视图摆成横幅：结论 / 计数 / 一句话。
//
// 计数直接取服务端 counts，不在这里累加行——两边各算一次就会出现「横幅说 3 条缺失、
// 表里只有 2 行」这种对不上的画面。
export function tracebackSummary(view) {
  const v = view || null;
  if (!v) {
    return { known: false, state: '判不了', tone: 't-gray', counts: null, detail: '还没有反查结果' };
  }
  const counts = v.counts || null;
  const gate = v.gate || {};
  const passed = typeof gate.passed === 'boolean' ? gate.passed : !!v.passed;
  let state = '不通过';
  let tone = 't-err';
  if (gate.applicable === false) {
    state = '不适用';
    tone = 't-gray';
  } else if (passed) {
    state = '通过';
    tone = 't-ok';
  } else if (counts && (counts.missing + counts.extra + counts.deviated + counts.unverified) === 0 && counts.unknown > 0) {
    // 没有明确问题、但有判不了的格：那不是「不通过」，是「判不了」。
    state = '判不了';
    tone = 't-gray';
  }
  const parts = [];
  if (counts) {
    parts.push(`对得上 ${counts.ok || 0}`);
    if (counts.missing) parts.push(`缺失 ${counts.missing}`);
    if (counts.extra) parts.push(`多余 ${counts.extra}`);
    if (counts.deviated) parts.push(`偏离 ${counts.deviated}`);
    if (counts.unverified) parts.push(`未验证 ${counts.unverified}`);
    if (counts.unknown) parts.push(`判不了 ${counts.unknown}`);
  }
  return {
    known: true,
    state,
    tone,
    counts,
    passed,
    code: gate.code || '',
    detail: v.summary || parts.join(' · '),
    gateDetail: gate.detail || '',
  };
}

// tracebackDimensions 摆维度表：每维的状态、判不了的原因、问题对象与代码落点。
export function tracebackDimensions(view) {
  const dims = listOf(view && view.dimensions);
  if (!dims.length) {
    return { known: false, rows: [], text: '判不了：服务端没有给出维度结论' };
  }
  const rows = dims.map((d) => ({
    key: d.key || '',
    label: d.label || d.key || '',
    status: d.status || 'unknown',
    statusLabel: tracebackStatusText(d.status || 'unknown'),
    tone: tracebackTone(d.status || 'unknown'),
    reason: d.reason || '',
    note: d.note || '',
    compared: Number(d.compared || 0),
    missing: listOf(d.missing),
    extra: listOf(d.extra),
    deviated: listOf(d.deviated),
    unverified: listOf(d.unverified),
    locations: listOf(d.locations).map((l) => ({
      file: (l && l.file) || '',
      symbol: (l && l.symbol) || '',
      kind: (l && l.kind) || '',
    })),
  }));
  const unknown = rows.filter((r) => r.status === 'unknown').length;
  return { known: true, rows, unknown, text: `${rows.length} 个维度 · ${unknown} 维判不了` };
}

// tracebackRows 按需求分组摆证据矩阵。
//
// 分组口径与页面其它分区一致：有需求号的行按需求号排在一起；没挂需求的行
// （多余的接口 / 表 / 主题）单独一组放到最后，标题说「未挂需求」——
// 它们是「契约里没人认领」，不能混进需求行里冒充覆盖。
export function tracebackRows(view) {
  const rows = listOf(view && view.rows);
  if (!rows.length) {
    return { known: false, groups: [], text: '判不了：矩阵里没有可核对的条目' };
  }
  const byReq = new Map();
  const order = [];
  const orphan = [];
  for (const r of rows) {
    const row = {
      requirementId: r.requirementId || '',
      businessRuleIds: listOf(r.businessRuleIds),
      aggregateId: r.aggregateId || '',
      apiKeys: listOf(r.apiKeys),
      eventTopics: listOf(r.eventTopics),
      tableIds: listOf(r.tableIds),
      codeLocations: listOf(r.codeLocations).map((l) => ({
        file: (l && l.file) || '',
        symbol: (l && l.symbol) || '',
        kind: (l && l.kind) || '',
      })),
      runtimeAssertions: listOf(r.runtimeAssertions),
      unverifiedAssertions: listOf(r.unverifiedAssertions),
      status: r.status || 'unknown',
      statusLabel: tracebackStatusText(r.status || 'unknown'),
      tone: tracebackTone(r.status || 'unknown'),
      route: r.route || '',
      routeLabel: r.route === 'design' ? '回设计并重新授权' : r.route === 'development' ? '回开发' : '',
      issues: listOf(r.issues).map((i) => ({
        code: (i && i.code) || '',
        path: (i && i.path) || '',
        text: (i && i.text) || '',
        hint: (i && i.hint) || '',
      })),
    };
    if (!row.requirementId) {
      orphan.push(row);
      continue;
    }
    if (!byReq.has(row.requirementId)) {
      byReq.set(row.requirementId, []);
      order.push(row.requirementId);
    }
    byReq.get(row.requirementId).push(row);
  }
  const groups = order.map((id) => ({ requirementId: id, rows: byReq.get(id) }));
  if (orphan.length) groups.push({ requirementId: '', title: '未挂需求', rows: orphan });
  const bad = rows.filter((r) => (r.status || 'unknown') !== 'ok').length;
  return { known: true, groups, text: `${rows.length} 行 · ${bad} 行不是 ok` };
}

// ---------- 三轮评测：案例登记与轮次表（Gitee #IL48ZS T13） ----------
//
// 判定全部来自服务端（GET /api/artifacts/ad-eval-cases 与评测记录的 trace）：
// 案例算不算盲测（blind）、是否已用过（case.tuned）、轮次表里的得分与返工次数，
// 都是服务端算好的结论。这里只做展示变换：把三态翻成文案、把判不了的字段显式写出来。
//
// 一条硬规则：判不了不补零。服务端给 clarificationsKnown=false 时页面显示「判不了」，
// 显示 0 会让人以为「这一轮没有澄清」——那是两个完全不同的结论。

export const CASE_KIND_LABELS = {
  design_reference: '参考原型',
  business_brd: '脱敏业务 BRD',
  blind: '盲测',
};

export const ASSERTION_KIND_LABELS = {
  critical_path: '关键路径',
  rejection: '拒绝',
  exception: '异常',
};

// evalCaseRows 把案例视图摆成表格行：类别、版本、盲测、封存断言、轮次摘要、校验诊断。
export function evalCaseRows(view) {
  const cases = listOf(view && view.cases);
  if (!cases.length) {
    return {
      known: false, rows: [], unregistered: listOf(view && view.unregistered),
      text: '还没有登记案例：评测记录可以落，但不算盲测、不能参与跨轮比较',
    };
  }
  const rows = cases.map((item) => {
    const c = (item && item.case) || {};
    const sealed = c.sealed || null;
    const items = listOf(sealed && sealed.items);
    const counts = { critical_path: 0, rejection: 0, exception: 0 };
    for (const it of items) {
      if (counts[it.kind] != null) counts[it.kind] += 1;
    }
    const issues = listOf(item && item.validate).map((i) => ({
      code: (i && i.code) || '',
      path: (i && i.path) || '',
      text: (i && i.text) || '',
      severity: (i && i.severity) || '',
    }));
    const trace = (item && item.trace) || {};
    return {
      id: c.id || '',
      name: c.name || '',
      kind: c.kind || '',
      kindLabel: CASE_KIND_LABELS[c.kind] || (c.kind || UNKNOWN),
      version: Number(item.version || 0),
      source: c.source || '',
      brdVersion: c.brdVersion || '',
      brdDigest: c.brdDigest || '',
      tuned: !!c.tuned,
      tunedReason: c.tunedReason || '',
      // blind 是服务端唯一判定（domain.ADEvalBlindCountsAsBlind）；页面不重算。
      blind: item.blind === true,
      blindLabel: item.blind === true ? '盲测' : c.kind === 'blind' ? '不是有效盲测' : '不是盲测',
      sealed: sealed
        ? {
          digest: sealed.digest || '',
          total: items.length,
          critical: counts.critical_path,
          rejection: counts.rejection,
          exception: counts.exception,
          sealedAt: sealed.sealedAt || '',
          sealedBy: sealed.sealedBy || '',
          complete: counts.critical_path > 0 && counts.rejection + counts.exception > 0,
        }
        : null,
      sentence: (item && item.sentence) || '',
      trace,
      traceSummary: trace.summary || '判不了：没有轮次表',
      rounds: Number(listOf(trace.rounds).length),
      issues,
      blocking: issues.filter((i) => i.severity === 'block').length,
    };
  });
  const blind = rows.filter((r) => r.blind).length;
  return {
    known: true, rows, blind,
    unregistered: listOf(view && view.unregistered),
    text: `${rows.length} 个案例 · ${blind} 个算盲测`,
  };
}

// evalRoundRows 摆一个案例的轮次表：每轮得分、盲测、回归、缺陷、干预。
export function evalRoundRows(trace) {
  const rounds = listOf(trace && trace.rounds);
  if (!rounds.length) {
    return { known: false, rows: [], text: '判不了：这个案例还没有评测记录' };
  }
  const rows = rounds.map((r) => ({
    // 旧记录没有轮次：显式写「判不了」，不按数组下标补一个 1、2、3。
    round: r.roundKnown ? r.round : null,
    roundLabel: r.roundKnown ? `第 ${r.round} 轮` : '轮次判不了',
    recordId: r.recordId || '',
    at: r.at || '',
    score: typeof r.score === 'number' && r.scoreKnown !== false ? r.score : null,
    scoreLabel: typeof r.score === 'number' && r.scoreKnown !== false ? r.score.toFixed(2) : '判不了',
    passed: !!r.passed,
    blind: r.blind || UNKNOWN,
    blindLabel: r.blind === 'yes' ? '盲测' : r.blind === 'no' ? '不是盲测' : '盲测判不了',
    blindNote: r.blindNote || '',
    regression: !!r.regression,
    regressionOf: r.regressionOf || '',
    defects: listOf(r.defects),
    blocking: Number(r.blocking || 0),
    interventions: Number(r.interventions || 0),
    rework: !!r.rework,
  }));
  const bad = rows.filter((r) => !r.passed).length;
  return { known: true, rows, text: `${rows.length} 轮 · ${bad} 轮未通过` };
}

// evalRoundSummary 摆轮次表横幅：首轮、修正后、返工、回归、澄清。
//
// 每一个「判不了」都单独标出来，并给出服务端写的 note——页面不替它编一个 0。
export function evalRoundSummary(trace) {
  const t = trace || null;
  if (!t || !listOf(t.rounds).length) {
    return {
      known: false, first: null, latest: null, revised: [],
      rework: 0, regression: false, regressionRounds: [], blind: UNKNOWN,
      clarifications: null, defects: [], summary: (t && t.summary) || '判不了：没有轮次表',
      unknown: listOf(t && t.unknown),
    };
  }
  const first = t.firstScoreKnown === false ? null : typeof t.firstScore === 'number' ? t.firstScore : null;
  const latest = t.latestScoreKnown === false ? null : typeof t.latestScore === 'number' ? t.latestScore : null;
  const revised = listOf(t.revised).map((r) => ({
    round: Number(r.round || 0),
    roundLabel: Number(r.round || 0) > 0 ? `第 ${r.round} 轮` : '轮次判不了',
    recordId: r.recordId || '',
    score: typeof r.score === 'number' && r.scoreKnown !== false ? r.score : null,
    scoreLabel: typeof r.score === 'number' && r.scoreKnown !== false ? r.score.toFixed(2) : '判不了',
    regression: !!r.regression,
  }));
  return {
    known: true,
    first,
    firstLabel: first == null ? '判不了' : first.toFixed(2),
    latest,
    latestLabel: latest == null ? '判不了' : latest.toFixed(2),
    revised,
    rework: Number(t.rework || 0),
    regression: !!t.regression,
    regressionRounds: listOf(t.regressionRounds),
    blind: t.blind || UNKNOWN,
    blindLabel: t.blind === 'yes' ? '盲测' : t.blind === 'no' ? '不是盲测' : '盲测判不了',
    blindNote: t.blindNote || '',
    // 澄清次数：known=false 时给 null，页面显示「判不了」而不是 0。
    clarifications: t.clarificationsKnown ? Number(t.clarifications || 0) : null,
    clarificationNote: t.clarificationsNote || '',
    defects: listOf(t.defects),
    interventions: Number(t.interventions || 0),
    summary: t.summary || '',
    unknown: listOf(t.unknown),
  };
}

// evalCaseBlindText 把案例的盲测口径翻成一句话（页面与报告共用）。
export function evalCaseBlindText(row) {
  if (!row) return '判不了：没有案例';
  if (row.blind) return '盲测：没参与过调教、封存断言完整';
  if (row.kind === 'blind' && row.tuned) return '不是盲测：登记为盲测，但已用于调优 / 已参与设计与评测';
  if (row.kind === 'blind' && (!row.sealed || !row.sealed.complete)) {
    return '不是有效盲测：封存断言缺关键路径或拒绝/异常';
  }
  return `不是盲测：案例类别是${CASE_KIND_LABELS[row.kind] || row.kind || UNKNOWN}`;
}
