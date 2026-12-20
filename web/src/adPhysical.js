// 物理模型 ER 关系推导（Gitee #IL4IG5）。
//
// 判定原则：不能只凭约束名猜外键。必须同时核对：
//   1) 约束名/显式 refTable 指向的目标表确实存在；
//   2) 源表里存在被引用的源列（显式 columns 或由目标表名派生的 <x>_id）；
//   3) 目标表存在主键列（显式 refColumns 或 primaryKey / id）。
// 三层证据缺一层就标「待补」(pending)，不生成看起来像外键的边；跨 PBC/跨域的
// 关系标 logical（逻辑引用），不冒充跨库外键。

function listOf(v) {
  return Array.isArray(v) ? v : [];
}

function normName(s) {
  return String(s == null ? '' : s).trim().replace(/[`"\[\]]/g, '').toLowerCase();
}

function tableIndex(tables) {
  const byName = new Map();
  const byId = new Map();
  for (const t of listOf(tables)) {
    const name = normName(t && t.name);
    if (name && !byName.has(name)) byName.set(name, t);
    const id = normName(t && t.id);
    if (id && !byId.has(id)) byId.set(id, t);
  }
  return { byName, byId };
}

function parseFKName(name) {
  const raw = String(name == null ? '' : name).trim();
  const m = /^fk_(.+?)__(.+)$/i.exec(raw);
  if (!m) return null;
  return { source: m[1], target: m[2] };
}

function targetStems(tableName) {
  const full = normName(tableName);
  const parts = full.split('_').filter(Boolean);
  const set = [];
  const add = (s) => { if (s && !set.includes(s)) set.push(s); };
  add(full);
  add(parts[0]);
  add(parts[parts.length - 1]);
  return set;
}

function deriveSourceColumns(table, targetTable, constraint) {
  const explicit = listOf(constraint && constraint.columns).map((c) => String(c || '').trim()).filter(Boolean);
  const cols = listOf(table && table.columns).map((c) => String((c && c.name) || '').trim()).filter(Boolean);
  if (explicit.length) {
    const missing = explicit.filter((c) => !cols.includes(c));
    if (missing.length) return { columns: [], reason: `约束声明的源列 ${missing.join('、')} 在表里不存在` };
    return { columns: explicit };
  }
  if (!targetTable) return { columns: [], reason: '缺少可核对的目标表，无法验证源列' };
  const stems = targetStems(targetTable.name || targetTable.id);
  const candidates = cols.filter((col) => {
    const low = col.toLowerCase();
    if (!low.endsWith('_id')) return false;
    const stem = low.slice(0, -3);
    return stems.includes(stem);
  });
  if (candidates.length === 1) return { columns: candidates };
  if (candidates.length > 1) return { columns: [], reason: `源表存在多个候选引用列（${candidates.join('、')}），无法确定` };
  return { columns: [], reason: `源表缺少可验证的引用列（期望 ${stems.map((s) => s + '_id').join(' / ')}）` };
}

function deriveTargetColumns(targetTable, constraint) {
  const explicit = listOf(constraint && constraint.refColumns).map((c) => String(c || '').trim()).filter(Boolean);
  const cols = listOf(targetTable && targetTable.columns);
  const names = cols.map((c) => String((c && c.name) || '').trim()).filter(Boolean);
  if (explicit.length) {
    const missing = explicit.filter((c) => !names.includes(c));
    if (missing.length) return { columns: [], reason: `目标列 ${missing.join('、')} 在目标表里不存在` };
    return { columns: explicit };
  }
  const pk = cols.filter((c) => c && c.primaryKey).map((c) => String(c.name || '').trim()).filter(Boolean);
  if (pk.length) return { columns: pk };
  if (names.includes('id')) return { columns: ['id'] };
  return { columns: [], reason: '目标表未登记主键列（也没有名为 id 的列）' };
}

function deriveCardinality(table, sourceColumns, targetColumns, constraint) {
  const explicit = String((constraint && constraint.cardinality) || '').trim();
  if (explicit) return explicit;
  const src = sourceColumns[0];
  const col = listOf(table && table.columns).find((c) => c && c.name === src);
  if (col && col.primaryKey && sourceColumns.length === targetColumns.length) return '1:1';
  const unique = listOf(table && table.indexes).some((idx) => {
    if (!idx || !idx.unique) return false;
    const cs = listOf(idx.columns).map((x) => String(x).trim());
    return cs.length === 1 && cs[0] === src;
  });
  return unique ? '1:1' : 'N:1';
}

// deriveTableRelations(tables, allTables) 为当前 PBC 的表推导 ER 关系。
// allTables 可包含本项目其它 PBC 的表，用于区分「跨域逻辑引用」与跨库外键。
export function deriveTableRelations(tables, allTables = []) {
  const own = listOf(tables);
  const same = tableIndex(own);
  const universe = tableIndex([...own, ...listOf(allTables)]);
  const out = [];
  for (const t of own) {
    const tName = t && (t.name || t.id);
    for (const c of listOf(t && t.constraints)) {
      const kind = String((c && c.kind) || '').trim().toLowerCase();
      if (!['foreign', 'foreign_key', 'fk', 'reference'].includes(kind)) continue;
      const parsed = parseFKName(c && c.name);
      const refTableName = String((c && c.refTable) || '').trim();
      let targetKey = refTableName || (parsed ? parsed.target : '');
      let targetTable = targetKey ? (same.byName.get(normName(targetKey)) || same.byId.get(normName(targetKey))) : null;
      let crossPbc = false;
      if (!targetTable && targetKey) {
        targetTable = universe.byName.get(normName(targetKey)) || universe.byId.get(normName(targetKey)) || null;
        if (targetTable) crossPbc = true;
      }
      const base = {
        id: (c && c.id) || `${tName || ''}#${(c && c.name) || 'fk'}`,
        constraintId: (c && c.id) || '',
        constraintName: (c && c.name) || '',
        fromTableId: (t && t.id) || '',
        fromTable: (t && t.name) || tName || '',
        toTableId: (targetTable && targetTable.id) || '',
        toTable: (targetTable && targetTable.name) || targetKey || '',
        fromColumn: '',
        toColumn: '',
        columns: [],
        refColumns: [],
        kind: 'pending',
        cardinality: '待补',
        verified: false,
        missing: [],
      };
      if (!parsed && !refTableName) {
        base.missing.push('约束名不是 fk_<源表>__<目标表> 且没有 refTable，无法确定目标表');
        out.push(base);
        continue;
      }
      if (parsed && !refTableName && normName(parsed.source) !== normName(t && t.name) && normName(parsed.source) !== normName(t && t.id)) {
        base.missing.push(`约束名里的源表 ${parsed.source} 与所在表 ${t && t.name} 不一致`);
      }
      if (!targetTable) {
        base.missing.push(`目标表 ${targetKey} 不在已登记的表里`);
        base.toTable = targetKey;
        out.push(base);
        continue;
      }
      const src = deriveSourceColumns(t, targetTable, c);
      if (!src.columns.length) base.missing.push(src.reason);
      const dst = deriveTargetColumns(targetTable, c);
      if (!dst.columns.length) base.missing.push(dst.reason);
      if (base.missing.length) {
        out.push(base);
        continue;
      }
      base.fromColumn = src.columns[0];
      base.toColumn = dst.columns[0];
      base.columns = src.columns;
      base.refColumns = dst.columns;
      base.cardinality = deriveCardinality(t, src.columns, dst.columns, c);
      if (crossPbc) {
        base.kind = 'logical';
        base.verified = true;
        base.logical = true;
      } else {
        base.kind = 'foreign';
        base.verified = true;
      }
      out.push(base);
    }
  }
  return out;
}
