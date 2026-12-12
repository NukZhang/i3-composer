package wf

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/zhangkun/i3-composer/internal/store"
)

func TestGuardedBacklogWriteRefreshesSnapshotBeforeRetry(t *testing.T) {
	for _, stale := range []bool{false, true} {
		var checks, writes int
		value, err := retryBacklogGuardedWrite(func() (store.AppendCondition, error) {
			checks++
			if stale && checks == 2 {
				return store.AppendCondition{}, ErrBacklogRunStale
			}
			return store.AppendCondition{AfterSeq: checks}, nil
		}, func(condition store.AppendCondition) (string, error) {
			writes++
			if condition.AfterSeq != checks {
				t.Fatalf("写入使用了失效的账本游标：%+v", condition)
			}
			if writes == 1 {
				return "", store.ErrSnapshotChanged
			}
			return "已接受制品", nil
		})
		if stale {
			if checks != 2 || writes != 1 || value != "" || !errors.Is(err, ErrBacklogRunStale) {
				t.Fatalf("输入已换版时必须停止写入：%d %d %q %v", checks, writes, value, err)
			}
		} else if checks != 2 || writes != 2 || value != "已接受制品" || err != nil {
			t.Fatalf("其他项目推进账本后应复核并写入同一制品：%d %d %q %v", checks, writes, value, err)
		}
	}
}

func TestCommittedBacklogRuntimeRequiresPinnedImageAndHealth(t *testing.T) {
	run := store.BacklogRun{BacklogRunRequest: store.BacklogRunRequest{ID: "original", UnitID: "unit-fee", Environment: "test"}}
	artifact := store.BacklogBuildArtifact{ImageDigest: "locked-image"}
	runnerUnavailable := errors.New("运行实例资源不足")
	for _, tc := range []struct {
		name, digest string
		status       int
		runErr       error
		wantRetry    bool
		wantReady    bool
	}{
		{name: "healthy", digest: "locked-image", status: http.StatusOK, wantReady: true},
		{name: "wrong image", digest: "different-image", status: http.StatusOK},
		{name: "missing health proof", digest: "locked-image"},
		{name: "unhealthy instance", digest: "locked-image", status: http.StatusServiceUnavailable},
		{name: "runtime failure", runErr: runnerUnavailable},
		{name: "uncertain timeout", runErr: context.DeadlineExceeded, wantRetry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			activities := &Activities{D: Deps{
				StartBacklogCommittedImage: func(ctx context.Context, id, env string, got store.BacklogBuildArtifact) (BacklogRunImage, error) {
					if id != run.ID || env != run.Environment || got != artifact {
						t.Fatalf("启动范围发生变化：%q %q %+v", id, env, got)
					}
					scope, ok := BacklogDockerScopeFromContext(ctx)
					if !ok || scope.UnitID != run.UnitID {
						t.Fatalf("上下文缺少单元归属信息：ok=%v scope=%+v", ok, scope)
					}
					return BacklogRunImage{ImageDigest: tc.digest, ContainerID: "container", PreviewTarget: "http://preview",
						RuntimeHealthStatus: tc.status}, tc.runErr
				},
			}}
			result := store.BacklogRunResultRecord{BacklogRunExecution: store.BacklogRunExecution{Stage: "runtime"}}
			err := activities.startCommittedBacklogRuntime(t.Context(), run, artifact, &result)
			switch {
			case tc.wantRetry:
				if !errors.Is(err, context.DeadlineExceeded) || result.Error != "" || result.PreviewReady {
					t.Fatalf("超时应交给活动重试：%+v %v", result, err)
				}
			case tc.wantReady:
				if err != nil || !result.PreviewReady || result.Stage != "ready" || result.RuntimeHealthStatus != http.StatusOK ||
					result.ImageDigest != artifact.ImageDigest || result.ContainerID == "" || result.PreviewTarget == "" {
					t.Fatalf("健康结果缺少锁定的运行证据：%+v %v", result, err)
				}
			default:
				if err != nil || result.Error == "" || result.Stage != "runtime" ||
					result.PreviewReady || result.PreviewTarget != "" || result.RuntimeHealthStatus != 0 {
					t.Fatalf("启动失败不得生成健康或预览证据：%+v %v", result, err)
				}
			}
		})
	}
}

func TestBacklogDockerScopePropagation(t *testing.T) {
	run := store.BacklogRun{BacklogRunRequest: store.BacklogRunRequest{ID: "run-1", UnitID: "unit-order", Environment: "dev"}}
	artifact := store.BacklogBuildArtifact{ImageDigest: "locked-image"}
	var gotScope BacklogDockerScope
	var hasScope bool
	activities := &Activities{D: Deps{
		StartBacklogCommittedImage: func(ctx context.Context, id, env string, got store.BacklogBuildArtifact) (BacklogRunImage, error) {
			gotScope, hasScope = BacklogDockerScopeFromContext(ctx)
			return BacklogRunImage{
				ImageDigest: got.ImageDigest, ContainerID: "ctr-1",
				PreviewTarget: "http://127.0.0.1:8080", RuntimeHealthStatus: http.StatusOK,
			}, nil
		},
	}}
	log := store.New(nil, "state", "isolated-ledger/")
	ctx := backlogDockerScopeContext(t.Context(), log, "", run.UnitID)
	result := store.BacklogRunResultRecord{BacklogRunExecution: store.BacklogRunExecution{Stage: "runtime"}}
	if err := activities.startCommittedBacklogRuntime(ctx, run, artifact, &result); err != nil {
		t.Fatal(err)
	}
	if !hasScope || gotScope.LedgerPrefix != "isolated-ledger/" || gotScope.UnitID != "unit-order" {
		t.Fatalf("期望透传账本前缀与单元标识，实际 ok=%v scope=%+v", hasScope, gotScope)
	}
}
