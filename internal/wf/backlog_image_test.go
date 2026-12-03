package wf

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/zhangkun/i3-composer/internal/store"
)

func TestCommittedBacklogRuntimeRequiresPinnedImageAndHealth(t *testing.T) {
	run := store.BacklogRun{BacklogRunRequest: store.BacklogRunRequest{ID: "original", Environment: "test"}}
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
				StartBacklogCommittedImage: func(_ context.Context, id, env string, got store.BacklogBuildArtifact) (BacklogRunImage, error) {
					if id != run.ID || env != run.Environment || got != artifact {
						t.Fatalf("启动范围发生变化：%q %q %+v", id, env, got)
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
