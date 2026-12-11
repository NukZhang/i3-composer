<script>
export const backlogRunStepNames = {
  request: '预约执行', generate: '生成工作区', check: '源码检查', tests: '自动测试',
  commit: '提交代码', recover: '核对已有实例', build: '构建制品', runtime: '启动与预览', workflow: '工作流',
};
</script>

<script setup>
import { computed, useId } from 'vue';

const props = defineProps({
  timeline: { type: Object, required: true },
  links: { type: Object, required: true },
  interventionStep: { type: String, default: '' },
});

const headingId = useId();
const visibleTimeline = computed(() => {
  const { timeline, interventionStep } = props;
  if (!interventionStep) return timeline;
  const steps = timeline.steps ?? [];
  const overlay = { id: interventionStep, state: 'intervention' };
  return {
    currentStep: interventionStep,
    steps: steps.some(step => step.id === interventionStep)
      ? steps.map(step => step.id === interventionStep ? { ...step, ...overlay } : step)
      : [...steps, overlay],
  };
});
const states = {
  waiting: ['等待中', 't-gray'],
  running: ['执行中', 't-info'],
  passed: ['已通过', 't-ok'],
  failed: ['失败', 't-err'],
  clarification: ['待澄清', 't-warn'],
  intervention: ['待介入', 't-warn'],
  unknown: ['判不了', 't-gray'],
};
const timeFields = [['startedAt', '开始'], ['finishedAt', '结束']];
const evidenceNames = {
  inputs: '锁定输入证据',
  workspace: '下载工作区证据',
  'source-check': '查看源码检查证据',
  'test-report': '查看测试报告证据',
  'test-log': '下载测试日志证据',
  commit: '提交',
  'image-build': '查看镜像构建证据',
  'build-log': '下载构建日志',
  binary: '二进制摘要',
  image: '镜像摘要',
  preview: '查看预览证据（新标签页）',
};
const valueEvidence = new Set(['commit', 'binary', 'image']);
const timeFormat = new Intl.DateTimeFormat('zh-CN', {
  month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false,
});

function displayTime(value) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? '判不了' : timeFormat.format(date);
}

function shortValue(value) {
  return value.length > 24 ? value.slice(0, 20) + '…' : value;
}
</script>

<template>
  <section class="run-timeline" data-testid="backlog-run-timeline" :aria-labelledby="headingId">
    <h6 :id="headingId">执行时间线</h6>
    <p v-if="!visibleTimeline.steps?.length" class="small muted">判不了，暂无时间线证据。</p>
    <ol v-else class="timeline-steps" role="list">
      <li v-for="step in visibleTimeline.steps" :key="step.id" :data-step="step.id" :data-state="step.state"
        :aria-current="step.id === visibleTimeline.currentStep ? 'step' : undefined">
        <div class="row wrap timeline-step-heading">
          <strong>{{ backlogRunStepNames[step.id] || step.id }}</strong>
          <span class="tag" :class="(states[step.state] || states.unknown)[1]">{{ (states[step.state] || states.unknown)[0] }}</span>
          <span v-if="step.id === visibleTimeline.currentStep" class="small">当前步骤</span>
        </div>
        <div class="row wrap small muted timeline-meta">
          <span v-if="step.actor">执行方 {{ step.actor }}</span>
          <span v-if="step.agent">Agent {{ step.agent }}</span>
          <span v-for="[field, label] in timeFields" :key="field">
            {{ label }}
            <time v-if="step[field]" :datetime="step[field]" :title="step[field]">{{ displayTime(step[field]) }}</time>
            <span v-else>未记录</span>
          </span>
        </div>
        <p v-if="step.error" class="small timeline-error" :data-error-code="step.error.code">
          <code v-if="step.error.code">{{ step.error.code }}</code> <span>{{ step.error.summary }}</span>
        </p>
        <ul v-if="step.evidence?.length" class="row wrap timeline-evidence" role="list" aria-label="步骤证据">
          <li v-for="(item, index) in step.evidence" :key="index" :data-evidence="item.kind">
            <a v-if="links[item.kind]" class="btn tiny" :href="links[item.kind].href"
              :download="links[item.kind].download ? '' : undefined"
              :target="links[item.kind].newTab ? '_blank' : undefined"
              :rel="links[item.kind].newTab ? 'noopener noreferrer' : undefined">
              {{ item.kind === 'commit' ? '查看提交证据' : evidenceNames[item.kind] }}
            </a>
            <code v-else-if="valueEvidence.has(item.kind) && item.value" class="small" :title="item.value">
              {{ evidenceNames[item.kind] }} {{ shortValue(item.value) }}
            </code>
            <span v-else-if="item.kind === 'preview'" class="small muted">预览证据暂不可打开</span>
            <span v-else class="small muted">{{ evidenceNames[item.kind] || '证据' }} · 暂不可核对</span>
          </li>
        </ul>
      </li>
    </ol>
  </section>
</template>

<style scoped>
.run-timeline { margin: 12px 0; }
.run-timeline h6 { margin: 0 0 5px; font-size: 13px; }
.timeline-steps, .timeline-evidence { margin: 0; padding: 0; list-style: none; }
.timeline-steps > li { padding: 6px 8px; border-inline-start: 2px solid var(--line-e); }
.timeline-steps > li[aria-current="step"] { border-color: var(--accent); background: var(--bg-sel); }
.timeline-step-heading, .timeline-meta { gap: 3px 8px; }
.timeline-meta, .timeline-evidence, .timeline-error { margin-top: 3px; }
.timeline-error { margin-bottom: 0; color:var(--err-2); }
.timeline-evidence { gap: 4px 8px; }
.timeline-evidence a:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
</style>
