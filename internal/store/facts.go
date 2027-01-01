// Package store 实现事实日志：append-only、逐条哈希链、head 用 etag CAS 串行写。
//
// 这是整条链路里唯一的「权威」。Workflow history 不是权威：
// 它属于单个实例、可被 purge、随引擎版本变化，所以它只负责编排，
// 状态一律以本日志为准，投影任何时候都能从日志重放出来。
//
// 存储键的设计有个要点：条目键是 log:{pbc}:{seq}:{hash}，而不是 log:{pbc}:{seq}。
// 两个写入者并发追加同一条 seq 时，它们的内容不同 → 哈希不同 → 落到不同键上，
// 只有 CAS 赢家的那条被 head 引用。输家的条目变成无人引用的孤儿，不污染链。
// 如果按 seq 直接定键，两个写入者会互相覆盖同一个键，而 head 只记得赢家的哈希，
// 加载时就会判定「哈希链断裂」——日志永久不可用。
//
// 并发边界的准确表述：
//   - 日志一旦存在（head 有 etag），跨副本并发写靠 etag CAS 串行化，输家 409 重试。
//   - 日志不存在时 etag 为空，Dapr 的 first-write-wins 没有前置条件可用，
//     所以「建日志」必须先于「写事实」单独完成（Ensure），且 Append 拒绝写入空日志。
//     这不是完美方案：多进程同时首次建同一个 PBC 时，进程内 mutex 只能管住本进程，
//     跨进程仍需由创建入口单写者保证（生产上用 Actor 按 PBC 串行是正解）。
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
)

// FactItemNumberReserved 只写在编号账上，在单元工作项落链前锁定编号。
const FactItemNumberReserved = "item.number.reserved"

// 事实类型。只增不改，命名用「点分名词」。
const (
	FactDepWhitelistProposed = "ops.dep_whitelist.proposed"
	FactDepWhitelistApproved = "ops.dep_whitelist.approved"
	FactDepWhitelistRevoked  = "ops.dep_whitelist.revoked"
	FactDepCacheSynced       = "ops.dep_whitelist.cache_synced"

	FactEnvMiddlewareSaved   = "env.middleware.saved"
	FactEnvMiddlewareRemoved = "env.middleware.removed"

	FactGatewayReconciled = "gateway.reconciled"
	FactGatewayRolledBack = "gateway.rolledback"

	FactPBCCreated       = "pbc.created"
	FactArtifactDrafted  = "artifact.drafted"
	FactArtifactAccepted = "artifact.accepted"
	FactCommitCreated    = "commit.created"
	FactTagCreated       = "tag.created"
	FactBuildSucceeded   = "build.succeeded"
	FactAcceptanceE2ERun = "acceptance.e2e.run"
	FactVisualDiffRun    = "acceptance.visual.run"
	FactVisualDiffWaived = "acceptance.visual.waived"
	FactTestRun          = "test.run"
	FactMaterialPreview  = "material.preview.started"
	FactDeploySucceeded  = "deploy.succeeded"
	FactItemCreated      = "item.created"

	FactContractDaprVerified = "acceptance.contract_dapr.verified"
	FactSecurityScanRun      = "acceptance.security.scanned"

	// FactItemUpdated 用于更新尚未开始执行的工作项元信息（支持 PATCH /api/items/{id} 与 backlog.md 增量导入），
	// 只改标题、点数、负责人、父级、类型、执行模式、前置依赖与准入输入，绝不覆盖 Run/St/Version/Tag 等交付状态。
	FactItemUpdated = "item.updated"
	// FactItemDeleted 记录未开始工作项的删除事实（含父 Story 级联删除的未开始子任务）。
	// 账本严格 append-only，历史事实不物理移除，投影重放时从 Items 与 ItemOrder 中剔除目标项。
	FactItemDeleted = "item.deleted"
	// FactItemNote 记录工作项的协作对话与补充约束（人机同账、按序追加、可重放）。
	FactItemNote        = "item.note"
	FactSpecRepoSynced  = "item.spec.repo_synced"
	FactSpecDelivery    = "item.spec-delivery"
	FactItemRunStarted  = "item.run.started"
	FactItemStepDone    = "item.step.done"
	FactItemWaiting     = "item.waiting"
	FactItemPublished   = "item.published"
	FactItemBlocked     = "item.blocked"
	FactPublishDecided  = "publish.decided"
	FactAnnotationAdded = "annotation.added"
	FactRoleSwitch      = "role.switch"

	FactPrototypeImported = "prototype.imported"
	FactUploadRejected    = "security.upload.rejected"

	// v2.3：交付单元、BRD、服务验收与 Agent 生命周期。
	// Agent 的定义与评测走独立的 agent 日志（见 ProjectAgents），
	// 因为它属于「数字员工」而不是某个 PBC。
	FactUnitCreated  = "unit.created"
	FactBRDSaved     = "brd.saved"
	FactBRDConfirmed = "brd.confirmed"
	// FactBRDReviewed 是 BRD 评审 Agent 对某个 Draft 版本给出的一次结构化评审结论（Gitee #IL2RJ8）。
	//
	// 独立成一条事实、而不是塞进 brd.saved 或 brd.confirmed：评审是「另一件事的看法」，
	// 既不改变 BRD 正文，也不替人做确认决定。旧账本没有它，重放结果完全不变。
	FactBRDReviewed     = "brd.reviewed"
	FactSvcVerified     = "svc.verified"
	FactAgentDefined    = "agent.defined"
	FactAgentEvalRun    = "agent.eval.run"
	FactAgentPublish    = "agent.published"
	FactAgentRollout    = "agent.rollout"
	FactAgentRollback   = "agent.rollback"
	FactAgentBaseline   = "agent.baseline"
	FactAgentInvocation = "agent.invoke.routed"

	// v2.6：Agent 编排（流程图）、构建、试跑与「沉淀为评测用例」。
	// 编排改了但没构建，digest 就对不上——gate 会红，旧评测也不能给新版本背书。
	FactAgentFlowSaved = "agent.flow.saved"
	FactAgentBuilt     = "agent.built"
	FactAgentTrial     = "agent.trial.run"
	FactAgentCase      = "agent.case.added"
	// context.assembled 是「这一轮载入了什么」的独立事实：哪个节点、查了什么、
	// 进了哪几篇（带库版本与命中分）、省了几篇（为什么）、预算用了多少。
	//
	// 为什么不只塞进 agent.trial.run 里：评测失败要能归因到「没召回」还是「答歪」，
	// 归因要能按节点、按文档去查，而不是把整轮 trial 解析一遍再看嵌套字段。
	FactContextAssembled = "context.assembled"
	FactAgentRetired     = "agent.retired"
	FactKBIssue          = "kb.issue.dispatched"
	// FactWorkerConfigUpdated 记录平台员工独立配置的变更（模型覆盖、补充提示词、并发上限、启停开关、
	// 自动修复轮次上限与代码评审严格度），落在 agents 账本上可完整重放（#IL2BY7）。
	FactWorkerConfigUpdated = "worker.config.updated"
	// FactWorkerRunRecorded 记录平台员工单次任务执行完成的工作流水与累计统计，
	// 落在 agents 账本上可完整重放，容器重启后历史记录与统计不归零（#IL2CKD）。
	FactWorkerRunRecorded = "worker.run.recorded"

	// v2.5/v2.6：真人验收台。清单、判定、bug 与验收对话全部进账本，
	// 因为「验过了」本身就是一条事实，不能只活在前端内存里。
	FactCheckDefined      = "check.defined"
	FactCheckDecided      = "check.decided"
	FactMigrationVerified = "acceptance.migration.verified"
	FactCheckAIReviewed   = "check.ai.reviewed"
	FactDefect            = "defect.created"
	// FactDefectFixed 是「某缺陷由某次提交修复」的关系事实（#137）。
	//
	// 独立成一条事实、而不是往 commit.created 里塞 fixes：旧账本无需改写，
	// 没有这条事实的账本重放结果完全不变；只有它存在时轨迹才画「缺陷 → 修复提交」
	// 的边，没有就不画——关系靠事实，不按时间猜（宪法 II）。
	FactDefectFixed = "defect.fixed"
	FactVerifyChat  = "verify.chat"

	// v2.6：pubsub 的收件事实。发出去的每条事件都在这边留下一条
	// 「收到了」的记录——收发闭环是可查的，不是靠信任。
	FactEventReceived = "event.received"

	// v2.4：客服工单 PBC 与收费缴费重复，从演示项目里删除。
	FactUnitRemoved = "unit.removed"

	// v2.7：工作空间 → 项目。项目是承接容器（一份 BRD + 多个交付单元），
	// 工作空间承载团队成员（人与 Agent）及项目归集；两者都可以「新建」或「加入已有」。
	FactWorkspaceCreated = "workspace.created"
	FactWorkspaceJoined  = "workspace.joined"
	// Gitee #IL2RJE：团队工作空间成员（人与 Agent）增删及可见性变更，全部只追加落在 projects 账本。
	// 旧工作空间没有这些事实时保持公开/无成员兼容，不改写旧账本。
	FactWorkspaceMemberAdded       = "workspace.member.added"
	FactWorkspaceMemberRemoved     = "workspace.member.removed"
	FactWorkspaceVisibilityUpdated = "workspace.visibility.updated"
	FactProjectCreated             = "project.created"
	FactProjectJoined              = "project.joined"

	// 归档不是物理删除：账本只追加，归档是一条事实，原有历史一条不动（#231）。
	// 演示数据（actor=seed）也通过归档清理，而不是从账本里抠掉。
	FactWorkspaceArchived = "workspace.archived"
	FactWorkspaceRestored = "workspace.restored"
	FactProjectArchived   = "project.archived"
	FactProjectRestored   = "project.restored"
	FactDemoPurged        = "demo.purged"

	// 项目、交付单元与会话的彻底删除写栅栏与终态墓碑事实（#IL7NK9）。
	// 共享全局账本严格 append-only，不重写既有 Seq，避免破坏其他项目的 DraftSeq 与 RegistrySeq。
	FactProjectDeleteStarted = "project.delete.started"
	FactProjectDeleted       = "project.deleted"
	FactUnitPurgeStarted     = "unit.purge.started"
	FactUnitPurged           = "unit.purged"
	FactSessionPurged        = "session.purged"

	// Git 访问凭据的元数据（#230）。账本只存 id / 提供方 / 掩码 / 操作人 / 时间，
	// 永不落明文 token；密文由 internal/gitcred 加密后进状态存储。
	FactWebhookConfigured = "git.webhook.configured"
	FactWebhookRevoked    = "git.webhook.revoked"
	FactWebhookSynced     = "git.webhook.synced"
	FactWebhookReceived   = "git.webhook.received"

	FactGitCredentialAdded   = "git.credential.added"
	FactGitCredentialRotated = "git.credential.rotated"
	FactGitCredentialRevoked = "git.credential.revoked"

	// 项目绑定 Git 仓库（#229）：绑定/解绑各是一条事实，凭据只存引用 id。
	FactProjectRepoBound   = "project.repo.bound"
	FactProjectRepoUnbound = "project.repo.unbound"
	// 交付单元绑定独立 Git 仓库（#IL1RJC）：未配置项目级外部仓库时，每个单元默认在托管 GitLab 群组下拥有独立仓库。
	FactProjectAssemblyRepoBound   = "project.assembly-repo.bound"
	FactProjectAssemblyRepoUnbound = "project.assembly-repo.unbound"
	FactUnitRepoUnbound            = "unit.repo.unbound"
	FactUnitRepoBaseline           = "unit.repo.baseline"
	FactUnitRepoBound              = "unit.repo.bound"
	// 交付完成后把代码提交到绑定仓库（#229）：记下仓库提交 SHA 与本账提交号。
	FactRepoCommitted = "project.repo.committed"

	// 仓库基线记录当时读到了哪次提交，后续读取可以追溯到同一份仓库内容。
	FactRepoBaseline = "project.repo.baseline"
	// 工作项来源记录它对应哪个仓库 Issue，以及该来源后来发生了什么变化。
	FactItemSource = "item.source"
	// 缺陷写回记录「本机缺陷 BUG-118 已建/已关联到仓库 Issue #42」（Gitee #IL2RJ4）。
	//
	// 它不写成第二条 defect.created，也不改写原来那条：缺陷事实是不可变的，
	// 「它对应哪条 issue」是之后发生的另一件事，用一条引用事实表达到位，
	// 重放时把引用并回对应缺陷的投影里。写失败不落这条——没有回执就没有引用。
	FactDefectIssue = "defect.issue"
	// 交付完成回写 issue 的记录（Gitee #IL2RJ4）：评论成功才落，失败只留错误事实。
	FactDefectIssueSynced = "defect.issue.synced"
	FactDefectIssueFailed = "defect.issue.failed"
	// 评审已打开给出外部平台实际创建的 PR/MR 引用，便于继续读取状态。
	FactReviewOpened = "project.review.opened"
	// 评审打开失败记录当时的原因，保留重试前的事实。
	FactReviewFailed = "project.review.failed"
	// 评审读取记录外部平台最后一次返回的结论，供账本重放时核对。
	FactReviewRead = "project.review.read"

	FactMeshReconciled          = "mesh.reconciled"
	FactMeshDLQReplayed         = "mesh.dlq.replayed"
	FactPortalRedirectUpserted  = "portal.redirect.upserted"
	FactPortalRedirectDeleted   = "portal.redirect.deleted"
	FactNonProdContextUpdated   = "portal.nonprod_context.updated"
	FactCapabilityManifestSaved = "capability.manifest.saved"

	// v3.2：单元只做到「可以交付」。机器跑完五步就停，人打 tag 进池；
	// 上哪个环境、和谁一起上，在项目级「发布编排」里定，单元不再自己发布。
	FactItemVerified = "item.verified"
	// v3.3：一次 run 的失败也要落账（#53）。
	//
	// item.run.started 是发起方写的；workflow 之后失败时没有 activity 能可靠地
	// 回来写一句（失败本身就可能发生在 activity 跑不起来的时候）。所以失败由
	// 读取侧向 Dapr 对账后补落——它同样是发生过的事实，只是晚一步记账。
	FactItemRunFailed = "item.run.failed"
	// 批次是发布的单位：一个批次锁多个 tag 与 digest，只能整批回滚。
	FactReleaseMigrationChecked = "release.batch.migration_checked"
	FactReleaseSnapshotCreated  = "release.batch.snapshot_created"
	FactReleaseEnvSaved         = "project.release_env.saved"
	FactReleaseEnvDisabled      = "project.release_env.disabled"
	FactReleaseGatewaySynced    = "release.batch.gateway_synced"
	FactReleaseBatch            = "release.batch.created"
	FactReleaseRollback         = "release.batch.rolledback"
	// v3.3：批次的中间态与失败态（#41）。账本只追加：部署成功的事实已经落下之后
	// 才发现整批没成，不能删，只能再落一条「它被撤销了」，读出来才是最终真相。
	FactReleaseProgress  = "release.batch.progress" // 批次里第 i 个单元已部署（带 batch / url）
	FactReleaseRemote    = "release.batch.gitlab"
	FactReleaseFailed    = "release.batch.failed" // 批次没走完：已起的进程已收回，原因在 payload
	FactDeployRolledback = "deploy.rolledback"    // 某条部署事实（按 url 认）被撤销
	FactDeployLost       = "deploy.lost"          // 某条部署事实对应的进程已经不在了（#19）

	// v3.3：入口准入。工作项进流水线之前，先判五件事（三项硬、两项软）。
	//
	// 为什么是两条事实而不是一条：准入的结论只有放行和拒绝两种，
	// 而「放行但没判」必须留下痕迹（软项不过 / 判不了）。合成一条带 pass 字段
	// 的事实，读的时候还得先看字段再分支，而且拒绝的那些「缺什么 / 找谁 / 补哪」
	// 会被写成放行事实里的一个数组——两种语义挤在一起，迟早被谁读错。
	FactItemAdmitted      = "item.admitted"
	FactItemAdmitRejected = "item.admit.rejected"

	// 准入输入可以补：验收口径、数据范围、责任人随后补上，同样进账本。
	//
	// 没有这条，准入就是个死胡同：被拒的提示说「补哪」，而账本里没有地方可补，
	// 工作项从此再也发起不了。补的是输入，不是结论——准入每次发起都重判。
	FactItemInputs = "item.admit.inputs"

	// 打 tag 的那一刻闸门算出了什么，落一条事实。
	//
	// 宪法 I：状态只能由事实重放得出。三个月后有人问「1.0.4 凭什么能发」，
	// 光有 tag.created 只能回答「打了 tag」，回答不了「当时四闸、验收、测试分别是什么」。
	// 这条事实把那组判定定格在打 tag 的 seq 上，回放才不用「按今天的账本重算一遍」
	// ——那种重算给的从来不是「当时」，而是「现在」。
	FactGateEvaluated = "gate.evaluated"
)

const guardedAttemptPrefix = "guarded-attempt/"

// Fact 是一条不可变事实。
type Fact struct {
	Seq     int             `json:"seq"`
	At      string          `json:"at"`
	Type    string          `json:"type"`
	Actor   string          `json:"actor"` // 人角色（BA/PA/DA/SA）或 X-* worker
	PBC     string          `json:"pbc"`
	OpID    string          `json:"opId,omitempty"` // activity 幂等键；同一 OpID 只落一条事实
	Payload json.RawMessage `json:"payload"`
	Prev    string          `json:"prev"`
	Hash    string          `json:"hash"`
}

// head 是日志游标，靠 etag CAS 保证同一 PBC 只有一个写入者。
type head struct {
	Seq  int    `json:"seq"`
	Hash string `json:"hash"`
}

// Store 是某个 app-id 下的事实日志。
type Store struct {
	*checkpointControl
	c        *dapr.Client
	state    string     // state store 组件名
	prefix   string     // 账本前缀：同一套 Dapr 上跑多套账本时用它隔开
	mu       sync.Mutex // 进程内降噪；跨副本靠 etag CAS
	maxRetry int
	cache    *ledgerCache // 账本读缓存，见 ledgerCache

	// Notify 在一条事实真正落链后回调，用于把「有变化了」推给 BFF 的 SSE 订阅者。
	// 它只做通知，不携带账本内容；进程重启后自行丢失也无妨——下一次读取仍是全量。
	// 必须在开始服务前一次性赋值；之后只读，故不需要额外同步。
	Notify func(pbc string)
}

// New 造一个账本。prefix 为空时键就是 "log:<pbc>:…"；
// 给了前缀则是 "<prefix>/log:<pbc>:…"——同一套 Dapr 上跑隔离环境时用。
func New(c *dapr.Client, stateStore string, prefix ...string) *Store {
	p := ""
	if len(prefix) > 0 {
		p = prefix[0]
	}
	return &Store{
		checkpointControl: &checkpointControl{ckptCfg: DefaultCheckpointConfig(), ckptInflight: make(map[string]bool)},
		c:                 c, state: stateStore, prefix: p, maxRetry: 32, cache: newLedgerCache(),
	}
}

// Prefix 是账本前缀（空表示默认账本）。
func (s *Store) Prefix() string { return s.prefix }

func (s *Store) headKey(pbc string) string { return s.prefix + "log:" + pbc + ":head" }

// factKey 用 seq + 哈希共同定位：并发写同一 seq 时互不覆盖。
func (s *Store) factKey(pbc string, seq int, hash string) string {
	return s.prefix + "log:" + pbc + ":" + fmt.Sprintf("%08d", seq) + ":" + shortHash(hash)
}

func shortHash(hash string) string {
	h := hash
	if len(h) > 7 && h[:7] == "sha256:" {
		h = h[7:]
	}
	if len(h) > 16 {
		h = h[:16]
	}
	return h
}

// Ensure 建日志。head 写成 seq=0 的空游标，目的是让之后的 Append 有 etag 可用——
// Redis 的 first-write 与 ETag 0 保证多实例只创建一次空游标。
// 已存在则原样返回，可重复调用。
func (s *Store) Ensure(ctx context.Context, pbc string) error {
	_, etag, err := s.c.GetState(ctx, s.state, s.headKey(pbc))
	if err != nil {
		return err
	}
	if etag != "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// 双检：拿锁期间别人可能已经建好了。
	if _, etag, err = s.c.GetState(ctx, s.state, s.headKey(pbc)); err != nil {
		return err
	}
	if etag != "" {
		return nil
	}
	_, err = s.c.SetState(ctx, s.state, s.headKey(pbc), head{Seq: 0, Hash: ""}, "0")
	if errors.Is(err, dapr.ErrConflict) {
		// 另一个实例已创建游标。它可能已追加事实，不能再写空游标。
		return nil
	}
	return err
}

// PendingFact 是同一次写入里跟在主事实后面的关联事实。
//
// 整次写入只推一次 head（凭据分支除外）：读者要么一条都看不到，要么两条一起看到，
// 不会读到「主事实到了、关联事实还没到」的中间态（#161：验证完成与「等打 tag」必须一起落）。
// 关联事实不带 OpID——它们随主事实的 OpID 一起幂等，重放时主事实已落就直接返回。
type PendingFact struct {
	Type    string
	Payload any
}

var ErrSnapshotChanged = errors.New("store: 账本自读入后已更新")
var ErrGuardCommitUnknown = errors.New("store: 无法确认跨账本追加结果")

// AppendCondition 将本次写入绑定到用于判断的账本序号。
// Before 中的关联事实与最终事实共用一次 head CAS。
type AppendCondition struct {
	AfterSeq int
	Before   []PendingFact
	Guard    *AppendGuard

	// 调用方已重放整本账并单独处理重试。成功回执必须来自本次游标推进。
	requireNew bool
}

// AppendGuard 将另一条账本参与的判断也绑定到读取时的序号。
// ProofType 记录本次事实的精确身份，兼容可能只执行成功一侧 CAS 的状态组件。
type AppendGuard struct {
	Ledger    string
	AfterSeq  int
	ProofType string
}

type AppendProof struct {
	Ledger string `json:"ledger"`
	Seq    int    `json:"seq"`
	Hash   string `json:"hash"`
}

// AppendFor 是「用某个 handler 的账本写某个单元的事实」。
//
// 平时 s 就是前缀为空的账本，Append 用起来和以前一样。在隔离账本实例上
// （LEDGER_PREFIX 非空，见 #41 自测）遇到过更隐蔽的一种：s 是隔离账本，
// 而事实其实该落在空前缀的那本账上——以前调用方拿到的 s 是真账本（LogFor），
// 现在一律换成 s 再写，就写进了另一本账：接口回 200、读出来却没有。
// 所以凡是跨单元、跨线的写入都显式说明「用哪本账」：
// 空 = 服务主账本；非空 = 前缀账本。落到别的账本时沿用调用方那本账的 Notify，
// 不然 SSE 收不到这次变化，页面要等下一次轮询才动。
func (s *Store) AppendFor(ctx context.Context, ledger, pbc, typ, actor string, payload any) (Fact, error) {
	if ledger != "" && ledger != s.prefix {
		o := New(s.c, s.state, ledger)
		o.Notify = s.Notify
		return o.Append(ctx, pbc, typ, actor, payload)
	}
	return s.Append(ctx, pbc, typ, actor, payload)
}

// Client 返回账本背后的 Dapr 客户端：只给「同一客户端上开另一本账」这种装配用，
// 业务读写一律走 Store 的方法。
func (s *Store) Client() *dapr.Client { return s.c }

// AppendShared 写服务主账本（空前缀）。跨单元/跨线的公共事实（发布批次、单元构成）用它。
func (s *Store) AppendShared(ctx context.Context, pbc, typ, actor string, payload any) (Fact, error) {
	if s.prefix == "" {
		return s.Append(ctx, pbc, typ, actor, payload)
	}
	return New(s.c, s.state, "").Append(ctx, pbc, typ, actor, payload)
}

// Append 追加一条事实并返回它。普通写入遇到 etag 冲突时重新读 head；
// 带条件的写入遇到新事实时拒绝使用旧判断。
func (s *Store) Append(ctx context.Context, pbc, typ, actor string, payload any, condition ...AppendCondition) (Fact, error) {
	return s.AppendOp(ctx, pbc, "", typ, actor, payload, condition...)
}

// AppendOp 对非空 opID 去重，以便 Dapr 重放 activity 时复用已经落链的事实。
func (s *Store) AppendOp(ctx context.Context, pbc, opID, typ, actor string, payload any, condition ...AppendCondition) (Fact, error) {
	switch len(condition) {
	case 0:
		return s.append(ctx, pbc, opID, typ, actor, payload, nil)
	case 1:
		if condition[0].Guard != nil && opID != "" {
			return Fact{}, errors.New("跨账本追加使用独立写入凭据")
		}
		return s.append(ctx, pbc, opID, typ, actor, payload, &condition[0])
	default:
		return Fact{}, fmt.Errorf("append 只接受一个账本条件")
	}
}

func (s *Store) append(ctx context.Context, pbc, opID, typ, actor string, payload any, condition *AppendCondition) (Fact, error) {
	var last error
	raw, err := json.Marshal(payload)
	if err != nil {
		return Fact{}, err
	}
	var before []json.RawMessage
	if condition != nil {
		for _, pending := range condition.Before {
			data, err := json.Marshal(pending.Payload)
			if err != nil {
				return Fact{}, err
			}
			before = append(before, data)
		}
	}
	for attempt := 0; attempt < s.maxRetry; attempt++ {
		f, err := s.appendOnce(ctx, pbc, opID, typ, actor, raw, condition, before)
		if err == nil {
			return f, nil
		}
		if errors.Is(err, errNoLog) {
			// 日志还没建：建一次再重试同一个 seq。建日志本身是幂等的。
			if e := s.Ensure(ctx, pbc); e != nil {
				if condition != nil && condition.requireNew {
					return Fact{}, e
				}
				if backoff(ctx, attempt) != nil {
					return Fact{}, e
				}
				continue
			}
			continue
		}
		if errors.Is(err, ErrGuardCommitUnknown) {
			return Fact{}, err
		}
		if !errors.Is(err, dapr.ErrConflict) {
			if condition != nil && condition.requireNew {
				// 领取授权不能来自一次响应不明的写入。后续请求只可读回旧回执。
				return Fact{}, err
			}
			// 连不上 sidecar 是可恢复的：进程可能比 sidecar 早起来（启动顺序不归我们管），
			// 以前这里直接失败，调用方于是带着空账本继续跑，验收对着空库跑完才发现。
			if dapr.Unreachable(err) {
				if backoff(ctx, attempt) != nil {
					return Fact{}, err
				}
				continue
			}
			return Fact{}, err
		}
		last = err
		if backoff(ctx, attempt) != nil {
			return Fact{}, ctx.Err()
		}
	}
	// 冲突耗尽：必须如实说「是冲突」，不能说「不存在」——
	// 调用方据此把 409 报成 404，批次循环里的 return err 也就看不出是没写成（#41）。
	if last != nil {
		return Fact{}, fmt.Errorf("append 放弃：%d 次写入都没有成功，最后一次是 %v：%w", s.maxRetry, last, ErrAppendBusy)
	}
	return Fact{}, fmt.Errorf("append 放弃：%d 次 etag 冲突，写入并发过高：%w", s.maxRetry, ErrAppendBusy)
}

// ErrAppendBusy 表示重试耗尽仍没写进去（多数是 etag 冲突）。调用方应回 409/503 并让人重试，
// 而不是把它当成「不存在」或「账本坏了」。
var ErrAppendBusy = errors.New("store: 写入没有成功，请重试")

// errNoLog 表示日志尚未建立（head 不存在）。此时 etag 为空，
// first-write-wins 无法串行化并发写，所以不能直接写。
var errNoLog = errors.New("store: 日志未建立")

// ErrGuardLedgerUnreachable 表示凭据账本上连游标都没有：名字指到了一本不存在的账上，
// 追加本身并没有失败，换一本账（或先建好那本账）才能写。
var ErrGuardLedgerUnreachable = errors.New("store: 凭据账本不在本账上")

func (s *Store) appendOnce(ctx context.Context, pbc, opID, typ, actor string, payload json.RawMessage, condition *AppendCondition, before []json.RawMessage) (Fact, error) {
	rawHead, etag, err := s.c.GetState(ctx, s.state, s.headKey(pbc))
	if err != nil {
		return Fact{}, err
	}
	if etag == "" {
		return Fact{}, errNoLog
	}
	var h head
	if len(rawHead) > 0 {
		if err := json.Unmarshal(rawHead, &h); err != nil {
			return Fact{}, fmt.Errorf("head 损坏 %s: %w", pbc, err)
		}
	}
	// 幂等：同一 OpID 已经落过，直接返回那条事实。
	if opID != "" && h.Seq > 0 && (condition == nil || !condition.requireNew) {
		done, err := s.findOp(ctx, pbc, h, opID)
		if err != nil {
			return Fact{}, err
		}
		if done != nil {
			return *done, nil
		}
	}
	if condition != nil && h.Seq != condition.AfterSeq {
		return Fact{}, ErrSnapshotChanged
	}
	if condition != nil && condition.requireNew {
		// 同参竞争的序号、秒级时间和 payload 可以相同。Redis 会拒绝重复写入同一个事实键，
		// 因此给本次候选事实单独编号，只由游标 CAS 选出赢家。
		opID += "/" + rand.Text()
	}

	var guard *AppendGuard
	if condition != nil {
		guard = condition.Guard
	}
	if guard != nil {
		if guard.Ledger == pbc && guard.AfterSeq != h.Seq {
			return Fact{}, ErrSnapshotChanged
		}
		// Seq、秒级时间和 payload 可以完全相同。两笔尝试各自的半提交不能拼成一个成功。
		opID = guardedAttemptPrefix + rand.Text()
	}
	var guardHead head
	var guardETag string
	// 凭据落在另一本账上时，那本账的 head 要在哪本账的前缀下读：
	// guard.Ledger 已由调用方解析成主账本上的名字（不带本实例前缀）时就在空前缀下读；
	// 没解析过（按本账拼出来、恰好带前缀）就照旧按 s 的前缀读。
	guardStore := s
	if guard != nil && s.prefix != "" && !strings.HasPrefix(guard.Ledger, s.prefix) {
		guardStore = s.Shared()
	}
	if guard != nil && guard.Ledger != pbc {
		raw, guardTag, err := guardStore.c.GetState(ctx, guardStore.state, guardStore.headKey(guard.Ledger))
		if err != nil {
			return Fact{}, err
		}
		if len(raw) == 0 {
			// 凭据账本在 s 的前缀下没有游标。有三种情况，分开说，别让调用方猜：
			//   1. 名字按本账拼错了（selftest/units 这类）：主账本上有同名的真账 → 指向错误；
			//   2. 主账本上也没有：那是还没建的空账，交回建账后重试；
			//   3. 名字本身就落在主账本上（不带前缀）：下面那段直接在主账本上写凭据。
			if guardStore == s && s.prefix != "" && strings.HasPrefix(guard.Ledger, s.prefix) {
				root := strings.TrimPrefix(guard.Ledger, s.prefix)
				if rootHead, _, _ := s.c.GetState(ctx, s.state, s.Shared().headKey(root)); len(rootHead) > 0 {
					return Fact{}, ErrGuardLedgerUnreachable
				}
			}
		} else {
			if err := json.Unmarshal(raw, &guardHead); err != nil {
				return Fact{}, fmt.Errorf("读取账本 %s 游标：%w", guard.Ledger, err)
			}
			if guardHead.Seq != guard.AfterSeq || guardTag == "" {
				return Fact{}, ErrSnapshotChanged
			}
			guardETag = guardTag
		}
	}

	oldHead := h
	written := make([]writtenFact, 0, len(before)+2)
	for i, data := range before {
		f, err := s.writeFact(ctx, pbc, "", condition.Before[i].Type, actor, data, h)
		if err != nil {
			return Fact{}, err
		}
		written = append(written, writtenFact{store: s, fact: f})
		h = head{Seq: f.Seq, Hash: f.Hash}
	}
	f, err := s.writeFact(ctx, pbc, opID, typ, actor, payload, h)
	if err != nil {
		return Fact{}, err
	}
	uniqueMain := (condition != nil && condition.requireNew) || guard != nil
	written = append(written, writtenFact{store: s, fact: f, unique: uniqueMain})
	var proof Fact
	if guard == nil {
		// 只推进一次 head，关联事实同时对读者可见。
		_, err = s.c.SetState(ctx, s.state, s.headKey(pbc), head{Seq: f.Seq, Hash: f.Hash}, etag)
		if err == nil && s.cache != nil {
			s.cache.advance(s.prefix, pbc, oldHead, head{Seq: f.Seq, Hash: f.Hash}, written)
		}
	} else if guard.Ledger == pbc {
		// 同链凭据（凭据账本就是这条链）：两侧写进同一条链，head 只推进一次，
		// 落在凭据上——它挂在关联事实后面，读链时两侧都在。
		// 以前这里也按「两条链」走，给同一个 head 推两次，第二次拿着读入时的旧 etag 必然冲突，
		// 调用方重试多少轮都是「写入没有成功」（#161 验收时在生产路径上暴露）。
		proofJSON, encodeErr := json.Marshal(AppendProof{Ledger: pbc, Seq: f.Seq, Hash: f.Hash})
		if encodeErr != nil {
			return Fact{}, encodeErr
		}
		proof, err = s.writeFact(ctx, pbc, "", guard.ProofType, actor, proofJSON, head{Seq: f.Seq, Hash: f.Hash})
		if err != nil {
			return Fact{}, err
		}
		written = append(written, writtenFact{store: s, fact: proof, unique: true})
		// 读入时拿到的 etag 就是 chain 本身的 etag：一次 CAS 把它推到凭据上。
		_, err = s.c.SetState(ctx, s.state, s.headKey(pbc), head{Seq: proof.Seq, Hash: proof.Hash}, etag)
		if err == nil && s.cache != nil {
			s.cache.advance(s.prefix, pbc, oldHead, head{Seq: proof.Seq, Hash: proof.Hash}, written)
		}
	} else {
		// 两条链都要保留证据。旧版 Redis 事务失败时，另一侧 CAS 仍可能已成功。
		proofJSON, encodeErr := json.Marshal(AppendProof{Ledger: pbc, Seq: f.Seq, Hash: f.Hash})
		if encodeErr != nil {
			return Fact{}, encodeErr
		}
		// 凭据写到它所在的那本账上：guardStore 的 writeFact 带的是那本账自己的前缀与游标。
		proof, err = guardStore.writeFact(ctx, guard.Ledger, "", guard.ProofType, actor, proofJSON, guardHead)
		if err != nil {
			return Fact{}, err
		}
		written = append(written, writtenFact{store: guardStore, fact: proof, unique: true})
		err = s.c.CompareAndSetState(ctx, s.state,
			dapr.StateCAS{Key: guardStore.headKey(guard.Ledger), Value: head{Seq: proof.Seq, Hash: proof.Hash}, ETag: guardETag},
			dapr.StateCAS{Key: s.headKey(pbc), Value: head{Seq: f.Seq, Hash: f.Hash}, ETag: etag},
		)
		if err == nil && s.cache != nil {
			s.cache.drop(s.prefix, pbc)
			s.cache.drop(guardStore.prefix, guard.Ledger)
		}
	}
	if err != nil {
		// 只有单链原子 CAS（guard == nil 或同链凭据）明确返回 dapr.ErrConflict 时才回收孤儿事实键（Gitee #IL3GBJ）：
		// 跨账本 CompareAndSetState 在旧版 Redis 组件上可能半提交（一侧凭据已落链引用另一侧哈希），
		// 绝不自动删除候选键；超时/网络错误无法确认提交是否落地，同样绝不删键。
		// 回收前会核对权威链上该 seq 的哈希，避免「同一秒写进完全相同内容与哈希」时误删赢家已提交的事实键。
		if errors.Is(err, dapr.ErrConflict) && (guard == nil || guard.Ledger == pbc) {
			s.cleanupOrphanFacts(ctx, written)
		}
		switch {
		case guard == nil:
			return Fact{}, err
		case errors.Is(err, dapr.ErrConflict):
			return Fact{}, ErrSnapshotChanged
		case !dapr.Unreachable(err) && !errors.Is(err, dapr.ErrDown):
			return Fact{}, err
		case !s.containsFact(ctx, f) || (proof.Seq > 0 && !s.containsFact(ctx, proof)):
			// 超时后可能仍在提交。只按本次尝试的双链凭据确认，无法确认就交给调用方刷新。
			return Fact{}, fmt.Errorf("%w：%v", ErrGuardCommitUnknown, err)
		}
	}
	if s.Notify != nil {
		s.Notify(pbc)
	}
	return f, nil
}

func (s *Store) containsFact(ctx context.Context, expected Fact) bool {
	facts, err := s.Load(ctx, expected.PBC)
	return err == nil && expected.Seq <= len(facts) && facts[expected.Seq-1].Hash == expected.Hash
}

func (s *Store) writeFact(ctx context.Context, pbc, opID, typ, actor string, payload json.RawMessage, h head) (Fact, error) {
	// 写入口的数值自检（Gitee #IL48ZS P10-b）：状态组件会把浮点数按 6 位小数、
	// 大整数按 float64 重编码，写进去的值与读回的值不同，哈希就对不上，整本账读不出来。
	// 这里当场拒绝并点名字段，而不是先落链再读坏。只在写路径跑：Load 不自检，
	// 历史事实（旧账本里的 seed、BRD、制品、授权、评测）原样可读。
	if err := verifyLedgerNumbers(typ, payload); err != nil {
		return Fact{}, err
	}
	f := Fact{
		Seq:     h.Seq + 1,
		At:      nowRFC3339(),
		Type:    typ,
		Actor:   actor,
		PBC:     pbc,
		OpID:    opID,
		Payload: payload,
		Prev:    h.Hash,
	}
	f.Hash = hashFact(f)

	// 先写事实，再推进 head。崩在中间只会留下一条无人引用的孤儿事实；
	// 并发输家写的事实落在另一个哈希键上，同样不会被 head 引用。
	if _, err := s.c.SetState(ctx, s.state, s.factKey(pbc, f.Seq, f.Hash), f, ""); err != nil {
		return Fact{}, err
	}
	return f, nil
}

// findOp 在链上找一条带该 OpID 的事实。只看最近 64 条即可：
// 一个 workflow 实例的步骤是连着的，重放也不会跑到很远的地方。
func (s *Store) findOp(ctx context.Context, pbc string, h head, opID string) (*Fact, error) {
	facts, err := s.loadChain(ctx, pbc, h, 64)
	if err != nil {
		return nil, err
	}
	for i := range facts {
		if facts[i].OpID == opID {
			return &facts[i], nil
		}
	}
	return nil, nil
}

// Ledger 给出这本账上某个账本的名字：前缀为空时就是它自己的名字，
// 否则是拼上前缀之后的名字。跨账本写入要把名字交给**同一本**账来解析：
// 调用方自己拼「前缀 + 名字」，在隔离实例里会拼出一本空的隔离账。
// 已经按本账前缀拼过的名字原样返回，重复调用不会把前缀叠第二层。
func (s *Store) Ledger(name string) string {
	if s.prefix == "" {
		return name
	}
	// 结尾带斜杠的前缀段（"p/"）本身就是「这本账」：空名字就是它的默认账本。
	// 早先拼成 "p/"+"" 得 "p/"，再解析到本账就成了另一条链，凭据永远读不到。
	if name == "" || name == s.prefix || name == strings.TrimSuffix(s.prefix, "/") {
		return name
	}
	if strings.HasPrefix(name, s.prefix) {
		return name
	}
	return s.prefix + name
}

// Shared 给出主账本（空前缀）上的同一本账：跨实例共享的账本（单元登记、项目、
// 发布批次）落在那里，隔离实例里不能拿自己的前缀账去冒充。冲突写要靠同一本账来串行化。
func (s *Store) Shared() *Store {
	if s.prefix == "" {
		return s
	}
	o := New(s.c, s.state, "")
	o.checkpointControl = s.checkpointControl
	o.cache = s.cache
	o.Notify = s.Notify
	return o
}

// StateStore 是账本所在的 Dapr 状态组件名。健康探测（#55）用它直接读一格，
// 不经过账本逻辑——探测的是「sidecar 通不通」，不是「账本对不对」。
func (s *Store) StateStore() string { return s.state }

// Load 读出某个 PBC 的全部事实，按 seq 升序。遇哈希链断裂立即报错——
// 宁可服务不可用，也不能把被篡改的日志当成真的。
func (s *Store) Load(ctx context.Context, pbc string) ([]Fact, error) {
	rawHead, _, err := s.c.GetState(ctx, s.state, s.headKey(pbc))
	if err != nil {
		return nil, err
	}
	if len(rawHead) == 0 {
		return nil, nil
	}
	var h head
	if err := json.Unmarshal(rawHead, &h); err != nil {
		return nil, fmt.Errorf("head 损坏 %s: %w", pbc, err)
	}
	if s.cache != nil {
		if cached := s.cache.get(s.prefix, pbc, h); cached != nil {
			return cached, nil
		}
	}
	facts, err := s.loadChain(ctx, pbc, h, 0)
	if err == nil && s.cache != nil {
		s.cache.put(s.prefix, pbc, h, facts)
	}
	return facts[:len(facts):len(facts)], err
}

// LoadRecent 从 head 往回最多读 limit 条事实，按 seq 升序返回（Gitee #IL3GBJ）。
// 用于只需要尾部窗口的读路径（如 events 账本），避免把数千条历史整本拉回。
// 命中全本缓存时直接切片，不额外发起 sidecar 读；冷读最多发生 1 + limit 次 GetState。
func (s *Store) LoadRecent(ctx context.Context, pbc string, limit int) ([]Fact, error) {
	if limit <= 0 {
		return nil, nil
	}
	rawHead, _, err := s.c.GetState(ctx, s.state, s.headKey(pbc))
	if err != nil {
		return nil, err
	}
	if len(rawHead) == 0 {
		return nil, nil
	}
	var h head
	if err := json.Unmarshal(rawHead, &h); err != nil {
		return nil, fmt.Errorf("head 损坏 %s: %w", pbc, err)
	}
	if h.Seq == 0 {
		return nil, nil
	}
	if s.cache != nil {
		if cached := s.cache.get(s.prefix, pbc, h); cached != nil {
			if len(cached) <= limit {
				return cached, nil
			}
			return cached[len(cached)-limit:], nil
		}
	}
	return s.loadChain(ctx, pbc, h, limit)
}

// WalkRecent 从 head 往回逐条校验并遍历事实，直到 visit 返回 false、达到 maxScan 上限
// 或走完链根（Gitee #IL3GBJ）。maxScan <= 0 表示不设扫描上限。
// 命中全本缓存时直接倒序遍历缓存；冷读按需逐条拉取，收集满立即停手。
func (s *Store) WalkRecent(ctx context.Context, pbc string, maxScan int, visit func(Fact) bool) error {
	if visit == nil {
		return nil
	}
	rawHead, _, err := s.c.GetState(ctx, s.state, s.headKey(pbc))
	if err != nil {
		return err
	}
	if len(rawHead) == 0 {
		return nil
	}
	var h head
	if err := json.Unmarshal(rawHead, &h); err != nil {
		return fmt.Errorf("head 损坏 %s: %w", pbc, err)
	}
	if h.Seq == 0 {
		return nil
	}
	if s.cache != nil {
		if cached := s.cache.get(s.prefix, pbc, h); cached != nil {
			scanned := 0
			for i := len(cached) - 1; i >= 0; i-- {
				if maxScan > 0 && scanned >= maxScan {
					return nil
				}
				scanned++
				if !visit(cached[i]) {
					return nil
				}
			}
			return nil
		}
	}
	return s.walkChain(ctx, pbc, h, maxScan, visit)
}

// FindOrphanKeys 对照某条账本当前的权威哈希链，从给定物理键列表（例如 Redis SCAN 导出）中
// 筛出未被 head 链引用的孤儿事实键（Gitee #IL3GBJ）。
// 支持裸逻辑键与带 Dapr Redis keyPrefix（"<app>||<key>"）的物理键；绝不标记 head 键或其它账本键。
func (s *Store) FindOrphanKeys(ctx context.Context, pbc string, allKeys []string) ([]string, error) {
	facts, err := s.Load(ctx, pbc)
	if err != nil {
		return nil, err
	}
	headKey := s.headKey(pbc)
	ledgerPrefix := s.prefix + "log:" + pbc + ":"
	reachable := make(map[string]bool, len(facts))
	for _, f := range facts {
		reachable[s.factKey(pbc, f.Seq, f.Hash)] = true
	}
	var orphans []string
	for _, key := range allKeys {
		logical := key
		if idx := strings.Index(key, "||"); idx >= 0 {
			logical = key[idx+2:]
		}
		if logical == headKey || !strings.HasPrefix(logical, ledgerPrefix) {
			continue
		}
		// 只匹配本账本自己的事实键形态（<8位数字seq>:<shortHash>），不误伤带冒号子命名的其它账本（如 events:<appID>）。
		if !isLedgerFactSuffix(strings.TrimPrefix(logical, ledgerPrefix)) {
			continue
		}
		if !reachable[logical] {
			orphans = append(orphans, key)
		}
	}
	return orphans, nil
}

func isLedgerFactSuffix(rest string) bool {
	seqPart, hashPart, ok := strings.Cut(rest, ":")
	if !ok || len(seqPart) != 8 || hashPart == "" || strings.Contains(hashPart, ":") {
		return false
	}
	for i := 0; i < len(seqPart); i++ {
		if seqPart[i] < '0' || seqPart[i] > '9' {
			return false
		}
	}
	return true
}

// ledgerCache 是进程内的账本读缓存。没有它，每次 /api/inbox 都要把主账本上那本
// 累积了上千条事实的 units 逐条读一遍（每条一次 sidecar 往返，约 10ms），
// 一个单元的登记就要三百毫秒，整页直接撞上请求超时。
//
// 键带 head 的序号与哈希：账本一变 head 就换，旧条目自然失效，不会读到陈旧内容。
// TTL 只覆盖「别的进程（工作流活动、另一个实例）在本进程没写过的账本上追加」——
// 过期后重读一次 head，把那份写入也收进来。本进程单链 CAS 成功后可以沿旧 head 推进。
type ledgerCache struct {
	mu      sync.Mutex
	entries map[cacheKey]cacheEntry
}

type cacheKey struct {
	prefix, pbc string
	seq         int
	hash        string
}

type cacheEntry struct {
	facts []Fact
	at    time.Time
}

// cacheTTL 是「别人写的、本进程还没见过」的那份读的有效期。
const cacheTTL = 3 * time.Second

func newLedgerCache() *ledgerCache {
	return &ledgerCache{entries: map[cacheKey]cacheEntry{}}
}

func (c *ledgerCache) get(prefix, pbc string, h head) []Fact {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := cacheKey{prefix, pbc, h.Seq, h.Hash}
	e, ok := c.entries[key]
	if !ok || time.Since(e.at) > cacheTTL {
		delete(c.entries, key)
		return nil
	}
	return e.facts[:len(e.facts):len(e.facts)]
}

func (c *ledgerCache) put(prefix, pbc string, h head, facts []Fact) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[cacheKey{prefix, pbc, h.Seq, h.Hash}] = cacheEntry{facts: facts, at: time.Now()}
}

// 只有旧游标完全相同才能沿用已验证前缀。限制返回切片容量，避免读者 append 覆盖后续写入。
func (c *ledgerCache) advance(prefix, pbc string, old, next head, written []writtenFact) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := cacheKey{prefix, pbc, old.Seq, old.Hash}
	entry, ok := c.entries[key]
	if !ok || time.Since(entry.at) > cacheTTL {
		for k := range c.entries {
			if k.prefix == prefix && k.pbc == pbc {
				delete(c.entries, k)
			}
		}
		return
	}
	delete(c.entries, key)
	for _, w := range written {
		f := w.fact
		f.Payload = append(json.RawMessage(nil), f.Payload...)
		entry.facts = append(entry.facts, f)
	}
	entry.at = time.Now()
	c.entries[cacheKey{prefix, pbc, next.Seq, next.Hash}] = entry
}

// drop 丢掉一整本账的缓存：刚刚自己写过，之前读到的都不再是链尾。
func (c *ledgerCache) drop(prefix, pbc string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.entries {
		if key.prefix == prefix && key.pbc == pbc {
			delete(c.entries, key)
		}
	}
}

// writtenFact 记录一次 appendOnce 里预写入的候选事实，用于 CAS 冲突失败后的安全回收。
type writtenFact struct {
	store  *Store
	fact   Fact
	unique bool // 含单次随机 nonce（requireNew / guard），不可能与其他并发写入算出相同哈希
}

// maxOrphanCheckDepth 限制孤儿回收核对权威链时的最大回溯深度，避免极端并发下拖慢重试。
const maxOrphanCheckDepth = 32

// cleanupOrphanFacts 在 CAS 明确返回冲突后，尽最大努力回收本次尝试预写入的孤儿事实键（Gitee #IL3GBJ）。
//
// 安全不变量：
//   - 只在明确拿到 dapr.ErrConflict 时调用，网络超时等「结果不明」路径绝不删键；
//   - 删键前必须回读目标账本当前权威链：只要该 seq 已被其他写入提交且哈希不同，
//     该候选键便永远不可达（后续写入的 seq 严格更大），可安全删除；
//   - 若同一秒内两个并发写入碰巧生成完全相同内容与哈希（committedHash == wf.fact.Hash），
//     保留赢家已提交的键，绝不误删；
//   - 任一步回读或删除失败都静默跳过，不影响主流程重试与账本一致性。
func (s *Store) cleanupOrphanFacts(ctx context.Context, written []writtenFact) {
	if len(written) == 0 || ctx.Err() != nil {
		return
	}
	type ledgerKey struct {
		store *Store
		pbc   string
	}
	groups := make(map[ledgerKey][]writtenFact, 2)
	order := make([]ledgerKey, 0, 2)
	for _, wf := range written {
		lk := ledgerKey{store: wf.store, pbc: wf.fact.PBC}
		if _, exists := groups[lk]; !exists {
			order = append(order, lk)
		}
		groups[lk] = append(groups[lk], wf)
	}
	for _, lk := range order {
		items := groups[lk]
		st := lk.store
		rawHead, _, err := st.c.GetState(ctx, st.state, st.headKey(lk.pbc))
		if err != nil || len(rawHead) == 0 {
			continue
		}
		var cur head
		if err := json.Unmarshal(rawHead, &cur); err != nil {
			continue
		}
		minSeq := items[0].fact.Seq
		for _, it := range items[1:] {
			if it.fact.Seq < minSeq {
				minSeq = it.fact.Seq
			}
		}
		committedBySeq := map[int]string{}
		if cur.Seq >= minSeq {
			steps := cur.Seq - minSeq + 1
			if steps > maxOrphanCheckDepth {
				// 并发推进过远时放弃回溯，宁可保留孤儿也不冒删键风险。
				continue
			}
			if err := st.walkChain(ctx, lk.pbc, cur, steps, func(f Fact) bool {
				committedBySeq[f.Seq] = f.Hash
				return f.Seq > minSeq
			}); err != nil {
				continue
			}
		}
		// 按 seq 升序核对：若前一条候选已偏离权威链（diverged），其后依赖它哈希的串联条目也绝不会入链。
		diverged := false
		for _, it := range items {
			f := it.fact
			committedHash, hasSeq := committedBySeq[f.Seq]
			safeToDelete := false
			switch {
			case hasSeq && committedHash == f.Hash:
				// 赢家恰好落了同序号同哈希的事实：绝对不删。
				safeToDelete = false
				diverged = false
			case hasSeq && committedHash != f.Hash:
				// 该 seq 已被不同哈希的事实占位，当前键永远不可达。
				safeToDelete = true
				diverged = true
			case f.Seq > cur.Seq && (it.unique || diverged):
				// head 尚未推进到 f.Seq，但本键带单次随机 nonce 或前驱已分叉，不可能与权威链撞键。
				safeToDelete = true
				diverged = true
			case f.Seq > cur.Seq && f.Seq > 1:
				if prevHash, ok := committedBySeq[f.Seq-1]; ok && prevHash != f.Prev {
					safeToDelete = true
					diverged = true
				}
			}
			if safeToDelete {
				_ = st.c.DeleteState(ctx, st.state, st.factKey(lk.pbc, f.Seq, f.Hash))
			}
		}
	}
}

// loadFact 读取并校验单条事实（序号、哈希定位与内容哈希完整自洽）。
func (s *Store) loadFact(ctx context.Context, pbc string, seq int, hash string) (Fact, error) {
	raw, _, err := s.c.GetState(ctx, s.state, s.factKey(pbc, seq, hash))
	if err != nil {
		return Fact{}, err
	}
	if len(raw) == 0 {
		return Fact{}, fmt.Errorf("日志断档：%s seq=%d 缺失", pbc, seq)
	}
	var f Fact
	if err := json.Unmarshal(raw, &f); err != nil {
		return Fact{}, err
	}
	if f.Seq != seq || f.Hash != hash {
		return Fact{}, fmt.Errorf("事实定位不符：%s seq=%d 读到 seq=%d", pbc, seq, f.Seq)
	}
	if got := hashFact(f); got != f.Hash {
		return Fact{}, fmt.Errorf("事实被篡改：%s seq=%d hash 不符", pbc, seq)
	}
	if seq == 1 && f.Prev != "" {
		return Fact{}, fmt.Errorf("哈希链根不合法：%s 最早一条的 prev=%q，应为空", pbc, f.Prev)
	}
	return f, nil
}

// walkChain 从 head 往回逐条读取并校验事实，交由 visit 消费。
func (s *Store) walkChain(ctx context.Context, pbc string, h head, maxScan int, visit func(Fact) bool) error {
	if h.Seq == 0 {
		return nil
	}
	seq, hash := h.Seq, h.Hash
	scanned := 0
	for seq >= 1 {
		f, err := s.loadFact(ctx, pbc, seq, hash)
		if err != nil {
			return err
		}
		scanned++
		if !visit(f) {
			return nil
		}
		if maxScan > 0 && scanned >= maxScan {
			return nil
		}
		hash, seq = f.Prev, seq-1
	}
	return nil
}

// loadChain 从 head 往回走：每条事实的 Prev 就是前一条的哈希，所以逆向天然可走，
// 正向不可走（不知道下一条的哈希）。倒序读完再反转。
func (s *Store) loadChain(ctx context.Context, pbc string, h head, limit int) ([]Fact, error) {
	if h.Seq == 0 {
		return nil, nil
	}
	capHint := 32
	if limit > 0 && limit < capHint {
		capHint = limit
	}
	back := make([]Fact, 0, capHint)
	if err := s.walkChain(ctx, pbc, h, limit, func(f Fact) bool {
		back = append(back, f)
		return true
	}); err != nil {
		return nil, err
	}
	return reverse(back), nil
}

// 尾链内部损坏是事实错误，只有锚点不符才允许丢弃快照后重读。
func (s *Store) loadChainSince(ctx context.Context, pbc string, h head, stopSeq int, stopHash string) ([]Fact, bool, error) {
	if stopSeq < 0 || stopSeq > h.Seq {
		return nil, false, nil
	}
	if stopSeq == h.Seq {
		return nil, h.Hash == stopHash, nil
	}
	tail, err := s.loadChain(ctx, pbc, h, h.Seq-stopSeq)
	if err != nil {
		return nil, false, err
	}
	return tail, len(tail) == h.Seq-stopSeq && tail[0].Prev == stopHash, nil
}

func reverse(fs []Fact) []Fact {
	out := make([]Fact, len(fs))
	for i, f := range fs {
		out[len(fs)-1-i] = f
	}
	return out
}

// HasOp 判定一组已加载的事实里是否已有该 OpID。
func HasOp(facts []Fact, opID string) bool {
	if opID == "" {
		return false
	}
	for i := range facts {
		if facts[i].OpID == opID {
			return true
		}
	}
	return false
}

// hashFact 计算事实哈希。字段顺序固定、payload 先做规范化（key 排序），
// 否则同一份内容在不同进程上会算出不同哈希。
func hashFact(f Fact) string {
	canon := canonicalJSON(f.Payload)
	h := sha256.New()
	fmt.Fprintf(h, "%s|%d|%s|%s|%s|%s|%s|%s",
		f.Prev, f.Seq, f.At, f.Type, f.Actor, f.PBC, f.OpID, canon)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// canonicalJSON 把 JSON 对象按键排序后重新序列化，保证哈希稳定。
func canonicalJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	return marshalCanonical(v)
}

func marshalCanonical(v any) string {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b := []byte{'{'}
		for i, k := range keys {
			if i > 0 {
				b = append(b, ',')
			}
			kb, _ := json.Marshal(k)
			b = append(b, kb...)
			b = append(b, ':')
			b = append(b, marshalCanonical(t[k])...)
		}
		return string(append(b, '}'))
	case []any:
		b := []byte{'['}
		for i, x := range t {
			if i > 0 {
				b = append(b, ',')
			}
			b = append(b, marshalCanonical(x)...)
		}
		return string(append(b, ']'))
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

// nowRFC3339 单独抽出来，方便测试注入。业务判断不使用它。
func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// String 便于日志输出。
func (f Fact) String() string {
	return f.PBC + "#" + strconv.Itoa(f.Seq) + " " + f.Type
}

// backoff 是写入重试的等待：指数退避，避免两个写入者互相踩（5ms → 至多 200ms）。
// ctx 结束时立即返回 ctx.Err()。
func backoff(ctx context.Context, attempt int) error {
	d := time.Duration(5*(1<<min(attempt, 6))) * time.Millisecond
	if d > 200*time.Millisecond {
		d = 200 * time.Millisecond
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
