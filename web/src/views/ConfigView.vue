<script setup>
import { ref, onMounted, onBeforeUnmount } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import GitCredentials from '../components/GitCredentials.vue';
import { api } from '../api.js';
import { S } from '../store.js';
import { icon } from '../icons.js';

const can = (a) => (S.acts || []).includes(a);
const CONNECTORS = [
  { n: '金蝶财务系统', t: 'ERP', api: '/kingdee/v2/voucher', res: '凭证 / 科目 / 对账', st: '已发现' },
  { n: '企业微信', t: 'IM', api: '/wecom/message/send', res: '消息 / 通讯录', st: '已授权' },
  { n: '制品仓库', t: 'DevOps', api: '/harbor/api/v2.0', res: '镜像 / tag', st: '已连接' },
];

const runtimes = ref(null);
const runtimesLoading = ref(true);
const runtimesError = ref('');
let abortCtrl = null;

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

onMounted(loadRuntimes);
onBeforeUnmount(() => {
  if (abortCtrl) abortCtrl.abort();
});
</script>

<template>
  <PageHeader
    title="配置 · 企业适配底座"
    sub="多语言运行时、外部系统连接器、架构与资源管理。"
  >
    <!-- 连接器登记还没接，禁用并说明原因（#24），
         与全站「判不了/没实现就写明」一致（宪法 II）。 -->
    <button class="btn small" disabled title="连接器登记还没接"><span v-html="icon('plus', 12)" /> 登记连接器</button>
  </PageHeader>

  <div v-if="!can('config')" class="perm-note">
    <span v-html="icon('lock', 12)" /> 工作台会话准备中。
  </div>

  <div class="card">
    <div class="ch"><span v-html="icon('box')" /><h3>连接器 · 系统接口与资源</h3><span class="spacer" /><span class="small muted">资产发现结果（演示数据，未接真实发现）</span></div>
    <table class="tb">
      <thead><tr><th style="width: 140px">系统</th><th style="width: 70px">类型</th><th>接口</th><th style="width: 170px">资源目录</th><th style="width: 80px">状态</th></tr></thead>
      <tbody>
        <tr v-for="c in CONNECTORS" :key="c.n">
          <td><b style="font-weight: 550">{{ c.n }}</b></td>
          <td class="small muted">{{ c.t }}</td>
          <td class="mono small" style="color: var(--info)">{{ c.api }}</td>
          <td class="small muted">{{ c.res }}</td>
          <td><span class="tag t-ok">{{ c.st }}</span></td>
        </tr>
      </tbody>
    </table>
  </div>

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
