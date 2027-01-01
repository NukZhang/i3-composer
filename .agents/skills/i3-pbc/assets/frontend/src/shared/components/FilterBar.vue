<script setup lang="ts">
import { ref } from 'vue'
defineProps<{ busy?: boolean }>()
defineEmits(['search', 'reset'])
const collapsed = ref(false)
</script>
<template>
  <form @submit.prevent="$emit('search')" @reset.prevent="$emit('reset')">
    <div v-show="!collapsed"><slot /></div>
    <button :disabled="busy">查询</button>
    <button type="reset" :disabled="busy">重置</button>
    <button type="button" :aria-expanded="!collapsed" @click="collapsed = !collapsed">{{ collapsed ? '展开' : '收起' }}</button>
  </form>
</template>
