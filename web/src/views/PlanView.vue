<script setup>
import { computed, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import BacklogInputs from '../components/BacklogInputs.vue';
import BacklogGenerations from '../components/BacklogGenerations.vue';
import { S, refresh, currentUnit, unitKind, currentAgent, toast } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { md2html } from '../md.js';
import { latest, findVer, drafts, staleList, kindCls, kindText, PLAN_ARTS, ART, nextCommitNo, nextTag } from '../derive.js';

const versions = computed(() => (S.state && S.state.versions) || {});
const commits = computed(() => (S.state && S.state.commits) || []);
const gates = computed(() => (S.state && S.state.gates) || { all: [] });
const unit = computed(() => currentUnit() || {});
const kind = computed(() => unitKind());
const agent = computed(() => currentAgent());
const hasBacklogInputs = computed(() => kind.value === 'pbc' && !!unit.value.id && unit.value.proj === S.projId);
// Backlog 面板的可见性合并两侧意图：读口只要求 view，面板按「有这个视角的动作」放行——
// BA（backlog / 答复 / 跑批）、PA（锁定输入 / 生成草稿 / 答复 / 跑批）、DA（build / 跑批）。
// 这样既保留 #158 让 PA 看得到面板的修复，也保留「已确认 Backlog 跑通」给 DA 的入口。
const canReadBacklog = computed(() => [
  'backlog', 'lockBacklogInputs', 'generateBacklog', 'answerBacklogConflict', 'runBacklog', 'build',
].some((act) => S.acts.includes(act)));
const showBacklogInputs = computed(() => hasBacklogInputs.value && canReadBacklog.value && S.planTab === 'backlog-inputs');
const editing = computed(() => S.planTab !== 'history' && !showBacklogInputs.value);
const ws = computed(() => drafts(versions.value));
const stale = computed(() => staleList(versions.value));
const head = computed(() => commits.value[0] || null);

const selCommit = computed(() => commits.value.find((c) => c.no === S.selCommit) || head.value);
const commitGates = computed(() => {
  const structure = S.state?.structureGates?.[selCommit.value?.no];
  return gates.value.all.map((gate) => gate.key === 'structure' && structure ? structure : gate);
});

// 编辑器状态：只存「未保存的文本」，保存后立刻回到投影。
const text = ref('');
const note = ref('');
const dirty = ref(false);

// 版本线里点开的旧版本：非空时编辑器切到「阅读」状态（只读），
// 正文单独按版本取——版本列表不该为了看一版把整条版本线的正文都搬过来。
const reading = ref('');
const readText = ref('');
const readMeta = ref(null);
const uploadInput = ref(null);

// 切换制品 / 换单元时才强制回到「编辑最新版」。
watch(
  () => [S.editArt, S.pbcId],
  () => {
    const l = latest(versions.value, S.editArt);
    text.value = (l && l.md) || '';
    note.value = '';
    dirty.value = false;
    backToLatest();
  },
  { immediate: true },
);

// 最新版推进（保存草稿、上传、他人写入都走 refresh）时只更新编辑器缓冲，
// 不动阅读态：正在读某一旧版时，后台刷新不该把人从旧版正文里拽出来
// （#143 上传用例在保存后偶发丢按钮就是这个）。仍在编辑最新版的人才跟着走。
watch(
  () => latest(versions.value, S.editArt) && latest(versions.value, S.editArt).v,
  () => {
    if (reading.value) return;
    const l = latest(versions.value, S.editArt);
    text.value = (l && l.md) || '';
    note.value = '';
    dirty.value = false;
  },
);

function onInput(e) {
  text.value = e.target.value;
  dirty.value = true;
}

async function saveDraft() {
  if (!text.value.trim()) {
    toast('内容为空，不能保存', 'err');
    return;
  }
  try {
    const j = await api.saveDraft(S.pbcId, { artifact: S.editArt, text: text.value, note: note.value });
    toast('已保存为草稿 ' + j.version + '（进工作区）', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}

// 上传 .md 原件：落成一条新的草稿版本，来源记「手动上传」。
// 成功后统一走 refresh，界面看到的版本线就是账本，不在本地拼一版。
function pickUpload() {
  if (canUploadMarkdown.value) uploadInput.value?.click();
}

async function onUpload(e) {
  const file = e.target.files && e.target.files[0];
  e.target.value = ''; // 选同一个文件两次也要能触发 change
  if (!file || !canUploadMarkdown.value) return;
  try {
    const j = await api.uploadArtifact(S.pbcId, S.editArt, file, S.projId);
    toast('已上传 ' + j.file + '，生成草稿 ' + j.version, 'ok');
  } catch (err) {
    toast(err.message, 'err');
  }
  await refresh();
}

async function openVersion(v) {
  if (!v || v === latestArt.value.v) {
    backToLatest();
    return;
  }
  try {
    const j = await api.artifactVersions(S.pbcId, S.editArt, v);
    const row = (j.versions || [])[0];
    if (!row) throw new Error('账本里读不到 ' + v);
    reading.value = v;
    readText.value = row.md || '';
    readMeta.value = row;
  } catch (err) {
    toast(err.message, 'err');
  }
}

function backToLatest() {
  reading.value = '';
  readText.value = '';
  readMeta.value = null;
}

function openArt(t) {
  S.editArt = t;
  S.planTab = 'edit';
}
function selC(no) {
  S.selCommit = no;
}
function typeMeta(t) {
  return {
    new: { n: '需求新增', cls: 't-info' },
    feature: { n: '需求变更', cls: 't-accent' },
    defect: { n: '缺陷修复', cls: 't-err' },
    backlog: { n: 'backlog 录入', cls: 't-gray' },
    doc: { n: '纯文档', cls: 't-gray' },
  }[t] || { n: t || '—', cls: 't-gray' };
}
function isHead(c) {
  return head.value && c.no === head.value.no;
}
function changesOf(c) {
  const i = commits.value.findIndex((x) => x.no === c.no);
  const older = commits.value[i + 1];
  return ['prd', 'proto', 'ad', 'at', 'backlog', 'code']
    .filter((t) => (c.tree && c.tree[t]) !== ((older && older.tree && older.tree[t]) || ''))
    .map((t) => ({ t, from: (older && older.tree && older.tree[t]) || '—', to: (c.tree && c.tree[t]) || '—' }));
}
const latestArt = computed(() => latest(versions.value, S.editArt) || {});
// 文档由谁写：与服务端的 actFor 保持一致（PRD→PA、AD→PA、AT/Backlog→BA）。
const DOC_OWNER = { prd: 'PA', ad: 'PA', at: 'BA', backlog: 'BA' };
const canWriteDoc = computed(() => !DOC_OWNER[S.editArt] || DOC_OWNER[S.editArt] === S.role);
const MARKDOWN_UPLOAD_ACT = { prd: 'prd', ad: 'acceptProto', at: 'acceptAT' };
const hasUploadAct = computed(() => S.acts.includes(MARKDOWN_UPLOAD_ACT[S.editArt]));
const canUploadMarkdown = computed(() => S.roleSigned && hasUploadAct.value);

async function addAnnotationRound() {
  try {
    await api.addAnnotation({ x: 0.06, y: 0.18, w: 0.22, h: 0.16, text: '缴费单列表要支持按账期筛选', round: '待提交' });
    toast('批注已记录', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}
</script>

<template>
  <PageHeader
    :title="unit.name + ' <span class=&quot;tag ' + kindCls(kind) + '&quot; style=&quot;vertical-align:3px&quot;>' + kindText(kind) + '</span>'"
    :sub="'HEAD <code style=&quot;color:var(--accent-tx2)&quot;>' + ((head && head.no) || '—') + '</code> · 已交付 ' + ((unit.tags || []).join(' / ') || '—') + ' · ' + (kind === 'agent' ? '交付物是 Agent 定义 + 评测集' : kind === 'hybrid' ? '交付物是服务代码 + Agent 定义' : '交付物是编辑好的 md')"
  >
    <button class="btn primary small" @click="S.view = 'projects'"><span v-html="icon('plus', 12)" /> 发起变更</button>
  </PageHeader>

  <div class="unitbar">
    <span class="tag" :class="kindCls(kind)" style="font-size: 9px">{{ kindText(kind) }}</span>
    <template v-if="kind === 'pbc'">
      <b>微服务 ×1</b><span class="muted">验证看还原对比 + 测试验收</span>
    </template>
    <template v-else-if="kind === 'agent'">
      <b>Agent ×1</b>
      <span class="mono">{{ (agent && agent.n) || unit.name }} v{{ (agent && agent.ver) || '—' }}</span>
      <span class="muted">模型 {{ (agent && agent.model) || '—' }} · 工具 {{ ((agent && agent.tools) || []).length }} 个</span>
      <span class="spacer" style="flex: 1" />
      <span class="muted">没有微服务，验证看评测集 {{ (agent && agent.eval && agent.eval[0]) || 0 }}/{{ (agent && agent.eval && agent.eval[1]) || 0 }}</span>
    </template>
    <template v-else>
      <b>微服务 ×1 + Agent ×1</b>
      <span class="mono">{{ (agent && agent.n) || unit.name }} v{{ (agent && agent.ver) || '—' }}</span>
      <span class="muted">服务管「什么时候催」，Agent 管「怎么说」</span>
      <span class="spacer" style="flex: 1" />
      <span class="muted">两条判据都要过</span>
    </template>
  </div>

  <div v-if="kind !== 'pbc' && agent" class="card">
    <div class="ch">
      <span v-html="icon('robot')" /><h3>方案 · Agent 定义（交付物本身，不是平台员工）</h3>
      <span class="spacer" />
      <span class="mono small" style="color: var(--info)">{{ agent.n }} v{{ agent.ver }}</span>
      <button class="btn small" style="margin-left: 8px" @click="S.agentId = agent.id; S.view = 'agent'"><span v-html="icon('robot', 11)" /> 打开</button>
    </div>
    <div class="small muted" style="margin-bottom: 5px">系统提示词</div>
    <div class="pv" style="border: 1px solid var(--line-1); border-radius: 8px; padding: 10px 13px; font-size: 11.5px; line-height: 1.8">{{ agent.prompt }}</div>
    <div class="small muted" style="margin: 10px 0 5px">工具白名单</div>
    <div class="row wrap" style="gap: 4px">
      <span v-for="t in agent.tools || []" :key="t" class="achip"><b>{{ t }}</b></span>
    </div>
  </div>

  <div class="ws" :class="{ clean: !ws.length && !stale.length }">
    <template v-if="ws.length || stale.length">
      <div class="ws-h">
        <span v-html="icon('alert')" /> 工作区：{{ ws.length }} 项未提交变更
        <span v-if="stale.length" style="color: var(--err)"> · {{ stale.length }} 个制品过期</span>
      </div>
      <div v-for="x in ws" :key="x.t" class="ws-item">
        <span v-html="icon('chev', 10)" />
        <b style="font-weight: 500">{{ ART[x.t].n }}</b>
        <span class="mono" style="color: var(--info)">{{ x.v.v }}</span>
        <span class="muted">{{ x.v.note || '' }}</span>
        <span class="tag t-purple" style="font-size: 9px">{{ x.v.by || '—' }}</span>
        <span class="muted" style="margin-left: auto">{{ x.v.at }}</span>
      </div>
      <div v-for="s in stale" :key="s.t" class="ws-item" style="color: var(--err)">
        <span v-html="icon('alert', 10)" />
        <b style="font-weight: 500">{{ ART[s.t].n }} {{ s.v.v }}</b>
        仍指向 {{ s.on.map((d) => d.t.toUpperCase() + ' ' + d.v).join('、') }}，与最新不同步
      </div>
      <div class="row" style="margin-top: 9px">
        <!-- 提交只能由 workflow 做，这里不该是可点的按钮。降级成状态文本：
             一个亮着却按了没反应的按钮比一句说明更让人困惑（#24）。 -->
        <span v-if="stale.length" class="small" style="color: var(--warn)">有 {{ stale.length }} 个制品过期，提交已锁定</span>
        <span v-else-if="!ws.length" class="small muted">工作区无变更</span>
        <span v-else class="small" style="color: var(--accent-tx2)">待 workflow 提交为 {{ nextCommitNo(commits) }}</span>
        <span class="small muted">提交由 workflow 完成（DA 发起交付后自动跑）</span>
      </div>
    </template>
    <template v-else>
      <div class="ws-h"><span v-html="icon('check')" /> 工作区干净 · 与 HEAD {{ (head && head.no) || '—' }} 一致</div>
      <div class="small muted">编辑 PRD/AD/AT 后保存为草稿会进工作区；发起变更（需求/缺陷/backlog）由 Agent 落草稿。</div>
    </template>
  </div>

  <div class="ptabs">
    <div
      v-for="t in PLAN_ARTS"
      :key="t"
      class="ptab"
      :class="{ on: editing && S.editArt === t }"
      @click="openArt(t)"
    >
      {{ ART[t].n }}
      <span v-if="ws.some((x) => x.t === t)" class="dot" />
    </div>
    <button v-if="hasBacklogInputs && canReadBacklog" type="button" class="ptab backlog-tab" :class="{ on: showBacklogInputs }"
      :aria-pressed="showBacklogInputs" @click="S.planTab = 'backlog-inputs'">Backlog</button>
    <div class="ptab" :class="{ on: S.planTab === 'history' }" @click="S.planTab = 'history'">
      <span v-html="icon('git', 11)" /> 提交历史
    </div>
    <div class="spacer" />
    <template v-if="editing">
      <span class="small muted" style="margin-right: 8px">
        {{ latestArt.v || '—' }} · {{ latestArt.st === 'draft' ? '草稿' : '已接受' }}
      </span>
    </template>
  </div>

  <template v-if="S.planTab === 'history'">
    <div style="display: grid; grid-template-columns: 286px 1fr; gap: 12px; align-items: start">
      <div class="card" style="margin: 0">
        <div class="ch"><span v-html="icon('git')" /><h3>提交历史</h3><span class="spacer" /><span class="small muted">{{ commits.length }} 次</span></div>
        <div class="clist">
          <div v-if="!commits.length" class="small muted">账本里还没有提交。</div>
          <div v-for="c in commits" :key="c.no" class="citem" :class="{ on: c.no === S.selCommit }" @click="selC(c.no)">
            <div class="top">
              <span class="no">{{ c.no }}</span>
              <span class="tag" :class="typeMeta(c.type).cls">{{ typeMeta(c.type).n }}</span>
              <span v-if="c.tag" class="tagname">{{ c.tag }}</span>
              <span v-if="isHead(c)" class="tag t-gray" style="margin-left: auto">HEAD</span>
            </div>
            <div class="msg">{{ c.msg }}</div>
            <div class="foot">{{ c.by }} · {{ c.at }}</div>
          </div>
        </div>
      </div>
      <div v-if="selCommit">
        <div class="card">
          <div class="ch">
            <span v-html="icon('git')" /><h3>提交 {{ selCommit.no }}</h3>
            <span class="tag" :class="typeMeta(selCommit.type).cls">{{ typeMeta(selCommit.type).n }}</span>
            <span v-if="selCommit.tag" class="tagname">{{ selCommit.tag }}</span>
            <span class="spacer" />
            <span class="tag" :class="isHead(selCommit) ? 't-info' : 't-gray'">{{ isHead(selCommit) ? 'HEAD' : '历史' }}</span>
          </div>
          <div class="small" style="color: var(--tx-4); margin-bottom: 8px">{{ selCommit.msg }}</div>
          <div class="small muted" style="margin-bottom: 9px">{{ selCommit.by }} · {{ selCommit.at }} · tree {{ selCommit.treeSha }}</div>
          <div class="small" style="color: var(--tx-7); margin-bottom: 5px">变更集</div>
          <div class="tree-box" style="margin-bottom: 10px">
            <div v-for="x in changesOf(selCommit)" :key="x.t" class="tree-line">
              <span class="k">{{ ART[x.t].n }}</span><span class="v">{{ x.from }} → {{ x.to }}</span>
            </div>
            <div v-if="!changesOf(selCommit).length" class="tree-line"><span class="df">（无变更，继承上一棵树）</span></div>
          </div>
          <div class="small" style="color: var(--tx-7); margin-bottom: 5px">完整树（该提交下所有制品）</div>
          <div class="tree-box" style="margin-bottom: 10px">
            <div v-for="t in ['prd', 'proto', 'ad', 'at', 'backlog', 'code']" :key="t" class="tree-line">
              <span class="k">{{ ART[t].n }}</span><span class="v">{{ (selCommit.tree && selCommit.tree[t]) || '—' }}</span>
              <span v-if="changesOf(selCommit).some((x) => x.t === t)" class="tag t-accent" style="font-size: 9px; padding: 0 4px">本次</span>
              <span class="df">衍生自 {{ (findVer(versions, t, selCommit.tree[t]) && findVer(versions, t, selCommit.tree[t]).df || []).map((d) => d.t.toUpperCase() + ' ' + d.v).join(' · ') || '—' }}</span>
            </div>
          </div>
          <div class="small" style="color: var(--tx-7); margin-bottom: 4px">交付闸</div>
          <!-- 判不了的闸（unknown）用灰色问号，不能画成绿勾：
               绿勾说的是「查过了、没问题」，这里根本没查。 -->
          <div v-for="g in commitGates" :key="g.key" class="ck">
            <span class="dot" :style="'background:' + (g.unknown ? 'var(--bg-gray)' : (g.ok ? 'var(--bg-ok-soft4)' : 'var(--bg-err-soft3)') ) + ';color:' + (g.unknown ? 'var(--tx-7)' : (g.ok ? 'var(--ok)' : 'var(--err)'))">
              <span v-html="icon(g.unknown ? 'alert' : (g.ok ? 'check' : 'alert'), 10)" />
            </span>
            <span :style="{ color: g.unknown ? 'var(--tx-7)' : (g.ok ? 'var(--tx-4)' : 'var(--err)') }">{{ g.label }}</span>
            <span class="small muted" style="margin-left: auto">{{ g.detail }}</span>
          </div>
          <hr class="sep" />
          <div class="row">
            <span v-if="selCommit.tag" class="tag t-ok"><span v-html="icon('tag', 11)" /> {{ selCommit.tag }} 已交付</span>
            <button v-if="selCommit.tag" class="btn small" style="margin-left: auto" @click="S.view = 'orch'">去发布编排</button>
            <template v-else>
              <!-- 判不了的闸不算「通过」，单独说清楚是哪几条。 -->
              <span class="tag" :class="commitGates.length && commitGates.every((g) => g.ok) ? 't-ok' : 't-warn'">
                {{ commitGates.filter((g) => g.ok && !g.unknown).length }}/{{ commitGates.length }} 闸通过<template v-if="commitGates.some((g) => g.unknown)"> · {{ commitGates.filter((g) => g.unknown).length }} 判不了</template>
              </span>
              <span v-if="isHead(selCommit)" class="small muted">验收通过后，SA 在验证页打 tag。</span>
            </template>
          </div>
        </div>
        <div class="card">
          <div class="ch"><span v-html="icon('layers')" /><h3>制品版本（各自独立，不排队）</h3><span class="spacer" /><span class="small muted">方案 3 条 + 原型 + Backlog + 代码</span></div>
          <table class="tb">
            <thead><tr><th style="width: 76px">制品</th><th style="width: 74px">最新</th><th style="width: 62px">来源</th><th>衍生自</th><th style="width: 96px">状态</th></tr></thead>
            <tbody>
              <tr v-for="t in ['prd', 'proto', 'ad', 'at', 'backlog', 'code']" :key="t">
                <template v-if="latest(versions, t)">
                  <td><b style="font-weight: 550">{{ ART[t].n }}</b><div class="small muted">{{ (versions[t] || []).length }} 版</div></td>
                  <td class="mono" style="color: var(--info)">{{ latest(versions, t).v }}</td>
                  <td class="small muted">{{ latest(versions, t).source }}</td>
                  <td class="small muted">{{ (latest(versions, t).df || []).map((d) => d.t.toUpperCase() + ' ' + d.v).join(' · ') || '—' }}</td>
                  <td>
                    <span v-if="latest(versions, t).st === 'draft'" class="tag t-warn">草稿</span>
                    <span v-else-if="stale.some((x) => x.t === t)" class="tag t-err">过期</span>
                    <span v-else class="tag t-ok">已接受</span>
                    <div class="small muted" style="margin-top: 2px; font-size: 10px">{{ latest(versions, t).by || '—' }} · {{ latest(versions, t).at }}</div>
                  </td>
                </template>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  </template>

  <BacklogInputs v-else-if="showBacklogInputs" :key="unit.id + '/' + unit.registrySeq" :project-id="unit.proj" :unit-id="unit.id">
    <template #default="{ snapshot, snapshots }">
      <BacklogGenerations :project-id="unit.proj" :unit-id="unit.id" :snapshot="snapshot" :snapshots="snapshots" />
    </template>
  </BacklogInputs>

  <template v-else>
    <div class="card">
      <div class="ch">
        <span v-html="icon('doc')" /><h3>{{ ART[S.editArt].n }} · 文档</h3><span class="spacer" />
        <span class="tag" :class="dirty ? 't-warn' : latestArt.st === 'draft' ? 't-warn' : 't-ok'">
          {{ latestArt.v || '—' }} {{ latestArt.st === 'draft' ? '草稿' : '已接受' }}
        </span>
        <!-- 上传只对 PRD / AD / AT 开放：原型走导入，Backlog 由 AT 生成。 -->
        <template v-if="canUploadMarkdown">
          <input ref="uploadInput" type="file" accept=".md,.markdown,text/markdown" hidden @change="onUpload" />
          <button class="btn small" style="margin-left: 8px" @click="pickUpload"><span v-html="icon('plus', 11)" /> 上传 .md</button>
        </template>
        <button class="btn small primary" style="margin-left: 8px" :disabled="!!reading || !canWriteDoc" @click="saveDraft">保存草稿</button>
      </div>
      <div v-if="!canWriteDoc" class="small muted" style="margin-top: 7px">
        {{ ART[S.editArt].n }} 由 {{ DOC_OWNER[S.editArt] }} 上传和保存，当前是 {{ S.role }}：这里只能阅读。
      </div>
      <p v-else-if="hasUploadAct && !S.roleSigned" class="small muted" data-testid="markdown-upload-session-hint">
        请点击顶部的 {{ S.role }} 角色按钮确认会话后上传。
      </p>
      <div class="dc">
        <div class="dc-main">
          <div class="dc-top">
            <div class="dc-crumb"><span v-html="icon('box', 11)" /> <b>{{ unit.name }}</b> <span style="color: var(--tx-13)">/</span> <b>{{ ART[S.editArt].n }}</b></div>
            <span v-if="reading" class="tag t-gray" style="margin-left: 8px">阅读 {{ reading }}</span>
            <span class="spacer" style="flex: 1" />
            <span class="small muted">{{ (reading ? readText : text).length }} 字</span>
            <span v-if="dirty && !reading" class="tag t-warn" style="margin-left: 8px">未保存</span>
          </div>
          <div class="dc-scroll" style="cursor: auto">
            <div class="dc-paper">
              <div class="dc-meta">
                <template v-if="reading && readMeta">
                  <span>{{ readMeta.v }}</span><span style="color: var(--tx-13)">·</span>
                  <span :title="'按角色记录，没有账号级身份'">{{ readMeta.by || '—' }}</span><span style="color: var(--tx-13)">·</span>
                  <span>{{ readMeta.at || '—' }}</span><span style="color: var(--tx-13)">·</span>
                  <span>{{ readMeta.source || '—' }}</span>
                  <template v-if="readMeta.file"><span style="color: var(--tx-13)">·</span><span>{{ readMeta.file }}</span></template>
                </template>
                <template v-else>
                  <span>{{ latestArt.v }}</span><span style="color: var(--tx-13)">·</span>
                  <span :title="'按角色记录，没有账号级身份'">{{ latestArt.by || '—' }}</span><span style="color: var(--tx-13)">·</span>
                  <span>{{ latestArt.at || '—' }}</span>
                </template>
              </div>
              <div class="dc-body" v-html="md2html(reading ? readText : text)" />
            </div>
          </div>
          <!-- 旧版本只读：要接着改，回到最新版再编辑，而不是在一个历史版本上漂移。 -->
          <div v-if="reading" class="ed-bar">
            <span class="mono small" style="color: var(--info)">{{ S.editArt }}.md · {{ reading }}</span>
            <span class="spacer" style="flex: 1" />
            <button class="btn small" @click="backToLatest">回到最新{{ latestArt.v || '' }}</button>
          </div>
          <!-- 不是这份文档的写方：只给阅读。按钮藏起来只是提示，服务端照样会拒（403 不落事实）。 -->
          <div v-else-if="!canWriteDoc" class="ed-bar">
            <span class="mono small" style="color: var(--info)">{{ S.editArt }}.md</span>
            <span class="spacer" style="flex: 1" />
            <span class="small muted">当前角色只能阅读</span>
          </div>
          <template v-else>
            <div class="ed-bar">
              <span class="mono small" style="color: var(--info)">{{ S.editArt }}.md</span>
              <span class="spacer" style="flex: 1" />
              <input v-model="note" placeholder="保存说明（可选）" style="width: 200px; padding: 4px 8px; font-size: 11px" />
            </div>
            <textarea class="md-edit" spellcheck="false" :value="text" @input="onInput" />
            <div v-if="S.editArt === 'at'" class="small muted" style="padding: 7px 8px">
              每条验收用 AT-01 或 AC-01 编号，并写清 Given（前提）、When（操作）、Then（预期）。提交后由 BA 在验证页判定。
            </div>
          </template>
        </div>
      </div>
      <div class="small muted" style="margin-top: 7px">
        保存会生成新的草稿版本（进工作区），提交由 workflow 完成——「保存」不等于「接受」，这是两条不同的账本事实。
        <button class="btn small" style="margin-left: 8px" @click="addAnnotationRound">加一条原型批注</button>
      </div>
    </div>
    <div class="card">
      <div class="ch"><span v-html="icon('git')" /><h3>{{ ART[S.editArt].n }} 版本线</h3><span class="spacer" /><span class="small muted">{{ (versions[S.editArt] || []).length }} 版 · 点任意版本查看</span></div>
      <div
        v-for="x in (versions[S.editArt] || []).slice().reverse()"
        :key="x.v"
        class="row vline"
        :class="{ on: reading === x.v }"
        style="padding: 5px 0; border-bottom: 1px solid var(--line-e); font-size: 11.5px; cursor: pointer"
        @click="openVersion(x.v)"
      >
        <span class="mono" style="color: var(--warn); width: 50px">{{ x.v }}</span>
        <span class="tag" :class="x.st === 'draft' ? 't-warn' : x.st === 'superseded' ? 't-gray' : 't-ok'" style="font-size: 9px">
          {{ x.st === 'draft' ? '草稿' : x.st === 'superseded' ? '已被覆盖' : '已接受' }}
        </span>
        <span class="muted" style="flex: 1">{{ x.note || '' }}</span>
        <span v-if="x.file" class="small muted" style="margin-right: 8px">{{ x.file }}</span>
        <span class="small muted">{{ x.by }} · {{ x.at }}</span>
      </div>
    </div>
  </template>
</template>

<style scoped>
.backlog-tab { background: transparent; border-inline: 0; border-top: 0; }
</style>
