<script setup lang="ts">
import { ref } from 'vue'
import { fields, type Draft } from '../types/@@module@@'
const draft = ref<Draft>({})
defineProps<{busy:boolean}>()
defineEmits<{save:[data:Draft];cancel:[]}>()
</script>
<template>
  <form @submit.prevent="$emit('save',draft)">
    <h2>新增记录</h2>
    <label v-for="f in fields" :key="f.key">{{ f.label }}
      <input required v-model="draft[f.key]" :type="f.type==='int'?'number':'text'"
        maxlength="200" :min="f.bounds?.[0]" :max="f.bounds?.[1]">
    </label>
    <footer>
      <button type="button" :disabled="busy" @click="$emit('cancel')">取消</button>
      <button class="primary" :disabled="busy">保存</button>
    </footer>
  </form>
</template>
