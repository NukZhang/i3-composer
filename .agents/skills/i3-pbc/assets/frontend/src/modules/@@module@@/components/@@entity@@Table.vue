<script setup lang="ts">
import MetricValue from '../../../shared/components/MetricValue.vue'
import { metricUnits } from '../../../shared/metrics'
import { metricData } from '../../../infrastructure/http/request'
import { fields, type Page } from '../types/@@module@@'
defineProps<{data:Page;sort:string;desc:boolean;busy:boolean}>()
defineEmits<{order:[key:string];open:[id:string]}>()
</script>
<template>
  <div class="scroll">
    <table>
      <thead><tr>
        <th v-for="f in fields" :key="f.key" :class="{numeric:f.type==='int'}"
            :aria-sort="sort===f.key ? (desc?'descending':'ascending') : 'none'">
          <button :disabled="busy" @click="$emit('order',f.key)">{{ f.label }} <span aria-hidden="true">{{ sort===f.key ? (desc?'↓':'↑') : '↕' }}</span></button>
        </th>
        <th>所属范围</th><th>操作</th>
      </tr></thead>
      <tbody>
        <tr v-for="{item,scopeName} in data.rows" :key="item.id">
          <td v-for="f in fields" :key="f.key" :class="{numeric:f.type==='int'}">
            <MetricValue v-if="Object.hasOwn(metricUnits, f.key)" v-bind="metricData(item)" :value="item[f.key] as number | null" :unit="metricUnits[f.key]" />
            <span v-else-if="f.bounds?.[0]===0 && f.bounds[1]===100" class="meter">
              <progress max="100" :value="Number(item[f.key])"></progress>{{ item[f.key] }}%
            </span>
            <template v-else>{{ item[f.key] }}</template>
          </td>
          <td>{{ scopeName }}</td>
          <td><button class="link" :disabled="busy" @click="$emit('open',item.id)">详情</button></td>
        </tr>
      </tbody>
    </table>
    <p v-if="data.total===0" class="empty">没有匹配的记录</p>
  </div>
</template>
