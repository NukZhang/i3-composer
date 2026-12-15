<script setup>
import { computed } from 'vue';
import EvalWorkbench from '../components/EvalWorkbench.vue';
import KbAccuracy from '../components/KbAccuracy.vue';
import { S, toast, refresh } from '../store.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import { evCur, evPct, evRate, nodeType, flowStats, toolWiring } from '../derive.js';
import {
  agentConversationHref,
  canStartAgentConversation,
  currentTaskFields,
  productAgentCurrentTask,
} from '../agentFactory.js';

const can = (a) => (S.acts || []).includes(a);
const STAGES = ['方案', '原型', '构建', '验证', '发布'];
const TABS = ['方案 · Agent 定义', '原型 · 用真实任务试跑', '构建 · 编排摘要', '验证 · 评测集', '发布 · 版本线'];

const a = computed(() => S.agents.find((x) => x.id === S.agentId) || S.agents[0] || null);
const tab = computed(() => String(S.agTab || '0'));
const cur = computed(() => evCur(a.value));
const traffic = computed(() => a.value?.traffic || {});
const stats = computed(() => flowStats(a.value && a.value.flow));
const wiring = computed(() => toolWiring(a.value));
// 当前任务（Gitee #IL2RJ3）：Agent 详情页与工厂卡片用同一份判据——单元 + 五阶段进度，
// 工作项一格没有可比对的证据就写「判不了」。
const currentUnit = computed(() => (S.units || []).find((x) => x.agentId === (a.value && a.value.id)) || null);
const currentTask = computed(() => currentTaskFields(productAgentCurrentTask(a.value, currentUnit.value)));
const canConverse = computed(() => canStartAgentConversation(a.value));
const conversationHref = computed(() => agentConversationHref(a.value && a.value.id));

// 去编排页：这个 Agent 挂在哪个交付单元上，就去那个单元的「Agent 编排」tab。
function goStudio() {
  const u = (S.units || []).find((x) => x.agentId === (a.value && a.value.id));
  if (!u) {
    toast('这个 Agent 还没挂到交付单元上', 'warn');
    return;
  }
  S.pbcId = u.id;
  S.bpTab = 'agentdef';
  S.view = 'build';
}

async function publish() {
  try {
    const j = await api.agentPublish(a.value.id);
    toast('评测通过，已注册 v' + j.ver, 'ok');
  } catch (e) {
    toast(e.message, 'err');
  }
  await refresh();
}
function stageMark(s) {
  return s === 'done' ? '✓' : s === 'doing' ? '●' : '○';
}
function stageColor(s) {
  return s === 'done' ? 'var(--ok)' : s === 'doing' ? 'var(--warn)' : 'var(--tx-12)';
}
</script>

<template>
  <div v-if="!a" class="card"><div class="empty">还没有 Agent 定义。</div></div>
  <template v-else>
    <div class="crumb"><a @click="S.view = 'workers'">Agent 工厂</a>&nbsp;/&nbsp;{{ a.n }}</div>
    <div class="ph">
      <div>
        <h1>{{ a.n }} <span class="tag t-purple" style="vertical-align: 4px">{{ a.role }}</span></h1>
        <div class="sub">v{{ a.ver }} · Dapr actor <code style="color: var(--info)">agent/{{ a.id }}</code> · 模型 {{ a.model }}</div>
        <!-- 当前任务（Gitee #IL2RJ3）：单元 · 工作项 · 阶段三段，读不到的格子写「判不了」。 -->
        <div class="row wrap av-current-task" data-testid="agent-current-task">
          <span class="small muted">当前任务</span>
          <span class="tag t-gray" :title="currentTask.unit">{{ currentTask.unit }}</span>
          <span class="tag t-warn">工作项 {{ currentTask.story }}</span>
          <span class="tag t-info">{{ currentTask.stage }}</span>
        </div>
      </div>
      <div class="spacer" />
      <!-- 对话入口（Gitee #IL2RJ3）：和工厂卡片同一个链接，会话归到这位 Agent 名下。 -->
      <a v-if="canConverse" class="btn small ghost" :href="conversationHref"
        data-testid="agent-converse-btn" :title="'和新开的 ' + (a.n || a.id) + ' 会话说话'">对话</a>
      <button class="btn small" @click="toast('试跑要接执行器（DSH），本服务只接收结果', 'warn')"><span v-html="icon('play', 11)" /> 试跑</button>
      <button class="btn small primary" :disabled="!can('tag')" :title="can('tag') ? '' : '工作台会话准备中'" @click="publish"><span v-html="icon('cloud', 11)" /> 发布新版本</button>
    </div>

    <div class="ptabs">
      <div v-for="(n, i) in STAGES" :key="n" class="ptab" :class="{ on: tab === String(i) }" @click="S.agTab = String(i)">
        <span :style="{ color: stageColor(a.st[i]) }">{{ stageMark(a.st[i]) }}</span> {{ n }}
      </div>
      <div class="spacer" />
      <span class="small muted">当前 {{ a.task }}</span>
    </div>

    <template v-if="tab === '0'">
      <div class="card">
        <div class="ch"><span v-html="icon('doc')" /><h3>方案 · Agent 定义</h3><span class="spacer" /><span class="small muted">改这个是新版本，不是热更新</span></div>
        <div class="small muted" style="margin-bottom: 6px">系统提示词</div>
        <div class="pv" style="border: 1px solid var(--line-1); border-radius: 8px; padding: 11px 14px; font-size: 12px; line-height: 1.85">{{ a.prompt }}</div>
        <div class="small muted" style="margin: 11px 0 6px">工具白名单（超出即拒，不做「灵活处理」）</div>
        <div class="row wrap" style="gap: 5px"><span v-for="t in a.tools" :key="t" class="achip"><b>{{ t }}</b></span></div>
        <div class="small muted" style="margin-top: 9px">边界：不能提交版本、不能发布、不能改别人的制品。产出必须进对应人类角色的待确认。</div>
      </div>
    </template>

    <template v-else-if="tab === '1'">
      <div class="card">
        <div class="ch"><span v-html="icon('layout')" /><h3>原型 · 用真实任务试跑</h3><span class="spacer" /><span class="small muted">不写代码，只看它怎么接活</span></div>
        <div class="chatbox">
          <div class="msg user"><div class="who">调度器</div><div class="bub">领到 {{ (S.inbox.find((x) => x.pbc === S.pbcId) || {}).t || '一条真实任务' }}，请按 AT 执行。</div></div>
          <div class="msg bot"><div class="who">{{ a.n }}</div><div class="bub">{{ (a.cases && a.cases[0] && a.cases[0].out) || '（本轮没有产出）' }}</div></div>
        </div>
      </div>
    </template>

    <template v-else-if="tab === '2'">
      <div class="card">
        <div class="ch"><span v-html="icon('cpu')" /><h3>构建 · 编排摘要</h3><span class="spacer" />
          <span class="mono small" style="color: var(--info)">digest {{ a.digest }}</span>
          <button class="btn small" style="margin-left: 8px" @click="goStudio"><span v-html="icon('git', 11)" /> 去编排页</button>
        </div>
        <div class="tree-box" style="font-size: 11px">
          <div class="tree-line"><span class="k">flow</span><span class="v">{{ stats.nodes }} 节点 · {{ stats.edges }} 条边</span></div>
          <div class="tree-line"><span class="k">llm</span><span class="v">{{ stats.llm }} 个模型节点</span></div>
          <div class="tree-line"><span class="k">tools</span><span class="v">{{ (a.tools || []).join(' · ') }}</span></div>
          <div class="tree-line"><span class="k">actor</span><span class="v">agent-{{ a.id }}　（一个 Agent 一个 actor，同一时刻只跑一轮）</span></div>
          <div class="tree-line"><span class="k">harness</span><span class="v">dsh · session 续跑，超时 900s</span></div>
          <div class="tree-line"><span class="k">workflow</span><span class="v">agent-lifecycle（方案→原型→构建→验证→发布）</span></div>
        </div>
      </div>
      <div class="card">
        <div class="ch"><span v-html="icon('layers')" /><h3>节点一览</h3><span class="spacer" /><span class="small muted">编排的骨架；细节去编排页改</span></div>
        <div class="row wrap" style="gap: 5px">
          <span v-for="n in (a.flow && a.flow.nodes) || []" :key="n.id" class="achip">
            <b :style="{ color: nodeType(n.t).col }">{{ n.n }}</b>
            <span style="color: var(--tx-11); margin-left: 5px">{{ nodeType(n.t).n }}</span>
          </span>
        </div>
        <div class="small muted" style="margin-top: 9px">构建产物不是一个进程，是一份编排 + 一个 actor 类型。改节点、改提示词、改工具都会换 digest。</div>
      </div>
      <div class="card">
        <div class="ch"><span v-html="icon('lock')" /><h3>工具权限</h3><span class="spacer" /><span class="small muted">白名单之外一律拒绝</span></div>
        <table class="tb">
          <thead><tr><th style="width: 150px">工具</th><th>用在哪</th></tr></thead>
          <tbody>
            <tr v-for="u in wiring" :key="u.tool">
              <td class="mono small" style="color: var(--info)">{{ u.tool }}</td>
              <td class="small muted">
                <span v-if="u.wired">接到 {{ u.nodes.join(' / ') }}</span>
                <span v-else style="color:var(--warn-2)">白名单给了，流程里没接线</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>

    <template v-else-if="tab === '3'">
      <EvalWorkbench :agent="a" />
      <KbAccuracy :agent="a" :kb="a && a.kb" />
    </template>

    <template v-else>
      <div class="card">
        <div class="ch"><span v-html="icon('tag')" /><h3>发布 · 版本线</h3></div>
        <div class="tree-box">
          <div class="tree-line">
            <span class="k">v{{ a.ver }}</span>
            <span class="v">当前 · 评测 {{ a.eval[0] }}/{{ a.eval[1] }}</span>
          </div>
          <div class="tree-line">
            <span class="k">注册状态</span>
            <span class="v">
              <template v-if="traffic.candidate">
                已注册 agent/{{ a.id }} · v{{ traffic.candidate.version || '—' }} · 灰度档位 {{ traffic.percent }}%
                <template v-if="!a.invokeEnabled">（业务入口未启用）</template>
                <template v-else-if="!traffic.candidate.runnable">（缺少可执行发布版本）</template>
                <template v-else>（invoke 按会话分流）</template>
              </template>
              <template v-else-if="traffic.previous">已注册 agent/{{ a.id }} · v{{ traffic.previous.version }} 承接全部调用<template v-if="!a.invokeEnabled">（业务入口未启用）</template></template>
              <template v-else>未发布</template>
            </span>
          </div>
          <div v-if="traffic.candidate" class="tree-line">
            <span class="k">上一发布版本</span>
            <span class="v">{{ traffic.previous ? 'v' + traffic.previous.version : '无可执行旧版，未命中由调用方兜底' }}</span>
          </div>
          <div v-if="a.rollbackTo" class="tree-line"><span class="k">回滚</span><span class="v">已回滚到 v{{ a.rollbackTo }}</span></div>
        </div>
        <div class="small muted" style="margin-top: 9px">分流版本、档位和选择结果随调用记到账本。</div>
      </div>
    </template>
  </template>
</template>
