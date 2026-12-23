<script setup>
import { computed, ref, watch } from 'vue';
import { S, refresh, refreshProjectsAfterWrite, toast } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';

// 「＋」打开的弹窗：新建（项目 / 工作空间）+ 加入已有（项目 / 工作空间）。
// 和原型 v2.7 §二 一致：两个 tab，覆盖「新建」和「已有」。

const name = ref('');
const ws = ref('');
const start = ref('blank');
const use = ref('team');
const wsPrivate = ref(false);
const projPrivate = ref(false);
const busy = ref(false);
const nameError = ref('');
let projectRequest = null;
// 新建项目时可选的 Git 仓库绑定（#229）：只存仓库标识与凭据引用。
const repoProvider = ref('');
const repoRepo = ref('');
const repoBranch = ref('main');
const repoCred = ref('');
// 「交付后自动提交评审」（005）：打开后每次打 tag 都把交付提交推到 i3/<unit>/<commit> 交付分支并开 PR/MR。
// 不开时提交直接落在绑定分支上——那条路径没有可评审的差异，评审区会如实说明。
const repoAutoPr = ref(false);
const creds = ref([]);
const providerCreds = computed(() => creds.value.filter((c) => !c.revoked && c.provider === repoProvider.value));
const repoReadOnly = computed(() => repoProvider.value === 'gitee');

watch(repoReadOnly, (readOnly) => {
  repoCred.value = '';
  repoBranch.value = readOnly ? '' : 'main';
});

watch(
  () => S.addOpen,
  (v) => {
    if (v) {
      name.value = '';
      ws.value = '';
      start.value = 'blank';
      use.value = 'team';
      wsPrivate.value = false;
      projPrivate.value = false;
      busy.value = false;
      nameError.value = '';
      projectRequest = null;
      repoProvider.value = '';
      repoRepo.value = '';
      repoBranch.value = 'main';
      repoCred.value = '';
      repoAutoPr.value = false;
      creds.value = [];
      // 打开弹窗时按需读取可用凭据。
      if ((S.acts || []).includes('pbc')) {
        api.gitCredentials().then((j) => { creds.value = j.credentials || []; }).catch(() => {});
      }
    }
  },
);

const wsOptions = computed(() => S.workspaces);
const catalogProjects = computed(() => S.catalog.projects || []);
const catalogSpaces = computed(() => S.catalog.spaces || []);
const joinedProjects = computed(() => new Set(S.projects.map((p) => p.id)));
const joinedSpaces = computed(() => new Set(S.workspaces.map((w) => w.name)));
// 建项目 / 建工作空间都要求 ActPbc（服务端 projects.go 的 Require(c.Role, ActPbc)），实际就是 PA。
// 没有这个权限的人不该看到一个「看着能点、点了 403」的主操作（#36）。
const canCreate = computed(() => (S.acts || []).includes('pbc'));
// 演示数据（actor=seed 写入的项目）可一键清理；没有就不显示入口（#231）。
const demoCount = computed(() => S.projects.filter((p) => p.seed && !p.archived).length);
async function purgeDemo() {
  if (busy.value || !canCreate.value) return;
  if (!window.confirm('清理演示数据？\n\n会把演示种子写入的项目（' + demoCount.value + ' 个）归档，并作废其下的种子单元。' +
    '账本只追加：历史与制品保留，之后可通过侧栏「已归档」找到项目并恢复。')) return;
  busy.value = true;
  try {
    const j = await api.purgeDemo();
    toast('已清理演示数据：项目 ' + j.projects + ' 个、工作空间 ' + j.workspaces + ' 个、单元 ' + j.units + ' 个', 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    busy.value = false;
  }
}

function close() {
  S.addOpen = false;
}
// 没有可用凭据时，引导去「平台模块 · 配置」添加（#235）。
function goConfig() {
  close();
  S.view = 'config';
}
function tab(t) {
  S.addTab = t;
}
function kind(k) {
  S.addKind = k;
}

async function submitNew() {
  if (busy.value || !canCreate.value) return;
  const n = (name.value || '').trim();
  const isProject = S.addKind === 'proj';
  if (isProject) {
    if (!n) {
      nameError.value = '请输入项目名称';
      return;
    }
    if ([...n].length > 40) {
      nameError.value = '项目名称不能超过 40 字';
      return;
    }
    if (repoProvider.value) {
      if (!repoRepo.value.trim()) {
        toast('请填写仓库地址（owner/repo 或 GitLab 项目路径）', 'err');
        return;
      }
      if (!repoCred.value) {
        toast('请选择一把该提供方的 Git 凭据', 'err');
        return;
      }
    }
  } else if (!n) {
    toast('给工作空间起个名字', 'err');
    return;
  }
  busy.value = true;
  try {
    if (!isProject) {
      const createdWs = await api.createWorkspace({ name: n, use: use.value, private: wsPrivate.value });
      toast('工作空间已建：「' + n + '」', 'ok');
      if (createdWs && createdWs.id) {
        S.wsId = createdWs.id;
        S.view = 'workspace';
      }
    } else {
      const draft = { name: n, ws: ws.value || '', start: start.value, private: projPrivate.value };
      if (repoProvider.value) {
        draft.repo = {
          provider: repoProvider.value,
          repo: repoRepo.value.trim(),
          branch: repoBranch.value.trim() || (repoReadOnly.value ? '' : 'main'),
          credentialId: repoCred.value,
          autoPr: !repoReadOnly.value && repoAutoPr.value,
        };
      }
      const signature = JSON.stringify(draft);
      // 响应可能在项目落账后丢失，同一份表单的重试继续用原键。
      if (projectRequest?.signature !== signature) {
        const bytes = crypto.getRandomValues(new Uint8Array(16));
        const key = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('');
        projectRequest = { signature, key };
      }
      const j = await api.createProject(draft, projectRequest.key);
      await refreshProjectsAfterWrite();
      if (!S.projects.some(p => p.id === j.id)) throw new Error('项目已创建，项目列表获取失败，请重试');
      toast('项目已建：「' + n + '」', 'ok');
      S.projId = j.id;
      S.wsId = draft.ws;
      S.pbcId = '';
      S.view = draft.start === 'brd' ? 'brd' : 'projects';
    }
    close();
    await refresh();
  } catch (e) {
    if (isProject && e.body?.field === 'name') nameError.value = e.message;
    else toast(e.message, 'err');
  } finally {
    busy.value = false;
  }
}

async function joinP(id) {
  busy.value = true;
  try {
    const j = await api.joinProject(id);
    toast('已加入：' + j.name + '（原归属不变）', 'ok');
    S.projId = j.id;
    S.pbcId = '';
    S.view = 'projects';
    close();
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    busy.value = false;
  }
}

async function joinW(id) {
  busy.value = true;
  try {
    const j = await api.joinWorkspace(id);
    toast('已加入工作空间：' + j.name, 'ok');
    close();
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <div v-if="S.addOpen" id="modal" class="on" @click.self="!busy && close()">
    <div class="mbox">
      <h2>新建项目 / 工作空间</h2>
      <div class="msub">项目是承接容器（一份 BRD + 多个交付单元）；工作空间是文件夹，把多个项目放在一起。两者都能现建，也能加入已有的。</div>
      <div class="row" style="gap: 6px; margin: 12px 0 14px">
        <button
          class="btn small"
          :class="{ primary: S.addTab === 'new' }"
          :disabled="!canCreate"
          :title="canCreate ? '' : '工作台会话准备中'"
          @click="tab('new')"
        >
          <span v-html="icon('plus', 11)" /> 新建
        </button>
        <button class="btn small" :class="{ primary: S.addTab === 'join' }" @click="tab('join')">
          <span v-html="icon('layers', 11)" /> 加入已有
        </button>
      </div>

      <template v-if="S.addTab === 'new'">
        <div class="field">
          <div id="add-project-kind-label" style="font-size: 11px; color: var(--tx-7); margin-bottom: 4px">建什么</div>
          <div class="row" role="group" aria-labelledby="add-project-kind-label" style="gap: 6px">
            <button class="btn small" :class="{ primary: S.addKind === 'proj' }" @click="kind('proj')">项目</button>
            <button class="btn small" :class="{ primary: S.addKind === 'ws' }" @click="kind('ws')">工作空间</button>
          </div>
        </div>

        <template v-if="S.addKind === 'proj'">
          <div class="field">
            <label for="project-name">项目名称</label>
            <input
              id="project-name"
              v-model="name"
              placeholder="例如：门禁与访客改造"
              :disabled="busy"
              :aria-invalid="!!nameError"
              :aria-describedby="nameError ? 'project-name-error' : undefined"
              @input="nameError = ''"
              @keyup.enter="submitNew"
            />
            <div v-if="nameError" id="project-name-error" class="small" role="alert" style="color:var(--err-2); margin-top: 4px">{{ nameError }}</div>
          </div>
          <div class="field">
            <label for="project-ws">归入工作空间</label>
            <select id="project-ws" v-model="ws" :disabled="busy">
              <option value="">不归入（独立项目）</option>
              <option v-for="w in wsOptions" :key="w.id" :value="w.id">{{ w.name }}</option>
            </select>
          </div>
          <label class="row" style="gap: 6px; align-items: center; font-size: var(--fz-sm); margin: 4px 0 8px">
            <input id="project-private" v-model="projPrivate" type="checkbox" :disabled="busy" />
            设为私有项目（仅工作空间成员可访问，非成员返回 403）
          </label>
          <div class="field">
            <label for="project-start">起步方式</label>
            <select id="project-start" v-model="start" :disabled="busy">
              <option value="blank">空白项目（先建，BRD 后面写）</option>
              <option value="brd">先写 BRD（建完直接打开编辑器）</option>
            </select>
          </div>
          <div class="field">
            <label for="repo-provider">绑定 Git 仓库（可选）</label>
            <select id="repo-provider" v-model="repoProvider" :disabled="busy">
              <option value="">不绑定</option>
              <option value="github">GitHub</option>
              <option value="gitlab">GitLab</option>
              <option value="gitee">Gitee</option>
            </select>
          </div>
          <template v-if="repoProvider">
            <div class="field">
              <label for="repo-repo">{{ repoReadOnly ? 'Gitee 公开仓库' : '仓库（owner/repo 或 GitLab 项目路径）' }}</label>
              <input id="repo-repo" v-model="repoRepo" :disabled="busy" :placeholder="repoReadOnly ? 'https://gitee.com/acme/orders.git' : '例如：acme/orders 或 group/orders'" />
            </div>
            <div class="row" style="gap: 8px">
              <div class="field" style="flex: 1">
                <label for="repo-branch">默认分支</label>
                <input id="repo-branch" v-model="repoBranch" :disabled="busy" :placeholder="repoReadOnly ? '留空使用仓库默认分支' : 'main'" />
              </div>
              <div class="field" style="flex: 1">
                <label for="repo-cred">访问凭据</label>
                <select id="repo-cred" v-model="repoCred" :disabled="busy">
                  <option value="">选择凭据</option>
                  <option v-for="c in providerCreds" :key="c.id" :value="c.id">{{ c.mask }}</option>
                </select>
              </div>
            </div>
            <!-- 勾选即在工作流里把提交落到交付分支（i3/<unit>/<commit>），打 tag 后自动开评审。 -->
            <p v-if="repoReadOnly" class="small muted">Gitee 支持公开仓库读取。任务分支提交和手动评审由部署端授权。</p>
            <label v-else class="row" style="gap: 6px; align-items: center; font-size: var(--fz-sm); margin-top: 6px">
              <input id="repo-auto-pr" v-model="repoAutoPr" type="checkbox" :disabled="busy" data-testid="repo-auto-pr" />
              交付后自动提交评审（提交落到 i3/&lt;unit&gt;/&lt;commit&gt; 交付分支）
            </label>
            <div class="msub" v-if="!providerCreds.length" style="color:var(--warn-2); margin-top: 4px">
              还没有 {{ repoProvider }} 凭据。先到「平台模块 · 配置」里加一把，再回来绑定。
              <button class="btn small" style="margin-left: 6px" @click="goConfig">去配置</button>
            </div>
          </template>
          <div class="msub" v-if="!canCreate" style="color:var(--warn-2); margin-top: 4px">
            工作台会话准备中。
          </div>
          <div class="mfoot">
            <button class="btn" :disabled="busy" @click="close">取消</button>
            <button class="btn primary" :disabled="busy || !canCreate" :title="canCreate ? '' : '工作台会话准备中'" @click="submitNew">创建项目</button>
          </div>
        </template>

        <template v-else>
          <div class="field">
            <label for="workspace-name">工作空间名称</label>
            <input id="workspace-name" v-model="name" placeholder="例如：星河湾" @keyup.enter="submitNew" />
          </div>
          <div class="field">
            <label for="workspace-use">用途</label>
            <select id="workspace-use" v-model="use">
              <option value="team">按团队归集</option>
              <option value="org">按客户 / 园区归集</option>
            </select>
          </div>
          <label class="row" style="gap: 6px; align-items: center; font-size: var(--fz-sm); margin: 4px 0 8px">
            <input id="workspace-private" v-model="wsPrivate" type="checkbox" :disabled="busy" />
            私有工作空间（仅成员可访问空间与空间内项目；创建时自动将当前角色加为管理员）
          </label>
          <div class="msub" style="margin-top: 0">团队工作空间统一管理成员（人与 Agent）、在跑状态、待办 Issue 与最近发布；BRD 与交付单元仍挂在项目上。</div>
          <div class="msub" v-if="!canCreate" style="color:var(--warn-2); margin-top: 4px">
            工作台会话准备中。
          </div>
          <div class="mfoot">
            <button class="btn" @click="close">取消</button>
            <button class="btn primary" :disabled="busy || !canCreate" :title="canCreate ? '' : '工作台会话准备中'" @click="submitNew">创建工作空间</button>
          </div>
        </template>
      </template>

      <template v-else>
        <div class="msub" style="margin: 0 0 10px">加入不等于复制：项目还在原处、还是原来的人在管，只是出现在你的侧栏。</div>
        <div class="small" style="color: var(--tx-4); margin-bottom: 4px">可加入的项目</div>
        <div v-if="!catalogProjects.length" class="small muted" style="padding: 6px 0">没有可加入的项目（候选目录未配置）。</div>
        <div v-for="c in catalogProjects" :key="c.id" class="row" style="padding: 7px 0; border-bottom: 1px solid var(--line-e); gap: 8px; align-items: flex-start">
          <div style="flex: 1; min-width: 0">
            <div class="small"><b>{{ c.name }}</b></div>
            <div class="small muted">{{ c.ws }} · {{ c.owner }} · {{ c.members }} 人 · {{ c.note }}</div>
          </div>
          <span v-if="joinedProjects.has(c.id)" class="tag t-ok" style="font-size: 9px">已在侧栏</span>
          <button v-else class="btn small" :disabled="busy" @click="joinP(c.id)">加入</button>
        </div>
        <div class="small" style="color: var(--tx-4); margin: 12px 0 4px">可加入的工作空间</div>
        <div v-if="!catalogSpaces.length" class="small muted" style="padding: 6px 0">没有可加入的工作空间（候选目录未配置）。</div>
        <div v-for="c in catalogSpaces" :key="c.id" class="row" style="padding: 7px 0; border-bottom: 1px solid var(--line-e); gap: 8px; align-items: flex-start">
          <div style="flex: 1; min-width: 0">
            <div class="small"><b>{{ c.name }}</b></div>
            <div class="small muted">{{ c.projects }} 个项目 · {{ c.note }}</div>
          </div>
          <span v-if="joinedSpaces.has(c.name)" class="tag t-ok" style="font-size: 9px">已加入</span>
          <button v-else class="btn small" :disabled="busy" @click="joinW(c.id)">加入</button>
        </div>
        <div class="mfoot">
          <button v-if="canCreate && demoCount" class="btn small" :disabled="busy" @click="purgeDemo">清理演示数据（{{ demoCount }}）</button>
          <button class="btn" @click="close">关闭</button>
        </div>
      </template>
    </div>
  </div>
</template>
