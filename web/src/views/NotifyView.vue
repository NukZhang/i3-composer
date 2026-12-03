<script setup>
import PageHeader from '../components/PageHeader.vue';
import { S, unitById } from '../store.js';

const environmentNames = { dev: '开发', test: '测试' };

function unitName(id) {
  const u = unitById(id);
  return u ? u.name : id;
}
function go(n) {
  S.pbcId = n.unit === 'agents' ? S.pbcId : n.unit || S.pbcId;
  S.view = n.unit === 'agents' ? 'workers' : 'plan';
}

function localHref(value) {
  if (typeof value !== 'string' || !value.trim()) return '';
  try {
    const url = new URL(value, window.location.href);
    return url.origin === window.location.origin && url.protocol === window.location.protocol ? value : '';
  } catch {
    return '';
  }
}
function receiptStatus(receipt) {
  if (receipt.status === 'failed') return '执行失败';
  if (receipt.validity?.status === 'changed') return '历史执行 · 版本已过期';
  if (receipt.validity?.status === 'unknown') return '执行已记录 · 当前版本判不了';
  return '自动步骤通过';
}

function historicalPreview(receipt) {
  return ['changed', 'unknown'].includes(receipt.validity?.status);
}
</script>

<template>
  <PageHeader title="通知中心" sub="查看 Backlog 执行回执、受阻、打 tag、部署与 Agent 发布记录。通知只到站内。" />
  <div v-if="!S.notifications.length" class="card"><div class="empty">暂无通知</div></div>
  <ul v-else class="card notification-list" aria-label="站内通知">
    <li v-for="(n, index) in S.notifications" :key="n.id ?? index" class="notification">
      <article v-if="n.receipt" :aria-label="'Backlog 执行回执 ' + n.receipt.runId">
        <header class="row wrap">
          <span class="tag" :class="n.receipt.status === 'failed' ? 't-err' : n.receipt.validity?.status === 'current' ? 't-ok' : 't-warn'">
            {{ receiptStatus(n.receipt) }}
          </span>
          <strong class="notification-text">{{ n.text }}</strong>
          <span class="spacer" />
          <time class="small muted">{{ n.at }}</time>
        </header>
        <p v-if="n.receipt.validity?.reason" class="small t-warn">{{ n.receipt.validity.reason }}</p>
        <dl class="receipt-facts">
          <template v-if="n.receipt.status === 'failed' && n.receipt.failureStage">
            <dt>失败阶段</dt><dd><span class="tag t-err" data-testid="backlog-receipt-failure-stage">{{ n.receipt.failureStage }}</span></dd>
          </template>
          <dt>单元</dt><dd>{{ unitName(n.unit) }}</dd>
          <dt>Backlog 版本</dt><dd><code>{{ n.receipt.generationId }}</code> · 确认 #{{ n.receipt.confirmationSeq }}</dd>
          <dt>执行</dt><dd><code>{{ n.receipt.runId }}</code></dd>
          <dt>目标环境</dt><dd>{{ environmentNames[n.receipt.environment] || n.receipt.environment }}</dd>
          <template v-if="n.receipt.workspaceDigest"><dt>代码工作区摘要</dt><dd><code>{{ n.receipt.workspaceDigest }}</code></dd></template>
          <template v-if="n.receipt.commit"><dt>提交</dt><dd><code>{{ n.receipt.commit }}</code></dd></template>
          <template v-if="n.receipt.imageDigest"><dt>镜像摘要</dt><dd><code>{{ n.receipt.imageDigest }}</code></dd></template>
          <template v-if="n.receipt.containerId"><dt>执行时启动的容器</dt><dd><code>{{ n.receipt.containerId }}</code></dd></template>
        </dl>
        <p v-if="n.receipt.tests" class="row wrap small receipt-summary">
          <strong>自动测试</strong>
          <span>通过 {{ n.receipt.tests.passed }} · 失败 {{ n.receipt.tests.failed }} · 未执行 {{ n.receipt.tests.notRun }} · 未完成 {{ n.receipt.tests.incomplete }}</span>
        </p>
        <p v-else class="row wrap small receipt-summary">
          <strong>自动测试</strong>
          <span class="muted">
            <template v-if="n.receipt.recordedAcceptancePassed">账本记录 {{ n.receipt.recordedAcceptancePassed }} 项验收通过，</template>完整统计判不了
          </span>
        </p>
        <p class="row wrap small receipt-summary">
          <strong>人工验证</strong>
          <template v-if="n.receipt.manual">
            <span v-if="n.receipt.manual.total === 0" class="muted">无需人工验证</span>
            <span v-else class="muted">共 {{ n.receipt.manual.total }} 项</span>
            <span v-if="n.receipt.manual.pending > 0" class="tag t-warn">待人工验证 {{ n.receipt.manual.pending }} 项</span>
            <span v-if="n.receipt.manual.failed > 0" class="tag t-err">人工验证未通过 {{ n.receipt.manual.failed }} 项</span>
            <template v-if="n.receipt.manual.pending === 0 && n.receipt.manual.failed === 0">
              <span v-if="n.receipt.status === 'passed' && n.receipt.validity?.status === 'current'" class="tag t-ok">业务验收完成</span>
              <span v-else-if="n.receipt.status === 'passed' && n.receipt.validity?.status === 'changed' && n.receipt.manual.total > 0">
                历史人工验证已通过
              </span>
              <span v-else-if="n.receipt.manual.total > 0">人工验证已完成</span>
            </template>
          </template>
          <span v-else class="muted">判不了</span>
        </p>
        <div class="row wrap receipt-actions">
          <a v-if="localHref(n.href)" class="btn small" :href="localHref(n.href)">
            {{ n.receipt.status === 'failed' ? '查看并处理本轮失败' : '查看运行详情' }}
          </a>
          <a v-if="n.receipt.status === 'passed' && localHref(n.receipt.previewURL)" class="btn small"
            :href="localHref(n.receipt.previewURL)" target="_blank" rel="noopener noreferrer">
            打开交互预览（新标签页）
          </a>
          <span v-if="n.receipt.status === 'passed' && localHref(n.receipt.previewURL)" class="small muted">
            <template v-if="historicalPreview(n.receipt)">历史预览只读，</template>打开时核对容器当前状态
          </span>
        </div>
      </article>
      <button v-else type="button" class="row wrap notification-legacy" @click="go(n)">
        <span class="notification-dot" aria-hidden="true" />
        <span class="tag t-warn">{{ n.type }}</span>
        <span class="notification-text">{{ n.text }}</span>
        <span class="spacer" />
        <span class="small muted">{{ n.at }}</span>
      </button>
    </li>
  </ul>
</template>

<style scoped>
.notification-list { list-style: none; margin-top: 0; }
.notification { padding: 10px 0; overflow-wrap: anywhere; }
.notification + .notification { border-top: 1px solid var(--line-e); }
.notification-text { font-size: 12.5px; }
.notification-legacy { width: 100%; border: 0; padding: 0; background: transparent; color: inherit; font: inherit; text-align: start; cursor: pointer; }
.notification-legacy:hover .notification-text { text-decoration: underline; }
.notification-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--accent-deep); }
.notification :is(a, button):focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.receipt-facts { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 4px 10px; margin: 8px 0; }
.receipt-facts dt { color: var(--tx-7); }
.receipt-facts dd { margin: 0; }
.receipt-summary { margin: 6px 0; }
.receipt-actions { margin-top: 10px; }
.receipt-actions:empty { display: none; }
</style>
