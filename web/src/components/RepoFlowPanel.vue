<script setup>
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import { icon } from '../icons.js';
import { S, refresh, toast } from '../store.js';
import { api } from '../api.js';

// 仓库与需求来源（005）：一张卡片回答四件事——
//   1. 这个仓库现在长什么样（项目现状，依据哪个提交）；
//   2. 要把仓库里的 issue 读进哪个交付单元；
//   3. 这次交付的评审（PR/MR）在哪、到哪一步了；
//   4. 评审没开成 / 合并了要如实说，不能把「关了没合」读成「合并了」。
//
// 父组件只传「仓库绑定」；现状、同步与评审都由这张卡片自己按项目/单元读，
// 因为它们各自还有现查与写入，摊在父组件里会让 ProjectsView 变成第二个账本读者。

const props = defineProps({
  repo: { type: Object, default: null },
  // 保留外部传入现状的能力（夹具或上层已算好时直接用），默认自己读。
  baseline: { type: Object, default: undefined },
  behind: { type: Boolean, default: null },
  checkedError: { type: String, default: '' },
  loading: Boolean,
  refreshing: Boolean,
  error: { type: String, default: '' },
});
const emit = defineEmits(['refresh']);

const own = ref(null);
const ownBehind = ref(null);
const ownCheckedError = ref('');
const ownError = ref('');
const ownLoading = ref(false);
const reloading = ref(false);

// 同一个单元选择同时服务「同步需求」和「发起评审」：两者都是对「这一单元」的操作，
// 拆成两个下拉会让用户以为它们是两件不相干的事。
const unit = ref('');

const syncResult = ref(null);
const syncing = ref(false);

const reviewStatus = ref(null);
const reviewError = ref('');
const reviewLoading = ref(false);
const reviewOpening = ref(false);
let reviewRead;

const PBC_UNITS = computed(() => (S.units || []).filter((u) => u.proj === S.projId && (u.kind || 'pbc') === 'pbc'));
const currentUnit = computed(() => PBC_UNITS.value.find((u) => u.id === unit.value) || null);
const currentTag = computed(() => (currentUnit.value && currentUnit.value.headTag) || '');
const canTag = computed(() => (S.acts || []).includes('tag'));
const canBacklog = computed(() => (S.acts || []).includes('backlog'));
const canPbc = computed(() => (S.acts || []).includes('pbc'));
const isGitee = computed(() => props.repo?.provider === 'gitee');
const review = computed(() => reviewStatus.value?.unit === unit.value ? reviewStatus.value.review : null);
const preparation = computed(() => reviewStatus.value?.unit === unit.value &&
  reviewStatus.value.tag === currentTag.value && reviewStatus.value.commit === currentUnit.value?.head
  ? reviewStatus.value.preparation : null);
const currentReviewRecorded = computed(() => !!review.value?.number && review.value.tag === currentTag.value);
const reviewBusy = computed(() => reviewLoading.value || reviewOpening.value);
const showReview = computed(() => !isGitee.value || !!preparation.value || !!review.value);
const canOpenReview = computed(() => !!currentTag.value && !reviewBusy.value && !currentReviewRecorded.value &&
  (props.repo?.autoPr || ['ready', 'existing'].includes(preparation.value?.state)));
const preparationText = {
  blocked: '交付分支待准备', unknown: '判不了交付分支状态', ready: '交付分支已就绪', existing: '平台已有本次交付的评审',
};

const shownBaseline = computed(() => (props.baseline !== undefined ? props.baseline : own.value));
const shownBehind = computed(() => (props.baseline !== undefined ? props.behind : ownBehind.value));
const shownCheckedError = computed(() => (props.baseline !== undefined ? props.checkedError : ownCheckedError.value));
const shownError = computed(() => props.error || ownError.value);

// 重绑已落账而新仓库读失败时，投影可能仍带着上一个绑定的结论；对不上就不显示。
const currentBaseline = computed(() => {
  const base = shownBaseline.value;
  const repo = props.repo;
  if (!repo || !base) return null;
  if ((base.provider && base.provider !== repo.provider) ||
      (base.repo && base.repo !== repo.repo) ||
      (repo.branch && base.branch && base.branch !== repo.branch)) return null;
  return base;
});
const branch = computed(() => props.repo?.branch || currentBaseline.value?.branch || '默认分支');
const stack = computed(() => currentBaseline.value?.stack);
const test = computed(() => currentBaseline.value?.test);
const testRan = computed(() => test.value?.result === 'pass' || test.value?.result === 'fail');

async function loadBaseline() {
  const id = S.projId;
  if (!id || props.baseline !== undefined) return;
  // 现状读取需要签发工作台会话，
  // 否则页面会把一个 403 当成「仓库读取失败」，看起来像仓库坏了。
  if (!canPbc.value) {
    own.value = null;
    ownError.value = '';
    return;
  }
  ownLoading.value = true;
  try {
    const j = await api.repoBaseline(id);
    if (id !== S.projId) return; // 切项目时旧请求可能晚到
    own.value = j.baseline || null;
    ownBehind.value = j.behind ?? null;
    ownCheckedError.value = j.checkedError || '';
    ownError.value = '';
  } catch (e) {
    if (id === S.projId) ownError.value = e.message;
  } finally {
    ownLoading.value = false;
  }
}

async function refreshBaseline() {
  if (!canPbc.value || reloading.value) return;
  reloading.value = true;
  try {
    const j = await api.refreshRepoBaseline(S.projId);
    toast('已重新读取：依据提交 ' + short(j.baseline && j.baseline.commit) + '（' + ((j.baseline && j.baseline.state) || '') + '）', 'ok');
    await loadBaseline();
    emit('refresh');
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    reloading.value = false;
  }
}

async function syncIssues() {
  if (isGitee.value || syncing.value || !unit.value) return;
  syncing.value = true;
  try {
    const j = await api.syncIssues(S.projId, unit.value);
    syncResult.value = j;
    const summary = '读到 ' + j.read + ' 条：新建 ' + j.created + '、更新 ' + j.updated + '、未变 ' + j.unchanged;
    toast(j.more ? summary + '（还有剩余，本轮只读到上限 ' + j.limit + ' 条）' : summary, 'ok');
    await refresh();
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    syncing.value = false;
  }
}

async function loadReview() {
  reviewRead?.abort();
  const id = unit.value;
  reviewError.value = '';
  if (!id || !canPbc.value || !props.repo) {
    reviewStatus.value = null;
    reviewLoading.value = false;
    return;
  }
  const read = new AbortController();
  reviewRead = read;
  reviewLoading.value = true;
  try {
    const status = await api.unitReview(id, read.signal);
    if (!read.signal.aborted) reviewStatus.value = status;
  } catch (e) {
    if (!read.signal.aborted) {
      // 上次读到的评审编号仍可用，分支核对结论则需要重新确认。
      const current = review.value;
      reviewStatus.value = current ? { ...reviewStatus.value, preparation: null,
        review: isGitee.value ? { ...current, state: 'unknown', merged: false, mergeable: null } : current } : null;
      reviewError.value = e.message;
    }
  } finally {
    if (!read.signal.aborted) reviewLoading.value = false;
  }
}

async function openReview() {
  if (!canOpenReview.value) return;
  const id = unit.value;
  const tag = currentTag.value;
  reviewOpening.value = true;
  try {
    await api.openReview(id, tag);
    toast('已记录评审 ' + tag, 'ok');
    emit('refresh');
  } catch (e) {
    toast(e.message, 'err');
  } finally {
    if (id === unit.value) await loadReview();
    reviewOpening.value = false;
  }
}

function short(v) {
  const s = String(v || '');
  return s.length > 8 ? s.slice(0, 8) : (s || '—');
}
function stateText(r) {
  if (!r) return '';
  if (r.failed && !r.number) return '评审未开成';
  if (r.state === 'merged') return '已合并';
  if (r.state === 'open') return '评审中';
  if (r.state === 'closed') return '评审未通过';
  if (r.state === 'unknown') return '判不了';
  return r.state || '';
}
function stateCls(r) {
  if (!r) return 't-gray';
  if (r.failed && !r.number) return 't-err';
  if (r.state === 'merged') return 't-ok';
  if (r.state === 'open') return 't-info';
  if (r.state === 'unknown') return 't-gray';
  return 't-err';
}
function pickUnit() {
  if (PBC_UNITS.value.some((u) => u.id === unit.value)) return;
  const cur = S.pbcId && PBC_UNITS.value.some((u) => u.id === S.pbcId) ? S.pbcId : (PBC_UNITS.value[0]?.id || '');
  if (cur !== unit.value) unit.value = cur;
}

watch(() => [S.projId, S.tick], () => {
  loadBaseline();
  pickUnit();
}, { immediate: true });
watch([unit, currentTag, canPbc, () => S.tick,
  () => props.repo?.repo, () => props.repo?.provider, () => props.repo?.branch,
  () => props.repo?.subdir, () => props.repo?.credentialId, () => props.repo?.autoPr], loadReview, { immediate: true });
onBeforeUnmount(() => reviewRead?.abort());
</script>

<template>
  <section v-if="repo" class="card repo-flow" aria-label="仓库与需求来源" data-testid="repo-flow-panel">
    <div class="ch repo-heading">
      <span aria-hidden="true" v-html="icon('git')" />
      <h3>仓库与需求来源</h3>
      <span class="spacer" />
      <button v-if="canPbc" type="button" class="btn small" :disabled="loading || refreshing || reloading" data-testid="repo-refresh-btn" @click="refreshBaseline">
        {{ refreshing || reloading ? '重新读取中…' : '重新读取' }}
      </button>
    </div>

    <p class="small muted repo-note" data-testid="repo-identity">
      {{ repo.provider }} · <span class="mono">{{ repo.repo }}</span> · <span class="mono">{{ branch }}</span>
      <span v-if="!isGitee && repo.autoPr" class="tag t-info" style="margin-left: 6px">交付后自动提交评审</span>
    </p>
    <p v-if="isGitee" class="small muted repo-note">Gitee 支持公开仓库读取。任务分支提交和手动评审由部署端授权。</p>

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
      <p v-if="shownBehind === true" class="repo-note repo-warn" role="status" data-testid="repo-behind">
        结论已落后，绑定分支有新提交。
      </p>
      <p v-else-if="shownCheckedError" class="repo-note repo-warn" role="status">
        判不了结论是否落后。{{ shownCheckedError }}
      </p>
    </div>
    <p v-else-if="shownCheckedError" class="small repo-note repo-warn" role="status">
      判不了仓库现状。{{ shownCheckedError }}
    </p>
    <p v-else-if="!shownError" class="small muted repo-note" role="status">
      <template v-if="!canPbc">工作台会话准备中。</template>
      <template v-else-if="loading || refreshing || ownLoading">正在读取仓库…</template>
      <template v-else>暂无现状结论。点击「重新读取」获取。</template>
    </p>
    <p v-if="shownError" class="small repo-note repo-error" role="alert">读取现状失败。{{ shownError }}</p>

    <!-- 从仓库同步需求（US2）：读一页 issue 建/并工作项，重复同步不重复建单。 -->
    <div v-if="!isGitee" class="repo-sync" data-testid="repo-sync">
      <div class="ch repo-heading">
        <span aria-hidden="true" v-html="icon('list')" /><h4>从仓库同步需求</h4><span class="spacer" />
      </div>
      <template v-if="PBC_UNITS.length">
        <div class="row wrap" style="gap: 8px; align-items: center">
          <label class="small muted" for="repo-sync-unit">读进单元</label>
          <select id="repo-sync-unit" v-model="unit" class="small" style="width: 160px" data-testid="repo-sync-unit">
            <option v-for="u in PBC_UNITS" :key="u.id" :value="u.id">{{ u.name }}（{{ u.id }}）</option>
          </select>
          <button type="button" class="btn small" :disabled="syncing || !canBacklog" data-testid="repo-sync-btn" @click="syncIssues">
            {{ syncing ? '同步中…' : '同步' }}
          </button>
          <span v-if="!canBacklog" class="small muted">工作台会话准备中</span>
        </div>
        <p v-if="syncResult" class="small muted repo-note" data-testid="repo-sync-result">
          读到 {{ syncResult.read }} 条（上限 {{ syncResult.limit }}）：新建 {{ syncResult.created }} · 更新 {{ syncResult.updated }} · 未变 {{ syncResult.unchanged }}<span v-if="syncResult.more"> · 还有剩余，本轮只读到上限</span>
          <span v-if="syncResult.checkedAt" class="muted"> · {{ syncResult.checkedAt }}</span>
        </p>
      </template>
      <p v-else class="small muted repo-note">这个项目还没有微服务 PBC 单元：issue 只能读进一个交付单元。</p>
    </div>

    <!-- 交付评审（US3）：编号链接 + 状态；关了没合就是「未通过」，开失败如实说「未开成」。 -->
    <div v-if="unit && showReview" class="unit-review" data-testid="unit-review">
      <div class="ch repo-heading">
        <span aria-hidden="true" v-html="icon('git')" /><h4>交付评审</h4><span class="spacer" />
        <button v-if="canTag && !currentReviewRecorded" type="button" class="btn small" :disabled="!canOpenReview" data-testid="review-open-btn" @click="openReview">
          {{ preparation?.state === 'existing' ? '登记已有评审' : '发起评审' }}{{ currentTag ? ' ' + currentTag : '' }}
        </button>
        <button v-if="canPbc" type="button" class="btn small" :disabled="reviewBusy" data-testid="review-refresh-btn" @click="loadReview">刷新状态</button>
      </div>
      <p v-if="!isGitee && !currentTag && canTag" class="small muted repo-note">还没有 tag：先在构建页打 tag，再发起评审。</p>
      <div v-if="preparation" class="small repo-note review-preparation" data-testid="review-preparation" role="status">
        <strong>{{ preparationText[preparation.state] }}</strong>
        <span v-if="preparation.reason"> · {{ preparation.reason }}</span>
        <p v-if="isGitee && preparation.state === 'blocked'">请核对 <code>{{ preparation.head }}</code> 的任务分支提交回执，再刷新状态。</p>
        <p v-else-if="preparation.state === 'blocked' && preparation.base && preparation.base !== preparation.head && preparation.codeVersion">
          自动评审已关闭。请在绑定仓库从 <code>{{ preparation.base }}</code> 创建或更新 <code>{{ preparation.head }}</code>，
          将 tag <code>{{ currentTag }}</code> 锁定的源码放到
          <code v-if="preparation.subdir">{{ preparation.subdir }}/</code><template v-else>仓库根目录</template>，
          保留文件的相对路径。提交并推送该分支后，点击「刷新状态」。
          <a :href="api.stateURL(unit)" target="_blank" rel="noopener noreferrer">查看源码版本（JSON）</a>
          中的 <code>versions.code</code>，取版本 <code>{{ preparation.codeVersion }}</code> 的 <code>files</code>。
        </p>
        <p v-else-if="preparation.state === 'unknown'">请稍后点击「刷新状态」。</p>
        <p v-else-if="preparation.state === 'ready'">
          <code>{{ preparation.head }}</code> → <code>{{ preparation.base }}</code>
        </p>
      </div>

      <div v-if="review" class="small repo-note">
        <span class="tag" :class="stateCls(review)" data-testid="review-state">{{ stateText(review) }}</span>
        <a v-if="review.url" :href="review.url" target="_blank" rel="noopener noreferrer" class="mono" style="margin-left: 8px" data-testid="review-number">
          {{ review.number ? '#' + review.number : '评审' }}
        </a>
        <span v-else-if="review.number" class="mono" style="margin-left: 8px">#{{ review.number }}</span>
        <span v-if="review.number && review.tag && review.tag !== currentTag" class="muted"> · {{ review.tag }} 的评审</span>
        <div v-if="review.failed && !review.number" class="repo-error" data-testid="review-failed">评审未开成：{{ review.failed }}</div>
        <div class="small muted" style="margin-top: 4px">
          <template v-if="review.head"><span class="mono">{{ review.head }}</span> → <span class="mono">{{ review.base || '默认分支' }}</span></template>
          <span v-if="review.headSha" class="muted"> · 源提交 <code :title="review.headSha">{{ short(review.headSha) }}</code></span>
          <span v-if="isGitee && review.state === 'open'" class="muted">
            · {{ review.mergeable == null ? '可合并性判不了' : review.mergeable ? '平台报告可合并' : '平台报告不可合并' }}
          </span>
          <span v-if="review.merged" class="muted"> · 已合并</span>
          <span v-if="reviewStatus.checkedAt" class="muted"> · 核对于 {{ reviewStatus.checkedAt }}</span>
        </div>
      </div>
      <p v-else-if="!reviewError && !preparation" class="small muted repo-note" role="status">
        {{ reviewBusy ? '正在读取评审…' : '这个单元还没有评审记录。' }}
      </p>
      <p v-if="reviewError" class="small repo-note repo-error" role="alert">读取评审失败。{{ reviewError }}</p>
      <p v-if="review && reviewStatus.checkedError" class="small repo-note repo-warn" role="status">判不了平台上的最新状态。{{ reviewStatus.checkedError }}</p>
    </div>
  </section>
</template>

<style scoped>
.repo-flow { overflow-wrap: anywhere; }
.repo-heading { flex-wrap: wrap; }
.repo-heading button { flex: none; }
.repo-note { margin: 0; }
.review-preparation { margin-bottom: 8px; }
.review-preparation p { margin: 4px 0 0; }
.repo-baseline, .repo-error { margin-top: 8px; }
.repo-baseline > .repo-note:not(:first-child) { margin-top: 6px; }
.repo-sync, .unit-review { margin-top: 12px; border-top: 1px solid var(--line-e); padding-top: 10px; }
.repo-details {
  display: grid;
  grid-template-columns: max-content minmax(0, 1fr);
  gap: 4px 12px;
  margin: 0;
  line-height: 1.5;
}
.repo-details dt { color: var(--tx-7); }
.repo-details dd { margin: 0; }
.repo-warn { color:var(--warn-2); }
.repo-error { color:var(--err-2); }
</style>
