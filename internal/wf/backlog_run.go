package wf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/dapr/durabletask-go/workflow"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	actBacklogRun        = "i3-backlog-run-execute-v1"
	actBacklogRunFailure = "i3-backlog-run-failure-v1"
)

var errBacklogWorkspaceWrite = errors.New("未能将代码工作区写入账本")

type BacklogRunInput struct {
	Ledger    string `json:"ledger"`
	ProjectID string `json:"projectId"`
	UnitID    string `json:"unitId"`
	ID        string `json:"id"`
}

type BacklogRunImage struct {
	ImageDigest   string
	ContainerID   string
	PreviewTarget string
}

func BacklogRunWorkflowName(base string) string { return base + "-backlog-run-v1" }

func BacklogRun(ctx *workflow.WorkflowContext) (any, error) {
	var in BacklogRunInput
	if err := ctx.GetInput(&in); err != nil {
		return nil, err
	}
	if in.ID == "" || in.ID != ctx.ID() {
		return nil, fmt.Errorf("Backlog 执行缺少已预约的实例号")
	}
	var result store.BacklogRunExecution
	err := ctx.CallActivity(actBacklogRun, workflow.WithActivityInput(in), workflow.WithActivityRetryPolicy(retry)).Await(&result)
	if err == nil {
		return result, nil
	}
	// 执行活动因基础设施异常耗尽重试时，单独尝试登记终态，由落链通知直接刷新工作台。
	recordErr := ctx.CallActivity(actBacklogRunFailure, workflow.WithActivityInput(in), workflow.WithActivityRetryPolicy(retry)).Await(nil)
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
	if run.Result != nil {
		return *run.Result, nil
	}
	if run.Status != "queued" && run.Status != "running" {
		return store.BacklogRunExecution{}, fmt.Errorf("当前 Backlog 执行无法登记工作流失败")
	}
	evidence := store.BacklogRunResultRecord{BacklogRunExecution: store.BacklogRunExecution{
		ID: run.ID, Stage: "workflow", Error: "工作流执行失败，请查看本轮运行详情",
	}}
	fact, err := log.AppendOp(ctx, in.UnitID, in.ID+"/finish", store.FactBacklogRunFinished, "DA", evidence,
		store.AppendCondition{AfterSeq: len(facts)})
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	var recorded store.BacklogRunResultRecord
	err = json.Unmarshal(fact.Payload, &recorded)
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
	if run.Result != nil {
		return *run.Result, nil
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
		_, err = log.AppendOp(ctx, in.UnitID, in.ID+"/start", store.FactBacklogRunStarted, "DA",
			map[string]string{"id": in.ID}, store.AppendCondition{AfterSeq: len(facts)})
		if err != nil {
			return store.BacklogRunExecution{}, err
		}
	}
	// 活动只认预约时的契约、范围和目标环境。这里不会再读取单元的当前草稿。
	files, digest, err := a.backlogWorkspace(ctx, log, run)
	if errors.Is(err, errBacklogWorkspaceWrite) || ctx.Err() != nil {
		return store.BacklogRunExecution{}, errors.Join(err, ctx.Err())
	}
	var evidence store.BacklogRunResultRecord
	if err != nil {
		evidence.BacklogRunExecution = store.BacklogRunExecution{
			ID: run.ID, Stage: "generate", Error: "代码工作区生成受阻：" + err.Error(),
		}
	} else {
		report, err := a.checkBacklogWorkspace(ctx, log, in, registry, run, digest, files)
		if err != nil {
			return store.BacklogRunExecution{}, err
		}
		var tests store.BacklogTestReport
		if report.Passed() {
			tests, err = a.testBacklogWorkspace(ctx, log, in, registry, run, digest, files)
			if err != nil {
				return store.BacklogRunExecution{}, err
			}
		}
		evidence = a.runBacklogProject(ctx, run, files, report, tests)
	}
	_, err = log.AppendOp(ctx, in.UnitID, in.ID+"/finish", store.FactBacklogRunFinished, "DA", evidence)
	return evidence.BacklogRunExecution, err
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

func (a *Activities) runBacklogProject(ctx context.Context, run store.BacklogRun, files map[string]string, report store.BacklogSourceReport, tests store.BacklogTestReport) store.BacklogRunResultRecord {
	result := store.BacklogRunResultRecord{BacklogRunExecution: store.BacklogRunExecution{ID: run.ID, Stage: "tests"}}
	fail := func(err error) store.BacklogRunResultRecord {
		result.Error = err.Error()
		return result
	}
	if !report.Passed() {
		result.Stage = "check"
		return fail(fmt.Errorf("代码工作区未通过依赖、静态检查或编译，请查看检查报告"))
	}
	if a.D.BuildBacklogSource == nil || a.D.CheckAndCommitBacklog == nil || a.D.ResumeBacklogImage == nil || a.D.StartBacklogImage == nil {
		return fail(fmt.Errorf("判不了：Backlog 工程执行器或镜像运行器未接入"))
	}
	for _, test := range tests.Cases {
		if test.TestID != "" && test.Status == "passed" {
			result.PassedTestIDs = append(result.PassedTestIDs, test.TestID)
		}
	}
	if !tests.Successful() || len(result.PassedTestIDs) != len(run.AutomaticTestIDs) {
		return fail(fmt.Errorf("验收用例实跑通过 %d/%d，仍有失败或漏跑", len(result.PassedTestIDs), len(run.AutomaticTestIDs)))
	}
	result.Stage = "commit"
	var err error
	result.Commit, err = a.D.CheckAndCommitBacklog(ctx, run.ID, files)
	if err != nil {
		return fail(err)
	}
	// 旧活动可能已经启动容器，但还没有写入终态。先核对原制品，再决定是否需要编译。
	result.Stage = "runtime"
	var image BacklogRunImage
	result.BinaryDigest, image, err = a.D.ResumeBacklogImage(ctx, run.ID, run.Environment)
	if err != nil {
		return fail(err)
	}
	if result.BinaryDigest == "" {
		result.Stage = "build"
		result.BinaryDigest, err = a.D.BuildBacklogSource(ctx, run.ID, files)
		if err != nil {
			return fail(err)
		}
		if result.BinaryDigest == "" {
			return fail(fmt.Errorf("构建未产生可运行制品"))
		}
		result.Stage = "runtime"
		image, err = a.D.StartBacklogImage(ctx, run.ID, run.Environment, result.BinaryDigest)
		if err != nil {
			// 上一活动的创建请求可能在本轮编译途中才生效。仍需完整核验命中的原容器。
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
	return result
}

// backlogWorkspace 先登记生成结果，再用同一制品执行测试和提交。Dapr 重放时读取原工作区。
func (a *Activities) backlogWorkspace(ctx context.Context, log *store.Store, run store.BacklogRun) (map[string]string, string, error) {
	if a.D.LoadBacklogWorkspace == nil {
		return nil, "", fmt.Errorf("代码工作区读取器未接入")
	}
	if run.Workspace != nil {
		files, err := a.D.LoadBacklogWorkspace(run.Workspace.Digest)
		return files, run.Workspace.Digest, err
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
	files, err = a.D.LoadBacklogWorkspace(recorded.Digest)
	return files, recorded.Digest, err
}

// 检查和自动测试读取同一工作区。只有当前摘要的落账结果可在活动重放时复用。
func (a *Activities) checkBacklogWorkspace(ctx context.Context, log *store.Store, in BacklogRunInput, registry []store.Fact, run store.BacklogRun, digest string, files map[string]string) (store.BacklogSourceReport, error) {
	if run.SourceCheck != nil && run.SourceCheck.WorkspaceDigest == digest {
		return *run.SourceCheck, nil
	}
	report := store.BacklogSourceReport{WorkspaceDigest: digest}
	if a.D.CheckBacklogSource == nil {
		report.Steps = []store.BacklogSourceCheck{{Command: "list", Error: "源码检查器未接入"}}
	} else {
		report.Steps = a.D.CheckBacklogSource(ctx, run.ID, files)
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
