<script setup>
import { computed, ref } from 'vue';

const light = ref(false);
try {
  light.value = localStorage.getItem('i3-theme') === 'light';
} catch {
  /* 隐私模式仍可在当前页切换主题。 */
}
document.body.classList.toggle('light', light.value);

const label = computed(() => light.value ? '切换到深色' : '切换到浅色');

function toggle() {
  light.value = !light.value;
  document.body.classList.toggle('light', light.value);
  try {
    localStorage.setItem('i3-theme', light.value ? 'light' : 'dark');
  } catch {
    /* 主题偏好不影响页面操作。 */
  }
}
</script>

<template>
  <button type="button" class="thbtn" :title="label" :aria-label="label" @click="toggle">
    <svg class="i-sun" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true"><circle cx="12" cy="12" r="4.2" /><path d="M12 2.6v2.2M12 19.2v2.2M2.6 12h2.2M19.2 12h2.2M5.4 5.4l1.6 1.6M17 17l1.6 1.6M18.6 5.4L17 7M7 17l-1.6 1.6" /></svg>
    <svg class="i-moon" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true"><path d="M20.5 14.4A8.6 8.6 0 1 1 9.6 3.5a6.9 6.9 0 0 0 10.9 10.9z" /></svg>
  </button>
</template>
