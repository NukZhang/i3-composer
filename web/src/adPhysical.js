// 物理模型 ER 关系推导（Gitee #IL4IG5）与表中文名解析（#IL5SRM）。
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

const CJK_RE = /[\u4e00-\u9fff]/;

// 常见物理表精确中文短名兜底表：仅当表本身缺少 cnName/label/comment 且未匹配到
// 所属聚合内领域实体中文名时启用；真实元数据永远优先。
const EXACT_TABLE_CN_MAP = {
  space_node: '空间节点',
  space_asset: '空间资产',
  lease_contract: '租赁合同',
  device: '设备台账',
  device_asset: '设备资产',
  device_category: '设备分类',
  device_registration: '设备注册',
  device_transfer_order: '设备调拨单',
  device_scrap_order: '设备报废单',
  spare_part: '备件台账',
  special_equipment: '特种设备',
  thing_model: '物模型',
  collection_data: '采集数据',
  telemetry_data: '遥测数据',
  operation_alarm: '运行告警',
  alarm_rule: '告警规则',
  alarm_rule_version: '告警规则版本',
  alarm: '告警记录',
  audit_log: '审计日志',
  edge_gateway: '边缘网关',
  supplement_record: '补传记录',
  remote_config: '远程配置',
  work_order: '维修工单',
  repair_order: '报修单',
  maintenance_order: '维保工单',
  maintenance_plan: '维保计划',
  inspection_plan: '巡检计划',
  inspection_task: '巡检任务',
  inspection_record: '巡检记录',
  safety_hazard: '安全隐患',
  energy_meter: '计量仪表',
  meter_reading: '抄表记录',
  meter_anomaly: '计量异常',
  energy_allocation: '能耗分摊',
  allocation_rule: '公摊规则',
  tenant_bill: '租户账单',
  payment_record: '缴费记录',
  energy_report: '能耗报表',
  carbon_report: '碳排放报表',
  emission_factor: '排放因子',
  sales_order: '销售订单',
  sales_order_item: '销售订单明细',
  purchase_order: '采购订单',
  order_item: '订单明细',
  user: '用户',
  role: '角色',
  permission: '权限',
  tenant: '租户',
  organization: '组织机构',
  department: '部门',
  customer: '客户',
  supplier: '供应商',
  product: '商品',
  inventory: '库存',
  warehouse: '仓库',
  notification: '通知记录',
};

// 词根语义映射：既用于「物理表英文名 ↔ 聚合领域实体中文名」的跨语种对齐打分，
// 也用于未命中精确表名时的词根级中文短名回退。
const TOKEN_CN_ALIASES = {
  space: ['空间', '场地', '区域'],
  node: ['节点'],
  asset: ['资产', '台账'],
  lease: ['租赁', '在租', '租约'],
  contract: ['合同', '协议'],
  device: ['设备'],
  category: ['分类', '类别'],
  spare: ['备件', '备用'],
  part: ['零件', '部件', '备件'],
  special: ['特种', '特殊'],
  equipment: ['设备', '装备'],
  thing: ['物', '物联'],
  model: ['模型'],
  collection: ['采集', '收集'],
  telemetry: ['遥测', '采集'],
  data: ['数据'],
  operation: ['运行', '运营', '操作'],
  alarm: ['告警', '报警'],
  alert: ['告警', '预警'],
  rule: ['规则'],
  version: ['版本'],
  audit: ['审计'],
  log: ['日志', '记录'],
  record: ['记录'],
  edge: ['边缘'],
  gateway: ['网关'],
  supplement: ['补传', '补充'],
  remote: ['远程'],
  config: ['配置'],
  configuration: ['配置'],
  registration: ['注册', '登记'],
  register: ['注册', '登记'],
  transfer: ['调拨', '转移'],
  scrap: ['报废'],
  work: ['工', '作业'],
  repair: ['报修', '维修'],
  maintenance: ['维保', '维护'],
  inspection: ['巡检', '检验', '定检'],
  plan: ['计划'],
  task: ['任务'],
  order: ['单', '工单', '订单'],
  item: ['明细', '项'],
  detail: ['明细', '详情'],
  hazard: ['隐患'],
  safety: ['安全'],
  energy: ['能耗', '能源'],
  carbon: ['碳排', '碳'],
  meter: ['仪表', '计量'],
  reading: ['抄表', '读数'],
  bill: ['账单'],
  billing: ['计费', '账单'],
  payment: ['缴费', '支付'],
  fee: ['费用'],
  cost: ['成本', '费用'],
  allocation: ['分摊', '公摊', '归集'],
  report: ['报表', '报告'],
  emission: ['排放'],
  factor: ['因子'],
  metric: ['指标'],
  sensor: ['传感器'],
  template: ['模板'],
  tenant: ['租户', '企业'],
  user: ['用户'],
  account: ['账户', '账号'],
  role: ['角色'],
  permission: ['权限'],
  org: ['组织'],
  organization: ['组织'],
  department: ['部门'],
  dept: ['部门'],
  customer: ['客户'],
  supplier: ['供应商'],
  vendor: ['供应商'],
  product: ['商品', '产品'],
  goods: ['货品', '商品'],
  inventory: ['库存'],
  stock: ['库存'],
  warehouse: ['仓库'],
  project: ['项目'],
  building: ['楼宇'],
  floor: ['楼层'],
  room: ['房间'],
  campus: ['园区'],
  park: ['园区'],
  ticket: ['工单'],
  event: ['事件'],
  message: ['消息'],
  notification: ['通知'],
  notice: ['通知'],
  schedule: ['排程', '计划'],
  history: ['历史'],
  snapshot: ['快照'],
  status: ['状态'],
  state: ['状态'],
  tag: ['标签'],
  label: ['标签'],
  file: ['文件'],
  attachment: ['附件'],
  document: ['文档'],
  doc: ['文档'],
  approval: ['审批'],
  workflow: ['流程'],
  process: ['流程'],
  check: ['检查', '核验'],
  acceptance: ['验收'],
  sales: ['销售'],
  purchase: ['采购'],
  invoice: ['发票'],
  refund: ['退款'],
  settlement: ['结算'],
  ledger: ['台账', '账本'],
  baseline: ['基线'],
  capacity: ['容量'],
  monitor: ['监测', '监控'],
  overview: ['总览'],
  topology: ['拓扑'],
  diagram: ['组态', '图'],
  screen: ['画面'],
  policy: ['策略'],
  strategy: ['策略'],
  quota: ['配额'],
  limit: ['限额'],
  threshold: ['阈值'],
  point: ['点位'],
  channel: ['通道'],
  batch: ['批次'],
  job: ['任务'],
  run: ['执行'],
  result: ['结果'],
  summary: ['汇总'],
  stat: ['统计'],
  stats: ['统计'],
};

function stripTablePrefix(rawName) {
  const s = normName(rawName);
  return s.replace(/^(t|tb|tbl)_+/, '');
}

function tokenizeTableName(rawName) {
  const cleaned = stripTablePrefix(rawName)
    .replace(/([a-z])([A-Z])/g, '$1_$2')
    .toLowerCase();
  return cleaned.split(/[^a-z0-9]+/).filter((x) => x && !/^\d+$/.test(x));
}

function singularizeToken(tok) {
  if (tok.length > 4 && tok.endsWith('ies')) return tok.slice(0, -3) + 'y';
  if (tok.length > 3 && tok.endsWith('es') && /(ches|shes|xes|zes|ses)$/.test(tok)) return tok.slice(0, -2);
  if (tok.length > 3 && tok.endsWith('s') && !tok.endsWith('ss') && !tok.endsWith('us')) return tok.slice(0, -1);
  return tok;
}

function tokenAliases(tok) {
  const direct = TOKEN_CN_ALIASES[tok];
  if (direct) return direct;
  const sing = singularizeToken(tok);
  return TOKEN_CN_ALIASES[sing] || [];
}

function extractShortCnFromText(raw) {
  let s = String(raw == null ? '' : raw).trim();
  if (!s || !CJK_RE.test(s)) return '';
  // 取第一短语（按中英文句读/括号/破折号切分），避免把整句注释塞进表卡片标题。
  s = s.split(/[。！？；;，,：:（(【\[\n—\-]/)[0].trim();
  s = s.replace(/^(用于|用来|负责|记录|存储|保存|存放|维护|管理|定义|描述|表示|承载)+/, '').trim();
  s = s.replace(/(的)?(物理表|数据表|信息表|主表|明细表|关系表|基础表|表)$/, '').trim();
  if (!s || !CJK_RE.test(s)) return '';
  if (s.length > 16) s = s.slice(0, 16);
  return s;
}

function numericSuffix(id) {
  const m = /(\d+)$/.exec(String(id || '').trim());
  return m ? Number(m[1]) : null;
}

function scoreEntityMatch(tokens, entityName) {
  const name = String(entityName || '').trim();
  if (!name || !CJK_RE.test(name) || !tokens.length) return 0;
  let matched = 0;
  let charHits = 0;
  for (const tok of tokens) {
    const aliases = tokenAliases(tok);
    const hit = aliases.find((a) => name.includes(a));
    if (hit) {
      matched += 1;
      charHits += hit.length;
    }
  }
  if (!matched) return 0;
  // 命中比例优先，其次命中的中文字符数，最后略微偏向更简洁贴合的实体名（避免把 device 错配到「设备分类」）。
  const coverage = matched / tokens.length;
  const extraLen = Math.max(0, name.length - charHits);
  return coverage * 100 + matched * 15 + charHits * 2 - extraLen * 1.8;
}

function fallbackCnFromTableName(rawName) {
  const normalized = stripTablePrefix(rawName);
  if (!normalized) return '';
  if (EXACT_TABLE_CN_MAP[normalized]) return EXACT_TABLE_CN_MAP[normalized];
  // 兼容末尾复数（如 devices -> device）
  const tokens = tokenizeTableName(normalized);
  if (!tokens.length) return '';
  const singularJoined = tokens.map(singularizeToken).join('_');
  if (EXACT_TABLE_CN_MAP[singularJoined]) return EXACT_TABLE_CN_MAP[singularJoined];
  // 词根组合兜底：要求全部词根都可翻译，避免拼出中英夹杂或残缺译名。
  const parts = [];
  for (const tok of tokens) {
    const aliases = tokenAliases(tok);
    if (!aliases.length) return '';
    const piece = aliases[0];
    if (!parts.length || parts[parts.length - 1] !== piece) parts.push(piece);
  }
  const merged = parts.join('');
  return merged.length <= 16 ? merged : merged.slice(0, 16);
}

// resolveTableCnName 按统一优先级解析物理表的中文业务名称（#IL5SRM）：
//   1. 表显式中文名字段（cnName / displayName / label / title，且不同于英文物理表名）；
//   2. 表关联领域实体 / 所属聚合内实体的中文名（优先显式 entityId/entity，其次语义打分对齐，
//      最后单表-单实体或 1:1 序号对齐）；
//   3. 表自带的 comment / purpose / description / summary 提取简洁中文短名；
//   4. 存量表无中文元数据时，按常见物理表词典与词根语义映射兜底。
export function resolveTableCnName(table, context = {}) {
  if (!table || typeof table !== 'object') return '';
  const rawName = String(table.name || '').trim();
  const normTbl = normName(rawName);

  // 1) 表自身显式中文名称字段
  for (const key of ['cnName', 'displayName', 'label', 'title']) {
    const v = String(table[key] == null ? '' : table[key]).trim();
    if (!v) continue;
    if (normName(v) === normTbl) continue;
    if (key === 'cnName' || CJK_RE.test(v)) return v;
  }

  // 2) 表关联的领域实体 / 所属聚合内实体中文名
  const aggregates = listOf(context && context.aggregates);
  const agg = aggregates.find((a) => a && table.aggregateId && a.id === table.aggregateId) || null;
  const aggEntities = listOf(agg && agg.entities);
  const extraEntities = listOf(context && context.entities);
  const allEntities = [...aggEntities, ...extraEntities];

  const explicitEntKey = String(table.entityId || table.entity || '').trim();
  if (explicitEntKey) {
    const hit = allEntities.find((e) => e && (e.id === explicitEntKey || e.name === explicitEntKey));
    if (hit && hit.name && CJK_RE.test(hit.name) && normName(hit.name) !== normTbl) {
      return String(hit.name).trim();
    }
    if (CJK_RE.test(explicitEntKey) && normName(explicitEntKey) !== normTbl) {
      return explicitEntKey;
    }
  }

  const tokens = tokenizeTableName(rawName);
  if (agg) {
    const candidates = [];
    for (const e of aggEntities) {
      if (e && e.name && CJK_RE.test(e.name)) candidates.push({ id: e.id || '', name: String(e.name).trim() });
    }
    if (agg.root && CJK_RE.test(agg.root) && !candidates.some((c) => c.name === String(agg.root).trim())) {
      candidates.push({ id: '', name: String(agg.root).trim() });
    }
    if (candidates.length) {
      // 2a) 语义词根打分：在所属聚合的实体里找语义最贴合的中文实体名（杜绝多实体少表时按序号错配）
      let best = null;
      let bestScore = 0;
      for (const cand of candidates) {
        const sc = scoreEntityMatch(tokens, cand.name);
        if (sc > bestScore) {
          bestScore = sc;
          best = cand;
        }
      }
      // 至少命中一半词根（或单词表完整命中）才采信聚合实体语义对齐
      if (best && bestScore >= 60) {
        return best.name;
      }
      // 2b) 聚合内唯一表对应唯一实体时直接采用
      const allTables = listOf(context && context.tables);
      const sameAggTables = allTables.filter((t) => t && t.aggregateId === agg.id);
      if (candidates.length === 1 && sameAggTables.length <= 1) {
        return candidates[0].name;
      }
      // 2c) 聚合内表数量与实体数量一致且 TBL-xxx / ENT-xxx 编号精确对齐时采用
      const tblNum = numericSuffix(table.id);
      if (tblNum != null && sameAggTables.length === aggEntities.length) {
        const byNum = aggEntities.find((e) => e && numericSuffix(e.id) === tblNum && e.name && CJK_RE.test(e.name));
        if (byNum) return String(byNum.name).trim();
      }
    }
  }

  // 3) 表自带 comment / purpose / description / summary 提取简洁中文短名
  for (const key of ['comment', 'purpose', 'description', 'summary']) {
    const shortCn = extractShortCnFromText(table[key]);
    if (shortCn && normName(shortCn) !== normTbl) return shortCn;
  }

  // 4) 常见物理表词典 / 词根语义兜底
  const fallback = fallbackCnFromTableName(rawName);
  if (fallback) return fallback;

  return '';
}

// buildTableCnNameMap 为表列表生成 { [table.id || table.name]: cnName } 查找表。
export function buildTableCnNameMap(tables, context = {}) {
  const list = listOf(tables);
  const ctx = { ...context, tables: list };
  const map = {};
  for (const t of list) {
    if (!t) continue;
    const cn = resolveTableCnName(t, ctx);
    if (t.id) map[t.id] = cn;
    if (t.name && !(t.name in map)) map[t.name] = cn;
  }
  return map;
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
