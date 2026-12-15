<script setup>
// BlueprintView —— 蓝图（Gitee #IL2RJ5）。
//
// 这一页回答三个问题：
//   1. 这个项目有哪些交付单元（PPC），各自什么状态（规划中 / 已打 tag 未上线 / 已上线 / 已归档）；
//   2. 每个单元对外提供哪些接口与事件——手工登记的算确认过，抽自 AD 的一律标「未确认」；
//   3. 单元之间谁调谁、经哪个接口/事件，以及这张图有没有环。
//
// 三条约定与全仓一致：
//   - 数据只来自 GET /api/projects/{id}/blueprint，写完重新拉全量（不做本地乐观更新）；
//   - 环检测在服务端做（domain 纯函数），页面只把服务端给的那句话原样显示；
//   - 缺证据写「判不了」，不拿空表冒充「没有接口」。
import { computed, nextTick, reactive, ref, watch } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import { S, currentProject, toast, refresh } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import {
  contractState,
  edgeKey,
  edgeLabel,
  eventDirectionText,
  kindText,
  planSummary,
  sourceLabel,
  unitStatusMeta,
} from '../blueprint.js';

const view = ref(null);
const loadError = ref('');
const loading = ref(false);
const can = (a) => (S.acts || []).includes(a);

const units = computed(() => (view.value && view.value.units) || []);
const edges = computed(() => (view.value && view.value.edges) || []);
const plan = computed(() => (view.value && view.value.plan) || null);
const summary = computed(() => planSummary(plan.value));
const unitsById = computed(() => Object.fromEntries(units.value.map((u) => [u.id, u])));
const edgeSet = computed(() => (view.value && view.value.edgeSet) || null);

// 依赖登记草稿：全量快照，所以草稿就是「这一页上看到的整张图 + 本次改动」。
const draft = ref([]);
const edgeForm = ref({ from: '', to: '', via: '' });
const savingEdges = ref(false);
const cycleError = ref('');
const edgePanel = ref(false);

// 单元接口/事件编辑：一次只编辑一个单元。
const editingUnit = ref('');
const metaForm = reactive({ apis: [], events: [] });
const savingMeta = ref(false);
const metaError = ref('');

async function load() {
  const proj = S.projId;
  if (!proj) {
    view.value = null;
    loadError.value = '';
    return;
  }
  loading.value = true;
  try {
    const j = await api.blueprint(proj);
    if (proj !== S.projId) return;
    view.value = j;
    draft.value = (j.edges || []).map((e) => ({ ...e }));
    edgeForm.value = { from: '', to: '', via: '' };
    cycleError.value = '';
    loadError.value = '';
  } catch (e) {
    if (proj !== S.projId) return;
    loadError.value = e.message;
  } finally {
    loading.value = false;
  }
}

watch(
  () => [S.projId, S.view, S.tick],
  () => {
    if (S.view === 'blueprint') load();
  },
  { immediate: true },
);

// 复用编排页的项目上下文：单元属于项目，蓝图也属于项目。
const projectName = computed(() => {
  const p = currentProject();
  return p ? p.name : '—';
});

function openUnit(u) {
  if (!u || u.status === 'archived') return;
  S.pbcId = u.id;
  S.view = 'plan';
}

function addEdgeRow() {
  const { from, to, via } = edgeForm.value;
  if (!from || !to) {
    toast('依赖边要有调用方和被调用方', 'err');
    return;
  }
  if (from === to) {
    toast('单元不能依赖自己', 'err');
    return;
  }
  const row = { from, to, via: (via || '').trim() };
  if (draft.value.some((e) => edgeKey(e) === edgeKey(row))) {
    toast('这条依赖已经登记过了', 'warn');
    return;
  }
  draft.value = [...draft.value, row];
  edgeForm.value = { from: '', to: '', via: '' };
  cycleError.value = '';
}

function removeEdge(edge) {
  draft.value = draft.value.filter((e) => edgeKey(e) !== edgeKey(edge));
  cycleError.value = '';
}

async function saveEdges() {
  if (!S.projId) return;
  savingEdges.value = true;
  cycleError.value = '';
  try {
    await api.saveBlueprintEdges(S.projId, { edges: draft.value });
    toast('依赖边已登记（' + draft.value.length + ' 条）', 'ok');
    await load();
    refresh();
  } catch (e) {
    // 环的报错是这一页要对用户讲清楚的东西：留在页面上，不只 toast。
    const cycles = (e.body && e.body.cycles) || [];
    const chain = (e.body && e.body.cyclePath) || [];
    if (cycles.length || chain.length) {
      cycleError.value = e.message;
    }
    toast(e.message, 'err');
  } finally {
    savingEdges.value = false;
  }
}

async function startEdit(u) {
  if (editingUnit.value === u.id) {
    editingUnit.value = '';
    return;
  }
  editingUnit.value = u.id;
  metaError.value = '';
  const contract = u.contract || {};
  metaForm.apis = (contract.apis || [])
    .filter((a) => a.confirmed)
    .map((a) => ({ name: a.name, method: a.method, path: a.path, request: a.request || '', response: a.response || '' }));
  metaForm.events = (contract.events || [])
    .filter((e) => e.confirmed)
    .map((e) => ({ name: e.name, topic: e.topic, direction: e.direction || 'pub', payload: e.payload || '' }));
  await nextTick();
}

function addAPI() {
  metaForm.apis.push({ name: '', method: 'GET', path: '', request: '', response: '' });
}
function addEvent() {
  metaForm.events.push({ name: '', topic: '', direction: 'pub', payload: '' });
}
function dropAPI(i) {
  metaForm.apis.splice(i, 1);
}
function dropEvent(i) {
  metaForm.events.splice(i, 1);
}

async function saveMeta(u) {
  if (!S.projId || !u) return;
  savingMeta.value = true;
  metaError.value = '';
  try {
    const body = {
      apis: metaForm.apis.filter((a) => a.name.trim() && a.path.trim()),
      events: metaForm.events.filter((e) => e.name.trim() && e.topic.trim()),
    };
    await api.saveBlueprintUnitMeta(S.projId, u.id, body);
    toast('已登记 ' + u.name + ' 的接口/事件', 'ok');
    editingUnit.value = '';
    await load();
    refresh();
  } catch (e) {
    metaError.value = e.message;
    toast(e.message, 'err');
  } finally {
    savingMeta.value = false;
  }
}

// 单元的选择列表：只列在册的单元（归档的不能再被依赖）。
const activeUnits = computed(() => units.value.filter((u) => u.status !== 'archived'));
</script>

<template>
  <PageHeader
    title="蓝图"
    sub="本项目的交付单元（PPC）清单、各自对外的接口与事件，以及单元之间谁调谁。发布编排按这张图给出「先发谁」。"
  >
    <span class="tag t-info" style="font-size: 9px">{{ projectName }}</span>
    <button class="btn small" style="margin-left: 6px" @click="load" :disabled="loading">
      <span v-html="icon('refresh', 12)" /> 刷新
    </button>
  </PageHeader>

  <p v-if="loadError" class="card small t-err" role="alert">
    读取蓝图失败。{{ loadError }}<template v-if="view"> 下方为上次读取结果。</template>
  </p>
  <!-- 蓝图挂在项目下：没有当前项目时不编一份空图出来，直说缺什么。 -->
  <div v-if="!S.projId" class="card" style="border-style: dashed">
    <div class="ch"><span v-html="icon('layers')" /><h3>还没有选项目</h3></div>
    <div class="small muted" style="line-height: 1.75">
      蓝图是项目级的一张图：先选一个项目，这里才会列出它的交付单元与依赖关系。
    </div>
  </div>
  <div v-else-if="!view && !loadError" class="card"><div class="empty">正在读取蓝图…</div></div>

  <template v-if="view">
    <div v-if="!units.length" class="card" style="border-style: dashed">
      <div class="ch"><span v-html="icon('layers')" /><h3>还没有登记</h3><span class="spacer" />
        <span class="tag t-gray" style="font-size: 9px">0 个单元</span>
      </div>
      <div class="small muted" style="line-height: 1.75">
        这个项目还没有交付单元。蓝图是交付单元的清单与调用关系——先在项目页建一个 PBC 或 Agent 单元，再回来登记依赖。
      </div>
    </div>

    <template v-else>
      <!-- 排序结论：先发谁 / 有环判不了 / 还没登记依赖 -->
      <div class="card bp-summary">
        <div class="ch">
          <span v-html="icon('git')" /><h3>依赖顺序</h3><span class="spacer" />
          <span class="tag" :class="summary.tone" data-testid="blueprint-plan">{{ summary.text }}</span>
        </div>
        <div v-if="plan && (plan.missing || []).length" class="small" style="color: var(--warn-2)">
          有依赖指向未登记的单元：{{ plan.missing.join('、') }}——这些依赖判不了，得先补登记。
        </div>
        <div v-if="edgeSet" class="small muted" style="margin-top: 4px">
          依赖图由 {{ edgeSet.by || '—' }} 于 {{ edgeSet.at || '—' }} 登记（账本第 {{ edgeSet.seq }} 条）。
        </div>
        <div v-else class="small muted" style="margin-top: 4px">还没有人登记过依赖边。</div>
      </div>

      <!-- 单元清单（PPC） -->
      <div class="card">
        <div class="ch">
          <span v-html="icon('layers')" /><h3>交付单元（PPC）</h3><span class="spacer" />
          <span class="small muted">{{ units.length }} 个</span>
        </div>
        <table class="tb" data-testid="blueprint-units">
          <thead>
            <tr>
              <th style="width: 150px">单元</th>
              <th>职责</th>
              <th style="width: 64px">类型</th>
              <th style="width: 96px">当前 tag</th>
              <th style="width: 130px">状态</th>
              <th style="width: 250px">接口 / 事件</th>
              <th style="width: 84px"></th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="u in units" :key="u.id" :data-unit="u.id">
              <td>
                <button class="bp-link" :disabled="u.status === 'archived'" @click="openUnit(u)">
                  {{ u.name }}
                </button>
                <div class="mono small muted">{{ u.id }}</div>
              </td>
              <td class="small">{{ u.responsibility || '—' }}</td>
              <td><span class="tag" :class="u.kind === 'agent' ? 't-purple' : 't-info'" style="font-size: 9px">{{ kindText(u.kind) }}</span></td>
              <td class="mono small">{{ u.tag || '—' }}</td>
              <td>
                <span class="tag" :class="unitStatusMeta(u).tone" style="font-size: 9px">{{ unitStatusMeta(u).text }}</span>
              </td>
              <td class="small">
                <span class="tag" :class="contractState(u).tone" style="font-size: 9px">{{ contractState(u).text }}</span>
                <div v-if="contractState(u).detail" class="small muted" style="margin-top: 3px">
                  {{ contractState(u).detail }}
                </div>
              </td>
              <td>
                <button class="btn tiny" :disabled="!can('pbc') || u.status === 'archived'" @click="startEdit(u)">
                  {{ editingUnit === u.id ? '收起' : '登记契约' }}
                </button>
              </td>
            </tr>
          </tbody>
        </table>

        <!-- 单个单元的接口/事件明细与编辑 -->
        <template v-for="u in units" :key="'c-' + u.id">
          <div v-if="u.status !== 'archived'" class="bp-contract" :data-contract="u.id">
            <div class="ch" style="margin-bottom: 6px">
              <h3>{{ u.name }} · 对外契约</h3><span class="spacer" />
              <span v-if="u.adVersion" class="small muted">AD {{ u.adVersion }}</span>
            </div>
            <div v-if="contractState(u).state === 'unknown'" class="small" style="color: var(--warn-2)">
              判不了：{{ contractState(u).detail }}
            </div>
            <div v-else-if="contractState(u).state === 'empty'" class="small muted">
              已登记，且登记的是空表：这个单元没有对外接口或事件。
            </div>
            <template v-else>
              <div v-if="(u.contract.apis || []).length" class="bp-group">
                <div class="bp-group-h">接口</div>
                <div v-for="(a, i) in u.contract.apis" :key="'a-' + u.id + '-' + i" class="bp-item">
                  <span class="tag t-gray mono" style="font-size: 9px">{{ a.method }}</span>
                  <span class="mono small">{{ a.path }}</span>
                  <span class="small" style="flex: 1">{{ a.name }}</span>
                  <span v-if="a.request || a.response" class="small muted">
                    {{ a.request ? '入：' + a.request : '' }}{{ a.request && a.response ? ' · ' : '' }}{{ a.response ? '出：' + a.response : '' }}
                  </span>
                  <span class="tag" :class="a.confirmed ? 't-ok' : 't-warn'" style="font-size: 9px">{{ sourceLabel(a) }}</span>
                </div>
              </div>
              <div v-if="(u.contract.events || []).length" class="bp-group">
                <div class="bp-group-h">事件</div>
                <div v-for="(e, i) in u.contract.events" :key="'e-' + u.id + '-' + i" class="bp-item">
                  <span class="tag t-gray" style="font-size: 9px">{{ eventDirectionText(e.direction) }}</span>
                  <span class="mono small">{{ e.topic }}</span>
                  <span class="small" style="flex: 1">{{ e.name }}</span>
                  <span v-if="e.payload" class="small muted">载荷：{{ e.payload }}</span>
                  <span class="tag" :class="e.confirmed ? 't-ok' : 't-warn'" style="font-size: 9px">{{ sourceLabel(e) }}</span>
                </div>
              </div>
            </template>
          </div>

          <!-- 编辑区：只认手工登记，AD 预填的条目需要人确认后才会变成登记 -->
          <div v-if="editingUnit === u.id" class="card bp-editor" :data-editor="u.id">
            <div class="ch">
              <span v-html="icon('edit')" /><h3>登记 {{ u.name }} 的接口 / 事件</h3><span class="spacer" />
              <span class="small muted">登记即确认；抽自 AD 的条目要人核过后再填进来</span>
            </div>
            <div class="bp-group">
              <div class="bp-group-h">接口 <button class="btn tiny" @click="addAPI"><span v-html="icon('plus', 10)" /> 加一条</button></div>
              <div v-for="(a, i) in metaForm.apis" :key="'ea-' + i" class="row wrap bp-edit-row">
                <select v-model="a.method" style="width: 88px" aria-label="方法">
                  <option>GET</option><option>POST</option><option>PUT</option><option>PATCH</option><option>DELETE</option>
                </select>
                <input v-model="a.path" placeholder="/api/..." style="width: 170px" aria-label="路径" />
                <input v-model="a.name" placeholder="名称（例如：费用列表）" style="width: 170px" aria-label="接口名称" />
                <input v-model="a.request" placeholder="入参摘要" style="width: 140px" aria-label="入参摘要" />
                <input v-model="a.response" placeholder="出参摘要" style="width: 140px" aria-label="出参摘要" />
                <button class="btn tiny" @click="dropAPI(i)">删</button>
              </div>
              <div v-if="!metaForm.apis.length" class="small muted">还没有接口。</div>
            </div>
            <div class="bp-group">
              <div class="bp-group-h">事件 <button class="btn tiny" @click="addEvent"><span v-html="icon('plus', 10)" /> 加一条</button></div>
              <div v-for="(e, i) in metaForm.events" :key="'ee-' + i" class="row wrap bp-edit-row">
                <select v-model="e.direction" style="width: 88px" aria-label="方向">
                  <option value="pub">发布</option><option value="sub">订阅</option>
                </select>
                <input v-model="e.topic" placeholder="主题（例如 fee.bill.created）" style="width: 190px" aria-label="事件主题" />
                <input v-model="e.name" placeholder="名称" style="width: 150px" aria-label="事件名称" />
                <input v-model="e.payload" placeholder="载荷摘要" style="width: 170px" aria-label="载荷摘要" />
                <button class="btn tiny" @click="dropEvent(i)">删</button>
              </div>
              <div v-if="!metaForm.events.length" class="small muted">还没有事件。</div>
            </div>
            <p v-if="metaError" class="small t-err" role="alert">{{ metaError }}</p>
            <div class="row" style="gap: 6px; margin-top: 8px">
              <button class="btn small primary" :disabled="savingMeta || !can('pbc')" @click="saveMeta(u)">保存登记</button>
              <button class="btn small" @click="editingUnit = ''">取消</button>
            </div>
          </div>
        </template>
      </div>

      <!-- 依赖边 -->
      <div class="card">
        <div class="ch">
          <span v-html="icon('git')" /><h3>依赖边</h3><span class="spacer" />
          <span class="small muted">{{ edges.length }} 条已登记 · 草稿 {{ draft.length }} 条</span>
          <button class="btn small" style="margin-left: 8px" @click="edgePanel = !edgePanel">
            {{ edgePanel ? '收起登记' : '登记依赖' }}
          </button>
        </div>

        <div v-if="!edges.length" class="small muted">还没有登记依赖关系——单元之间谁调谁判不了。</div>
        <div v-else class="bp-edge-list" data-testid="blueprint-edges">
          <div v-for="e in edges" :key="edgeKey(e)" class="bp-item">
            <span class="mono small">{{ e.from }} → {{ e.to }}</span>
            <span class="small" style="flex: 1">{{ edgeLabel(e, unitsById) }}</span>
            <span v-if="e.via" class="tag t-gray mono" style="font-size: 9px">{{ e.via }}</span>
          </div>
        </div>

        <div v-if="edgePanel" class="bp-edge-form" data-testid="blueprint-edge-form">
          <div class="row wrap" style="gap: 6px; align-items: flex-end">
            <div class="field" style="margin: 0">
              <label for="bp-edge-from">调用方</label>
              <select id="bp-edge-from" v-model="edgeForm.from" style="width: 160px">
                <option value="">选择单元</option>
                <option v-for="u in activeUnits" :key="u.id" :value="u.id">{{ u.name }}（{{ u.id }}）</option>
              </select>
            </div>
            <div class="field" style="margin: 0">
              <label for="bp-edge-to">被调用方</label>
              <select id="bp-edge-to" v-model="edgeForm.to" style="width: 160px">
                <option value="">选择单元</option>
                <option v-for="u in activeUnits" :key="u.id" :value="u.id">{{ u.name }}（{{ u.id }}）</option>
              </select>
            </div>
            <div class="field" style="margin: 0">
              <label for="bp-edge-via">经哪个接口 / 事件</label>
              <input id="bp-edge-via" v-model="edgeForm.via" placeholder="例如 GET /api/fees 或 fee.bill.created" style="width: 240px" />
            </div>
            <button class="btn small" data-testid="blueprint-edge-add" @click="addEdgeRow">加入草稿</button>
          </div>

          <div v-if="draft.length" class="bp-draft">
            <div class="bp-group-h">本次要保存的整张图（{{ draft.length }} 条）</div>
            <div v-for="e in draft" :key="edgeKey(e)" class="bp-item">
              <span class="mono small">{{ e.from }} → {{ e.to }}</span>
              <span class="small muted" style="flex: 1">{{ e.via || '未写经哪个接口' }}</span>
              <button class="btn tiny" @click="removeEdge(e)">删</button>
            </div>
          </div>
          <div class="row" style="gap: 6px; margin-top: 8px">
            <button class="btn small primary" data-testid="blueprint-edge-save" :disabled="savingEdges || !can('pbc')" @click="saveEdges">
              保存依赖图
            </button>
            <span class="small muted">保存的是整张图：删掉的边不会留在账本投影里。</span>
          </div>
        </div>

        <p v-if="cycleError" class="bp-cycle" role="alert" data-testid="blueprint-cycle-error">{{ cycleError }}</p>
      </div>
    </template>
  </template>
</template>

<style scoped>
.bp-summary .ch { margin-bottom: 4px; }
.bp-link {
  border: 0;
  background: transparent;
  color: var(--accent-tx2);
  font-size: 12.5px;
  font-weight: 600;
  cursor: pointer;
  padding: 0;
  text-align: left;
}
.bp-link:disabled { color: var(--tx-9); cursor: not-allowed; }
.bp-contract, .bp-editor { margin-top: 10px; padding-top: 10px; border-top: 1px solid var(--line-e); }
.bp-group { margin-top: 6px; }
.bp-group-h {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 10.5px;
  color: var(--tx-10);
  margin-bottom: 4px;
}
.bp-item {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  padding: 5px 0;
  border-bottom: 1px solid var(--line-e);
}
.bp-item:last-child { border-bottom: 0; }
.bp-edit-row { gap: 6px; margin-bottom: 6px; align-items: center; }
.bp-edit-row input, .bp-edit-row select { padding: 5px 7px; font-size: 11.5px; }
.bp-edge-form { margin-top: 10px; padding-top: 10px; border-top: 1px dashed var(--line-a); }
.bp-draft { margin-top: 8px; }
.bp-cycle {
  margin-top: 8px;
  padding: 8px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-err3);
  background: var(--bg-err-soft3);
  color: var(--err-2);
  font-size: 11.5px;
  line-height: 1.7;
}
</style>