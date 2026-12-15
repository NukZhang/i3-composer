<script setup>
import { computed, ref } from 'vue';
import PageHeader from '../components/PageHeader.vue';
import LiveJobsPanel from '../components/LiveJobsPanel.vue';
import { S, myTodo, unitById, projectTitle, todoKindOfItem } from '../store.js';
import { icon } from '../icons.js';

const tabs = [
  ['todo', '我的待办'],
  ['mine', '我发起的'],
];

// 权限与演示数据的说明默认收起：它是口径，不是待办。展开后原文一字不改，
// 长权限列表按词换行，不能为了「一行摘要」把内容裁掉。
const noteOpen = ref(false);

const list = computed(() => {
  if (S.homeTab === 'mine') return S.inbox.filter((x) => x.by === S.role);
  return myTodo.value;
});

const head = computed(() => (S.units.find((u) => u.id === S.pbcId) || {}).head || '—');
const tags = computed(() => S.units.filter((u) => u.proj === S.projId).flatMap((u) => u.tags || []));

function openItem(item) {
  const unit = unitById(item.pbc);
  if (unit) S.projId = unit.proj;
  S.pbcId = item.pbc;
  S.itemId = item.id;
  S.view = 'item';
}
function unitName(id) {
  const u = unitById(id);
  return u ? u.name : id;
}

// 待办来源说明（Gitee #IL2RJ4）：缺陷修复、仓库 Issue、无人认领各有各的说法，
// 让人一眼看出「这条为什么在我这里」；没有特别来历的行不挂标签。
const TODO_KIND = {
  defect: { text: '缺陷修复', cls: 't-warn' },
  issue: { text: '仓库 Issue', cls: 't-info' },
  assignee: { text: '指派给我', cls: 't-info' },
  unowned: { text: '无人认领', cls: 't-gray' },
};
function todoKind(item) {
  return TODO_KIND[todoKindOfItem(item)] || null;
}
// 来源链接：来自仓库 issue 的待办能点回仓库；本机的没有链接。
function sourceHref(item) {
  const url = item && item.source && item.source.url;
  return /^https?:\/\//i.test(url || '') ? url : '';
}
</script>

<template>
  <PageHeader
    :title="'工作台 · ' + (S.roleName || S.role)"
    :sub="'我的待办 ' + myTodo.length + ' 条'"
  />

  <section class="home-note">
    <!-- 可展开的提示交给行首箭头：小锁在 12px 下只是个方块，又和行尾箭头隔着一整行空档，
         读起来不像能点。箭头紧挨标签，收起指右、展开指下。 -->
    <button
      type="button"
      class="home-note-sum"
      :aria-expanded="noteOpen"
      aria-controls="home-note-body"
      @click="noteOpen = !noteOpen"
    >
      <span class="home-note-chev" :class="{ open: noteOpen }" v-html="icon('chev', 12)" aria-hidden="true" />
      <span>权限与演示数据说明</span>
    </button>
    <div v-show="noteOpen" id="home-note-body" class="home-note-body">
      <div class="perm-note">
        <span v-html="icon('lock', 12)" aria-hidden="true" />
        <span><b>权限口径：</b>你能做 {{ (S.acts || []).filter((a) => a !== 'view').join(' / ') || '—' }}；X 团队是 {{ S.agents.length }} 名专业 worker，产出物仍需人确认</span>
      </div>
      <div class="perm-note">
        <span v-html="icon('refresh', 12)" aria-hidden="true" />
        <span>
          <b>演示数据说明：</b>启动时写入的历史由种子生成（actor 标为 <span class="mono">seed</span>），
          用来让页面有东西可看；<b>它不是真发生过的工作</b>。
          真跑出来的记录 actor 是 <span class="mono">x-fe / x-qa / x-ops / SA</span> 这些角色，
          测试条数是 <span class="mono">go test</span> 的真实输出，digest 是构建产物的内容摘要。
        </span>
      </div>
    </div>
  </section>

  <div class="home-tabs">
    <div
      v-for="t in tabs"
      :key="t[0]"
      class="home-tab"
      :class="{ on: S.homeTab === t[0] }"
      @click="S.homeTab = t[0]"
    >{{ t[1] }}</div>
  </div>

  <div v-if="!list.length" class="card">
    <div class="empty">这里暂时没有任务。</div>
  </div>
  <div v-else class="card">
    <div v-for="x in list" :key="x.pbc + '/' + x.id" class="task" @click="openItem(x)">
      <div class="ti" v-html="icon('box', 12)" />
      <div class="tt">
        <b>{{ x.t }}</b>
        <span>
          {{ x.id }} · {{ unitName(x.pbc) }} · {{ x.kind }}{{ x.by ? ' · 由 ' + x.by + ' 提' : '' }}
          <!-- 来源与归口（Gitee #IL2RJ4）：不新开页面，就在这里标出这条从哪来。 -->
          <template v-if="todoKind(x) || sourceHref(x) || x.todo?.note">
            <span v-if="todoKind(x)" class="tag" :class="todoKind(x).cls" style="font-size: 9px; margin-left: 6px">{{ todoKind(x).text }}</span>
            <a
              v-if="sourceHref(x)"
              class="todo-src-link"
              :href="sourceHref(x)"
              target="_blank"
              rel="noopener noreferrer"
              data-testid="todo-source-link"
              @click.stop
            >#{{ x.source.number }} 在仓库</a>
            <span v-if="x.todo?.note" class="small muted" style="margin-left: 6px">{{ x.todo.note }}</span>
          </template>
        </span>
      </div>
      <span class="due">{{ x.at || '—' }}</span>
    </div>
  </div>

  <div class="grid2">
    <div class="card">
      <div class="ch">
        <span v-html="icon('git')" /><h3>项目进度</h3><span class="spacer" /><span class="small muted">{{ projectTitle() }}</span>
      </div>
      <div class="tree-box">
        <div class="tree-line"><span class="k">BRD</span><span class="v">{{ (S.brd && S.brd.v) || '—' }} · 草稿 {{ S.brd ? (S.brd.versions || []).filter((v) => v.st === 'draft').length : 0 }} 项</span></div>
        <div class="tree-line"><span class="k">交付单元</span><span class="v">{{ S.units.length }} 个 · 当前 HEAD {{ head }}</span></div>
        <div class="tree-line"><span class="k">交付</span><span class="v">{{ tags.join(' / ') || '—' }}</span></div>
        <div class="tree-line"><span class="k">账本</span><span class="v">seq {{ (S.state && S.state.seq) || 0 }} 条事实</span></div>
      </div>
    </div>
    <LiveJobsPanel />
  </div>
</template>

<style scoped>
/* 说明区以前是两段常驻 12px 灰字，占了全页最大的一块连续文字，压过真正的待办与进度。
   现在收成一行摘要 + 展开按钮：默认收起，原文一字不删。 */
.home-note{border:1px dashed var(--line-i);border-radius:8px;background:var(--bg-note);margin-bottom:11px}
.home-note-sum{display:flex;align-items:center;gap:6px;width:100%;padding:6px 11px;border:0;background:transparent;
  color:var(--tx-6);font-size:11.5px;text-align:left;cursor:pointer;border-radius:8px}
.home-note-sum:hover{color:var(--tx-3);background:var(--bg-hover3)}
.home-note-sum:focus-visible{outline:2px solid var(--accent);outline-offset:-2px}
/* 箭头就在标签左侧，收起指右、展开指下；它属于按钮本身的可点区域。 */
.home-note-chev{display:flex;align-items:center;flex:0 0 auto;transition:transform .15s}
.home-note-chev.open{transform:rotate(90deg)}
.home-note-body{padding:0 11px 1px}
/* 展开后权限清单很长，按词换行、不横向溢出；单条 perm-note 自己去掉下边距，由容器统一留白。 */
.home-note-body .perm-note{margin-bottom:9px;align-items:flex-start;overflow-wrap:anywhere}
.home-note-body .perm-note span{min-width:0;overflow-wrap:anywhere}
/* 待办行里的来源链接（Gitee #IL2RJ4）：只用 token 上色，深浅两套都对。 */
.todo-src-link{color:var(--info);font-size:11px;margin-left:6px;text-decoration:none}
.todo-src-link:hover{text-decoration:underline}
</style>
