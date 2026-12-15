// 蓝图的展示层纯函数（Gitee #IL2RJ5）。
//
// 判断全部来自服务端（domain 里的环检测与顺序推导），这里只做「把结论换成一句话」，
// 不重新判一遍。这样接口拒绝与页面提示用的是同一句理由——不会出现
// 「按钮上这么说、接口里那么说」两套解释（与 backlogList.js 同一条约定）。

// unitStatusMeta 把一个单元的登记/交付状态换成展示文案与色调。
// 三种状态分得开：已上线只认部署事实；打了 tag 但没部署证据是「已打 tag · 未上线」，
// 不把「交付了」写成「上线了」。
export function unitStatusMeta(unit) {
  if (!unit) return { text: '判不了', tone: 't-gray' };
  if (unit.status === 'archived') return { text: '已归档', tone: 't-gray' };
  if (unit.status === 'online') return { text: '已上线', tone: 't-ok' };
  if (unit.status === 'tagged') return { text: '已打 tag · 未上线', tone: 't-warn' };
  if (unit.status === 'planned') return { text: '规划中', tone: 't-info' };
  return { text: unit.statusText || unit.status || '判不了', tone: 't-gray' };
}

// kindText 与侧栏同一口径。
export function kindText(kind) {
  if (kind === 'agent') return 'Agent';
  if (kind === 'hybrid') return 'PBC + Agent';
  return 'PBC';
}

// contractState 是接口/事件区块的三态：
//   - has：有条目可看（手工登记的会标「已确认」，抽自 AD 的标「未确认 / 抽自 AD」）；
//   - empty：登记过但确实是空表；
//   - unknown：判不了，并原样带出服务端说的缺什么证据。
export function contractState(unit) {
  const contract = (unit && unit.contract) || {};
  const apis = contract.apis || [];
  const events = contract.events || [];
  if (contract.unknown) {
    return {
      state: 'unknown',
      text: '判不了',
      detail: contract.missing || '缺少证据，判不了',
      tone: 't-warn',
    };
  }
  if (apis.length || events.length) {
    const unconfirmed = apis.filter((a) => !a.confirmed).length + events.filter((e) => !e.confirmed).length;
    return {
      state: 'has',
      text: unconfirmed ? `${apis.length} 个接口 · ${events.length} 个事件（其中 ${unconfirmed} 条未确认）` : `${apis.length} 个接口 · ${events.length} 个事件`,
      detail: '',
      tone: unconfirmed ? 't-warn' : 't-ok',
    };
  }
  return { state: 'empty', text: '已登记：没有对外接口或事件', detail: '', tone: 't-gray' };
}

// sourceLabel 是单个条目的来源标注：抽自 AD 的一律带「未确认」。
export function sourceLabel(item) {
  if (!item) return '判不了';
  if (item.confirmed) return item.source || '手工登记';
  const version = item.adVersion ? ` AD ${item.adVersion}` : '';
  return `未确认 / ${item.source || '抽自 AD'}${version}`;
}

export function eventDirectionText(direction) {
  return direction === 'sub' ? '订阅' : '发布';
}

// planSummary 是蓝图页顶部的排序结论：
//   - 没有登记依赖：判不了（缺的是「依赖登记」这条证据）。注意此时 plan.order
//     也会有一份按 ID 的字母序——那是「没有约束」，不能说成依赖顺序；
//   - 有环：说清环链，顺序判不了；
//   - 正常：给出先发谁。
export function planSummary(plan) {
  if (!plan) return { text: '还没有读到蓝图结论', tone: 't-gray', unknown: true };
  const cycles = plan.cycles || [];
  if (cycles.length) {
    return {
      text: `有环，顺序判不了：${cycles.map((c) => c.join(' → ')).join('；')}`,
      tone: 't-err',
      unknown: false,
    };
  }
  const order = plan.order || [];
  if (!plan.edges) {
    return { text: '还没有登记依赖——单元之间谁先谁后判不了', tone: 't-warn', unknown: true };
  }
  if (!order.length) {
    return { text: '依赖都指向环上的单元，顺序判不了', tone: 't-warn', unknown: true };
  }
  return { text: `先发：${order.join(' → ')}`, tone: 't-ok', unknown: false };
}

// releaseHint 是编排页那句「按依赖先发谁」。
//
// 返回 tone='err' 时页面必须阻止发布：蓝图结论里 blockers 非空（有环，或依赖的单元
// 未上线）。返回 unknown=true 时只提示「判不了」，不拦——缺证据不是违规。
export function releaseHint(blueprint) {
  if (!blueprint) return null;
  const blockers = blueprint.blockers || [];
  if (blockers.length) {
    return {
      tone: 'err',
      title: '蓝图不允许这样发',
      lines: blockers.map((b) => b.text),
      order: [],
      unknown: false,
    };
  }
  if (!blueprint.known) {
    return {
      tone: 'warn',
      title: '发布顺序判不了',
      lines: blueprint.notes && blueprint.notes.length ? blueprint.notes : ['蓝图里还没有登记依赖。'],
      order: [],
      unknown: true,
    };
  }
  const order = blueprint.order || [];
  const lines = [];
  if (order.length > 1) {
    lines.push(`按依赖顺序先发：${order.join(' → ')}`);
  } else if (order.length === 1) {
    lines.push(`这一批只有一个单元有依赖：${order[0]}`);
  } else {
    lines.push('勾选的单元之间没有依赖关系，顺序不受蓝图约束。');
  }
  const notes = blueprint.notes || [];
  return { tone: notes.length ? 'warn' : 'ok', title: '蓝图顺序', lines: [...lines, ...notes], order, unknown: false };
}

// edgeLabel 是一条依赖边的展示：「A 调 B · 经 GET /api/fees」。
export function edgeLabel(edge, unitsById) {
  const nameOf = (id) => {
    const u = unitsById && unitsById[id];
    return u && u.name && u.name !== id ? `${u.name}（${id}）` : id;
  };
  const via = edge && edge.via ? ` · 经 ${edge.via}` : '';
  return `${nameOf(edge.from)} 调 ${nameOf(edge.to)}${via}`;
}

// edgeKey 让表格行有稳定 key，也用于「同一条边是否已存在」的去重。
export function edgeKey(edge) {
  return `${edge.from}|${edge.to}|${edge.via || ''}`;
}