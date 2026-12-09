<script setup>
defineProps({
  report: { type: Object, required: true },
  checks: { type: Map, required: true },
  logURL: { type: String, required: true },
});

const outcomes = {
  passed: ['通过', 't-ok'],
  failed: ['失败', 't-err'],
  notRun: ['未执行', 'muted'],
  incomplete: ['未完成', 't-warn'],
};
</script>

<template>
  <section aria-label="自动测试报告">
    <h6>自动测试报告</h6>
    <dl class="report-facts">
      <dt>代码版本</dt><dd><code>{{ report.workspaceDigest }}</code></dd>
      <dt>Backlog</dt><dd>{{ report.generationId }} · 确认 #{{ report.confirmationSeq }}</dd>
      <dt>测试代码版本</dt><dd><code>{{ report.testCodeDigest || '判不了' }}</code></dd>
      <dt>执行时间</dt><dd>{{ report.executedAt || '判不了' }}</dd>
      <!-- ISS-06：这一轮测试真跑的命令。旧账本没有这一项时写判不了。 -->
      <dt>执行命令</dt>
      <dd data-testid="test-report-command">
        <template v-if="report.testCommand">
          <code>{{ report.testCommand }}</code><span v-if="report.testCommandOutcome === 'failed'" class="t-err"> · 执行失败</span>
        </template>
        <span v-else class="muted">判不了：这份测试报告没有回传命令。</span>
      </dd>
    </dl>
    <p class="small">通过 {{ report.passed }} · 失败 {{ report.failed }} · 未执行 {{ report.notRun }} · 人工验证项 {{ report.manual }}</p>
    <p v-if="report.incomplete" class="small t-warn">未完成 {{ report.incomplete }}</p>
    <p v-if="report.error" class="small t-err">{{ report.error }}</p>
    <a v-if="report.logDigest" class="btn small" :href="logURL" download>下载测试日志</a>
    <span v-if="report.logTruncated" class="small muted"> 日志保留前 256 KiB</span>
    <details v-for="row in report.cases" :key="row.package + '/' + row.name" class="report-case">
      <summary>
        <code>{{ row.testId || row.name }}</code>
        {{ checks.get(row.testId)?.title }}
        <span :class="outcomes[row.status]?.[1]">{{ outcomes[row.status]?.[0] || '判不了' }}</span>
      </summary>
      <dl class="report-facts">
        <template v-if="checks.get(row.testId)?.storyIds?.length">
          <dt>关联 Story</dt><dd>{{ checks.get(row.testId).storyIds.join('、') }}</dd>
        </template>
        <dt>预期结果</dt><dd>{{ row.expectedHttp ? 'HTTP ' + row.expectedHttp : '测试断言通过' }}</dd>
        <dt>执行结果</dt><dd>{{ outcomes[row.status]?.[0] || '判不了' }}</dd>
        <template v-if="row.actual && row.status !== 'passed'"><dt>诊断</dt><dd>{{ row.actual }}</dd></template>
        <template v-if="row.logLine"><dt>日志位置</dt><dd>第 {{ row.logLine }} 行</dd></template>
        <template v-else-if="row.actual && report.logTruncated"><dt>日志位置</dt><dd>该行超出保留范围</dd></template>
      </dl>
    </details>
  </section>
</template>

<style scoped>
.report-facts { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 4px 12px; font-size: 12px; }
.report-facts dt { color: var(--tx-9); }
.report-facts dd { margin: 0; overflow-wrap: anywhere; }
.report-facts dd code { white-space: normal; overflow-wrap: anywhere; }
.report-case { margin-top: 6px; font-size: 12px; }
.report-case summary { cursor: pointer; }
</style>
