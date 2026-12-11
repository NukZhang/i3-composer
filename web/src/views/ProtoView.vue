<script setup>
import { computed } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import ProtoAgentReview from '../components/ProtoAgentReview.vue';
import ProtoDunConsole from '../components/ProtoDunConsole.vue';
import MaterialRuntime from '../components/MaterialRuntime.vue';
import ImportedPrototype from '../components/ImportedPrototype.vue';
import { S, unitKind, currentAgent, currentUnit } from '../store.js';
import { icon } from '../icons.js';
import { latest, staleList, kindCls, kindText } from '../derive.js';

const state = computed(() => S.state?.pbc === S.pbcId ? S.state : null);
const versions = computed(() => state.value?.versions || {});
const kind = computed(() => unitKind());
const material = computed(() => currentUnit()?.profile === 'material-inbound');
const proto = computed(() => latest(versions.value, 'proto') || {});
const agent = computed(() => currentAgent());
const stale = computed(() => staleList(versions.value).find((x) => x.t === 'proto'));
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
  >
    <template #header="{ showDraw, canDraw, drawing, toggleDrawing }">
      <PageHeader
        :title="'原型 <span class=&quot;mono&quot; style=&quot;color:var(--purple);font-size:13px&quot;>' + (proto.v || '—') + '</span>'"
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
        <span class="muted">制品原型 {{ proto.v || '—' }} · 衍生自 {{ (proto.df || []).map((d) => d.t.toUpperCase() + ' ' + d.v).join(' · ') || '—' }}</span>
        <span class="spacer" style="flex: 1" />
        <span v-if="stale" class="muted" style="color:var(--err-2)">上游已变，待重算</span>
      </div>
    </template>
  </ImportedPrototype>

  <MaterialRuntime v-if="material" />
  <template v-else>
    <ProtoAgentReview v-if="kind === 'agent'" :agent="agent" />
    <ProtoDunConsole v-else-if="kind === 'hybrid'" :agent="agent" />
    <div class="card">
      <div class="ch"><span v-html="icon('git')" /><h3>原型版本线</h3></div>
      <div v-for="x in (versions.proto || []).slice().reverse()" :key="x.v" class="row" style="padding: 4px 0; border-bottom: 1px solid var(--line-e); font-size: 11.5px">
        <span class="mono" style="color: var(--purple); width: 52px">{{ x.v }}</span>
        <span class="tag" :class="{ 't-warn': x.st === 'draft', 't-ok': x.st === 'accepted' }" style="font-size: 9px">{{ { draft: '草稿', accepted: '已接受', superseded: '已替代' }[x.st] || x.st }}</span>
        <span class="muted" style="flex: 1">{{ x.note || '' }}</span>
        <span class="small muted">{{ x.by }} · {{ x.at }}</span>
      </div>
    </div>
  </template>
</template>
