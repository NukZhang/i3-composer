<script setup>
import { computed, watch, ref } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import { S, currentProject } from '../store.js';
import { api } from '../api.js';
import { actorInfo, dimmed, goStation, kindOf, navTarget, FILTERS, FILTER_CAT } from '../trace.js';
import { icon } from '../icons.js';

// 全宽轨迹页（#136 目标 5）：右栏 330px 装不下的项目级多线视图。
//
// 数据只来自 GET /api/projects/{id}/trace（#135 多账合并投影）；站点 (line, seq) 可回到
// /api/facts?pbc=line 的事实原文。这里不另存真相、不做乐观更新。
const view = ref(null);
const err = ref('');
const loading = ref(false);
const openKey = ref(null);

// factsAt：每本账取最近一窗事实，给站点补 actorRole/actorDisplay 与展开原文。
const factsByLine = ref({});

async function load() {
  const proj = S.projId;
  if (!proj) {
    view.value = null;
    err.value = '';
    return;
  }
  loading.value = true;
  try {
    const tv = await api.projectTrace(proj, 400);
    if (proj !== S.projId) return;
    // 并行为每条线路拉最近一窗事实（只用于展开与 actor 解析，失败不致命）。
    const lines = tv.lines || [];
    const entries = await Promise.all(lines.map(async (l) => {
      try {
        const fv = await api.facts(l.id, 400);
        return [l.id, fv.facts || []];
      } catch {
        return [l.id, []];
      }
    }));
    if (proj !== S.projId) return;
    view.value = tv;
    factsByLine.value = Object.fromEntries(entries);
    err.value = '';
  } catch (e) {
    if (proj !== S.projId) return;
    err.value = e.message;
  } finally {
    loading.value = false;
  }
}

watch(() => [S.projId, S.tick], load, { immediate: true });

const stations = computed(() => (view.value && view.value.stations) || []);
const lines = computed(() => (view.value && view.value.lines) || []);
const edges = computed(() => (view.value && view.value.edges) || []);
const ordered = computed(() => stations.value.slice().reverse());

function factAt(st) {
  const arr = factsByLine.value[st.line] || [];
  // 站点 seq 是那本账里的序号；同一 (line, seq) 唯一。
  for (const f of arr) if (f.seq === st.seq) return f;
  return null;
}
function actor(st) { return actorInfo(st, factAt(st)); }

// 线路颜色：让项目级的每条线一眼分开（同一份调色，明暗主题都够对比）。
const LINE_HUES = ['var(--accent)', 'var(--info)', 'var(--ok-2)', 'var(--purple)', 'var(--warn)', 'var(--teal)'];
function lineColor(line) {
  const i = lines.value.findIndex((l) => l.id === line);
  return LINE_HUES[(i < 0 ? 0 : i) % LINE_HUES.length];
}

// 每本账的站点数，作为线路概览。
const lineStat = computed(() => {
  const m = new Map();
  for (const st of stations.value) {
    const cur = m.get(st.line) || { n: 0, first: st.at, last: st.at };
    cur.n++;
    cur.last = st.at;
    m.set(st.line, cur);
  }
  return m;
});

function toggle(st) {
  const key = st.line + ':' + st.seq;
  openKey.value = openKey.value === key ? null : key;
}
function isOpen(st) { return openKey.value === st.line + ':' + st.seq; }

function toggleFilter(cat) {
  const i = S.traceFilters.indexOf(cat);
  if (i >= 0) S.traceFilters.splice(i, 1);
  else S.traceFilters.push(cat);
}
function filterOn(cat) { return S.traceFilters.includes(cat); }

function jump(st) { if (navTarget(st)) goStation(st); }

const anyTruncated = computed(() => !!(view.value && view.value.truncated));
</script>

<template>
  <PageHeader
    title="轨迹"
    :sub="'项目级多线：' + (currentProject() ? currentProject().name : '—') + ' · 每条线是一次交付，站点是账本里的事实。站点可回到原文。'"
  />

  <div class="card">
    <div class="row" style="gap: 10px; flex-wrap: wrap; margin-bottom: 10px">
      <span class="small muted">过滤（只调亮暗，不删线）：</span>
      <span
        v-for="[cat, label] in FILTERS"
        :key="cat"
        class="chip"
        :class="{ on: filterOn(cat) }"
        @click="toggleFilter(cat)"
      >{{ label }}</span>
      <span class="spacer" style="flex: 1" />
      <span class="small muted">{{ stations.length }} 个站点 · {{ lines.length }} 条线路 · {{ edges.length }} 条关系</span>
    </div>

    <div v-if="err" class="small" style="color:var(--err-2)">读不到轨迹：{{ err }}</div>
    <div v-else-if="!stations.length && !loading" class="empty">
      这个项目的账本里还没有可画成站点的动作。发起一轮交付、打 tag 或发布批次之后再来。
    </div>
    <template v-else>
      <div v-if="anyTruncated" class="small" style="color:var(--warn-2); margin-bottom: 8px">
        站点较多，只显示最近 {{ stations.length }} 个（投影截断，非全量）。
      </div>

      <!-- 线路概览：每条线一段，站点数与时间跨度。 -->
      <div class="tv-lines">
        <div v-for="l in lines" :key="l.id" class="tv-lineover" :style="{ borderLeftColor: lineColor(l.id) }">
          <span class="tv-line-dot" :style="{ background: lineColor(l.id) }" />
          <span class="tv-line-name">{{ l.name }}</span>
          <span class="small muted">{{ (lineStat.get(l.id) || {}).n || 0 }} 站点</span>
          <span v-if="(lineStat.get(l.id) || {}).last" class="small muted">最近 {{ lineStat.get(l.id).last }}</span>
        </div>
      </div>

      <!-- 站点列表：每条线一根色条，站点按时间倒序。 -->
      <div class="tv-rows">
        <div
          v-for="st in ordered"
          :key="st.line + ':' + st.seq"
          class="tv-row"
          :class="{ dim: dimmed(st, S.traceFilters) }"
          @click="toggle(st)"
        >
          <span class="tv-lane" :style="{ background: lineColor(st.line) }" />
          <span class="tr-sym" :class="'c-' + kindOf(st.kind).cls">{{ kindOf(st.kind).sym }}</span>
          <div class="tv-main">
            <div class="tr-title">
              <span class="tr-kind" :class="'c-' + kindOf(st.kind).cls">{{ kindOf(st.kind).name }}</span>
              <span class="tr-name">{{ st.title }}</span>
              <span class="tv-linetag">{{ st.line }}</span>
            </div>
            <div class="tr-sub">
              <span class="tr-at">{{ st.at }}</span>
              <span class="tr-dot">·</span>
              <span class="tr-actor" :class="{ machine: actor(st).machine }">{{ actor(st).display }}</span>
            </div>
          </div>
          <button v-if="navTarget(st)" class="btn ghost tiny" @click.stop="jump(st)">
            {{ navTarget(st).label }} <span v-html="icon('chev', 11)" />
          </button>

          <!-- 展开：事实原文摘要。 -->
          <div v-if="isOpen(st)" class="tr-detail" @click.stop>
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
            <div v-if="factAt(st)" class="tr-detail-payload">
              <div v-for="(v, k) in factAt(st).payload" :key="k" class="kv">
                <span class="k">{{ k }}</span>
                <span class="v mono">{{ typeof v === 'object' ? JSON.stringify(v) : v }}</span>
              </div>
            </div>
            <div v-else class="small muted">没有可展开的摘要。</div>
          </div>
        </div>
      </div>

      <!-- 分叉 / 合流：只列账本里真有依据的关系（父任务、tag 固化、批次合流、缺陷修复）。 -->
      <div v-if="edges.length" class="tv-edges">
        <div class="tv-edges-h">有事实依据的关系（{{ edges.length }}）</div>
        <div v-for="(e, i) in edges" :key="i" class="tv-edge small">
          <span class="tr-kind" :class="'c-' + kindOf(stations[e.from].kind).cls">{{ kindOf(stations[e.from].kind).name }}</span>
          <span class="tv-edge-f">{{ stations[e.from].title }}</span>
          <span class="tv-edge-arrow" :title="e.kind">→</span>
          <span class="tr-kind" :class="'c-' + kindOf(stations[e.to].kind).cls">{{ kindOf(stations[e.to].kind).name }}</span>
          <span class="tv-edge-t">{{ stations[e.to].title }}</span>
          <span class="small muted">（{{ e.kind }}）</span>
        </div>
      </div>
    </template>
  </div>
</template>
