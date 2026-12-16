<script setup lang="ts">
import { ref, watch } from 'vue';

type Page = { title: string; route: string; key: string; columns: { name: string; label: string }[] };
type Row = Record<string, string>;

const pages = Object.values(import.meta.glob<Page>('./stories/*.json', { eager: true, import: 'default' }));
const page = ref(pages[0]);
const rows = ref<Row[]>([]);
const error = ref('');
const busy = ref(false);
const signedIn = ref(false);
const username = ref('');
const password = ref('');
let request: AbortController | undefined;

async function load() {
  if (!page.value) return;
  request?.abort();
  const active = new AbortController();
  request = active;
  rows.value = [];
  busy.value = true;
  error.value = '';
  try {
    const response = await fetch(page.value.route, { signal: active.signal, cache: 'no-store' });
    if (active.signal.aborted) return;
    if (response.status === 403) {
      error.value = signedIn.value ? '当前会话无权查看此清单' : '';
      return;
    }
    if (!response.ok) throw new Error();
    const data: Row[] = await response.json();
    if (active.signal.aborted) return;
    signedIn.value = true;
    rows.value = data;
  } catch {
    if (!active.signal.aborted) error.value = '读取清单失败，请重试';
  } finally {
    if (!active.signal.aborted) busy.value = false;
  }
}

async function login() {
  try {
    const response = await fetch('/api/i3-session/login', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username: username.value, password: password.value }),
    });
    if (!response.ok) {
      error.value = response.status === 403 ? '用户名或密码不正确' : '登录失败，请重试';
      return;
    }
    signedIn.value = true;
    await load();
  } catch {
    error.value = '登录失败，请重试';
  } finally {
    password.value = '';
  }
}

async function logout() {
  try {
    const response = await fetch('/api/i3-session/logout', { method: 'POST' });
    if (!response.ok) throw new Error();
    request?.abort();
    signedIn.value = false;
    rows.value = [];
    busy.value = false;
    error.value = '';
  } catch {
    error.value = '退出失败，请重试';
  }
}

watch(page, load, { immediate: true });
</script>

<template>
  <main v-if="page">
    <h1>{{ page.title }}</h1>
    <label v-if="pages.length > 1">业务清单
      <select v-model="page"><option v-for="item in pages" :key="item.route" :value="item">{{ item.title }}</option></select>
    </label>
    <form v-if="!signedIn" @submit.prevent="login">
      <label>用户名 <input v-model="username" autocomplete="username" required></label>
      <label>密码 <input v-model="password" type="password" autocomplete="current-password" required></label>
      <button>登录</button>
    </form>
    <div v-else>
      <button type="button" @click="load">刷新</button>
      <button type="button" @click="logout">退出</button>
    </div>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-else-if="busy" role="status">正在读取清单</p>
    <template v-else-if="signedIn">
      <table>
        <thead><tr><th v-for="column in page.columns" :key="column.name" scope="col">{{ column.label }}</th></tr></thead>
        <tbody><tr v-for="row in rows" :key="row[page.key]"><td v-for="column in page.columns" :key="column.name">{{ row[column.name] }}</td></tr></tbody>
      </table>
      <p v-if="rows.length === 0" role="status">暂无可见记录</p>
    </template>
  </main>
</template>

<style>
body { font-family: system-ui, sans-serif; color: #17243a; background: #f5f7fb; }
main { max-width: 70rem; margin: 3rem auto; padding: 2rem; background: white; }
form, label { display: flex; align-items: center; flex-wrap: wrap; gap: .75rem; }
button, input, select { padding: .55rem; }
table { width: 100%; border-collapse: collapse; margin: 1rem 0; }
th, td { padding: .65rem; text-align: left; border-bottom: 1px solid #ccd5e1; }
th { background: #eff4fb; }
</style>
