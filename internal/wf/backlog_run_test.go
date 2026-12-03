package wf

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestBacklogWorkspaceLedgerWriteCanRetry(t *testing.T) {
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "ledger unavailable", http.StatusBadGateway)
	}))
	t.Cleanup(sidecar.Close)
	log := store.New(dapr.New(sidecar.URL), "state")
	files := map[string]string{"go.mod": "module i3/specservice"}
	activities := &Activities{D: Deps{
		GenBacklogCode:       func(domain.BacklogRunContract) (map[string]string, error) { return files, nil },
		SaveBacklogWorkspace: func(map[string]string) (string, error) { return "workspace-digest", nil },
		LoadBacklogWorkspace: func(string) (map[string]string, error) { return files, nil },
		BacklogCodeVersion:   "generator-version",
	}}
	result, _, err := activities.backlogWorkspace(t.Context(), log, store.BacklogRun{
		BacklogRunRequest: store.BacklogRunRequest{ID: "run-1", UnitID: "fee"},
		Contract:          &domain.BacklogRunContract{},
	})
	if result != nil || !errors.Is(err, errBacklogWorkspaceWrite) {
		t.Fatalf("工作区登记暂时失败应让活动重试：%v, %v", result, err)
	}
}

func TestBacklogCheckFailureStopsBeforeTestsAndCommit(t *testing.T) {
	activities := &Activities{}
	run := store.BacklogRun{BacklogRunRequest: store.BacklogRunRequest{ID: "run-1"}}
	for _, report := range []store.BacklogSourceReport{
		{Steps: []store.BacklogSourceCheck{{Command: "list"}, {Command: "vet", Error: "main.go:3: static check"}}},
		{Steps: []store.BacklogSourceCheck{{Command: "list"}, {Command: "vet"}}},
	} {
		got, err := activities.runBacklogProject(t.Context(), run, nil, report, store.BacklogTestReport{}, ignoreBacklogProgress, ignoreBacklogCommit, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.Stage != "check" || got.Error == "" || got.Commit != "" || got.PreviewReady || len(got.PassedTestIDs) != 0 {
			t.Fatalf("检查失败或证据不完整时应停在检查阶段：%+v", got)
		}
	}
}

func TestBacklogRuntimeRecoveryRunsBeforeBuild(t *testing.T) {
	run := store.BacklogRun{BacklogRunRequest: store.BacklogRunRequest{
		ID: "run-1", Environment: "dev", AutomaticTestIDs: []string{"AC-001"},
	}}
	checks := store.BacklogSourceReport{Steps: []store.BacklogSourceCheck{
		{Command: "list"}, {Command: "vet"}, {Command: "build"},
	}}
	tests := store.BacklogTestReport{
		ExecutedAt: "now", TestCodeDigest: "tests", LogDigest: "log", Passed: 1,
		Cases: []store.BacklogTestCase{{TestID: "AC-001", Status: "passed"}},
	}
	wantImage := BacklogRunImage{ImageDigest: "image", ContainerID: "container", PreviewTarget: "preview"}
	invalid := errors.New("旧容器证据不符")
	startConflict := errors.New("启动时容器名称已被同轮占用")
	for _, tc := range []struct {
		name, previous, late, wantDigest string
		resumeErr, startErr, lateErr     error
	}{
		{name: "existing container", previous: "old-binary", wantDigest: "old-binary"},
		{name: "no container", wantDigest: "new-binary"},
		{name: "invalid previous evidence", resumeErr: invalid},
		{name: "old activity completes create during build", startErr: startConflict, late: "old-binary", wantDigest: "old-binary"},
		{name: "conflict without a recoverable container", startErr: startConflict},
		{name: "late invalid evidence", startErr: startConflict, lateErr: invalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := false
			activities := &Activities{D: Deps{
				CheckAndCommitBacklog: func(context.Context, string, map[string]string) (store.BacklogCommitArtifact, error) {
					return store.BacklogCommitArtifact{BundleDigest: "commit"}, nil
				},
				ResumeBacklogImage: func(_ context.Context, id, env string) (string, BacklogRunImage, error) {
					if id != run.ID || env != run.Environment {
						t.Fatalf("恢复范围 = %q/%q", id, env)
					}
					if started {
						if tc.late != "" {
							return tc.late, wantImage, nil
						}
						return "", BacklogRunImage{}, tc.lateErr
					}
					if tc.previous != "" {
						return tc.previous, wantImage, nil
					}
					return "", BacklogRunImage{}, tc.resumeErr
				},
				BuildBacklogSource: func(context.Context, string, map[string]string) (string, error) {
					if tc.previous != "" || tc.resumeErr != nil {
						t.Fatal("已有容器或证据异常时不应编译")
					}
					return "new-binary", nil
				},
				StartBacklogImage: func(_ context.Context, _, _, digest string) (BacklogRunImage, error) {
					started = true
					if digest != "new-binary" {
						t.Fatalf("新容器二进制 = %q", digest)
					}
					return wantImage, tc.startErr
				},
			}}
			legacyCommit := func(store.BacklogCommitArtifact) (string, error) {
				t.Fatal("旧预约缺少任务契约，应继续使用已有提交协议")
				return "", nil
			}
			got, err := activities.runBacklogProject(t.Context(), run, nil, checks, tests, ignoreBacklogProgress, legacyCommit, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.resumeErr != nil {
				if got.Error != tc.resumeErr.Error() || got.Stage != "runtime" || got.PreviewReady || started {
					t.Fatalf("恢复证据异常没有阻断：%+v", got)
				}
				return
			}
			if tc.startErr != nil && tc.late == "" {
				if got.Error == "" || got.PreviewReady || got.Stage != "runtime" {
					t.Fatalf("启动失败且无可靠容器时应保持失败：%+v", got)
				}
				return
			}
			if started != (tc.previous == "") || got.BinaryDigest != tc.wantDigest || got.Error != "" ||
				got.ImageDigest != wantImage.ImageDigest || got.ContainerID != wantImage.ContainerID ||
				got.PreviewTarget != wantImage.PreviewTarget || !got.PreviewReady {
				t.Fatalf("运行结果与锁定制品不符：%+v", got)
			}
		})
	}
}

func TestBacklogReportCountsMissingAcceptanceSeparatelyFromManual(t *testing.T) {
	run := store.BacklogRun{
		BacklogRunRequest: store.BacklogRunRequest{ID: "run", GenerationID: "g1", ConfirmationSeq: 10,
			AutomaticTestIDs: []string{"AC-001", "AC-002"}, ManualTestIDs: []string{"AC-003"}},
		Contract: &domain.BacklogRunContract{Spec: domain.ServiceSpec{Scenarios: []domain.SpecScenario{{ID: "AC-001", ExpectedStatus: 400}}}},
	}
	report := store.BacklogTestReport{
		ExecutedAt: "2026-12-03T04:00:00Z", TestCodeDigest: "tests", LogDigest: "log",
		Cases: []store.BacklogTestCase{
			{Package: domain.GoSpecModule + "/internal/httpapi", Name: domain.SpecTestName("AC-001"), Status: "failed", LogLine: 6},
			{Package: domain.GoSpecModule + "/internal/httpapi", Name: "TestHealthEndpoint", Status: "passed"},
		},
	}
	bindBacklogTestReport(&report, run, "workspace")
	if report.Successful() || report.Passed != 1 || report.Failed != 1 || report.NotRun != 1 || report.Manual != 1 ||
		report.Cases[0].TestID != "AC-001" || report.Cases[0].ExpectedHTTP != 400 || report.Cases[2].TestID != "AC-002" ||
		report.GenerationID != "g1" || report.ConfirmationSeq != 10 || report.WorkspaceDigest != "workspace" {
		t.Fatalf("报告应区分测试结果和人工项，并保留锁定版本：%+v", report)
	}
}

func ignoreBacklogCommit(artifact store.BacklogCommitArtifact) (string, error) {
	return artifact.BundleDigest, nil
}

func ignoreBacklogProgress(_, _, evidence string) (string, error) { return evidence, nil }

func TestBacklogArtifactStageUsesAcceptedEvidence(t *testing.T) {
	var stages []string
	record := func(stage, state, value string) (string, error) {
		stages = append(stages, stage+"/"+state)
		if state == "passed" {
			if value != "candidate" {
				t.Fatalf("传入了错误的本轮制品：%q", value)
			}
			return "accepted-by-another-attempt", nil
		}
		return "", nil
	}
	digest, activityErr, ledgerErr := runBacklogArtifactStage("build", record, func() (string, error) {
		return "candidate", nil
	})
	if activityErr != nil || ledgerErr != nil || digest != "accepted-by-another-attempt" || len(stages) != 2 {
		t.Fatalf("后续步骤只能使用已经落链的制品：%s %v %v %v", digest, activityErr, ledgerErr, stages)
	}
}

func TestBacklogArtifactStageContinuesAfterOverlappingAttemptRecordsPass(t *testing.T) {
	candidateProduced := false
	record := func(stage, state, value string) (string, error) {
		if stage != "build" || state != "running" || value != "" {
			t.Fatalf("此次尝试不应登记通过：%s/%s %q", stage, state, value)
		}
		if candidateProduced {
			return "other-attempt", nil
		}
		return "", nil
	}
	digest, activityErr, ledgerErr := runBacklogArtifactStage("build", record, func() (string, error) {
		candidateProduced = true
		return "", errors.New("本次尝试失败")
	})
	if activityErr != nil || ledgerErr != nil || digest != "other-attempt" {
		t.Fatalf("重叠尝试的实际通过必须保留：%s %v %v", digest, activityErr, ledgerErr)
	}
}

func TestBacklogWorkspaceReadRetriesAcceptedArtifact(t *testing.T) {
	var reads int
	activities := &Activities{D: Deps{
		LoadBacklogWorkspace: func(digest string) (map[string]string, error) {
			if digest != "accepted" {
				t.Fatalf("回读的工作区错误：%s", digest)
			}
			reads++
			if reads == 1 {
				return nil, errors.New("制品暂时不可用")
			}
			return map[string]string{"go.mod": "module i3/specservice"}, nil
		},
	}}
	run := store.BacklogRun{Workspace: &store.BacklogRunWorkspace{Digest: "accepted"}}
	if _, _, err := activities.backlogWorkspace(t.Context(), nil, run); !errors.Is(err, errBacklogWorkspaceRead) {
		t.Fatalf("已接受制品回读失败应可重试：%v", err)
	}
	files, digest, err := activities.backlogWorkspace(t.Context(), nil, run)
	if err != nil || digest != "accepted" || len(files) != 1 || reads != 2 {
		t.Fatalf("下一次应回读同一制品：%s %v %v", digest, files, err)
	}
}

func TestBacklogVersionChangeStopsBeforeIrreversibleStage(t *testing.T) {
	run := store.BacklogRun{BacklogRunRequest: store.BacklogRunRequest{ID: "run", Environment: "test", AutomaticTestIDs: []string{"AC-1"}}}
	report := store.BacklogSourceReport{Steps: []store.BacklogSourceCheck{{Command: "list"}, {Command: "vet"}, {Command: "build"}}}
	tests := store.BacklogTestReport{ExecutedAt: "now", TestCodeDigest: "code", LogDigest: "log",
		Passed: 1, Cases: []store.BacklogTestCase{{TestID: "AC-1", Status: "passed"}}}
	for _, stage := range []string{"commit", "build", "runtime"} {
		t.Run(stage, func(t *testing.T) {
			var called []string
			a := &Activities{D: Deps{
				CheckAndCommitBacklog: func(context.Context, string, map[string]string) (store.BacklogCommitArtifact, error) {
					called = append(called, "commit")
					return store.BacklogCommitArtifact{BundleDigest: "commit"}, nil
				},
				ResumeBacklogImage: func(context.Context, string, string) (string, BacklogRunImage, error) {
					called = append(called, "runtime")
					return "", BacklogRunImage{}, nil
				},
				BuildBacklogSource: func(context.Context, string, map[string]string) (string, error) {
					called = append(called, "build")
					return "binary", nil
				},
				StartBacklogImage: func(context.Context, string, string, string) (BacklogRunImage, error) {
					t.Fatal("版本已失效，不能启动实例")
					return BacklogRunImage{}, nil
				},
			}}
			progress := func(check, state, evidence string) (string, error) {
				if state == "running" && (check == stage || (stage == "runtime" && check == "recover")) {
					return "", ErrBacklogRunStale
				}
				return evidence, nil
			}
			result, err := a.runBacklogProject(t.Context(), run, nil, report, tests, progress, ignoreBacklogCommit, nil)
			if !errors.Is(err, ErrBacklogRunStale) || result.Stage != stage || slices.Contains(called, stage) {
				t.Fatalf("失效轮次进入了后续节点：%+v，%v，%v", result, err, called)
			}
		})
	}
}
