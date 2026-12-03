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

const actBacklogRun = "i3-backlog-run-execute-v1"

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
	return result, err
}

func (a *Activities) executeBacklogRun(ctx context.Context, in BacklogRunInput) (store.BacklogRunExecution, error) {
	log := a.logOf(Input{Ledger: in.Ledger})
	registry, err := log.Load(ctx, "units")
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	facts, err := log.Load(ctx, in.UnitID)
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	runs, err := store.ProjectBacklogRuns(in.ProjectID, in.UnitID, "units", registry, facts)
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	i := slices.IndexFunc(runs, func(run store.BacklogRun) bool { return run.ID == in.ID })
	if i < 0 {
		return store.BacklogRunExecution{}, fmt.Errorf("缺少 Backlog 执行预约 %s", in.ID)
	}
	run := runs[i]
	if run.Result != nil {
		return *run.Result, nil
	}
	if run.Contract == nil || (run.Status != "queued" && run.Status != "running") {
		return store.BacklogRunExecution{}, fmt.Errorf("当前 Backlog 执行未固定契约")
	}
	if run.Status == "queued" {
		_, err = log.AppendOp(ctx, in.UnitID, in.ID+"/start", store.FactBacklogRunStarted, "DA",
			map[string]string{"id": in.ID}, store.AppendCondition{AfterSeq: len(facts)})
		if err != nil {
			return store.BacklogRunExecution{}, err
		}
	}
	// 活动只认预约时的契约、范围和目标环境。这里不会再读取单元的当前草稿。
	files, err := a.backlogWorkspace(ctx, log, run)
	if errors.Is(err, errBacklogWorkspaceWrite) || ctx.Err() != nil {
		return store.BacklogRunExecution{}, errors.Join(err, ctx.Err())
	}
	var evidence store.BacklogRunResultRecord
	if err != nil {
		evidence.BacklogRunExecution = store.BacklogRunExecution{
			ID: run.ID, Stage: "generate", Error: "代码工作区生成受阻：" + err.Error(),
		}
	} else {
		evidence = a.runBacklogProject(ctx, run, files)
	}
	_, err = log.AppendOp(ctx, in.UnitID, in.ID+"/finish", store.FactBacklogRunFinished, "DA", evidence)
	return evidence.BacklogRunExecution, err
}

func (a *Activities) runBacklogProject(ctx context.Context, run store.BacklogRun, files map[string]string) store.BacklogRunResultRecord {
	result := store.BacklogRunResultRecord{BacklogRunExecution: store.BacklogRunExecution{ID: run.ID, Stage: "tests"}}
	fail := func(err error) store.BacklogRunResultRecord {
		result.Error = err.Error()
		return result
	}
	if a.D.Exec == nil || a.D.CheckAndCommitBacklog == nil || a.D.StartBacklogImage == nil {
		return fail(fmt.Errorf("判不了：Backlog 工程执行器或镜像运行器未接入"))
	}
	testKey := run.ID
	tests, err := a.D.Exec.Test(ctx, run.UnitID, testKey, domain.KindPBC, files)
	for _, id := range run.AutomaticTestIDs {
		if slices.Contains(tests.Passed, domain.SpecTestName(id)) {
			result.PassedTestIDs = append(result.PassedTestIDs, id)
		}
	}
	if err != nil {
		return fail(err)
	}
	if tests.Total != tests.Pass || len(tests.Failures) != 0 || len(result.PassedTestIDs) != len(run.AutomaticTestIDs) {
		return fail(fmt.Errorf("验收用例实跑通过 %d/%d，仍有失败或漏跑", len(result.PassedTestIDs), len(run.AutomaticTestIDs)))
	}
	result.Stage = "commit"
	result.Commit, err = a.D.CheckAndCommitBacklog(ctx, run.ID, files)
	if err != nil {
		return fail(err)
	}
	result.Stage = "build"
	build, err := a.D.Exec.Build(ctx, run.UnitID, testKey, domain.KindPBC, files)
	if err != nil {
		return fail(err)
	}
	if !build.Binary || build.Digest == "" {
		return fail(fmt.Errorf("构建未产生可运行制品"))
	}
	result.BinaryDigest = build.Digest
	result.Stage = "runtime"
	image, err := a.D.StartBacklogImage(ctx, run.ID, run.Environment, build.Digest)
	if err != nil {
		return fail(err)
	}
	if image.ImageDigest == "" || image.ContainerID == "" || image.PreviewTarget == "" {
		return fail(fmt.Errorf("缺少镜像、启动容器或预览检查证据"))
	}
	result.ImageDigest, result.ContainerID, result.PreviewTarget = image.ImageDigest, image.ContainerID, image.PreviewTarget
	result.PreviewReady, result.Stage = true, "ready"
	return result
}

// backlogWorkspace 先登记生成结果，再用同一制品执行测试和提交。Dapr 重放时读取原工作区。
func (a *Activities) backlogWorkspace(ctx context.Context, log *store.Store, run store.BacklogRun) (map[string]string, error) {
	if a.D.LoadBacklogWorkspace == nil {
		return nil, fmt.Errorf("代码工作区读取器未接入")
	}
	if run.Workspace != nil {
		return a.D.LoadBacklogWorkspace(run.Workspace.Digest)
	}
	if a.D.GenBacklogCode == nil || a.D.SaveBacklogWorkspace == nil || a.D.BacklogCodeVersion == "" {
		return nil, fmt.Errorf("代码工作区存储、生成器或版本未配置")
	}
	files, err := a.D.GenBacklogCode(run.Contract.Spec)
	if err != nil {
		return nil, err
	}
	digest, err := a.D.SaveBacklogWorkspace(files)
	if err != nil {
		return nil, err
	}
	// 落账前核对制品可读取，缓存的同摘要文件损坏时不会声称生成成功。
	saved, err := a.D.LoadBacklogWorkspace(digest)
	if err != nil {
		return nil, err
	}
	event := store.BacklogRunWorkspaceRecord{ID: run.ID, BacklogRunWorkspace: store.BacklogRunWorkspace{
		Digest: digest, Generator: a.D.BacklogCodeVersion,
	}}
	fact, err := log.AppendOp(ctx, run.UnitID, run.ID+"/workspace", store.FactBacklogRunWorkspace, "DA", event)
	if err != nil {
		return nil, fmt.Errorf("%w：%w", errBacklogWorkspaceWrite, err)
	}
	var recorded store.BacklogRunWorkspaceRecord
	if err := json.Unmarshal(fact.Payload, &recorded); err != nil {
		return nil, err
	}
	if recorded.Digest == digest {
		return saved, nil
	}
	return a.D.LoadBacklogWorkspace(recorded.Digest)
}
