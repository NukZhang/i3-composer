package wf

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

// Deps 是 activity 的依赖。activity 是唯一允许产生副作用的地方。
type Deps struct {
	Log                  *store.Store
	GenSpecCode          func(domain.ServiceSpec, string) (map[string]string, error)
	GenBacklogCode       func(domain.BacklogRunContract) (map[string]string, error)
	BacklogCodeVersion   string
	SaveBacklogWorkspace func(map[string]string) (string, error)
	LoadBacklogWorkspace func(string) (map[string]string, error)
	CheckBacklogSource   func(context.Context, string, map[string]string) []store.BacklogSourceCheck
	// CheckBacklogSourceEvidence 与 CheckBacklogSource 走同一条受控检查，另带回
	// 实际跑过的命令清单（ISS-06）。未接线的实例回落到 CheckBacklogSource，
	// 只是命令清单为空——由门禁判 Unknown，不拿假的命令表补位。
	CheckBacklogSourceEvidence func(context.Context, string, map[string]string) ([]store.BacklogSourceCheck, store.BacklogSourceReport)
	TestBacklogSource          func(context.Context, string, map[string]string) (store.BacklogTestReport, error)
	// 仅供已授权的本机合成试点接线。生产装配继续走普通测试沙箱。
	TestBacklogWorktree        func(context.Context, *store.Store, store.BacklogRun, map[string]string) (store.BacklogTestReport, *store.BacklogWorktreeReceipt, error)
	BacklogSources             func(context.Context, *store.Store, store.BacklogGenerationRequest) ([]domain.BacklogSource, error)
	CheckBacklogRunCurrent     func(context.Context, *store.Store, store.BacklogRun) (store.AppendCondition, error)
	CheckAndCommitBacklog      func(context.Context, string, map[string]string) (store.BacklogCommitArtifact, error)
	BuildBacklogCommittedImage func(context.Context, string, string, string, string, string) (store.BacklogBuildArtifact, error)
	StartBacklogCommittedImage func(context.Context, string, string, store.BacklogBuildArtifact) (BacklogRunImage, error)
	BuildBacklogSource         func(context.Context, string, map[string]string) (string, error)
	ResumeBacklogImage         func(context.Context, string, string) (string, BacklogRunImage, error)
	StartBacklogImage          func(context.Context, string, string, string) (BacklogRunImage, error)
	Coding                     CodingExecutor
	Pub                        Pub
	// Exec 是执行侧：真生成内容、真跑测试、真构建、真部署。
	// 它是必需的：少了它就不构建，也不产出假的 digest。
	Exec Executor
	// RepoClient 是提交到远端 Git 仓库时用的 HTTP 客户端（测试可注入假仓库）。
	RepoClient *http.Client
	// DefaultGitLab 是项目未绑定外部仓库时，交付单元默认自动托管的目标 GitLab 群组。
	DefaultGitLab *scm.DefaultGitLab
	// ShouldSkipDirectMainSync 判断指定单元/工作项当前是否处于活跃的 DAG Worktree 批次中；
	// 返回 true 时验证收口跳过向默认托管 GitLab 主干直推，交由特性分支 + PR + Merge Queue 合入（#IL2BP8）。
	ShouldSkipDirectMainSync func(unitID, storyID string) bool
	// ReadPrototype 读取上传的原型原件字节，便于随工程文档与源码一起同步进单元 GitLab 仓库。
	ReadPrototype func(store.PrototypeImport) ([]byte, error)
	// SyncUnitRepoDoc 在 AD 等工程文档落账后非阻塞同步到默认托管 GitLab（仅未绑定外部仓库时生效）。
	SyncUnitRepoDoc func(unitID, actor, message string)
	// SpecKit 为直通交付提供解耦的 Spec Kit 阶段推演（Specify / Plan / Review），
	// 由装配层注入；未配置或外部模型失败时活动层回退至确定性基线模板（#IL2326）。
	SpecKit SpecKitRunner
	// LogFor 给出一本账的日志。账本前缀跟着工作项走，
	// 所以 activity 必须按输入里的前缀选账本，而不是用进程自己那本。
	//
	// 没有它（默认 nil）时一律用 Log。
	LogFor func(prefix string) *store.Store
	// DesignModel 是分阶段架构设计的模型端口（Gitee #IL48ZS T3）。
	//
	// 接口而不是具体客户端：分阶段编排的测试要在没有模型凭据的环境里跑通全链路，
	// 编排、校验闸与失败恢复才是验收对象；生成质量由评测阶段管。
	// 为 nil 时阶段 B–F 落 blocked 并说明「未配置设计模型」，不假装跑过。
	DesignModel  domain.ADDesignModel
	BacklogModel domain.BacklogModel
}

// logOf 选出这个工作项该写哪本账。
func (a *Activities) logOf(in Input) *store.Store {
	if a.D.LogFor != nil {
		if s := a.D.LogFor(in.Ledger); s != nil {
			return s
		}
	}
	return a.D.Log
}

// ADGenerationBlock 重新算出「这一次生成能不能开始」的阻断（Gitee #IL48ZS T11）。
//
// 判据只有一处：domain.ADGenerationGate（授权 + 评测）。这里只负责把输入凑齐——
// 授权结论来自账本投影，评测记录来自同一本账的评测投影，绑定摘要按「当前这一版
// 与当前 BRD」现算。返回的记录与绑定写进生成输入，执行侧用同一个领域函数再判一次
// （见 pipeline.generationRefusal），不必自己读账。
//
// 为什么 activity 也要自己算：HTTP 准入与 Workflow 执行之间隔着 Dapr 的调度，
// 中间这一段账本可能已经变了（撤销授权、编辑使评测失效）。只信发起端的结论，
// 等于让「发起那一刻成立」替「执行这一刻」背书。
func (a *Activities) ADGenerationBlock(ctx context.Context, step Input, v *store.View, unit UnitInfo,
	auth *domain.ADAuthorizationState, c *domain.ADContract) (*domain.DesignIssue, []domain.ADEvaluation, domain.ADEvaluationBinding) {
	if v == nil {
		return nil, nil, domain.ADEvaluationBinding{}
	}
	// 评测只在 v2 设计上适用；旧五块契约没有可评的对象，不读 BRD 也不拼绑定。
	if !domain.ADEvaluationRequired(c) {
		return domain.ADGenerationGate(auth, c, nil, domain.ADEvaluationBinding{}), nil, domain.ADEvaluationBinding{}
	}
	records := v.ADEvaluations().Records
	cur := a.adEvaluationBinding(ctx, step, v, *c)
	// 带外部输入（BRD 摘要、单元登记）的绑定判据在 domain.ADEvaluationBuildGate 里，
	// 这里只在账本上能拿到全部输入时判；读不到 BRD 时 cur 的 BRD 摘要为空，
	// 失效判定会把它当成「判不了」——这正是「缺证据不放行」，不另做例外。
	return domain.ADGenerationGate(auth, c, records, cur), records, cur
}

// adEvaluationBinding 算评测绑定的四份摘要。
//
// BRD 在另一本账（units）上：读不到就留空——空摘要表示「判不了」，与记录里非空
// 的 BRD 摘要一比就是失效（缺证据不放行，不猜一个值）。AT 摘要由这一版设计
// 确定性渲染得出，与 AD 摘要同一口径。
func (a *Activities) adEvaluationBinding(ctx context.Context, step Input, v *store.View, c domain.ADContract) domain.ADEvaluationBinding {
	brdVersion, brdDigest := "", ""
	if proj := a.adUnitProject(ctx, step); proj != "" {
		if reg, _, err := a.logOf(step).RegistryFacts(ctx, "units"); err == nil {
			if bv, err := store.ProjectBRD(reg, proj); err == nil && bv != nil {
				if latest := bv.Latest(); latest != nil {
					brdVersion, brdDigest = latest.V, domain.ADBRDDigest(latest.Text)
				}
			}
		}
	}
	av := v.ADAuthorizations()
	auth := domain.ADAuthorizationOf(v.PBC, v.Versions[domain.AD], av.Grants, av.Revokes)
	return domain.NewADEvaluationBinding(c, domain.Latest(v.Versions, domain.AD),
		domain.Latest(v.Versions, domain.AT), brdVersion, brdDigest, &auth)
}

// adUnitProject 查单元所属项目；读不到时返回空串（绑定摘要里 BRD 一项留空）。
func (a *Activities) adUnitProject(ctx context.Context, in Input) string {
	if in.Unit != nil && strings.TrimSpace(in.Unit.Proj) != "" {
		return strings.TrimSpace(in.Unit.Proj)
	}
	reg, _, err := a.logOf(in).RegistryFacts(ctx, "units")
	if err != nil {
		return ""
	}
	uv, err := store.ProjectUnits(reg)
	if err != nil {
		return ""
	}
	for _, u := range uv.Units {
		if u.ID == in.PBC {
			return strings.TrimSpace(u.Proj)
		}
	}
	return ""
}

// Pub 抽象事件出口，避免 activity 直接依赖 dapr.Client（也便于测试）。
type Pub interface {
	Publish(ctx context.Context, topic string, data any) error
}

// Executor 是执行侧的真实实现：制品内容、测试、构建、部署。
//
// 它是接口而不是具体类型，是为了让 activity 不依赖 go 工具链与进程管理：
// 单测可以塞一个假的进来，但生产路径上它必须是真干活的那个。
type Executor interface {
	// Doc 产出文档类制品的内容。
	Doc(ctx context.Context, in GenerationInput, t domain.Artifact) (string, error)
	// Code 产出代码类制品的文件。
	Code(ctx context.Context, in GenerationInput) (map[string]string, error)
	// Acceptances 把 AT 制品里的验收标准做成待验清单。
	Acceptances(ctx context.Context, u UnitInfo, title, change string) []domain.Check
	// Test 真跑测试。
	Test(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, execution ...*domain.ExecutionPlan) (TestOut, error)
	// Build 真构建，产出内容寻址的 digest。
	Build(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, execution ...*domain.ExecutionPlan) (BuildOut, error)
	// Deploy 真部署：起进程、等健康检查。
	Deploy(ctx context.Context, pbc, env, commit, digest string, binary bool, execution ...*domain.ExecutionPlan) (DeployResult, error)
}

// Activities 把所有 activity 挂成方法，便于注入依赖。
type Activities struct{ D Deps }

func now() string { return time.Now().UTC().Format("2006-01-02T15:04:05Z07:00") }

func stamp() string { return time.Now().Format("01-02 15:04") }

// StepInput 是每个步骤 activity 的入参。
//
// OpID 是幂等键：Dapr activity 至少执行一次，重放时必须让同一 OpID 只落一条事实，
// 否则一次网络抖动就会在日志里留下两条「提交」。
type StepInput struct {
	Input
	Step int    `json:"step"`
	OpID string `json:"opId"`
}

// done 在步骤成功时记一条 item.step.done。失败不记——失败会走 Blocked。
//
// 顺带把这一步发到总线上：workflow 的推进本身就是一条领域事件。
// 以前只有测试、构建、部署这几步发事件，前面几步静悄悄地过去了，
// 总线看起来像装饰品。现在每一步都过总线，BFF 的订阅端收回来落事实，
// 页面上的推进也就有一条公开的、可被别人订阅的事件流。
func (a *Activities) done(ctx context.Context, in StepInput, key string, res StepResult) (StepResult, error) {
	p := map[string]any{"id": in.ItemID, "step": in.Step, "at": stamp()}
	if key != "" {
		p["k"] = key
	}
	log := a.logOf(in.Input)
	var cond []store.AppendCondition
	if in.SpecStart != nil {
		facts, err := log.Load(ctx, in.PBC)
		if err != nil {
			return res, err
		}
		if store.HasOp(facts, in.OpID+"/done") {
			return res, nil
		}
		v, err := store.Project(in.PBC, facts)
		if err != nil {
			return res, err
		}
		if activeSpec(v, in) == nil {
			return StepResult{Step: in.Step, Detail: "该规格交付轮次已结束"}, nil
		}
		cond = append(cond, store.AppendCondition{AfterSeq: v.Seq})
	}
	if _, err := log.AppendOp(ctx, in.PBC, in.OpID+"/done",
		store.FactItemStepDone, "i3-pipeline", p, cond...); err != nil {
		return res, err
	}
	ev := map[string]any{
		"pbc": in.PBC, "item": in.ItemID, "kind": "step",
		"step": in.Step, "ok": true, "detail": res.Detail,
	}
	if key != "" {
		ev["k"] = key
	}
	a.publish(ctx, in.Input, TopicItemChanged, ev)
	return res, nil
}

// Verified 记录「机器五步跑完，可以交付了」。
//
// 这里再核对一次：HEAD 有真构建的 digest，最近一次测试就是针对 HEAD 且全过。
// 不满足就不收口——让它停在 blocked，而不是先写「可交付」再让人去发现是假的。
//
// 打 tag 不在这里：那是人在验证页按下的动作，BFF 会重新校验闸门后落账。
func (a *Activities) Verified(ctx context.Context, in StepInput) (StepResult, error) {
	for range 4 {
		res, err := a.verifySnapshot(ctx, in)
		if !errors.Is(err, store.ErrSnapshotChanged) {
			return res, err
		}
	}
	return StepResult{OK: false, Step: in.Step, Detail: "账本持续更新，无法核对当前交付"}, nil
}

func (a *Activities) verifySnapshot(ctx context.Context, in StepInput) (StepResult, error) {
	facts, err := a.logOf(in.Input).Load(ctx, in.PBC)
	if err != nil {
		return StepResult{}, err
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		return StepResult{}, err
	}
	if item := v.Items[in.ItemID]; item != nil &&
		(store.HasOp(facts, in.OpID+"/verified") || store.HasOp(facts, in.OpID+"/spec/verified")) {
		// 已验过：若是修复项而关系事实缺席（上次验完、落 fixed 前中断），补落一次。
		if item.Repair != nil && !store.HasOp(facts, in.OpID+"/fixed") {
			fix := store.DefectFixed{ID: in.ItemID, Defect: item.Repair.Defect, Commit: item.Version, By: "i3-pipeline", At: stamp()}
			if _, err := a.logOf(in.Input).AppendOp(ctx, in.PBC, in.OpID+"/fixed",
				store.FactDefectFixed, "i3-pipeline", fix); err != nil {
				return StepResult{}, err
			}
		}
		return StepResult{OK: true, Step: in.Step, CommitNo: item.Version, Detail: "已可交付 · " + item.Version}, nil
	}
	if len(v.Commits) == 0 {
		return StepResult{OK: false, Step: in.Step, Detail: "没有提交，无法交付"}, nil
	}
	head := v.Commits[0]
	if head.Digest == "" {
		return StepResult{OK: false, Step: in.Step, Detail: "HEAD 未构建：没有 digest 的提交不能进池"}, nil
	}
	if v.Test == nil || v.Test.Commit != head.No {
		return StepResult{OK: false, Step: in.Step, Detail: "HEAD 没有对应的测试结果"}, nil
	}
	if v.Test.Pass != v.Test.Total {
		return StepResult{OK: false, Step: in.Step, Detail: fmt.Sprintf("测试未全过（%d/%d）", v.Test.Pass, v.Test.Total)}, nil
	}
	if item := v.Items[in.ItemID]; item != nil && item.Repair != nil && v.Test.ItemID != item.ID {
		return StepResult{OK: false, Step: in.Step, Detail: "当前提交缺少本修复项的测试结果"}, nil
	}
	// 自动评审需要在打 tag 前有可评审的分支；关闭时仍在本地验证并等待打 tag。
	if err := a.autoCommitRepo(ctx, in, v, head); err != nil {
		return StepResult{}, err
	}
	// 副作用留在 Activity；老执行器没有采集能力时由门禁显示判不了。
	var evidence []store.PendingFact
	if collector, ok := a.D.Exec.(interface {
		VerificationFacts(context.Context, *store.View) []store.PendingFact
	}); ok && domain.ParseKind(a.unitOf(ctx, in.Input).Kind) == domain.KindPBC {
		evidence = collector.VerificationFacts(ctx, v)
	}
	p := map[string]any{"id": in.ItemID, "version": head.No}
	item := v.Items[in.ItemID]
	if in.SpecStart != nil {
		prior := activeSpec(v, in)
		if !specHeadMatches(v, in, prior) || v.CheckCommit != head.No || !specChecksMatch(prior, v.Checks) ||
			v.Test.ItemID != in.ItemID || len(specMissingTests(prior, v.Test.Passed)) != 0 {
			return StepResult{Step: in.Step, Detail: "当前规格提交缺少对应的测试或验收证据"}, nil
		}
		state := *prior
		state.Stage, state.Commit, state.Revision = domain.SpecVerified, head.No, state.Revision+1
		for i := range state.Trace {
			state.Trace[i].Result = "通过"
		}
		if err := a.appendSpec(ctx, in, v.Seq, "verified", state,
			append(evidence, store.PendingFact{Type: store.FactItemVerified, Payload: p})...); err != nil {
			return StepResult{}, err
		}
	} else {
		before := append(evidence, store.PendingFact{Type: store.FactItemWaiting, Payload: map[string]any{"id": in.ItemID}})
		unit := a.unitOf(ctx, in.Input)
		if domain.ParseKind(unit.Kind) == domain.KindAgent {
			if err := a.defineChecks(ctx, in, unit, head.No); err != nil {
				return StepResult{}, err
			}
		} else if checks := legacyHeadChecks(v, head); len(checks) > 0 {
			// 兼容在升级前提交、升级后才验证的单元。清单与验证完成
			// 共用一次 CAS，避免并发提交或人工判定后补入旧清单。
			before = append(before, store.PendingFact{Type: store.FactCheckDefined,
				Payload: map[string]any{"commit": head.No, "items": checks}})
		}
		// 到发布闸了、等人打 tag：这一步以前只在旧流程里跑，五步收口后漏掉了，
		// 账上没有这条事实，投影只能拿测试结果猜「等打 tag」（#161）。
		// 它和验证完成同一次落账：分两次写时，两次各读一次事实流、各推一次 head，
		// 重放（或并发的另一笔写入）会把后一次判成「快照变了」重做，
		// 重做期间读者看到的永远是「已验证、没在等」那一半。
		if _, err := a.logOf(in.Input).AppendOp(ctx, in.PBC, in.OpID+"/verified",
			store.FactItemVerified, "i3-pipeline", p, store.AppendCondition{
				AfterSeq: v.Seq,
				Before:   before,
			}); err != nil {
			return StepResult{}, err
		}
	}
	// 修复项验过：补一条「这个缺陷由这次提交修好」的关系事实（#137）。
	//
	// 独立成 defect.fixed、不改 commit.created 的旧形状：旧账本重放不变，轨迹也只有
	// 见到这条事实才连「缺陷 → 修复提交」的边。OpID 幂等，Dapr 重放只落一次；
	// 这里不再带 AfterSeq——上一条 verified 已经推进了 head，关系事实紧随其后单独追加。
	if item != nil && item.Repair != nil {
		fix := store.DefectFixed{ID: in.ItemID, Defect: item.Repair.Defect, Commit: head.No, By: "i3-pipeline", At: stamp()}
		if _, err := a.logOf(in.Input).AppendOp(ctx, in.PBC, in.OpID+"/fixed",
			store.FactDefectFixed, "i3-pipeline", fix); err != nil {
			return StepResult{}, err
		}
	}
	a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
		"pbc": in.PBC, "item": in.ItemID, "kind": "verified",
		"step": in.Step, "commit": head.No,
	})
	return StepResult{OK: true, Step: in.Step, CommitNo: head.No,
		Detail: "已可交付 · " + head.No + "（待打 tag）"}, nil
}

func legacyHeadChecks(v *store.View, head domain.Commit) []domain.Check {
	if head.Tag != "" || (v.CheckCommit == head.No && len(v.Checks) > 0) {
		return nil
	}
	if _, isSpec := v.SpecCommits[head.No]; isSpec {
		return nil
	}
	at, ok := domain.Find(v.Versions, domain.AT, head.Tree[domain.AT])
	if !ok || at.V == "" || at.Source == domain.SourceSpecGenerated {
		return nil
	}
	return domain.DeliveryChecksFromAT(at.MD)
}

// Blocked 记录「卡住了」。它不是错误：流程正常停在等人或等修复，
// 事实日志里必须留下谁在等什么。
func (a *Activities) Blocked(ctx context.Context, in BlockInput) (StepResult, error) {
	p := map[string]any{"id": in.ItemID, "reason": in.Reason, "by": in.By}
	log := a.logOf(in.Input)
	var cond []store.AppendCondition
	if start := in.OrdinaryStart; start != nil {
		facts, err := log.Load(ctx, in.PBC)
		if err != nil {
			return StepResult{}, err
		}
		if !store.HasOp(facts, start.OpID) {
			// 试点先取得账本占位时，已排队的普通实例不能把它标为受阻。
			return StepResult{Step: in.Step, Detail: in.Reason}, nil
		}
		cond = append(cond, store.AppendCondition{AfterSeq: len(facts)})
	}
	if _, err := log.AppendOp(ctx, in.PBC, in.OpID,
		store.FactItemBlocked, in.By, p, cond...); err != nil {
		return StepResult{}, err
	}
	a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
		"pbc": in.PBC, "item": in.ItemID, "kind": "blocked",
		"step": in.Step, "ok": false, "reason": in.Reason,
	})
	return StepResult{OK: false, Step: in.Step, Detail: in.Reason}, nil
}

// Waiting 记录「走到人工闸了」。这条事实是 L4 卡片与待办的唯一来源。
func (a *Activities) Waiting(ctx context.Context, in StepInput) (StepResult, error) {
	p := map[string]any{"id": in.ItemID}
	if _, err := a.logOf(in.Input).AppendOp(ctx, in.PBC, in.OpID,
		store.FactItemWaiting, "i3-pipeline", p); err != nil {
		return StepResult{}, err
	}
	a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
		"pbc": in.PBC, "item": in.ItemID, "kind": "waiting",
		"step": in.Step, "ok": true, "detail": waitingDetail,
	})
	return StepResult{OK: true, Step: in.Step, Detail: waitingDetail}, nil
}

// waitingDetail 是人工闸事件与步骤结果里共用的说明。
const waitingDetail = "已到发布闸，等待拍板"

// BlockInput 是 Blocked 的入参。
type BlockInput struct {
	StepInput
	Reason string `json:"reason"`
	By     string `json:"by"`
}

// RecordRepairStart 共用幂等键：HTTP 请求失联时，第一个 activity 接着登记。
func RecordRepairStart(ctx context.Context, log *store.Store, v *store.View, in Input) (bool, error) {
	start := in.RepairStart
	item := v.Items[in.ItemID]
	if item == nil || v.RepairCheckPassed(item) {
		return false, nil
	}
	_, err := log.AppendOp(ctx, in.PBC, start.OpID, store.FactItemRunStarted, start.By,
		map[string]string{"id": in.ItemID}, store.AppendCondition{
			AfterSeq: v.Seq,
			Before: []store.PendingFact{{
				Type:    store.FactItemAdmitted,
				Payload: map[string]any{"id": in.ItemID, "waivers": start.Waivers, "by": start.By},
			}},
		})
	return err == nil, err
}

// GenArtifacts 生成影响到的制品草稿：每个制品追加一条 artifact.drafted 事实。
// 注意它不「返回状态」给 workflow 当账本，只是写事实。
//
// 制品带真内容：文档类带 markdown 正文，代码类带可编译的文件。
// 空壳制品会让下游的测试、构建、部署只能对着空气编数字。
func (a *Activities) GenArtifacts(ctx context.Context, in StepInput) (StepResult, error) {
	pbc := in.PBC
	log := a.logOf(in.Input)
	facts, err := log.Load(ctx, pbc)
	if err != nil {
		return StepResult{}, err
	}
	v, err := store.Project(pbc, facts)
	if err != nil {
		return StepResult{}, err
	}
	if in.SpecStart != nil {
		return a.generateSpecArtifacts(ctx, in, v, facts)
	}
	if start := in.OrdinaryStart; start != nil {
		claimed, err := RecordOrdinaryStart(ctx, log, v, in.Input)
		if errors.Is(err, ErrOrdinaryStartConflict) || errors.Is(err, store.ErrSnapshotChanged) {
			return StepResult{Step: in.Step, Detail: "普通交付没有取得当前账本的启动凭据"}, nil
		}
		if err != nil {
			return StepResult{}, err
		}
		if !claimed {
			return StepResult{Step: in.Step, Detail: "普通交付没有取得当前账本的启动凭据"}, nil
		}
		facts, err = log.Load(ctx, pbc)
		if err != nil {
			return StepResult{}, err
		}
		v, err = store.Project(pbc, facts)
		if err != nil {
			return StepResult{}, err
		}
		item := v.Items[in.ItemID]
		if item == nil || item.Run != "running" || CheckOrdinarySpecRun(v, item) != nil {
			return StepResult{Step: in.Step, Detail: "普通交付的启动凭据已失效"}, nil
		}
	} else if start := in.RepairStart; start != nil && !store.HasOp(facts, start.OpID) {
		ok, err := RecordRepairStart(ctx, log, v, in.Input)
		if err != nil {
			return StepResult{}, err
		}
		if !ok {
			return StepResult{OK: false, Step: in.Step, Detail: "关联验收已通过或修复项已不可用"}, nil
		}
		// 追加后重读，后续制品仍得基于实际落账游标生成。
		facts, err = log.Load(ctx, pbc)
		if err != nil {
			return StepResult{}, err
		}
		v, err = store.Project(pbc, facts)
		if err != nil {
			return StepResult{}, err
		}
	}
	latest := func(t domain.Artifact) string { return domain.Latest(v.Versions, t) }
	have := map[domain.Artifact]bool{}
	for _, t := range domain.Order {
		have[t] = latest(t) != ""
	}
	unit := a.unitOf(ctx, in.Input)
	input, err := deliveryGenerationInput(unit, in.Input, v, facts)
	if err != nil {
		return StepResult{Step: in.Step, Detail: err.Error()}, nil
	}
	// 授权闸（Gitee #IL48ZS T6）：严格口径下当前未授权就停在这一步，
	// 一个制品都不产出。把 ADContract 置空、靠回退 AD 正文继续生成，等于让
	// 未授权内容照旧进构建（PR !233 复核缺陷二）。
	if block := input.AuthorizationBlock; block != nil {
		return StepResult{OK: false, Step: in.Step,
			Detail: fmt.Sprintf("AD 未授权，拒绝生成：%s（%s）", block.Text, block.Code)}, nil
	}
	// 评测闸（Gitee #IL48ZS T11）：v2 设计必须有一条通过且不失效的评测，
	// 否则与未授权同样在这里停住。判据与 BFF、pipeline 是同一个领域函数；
	// 记录与绑定一并写进生成输入，执行侧用同一份证据再判一次。
	block, records, binding := a.ADGenerationBlock(ctx, in.Input, v, unit,
		input.ADAuthorization, input.ADContract)
	input.EvalGate, input.EvalRecords, input.EvalBinding = block, records, binding
	if block != nil {
		return StepResult{OK: false, Step: in.Step,
			Detail: fmt.Sprintf("AD 评测未通过，拒绝生成：%s（%s）", block.Text, block.Code)}, nil
	}

	n := 0
	seq := v.Seq
	for _, t := range Complete(Affected(in.Type), have) {
		op := fmt.Sprintf("%s/artifact/%s", in.OpID, t)
		if store.HasOp(facts, op) {
			n++
			continue
		}
		cur, _ := domain.LatestVersion(v.Versions, t)
		if keepManualContent(cur) || hasUploadedPrototype(cur) || documentChange(in.Type) && keepStoryCode(cur, input, in.Type) {
			if cur.T != domain.Code || cur.Source != domain.SourceAIRework || input.Story == nil ||
				!codegen.HasJavaStoryFiles(cur.Files) || keepStoryCode(cur, input, in.Type) {
				continue
			}
		}
		nv, err := domain.NextVersion(cur.V)
		if err != nil {
			return StepResult{}, err
		}
		agentID := domain.WorkerForArtifact(t)
		finishStage, stageErr := a.beginWorkerStage(ctx, agentID, pbc, in.ItemID, artifactStageLabel(t), trimTitle(in.Title))
		if stageErr != nil {
			if errors.Is(stageErr, ErrWorkerDisabled) {
				return StepResult{OK: false, Step: in.Step, Detail: stageErr.Error()}, nil
			}
			return StepResult{}, stageErr
		}
		ver := domain.Version{
			T:      t,
			V:      nv,
			At:     stamp(),
			By:     agentID,
			Source: "生成",
			DF:     domain.DeriveRefs(t, latest),
			St:     domain.StDraft,
			Note:   trimTitle(in.Title),
		}
		// 内容：文档给 markdown，代码给文件。
		if a.D.Exec != nil {
			if t == domain.Code {
				files, err := a.D.Exec.Code(ctx, input)
				if err != nil {
					finishStage(false, 0)
					if input.Story != nil {
						return StepResult{Step: in.Step, Detail: "生成 Story 业务代码失败：" + err.Error()}, nil
					}
					return StepResult{}, fmt.Errorf("生成代码制品失败：%w", err)
				}
				ver.Files = files
				// 追溯链（#IL2RJB）：代码版本记下它依据的是哪一版 AD 的已确认契约。
				// 没有已确认契约（回退 AD 正文）时为空，回退原因写在交付说明里。
				ver.Contract = domain.ContractRefWithAuthorization(input.Unit.ID, input.ADContract, input.ADVersion, input.ADAuthorization)
			} else {
				md, err := a.D.Exec.Doc(ctx, input, t)
				if err != nil {
					finishStage(false, 0)
					return StepResult{}, fmt.Errorf("生成 %s 失败：%w", t, err)
				}
				ver.MD = md
				// AT 来自结构化设计时，版本 Note 写清依据哪一版 AD（Gitee #IL48ZS T7）：
				// 「这一版 AT 是照设计渲染的」必须能审计，不能只从正文标题里猜。
				if t == domain.AT {
					if note, ok := domain.ATRenderNote(input.ADContract, input.ADVersion); ok {
						ver.Note = note
					}
				}
			}
		}
		// 如果人工在生成期间落了草稿，让 activity 重新读账本后再判断。
		fact, err := log.AppendOp(ctx, pbc, op, store.FactArtifactDrafted, agentID, ver,
			store.AppendCondition{AfterSeq: seq})
		if err != nil {
			finishStage(false, 0)
			return StepResult{}, err
		}
		if fact.Seq != seq+1 {
			finishStage(false, 0)
			return StepResult{}, store.ErrSnapshotChanged
		}
		finishStage(true, 0)
		seq = fact.Seq
		n++
	}
	return a.done(ctx, in, "artifacts", StepResult{OK: true, Step: in.Step, Detail: fmt.Sprintf("%d 个制品草稿", n)})
}

func generationInput(unit UnitInfo, in Input, v *store.View) GenerationInput {
	input := GenerationInput{Unit: unit, Title: in.Title, Change: in.Type}
	if v != nil {
		if item := v.Items[in.ItemID]; item != nil {
			input.Accept = item.Accept
		}
		if vs := v.Versions[domain.AD]; len(vs) > 0 {
			latest := vs[len(vs)-1]
			// 授权闸（Gitee #IL48ZS T6）：构建输入读的是**被授权的那个版本**，不是最新版。
			// 授权之后又编辑出一版未授权的 AD 时，旧口径会读最新版（拿到未授权内容），
			// 新口径必须仍然读被授权那一版。没有任何授权事实的旧单元走迁移口径
			// （已确认即视为已授权，source=legacy），并由 LegacyAuthorization 标明。
			auth := domain.ADAuthorizationOf(unit.ID, vs, v.ADAuthorizations().Grants, v.ADAuthorizations().Revokes)
			input.ADAuthorization = &auth
			input.LegacyAuthorization = auth.Legacy
			// 严格口径且当前未授权：这次生成直接阻断（缺省契约、原因与 code 原样带出）。
			// 不回退到 AD 正文——撤销/编辑之后照跑等于让「只有授权的版本才能作为构建输入」
			// 这句话失效（PR !233 复核缺陷二）。迁移口径（没有任何授权事实的旧单元）不拦。
			input.AuthorizationBlock = domain.ADGenerationBlock(auth)
			ad := latest
			if auth.Authorized {
				if picked, ok := domain.ADVersionOf(vs, auth.ADVersion); ok {
					ad = picked
				}
			}
			grantID := ""
			if auth.Auth != nil {
				grantID = auth.Auth.GrantID
			}
			input.ADText = domain.EffectiveADMarkdown(ad, domain.ADMarkdownMeta{
				UnitID:     unit.ID,
				UnitName:   unit.Name,
				Version:    ad.V,
				By:         ad.By,
				At:         ad.At,
				Authorized: auth.Authorized,
				GrantID:    grantID,
			})
			// 结构化 AD（#IL2RJA）：契约以谁为准由 domain 判，这里只照结论传下去。
			// 未确认 / 有阻断 / 没结构时 ADContract 为 nil，生成侧照旧读正文，
			// 回退原因随 ADStructure 一起给出去，页面和台账都看得到。
			input.ADVersion = ad.V
			res := domain.WithADAuthorization(domain.ResolveADStructure(unit.ID, ad), auth)
			input.ADStructure = &res
			if c, ok := domain.ConfirmedADContract(unit.ID, ad); ok && (auth.Authorized || auth.Legacy) {
				input.ADContract = c
			}
		}
		// 读取单元最新已上传的 HTML 原型引用（只传内容寻址 digest，避免大体积 HTML 膨胀工作流状态）。
		var protoSeq int
		if ps := v.Versions[domain.Proto]; len(ps) > 0 {
			protoSeq = ps[len(ps)-1].PrototypeImportSeq
		}
		if protoSeq > 0 {
			for _, imp := range v.ProtoImports {
				if imp.Seq == protoSeq && imp.MediaType == "text/html" && imp.Digest != "" {
					input.ProtoDigest = imp.Digest
					input.ProtoFileName = imp.FileName
					break
				}
			}
		}
		if input.ProtoDigest == "" {
			for i := len(v.ProtoImports) - 1; i >= 0; i-- {
				imp := v.ProtoImports[i]
				if imp.MediaType == "text/html" && imp.Digest != "" {
					input.ProtoDigest = imp.Digest
					input.ProtoFileName = imp.FileName
					break
				}
			}
		}
		// 透传存量源码的轻量技术栈指纹（#IL7NPK），防止历史上自动生成的 Go 单元在默认栈切 Java 后被误覆写。
		if codeVer, ok := domain.LatestVersion(v.Versions, domain.Code); ok && len(codeVer.Files) > 0 {
			input.ExistingStackFiles, input.ExistingIsGoScaffold = domain.ExtractExistingStackFingerprint(codeVer.Files)
		}
	}
	return input
}

// 人工方案（在线编辑、文件上传或手动导入的 PRD/AD/AT/Backlog）及经 WorkBuddy MCP 导入的方案正文，
// 无论处于草稿态还是已提交态，流水线只重接其上游引用，不以模板占位覆盖正文与来源文件名。
func manualPlan(v domain.Version) bool {
	return (domain.IsManualSource(v.Source) || v.Source == domain.SourceWorkBuddy) &&
		(v.T == domain.PRD || v.T == domain.AD || v.T == domain.AT || v.T == domain.Backlog)
}

// 人工编辑/上传/导入的制品，以及 AI 研发整改产出的代码，均由对应流程维护；
// 生成器与收敛只更新上游引用，避免跨轮次交付时静态脚手架覆盖已有方案、原型或业务代码（#IL1Y9D）。
func keepManualContent(v domain.Version) bool {
	return manualPlan(v) ||
		((domain.IsManualSource(v.Source) || v.Source == domain.SourceAIRework) &&
			(v.St == domain.StDraft || v.T == domain.Code || v.T == domain.Proto))
}

// 上传内容由常规交付保留，规格流程仍按已批准的规格生成。
func hasUploadedPrototype(v domain.Version) bool {
	return v.T == domain.Proto && v.PrototypeImportSeq > 0
}

// unitOf 给既有调用保留旧实例的 PBC 默认值。
func (a *Activities) unitOf(ctx context.Context, in Input) UnitInfo {
	u, _ := a.loadUnit(ctx, in)
	return u
}

// loadUnit 优先用工作流快照，旧实例从工作项所属账本读取登记。
//
// 它从「工作项该去的那本账」里读：同一个交付单元在不同账本里是不同东西
// （名字、构成、Agent 关联都可能不同）。
func (a *Activities) loadUnit(ctx context.Context, in Input) (UnitInfo, error) {
	if in.Unit != nil {
		return *in.Unit, nil
	}
	u := UnitInfo{ID: in.PBC, Name: in.PBC, Kind: string(domain.KindPBC)}
	// 单元登记落在主账本上（见 store.RegistryFacts）：隔离实例里拿本账前缀去读
	// 只能读到种子与 BRD，登记就算查不到。
	reg := a.logOf(in)
	if reg.Prefix() != "" {
		reg = reg.Shared()
	}
	facts, err := reg.Load(ctx, "units")
	if err != nil {
		return u, err
	}
	uv, err := store.ProjectUnits(facts)
	if err != nil {
		return u, err
	}
	// 已经发起的工作流继续使用原单元定义；作废只撤销面向新请求的登记。
	unit := uv.Removed[in.PBC]
	for _, x := range uv.Units {
		if x.ID == in.PBC {
			unit = x
			break
		}
	}
	if unit.ID != "" {
		u.Name, u.Kind, u.AgentID, u.Profile = unit.Name, unit.Kind, unit.AgentID, unit.Profile
		u.Proj = unit.Proj
	}
	return u, nil
}

// agentOf 从 agents 日志取一个数字员工的定义（发布闸要看它的评测与 digest）。
func (a *Activities) agentOf(ctx context.Context, in Input, id string) *domain.Agent {
	if id == "" {
		return nil
	}
	facts, err := a.logOf(in).Load(ctx, "agents")
	if err != nil {
		return nil
	}
	av, err := store.ProjectAgents(facts)
	if err != nil {
		return nil
	}
	return av.Agents[id]
}

// Converge 按依赖顺序重算过期制品，直到工作区干净（单次遍历即可，因为
// 依赖是 DAG 且顺序固定；护栏 8 轮防止逻辑异常导致死循环）。
func (a *Activities) Converge(ctx context.Context, in StepInput) (StepResult, error) {
	pbc := in.PBC
	unit := a.unitOf(ctx, in.Input)
	for round := 0; round < 8; round++ {
		facts, err := a.logOf(in.Input).Load(ctx, pbc)
		if err != nil {
			return StepResult{}, err
		}
		v, err := store.Project(pbc, facts)
		if err != nil {
			return StepResult{}, err
		}
		if in.SpecStart != nil {
			state := activeSpec(v, in)
			if state == nil || !specBaseMatches(v, state) || !maps.Equal(state.Tree, specWorkingTree(v, state)) ||
				(!isRepairPatch(state) && len(domain.Stale(v.Versions)) > 0) {
				return StepResult{Step: in.Step, Detail: "规格制品生成后工作区发生变化，请检查并重开"}, nil
			}
			return a.done(ctx, in, "converge", StepResult{OK: true, Step: in.Step, Detail: "规格制品的引用已收敛"})
		}
		if v.HasUnconfirmedRepairDraft() {
			return StepResult{Step: in.Step, Detail: "待确认的修复代码草稿须从修复工作项交付"}, nil
		}
		input, err := deliveryGenerationInput(unit, in.Input, v, facts)
		if err != nil {
			return StepResult{Step: in.Step, Detail: err.Error()}, nil
		}
		// 收敛同样要过授权闸：按未授权的 AD 重算代码与文档，与直接生成是同一个问题。
		if block := input.AuthorizationBlock; block != nil {
			return StepResult{OK: false, Step: in.Step,
				Detail: fmt.Sprintf("AD 未授权，拒绝重算：%s（%s）", block.Text, block.Code)}, nil
		}
		// 评测闸同理：按没有评测（或评测已失效）的设计重算，与直接生成是同一个问题。
		block, records, binding := a.ADGenerationBlock(ctx, in.Input, v, unit,
			input.ADAuthorization, input.ADContract)
		input.EvalGate, input.EvalRecords, input.EvalBinding = block, records, binding
		if block != nil {
			return StepResult{OK: false, Step: in.Step,
				Detail: fmt.Sprintf("AD 评测未通过，拒绝重算：%s（%s）", block.Text, block.Code)}, nil
		}
		stale := domain.Stale(v.Versions)
		if len(stale) == 0 {
			return a.done(ctx, in, "converge", StepResult{OK: true, Step: in.Step, Detail: "工作区已收敛"})
		}
		latest := func(t domain.Artifact) string { return domain.Latest(v.Versions, t) }
		seq := v.Seq
		for _, s := range stale {
			nv, err := domain.NextVersion(s.V)
			if err != nil {
				return StepResult{}, err
			}
			ver := domain.Version{
				T: s.T, V: nv, At: stamp(), By: domain.WorkerForArtifact(s.T),
				Source: "重算", DF: domain.DeriveRefs(s.T, latest),
				St: domain.StDraft, Note: "按上游最新版本重算",
			}
			// 重算也要带真内容：否则重算出来的制品是空壳，
			// 收敛之后的工作区反而比收敛前更假。
			if prev, _ := domain.LatestVersion(v.Versions, s.T); keepManualContent(prev) || hasUploadedPrototype(prev) || len(s.On) == 0 ||
				keepSpecContent(v, in.Type, prev) || keepStoryCode(prev, input, in.Type) {
				ver.MD, ver.Files, ver.By, ver.Source = prev.MD, prev.Files, prev.By, prev.Source
				ver.PrototypeImportSeq = prev.PrototypeImportSeq
				ver.File = prev.File
				// 确认过的结构化契约、代码的契约引用都是「这一版内容的一部分」，
				// 重接上游引用时不能丢：丢了就等于把「人确认过这份契约」这件事一起抹掉
				// （#IL2RJB；#IL2RJA 的 Structured 也踩过同一个坑）。
				ver.Structured, ver.Contract = prev.Structured, prev.Contract
				ver.Note = "保留人工制品内容，按上游最新版本更新引用"
			} else if a.D.Exec != nil {
				if s.T == domain.Code {
					files, err := a.D.Exec.Code(ctx, input)
					if err != nil {
						if input.Story != nil {
							return StepResult{Step: in.Step, Detail: "重算 Story 业务代码失败：" + err.Error()}, nil
						}
						return StepResult{}, fmt.Errorf("重算代码制品失败：%w", err)
					}
					ver.Files = files
					// 重算出来的代码同样记追溯链（#IL2RJB）：吃的是哪一版契约就说哪一版。
					ver.Contract = domain.ContractRefWithAuthorization(input.Unit.ID, input.ADContract, input.ADVersion, input.ADAuthorization)
				} else {
					md, err := a.D.Exec.Doc(ctx, input, s.T)
					if err != nil {
						return StepResult{}, fmt.Errorf("重算 %s 失败：%w", s.T, err)
					}
					ver.MD = md
					// 重算出来的 AT 同样要写清来源（Gitee #IL48ZS T7）：
					// 否则同一份结构化 AT 在重算后看起来像「重算出来的模板」。
					if s.T == domain.AT {
						if note, ok := domain.ATRenderNote(input.ADContract, input.ADVersion); ok {
							ver.Note = note
						}
					}
				}
			}
			op := fmt.Sprintf("%s/recalc/%s/%s", in.OpID, s.T, s.V)
			fact, err := a.logOf(in.Input).AppendOp(ctx, pbc, op, store.FactArtifactDrafted, domain.WorkerForArtifact(s.T), ver,
				store.AppendCondition{AfterSeq: seq})
			if errors.Is(err, store.ErrSnapshotChanged) || (err == nil && fact.Seq != seq+1) {
				break
			}
			if err != nil {
				return StepResult{}, err
			}
			seq = fact.Seq
		}
	}
	return StepResult{OK: false, Step: in.Step, Detail: "8 轮后仍有制品过期，依赖配置可能有环"}, nil
}

// defineChecks 维护定义型 Agent 的既有清单入口，绑定到 HEAD。
//
// 落点选在「五步跑完」而不是生成/提交：只有到这里 HEAD 才是这一轮最终的那一版，
// 清单绑错了提交，tag 闸就会一直说「清单是旧提交的」。
//
// 清单是跟着提交走的资产：整份重写、带提交号，投影按整份替换（见 store.Project）。
// 同一个提交上重跑（Dapr 重放、再次经过）不重写——重写会把已经验过的条目打回 todo；
// 换了提交则整份重来，上一次的「验过了」不能顺延到新版本上。
func (a *Activities) defineChecks(ctx context.Context, in StepInput, unit UnitInfo, head string) error {
	if a.D.Exec == nil {
		return nil
	}
	facts, err := a.logOf(in.Input).Load(ctx, in.PBC)
	if err != nil {
		return err
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		return err
	}
	if v.CheckCommit == head && len(v.Checks) > 0 {
		// 有提交绑定的验收标准时，生成器不能按下一条工作项重写它。
		return nil
	}
	items := a.D.Exec.Acceptances(ctx, unit, in.Title, in.Type)
	if len(items) == 0 {
		return nil
	}
	if len(v.Checks) == len(items) {
		same := true
		for i := range items {
			same = same && v.Checks[i].ID == items[i].ID && v.Checks[i].Commit == head
		}
		if same {
			return nil
		}
	}
	for i := range items {
		items[i].Commit = head
	}
	if _, err := a.logOf(in.Input).AppendOp(ctx, in.PBC, in.OpID+"/checks",
		store.FactCheckDefined, "x-qa", map[string]any{"commit": head, "items": items}); err != nil {
		return err
	}
	a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
		"pbc": in.PBC, "item": in.ItemID, "kind": "checks", "commit": head, "total": len(items),
	})
	return nil
}

// Commit 原子提交整棵树。草稿或过期则拒绝——这道判定在 domain 里。
func (a *Activities) Commit(ctx context.Context, in StepInput) (StepResult, error) {
	pbc := in.PBC
	facts, err := a.logOf(in.Input).Load(ctx, pbc)
	if err != nil {
		return StepResult{}, err
	}
	v, err := store.Project(pbc, facts)
	if err != nil {
		return StepResult{}, err
	}
	var spec *domain.SpecDelivery
	if in.SpecStart != nil {
		spec = activeSpec(v, in)
		if store.HasOp(facts, in.OpID+"/commit") && specHeadMatches(v, in, spec) {
			no := v.Commits[0].No
			return a.done(ctx, in, "commit", StepResult{OK: true, Step: in.Step, CommitNo: no, Detail: "已提交 " + no})
		}
		if spec == nil || !specBaseMatches(v, spec) || !maps.Equal(spec.Tree, specWorkingTree(v, spec)) {
			return StepResult{Step: in.Step, Detail: "规格批准后的代码基线或制品发生变化"}, nil
		}
	} else if v.HasUnconfirmedRepairDraft() {
		return StepResult{Step: in.Step, Detail: "待确认的修复代码草稿须从修复工作项交付"}, nil
	}
	if !isRepairPatch(spec) && len(domain.Stale(v.Versions)) > 0 {
		return StepResult{OK: false, Step: in.Step, Detail: "存在过期制品，不能提交"}, nil
	}
	drafts := domain.Drafts(v.Versions)
	if isRepairPatch(spec) {
		code, _ := domain.LatestVersion(v.Versions, domain.Code)
		if code.St != domain.StDraft {
			return StepResult{Step: in.Step, Detail: "本轮没有可提交的代码补丁"}, nil
		}
		drafts = []domain.Version{code}
	}
	if len(drafts) == 0 {
		if spec != nil {
			return StepResult{Step: in.Step, Detail: "本轮没有可提交的规格草稿"}, nil
		}
		return a.done(ctx, in, "commit", StepResult{OK: true, Step: in.Step, Detail: "工作区无变更，沿用 HEAD"})
	}

	tree := specWorkingTree(v, spec)
	no := nextCommitNo(v.Commits)
	// 提交前用 domain 的闸校验「引用闭合」，不闭合直接拒绝。
	// 视觉比对没接：传 nil（这条判不了），这里也只看 gates[0]。
	probe := domain.Commit{No: no, Tree: tree, Digest: "probe"}
	if gates := domain.CheckCommit(probe, v.Versions, nil); !gates[0].OK {
		return StepResult{OK: false, Step: in.Step, Detail: "引用不闭合：" + gates[0].Detail}, nil
	}

	c := domain.Commit{
		No: no, Tree: tree, By: in.Mode, At: stamp(),
		Msg:     commitMsg(drafts),
		Type:    in.Type,
		TreeSHA: domain.TreeSHA(tree),
	}
	if spec != nil {
		c.Execution = spec.Execution
	} else if len(v.Commits) != 0 {
		c.Execution = v.Commits[0].Execution
	}
	c.Isolated = c.Execution == nil && (usesDSH(spec) || v.RequiresIsolatedGo())
	payload := store.CommitCreated{Commit: c}
	if spec != nil {
		payload.Spec = &store.SpecCommit{ItemID: in.ItemID, Round: spec.Round, Revision: spec.ApprovedRevision,
			BaseCommit: spec.BaseCommit, CodeChange: spec.CodeChange, Coding: spec.Coding}
		if spec.Architecture == domain.GoLayeredV1 {
			payload.Spec.Architecture = spec.Architecture
			check := domain.CheckGoStructure(codeFiles(v, c))
			payload.Spec.Structure = &check
		}
		payload.Checks = specChecks(spec.Spec)
		if spec.CodeChange != nil && spec.CodeChange.Mode == domain.CodeRepair {
			if !v.RepairFailureCurrent(v.Items[in.ItemID]) || v.CheckCommit != spec.BaseCommit || len(v.Checks) == 0 {
				return StepResult{Step: in.Step, Detail: "原验收判定或清单已变化，不能提交修复"}, nil
			}
			payload.Checks = append([]domain.Check(nil), v.Checks...)
			for i := range payload.Checks {
				payload.Checks[i].Commit, payload.Checks[i].ST, payload.Checks[i].RetestItem = "", domain.CheckTodo, ""
			}
		}
	} else if domain.ParseKind(a.unitOf(ctx, in.Input).Kind) != domain.KindAgent {
		at, _ := domain.Find(v.Versions, domain.AT, tree[domain.AT])
		switch {
		case sameCommittedSpecAcceptance(v, at):
			payload.Checks = append([]domain.Check(nil), v.Checks...)
			for i := range payload.Checks {
				c := &payload.Checks[i]
				c.Commit, c.ST, c.RetestItem = "", domain.CheckTodo, ""
			}
		case at.Source != domain.SourceSpecGenerated:
			payload.Checks = domain.DeliveryChecksFromAT(at.MD)
		}
		if len(payload.Checks) == 0 && !manualPlan(at) {
			if item := v.Items[in.ItemID]; item != nil {
				payload.Checks = legacyRepairChecks(v, item.Repair)
			}
		}
	}
	if _, err := a.logOf(in.Input).AppendOp(ctx, pbc, in.OpID+"/commit",
		store.FactCommitCreated, "i3-pipeline", payload, store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		return StepResult{}, err
	}
	return a.done(ctx, in, "commit", StepResult{OK: true, Step: in.Step, CommitNo: no, Detail: "已提交 " + no})
}

// 历史清单已由事实定义。后续修复只沿用当前提交的同一份清单，
// 每次生成新提交时都要重新判定。
func legacyRepairChecks(v *store.View, repair *store.RepairRef) []domain.Check {
	if repair == nil || repair.Commit == "" || len(v.Commits) == 0 || v.Commits[0].No != v.CheckCommit {
		return nil
	}
	oldAT, _ := domain.Find(v.Versions, domain.AT, v.Commits[0].Tree[domain.AT])
	if manualPlan(oldAT) {
		return nil // 人工 AT 应由当前版本提供清单。
	}
	for _, check := range v.Checks {
		if check.ID == repair.Check {
			checks := append([]domain.Check(nil), v.Checks...)
			for i := range checks {
				checks[i].ST, checks[i].RetestItem = domain.CheckTodo, ""
			}
			return checks
		}
	}
	return nil
}

// Test 跑测试。
//
// 真跑：代码制品里的文件被物化成模块，go test 真编译真执行；
// 通过数与失败数是 go test 的输出，不是我编的条数。不过就是不过——
// 这一步失败会阻断整条链路。
func (a *Activities) Test(ctx context.Context, in StepInput) (StepResult, error) {
	facts, err := a.logOf(in.Input).Load(ctx, in.PBC)
	if err != nil {
		return StepResult{}, err
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		return StepResult{}, err
	}
	if len(v.Commits) == 0 {
		return StepResult{OK: false, Step: in.Step, Detail: "没有可测的提交"}, nil
	}
	head := v.Commits[0]
	var spec *domain.SpecDelivery
	if in.SpecStart != nil {
		spec = activeSpec(v, in)
		if !specHeadMatches(v, in, spec) || a.D.Exec == nil {
			return StepResult{Step: in.Step, Detail: "无法测试本轮规格对应的提交"}, nil
		}
	}
	files := codeFiles(v, head)
	if len(files) == 0 {
		return StepResult{OK: false, Step: in.Step, Detail: "提交里没有代码制品，无法测试"}, nil
	}
	if in.OrdinaryStart != nil && in.RunSpecStages && in.Mode == "fast" && !documentChange(in.Type) && codegen.IsLegacyJavaTemplate(files) {
		return StepResult{Step: in.Step, Detail: "提交仍使用旧示例模板，缺少所选 Story 的业务测试与实现"}, nil
	}
	finishStage, stageErr := a.beginWorkerStage(ctx, "x-qa", in.PBC, in.ItemID, "测试执行", trimTitle(in.Title))
	if stageErr != nil {
		if errors.Is(stageErr, ErrWorkerDisabled) {
			return StepResult{OK: false, Step: in.Step, Detail: stageErr.Error()}, nil
		}
		return StepResult{}, stageErr
	}
	testOK := false
	defer func() { finishStage(testOK, 0) }()
	if a.D.Exec == nil {
		// 没有执行侧（单测夹具）：退回确定性计数，但如实说明。
		unit := 6 + len(head.Tree)
		ui := countUI(head.Tree)
		res, err := a.done(ctx, in, "test", StepResult{OK: true, Step: in.Step, Pass: unit + ui, Total: unit + ui,
			Detail: fmt.Sprintf("单元 %d + UI 还原 %d 全过（未接执行侧）", unit, ui)})
		testOK = err == nil && res.OK
		return res, err
	}
	unit, err := a.loadUnit(ctx, in.Input)
	if err != nil {
		return StepResult{}, fmt.Errorf("读取交付单元登记：%w", err)
	}
	var res TestOut
	isolated := head.Isolated || usesDSH(spec) || (head.Execution == nil && v.RequiresIsolatedGo())
	if isolated {
		if a.D.Coding == nil {
			return StepResult{Step: in.Step, Detail: "本轮的 DSH 隔离执行器未配置"}, nil
		}
		res, err = a.D.Coding.Test(ctx, files)
	} else {
		res, err = a.D.Exec.Test(ctx, in.PBC, head.No, domain.ParseKind(unit.Kind), files, head.Execution)
	}
	if err != nil {
		// 缺少执行条件时没有失败用例，仍需把实际阻断原因传给工作流。
		detail := strings.Join(res.Failures, "、")
		if detail == "" {
			detail = err.Error()
		}
		return StepResult{OK: false, Step: in.Step, Pass: res.Pass, Total: res.Total,
			Detail: "测试未通过：" + detail}, nil
	}
	if spec != nil {
		if missing := specMissingTests(spec, res.Passed); len(missing) != 0 {
			return StepResult{Step: in.Step, Detail: "缺少规格用例通过证据：" + strings.Join(missing, "、")}, nil
		}
	}
	// 测试结论进账本：谁在什么版本上跑了什么，事后可查。
	// 带上工作项号，这条事实才会出现在「这条工作项的账本事实」里。
	p := map[string]any{
		"id": in.ItemID, "commit": head.No, "pass": res.Pass, "total": res.Total,
		"failures": res.Failures, "by": "x-qa",
	}
	if head.Execution != nil {
		p["execution"] = head.Execution
	}
	if res.Sandbox != "" {
		p["sandbox"] = res.Sandbox
	}
	if res.Scope != "" {
		p["scope"] = res.Scope
	}
	var cond []store.AppendCondition
	// 文档收尾也要核对保留下来的业务场景，验证页使用新 HEAD 的测试证据。
	_, hasSpecBase := v.SpecBase(head.No)
	if spec != nil || hasSpecBase || codegen.HasJavaStoryFiles(files) {
		p["passed"] = res.Passed
	}
	if spec != nil {
		cond = append(cond, store.AppendCondition{AfterSeq: v.Seq})
	}
	if _, err := a.logOf(in.Input).AppendOp(ctx, in.PBC, in.OpID+"/test", store.FactTestRun, "x-qa", p, cond...); err != nil {
		return StepResult{}, err
	}
	a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
		"pbc": in.PBC, "item": in.ItemID, "kind": "test",
		"pass": res.Pass, "total": res.Total, "scope": res.Scope,
	})
	detail := fmt.Sprintf("%d/%d 通过", res.Pass, res.Total)
	if res.Scope == domain.TestScopeScaffold {
		detail += " · 脚手架检查，业务未验证"
	}
	doneRes, doneErr := a.done(ctx, in, "test", StepResult{OK: true, Step: in.Step, Pass: res.Pass, Total: res.Total, Detail: detail})
	testOK = doneErr == nil && doneRes.OK
	return doneRes, doneErr
}

// codeFiles 取一个提交里代码制品的文件。
func codeFiles(v *store.View, c domain.Commit) map[string]string {
	if c.Tree[domain.Code] == "" {
		return nil
	}
	code, _ := domain.Find(v.Versions, domain.Code, c.Tree[domain.Code])
	return code.Files
}

// Build 构建产物，产出 digest 并写回提交（事实 build.succeeded）。
//
// digest 是内容寻址的：编译型产物是二进制字节的 sha256，
// 非编译型产物是文件内容的 sha256。改一个字节，digest 就变。
func (a *Activities) Build(ctx context.Context, in StepInput) (StepResult, error) {
	facts, err := a.logOf(in.Input).Load(ctx, in.PBC)
	if err != nil {
		return StepResult{}, err
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		return StepResult{}, err
	}
	if len(v.Commits) == 0 {
		return StepResult{OK: false, Step: in.Step, Detail: "没有可构建的提交"}, nil
	}
	head := v.Commits[0]
	var cond []store.AppendCondition
	var spec *domain.SpecDelivery
	if in.SpecStart != nil {
		spec = activeSpec(v, in)
		if !specHeadMatches(v, in, spec) || v.Test == nil || v.Test.Commit != head.No || v.Test.ItemID != in.ItemID {
			return StepResult{Step: in.Step, Detail: "无法构建缺少本轮测试证据的提交"}, nil
		}
		cond = append(cond, store.AppendCondition{AfterSeq: v.Seq})
	}
	files := codeFiles(v, head)
	if len(files) == 0 {
		return StepResult{OK: false, Step: in.Step, Detail: "提交里没有代码制品，无法构建"}, nil
	}

	finishStage, stageErr := a.beginWorkerStage(ctx, "x-ops", in.PBC, in.ItemID, "构建产物", trimTitle(in.Title))
	if stageErr != nil {
		if errors.Is(stageErr, ErrWorkerDisabled) {
			return StepResult{OK: false, Step: in.Step, Detail: stageErr.Error()}, nil
		}
		return StepResult{}, stageErr
	}
	buildOK := false
	defer func() { finishStage(buildOK, 0) }()

	digest, binary, detail := "", false, ""
	if a.D.Exec == nil {
		// 没有执行侧就不构建：宁可这一步失败，也不能记下一个假的 digest。
		// 以前这里是 mockBuilder——用树摘要拼一个 sha256:TreeSHA-...，
		// 看着像镜像摘要，其实什么字节都没编译过。
		return StepResult{OK: false, Step: in.Step, Detail: "没有执行侧，无法构建（不接受假的 digest）"}, nil
	}
	unit, err := a.loadUnit(ctx, in.Input)
	if err != nil {
		return StepResult{}, fmt.Errorf("读取交付单元登记：%w", err)
	}
	var out BuildOut
	isolated := head.Isolated || usesDSH(spec) || (head.Execution == nil && v.RequiresIsolatedGo())
	if isolated {
		if a.D.Coding == nil {
			return StepResult{Step: in.Step, Detail: "本轮的 DSH 隔离执行器未配置"}, nil
		}
		out, err = a.D.Coding.Build(ctx, files)
	} else {
		out, err = a.D.Exec.Build(ctx, in.PBC, head.No, domain.ParseKind(unit.Kind), files, head.Execution)
	}
	if err != nil {
		return StepResult{OK: false, Step: in.Step, Detail: "构建失败：" + err.Error()}, nil
	}
	digest, binary, detail = out.Digest, out.Binary, out.Detail
	p := map[string]any{"id": in.ItemID, "commit": head.No, "digest": digest, "treeSha": head.TreeSHA, "binary": binary}
	if isolated {
		p["sandbox"], p["isolated"] = out.Sandbox, true
	}
	if head.Execution != nil {
		p["execution"] = head.Execution
	}
	if _, err := a.logOf(in.Input).AppendOp(ctx, in.PBC, in.OpID+"/image",
		store.FactBuildSucceeded, "x-ops", p, cond...); err != nil {
		return StepResult{}, err
	}
	a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
		"pbc": in.PBC, "item": in.ItemID, "kind": "build",
		"commit": head.No, "digest": digest,
	})
	doneRes, doneErr := a.done(ctx, in, "build", StepResult{OK: true, Step: in.Step, Detail: digest + " · " + detail})
	buildOK = doneErr == nil && doneRes.OK
	return doneRes, doneErr
}

// Deploy 部署到目标环境（非生产）。
//
// 真部署：把构建产物跑起来，等它的 /healthz 真的返回 200 才算成功。
// 没有独立进程的产物（Agent 定义）如实说「没有独立进程」，不编 URL。
func (a *Activities) Deploy(ctx context.Context, in StepInput) (StepResult, error) {
	facts, err := a.logOf(in.Input).Load(ctx, in.PBC)
	if err != nil {
		return StepResult{}, err
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		return StepResult{}, err
	}
	if len(v.Commits) == 0 {
		return StepResult{OK: false, Step: in.Step, Detail: "没有可部署的提交"}, nil
	}
	head := v.Commits[0]
	if head.Digest == "" {
		return StepResult{OK: false, Step: in.Step, Detail: "镜像未构建"}, nil
	}
	binary := v.Binaries[head.No]
	if head.Isolated {
		return StepResult{Step: in.Step, Detail: "此制品需要独立应用运行环境"}, nil
	}
	finishStage, stageErr := a.beginWorkerStage(ctx, "x-ops", in.PBC, in.ItemID, "环境部署", trimTitle(in.Title))
	if stageErr != nil {
		if errors.Is(stageErr, ErrWorkerDisabled) {
			return StepResult{OK: false, Step: in.Step, Detail: stageErr.Error()}, nil
		}
		return StepResult{}, stageErr
	}
	deployOK := false
	defer func() { finishStage(deployOK, 0) }()
	if a.D.Exec != nil {
		out, err := a.D.Exec.Deploy(ctx, in.PBC, in.Env, head.No, head.Digest, binary, head.Execution)
		if err != nil {
			return StepResult{OK: false, Step: in.Step, Detail: "部署失败：" + err.Error()}, nil
		}
		if out.Skipped {
			doneRes, doneErr := a.done(ctx, in, "deploy", StepResult{OK: true, Step: in.Step, Detail: out.Detail})
			deployOK = doneErr == nil && doneRes.OK
			return doneRes, doneErr
		}
		d := store.Deploy{ID: in.ItemID, Tag: "", Commit: head.No, URL: out.URL, Env: in.Env, At: stamp(), By: "x-ops", Status: "success", RuntimeID: out.RuntimeID}
		if _, err := a.logOf(in.Input).AppendOp(ctx, in.PBC, in.OpID+"/deploy",
			store.FactDeploySucceeded, "x-ops", d); err != nil {
			return StepResult{}, err
		}
		a.publish(ctx, in.Input, TopicItemChanged, map[string]any{
			"pbc": in.PBC, "item": in.ItemID, "kind": "deploy",
			"env": in.Env, "url": out.URL, "health": out.Health,
		})
		doneRes, doneErr := a.done(ctx, in, "deploy", StepResult{OK: true, Step: in.Step, URL: out.URL,
			Detail: "已部署 " + in.Env + " · 健康检查 " + out.Health})
		deployOK = doneErr == nil && doneRes.OK
		return doneRes, doneErr
	}
	// 无执行侧：退回旧行为（单测夹具）。
	u := "https://" + in.Env + ".i3.internal/" + in.PBC + "-" + randHex(4)
	d := store.Deploy{ID: in.ItemID, Tag: "", Commit: head.No, URL: u, At: stamp(), By: "x-ops", Status: "success"}
	if _, err := a.logOf(in.Input).AppendOp(ctx, in.PBC, in.OpID+"/deploy",
		store.FactDeploySucceeded, "x-ops", d); err != nil {
		return StepResult{}, err
	}
	doneRes, doneErr := a.done(ctx, in, "deploy", StepResult{OK: true, Step: in.Step, URL: u, Detail: "已部署 " + in.Env})
	deployOK = doneErr == nil && doneRes.OK
	return doneRes, doneErr
}

// Publish 为升级前的工作流保留，恢复后写入前要核对当时可见的交付证据。
func (a *Activities) Publish(ctx context.Context, in StepInput) (StepResult, error) {
	log := a.logOf(in.Input)
	facts, err := log.Load(ctx, in.PBC)
	if err != nil {
		return StepResult{}, err
	}
	for _, f := range facts {
		if f.OpID != in.OpID+"/tag" || f.Type != store.FactTagCreated {
			continue
		}
		// 已打 tag 的重试继续写发布事实，后续草稿不应改变该次交付的身份。
		var saved struct {
			Tag    string `json:"tag"`
			Commit string `json:"commit"`
		}
		if err := json.Unmarshal(f.Payload, &saved); err != nil {
			return StepResult{}, err
		}
		snapshot, err := store.ProjectAsOf(in.PBC, facts, f.Seq)
		if err != nil {
			return StepResult{}, err
		}
		return a.finishPublish(ctx, in, snapshot, saved.Tag, saved.Commit)
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		return StepResult{}, err
	}
	if len(v.Commits) == 0 {
		return StepResult{OK: false, Step: in.Step, Detail: "没有可发布的提交"}, nil
	}
	head := v.Commits[0]
	if head.Tag != "" {
		return StepResult{OK: false, Step: in.Step, Detail: "当前提交已打 tag " + head.Tag}, nil
	}

	pbcGates := domain.CheckCommit(head, v.Versions, v.VisualUnhandledFor(head.No))
	// 闸的构成跟单元类型走：PBC 看四闸，Agent 看四闸（上游/工具/digest/评测），
	// 组合两边都要过 + 服务验收。以前这里一律按 PBC 四闸判——
	// 结果是 Agent / 组合单元只要制品齐了就能发，它自己的评测与服务验收根本没参与。
	gates := pbcGates
	unit := a.unitOf(ctx, in.Input)
	kind := domain.ParseKind(unit.Kind)
	switch kind {
	case domain.KindPBC:
		gates = append(gates, domain.E2EGate(v.E2EEvidenceFor(head.No)))
	case domain.KindAgent:
		gates = domain.AgentGates(a.agentOf(ctx, in.Input, unit.AgentID))
	case domain.KindHybrid:
		sv := domain.SvcVerify{}
		if v.SvcVerify != nil {
			sv = *v.SvcVerify
		}
		gates = domain.HybridGates(pbcGates, sv, domain.AgentGates(a.agentOf(ctx, in.Input, unit.AgentID)))
	}
	if !domain.GatesPass(gates) {
		var bad string
		for _, g := range gates {
			if !g.OK {
				bad = g.Label + "：" + g.Detail
				break
			}
		}
		return StepResult{OK: false, Step: in.Step, Detail: "发布闸未过：" + bad}, nil
	}
	if kind != domain.KindAgent && (len(v.Checks) == 0 || v.CheckCommit != head.No) {
		return StepResult{OK: false, Step: in.Step, Detail: "当前提交缺少人工验收清单"}, nil
	}
	if kind != domain.KindAgent && (v.Test == nil || v.Test.Commit != head.No || v.Test.Pass != v.Test.Total) {
		return StepResult{OK: false, Step: in.Step, Detail: "当前提交缺少通过的机器测试"}, nil
	}

	tag := domain.NextTag(v.Tags)
	// 与 BFF 的打 tag 同一条规矩：先定格「凭什么是这组闸」，再落 tag。
	ev := store.GateEvaluation{Tag: tag, Commit: head.No, Gates: gates, By: "SA"}
	if v.Test != nil {
		t := *v.Test
		ev.Test = &t
	}
	for _, c := range v.Checks {
		ev.Checks.Total++
		switch c.ST {
		case domain.CheckPass:
			ev.Checks.Pass++
		case domain.CheckFail:
			ev.Checks.Fail++
		default:
			ev.Checks.Todo++
		}
	}
	if ev.Checks.Pass != ev.Checks.Total {
		return StepResult{OK: false, Step: in.Step, Detail: "人工验收未全过"}, nil
	}
	p := map[string]any{"tag": tag, "commit": head.No, "treeSha": head.TreeSHA, "digest": head.Digest}
	saved, err := log.AppendOp(ctx, in.PBC, in.OpID+"/tag", store.FactTagCreated, "SA", p, store.AppendCondition{
		AfterSeq: v.Seq,
		Before:   []store.PendingFact{{Type: store.FactGateEvaluated, Payload: ev}},
	})
	if err != nil {
		return StepResult{}, err
	}
	if saved.Seq != v.Seq+2 {
		return StepResult{}, store.ErrSnapshotChanged
	}
	return a.finishPublish(ctx, in, v, tag, head.No)
}

func (a *Activities) finishPublish(ctx context.Context, in StepInput, v *store.View, tag, commit string) (StepResult, error) {
	// 发布事实与打 tag 分开记：tag 可回滚，published 不可。
	pub := map[string]any{
		"id": in.ItemID, "version": commit, "tag": tag, "url": deployURL(v),
	}
	if _, err := a.logOf(in.Input).AppendOp(ctx, in.PBC, in.OpID+"/published",
		store.FactItemPublished, "SA", pub); err != nil {
		return StepResult{}, err
	}
	a.publish(ctx, in.Input, TopicTagCreated,
		map[string]any{"pbc": in.PBC, "tag": tag, "commit": commit})
	return a.done(ctx, in, "tag", StepResult{OK: true, Step: in.Step, Tag: tag, CommitNo: commit, Detail: "已打 tag " + tag})
}

// ---------- 纯辅助 ----------

// publish 发一条领域事件到总线，并附带本次工作项所属账本前缀 ledger（Gitee #IL3GBJ）。
//
// 发出去的每条事件，BFF 的订阅端都会收回来：先按 ledger / CloudEvent.source 核对归属，
// 只把属于本实例的事件落成 event.received 事实，避免共用 Redis 的多实例相互污染 events 账本。
func (a *Activities) publish(ctx context.Context, in Input, topic string, data map[string]any) {
	if a.D.Pub == nil {
		return
	}
	payload := make(map[string]any, len(data)+1)
	for k, v := range data {
		payload[k] = v
	}
	if _, exists := payload["ledger"]; !exists {
		if log := a.logOf(in); log != nil {
			payload["ledger"] = log.Prefix()
		} else {
			payload["ledger"] = in.Ledger
		}
	}
	_ = a.D.Pub.Publish(ctx, topic, payload)
}

func deployURL(v *store.View) string {
	for i := len(v.Deploys) - 1; i >= 0; i-- {
		if v.Deploys[i].URL != "" {
			return v.Deploys[i].URL
		}
	}
	return ""
}

func artifactStageLabel(t domain.Artifact) string {
	switch t {
	case domain.Code:
		return "生成源码"
	case domain.Proto:
		return "原型生成"
	case domain.PRD, domain.Backlog:
		return "需求生成"
	case domain.AD:
		return "架构生成"
	case domain.AT:
		return "验收标准生成"
	default:
		return "生成源码"
	}
}

func nextCommitNo(commits []domain.Commit) string {
	if len(commits) == 0 {
		return "1.0.1"
	}
	v, err := domain.NextVersion(commits[0].No)
	if err != nil {
		return "1.0.1"
	}
	return v
}

func commitMsg(drafts []domain.Version) string {
	s := ""
	for i, d := range drafts {
		if i > 0 {
			s += " · "
		}
		s += string(d.T) + " " + d.V
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

func trimTitle(s string) string {
	r := []rune(s)
	if len(r) > 22 {
		return string(r[:22])
	}
	return s
}

func countUI(tree domain.Tree) int {
	n := 0
	for _, t := range []domain.Artifact{domain.Proto, domain.AT} {
		if tree[t] != "" {
			n += 2
		}
	}
	return n
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
