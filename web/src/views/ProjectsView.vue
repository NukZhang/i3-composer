<script setup>
import { computed, nextTick, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import { S, refresh, toast, currentProject, currentWorkspace, unitsOfProject, ISSUE_SOURCE_FILTERS, sourceFilterMatches, openResourceDeleteModal } from '../store.js';
import { createUnitDraft, canSubmitUnitDraft, buildUnitCreatePayload, isActiveUnitDraft } from '../unitDraft.js';
import { shouldShowFallbackEmptyBRDCard } from '../projectViewState.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { kindCls, kindText, WORKER_NAME } from '../derive.js';
import ProjectOverview from '../components/ProjectOverview.vue';
import RepoFlowPanel from '../components/RepoFlowPanel.vue';
import ItemIssueSource from '../components/ItemIssueSource.vue';

// 项目页：一个项目一份 BRD、多个交付单元。空项目就该看起来是空的——
// 不塞假数据，否则评审时会把「模板」当成「已经做出来的东西」。
const proj = computed(() => currentProject());
const ws = computed(() => currentWorkspace());
const units = computed(() => unitsOfProject(S.projId));
const brd = computed(() => S.brd || null);
const hasBRD = computed(() => !!(proj.value && proj.value.brd));

// 需求池只列本项目单元的工作项。
const unitIDs = computed(() => new Set(units.value.map((u) => u.id)));
// 来源筛选（Gitee #IL2RJ4）：来源与同步状态分开筛，和行上「来源」列说的是同一件事。
const sourceFilter = ref('all');
const rows = computed(() =>
  S.inbox
    .filter((x) => unitIDs.value.has(x.pbc))
    .filter((x) => sourceFilterMatches(x.source, sourceFilter.value))
    .slice()
    .sort((a, b) => String(a.pbc).localeCompare(String(b.pbc)) || String(a.id).localeCompare(String(b.id))),
);
const canBacklog = computed(() => (S.acts || []).includes('backlog'));
const canPbc = computed(() => (S.acts || []).includes('pbc'));
const canBrd = computed(() => (S.acts || []).includes('brd'));
const overviewMode = ref('loading');
const showFallbackEmptyBRD = computed(() =>
  shouldShowFallbackEmptyBRDCard({ hasBRD: hasBRD.value, overviewMode: overviewMode.value }),
);

const unitDraft = ref(null);
const nf = computed(() => unitDraft.value?.fields);
// 项目页会复用组件。同步清除可覆盖同一轮 A → B → A，刷新同一项目的投影则保留输入。
watch(() => S.projId, () => { unitDraft.value = null; }, { flush: 'sync' });

// 彻底删除交付单元：打开统一结构化确认弹窗（展示托管仓库、蓝图依赖与运行态预览，替代原生 window.prompt，#IL7NK9）。
function openDeleteUnit(u) {
  openResourceDeleteModal({
    targetType: 'unit',
    targetId: u.id,
    targetName: u.name || u.id,
    createdSeq: u.registrySeq || 0,
    projId: S.projId,
  });
}

function openDeleteProject() {
  if (!proj.value || proj.value.shared) return;
  openResourceDeleteModal({
    targetType: 'project',
    targetId: proj.value.id,
    targetName: proj.value.name || proj.value.id,
    projId: proj.value.id,
  });
}

// 执行状态（#161）：阶段、负责方、最近更新时间一律读服务端判好的结论，
// 页面不再自己按 run/st 各拼一套——需求池与详情要靠同一份判据才不会打架。
function phaseOf(x) {
  return x.status || { phase: 'todo', phaseText: '判不了', node: '判不了', responsible: '—', updatedAt: '判不了', readOnly: false, backlog: {}, reason: '', actions: [] };
}
function stTag(phase) {
  return phase === 'done' ? 't-ok' : phase === 'doing' ? 't-info' : phase === 'stuck' ? 't-err' : 't-gray';
}
function stText(x) {
  const s = phaseOf(x);
  return s.readOnly ? s.phaseText + ' · 历史只读' : s.phaseText;
}
function runText(x) {
  const s = phaseOf(x);
  if (s.reason) return s.reason;
  return s.node || '判不了';
}
function runCls(x) {
  const phase = phaseOf(x).phase;
  return 'cr-state ' + (phase === 'stuck' ? 'blocked' : phase === 'done' ? 'published' : phase === 'doing' ? 'running' : 'draft');
}
function backlogText(x) {
  return phaseOf(x).backlog?.text || '判不了';
}
function openItem(x) {
  S.pbcId = x.pbc;
  S.itemId = x.id;
  S.view = 'item';
}
function openUnit(id) {
  S.pbcId = id;
  S.view = 'plan';
}
function openWorkspaceHome(wsId) {
  S.wsId = wsId;
  S.view = 'workspace';
}
function ownerName(o) {
  return WORKER_NAME[o] || o || '—';
}

async function newBRD() {
  if (!proj.value) return;
  try {
    await api.startBRD(proj.value.id);
    toast('已建 0.1 草稿：边写边存，保存即新版本', 'ok');
    S.view = 'brd';
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}

// 归档不是删除：落一条 project.archived 事实，历史与制品一条不动；
// 默认列表/侧栏不再显示，随时可恢复（#231）。
async function archiveProj() {
  if (!proj.value) return;
  const why = window.prompt(
    '归档项目「' + proj.value.name + '」？\n\n账本只追加：归档是一条 project.archived 事实，历史和制品一条不动。\n' +
    '归档后默认列表与侧栏不再显示，可通过侧栏「已归档」找到项目并恢复。\n\n归档原因（可留空）：', '');
  if (why === null) return;
  try {
    await api.archiveProject(proj.value.id, why);
    toast('已归档项目「' + proj.value.name + '」', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}

async function restoreProj() {
  if (!proj.value) return;
  try {
    await api.restoreProject(proj.value.id);
    toast('已恢复项目「' + proj.value.name + '」', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}

function startCreate() {
  unitDraft.value = createUnitDraft(S.projId);
}
async function focusCreateUnit() {
  if (!canPbc.value) return;
  if (!unitDraft.value || unitDraft.value.proj !== S.projId) {
    startCreate();
  }
  await nextTick();
  const input = document.getElementById('new-unit-name');
  input?.scrollIntoView?.({ behavior: 'smooth', block: 'center' });
  input?.focus?.();
}
async function submitUnit() {
  const draft = unitDraft.value;
  if (!canSubmitUnitDraft(draft, S.projId)) return;
  const f = draft.fields;
  if (!f.name.trim() || (f.kind === 'agent' && !f.id.trim())) {
    toast(f.kind === 'pbc' ? '请填写 PBC 名称' : '单元编号与名称都要填', 'err');
    return;
  }
  const payload = buildUnitCreatePayload(draft);
  draft.saving = true;
  try {
    await api.createUnit(payload);
    // 取消重开时项目可能相同，只有发起请求的那份草稿可以被回执关闭。
    if (isActiveUnitDraft(unitDraft.value, draft)) {
      toast('已建交付单元：' + payload.name, 'ok');
      unitDraft.value = null;
    }
    await refresh();
  } catch (e) {
    if (isActiveUnitDraft(unitDraft.value, draft)) toast(e.message, 'err');
  } finally {
    draft.saving = false;
  }
}

const newTitle = computed({
  get: () => S.newTask || '',
  set: (v) => (S.newTask = v),
});
// 入口准入要的三项硬输入（验收口径 / 数据范围 / 责任人）。建单时带上就能直接发起；
// 不带也能建（需求池先记一笔），但发起时会被准入挡下并点名缺什么、找谁、补哪。
const admitForm = ref({ accept: '', data: '', acceptBy: '', complyBy: '' });
const splitLines = (s) => String(s || '').split('\n').map((x) => x.trim()).filter(Boolean);
const splitList = (s) => String(s || '').split(/[\n,，、]/).map((x) => x.trim()).filter(Boolean);
async function submitTask() {
  if (!unitIDs.value.has(S.pbcId)) {
    toast('请先创建或选择交付单元', 'err');
    return;
  }
  const t = (S.newTask || '').trim();
  if (!t) {
    toast('先写一句要做什么', 'err');
    return;
  }
  try {
    const j = await api.createTask(S.pbcId, {
      title: t, type: 'feature', env: 'test',
      accept: splitLines(admitForm.value.accept),
      data: splitList(admitForm.value.data),
      acceptBy: admitForm.value.acceptBy.trim(),
      complyBy: admitForm.value.complyBy.trim(),
    });
    S.newTask = '';
    admitForm.value = { accept: '', data: '', acceptBy: '', complyBy: '' };
    toast('已创建 ' + j.id + '，可从需求池发起交付', 'ok');
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}
</script>

<template>
  <PageHeader
    :title="'项目 · ' + (proj ? ((ws ? ws.name + ' / ' : '') + proj.name) : '—')"
    :sub="'项目是承接容器：一个项目一份 BRD，BRD 拆成多个交付单元，每个单元各自交付。' + (ws ? '归属工作空间「' + ws.name + '」。' : '这个项目没归入工作空间，独立存在。')"
  >
    <button v-if="ws" class="btn small" style="margin-right: 6px" @click="openWorkspaceHome(ws.id)">
      <span v-html="icon('users', 12)" /> 工作空间首页
    </button>
    <button class="btn small" @click="S.view = 'brd'"><span v-html="icon('doc', 12)" /> 打开 BRD</button>
    <span v-if="proj && proj.archived" class="tag t-warn" style="margin-left: 6px">已归档</span>
    <button v-if="proj && proj.archived && canPbc" class="btn small" style="margin-left: 6px" @click="restoreProj">恢复项目</button>
    <button v-else-if="proj && canPbc" class="btn small" style="margin-left: 6px" @click="archiveProj">归档项目</button>
    <button
      v-if="proj && canPbc && !proj.shared"
      type="button"
      class="btn small danger"
      style="margin-left: 6px"
      data-testid="project-header-delete-btn"
      :title="proj.deleting ? '查看或重试项目彻底删除进度' : '彻底删除项目及关联资源'"
      @click="openDeleteProject"
    ><span v-html="icon('trash', 12)" /> {{ proj.deleteFailed ? '重试删除' : proj.deleting ? '清理中…' : '删除项目' }}</button>
  </PageHeader>

  <div v-if="!proj" class="card">
    <div class="empty">还没有项目。点侧栏「项目」右侧的 ＋ 新建一个，或加入已有的。</div>
  </div>

  <template v-else>
    <!-- 项目概览（US-002 / #140）：五类制品状态、当前 Backlog、最近执行、唯一下一步 -->
    <ProjectOverview
      :can-create-brd="canBrd"
      :can-create-unit="canPbc"
      @mode-change="overviewMode = $event"
      @create-brd="newBRD"
      @create-unit="focusCreateUnit"
    />

    <!-- 仓库与需求来源（005）：绑了仓库才有；没绑不显示空卡片。 -->
    <RepoFlowPanel v-if="proj && proj.repo" :repo="proj.repo" @refresh="refresh" />

    <!-- BRD：已有 BRD 时展示版本摘要；无 BRD 时正常态由「项目概览」统一承接唯一「+ 新建 BRD」入口，
         仅在概览接口异常时渲染兜底卡片（Gitee #IL5SKY）。 -->
    <div v-if="hasBRD" class="card">
      <div class="ch">
        <span v-html="icon('doc')" /><h3>BRD（项目级制品）</h3><span class="spacer" />
        <span class="tag" :class="brd?.confirmedVersion === proj.brd.v ? 't-ok' : 't-warn'">{{ proj.brd.v }}{{ brd?.confirmedVersion === proj.brd.v ? ' 已确认' : ' 待确认' }}</span>
      </div>
      <div class="small muted">
        {{ proj.brd.file }} · 负责人 {{ proj.owner || '—' }} · X-业务分析工程师可续写
      </div>
      <div class="row" style="margin-top: 9px">
        <button class="btn small" @click="S.view = 'brd'">编辑 / 查看版本线</button>
        <span v-if="proj.shared" class="small muted">共享项目 · 你看到的是对方的 BRD 版本</span>
        <span v-else-if="brd && brd.words" class="small muted">{{ (brd.versions || []).length }} 个版本 · {{ brd.words }} 字</span>
      </div>
    </div>
    <div v-else-if="showFallbackEmptyBRD" class="card" style="border-style: dashed" data-testid="fallback-empty-brd">
      <div class="ch">
        <span v-html="icon('doc')" /><h3>还没有 BRD</h3><span class="spacer" />
        <span class="tag t-warn" style="font-size: 9px">待建</span>
      </div>
      <div class="small muted" style="line-height: 1.75">
        先写一版粗的 BRD，后面渐进补——写完再拆交付单元。
      </div>
      <div class="row" style="margin-top: 10px; gap: 6px">
        <button class="btn small primary" :disabled="!canBrd" @click="newBRD">
          <span v-html="icon('plus', 11)" /> 新建 BRD
        </button>
        <span class="small muted">新建后是 0.1 的空白模板（背景 / 目标 / 范围 / 关键规则 / 验收口径）</span>
      </div>
    </div>

    <!-- 交付单元 -->
    <div v-if="units.length" class="card">
      <div class="ch">
        <span v-html="icon('layers')" /><h3>交付单元</h3><span class="spacer" />
        <span class="small muted">同一套五阶段，三种构成</span>
        <button class="btn small" style="margin-left: 8px" :disabled="!canPbc" @click="startCreate">
          <span v-html="icon('plus', 11)" /> 新建单元
        </button>
      </div>
      <div v-for="g in [['pbc', '微服务 PBC'], ['agent', 'Agent']]" :key="g[0]">
        <div v-if="units.some((u) => (u.kind || 'pbc') === g[0])" class="row" style="padding: 8px 0; border-bottom: 1px solid var(--line-e); align-items: flex-start; gap: 9px">
          <span class="tag" :class="kindCls(g[0])" style="font-size: 9px; min-width: 92px; justify-content: center">{{ g[1] }}</span>
          <div class="row wrap" style="gap: 6px; flex: 1">
            <span v-for="u in units.filter((x) => (x.kind || 'pbc') === g[0])" :key="u.id" class="row" style="gap: 2px">
              <button class="btn small" :title="u.responsibility || undefined" @click="openUnit(u.id)">
                <span v-html="icon(g[0] === 'agent' ? 'robot' : 'layers', 12)" /> {{ u.name }}
                <span class="mono small" style="color: var(--accent-tx2)">{{ u.head }}</span>
              </button>
              <!-- 统一使用结构化确认弹窗执行彻底删除（含托管仓库、运行态与蓝图依赖预检，#IL7NK9）。 -->
              <button
                v-if="canPbc"
                type="button"
                class="btn small danger"
                :title="'彻底删除交付单元 ' + u.id"
                :data-remove-unit="u.id"
                :data-testid="'project-unit-delete-' + u.id"
                @click="openDeleteUnit(u)"
              >{{ u.deleteFailed ? '重试删除' : '删除' }}</button>
            </span>
          </div>
        </div>
      </div>
      <div class="arch-note" style="margin-top: 8px">
        只有两种：PBC 和 Agent。组合不是单元的属性——一个单元只有一个 tag；要「服务 + Agent 一起上」，在发布编排里把它们勾进同一批次。
      </div>
    </div>

    <div v-else class="card" style="border-style: dashed">
      <div class="ch">
        <span v-html="icon('layers')" /><h3>还没有交付单元</h3><span class="spacer" />
        <span class="tag t-gray" style="font-size: 9px">0 个</span>
      </div>
      <div class="small muted" style="line-height: 1.75">
        交付单元从 BRD 里拆。一个 BRD 可以拆成多个单元，每个单元独立走五阶段、独立打 tag，但它们共用这一份 BRD 和同一个需求池。
      </div>
      <div class="row" style="margin-top: 10px; gap: 6px">
        <span v-if="brd?.confirmedVersion" class="small muted">拆解需求输入：已确认 BRD {{ brd.confirmedVersion }}</span>
        <span v-else-if="hasBRD" class="small muted">请提交确认 BRD，再按需求拆解</span>
        <button class="btn small" :disabled="!canPbc" @click="startCreate"><span v-html="icon('plus', 11)" /> 手动新建</button>
        <span v-if="!hasBRD" class="small muted">要先有 BRD</span>
      </div>
    </div>

    <!-- 手动新建交付单元 -->
    <div v-if="unitDraft && unitDraft.proj === S.projId" class="card">
      <div class="ch"><span v-html="icon('plus')" /><h3>新建交付单元</h3><span class="spacer" /><span class="small muted">挂在项目「{{ proj.name }}」下</span></div>
      <div class="row wrap" style="gap: 8px; align-items: flex-end">
        <div class="field" style="margin: 0"><label for="new-unit-id">{{ nf.kind === 'pbc' ? '编号（留空自动生成）' : '编号' }}</label><input id="new-unit-id" v-model="nf.id" placeholder="例如：gate" style="width: 140px" /></div>
        <div class="field" style="margin: 0"><label for="new-unit-name">名称</label><input id="new-unit-name" v-model="nf.name" placeholder="例如：门禁通行" style="width: 200px" /></div>
        <div v-if="nf.kind === 'pbc'" class="field" style="margin: 0">
          <label for="new-pbc-responsibility">职责</label>
          <input id="new-pbc-responsibility" v-model="nf.responsibility" maxlength="240" style="width: 240px" />
        </div>
        <div class="field" style="margin: 0">
          <label>构成</label>
          <select v-model="nf.kind" style="width: 130px">
            <option value="pbc">微服务 PBC</option>
            <option value="agent">Agent（交付的产物）</option>
          </select>
        </div>
        <div v-if="nf.kind === 'pbc'" class="field" style="margin: 0">
          <label for="pbc-profile">业务实现</label>
          <select id="pbc-profile" v-model="nf.profile">
            <option value="">通用示例</option>
            <option value="material-inbound">材料入库</option>
          </select>
        </div>
        <div v-else class="field" style="margin: 0">
          <label>Agent</label>
          <select v-model="nf.agentId" style="width: 160px">
            <option value="">选择一个交付的 Agent</option>
            <option v-for="a in S.agents.filter((x) => x.product)" :key="a.id" :value="a.id">{{ a.name }}</option>
          </select>
        </div>
        <button class="btn small primary" :disabled="unitDraft.saving" @click="submitUnit">创建</button>
        <button class="btn small" @click="unitDraft = null">取消</button>
      </div>
    </div>

    <!-- 需求池 -->
    <div v-if="units.length" class="card">
      <div class="ch">
        <span v-html="icon('list')" /><h3>需求池 · 工作项</h3><span class="spacer" />
        <!-- 来源筛选（Gitee #IL2RJ4）：不新开页面，就在这张表的表头旁按来源与同步状态筛。 -->
        <div class="pool-source-filter" role="group" aria-label="按来源筛选">
          <button
            v-for="f in ISSUE_SOURCE_FILTERS"
            :key="f.key"
            type="button"
            class="pool-filter-chip"
            :class="{ on: sourceFilter === f.key }"
            :data-testid="'pool-filter-' + f.key"
            @click="sourceFilter = f.key"
          >{{ f.label }}</button>
        </div>
        <span class="small muted">{{ rows.length }} 项</span>
      </div>
      <div v-if="canBacklog" class="cr-form" style="margin-bottom: 10px">
        <input id="cr-title" v-model="newTitle" placeholder="要做什么（一句话）" @keyup.enter="submitTask" />
        <button class="btn primary small" @click="submitTask">提交并直通</button>
      </div>
      <!-- 建单时顺手把准入输入带上：不填也能建，但发起时准入会点名缺什么 -->
      <div v-if="canBacklog" class="admit-fix" style="margin-bottom: 10px; border-top: none; padding-top: 0">
        <div class="small muted">发起前准入要判的四项（可选，现在不填发起时会点名叫你补）</div>
        <label>验收口径（每行一条，写成「当……则……」）
          <textarea v-model="admitForm.accept" rows="2" placeholder="当业主提交缴费单，则应生成幂等键且重复提交不重复入账" /></label>
        <div class="row" style="gap: 8px">
          <label style="flex: 1">数据范围（逗号或换行分隔）
            <input v-model="admitForm.data" placeholder="fee.bill.amount, fee.bill.due_date" /></label>
        </div>
        <div class="row" style="gap: 8px">
          <label style="flex: 1">验收人<input v-model="admitForm.acceptBy" placeholder="BA 业务" /></label>
          <label style="flex: 1">合规背责人<input v-model="admitForm.complyBy" placeholder="SA 系统" /></label>
        </div>
      </div>
      <div v-if="!rows.length" class="small muted" data-testid="pool-source-empty" style="padding: 8px 0">
        {{ sourceFilter === 'all' ? '这个项目还没有工作项。' : '当前来源筛选下没有工作项，回到「全部来源」看全表。' }}
      </div>
      <table v-else class="tb">
        <thead>
          <tr>
            <th style="width: 62px">编号</th><th>内容</th><th>来源</th><th style="width: 66px">单元</th>
            <th style="width: 52px">点数</th><th style="width: 88px">负责方</th>
            <th style="width: 92px">执行状态</th><th>当前执行节点</th><th style="width: 118px">最近更新</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="x in rows" :key="x.pbc + '/' + x.id" style="cursor: pointer" @click="openItem(x)">
            <td class="mono" :style="{ color: x.kind === 'Story' ? 'var(--purple)' : 'var(--tx-6)' }">{{ x.id }}</td>
            <td>{{ x.t }}<div class="small muted">{{ x.kind }} · {{ ownerName(x.owner) }}</div></td>
            <td class="small" :data-testid="'pool-source-' + x.id">
              <ItemIssueSource :source="x.source" />
            </td>
            <td class="small muted">{{ x.pbc }}</td>
            <td class="mono">{{ x.pt }}</td>
            <td class="small" :data-testid="'pool-owner-' + x.id">{{ phaseOf(x).responsible }}</td>
            <td><span class="tag" :class="stTag(phaseOf(x).phase)" :data-testid="'pool-phase-' + x.id">{{ stText(x) }}</span></td>
            <td class="small" :data-testid="'pool-node-' + x.id">
              <span :class="runCls(x)">{{ runText(x) }}</span>
              <div class="small muted" :data-testid="'pool-backlog-' + x.id">{{ backlogText(x) }}</div>
            </td>
            <td class="small muted" :data-testid="'pool-updated-' + x.id">{{ phaseOf(x).updatedAt }}</td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-else class="card">
      <div class="ch"><span v-html="icon('list')" /><h3>需求池</h3><span class="spacer" /><span class="small muted">空</span></div>
      <div class="small muted" style="padding: 6px 0">需求池跟着交付单元走：有了单元，才谈得上 backlog。</div>
    </div>
  </template>
</template>

<style scoped>
/* 来源筛选（Gitee #IL2RJ4）：一组小胶囊，选中态用强调色描边；
   深色与浅色都只吃 app.css 的 token，不另起色值。 */
.pool-source-filter { display: inline-flex; flex-wrap: wrap; gap: 4px; }
.pool-filter-chip {
  font-size: 10.5px; padding: 3px 8px; border-radius: 6px;
  border: 1px solid var(--line-e); background: var(--bg-el); color: var(--tx-6);
  cursor: pointer; transition: .15s;
}
.pool-filter-chip:hover { border-color: var(--line-hover); color: var(--tx-1); }
.pool-filter-chip.on { border-color: var(--accent); background: var(--bg-accent-soft); color: var(--tx-1); font-weight: 600; }
.pool-filter-chip:focus-visible { outline: 2px solid var(--accent); outline-offset: 1px; }
</style>
