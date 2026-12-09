<script setup>
import { computed, nextTick, ref, watch } from 'vue';
import { api } from '../api.js';
import { toast } from '../store.js';

// 工作项右侧协作对话抽屉（#IL1P9Q）。
// 每次发言都经 POST /api/items/{id}/assist 落 item.note 事实，刷新或切换页面不丢上下文；
// 若消息含「数据范围：/验收人：/合规背责人：」行内字段，服务端自动提取落账并回写最新引导状态。
const props = defineProps({
  itemId: { type: String, required: true },
  pbc: { type: String, required: true },
  notes: { type: Array, default: () => [] },
  guidance: { type: Object, default: null },
  conversationHref: { type: String, default: '' },
  canWrite: { type: Boolean, default: true },
  canRun: { type: Boolean, default: true },
  busy: { type: Boolean, default: false },
});

const emit = defineEmits(['close', 'updated', 'quick-admit-run', 'open-spec', 'verify', 'run']);

const text = ref('');
const mode = ref('steer');
const sending = ref(false);
const listEl = ref(null);

const pending = computed(() => props.guidance?.pendingDecision || null);
const canQuickAdmit = computed(() => {
  if (!props.canRun || pending.value?.kind !== 'admit') return false;
  const missing = props.guidance?.suggestions?.missingKeys || [];
  if (missing.some((k) => k === 'target' || k.startsWith('backlog:') || k.startsWith('conflict:'))) {
    return false;
  }
  const hasData = (props.guidance?.currentInputs?.data?.length || 0) > 0
    || (props.guidance?.suggestions?.data?.length || 0) > 0;
  return hasData;
});

watch(() => props.notes.length, async () => {
  await nextTick();
  if (listEl.value) listEl.value.scrollTop = listEl.value.scrollHeight;
});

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
  if (!content || sending.value || !props.canWrite) return;
  sending.value = true;
  try {
    const res = await api.itemAssist(props.itemId, {
      action: 'note',
      mode: mode.value,
      text: content,
    }, props.pbc);
    text.value = '';
    toast(res?.inputsUpdated ? '已记录并自动提取准入字段到账本' : '已记录到工作项协作账本', 'ok');
    emit('updated', res);
  } catch (e) {
    toast(e.message, 'err');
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
      <span class="tag t-accent">协作引导</span>
      <h3>{{ itemId }} 协作对话</h3>
      <span class="spacer" style="flex: 1" />
      <a v-if="conversationHref" class="btn small ghost" :href="conversationHref">全屏对话台</a>
      <button type="button" class="btn small ghost" @click="emit('close')">收起</button>
    </div>

    <div ref="listEl" class="assist-body">
      <div class="assist-bubble system">
        <div class="assist-meta">系统引导 · 基于当前账本事实</div>
        <div v-if="pending">
          <b>{{ pending.stage }}</b>：{{ pending.title }}。{{ pending.summary }}
        </div>
        <div v-else>
          在这里可以随时插话补充约束、直接按「数据范围：… / 验收人：… / 合规背责人：…」行内格式补齐准入字段，或使用下方快捷入口推进当前阶段。
        </div>
      </div>

      <div
        v-for="(note, idx) in notes"
        :key="(note.seq || idx) + '-' + note.kind"
        class="assist-bubble"
        :class="note.kind === 'system' ? 'system' : 'user'"
      >
        <div class="assist-meta">
          <span>{{ note.kind === 'system' ? '系统引导' : (note.by || '你') }}</span>
          <span v-if="note.mode" class="tag t-gray assist-mode-tag">{{ note.mode === 'queue' ? '排队' : '插话' }}</span>
          <span v-if="note.at" class="muted">{{ note.at }}</span>
        </div>
        <div class="assist-text">{{ note.text }}</div>
      </div>
    </div>

    <div class="assist-quick row wrap">
      <button
        v-if="canQuickAdmit"
        type="button"
        class="btn small primary"
        :disabled="busy || sending"
        @click="emit('quick-admit-run')"
      >按建议值确认并立即发起</button>
      <button
        v-if="pending?.kind === 'admit' && canWrite"
        type="button"
        class="btn small"
        :disabled="sending"
        @click="fillTemplate"
      >填入准入字段模板</button>
      <button
        v-if="pending?.kind === 'clarification' || pending?.kind === 'plan_review' || pending?.kind === 'plan_revise'"
        type="button"
        class="btn small primary"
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
        :disabled="!canWrite || sending"
        placeholder="输入补充约束，或写「数据范围：表1, 表2」「验收人：BA 业务」「合规背责人：SA 系统」自动落账…"
        @keydown="onKeydown"
      />
      <div class="row" style="gap: 8px; align-items: center">
        <select v-model="mode" class="bug-sev" style="font-size: 11px" :disabled="!canWrite || sending">
          <option value="steer">插话（立即记录）</option>
          <option value="queue">排队（下轮生效）</option>
        </select>
        <span class="small muted">⌘/Ctrl+Enter</span>
        <span class="spacer" style="flex: 1" />
        <button
          type="button"
          class="btn small primary"
          :disabled="!canWrite || sending || !text.trim()"
          @click="send"
        >{{ sending ? '发送中…' : '发送' }}</button>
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
  min-height: 460px;
  max-height: calc(100vh - 120px);
  position: sticky;
  top: 12px;
}
.assist-head { margin-bottom: 0; gap: 6px; }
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
.assist-bubble.system {
  border-left: 3px solid var(--accent);
}
.assist-bubble.user {
  border-left: 3px solid var(--info);
}
.assist-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 10.5px;
  color: var(--tx-9);
  margin-bottom: 3px;
}
.assist-mode-tag { font-size: 9.5px; padding: 0 5px; }
.assist-text { white-space: pre-wrap; }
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
