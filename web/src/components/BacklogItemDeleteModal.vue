<script setup>
import { ref, watch } from 'vue';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { refresh, toast } from '../store.js';

const props = defineProps({
  open: { type: Boolean, default: false },
  item: { type: Object, default: null },
  unitId: { type: String, default: '' },
  cascadeTasks: { type: Array, default: () => [] },
});

const emit = defineEmits(['close', 'deleted']);

const deleting = ref(false);
const errorMsg = ref('');

watch(
  () => [props.open, props.item?.id],
  () => {
    deleting.value = false;
    errorMsg.value = '';
  },
);

function close() {
  if (deleting.value) return;
  emit('close');
}

async function confirmDelete() {
  if (!props.item?.id || deleting.value) return;
  deleting.value = true;
  errorMsg.value = '';
  const pbc = props.unitId || props.item.pbc || '';
  try {
    const res = await api.deleteItem(props.item.id, pbc);
    const n = Array.isArray(res?.cascadeIds) ? res.cascadeIds.length : 0;
    toast(n > 0 ? `已删除工作项 ${props.item.id} 及名下 ${n} 个未开始子任务` : `已删除工作项 ${props.item.id}`, 'ok');
    await refresh();
    emit('deleted', res || { id: props.item.id });
    emit('close');
  } catch (e) {
    errorMsg.value = e.message || '删除失败，请重试';
    toast(errorMsg.value, 'err');
    if (e.status === 409) {
      await refresh();
    }
  } finally {
    deleting.value = false;
  }
}
</script>

<template>
  <div
    v-if="open && item"
    class="bk-del-mask"
    role="dialog"
    aria-modal="true"
    aria-labelledby="bk-del-modal-title"
    data-testid="backlog-delete-modal"
    @click.self="close"
    @keydown.esc.stop="close"
  >
    <div class="bk-del-modal">
      <div class="bk-del-hd">
        <span class="bk-del-ico" v-html="icon('alert', 14)" />
        <h2 id="bk-del-modal-title">确认删除工作项</h2>
        <span class="spacer" />
        <button type="button" class="btn small ghost" :disabled="deleting" @click="close">关闭</button>
      </div>

      <div class="bk-del-bd">
        <div v-if="errorMsg" class="bk-del-err" role="alert" data-testid="backlog-delete-error">
          {{ errorMsg }}
        </div>

        <p class="bk-del-lead">
          确定要删除以下未开始工作项吗？删除后将从需求池、单元状态与 Super Agent 视图中移除。
        </p>

        <div class="bk-del-target">
          <span class="tag t-info mono" style="font-size: 10.5px">{{ item.id }}</span>
          <span class="bk-del-title">{{ item.t || item.title }}</span>
        </div>

        <div v-if="cascadeTasks.length > 0" class="bk-del-cascade" data-testid="backlog-delete-cascade">
          <div class="bk-del-cascade-hd">
            将同步移除名下 <b>{{ cascadeTasks.length }}</b> 个未开始子任务：
          </div>
          <ul class="bk-del-cascade-list">
            <li v-for="t in cascadeTasks" :key="t.id">
              <code class="mono">{{ t.id }}</code>
              <span>{{ t.t || t.title }}</span>
            </li>
          </ul>
        </div>

        <div class="small muted">
          账本严格遵循只追加原则，本次操作将记录 <code>item.deleted</code> 事实，不影响其他已开始工作项。
        </div>
      </div>

      <div class="bk-del-ft">
        <span class="spacer" />
        <button type="button" class="btn small" :disabled="deleting" @click="close">取消</button>
        <button
          type="button"
          class="btn small danger"
          :disabled="deleting"
          data-testid="backlog-delete-confirm"
          @click="confirmDelete"
        >{{ deleting ? '删除中…' : '确认删除' }}</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.bk-del-mask {
  position: fixed;
  inset: 0;
  background: var(--mask);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 95;
  padding: 16px;
}
.bk-del-modal {
  width: min(460px, 94vw);
  max-height: 88vh;
  background: var(--bg-modal);
  border: 1px solid var(--line-c);
  border-radius: 12px;
  box-shadow: 0 20px 52px var(--shadow-1);
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.bk-del-hd {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--line-1);
  background: var(--bg-top);
}
.bk-del-ico {
  color: var(--err-2);
  display: inline-flex;
  align-items: center;
}
.bk-del-hd h2 {
  font-size: 14px;
  margin: 0;
  font-weight: 650;
  color: var(--tx-0);
}
.bk-del-bd {
  padding: 14px 16px;
  display: flex;
  flex-direction: column;
  gap: 10px;
  overflow: auto;
}
.bk-del-lead {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--tx-2);
}
.bk-del-err {
  padding: 8px 11px;
  border-radius: 8px;
  border: 1px solid var(--line-err);
  background: var(--bg-err-soft);
  color: var(--err-2);
  font-size: 12px;
}
.bk-del-target {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 9px 11px;
  border-radius: 8px;
  border: 1px solid var(--line-c);
  background: var(--bg-inset);
}
.bk-del-title {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--tx-0);
  word-break: break-word;
}
.bk-del-cascade {
  padding: 9px 11px;
  border-radius: 8px;
  border: 1px solid var(--line-err);
  background: var(--bg-err-soft);
  color: var(--tx-1);
  font-size: 12px;
}
.bk-del-cascade-hd {
  color: var(--err-2);
  margin-bottom: 6px;
}
.bk-del-cascade-list {
  margin: 0;
  padding-left: 16px;
  display: flex;
  flex-direction: column;
  gap: 3px;
  max-height: 140px;
  overflow: auto;
}
.bk-del-cascade-list li {
  display: flex;
  align-items: baseline;
  gap: 6px;
  font-size: 11.5px;
  color: var(--tx-2);
}
.bk-del-ft {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 16px;
  border-top: 1px solid var(--line-1);
  background: var(--bg-inset);
}
</style>
