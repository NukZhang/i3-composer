<script setup>
import { computed, ref, watch } from 'vue';
import { S, toast } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import McpQuickstartModal from './McpQuickstartModal.vue';
import {
  buildMcpEnvironments,
  canManageTokens,
  canReadTokens,
  configSnippet,
  resolveDefaultMcpEnv,
  selectedMcpEnv,
  tokenLastProjectState,
  tokenPlainOnce,
  tokenRowState,
  tokenScopeState,
} from '../mcpAccess.js';

const canRead = computed(() => canReadTokens({ signed: S.roleSigned, role: S.role }));
const canManage = computed(() => canManageTokens({ signed: S.roleSigned, role: S.role, acts: S.acts }));

const info = ref(null);
const loading = ref(false);
const error = ref('');
const issuing = ref(false);
const revoking = ref('');
const newLabel = ref('');
const plain = ref(null); // 生成/轮换后那一次的明文，只活在这个组件里
const selectedEnvKey = ref('');
const envSelectedManually = ref(false);
const quickstartOpen = ref(false);

const environments = computed(() => buildMcpEnvironments(info.value || {}));
const currentEnv = computed(() => selectedMcpEnv(environments.value, selectedEnvKey.value));
const tokens = computed(() => (info.value && info.value.tokens) || []);
const snippet = computed(() =>
  configSnippet({
    endpoint: currentEnv.value && currentEnv.value.configured ? currentEnv.value.endpoint : '',
    token: plain.value ? plain.value.token : '',
  }),
);

function selectEnv(key) {
  selectedEnvKey.value = key;
  envSelectedManually.value = true;
}

async function load() {
  if (!canRead.value) {
    info.value = null;
    return;
  }
  loading.value = true;
  error.value = '';
  try {
    const res = await api.mcpAccess();
    info.value = res;
    if (!envSelectedManually.value) {
      const envs = buildMcpEnvironments(res || {});
      const loc = typeof window !== 'undefined' ? window.location : null;
      selectedEnvKey.value = resolveDefaultMcpEnv(envs, loc);
    }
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
    toast(j.rotated ? '已轮换，请立即复制新令牌' : '已生成，仅显示一次', 'ok');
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
  if (!window.confirm('吊销令牌「' + row.mask + '」' + labelPart + '？吊销后立即失效。')) return;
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
  if (!text) return;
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
      <span v-html="icon('plug')" /><h3>MCP 接入 · WorkBuddy</h3>
      <span class="spacer" />
      <div class="row wrap mcp-head-actions">
        <button
          type="button"
          class="btn small"
          title="在线查看或下载 WorkBuddy × Ginloop 快速开始指南"
          data-mcp-open-quickstart
          @click="quickstartOpen = true"
        ><span v-html="icon('eye', 11)" /> 快速开始指南</button>
        <a
          class="btn small"
          href="/api/integrations/mcp/skills.zip"
          download="i3-workbuddy-skills.zip"
          title="含全部 5 个 Skill：BRD / PRD / AT / 原型 / 整目录批量同步"
          data-mcp-download-skills
        ><span v-html="icon('doc', 11)" /> 下载 Skill 套件</a>
      </div>
    </div>

    <p v-if="loading && !info" class="small muted">正在加载…</p>
    <div v-else-if="error" class="honest" role="alert" data-mcp-error>
      <b>读不到 MCP 接入信息。</b>{{ error }}
      <button class="btn small" style="margin-left: 8px" @click="load">重试</button>
    </div>

    <template v-else-if="info">
      <div class="row wrap mcp-env-bar" data-mcp-env-bar>
        <span class="small muted">环境</span>
        <div class="mcp-env-group" role="group" aria-label="MCP 环境切换">
          <button
            v-for="env in environments"
            :key="env.key"
            type="button"
            class="btn small"
            :class="{ primary: currentEnv.key === env.key }"
            :aria-pressed="currentEnv.key === env.key"
            :data-mcp-env="env.key"
            @click="selectEnv(env.key)"
          >
            {{ env.label }}
          </button>
        </div>
        <span
          v-if="currentEnv.configured"
          class="mono small mcp-endpoint"
          data-mcp-endpoint
        >{{ currentEnv.endpoint }}</span>
        <span
          v-else
          class="tag t-warn"
          data-mcp-endpoint-pending
        >待定</span>
      </div>

      <table v-if="tokens.length" class="tb" data-mcp-tokens>
        <thead>
          <tr>
            <th style="width: 175px">令牌 / 备注</th>
            <th style="width: 145px">权限范围</th>
            <th style="width: 195px">最近推送</th>
            <th>状态</th>
            <th style="width: 140px">操作</th>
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
      <p v-else class="small muted" data-mcp-empty>暂无令牌。</p>

      <div class="row wrap" style="gap: 8px; align-items: center; margin-top: 10px">
        <input
          v-if="canManage"
          v-model="newLabel"
          maxlength="40"
          data-mcp-label
          placeholder="备注（可选，如：张三 · MacBook）"
          style="width: 240px"
        />
        <button class="btn small primary" :disabled="!canManage || issuing" data-mcp-issue @click="issue('')">
          {{ issuing ? '生成中…' : '生成令牌' }}
        </button>
        <span v-if="!canManage" class="small muted">仅 SA 可管理</span>
      </div>

      <div v-if="plain" class="honest mcp-plain" role="status" data-mcp-plain>
        <b>{{ plain.text }}</b>
        <div class="mono plain-token" style="margin-top: 6px">{{ plain.token }}</div>
        <div class="row wrap" style="gap: 8px; margin-top: 8px">
          <button class="btn small primary" @click="copy(plain.token)">复制令牌</button>
          <button class="btn small" @click="plain = null">收起</button>
        </div>
      </div>

      <div class="field mcp-snippet-wrap">
        <div class="row wrap mcp-snippet-head">
          <label style="margin: 0">WorkBuddy 配置</label>
          <span class="mono small muted">~/.workbuddy/mcp.json</span>
          <span class="spacer" />
          <button
            type="button"
            class="btn small"
            :disabled="!snippet"
            data-mcp-copy-snippet
            @click="copy(snippet)"
          >复制配置</button>
        </div>
        <pre v-if="snippet" class="mcp-snippet" data-mcp-snippet>{{ snippet }}</pre>
        <div v-else class="mcp-snippet-pending small muted" data-mcp-snippet-pending>生产环境地址待定</div>
      </div>
    </template>

    <McpQuickstartModal :open="quickstartOpen" @close="quickstartOpen = false" />
  </div>
</template>

<style scoped>
.mcp-head-actions {
  gap: 6px;
  align-items: center;
}
.mcp-head-actions a.btn {
  text-decoration: none;
}
.mcp-env-bar {
  gap: 8px;
  align-items: center;
  margin-bottom: 10px;
}
.mcp-env-group {
  display: inline-flex;
  gap: 4px;
}
.mcp-endpoint {
  color: var(--info);
  overflow-wrap: anywhere;
}
.mcp-plain {
  margin-top: 10px;
}
.plain-token {
  font-size: 13px;
  letter-spacing: 0.02em;
  word-break: break-all;
  user-select: all;
}
.mcp-snippet-wrap {
  margin-top: 12px;
  margin-bottom: 0;
}
.mcp-snippet-head {
  gap: 8px;
  align-items: center;
  margin-bottom: 6px;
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
.mcp-snippet-pending {
  padding: 12px;
  border: 1px dashed var(--line-g);
  border-radius: 8px;
  background: var(--bg-inset);
}
</style>
