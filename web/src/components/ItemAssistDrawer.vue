<script setup>
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue';
import { api } from '../api.js';
import { md2html } from '../md.js';

// 工作项右侧协作对话抽屉（#IL1P9Q / #IL1PGB）。
// 配置模型（s.WorkerModel）后真实调用大模型回复并展示模型名、耗时与 token 消耗；
// 未配置模型时诚实标注规则引导，绝不伪造 AI 产出。
const props = defineProps({
  itemId: { type: String, required: true },
  pbc: { type: String, required: true },
  notes: { type: Array, default: () => [] },
  guidance: { type: Object, default: null },
  conversationHref: { type: String, default: '' },
  canWrite: { type: Boolean, default: true },
  canRun: { type: Boolean, default: true },
  busy: { type: Boolean, default: false },
  aiBusy: { type: Boolean, default: false },
  specLocked: { type: Boolean, default: false },
  specLockedReason: { type: String, default: '' },
});

const emit = defineEmits(['close', 'updated', 'quick-admit-run', 'ai-specify', 'ai-plan', 'open-spec', 'verify', 'run', 'focus-clarify', 'clarify-submitted']);

const text = ref('');
const mode = ref('steer');
const sending = ref(false);
const listEl = ref(null);
// 抽屉内独立提示槽：避免全局底部悬浮 #toast 遮挡模式下拉框与发送按钮。
const drawerNotice = ref(null);
let noticeTimer = null;

function clearNotice() {
  if (noticeTimer) {
    clearTimeout(noticeTimer);
    noticeTimer = null;
  }
  drawerNotice.value = null;
}

function showNotice(message, kind = 'ok') {
  clearNotice();
  drawerNotice.value = { text: message, kind };
  noticeTimer = setTimeout(() => {
    drawerNotice.value = null;
    noticeTimer = null;
  }, 3200);
}

async function scrollToBottom(smooth = true) {
  await nextTick();
  const scrollNow = () => {
    const el = listEl.value;
    if (!el) return;
    if (typeof el.scrollTo === 'function') {
      el.scrollTo({ top: el.scrollHeight, behavior: smooth ? 'smooth' : 'auto' });
    } else {
      el.scrollTop = el.scrollHeight;
    }
  };
  if (typeof requestAnimationFrame === 'function') {
    requestAnimationFrame(scrollNow);
  } else {
    scrollNow();
  }
}

const pending = computed(() => props.guidance?.pendingDecision || null);
const modelConfigured = computed(() => !!props.guidance?.modelConfigured);
const modelName = computed(() => props.guidance?.modelName || '');

const canQuickAdmit = computed(() => {
  if (props.specLocked || !props.canRun || pending.value?.kind !== 'admit') return false;
  const missing = props.guidance?.suggestions?.missingKeys || [];
  if (missing.some((k) => k === 'target' || k.startsWith('backlog:') || k.startsWith('conflict:'))) {
    return false;
  }
  const hasData = (props.guidance?.currentInputs?.data?.length || 0) > 0
    || (props.guidance?.suggestions?.data?.length || 0) > 0;
  return hasData;
});
const canClarifyFromDrawer = computed(() => !props.specLocked && props.canWrite && pending.value?.kind === 'ai_clarify');

watch(
  () => {
    const last = props.notes[props.notes.length - 1];
    return [props.notes.length, last?.seq || '', last?.text || '', sending.value, props.aiBusy];
  },
  () => {
    scrollToBottom(true);
  },
);

onMounted(() => {
  scrollToBottom(false);
});

onUnmounted(() => {
  clearNotice();
});

function formatMs(ms) {
  if (!ms) return '';
  return ms >= 1000 ? (ms / 1000).toFixed(1) + 's' : ms + 'ms';
}

function fillTemplate() {
  const sugData = (props.guidance?.suggestions?.data || []).join(', ');
  const accBy = props.guidance?.suggestions?.acceptBy || 'BA 业务';
  const compBy = props.guidance?.suggestions?.complyBy || 'SA 系统';
  text.value = [
    `数据范围：${sugData || 'schema.table.column'}`,
    `验收人：${accBy}`,
    `合规背责人：${compBy}`,
  ].join('\n');
}

async function send() {
  const content = text.value.trim();
  if (!content || sending.value || props.aiBusy || !props.canWrite) return;
  sending.value = true;
  scrollToBottom(true);
  try {
    const res = await api.itemAssist(props.itemId, {
      action: 'note',
      mode: mode.value,
      text: content,
    }, props.pbc);
    text.value = '';
    showNotice(res?.inputsUpdated ? '已记录并自动提取准入字段到账本' : '已发送到协作账本', 'ok');
    emit('updated', res);
    await scrollToBottom(true);
  } catch (e) {
    showNotice(e.message || '发送失败，请重试', 'err');
  } finally {
    sending.value = false;
  }
}

async function submitAsClarify() {
  const content = text.value.trim();
  if (!content || sending.value || props.aiBusy || !canClarifyFromDrawer.value) return;
  sending.value = true;
  scrollToBottom(true);
  try {
    const res = await api.itemAssist(props.itemId, {
      action: 'clarify_answer',
      mode: mode.value,
      text: content,
      autoPlan: true,
    }, props.pbc);
    text.value = '';
    showNotice(res?.planGenerated ? '澄清拍板已落账，AI 已生成方案与任务（plan.md）' : '澄清拍板已落账', 'ok');
    emit('clarify-submitted', res);
    emit('updated', res);
    await scrollToBottom(true);
  } catch (e) {
    showNotice(e.message || '澄清拍板提交失败', 'err');
  } finally {
    sending.value = false;
  }
}

function onKeydown(e) {
  if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
    e.preventDefault();
    send();
  }
}
</script>

<template>
  <aside class="card assist-drawer" data-testid="item-assist-drawer">
    <div class="ch assist-head">
      <span class="tag" :class="modelConfigured ? 't-ok' : 't-gray'">
        {{ modelConfigured ? 'AI · ' + modelName : '未接模型' }}
      </span>
      <h3>{{ itemId }} 协作对话</h3>
      <span class="spacer" style="flex: 1" />
      <a v-if="conversationHref" class="btn small ghost" :href="conversationHref">全屏对话台</a>
      <button type="button" class="btn small ghost" @click="emit('close')">收起</button>
    </div>

    <div
      v-if="drawerNotice"
      class="assist-notice"
      :class="drawerNotice.kind"
      :role="drawerNotice.kind === 'err' ? 'alert' : 'status'"
      aria-live="polite"
      data-testid="drawer-notice"
    >
      <span class="assist-notice-text">{{ drawerNotice.text }}</span>
      <button type="button" class="assist-notice-close" aria-label="关闭提示" @click="clearNotice">×</button>
    </div>

    <div ref="listEl" class="assist-body">
      <div class="assist-bubble system">
        <div class="assist-meta">
          <span>{{ modelConfigured ? 'AI 协作助理（' + modelName + '）' : '系统规则引导' }}</span>
          <span v-if="specLocked" class="tag t-gray assist-mode-tag" data-testid="drawer-spec-locked-note">Spec 只读</span>
        </div>
        <div v-if="specLocked">
          {{ specLockedReason || '当前工作项 Spec 已锁定只读，此对话仅用于查阅问答与记录验收意见，不会修改已锁定的规格与方案。' }}
        </div>
        <div v-else-if="pending">
          <b>{{ pending.stage }}</b>：{{ pending.title }}。{{ pending.summary }}
        </div>
        <div v-else>
          在这里可以直接和 AI 讨论需求与架构（已自动携带 BRD、AD、spec.md 与本 Story 上下文），有疑问随时追问，确认后即可按阶段推进。
        </div>
      </div>

      <div
        v-for="(note, idx) in notes"
        :key="(note.seq || idx) + '-' + note.kind"
        class="assist-bubble"
        :class="note.kind === 'ai' ? 'ai' : note.kind === 'system' ? 'system' : 'user'"
      >
        <div class="assist-meta">
          <span>{{ note.kind === 'ai' ? ('AI · ' + (note.model || note.by || '模型')) : note.kind === 'system' ? '系统引导' : (note.by || '你') }}</span>
          <span v-if="note.mode" class="tag t-gray assist-mode-tag">{{ note.mode === 'queue' ? '排队' : '插话' }}</span>
          <span v-if="note.kind === 'ai' && (note.ms || note.tokens)" class="tag t-ok assist-mode-tag">
            {{ formatMs(note.ms) }}{{ note.tokens ? ' · ' + note.tokens + ' tok' : '' }}
          </span>
          <span v-if="note.at" class="muted">{{ note.at }}</span>
        </div>
        <div v-if="note.kind === 'ai'" class="pv assist-md" v-html="md2html(note.text)" />
        <div v-else class="assist-text">{{ note.text }}</div>
      </div>

      <div v-if="sending || aiBusy" class="assist-bubble system">
        <div class="assist-meta">正在处理…</div>
        <div>{{ modelConfigured ? '正在调用 ' + modelName + ' 结合 BRD / AD 推演，请稍候…' : '正在写入账本…' }}</div>
      </div>
    </div>

    <div class="assist-quick row wrap">
      <button
        v-if="modelConfigured && canWrite && !specLocked"
        type="button"
        class="btn small"
        :class="{ primary: pending?.kind !== 'ai_plan_ready' && pending?.kind !== 'ai_clarify' }"
        data-testid="drawer-ai-specify"
        :disabled="busy || sending || aiBusy"
        @click="emit('ai-specify')"
      >AI 生成 Spec 与澄清</button>
      <button
        v-if="canClarifyFromDrawer"
        type="button"
        class="btn small primary"
        data-testid="drawer-focus-clarify"
        :disabled="busy || sending || aiBusy"
        @click="emit('focus-clarify')"
      >定位到 STEP 2 澄清表单</button>
      <button
        v-if="modelConfigured && canWrite && !specLocked"
        type="button"
        class="btn small"
        :class="{ primary: pending?.kind === 'ai_plan_ready' }"
        data-testid="drawer-ai-plan"
        :disabled="busy || sending || aiBusy"
        @click="emit('ai-plan')"
      >AI 生成方案与任务</button>
      <button
        v-if="canQuickAdmit"
        type="button"
        class="btn small"
        :disabled="busy || sending || aiBusy"
        @click="emit('quick-admit-run')"
      >按建议值确认并发起</button>
      <button
        v-if="!specLocked && pending?.kind === 'admit' && canWrite"
        type="button"
        class="btn small"
        :disabled="sending || aiBusy"
        @click="fillTemplate"
      >填入准入字段模板</button>
      <button
        v-if="pending?.kind === 'clarification' || pending?.kind === 'plan_review' || pending?.kind === 'plan_revise'"
        type="button"
        class="btn small"
        @click="emit('open-spec')"
      >定位到规格交付区</button>
      <button
        v-if="pending?.kind === 'tag'"
        type="button"
        class="btn small primary"
        @click="emit('verify')"
      >去验证页验收打 tag</button>
      <button
        v-if="pending?.kind === 'intervene'"
        type="button"
        class="btn small primary"
        :disabled="busy"
        @click="emit('run')"
      >重新发起执行</button>
    </div>

    <div class="assist-composer">
      <textarea
        v-model="text"
        rows="3"
        data-testid="drawer-composer-input"
        :disabled="!canWrite || sending || aiBusy"
        :placeholder="specLocked
          ? '输入疑问、查阅说明或验收意见（不会修改已锁定的 Spec）…'
          : canClarifyFromDrawer
            ? '有疑问可点「发送」先向 AI 追问细节；若已确定拍板结论，可直接点「作为澄清拍板提交」自动生成方案…'
            : modelConfigured
              ? '直接向 ' + modelName + ' 提问或补充约束（也支持行内写「数据范围：…」自动落账）…'
              : '输入补充约束，或写「数据范围：表1, 表2」「验收人：BA 业务」「合规背责人：SA 系统」自动落账…'"
        @keydown="onKeydown"
      />
      <div class="row wrap" style="gap: 6px; align-items: center">
        <select v-model="mode" class="bug-sev" style="font-size: 11px" :disabled="!canWrite || sending || aiBusy">
          <option value="steer">插话（立即记录）</option>
          <option value="queue">排队（下轮生效）</option>
        </select>
        <span class="small muted">⌘/Ctrl+Enter</span>
        <span class="spacer" style="flex: 1" />
        <button
          v-if="canClarifyFromDrawer"
          type="button"
          class="btn small primary"
          data-testid="drawer-submit-clarify"
          :disabled="!canWrite || sending || aiBusy || !text.trim()"
          @click="submitAsClarify"
        >{{ sending ? '提交中…' : '作为澄清拍板提交' }}</button>
        <button
          type="button"
          class="btn small"
          :class="{ primary: !canClarifyFromDrawer }"
          data-testid="drawer-send-btn"
          :disabled="!canWrite || sending || aiBusy || !text.trim()"
          @click="send"
        >{{ sending ? 'AI 回复中…' : (canClarifyFromDrawer ? '发送追问' : '发送') }}</button>
      </div>
    </div>
  </aside>
</template>

<style scoped>
.assist-drawer {
  display: flex;
  flex-direction: column;
  padding: 12px;
  gap: 10px;
  min-height: 480px;
  max-height: calc(100vh - 110px);
  position: sticky;
  top: 12px;
}
.assist-head { margin-bottom: 0; gap: 6px; }
.assist-notice {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-c);
  background: var(--bg-el);
  color: var(--tx-2);
  font-size: 11.5px;
  line-height: 1.45;
}
.assist-notice.ok {
  border-color: var(--line-ok);
  background: var(--bg-ok-soft);
  color: var(--ok-tx2);
}
.assist-notice.warn {
  border-color: var(--line-warn);
  background: var(--bg-warn-soft);
  color: var(--warn-2);
}
.assist-notice.err {
  border-color: var(--line-err2);
  background: var(--bg-err-soft);
  color: var(--err-3);
}
.assist-notice-text {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}
.assist-notice-close {
  flex: none;
  border: 0;
  background: transparent;
  color: inherit;
  cursor: pointer;
  padding: 0 3px;
  font-size: 14px;
  line-height: 1;
  opacity: 0.8;
}
.assist-notice-close:hover {
  opacity: 1;
}
.assist-body {
  flex: 1;
  overflow: auto;
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px;
  border: 1px solid var(--line-e);
  border-radius: 8px;
  background: var(--bg-el);
}
.assist-bubble {
  padding: 8px 10px;
  border-radius: 8px;
  border: 1px solid var(--line-c);
  background: var(--bg-card);
  font-size: 12px;
  line-height: 1.55;
  overflow-wrap: anywhere;
}
.assist-bubble.ai {
  border-left: 3px solid var(--ok);
}
.assist-bubble.system {
  border-left: 3px solid var(--accent);
}
.assist-bubble.user {
  border-left: 3px solid var(--info);
}
.assist-meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-size: 10.5px;
  color: var(--tx-9);
  margin-bottom: 4px;
}
.assist-mode-tag { font-size: 9.5px; padding: 0 5px; }
.assist-text { white-space: pre-wrap; }
.assist-md :deep(h1),
.assist-md :deep(h2),
.assist-md :deep(h3) {
  font-size: 12.5px;
  margin: 6px 0 4px;
}
.assist-md :deep(p),
.assist-md :deep(ul),
.assist-md :deep(ol) {
  margin: 4px 0;
  font-size: 12px;
}
.assist-quick { gap: 6px; }
.assist-composer {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.assist-composer textarea {
  width: 100%;
  resize: vertical;
  border: 1px solid var(--line-c);
  border-radius: 8px;
  background: var(--bg-el);
  color: var(--tx-0);
  padding: 8px 10px;
  font: inherit;
  font-size: 12px;
}
</style>
