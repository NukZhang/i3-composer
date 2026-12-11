// 对话工作台看板的派生规则。
//
// 这里只做「把既有投影摆成四列」这一件事：数据来自 /api/inbox（工作项 + 执行状态）
// 与 /api/state?pbc=<单元>（提交线、验收清单、测试、构建、tag），不新增接口，
// 也不在页面里另造第二份真相。所有判断都是纯函数，便于单测核对推导规则。

export const BOARD_COLUMNS = [
  { key: 'todo', title: '待领取', tone: 'todo' },
  { key: 'run', title: '跑流水线', tone: 'run' },
  { key: 'review', title: '待验收', tone: 'review' },
  { key: 'tagged', title: '已打 tag · 进池', tone: 'tagged' },
];

// 角色码到中文称谓：卡片上的「执行者」要能一眼认出是人还是机器。
const ROLE_NAMES = { BA: 'BA 业务', PA: 'PA 产品', DA: 'DA 交付', SA: 'SA 系统' };

export function roleLabel(code) {
  if (!code) return '';
  return ROLE_NAMES[code] || code;
}

// boardColumn 判一件事现在在哪一列。判据只取投影里已有的字段：
//   - tag（或 run=tagged/published）：进了发布编排池，放第四列；
//   - run=running：workflow 正在跑，第二列；
//   - run=waiting/verified 或 version 非空（有 HEAD 提交但没打 tag）：第三列；
//   - 其余（idea / draft / paused / blocked / failed 且还没有提交）：第一列等人动手。
// 受阻与失败即使有提交也留在第三列（那条提交还等着验），卡点用「受阻 / 失败」标签说清楚；
// 没有提交的受阻项回第一列——观众要看到「这一项在等人处理」，而不是假装它在流水线上。
export function boardColumn(item) {
  if (!item) return 'todo';
  if (item.tag || item.run === 'tagged' || item.run === 'published') return 'tagged';
  if (item.run === 'running') return 'run';
  if (item.run === 'waiting' || item.run === 'verified') return 'review';
  if (item.run === 'blocked' || item.run === 'failed' || item.run === 'paused') {
    return item.version ? 'review' : 'todo';
  }
  return item.version ? 'review' : 'todo';
}

// groupColumns 是看板唯一的分列入口：列头计数与列内卡片都取同一个 cards 数组，
// 页面不再另算一份数量。调用方只负责过滤（项目 / 单元 / 跑动筛选）与提供排序键。
export function groupColumns(items, at = () => '') {
  const rows = Array.isArray(items) ? items : [];
  return BOARD_COLUMNS.map((column) => ({
    ...column,
    cards: rows
      .filter((item) => boardColumn(item) === column.key)
      .slice()
      .sort((left, right) => String(at(right)).localeCompare(String(at(left)))),
  }));
}

// navSummary 是左侧导航唯一的派生入口：项目列表、项目计数、归档数、工作项计数
// 都只读 /api/projects、/api/units、/api/inbox 三份投影，与 board.states（每单元投影）
// 无关。看板与对话两种视图共用它，因为左栏本来就一直显示——它不该跟着视图变。
// archivedVisible 只决定是否把已归档项目摊开，归档数始终全量统计。
export function navSummary(projects, items, units, archivedVisible = false) {
  const projectRows = Array.isArray(projects) ? projects : [];
  const itemRows = Array.isArray(items) ? items : [];
  const unitRows = Array.isArray(units) ? units : [];
  return {
    projects: projectRows.filter((project) => archivedVisible || !project.archived),
    units: unitRows,
    archivedCount: projectRows.filter((project) => project.archived).length,
    itemCount: itemRows.length,
    activeCount: itemRows.filter((item) => ['run', 'review'].includes(boardColumn(item))).length,
    awaitingCount: itemRows.filter((item) =>
      ['waiting', 'verified', 'blocked', 'failed'].includes(item.run)).length,
    pooledCount: unitRows.filter((unit) => unit.headTag).length,
    unitsOf: (projectId) => unitRows.filter((unit) => unit.proj === projectId),
  };
}

// cardState 是卡片右上角那句状态。它不复用 status.phaseText：
// 「待领取」在投影里同时覆盖 idea 与 waiting（机器跑完、等打 tag），
// 卡片上必须分开说，否则看板第一列和第三列会写成同一个词。
export function cardState(item) {
  switch (item && item.run) {
    case 'published': return { text: '已发布', tone: 'ok' };
    case 'tagged': return { text: '已进池', tone: 'ok' };
    case 'running': return { text: '处理中', tone: 'info' };
    case 'blocked': return { text: '受阻', tone: 'err' };
    case 'failed': return { text: '失败', tone: 'err' };
    case 'paused': return { text: '已暂停', tone: 'warn' };
    case 'waiting':
    case 'verified': return { text: '待打 tag', tone: 'warn' };
    case 'draft': return { text: '草稿', tone: 'gray' };
    default: return { text: '未发起', tone: 'gray' };
  }
}

// itemChecks 取这一版提交上的验收清单：清单按 commit 归属，别把别的提交的判定搬过来。
export function itemChecks(item, state) {
  if (!item || !state || !Array.isArray(state.checks) || !item.version) return [];
  return state.checks.filter((check) => check.commit === item.version);
}

// itemTest 取这一版提交的真跑测试结果。commit 必须对得上；
// 测试事实自带的 id 只在「和这一项无关」时否决——投影里的 id 可是多号合写，
// 严格相等会把同提交的测试证据误判成「没有证据」。
export function itemTest(item, state) {
  if (!item || !state || !state.test || !item.version) return null;
  const test = state.test;
  if (test.commit !== item.version) return null;
  if (test.id) {
    const ids = String(test.id).split(/[、,，\s]+/).filter(Boolean);
    if (ids.length && !ids.includes(item.id)) return null;
  }
  return test;
}

// itemTag 先认工作项自己记下的 tag（item.published / tagged 时投影会写），
// 再回退到提交线上挂在同一版提交的 tag。
export function itemTag(item, state) {
  if (!item) return '';
  if (item.tag) return item.tag;
  const commits = (state && state.commits) || [];
  const commit = commits.find((row) => row.no === item.version);
  return (commit && commit.tag) || '';
}

// badgesOf 给出卡片底部 1–3 个状态标签。顺序即优先级：
// tag > 验收数 > 测试数 > HEAD > 准入 > 当前节点。
// 文字不在这里截断：准入拒绝的理由常常是一整段，卡片样式会把它换行并限在两行内；
// 提前切掉半句会让「准入未过 · …」变成判不了的碎片。full 仅供 title 显示全文。
function badge(text, tone, full) {
  const trimmed = String(text || '').trim();
  return { text: trimmed, tone, full: full || '' };
}

export function badgesOf(item, state) {
  if (!item) return [];
  const out = [];
  const tag = itemTag(item, state);
  if (tag) out.push({ text: 'tag ' + tag, tone: 'ok' });

  const checks = itemChecks(item, state);
  if (checks.length) {
    const pass = checks.filter((check) => check.st === 'pass').length;
    out.push({ text: `验收 ${pass}/${checks.length}`, tone: pass === checks.length ? 'ok' : 'warn' });
  }

  const test = itemTest(item, state);
  if (test) {
    // 脚手架只能证明「编译与健康检查过了」，不能当业务验收，标签上必须说清楚。
    const scope = test.scope === 'scaffold' ? ' · 脚手架' : '';
    out.push({ text: `测试 ${test.pass}/${test.total}${scope}`, tone: test.pass === test.total ? 'ok' : 'err' });
  }

  if (item.version && !tag) out.push({ text: 'HEAD ' + item.version, tone: 'gray' });
  if (!out.length || out.length < 3) {
    const admit = item.admit;
    if (admit && admit.st === 'rejected') {
      // 卡片只写项数：「准入未过 · 3 项」。三段理由属判断依据，放详情里逐条展开；
      // 卡片上既切不出半句，也不塞三条全文。full 仍留全文供 title 悬停查看。
      const n = (admit.reasons || []).filter(Boolean).length;
      out.push(badge('准入未过' + (n ? ' · ' + n + ' 项' : ''), 'err', (admit.reasons || []).join('；')));
    } else if (admit && admit.st === 'admitted' && (admit.waivers || []).length) {
      out.push(badge('准入放行 · ' + admit.waivers.length + ' 项豁免', 'warn', admit.waivers.join('；')));
    }
  }
  if (item.run === 'running' && item.status && item.status.node) {
    out.push(badge(item.status.node, 'info'));
  }
  return out.slice(0, 3);
}

// executorOf 给出卡片上的执行者。投影里有负责人就用负责人；
// 没有负责人时退到「最后归因的 actor」：工作项上的 by 是建单/最近改动人。
export function executorOf(item) {
  if (!item) return '未指派';
  const owner = (item.status && item.status.responsible) || item.owner || '';
  if (owner && owner !== '—' && owner !== '未指派') return roleLabel(owner) || owner;
  if (item.by) return roleLabel(item.by) || item.by;
  return '未指派';
}

// avatarOf 取执行者首字，和原型里的圆形头像同一层次，不引外链头像。
export function avatarOf(name) {
  const text = String(name || '').trim();
  if (!text) return '?';
  return text.slice(0, 1).toUpperCase();
}

// relativeTime 给出卡片上的相对时间。投影的时间有两种写法：
//   - ISO（item.status.updatedAt，事实落账时间）；
//   - 「MM-DD HH:MM」（item.at，老投影的短格式）。
// 解析不了就原样返回，不拿当前时间冒充。
export function relativeTime(at, now = Date.now()) {
  const text = String(at || '').trim();
  if (!text || text === '判不了') return text || '—';
  let stamp = NaN;
  if (/^\d{4}-\d{2}-\d{2}T/.test(text)) {
    stamp = Date.parse(text);
  } else if (/^\d{2}-\d{2} \d{2}:\d{2}$/.test(text)) {
    const year = new Date(now).getFullYear();
    stamp = Date.parse(`${year}-${text.replace(' ', 'T')}:00`);
    // 跨年时「12-31」可能属于去年：晚于当前时间就按上一年算。
    if (Number.isFinite(stamp) && stamp > now + 24 * 3600 * 1000) stamp = Date.parse(`${year - 1}-${text.replace(' ', 'T')}:00`);
  }
  if (!Number.isFinite(stamp)) return text;
  const delta = now - stamp;
  if (delta < 60 * 1000) return '刚刚';
  if (delta < 3600 * 1000) return Math.floor(delta / 60000) + ' 分钟前';
  if (delta < 24 * 3600 * 1000) return Math.floor(delta / 3600000) + ' 小时前';
  if (delta < 7 * 24 * 3600 * 1000) return Math.floor(delta / 86400000) + ' 天前';
  return text;
}

// factLabel 把账本事实类型翻成一句人话。没登记的照原样显示类型名，不编造含义。
const FACT_LABELS = {
  'item.created': '建单',
  'item.updated': '更新元信息',
  'item.source': '绑定来源',
  'item.run.started': '发起执行',
  'item.step.done': '步骤完成',
  'item.waiting': '等待人工',
  'item.verified': '测试与构建完成',
  'item.published': '发布',
  'item.blocked': '受阻',
  'item.run.failed': '执行失败',
  'item.admitted': '准入放行',
  'item.admit.rejected': '准入被拒',
  'item.admit.inputs': '补准入输入',
  'item.spec-delivery': '规格交付',
  'tag.created': '打 tag',
  'commit.created': '原子提交',
  'test.run': '真跑测试',
  'build.succeeded': '构建产物',
  'deploy.succeeded': '部署',
  'check.defined': '定义验收清单',
  'check.decided': '验收判定',
  'annotation.added': '批注',
};

export function factLabel(type) {
  return FACT_LABELS[type] || type;
}

// factDetail 给事实补一句可核对的补充：标签、版本号、测试条数、受阻原因这类标量。
// 只显示事实里已经有的值，缺了就不写——不能拿空值装成「一切都好」。
export function factDetail(fact) {
  const payload = (fact && fact.payload) || {};
  const pick = (...keys) => {
    for (const key of keys) {
      const value = payload[key];
      if (value !== undefined && value !== null && value !== '' && !(Array.isArray(value) && !value.length)) return value;
    }
    return null;
  };
  const show = (value) => (Array.isArray(value) ? value.slice(0, 3).join('、') : String(value));
  switch (fact && fact.type) {
    case 'tag.created': {
      const tag = pick('tag');
      const commit = pick('commit');
      return tag ? show(tag) + (commit ? ' · ' + show(commit) : '') : '';
    }
    case 'commit.created':
    case 'build.succeeded':
    case 'deploy.succeeded': {
      const parts = [];
      const commit = pick('commit', 'no', 'tag');
      const digest = pick('digest');
      if (commit) parts.push(show(commit));
      if (digest) parts.push(String(digest).slice(0, 17) + '…');
      return parts.join(' · ');
    }
    case 'test.run': {
      const pass = pick('pass');
      const total = pick('total');
      if (pass === null || total === null) return '';
      return show(pass) + '/' + show(total) + (payload.scope === 'scaffold' ? '（脚手架）' : '');
    }
    case 'item.step.done': {
      const at = pick('at');
      return at ? show(at) : '';
    }
    case 'item.blocked':
    case 'item.run.failed':
    case 'item.admit.rejected': {
      const reasons = payload.reason || payload.reasons || payload.status;
      return reasons ? '· ' + (Array.isArray(reasons) ? show(reasons) : String(reasons)) : '';
    }
    case 'item.published': {
      const parts = [];
      const tag = pick('tag');
      const version = pick('version');
      if (version) parts.push(show(version));
      if (tag) parts.push(show(tag));
      return parts.join(' · ');
    }
    case 'item.created':
    case 'item.waiting':
    case 'item.verified':
    case 'item.run.started':
      return '';
    default: {
      const id = pick('id', 'tag', 'commit');
      return id ? show(id) : '';
    }
  }
}

// stepStateTone 把步骤状态映射成页面使用的强调色词。
export function stepStateTone(state) {
  switch (state) {
    case 'done': return 'ok';
    case 'doing': return 'info';
    case 'blocked': case 'stopped': return 'err';
    default: return 'gray';
  }
}

// admitReasons 给右侧详情用：拒绝理由逐条原样返回，由详情面板换行全文显示。
// 卡片只用 badgesOf 里的「准入未过 · N 项」，不重复塞理由正文。
export function admitReasons(item) {
  const admit = item && item.admit;
  if (!admit || admit.st !== 'rejected') return [];
  return (admit.reasons || []).filter(Boolean);
}

// admitWaivers 给详情用：准入放行时列出豁免项。
export function admitWaivers(item) {
  const admit = item && item.admit;
  if (!admit || admit.st !== 'admitted') return [];
  return (admit.waivers || []).filter(Boolean);
}
