// MCP 接入（Gitee #IL367H）的展示层纯函数。
//
// 口径只钉三件，不启浏览器：
//   - 没配 I3_PUBLIC_URL 时显示「未配置对外地址」并点名环境变量，不编一个地址；
//   - 令牌明文只在生成/轮换那一次显示，之后列表里只显示掩码；
//   - 文案必须写清「WorkBuddy 主动连到锦程」——方向反了，人会去服务器上找 WorkBuddy 目录。

// endpointState 把服务端给的端点归一成 { known, text, hint }。
// known=false 就是「未配置对外地址」：不能拿 window.location 或 host 拼一个出来。
export function endpointState({ endpoint, publicUrl, publicUrlEnv, mcpPath } = {}) {
  const path = mcpPath || '/mcp';
  if (endpoint) {
    // 端点是部署方配的 I3_PUBLIC_URL 拼出来的，页面照实显示。若它落在 example.com /
    // example.org / 本机回环这类「一看就不是生产地址」的域上，另标一句：否则
    // 人会把示例地址当成可用端点照抄进 ~/.workbuddy/mcp.json，客户机上只会连不上。
    const sample = isSampleEndpoint(endpoint);
    return {
      known: true,
      sample,
      text: endpoint,
      // 路径提示在任何情况下都给：它是部署方核对 I3_MCP_PATH 的唯一依据。
      hint: sample
        ? `MCP 端点路径：${path}。这是示例/本机地址（当前 I3_PUBLIC_URL=${publicUrl || endpoint}），` +
          `不能直接给客户机用；请把它换成客户机真正能访问到的对外地址。`
        : `MCP 端点路径：${path}`,
    };
  }
  return {
    known: false,
    text: '未配置对外地址',
    hint: `请在服务器上设置环境变量 ${publicUrlEnv || 'I3_PUBLIC_URL'}（如 https://i3.example.com），` +
      `之后这里会给出完整端点 ${path}。`,
  };
}

// isSampleEndpoint 判断一个端点是不是「一看就不是生产地址」：示例域与本机回环。
// 只用于加一句提醒，不改显示的值——值就是部署方配的，页面没有资格自己换一个。
export function isSampleEndpoint(endpoint) {
  let host = '';
  try {
    host = new URL(String(endpoint)).hostname.toLowerCase();
  } catch {
    return false;
  }
  if (!host) return false;
  return host === 'example.com' || host.endsWith('.example.com') ||
    host === 'example.org' || host.endsWith('.example.org') ||
    host === 'localhost' || host === '127.0.0.1' || host === '::1' || host === '[::1]';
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

// tokenLastProjectState 展示全项目令牌的最近推送项目（A 方案默认目标）或单项目固定绑定目标。
export function tokenLastProjectState(token) {
  if (!token) return { text: '—', sub: '', stale: false };
  const isAll = token.scope === 'all' || (!token.scope && !token.proj);
  if (!isAll) {
    const projLabel = token.projName || token.proj || '—';
    return {
      text: `固定：${projLabel}`,
      sub: token.projArchived ? '绑定项目已归档' : '存量单项目绑定',
      stale: !!token.projArchived,
    };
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
  return {
    text: name,
    sub: token.lastPushedAt ? `最近推送：${token.lastPushedAt}` : '下次未指定项目时自动沿用',
    stale: false,
  };
}

// tokenPlainOnce 是一次生成/轮换之后的提示：明文只出现这一次。
//
// O 与 0、I 与 l 在等宽字体下几乎一样，人工把令牌抄进 ~/.workbuddy/mcp.json 时容易错一位。
// 提示里直接点名「复制」而不是「照着抄」——错了只会得到 401，很难看出是抄错还是吊销。
export function tokenPlainOnce(result) {
  if (!result || !result.token) return null;
  return {
    token: result.token,
    mask: result.mask || '****',
    text: result.rotated
      ? `已轮换：新令牌只显示这一次，旧令牌立即失效。掩码 ${result.mask || '****'}`
      : `已生成：令牌只显示这一次，收起后只保留掩码 ${result.mask || '****'}`,
    hint: '请用「复制令牌」粘贴到客户机，不要照着屏幕抄：O/0、I/l 肉眼难以区分，抄错一位只会得到 401。',
  };
}

// mcpDirectionNote 是页面上一句不能省的话：方向是哪一头发起。
export const MCP_DIRECTION_NOTE =
  'WorkBuddy 主动连到锦程：客户机上的 WorkBuddy 作为 MCP 客户端出站访问锦程的 MCP 端点；' +
  '默认签发平台级全项目令牌（1 人 1 把覆盖所有已有项目，兼容历史单项目令牌），' +
  '服务器不读客户机文件、不要求客户机开入向端口；需客户机与服务器网络可达。';

// MCP_CLIENT_SETUP_NOTE 说明 WorkBuddy 桌面端实际配置文件路径与首次「信任」授权步骤。
export const MCP_CLIENT_SETUP_NOTE =
  'WorkBuddy 桌面端用户级配置路径为 ~/.workbuddy/mcp.json（无前导点；项目级或插件级才使用 .mcp.json）。' +
  '首次添加该自定义 MCP 连接器后，需在 WorkBuddy「连接器 → 自定义连接器 → MCP 服务管理」界面点击「信任」确认才会启用工具。';

// configSnippet 给出可直接粘进 WorkBuddy ~/.workbuddy/mcp.json 的片段。
// token 为空时用占位符——页面不应在「已经看不到明文」的时候假装能给出完整配置。
export function configSnippet({ endpoint, token, mcpPath } = {}) {
  // 没配对外地址时不给任何带 scheme 的地址（连 https:// 都不写）：
  // 写了就会有人直接粘进 ~/.workbuddy/mcp.json，然后在客户机上得到一个连不上的端点。
  const url = endpoint || `<配置 I3_PUBLIC_URL 后的域名>${mcpPath || '/mcp'}`;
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