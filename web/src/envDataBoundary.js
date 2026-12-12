// envDataBoundary.js —— 统一「验证环境（test）vs SIT 环境（SIT）」数据持久化与跨环境隔离边界文案与元信息。
//
// 优先采用后端预览运行态接口返回的 dataBoundary；当接口尚未返回或处于发布编排预览阶段时，
// 回退至同口径默认说明，确保验证页、构建预览区与发布编排页展示一致且高可读。

export const DEFAULT_DATA_BOUNDARIES = Object.freeze({
  test: Object.freeze({
    dataScope: 'test',
    envLabel: '验证环境（test）',
    storageBackend: '本机持久化目录（按单元与环境隔离）',
    preservesAcrossDeploy: true,
    isolatedFrom: 'SIT',
    stableOrigin: true,
    summary: '同单元验证环境换版本自动保留本机持久化数据与浏览器会话，但与 SIT 环境数据天然隔离。',
  }),
  SIT: Object.freeze({
    dataScope: 'SIT',
    envLabel: 'SIT 环境（SIT）',
    storageBackend: '独立持久化数据卷 / 数据库（含发版滚动快照）',
    preservesAcrossDeploy: true,
    isolatedFrom: 'test',
    stableOrigin: true,
    summary: 'SIT 环境运行于独立持久化数据卷/数据库，升级自动保留历史数据并留存滚动快照，不共享本地验证环境数据。',
  }),
});

export function normalizeDataScope(env) {
  const raw = String(env || '').trim();
  if (!raw) return 'test';
  const upper = raw.toUpperCase();
  if (upper === 'TEST') return 'test';
  if (upper === 'SIT') return 'SIT';
  return upper;
}

export function resolveDataBoundary({ env = 'test', boundary = null, origin = '', remoteProvider = '' } = {}) {
  const scope = normalizeDataScope(boundary?.dataScope || env);
  if (scope === 'test') {
    const base = DEFAULT_DATA_BOUNDARIES.test;
    return {
      scope: 'test',
      tone: 'test',
      badge: '验证环境（test）· 本地持久化',
      envLabel: boundary?.envLabel || base.envLabel,
      storageBackend: boundary?.storageBackend || base.storageBackend,
      preservesAcrossDeploy: boundary?.preservesAcrossDeploy ?? base.preservesAcrossDeploy,
      isolatedFrom: boundary?.isolatedFrom || base.isolatedFrom,
      stableOrigin: boundary?.stableOrigin ?? base.stableOrigin,
      isolationTag: '与 SIT 环境数据隔离',
      summary: boundary?.summary || base.summary,
      origin: String(origin || '').trim(),
    };
  }
  if (scope === 'SIT') {
    const base = DEFAULT_DATA_BOUNDARIES.SIT;
    const providerPrefix = remoteProvider === 'ssh'
      ? '远端 SIT · '
      : remoteProvider === 'gitlab'
        ? 'GitLab SIT · '
        : '';
    return {
      scope: 'SIT',
      tone: 'sit',
      badge: `${providerPrefix}SIT 环境（SIT）· 独立数据卷`,
      envLabel: boundary?.envLabel || base.envLabel,
      storageBackend: boundary?.storageBackend || base.storageBackend,
      preservesAcrossDeploy: boundary?.preservesAcrossDeploy ?? base.preservesAcrossDeploy,
      isolatedFrom: boundary?.isolatedFrom || base.isolatedFrom,
      stableOrigin: boundary?.stableOrigin ?? base.stableOrigin,
      isolationTag: '不共享本地验证数据',
      summary: boundary?.summary || base.summary,
      origin: String(origin || '').trim(),
    };
  }
  return {
    scope,
    tone: 'sit',
    badge: `${scope} 环境 · 独立存储`,
    envLabel: boundary?.envLabel || `${scope} 环境（${scope}）`,
    storageBackend: boundary?.storageBackend || '独立持久化数据卷 / 数据库',
    preservesAcrossDeploy: boundary?.preservesAcrossDeploy ?? true,
    isolatedFrom: boundary?.isolatedFrom || 'test',
    stableOrigin: boundary?.stableOrigin ?? true,
    isolationTag: '不共享本地验证数据',
    summary: boundary?.summary || `${scope} 环境运行于独立持久化存储，升级自动保留历史数据，不与本地验证环境（test）共享数据。`,
    origin: String(origin || '').trim(),
  };
}
