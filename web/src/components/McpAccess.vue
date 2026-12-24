<script setup>
import { computed, ref, watch } from 'vue';
import { S, toast } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import {
  MCP_CLIENT_SETUP_NOTE,
  MCP_DIRECTION_NOTE,
  canManageTokens,
  canReadTokens,
  configSnippet,
  endpointState,
  tokenLastProjectState,
  tokenPlainOnce,
  tokenRowState,
  tokenScopeState,
} from '../mcpAccess.js';

// MCP 接入（Gitee #IL367H / #IL5Q0M）：WorkBuddy 在客户机上作为 MCP 客户端**出站**连到锦程。
//
// 四条口径写在页面上，不是写在注释里：
//   1. 方向是客户的 WorkBuddy 连过来，服务器不读客户机文件、不需要入向端口；
//   2. 默认签发平台级全项目令牌（无需先选项目，1 人 1 把覆盖全部已有项目，兼容存量单项目令牌）；
//   3. 令牌明文只在生成/轮换那一次显示，之后只有掩码；
//   4. 没配 I3_PUBLIC_URL 就写「未配置对外地址」并点名环境变量，不编一个地址。
const canRead = computed(() => canReadTokens({ signed: S.roleSigned, role: S.role }));
const canManage = computed(() => canManageTokens({ signed: S.roleSigned, role: S.role, acts: S.acts }));

const info = ref(null);
const loading = ref(false);
const error = ref('');
const issuing = ref(false);
const revoking = ref('');
const newLabel = ref('');
const plain = ref(null); // 生成/轮换后那一次的明文，只活在这个组件里

const endpoint = computed(() => endpointState(info.value || {}));
// 方向说明以服务端下发的口径为准（接口与页面同一句话）；老回执没有这个字段时回落本地常量。
const direction = computed(() => (info.value && info.value.integration) || MCP_DIRECTION_NOTE);
const tokens = computed(() => (info.value && info.value.tokens) || []);
const snippet = computed(() =>
  configSnippet({
    endpoint: info.value && info.value.endpoint,
    token: plain.value ? plain.value.token : '',
    mcpPath: info.value && info.value.mcpPath,
  }),
);

async function load() {
  if (!canRead.value) {
    info.value = null;
    return;
  }
  loading.value = true;
  error.value = '';
  try {
    info.value = await api.mcpAccess();
  } catch (e) {
    error.value = e.message;
  } finally {
    loading.value = false;
  }
}

async function issue(tokenId) {
  if (!canManage.value || issuing.value) return;
  issuing.value = true;
  plain.value = null;
  try {
    const body = tokenId
      ? { tokenId }
      : { scope: 'all', label: newLabel.value.trim() };
    const j = await api.issueMCPToken(body);
    plain.value = tokenPlainOnce(j);
    if (!tokenId) newLabel.value = '';
    toast(j.rotated ? '已轮换：旧令牌立即失效，新令牌只显示这一次' : '令牌只显示这一次，收起后只剩掩码', 'ok');
    await load();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    issuing.value = false;
  }
}

async function revoke(row) {
  if (!canManage.value || revoking.value) return;
  const labelPart = row.label ? `（${row.label}）` : '';
  if (!window.confirm('吊销令牌「' + row.mask + '」' + labelPart + '？吊销后该客户机立即连不上，需重新生成并更新 ~/.workbuddy/mcp.json。')) return;
  revoking.value = row.id;
  try {
    await api.revokeMCPToken(row.id);
    toast('已吊销', 'ok');
    if (plain.value) plain.value = null;
    await load();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    revoking.value = '';
  }
}

async function copy(text) {
  try {
    await navigator.clipboard.writeText(text);
    toast('已复制', 'ok');
  } catch {
    toast('复制失败，请手动选中复制', 'err');
  }
}

watch(canRead, load, { immediate: true });
</script>

<template>
  <div v-if="canRead" class="card" data-mcp-card>
    <div class="ch">
      <span v-html="icon('plug')" /><h3>MCP 接入 · WorkBuddy 出站连接</h3><span class="spacer" />
      <span class="small muted">平台级全项目令牌（1 人 1 把），只存摘要，可轮换可吊销</span>
    </div>

    <p class="small muted" data-mcp-direction>{{ direction }}</p>

    <p v-if="loading && !info" class="small muted">正在读取 MCP 接入信息…</p>
    <div v-else-if="error" class="honest" role="alert" data-mcp-error>
      <b>读不到 MCP 接入信息。</b>{{ error }}
      <button class="btn small" style="margin-left: 8px" @click="load">重新加载</button>
    </div>

    <template v-else-if="info">
      <div class="row wrap" style="gap: 8px; align-items: center; margin-bottom: 8px">
        <span class="small muted">服务端点</span>
        <!-- 三个互斥分支：缺地址只出告警标签；真实地址只出值；示例地址出值加提示标签。
             不要用 v-else 串在示例标签后面——v-else 只接紧邻的 v-if，会把真实地址也标成缺地址。 -->
        <span v-if="!endpoint.known" class="tag t-warn" data-mcp-endpoint-missing>{{ endpoint.text }}</span>
        <template v-else>
          <span class="mono small" data-mcp-endpoint style="color: var(--info); overflow-wrap: anywhere">{{ endpoint.text }}</span>
          <span v-if="endpoint.sample" class="tag t-warn" data-mcp-endpoint-sample>示例 / 本机地址</span>
        </template>
        <span class="small muted" data-mcp-endpoint-hint>{{ endpoint.hint }}</span>
      </div>
      <div class="small muted" style="margin-bottom: 8px">
        协议：MCP {{ (info.protocols || []).join(' / ') }}（JSON-RPC 2.0 over HTTP POST，无状态、不做 SSE 流式）
        · 鉴权：<span class="mono">Authorization: Bearer &lt;令牌&gt;</span>
        · 路径可由 <span class="mono">{{ info.mcpPathEnv || 'I3_MCP_PATH' }}</span> 覆盖（当前 <span class="mono">{{ info.mcpPath }}</span>）
      </div>

      <table v-if="tokens.length" class="tb" data-mcp-tokens>
        <thead>
          <tr>
            <th style="width: 175px">令牌 / 备注</th>
            <th style="width: 155px">权限范围</th>
            <th style="width: 195px">最近推送项目</th>
            <th>状态与记录</th>
            <th style="width: 150px">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in tokens" :key="row.id">
            <td>
              <div class="mono small">{{ row.mask }}</div>
              <div v-if="row.label" class="small muted" style="margin-top: 2px">{{ row.label }}</div>
            </td>
            <td>
              <span class="tag" :class="tokenScopeState(row).tone" data-mcp-row-scope>{{ tokenScopeState(row).label }}</span>
              <div v-if="!tokenScopeState(row).isAll" class="small muted" style="margin-top: 2px">{{ tokenScopeState(row).detail }}</div>
            </td>
            <td data-mcp-row-last-project>
              <div class="small" :style="tokenLastProjectState(row).stale ? 'color: var(--warn-2, var(--err-2))' : ''">
                {{ tokenLastProjectState(row).text }}
              </div>
              <div v-if="tokenLastProjectState(row).sub" class="small muted" style="margin-top: 2px">
                {{ tokenLastProjectState(row).sub }}
              </div>
            </td>
            <td>
              <span class="tag" :class="tokenRowState(row).tone">{{ tokenRowState(row).label }}</span>
              <div class="small muted" style="margin-top: 2px">{{ tokenRowState(row).detail }}</div>
            </td>
            <td>
              <div class="row wrap" style="gap: 4px">
                <button v-if="!row.revoked" class="btn small" :disabled="!canManage || issuing || !!revoking" @click="issue(row.id)">轮换</button>
                <button v-if="!row.revoked" class="btn small" :disabled="!canManage || !!revoking" @click="revoke(row)">吊销</button>
                <span v-if="row.revoked" class="small muted">已失效</span>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
      <p v-else class="small muted" data-mcp-empty>还没有 MCP 访问令牌。{{ canManage ? '生成一把平台级全项目令牌后即可在 WorkBuddy 里推送所有已有项目。' : '需要 SA 生成。' }}</p>

      <div class="row wrap" style="gap: 8px; align-items: center; margin-top: 8px">
        <input
          v-if="canManage"
          v-model="newLabel"
          maxlength="40"
          data-mcp-label
          placeholder="备注 / 使用人（可选，如：张三 · MacBook）"
          style="width: 260px"
        />
        <button class="btn small primary" :disabled="!canManage || issuing" data-mcp-issue @click="issue('')">
          {{ issuing ? '生成中…' : '生成 MCP 访问令牌' }}
        </button>
        <span v-if="!canManage" class="small muted">生成 / 轮换 / 吊销只对 SA 开放（需要签名会话与配置权限）。</span>
        <span v-else class="small muted">默认签发全项目令牌，明文只在生成那一刻出现一次。</span>
      </div>

      <!-- 明文只出现一次：生成/轮换之后在页面顶部亮出，关掉就只剩掩码。 -->
      <div v-if="plain" class="honest mcp-plain" role="status" data-mcp-plain>
        <b>{{ plain.text }}</b>
        <div class="mono plain-token" style="margin-top: 6px">{{ plain.token }}</div>
        <div class="plain-hint" style="margin-top: 4px">{{ plain.hint }}</div>
        <div class="row wrap" style="gap: 8px; margin-top: 6px">
          <button class="btn small primary" @click="copy(plain.token)">复制令牌</button>
          <button class="btn small" @click="plain = null">我已保存，收起</button>
        </div>
      </div>

      <div class="field" style="margin-top: 10px">
        <label>WorkBuddy 配置片段（粘进客户机 <span class="mono">~/.workbuddy/mcp.json</span> 的 <span class="mono">mcpServers</span>；项目级/插件级才用 <span class="mono">.mcp.json</span>）</label>
        <pre class="mcp-snippet" data-mcp-snippet>{{ snippet }}</pre>
        <div class="row wrap" style="gap: 8px; margin-top: 6px">
          <button class="btn small" @click="copy(snippet)">复制片段</button>
          <span class="small muted">未给出明文时片段里是 <span class="mono">&lt;MCP 访问令牌&gt;</span> 占位符：请把刚生成的那把粘进去。</span>
        </div>
        <p class="small muted" style="margin: 6px 0 0" data-mcp-setup-note>{{ MCP_CLIENT_SETUP_NOTE }}</p>
      </div>

      <div class="small muted" style="margin-top: 8px" data-mcp-scope>
        默认签发平台级全项目令牌（1 人 1 把覆盖所有已有项目，兼容历史单项目令牌）。首次在 WorkBuddy 中推送未指定项目时，会先列出锦程已有项目供您选择；推送成功后自动记住该项目，后续未指定项目将直接沿用上次项目落草稿，并在回执中醒目展示目标项目名称（不自动新建项目，新项目请先在锦程工作台创建）。令牌吊销后立即失效，客户端会收到 401，
        需要在这里重新生成并更新客户机的 <span class="mono">~/.workbuddy/mcp.json</span>。
        工具：<span class="mono">list_projects</span> / <span class="mono">list_brd_versions</span> /
        <span class="mono">get_brd_version</span> / <span class="mono">get_brd_template</span> /
        <span class="mono">check_brd_template</span> / <span class="mono">submit_brd_draft</span>（只落草稿，不自动确认）。
      </div>
    </template>
  </div>
</template>

<style scoped>
.mcp-plain {
  margin-top: 10px;
}
/* 明文要能逐字核对：加大字号与字距，按整串折行而不是任意断字。 */
.plain-token {
  font-size: 13px;
  letter-spacing: 0.02em;
  word-break: break-all;
  user-select: all;
}
.plain-hint {
  color: var(--tx-4);
  font-size: 12px;
  line-height: 1.5;
}
.mcp-snippet {
  margin: 0;
  padding: 10px 12px;
  border: 1px solid var(--line-g);
  border-radius: 8px;
  background: var(--bg-inset);
  font-family: var(--mono, ui-monospace, SFMono-Regular, Menlo, monospace);
  font-size: 12px;
  line-height: 1.5;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
</style>