<script setup>
import { computed, onMounted, ref } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import GitCredentials from '../components/GitCredentials.vue';
import McpAccess from '../components/McpAccess.vue';
import { api } from '../api.js';
import { S, toast } from '../store.js';
import { icon } from '../icons.js';

const can = (a) => (S.acts || []).includes(a);

const runtimes = ref(null);
const runtimesLoading = ref(true);
const runtimesError = ref('');
let abortCtrl = null;

// 通用连接器（Gitee #IL2RJ7）：真实登记 + 真实列表，替换原来那张写死的演示清单。
//
// 三条口径写在页面上，不是写在注释里：
//   1. 凭据只存引用，页面只显示掩码，永不回显明文；
//   2. 每个连接器都标接入状态，「已登记」不等于「已接通」；
//   3. 没登记时显示空态与契约，不留半截按钮，也不把演示数据当真实连接。
const canReadConnectors = computed(() => S.roleSigned && (S.role === 'PA' || S.role === 'SA'));
const canConfigConnectors = computed(() => canReadConnectors.value && can('config') && S.role === 'SA');
const connectors = ref([]);
const connectorContract = ref(null);
const workbuddy = ref(null);
const connectorsLoading = ref(false);
const connectorsError = ref('');
const connectorFormOpen = ref(false);
const connectorEditing = ref('');
const connectorSaving = ref(false);
const connectorTesting = ref('');
const connectorDisabling = ref('');
const connectorForm = ref(emptyConnectorForm());

const TYPE_LABEL = { workbuddy: 'WorkBuddy', http: '通用 HTTP' };
const CAP_ORDER = ['brd.read', 'issues.read', 'status.write'];

function emptyConnectorForm() {
  return { name: '', type: 'workbuddy', baseUrl: '', token: '', capabilities: ['brd.read'], pullPath: '', testPath: '' };
}

function typeLabel(type) {
  return TYPE_LABEL[type] || type || '—';
}

// capMeta 读服务端下发的接入状态：写死的「已实现 / 未接入」只在服务端一处。
function capMeta(id) {
  const row = (connectorContract.value?.capabilities || []).find((c) => c.id === id);
  return { implemented: row?.status === 'implemented', note: row?.note || '', label: row?.label || id };
}

function healthMeta(row) {
  const h = row.health || {};
  if (!h.lastTestAt) return { tone: 't-gray', text: '未测试' };
  return h.lastTestOk
    ? { tone: 't-ok', text: '成功 ' + h.lastSuccessAt }
    : { tone: 't-err', text: '失败 ' + h.lastFailureAt };
}

function healthTitle(row) {
  const h = row.health || {};
  const parts = [];
  if (h.lastSuccessAt) parts.push('最近成功：' + h.lastSuccessAt);
  if (h.lastFailureAt) parts.push('最近失败：' + h.lastFailureAt);
  if (h.lastError) parts.push('原因：' + h.lastError);
  return parts.join('\n');
}

async function loadConnectors() {
  if (!canReadConnectors.value) return;
  connectorsLoading.value = true;
  connectorsError.value = '';
  try {
    const j = await api.connectors();
    connectors.value = j.connectors || [];
    connectorContract.value = j.contract || null;
    workbuddy.value = j.workbuddy || null;
  } catch (e) {
    connectorsError.value = e.message;
  } finally {
    connectorsLoading.value = false;
  }
}

function startConnectorCreate() {
  if (!canConfigConnectors.value) return;
  connectorEditing.value = '';
  connectorForm.value = emptyConnectorForm();
  connectorFormOpen.value = true;
}

function startConnectorEdit(row) {
  if (!canConfigConnectors.value || row.disabled) return;
  connectorEditing.value = row.id;
  connectorForm.value = {
    name: row.name,
    type: row.type,
    baseUrl: row.baseUrl,
    token: '', // 明文不回显：留空表示沿用原凭据。
    capabilities: row.capabilities?.length ? [...row.capabilities] : ['brd.read'],
    pullPath: row.pullPath || '',
    testPath: row.testPath || '',
  };
  connectorFormOpen.value = true;
}

function cancelConnectorForm() {
  connectorFormOpen.value = false;
  connectorEditing.value = '';
  connectorForm.value = emptyConnectorForm();
}

function toggleCapability(id) {
  const caps = connectorForm.value.capabilities;
  const i = caps.indexOf(id);
  if (i >= 0) caps.splice(i, 1);
  else caps.push(id);
}

async function saveConnector() {
  if (!canConfigConnectors.value || connectorSaving.value) return;
  if (!connectorForm.value.name.trim() || !connectorForm.value.baseUrl.trim()) {
    toast('请填写名称与 Base URL', 'err');
    return;
  }
  if (!connectorEditing.value && !connectorForm.value.token.trim()) {
    toast('首次登记需要填写凭据；只存密文，页面不回显', 'err');
    return;
  }
  connectorSaving.value = true;
  try {
    const body = {
      name: connectorForm.value.name.trim(),
      type: connectorForm.value.type,
      baseUrl: connectorForm.value.baseUrl.trim(),
      capabilities: [...connectorForm.value.capabilities],
      pullPath: connectorForm.value.pullPath.trim(),
      testPath: connectorForm.value.testPath.trim(),
    };
    // 空 token 不发字段：编辑时表示沿用原凭据，而不是把它清空。
    if (connectorForm.value.token.trim()) body.token = connectorForm.value.token.trim();
    if (connectorEditing.value) await api.updateConnector(connectorEditing.value, body);
    else await api.registerConnector(body);
    toast(connectorEditing.value ? '连接器已更新' : '连接器已登记（凭据加密保存，不回显明文）', 'ok');
    cancelConnectorForm();
    await loadConnectors();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    connectorSaving.value = false;
  }
}

async function testConnector(row) {
  if (!canConfigConnectors.value || connectorTesting.value) return;
  connectorTesting.value = row.id;
  try {
    const j = await api.testConnector(row.id);
    // 失败原因是服务端原文（HTTP 状态、网络错误），不在这里改写成「未知错误」。
    toast(j.ok ? '连通性检查成功（' + (j.path || '/') + '）' : '连通性检查失败：' + (j.error || '未给出原因'), j.ok ? 'ok' : 'err');
    await loadConnectors();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    connectorTesting.value = '';
  }
}

async function disableConnector(row) {
  if (!canConfigConnectors.value || connectorDisabling.value) return;
  if (!window.confirm('停用连接器「' + row.name + '」？停用后不能再编辑或拉取，登记与历史保留。')) return;
  connectorDisabling.value = row.id;
  try {
    await api.disableConnector(row.id);
    toast('已停用', 'ok');
    await loadConnectors();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    connectorDisabling.value = '';
  }
}

function statusTagClass(status) {
  if (status === 'enabled') return 't-ok';
  if (status === 'partial') return 't-warn';
  if (status === 'unavailable') return 't-err';
  return 't-gray';
}

function driverBadgeText(d) {
  if (!d.ready) return `${d.label} · 未缓存`;
  if (d.mode === 'builtin') return `${d.label} · 内置`;
  return d.version ? `${d.label} · ${d.version}` : `${d.label} · 就绪`;
}

function daprSummary(ds) {
  if (!ds) return { cls: 't-gray', text: '判不了' };
  if (!ds.daprChecked) return { cls: 't-gray', text: '未配置 Dapr' };
  return ds.daprHttpReady
    ? { cls: 't-ok', text: 'Dapr Sidecar 已连通' }
    : { cls: 't-warn', text: 'Dapr Sidecar 未连通' };
}

function sitStoreText(ds) {
  if (!ds) return '未探测';
  if (ds.sshSitDataStore) return `SIT 存储：${ds.sshSitDataStore}`;
  if (ds.sshSitConfigured) return 'SIT 存储：未显式指定（沿用远端默认）';
  return 'SSH SIT：未配置';
}

async function loadRuntimes() {
  if (abortCtrl) abortCtrl.abort();
  abortCtrl = new AbortController();
  runtimesLoading.value = true;
  runtimesError.value = '';
  try {
    runtimes.value = await api.configRuntimes(abortCtrl.signal);
  } catch (e) {
    if (e && e.name === 'AbortError') return;
    runtimesError.value = (e && e.message) || '探测运行时失败';
  } finally {
    runtimesLoading.value = false;
  }
}

onMounted(() => {
  loadRuntimes();
  loadConnectors();
});
</script>

<template>
  <PageHeader
    title="配置 · 企业适配底座"
    sub="多语言运行时、外部系统连接器、架构与资源管理。"
  >
    <!-- 登记连接器（Gitee #IL2RJ7）：真实写入，只对 SA 开放；
         不够权限时按钮禁用并说明原因，不留一个看起来能点却没反应的入口。 -->
    <button class="btn small" :disabled="!canConfigConnectors" :title="canConfigConnectors ? '登记一个外部系统' : (canReadConnectors ? '登记连接器只对 SA 开放' : '连接器只对 PA / SA 开放')" @click="startConnectorCreate">
      <span v-html="icon('plus', 12)" /> 登记连接器
    </button>
  </PageHeader>

  <div v-if="!can('config')" class="perm-note">
    <span v-html="icon('lock', 12)" /> 工作台会话准备中。
  </div>

  <div class="card">
    <div class="ch">
      <span v-html="icon('plug')" /><h3>连接器 · 外部系统接入</h3><span class="spacer" />
      <span class="small muted">登记只存元数据与凭据引用，接口与页面都不回显明文</span>
    </div>

    <!-- 权限说明：只对 PA / SA 开放读。不显示空列表，也不留半截按钮。 -->
    <p v-if="!canReadConnectors" class="small muted" data-connectors-denied>
      连接器登记只对 PA / SA 开放。当前会话{{ S.roleSigned ? '角色为 ' + S.role : '尚未签发' }}，看不到登记内容。
    </p>

    <template v-else>
      <p v-if="connectorsLoading && !connectors.length" class="small muted">正在读取连接器…</p>
      <div v-else-if="connectorsError" class="honest" role="alert" data-connectors-error>
        <b>读不到连接器登记。</b>{{ connectorsError }}
        <button class="btn small" style="margin-left: 8px" @click="loadConnectors">重新加载</button>
      </div>

      <template v-else>
        <p v-if="!connectors.length" class="small muted" data-connectors-empty>
          还没有登记连接器。登记后可以测试连通性，并在 BRD 页从它拉取文档生成草稿版本。
        </p>
        <table v-else class="tb" data-connectors-table>
          <thead>
            <tr>
              <th style="width: 170px">名称</th>
              <th style="width: 100px">类型</th>
              <th>Base URL · 能力</th>
              <th style="width: 120px">凭据</th>
              <th style="width: 120px">状态</th>
              <th style="width: 190px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="row in connectors" :key="row.id">
              <td>
                <b style="font-weight: 550">{{ row.name }}</b>
                <div class="small muted">{{ row.id }} · {{ row.by || '—' }} · {{ row.at || '—' }}</div>
              </td>
              <td class="small muted">{{ typeLabel(row.type) }}</td>
              <td>
                <div class="mono small" style="color: var(--info); overflow-wrap: anywhere">{{ row.baseUrl }}</div>
                <div class="row wrap" style="gap: 5px; margin-top: 3px">
                  <span v-for="cap in row.capabilities" :key="cap" class="tag"
                    :class="capMeta(cap).implemented ? 't-ok' : 't-gray'"
                    :title="capMeta(cap).note">{{ capMeta(cap).label }}</span>
                  <span v-if="!row.capabilities || !row.capabilities.length" class="small muted">未声明能力</span>
                </div>
              </td>
              <td class="mono small">{{ row.credentialMask || '—' }}</td>
              <td>
                <span class="tag" :class="row.disabled ? 't-gray' : 't-ok'">{{ row.disabled ? '已停用' : '已登记' }}</span>
                <div><span class="tag" :class="healthMeta(row).tone" :title="healthTitle(row)" style="margin-top: 3px">
                  {{ healthMeta(row).text }}
                </span></div>
              </td>
              <td>
                <div class="row wrap" style="gap: 4px">
                  <button class="btn small" :disabled="!canConfigConnectors || row.disabled || connectorTesting === row.id" @click="testConnector(row)">
                    {{ connectorTesting === row.id ? '检查中…' : '测试连通' }}
                  </button>
                  <button class="btn small" :disabled="!canConfigConnectors || row.disabled || !!connectorTesting" @click="startConnectorEdit(row)">编辑</button>
                  <button class="btn small" :disabled="!canConfigConnectors || row.disabled || !!connectorDisabling" @click="disableConnector(row)">停用</button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>

        <!-- 接入状态：整块按服务端下发的口径写。没有真实联调就不写「已连接」。 -->
        <div class="honest" role="note" data-connectors-integration style="margin-top: 10px">
          <b>未接入真实服务：</b>{{ workbuddy && workbuddy.note ? workbuddy.note : '未与任何真实外部系统联调。' }}
          <div class="small" style="margin-top: 6px; color: var(--tx-5)">
            拉取契约：{{ connectorContract ? connectorContract.pull.method : 'GET' }}
            <span class="mono">{{ connectorContract ? connectorContract.pull.pathTemplate : '/api/v1/documents/{id}' }}</span>
            （可用环境变量 <span class="mono">{{ connectorContract ? connectorContract.pull.pathEnv : 'I3_CONNECTOR_PULL_PATH' }}</span> 或登记时的路径覆盖）
            · 请求头 <span class="mono">{{ connectorContract ? connectorContract.pull.authHeader : 'Authorization: Bearer <凭据>' }}</span>
            · 返回 {{ connectorContract ? (connectorContract.pull.fields || []).join(' / ') : 'id / version / updatedAt / markdown' }}
          </div>
        </div>
      </template>
    </template>

    <!-- 登记 / 编辑表单：只在这里输入凭据明文，提交后立刻丢弃。 -->
    <form v-if="connectorFormOpen && canConfigConnectors" class="connector-form" data-connectors-form @submit.prevent="saveConnector">
      <div class="row wrap" style="gap: 8px; align-items: flex-end">
        <div class="field" style="margin: 0; flex: 1 1 180px"><label>名称</label>
          <input v-model="connectorForm.name" maxlength="40" placeholder="例如 WorkBuddy 研发文档" />
        </div>
        <div class="field" style="margin: 0"><label>类型</label>
          <select v-model="connectorForm.type" style="width: 150px">
            <option value="workbuddy">WorkBuddy</option>
            <option value="http">通用 HTTP</option>
          </select>
        </div>
        <div class="field" style="margin: 0; flex: 2 1 240px"><label>Base URL</label>
          <input v-model="connectorForm.baseUrl" placeholder="http://127.0.0.1:50030" />
        </div>
      </div>
      <div class="row wrap" style="gap: 8px; align-items: flex-end; margin-top: 8px">
        <div class="field" style="margin: 0; flex: 1 1 220px"><label>凭据{{ connectorEditing ? '（留空沿用原凭据）' : '' }}</label>
          <input v-model="connectorForm.token" type="password" autocomplete="off" placeholder="只存密文，保存后页面只显示掩码" />
        </div>
        <div class="field" style="margin: 0; flex: 1 1 180px"><label>拉取路径（可留空）</label>
          <input v-model="connectorForm.pullPath" placeholder="/api/v1/documents/{id}" />
        </div>
        <div class="field" style="margin: 0; flex: 1 1 160px"><label>探测路径（可留空）</label>
          <input v-model="connectorForm.testPath" placeholder="/" />
        </div>
      </div>
      <div class="field" style="margin-top: 8px">
        <label>能力（声明不等于接通；页面按接入状态标注）</label>
        <div class="row wrap" style="gap: 6px">
          <button v-for="cap in CAP_ORDER" :key="cap" type="button" class="btn small"
            :class="{ primary: connectorForm.capabilities.includes(cap) }"
            :aria-pressed="connectorForm.capabilities.includes(cap)" @click="toggleCapability(cap)">
            {{ capMeta(cap).label }}<template v-if="!capMeta(cap).implemented"> · 未接入</template>
          </button>
        </div>
      </div>
      <div class="row wrap" style="gap: 8px; margin-top: 10px">
        <button class="btn small primary" type="submit" :disabled="connectorSaving">{{ connectorSaving ? '保存中…' : (connectorEditing ? '保存修改' : '登记') }}</button>
        <button class="btn small" type="button" :disabled="connectorSaving" @click="cancelConnectorForm">取消</button>
        <span class="small muted">拉取路径必须含 <span class="mono">{id}</span> 占位符；不填走服务端默认契约。</span>
      </div>
    </form>
  </div>

  <!-- MCP 接入（Gitee #IL367H）：挂在「连接器 · 外部系统接入」这一块下面，
       不新增一级菜单——它和连接器是同一个问题的两面：谁去连谁。 -->
  <McpAccess />

  <div class="card">
    <div class="ch">
      <span v-html="icon('cpu')" />
      <h3>多语言运行时</h3>
      <span class="spacer" />
      <span v-if="runtimes && runtimes.probedAt" class="small muted mono">实时探测</span>
      <button class="btn small" :disabled="runtimesLoading" @click="loadRuntimes">
        {{ runtimesLoading ? '探测中…' : '重新探测' }}
      </button>
    </div>

    <div v-if="runtimesError" class="small" style="color:var(--err-2); margin-bottom: 8px">
      运行时探测失败：{{ runtimesError }}
    </div>
    <div v-else-if="runtimesLoading && !runtimes" class="small muted">
      正在探测容器/宿主机多语言工具链与离线数据库驱动…
    </div>

    <template v-if="runtimes">
      <table class="tb">
        <thead>
          <tr>
            <th style="width: 120px">语言</th>
            <th style="width: 90px">状态</th>
            <th style="width: 220px">工具链版本</th>
            <th>离线存储驱动（MySQL / Redis / Postgres / SQLite）</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="lang in runtimes.languages" :key="lang.id">
            <td><b style="font-weight: 550">{{ lang.name }}</b></td>
            <td>
              <span class="tag" :class="statusTagClass(lang.status)">{{ lang.statusLabel }}</span>
            </td>
            <td class="small mono">
              <div v-if="lang.version">{{ lang.version }}</div>
              <div v-else class="muted">—</div>
              <div v-if="lang.toolchain && (lang.toolchain.vue || lang.toolchain.vite)" class="muted" style="margin-top: 2px">
                Vue {{ lang.toolchain.vue || '—' }} / Vite {{ lang.toolchain.vite || '—' }}
              </div>
            </td>
            <td>
              <div v-if="lang.drivers && lang.drivers.length" class="row wrap" style="gap: 5px">
                <span
                  v-for="d in lang.drivers"
                  :key="d.id"
                  class="tag"
                  :class="d.ready ? 't-ok' : 't-gray'"
                  :title="`${d.package}${d.version ? ' @ ' + d.version : ''}`"
                >
                  {{ driverBadgeText(d) }}
                </span>
              </div>
              <div v-if="lang.notes" class="small muted" :style="lang.drivers && lang.drivers.length ? 'margin-top: 4px' : ''">
                {{ lang.notes }}
              </div>
            </td>
          </tr>
        </tbody>
      </table>

      <div v-if="runtimes.dataStore" class="row wrap" style="gap: 6px; margin-top: 10px; align-items: center">
        <span class="small muted">数据与 Dapr 运行时：</span>
        <span
          class="tag"
          :class="daprSummary(runtimes.dataStore).cls"
          :title="runtimes.dataStore.daprDetail || ''"
        >
          {{ daprSummary(runtimes.dataStore).text }}
        </span>
        <span
          class="tag"
          :class="runtimes.dataStore.sshSitDataStore ? 't-info' : 't-gray'"
        >
          {{ sitStoreText(runtimes.dataStore) }}
        </span>
        <span
          v-for="store in runtimes.dataStore.supportedStores || []"
          :key="store"
          class="tag t-gray mono"
        >
          {{ store }}
        </span>
      </div>
    </template>

    <div class="small muted" style="margin-top: 8px">ADR：4 人小组保持单体，多语言是模板维度不是服务拆分依据。</div>
  </div>

  <!-- Git 访问凭据（#230/#235）：平台级集成配置，放在「平台模块 · 配置」里管理；
       项目新建/绑定仓库时只从这里已配置的凭据里选。 -->
  <GitCredentials />
</template>

<style scoped>
/* 只用 app.css 的 token：深色与 body.light 都不另写颜色。 */
.connector-form {
  margin-top: 10px;
  padding: 10px 12px;
  border: 1px dashed var(--line-g);
  border-radius: 8px;
  background: var(--bg-inset);
}
</style>