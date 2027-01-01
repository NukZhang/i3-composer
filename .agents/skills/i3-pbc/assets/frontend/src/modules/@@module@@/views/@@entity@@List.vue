<script setup lang="ts">
import MetricValue from '../../../shared/components/MetricValue.vue'
import { metricUnits } from '../../../shared/metrics'
import { metricData } from '../../../infrastructure/http/request'
import { ref, nextTick, watch } from 'vue'
import { use@@entity@@List } from '../composables/use@@entity@@List'
import FilterBar from '../../../shared/components/FilterBar.vue'
import { useDrawerStack } from '../../../shared/composables/useDrawerStack'
import Grid from '../components/@@entity@@Table.vue'
import * as api from '../api/@@module@@Api'
import { fields } from '../types/@@module@@'
@@write@@
import CreateForm from '../components/CreateForm.vue'
import type { Draft } from '../types/@@module@@'
@@end@@
const {data,keyword,page,size,sort,desc,selected,loggedIn,writable,busy,message,
       search,order,move,run,load,clear} = use@@entity@@List()
const username = ref(''), password = ref(''), dialog = ref<HTMLDialogElement>()
const drawers = useDrawerStack(() => !busy.value)
watch(drawers.stack, stack => { if (!stack.length) dialog.value?.close() })
async function signIn() {
  await run(async () => { await api.login(username.value,password.value); await load() })
  password.value = ''
}
function open(id:string) {
  run(async () => { selected.value = await api.detail(id); drawers.push('detail'); dialog.value?.showModal() })
}
@@write@@
const creating = ref(false)
async function start() {
  message.value = ''
  creating.value = true
  await nextTick()
  drawers.push('create')
  dialog.value?.showModal()
}
function save(draft:Draft) {
  run(async () => {
    selected.value = await api.create(draft)
    creating.value = false
    await load()
  })
}
@@end@@
function close() {
  drawers.clear()
  selected.value = undefined
  message.value = ''
@@write@@
  creating.value = false
@@end@@
}
</script>
<template>
  <header>
    <div><svg viewBox="0 0 36 36" aria-hidden="true"><path fill="#42e1b4" d="M2 8 18 1l16 7-16 7zM2 15l16 7 16-7v6l-16 7-16-7z"/><path fill="white" d="m2 24 16 7 16-7v4l-16 7-16-7z"/></svg>
      <strong>业务工作台</strong><small>@@title@@</small>
      <button v-if="loggedIn" :disabled="busy" @click="run(async()=>{await api.logout();clear()})">退出</button>
    </div>
  </header>
  <main>
    <p v-if="message && !dialog?.open" role="alert">{{ message }}</p>
    <form v-if="!loggedIn" class="signin" @submit.prevent="signIn">
      <h1>登录工作台</h1>
      <label>账号<input v-model="username" required autocomplete="username"></label>
      <label>密码<input v-model="password" required type="password" autocomplete="current-password"></label>
      <button class="primary" :disabled="busy">登录</button>
    </form>
    <template v-else>
      <div class="heading">
        <h1>@@title@@</h1>
@@write@@
        <button v-if="writable" class="primary" :disabled="busy" @click="start"><span aria-hidden="true">＋ </span>新增</button>
@@end@@
      </div>
      <article>
        <div class="tools">
          <FilterBar :busy="busy" @search="search" @reset="keyword = ''; search()">
            <input type="search" maxlength="100" placeholder="搜索关键字或所属范围" aria-label="关键词" v-model="keyword">
          </FilterBar>
          <button :disabled="busy" @click="move(0)">刷新</button>
          <aside v-if="data && data.sum!==null">匹配记录 · @@summaryLabel@@合计 <b>{{ data.sum.toLocaleString() }}</b></aside>
        </div>
        <Grid v-if="data" :data="data" :sort="sort" :desc="desc" :busy="busy" @order="order" @open="open" />
        <footer v-if="data">
          <span>共 {{data.total}} 条</span>
          <button :disabled="busy||page===1" @click="move(-1)">上一页</button>
          <span>{{ page }} / {{ Math.max(1,Math.ceil(data.total/size)) }}</span>
          <button :disabled="busy||page*size>=data.total" @click="move(1)">下一页</button>
        </footer>
      </article>
      <dialog ref="dialog" @close="close" @cancel="busy && $event.preventDefault()">
        <p role="alert" v-if="message">{{message}}</p>
@@write@@
        <CreateForm v-if="creating" :busy="busy" @save="save" @cancel="dialog?.close()" />
@@end@@
        <section v-if="selected">
          <h2>记录详情</h2>
          <dl><div v-for="f in fields" :key="f.key"><dt>{{f.label}}</dt><dd><MetricValue v-if="Object.hasOwn(metricUnits, f.key)" v-bind="metricData(selected)" :value="selected[f.key] as number | null" :unit="metricUnits[f.key]" /><template v-else>{{selected[f.key]}}</template></dd></div></dl>
          <button @click="dialog?.close()">关闭</button>
        </section>
      </dialog>
    </template>
    <p role="status" v-if="busy">加载中…</p>
  </main>
</template>
