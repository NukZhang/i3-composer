package wf

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dapr/durabletask-go/workflow"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/logsafe"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	actBacklogRun        = "i3-backlog-run-execute-v1"
	actBacklogRunFailure = "i3-backlog-run-failure-v1"
)

var (
	errBacklogWorkspaceWrite = errors.New("未能将代码工作区写入账本")
	errBacklogWorkspaceRead  = errors.New("未能回读账本已接受的代码工作区")
	errBacklogRunFinished    = errors.New("执行已登记终态")
	errBacklogCommitEvidence = errors.New("提交证据不完整")
)

// ErrBacklogRunStale 表示已核对的输入或代码已换版，或缺少足以推进的证据。
var ErrBacklogRunStale = errors.New("执行版本不可推进")

// ErrBacklogRunUnverified 可重试，不能把临时缺失的证据写成已确认过期。
var ErrBacklogRunUnverified = errors.New("暂时判不了执行版本")

type BacklogRunInput struct {
	Ledger           string `json:"ledger"`
	ProjectID        string `json:"projectId"`
	UnitID           string `json:"unitId"`
	ID               string `json:"id"`
	RuntimeAttemptID string `json:"runtimeAttemptId,omitempty"`
}

type BacklogRunImage struct {
	ImageDigest         string
	ContainerID         string
	PreviewTarget       string
	RuntimeHealthStatus int
}

func (in BacklogRunInput) WorkflowID() string { return cmp.Or(in.RuntimeAttemptID, in.ID) }

func BacklogRunWorkflowName(base string) string { return base + "-backlog-run-v1" }

func BacklogRun(ctx *workflow.WorkflowContext) (any, error) {
	var in BacklogRunInput
	if err := ctx.GetInput(&in); err != nil {
		return nil, err
	}
	if in.ID == "" || in.WorkflowID() != ctx.ID() {
		return nil, fmt.Errorf("Backlog 执行缺少已预约的实例号")
	}
	var result store.BacklogRunExecution
	err := ctx.CallActivity(actBacklogRun, workflow.WithActivityInput(in), workflow.WithActivityRetryPolicy(retry)).Await(&result)
	if err == nil {
		return result, nil
	}
	// 执行活动因基础设施异常耗尽重试时，单独尝试登记终态，由落链通知直接刷新工作台。
	var recorded store.BacklogRunExecution
	recordErr := ctx.CallActivity(actBacklogRunFailure, workflow.WithActivityInput(in), workflow.WithActivityRetryPolicy(retry)).Await(&recorded)
	if recordErr == nil && recorded.ID == in.ID && recorded.Stage != "workflow" {
		// 重试穷尽前另一个活动可能已经登记业务终态。以该终态作为工作流结果。
		return recorded, nil
	}
	return result, errors.Join(err, recordErr)
}

// RecordBacklogRunFailure 与正常活动共用终态键，保留已经落链的实际结果。
func (a *Activities) RecordBacklogRunFailure(ctx context.Context, in BacklogRunInput) (store.BacklogRunExecution, error) {
	log := a.logOf(Input{Ledger: in.Ledger})
	registry, _, err := log.RegistryFacts(ctx, "units")
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	facts, err := log.Load(ctx, in.UnitID)
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	run, err := backlogRunByID(in, registry, facts)
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	if run.RuntimeAttemptID != in.RuntimeAttemptID {
		return store.BacklogRunExecution{}, store.ErrSnapshotChanged
	}
	if run.Result != nil {
		result := *run.Result
		result.Error = logsafe.Text(result.Error)
		return result, nil
	}
	if run.Status != "queued" && run.Status != "running" {
		return store.BacklogRunExecution{}, fmt.Errorf("当前 Backlog 执行无法登记工作流失败")
	}
	evidence := store.BacklogRunResultRecord{BacklogRunExecution: store.BacklogRunExecution{
		ID: run.ID, Stage: "workflow", Error: "工作流执行失败，请查看本轮运行详情",
	}}
	if in.RuntimeAttemptID != "" || run.BuildEvidence != nil {
		if run.BuildEvidence == nil {
			return store.BacklogRunExecution{}, errBacklogBuildEvidence
		}
		evidence = BacklogRuntimeResult(run)
		evidence.Error = "隔离实例未取得可核对的启动结果，可以使用锁定镜像重试"
		if run.RuntimeStarted() {
			evidence.Error = "隔离实例启动超时或暂时不可用，可以重试启动"
		}
	}
	fact, err := log.AppendOp(ctx, in.UnitID, in.WorkflowID()+"/finish", store.FactBacklogRunFinished, "DA", evidence,
		store.AppendCondition{AfterSeq: len(facts)})
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	return backlogRecordedResult(fact)
}

func backlogRecordedResult(fact store.Fact) (store.BacklogRunExecution, error) {
	var recorded store.BacklogRunResultRecord
	err := json.Unmarshal(fact.Payload, &recorded)
	recorded.Error = logsafe.Text(recorded.Error)
	return recorded.BacklogRunExecution, err
}

func (a *Activities) executeBacklogRun(ctx context.Context, in BacklogRunInput) (store.BacklogRunExecution, error) {
	log := a.logOf(Input{Ledger: in.Ledger})
	registry, registryLog, err := log.RegistryFacts(ctx, store.UnitsLog)
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	facts, err := log.Load(ctx, in.UnitID)
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	run, err := backlogRunByID(in, registry, facts)
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	if run.RuntimeAttemptID != in.RuntimeAttemptID {
		return store.BacklogRunExecution{}, store.ErrSnapshotChanged
	}
	if run.Result != nil {
		result := *run.Result
		result.Error = logsafe.Text(result.Error)
		return result, nil
	}
	if in.RuntimeAttemptID != "" {
		return a.executeBacklogRuntimeRetry(ctx, log, in, run)
	}
	if run.Contract == nil || (run.Status != "queued" && run.Status != "running") {
		return store.BacklogRunExecution{}, fmt.Errorf("当前 Backlog 执行未固定契约")
	}
	if run.TaskContractRequired() {
		issues, err := run.TaskEvidence(registryLog, registry, facts)
		if err != nil {
			return store.BacklogRunExecution{}, err
		}
		if len(issues) > 0 {
			return store.BacklogRunExecution{}, issues[0]
		}
	}
	if run.Status == "queued" {
		condition := store.AppendCondition{AfterSeq: len(facts)}
		if a.D.CheckBacklogRunCurrent != nil {
			condition, err = a.D.CheckBacklogRunCurrent(ctx, log, run)
		}
		if err != nil {
			if !errors.Is(err, ErrBacklogRunStale) {
				return store.BacklogRunExecution{}, err
			}
			return recordBacklogResult(ctx, log, in, store.BacklogRunResultRecord{
				BacklogRunExecution: store.BacklogRunExecution{ID: run.ID, Stage: "workflow", Error: err.Error()},
			})
		}
		// backlog.run.started 同时把「生成代码工作区」推到 running，所以执行者也要跟着它落账：
		// 后面的 stage 事实对已经在跑的节点不再重复登记，补不上这一步的「谁在干」。
		started := store.BacklogRunStartedRecord{ID: in.ID, Executor: backlogStageExecutor("generate")}
		if condition.Guard != nil {
			started.VersionGuarded = true
			_, err = log.Append(ctx, in.UnitID, store.FactBacklogRunStarted, "DA", started, condition)
		} else {
			_, err = log.AppendOp(ctx, in.UnitID, in.ID+"/start", store.FactBacklogRunStarted, "DA", started, condition)
		}
		if err != nil {
			return store.BacklogRunExecution{}, err
		}
	}
	progress := func(stage, state, evidence string) (string, error) {
		requiresVersion := (stage == "commit" && state == "passed") ||
			(state == "running" && (stage == "commit" || stage == "build" || stage == "recover" || stage == "runtime"))
		if requiresVersion && a.D.CheckBacklogRunCurrent != nil {
			// 以双账本 CAS 接受的节点事实为开始时间。节点开始后还能留下实际结果。
			return retryBacklogGuardedWrite(func() (store.AppendCondition, error) {
				return a.D.CheckBacklogRunCurrent(ctx, log, run)
			}, func(condition store.AppendCondition) (string, error) {
				return recordBacklogStage(ctx, log, in, stage, state, evidence, &condition)
			})
		}
		return recordBacklogStage(ctx, log, in, stage, state, evidence, nil)
	}
	// 活动只认预约时的契约、范围和目标环境。这里不会再读取单元的当前草稿。
	files, digest, err := a.backlogWorkspace(ctx, log, run)
	if errors.Is(err, errBacklogWorkspaceWrite) || errors.Is(err, errBacklogWorkspaceRead) || ctx.Err() != nil {
		return store.BacklogRunExecution{}, errors.Join(err, ctx.Err())
	}
	var evidence store.BacklogRunResultRecord
	if err != nil {
		evidence.BacklogRunExecution = store.BacklogRunExecution{
			ID: run.ID, Stage: "generate", Error: "代码工作区生成受阻：" + err.Error(),
		}
	} else {
		if run.SourceCheck == nil {
			if _, err := progress("check", "running", ""); err != nil {
				return store.BacklogRunExecution{}, err
			}
		}
		report, err := a.checkBacklogWorkspace(ctx, log, in, registry, run, digest, files)
		if err != nil {
			return store.BacklogRunExecution{}, err
		}
		var tests store.BacklogTestReport
		if report.Passed() {
			if run.TestReport == nil {
				if _, err := progress("tests", "running", ""); err != nil {
					return store.BacklogRunExecution{}, err
				}
			}
			tests, err = a.testBacklogWorkspace(ctx, log, in, registry, run, digest, files)
			if err != nil {
				return store.BacklogRunExecution{}, err
			}
		}
		persistCommit := func(artifact store.BacklogCommitArtifact) (string, error) {
			if a.D.CheckBacklogRunCurrent == nil {
				return "", fmt.Errorf("%w：提交时无法核对版本", errBacklogCommitEvidence)
			}
			return retryBacklogGuardedWrite(func() (store.AppendCondition, error) {
				return a.D.CheckBacklogRunCurrent(ctx, log, run)
			}, func(condition store.AppendCondition) (string, error) {
				return recordBacklogCommit(ctx, log, in, artifact, condition)
			})
		}
		finishImage := func(result store.BacklogRunResultRecord) (*store.BacklogRunResultRecord, error) {
			return a.finishCommittedBacklogImage(ctx, log, in, files, progress, result)
		}
		evidence, err = a.runBacklogProject(ctx, run, files, report, tests, progress, persistCommit, finishImage)
		if errors.Is(err, ErrBacklogRunStale) || errors.Is(err, errBacklogBuildEvidence) {
			evidence.Error = err.Error()
		} else if err != nil {
			return store.BacklogRunExecution{}, err
		}
	}
	return recordBacklogResult(ctx, log, in, evidence)
}

// 其他项目也会推进登记账本。CAS 冲突时复核本轮版本，只重试写入已取得的制品。
func retryBacklogGuardedWrite[T any](current func() (store.AppendCondition, error), appendFact func(store.AppendCondition) (T, error)) (T, error) {
	var zero T
	for range 4 {
		condition, err := current()
		if err != nil {
			return zero, err
		}
		result, err := appendFact(condition)
		if !errors.Is(err, store.ErrSnapshotChanged) {
			return result, err
		}
	}
	return zero, store.ErrSnapshotChanged
}

func recordBacklogResult(ctx context.Context, log *store.Store, in BacklogRunInput, evidence store.BacklogRunResultRecord) (store.BacklogRunExecution, error) {
	facts, err := log.Load(ctx, in.UnitID)
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	registry, _, err := log.RegistryFacts(ctx, "units")
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	run, err := backlogRunByID(in, registry, facts)
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	if run.RuntimeAttemptID != in.RuntimeAttemptID || evidence.RuntimeAttemptID != in.RuntimeAttemptID {
		return store.BacklogRunExecution{}, store.ErrSnapshotChanged
	}
	if run.Result != nil {
		result := *run.Result
		result.Error = logsafe.Text(result.Error)
		return result, nil
	}
	if evidence.Error != "" && run.StagePassed(evidence.Stage) {
		// 另一次活动已完成这一阶段。重试从已接受的制品继续，不能回写本次尝试的失败。
		return store.BacklogRunExecution{}, store.ErrSnapshotChanged
	}
	if evidence.Commit != "" && run.TaskContractRequired() {
		if run.StageEvidence("commit") != evidence.Commit {
			return store.BacklogRunExecution{}, store.ErrSnapshotChanged
		}
		if run.CommitEvidence != nil {
			evidence.AtomicCommit = run.CommitEvidence.Number
		}
	}
	if evidence.BuiltImage != "" && (run.BuildEvidence == nil ||
		run.BuildEvidence.Artifact.ImageDigest != evidence.BuiltImage || run.BuildEvidence.Artifact.BinaryDigest != evidence.BinaryDigest) {
		return store.BacklogRunExecution{}, store.ErrSnapshotChanged
	}
	evidence.Error = logsafe.Text(evidence.Error)
	fact, err := log.AppendOp(ctx, in.UnitID, in.WorkflowID()+"/finish", store.FactBacklogRunFinished, "DA", evidence,
		store.AppendCondition{AfterSeq: len(facts)})
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	return backlogRecordedResult(fact)
}

// 进度沿用执行号与幂等键。并发写入只使用账本第一次接受的制品。
func recordBacklogStage(ctx context.Context, log *store.Store, in BacklogRunInput, stage, state, evidence string, condition *store.AppendCondition) (string, error) {
	facts, err := log.Load(ctx, in.UnitID)
	if err != nil {
		return "", err
	}
	registry, _, err := log.RegistryFacts(ctx, "units")
	if err != nil {
		return "", err
	}
	run, err := backlogRunByID(in, registry, facts)
	if err != nil {
		return "", err
	}
	retryStarting := run.Status == "queued" && in.RuntimeAttemptID != "" && stage == "runtime" && state == "running"
	if (run.Status != "running" && !retryStarting) || run.RuntimeAttemptID != in.RuntimeAttemptID {
		return "", errBacklogRunFinished
	}
	if accepted := run.StageEvidence(stage); accepted != "" {
		return accepted, nil
	}
	var fact store.Fact
	if condition != nil && condition.Guard != nil {
		payload := store.BacklogRunStageRecord{ID: in.ID, Stage: stage, State: state, Evidence: evidence, VersionGuarded: true,
			RuntimeAttemptID: in.RuntimeAttemptID, Executor: backlogStageExecutor(stage)}
		fact, err = log.Append(ctx, in.UnitID, store.FactBacklogRunStage, "DA", payload, *condition)
	} else {
		payload := store.BacklogRunStageRecord{ID: in.ID, Stage: stage, State: state, Evidence: evidence,
			Executor: backlogStageExecutor(stage)}
		fact, err = log.AppendOp(ctx, in.UnitID, in.ID+"/stage/"+stage+"/"+state, store.FactBacklogRunStage, "DA", payload,
			store.AppendCondition{AfterSeq: len(facts)})
	}
	if err != nil {
		return "", err
	}
	var accepted store.BacklogRunStageRecord
	err = json.Unmarshal(fact.Payload, &accepted)
	return accepted.Evidence, err
}

func recordBacklogCommit(ctx context.Context, log *store.Store, in BacklogRunInput, artifact store.BacklogCommitArtifact, condition store.AppendCondition) (string, error) {
	facts, err := log.Load(ctx, in.UnitID)
	if err != nil {
		return "", err
	}
	registry, registryLog, err := log.RegistryFacts(ctx, "units")
	if err != nil {
		return "", err
	}
	runs, err := store.ProjectBacklogRuns(in.ProjectID, in.UnitID, registryLog, registry, facts)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(runs, func(run store.BacklogRun) bool { return run.ID == in.ID })
	if i < 0 || runs[i].Status != "running" {
		return "", errBacklogRunFinished
	}
	run := runs[i]
	if accepted := run.StageEvidence("commit"); accepted != "" {
		return accepted, nil
	}
	issues, err := run.TaskEvidence(registryLog, registry, facts)
	if err != nil {
		return "", err
	}
	if len(issues) > 0 {
		return "", fmt.Errorf("%w：%w", errBacklogCommitEvidence, issues[0])
	}
	// 证据回传（ISS-06）：命令清单、测试结果摘要从本轮账本证据誊写，
	// worktree 基线目前没有写入方（ISS-05 落地后由作业侧填），保持为空。
	// 这三项都由 NewBacklogRunCommit 校验它与本轮报告同源，缺一项就留空——
	// 门禁据此判 Unknown，而不是拿这一轮的空值当「查过了」。
	artifact.Commands = backlogCommitCommands(run, artifact.Commands)
	if artifact.TestLogDigest == "" && run.TestReport != nil {
		artifact.TestLogDigest = run.TestReport.LogDigest
	}
	commit, err := store.NewBacklogRunCommit(run, store.LatestBacklogRunCommit(runs, run.RegistrySeq), artifact)
	if err != nil {
		return "", fmt.Errorf("%w：%w", errBacklogCommitEvidence, err)
	}
	if condition.Guard == nil {
		return "", fmt.Errorf("%w：未取得双账本版本凭据", errBacklogCommitEvidence)
	}
	// 完整树与提交节点由同一事实接受，版本门禁的双账本凭据也指向该事实。
	commit.VersionGuarded = true
	fact, err := log.Append(ctx, in.UnitID, store.FactBacklogRunCommitted, "DA", commit, condition)
	if err != nil {
		return "", err
	}
	var accepted store.BacklogRunCommit
	if err := json.Unmarshal(fact.Payload, &accepted); err != nil {
		return "", err
	}
	return accepted.Artifact.BundleDigest, nil
}

// backlogCommitCommands 把同一轮已经落账的执行证据誊写成命令清单。
//
// 来源只有两处，都不是新造：源码检查报告里的 go 命令（含参数），
// 以及测试报告记录的那条测试命令。阶段沿用报告里的登记（list / vet / build），
// 不压成一个笼统的「check」——页面要回答的是「跑了哪些命令」，
// 把三步都写成 check 等于又退回到只有步骤名。
// 做去重是因为同一轮里可能重复登记同一条命令，重复会让人误以为跑了两遍。
func backlogCommitCommands(run store.BacklogRun, existing []store.BacklogCommand) []store.BacklogCommand {
	out := slices.Clone(existing)
	seen := make(map[store.BacklogCommand]bool, len(out)+4)
	for _, command := range out {
		seen[command] = true
	}
	add := func(stage, command string) {
		if strings.TrimSpace(command) == "" {
			return
		}
		entry := store.BacklogCommand{Stage: stage, Command: command}
		if seen[entry] {
			return
		}
		seen[entry] = true
		out = append(out, entry)
	}
	if run.SourceCheck != nil {
		for _, command := range run.SourceCheck.Commands {
			stage := command.Stage
			if strings.TrimSpace(stage) == "" {
				stage = "check"
			}
			add(stage, command.Command)
		}
	}
	if run.TestReport != nil {
		add("test", run.TestReport.TestCommand)
	}
	return out
}

func backlogRunByID(in BacklogRunInput, registry, facts []store.Fact) (store.BacklogRun, error) {
	runs, err := store.ProjectBacklogRuns(in.ProjectID, in.UnitID, "units", registry, facts)
	if err != nil {
		return store.BacklogRun{}, err
	}
	i := slices.IndexFunc(runs, func(run store.BacklogRun) bool { return run.ID == in.ID })
	if i < 0 {
		return store.BacklogRun{}, fmt.Errorf("缺少 Backlog 执行预约 %s", in.ID)
	}
	return runs[i], nil
}

func (a *Activities) runBacklogProject(ctx context.Context, run store.BacklogRun, files map[string]string, report store.BacklogSourceReport, tests store.BacklogTestReport,
	progress func(stage, state, evidence string) (string, error),
	persistCommit func(store.BacklogCommitArtifact) (string, error),
	finishImage func(store.BacklogRunResultRecord) (*store.BacklogRunResultRecord, error)) (store.BacklogRunResultRecord, error) {
	result := store.BacklogRunResultRecord{BacklogRunExecution: store.BacklogRunExecution{ID: run.ID, Stage: "tests"}}
	fail := func(err error) (store.BacklogRunResultRecord, error) {
		result.Error = err.Error()
		return result, nil
	}
	if !report.Passed() {
		result.Stage = "check"
		return fail(fmt.Errorf("代码工作区未通过依赖、静态检查或编译，请查看检查报告"))
	}
	for _, test := range tests.Cases {
		if test.TestID != "" && test.Status == "passed" {
			result.PassedTestIDs = append(result.PassedTestIDs, test.TestID)
		}
	}
	if !run.AcceptsTestReport(tests) {
		return fail(fmt.Errorf("验收用例实跑通过 %d/%d，仍有失败或漏跑", len(result.PassedTestIDs), len(run.AutomaticTestIDs)))
	}
	if a.D.BuildBacklogSource == nil || a.D.CheckAndCommitBacklog == nil || a.D.ResumeBacklogImage == nil || a.D.StartBacklogImage == nil {
		result.Stage = "workflow"
		return fail(fmt.Errorf("判不了：Backlog 工程执行器或镜像运行器未接入"))
	}
	result.Stage = "commit"
	result.Commit = run.StageEvidence("commit")
	if result.Commit == "" {
		var artifact store.BacklogCommitArtifact
		commitProgress := func(stage, state, digest string) (string, error) {
			if state == "passed" && run.TaskContractRequired() {
				return persistCommit(artifact)
			}
			return progress(stage, state, digest)
		}
		commit, activityErr, ledgerErr := runBacklogArtifactStage("commit", commitProgress, func() (string, error) {
			var err error
			artifact, err = a.D.CheckAndCommitBacklog(ctx, run.ID, files)
			return artifact.BundleDigest, err
		})
		result.Commit = commit
		if errors.Is(ledgerErr, errBacklogCommitEvidence) {
			return fail(ledgerErr)
		}
		if ledgerErr != nil {
			return result, ledgerErr
		}
		if activityErr != nil {
			return fail(activityErr)
		}
	}
	if finishImage != nil {
		completed, err := finishImage(result)
		if completed != nil {
			return *completed, err
		}
	}
	// 并发活动可能已经启动容器。先核对实际实例，再决定是否需要编译和启动。
	result.Stage = "runtime"
	if _, err := progress("recover", "running", ""); err != nil {
		return result, err
	}
	var image BacklogRunImage
	var err error
	result.BinaryDigest, image, err = a.D.ResumeBacklogImage(ctx, run.ID, run.Environment)
	if err != nil {
		return fail(err)
	}
	if _, err := progress("recover", "passed", ""); err != nil {
		return result, err
	}
	if result.BinaryDigest == "" {
		result.Stage = "build"
		result.BinaryDigest = run.StageEvidence("build")
		if result.BinaryDigest == "" {
			binary, activityErr, ledgerErr := runBacklogArtifactStage("build", progress, func() (string, error) {
				return a.D.BuildBacklogSource(ctx, run.ID, files)
			})
			result.BinaryDigest = binary
			if ledgerErr != nil {
				return result, ledgerErr
			}
			if activityErr != nil {
				return fail(activityErr)
			}
		}
		result.Stage = "runtime"
		if _, err := progress("runtime", "running", ""); err != nil {
			return result, err
		}
		image, err = a.D.StartBacklogImage(ctx, run.ID, run.Environment, result.BinaryDigest)
		if err != nil {
			// 上一活动的创建请求可能在本轮编译途中才生效。仍需完整核验命中的原容器。
			if _, err := progress("runtime", "running", ""); err != nil {
				return result, err
			}
			digest, recovered, resumeErr := a.D.ResumeBacklogImage(ctx, run.ID, run.Environment)
			if resumeErr != nil || digest == "" {
				return fail(errors.Join(err, resumeErr))
			}
			result.BinaryDigest, image = digest, recovered
		}
	}
	if image.ImageDigest == "" || image.ContainerID == "" || image.PreviewTarget == "" {
		return fail(fmt.Errorf("缺少镜像、启动容器或预览检查证据"))
	}
	result.ImageDigest, result.ContainerID, result.PreviewTarget = image.ImageDigest, image.ContainerID, image.PreviewTarget
	result.PreviewReady, result.Stage = true, "ready"
	return result, nil
}

// 区分活动失败和进度落账失败：前者形成真实终态，后者让 Dapr 重试并复用已落链的制品。
func runBacklogArtifactStage(stage string, record func(string, string, string) (string, error), produce func() (string, error)) (value string, activityErr, ledgerErr error) {
	accepted, err := record(stage, "running", "")
	if err != nil || accepted != "" {
		return accepted, nil, err
	}
	value, activityErr = produce()
	if activityErr == nil && value != "" {
		accepted, err = record(stage, "passed", value)
		return accepted, nil, err
	}
	accepted, err = record(stage, "running", "")
	if err != nil || accepted != "" {
		return accepted, nil, err
	}
	if activityErr == nil {
		activityErr = fmt.Errorf("执行未产生可核对的制品")
	}
	return "", activityErr, nil
}

// backlogWorkspace 先登记生成结果，再用同一制品执行测试和提交。Dapr 重放时读取原工作区。
func (a *Activities) backlogWorkspace(ctx context.Context, log *store.Store, run store.BacklogRun) (map[string]string, string, error) {
	if run.Workspace != nil {
		return a.loadAcceptedBacklogWorkspace(run.Workspace.Digest)
	}
	if a.D.LoadBacklogWorkspace == nil {
		return nil, "", fmt.Errorf("代码工作区读取器未接入")
	}
	if a.D.GenBacklogCode == nil || a.D.SaveBacklogWorkspace == nil || a.D.BacklogCodeVersion == "" {
		return nil, "", fmt.Errorf("代码工作区存储、生成器或版本未配置")
	}
	files, err := a.D.GenBacklogCode(*run.Contract)
	if err != nil {
		return nil, "", err
	}
	digest, err := a.D.SaveBacklogWorkspace(files)
	if err != nil {
		return nil, "", err
	}
	// 落账前核对制品可读取，缓存的同摘要文件损坏时不会声称生成成功。
	saved, err := a.D.LoadBacklogWorkspace(digest)
	if err != nil {
		return nil, "", err
	}
	event := store.BacklogRunWorkspaceRecord{ID: run.ID, BacklogRunWorkspace: store.BacklogRunWorkspace{
		Digest: digest, Generator: a.D.BacklogCodeVersion,
	}}
	fact, err := log.AppendOp(ctx, run.UnitID, run.ID+"/workspace", store.FactBacklogRunWorkspace, "DA", event)
	if err != nil {
		return nil, "", fmt.Errorf("%w：%w", errBacklogWorkspaceWrite, err)
	}
	var recorded store.BacklogRunWorkspaceRecord
	if err := json.Unmarshal(fact.Payload, &recorded); err != nil {
		return nil, "", err
	}
	if recorded.Digest == digest {
		return saved, digest, nil
	}
	return a.loadAcceptedBacklogWorkspace(recorded.Digest)
}

func (a *Activities) loadAcceptedBacklogWorkspace(digest string) (map[string]string, string, error) {
	// 工作区已经落链。仓库短暂不可用时重试回读，不能把生成节点反转为失败。
	if a.D.LoadBacklogWorkspace == nil {
		return nil, "", errBacklogWorkspaceRead
	}
	files, err := a.D.LoadBacklogWorkspace(digest)
	if err != nil {
		return nil, "", fmt.Errorf("%w：%s", errBacklogWorkspaceRead, logsafe.Text(err.Error()))
	}
	return files, digest, nil
}

// 检查和自动测试读取同一工作区。只有当前摘要的落账结果可在活动重放时复用。
func (a *Activities) checkBacklogWorkspace(ctx context.Context, log *store.Store, in BacklogRunInput, registry []store.Fact, run store.BacklogRun, digest string, files map[string]string) (store.BacklogSourceReport, error) {
	if run.SourceCheck != nil && run.SourceCheck.WorkspaceDigest == digest {
		return *run.SourceCheck, nil
	}
	report := store.BacklogSourceReport{WorkspaceDigest: digest}
	switch {
	case a.D.CheckBacklogSourceEvidence != nil:
		// 带命令清单的路径优先：同一份检查，多做一件事是把命令串一起带回来。
		steps, evidence := a.D.CheckBacklogSourceEvidence(ctx, run.ID, files)
		report.Steps, report.Commands = steps, evidence.Commands
	case a.D.CheckBacklogSource != nil:
		report.Steps = a.D.CheckBacklogSource(ctx, run.ID, files)
	default:
		report.Steps = []store.BacklogSourceCheck{{Command: "list", Error: "源码检查器未接入"}}
	}
	if err := ctx.Err(); err != nil {
		return store.BacklogSourceReport{}, err
	}
	// 检查期间另一活动可能已经登记结果。先读全量投影，再用账本序号守护写入；冲突由活动重试。
	current, seq, err := currentBacklogWorkspace(ctx, log, in, registry, digest)
	if err != nil {
		return store.BacklogSourceReport{}, err
	}
	if current.SourceCheck != nil {
		return *current.SourceCheck, nil
	}
	event := store.BacklogSourceReportRecord{ID: run.ID, BacklogSourceReport: report}
	fact, err := log.AppendOp(ctx, run.UnitID, run.ID+"/source-check/"+digest, store.FactBacklogSourceCheck, "DA", event,
		store.AppendCondition{AfterSeq: seq})
	if err != nil {
		return store.BacklogSourceReport{}, fmt.Errorf("未能将代码检查报告写入账本：%w", err)
	}
	var recorded store.BacklogSourceReportRecord
	if err := json.Unmarshal(fact.Payload, &recorded); err != nil {
		return store.BacklogSourceReport{}, err
	}
	if recorded.WorkspaceDigest != digest || recorded.ID != run.ID {
		return store.BacklogSourceReport{}, fmt.Errorf("代码检查证据与当前工作区不一致")
	}
	return recorded.BacklogSourceReport, nil
}

func currentBacklogWorkspace(ctx context.Context, log *store.Store, in BacklogRunInput, registry []store.Fact, digest string) (store.BacklogRun, int, error) {
	facts, err := log.Load(ctx, in.UnitID)
	if err != nil {
		return store.BacklogRun{}, 0, err
	}
	current, err := backlogRunByID(in, registry, facts)
	if err != nil {
		return store.BacklogRun{}, 0, err
	}
	if current.Status != "running" || current.Workspace == nil || current.Workspace.Digest != digest {
		return store.BacklogRun{}, 0, fmt.Errorf("执行或工作区已变化，请重新读取运行状态")
	}
	return current, len(facts), nil
}

func (a *Activities) testBacklogWorkspace(ctx context.Context, log *store.Store, in BacklogRunInput, registry []store.Fact, run store.BacklogRun, digest string, files map[string]string) (store.BacklogTestReport, error) {
	if run.TestReport != nil && run.TestReport.WorkspaceDigest == digest {
		return *run.TestReport, nil
	}
	var report store.BacklogTestReport
	if a.D.TestBacklogSource == nil {
		report.Error = "Backlog 自动测试执行器未接入"
	} else {
		var err error
		report, err = a.D.TestBacklogSource(ctx, run.ID, files)
		if err != nil {
			return store.BacklogTestReport{}, err
		}
	}
	bindBacklogTestReport(&report, run, digest)
	current, seq, err := currentBacklogWorkspace(ctx, log, in, registry, digest)
	if err != nil {
		return store.BacklogTestReport{}, err
	}
	if current.SourceCheck == nil || !current.SourceCheck.Passed() {
		return store.BacklogTestReport{}, fmt.Errorf("缺少工作区检查通过的账本证据")
	}
	if current.TestReport != nil {
		return *current.TestReport, nil
	}
	entry := store.BacklogTestReportRecord{ID: run.ID, BacklogTestReport: report}
	fact, err := log.AppendOp(ctx, run.UnitID, run.ID+"/test-report/"+digest, store.FactBacklogTestReport, "DA", entry,
		store.AppendCondition{AfterSeq: seq})
	if err != nil {
		return store.BacklogTestReport{}, fmt.Errorf("未能将自动测试报告写入账本：%w", err)
	}
	var recorded store.BacklogTestReportRecord
	if err := json.Unmarshal(fact.Payload, &recorded); err != nil {
		return store.BacklogTestReport{}, err
	}
	if recorded.ID != run.ID || recorded.WorkspaceDigest != digest || recorded.GenerationID != run.GenerationID || recorded.ConfirmationSeq != run.ConfirmationSeq {
		return store.BacklogTestReport{}, fmt.Errorf("自动测试报告与当前工作区或 Backlog 版本不一致")
	}
	return recorded.BacklogTestReport, nil
}

// backlogExecutor 是 Backlog 自动执行六步的平台执行者名，与 wf 常规五步、
// spec.delivery 落账用的同一个名字（i3-pipeline），不另造新概念。
const backlogExecutor = "i3-pipeline"

// backlogStageExecutor 给出这一步实际干活的执行者。
//
// 为什么不拿事实的 actor：actor 记的是发起角色（PA/DA），人发起、机器干活。
// Backlog 自动跑的六步都在工作台执行侧完成：生成器在工作台里生成代码工作区，
// 检查、测试、提交、构建、启动容器也都是工作台执行侧做的，没有外部 Agent 参与，
// 所以执行者是平台执行器而不是某个 X 团队成员。
//
// 参数保留阶段名：哪一步以后交给外部 Agent（如 x-fe 接生成、x-qa 接验收），
// 只需在这里按 stage 分流，账本与投影的形状不动。
func backlogStageExecutor(stage string) string { return backlogExecutor }

func bindBacklogTestReport(report *store.BacklogTestReport, run store.BacklogRun, digest string) {
	report.WorkspaceDigest, report.GenerationID, report.ConfirmationSeq = digest, run.GenerationID, run.ConfirmationSeq
	report.Manual = len(run.ManualTestIDs)
	indices := map[string]int{}
	const scenarioPackage = domain.GoSpecModule + "/internal/httpapi"
	for i, test := range report.Cases {
		if test.Package == scenarioPackage {
			indices[test.Name] = i
		}
	}
	expected := map[string]int{}
	for _, scenario := range run.Contract.Spec.Scenarios {
		expected[scenario.ID] = scenario.ExpectedStatus
	}
	for _, id := range run.AutomaticTestIDs {
		name := domain.SpecTestName(id)
		if i, found := indices[name]; found {
			report.Cases[i].TestID, report.Cases[i].ExpectedHTTP = id, expected[id]
		} else {
			report.Cases = append(report.Cases, store.BacklogTestCase{
				Name: name, TestID: id, ExpectedHTTP: expected[id], Status: "notRun",
			})
		}
	}
	for _, test := range report.Cases {
		switch test.Status {
		case "passed":
			report.Passed++
		case "failed":
			report.Failed++
		case "notRun":
			report.NotRun++
		default:
			report.Incomplete++
		}
	}
}
