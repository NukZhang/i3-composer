<script setup>
import { computed, onUnmounted, ref, watch } from 'vue';
import { api } from '../api.js';
import { S, refresh } from '../store.js';

const props = defineProps({
  projectId: { type: String, required: true },
  unitId: { type: String, required: true },
});

const labels = { brd: '项目 BRD', prd: 'PRD', ad: 'AD', at: 'AT', proto: '原型' };
const status = {
  ready: ['就绪', 't-ok'],
  missing: ['缺失', 't-gray'],
  invalid: ['无效', 't-err'],
  parsing: ['解析中', 't-warn'],
  unknown: ['判不了', 't-gray'],
};
const freshness = {
  current: ['与最新输入一致', 't-ok'],
  changed: ['输入已变化', 't-warn'],
  unknown: ['判不了', 't-gray'],
};

const data = ref(null);
const loading = ref(true);
const error = ref('');
const saving = ref(false);
const lockError = ref('');
const reader = ref(null);
let readVersion = 0;
let mounted = true;

const canLock = computed(() => S.acts.includes('lockBacklogInputs'));
const current = computed(() => data.value?.snapshots[0]?.freshness === 'current');
const generationSnapshot = computed(() =>
  current.value && data.value.ready && !loading.value && !saving.value ? data.value.snapshots[0] : null,
);

async function load() {
  const version = ++readVersion;
  loading.value = true;
  error.value = '';
  try {
    const view = await api.backlogInputs(props.projectId, props.unitId);
    if (mounted && version === readVersion) data.value = view;
  } catch (e) {
    if (mounted && version === readVersion) {
      data.value = null;
      error.value = e.message;
    }
  } finally {
    if (mounted && version === readVersion) loading.value = false;
  }
}

watch(() => S.tick, load, { immediate: true });
onUnmounted(() => { mounted = false; });

function openInput(input) {
  if (input.location === 'plan') {
    S.planTab = 'edit';
    S.editArt = input.kind;
  }
  S.view = input.location;
}

async function lock() {
  const token = data.value?.token;
  if (!canLock.value || !token || current.value || saving.value || loading.value || S.degraded) return;
  saving.value = true;
  lockError.value = '';
  try {
    await api.lockBacklogInputs(props.projectId, props.unitId, token);
    await refresh();
  } catch (e) {
    if (mounted) lockError.value = e.message;
  } finally {
    if (mounted) {
      await load();
      saving.value = false;
    }
  }
}

async function readOriginal(snapshot, pin) {
  if (reader.value?.seq === snapshot.seq && reader.value.kind === pin.kind) {
    reader.value = null;
    return;
  }
  const request = { seq: snapshot.seq, kind: pin.kind, loading: true };
  reader.value = request;
  const selection = reader.value;
  try {
    const { text } = await api.backlogSnapshotInput(props.projectId, props.unitId, snapshot.seq, pin.kind);
    if (mounted && reader.value === selection) selection.text = text;
  } catch (e) {
    if (mounted && reader.value === selection) selection.error = e.message;
  } finally {
    if (mounted && reader.value === selection) selection.loading = false;
  }
}
</script>

<template>
  <section class="card" aria-labelledby="backlog-inputs-heading">
    <div class="ch backlog-header">
      <h3 id="backlog-inputs-heading">Backlog 前置检查</h3>
      <span class="spacer" />
      <button v-if="canLock && !current" type="button" class="btn small primary"
        :disabled="!data?.ready || loading || saving || !!S.degraded" @click="lock">
        {{ saving ? '锁定中…' : '锁定输入快照' }}
      </button>
      <span v-else-if="!canLock && !current" class="small muted">锁定输入快照需要工作台会话</span>
      <span v-else class="tag t-ok">当前输入已锁定</span>
    </div>
    <p v-if="lockError" class="backlog-error" role="alert">{{ lockError }}</p>
    <p v-if="error" class="backlog-error" role="alert">
      {{ error }}
      <button type="button" class="btn small" @click="load">重试</button>
    </p>
    <p v-else-if="!data" class="small muted" role="status">正在读取最新输入…</p>

    <template v-if="data">
      <div class="backlog-table">
        <table class="tb" aria-label="最新输入">
          <thead>
            <tr><th scope="col">输入</th><th scope="col">状态</th><th scope="col">最新版本</th><th scope="col">内容哈希</th><th scope="col">处理入口</th></tr>
          </thead>
          <tbody>
            <tr v-for="input in data.inputs" :key="input.kind">
              <th scope="row">{{ labels[input.kind] }}</th>
              <td>
                <span class="tag" :class="status[input.status][1]">{{ status[input.status][0] }}</span>
                <div v-if="input.reason" class="small backlog-reason">{{ input.reason }}</div>
              </td>
              <td class="mono">{{ input.version || '—' }}</td>
              <td><code v-if="input.digest" class="backlog-digest">{{ input.digest }}</code><span v-else>—</span></td>
              <td>
                <button type="button" class="btn small backlog-link" @click="openInput(input)">
                  打开 {{ input.kind === 'brd' ? 'BRD' : labels[input.kind] }}
                </button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="data.snapshots.length" class="backlog-history">
        <h4>快照历史</h4>
        <details v-for="snapshot in data.snapshots" :key="snapshot.seq" :data-snapshot="snapshot.seq">
          <summary>
            <b>快照 #{{ snapshot.seq }}</b>
            <span class="tag" :class="freshness[snapshot.freshness][1]">{{ freshness[snapshot.freshness][0] }}</span>
            <span class="small muted">{{ snapshot.by }} · <time :datetime="snapshot.at">{{ snapshot.at }}</time></span>
          </summary>
          <p v-if="snapshot.changed?.length" class="small backlog-reason">
            已更新的输入 {{ snapshot.changed.map(kind => labels[kind]).join('、') }}
          </p>
          <div class="backlog-table">
            <table class="tb" aria-label="已锁定输入">
              <thead>
                <tr><th scope="col">输入</th><th scope="col">锁定版本</th><th scope="col">内容哈希</th><th scope="col">来源事实</th><th scope="col">原文</th></tr>
              </thead>
              <tbody>
                <tr v-for="pin in snapshot.pins" :key="pin.kind">
                  <th scope="row">{{ labels[pin.kind] }}</th>
                  <td class="mono">{{ pin.version }}</td>
                  <td><code class="backlog-digest">{{ pin.digest }}</code></td>
                  <td class="mono">#{{ pin.sourceSeq }}</td>
                  <td><button type="button" class="btn small backlog-link" :aria-expanded="reader?.seq === snapshot.seq && reader.kind === pin.kind"
                    @click="readOriginal(snapshot, pin)">查看 {{ labels[pin.kind] }} 原文</button></td>
                </tr>
              </tbody>
            </table>
          </div>
          <template v-if="reader?.seq === snapshot.seq">
            <p v-if="reader.loading" class="small muted" role="status">正在读取锁定原文…</p>
            <p v-else-if="reader.error" class="backlog-error" role="alert">{{ reader.error }}</p>
            <pre v-else class="backlog-original" :aria-label="labels[reader.kind] + '锁定原文'">{{ reader.text }}</pre>
          </template>
        </details>
      </div>
    </template>
  </section>
  <slot :snapshot="generationSnapshot" :snapshots="data?.snapshots || []" />
</template>

<style scoped>
.backlog-header { flex-wrap: wrap; }
.backlog-table { overflow-x: auto; }
.backlog-table :deep(tbody th) { color: var(--tx-4); }
.backlog-digest { overflow-wrap: anywhere; }
.backlog-link { white-space: nowrap; }
.backlog-reason { margin-top: 4px; }
.backlog-error { color:var(--err-2); margin: 8px 0; }
.backlog-history { margin-top: 16px; }
.backlog-history h4 { margin: 0 0 6px; font-size: 12px; }
.backlog-history details { border-top: 1px solid var(--line-e); padding: 6px 0; }
.backlog-history summary { cursor: pointer; }
.backlog-history summary > * { margin-inline-end: 8px; }
.backlog-original {
  max-height: 22rem;
  overflow: auto;
  overflow-wrap: anywhere;
  white-space: pre-wrap;
  background: var(--bg);
  border: 1px solid var(--line-e);
  padding: 10px;
}
</style>
