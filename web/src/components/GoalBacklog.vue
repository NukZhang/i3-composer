<script setup>
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue';
import { api } from '../api.js';

// 父页面以会话 id 为 key，切换 Goal 时表单及投影随会话一起销毁。
const props = defineProps({ project: String, sessionId: String, dispatchId: String });
const projection = ref(null);
const readError = ref('');
const writeError = ref('');
const reasons = ref([]);
const editing = ref(false);
const saving = ref(false);
const form = reactive({ unitId: '', title: '', accept: '', data: '', acceptBy: '', complyBy: '' });
const goal = computed(() => projection.value?.goals[0]);
let read;
let poll;
let closed = false;

async function refresh() {
  read?.abort();
  const request = new AbortController();
  read = request;
  try {
    const result = await api.projectGoals(props.project, props.sessionId, request.signal);
    if (request.signal.aborted) return;
    projection.value = result;
    readError.value = '';
  } catch (error) {
    if (request.signal.aborted) return;
    projection.value = null;
    readError.value = error.message;
  } finally {
    if (read === request) read = null;
  }
}

function openForm() {
  if (projection.value.units.length === 1) form.unitId = projection.value.units[0].id;
  editing.value = true;
}

const lines = value => value.split('\n').map(line => line.trim()).filter(Boolean);

async function submit() {
  if (saving.value || !projection.value?.canMaterialize || goal.value?.item) return;
  writeError.value = '';
  reasons.value = [];
  saving.value = true;
  try {
    await api.materializeGoal(props.project, props.sessionId, {
      ...form, dispatchId: props.dispatchId, accept: lines(form.accept), data: lines(form.data),
    });
    if (!closed) await refresh();
  } catch (error) {
    writeError.value = error.message;
    reasons.value = error.body?.reasons || [];
    if (!closed && (error.status === 409 || error.httpStatus === 409)) {
      await refresh();
      if (goal.value?.item) editing.value = false;
    }
  } finally {
    saving.value = false;
  }
}

onMounted(() => {
  refresh();
  poll = setInterval(() => { if (!read && !saving.value) refresh(); }, 5000);
});
onUnmounted(() => {
  closed = true;
  clearInterval(poll);
  read?.abort();
});
</script>

<template>
  <section class="card" aria-label="Goal 交付需求">
    <div class="ch"><h3>交付需求</h3></div>
    <p v-if="readError" class="small muted" role="status">读不到交付需求。{{ readError }}</p>
    <template v-else-if="goal?.item">
      <p class="small"><strong>{{ goal.item.title }}</strong></p>
      <p class="small muted">{{ goal.item.progress }} · {{ goal.item.node }}</p>
      <a class="btn small" :href="goal.item.href">查看需求 {{ goal.item.id }}</a>
    </template>
    <template v-else-if="projection">
      <p class="small muted">尚未创建需求。</p>
      <template v-if="projection.canMaterialize">
        <p v-if="!projection.units.length" class="small muted">项目需要先登记交付单元。</p>
        <button v-else-if="!editing" class="btn small" type="button" @click="openForm">确认需求意图</button>
        <form v-else @submit.prevent="submit">
          <p class="small muted">填写的业务信息会显示在交付工作台。</p>
          <div class="field">
            <label for="goal-unit">交付单元</label>
            <select id="goal-unit" v-model="form.unitId" :disabled="saving" required>
              <option value="" disabled>选择单元</option>
              <option v-for="unit in projection.units" :key="unit.id" :value="unit.id">{{ unit.name }}</option>
            </select>
          </div>
          <div class="field">
            <label for="goal-title">需求标题</label>
            <input id="goal-title" v-model="form.title" :disabled="saving" maxlength="80" required />
          </div>
          <div class="field">
            <label for="goal-accept">验收口径</label>
            <textarea id="goal-accept" v-model="form.accept" :disabled="saving" rows="2" placeholder="当……则……，每行一条" required />
          </div>
          <div class="field">
            <label for="goal-data">数据范围</label>
            <textarea id="goal-data" v-model="form.data" :disabled="saving" rows="2" placeholder="每行一个库表或字段" required />
          </div>
          <div class="field">
            <label for="goal-accept-by">验收人</label>
            <input id="goal-accept-by" v-model="form.acceptBy" :disabled="saving" required />
          </div>
          <div class="field">
            <label for="goal-comply-by">合规背责人</label>
            <input id="goal-comply-by" v-model="form.complyBy" :disabled="saving" required />
          </div>
          <div v-if="writeError" class="small t-err" role="alert">
            {{ writeError }}
            <p v-for="reason in reasons" :key="reason.k">{{ reason.fix }}</p>
          </div>
          <button class="btn small primary" type="submit" :disabled="saving">确认并创建需求</button>
        </form>
      </template>
    </template>
  </section>
</template>
