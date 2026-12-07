<script setup>
import { computed } from 'vue';
import { icon } from '../icons.js';

const props = defineProps({
  repo: { type: Object, default: null },
  baseline: { type: Object, default: null },
  behind: { type: Boolean, default: null },
  checkedError: { type: String, default: '' },
  loading: Boolean,
  refreshing: Boolean,
  error: { type: String, default: '' },
});
const emit = defineEmits(['refresh']);

const currentBaseline = computed(() => {
  const { repo, baseline } = props;
  if (!repo || !baseline) return null;
  // 重绑已落账而新仓库读失败时，投影可能仍带着上一个绑定的结论。
  if ((baseline.provider && baseline.provider !== repo.provider) ||
      (baseline.repo && baseline.repo !== repo.repo) ||
      (repo.branch && baseline.branch && baseline.branch !== repo.branch)) return null;
  return baseline;
});
const branch = computed(() => props.repo?.branch || currentBaseline.value?.branch || '默认分支');
const stack = computed(() => currentBaseline.value?.stack);
const test = computed(() => currentBaseline.value?.test);
const testRan = computed(() => test.value?.result === 'pass' || test.value?.result === 'fail');
</script>

<template>
  <section v-if="repo" class="card repo-flow" aria-label="仓库与需求来源" data-testid="repo-flow-panel">
    <div class="ch repo-heading">
      <span aria-hidden="true" v-html="icon('git')" />
      <h3>仓库与需求来源</h3>
      <span class="spacer" />
      <button type="button" class="btn small" :disabled="loading || refreshing" @click="emit('refresh')">
        {{ refreshing ? '重新读取中…' : '重新读取' }}
      </button>
    </div>

    <p class="small muted repo-note">
      {{ repo.provider }} · <span class="mono">{{ repo.repo }}</span> · <span class="mono">{{ branch }}</span>
    </p>

    <div v-if="currentBaseline" class="repo-baseline small" data-testid="repo-baseline">
      <p v-if="currentBaseline.state === 'empty'" class="repo-note">
        空仓库 · {{ currentBaseline.reason || '首次交付时才写入' }}
      </p>
      <dl v-else class="repo-details">
        <dt>依据提交</dt>
        <dd><code>{{ currentBaseline.commit || currentBaseline.head || '—' }}</code></dd>

        <dt>目录</dt>
        <dd v-if="currentBaseline.tree">
          <template v-if="currentBaseline.tree.dirs?.length">
            <code>{{ currentBaseline.tree.dirs.join(' · ') }}</code> ·
          </template>
          {{ currentBaseline.tree.files }} 个文件
          <span v-if="currentBaseline.tree.truncated" class="repo-warn">（只读到上限）</span>
        </dd>
        <dd v-else>判不了</dd>

        <template v-if="currentBaseline.tree?.sample?.length">
          <dt>文件样例</dt>
          <dd><code>{{ currentBaseline.tree.sample.join(' · ') }}</code></dd>
        </template>

        <dt>技术栈</dt>
        <dd>
          {{ stack?.language && stack.language !== 'unknown' ? stack.language : '判不了' }}
          <template v-if="stack?.frameworks?.length"> · {{ stack.frameworks.join(' · ') }}</template>
        </dd>

        <template v-if="stack?.modules?.length">
          <dt>模块</dt>
          <dd><code>{{ stack.modules.join(' · ') }}</code></dd>
        </template>

        <dt>测试</dt>
        <dd data-testid="repo-baseline-test">
          <template v-if="testRan">
            <!-- BFF 的 Go JSON 省略零值，只有实际执行才用零补回计数。 -->
            {{ test.pass ?? 0 }}/{{ test.total ?? 0 }}（{{ test.result === 'pass' ? '通过' : '未通过' }}）
          </template>
          <template v-else>判不了（{{ test?.reason || '本轮没有测试执行结论' }}）</template>
          <template v-if="test?.command"> · <code>{{ test.command }}</code></template>
        </dd>
      </dl>
      <p v-if="behind === true" class="repo-note repo-warn" role="status" data-testid="repo-behind">
        结论已落后，绑定分支有新提交。
      </p>
      <p v-else-if="checkedError" class="repo-note repo-warn" role="status">
        判不了结论是否落后。{{ checkedError }}
      </p>
    </div>
    <p v-else-if="!error" class="small muted repo-note" role="status">
      {{ loading || refreshing ? '正在读取仓库…' : '暂无现状结论。点击「重新读取」获取。' }}
    </p>
    <p v-if="error" class="small repo-note repo-error" role="alert">读取现状失败。{{ error }}</p>
  </section>
</template>

<style scoped>
.repo-flow { overflow-wrap: anywhere; }
.repo-heading { flex-wrap: wrap; }
.repo-heading button { flex: none; }
.repo-note { margin: 0; }
.repo-baseline, .repo-error { margin-top: 8px; }
.repo-baseline > .repo-note:not(:first-child) { margin-top: 6px; }
.repo-details {
  display: grid;
  grid-template-columns: max-content minmax(0, 1fr);
  gap: 4px 12px;
  margin: 0;
  line-height: 1.5;
}
.repo-details dt { color: var(--tx-7); }
.repo-details dd { margin: 0; }
.repo-warn { color: var(--warn); }
.repo-error { color: var(--err); }
</style>
