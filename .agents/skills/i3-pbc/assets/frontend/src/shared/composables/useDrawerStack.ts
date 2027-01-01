import { ref, onMounted, onUnmounted } from 'vue'

export function useDrawerStack(canClose = () => true) {
  const read = () => new URL(location.href).searchParams.getAll('drawer')
  const stack = ref(read())
  function write(next: string[]) {
    stack.value = next
    const url = new URL(location.href)
    url.searchParams.delete('drawer')
    next.forEach(id => url.searchParams.append('drawer', id))
    history.replaceState(history.state, '', url)
  }
  function pop() {
    if (stack.value.length && canClose()) write(stack.value.slice(0, -1))
  }
  function key(event: KeyboardEvent) {
    if (event.key === 'Escape' && stack.value.length) {
      event.preventDefault()
      pop()
    }
  }
  function restore() { stack.value = read() }
  onMounted(() => {
    window.addEventListener('keydown', key)
    window.addEventListener('popstate', restore)
  })
  onUnmounted(() => {
    window.removeEventListener('keydown', key)
    window.removeEventListener('popstate', restore)
  })
  return { stack, push: (id: string) => write([...stack.value, id]), pop, clear: () => write([]) }
}
