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
    return { known: true, text: endpoint, hint: `MCP 端点路径：${path}` };
  }
  return {
    known: false,
    text: '未配置对外地址',
    hint: `请在服务器上设置环境变量 ${publicUrlEnv || 'I3_PUBLIC_URL'}（如 https://i3.example.com），` +
      `之后这里会给出完整端点 ${path}。`,
  };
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

// tokenPlainOnce 是一次生成/轮换之后的提示：明文只出现这一次。
export function tokenPlainOnce(result) {
  if (!result || !result.token) return null;
  return {
    token: result.token,
    mask: result.mask || '****',
    text: result.rotated
      ? `已轮换：新令牌只显示这一次，旧令牌立即失效。掩码 ${result.mask || '****'}`
      : `已生成：令牌只显示这一次，收起后只保留掩码 ${result.mask || '****'}`,
  };
}

// mcpDirectionNote 是页面上一句不能省的话：方向是哪一头发起。
export const MCP_DIRECTION_NOTE =
  'WorkBuddy 主动连到锦程：客户机上的 WorkBuddy 作为 MCP 客户端出站访问锦程的 MCP 端点，' +
  '服务器不读客户机文件、不要求客户机开入向端口；需客户机与服务器网络可达。';

// configSnippet 给出可直接粘进 WorkBuddy ~/.workbuddy/.mcp.json 的片段。
// token 为空时用占位符——页面不应在「已经看不到明文」的时候假装能给出完整配置。
export function configSnippet({ endpoint, token, mcpPath } = {}) {
  // 没配对外地址时不给任何带 scheme 的地址（连 https:// 都不写）：
  // 写了就会有人直接粘进 .mcp.json，然后在客户机上得到一个连不上的端点。
  const url = endpoint || `<配置 I3_PUBLIC_URL 后的域名>${mcpPath || '/mcp'}`;
  const auth = token ? `Bearer ${token}` : 'Bearer <MCP 访问令牌>';
  return JSON.stringify(
    {
      mcpServers: {
        jincheng: {
          type: 'http',
          url,
          headers: [{ name: 'Authorization', value: auth }],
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