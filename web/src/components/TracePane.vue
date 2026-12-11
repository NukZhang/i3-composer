<script setup>
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import { S } from '../store.js';
import { api } from '../api.js';
import { actorInfo, dimmed, goStation, kindOf, navTarget } from '../trace.js';
import { icon } from '../icons.js';

// 右栏「轨迹」tab（#136）：git tree 视角——几条线、哪条在推、哪里分叉/合流。
//
// 数据只来自 /api/units/{id}/trace（只读投影）；点站点展开的事实原文来自 /api/facts。
// 过滤只调亮暗，不删线；截断/空账本/读不到都如实说明，不画空壳。
const view = ref(null);
const err = ref('');
const loading = ref(false);
const truncated = ref(false);
const openSeq = ref(null); // 展开的是哪条站点（line, seq）
const facts = ref([]); // 当前单元 /api/facts 最近一窗，用来补 actorRole/actorDisplay 与原文

const STORE = { path: null, at: 0 };

async function load() {
  const id = S.pbcId;
  if (!id) {
    view.value = null;
    err.value = '';
    S.traceSeq = 0;
    return;
  }
  loading.value = true;
  try {
    const [tv, fv] = await Promise.all([
      api.unitTrace(id, 200),
      api.facts(id, 200).catch(() => ({ facts: [] })),
    ]);
    if (id !== S.pbcId) return; // 切单元时旧请求可能晚到
    view.value = tv;
    facts.value = fv.facts || [];
    truncated.value = !!tv.truncated;
    S.traceSeq = tv.seq || 0;
    S.traceError = '';
    err.value = '';
  } catch (e) {
    if (id !== S.pbcId) return;
    err.value = e.message;
    S.traceError = e.message;
  } finally {
    loading.value = false;
  }
}

// 跟随变更：/api/timeline/stream 收到 change 后 refresh() 会推进 S.tick，
// 轨迹据此重拉——不做乐观更新（宪法 I）。
watch(() => [S.pbcId, S.tick], load, { immediate: true });

// facts 按 (line, seq) 建索引：站点回到它的事实原文靠这个。
const factIndex = computed(() => {
  const m = new Map();
  for (const f of facts.value) m.set(f.seq, f);
  return m;
});
function factAt(st) {
  return factIndex.value.get(st.seq) || null;
}

const stations = computed(() => (view.value && view.value.stations) || []);
const lines = computed(() => (view.value && view.value.lines) || []);

function actor(st) {
  return actorInfo(st, factAt(st));
}

// 列表默认时间倒序（与运行时一致）：站点已按 at 升序，这里反过来读。
const ordered = computed(() => stations.value.slice().reverse());

function toggle(st) {
  const key = st.line + ':' + st.seq;
  openSeq.value = openSeq.value === key ? null : key;
}
function isOpen(st) {
  return openSeq.value === st.line + ':' + st.seq;
}

// 展开详情：优先取 /api/facts 的原文摘要；它不在最近一窗里就说「不在最近 N 条里」。
function detail(st) {
  return factAt(st) || null;
}

function jump(st) {
  if (navTarget(st)) goStation(st);
}

onMounted(() => { load(); });
onUnmounted(() => { /* 无需清理：监听随组件销毁 */ });
</script>

<template>
  <div class="tp-headrow">
    <span class="small muted">当前单元轨迹</span>
    <span class="spacer" style="flex: 1" />
    <button class="btn ghost tiny" title="展开为全宽（项目级多线）" @click="S.view = 'trace'">
      展开 <span v-html="icon('layers', 11)" />
    </button>
  </div>

  <div v-if="!S.pbcId" class="small muted" style="padding: 8px">还没有交付单元。</div>
  <div v-else-if="err" class="small" style="padding: 8px; color:var(--err-2)">读不到轨迹：{{ err }}</div>
  <div v-else-if="!stations.length" class="small muted" style="padding: 8px">
    这个单元的账本里还没有可画成站点的动作（发起、提交、测试、验收、缺陷、发布……）。
  </div>
  <template v-else>
    <div class="tp-meta small muted">
      {{ stations.length }} 个站点 · {{ lines.length }} 条线路<span v-if="truncated"> · 只显示最近 {{ stations.length }} 条</span>
    </div>
    <div class="tp-lines">
      <span v-for="l in lines" :key="l.id" class="tp-line-pill" :title="l.kind || 'unit'">
        {{ l.name }}
      </span>
    </div>
    <div class="trace-list">
      <div
        v-for="st in ordered"
        :key="st.line + ':' + st.seq"
        class="tr-row"
        :class="{ dim: dimmed(st, S.traceFilters), open: isOpen(st) }"
        @click="toggle(st)"
      >
        <span class="tr-sym" :class="'c-' + kindOf(st.kind).cls">{{ kindOf(st.kind).sym }}</span>
        <div class="tr-main">
          <div class="tr-title">
            <span class="tr-kind" :class="'c-' + kindOf(st.kind).cls">{{ kindOf(st.kind).name }}</span>
            <span class="tr-name">{{ st.title }}</span>
          </div>
          <div class="tr-sub">
            <span class="tr-at">{{ st.at }}</span>
            <span class="tr-dot">·</span>
            <span class="tr-actor" :class="{ machine: actor(st).machine }">{{ actor(st).display }}</span>
            <span v-if="st.item" class="tr-dot">·</span>
            <span v-if="st.item" class="tr-item">{{ st.item }}</span>
          </div>
        </div>
        <button v-if="navTarget(st)" class="btn ghost tiny tr-go" title="打开对应页面" @click.stop="jump(st)">
          {{ navTarget(st).label }} <span v-html="icon('chev', 11)" />
        </button>
      </div>
    </div>

    <!-- 展开详情单独占一块，避免挤坏每行的对齐 -->
    <div v-for="st in ordered" :key="'d' + st.line + ':' + st.seq">
      <div v-if="isOpen(st)" class="tr-detail">
        <div class="tr-detail-h">
          <span class="mono">#{{ st.seq }}</span>
          <span class="tr-dot">·</span>
          <span>{{ st.line }}</span>
          <span class="spacer" style="flex: 1" />
          <span class="small muted">{{ st.at }}</span>
        </div>
        <div class="tr-detail-actor small">
          actor：<span :class="{ machine: actor(st).machine }">{{ actor(st).display }}</span>
          <template v-if="!factAt(st)"> <span class="muted">（原文不在最近一窗，切到「运行时」按 seq 查）</span></template>
        </div>
        <div v-if="detail(st)" class="tr-detail-payload">
          <div v-for="(v, k) in detail(st).payload" :key="k" class="kv">
            <span class="k">{{ k }}</span>
            <span class="v mono">{{ typeof v === 'object' ? JSON.stringify(v) : v }}</span>
          </div>
        </div>
        <div v-else class="tr-detail-payload small muted">没有可展开的摘要。</div>
      </div>
    </div>
  </template>
</template>
