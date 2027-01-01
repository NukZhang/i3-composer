<script setup>
import { computed, onUnmounted, ref, watch } from 'vue';
import { api } from '../api.js';
import { S } from '../store.js';

// Backlog 条款与原型页码覆盖率报告（PR !331 / #IL7LQF）：
// 全部覆盖统计由服务端基于锁定快照计算，前端严格区分加载态、已知态与判不了。
const props = defineProps({
  projectId: { type: String, required: true },
  unitId: { type: String, required: true },
  generationId: { type: String, required: true },
});

const report = ref(null);
const loading = ref(true);
const error = ref('');
let activeRead;

async function load() {
  activeRead?.abort();
  if (!props.projectId || !props.unitId || !props.generationId) {
    report.value = null;
    loading.value = false;
    error.value = '';
    return;
  }
  const ctrl = new AbortController();
  activeRead = ctrl;
  loading.value = true;
  error.value = '';
  try {
    const out = await api.backlogCoverage(props.projectId, props.unitId, props.generationId, ctrl.signal);
    if (ctrl.signal.aborted) return;
    report.value = out || null;
  } catch (e) {
    if (!ctrl.signal.aborted) {
      report.value = null;
      error.value = e?.message || '暂时无法读取条款覆盖率报告';
    }
  } finally {
    if (!ctrl.signal.aborted) loading.value = false;
  }
}

watch(() => [props.projectId, props.unitId, props.generationId, S.tick], load, { immediate: true });
onUnmounted(() => { activeRead?.abort(); });

const clauses = computed(() => report.value?.clauses || null);
const pages = computed(() => report.value?.protoPages || null);

function pctText(summary) {
  if (!summary || !summary.known) return '判不了';
  if (typeof summary.coveragePercent === 'number') return `${summary.coveragePercent.toFixed(1)}%`;
  if (!summary.total) return '判不了';
  return `${((summary.covered / summary.total) * 100).toFixed(1)}%`;
}

function toneOf(summary) {
  if (!summary || !summary.known) return 't-gray';
  if ((summary.uncovered || []).length === 0) return 't-ok';
  return 't-warn';
}
</script>

<template>
  <section class="bk-coverage" data-testid="backlog-coverage" aria-label="条款与原型覆盖率报告">
    <div class="row wrap bk-cov-head">
      <h5 style="margin: 0">条款与原型覆盖率</h5>
      <span class="spacer" />
      <button type="button" class="btn tiny" :disabled="loading" @click="load">
        {{ loading ? '刷新中…' : '刷新覆盖率' }}
      </button>
    </div>
    <p v-if="loading && !report" class="small muted" role="status" data-testid="backlog-coverage-loading">
      正在核算条款与原型页码覆盖率…
    </p>
    <p v-else-if="error" class="small t-warn" role="status" data-testid="backlog-coverage-error">
      判不了：{{ error }}
    </p>
    <template v-else-if="report">
      <div class="bk-cov-grid">
        <div class="bk-cov-card" data-testid="backlog-coverage-clauses">
          <div class="row wrap" style="gap: 6px; align-items: center">
            <strong class="small">需求条款覆盖</strong>
            <span class="tag" :class="toneOf(clauses)" style="font-size: 9.5px">{{ pctText(clauses) }}</span>
            <span v-if="clauses?.known" class="small muted">
              {{ clauses.covered }}/{{ clauses.total }} 条已覆盖
            </span>
            <span v-else class="small muted">锁定输入中未检出标准条款编号（判不了）</span>
          </div>
          <div v-if="clauses?.uncovered?.length" class="bk-cov-uncovered small">
            <span class="muted">未覆盖条款（{{ clauses.uncovered.length }}）：</span>
            <code v-for="id in clauses.uncovered.slice(0, 12)" :key="'uc-' + id" class="bk-cov-chip">{{ id }}</code>
            <span v-if="clauses.uncovered.length > 12" class="muted">等 {{ clauses.uncovered.length }} 条</span>
          </div>
        </div>
        <div class="bk-cov-card" data-testid="backlog-coverage-pages">
          <div class="row wrap" style="gap: 6px; align-items: center">
            <strong class="small">原型页码覆盖</strong>
            <span class="tag" :class="toneOf(pages)" style="font-size: 9.5px">{{ pctText(pages) }}</span>
            <span v-if="pages?.known" class="small muted">
              {{ pages.covered }}/{{ pages.total }} 页已覆盖
            </span>
            <span v-else class="small muted">锁定原型中未检出页码标记（判不了）</span>
          </div>
          <div v-if="pages?.uncovered?.length" class="bk-cov-uncovered small">
            <span class="muted">未覆盖页码（{{ pages.uncovered.length }}）：</span>
            <code v-for="pg in pages.uncovered.slice(0, 12)" :key="'up-' + pg" class="bk-cov-chip">{{ pg }}</code>
            <span v-if="pages.uncovered.length > 12" class="muted">等 {{ pages.uncovered.length }} 页</span>
          </div>
        </div>
      </div>

      <details v-if="(clauses?.items?.length || 0) > 0 || (pages?.items?.length || 0) > 0" class="bk-cov-details">
        <summary class="small muted">查看逐项追溯明细（条款 {{ clauses?.items?.length || 0 }} · 页码 {{ pages?.items?.length || 0 }}）</summary>
        <div v-if="clauses?.items?.length" class="bk-cov-table-wrap">
          <table class="tb" aria-label="条款覆盖明细">
            <thead>
              <tr><th>条款编号</th><th>状态</th><th>关联 Story</th><th>关联用例</th></tr>
            </thead>
            <tbody>
              <tr v-for="item in clauses.items" :key="'ci-' + item.clauseId">
                <td class="mono small">{{ item.clauseId }}</td>
                <td>
                  <span class="tag" :class="item.covered ? 't-ok' : 't-warn'" style="font-size: 9.5px">
                    {{ item.covered ? '已覆盖' : '未覆盖' }}
                  </span>
                </td>
                <td class="mono small">{{ (item.storyIds || []).join('、') || '—' }}</td>
                <td class="mono small">{{ (item.testIds || []).join('、') || '—' }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </details>
    </template>
  </section>
</template>

<style scoped>
.bk-coverage {
  margin: 12px 0;
  padding: 10px 12px;
  border: 1px solid var(--line-e);
  border-radius: 6px;
  background: var(--bg-inset);
}
.bk-cov-head {
  gap: 8px;
  align-items: center;
  margin-bottom: 8px;
}
.bk-cov-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(260px, 1fr));
  gap: 8px;
}
.bk-cov-card {
  padding: 8px 10px;
  border: 1px solid var(--line-e);
  border-radius: 6px;
  background: var(--bg-card);
}
.bk-cov-uncovered {
  margin-top: 6px;
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  align-items: center;
}
.bk-cov-chip {
  padding: 1px 5px;
  border-radius: 4px;
  background: var(--bg-inset);
  border: 1px solid var(--line-e);
  font-size: 11px;
}
.bk-cov-details {
  margin-top: 8px;
}
.bk-cov-details summary {
  cursor: pointer;
}
.bk-cov-table-wrap {
  margin-top: 6px;
  overflow-x: auto;
  max-height: 240px;
}
</style>
