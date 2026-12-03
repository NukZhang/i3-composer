<script setup>
import { computed, nextTick, ref, useId, watch } from 'vue';
import { icon } from '../icons.js';
import { md2html } from '../md.js';

const props = defineProps({
  current: Object,
  base: Object,
  baseSpec: Object,
  approvedDesign: Object,
  history: { type: Array, default: () => [] },
  canEdit: Boolean,
  canReview: Boolean,
  locked: Boolean,
  failed: Boolean,
  offerBaSession: Boolean,
  busy: Boolean,
  submitAction: { type: Function, required: true },
});
const emit = defineEmits(['activate-ba', 'edit-code']);

const stages = {
  draft: '草稿', clarification: '待业务澄清', review: '待方案确认', returned: '方案已退回',
  approved: '方案已确认', running: '执行中', verified: '机器验证完成', blocked: '交付受阻', failed: '执行失败',
};
const designDocs = [
  ['spec', '业务规格', 'spec.md'],
  ['plan', '开发计划', 'plan.md'],
  ['dataModel', '数据模型', 'data-model.md'],
  ['contracts', '接口契约', 'contracts/http.md'],
  ['tasks', '实施任务', 'tasks.md'],
];
const storageLabels = { file: '本地文件', other: '需要其他存储（首版暂不支持）' };
const scenarioText = { id: '场景编号', title: '场景名称', given: '前置条件（Given）', when: '业务操作（When）', then: '预期结果（Then）' };
const statuses = { 200: '查到记录', 201: '登记成功', 400: '拒绝登记', 404: '查无记录' };
const actionStatuses = { register: [201, 400], lookup: [200, 404] };
const versionOf = (delivery) => delivery ? delivery.round + ':' + delivery.revision : '';
const historyKey = (delivery) => versionOf(delivery) + ':' + delivery.stage;

const historySelection = ref('');
const past = computed(() => props.history.filter((entry) => historyKey(entry) !== (props.current && historyKey(props.current))));
const approvedSnapshot = computed(() => props.approvedDesign && past.value.find((entry) =>
  entry.stage === 'approved' && entry.round === props.approvedDesign.round && entry.revision === props.approvedDesign.revision));
watch(approvedSnapshot, (entry) => {
  if (entry) historySelection.value = historyKey(entry);
}, { immediate: true });
const archived = computed(() => past.value.find((entry) => historyKey(entry) === historySelection.value));
const shown = computed(() => archived.value || props.current);
const priorTrace = computed(() => !archived.value && !props.current?.trace?.length
  ? past.value.find((entry) => entry.round < props.current?.round && entry.trace?.length)
  : undefined);
const currentVersion = computed(() => versionOf(props.current));
const stage = computed(() => props.failed ? 'failed' : props.current?.stage || 'draft');
const shownStage = computed(() => archived.value?.stage || stage.value);
const active = computed(() => !archived.value && !props.locked);
const editable = computed(() => active.value && props.canEdit && ['draft', 'clarification', 'review', 'returned'].includes(stage.value));
const canExplain = computed(() => editable.value && ['clarification', 'returned'].includes(stage.value));
const reviewing = computed(() => active.value && props.canReview && !!props.current);
const canDecide = computed(() => reviewing.value && stage.value === 'review');
const completeDesign = computed(() => designDocs.every(([key]) => !!props.current?.docs?.[key]));
const canRevise = computed(() => reviewing.value && stage.value === 'returned');
const canReopen = computed(() => reviewing.value && ['verified', 'blocked', 'failed'].includes(stage.value));

const specOpen = ref(false);
watch(editable, (value) => { specOpen.value = value && !props.current; }, { immediate: true });
const form = ref(null);
const formId = useId();
const fieldList = useId();
const draft = ref(null);
const draftVersion = ref('');
const submitError = ref(null);
const approvalScopeError = computed(() => submitError.value?.action === 'approve'
  && submitError.value.error.status === 400 && /数据范围/.test(submitError.value.error.message));
const pending = ref(false);
const returnReason = ref('');
const codeMode = ref('');
const hasCodeBase = computed(() => !!(props.base?.commit || props.base?.draft));
watch(() => [props.base?.commit, props.base?.draft, props.base?.rules, currentVersion.value].join('/'), () => {
  codeMode.value = props.base?.rules && !props.base?.draft ? 'increment' : '';
}, { immediate: true });
const canApproveCode = computed(() => !hasCodeBase.value || !!codeMode.value);
const storage = ref('');
const stack = ref('go');
const stackControlId = useId();
const selectedStack = computed(() => props.current?.stack || 'go');
const stackChanged = computed(() => stack.value !== selectedStack.value);
watch([currentVersion, selectedStack], () => { stack.value = selectedStack.value; }, { immediate: true });
let cleanDraft = '';
let nextField = 0;
let nextScenario = 0;
watch(() => props.offerBaSession, (offer) => {
  if (!offer && submitError.value?.action === 'save' && submitError.value.error.status === 403) submitError.value = null;
});

function fieldForm(index, field = {}) {
  return {
    index, name: field.name || '', label: field.label || '', kind: field.kind || '',
    required: field.required ?? null, values: (field.values || []).join('\n'),
  };
}

function scenarioForm(index, scenario = {}) {
  return {
    index, id: scenario.id || '', title: scenario.title || '', action: scenario.action || '',
    given: scenario.given || '', when: scenario.when || '', then: scenario.then || '',
    expectedStatus: scenario.expectedStatus || 0,
    lookupExisting: scenario.lookupExisting ?? null,
    input: Object.entries(scenario.input || {}).map(([key, value]) => ({ key, value })),
  };
}

function specForm(spec) {
  return {
    entity: spec?.entity || '',
    fields: (spec?.fields || []).map((field, i) => fieldForm(i, field)),
    scenarios: (spec?.scenarios || []).map((scenario, i) => scenarioForm(i, scenario)),
  };
}

function resetDraft() {
  draft.value = { ...specForm(props.current?.spec || props.baseSpec), reason: '' };
  nextField = draft.value.fields.length;
  nextScenario = draft.value.scenarios.length;
  draftVersion.value = currentVersion.value;
  cleanDraft = JSON.stringify(draft.value);
}

// SSE 重拉同一修订不会覆盖正在填写的答案。修订变化时，保留未保存的输入并要求 BA 确认重载。
watch([currentVersion, () => props.baseSpec && props.base?.commit], () => {
  if (!draft.value || JSON.stringify(draft.value) === cleanDraft) resetDraft();
  if (approvalScopeError.value) submitError.value = null;
}, { immediate: true });

const displayedSpec = computed(() => editable.value ? draft.value : specForm(shown.value?.spec));
const stale = computed(() => editable.value && draftVersion.value !== currentVersion.value);
const busy = computed(() => props.busy || pending.value);
const questions = computed(() => shown.value?.questions || []);

function addScenario(defaults = {}) {
  const index = nextScenario++;
  let number = index + 1;
  const scenarioId = () => 'AC-' + String(number).padStart(2, '0');
  while (draft.value.scenarios.some(({ id }) => id === scenarioId())) number++;
  draft.value.scenarios.push(scenarioForm(index, { id: scenarioId(), ...defaults }));
  return index;
}

function chooseAction(scenario) {
  if (scenario.action && !actionStatuses[scenario.action].includes(scenario.expectedStatus)) {
    scenario.expectedStatus = 0;
  }
}

async function fillAnswer(key) {
  specOpen.value = true;
  const coverage = /^scenarios\.coverage\.(200|201|400|404)$/.exec(key);
  if (coverage) {
    const expectedStatus = Number(coverage[1]);
    const action = actionStatuses.register.includes(expectedStatus) ? 'register' : 'lookup';
    const existing = draft.value.scenarios.find((scenario) => scenario.action === action && scenario.expectedStatus === expectedStatus);
    const index = existing?.index ?? addScenario({ action, expectedStatus });
    key = 'scenarios.' + index + '.title';
  }
  await nextTick();
  if (/^scenarios\.\d+\.input$/.test(key)) {
    const firstInput = form.value?.elements.namedItem(key + '[0].key');
    if (firstInput) {
      firstInput.focus();
      return;
    }
  }
  // 问题编号引用保存时的行。删除一行后，仍用原索引找到其余问题对应的控件。
  const parts = key.split('.');
  while (parts.length) {
    const control = form.value?.elements.namedItem(parts.join('.'));
    if (control?.focus) {
      control.focus();
      return;
    }
    parts.pop();
  }
  form.value?.elements.namedItem('entity')?.focus();
}

function fillExample() {
  const example = specForm({
    entity: '访客通行申请',
    fields: [
      { name: 'name', label: '访客姓名', kind: 'text', required: true, values: [] },
      { name: 'kind', label: '通行类型', kind: 'enum', required: true, values: ['访客', '承包商'] },
    ],
    scenarios: [
      { id: 'AC-01', title: '登记访客', given: '访客提供姓名和通行类型', when: '提交登记', then: '创建申请并返回编号', action: 'register', input: { name: '张三', kind: '访客' }, expectedStatus: 201 },
      { id: 'AC-02', title: '拒绝未知通行类型', given: '通行类型不在允许值内', when: '提交登记', then: '拒绝创建申请', action: 'register', input: { name: '张三', kind: '其他' }, expectedStatus: 400 },
      { id: 'AC-03', title: '查询已登记的申请', given: '申请已登记', when: '按编号查询', then: '返回已登记的姓名和通行类型', action: 'lookup', lookupExisting: true, input: { name: '张三', kind: '访客' }, expectedStatus: 200 },
      { id: 'AC-04', title: '查询不存在的申请', given: '申请编号未登记', when: '按编号查询', then: '返回查无记录', action: 'lookup', lookupExisting: false, input: {}, expectedStatus: 404 },
    ],
  });
  draft.value = { ...example, reason: draft.value.reason };
  nextField = draft.value.fields.length;
  nextScenario = draft.value.scenarios.length;
}

function draftSpec() {
  const { entity, fields, scenarios } = draft.value;
  return {
    entity: entity.trim(),
    fields: fields.map(({ name, label, kind, required, values }) => ({
      name: name.trim(), label: label.trim(), kind, required,
      values: kind === 'enum' ? values.split('\n').map((value) => value.trim()).filter(Boolean) : [],
    })),
    scenarios: scenarios.map(({ id, title, action, given, when, then, expectedStatus, lookupExisting, input }, i) => {
      const entries = input.filter(({ key, value }) => key.trim() || value !== '')
        .map(({ key, value }) => [key.trim(), value]);
      if (entries.some(([key]) => !key) || new Set(entries.map(([key]) => key)).size !== entries.length) {
        throw new Error(`场景 ${id || i + 1} 的输入字段名须填写且唯一。`);
      }
      return {
        id: id.trim(), title: title.trim(), action, given: given.trim(), when: when.trim(), then: then.trim(),
        expectedStatus: expectedStatus || 0, input: Object.fromEntries(entries),
        ...(action === 'lookup' ? { lookupExisting } : {}),
      };
    }),
  };
}

async function submit(action) {
  if (busy.value) return;
  const allowed = {
    save: editable.value && !stale.value,
    approve: canDecide.value && completeDesign.value && canApproveCode.value && !stackChanged.value,
    'refresh-design': canDecide.value && !completeDesign.value,
    stack: canDecide.value && !props.base?.commit && stackChanged.value,
    return: canDecide.value && !!returnReason.value.trim(),
    revise: canRevise.value && !!storage.value,
    reopen: canReopen.value,
  };
  if (!allowed[action]) return;
  pending.value = true;
  submitError.value = null;
  try {
    const body = { action, revision: props.current?.revision ?? 0 };
    if (action === 'save') {
      body.spec = draftSpec();
      const reason = draft.value.reason.trim();
      if (canExplain.value && reason) body.reason = reason;
    }
    if (action === 'return') body.reason = returnReason.value.trim();
    if (action === 'revise') body.storage = storage.value;
    if (action === 'stack') body.stack = stack.value;
    if (action === 'approve' && hasCodeBase.value) {
      const { commit, code, draft } = props.base;
      body.base = { commit, code, draft };
      body.codeMode = codeMode.value;
    }
    const submittedVersion = currentVersion.value;
    await props.submitAction(body);
    if (action === 'save') {
      if (currentVersion.value !== submittedVersion) resetDraft();
      else {
        draft.value.reason = '';
        cleanDraft = JSON.stringify(draft.value);
      }
    }
    returnReason.value = '';
    storage.value = '';
  } catch (error) {
    submitError.value = { action, error };
  } finally {
    pending.value = false;
  }
}
</script>

<template>
  <section class="card spec-delivery">
    <div class="ch">
      <span v-html="icon('doc')" />
      <h3>规格交付</h3>
      <span class="spacer" />
      <span :class="['tag', { 't-warn': ['clarification', 'review', 'returned'].includes(shownStage), 't-err': ['blocked', 'failed'].includes(shownStage) }]">
        {{ !shown ? '可启用规格交付' : !archived && shownStage === 'draft' ? '待 DA 发起' : stages[shownStage] || shownStage }}
      </span>
    </div>

    <div v-if="shown || past.length" class="row wrap small muted delivery-meta">
      <span v-if="shown">第 {{ shown.round }} 轮 · 修订 {{ shown.revision }}</span>
      <span v-if="archived">历史只读</span>
      <span v-else-if="locked">已打 tag，只读</span>
      <span v-else-if="!canEdit && !canReview">只读</span>
      <span v-if="shown?.storage">存储 {{ storageLabels[shown.storage] || shown.storage }}</span>
      <span v-if="shown?.commit">提交 <code>{{ shown.commit }}</code></span>
      <span v-if="archived && archived === approvedSnapshot">批准版本 · 提交 <code>{{ approvedDesign.commit }}</code></span>
      <label v-if="past.length" class="row wrap">
        历史版本
        <select v-model="historySelection">
          <option value="">当前版本</option>
          <option v-for="entry in past" :key="historyKey(entry)" :value="historyKey(entry)">
            第 {{ entry.round }} 轮 · 修订 {{ entry.revision }} · {{ stages[entry.stage] || entry.stage }}
          </option>
        </select>
      </label>
      <button v-if="priorTrace" type="button" class="btn small" @click="historySelection = historyKey(priorTrace)">
        查看第 {{ priorTrace.round }} 轮场景追踪
      </button>
    </div>
    <p v-if="shown?.reason && shownStage !== 'failed'" class="delivery-reason">{{ shown.reason }}</p>
    <p v-if="shown?.codeChange" class="small muted">
      代码基线 {{ shown.baseCommit || '首次交付' }}<template v-if="shown.codeChange.code"> · 代码 {{ shown.codeChange.code }}</template>
      <template v-if="shown.codeChange.draft"> · 人工草稿 {{ shown.codeChange.draft }}</template>
    </p>
    <p v-if="shown?.codeChange?.paths?.length" class="small muted">变更文件 {{ shown.codeChange.paths.join('、') }}</p>

    <p v-if="!shown" class="small muted">BA 首次保存业务规格会为此工作项启用规格交付。</p>
    <p v-if="approvedDesign && !approvedSnapshot" class="small muted" role="status">历史账本缺少这版批准设计，无法按提交回看。</p>
    <div v-if="editable && offerBaSession" class="row wrap small">
      <span class="muted">首次使用 BA 视角编辑时，请先建立会话。</span>
      <button type="button" class="btn small" :disabled="busy" @click="emit('activate-ba')">建立 BA 会话</button>
    </div>
    <p v-if="submitError" class="delivery-error small" role="alert">{{ submitError.error.message }}</p>
    <p v-if="approvalScopeError" class="small muted">请 BA 在「补输入」中更新数据范围，再确认方案。</p>
    <p v-if="pending" class="small muted" role="status">正在提交并刷新…</p>

    <div v-if="canDecide || canRevise || canReopen" class="delivery-section da-actions">
      <div v-if="canDecide && !base?.commit" class="row wrap">
        <label :for="stackControlId">技术栈</label>
        <select :id="stackControlId" v-model="stack" :disabled="busy">
          <option value="go">Go</option>
          <option value="typescript">TypeScript · Node.js 24 LTS</option>
        </select>
        <button type="button" class="btn small" :disabled="busy || !stackChanged" @click="submit('stack')">更新技术方案</button>
      </div>
      <div v-if="canDecide && hasCodeBase" class="row wrap">
        <span class="small muted">基线提交 {{ base.commit || '无' }} · 代码 {{ base.code || '无' }} · 草稿 {{ base.draft || '无' }}</span>
        <label v-if="base.draft || !base.rules">代码处理方式
          <select v-model="codeMode">
            <option value="">请选择</option>
            <option v-if="base.rules && base.manual" value="increment">在选定草稿上增量生成</option>
            <option v-if="base.manual" value="manual">采用人工草稿作为实现</option>
          </select>
        </label>
        <button v-if="base.draft || !base.rules" type="button" class="btn small" @click="$emit('edit-code')">打开代码编辑器</button>
      </div>
      <div class="row wrap">
        <button v-if="canDecide && !completeDesign" type="button" class="btn small" :disabled="busy" @click="submit('refresh-design')">补齐设计文档</button>
        <button v-if="canDecide" type="button" class="btn primary small" :disabled="busy || !completeDesign || !canApproveCode || stackChanged" @click="submit('approve')">确认技术方案</button>
        <button v-if="canReopen" type="button" class="btn small" :disabled="busy" @click="submit('reopen')">开启新轮次</button>
        <span v-if="canReopen" class="small muted">本轮证据会进入历史，新轮次需重新确认方案。</span>
      </div>
      <details v-if="canDecide">
        <summary>退回 BA</summary>
        <form class="decision" @submit.prevent="submit('return')">
          <label>退回原因<textarea v-model="returnReason" rows="2" required /></label>
          <button type="submit" class="btn small" :disabled="busy || !returnReason.trim()">退回方案</button>
        </form>
      </details>
      <details v-if="canRevise">
        <summary>调整存储并重出方案</summary>
        <form class="row wrap decision" @submit.prevent="submit('revise')">
          <label>存储方式
            <select v-model="storage" required>
              <option value="">请选择</option>
              <option v-for="(label, value) in storageLabels" :key="value" :value="value">{{ label }}</option>
            </select>
          </label>
          <button type="submit" class="btn small" :disabled="busy || !storage">重出方案</button>
        </form>
      </details>
    </div>

    <div v-if="shown?.docs || shown?.trace?.length" :key="historyKey(shown)" class="delivery-section">
      <template v-for="[key, label, filename] in designDocs" :key="key">
        <details v-if="shown.docs?.[key]" :open="key === 'plan' && (canDecide || archived === approvedSnapshot && !!archived)">
          <summary>{{ label }} · {{ filename }}</summary>
          <div class="dc-body delivery-doc" v-html="md2html(shown.docs[key])" />
        </details>
      </template>
      <details v-if="shown.trace?.length" :open="!!archived || ['verified', 'blocked'].includes(shown.stage)">
        <summary>场景追踪（{{ shown.trace.length }}）</summary>
        <div class="trace-scroll">
          <table class="tb">
            <thead><tr><th scope="col">场景</th><th scope="col">任务</th><th scope="col">实现</th><th scope="col">测试</th><th scope="col">结果</th></tr></thead>
            <tbody>
              <tr v-for="(entry, i) in shown.trace" :key="i">
                <td>{{ entry.id }}</td><td>{{ entry.task }}</td><td><code>{{ entry.implementation }}</code></td><td><code>{{ entry.test }}</code></td>
                <td>{{ entry.result && entry.result !== 'Unknown' ? entry.result : '判不了' }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </details>
    </div>

    <div v-if="questions.length" class="delivery-section clarification">
      <h4>业务澄清（{{ questions.length }}）</h4>
      <p v-if="editable" class="small muted">逐条填写答案，提交后系统会重新检查还有哪些问题待确认。</p>
      <ul>
        <li v-for="question in questions" :key="question.key">
          <span>{{ question.prompt }}</span>
          <button v-if="editable && !stale" type="button" class="btn small" :disabled="pending" @click="fillAnswer(question.key)">填写答案</button>
        </li>
      </ul>
      <button v-if="editable" type="submit" :form="formId" class="btn primary small clarification-submit"
        :disabled="busy || stale">提交澄清答案</button>
    </div>

    <details v-if="editable || shown?.spec" class="delivery-section structured-spec"
      :open="specOpen" @toggle="specOpen = $event.currentTarget.open">
      <summary>
        结构化业务规格
        <span class="small muted spec-toggle" aria-hidden="true">{{ specOpen ? '收起' : '展开' }}</span>
      </summary>
      <form :id="formId" ref="form" @submit.prevent="submit('save')">
        <datalist v-if="editable" :id="fieldList">
          <option v-for="field in draft.fields.filter(({ name }) => name.trim())" :key="field.index" :value="field.name.trim()">{{ field.label }}</option>
        </datalist>
        <button v-if="editable && !stale && !draft.entity && !draft.fields.length && !draft.scenarios.length"
          type="button" class="btn small spec-example" :disabled="busy" @click="fillExample">填入访客申请示例</button>
        <div v-if="stale" class="row wrap small" role="status">
          <span>规格已有新修订。载入最新修订会替换本页尚未保存的输入。</span>
          <button type="button" class="btn small" :disabled="busy" @click="resetDraft">载入最新修订</button>
        </div>
        <fieldset class="spec-fields" :disabled="pending || stale">
          <label>业务实体
            <input v-model="displayedSpec.entity" name="entity" :readonly="!editable" placeholder="例如：访客通行申请" />
          </label>
          <label v-if="canExplain" class="business-explanation">业务说明（选填）
            <textarea v-model="draft.reason" rows="2" placeholder="说明本次业务决定的依据" />
          </label>

          <div class="row wrap form-heading">
            <b>业务字段</b><span class="spacer" />
            <button v-if="editable" type="button" name="fields" class="btn small" @click="draft.fields.push(fieldForm(nextField++))">添加字段</button>
          </div>
          <p v-if="!displayedSpec.fields.length" class="small muted">暂无字段。</p>
          <fieldset v-for="(field, i) in displayedSpec.fields" :key="field.index" class="spec-row">
            <legend>{{ field.label || '字段 ' + (i + 1) }}</legend>
            <div class="form-grid">
              <label>字段名<input v-model="field.name" :name="'fields.' + field.index + '.name'" :readonly="!editable" placeholder="例如：kind" /></label>
              <label>业务名称<input v-model="field.label" :name="'fields.' + field.index + '.label'" :readonly="!editable" placeholder="例如：通行类型" /></label>
              <label>字段类型
                <select v-model="field.kind" :name="'fields.' + field.index + '.kind'" :disabled="!editable">
                  <option value="">待确认</option><option value="text">文本</option><option value="enum">枚举</option>
                </select>
              </label>
              <label>是否必填
                <select v-model="field.required" :name="'fields.' + field.index + '.required'" :disabled="!editable">
                  <option :value="null">待确认</option><option :value="true">必填</option><option :value="false">选填</option>
                </select>
              </label>
              <label v-if="field.kind === 'enum'" class="field-wide">允许值（每行一项）
                <textarea v-model="field.values" :name="'fields.' + field.index + '.values'" :readonly="!editable" rows="2" />
              </label>
            </div>
            <button v-if="editable" type="button" class="btn small" @click="draft.fields.splice(i, 1)">移除此字段</button>
          </fieldset>

          <div class="row wrap form-heading">
            <b>验收场景</b><span class="spacer" />
            <button v-if="editable" type="button" name="scenarios" class="btn small" @click="addScenario()">添加场景</button>
          </div>
          <p v-if="!displayedSpec.scenarios.length" class="small muted">暂无场景。</p>
          <fieldset v-for="(scenario, i) in displayedSpec.scenarios" :key="scenario.index" class="spec-row">
            <legend>{{ scenario.id || '场景 ' + (i + 1) }}{{ scenario.title ? ' · ' + scenario.title : '' }}</legend>
            <div class="form-grid">
              <label v-for="(label, key) in scenarioText" :key="key">
                {{ label }}
                <input v-model="scenario[key]" :name="'scenarios.' + scenario.index + '.' + key" :readonly="!editable" :placeholder="key === 'id' ? '例如：AC-01' : undefined" />
              </label>
              <label>操作类型
                <select v-model="scenario.action" :name="'scenarios.' + scenario.index + '.action'" :disabled="!editable" @change="chooseAction(scenario)">
                  <option value="">待确认</option><option value="register">登记</option><option value="lookup">按编号查询</option>
                </select>
              </label>
              <label>预期响应
                <select v-model="scenario.expectedStatus" :name="'scenarios.' + scenario.index + '.expectedStatus'" :disabled="!editable">
                  <option :value="0">待确认</option>
                  <option v-for="status in actionStatuses[scenario.action] || [201, 400, 200, 404]" :key="status" :value="status">
                    {{ statuses[status] }}（{{ status }}）
                  </option>
                </select>
              </label>
              <label v-if="scenario.action === 'lookup'">查询前是否已登记
                <select v-model="scenario.lookupExisting" :name="'scenarios.' + scenario.index + '.lookupExisting'" :disabled="!editable">
                  <option :value="null">待确认</option><option :value="true">已登记</option><option :value="false">未登记</option>
                </select>
              </label>
            </div>
            <div class="row wrap form-heading">
              <b>场景输入</b><span class="spacer" />
              <button v-if="editable" type="button" :name="'scenarios.' + scenario.index + '.input'" class="btn small"
                @click="scenario.input.push({ key: '', value: '' })">添加输入</button>
            </div>
            <p v-if="editable && scenario.action === 'lookup' && scenario.lookupExisting === true" class="small muted">
              测试会使用这些业务字段先登记一条记录，再按编号查询。
            </p>
            <p v-else-if="editable && scenario.action === 'lookup' && scenario.lookupExisting === false" class="small muted">测试会查询一个未登记的编号。</p>
            <p v-if="!scenario.input.length" class="small muted">暂无输入。</p>
            <div v-for="(entry, j) in scenario.input" :key="j" class="input-row">
              <label>输入字段名
                <input v-model="entry.key" :name="'scenarios.' + scenario.index + '.input[' + j + '].key'"
                  :readonly="!editable" :list="editable ? fieldList : undefined" placeholder="选择已声明字段" />
              </label>
              <label>输入值<input v-model="entry.value" :name="'scenarios.' + scenario.index + '.input.' + entry.key" :readonly="!editable" /></label>
              <button v-if="editable" type="button" class="btn small" @click="scenario.input.splice(j, 1)">移除此输入</button>
            </div>
            <button v-if="editable" type="button" class="btn small" @click="draft.scenarios.splice(i, 1)">移除此场景</button>
          </fieldset>
        </fieldset>
        <button v-if="editable" type="submit" class="btn primary small" :disabled="busy || stale">保存业务规格</button>
      </form>
    </details>
  </section>
</template>

<style scoped>
.spec-delivery { overflow-wrap: anywhere; }
.delivery-meta { margin-bottom: 8px; }
.delivery-section { border-top: 1px solid var(--line-c); margin-top: 12px; padding-top: 10px; }
.delivery-section h4 { margin: 0; font-size: 12.5px; }
.delivery-section details + details, .da-actions details { margin-top: 7px; }
.delivery-section summary { cursor: pointer; }
.structured-spec > summary { font-weight: 600; padding-block: 3px; }
.spec-toggle { float: inline-end; font-weight: 400; }
.structured-spec > form { margin-top: 8px; }
.spec-example { margin-bottom: 8px; }
.delivery-doc, .trace-scroll { max-width: 100%; overflow-x: auto; }
.delivery-reason { white-space: pre-wrap; }
.delivery-error { color: var(--err); white-space: pre-wrap; }
.clarification { background: var(--bg-warn-soft2); border: 1px solid var(--line-warn); border-radius: 7px; padding: 10px; }
.clarification p { margin: 4px 0 0; }
.clarification ul { margin: 5px 0 0; padding-inline-start: 20px; }
.clarification li { padding: 3px 0; }
.clarification li button { margin-inline-start: 8px; }
.clarification-submit { margin-top: 8px; }

.spec-delivery label { display: grid; gap: 3px; color: var(--tx-7); font-size: 11.5px; }
.delivery-meta label { display: flex; }
.spec-delivery :is(input, textarea, select) {
  min-width: 0; max-width: 100%; padding: 6px 8px; border: 1px solid var(--line-g);
  border-radius: 6px; background: var(--bg-editor); color: var(--tx-2); font: inherit;
}
.spec-delivery :is(input, textarea, select):disabled { opacity: 1; }
.spec-delivery :is(input, textarea, select):focus-visible { outline: 2px solid var(--accent); outline-offset: 1px; }
.spec-delivery textarea { resize: vertical; }
.spec-fields, .spec-row { min-width: 0; margin: 0 0 8px; }
.spec-fields { border: 0; padding: 0; }
.spec-row { border: 1px solid var(--line-g); border-radius: 7px; padding: 8px; }
.spec-row legend { max-width: 100%; padding: 0 4px; }
.spec-row > .btn, .decision { margin-top: 8px; }
.decision > .btn { margin-top: 4px; }
.form-heading { margin: 8px 0 6px; }
.business-explanation { margin-top: 8px; }
.form-grid, .input-row { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; }
.field-wide { grid-column: 1 / -1; }
.input-row { grid-template-columns: repeat(2, minmax(0, 1fr)) auto; align-items: end; margin-bottom: 6px; }
@media (max-width: 560px) {
  .form-grid, .input-row { grid-template-columns: minmax(0, 1fr); }
  .input-row .btn { justify-self: start; }
}
</style>
