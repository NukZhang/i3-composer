<script setup>
import { computed, onUnmounted, ref, shallowRef, watch } from 'vue';
import BacklogAuditActions from '../components/BacklogAuditActions.vue';
import { api } from '../api.js';
import BacklogRunTimeline, { backlogRunStepNames } from '../components/BacklogRunTimeline.vue';
import PageHeader from '../components/PageHeader.vue';
import { S } from '../store.js';

const projectId = ref(S.projId || '');
const query = ref('');
const rows = shallowRef(null);
const drafts = shallowRef([]);
const draftsMore = ref(false);
const draftAudit = shallowRef(null);
const audit = shallowRef(null);
const selected = ref(null);
const more = ref(false);
const busy = ref(false);
const error = ref('');
let currentRead;

function cancelRead() {
  currentRead?.abort();
  currentRead = null;
  busy.value = false;
}

async function read(load, apply) {
  cancelRead();
  const task = new AbortController();
  currentRead = task;
  busy.value = true;
  error.value = '';
  try {
    const result = await load(task.signal);
    if (currentRead === task) apply(result);
  } catch (problem) {
    if (currentRead === task) error.value = problem.message;
  } finally {
    if (currentRead === task) {
      currentRead = null;
      busy.value = false;
    }
  }
}

function findRuns() {
  rows.value = null;
  drafts.value = [];
  draftsMore.value = false;
  draftAudit.value = null;
  audit.value = null;
  selected.value = null;
  more.value = false;
  if (!projectId.value) {
    cancelRead();
    error.value = '';
    return;
  }
  const exact = query.value.trim();
  read(signal => api.backlogAuditRuns(projectId.value, exact, signal), result => {
    rows.value = result.runs;
    more.value = result.more;
    drafts.value = result.drafts ?? [];
    draftsMore.value = result.draftsMore === true;
    if (exact && result.runs.length === 1) openRun(result.runs[0]);
  });
}

const rowKey = row => row ? JSON.stringify([row.unitId, row.generationId, row.runId]) : '';
function openRun(row) {
  selected.value = row;
  audit.value = null;
  draftAudit.value = null;
  read(signal => api.backlogRunAudit(projectId.value, row.unitId, row.generationId, row.runId, signal), result => {
    audit.value = result;
  });
}

function openDraft(row) {
  selected.value = row;
  audit.value = null;
  draftAudit.value = null;
  read(signal => api.backlogDraftAudit(projectId.value, row.unitId, row.generationId, signal), result => {
    draftAudit.value = result;
  });
}

watch(projectId, () => {
  query.value = '';
  findRuns();
}, { immediate: true });
onUnmounted(cancelRead);

const links = computed(() => {
  const record = audit.value;
  if (!record) return {};
  const target = [record.projectId, record.unitId, record.generationId, record.runId];
  return {
    inputs: record.snapshot ? { href: '#audit-snapshot' } : null,
    'source-check': record.sourceChecks?.length ? { href: '#audit-source-checks' } : null,
    'test-report': record.tests ? { href: '#audit-test-report' } : null,
    commit: record.commit ? { href: '#audit-commit' } : null,
    'image-build': record.imageDigest ? { href: '#audit-image' } : null,
    workspace: !record.historicalUnit ? { href: api.backlogRunWorkspaceURL(...target), download: true } : null,
    'test-log': !record.historicalUnit ? { href: api.backlogRunTestLogURL(...target), download: true } : null,
    'build-log': !record.historicalUnit ? { href: api.backlogRunBuildLogURL(...target), download: true } : null,
    preview: record.instance && !record.historicalUnit ? { href: api.backlogRunPreviewURL(...target), newTab: true } : null,
  };
});
const environments = { dev: '开发', test: '测试' };
const timeFormat = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'medium' });
function displayTime(value) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? '判不了' : timeFormat.format(date);
}
</script>

<template>
  <PageHeader title="执行审计" />
  <form class="card row wrap audit-search" @submit.prevent="findRuns">
    <label for="audit-project">项目</label>
    <select id="audit-project" v-model="projectId">
      <option value="">选择项目</option>
      <option v-for="project in S.projects" :key="project.id" :value="project.id">{{ project.name }}</option>
    </select>
    <label for="audit-run">执行 ID</label>
    <input id="audit-run" v-model="query" autocomplete="off" placeholder="留空查看近期执行">
    <button class="btn small" type="submit" :disabled="!projectId">查询</button>
  </form>

  <p v-if="busy" role="status" class="small muted">正在读取审计记录…</p>
  <p v-if="error" role="alert" class="small t-err">{{ error }}</p>
  <section v-if="rows" aria-label="执行记录" class="card audit-results">
    <p v-if="!rows.length" class="small muted">本项目暂无执行记录。</p>
    <ul v-else class="audit-runs">
      <li v-for="row in rows" :key="rowKey(row)">
        <button class="btn ghost audit-run" type="button" :aria-pressed="rowKey(selected) === rowKey(row)" @click="openRun(row)">
          <span>{{ row.unitName || row.unitId }} · {{ environments[row.environment] || row.environment }}</span>
          <code>{{ row.runId }}</code>
          <time :datetime="row.requestedAt">{{ displayTime(row.requestedAt) }}</time>
        </button>
      </li>
    </ul>
    <p v-if="more" class="small muted">显示最近 100 次执行。可按执行 ID 查询更早的记录。</p>
  </section>

  <section v-if="drafts.length" aria-label="草稿操作记录" class="card audit-results">
    <h2 class="audit-drafts-heading">草稿操作记录</h2>
    <ul class="audit-runs">
      <li v-for="row in drafts" :key="rowKey(row)">
        <button class="btn ghost audit-run" type="button" :aria-pressed="rowKey(selected) === rowKey(row)" @click="openDraft(row)">
          <span>{{ row.unitName || row.unitId }}</span>
          <code>{{ row.generationId }}</code>
          <time :datetime="row.latestAt">{{ displayTime(row.latestAt) }}</time>
        </button>
      </li>
    </ul>
    <p v-if="draftsMore" class="small muted">显示最近 100 个有操作记录的草稿。</p>
  </section>

  <section v-if="draftAudit" class="card audit-record" :aria-label="'草稿审计 ' + draftAudit.generationId">
    <h2>草稿审计</h2>
    <code>{{ draftAudit.generationId }}</code>
    <BacklogAuditActions :actions="draftAudit.actions" />
  </section>

  <section v-if="audit" class="card audit-record" :aria-label="'执行审计 ' + audit.runId">
    <div class="row wrap audit-search">
      <h2>执行证据</h2>
      <button class="btn tiny" type="button" @click="openRun(selected)">刷新证据</button>
    </div>
    <p v-if="audit.historicalUnit" class="small muted">此执行对应历史登记，可查看账本摘要。</p>
    <code>{{ audit.runId }}</code>
    <dl class="audit-metadata">
      <dt>锁定快照</dt>
      <dd id="audit-snapshot"><template v-if="audit.snapshot">#{{ audit.snapshot.seq }} <code>{{ audit.snapshot.hash }}</code></template><template v-else>判不了</template></dd>
      <dt>Backlog 确认</dt>
      <dd>{{ audit.confirmationSeq ? '#' + audit.confirmationSeq : '判不了' }}</dd>
      <template v-if="audit.snapshot?.pins?.length">
        <dt>锁定输入</dt>
        <dd class="row wrap">
          <template v-for="pin in audit.snapshot.pins" :key="pin.kind">
            <span v-if="audit.historicalUnit">{{ pin.kind.toUpperCase() }} {{ pin.version }}</span>
            <a v-else class="btn tiny"
              :href="api.backlogSnapshotInputURL(audit.projectId, audit.unitId, audit.snapshot.seq, pin.kind)"
              target="_blank" rel="noopener noreferrer">{{ pin.kind.toUpperCase() }} {{ pin.version }}</a>
          </template>
        </dd>
      </template>
      <template v-if="audit.sourceChecks?.length">
        <dt>源码检查</dt>
        <dd id="audit-source-checks" class="row wrap">
          <span v-for="step in audit.sourceChecks" :key="step.command"><code>go {{ step.command }}</code> {{ step.passed ? '通过' : '失败' }}</span>
        </dd>
      </template>
      <template v-if="audit.tests">
        <dt>自动测试</dt>
        <dd id="audit-test-report">
          通过 {{ audit.tests.passed }} · 失败 {{ audit.tests.failed }} · 未执行 {{ audit.tests.notRun }} · 未完成 {{ audit.tests.incomplete }}
        </dd>
      </template>
      <template v-if="audit.commit">
        <dt>提交</dt><dd id="audit-commit"><code>{{ audit.commit }}</code></dd>
      </template>
      <!-- ISS-06：四类证据各自一条结论。判不了的画灰，不画绿。 -->
      <template v-if="audit.evidenceGates?.length">
        <dt>证据闸</dt>
        <dd id="audit-evidence-gates" class="row wrap">
          <span v-for="gate in audit.evidenceGates" :key="gate.key" class="tag"
            :class="gate.unknown ? 't-gray' : (gate.ok ? 't-ok' : 't-err')"
            :title="gate.detail">{{ gate.label }} · {{ gate.unknown ? '判不了' : (gate.ok ? '通过' : '未通过') }}</span>
        </dd>
      </template>
      <template v-if="audit.imageDigest">
        <dt>镜像</dt><dd id="audit-image"><code>{{ audit.imageDigest }}</code></dd>
      </template>
      <template v-if="audit.retry">
        <dt>重试来源</dt>
        <dd><code>{{ audit.retry.parentRunId }}</code> · 失败事实 #{{ audit.retry.failedSeq }} ·
          从{{ backlogRunStepNames[audit.retry.stage] || audit.retry.stage }}重试</dd>
      </template>
      <template v-if="audit.runtimeAttempt">
        <dt>启动重试</dt><dd><code>{{ audit.runtimeAttempt }}</code></dd>
        <dt>最近启动失败（最多 {{ audit.runtimeFailureLimit }} 条）</dt>
        <dd><ul>
          <li v-for="failure in audit.runtimeFailures" :key="failure.seq">
            #{{ failure.seq }} <time :datetime="failure.at">{{ displayTime(failure.at) }}</time>
          </li>
        </ul></dd>
      </template>
      <template v-if="audit.instance">
        <dt>实例</dt><dd><code>{{ audit.instance.containerId }}</code></dd>
        <dt>记录的健康检查</dt>
        <dd>HTTP {{ audit.instance.healthStatus }} <time :datetime="audit.instance.recordedAt">{{ displayTime(audit.instance.recordedAt) }}</time></dd>
      </template>
      <template v-if="audit.productionStatus === 'unknown'">
        <dt>生产发布批次</dt>
        <dd>判不了，缺少本次执行与生产发布的关联记录。</dd>
      </template>
    </dl>
    <BacklogRunTimeline :timeline="audit.timeline" :links="links" />
    <BacklogAuditActions :actions="audit.actions" />
  </section>
</template>

<style scoped>
.audit-search, .audit-metadata dd { gap: 8px; }
.audit-search :is(select, input) { max-width: 100%; font: inherit; }
.audit-results, .audit-record { margin-top: 12px; }
.audit-runs { list-style: none; padding: 0; margin: 0; }
.audit-runs li + li { border-top: 1px solid var(--line-e); }
.audit-run { align-items: start; display: grid; gap: 3px; justify-content: start; text-align: start; width: 100%; }
.audit-run[aria-pressed="true"] { background: var(--bg-sel); }
.audit-record h2, .audit-drafts-heading { font-size: 16px; margin: 0 0 6px; }
.audit-metadata { display: grid; gap: 6px 14px; grid-template-columns: max-content minmax(0, 1fr); }
.audit-metadata dd { margin: 0; }
.audit-record code, .audit-run code { overflow-wrap: anywhere; }
.audit-search :focus-visible, .audit-run:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
</style>
