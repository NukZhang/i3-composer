<script setup>
// 单平台员工独立配置弹窗（#IL2BY8）。
// 保存走 PATCH /api/workers/{id}/config，成功后交由父视图重拉服务端投影，绝不做本地乐观落账。
import { computed, ref, watch } from 'vue';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { toast } from '../store.js';
import {
  DEFAULT_MAX_CONCURRENCY,
  DEFAULT_MAX_REWORK_ROUNDS,
  MAX_MAX_CONCURRENCY,
  MAX_MAX_REWORK_ROUNDS,
  MAX_SYSTEM_PROMPT_EXTRA,
  MIN_MAX_CONCURRENCY,
  MIN_MAX_REWORK_ROUNDS,
  REVIEW_STRICTNESS_OPTIONS,
  clampMaxReworkRounds,
  clampWorkerConcurrency,
  createWorkerConfigForm,
  getPlatformWorkerMeta,
  isWorkerApiUnsupportedError,
  normalizeWorkerConfigPayload,
} from '../workerFactory.js';

const props = defineProps({
  open: { type: Boolean, default: false },
  workerAgent: { type: Object, default: null },
  platformDefaultModel: { type: String, default: '' },
});

const emit = defineEmits(['close', 'saved']);

const concurrencyChoices = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];
const reworkChoices = [1, 2, 3, 4, 5];

const form = ref(createWorkerConfigForm(null));
const saving = ref(false);
const error = ref('');

const agentId = computed(() => String(props.workerAgent?.id || '').trim());
const workerMeta = computed(() => getPlatformWorkerMeta(agentId.value));
const workerName = computed(() => props.workerAgent?.n || workerMeta.value?.name || agentId.value || '平台员工');
const workerDuty = computed(() => workerMeta.value?.duty || props.workerAgent?.spe || '平台内置执行员工');
const defaultModel = computed(() => (
  String(
    props.workerAgent?.worker?.defaultModel
    || props.platformDefaultModel
    || props.workerAgent?.worker?.model
    || '',
  ).trim()
));
const modelPlaceholder = computed(() => (
  defaultModel.value
    ? `留空则继承平台默认模型：${defaultModel.value}`
    : '留空则继承平台默认模型（当前未配置默认模型）'
));
const effectiveModelPreview = computed(() => {
  const custom = String(form.value.modelOverride || '').trim();
  if (custom) return custom;
  return defaultModel.value || '未配置';
});
const isCustomModel = computed(() => Boolean(String(form.value.modelOverride || '').trim()));
const promptLength = computed(() => String(form.value.systemPromptExtra || '').length);

function resetFormFromProps() {
  form.value = createWorkerConfigForm(props.workerAgent?.worker || null);
  error.value = '';
}

watch(
  () => [props.open, props.workerAgent?.id],
  ([isOpen]) => {
    if (!isOpen) return;
    resetFormFromProps();
  },
);

function setConcurrency(val) {
  form.value.maxConcurrency = clampWorkerConcurrency(val, DEFAULT_MAX_CONCURRENCY);
}

function onConcurrencyInput(ev) {
  const raw = ev?.target?.value;
  if (raw === '' || raw === null || raw === undefined) return;
  setConcurrency(raw);
}

function setReworkRounds(val) {
  form.value.maxReworkRounds = clampMaxReworkRounds(val, DEFAULT_MAX_REWORK_ROUNDS);
}

function resetModelOverride() {
  form.value.modelOverride = '';
}

function close() {
  if (saving.value) return;
  emit('close');
}

async function save() {
  if (!agentId.value || saving.value) return;
  saving.value = true;
  error.value = '';
  try {
    // 按岗位严格隔离 PATCH 专属字段：仅 x-fe 带 maxReworkRounds，仅 x-reviewer 带 reviewStrictness（#IL2C9X）。
    const payload = normalizeWorkerConfigPayload(agentId.value, form.value);
    const response = await api.updateWorkerConfig(agentId.value, payload);
    toast(`已保存 ${workerName.value} 配置`, 'ok');
    emit('saved', { agentId: agentId.value, response });
    emit('close');
  } catch (e) {
    if (isWorkerApiUnsupportedError(e)) {
      error.value = `${e.message || '接口未启用'}（当前后端版本尚未开启员工独立配置接口）`;
    } else {
      error.value = e?.message || '保存员工配置失败，请重试';
    }
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <div
    v-if="open && workerAgent"
    class="wc-mask"
    role="dialog"
    aria-modal="true"
    aria-labelledby="worker-config-modal-title"
    data-testid="worker-config-modal"
    @click.self="close"
    @keydown.esc.stop="close"
  >
    <div class="wc-modal">
      <div class="wc-hd">
        <span v-html="icon('edit', 14)" />
        <div class="wc-hd-main">
          <div class="wc-hd-top">
            <h2 id="worker-config-modal-title">配置平台员工 · {{ workerName }}</h2>
            <span class="tag t-info mono" style="font-size: 10px">{{ agentId }}</span>
          </div>
          <div class="small muted wc-hd-duty">{{ workerDuty }}</div>
        </div>
        <button type="button" class="btn small ghost" :disabled="saving" @click="close">关闭</button>
      </div>

      <form class="wc-form" @submit.prevent="save">
        <div class="wc-bd">
          <div class="wc-default-strip">
            <span class="small muted">平台默认模型</span>
            <span class="mono wc-default-model">{{ defaultModel || '未配置' }}</span>
            <span class="spacer" />
            <span class="small muted">当前生效：</span>
            <span class="mono wc-effective-model" :class="{ custom: isCustomModel }">{{ effectiveModelPreview }}</span>
            <span v-if="isCustomModel" class="tag t-accent" style="font-size: 9.5px">自定义模型</span>
          </div>

          <div v-if="error" class="wc-error" role="alert" data-testid="worker-config-error">
            {{ error }}
          </div>

          <!-- 1. 启用状态复选框 -->
          <div class="wc-section">
            <label class="wc-check-card" :class="{ on: form.enabled }">
              <input
                v-model="form.enabled"
                type="checkbox"
                data-testid="worker-config-enabled"
                :disabled="saving"
              />
              <div class="wc-check-body">
                <strong>启用该平台员工</strong>
                <span class="small muted">关闭后该员工暂停接单与手动派发，已进入执行中的任务会自然收尾。</span>
              </div>
            </label>
          </div>

          <!-- 2. 专属模型覆盖 -->
          <div class="wc-section">
            <div class="wc-label-row">
              <label for="worker-model-override" class="wc-label">专属模型覆盖</label>
              <button
                type="button"
                class="btn tiny ghost"
                data-testid="worker-config-reset-model"
                :disabled="saving || !form.modelOverride"
                @click="resetModelOverride"
              >
                恢复默认
              </button>
            </div>
            <input
              id="worker-model-override"
              v-model="form.modelOverride"
              type="text"
              class="mono"
              data-testid="worker-config-model-override"
              :placeholder="modelPlaceholder"
              :disabled="saving"
              autocomplete="off"
            />
            <div class="small muted wc-hint">
              仅覆盖当前员工的模型路由，不影响全局默认模型和其他平台员工。
            </div>
          </div>

          <!-- 3. 并发上限 -->
          <div class="wc-section">
            <div class="wc-label-row">
              <span class="wc-label">并发上限（{{ MIN_MAX_CONCURRENCY }}~{{ MAX_MAX_CONCURRENCY }} 槽位）</span>
              <div class="wc-concurrency-num">
                <span class="small muted">当前</span>
                <input
                  :value="form.maxConcurrency"
                  type="number"
                  class="mono wc-num-input"
                  data-testid="worker-config-concurrency-input"
                  :min="MIN_MAX_CONCURRENCY"
                  :max="MAX_MAX_CONCURRENCY"
                  :disabled="saving"
                  @change="onConcurrencyInput"
                />
              </div>
            </div>
            <div class="wc-seg-wrap" role="group" aria-label="并发上限">
              <button
                v-for="n in concurrencyChoices"
                :key="n"
                type="button"
                class="wc-seg-btn mono"
                :class="{ on: form.maxConcurrency === n }"
                :data-testid="'worker-config-concurrency-' + n"
                :disabled="saving"
                @click="setConcurrency(n)"
              >
                {{ n }}
              </button>
            </div>
          </div>

          <!-- 4. 岗位专属配置区 -->
          <div v-if="agentId === 'x-fe'" class="wc-section wc-role-box" data-testid="worker-config-role-fe">
            <div class="wc-role-hd">
              <span class="tag t-accent" style="font-size: 9.5px">岗位专属</span>
              <strong>无人干预 AI 自动修复最大轮次</strong>
            </div>
            <div class="wc-label-row">
              <span class="small muted">AI 代码评审打回后允许自动修复并复审的最大轮次（{{ MIN_MAX_REWORK_ROUNDS }}~{{ MAX_MAX_REWORK_ROUNDS }}，默认 {{ DEFAULT_MAX_REWORK_ROUNDS }}）</span>
            </div>
            <div class="wc-seg-wrap" role="group" aria-label="自动修复最大轮次">
              <button
                v-for="r in reworkChoices"
                :key="r"
                type="button"
                class="wc-seg-btn mono"
                :class="{ on: form.maxReworkRounds === r }"
                :data-testid="'worker-config-rework-' + r"
                :disabled="saving"
                @click="setReworkRounds(r)"
              >
                {{ r }} 轮
              </button>
            </div>
          </div>

          <div v-if="agentId === 'x-reviewer'" class="wc-section wc-role-box" data-testid="worker-config-role-reviewer">
            <div class="wc-role-hd">
              <span class="tag t-purple" style="font-size: 9.5px">岗位专属</span>
              <strong>代码评审严格度</strong>
            </div>
            <div class="wc-radio-group" role="radiogroup" aria-label="代码评审严格度">
              <label
                v-for="opt in REVIEW_STRICTNESS_OPTIONS"
                :key="opt.value"
                class="wc-radio-card"
                :class="{ on: form.reviewStrictness === opt.value }"
              >
                <input
                  v-model="form.reviewStrictness"
                  type="radio"
                  name="worker-review-strictness"
                  :value="opt.value"
                  :data-testid="'worker-config-strictness-' + opt.value"
                  :disabled="saving"
                />
                <div class="wc-check-body">
                  <strong>{{ opt.label }} <span class="mono small muted">({{ opt.value }})</span></strong>
                  <span class="small muted">{{ opt.desc }}</span>
                </div>
              </label>
            </div>
          </div>

          <!-- 5. 补充系统提示词 -->
          <div class="wc-section">
            <div class="wc-label-row">
              <label for="worker-prompt-extra" class="wc-label">补充系统提示词</label>
              <span class="mono small muted" :class="{ 'wc-over': promptLength >= MAX_SYSTEM_PROMPT_EXTRA }">
                {{ promptLength }} / {{ MAX_SYSTEM_PROMPT_EXTRA }}
              </span>
            </div>
            <textarea
              id="worker-prompt-extra"
              v-model="form.systemPromptExtra"
              rows="5"
              :maxlength="MAX_SYSTEM_PROMPT_EXTRA"
              data-testid="worker-config-prompt-extra"
              :disabled="saving"
              placeholder="例如：优先复用已有仓储层方法；禁止硬编码凭证或引入未审批第三方依赖…"
            />
            <div class="small muted wc-hint">
              自动附加到该员工全部流水线任务的系统提示词中。
            </div>
          </div>
        </div>

        <div class="wc-ft">
          <span class="small muted wc-ft-note">配置写入账本后立即对后续任务生效</span>
          <span class="spacer" />
          <button type="button" class="btn small ghost" :disabled="saving" @click="close">取消</button>
          <button
            type="submit"
            class="btn small primary"
            data-testid="worker-config-save-btn"
            :disabled="saving"
          >
            {{ saving ? '保存中…' : '保存配置' }}
          </button>
        </div>
      </form>
    </div>
  </div>
</template>

<style scoped>
.wc-mask {
  position: fixed;
  inset: 0;
  background: var(--mask);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 96;
  padding: 16px;
}
.wc-modal {
  width: min(620px, 94vw);
  max-width: 100%;
  max-height: 90vh;
  background: var(--bg-modal);
  border: 1px solid var(--line-c);
  border-radius: 12px;
  box-shadow: 0 20px 52px var(--shadow-1);
  display: flex;
  flex-direction: column;
  overflow: hidden;
  min-width: 0;
}
.wc-hd {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 13px 16px;
  border-bottom: 1px solid var(--line-1);
  background: var(--bg-top);
  min-width: 0;
}
.wc-hd-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 3px;
}
.wc-hd-top {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 7px;
  min-width: 0;
}
.wc-hd h2 {
  margin: 0;
  font-size: 14px;
  font-weight: 650;
  color: var(--tx-0);
}
.wc-hd-duty {
  line-height: 1.45;
  overflow-wrap: anywhere;
}
.wc-form {
  display: flex;
  flex-direction: column;
  min-height: 0;
  flex: 1;
  overflow: hidden;
}
.wc-bd {
  padding: 14px 16px;
  overflow-y: auto;
  overflow-x: hidden;
  display: flex;
  flex-direction: column;
  gap: 13px;
  min-width: 0;
}
.wc-default-strip {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  padding: 8px 10px;
  border-radius: 8px;
  background: var(--bg-inset);
  border: 1px solid var(--line-e);
  min-width: 0;
}
.wc-default-model,
.wc-effective-model {
  font-size: 11.5px;
  color: var(--tx-2);
  overflow-wrap: anywhere;
}
.wc-effective-model.custom {
  color: var(--accent-tx2);
  font-weight: 600;
}
.wc-error {
  padding: 8px 11px;
  border-radius: 8px;
  border: 1px solid var(--line-err);
  background: var(--bg-err-soft);
  color: var(--err-2);
  font-size: 12px;
  overflow-wrap: anywhere;
}
.wc-section {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}
.wc-label-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}
.wc-label {
  font-size: 12px;
  font-weight: 600;
  color: var(--tx-2);
}
.wc-hint {
  line-height: 1.45;
  overflow-wrap: anywhere;
}
.wc-check-card,
.wc-radio-card {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 9px 11px;
  border-radius: 8px;
  border: 1px solid var(--line-g);
  background: var(--bg-inset);
  cursor: pointer;
  transition: border-color .14s ease, background .14s ease;
  min-width: 0;
}
.wc-check-card:hover,
.wc-radio-card:hover {
  border-color: var(--line-hover);
}
.wc-check-card.on,
.wc-radio-card.on {
  border-color: var(--line-accent);
  background: var(--bg-accent-soft);
}
.wc-check-card input[type="checkbox"] {
  width: auto;
  min-width: 14px;
  height: 14px;
  padding: 0;
  margin: 2px 0 0;
  flex: 0 0 auto;
  accent-color: var(--accent);
  background: transparent;
  border: 0;
}
.wc-radio-card input[type="radio"] {
  width: auto;
  min-width: 14px;
  height: 14px;
  padding: 0;
  margin: 2px 0 0;
  flex: 0 0 auto;
  accent-color: var(--accent);
  background: transparent;
  border: 0;
}
.wc-check-body {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
  white-space: normal;
  word-break: break-word;
}
.wc-check-body strong {
  font-size: 12px;
  color: var(--tx-1);
}
.wc-check-body .small {
  line-height: 1.45;
  white-space: normal;
  word-break: break-word;
}
.wc-concurrency-num {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.wc-num-input {
  width: 64px;
  flex: 0 0 auto;
  padding: 3px 7px;
  font-size: 11.5px;
  text-align: center;
}
.wc-seg-wrap {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  padding: 3px;
  border-radius: 8px;
  background: var(--bg-inset);
  border: 1px solid var(--line-g);
}
.wc-seg-btn {
  border: 0;
  background: transparent;
  color: var(--tx-6);
  font-size: 11.5px;
  min-width: 34px;
  height: 26px;
  padding: 0 8px;
  border-radius: 6px;
  cursor: pointer;
  flex: 1 0 42px;
}
.wc-seg-btn:hover:not(:disabled) {
  color: var(--tx-1);
  background: var(--bg-hover);
}
.wc-seg-btn.on {
  background: var(--accent);
  color: #1a1207;
  font-weight: 700;
}
.wc-seg-btn:disabled {
  opacity: .5;
  cursor: not-allowed;
}
.wc-role-box {
  padding: 10px 12px;
  border-radius: 9px;
  border: 1px solid var(--line-c);
  background: var(--bg-panel);
}
.wc-role-hd {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 7px;
  font-size: 12px;
  color: var(--tx-1);
}
.wc-radio-group {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-top: 2px;
}
.wc-over {
  color: var(--warn-2);
}
.wc-ft {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  padding: 11px 16px;
  border-top: 1px solid var(--line-1);
  background: var(--bg-inset);
}
.wc-ft-note {
  min-width: 0;
  overflow-wrap: anywhere;
}
</style>
