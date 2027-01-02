// Package wf 是 L3 的编排层：Dapr Workflow 定义「做什么、什么顺序」，
// activity 才是真正干活的地方。
//
// 一条铁律：workflow 函数里不读时钟、不读环境、不碰 IO——
// 它会被重放（replay），任何非确定性都会让回放与原始执行分叉。
// 所有副作用（写事实、调外部系统）只允许出现在 activity 里。
package wf

import (
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// UnitInfo 是一个交付单元的登记信息（名字与构成）。
//
// 生成制品时需要它：代码制品长什么样取决于单元是 PBC（可编译的服务）
// 还是 Agent（编排定义）。
type UnitInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	AgentID string `json:"agentId,omitempty"`
	Profile string `json:"profile,omitempty"`
	// Proj 是所属项目：自动提交到该项目的 Git 仓库时要用（#229）。
	Proj string `json:"proj,omitempty"`
}

// GenerationInput 是生成制品时从工作项账本读取的业务输入。
type GenerationInput struct {
	Unit   UnitInfo
	Title  string
	Change string
	Accept []string
	ADText string
	// ADContract 是已确认的结构化 AD 契约（Gitee #IL2RJA）：只有人确认且校验通过时才有值。
	// 代码生成以它为准；nil 表示回退到 ADText，回退原因写在 ADStructure。
	ADContract *domain.ADContract `json:"adContract,omitempty"`
	// ADVersion 是这一版 AD 的版本号：契约的追溯链要写清「代码 ← 契约 ← 哪一版 AD」。
	ADVersion string `json:"adVersion,omitempty"`
	// ADStructure 是「这一版 AD 的契约以谁为准」的结论（含未确认草稿与回退原因）。
	ADStructure *domain.ADResolution `json:"adStructure,omitempty"`
	// ADAuthorization 是这次生成所依据的授权结论（Gitee #IL48ZS T6）。
	// Authorized=true 时 ADVersion/ADContract 指的就是授权的那一版与那一份内容；
	// LegacyAuthorization=true 表示没有授权事实的旧单元走了迁移口径。
	ADAuthorization     *domain.ADAuthorizationState `json:"adAuthorization,omitempty"`
	LegacyAuthorization bool                         `json:"legacyAuthorization,omitempty"`
	// AuthorizationBlock 是严格口径下当前未授权时的阻断（Gitee #IL48ZS T6）。
	// 非 nil 表示这次生成不得产出任何制品：调用方必须把 code 与原因原样报出去，
	// 而不是把 ADContract 置空、回退到 AD 正文继续生成。
	AuthorizationBlock *domain.DesignIssue `json:"authorizationBlock,omitempty"`
	ProtoDigest          string
	ProtoFileName        string
	Story                *StoryGenerationInput
	// ExistingStackFiles 与 ExistingIsGoScaffold 记录当前单元既有代码树的轻量技术栈指纹（#IL7NPK），
	// 用于在默认栈切为企业标准 Java V5 后 100% 保护存量含 go.mod 的 Go 单元不被误覆盖。
	ExistingStackFiles   []string `json:"existingStackFiles,omitempty"`
	ExistingIsGoScaffold bool     `json:"existingIsGoScaffold,omitempty"`
	// EvalRecords / EvalBinding 是评测依据（Gitee #IL48ZS T11）：Activity 从账本读出，
	// 交给执行侧用同一个领域函数再判一次（见 pipeline.generationRefusal）。
	EvalRecords []domain.ADEvaluation      `json:"evalRecords,omitempty"`
	EvalBinding domain.ADEvaluationBinding `json:"evalBinding,omitempty"`
	// EvalGate 是发起端已经算出的评测/授权结论（Gitee #IL48ZS T11）。
	//
	// 为什么放进输入而不是让执行侧自己再读一遍：评审记录与 AD 版本线在单元账本上，
	// 而执行侧拿到的是账本投影；发起端读的是那一份权威账本，结论原样带过来。
	// 没有它时 activity 自己按同一个领域函数重算（见 Activities.ADGenerationBlock）。
	EvalGate *domain.DesignIssue `json:"evalGate,omitempty"`
}

// StoryGenerationInput pins Code to the materials at admission. Only versions
// and file fingerprints are written with the generated sources.
type StoryGenerationInput struct {
	ID             string
	Data           []string
	PRD            string
	AT             string
	Backlog        string
	Versions       map[string]string
	BaseCode       map[string]string
	LegacyOrigin   map[string]string
	LegacyDeployed bool
}

// Input 是一个工作项进入 workflow 时的全部输入。
type Input struct {
	ItemID string `json:"itemId"`
	PBC    string `json:"pbc"`
	Title  string `json:"title"`
	Type   string `json:"type"` // new | feature | defect | backlog | doc
	Env    string `json:"env"`
	Mode   string `json:"mode"` // fast | guided
	// Ledger 是这本账的前缀。
	//
	// 为什么它要跟着工作项走：同一套 Dapr 上可能同时跑着几个进程
	// （同一 app-id 的多个副本、或隔离环境）。工作项落到哪个进程执行
	// 是 Dapr 决定的，进程不能自己决定「我用的是哪本账」。
	// 把前缀放进输入，activity 就永远写进工作项该去的那本账。
	Ledger string `json:"ledger,omitempty"`
	// 登记可能在交付途中被作废或改名，新实例保持发起时的制品输入。
	Unit          *UnitInfo      `json:"unit,omitempty"`
	RepairStart   *RepairStart   `json:"repairStart,omitempty"`
	SpecStart     *SpecStart     `json:"specStart,omitempty"`
	OrdinaryStart *OrdinaryStart `json:"ordinaryStart,omitempty"`
	// RunSpecStages 指示普通直通交付在执行链路前严格执行 Specify / Clarify / Plan 阶段，
	// 并在测试后、构建产物前执行第 5/7 步 AI 代码评审门禁（#IL2326 / #IL28MS）。旧工作流实例该字段恒为 false，保证 Dapr 历史重放兼容。
	RunSpecStages bool `json:"runSpecStages,omitempty"`
	// SkipDirectMainSync 指示该工作项正处于 DAG Worktree 批次中，将经由特性分支 + PR + Merge Queue 合入 main，
	// 验证收口阶段必须跳过默认 GitLab 的自动直推 main，避免提前把代码推上主干造成空 PR（#IL2BP8）。
	SkipDirectMainSync bool `json:"skipDirectMainSync,omitempty"`
}

// OrdinaryStart 固定 HTTP 准入读取的游标，两端以同一个凭据提交启动事实。
type OrdinaryStart struct {
	OpID     string   `json:"opId"`
	By       string   `json:"by"`
	Waivers  []string `json:"waivers,omitempty"`
	AfterSeq int      `json:"afterSeq"`
}

// RepairStart 让发起端与第一个 activity 共用同一次修复的准入和开始凭据。
type SpecStart struct {
	Round    int      `json:"round"`
	Revision int      `json:"revision"`
	By       string   `json:"by"`
	Waivers  []string `json:"waivers,omitempty"`
	Instance string   `json:"instance"`
}

type RepairStart struct {
	OpID    string   `json:"opId"`
	By      string   `json:"by"`
	Waivers []string `json:"waivers,omitempty"`
}

// StepResult 是单个 activity 的结果。只回报「成没成」+ 一句说明；
// 真正的状态在事实日志里，不靠 workflow history 传递。
type StepResult struct {
	OK     bool   `json:"ok"`
	Step   int    `json:"step"`
	Detail string `json:"detail"`
	// Pass/Total 仅测试步使用，是 go test 的真实结果。
	Pass  int `json:"pass,omitempty"`
	Total int `json:"total,omitempty"`
	// CommitNo / Tag 由提交、打标两步回传。
	CommitNo string `json:"commitNo,omitempty"`
	Tag      string `json:"tag,omitempty"`
	URL      string `json:"url,omitempty"`
}

// BuildOut 是构建产物。
type BuildOut struct {
	Digest  string `json:"digest"` // 内容寻址：sha256:<hex>
	Size    int64  `json:"size"`   // 字节数
	Binary  bool   `json:"binary"` // 是否产出了可独立部署的进程制品（保留历史字段名）
	Detail  string `json:"detail,omitempty"`
	Sandbox string `json:"sandbox,omitempty"`
}

// TestOut 是测试的真实结果。
type TestOut struct {
	Pass     int      `json:"pass"`
	Total    int      `json:"total"`
	Failures []string `json:"failures,omitempty"`
	Passed   []string `json:"passed,omitempty"`
	Scope    string   `json:"scope,omitempty"`
	Output   string   `json:"output,omitempty"`
	Sandbox  string   `json:"sandbox,omitempty"`
}

// DeployResult 是部署的真实结果。
type DeployResult struct {
	RuntimeID string `json:"runtimeId,omitempty"`
	URL       string `json:"url"`
	PID       int    `json:"pid,omitempty"`
	Health    string `json:"health,omitempty"`
	// Skipped 为真表示这个产物没有独立进程可部署（如 Agent 定义本身）。
	Skipped bool   `json:"skipped,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// workflow / activity 名称。名字是 Dapr 侧的唯一契约，改了就断历史。
const (
	NameDelivery = "i3-delivery"

	ActGenArtifacts = "i3-gen-artifacts"
	ActConverge     = "i3-converge"
	ActCommit       = "i3-commit"
	ActTest         = "i3-test"
	ActBuild        = "i3-build"
	ActDeploy       = "i3-deploy"
	ActPublish      = "i3-publish"
	ActWaiting      = "i3-mark-waiting"
	ActBlocked      = "i3-mark-blocked"
	// ActVerified 是 v3.2 的收口：机器五步跑完，记「可以交付了」。
	// 打 tag 不在这里——它是人在验证页按下的动作，由 BFF 校验后落账。
	ActVerified = "i3-mark-verified"
	// 直通交付前置 Spec Kit 阶段与收口前 AI 评审活动（#IL2326）。
	ActSpecSpecify = "i3-spec-specify"
	ActSpecClarify = "i3-spec-clarify"
	ActSpecPlan    = "i3-spec-plan"
	ActSpecReview  = "i3-spec-review"
)

// Pub/Sub 主题。主题名是 BFF 与订阅方之间的契约，集中定义。
const (
	TopicTagCreated  = "tag.created"
	TopicItemChanged = "item.changed"
)

// 每个 activity 的重试：网络抖动重来一次，业务拒绝不重试
// （业务拒绝走 StepResult.OK=false，不是 error）。
var retry = &RetryPolicy{
	MaxAttempts:          3,
	InitialRetryInterval: time.Second,
	BackoffCoefficient:   2,
	MaxRetryInterval:     10 * time.Second,
}

// Affected 是变更类型影响到的制品（原型 TYPE_META.aff 的服务端版本）。
//
// 代码制品（code）也在这里：它才是构建与部署的对象——不改代码的「纯文档」
// 变更（doc）不碰它。backlog 只在新建与纯登记类变更里动。
func Affected(t string) []domain.Artifact {
	switch t {
	case "new":
		return []domain.Artifact{domain.PRD, domain.Proto, domain.AD, domain.AT, domain.Backlog, domain.Code}
	case "feature":
		return []domain.Artifact{domain.PRD, domain.Proto, domain.AD, domain.AT, domain.Code}
	case "defect":
		return []domain.Artifact{domain.AT, domain.AD, domain.Code}
	case "backlog":
		return []domain.Artifact{domain.Backlog}
	case "doc":
		return []domain.Artifact{domain.PRD}
	default:
		return []domain.Artifact{domain.PRD, domain.Proto, domain.AD, domain.AT, domain.Code}
	}
}

// Complete 补齐缺失的制品：提交要求整棵树都在（引用闭合闸）。
//
// 新建的交付单元第一次交付时，账本里一个制品都没有，只按变更类型生成
// 会凑不齐一棵树，提交就会被「引用不闭合」拒掉——那是正确的拒绝，
// 但流程不该走到那一步才失败。这里提前把缺的补上。
func Complete(affected []domain.Artifact, have map[domain.Artifact]bool) []domain.Artifact {
	out := append([]domain.Artifact(nil), affected...)
	seen := map[domain.Artifact]bool{}
	for _, t := range out {
		seen[t] = true
	}
	for _, t := range domain.Order {
		if !seen[t] && !have[t] {
			out = append(out, t)
		}
	}
	return out
}
