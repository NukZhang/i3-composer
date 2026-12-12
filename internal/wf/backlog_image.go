package wf

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/zhangkun/i3-composer/internal/store"
)

// BacklogDockerScope 承载隔离预览容器所需的账本前缀与交付单元标识。
// 经由 context 传递给容器运行器，使同单元同环境在换版本时复用同一持久化数据卷并优雅替换旧容器。
type BacklogDockerScope struct {
	LedgerPrefix string
	UnitID       string
}

type backlogDockerScopeKey struct{}

// WithBacklogDockerScope 将隔离预览的账本前缀与交付单元标识写入上下文。
func WithBacklogDockerScope(ctx context.Context, ledgerPrefix, unitID string) context.Context {
	return context.WithValue(ctx, backlogDockerScopeKey{}, BacklogDockerScope{
		LedgerPrefix: ledgerPrefix,
		UnitID:       unitID,
	})
}

// BacklogDockerScopeFromContext 从上下文读取隔离预览的账本前缀与交付单元标识。
func BacklogDockerScopeFromContext(ctx context.Context) (BacklogDockerScope, bool) {
	if ctx == nil {
		return BacklogDockerScope{}, false
	}
	scope, ok := ctx.Value(backlogDockerScopeKey{}).(BacklogDockerScope)
	return scope, ok
}

func backlogDockerScopeContext(ctx context.Context, log *store.Store, ledger, unitID string) context.Context {
	if ledger == "" && log != nil {
		ledger = log.Prefix()
	}
	return WithBacklogDockerScope(ctx, ledger, unitID)
}

func loadBacklogImageRun(ctx context.Context, log *store.Store, in BacklogRunInput) (store.BacklogRun, error) {
	facts, err := log.Load(ctx, in.UnitID)
	if err != nil {
		return store.BacklogRun{}, err
	}
	registry, _, err := log.RegistryFacts(ctx, "units")
	if err != nil {
		return store.BacklogRun{}, err
	}
	return backlogRunByID(in, registry, facts)
}

func (a *Activities) finishCommittedBacklogImage(ctx context.Context, log *store.Store, in BacklogRunInput,
	files map[string]string, progress func(string, string, string) (string, error),
	result store.BacklogRunResultRecord) (*store.BacklogRunResultRecord, error) {
	run, err := loadBacklogImageRun(ctx, log, in)
	if err != nil {
		return &result, err
	}
	if run.Status != "running" || run.RuntimeAttemptID != in.RuntimeAttemptID || run.StageEvidence("commit") != result.Commit {
		return &result, store.ErrSnapshotChanged
	}
	if run.CommitEvidence == nil {
		// 已有的旧式提交仍走原执行协议，不能事后补造新镜像构建事实。
		return nil, nil
	}
	result.Stage = "build"
	commit, err := run.BuildCommit()
	if err != nil {
		result.Error = err.Error()
		return &result, nil
	}
	if !commit.Artifact.MatchesFiles(files) {
		result.Error = "待构建文件与已提交且测试通过的代码树不一致，请按当前版本重新测试"
		return &result, nil
	}
	if a.D.BuildBacklogCommittedImage == nil || a.D.StartBacklogCommittedImage == nil || a.D.CheckBacklogRunCurrent == nil {
		result.Error = "判不了：镜像构建器或版本核对能力尚未接入"
		return &result, nil
	}

	built := run.BuildEvidence
	if built == nil {
		if _, err := progress("build", "running", ""); err != nil {
			return &result, err
		}
		binary, err := a.D.BuildBacklogSource(ctx, in.ID, files)
		if err != nil {
			result.Error = err.Error()
			return &result, nil
		}
		// 编译可能耗时。将二进制交给镜像构建器前，重新核对已测试的版本。
		if _, err := a.D.CheckBacklogRunCurrent(ctx, log, run); err != nil {
			return &result, err
		}
		artifact, err := a.D.BuildBacklogCommittedImage(ctx, in.ID, run.Environment, binary, commit.Number, commit.TreeSHA)
		if err != nil {
			result.Error = err.Error()
			return &result, nil
		}
		if artifact.BinaryDigest != binary {
			result.Error = "镜像构建证据引用了另一份二进制"
			return &result, nil
		}
		built, err = retryBacklogGuardedWrite(func() (store.AppendCondition, error) {
			return a.D.CheckBacklogRunCurrent(ctx, log, run)
		}, func(condition store.AppendCondition) (*store.BacklogRunBuild, error) {
			return recordBacklogImageBuild(ctx, log, in, artifact, condition)
		})
		if err != nil {
			return &result, err
		}
	}

	result.BinaryDigest = built.Artifact.BinaryDigest
	result.BuiltImage = built.Artifact.ImageDigest
	result.Stage = "runtime"
	if _, err := progress("runtime", "running", ""); err != nil {
		return &result, err
	}
	runtimeCtx := backlogDockerScopeContext(ctx, log, in.Ledger, cmp.Or(run.UnitID, in.UnitID))
	err = a.startCommittedBacklogRuntime(runtimeCtx, run, built.Artifact, &result)
	return &result, err
}

func (a *Activities) startCommittedBacklogRuntime(ctx context.Context, run store.BacklogRun, artifact store.BacklogBuildArtifact,
	result *store.BacklogRunResultRecord) error {
	if a.D.StartBacklogCommittedImage == nil {
		result.Error = "判不了：隔离实例运行器未接入"
		return nil
	}
	scope, ok := BacklogDockerScopeFromContext(ctx)
	if !ok {
		ledger := ""
		if a.D.Log != nil {
			ledger = a.D.Log.Prefix()
		}
		ctx = WithBacklogDockerScope(ctx, ledger, run.UnitID)
	} else if scope.UnitID == "" && run.UnitID != "" {
		ctx = WithBacklogDockerScope(ctx, scope.LedgerPrefix, run.UnitID)
	}
	image, err := a.D.StartBacklogCommittedImage(ctx, run.ID, run.Environment, artifact)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			// 超时也可能已经创建容器。重试时用同一镜像和运行号回读，再决定终态。
			return err
		}
		result.Error = err.Error()
		return nil
	}
	if image.ImageDigest != artifact.ImageDigest || image.ContainerID == "" || image.PreviewTarget == "" ||
		image.RuntimeHealthStatus != http.StatusOK {
		result.Error = "已启动实例缺少与锁定镜像一致的健康或预览证据"
		return nil
	}
	result.ImageDigest, result.ContainerID, result.PreviewTarget = image.ImageDigest, image.ContainerID, image.PreviewTarget
	result.RuntimeHealthStatus = image.RuntimeHealthStatus
	result.PreviewReady, result.Stage = true, "ready"
	return nil
}

// BacklogRuntimeResult 让活动与工作流异常后的归并使用同一份已接受制品。
func BacklogRuntimeResult(run store.BacklogRun) store.BacklogRunResultRecord {
	return store.BacklogRunResultRecord{
		BacklogRunExecution: store.BacklogRunExecution{
			ID: run.ID, Stage: "runtime", Commit: run.StageEvidence("commit"), AtomicCommit: run.BuildEvidence.CommitNumber,
			BinaryDigest: run.BuildEvidence.Artifact.BinaryDigest, BuiltImage: run.BuildEvidence.Artifact.ImageDigest,
			PassedTestIDs: slices.Clone(run.AutomaticTestIDs),
		},
		RuntimeAttemptID: run.RuntimeAttemptID,
	}
}

func (a *Activities) executeBacklogRuntimeRetry(ctx context.Context, log *store.Store, in BacklogRunInput,
	run store.BacklogRun) (store.BacklogRunExecution, error) {
	if (run.Status != "queued" && run.Status != "running") || run.BuildEvidence == nil || a.D.CheckBacklogRunCurrent == nil {
		return store.BacklogRunExecution{}, errBacklogBuildEvidence
	}
	result := BacklogRuntimeResult(run)
	_, err := retryBacklogGuardedWrite(func() (store.AppendCondition, error) {
		return a.D.CheckBacklogRunCurrent(ctx, log, run)
	}, func(condition store.AppendCondition) (string, error) {
		if condition.Guard == nil {
			return "", errBacklogBuildEvidence
		}
		return recordBacklogStage(ctx, log, in, "runtime", "running", "", &condition)
	})
	if errors.Is(err, ErrBacklogRunStale) {
		result.Error = err.Error()
		return recordBacklogResult(ctx, log, in, result)
	}
	if err != nil {
		return store.BacklogRunExecution{}, err
	}
	runtimeCtx := backlogDockerScopeContext(ctx, log, in.Ledger, cmp.Or(run.UnitID, in.UnitID))
	if err := a.startCommittedBacklogRuntime(runtimeCtx, run, run.BuildEvidence.Artifact, &result); err != nil {
		return store.BacklogRunExecution{}, err
	}
	return recordBacklogResult(ctx, log, in, result)
}

func recordBacklogImageBuild(ctx context.Context, log *store.Store, in BacklogRunInput,
	artifact store.BacklogBuildArtifact, condition store.AppendCondition) (*store.BacklogRunBuild, error) {
	run, err := loadBacklogImageRun(ctx, log, in)
	if err != nil {
		return nil, err
	}
	if run.Status != "running" {
		return nil, store.ErrSnapshotChanged
	}
	if run.BuildEvidence != nil {
		return run.BuildEvidence, nil
	}
	proof, err := store.NewBacklogRunBuild(run, artifact)
	if err != nil {
		return nil, fmt.Errorf("%w：%w", errBacklogBuildEvidence, err)
	}
	if condition.Guard == nil {
		return nil, errBacklogBuildEvidence
	}
	// 成功事实和锁定版本的双账本凭据绑定在一起。重放只接受首次成功落链的镜像。
	written, err := log.Append(ctx, in.UnitID, store.FactBacklogRunImageBuilt, "DA", proof, condition)
	if err != nil {
		return nil, err
	}
	var accepted store.BacklogRunBuild
	err = json.Unmarshal(written.Payload, &accepted)
	return &accepted, err
}

var errBacklogBuildEvidence = errors.New("镜像构建缺少有效证据")
