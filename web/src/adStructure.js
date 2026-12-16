// AD 结构化契约的展示层纯函数（Gitee #IL2RJA）。
//
// 判断全部在服务端（domain.ResolveADStructure / CheckADDependencies），
// 这里只把结论换成给人看的一句话，不重新判一遍——页面提示与接口拒绝
// 因此永远是同一句理由（与 blueprint.js 同一条约定）。

// authorityMeta 是「这一版 AD 以谁为准」的头顶结论。
//
// 只有「结构已确认且无阻断」才以结构为准；其余一律 Markdown，并把原因原样带出来。
// 缺证据（没有 AD、读不到结构）写「判不了」，不写成「以 Markdown 为准」蒙混过去。
export function authorityMeta(resolution) {
  if (!resolution) {
    return { text: '判不了', detail: '还没读到这一版 AD 的结构结论', tone: 't-gray', authority: 'unknown' };
  }
  if (resolution.authority === 'structure') {
    return {
      text: resolution.authorityText || '以结构化契约为准',
      // 确认人与时间放在下面一行：tag 只回答「以谁为准」，不重复一遍理由。
      detail: resolution.reason || '',
      tone: 't-ok',
      authority: 'structure',
    };
  }
  if (resolution.authority === 'markdown') {
    return {
      text: resolution.authorityText || '以 Markdown 为准',
      detail: resolution.reason || '',
      tone: 't-warn',
      authority: 'markdown',
    };
  }
  return { text: '判不了', detail: '', tone: 't-gray', authority: 'unknown' };
}

// countsText 是「组件 / 接口 / 事件 / 实体 / 依赖」的一行计数。
//
// 一份都没有时不说「0 个」冒充「查过了、确实没有」：结构没生效时它用的是
// Markdown 预填的计数，这一点由 authorityMeta 说清，这里只负责数。
export function countsText(counts) {
  if (!counts) return '判不了';
  const parts = [
    ['组件', counts.components],
    ['接口', counts.apis],
    ['事件', counts.events],
    ['实体', counts.entities],
    ['依赖', counts.dependencies],
  ];
  return parts.map(([label, n]) => `${label} ${n ?? 0}`).join(' · ');
}

// issuesOf 把校验结论分成「阻断」与「提示」两组，阻断在前。
export function issuesOf(issues) {
  const all = Array.isArray(issues) ? issues : [];
  return {
    blocking: all.filter((i) => i.block),
    warnings: all.filter((i) => !i.block),
  };
}

// dependencyState 是「结构化依赖在蓝图上能不能对上」的结论。
//
// 三态要分得开：没有依赖 → 无需核对（不是通过）；有对不上的 → 明确警告；
// 全部对上 → 才说「已对上」。Known=false 时判不了，不判绿。
export function dependencyState(check) {
  if (!check || !check.known) {
    return { state: 'unknown', text: '判不了', detail: '没有可核对的依赖，或读不到蓝图', tone: 't-gray' };
  }
  const issues = Array.isArray(check.issues) ? check.issues : [];
  if (issues.length) {
    return {
      state: 'warn',
      text: `${issues.length} 条依赖在蓝图上对不上`,
      detail: issues.map((i) => i.text).join('；'),
      tone: 't-warn',
    };
  }
  return { state: 'ok', text: `已对上 ${check.checked || 0} 个被依赖单元的契约`, detail: '', tone: 't-ok' };
}

// conflictText 是 Markdown 与结构不一致的一行说明。
export function conflictText(conflicts) {
  const all = Array.isArray(conflicts) ? conflicts : [];
  if (!all.length) return [];
  return all.map((c) => (c.kind === 'event' ? '事件 ' : '接口 ') + (c.text || c.ref || ''));
}

// structureTitle 是结构区块的标题：把「哪一版、什么状态」写在一行里。
export function structureTitle(version, resolution) {
  const v = version || '—';
  if (!resolution) return `AD ${v} · 判不了`;
  if (resolution.authority === 'structure') return `AD ${v} · 结构已确认`;
  if (resolution.draft) return `AD ${v} · 结构未确认（只是预填）`;
  return `AD ${v} · 没有结构化区块`;
}

// methodBadge / directionText 沿用蓝图同一套文案，避免两页说法不一。
export function methodBadge(method) {
  return String(method || '').toUpperCase() || '—';
}

export function directionText(direction) {
  return direction === 'sub' ? '订阅' : '发布';
}
// dddLayerMeta 是「这一版代码是不是按已确认契约分层生成的」的头顶结论（Gitee #IL2RJB）。
//
// 追溯链：代码版本 ← 契约版本 ← AD 版本。契约引用记在代码版本的 contract 上，
// 不并进 df（df 是引用闭合闸的判据，契约不是树里的制品）。
// 没有契约引用时不能写成「用了契约」：要么是回退 AD 正文，要么是判不了。
export function dddLayerMeta(contract) {
  if (contract === null || contract === undefined) {
    return {
      text: '契约未使用',
      detail: '这一版代码没有记下契约引用：多半是由 AD 正文生成。回退原因见交付说明。',
      tone: 't-warn',
      used: false,
    };
  }
  const v = String(contract.v || '').trim();
  if (!v) {
    return { text: '判不了', detail: '契约引用没有写版本号', tone: 't-gray', used: false };
  }
  const by = contract.by || '—';
  const at = contract.at || '—';
  return {
    text: `契约 AD ${v} 已使用`,
    detail: `代码 ← 契约（AD ${v}，${by} 于 ${at} 确认）← AD ${v}`,
    tone: 't-ok',
    used: true,
  };
}
