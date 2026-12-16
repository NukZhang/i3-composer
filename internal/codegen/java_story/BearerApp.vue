<script setup lang="ts">
import { computed, ref, watch } from 'vue';

type Page = { title: string; route: string; key: string; columns: { name: string; label: string }[] };
type Identity = { username: string; role: string };
type Row = Record<string, string>;

const pages = Object.values(import.meta.glob<Page>([[java .StoryGlob]], { eager: true, import: 'default' }));
const page = ref(pages[0]);
const rows = ref<Row[]>([]);
const identity = ref<Identity>();
const signedIn = computed(() => !!identity.value);
const error = ref('');
const busy = ref(false);
const username = ref('');
const password = ref('');
let token = '';
let request: AbortController | undefined;

function logout() {
  request?.abort();
  token = '';
  identity.value = undefined;
  rows.value = [];
  busy.value = false;
  error.value = '';
}

function authorized(path: string, signal?: AbortSignal) {
  return fetch(path, { headers: { Authorization: `Bearer ${token}` }, cache: 'no-store', signal });
}

async function load() {
  if (!page.value || !signedIn.value) return;
  request?.abort();
  const active = new AbortController();
  request = active;
  rows.value = [];
  busy.value = true;
  error.value = '';
  try {
    const response = await authorized(page.value.route, active.signal);
    if (active.signal.aborted) return;
    if (response.status === 401) {
      logout();
      error.value = '应用会话已失效，请重新登录';
      return;
    }
    if (response.status === 403) {
      error.value = '当前会话无权查看此清单';
      return;
    }
    if (!response.ok) throw new Error();
    const data: Row[] = await response.json();
    if (!active.signal.aborted) rows.value = data;
  } catch {
    if (!active.signal.aborted) error.value = '读取清单失败，请重试';
  } finally {
    if (!active.signal.aborted) busy.value = false;
  }
}

async function login() {
  if (busy.value) return;
  busy.value = true;
  error.value = '';
  try {
    const response = await fetch([[java .Auth.Login]], {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username: username.value, password: password.value }),
    });
    if (response.status === 401) {
      error.value = '用户名或密码不正确';
      return;
    }
    if (!response.ok) throw new Error();
    const session = await response.json();
    token = session.token;
    const current = await authorized([[java .Auth.Me]]);
    if (current.status === 401) {
      logout();
      error.value = '当前入口未能使用应用会话，请在应用同源入口登录';
      return;
    }
    if (!current.ok) throw new Error();
    identity.value = await current.json();
    await load();
  } catch {
    logout();
    error.value = '登录失败，请重试';
  } finally {
    password.value = '';
    busy.value = false;
  }
}

watch(page, load);
</script>
