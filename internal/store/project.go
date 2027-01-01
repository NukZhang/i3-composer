package store

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// View 是投影：把事实日志折叠成一个可渲染的状态。
// 任何时候都可以从日志重放得到同一个 View —— 这是「投影可重建」的含义。
type View struct {
	CapabilityManifest *domain.CapabilityManifestRecord `json:"capabilityManifest,omitempty"`

	E2E                 *E2EVerifyResult             `json:"e2e,omitempty"`
	E2EByCommit         map[string]*E2EVerifyResult  `json:"e2eByCommit,omitempty"`
	VisualDiff          *VisualDiffResult            `json:"visualDiff,omitempty"`
	VisualDiffsByCommit map[string]*VisualDiffResult `json:"visualDiffsByCommit,omitempty"`

	MigrationVerify         *MigrationVerifyResult            `json:"migrationVerify,omitempty"`
	MigrationVerifyByCommit map[string]*MigrationVerifyResult `json:"migrationVerifyByCommit,omitempty"`

	ContractDapr          *ContractDaprVerifyResult            `json:"contractDapr,omitempty"`
	ContractDaprByCommit  map[string]*ContractDaprVerifyResult `json:"contractDaprByCommit,omitempty"`
	SecurityScan          *SecurityScanResult                  `json:"securityScan,omitempty"`
	SecurityScansByCommit map[string]*SecurityScanResult       `json:"securityScansByCommit,omitempty"`

	PBC          string `json:"pbc"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`              // pbc | agent | hybrid
	AgentID      string `json:"agentId,omitempty"` // kind != pbc 时关联的 Agent
	Seq          int    `json:"seq"`
	registrySeq  int
	artifactSeq  map[domain.Artifact]int
	tagsByCommit map[string]commitTag
	Versions     map[domain.Artifact][]domain.Version `json:"versions"`
	Commits      []domain.Commit                      `json:"commits"`
	Tags         []string                             `json:"tags"`
	Builds       map[string]string                    `json:"builds"` // commitNo → digest
	SpecCommits  map[string]SpecCommit                `json:"-"`
	specBases    map[string]domain.SpecDelivery       // 读取提交时的规格，轮次重开后原审批仍可复用。
	Binaries     map[string]bool                      `json:"binaries"` // commitNo → 是否产出了可执行文件
	Deploys      []Deploy                             `json:"deploys"`
	Items        map[string]*Item                     `json:"items"`
	ItemOrder    []string                             `json:"itemOrder,omitempty"`
	Annos        []Anno                               `json:"annos"`
	SvcVerify    *domain.SvcVerify                    `json:"svcVerify,omitempty"`

	// 评审原件单独投影，避免导入推进正式制品版本。
	ProtoImports []PrototypeImport `json:"protoImports"`

	// Test 是最近一次真跑测试的结果（go test 的真实输出，不是编出来的条数）。
	Test *TestResult `json:"test,omitempty"`
	// TestsByCommit / TestsByItem 按提交号与工作项 ID 保留各自最新的真实测试结果，
	// 避免后续工作项的 test.run 覆盖早期工作项在审计快照与只读回溯中的测试证据（#IL2326）。
	TestsByCommit map[string]*TestResult `json:"-"`
	TestsByItem   map[string]*TestResult `json:"-"`
	// Events 是通过 pub/sub 收到的事件：收发闭环的证据。
	Events []EventRecord `json:"events,omitempty"`

	// v2.5/v2.6：真人验收台的清单、判定、bug 与对话；#IL1ZDQ 新增 AI 协助预审记录（按 HEAD 提交绑定）。
	Checks              []domain.Check                  `json:"checks,omitempty"`
	CheckCommit         string                          `json:"checkCommit,omitempty"`
	CheckAIReviews      map[string]domain.CheckAIReview `json:"checkAiReviews,omitempty"`
	CheckAIReviewCommit string                          `json:"checkAiReviewCommit,omitempty"`
	commitChecks        []domain.Check
	checkDecisions      map[string]checkDecision
	Defects             []domain.Defect `json:"defects,omitempty"`
	Chats               []VerifyChat    `json:"chats,omitempty"`

	// GateEvals 是历次打 tag 时算出的那组闸。它是「当时」的证据，
	// 不是按今天的账本重算的结果——重算给的永远是现在。
	GateEvals []GateEvaluation `json:"gateEvals,omitempty"`

	// LastRepoSync 是最近一次写入远端 Git 仓库（含默认托管 GitLab）的真实回执。
	LastRepoSync *RepoSyncRecord `json:"lastRepoSync,omitempty"`

	// 内部重放追踪：用于平滑兼容历史 6 步与上一版 7 步账本，并推导第 5/7 步「AI 代码评审」与第 6/7 步「构建产物」状态，不序列化。
	legacySixStep map[string]bool
	itemReview    map[string]*itemReviewTrack

	// adAuth 是本账上的 AD 授权重放（Gitee #IL48ZS T6）。不序列化：
	// 它是从同一批事实里算出来的派生结论，塞进 View 的 JSON 会让每个读视图的
	// 响应都背上一份授权历史，也让「View 的字节」多一个需要兼容的字段。
	adAuth *ADAuthorizationView

	// adEvals 是本账上的 AD 评测重放（Gitee #IL48ZS T11）。与 adAuth 同理：
	// 它是从同一批事实里算出来的派生结论，不序列化，旧账本字节不变。
	adEvals *ADEvaluationView

	// adTraces 是本账上的 AD 构建后反查重放（Gitee #IL48ZS T12）。与 adEvals 同理：
	// 派生结论、不序列化，旧账本重放字节不变。
	adTraces *ADTracebackView

	// adCases 是本账上的 AD 评测案例登记重放（Gitee #IL48ZS T13）。与 adEvals 同理：
	// 派生结论、不序列化，旧账本重放字节不变。
	adCases *ADEvalCaseView
}

type itemReviewTrack struct {
	lastRunSeq        int
	reviewSeq         int
	reviewText        string
	reviewAt          string
	skippedSeq        int
	skippedAt         string
	explicitReviewSeq int
}

// CheckAIReviewBatch 是单批 AI 协助预审 AT 清单的账本事实载体（#IL1ZDQ）。
type CheckAIReviewBatch struct {
	Commit  string                 `json:"commit"`
	Model   string                 `json:"model,omitempty"`
	At      string                 `json:"at,omitempty"`
	By      string                 `json:"by,omitempty"`
	Scope   string                 `json:"scope,omitempty"`
	Reviews []domain.CheckAIReview `json:"reviews"`
}

// RepoSyncRecord 记录一次真实的远端 Git 提交回执，供界面展示与核对。
type RepoSyncRecord struct {
	Provider   string `json:"provider,omitempty"`
	Repo       string `json:"repo,omitempty"`
	WebURL     string `json:"webUrl,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Commit     string `json:"commit,omitempty"`
	RepoCommit string `json:"repoCommit,omitempty"`
	FilesCount int    `json:"filesCount,omitempty"`
	Managed    bool   `json:"managed,omitempty"`
	By         string `json:"by,omitempty"`
	At         string `json:"at,omitempty"`
}

type commitTag struct {
	name string
	at   string
}

// CommitCreated 将本次人工 AT 清单与制品树原子固化。旧提交仍可解码。
type CommitCreated struct {
	domain.Commit
	Checks []domain.Check `json:"checks,omitempty"`
	Spec   *SpecCommit    `json:"spec,omitempty"`
}

// GateEvaluation 是打 tag 那一刻的判定快照。
//
// 它存在的理由只有一个：tag 是交付凭据，凭据要能自证。
// 只看 tag.created 能回答「打了 tag」，回答不了「当时四闸、验收、测试分别是什么」。
type GateEvaluation struct {
	Tag    string        `json:"tag"`
	Commit string        `json:"commit"`
	Gates  []domain.Gate `json:"gates"`
	Checks CheckSummary  `json:"checks"`
	Test   *TestResult   `json:"test,omitempty"`
	By     string        `json:"by"`
	At     string        `json:"at"`
}

// CheckSummary 是验收清单在打 tag 那一刻的分布。
type CheckSummary struct {
	Total int `json:"total"`
	Pass  int `json:"pass"`
	Fail  int `json:"fail"`
	Todo  int `json:"todo"`
}

// DefectFixed 是「某缺陷由某次提交修复」的关系事实（#137）。
//
// ID 是修复项本身的工作项号：getItem 按 payload 里的 `"id":"…"` 把事实归到某条工作项，
// 带上它，这条关系才能在 `/api/items/{id}` 的事实流里查到。Defect 是原缺陷号，
// Commit / Tag 是修复落到的提交与（若已打的）tag——三者一起才说得清「谁修好了什么、落到哪」。
type DefectFixed struct {
	ID     string `json:"id"`
	Defect string `json:"defect"`
	Commit string `json:"commit"`
	Tag    string `json:"tag,omitempty"`
	By     string `json:"by"`
	At     string `json:"at"`
}

// VerifyChat 是验收台里「你来当那个客户」的一段对话。
type VerifyChat struct {
	Who  string `json:"who"` // me | ai
	Text string `json:"t"`
	At   string `json:"at"`
	By   string `json:"by,omitempty"`
}

// TestResult 是一次真跑测试的结果。
type TestResult struct {
	Execution *domain.ExecutionPlan `json:"execution,omitempty"`
	ItemID    string                `json:"id,omitempty"`
	Commit    string                `json:"commit"`
	Pass      int                   `json:"pass"`
	Total     int                   `json:"total"`
	Failures  []string              `json:"failures,omitempty"`
	Passed    []string              `json:"passed,omitempty"`
	Scope     string                `json:"scope,omitempty"`
	Sandbox   string                `json:"sandbox,omitempty"`
	At        string                `json:"at"`
	By        string                `json:"by"`
}

// EventRecord 是一条经 pub/sub 收到的事件。
type EventRecord struct {
	Topic   string         `json:"topic"`
	EventID string         `json:"eventId,omitempty"`
	At      string         `json:"at"`
	PBC     string         `json:"pbc,omitempty"`
	Data    map[string]any `json:"data,omitempty"`
}

type Deploy struct {
	ID     string `json:"id,omitempty"` // 工作项号：让这条部署事实能出现在「这条工作项的账本事实」里
	Tag    string `json:"tag"`
	Commit string `json:"commit"`
	URL    string `json:"url"`
	At     string `json:"at"`
	By     string `json:"by"`
	// Env 是这条部署落在哪个环境（#19 #28）：以前不带环境，注释却写「谁在哪个环境可查」。
	Env    string `json:"env,omitempty"`
	Status string `json:"status"`
	// LedgerStatus 仅在读时对账发现进程已不在时由读接口填入（Gitee #IL3GBO B15），
	// 用于保留账本原始状态（如 success）供对照；纯账本重放（store.Project）不写该字段，账本保持不可变。
	LedgerStatus string `json:"ledgerStatus,omitempty"`
	// Batch 是落下这条部署的批次号：让每条部署都能被某个批次认领（#41）。
	Batch     string `json:"batch,omitempty"`
	RuntimeID string `json:"runtimeId,omitempty"`
	// Reason 是回退原因（deploy.rolledback 之后才有）：让人知道这条部署为什么不算数了。
	Reason string `json:"reason,omitempty"`
}

type Anno struct {
	X         float64      `json:"x"`
	Y         float64      `json:"y"`
	W         float64      `json:"w"`
	H         float64      `json:"h"`
	Text      string       `json:"text"`
	At        string       `json:"at"`
	By        string       `json:"by"`
	Round     string       `json:"round"`
	ImportSeq int          `json:"importSeq,omitempty"`
	Line      *AnnoLine    `json:"line,omitempty"`
	Preview   *AnnoPreview `json:"preview,omitempty"`
}

type AnnoLine struct {
	X1 float64 `json:"x1"`
	Y1 float64 `json:"y1"`
	X2 float64 `json:"x2"`
	Y2 float64 `json:"y2"`
}

// AnnoPreview 记录交互页和滚动区域。空路径表示文档根滚动区。
type AnnoPreview struct {
	Route  string `json:"route"`
	Anchor string `json:"anchor"`
}

// PrototypeImport 的来源取自事实信封，重复导入同一摘要仍各有自己的 seq。
type PrototypeImport struct {
	Seq             int    `json:"seq,omitempty"`
	Digest          string `json:"digest"`
	FileName        string `json:"fileName"`
	MediaType       string `json:"mediaType"`
	Size            int64  `json:"size"`
	Width           int    `json:"width,omitempty"`
	Height          int    `json:"height,omitempty"`
	By              string `json:"by,omitempty"`
	At              string `json:"at,omitempty"`
	DeliveryVersion string `json:"deliveryVersion,omitempty"`
	ProjectID       string `json:"projectId,omitempty"`
	// 可选元数据（MCP 原型导入附带；老账本无这些字段时反序列化为空，重放字节完全兼容）。
	Title          string `json:"title,omitempty"`
	Source         string `json:"source,omitempty"`
	Summary        string `json:"summary,omitempty"`
	IdempotencyKey string `json:"idempotencyKey,omitempty"`
	// 孤立 HTML 引用未内联本地相对资源时的非阻断提醒（omitempty 保持老账本重放字节完全兼容）。
	MissingAssets         []string `json:"missingAssets,omitempty"`
	RelativeAssetsWarning string   `json:"relativeAssetsWarning,omitempty"`
}

// PrototypeDeliveryDraft 让制品版本和原件共用同一事实序号。
// MDBase64 用于超 512 KiB 的文档草稿（避免 JSON 转义突破 Dapr 4 MiB 载荷上限），
// 老账本无该字段时反序列化为空，重放字节完全兼容。
type PrototypeDeliveryDraft struct {
	domain.Version
	Original *PrototypeImport `json:"prototypeOriginal,omitempty"`
	MDBase64 []byte           `json:"mdBase64,omitempty"`
}

// ItemUpdated 是更新未开始工作项元信息的事实载荷。
// 仅在工作项仍处于未开始态时生效，避免覆盖正在执行或已完成的历史。
type ItemUpdated struct {
	ClauseIDs  *[]string `json:"clauseIds,omitempty"`
	ProtoPages *[]string `json:"protoPages,omitempty"`
	ID         string    `json:"id"`
	Title      string    `json:"t,omitempty"`
	PT         *int      `json:"pt,omitempty"`
	Owner      *string   `json:"owner,omitempty"`
	Parent     *string   `json:"parent,omitempty"`
	Type       *string   `json:"type,omitempty"`
	Mode       *string   `json:"mode,omitempty"`
	Accept     []string  `json:"accept,omitempty"`
	Data       []string  `json:"data,omitempty"`
	DependsOn  []string  `json:"dependsOn,omitempty"`
	AcceptBy   string    `json:"acceptBy,omitempty"`
	ComplyBy   string    `json:"complyBy,omitempty"`
	// Clear* 标记 PATCH 显式清空对应可选字段，同时保持旧账本增量更新语义兼容。
	ClearAccept    bool `json:"clearAccept,omitempty"`
	ClearData      bool `json:"clearData,omitempty"`
	ClearDependsOn bool `json:"clearDependsOn,omitempty"`
	ClearAcceptBy  bool `json:"clearAcceptBy,omitempty"`
	ClearComplyBy  bool `json:"clearComplyBy,omitempty"`
}

// ItemDeleted 是删除未开始工作项的事实载荷。
// 若目标为父 Story，CascadeIDs 记录随其级联删除的未开始子任务 ID。
type ItemDeleted struct {
	ID         string   `json:"id"`
	Title      string   `json:"t,omitempty"`
	Kind       string   `json:"kind,omitempty"`
	CascadeIDs []string `json:"cascadeIds,omitempty"`
	By         string   `json:"by,omitempty"`
	At         string   `json:"at,omitempty"`
}

// ItemSelfUnstarted 判断单个工作项自身是否处于「未开始」状态（不含父子联动检查）。
// 口径与前端 derive.js 的 isBacklogItemMutable 严格一致：
//   - run 为空或 "idea"，st 为空或 "todo"，step == 0；
//   - tag / version / blocked / failed 均为空；
//   - steps 中没有任何非 todo 状态步骤（自动覆盖 applyLiveReviewState 置 review=doing 的实时评审态）；
//   - 不存在已推进的 SpecDelivery 或 AI 交付/评审/整改运行记录。
func ItemSelfUnstarted(it *Item) bool {
	if it == nil {
		return false
	}
	run := strings.TrimSpace(it.Run)
	if run != "" && run != "idea" {
		return false
	}
	st := strings.TrimSpace(it.St)
	if st != "" && st != "todo" {
		return false
	}
	if it.Step != 0 {
		return false
	}
	if strings.TrimSpace(it.Tag) != "" || strings.TrimSpace(it.Version) != "" ||
		strings.TrimSpace(it.Blocked) != "" || strings.TrimSpace(it.Failed) != "" {
		return false
	}
	for _, s := range it.Steps {
		stepSt := strings.TrimSpace(s.St)
		if stepSt != "" && stepSt != "todo" {
			return false
		}
	}
	if it.SpecDelivery != nil {
		if strings.TrimSpace(it.SpecDelivery.Commit) != "" || it.SpecDelivery.Round > 1 {
			return false
		}
		if it.SpecDelivery.Stage != "" && it.SpecDelivery.Stage != domain.SpecDraft {
			return false
		}
	}
	for _, n := range it.Notes {
		switch strings.TrimSpace(n.Action) {
		case "run_started", "ai_review", "ai_review_skipped",
			"ai_rework_progress", "ai_rework_patched", "ai_rework_passed",
			"ai_rework_error", "ai_rework_limit":
			return false
		}
	}
	return true
}

// ItemIsUnstarted 判断工作项在当前投影中是否属于「未开始」且允许修改或删除。
//   - 工作项自身必须未开始；
//   - 若存在以它为 parent 的子任务（如父 Story），其名下全部子任务均须未开始。
func ItemIsUnstarted(v *View, it *Item) bool {
	if !ItemSelfUnstarted(it) {
		return false
	}
	if v == nil {
		return true
	}
	for _, child := range v.Items {
		if child != nil && child.Parent == it.ID && !ItemSelfUnstarted(child) {
			return false
		}
	}
	return true
}

// ItemSpecSyncState 仅保存仓库指纹与同步证据，不携带访问凭据或正文。
type ItemSpecSyncState struct {
	ID         string `json:"id"`
	Target     string `json:"target"`
	Branch     string `json:"branch"`
	RepoCommit string `json:"repoCommit"`
	Direction  string `json:"direction"`
	Resolve    string `json:"resolve"`
	domain.SpecFeature
}

// 数组编码为 JSON 字符串键，快照可稳定序列化，分支或目录包含分隔符也不会串用基线。
func specBaseKey(target, branch, dir string) string {
	key, _ := json.Marshal([3]string{target, branch, dir})
	return string(key)
}

func (it *Item) SpecBase(target, branch, dir string) *ItemSpecSyncState {
	return it.specBases[specBaseKey(target, branch, dir)]
}

// ItemNote 是工作项协作对话与补充约束的事实载荷（#IL1P9Q / #IL1PGB）。
// 人在协作抽屉里发的插话/排队消息以及系统的客观引导或真实 AI 回复都经 Store.Append 落账，
// 刷新或切换页面不会丢失上下文。模型字段只在真实调用模型成功后写入，绝不伪造。
type ItemNote struct {
	ID        string   `json:"id"`
	Seq       int      `json:"seq,omitempty"`
	Kind      string   `json:"kind"`           // user | system | ai
	Mode      string   `json:"mode,omitempty"` // steer | queue
	Text      string   `json:"text"`
	Action    string   `json:"action,omitempty"`    // note | admit_and_run | ai_specify | clarify_answer | ai_plan | run_started
	Stage     string   `json:"stage,omitempty"`     // specify | clarify | plan
	Questions []string `json:"questions,omitempty"` // AI 提出的待澄清业务问题
	Model     string   `json:"model,omitempty"`     // 真实调用的模型名称
	Tokens    int      `json:"tokens,omitempty"`    // 真实 token 消耗
	Ms        int64    `json:"ms,omitempty"`        // 真实耗时（毫秒）
	RequestID string   `json:"requestId,omitempty"` // 上游请求 ID
	By        string   `json:"by,omitempty"`
	At        string   `json:"at,omitempty"`

	Source       string `json:"source,omitempty"`
	SourceCommit string `json:"sourceCommit,omitempty"`
	SourcePath   string `json:"sourcePath,omitempty"`
}

// Step 是执行链路的一步。
type Step struct {
	K     string `json:"k"`
	N     string `json:"n"`
	D     string `json:"d"`
	St    string `json:"st"` // todo | doing | done | blocked
	At    string `json:"at,omitempty"`
	Human bool   `json:"human,omitempty"`
}

// Item 是一个工作项（backlog 行）。人和 X worker 同表。
//
// Parent 指向它挂在哪条 Story 下：task 自身没有 pbc 字段的语义负担，
// 归属由 parent 决定（v3.2 的 story / task 分层渲染就靠它）。
type Item struct {
	ClauseIDs  []string `json:"clauseIds,omitempty"`
	ProtoPages []string `json:"protoPages,omitempty"`
	ID         string   `json:"id"`
	Title      string   `json:"t"`
	PT         int      `json:"pt"`
	St         string   `json:"st"` // todo | doing | done
	Owner      string   `json:"owner"`
	Kind       string   `json:"kind"` // Story | Task
	PBC        string   `json:"pbc"`
	Parent     string   `json:"parent,omitempty"`
	Type       string   `json:"type"` // new | feature | defect | backlog | doc
	Mode       string   `json:"mode"` // fast | guided
	Env        string   `json:"env"`
	Run        string   `json:"run"` // idea | running | waiting | paused | blocked | failed | published
	Step       int      `json:"step"`
	Steps      []Step   `json:"steps,omitempty"`
	Version    string   `json:"version,omitempty"`
	Tag        string   `json:"tag,omitempty"`
	URL        string   `json:"url,omitempty"`
	By         string   `json:"by,omitempty"`
	Blocked    string   `json:"blocked,omitempty"`
	BlockedBy  string   `json:"blockedBy,omitempty"`
	// 最近一轮 run 的失败原因与 Dapr 终态（#53）。重跑时清空。
	Failed       string             `json:"failed,omitempty"`
	FailedStatus string             `json:"failedStatus,omitempty"`
	At           string             `json:"at,omitempty"`
	Repair       *RepairRef         `json:"repair,omitempty"`
	SpecSync     *ItemSpecSyncState `json:"specSync,omitempty"`
	// 对话只展示最近 100 条。规格正文和各分支基线独立保留，避免切换分支或长对话丢失依据。
	specNotes    map[string]ItemNote
	specBases    map[string]*ItemSpecSyncState
	SpecDelivery *domain.SpecDelivery `json:"-"`
	Conversation *ItemConversation    `json:"-"`

	// 准入输入：建单时由人写下的目标断言、数据范围与责任人。
	//
	// 它们和别的状态一样是事实的一部分（随 item.created 落账），
	// 不是 BFF 的临时变量——否则重启一次，「谁验收、碰哪些表」就没了，
	// 而准入的门槛还在，工作项会变成永远进不去也说不清缺什么的孤儿。
	Accept    []string   `json:"accept,omitempty"`    // 验收口径，Given/When/Then
	Data      []string   `json:"data,omitempty"`      // 要碰的库表 / 字段
	DependsOn []string   `json:"dependsOn,omitempty"` // 显式前置依赖工作项编号（Story DAG 硬依赖）
	AcceptBy  string     `json:"acceptBy,omitempty"`  // 验收人
	ComplyBy  string     `json:"complyBy,omitempty"`  // 合规背责人
	Notes     []ItemNote `json:"notes,omitempty"`     // 协作对话与补充约束（#IL1P9Q）

	// Admit 是最近一次入口准入的结论。它不参与 run 状态机——
	// 那是 workflow 的事；这里只回答「进流水线之前判过什么」。
	Admit *AdmitInfo `json:"admit,omitempty"`

	// Source 是工作项的出处（005）：来自绑定仓库的 issue，还是本机手工创建。
	//
	// 老账本没有这个字段时为 nil，页面据此显示「锦程内创建」——不能因为读不到出处
	// 就把它当成「没有出处的非法数据」。
	Source *ItemSource `json:"source,omitempty"`
}

// ItemSource 是一条工作项在仓库里的出处快照。
//
// 它回答「这条需求从哪来、读的是哪一版」：Number 与 URL 用于回查，
// Revision 与 ReadAt 固定「读到哪一刻」，State 随同步更新（关闭/重开）。
// 它不参与交付状态机——关掉 issue 不能抹掉已经发生的交付历史（FR-009）。
type ItemSource struct {
	Kind     string `json:"kind"`               // issue | i3
	Provider string `json:"provider,omitempty"` // github | gitlab
	Repo     string `json:"repo,omitempty"`
	Number   string `json:"number,omitempty"`   // GitHub number / GitLab iid
	Title    string `json:"title,omitempty"`    // 读取时的原始标题（不截断）
	URL      string `json:"url,omitempty"`      // 直达链接
	Revision string `json:"revision,omitempty"` // 读取时的 updated_at
	State    string `json:"state,omitempty"`    // open | closed
	Type     string `json:"type,omitempty"`     // feature | defect
	TypeFrom string `json:"typeFrom,omitempty"` // label | issueType | default
	// Assignees 是平台上的指派人（Gitee #IL2RJ4）。它只用于「这条归谁」的展示：
	// 归一化后的用户名，读不到就是空，页面如实写「未指派」。
	Assignees []string `json:"assignees,omitempty"`
	ReadAt    string   `json:"readAt,omitempty"`
	// nil 表示旧事实未记录正文状态，空字符串表示已读到非空正文。
	Reason *string `json:"reason,omitempty"`
	// Backlog 只在 Kind=backlog 时有值：记下这条工作项是从哪一版已确认草稿的哪条 Story
	// 生成的（Gitee #IL46D0）。它是「按同一版草稿再生成一次」的幂等判据——
	// 同一 (Generation, Story) 已经有工作项就直接跳过，重跑得到同一组结果。
	Backlog *ItemBacklogRef `json:"backlog,omitempty"`
}

// ItemBacklogRef 是工作项到「已确认 Backlog 草稿」的出处引用。
//
// Edition 记下确认时的第几版，ConfirmationSeq 是那条确认事实的序号：
// 两者一起回答「这条工作项依据的是哪一版草稿、哪一次确认」。
type ItemBacklogRef struct {
	ClauseIDs       []string `json:"clauseIds,omitempty"`
	ProtoPages      []string `json:"protoPages,omitempty"`
	Generation      string   `json:"generation"`
	Edition         int      `json:"edition,omitempty"`
	Story           string   `json:"story"`
	ConfirmationSeq int      `json:"confirmationSeq,omitempty"`
}

// RepairRef 固定这条修复项来自哪次验收失败。重验只处理仍有效的那次失败。
type RepairRef struct {
	Defect        string `json:"defect"`
	Check         string `json:"check"`
	Commit        string `json:"commit,omitempty"`
	DecisionSeq   int    `json:"decisionSeq"`
	SourceItem    string `json:"sourceItem,omitempty"`
	PatchRequired bool   `json:"patchRequired,omitempty"`
}

type checkDecision struct {
	seq, lastFailure int
}

func (v *View) HasRunningRepair(check string) bool {
	for _, item := range v.Items {
		if item.Repair != nil && item.Repair.Check == check && item.Run == "running" {
			return true
		}
	}
	return false
}

func (v *View) RepairCheckPassed(item *Item) bool {
	if item.Repair == nil {
		return false
	}
	for _, check := range v.Checks {
		if check.ID == item.Repair.Check {
			return check.ST == domain.CheckPass
		}
	}
	return false
}

// AdmitInfo 是入口准入的落账结论。
//
// St 只有 admitted / rejected 两种。admitted 时 Waivers 非空表示「放行但没判全」；
// rejected 时 Reasons 一人一行，是「缺什么 / 找谁 / 补哪」拆开的三段。
type AdmitInfo struct {
	St      string   `json:"st"`
	Waivers []string `json:"waivers,omitempty"`
	Reasons []string `json:"reasons,omitempty"`
	By      string   `json:"by,omitempty"`
	At      string   `json:"at,omitempty"`
}

// StepPlan 是交付链路的固定七步（#IL28MS 按方案 B 调整为 测试 → AI 代码评审 → 构建产物 → 打 tag 进池）。
//
// v3.2 起单元只做到「可以交付」：机器跑完前四步后执行第 5 步「AI 代码评审」，
// 评审通过或跳过后再执行第 6 步「构建产物」并停在第 7 步「打 tag」，
// 打 tag 进「发布编排」池；评审打回时提前拦截并跳过无效构建产物。
// 部署不再是单元的一步——它属于发布批次。
const (
	legacyArtifactsStepName = "生成制品"
	artifactsStepName       = "生成源码"
	legacyArtifactsStepDesc = "X 团队按变更类型产出 PRD / 原型 / AD / AT / Backlog"
	artifactsStepDesc       = "按变更更新业务源码与配套工程文档"
)

func StepPlan(env string) []Step {
	return []Step{
		{K: "artifacts", N: artifactsStepName, D: artifactsStepDesc, St: "todo"},
		{K: "converge", N: "收敛过期", D: "按依赖顺序重算，直到工作区干净", St: "todo"},
		{K: "commit", N: "原子提交", D: "整棵树落一个版本号，全落或全不落", St: "todo"},
		{K: "test", N: "测试", D: "单元测试 + 验收用例，全过才放行", St: "todo"},
		{K: "review", N: "AI 代码评审", D: "测试通过后查证源码、架构与单测证据并产出 review.md", St: "todo"},
		{K: "build", N: "构建产物", D: "评审通过后产出 digest 写回提交", St: "todo"},
		{K: "tag", N: "打 tag 进池", D: "验收全过才打得动；tag 是发布编排唯一认的东西", St: "todo", Human: true},
	}
}

// normalizeItemSteps 平滑兼容历史账本中第 1 步（k="artifacts"）的旧文案「生成制品」（#IL2BTA）。
// 保持内部键 k="artifacts" 不变，确保事件流、工作流幂等键与历史账本 100% 兼容，仅在投影时映射展示文案。
func normalizeItemSteps(it *Item) {
	if it == nil || len(it.Steps) == 0 {
		return
	}
	for i := range it.Steps {
		if it.Steps[i].K != "artifacts" {
			continue
		}
		if it.Steps[i].N == legacyArtifactsStepName {
			it.Steps[i].N = artifactsStepName
		}
		if it.Steps[i].D == legacyArtifactsStepDesc {
			it.Steps[i].D = artifactsStepDesc
		}
	}
}

func reviewStepTemplate() Step {
	return Step{K: "review", N: "AI 代码评审", D: "测试通过后查证源码、架构与单测证据并产出 review.md", St: "todo"}
}

func stepIndexByKey(steps []Step, key string) int {
	for i, st := range steps {
		if st.K == key {
			return i
		}
	}
	return -1
}

// ensureReviewStep 将历史 6 步账本（无 review 步）与上一版 7 步账本（#IL289Z：build 在 review 前）
// 统一平滑升级为新 7 步顺序（test=3 → review=4 → build=5 → tag=6），保留各步原有状态与时间且 tag 不错位。
// 返回 true 表示原账本为历史 6 步。
func ensureReviewStep(it *Item) bool {
	if it == nil || len(it.Steps) == 0 {
		return false
	}
	normalizeItemSteps(it)
	reviewIdx := stepIndexByKey(it.Steps, "review")
	buildIdx := stepIndexByKey(it.Steps, "build")
	tagIdx := stepIndexByKey(it.Steps, "tag")
	if reviewIdx < 0 {
		insertAt := buildIdx
		if insertAt < 0 {
			insertAt = tagIdx
		}
		if insertAt < 0 {
			return false
		}
		upgraded := make([]Step, 0, len(it.Steps)+1)
		upgraded = append(upgraded, it.Steps[:insertAt]...)
		upgraded = append(upgraded, reviewStepTemplate())
		upgraded = append(upgraded, it.Steps[insertAt:]...)
		it.Steps = upgraded
		if it.Step >= insertAt {
			it.Step++
		}
		return true
	}
	if buildIdx >= 0 && buildIdx < reviewIdx {
		rev := it.Steps[reviewIdx]
		reordered := make([]Step, 0, len(it.Steps))
		for i, st := range it.Steps {
			if i == reviewIdx {
				continue
			}
			if i == buildIdx {
				reordered = append(reordered, rev)
			}
			reordered = append(reordered, st)
		}
		it.Steps = reordered
	}
	return false
}

// Project 是真的是纯函数：同样的事实序列，必然得到同样的 View。
// 不读时钟、不读环境、不访问网络。
func Project(pbc string, facts []Fact) (*View, error) {
	v, _, err := projectViewIncremental(nil, pbc, facts)
	return v, err
}

func newViewState(pbc string) *View {
	v := &View{
		PBC:  pbc,
		Kind: string(domain.KindPBC),

		Versions:       map[domain.Artifact][]domain.Version{},
		artifactSeq:    map[domain.Artifact]int{},
		Builds:         map[string]string{},
		Binaries:       map[string]bool{},
		Items:          map[string]*Item{},
		TestsByCommit:  map[string]*TestResult{},
		TestsByItem:    map[string]*TestResult{},
		checkDecisions: map[string]checkDecision{},
		ProtoImports:   []PrototypeImport{},
		legacySixStep:  map[string]bool{},
		itemReview:     map[string]*itemReviewTrack{},
	}

	v.adAuth, _ = ProjectADAuthorizations(nil, pbc)
	v.adEvals, _ = ProjectADEvaluations(nil, pbc)
	v.adTraces, _ = ProjectADTracebacks(nil, pbc)
	v.adCases, _ = ProjectADEvalCases(nil, pbc)
	return v
}

func applyFact(v *View, f Fact) error {
	if err := apply(v, f); err != nil {
		return fmt.Errorf("重放 %s 失败：%w", f, err)
	}
	switch f.Type {
	case FactADAuthorizationGranted, FactADAuthorizationRevoked:
		return applyADAuthorizationFact(v.adAuth, f)
	case FactADEvaluationRecorded:
		return applyADEvaluationFact(v.adEvals, f)
	case FactADTracebackRecorded:
		return applyADTracebackFact(v.adTraces, f)
	case FactADEvalCaseRegistered:
		return applyADEvalCaseFact(v.adCases, f)
	}
	return nil
}

func finalizeView(v *View) {
	if len(v.commitChecks) > 0 {
		v.Checks = v.commitChecks
		v.CheckCommit = v.Commits[0].No
	}
	v.reconcileItemReviewSteps()
	finalizeADAuthorization(v.adAuth, v.Seq)
	finalizeADEvaluation(v.adEvals, v.Seq)
	finalizeADTraceback(v.adTraces, v.Seq)
	finalizeADEvalCase(v.adCases, v.Seq)
}

// ADAuthorizations 取本账上的 AD 授权重放结果（Gitee #IL48ZS T6）。
//
// 永远返回非 nil：没有授权事实时是一份空视图（Grants/Revokes 为空切片），
// 调用方据此走迁移口径（旧单元按「已确认即视为已授权」处理）。
func (v *View) ADAuthorizations() *ADAuthorizationView {
	if v == nil {
		return &ADAuthorizationView{Grants: []domain.ADAuthorization{}, Revokes: []domain.ADAuthorizationRevocation{}}
	}
	if v.adAuth == nil {
		return &ADAuthorizationView{Grants: []domain.ADAuthorization{}, Revokes: []domain.ADAuthorizationRevocation{}}
	}
	return v.adAuth
}

// ADEvaluations 取本账上的 AD 评测重放结果（Gitee #IL48ZS T11）。
//
// 永远返回非 nil：没有评测事实时是一份空历史（Records 为空切片），
// 构建前置据此判「没有评测记录」。
func (v *View) ADEvaluations() *ADEvaluationView {
	if v == nil {
		return &ADEvaluationView{Records: []domain.ADEvaluation{}}
	}
	if v.adEvals == nil {
		return &ADEvaluationView{Records: []domain.ADEvaluation{}}
	}
	return v.adEvals
}

// ADTracebacks 取本账上的 AD 反查重放结果（Gitee #IL48ZS T12）。
//
// 永远返回非 nil：没有反查事实时是一份空历史（Records 为空切片），
// 交付闸据此判「没有反查记录」。
func (v *View) ADTracebacks() *ADTracebackView {
	if v == nil {
		return &ADTracebackView{Records: []domain.ADTraceback{}}
	}
	if v.adTraces == nil {
		return &ADTracebackView{Records: []domain.ADTraceback{}}
	}
	return v.adTraces
}

// ADEvalCases 取本账上的 AD 评测案例登记重放（Gitee #IL48ZS T13）。
//
// 永远返回非 nil：没有登记事实时是一份空登记（Records 为空切片），
// 评测写入据此判「案例未登记」。
func (v *View) ADEvalCases() *ADEvalCaseView {
	if v == nil {
		return &ADEvalCaseView{Records: []domain.ADEvalCase{}}
	}
	if v.adCases == nil {
		return &ADEvalCaseView{Records: []domain.ADEvalCase{}}
	}
	return v.adCases
}

// LatestArtifactFactSeq 区分旧账本上可能同号的制品版本。
func (v *View) LatestArtifactFactSeq(t domain.Artifact) int { return v.artifactSeq[t] }

// UpTo 截出「seq 及之前」的事实窗口。它不排序、不去重、不改写：
// 调用方传入的就是账本顺序（Load 按 seq 升序返回）。
//
// seq <= 0 返回 nil（空账本），而不是偷偷给全量——「指定了一个不存在的
// 时间点」和「什么也没发生」是两件事，调用方要能分得开。
func UpTo(facts []Fact, seq int) []Fact {
	if seq <= 0 {
		return nil
	}
	if seq >= len(facts) {
		// 传的 seq 比账本还长：多半是拿旧账本的 seq 查新账本。
		// 仍然只给已有部分，让投影按真实内容算，不编造。
		return facts[:len(facts)]
	}
	return facts[:seq]
}

// ProjectAsOf 是 Project 的「按时间点」版本：只折叠 seq 及之前的事实。
//
// 它仍然是纯函数：切片是确定的，折叠是确定的，不读时钟也不读环境。
// 与 Project(facts) 的关系只有一条约定：tag 之后没有新增事实时，两者结果一致。
func ProjectAsOf(pbc string, facts []Fact, seq int) (*View, error) {
	return Project(pbc, UpTo(facts, seq))
}

func apply(v *View, f Fact) error {
	dec := func(dst any) error {
		if len(f.Payload) == 0 {
			return nil
		}
		return json.Unmarshal(f.Payload, dst)
	}

	switch f.Type {
	case FactPBCCreated:
		var p struct {
			Name string `json:"name"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		v.Name = p.Name

	case FactArtifactDrafted, FactArtifactAccepted:
		var payload PrototypeDeliveryDraft
		if err := dec(&payload); err != nil {
			return err
		}
		ver := payload.Version
		if ver.MD == "" && len(payload.MDBase64) > 0 {
			ver.MD = string(payload.MDBase64)
		}
		if ver.T == "" {
			return fmt.Errorf("artifact 事缺少制品类型")
		}
		if payload.Original != nil {
			original := *payload.Original
			if ver.T != domain.Proto || ver.PrototypeImportSeq != f.Seq || original.DeliveryVersion != ver.V {
				return fmt.Errorf("交付原型的原件与草稿关联不一致")
			}
			original.Seq, original.By, original.At = f.Seq, f.Actor, f.At
			v.ProtoImports = append(v.ProtoImports, original)
		}
		// 同制品若已有草稿，草稿被新版本取代（superseded），不删。
		arr := v.Versions[ver.T]
		for i := range arr {
			if arr[i].St == domain.StDraft {
				arr[i].St = domain.StSuperseded
			}
		}
		v.Versions[ver.T] = append(arr, ver)
		v.artifactSeq[ver.T] = f.Seq

	case FactMigrationVerified:
		var result MigrationVerifyResult
		if err := dec(&result); err != nil {
			return err
		}
		if v.MigrationVerifyByCommit == nil {
			v.MigrationVerifyByCommit = make(map[string]*MigrationVerifyResult)
		}
		v.MigrationVerifyByCommit[result.Commit] = &result
		if len(v.Commits) > 0 && v.Commits[0].No == result.Commit {
			v.MigrationVerify = &result
		}
	case FactCommitCreated:
		var c CommitCreated
		if err := dec(&c); err != nil {
			return err
		}
		v.MigrationVerify = v.MigrationVerifyByCommit[c.No]
		v.ContractDapr = v.ContractDaprByCommit[c.No]
		v.SecurityScan = v.SecurityScansByCommit[c.No]
		v.Commits = append([]domain.Commit{c.Commit}, v.Commits...) // 新的在前
		if c.Spec != nil {
			if v.SpecCommits == nil {
				v.SpecCommits = make(map[string]SpecCommit)
			}
			v.SpecCommits[c.No] = *c.Spec
			if item := v.Items[c.Spec.ItemID]; item != nil && item.SpecDelivery != nil {
				state := *item.SpecDelivery
				if state.Round == c.Spec.Round && state.ApprovedRevision == c.Spec.Revision {
					if v.specBases == nil {
						v.specBases = make(map[string]domain.SpecDelivery)
					}
					state.Commit = c.No
					v.specBases[c.No] = state
				}
			}
		}
		// 随提交固化的 AT 清单属于这次提交：补上 commit，清单才能回答
		// 「验的是哪一版」（CheckBlock 按它判断，缺了就当成旧版挡住打 tag）。
		v.commitChecks = append([]domain.Check(nil), c.Checks...)
		for i := range v.commitChecks {
			if v.commitChecks[i].Commit == "" {
				v.commitChecks[i].Commit = c.No
			}
		}
		// 提交即接受：把树里引用的版本标为 accepted。
		for _, t := range domain.Order {
			vv := c.Tree[t]
			arr := v.Versions[t]
			for i := range arr {
				if arr[i].V == vv && arr[i].St == domain.StDraft {
					arr[i].St = domain.StAccepted
				}
			}
		}

	case FactTagCreated:
		var p struct {
			Tag string `json:"tag"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		v.Tags = append(v.Tags, p.Tag)
		for i := range v.Commits {
			if v.Commits[i].Tag == p.Tag {
				break
			}
		}
		// tag 挂在最新的那次提交上（由 payload 携带 commit 号更稳）
		var q struct {
			Tag    string `json:"tag"`
			Commit string `json:"commit"`
		}
		if json.Unmarshal(f.Payload, &q) == nil && q.Commit != "" {
			commitIdx := -1
			for i := range v.Commits {
				if v.Commits[i].No == q.Commit {
					v.Commits[i].Tag = q.Tag
					commitIdx = i
					break
				}
			}
			// 打过 tag 的那次提交及其之前所有已完成未打 tag 的工作项一并归档进「已交付」：
			// v.Commits 按最新在前排列，commitIdx 之后即为严格早于 q.Commit 的历史提交；
			// 若 q.Commit 未出现在 v.Commits 中，则安全降级为仅精确匹配 q.Commit（#IL2BYW）。
			if v.tagsByCommit == nil {
				v.tagsByCommit = make(map[string]commitTag)
			}
			tag := commitTag{name: q.Tag, at: f.At}
			v.tagsByCommit[q.Commit] = tag
			var earlierCommits map[string]bool
			if commitIdx >= 0 && commitIdx+1 < len(v.Commits) {
				earlierCommits = make(map[string]bool, len(v.Commits)-commitIdx-1)
				for _, c := range v.Commits[commitIdx+1:] {
					if c.No != "" && c.No != q.Commit {
						earlierCommits[c.No] = true
					}
				}
			}
			for _, it := range v.Items {
				if it == nil || strings.TrimSpace(it.Tag) != "" || it.Run == "published" {
					continue
				}
				if it.Version == q.Commit {
					if !isAbnormalItemRun(it.Run) {
						v.applyItemTag(it, tag)
					}
					continue
				}
				if earlierCommits[it.Version] && isReadyForTagRollup(it) {
					v.applyItemTag(it, tag)
				}
			}
		}

	case FactGateEvaluated:
		// 只记录「当时算出了什么」，不反过来改任何判定：
		// 闸的结论永远由 domain 现算，这条事实是证据，不是新的真相来源。
		var p GateEvaluation
		if err := dec(&p); err != nil {
			return err
		}
		if p.At == "" {
			p.At = f.At
		}
		if p.By == "" {
			p.By = f.Actor
		}
		v.GateEvals = append(v.GateEvals, p)

	case FactBuildSucceeded:
		var p struct {
			Commit   string `json:"commit"`
			Digest   string `json:"digest"`
			Binary   bool   `json:"binary"`
			Isolated bool   `json:"isolated"`
			Sandbox  string `json:"sandbox"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		v.Builds[p.Commit] = p.Digest
		v.Binaries[p.Commit] = p.Binary
		for i := range v.Commits {
			if v.Commits[i].No == p.Commit {
				v.Commits[i].Digest = p.Digest
				v.Commits[i].Isolated = v.Commits[i].Isolated || p.Isolated
				v.Commits[i].BuildSandbox = p.Sandbox
			}
		}

	case FactDeploySucceeded:
		var d Deploy
		if err := dec(&d); err != nil {
			return err
		}
		v.Deploys = append(v.Deploys, d)

	case FactDeployRolledback:
		// 部署成功之后才发现整批没成：进程已经收回，那条 success 不能只剩下一句谎话。
		// 远端各版本共享固定 URL。有批次证据时同时核对批次，避免撤销刚恢复的版本。
		// 旧部署没有批次字段，仍可按当时的独占 URL 重放。
		var p struct {
			URL    string `json:"url"`
			Batch  string `json:"batch"`
			Reason string `json:"reason"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		for i := len(v.Deploys) - 1; i >= 0; i-- {
			if v.Deploys[i].URL == p.URL && v.Deploys[i].Status == "success" &&
				(p.Batch == "" || v.Deploys[i].Batch == "" || v.Deploys[i].Batch == p.Batch) {
				v.Deploys[i].Status = "rolledback"
				if v.Deploys[i].Reason == "" {
					v.Deploys[i].Reason = p.Reason
				}
				break
			}
		}

	case FactDeployLost:
		// 部署成功之后进程没了（自己崩了、被别的东西杀了）：账本不能再沉默地记 success。
		// 同样按 url 认领那条事实，状态改成 lost——「账本说 active、现实里已经死了」
		// 正是这个 issue 要消灭的那种偏差（#19）。
		var p struct {
			URL    string `json:"url"`
			Reason string `json:"reason"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		for i := len(v.Deploys) - 1; i >= 0; i-- {
			if v.Deploys[i].URL == p.URL && v.Deploys[i].Status == "success" {
				v.Deploys[i].Status = "lost"
				if v.Deploys[i].Reason == "" {
					v.Deploys[i].Reason = p.Reason
				}
				break
			}
		}

	case FactSpecRepoSynced:
		var p ItemSpecSyncState
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil {
			it.SpecSync = &p
			if it.specBases == nil {
				it.specBases = make(map[string]*ItemSpecSyncState)
			}
			it.specBases[specBaseKey(p.Target, p.Branch, p.FeatureDir)] = &p
		}

	case FactSpecDelivery:
		var p SpecDeliveryFact
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil {
			it.SpecDelivery = &p.State
			if p.Action == "reopen" || p.Action == "patch" {
				it.Run, it.St, it.Step, it.Version, it.Tag = "idea", "todo", 0, "", ""
				it.Blocked, it.BlockedBy, it.Failed, it.FailedStatus = "", "", "", ""
				it.Steps = StepPlan(it.Env)
				delete(v.legacySixStep, it.ID)
				v.reviewTrack(it.ID).lastRunSeq = f.Seq
			}
		}

	case FactItemCreated:
		var created ItemCreated
		if err := dec(&created); err != nil {
			return err
		}
		it := created.Item
		it.Conversation = created.ConversationLink
		if it.ID == "" {
			return fmt.Errorf("item 事缺少 id")
		}
		it.DependsOn = normalizeItemDependsOn(it.ID, it.DependsOn)
		if it.Steps == nil && it.Kind == "Story" {
			it.Steps = StepPlan(it.Env)
		} else if ensureReviewStep(&it) {
			v.legacySixStep[it.ID] = true
		}
		normalizeItemSteps(&it)
		if _, exists := v.Items[it.ID]; !exists {
			v.ItemOrder = append(v.ItemOrder, it.ID)
		}
		v.Items[it.ID] = &it

	case FactItemUpdated:
		var p ItemUpdated
		if err := dec(&p); err != nil {
			return err
		}
		it := v.Items[p.ID]
		// 已进入执行、已完成或子任务已开始的工作项拒绝被覆盖，保留原有交付状态与历史。
		if it == nil || !ItemIsUnstarted(v, it) {
			return nil
		}
		if p.Title != "" {
			it.Title = p.Title
		}
		if p.PT != nil {
			it.PT = *p.PT
		}
		if p.Owner != nil {
			it.Owner = *p.Owner
		}
		if p.Parent != nil {
			it.Parent = *p.Parent
		}
		if p.Type != nil && *p.Type != "" {
			it.Type = *p.Type
		}
		if p.Mode != nil && *p.Mode != "" {
			it.Mode = *p.Mode
		}
		if p.ClearAccept {
			it.Accept = nil
		} else if len(p.Accept) > 0 {
			it.Accept = p.Accept
		}
		if p.ClauseIDs != nil {
			it.ClauseIDs = *p.ClauseIDs
		}
		if p.ProtoPages != nil {
			it.ProtoPages = *p.ProtoPages
		}
		if p.ClearData {
			it.Data = nil
		} else if len(p.Data) > 0 {
			it.Data = p.Data
		}
		if p.ClearDependsOn {
			it.DependsOn = nil
		} else if len(p.DependsOn) > 0 {
			it.DependsOn = normalizeItemDependsOn(it.ID, p.DependsOn)
		}
		if p.ClearAcceptBy {
			it.AcceptBy = ""
		} else if p.AcceptBy != "" {
			it.AcceptBy = p.AcceptBy
		}
		if p.ClearComplyBy {
			it.ComplyBy = ""
		} else if p.ComplyBy != "" {
			it.ComplyBy = p.ComplyBy
		}

	case FactItemDeleted:
		var p ItemDeleted
		if err := dec(&p); err != nil {
			return err
		}
		it := v.Items[p.ID]
		// 仅允许回放删除未开始项；若重放时发现已开始或存在已开始子任务则忽略，保护交付历史。
		if it == nil || !ItemIsUnstarted(v, it) {
			return nil
		}
		removed := map[string]bool{p.ID: true}
		delete(v.Items, p.ID)
		delete(v.legacySixStep, p.ID)
		delete(v.itemReview, p.ID)
		for _, cid := range p.CascadeIDs {
			if child := v.Items[cid]; child != nil && ItemSelfUnstarted(child) {
				removed[cid] = true
				delete(v.Items, cid)
				delete(v.legacySixStep, cid)
				delete(v.itemReview, cid)
			}
		}
		for cid, child := range v.Items {
			if child != nil && child.Parent == p.ID && ItemSelfUnstarted(child) {
				removed[cid] = true
				delete(v.Items, cid)
				delete(v.legacySixStep, cid)
				delete(v.itemReview, cid)
			}
		}
		if len(v.ItemOrder) > 0 {
			kept := make([]string, 0, len(v.ItemOrder))
			for _, id := range v.ItemOrder {
				if !removed[id] {
					kept = append(kept, id)
				}
			}
			v.ItemOrder = kept
		}

	case FactItemSource:
		// 只覆盖来源状态，不动 Run/St/Version/Tag。
		//
		// 为什么必须分开写：issue 在 Git 上被关掉，只是「来源关闭」；
		// 这条工作项已经跑过的交付、打过的 tag、留下的测试结果都还是发生过的事。
		// 若把整条 Item 重写一遍，关一条 issue 就等于抹掉交付历史（FR-009）。
		var p struct {
			ID     string      `json:"id"`
			Source *ItemSource `json:"source"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		it := v.Items[p.ID]
		if it == nil || p.Source == nil {
			// 工作项还不存在时不凭空造一条：来源是某条已有工作项的属性。
			return nil
		}
		cur := it.Source
		if cur == nil {
			cur = &ItemSource{Kind: p.Source.Kind}
			if cur.Kind == "" {
				cur.Kind = "issue"
			}
		}
		// 合并而不是替换：这次同步可能只带了 state 与 revision，编号、链接与类型
		// 在早先那次同步里已经记过，不能因为这次没带就丢掉。
		if p.Source.Kind != "" {
			cur.Kind = p.Source.Kind
		}
		if p.Source.Provider != "" {
			cur.Provider = p.Source.Provider
		}
		if p.Source.Repo != "" {
			cur.Repo = p.Source.Repo
		}
		if p.Source.Number != "" {
			cur.Number = p.Source.Number
		}
		if p.Source.Title != "" {
			cur.Title = p.Source.Title
		}
		if p.Source.URL != "" {
			cur.URL = p.Source.URL
		}
		if p.Source.Revision != "" {
			cur.Revision = p.Source.Revision
		}
		if p.Source.State != "" {
			cur.State = p.Source.State
		}
		if p.Source.Type != "" {
			cur.Type = p.Source.Type
		}
		if p.Source.TypeFrom != "" {
			cur.TypeFrom = p.Source.TypeFrom
		}
		// 指派人可能被清空（平台上取消指派）：这次同步带了字段就整组覆盖。
		if p.Source.Assignees != nil {
			cur.Assignees = p.Source.Assignees
		}
		if p.Source.ReadAt != "" {
			cur.ReadAt = p.Source.ReadAt
		}
		if p.Source.Reason != nil {
			cur.Reason = p.Source.Reason
		}
		it.Source = cur

	case FactItemAdmitted:
		// 准入放行。它不改 run（run 是 workflow 的事），只记「判过什么、哪几项没判全」。
		// waivers 为空 = 五项全过；非空 = 软项没过，页面要挂黄条。
		var p struct {
			ID      string   `json:"id"`
			Waivers []string `json:"waivers"`
			By      string   `json:"by"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil {
			by := p.By
			if by == "" {
				by = f.Actor
			}
			it.Admit = &AdmitInfo{St: "admitted", Waivers: p.Waivers, By: by, At: f.At}
		}

	case FactItemAdmitRejected:
		// 被入口拒掉：不产生 item.run.started，也就没有半条链。
		// 这条事实是「为什么没发起」的唯一凭据——说完三行话之后还得能查到。
		var p struct {
			ID      string   `json:"id"`
			Reasons []string `json:"reasons"`
			By      string   `json:"by"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil {
			by := p.By
			if by == "" {
				by = f.Actor
			}
			it.Admit = &AdmitInfo{St: "rejected", Reasons: p.Reasons, By: by, At: f.At}
		}

	case FactItemInputs:
		// 补的是准入输入，不是准入结论：结论只在真正发起时重判一次。
		// 空数组不覆盖已有值——「这次只补了数据范围」不该把责任人清空。
		var p struct {
			ID       string   `json:"id"`
			Accept   []string `json:"accept"`
			Data     []string `json:"data"`
			AcceptBy string   `json:"acceptBy"`
			ComplyBy string   `json:"complyBy"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil {
			if len(p.Accept) > 0 {
				it.Accept = p.Accept
			}
			if len(p.Data) > 0 {
				it.Data = p.Data
			}
			if p.AcceptBy != "" {
				it.AcceptBy = p.AcceptBy
			}
			if p.ComplyBy != "" {
				it.ComplyBy = p.ComplyBy
			}
		}

	case FactItemNote:
		var p ItemNote
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil && strings.TrimSpace(p.Text) != "" {
			if p.Kind == "" {
				p.Kind = "user"
			}
			if p.By == "" {
				p.By = f.Actor
			}
			p.At = f.At
			p.Seq = f.Seq
			if (p.Action == "ai_specify" || p.Action == "ai_plan" || p.Action == "repo_tasks_pull") && isSpecOutput(p) {
				if it.specNotes == nil {
					it.specNotes = map[string]ItemNote{}
				}
				it.specNotes[p.Action] = p
			}
			it.Notes = append(it.Notes, p)
			// 仅保留最近 100 条在投影视图中，避免长会话撑大状态响应；完整记录仍在账本事实流。
			if len(it.Notes) > 100 {
				it.Notes = it.Notes[len(it.Notes)-100:]
			}
			if p.Kind == "ai" && p.Action == "ai_review" {
				tr := v.reviewTrack(it.ID)
				tr.reviewSeq = f.Seq
				tr.reviewText = p.Text
				tr.reviewAt = f.At
			} else if p.Action == "ai_review_skipped" {
				tr := v.reviewTrack(it.ID)
				tr.skippedSeq = f.Seq
				tr.skippedAt = f.At
			}
		}

	case FactItemRunStarted:
		var p struct {
			ID string `json:"id"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil {
			// 发起 = 开新一轮，不是「从上次断点续跑」：步骤状态、上一轮的发布结果
			// （tag / version / url）和阻塞原因全部清空。
			// 否则会出现 step=0 但步骤仍标 done、或 run=running 却挂着旧 tag 的矛盾投影。
			ensureReviewStep(it)
			it.Run = "running"
			it.St = "doing"
			it.Step = 0
			it.Tag, it.Version, it.URL = "", "", ""
			it.Blocked, it.BlockedBy = "", ""
			it.Failed, it.FailedStatus = "", ""
			for i := range it.Steps {
				it.Steps[i].St = "todo"
				it.Steps[i].At = ""
			}
			v.reviewTrack(it.ID).lastRunSeq = f.Seq
		}

	case FactItemStepDone:
		var p struct {
			ID   string `json:"id"`
			Step int    `json:"step"`
			K    string `json:"k,omitempty"`
			St   string `json:"st,omitempty"`
			At   string `json:"at"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil && len(it.Steps) > 0 {
			idx := p.Step
			if p.K != "" {
				if found := stepIndexByKey(it.Steps, p.K); found >= 0 {
					idx = found
				}
			} else {
				// 历史 6 步与上一版 7 步（#IL289Z）账本的 build 步均为无 key 的 step=4；
				// 新版流水线为每步写入语义键 k，因此无 key 的 step=4 统一映射到 build 步，
				// 历史 6 步无 key 的 step>=5 映射到原 tag 步（现下标 +1）（#IL28MS）。
				if idx == 4 {
					if buildIdx := stepIndexByKey(it.Steps, "build"); buildIdx >= 0 {
						idx = buildIdx
					}
				} else if v.legacySixStep[it.ID] && idx >= 5 {
					idx++
				}
			}
			if idx >= 0 && idx < len(it.Steps) {
				st := p.St
				if st == "" {
					st = "done"
				}
				it.Steps[idx].St = st
				it.Steps[idx].At = p.At
				if st != "blocked" && idx+1 > it.Step {
					it.Step = idx + 1
				} else if st == "blocked" && it.Step < idx {
					it.Step = idx
				}
				if it.Steps[idx].K == "review" {
					v.reviewTrack(it.ID).explicitReviewSeq = f.Seq
				}
			}
		}

	case FactItemRunFailed:
		var p struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Reason string `json:"reason"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil {
			// 只对「还在跑」的那一轮生效：失败事实晚于重跑起始到达时，
			// 不能把新一轮又打回失败。
			if it.Run == "running" {
				it.Run = "failed"
				it.St = "done"
				it.Failed = p.Reason
				it.FailedStatus = p.Status
			}
		}

	case FactItemWaiting:
		var p struct {
			ID string `json:"id"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil && it.Run != "tagged" && it.Run != "published" {
			it.Run = "waiting"
			// 历史 6 步/旧 7 步账本在 build 完成后落 item.waiting；
			// 若 build 已完成而当前步骤仍未对齐至人工闸 tag（下标 n-1），推进至 tag。
			if last := len(it.Steps) - 1; last > 0 && it.Steps[last].K == "tag" && it.Step < last {
				if buildIdx := stepIndexByKey(it.Steps, "build"); buildIdx >= 0 && it.Steps[buildIdx].St == "done" {
					it.Step = last
				}
			}
		}

	case FactItemPublished:
		var p struct {
			ID      string `json:"id"`
			Version string `json:"version"`
			Tag     string `json:"tag"`
			URL     string `json:"url"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil {
			it.Run = "published"
			it.St = "done"
			it.Version, it.Tag, it.URL = p.Version, p.Tag, p.URL
		}

	case FactItemVerified:
		// 机器五步跑完：能交付了，但还没打 tag（没进发布编排池）。
		var p struct {
			ID      string `json:"id"`
			Version string `json:"version"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil {
			// 只有脚手架检查当证据时（scope=scaffold，按约定也是 1/1 通过）不能说「能交付了」：
			// 那一步只证明了工程骨架能跑，业务根本没验证。工作流照样会写 item.verified，
			// 投影这边据测试证据把它落成「等打 tag」的 waiting，并保留当前步骤号——
			// 否则刚发起的工作项一两个步骤之内就变成「已完成」，需求池上没人看得出它还在跑（#161）。
			// 只认「这一项自己的、对得上这一版提交的」脚手架检查：别的项的检查按约定也是 1/1，
			// 拿它当证据等于没验。对不上本项时走下面的常规分支（有 item.verified 就算能交付）。
			scaffoldOnly := v.Test != nil && v.Test.ItemID == it.ID &&
				v.Test.Commit == p.Version && v.Test.Scope == domain.TestScopeScaffold
			if scaffoldOnly {
				// 「等打 tag」也要有测试证据才算数，而且只对还在跑的这一轮生效：
				// 清空重跑时 item.verified 往往晚于新一轮的 run.started 到达，
				// 不看 run 就会把刚发起的工作项又打回 waiting，时间线上也没了「正在做」那格。
				//
				// 当前步骤直接落到最后一步「打 tag」：账上的顺序往往是前四步的完成事实、
				// 测试、item.verified，构建那一步的完成事实最后才到（构建在测试之后才产出）。
				// 不在这里落下，读到的就是构建那格待做、Step 停在打 tag 之外（#161 验收：
				// 跑完了仍显示做了一半）。
				//
				// 门槛是「测试这一步已经落完成事实」：Step 是下一条待做步骤的序号，
				// 测试（第 4 步，下标 3）落了 done 之后 Step 正好是 4。以前写成 3，
				// 测试一落账这条就作废，工作项停在「第 6/6 步 打 tag 进池」永远执行中
				// ——机器五步其实已经跑完（#161 验收：执行中一直不变成等打 tag）。
				//
				// run 换成 waiting：等打 tag 的人要看得出来「它跑完了、在等我」，
				// 留着 running 会一直显示执行中，页面还会给出「介入」这种对跑完的项没意义的动作。
				last := len(it.Steps) - 1
				if last < 4 || it.Step < 4 || (it.Version != "" && it.Version != p.Version) {
					break
				}
				// 新流程会先写 item.waiting，随后写 item.verified。仍需从后者绑定提交，
				// 让对应的 tag.created 完成人工闸。旧账本的待发布步骤沿用原口径。
				currentTagGate := it.Steps[last].K == "tag"
				if it.Run != "running" && !(it.Run == "waiting" && currentTagGate) {
					break
				}
				it.Steps[3].St = "done"
				it.Steps[3].At = v.Test.At
				it.Run = "waiting"
				it.St = "done"
				if currentTagGate {
					it.Version = p.Version
				}
				// 构建那一步的完成事实可能已经在账上（Step 已越过它），也可能还没到：
				// 测试之后落账的步骤一律记成做完，当前步骤推到打 tag（下标 n-1）为止，
				// 别推过它——推过头页面就把「已完成」写出来，而它其实在等人打 tag。
				for i := 4; i < last; i++ {
					if it.Steps[i].K == "review" {
						// AI 代码评审步不由脚手架测试强行标为 done，留给后续平滑推导决定 done / blocked / skipped。
						continue
					}
					it.Steps[i].St = "done"
					it.Steps[i].At = v.Test.At
				}
				if it.Step < last {
					it.Step = last
				}
				// 人工验收可在构建产物就绪时完成，tag 事实可能早于活动收口。
				v.linkItemTag(it)
				break
			}
			v.requestRepairRetest(it, p.Version)
			it.Run = "verified"
			it.St = "done"
			if p.Version != "" {
				it.Version = p.Version
			}
			if n := len(it.Steps); n > 0 {
				it.Step = n - 1
			}
			v.linkItemTag(it)
		}

	case FactItemBlocked:
		var p struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
			By     string `json:"by"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil {
			it.Run = "blocked"
			it.Blocked = p.Reason
			it.BlockedBy = p.By
		}

	case FactPublishDecided:
		// 决定本身不改投影：等 workflow 打出 tag、落 item.published 才算数。
		// 这条事实只用于审计「谁在什么时候点了发布」。
		var p struct {
			ID      string `json:"id"`
			Approve bool   `json:"approve"`
			By      string `json:"by"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		if it := v.Items[p.ID]; it != nil && !p.Approve {
			it.Run = "blocked"
			it.Blocked = "发布被拒"
			it.BlockedBy = p.By
		}

	case FactPrototypeImported:
		var p PrototypeImport
		if err := dec(&p); err != nil {
			return err
		}
		p.Seq, p.By, p.At = f.Seq, f.Actor, f.At
		v.ProtoImports = append(v.ProtoImports, p)

	case FactAnnotationAdded:
		var a Anno
		if err := dec(&a); err != nil {
			return err
		}
		v.Annos = append(v.Annos, a)

	case FactRoleSwitch:
		// 不影响投影状态：角色是会话级的，不写进账本。

	case FactUnitCreated:
		// 交付单元构成：pbc / agent / hybrid。一条事实定终身，不允许改——
		// 「同一个 PBC 从 pbc 变 hybrid」在账本里就是两个不同的交付物。
		var p struct {
			Kind        string `json:"kind"`
			AgentID     string `json:"agentId"`
			Name        string `json:"name"`
			RegistrySeq int    `json:"registrySeq"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		// 单元轨迹的写入顺序可能不同于登记顺序，迟到的旧登记不能覆盖新登记。
		if p.RegistrySeq < v.registrySeq {
			break
		}
		v.registrySeq = p.RegistrySeq
		k := domain.ParseKind(p.Kind)
		if !k.Valid() {
			return fmt.Errorf("unit 事的 kind 非法：%q", p.Kind)
		}
		v.Kind, v.AgentID = k.String(), p.AgentID
		if p.Name != "" {
			v.Name = p.Name
		}

	case FactSvcVerified:
		var sv domain.SvcVerify
		if err := dec(&sv); err != nil {
			return err
		}
		v.SvcVerify = &sv

	case FactAcceptanceE2ERun:
		var e E2EVerifyResult
		if err := dec(&e); err != nil {
			return err
		}
		e.At, e.By = f.At, f.Actor
		if v.E2EByCommit == nil {
			v.E2EByCommit = map[string]*E2EVerifyResult{}
		}
		v.E2EByCommit[e.Commit], v.E2E = &e, &e
	case FactVisualDiffRun:
		var d VisualDiffResult
		if err := dec(&d); err != nil {
			return err
		}
		d.At, d.By = f.At, f.Actor
		if v.VisualDiffsByCommit == nil {
			v.VisualDiffsByCommit = map[string]*VisualDiffResult{}
		}
		for i := range d.Pages {
			d.Pages[i].Waived = false
			d.Pages[i].WaiveReason = ""
		}
		d.recount()
		v.VisualDiffsByCommit[d.Commit], v.VisualDiff = &d, &d
	case FactVisualDiffWaived:
		var w VisualWaiver
		if err := dec(&w); err != nil {
			return err
		}
		if d := v.VisualDiffsByCommit[w.Commit]; d != nil && w.Reason != "" && v.VisualUnhandledFor(w.Commit) != nil {
			for i := range d.Pages {
				p := &d.Pages[i]
				if p.PageID == w.PageID && !p.Passed {
					p.Waived = true
					p.WaiveReason = w.Reason
				}
			}
			d.recount()
		}

	case FactContractDaprVerified:
		var result ContractDaprVerifyResult
		if err := dec(&result); err != nil {
			return err
		}
		if v.ContractDaprByCommit == nil {
			v.ContractDaprByCommit = map[string]*ContractDaprVerifyResult{}
		}
		if len(v.Commits) > 0 && v.Commits[0].No == result.Commit {
			v.ContractDapr = &result
		}
		v.ContractDaprByCommit[result.Commit] = &result
	case FactSecurityScanRun:
		var result SecurityScanResult
		if err := dec(&result); err != nil {
			return err
		}
		result.Unit = v.PBC
		if v.SecurityScansByCommit == nil {
			v.SecurityScansByCommit = map[string]*SecurityScanResult{}
		}
		if len(v.Commits) > 0 && v.Commits[0].No == result.Commit {
			v.SecurityScan = &result
		}
		v.SecurityScansByCommit[result.Commit] = &result
	case FactTestRun:
		var p struct {
			Execution *domain.ExecutionPlan `json:"execution"`
			ID        string                `json:"id"`
			Commit    string                `json:"commit"`
			Pass      int                   `json:"pass"`
			Total     int                   `json:"total"`
			Failures  []string              `json:"failures"`
			Passed    []string              `json:"passed"`
			Scope     string                `json:"scope"`
			Sandbox   string                `json:"sandbox"`
			By        string                `json:"by"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		tr := &TestResult{
			ItemID: p.ID, Commit: p.Commit, Pass: p.Pass, Total: p.Total, Execution: p.Execution,
			Failures: p.Failures, Passed: p.Passed, Scope: p.Scope, Sandbox: p.Sandbox, At: f.At, By: p.By,
		}
		v.Test = tr
		if tr.Commit != "" {
			if v.TestsByCommit == nil {
				v.TestsByCommit = map[string]*TestResult{}
			}
			v.TestsByCommit[tr.Commit] = tr
		}
		if tr.ItemID != "" {
			if v.TestsByItem == nil {
				v.TestsByItem = map[string]*TestResult{}
			}
			v.TestsByItem[tr.ItemID] = tr
		}

	case FactCapabilityManifestSaved:
		// 保存时已经校验并补齐默认值，重放不依赖当前版本的校验策略。
		var record domain.CapabilityManifestRecord
		if err := dec(&record); err != nil {
			return err
		}
		v.CapabilityManifest = &record

	case FactBRDSaved:
		// BRD 是项目级制品，不进 PBC 的版本树；这里只保留「最近一次保存」的指针，
		// 完整版本线在 ProjectBRD 里。

	case FactCheckDefined:
		var p struct {
			Commit string         `json:"commit"`
			Items  []domain.Check `json:"items,omitempty"`
			// 老事实把清单放在 checks 里，两种都认。
			Checks []domain.Check `json:"checks,omitempty"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		items := append(append([]domain.Check(nil), p.Items...), p.Checks...)
		// 旧式清单（无 commit）以首次落账时的 HEAD 为归属，后续提交不能沿用。
		if len(v.Checks) == 0 && len(items) > 0 && p.Commit == "" && len(v.Commits) > 0 {
			v.CheckCommit = v.Commits[0].No
		}
		// 带 commit 的是「整份清单」：它描述这一版要验哪几条，
		// 顶掉旧的整份，而不是和旧条目混在一起——混着就会出现
		// 「三条验过了、两条还是上一版的」这种谁也解释不清的清单。
		prev := map[string]domain.Check{}
		for _, c := range v.Checks {
			prev[c.ID] = c
		}
		fresh := p.Commit != ""
		out := v.Checks
		if fresh {
			out = nil
		}
		for _, c := range items {
			if c.ST == "" {
				c.ST = domain.CheckTodo
			}
			if c.Commit == "" {
				c.Commit = p.Commit
			}
			if !fresh {
				// 旧式逐条清单：覆盖同 ID 条目，并让它重新成为待判。
				delete(v.checkDecisions, c.ID)
			}
			if fresh {
				// 同一条、针对同一个提交、已经判过：保留结论。
				// 清单重出一遍不该把「验过了」打回 todo。
				if old, ok := prev[c.ID]; ok && old.Commit == c.Commit && old.ST != domain.CheckTodo {
					c.ST = old.ST
				}
				out = append(out, c)
				continue
			}
			replaced := false
			for i := range out {
				if out[i].ID == c.ID {
					out[i] = c
					replaced = true
				}
			}
			if !replaced {
				out = append(out, c)
			}
		}
		v.Checks = out
		if fresh {
			// 旧提交可以在验证阶段补落整份清单。验证页和判定接口
			// 都需要读到这条事实锁定的提交号。
			v.CheckCommit = p.Commit
		}

	case FactCheckDecided:
		var p struct {
			ID     string `json:"id"`
			ST     string `json:"st"`
			Commit string `json:"commit"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		checks := &v.Checks
		if p.Commit != "" {
			if len(v.Commits) == 0 || v.Commits[0].No != p.Commit {
				break // 并发提交之后落下的旧判定不能改变新 HEAD 的进度。
			}
			if len(v.commitChecks) > 0 {
				checks = &v.commitChecks
			}
		}
		out, err := domain.DecideCheck(*checks, p.ID, p.ST)
		if err != nil {
			return err
		}
		*checks = out
		decision := v.checkDecisions[p.ID]
		decision.seq = f.Seq
		if p.ST == domain.CheckFail {
			decision.lastFailure = f.Seq
		}
		v.checkDecisions[p.ID] = decision

	case FactCheckAIReviewed:
		var p CheckAIReviewBatch
		if err := dec(&p); err != nil {
			return err
		}
		if p.Commit != "" && len(v.Commits) > 0 && v.Commits[0].No != p.Commit {
			break // 旧提交的 AI 预审不污染新 HEAD。
		}
		if v.CheckAIReviews == nil || v.CheckAIReviewCommit != p.Commit {
			v.CheckAIReviews = make(map[string]domain.CheckAIReview, len(p.Reviews))
			v.CheckAIReviewCommit = p.Commit
		}
		for _, rev := range p.Reviews {
			if strings.TrimSpace(rev.ID) == "" {
				continue
			}
			rev.Verdict = domain.NormalizeCheckAIVerdict(rev.Verdict)
			if rev.Model == "" {
				rev.Model = p.Model
			}
			if rev.At == "" {
				rev.At = p.At
			}
			v.CheckAIReviews[rev.ID] = rev
		}

	case FactDefect:
		var d domain.Defect
		if err := dec(&d); err != nil {
			return err
		}
		if d.PBC == "" {
			d.PBC = v.PBC
		}
		// 缺陷事实本身不带 issue 引用：引用是之后写回的独立事实，
		// 由下面的 defect.issue 分支并上来。这里若带上，说明事实里塞了别的东西。
		v.Defects = append(v.Defects, d)

	case FactDefectIssue:
		// 把「缺陷 → 仓库 issue」的引用并回对应缺陷。
		//
		// 只动缺陷上的 Issue 字段，不改标题、严重级、修复项，也不碰工作项状态与交付历史：
		// 写回 issue 不改变「这条缺陷是什么」，只补上「它在仓库里是哪一条」。
		var p struct {
			Defect string              `json:"defect"`
			Issue  *domain.DefectIssue `json:"issue"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		if p.Issue == nil {
			return nil
		}
		found := false
		for i := range v.Defects {
			if v.Defects[i].ID != p.Defect {
				continue
			}
			ref := *p.Issue
			if ref.At == "" {
				ref.At = f.At
			}
			if ref.By == "" {
				ref.By = f.Actor
			}
			// 同一条 issue 的后续事实只更新它带来的字段：编号相同就不换链接、
			// 不丢先到的回写时间。这次没带 URL 只说明它只同步了状态，不是「链接没了」。
			if v.Defects[i].Issue != nil && v.Defects[i].Issue.Number == ref.Number {
				prior := *v.Defects[i].Issue
				if ref.Provider == "" {
					ref.Provider = prior.Provider
				}
				if ref.Repo == "" {
					ref.Repo = prior.Repo
				}
				if ref.URL == "" {
					ref.URL = prior.URL
				}
				if ref.Key == "" {
					ref.Key = prior.Key
				}
				if ref.State == "" {
					ref.State = prior.State
				}
				if ref.By == "" {
					ref.By = prior.By
				}
				if ref.CommentedAt == "" {
					ref.CommentedAt = prior.CommentedAt
				}
				if ref.CommentError == "" {
					ref.CommentError = prior.CommentError
				}
				if ref.At == "" {
					ref.At = prior.At
				}
			}
			v.Defects[i].Issue = &ref
			found = true
		}
		if !found {
			// 缺陷还没落账时不凭空造一条：引用是某条已有缺陷的属性。
			return nil
		}

	case FactDefectIssueSynced, FactDefectIssueFailed:
		// 交付完成后回写 issue 的结果（Gitee #IL2RJ4）。成功记时间与状态，
		// 失败只记原因——失败不得改写成「已同步」。
		var p struct {
			Defect string `json:"defect"`
			State  string `json:"state"`
			URL    string `json:"url"`
			Error  string `json:"error"`
		}
		if err := dec(&p); err != nil {
			return err
		}
		for i := range v.Defects {
			if v.Defects[i].ID != p.Defect || v.Defects[i].Issue == nil {
				continue
			}
			if f.Type == FactDefectIssueFailed {
				v.Defects[i].Issue.CommentError = p.Error
				continue
			}
			v.Defects[i].Issue.CommentError = ""
			if p.State != "" {
				v.Defects[i].Issue.State = p.State
			}
			if p.URL != "" {
				v.Defects[i].Issue.URL = p.URL
			}
			v.Defects[i].Issue.CommentedAt = f.At
		}

	case FactVerifyChat:
		var p VerifyChat
		if err := dec(&p); err != nil {
			return err
		}
		v.Chats = append(v.Chats, p)

	case FactRepoCommitted:
		var p RepoSyncRecord
		if err := dec(&p); err != nil {
			return err
		}
		if p.RepoCommit != "" || p.Repo != "" {
			if p.At == "" {
				p.At = f.At
			}
			if p.By == "" {
				p.By = f.Actor
			}
			rec := p
			v.LastRepoSync = &rec
		}
	}
	return nil
}

// isAbnormalItemRun 识别明显异常或返工态：这类工作项即使挂着提交号也不应随打 tag 归档为已交付。
func isAbnormalItemRun(run string) bool {
	switch strings.TrimSpace(run) {
	case "failed", "blocked", "reworking":
		return true
	default:
		return false
	}
}

// isReadyForTagRollup 判断早于当前打 tag 提交的历史工作项是否处于「已完成待打 tag」状态：
// 仅放行 verified / waiting，以及 run 为空但 st 已为 done 的工作项；
// 任何 failed / blocked / running / reworking / idea / queued / pending / 未开始项一律跳过（#IL2BYW）。
func isReadyForTagRollup(it *Item) bool {
	if it == nil || strings.TrimSpace(it.Tag) != "" {
		return false
	}
	switch strings.TrimSpace(it.Run) {
	case "verified", "waiting":
		return true
	case "":
		return strings.TrimSpace(it.St) == "done"
	default:
		return false
	}
}

// applyItemTag 将工作项及其名下尚未打 tag 的子任务一并归档为指定 tag，
// 同步置 run="tagged"、st="done" 并收口最后一步 tag 闸。
// 不依赖 v.tagsByCommit[it.Version]，使历史提交上的已完成 Story 能随后续提交的 tag 累积归档（#IL2BYW）。
func (v *View) applyItemTag(it *Item, tag commitTag) {
	if it == nil || strings.TrimSpace(tag.name) == "" {
		return
	}
	it.Run, it.St, it.Tag = "tagged", "done", tag.name
	if last := len(it.Steps) - 1; last >= 0 && it.Steps[last].K == "tag" {
		it.Steps[last].St = "done"
		it.Steps[last].At = tag.at
	}
	for _, child := range v.Items {
		if child == nil || child.ID == it.ID || child.Parent != it.ID {
			continue
		}
		if strings.TrimSpace(child.Tag) != "" || child.Run == "published" {
			continue
		}
		child.Run, child.St, child.Tag = "tagged", "done", tag.name
		if child.Version == "" && it.Version != "" {
			child.Version = it.Version
		}
		if last := len(child.Steps) - 1; last >= 0 && child.Steps[last].K == "tag" {
			child.Steps[last].St = "done"
			child.Steps[last].At = tag.at
		}
	}
}

// earliestTagCoveringCommit 在 v.Commits（新在前、旧在后）中查找覆盖 commitNo 的最早 tag：
// 从 commitNo 所在位置向更新的提交扫描，命中第一个带 tag 的提交即返回；
// 若 commitNo 不在 v.Commits 中则返回 false，避免误挂无关提交的 tag。
func (v *View) earliestTagCoveringCommit(commitNo string) (commitTag, bool) {
	if commitNo == "" || len(v.tagsByCommit) == 0 {
		return commitTag{}, false
	}
	idx := -1
	for i := range v.Commits {
		if v.Commits[i].No == commitNo {
			idx = i
			break
		}
	}
	if idx < 0 {
		return commitTag{}, false
	}
	for i := idx; i >= 0; i-- {
		if tag, ok := v.tagsByCommit[v.Commits[i].No]; ok && strings.TrimSpace(tag.name) != "" {
			return tag, true
		}
	}
	return commitTag{}, false
}

// linkItemTag 只按真实 tag 事实和工作项绑定的提交更新人工闸，并支持乱序重放时匹配最早覆盖该提交的 tag。
// 工作项一旦关联到真实 tag 即进入已交付态，同步将 st 置为 done 并联动未打 tag 的子任务，
// 根除 run="tagged" 却残留 st="todo"/"doing" 的矛盾投影（#IL29HN / #IL2BYW）。
func (v *View) linkItemTag(it *Item) {
	if it == nil || strings.TrimSpace(it.Version) == "" || strings.TrimSpace(it.Tag) != "" || it.Run == "published" {
		return
	}
	if tag, ok := v.tagsByCommit[it.Version]; ok && strings.TrimSpace(tag.name) != "" {
		if !isAbnormalItemRun(it.Run) {
			v.applyItemTag(it, tag)
		}
		return
	}
	if !isReadyForTagRollup(it) {
		return
	}
	if tag, ok := v.earliestTagCoveringCommit(it.Version); ok {
		v.applyItemTag(it, tag)
	}
}

func (v *View) reviewTrack(itemID string) *itemReviewTrack {
	if v.itemReview == nil {
		v.itemReview = map[string]*itemReviewTrack{}
	}
	tr := v.itemReview[itemID]
	if tr == nil {
		tr = &itemReviewTrack{}
		v.itemReview[itemID] = tr
	}
	return tr
}

// reconcileItemReviewSteps 在全量重放完成后平滑推导第 5/7 步「AI 代码评审」与第 6/7 步「构建产物」的状态（#IL28MS）：
//   - 运行中且 test 已落账（step == reviewIdx）：将 review 置为 doing；
//   - 运行中且 review 已通过/跳过（step == buildIdx）：将 build 置为 doing；
//   - 已有当前轮（或历史项）AI 评审报告：按真实评审结论置为 done / blocked 并回填实际时间；
//   - 已构建/待打 tag/已打 tag/已发布但无评审报告的历史项：将 review 置为 skipped，保持零错位。
func (v *View) reconcileItemReviewSteps() {
	for _, it := range v.Items {
		if it == nil || len(it.Steps) == 0 {
			continue
		}
		reviewIdx := stepIndexByKey(it.Steps, "review")
		if reviewIdx < 0 {
			continue
		}
		buildIdx := stepIndexByKey(it.Steps, "build")
		tr := v.itemReview[it.ID]
		var lastRunSeq, reviewSeq, skippedSeq, explicitSeq int
		var reviewText, reviewAt, skippedAt string
		if tr != nil {
			lastRunSeq = tr.lastRunSeq
			reviewSeq = tr.reviewSeq
			reviewText = tr.reviewText
			reviewAt = tr.reviewAt
			skippedSeq = tr.skippedSeq
			skippedAt = tr.skippedAt
			explicitSeq = tr.explicitReviewSeq
		}
		if reviewSeq == 0 && len(it.Notes) > 0 {
			for i := len(it.Notes) - 1; i >= 0; i-- {
				n := it.Notes[i]
				if n.Kind == "ai" && n.Action == "ai_review" && strings.TrimSpace(n.Text) != "" {
					reviewText = n.Text
					reviewAt = n.At
					reviewSeq = 1
					break
				}
			}
		}

		if it.Run == "running" {
			if it.Step == reviewIdx && it.Steps[reviewIdx].St == "todo" {
				it.Steps[reviewIdx].St = "doing"
			} else if buildIdx >= 0 && it.Step == buildIdx && it.Steps[buildIdx].St == "todo" {
				it.Steps[buildIdx].St = "doing"
			} else if buildIdx >= 0 && it.Steps[buildIdx].St == "done" && it.Steps[reviewIdx].St == "todo" {
				// 兼容上一版 7 步（build 在 review 前）在途运行中项：build 已完成等待 review。
				it.Steps[reviewIdx].St = "doing"
				it.Step = reviewIdx
			}
			continue
		}

		hasFreshReview := reviewSeq > 0 && strings.TrimSpace(reviewText) != "" && (lastRunSeq == 0 || reviewSeq > lastRunSeq)
		if hasFreshReview && reviewSeq >= explicitSeq {
			verdict, _ := domain.ParseAIReviewVerdict(reviewText)
			if verdict == "changes_requested" {
				it.Steps[reviewIdx].St = "blocked"
			} else {
				it.Steps[reviewIdx].St = "done"
			}
			if reviewAt != "" && (it.Steps[reviewIdx].At == "" || reviewSeq > explicitSeq) {
				it.Steps[reviewIdx].At = reviewAt
			}
			continue
		}

		buildDone := buildIdx >= 0 && it.Steps[buildIdx].St == "done"
		pastReview := it.Run == "waiting" || it.Run == "verified" || it.Run == "tagged" || it.Run == "published" ||
			buildDone || it.Step > reviewIdx || (skippedSeq > 0 && skippedSeq > lastRunSeq)
		if pastReview && (it.Steps[reviewIdx].St == "todo" || it.Steps[reviewIdx].St == "doing") {
			it.Steps[reviewIdx].St = "skipped"
			if it.Steps[reviewIdx].At == "" && skippedSeq > lastRunSeq && skippedAt != "" {
				it.Steps[reviewIdx].At = skippedAt
			}
		}
	}
}

// 当关联修复完成时重验最新失败。修复完成前的提前判定不能代替重验。
func (v *View) requestRepairRetest(item *Item, version string) {
	r := item.Repair
	if r == nil || r.DecisionSeq == 0 || len(v.Commits) == 0 || version != v.Commits[0].No || v.Test == nil ||
		v.Test.ItemID != item.ID || v.Test.Commit != version || v.Test.Pass != v.Test.Total {
		return
	}
	// 「全过」不能只看 pass==total：脚手架检查按约定也是 1/1 通过，业务根本没验证。
	// 拿它当证据会把刚发起的工作项直接推成 verified 并清掉步骤状态
	// （#161 验收第 2 条：发起后立刻就是「已完成」、时间线上没有「正在做」的那一格）。
	if v.Test.Scope == domain.TestScopeScaffold {
		return
	}
	decision := v.checkDecisions[r.Check]
	if decision.lastFailure != r.DecisionSeq || (decision.seq != r.DecisionSeq && item.Run != "running") {
		return
	}
	checks := v.Checks
	if len(v.commitChecks) > 0 {
		checks = v.commitChecks
	} else if r.Commit != "" && v.CheckCommit != version {
		return // PBC 的历史清单须先绑定当前提交。
	}
	for i := range checks {
		if checks[i].ID == r.Check {
			checks[i].ST = domain.CheckTodo
			checks[i].RetestItem = item.ID
			return
		}
	}
}

// normalizeItemDependsOn 对工作项的显式前置依赖做确定性清洗：
// 去首尾空格、过滤空串、过滤自引用（不区分大小写）、按首次出现保序去重（不区分大小写）。
// 无有效依赖时统一返回 nil，确保旧账本与无依赖项在 JSON 序列化时省略 dependsOn 字段。
func normalizeItemDependsOn(selfID string, deps []string) []string {
	if len(deps) == 0 {
		return nil
	}
	self := strings.TrimSpace(selfID)
	seen := make(map[string]struct{}, len(deps))
	out := make([]string, 0, len(deps))
	for _, raw := range deps {
		dep := strings.TrimSpace(raw)
		if dep == "" {
			continue
		}
		if self != "" && strings.EqualFold(dep, self) {
			continue
		}
		key := strings.ToUpper(dep)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, dep)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type VisualWaiver struct {
	Commit string `json:"commit"`
	PageID string `json:"pageId"`
	Reason string `json:"reason"`
}
type VisualPageDiff struct {
	PageID         string  `json:"pageId"`
	Route          string  `json:"route"`
	Viewport       [2]int  `json:"viewport"`
	DiffPixels     int     `json:"diffPixels"`
	TotalPixels    int     `json:"totalPixels"`
	DiffRatio      float64 `json:"diffRatio"`
	MaxDiffRatio   float64 `json:"maxDiffRatio"`
	Passed         bool    `json:"passed"`
	Waived         bool    `json:"waived,omitempty"`
	WaiveReason    string  `json:"waiveReason,omitempty"`
	BaselineDigest string  `json:"baselineDigest,omitempty"`
	ActualDigest   string  `json:"actualDigest,omitempty"`
	DiffDigest     string  `json:"diffDigest,omitempty"`
}
type VisualDiffResult struct {
	Commit          string           `json:"commit"`
	Digest          string           `json:"digest,omitempty"`
	PrototypeDigest string           `json:"prototypeDigest"`
	Status          string           `json:"status"`
	UnhandledDiffs  int              `json:"unhandledDiffs"`
	MaxDiffRatio    float64          `json:"maxDiffRatio"`
	BrowserVersion  string           `json:"browserVersion,omitempty"`
	Pages           []VisualPageDiff `json:"pages,omitempty"`
	Error           string           `json:"error,omitempty"`
	At              string           `json:"at"`
	By              string           `json:"by"`
}
type E2EVerifyResult struct {
	Commit        string   `json:"commit"`
	Digest        string   `json:"digest,omitempty"`
	Status        string   `json:"status"`
	Pass          int      `json:"pass"`
	Total         int      `json:"total"`
	Failures      []string `json:"failures,omitempty"`
	ConsoleErrors int      `json:"consoleErrors,omitempty"`
	Sandbox       string   `json:"sandbox,omitempty"`
	At            string   `json:"at"`
	By            string   `json:"by"`
}

func (v *View) HTMLDigest() string {
	for i := len(v.ProtoImports) - 1; i >= 0; i-- {
		if p := v.ProtoImports[i]; p.MediaType == "text/html" {
			return p.Digest
		}
	}
	return ""
}

// 同一页面跨视口只需复核一次。新一轮结果不继承旧豁免。
func (d *VisualDiffResult) recount() {
	failed := map[string]bool{}
	for _, p := range d.Pages {
		if !p.Passed && !p.Waived {
			failed[p.PageID] = true
		}
	}
	d.UnhandledDiffs = len(failed)
}
func (v *View) VisualUnhandledFor(commit string) *int {
	d := v.VisualDiffsByCommit[commit]
	if d == nil || d.Status != "completed" || d.PrototypeDigest == "" || d.PrototypeDigest != v.HTMLDigest() || len(d.Pages) == 0 || !v.matchesBuild(commit, d.Digest) {
		return nil
	}
	for _, p := range d.Pages {
		if p.BaselineDigest == "" || p.ActualDigest == "" || p.DiffDigest == "" || p.TotalPixels <= 0 {
			return nil
		}
	}
	n := d.UnhandledDiffs
	return &n
}
func (v *View) matchesBuild(commit, digest string) bool {
	for _, c := range v.Commits {
		if c.No == commit {
			return digest == "" || c.Digest == digest
		}
	}
	return false
}
func (v *View) E2EEvidenceFor(commit string) *domain.E2EEvidence {
	e := v.E2EByCommit[commit]
	if e == nil || !v.matchesBuild(commit, e.Digest) {
		return nil
	}
	return &domain.E2EEvidence{Status: e.Status, Pass: e.Pass, Total: e.Total, Failures: e.Failures, ConsoleErrors: e.ConsoleErrors}
}

type MigrationHistory struct {
	Version  string `json:"version"`
	Checksum int64  `json:"checksum"`
	Success  bool   `json:"success"`
}

type MigrationDBCheck struct {
	Database        string             `json:"database"`
	Status          string             `json:"status"`
	AppliedVersions []string           `json:"appliedVersions,omitempty"`
	BaselineTag     string             `json:"baselineTag,omitempty"`
	BaselineCommit  string             `json:"baselineCommit,omitempty"`
	PreservedRows   int                `json:"preservedRows,omitempty"`
	DurationMS      int64              `json:"durationMs"`
	Error           string             `json:"error,omitempty"`
	History         []MigrationHistory `json:"history,omitempty"`
	SentinelHashes  []string           `json:"sentinelHashes,omitempty"`
}

type SeedIsolationCheck struct {
	Passed        bool     `json:"passed"`
	CheckedTables int      `json:"checkedTables"`
	LeakedTables  []string `json:"leakedTables,omitempty"`
	ArtifactClean bool     `json:"artifactClean"`
	Detail        string   `json:"detail,omitempty"`
}

type PGConstraintCheck struct {
	Extensions       []string `json:"extensions,omitempty"`
	PartialIndexes   int      `json:"partialIndexes"`
	ExclusionCount   int      `json:"exclusionCount"`
	CheckConstraints int      `json:"checkConstraints"`
}

type MigrationVerifyResult struct {
	Commit        string             `json:"commit"`
	Dialect       string             `json:"dialect"`
	EngineVersion string             `json:"engineVersion,omitempty"`
	Status        string             `json:"status"`
	EmptyDB       MigrationDBCheck   `json:"emptyDb"`
	BaselineDB    MigrationDBCheck   `json:"baselineDb"`
	SeedIsolation SeedIsolationCheck `json:"seedIsolation"`
	PGConstraints *PGConstraintCheck `json:"pgConstraints,omitempty"`
	At            string             `json:"at"`
	By            string             `json:"by"`
}
