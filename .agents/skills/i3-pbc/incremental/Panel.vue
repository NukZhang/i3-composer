<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { request } from '../../../infrastructure/http/request'
const props = defineProps<{id:string, writable:boolean}>()
const emit = defineEmits<{saved:[]}>()
const url = '@@path@@'.replace('{id}',encodeURIComponent(props.id))
const values = ref<(string|number)[]>([])
const total = ref<number|null>(null)
const value = ref<string|number>(''), error = ref(''), busy = ref(false)
async function sync(save:boolean) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const response = await request(url, save ? {value:value.value} : undefined)
    const body = await response.json()
    values.value = body.values
    total.value = body.total
    value.value = @@initial@@
    if (save) emit('saved')
  } catch(e) {
    error.value = e instanceof Error ? e.message : '操作失败'
  } finally { busy.value = false }
}
onMounted(() => sync(false))
</script>
<template>
  <section class="change">
    <h3>@@title@@</h3>
    <p v-if="values.length && (!writable || @@child@@)">{{values.join('、')}}</p>
    <p v-if="total !== null">合计 {{total}}</p>
    <form v-if="writable" @submit.prevent="sync(true)">
      <label><input aria-label="@@title@@" v-model="value" required type="@@input@@" maxlength="200" min="0"></label>
      <button :disabled="busy">@@action@@</button>
    </form>
    <p role="alert" v-if="error">{{error}}</p>
  </section>
</template>
<style scoped>
.change { border-top: 1px solid #dae5ea; padding: 10px 0 }
.change h3 { font-size: 14px; margin: 0 0 6px }
.change p { margin: 4px 0; overflow-wrap: anywhere }
.change form { display:flex; gap:8px; align-items:center }
.change label { flex:1; min-width:0; margin:0 }
.change input { width:100%; min-width:0; margin:0 }
.change button { flex:none; background:#08786f; color:white; border:none; padding:9px 14px }
</style>
