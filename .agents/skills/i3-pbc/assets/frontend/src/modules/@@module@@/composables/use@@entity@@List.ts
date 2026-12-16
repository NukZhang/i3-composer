import { ref, onMounted } from 'vue'
import * as api from '../api/@@module@@Api'
import type { Page, @@entity@@ } from '../types/@@module@@'
import { HttpError } from '../../../infrastructure/http/request'

export function use@@entity@@List() {
  const page = ref(1), size = ref(6), keyword = ref(''), sort = ref('id'), desc = ref(false)
  const loggedIn = ref(false), writable = ref(false), busy = ref(false)
  const message = ref(''), data = ref<Page>(), selected = ref<@@entity@@>()
  let filter = ''

  async function run(action: () => Promise<void>) {
    if (busy.value) return
    busy.value = true
    message.value = ''
    try { await action() }
    catch (e) {
      if (e instanceof HttpError && e.status === 403) {
        clear()
        if (!initial) message.value = e.message
      } else message.value = e instanceof Error ? e.message : '请求失败'
    } finally { busy.value = false; initial = false }
  }
  function clear() {
    loggedIn.value = writable.value = false
    data.value = selected.value = undefined
    filter = keyword.value = ''
    page.value = 1
    sort.value = 'id'
    desc.value = false
  }
  async function load() {
    data.value = undefined
    const result = await api.search({q:filter,sort:sort.value,desc:String(desc.value),
                                     page:String(page.value),size:String(size.value)})
    loggedIn.value = true
    writable.value = result.writable
    data.value = result.data
  }
  function search() { filter = keyword.value.trim(); page.value = 1; return run(load) }
  function order(key:string) {
    desc.value = sort.value === key && !desc.value
    sort.value = key
    page.value = 1
    return run(load)
  }
  function move(change:number) { page.value += change; return run(load) }
  let initial = true
  onMounted(() => run(load))
  return { data, keyword, page, size, sort, desc, selected, loggedIn, writable, busy, message,
           search, order, move, run, load, clear }
}
