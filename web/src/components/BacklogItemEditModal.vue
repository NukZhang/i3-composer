<script setup>
import { computed, reactive, ref, watch } from 'vue';
import { api } from '../api.js';
import { splitAdmitDataTokens } from '../derive.js';
import { formatDependsOnInput, parseDependsOnInput, toggleDependsOnId } from '../storyDag.js';
import { icon } from '../icons.js';
import { refresh, toast } from '../store.js';

const props = defineProps({
  open: { type: Boolean, default: false },
  item: { type: Object, default: null },
  unitId: { type: String, default: '' },
  siblingStories: { type: Array, default: () => [] },
});

const emit = defineEmits(['close', 'saved']);

const form = reactive({
  title: '',
  pt: 0,
  owner: '',
  type: 'feature',
  mode: 'fast',
  acceptText: '',
  dataText: '',
  dependsOnText: '',
  acceptBy: '',
  complyBy: '',
});

const isStory = computed(() => !props.item?.kind || props.item.kind === 'Story');
const candidateDepStories = computed(() => {
  if (!isStory.value || !props.item?.id) return [];
  const selfUpper = String(props.item.id).trim().toUpperCase();
  return (props.siblingStories || []).filter((s) => (
    s && s.id && (!s.kind || s.kind === 'Story') && String(s.id).trim().toUpperCase() !== selfUpper
  ));
});
const candidateDepIds = computed(() => candidateDepStories.value.map((s) => s.id));
const parsedDependsOn = computed(() =>
  parseDependsOnInput(form.dependsOnText, props.item?.id || '', candidateDepIds.value),
);
const selectedDepSet = computed(() => new Set(parsedDependsOn.value.map((id) => id.toUpperCase())));

function toggleDepStory(storyId) {
  form.dependsOnText = toggleDependsOnId(
    form.dependsOnText,
    storyId,
    props.item?.id || '',
    candidateDepIds.value,
  );
}

const submitting = ref(false);
const errorMsg = ref('');

const typeOptions = [
  { value: 'feature', label: '需求功能（feature）' },
  { value: 'defect', label: '缺陷修复（defect）' },
  { value: 'task', label: '工程任务（task）' },
  { value: 'new', label: '新建能力（new）' },
  { value: 'backlog', label: '待办规划（backlog）' },
  { value: 'doc', label: '文档规范（doc）' },
];

const modeOptions = computed(() => {
  const base = [
    { value: 'fast', label: '直通模式（fast）' },
    { value: 'spec', label: '规格先行（spec）' },
  ];
  if (form.mode === 'guided') {
    base.push({ value: 'guided', label: '人工介入（guided）' });
  }
  return base;
});

watch(
  () => [props.open, props.item],
  ([isOpen, cur]) => {
    if (!isOpen || !cur) return;
    errorMsg.value = '';
    submitting.value = false;
    form.title = String(cur.t || cur.title || '').trim();
    const rawPt = Number(cur.pt);
    form.pt = Number.isInteger(rawPt) && rawPt >= 0 && rawPt <= 99 ? rawPt : 0;
    form.owner = cur.owner === '—' ? '' : String(cur.owner || '').trim();
    const rawType = String(cur.type || 'feature').trim().toLowerCase();
    form.type = typeOptions.some((o) => o.value === rawType) ? rawType : 'feature';
    const rawMode = String(cur.mode || 'fast').trim().toLowerCase();
    form.mode = ['fast', 'spec', 'guided'].includes(rawMode) ? rawMode : 'fast';
    form.acceptText = Array.isArray(cur.accept) ? cur.accept.join('\n') : '';
    form.dataText = Array.isArray(cur.data) ? cur.data.join(', ') : '';
    form.dependsOnText = formatDependsOnInput(cur.dependsOn, cur.id || '');
    form.acceptBy = String(cur.acceptBy || '').trim();
    form.complyBy = String(cur.complyBy || '').trim();
  },
  { immediate: true },
);

const canSubmit = computed(() => !submitting.value && Boolean(form.title.trim()));

function close() {
  if (submitting.value) return;
  emit('close');
}

async function submit() {
  if (!props.item?.id || submitting.value) return;
  const title = form.title.trim();
  if (!title) {
    errorMsg.value = '标题不能为空';
    return;
  }
  const pt = Number(form.pt);
  if (!Number.isInteger(pt) || pt < 0 || pt > 99) {
    errorMsg.value = '点数需为 0 ~ 99 之间的整数';
    return;
  }
  errorMsg.value = '';
  submitting.value = true;
  const accept = form.acceptText
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean);
  const data = splitAdmitDataTokens(form.dataText);
  const pbc = props.unitId || props.item.pbc || '';
  const payload = {
    title,
    pt,
    owner: form.owner.trim() || '—',
    type: form.type,
    mode: form.mode,
    accept,
    data,
    acceptBy: form.acceptBy.trim(),
    complyBy: form.complyBy.trim(),
  };
  if (isStory.value) {
    payload.dependsOn = parseDependsOnInput(form.dependsOnText, props.item.id, candidateDepIds.value);
  }
  try {
    const res = await api.updateItem(props.item.id, payload, pbc);
    toast(`已更新工作项 ${props.item.id}`, 'ok');
    await refresh();
    emit('saved', res?.item || null);
    emit('close');
  } catch (e) {
    errorMsg.value = e.message || '保存失败，请重试';
    toast(errorMsg.value, 'err');
    if (e.status === 409) {
      await refresh();
    }
  } finally {
    submitting.value = false;
  }
}
</script>

<template>
  <div
    v-if="open && item"
    class="bk-modal-mask"
    role="dialog"
    aria-modal="true"
    aria-labelledby="bk-edit-modal-title"
    data-testid="backlog-edit-modal"
    @click.self="close"
    @keydown.esc.stop="close"
  >
    <div class="bk-modal">
      <div class="bk-modal-hd">
        <span v-html="icon('edit', 14)" />
        <h2 id="bk-edit-modal-title">修改工作项</h2>
        <span class="tag t-info mono" style="font-size: 10px">{{ item.id }}</span>
        <span class="tag t-gray" style="font-size: 10px">{{ item.kind || 'Story' }}</span>
        <span class="spacer" />
        <button type="button" class="btn small ghost" :disabled="submitting" @click="close">关闭</button>
      </div>

      <form class="bk-modal-bd" @submit.prevent="submit">
        <div v-if="errorMsg" class="bk-modal-err" role="alert" data-testid="backlog-edit-error">
          {{ errorMsg }}
        </div>

        <label class="bk-field">
          <span>标题 <em class="bk-req">*</em></span>
          <input
            v-model="form.title"
            type="text"
            maxlength="200"
            required
            placeholder="一句话描述需要交付的业务能力"
            data-testid="backlog-edit-title"
          />
        </label>

        <div class="bk-grid-4">
          <label class="bk-field">
            <span>点数（0~99）</span>
            <input
              v-model.number="form.pt"
              type="number"
              min="0"
              max="99"
              step="1"
              data-testid="backlog-edit-pt"
            />
          </label>
          <label class="bk-field">
            <span>负责人</span>
            <input
              v-model="form.owner"
              type="text"
              maxlength="64"
              placeholder="如 BA / x-fe"
              data-testid="backlog-edit-owner"
            />
          </label>
          <label class="bk-field">
            <span>类型</span>
            <select v-model="form.type" data-testid="backlog-edit-type">
              <option v-for="opt in typeOptions" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
            </select>
          </label>
          <label class="bk-field">
            <span>执行模式</span>
            <select v-model="form.mode" data-testid="backlog-edit-mode">
              <option v-for="opt in modeOptions" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
            </select>
          </label>
        </div>

        <label class="bk-field">
          <span>验收口径（每行一条，建议写成「当……则……」）</span>
          <textarea
            v-model="form.acceptText"
            rows="3"
            placeholder="当用户提交表单，则应校验必填字段并落账"
            data-testid="backlog-edit-accept"
          />
        </label>

        <label class="bk-field">
          <span>数据范围（逗号、分号或换行分隔）</span>
          <input
            v-model="form.dataText"
            type="text"
            placeholder="例如：fee.bill.amount, fee.bill.due_date"
            data-testid="backlog-edit-data"
          />
        </label>

        <div v-if="isStory" class="bk-field">
          <span>前置依赖 Story（选填，逗号分隔或快捷勾选同单元 Story，如 <code>US-13, US-14</code>）</span>
          <input
            v-model="form.dependsOnText"
            type="text"
            placeholder="例如：US-13, US-14"
            data-testid="backlog-edit-dependsOn"
          />
          <div v-if="candidateDepStories.length" class="bk-dep-picks" data-testid="backlog-edit-dependsOn-picks">
            <button
              v-for="cand in candidateDepStories"
              :key="cand.id"
              type="button"
              class="bk-dep-chip"
              :class="{ on: selectedDepSet.has(String(cand.id).toUpperCase()) }"
              :title="cand.id + (cand.t ? ' · ' + cand.t : '')"
              @click="toggleDepStory(cand.id)"
            >
              <span class="mono">{{ cand.id }}</span>
              <span v-if="cand.t" class="bk-dep-chip-title">{{ cand.t }}</span>
            </button>
          </div>
          <span class="small muted">保存时后端将校验有向无环图，避免引入环依赖。</span>
        </div>

        <div class="bk-grid-2">
          <label class="bk-field">
            <span>验收人</span>
            <input
              v-model="form.acceptBy"
              type="text"
              maxlength="64"
              placeholder="例如：BA 业务"
              data-testid="backlog-edit-acceptBy"
            />
          </label>
          <label class="bk-field">
            <span>合规背责人</span>
            <input
              v-model="form.complyBy"
              type="text"
              maxlength="64"
              placeholder="例如：SA 系统"
              data-testid="backlog-edit-complyBy"
            />
          </label>
        </div>

        <div class="bk-modal-ft">
          <span class="small muted">仅未开始工作项支持修改，变更将以追加事实写入账本</span>
          <span class="spacer" />
          <button type="button" class="btn small" :disabled="submitting" @click="close">取消</button>
          <button
            type="submit"
            class="btn small primary"
            :disabled="!canSubmit"
            data-testid="backlog-edit-submit"
          >{{ submitting ? '保存中…' : '保存修改' }}</button>
        </div>
      </form>
    </div>
  </div>
</template>

<style scoped>
.bk-modal-mask {
  position: fixed;
  inset: 0;
  background: var(--mask);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 90;
  padding: 16px;
}
.bk-modal {
  width: min(640px, 95vw);
  max-height: 90vh;
  background: var(--bg-modal);
  border: 1px solid var(--line-c);
  border-radius: 12px;
  box-shadow: 0 20px 52px var(--shadow-1);
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.bk-modal-hd {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--line-1);
  background: var(--bg-top);
}
.bk-modal-hd h2 {
  font-size: 14px;
  margin: 0;
  font-weight: 650;
  color: var(--tx-0);
}
.bk-modal-bd {
  padding: 14px 16px 0;
  overflow: auto;
  display: flex;
  flex-direction: column;
  gap: 11px;
}
.bk-modal-err {
  padding: 8px 11px;
  border-radius: 8px;
  border: 1px solid var(--line-err);
  background: var(--bg-err-soft);
  color: var(--err-2);
  font-size: 12px;
}
.bk-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}
.bk-field > span {
  font-size: 11.5px;
  font-weight: 500;
  color: var(--tx-6);
}
.bk-req {
  color: var(--err-2);
  font-style: normal;
}
.bk-field input,
.bk-field select,
.bk-field textarea {
  width: 100%;
  box-sizing: border-box;
  padding: 7px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-c);
  background: var(--bg-editor);
  color: var(--tx-0);
  font-size: 12.5px;
  font-family: inherit;
  outline: none;
  transition: border-color .14s ease;
}
.bk-field textarea {
  resize: vertical;
  line-height: 1.55;
}
.bk-field input:focus,
.bk-field select:focus,
.bk-field textarea:focus {
  border-color: var(--accent);
}
.bk-grid-4 {
  display: grid;
  grid-template-columns: 92px 1fr 1fr 1fr;
  gap: 9px;
}
.bk-grid-2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 9px;
}
.bk-dep-picks {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
  max-height: 88px;
  overflow-y: auto;
  padding-top: 2px;
}
.bk-dep-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  max-width: 220px;
  padding: 2px 8px;
  border-radius: 999px;
  border: 1px solid var(--line-g);
  background: var(--bg-chip2);
  color: var(--tx-6);
  font-size: 11px;
  cursor: pointer;
  transition: border-color .14s ease, background .14s ease, color .14s ease;
}
.bk-dep-chip:hover {
  border-color: var(--line-chiphover);
  color: var(--tx-1);
}
.bk-dep-chip.on {
  border-color: var(--line-accent);
  background: var(--bg-accent-soft);
  color: var(--accent-tx2);
}
.bk-dep-chip-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}
@media (max-width: 640px) {
  .bk-grid-4,
  .bk-grid-2 {
    grid-template-columns: 1fr 1fr;
  }
}
.bk-modal-ft {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 11px 16px;
  margin: 4px -16px 0;
  border-top: 1px solid var(--line-1);
  background: var(--bg-inset);
  flex-wrap: wrap;
}
</style>
