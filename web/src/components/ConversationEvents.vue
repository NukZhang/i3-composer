<script setup>
import { getCurrentInstance } from 'vue';
import { md2html } from '../md.js';
import { icon } from '../icons.js';
import { systemSpeakerLabel } from '../sessionEvents.js';

const props = defineProps({
  events: { type: Array, required: true },
  sessionId: { type: String, default: '' },
  projectId: { type: String, default: '' },
  // 会话当事人的显示名（Gitee #IL2RJ3）：与具体 Agent 对话时不再一律写 SuperAgent。
  agentLabel: { type: String, default: 'SuperAgent' },
});

const emit = defineEmits(['navigate', 'open-attachment']);
const instance = getCurrentInstance();

const stateLabels = {
  queued: '已入队',
  claimed: '已开始处理',
  steered: '原轮已消费',
  completed: '成功',
  succeeded: '成功',
  ok: '成功',
  failed: '失败',
  error: '失败',
  requested: '待拍板',
  waiting: '待拍板',
  resolved: '已拍板',
  approved: '已批准',
  rejected: '已驳回',
  running: '执行中',
};

const toolLabels = {
  list_projects: '读取项目列表',
  get_project: '读取项目概览',
  get_project_overview: '读取项目概览',
  list_units: '读取交付单元',
  get_unit_state: '读取单元状态',
  list_items: '读取工作项列表',
  get_item: '读取工作项详情',
  create_item: '新建工作项',
  create_task: '新建 Backlog 任务',
  create_workspace: '新建工作空间',
  create_project: '新建项目',
  create_unit: '新建交付单元',
  run_item: '触发工作项流水线',
  get_brd: '读取项目 BRD',
  save_brd: '保存项目 BRD',
  get_artifact: '读取交付制品',
  save_artifact: '保存交付制品',
  list_decisions: '查询待拍板清单',
  request_decision: '发起 L2 拍板确认',
  list_rules: '查询项目规则',
  navigate: '工作台页面跳转',
  tag_unit: '单元打 Tag',
  create_release: '创建发布批次',
  // 四个「人的确认闸门」（Gitee #IL41ZO）：事件流里显示人话而不是裸工具名。
  confirm_brd: '提请确认 BRD',
  accept_artifact: '提请接受制品',
  lock_backlog_inputs: '提请锁定 Backlog 输入',
  propose_release: '提请发起发布',
  propose_start_item_run: '提请启动工作项执行',
  propose_decide_check: '提请记录验收结论',
  propose_tag_unit: '提请给单元打 Tag',
  start_story_batch: '提请批量并行启动',
  generate_backlog: '发起 Backlog 生成',
  get_backlog_generation: '查询 Backlog 生成进度',
  confirm_backlog_generation: '确认/拒绝 Backlog 草稿',
  materialize_backlog_items: '按已确认草稿生成工作项',
  answer_backlog_conflict: '答复 Backlog 待确认项',
  review_item: 'AI 代码评审',
  save_artifact_draft: '保存制品草稿',
  add_item_note: '追加批注',
  update_item_inputs: '更新工作项输入',
  trigger_item_ai_step: '触发单步 AI 辅助',
};

const artifactLabels = {
  brd: '项目 BRD',
  prd: 'PRD 需求文档',
  ad: 'AD 架构设计',
  at: 'AT 验收用例',
  backlog: 'Backlog 任务拆解',
};

const EVIDENCE_TYPES = new Set(['tool', 'artifact', 'decision', 'decision_result', 'navigation', 'evidence']);

function isEvidenceEvent(event) {
  return !!event && EVIDENCE_TYPES.has(event.type);
}

function evidenceKind(event) {
  if (event.type === 'evidence') return event.data?.kind || 'tool';
  return event.type;
}

function formatTime(at) {
  if (!at) return '';
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return String(at).slice(11, 16) || '';
  return String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0');
}

function parseMaybeJSON(val) {
  if (!val) return null;
  if (typeof val === 'object') return val;
  if (typeof val === 'string' && val.trim().startsWith('{')) {
    try {
      return JSON.parse(val);
    } catch {
      return null;
    }
  }
  return null;
}

function extractNavTarget(event) {
  const data = event?.data || {};
  const nested = parseMaybeJSON(event?.navTarget) || parseMaybeJSON(data.navTarget) || {};
  const target = {
    view: nested.view || data.view || data.navView || '',
    projectId: nested.projectId || nested.project || data.projectId || data.project || '',
    unitId: nested.unitId || nested.unit || data.unitId || data.unit || '',
    itemId: nested.itemId || nested.item || data.itemId || data.item || '',
    artifact: nested.artifact || data.artifact || '',
    href: nested.href || data.href || '',
  };
  const hasAny = Object.values(target).some((v) => typeof v === 'string' && v.trim() !== '');
  return hasAny ? target : null;
}

function navButtonLabel(target) {
  if (!target) return '在工作台打开 →';
  if (target.itemId) return '查看工作项 →';
  if (target.artifact) return '打开制品 →';
  if (target.view === 'projects') return target.projectId ? '查看项目 →' : '前往项目列表 →';
  if (target.view === 'release' || target.view === 'orch') return '前往发布编排 →';
  if (target.view === 'rules') return '查看规则库 →';
  return '在工作台打开 →';
}

function evidenceIcon(event) {
  const kind = evidenceKind(event);
  if (kind === 'artifact') return 'doc';
  if (kind === 'navigation') return 'layers';
  if (kind === 'decision' || kind === 'decision_result') return 'check';
  return 'cpu';
}

function evidenceTitle(event) {
  const kind = evidenceKind(event);
  const data = event.data || {};
  if (kind === 'tool') {
    const raw = data.name || data.tool || '工具调用';
    return toolLabels[raw] ? `${toolLabels[raw]}` : `工具 · ${raw}`;
  }
  if (kind === 'artifact') {
    const art = String(data.kind || data.artifact || '').toLowerCase();
    return artifactLabels[art] ? `制品 · ${artifactLabels[art]}` : `制品 · ${data.kind || '文档'}`;
  }
  if (kind === 'navigation') {
    return data.label || data.title || '工作台定位';
  }
  if (kind === 'decision' || kind === 'decision_result') {
    const level = data.level ? ` ${data.level}` : '';
    return kind === 'decision_result' ? `拍板执行结果${level}` : `决策记录${level}`;
  }
  return '执行证据';
}

function evidenceStatusTone(event) {
  const raw = String(event?.data?.state || event?.data?.status || '').toLowerCase();
  if (['completed', 'succeeded', 'ok', 'resolved', 'approved'].includes(raw)) return 't-ok';
  if (['failed', 'error', 'rejected'].includes(raw)) return 't-err';
  if (['requested', 'waiting', 'pending'].includes(raw)) return 't-warn';
  if (['running', 'claimed'].includes(raw)) return 't-info';
  return 't-gray';
}

function evidenceStatusText(event) {
  const raw = String(event?.data?.state || event?.data?.status || '').toLowerCase();
  if (raw) return stateLabels[raw] || raw;
  const kind = evidenceKind(event);
  if (kind === 'artifact') return '已产出';
  if (kind === 'navigation') return '可直达';
  return '';
}

function shortDigest(digest) {
  if (!digest) return '';
  const s = String(digest);
  return s.length > 18 ? s.slice(0, 18) + '…' : s;
}

function buildStandaloneWorkbenchURL(target) {
  const currentParams = typeof window !== 'undefined'
    ? new URLSearchParams(window.location.search)
    : new URLSearchParams();
  const query = new URLSearchParams();
  if (target.href && target.href.startsWith('/?')) {
    try {
      const parsed = new URL(target.href, window.location.origin);
      parsed.searchParams.forEach((v, k) => query.set(k, v));
    } catch {
      /* 忽略非法 href */
    }
  }
  const rawView = String(target.view || '').trim().toLowerCase();
  const effectiveView = target.itemId && (!rawView || ['item', 'build', 'unit', 'backlog'].includes(rawView))
    ? 'item'
    : (target.view || '');
  if (effectiveView) query.set('view', effectiveView);
  const proj = target.projectId || props.projectId || currentParams.get('project') || '';
  if (proj) query.set('project', proj);
  if (target.unitId) query.set('unit', target.unitId);
  if (target.itemId) query.set('item', target.itemId);
  if (target.artifact) query.set('artifact', target.artifact);
  const sess = props.sessionId || currentParams.get('session') || '';
  if (sess) query.set('session', sess);
  query.set('agent', 'open');
  return '/?' + query.toString();
}

function handleNavigate(target) {
  if (!target) return;
  // 若外层容器（如 SuperAgentDrawer）监听了 @navigate，则原位驱动工作台跳转；
  // 在 /conversation 独立页中无监听者时，自动通过深度链接跳回交付工作台并保持抽屉展开。
  if (instance?.vnode?.props?.onNavigate) {
    emit('navigate', target);
    return;
  }
  if (typeof window !== 'undefined') {
    window.location.assign(buildStandaloneWorkbenchURL(target));
  }
}

function errorSummary(event) {
  const code = event?.data?.code || '';
  if (code === 'SESSION_TURN_CANCELLED') return '已停止当前轮次执行';
  if (event.unknown) return '判不了（证据不足或转录缺失）';
  return '会话执行失败';
}
</script>

<template>
  <ol class="session-events" aria-label="会话事件">
    <li v-for="event in events" :key="event.id" :data-event-type="event.type" :data-turn-id="event.turnId">
      <!-- 对话正文：人机区分样式，助手正文用 md2html 安全渲染富文本 -->
      <article
        v-if="event.type === 'text' && ['human', 'superagent', 'system'].includes(event.data?.speaker)"
        class="event-message"
        :class="{ human: event.data.speaker === 'human', assistant: event.data.speaker === 'superagent', system: event.data.speaker === 'system' }"
      >
        <div class="row wrap small event-meta">
          <strong class="speaker-name">
            {{ event.data.speaker === 'human' ? '你'
              : event.data.speaker === 'system' ? systemSpeakerLabel(event.data)
              : '✨ ' + (props.agentLabel || 'SuperAgent') }}
          </strong>
          <span v-if="event.data.state === 'queued' || event.data.state === 'steered'" class="tag t-info">
            {{ stateLabels[event.data.state] }}
          </span>
          <!-- 模型名来自转录的实际值（Gitee #IL2D3K）：小字显示「模型：xxx」。 -->
          <span v-if="event.data.model" class="tag t-gray model-tag">模型：{{ event.data.model }}</span>
          <span v-if="formatTime(event.at)" class="event-time">{{ formatTime(event.at) }}</span>
        </div>

        <template v-if="event.data.text !== undefined">
          <div
            v-if="event.data.speaker === 'superagent'"
            class="event-md"
            v-html="md2html(event.data.text)"
          />
          <!-- 系统消息（决策结论 Gitee #IL41ZH / 流水线终态 #IL4912）：纯文本、弱化样式，不冒充用户发言。 -->
          <div v-else-if="event.data.speaker === 'system'" class="event-plain muted">{{ event.data.text }}</div>
          <div v-else class="event-plain">{{ event.data.text }}</div>
        </template>
        <div v-else class="muted small">当前身份仅可查看消息状态。</div>
        <!-- 附件元数据（Gitee #IL2D3O）：人发的消息只显示文件名与大小；助手回复里的 <附件> 段是执行器输入格式，不在此重复。 -->
        <ul v-if="event.data.speaker === 'human' && event.attachments?.length" class="event-attachments" aria-label="附件">
          <li v-for="att in event.attachments" :key="att.name" class="event-attachment small">
            <span class="attachment-ico" aria-hidden="true">📎</span>
            <span class="attachment-name" :title="att.name">{{ att.name }}</span>
            <span class="attachment-size muted">{{ att.size || att.label || '' }}</span>
            <button v-if="props.sessionId" type="button" class="event-attachment-open"
              :aria-label="'查看 ' + att.name + ' 正文'" @click="emit('open-attachment', att)">查看</button>
          </li>
        </ul>
      </article>

      <!-- 进度节点：轻量状态提示 -->
      <div v-else-if="event.type === 'progress'" class="event-progress small muted">
        <span class="progress-dot" aria-hidden="true" />
        <span>{{ props.agentLabel || 'SuperAgent' }} {{ stateLabels[event.data?.state] || event.data?.state || '处理中' }}</span>
        <span v-if="formatTime(event.at)" class="event-time">{{ formatTime(event.at) }}</span>
      </div>

      <!-- 错误或取消状态 -->
      <div v-else-if="event.type === 'error'" class="event-detail event-error small" role="status">
        <span v-html="icon('alert', 12)" />
        <span>{{ errorSummary(event) }}</span>
        <code v-if="event.data?.code">{{ event.data.code }}</code>
      </div>

      <!-- 结构化交互式证据卡片：工具 / 制品 / 导航 / 决策结果 -->
      <div
        v-else-if="isEvidenceEvent(event)"
        class="evidence-card"
        :data-evidence-kind="evidenceKind(event)"
      >
        <div class="evidence-head">
          <span class="evidence-ico" v-html="icon(evidenceIcon(event), 13)" />
          <strong class="evidence-title">{{ evidenceTitle(event) }}</strong>
          <span
            v-if="evidenceStatusText(event)"
            class="tag"
            :class="evidenceStatusTone(event)"
          >{{ evidenceStatusText(event) }}</span>
          <span v-if="formatTime(event.at)" class="event-time">{{ formatTime(event.at) }}</span>
        </div>

        <p v-if="event.data?.summary" class="evidence-summary">
          {{ event.data.summary }}
        </p>

        <div class="evidence-foot">
          <div class="evidence-meta mono">
            <span v-if="event.data?.name && toolLabels[event.data.name]">{{ event.data.name }}</span>
            <span v-if="event.data?.evidenceId">{{ event.data.evidenceId }}</span>
            <span v-else-if="event.data?.artifactId">{{ event.data.artifactId }}</span>
            <span v-else-if="event.data?.decisionId">{{ event.data.decisionId }}</span>
            <span v-if="event.data?.digest" :title="event.data.digest">{{ shortDigest(event.data.digest) }}</span>
          </div>

          <button
            v-if="extractNavTarget(event)"
            type="button"
            class="btn tiny evidence-nav-btn"
            data-testid="evidence-nav-btn"
            @click="handleNavigate(extractNavTarget(event))"
          >
            {{ navButtonLabel(extractNavTarget(event)) }}
          </button>
        </div>
      </div>

      <div v-else class="event-detail small muted">此类会话事件暂不可显示。</div>
    </li>
  </ol>
</template>

<style scoped>
.session-events {
  margin: 0;
  padding: 12px 14px;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-width: 0;
  max-width: 100%;
}

.session-events > li {
  min-width: 0;
  max-width: 100%;
}

.event-message {
  border-radius: 10px;
  padding: 9px 12px;
  border: 1px solid var(--line-c);
  background: var(--bg-card);
  overflow-wrap: anywhere;
  min-width: 0;
  max-width: 100%;
}

.event-message.human {
  background: var(--bg-info-soft);
  border-color: var(--line-info);
  border-left: 3px solid var(--info);
}

.event-message.assistant {
  background: var(--bg-card);
  border-left: 3px solid var(--accent);
}

/* 决策结论的系统消息：与两侧气泡区分开，用中性色，不抢人机对话的视觉权重。 */
.event-message.system {
  background: var(--bg-soft, var(--bg-card));
  border-style: dashed;
  border-left: 3px solid var(--line-c);
}

.event-meta {
  color: var(--tx-6);
  margin-bottom: 5px;
  gap: 6px;
}

.speaker-name {
  color: var(--tx-2);
  font-size: 12px;
}

.model-tag {
  font-size: 9.5px;
  padding: 0 5px;
}

.event-time {
  margin-left: auto;
  font-size: 10.5px;
  color: var(--tx-10);
  font-variant-numeric: tabular-nums;
}

.event-plain {
  white-space: pre-wrap;
  color: var(--tx-1);
  font-size: 12.5px;
  line-height: 1.6;
}

/* 附件元数据（Gitee #IL2D3O）：只显示名称与大小，正文留在私有转录目录。 */
.event-attachments {
  list-style: none;
  margin: 6px 0 0;
  padding: 0;
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.event-attachment {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 100%;
  padding: 1px 8px;
  border: 1px solid var(--line-accent);
  border-radius: 999px;
  background: var(--bg-accent-soft);
  color: var(--tx-2);
}

.event-attachment .attachment-name {
  max-width: 220px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.event-attachment-open {
  border: 0;
  background: transparent;
  color: var(--accent-tx2);
  cursor: pointer;
  font-size: 11px;
  padding: 0 2px;
}

/* 助手回复 Markdown 排版，沿用工作台 .pv 风格变量确保深浅双主题可读 */
.event-md {
  color: var(--tx-2);
  font-size: 12.5px;
  line-height: 1.68;
  overflow-wrap: anywhere;
  min-width: 0;
  max-width: 100%;
}
.event-md :deep(h1),
.event-md :deep(h2),
.event-md :deep(h3),
.event-md :deep(h4) {
  margin: 10px 0 5px;
  color: var(--tx-1);
  line-height: 1.4;
}
.event-md :deep(h1) { font-size: 15px; padding-bottom: 4px; border-bottom: 1px solid var(--line-b); }
.event-md :deep(h2) { font-size: 14px; }
.event-md :deep(h3) { font-size: 13px; }
.event-md :deep(h4) { font-size: 12.5px; }
.event-md :deep(p) { margin: 5px 0; color: var(--tx-3); }
.event-md :deep(p:first-child) { margin-top: 0; }
.event-md :deep(p:last-child) { margin-bottom: 0; }
.event-md :deep(ul),
.event-md :deep(ol) { margin: 5px 0; padding-left: 18px; color: var(--tx-3); }
.event-md :deep(li) { margin: 2px 0; }
.event-md :deep(b),
.event-md :deep(strong) { color: var(--tx-1); font-weight: 600; }
.event-md :deep(code) {
  background: var(--bg-inline);
  padding: 1px 4px;
  border-radius: 4px;
  color: var(--accent-tx2);
  font-size: 11.5px;
  overflow-wrap: anywhere;
  word-break: break-word;
}
.event-md :deep(pre) {
  background: var(--bg-code);
  border: 1px solid var(--line-f);
  border-radius: 7px;
  padding: 8px 10px;
  margin: 6px 0;
  max-width: 100%;
  overflow-x: auto;
}
.event-md :deep(pre code) {
  background: none;
  padding: 0;
  color: var(--ok-code);
  font-size: 11.5px;
  white-space: pre;
  overflow-wrap: normal;
  word-break: normal;
}
.event-md :deep(table) {
  display: block;
  max-width: 100%;
  width: 100%;
  overflow-x: auto;
  border-collapse: collapse;
  margin: 7px 0;
  font-size: 11.5px;
}
.event-md :deep(img) {
  max-width: 100%;
  height: auto;
}
.event-md :deep(th),
.event-md :deep(td) {
  border: 1px solid var(--line-b);
  padding: 4px 7px;
  text-align: left;
}
.event-md :deep(th) {
  background: var(--bg-th);
  color: var(--tx-6);
  font-weight: 600;
}
.event-md :deep(blockquote) {
  border-left: 2px solid var(--accent);
  margin: 6px 0;
  padding: 2px 9px;
  color: var(--tx-7);
}

.event-progress {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 2px 6px;
  font-size: 11px;
}

.progress-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--accent);
  opacity: 0.8;
  flex: 0 0 auto;
}

.event-detail {
  background: var(--bg-card);
  border: 1px solid var(--line-c);
  border-radius: 7px;
  padding: 6px 9px;
  overflow-wrap: anywhere;
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.event-error {
  background: var(--bg-warn-soft);
  color: var(--warn-2);
  border-color: var(--line-warn2);
}

/* 结构化交互式证据卡片 */
.evidence-card {
  background: var(--bg-panel);
  border: 1px solid var(--line-c);
  border-radius: 9px;
  padding: 8px 10px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  overflow-wrap: anywhere;
  min-width: 0;
  max-width: 100%;
}

.evidence-head {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.evidence-ico {
  color: var(--accent-tx2);
  display: inline-flex;
  align-items: center;
}

.evidence-title {
  font-size: 12px;
  color: var(--tx-1);
}

.evidence-summary {
  margin: 0;
  font-size: 12px;
  color: var(--tx-4);
  line-height: 1.55;
}

.evidence-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.evidence-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  font-size: 10.5px;
  color: var(--tx-9);
}

.evidence-nav-btn {
  margin-left: auto;
  border-color: var(--line-accent);
  background: var(--bg-accent-soft);
  color: var(--accent-tx2);
  font-weight: 600;
  padding: 2px 8px;
  font-size: 11px;
}

.evidence-nav-btn:hover {
  background: var(--bg-accent-soft2);
  border-color: var(--accent);
  color: var(--accent-tx);
}
</style>
