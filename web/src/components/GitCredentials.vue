<script setup>
import { computed, onMounted, ref } from 'vue';
import { S, toast } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';

// Git 访问凭据（#230/#235）：平台级配置，放在「平台模块 · 配置」里，由 SA 管理。
// 新增/轮换/吊销/测试只有平台配置（ActConfig）能做；PA 在建项目时从列表里选一把。
// 服务端加密存储，页面只显示掩码，不回显明文。
const can = computed(() => (S.acts || []).includes('config'));
const list = ref([]);
const loading = ref(false);
const saving = ref(false);
const form = ref({ provider: 'github', baseUrl: '', token: '' });

async function load() {
  if (!can.value) return;
  loading.value = true;
  try {
    list.value = (await api.gitCredentials()).credentials || [];
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    loading.value = false;
  }
}

async function save() {
  if (!can.value || saving.value) return;
  if (!form.value.token.trim()) {
    toast('请填写 token', 'err');
    return;
  }
  saving.value = true;
  try {
    await api.saveGitCredential({ ...form.value });
    toast('凭据已保存（加密存储，不回显明文）', 'ok');
    form.value.token = '';
    await load();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    saving.value = false;
  }
}

async function test(c) {
  try {
    const j = await api.testGitCredential(c.id);
    toast(j.ok ? '连接成功' : ('连接失败：' + (j.error || '未知原因')), j.ok ? 'ok' : 'err');
  } catch (e) {
    toast(e.message, 'err');
  }
}

async function revoke(c) {
  if (!window.confirm('吊销凭据「' + c.mask + '」？吊销后不能再用于仓库访问。')) return;
  try {
    await api.revokeGitCredential(c.id);
    toast('已吊销', 'ok');
    await load();
  } catch (e) {
    toast(e.message, 'err');
  }
}

onMounted(load);
</script>

<template>
  <div v-if="can" class="card">
    <div class="ch">
      <span v-html="icon('git')" /><h3>Git 访问凭据</h3><span class="spacer" />
      <span class="small muted">用于绑定 GitHub / GitLab 仓库；加密存储，只显示掩码</span>
    </div>
    <p v-if="loading" class="small muted">正在读取凭据…</p>
    <p v-else-if="!list.length" class="small muted">还没有凭据。填一把 GitHub 或 GitLab 的 token，之后新建项目就能绑定仓库。</p>
    <table v-else class="tb">
      <thead><tr><th>提供方</th><th>掩码</th><th>实例地址</th><th>状态</th><th style="width: 150px">操作</th></tr></thead>
      <tbody>
        <tr v-for="c in list" :key="c.id">
          <td>{{ c.provider }}</td>
          <td class="mono">{{ c.mask }}</td>
          <td class="small muted">{{ c.baseUrl || (c.provider === 'github' ? 'github.com' : '—') }}</td>
          <td><span class="tag" :class="c.revoked ? 't-gray' : 't-ok'">{{ c.revoked ? '已吊销' : '有效' }}</span></td>
          <td>
            <button v-if="!c.revoked" class="btn small" @click="test(c)">测试连接</button>
            <button v-if="!c.revoked" class="btn small" @click="revoke(c)">吊销</button>
          </td>
        </tr>
      </tbody>
    </table>

    <div class="row wrap" style="gap: 8px; align-items: flex-end; margin-top: 10px">
      <div class="field" style="margin: 0"><label>提供方</label>
        <select v-model="form.provider" style="width: 130px">
          <option value="github">GitHub</option>
          <option value="gitlab">GitLab</option>
        </select>
      </div>
      <div class="field" style="margin: 0"><label>实例地址（自建时填）</label>
        <input v-model="form.baseUrl" placeholder="https://gitlab.example.com" style="width: 240px" />
      </div>
      <div class="field" style="margin: 0"><label>Token</label>
        <input v-model="form.token" type="password" autocomplete="off" placeholder="ghp_… / glpat-…" style="width: 240px" />
      </div>
      <button class="btn small primary" :disabled="saving" @click="save">{{ saving ? '保存中…' : '保存凭据' }}</button>
    </div>
    <div class="small muted" style="margin-top: 6px">GitLab 需填实例地址；GitHub 默认 api.github.com。服务端未配置 <code>I3_SECRET_KEY</code> 时拒绝保存。</div>
  </div>
</template>
