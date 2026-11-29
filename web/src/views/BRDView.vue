<script setup>
import { computed, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import { S, refresh, toast, currentProject, currentWorkspace } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';

const brd = computed(() => S.brd || { v: '—', versions: [], text: '', words: 0 });
const proj = computed(() => currentProject());
const ws = computed(() => currentWorkspace());
const title = computed(() => {
  const p = proj.value;
  if (!p) return 'BRD';
  return 'BRD · ' + (ws.value ? ws.value.name + ' / ' : '') + p.name;
});
const can = computed(() => (S.acts || []).includes('brd'));
const text = ref('');
const note = ref('');
const dirty = computed(() => text.value !== (brd.value.text || ''));
const templateOpen = ref(false);
const insertedTemplate = ref('');
const templateText = computed(() => [
  '## 待确认事项',
  '- ' + (proj.value?.name || '本项目') + '：谁在什么场景下用、现在怎么解决',
  '- 做完之后哪个数会变（量化口径）',
  '- 不做的话哪个数不会变',
  '- 边界与例外：哪些情况不做 / 要人工确认',
].join('\n'));
const canAppendTemplate = computed(() => can.value && !text.value.includes(templateText.value));
const undoStart = computed(() => {
  if (!insertedTemplate.value) return -1;
  // 只撤销仍可唯一识别的原插入片段，避免覆盖此后录入的文字。
  const start = text.value.indexOf(insertedTemplate.value);
  return start === text.value.lastIndexOf(insertedTemplate.value) ? start : -1;
});

watch(
  () => brd.value.v,
  () => {
    text.value = brd.value.text || '';
    templateOpen.value = false;
    insertedTemplate.value = '';
  },
  { immediate: true },
);

function onInput(e) {
  text.value = e.target.value;
}

async function save() {
  if (!can.value) {
    toast('只有 BA 能保存 BRD', 'err');
    return;
  }
  if (!text.value.trim()) {
    toast('内容为空，不能保存', 'err');
    return;
  }
  try {
    const j = await api.saveBRD(text.value, note.value || '人工编辑：' + text.value.split('\n')[0].slice(0, 18), S.projId);
    toast('已保存草稿 ' + j.v, 'ok');
    note.value = '';
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}

function appendTemplate() {
  if (!canAppendTemplate.value) return;
  const trailingLineBreaks = text.value.match(/\n{0,2}$/)[0].length;
  const separator = text.value ? '\n'.repeat(2 - trailingLineBreaks) : '';
  insertedTemplate.value = separator + templateText.value;
  text.value += insertedTemplate.value;
  templateOpen.value = false;
  toast('模板已追加到草稿，请检查后保存', 'ok');
}

function undoTemplate() {
  const start = undoStart.value;
  if (!can.value || start < 0) return;
  text.value = text.value.slice(0, start) + text.value.slice(start + insertedTemplate.value.length);
  insertedTemplate.value = '';
  toast('已撤销模板插入', 'ok');
}
</script>

<template>
  <PageHeader
    :title="title"
    :sub="'项目级制品。BA 编辑 BRD，每次保存生成一个草稿版本。' + (proj && !proj.brd ? ' 这一份还没建过：先保存一次就是 v0.1。' : '')"
  >
    <button class="btn small" @click="S.view = 'projects'"><span v-html="icon('box', 12)" /> 返回项目</button>
    <button class="btn small" :disabled="!can" :aria-expanded="can && templateOpen" aria-controls="brd-template-preview" @click="templateOpen = !templateOpen">
      <span v-html="icon('doc', 12)" /> 预览待确认事项模板
    </button>
    <button v-if="insertedTemplate && can" class="btn small" :disabled="undoStart < 0" :title="undoStart < 0 ? '请在正文中手动调整改动过的模板' : undefined" @click="undoTemplate">
      撤销模板插入
    </button>
    <button class="btn small primary" :disabled="!can" @click="save">保存为草稿</button>
  </PageHeader>

  <div v-if="!can" class="perm-note">
    <span v-html="icon('lock', 12)" /> 当前角色 <b>{{ S.roleName || S.role }}</b> 无权编辑 BRD（BA 专属）
  </div>

  <section v-show="templateOpen && can" id="brd-template-preview" class="card" aria-labelledby="brd-template-heading">
    <div class="ch"><h3 id="brd-template-heading">待确认事项模板</h3></div>
    <pre class="brd-template-text">{{ templateText }}</pre>
    <div class="row">
      <button class="btn small" @click="templateOpen = false">取消预览</button>
      <button class="btn small primary" :disabled="!canAppendTemplate" @click="appendTemplate">追加到草稿</button>
    </div>
  </section>

  <div class="card" style="padding: 0; overflow: hidden; margin-bottom: 11px">
    <div class="ed-bar">
      <span class="mono small" style="color: var(--info)">BRD.md</span>
      <span class="spacer" style="flex: 1" />
      <span class="small muted">{{ text.length }} 字 · {{ text.split('\n').length }} 行</span>
      <span v-if="dirty" class="tag t-warn" style="margin-left: 8px">未保存</span>
      <input v-model="note" placeholder="保存说明（可选）" style="width: 200px; margin-left: 8px; padding: 4px 8px; font-size: 11px" />
    </div>
    <textarea id="brd-ed" class="md-edit" spellcheck="false" :readonly="!can" :value="text" @input="onInput" />
  </div>

  <div class="card">
    <div class="ch">
      <span v-html="icon('git')" /><h3>BRD 版本线（渐进）</h3><span class="spacer" />
      <span class="small muted">{{ brd.v }} · 草稿随提交进入制品树</span>
    </div>
    <div v-for="v in (brd.versions || []).slice().reverse()" :key="v.v + v.at" class="row" style="padding: 5px 0; border-bottom: 1px solid var(--line-e); font-size: 11.5px">
      <span class="mono" style="color: var(--warn); width: 50px">{{ v.v }}</span>
      <span class="tag" :class="v.st === 'draft' ? 't-warn' : v.st === 'superseded' ? 't-gray' : 't-ok'" style="font-size: 9px">
        {{ v.st === 'draft' ? '草稿' : v.st === 'superseded' ? '已被覆盖' : '已接受' }}
      </span>
      <span class="muted" style="flex: 1">{{ v.note }}</span>
      <span class="small muted">{{ v.by }} · {{ v.at }}</span>
    </div>
    <div v-if="!(brd.versions || []).length" class="small muted">还没有版本。保存一次就会生成 v1.0 草稿。</div>
  </div>
</template>

<style scoped>
.brd-template-text {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  color: var(--tx-2);
  line-height: 1.8;
  padding: 10px 12px;
  background: var(--bg-editor);
  border-radius: 6px;
}
</style>
