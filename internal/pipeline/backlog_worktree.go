package pipeline

import (
	"context"
	"io"
	"maps"
	"os"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// TestBacklogSourceInGitWorktree 仅供本机试点的受信调用方使用。bundle 由系统从已锁定
// 工作区生成，放行前核对真实 HEAD、项目与同一轮私有领取。
func (p *Pipeline) TestBacklogSourceInGitWorktree(ctx context.Context, log *store.Store, run store.BacklogRun,
	files map[string]string, scope store.DispatchScope, dispatchID string) (store.BacklogTestReport, *store.BacklogWorktreeReceipt, error) {
	if run.ID == "" || run.Status != "running" || run.Workspace == nil || run.RuntimeAttemptID != "" || scope.ProjectID != run.ProjectID {
		return store.BacklogTestReport{}, nil, store.ErrBacklogWorktreeClaim
	}
	saved, err := p.LoadBacklogWorkspace(run.Workspace.Digest)
	if err != nil {
		return store.BacklogTestReport{}, nil, err
	}
	if !maps.Equal(files, saved) {
		return store.BacklogTestReport{}, nil, store.ErrBacklogWorktreeClaim
	}
	source, err := prepareBacklogSource(run.ID, files)
	if err != nil {
		return store.BacklogTestReport{}, nil, err
	}
	defer os.RemoveAll(source.temp)
	bundle, artifact, err := backlogGitBundle(source.dir, files)
	if err != nil {
		return store.BacklogTestReport{}, nil, err
	}
	var receipt *store.BacklogWorktreeReceipt
	var beforeReleaseErr error
	report, err := p.testBacklogSource(ctx, run.ID, files,
		func(ctx context.Context, jobID string, _ map[string]string, output io.Writer) (backlogTestExecution, error) {
			claims := make(chan store.BacklogWorktreeReceipt, 1)
			result, err := p.RunGitWorktreePilot(ctx, jobID, GitWorktreePilotInput{Bundle: bundle, BaseSHA: artifact.CommitID},
				func(ctx context.Context, prepared PreparedGitWorktree) error {
					claim, err := log.ClaimBacklogWorktree(ctx, run, scope, domain.DispatchClaim{
						DispatchID: dispatchID, JobID: jobID, WorktreeID: prepared.WorktreeID, BaseSHA: prepared.BaseSHA,
					})
					if err != nil {
						return err
					}
					claims <- claim
					return nil
				}, output)
			if result.Released {
				claim := <-claims
				receipt = &claim
			} else {
				// 未获得放行的并发执行不能抢先登记失败报告，覆盖获准作业的真实结果。
				beforeReleaseErr = err
			}
			return result.execution, err
		})
	if report.TestCommand == "" {
		receipt = nil
	}
	if beforeReleaseErr != nil {
		return store.BacklogTestReport{}, nil, beforeReleaseErr
	}
	return report, receipt, err
}
