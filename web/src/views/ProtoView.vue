<script setup>
import { computed, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import ProtoAgentReview from '../components/ProtoAgentReview.vue';
import ProtoDunConsole from '../components/ProtoDunConsole.vue';
import MaterialRuntime from '../components/MaterialRuntime.vue';
import ImportedPrototype from '../components/ImportedPrototype.vue';
import { S, unitKind, currentAgent, currentUnit, refreshUnit } from '../store.js';
import { icon } from '../icons.js';
import { latest, staleList, kindCls, kindText } from '../derive.js';

const state = computed(() => (S.state?.pbc === S.pbcId ? S.state : null));
const stateLoading = computed(() => Boolean(S.pbcId) && (!state.value && S.stateStatus !== 'error'));
const stateError = computed(() => Boolean(S.pbcId) && !state.value && S.stateStatus === 'error');
const versions = computed(() => state.value?.versions || {});
const kind = computed(() => unitKind());
const material = computed(() => currentUnit()?.profile === 'material-inbound');
const proto = computed(() => latest(versions.value, 'proto') || {});
const agent = computed(() => currentAgent());
const stale = computed(() => staleList(versions.value).find((x) => x.t === 'proto'));

// 进入原型页时若当前单元状态尚未就绪且非加载中，最高优先级立即拉取 /api/state?pbc=<unit>。
watch(
  () => [S.pbcId, S.view],
  ([pbc, view]) => {
    if (view === 'proto' && pbc && S.state?.pbc !== pbc && S.stateStatus !== 'loading') {
      void refreshUnit();
    }
  },
  { immediate: true },
);
</script>

<template>
  <ImportedPrototype
    :key="S.pbcId"
    :unit="S.pbcId"
    :imports="state?.protoImports || []"
    :annotations="state?.annos || []"
    :can-write="S.acts.includes('acceptProto')"
    :can-upload-delivery="kind === 'pbc'"
    :preferred-seq="proto.prototypeImportSeq"
    :loading="stateLoading"
    :load-error="stateError"
    @retry="refreshUnit()"
  >
    <template #header="{ showDraw, canDraw, drawing, toggleDrawing }">
      <PageHeader
        :title="stateLoading
          ? '原型 <span class=&quot;muted&quot; style=&quot;font-size:12px;font-weight:400&quot;>加载中…</span>'
          : '原型 <span class=&quot;mono&quot; style=&quot;color:var(--purple);font-size:13px&quot;>' + (proto.v || '—') + '</span>'"
        :sub="material ? '打开当前提交的材料入库业务制品，核对入库单、计划余量和收发存明细。' : kind === 'agent'
          ? '在这里查看、调整和评审 Agent 的判定与草稿。'
          : kind === 'hybrid'
            ? '在这里评审策略、任务和 Agent 生成的话术。'
            : ''"
      >
        <button v-if="showDraw" type="button" class="btn small" :class="{ primary: drawing }"
          :disabled="!canDraw" :aria-pressed="drawing" data-testid="prototype-import-draw" @click="toggleDrawing">
          <span v-html="icon('layout', 12)" /> {{ drawing ? '框选中…（点此退出）' : '框选批注' }}
        </button>
        <button class="btn small" @click="S.view = 'plan'"><span v-html="icon('doc', 12)" /> 回方案页</button>
      </PageHeader>

      <div class="unitbar">
        <span class="tag" :class="kindCls(kind)" style="font-size: 9px">{{ kindText(kind) }}</span>
        <span v-if="stateLoading" class="muted" data-testid="prototype-unitbar-loading">正在加载原型与版本信息…</span>
        <span v-else class="muted">制品原型 {{ proto.v || '—' }} · 衍生自 {{ (proto.df || []).map((d) => d.t.toUpperCase() + ' ' + d.v).join(' · ') || '—' }}</span>
        <span class="spacer" style="flex: 1" />
        <span v-if="stale && !stateLoading" class="muted" style="color:var(--err-2)">上游已变，待重算</span>
      </div>
    </template>
  </ImportedPrototype>

  <MaterialRuntime v-if="material" />
  <template v-else>
    <ProtoAgentReview v-if="kind === 'agent'" :agent="agent" />
    <ProtoDunConsole v-else-if="kind === 'hybrid'" :agent="agent" />
    <div class="card">
      <div class="ch"><span v-html="icon('git')" /><h3>原型版本线</h3></div>
      <div v-if="stateLoading" class="proto-ver-skeleton" data-testid="prototype-versions-skeleton" aria-busy="true">
        <p class="small muted" style="margin: 0 0 8px">正在加载原型版本线…</p>
        <div v-for="n in 3" :key="n" class="proto-skel-row">
          <span class="proto-skel-bar" style="width: 48px" />
          <span class="proto-skel-bar" style="width: 44px" />
          <span class="proto-skel-bar" style="flex: 1; max-width: 280px" />
          <span class="proto-skel-bar" style="width: 96px" />
        </div>
      </div>
      <p v-else-if="!(versions.proto || []).length" class="small muted" style="margin: 4px 0 0" data-testid="prototype-versions-empty">
        暂无交付原型版本记录。
      </p>
      <div v-for="x in (versions.proto || []).slice().reverse()" v-else :key="x.v" class="row" style="padding: 4px 0; border-bottom: 1px solid var(--line-e); font-size: 11.5px">
        <span class="mono" style="color: var(--purple); width: 52px">{{ x.v }}</span>
        <span class="tag" :class="{ 't-warn': x.st === 'draft', 't-ok': x.st === 'accepted' }" style="font-size: 9px">{{ { draft: '草稿', accepted: '已接受', superseded: '已替代' }[x.st] || x.st }}</span>
        <span class="muted" style="flex: 1">{{ x.note || '' }}</span>
        <span class="small muted">{{ x.by }} · {{ x.at }}</span>
      </div>
    </div>
  </template>
</template>

<style scoped>
.proto-ver-skeleton {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 2px 0;
}
.proto-skel-row {
  display: flex;
  align-items: center;
  gap: 10px;
}
.proto-skel-bar {
  display: inline-block;
  height: 12px;
  border-radius: 4px;
  background: linear-gradient(90deg, var(--bg-inset) 25%, var(--bg-el) 50%, var(--bg-inset) 75%);
  background-size: 200% 100%;
  animation: proto-shimmer 1.4s ease-in-out infinite;
}
@keyframes proto-shimmer {
  0% { background-position: 200% 0; }
  100% { background-position: -200% 0; }
}
</style>
