// MCP 接入（Gitee #IL367H / #IL5Q0M / #IL5RGN / #IL5XXG）的展示层纯函数。
//
// 核心口径：
//   - 默认提供本地、测试环境、生产环境三套端点预设（生产环境未配置时显示「待定」）；
//   - 按当前浏览器访问地址智能选中默认环境；
//   - 令牌明文只在生成/轮换那一次显示，之后列表里只有掩码；
//   - 快速开始指南与后端 /api/integrations/mcp/quickstart 同源，支持在线阅读与一键下载。
import { md2html } from './md.js';

export const MCP_QUICKSTART_PATH = '/api/integrations/mcp/quickstart';
export const MCP_QUICKSTART_FILENAME = 'jincheng-workbuddy-quickstart.md';

export const DEFAULT_MCP_LOCAL_BASE_URL = 'http://127.0.0.1:8080';
export const DEFAULT_MCP_TEST_BASE_URL = 'http://58.87.67.254:8080';

export const DEFAULT_MCP_ENVIRONMENTS = [
  { key: 'local', label: '本地', baseUrl: DEFAULT_MCP_LOCAL_BASE_URL },
  { key: 'test', label: '测试环境', baseUrl: DEFAULT_MCP_TEST_BASE_URL },
  { key: 'prod', label: '生产环境', baseUrl: '' },
];

function trimTrailingSlash(url) {
  return String(url || '').trim().replace(/\/+$/, '');
}

function parseHostname(raw) {
  const s = String(raw || '').trim();
  if (!s) return '';
  try {
    return new URL(s).hostname.toLowerCase();
  } catch {
    return '';
  }
}

function parseOrigin(raw) {
  const s = String(raw || '').trim();
  if (!s) return '';
  try {
    return new URL(s).origin.toLowerCase();
  } catch {
    return '';
  }
}

function isLocalHost(host) {
  return host === '127.0.0.1' || host === 'localhost' || host === '::1' || host === '[::1]';
}

function isTestHost(host) {
  return host === '58.87.67.254';
}

function isLocalOrTestURL(raw) {
  const base = trimTrailingSlash(raw);
  if (!base) return false;
  if (
    base.toLowerCase() === DEFAULT_MCP_LOCAL_BASE_URL ||
    base.toLowerCase() === DEFAULT_MCP_TEST_BASE_URL
  ) {
    return true;
  }
  const host = parseHostname(base);
  return isLocalHost(host) || isTestHost(host);
}

// buildMcpEnvironments 归一服务端或兜底的分环境端点列表（本地 / 测试环境 / 生产环境）。
export function buildMcpEnvironments({ environments, endpoint, publicUrl, mcpPath } = {}) {
  const path = mcpPath || '/mcp';
  if (Array.isArray(environments) && environments.length) {
    return environments.map((env) => {
      const baseUrl = trimTrailingSlash(env.baseUrl);
      const ep = String(env.endpoint || (baseUrl ? baseUrl + path : '')).trim();
      const configured = Boolean(env.configured && ep);
      return {
        key: String(env.key || ''),
        label: String(env.label || env.key || ''),
        baseUrl: configured ? baseUrl : '',
        endpoint: configured ? ep : '',
        configured,
      };
    });
  }

  let prodBase = trimTrailingSlash(publicUrl);
  if (!prodBase && endpoint) {
    const rawEp = trimTrailingSlash(endpoint);
    prodBase = rawEp.endsWith(path) ? trimTrailingSlash(rawEp.slice(0, -path.length)) : rawEp;
  }
  const prodConfigured = Boolean(prodBase) && !isLocalOrTestURL(prodBase);

  return [
    {
      key: 'local',
      label: '本地',
      baseUrl: DEFAULT_MCP_LOCAL_BASE_URL,
      endpoint: DEFAULT_MCP_LOCAL_BASE_URL + path,
      configured: true,
    },
    {
      key: 'test',
      label: '测试环境',
      baseUrl: DEFAULT_MCP_TEST_BASE_URL,
      endpoint: DEFAULT_MCP_TEST_BASE_URL + path,
      configured: true,
    },
    {
      key: 'prod',
      label: '生产环境',
      baseUrl: prodConfigured ? prodBase : '',
      endpoint: prodConfigured ? prodBase + path : '',
      configured: prodConfigured,
    },
  ];
}

// resolveDefaultMcpEnv 按当前浏览器地址智能决定默认选中的环境：
// 127.0.0.1 / localhost → local；58.87.67.254 → test；命中服务端生产地址 → prod；其余默认 local。
export function resolveDefaultMcpEnv(environments, loc) {
  const envs = Array.isArray(environments) && environments.length
    ? environments
    : buildMcpEnvironments();
  let hostname = '';
  let origin = '';
  if (typeof loc === 'string') {
    hostname = parseHostname(loc);
    origin = parseOrigin(loc);
  } else if (loc && typeof loc === 'object') {
    hostname = String(loc.hostname || '').trim().toLowerCase();
    origin = trimTrailingSlash(loc.origin).toLowerCase();
    if (!hostname && origin) hostname = parseHostname(origin);
  }

  if (isLocalHost(hostname)) return 'local';
  if (isTestHost(hostname)) return 'test';

  const prod = envs.find((e) => e.key === 'prod');
  if (prod && prod.configured && prod.baseUrl) {
    const prodOrigin = parseOrigin(prod.baseUrl);
    const prodHost = parseHostname(prod.baseUrl);
    if ((origin && prodOrigin && origin === prodOrigin) || (hostname && prodHost && hostname === prodHost)) {
      return 'prod';
    }
  }
  return 'local';
}

// selectedMcpEnv 取当前选中的环境对象，缺省回落到第一个可用环境（本地）。
export function selectedMcpEnv(environments, envKey) {
  const envs = Array.isArray(environments) && environments.length
    ? environments
    : buildMcpEnvironments();
  return envs.find((e) => e.key === envKey) || envs[0];
}

// tokenRowState 是一把令牌在列表里的状态：有效 / 已吊销，拖尾是签发人与时间。
export function tokenRowState(token) {
  if (!token) return { tone: 't-gray', label: '判不了', detail: '' };
  if (token.revoked) {
    return {
      tone: 't-err',
      label: '已吊销',
      detail: `吊销：${token.revokedBy || '—'} · ${token.revokedAt || '—'}`,
    };
  }
  return { tone: 't-ok', label: '有效', detail: `签发：${token.by || '—'} · ${token.at || '—'}` };
}

// tokenScopeState 归一令牌权限范围展示：平台级全项目 vs 存量单项目。
export function tokenScopeState(token) {
  if (!token) return { tone: 't-gray', label: '判不了', detail: '', isAll: false };
  const isAll = token.scope === 'all' || (!token.scope && !token.proj);
  if (isAll) {
    return { tone: 't-info', label: '全项目', detail: '全部已有活跃项目', isAll: true };
  }
  const projLabel = token.projName || token.proj || '未指定项目';
  const suffix = token.projArchived ? '（已归档）' : '';
  return {
    tone: 't-gray',
    label: '单项目',
    detail: projLabel + suffix,
    isAll: false,
  };
}

function formatArtifactLabel(raw) {
  const s = String(raw || '').trim().toLowerCase();
  if (s === 'prd') return 'PRD';
  if (s === 'at') return 'AT';
  if (s === 'brd') return 'BRD';
  if (s === 'proto' || s === 'prototype') return '原型';
  return '';
}

function formatLastUnitSub(token) {
  if (!token || !token.lastUnit) return null;
  const unitLabel = token.lastUnitName || token.lastUnit;
  const artLabel = formatArtifactLabel(token.lastArtifact);
  const prefix = artLabel && artLabel !== 'BRD' ? `${artLabel} · ` : '';
  if (token.lastUnitValid === false) {
    return { text: `${prefix}${unitLabel}（已移除）`, stale: true };
  }
  const timePart = token.lastPushedAt ? ` · ${token.lastPushedAt}` : '';
  return { text: `${prefix}${unitLabel}${timePart}`, stale: false };
}

// tokenLastProjectState 展示全项目令牌的最近推送项目/单元或单项目固定绑定目标。
export function tokenLastProjectState(token) {
  if (!token) return { text: '—', sub: '', stale: false };
  const isAll = token.scope === 'all' || (!token.scope && !token.proj);
  const unitSub = formatLastUnitSub(token);
  if (!isAll) {
    const projLabel = token.projName || token.proj || '—';
    if (token.projArchived) {
      return { text: `固定：${projLabel}`, sub: '绑定项目已归档', stale: true };
    }
    if (unitSub) {
      return { text: `固定：${projLabel}`, sub: unitSub.text, stale: unitSub.stale };
    }
    return { text: `固定：${projLabel}`, sub: '存量单项目绑定', stale: false };
  }
  if (!token.lastProject) {
    return { text: '未推送', sub: '首次推送将引导选择项目', stale: false };
  }
  const name = token.lastProjectName || token.lastProject;
  if (token.lastProjectValid === false || token.lastProjectArchived) {
    return {
      text: `${name}（已失效）`,
      sub: '原项目已归档或不存在，下次需重选',
      stale: true,
    };
  }
  if (unitSub && formatArtifactLabel(token.lastArtifact) !== 'BRD') {
    return {
      text: name,
      sub: unitSub.text,
      stale: unitSub.stale,
    };
  }
  return {
    text: name,
    sub: token.lastPushedAt ? `最近推送：${token.lastPushedAt}` : '下次未指定项目时自动沿用',
    stale: false,
  };
}

// tokenPlainOnce 是一次生成/轮换之后的极简提示：明文只出现这一次。
export function tokenPlainOnce(result) {
  if (!result || !result.token) return null;
  return {
    token: result.token,
    mask: result.mask || '****',
    text: result.rotated
      ? '已轮换（旧令牌立即失效）· 仅显示一次，请立即复制'
      : '仅显示一次，请立即复制',
  };
}

// configSnippet 给出可直接粘进 WorkBuddy ~/.workbuddy/mcp.json 的片段。
// 未配置地址（如生产环境待定）时返回空串，避免用户误复制无效占位符。
export function configSnippet({ endpoint, token } = {}) {
  const url = String(endpoint || '').trim();
  if (!url) return '';
  const auth = token ? `Bearer ${token}` : 'Bearer <MCP 访问令牌>';
  return JSON.stringify(
    {
      mcpServers: {
        jincheng: {
          type: 'http',
          url,
          // WorkBuddy 运行时（hasStaticAuthorization / StreamableHTTPClientTransport）要求键值对象格式。
          headers: { Authorization: auth },
        },
      },
    },
    null,
    2,
  );
}

// canManageTokens：生成/轮换/吊销是平台配置，与连接器登记同一权限口径。
export function canManageTokens({ signed, role, acts } = {}) {
  return !!signed && role === 'SA' && (acts || []).includes('config');
}

// canReadTokens：PA / SA 可读（PA 建项目时要确认接没接）。
export function canReadTokens({ signed, role } = {}) {
  return !!signed && (role === 'PA' || role === 'SA');
}

// mcpQuickstartUrl 构造快速开始指南查看或下载 URL。
export function mcpQuickstartUrl({ download = false } = {}) {
  return download ? `${MCP_QUICKSTART_PATH}?download=1` : MCP_QUICKSTART_PATH;
}

// mcpQuickstartDownloadUrl 返回带附件下载参数的指南下载地址。
export function mcpQuickstartDownloadUrl() {
  return mcpQuickstartUrl({ download: true });
}

// fetchMcpQuickstart 拉取同源快速开始指南 Markdown 原文。
export async function fetchMcpQuickstart({ signal, fetchImpl } = {}) {
  const fn = fetchImpl || fetch;
  const res = await fn(mcpQuickstartUrl(), { signal, cache: 'no-store' });
  const text = await res.text();
  if (!res.ok) {
    let msg = '';
    try {
      const parsed = JSON.parse(text);
      msg = parsed && parsed.error ? String(parsed.error) : '';
    } catch {
      msg = '';
    }
    throw new Error(msg || `读取快速开始指南失败（HTTP ${res.status}）`);
  }
  return text;
}

// renderQuickstartMarkdown 将快速开始指南 Markdown 安全渲染为弹窗 HTML。
export function renderQuickstartMarkdown(markdown) {
  return md2html(markdown);
}
