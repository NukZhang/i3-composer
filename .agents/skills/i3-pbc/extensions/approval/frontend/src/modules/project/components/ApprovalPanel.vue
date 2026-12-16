<script setup lang="ts">
import {ref,onMounted} from 'vue'
import {approval} from '../api/projectApi'
const props = defineProps<{id:string,writable:boolean}>()
const labels = {NEW:'未提交',SENDING:'待确认',PENDING:'审批中',APPROVED:'已通过',REJECTED:'已驳回'}
const status = ref<keyof typeof labels>()
const busy = ref(false)
const error = ref('')
async function refresh(submit=false) {
  busy.value = true
  error.value = ''
  try {
    status.value = (await approval(props.id,submit)).status
  } catch {
    error.value = '审批服务暂不可用，请刷新确认'
  } finally { busy.value = false }
}
onMounted(()=>refresh())
</script>
<template>
  <div class="approval">
    <strong>立项审批 · {{status ? labels[status] : '待查询'}}</strong>
    <button v-if="writable && (status==='NEW'||status==='SENDING')" class="primary"
      :disabled="busy" @click="refresh(true)">{{status==='NEW'?'提交审批':'重试提交'}}</button>
    <button :disabled="busy" @click="refresh()">刷新审批</button>
    <span v-if="error" role="alert">{{error}}</span>
  </div>
</template>
<style scoped>
.approval{display:flex;align-items:center;gap:8px;flex-wrap:wrap;padding:16px 0;border-top:1px solid #dde4ec}
.approval strong{margin-right:auto;font-size:14px;color:#215e53}
</style>
