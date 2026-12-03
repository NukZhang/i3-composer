package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type backlogRecoveryTestView struct {
	Status   string
	Result   *store.BacklogRunExecution
	Timeline store.BacklogRunTimeline
	Recovery *struct{ Status, Step, Reason string }
}

func backlogRecoveryFixture(t *testing.T) (*Server, store.BacklogRunRequest, string) {
	t.Helper()
	s, _, _, fake := prototypeReviewFixture(t)
	s, handler := signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	base := backlogGenerationPath + "/" + job.ID
	reply := signedRequest(t, s, http.MethodPost, base+"/run-plan", RolePA, map[string]any{"environment": "test"})
	var plan backlogRunPlan
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &plan) != nil {
		t.Fatalf("读取执行范围失败：%d %s", reply.Code, reply.Body)
	}
	run := store.BacklogRunRequest{
		ID: "recovery-run", GenerationID: job.ID, ProjectID: job.ProjectID, UnitID: job.UnitID, RegistrySeq: job.RegistrySeq,
		ConfirmationSeq: plan.ConfirmationSeq, SnapshotSeq: plan.SnapshotSeq, SnapshotHash: plan.SnapshotHash,
		Inputs: plan.Inputs, Environment: plan.Environment, AutomaticTestIDs: plan.AutomaticTestIDs,
	}
	reservation := store.BacklogRunReservation{BacklogRunRequest: run, Contract: &domain.BacklogRunContract{}}
	_, err := s.Log.Append(t.Context(), run.UnitID, store.FactBacklogRunRequested, "PA", reservation, store.AppendCondition{
		AfterSeq: len(mustFacts(t, s, run.UnitID)),
		Guard: &store.AppendGuard{
			Ledger: unitsLog, AfterSeq: len(mustFacts(t, s, unitsLog)), ProofType: store.FactBacklogRunGuard,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, run, base + "/runs/" + run.ID
}

func readBacklogRecoveryFixture(t *testing.T, s *Server, path string) backlogRecoveryTestView {
	t.Helper()
	reply := signedRequest(t, s, http.MethodGet, path, RoleBA, nil)
	var view backlogRecoveryTestView
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &view) != nil {
		t.Fatalf("读取执行详情失败：%d %s", reply.Code, reply.Body)
	}
	return view
}

func TestBacklogRecoveryReadDoesNotWriteUnknownWorkflow(t *testing.T) {
	for _, tc := range []struct {
		name, status, reason, step string
		instanceID                 string
		code                       int
		noEngine, timeout, started bool
		instanceNotFound           bool
		waitingForCheck            bool
	}{
		{name: "queued instance missing", instanceNotFound: true, reason: "dispatch-missing", step: "request"},
		{name: "queued pending", status: "Pending"},
		{name: "generic 404", code: http.StatusNotFound, reason: "unavailable", step: "request"},
		{name: "running instance missing", instanceNotFound: true, started: true, reason: "started-missing", step: "check"},
		{name: "engine unavailable", code: http.StatusBadGateway, started: true, reason: "unavailable", step: "check"},
		{name: "engine missing", noEngine: true, started: true, reason: "unavailable", step: "check"},
		{name: "read timeout", timeout: true, started: true, reason: "unavailable", step: "check"},
		{name: "suspended", status: "SUSPENDED", started: true, reason: "unavailable", step: "check"},
		{name: "unknown status", status: "UNKNOWN", started: true, reason: "unavailable", step: "check"},
		{name: "empty legacy response", started: true, reason: "unavailable", step: "check"},
		{name: "known active", status: "RUNNING", started: true},
		{name: "different instance", status: "COMPLETED", started: true, instanceID: "other", reason: "unavailable", step: "check"},
		{name: "between accepted stages", noEngine: true, started: true, waitingForCheck: true, reason: "unavailable", step: "workflow"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, run, path := backlogRecoveryFixture(t)
			if tc.started {
				backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunStarted, map[string]string{"id": run.ID})
				backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunWorkspace, store.BacklogRunWorkspaceRecord{
					ID: run.ID, BacklogRunWorkspace: store.BacklogRunWorkspace{Digest: "legacy-code", Generator: "rules"},
				})
				if !tc.waitingForCheck {
					backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunStage, store.BacklogRunStageRecord{
						ID: run.ID, Stage: "check", State: "running",
					})
				}
			}
			before, registry := mustFacts(t, s, run.UnitID), mustFacts(t, s, unitsLog)
			s.Dapr = nil
			if !tc.noEngine {
				sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodGet || r.URL.Path != "/v1.0/workflows/dapr/"+run.ID {
						t.Errorf("详情只能查询原工作流：%s %s", r.Method, r.URL.Path)
					}
					switch {
					case tc.timeout:
						<-r.Context().Done()
					case tc.instanceNotFound:
						writeJSON(w, http.StatusNotFound, map[string]string{"errorCode": "ERR_INSTANCE_ID_NOT_FOUND"})
					case tc.code != 0:
						http.Error(w, "fixture diagnostic", tc.code)
					default:
						writeJSON(w, http.StatusOK, map[string]string{"instanceID": tc.instanceID, "runtimeStatus": tc.status})
					}
				}))
				t.Cleanup(sidecar.Close)
				s.Dapr = dapr.New(sidecar.URL)
			}
			view := readBacklogRecoveryFixture(t, s, path)
			projected, err := store.ProjectBacklogRuns(run.ProjectID, run.UnitID, unitsLog, registry, before)
			if err != nil || len(projected) != 1 {
				t.Fatalf("重放夹具失败：%v", err)
			}
			if view.Status != projected[0].Status || view.Result != nil || !reflect.DeepEqual(view.Timeline, projected[0].Timeline()) {
				t.Fatalf("详情改写了原状态或时间线：%+v", view)
			}
			if tc.reason == "" {
				if view.Recovery != nil {
					t.Fatalf("已确认的活动状态不应显示恢复提示：%+v", view.Recovery)
				}
			} else if view.Recovery == nil || view.Recovery.Status != "intervention" ||
				view.Recovery.Reason != tc.reason || view.Recovery.Step != tc.step {
				t.Fatalf("恢复提示 = %+v，期望 %s/%s", view.Recovery, tc.reason, tc.step)
			}
			if !reflect.DeepEqual(mustFacts(t, s, run.UnitID), before) || !reflect.DeepEqual(mustFacts(t, s, unitsLog), registry) {
				t.Fatal("详情查询改写了账本")
			}
		})
	}
}

func TestBacklogRecoveryOnlyQueriesScopedDetail(t *testing.T) {
	s, run, path := backlogRecoveryFixture(t)
	var reads atomic.Int32
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(sidecar.Close)
	s.Dapr = dapr.New(sidecar.URL)
	otherGeneration := strings.Replace(path, "/"+run.GenerationID+"/runs/", "/other-generation/runs/", 1)
	if got := signedRequest(t, s, http.MethodGet, otherGeneration, RoleBA, nil); got.Code != http.StatusNotFound {
		t.Fatalf("错误范围可访问原执行：%d %s", got.Code, got.Body)
	}
	list := strings.TrimSuffix(path, "/"+run.ID)
	if got := signedRequest(t, s, http.MethodGet, list, RoleBA, nil); got.Code != http.StatusOK ||
		strings.Contains(got.Body.String(), `"recovery"`) {
		t.Fatalf("列表不应查询或暴露恢复投影：%d %s", got.Code, got.Body)
	}
	if reads.Load() != 0 {
		t.Fatalf("错误范围或列表查询了 %d 次工作流", reads.Load())
	}
}

func TestBacklogRecoveryReconcilesTerminalAndReloadsAfterConflict(t *testing.T) {
	for _, racing := range []bool{false, true} {
		name := "terminal once"
		if racing {
			name = "concurrent accepted result wins"
		}
		t.Run(name, func(t *testing.T) {
			s, run, path := backlogRecoveryFixture(t)
			backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunStarted, map[string]string{"id": run.ID})
			before := len(mustFacts(t, s, run.UnitID))
			var reads atomic.Int32
			sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1.0/workflows/dapr/"+run.ID {
					t.Errorf("详情只能查询原工作流：%s %s", r.Method, r.URL.Path)
				}
				if racing && reads.Add(1) == 1 {
					_, err := s.Log.Append(r.Context(), run.UnitID, store.FactBacklogRunFinished, "DA", store.BacklogRunResultRecord{
						BacklogRunExecution: store.BacklogRunExecution{
							ID: run.ID, Stage: "ready", ImageDigest: "legacy-image", PreviewReady: true,
						},
						PreviewTarget: "http://127.0.0.1:49152",
					})
					if err != nil {
						t.Errorf("写入并发终态：%v", err)
					}
				} else if !racing {
					reads.Add(1)
				}
				writeJSON(w, http.StatusOK, map[string]string{"instanceID": run.ID, "runtimeStatus": "COMPLETED"})
			}))
			t.Cleanup(sidecar.Close)
			s.Dapr = dapr.New(sidecar.URL)
			for range 2 {
				view := readBacklogRecoveryFixture(t, s, path)
				wantStatus, wantStage := "failed", "workflow"
				if racing {
					wantStatus, wantStage = "passed", "ready"
				}
				if view.Recovery != nil || view.Status != wantStatus || view.Result == nil || view.Result.Stage != wantStage {
					t.Fatalf("详情应返回最新终态：%+v", view)
				}
			}
			facts := mustFacts(t, s, run.UnitID)
			if len(facts) != before+1 || facts[len(facts)-1].Type != store.FactBacklogRunFinished || reads.Load() != 1 {
				t.Fatalf("终态应只追加和查询一次：facts=%d reads=%d", len(facts)-before, reads.Load())
			}
		})
	}
}

func TestBacklogRecoveryUsesRuntimeAttemptWorkflow(t *testing.T) {
	s, run, path := backlogRecoveryFixture(t)
	digest := func(ch string) string { return "sha256:" + strings.Repeat(ch, 64) }
	backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunStarted, map[string]string{"id": run.ID})
	backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunWorkspace, store.BacklogRunWorkspaceRecord{
		ID: run.ID, BacklogRunWorkspace: store.BacklogRunWorkspace{Digest: digest("1"), Generator: "rules"},
	})
	backlogFact(t, s.Log, run.UnitID, store.FactBacklogSourceCheck, store.BacklogSourceReportRecord{
		ID: run.ID, BacklogSourceReport: store.BacklogSourceReport{
			WorkspaceDigest: digest("1"), Steps: []store.BacklogSourceCheck{{Command: "list"}, {Command: "vet"}, {Command: "build"}},
		},
	})
	cases := make([]store.BacklogTestCase, 0, len(run.AutomaticTestIDs))
	for _, id := range run.AutomaticTestIDs {
		cases = append(cases, store.BacklogTestCase{TestID: id, Name: id, Status: "passed"})
	}
	backlogFact(t, s.Log, run.UnitID, store.FactBacklogTestReport, store.BacklogTestReportRecord{
		ID: run.ID, BacklogTestReport: store.BacklogTestReport{
			WorkspaceDigest: digest("1"), GenerationID: run.GenerationID, ConfirmationSeq: run.ConfirmationSeq,
			TestCodeDigest: digest("2"), ExecutedAt: "fixture", LogDigest: digest("3"), Passed: len(cases), Cases: cases,
		},
	})
	current := func() store.BacklogRun {
		t.Helper()
		runs, err := store.ProjectBacklogRuns(run.ProjectID, run.UnitID, unitsLog, mustFacts(t, s, unitsLog), mustFacts(t, s, run.UnitID))
		if err != nil || len(runs) != 1 {
			t.Fatalf("重放执行失败：%+v %v", runs, err)
		}
		return runs[0]
	}
	guarded := func(kind string, value any) {
		t.Helper()
		_, err := s.Log.Append(t.Context(), run.UnitID, kind, "DA", value, store.AppendCondition{
			AfterSeq: len(mustFacts(t, s, run.UnitID)),
			Guard: &store.AppendGuard{
				Ledger: unitsLog, AfterSeq: len(mustFacts(t, s, unitsLog)), ProofType: store.FactBacklogRunVersionGuard,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	commit, err := store.NewBacklogRunCommit(current(), store.BacklogCommitBaseline{}, store.BacklogCommitArtifact{
		CommitID: strings.Repeat("a", 40), CodeTreeSHA: strings.Repeat("b", 40), BundleDigest: digest("4"),
		Files: []store.BacklogCommitFile{{Path: "go.mod", Digest: digest("5")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	guarded(store.FactBacklogRunCommitted, commit)
	built, err := store.NewBacklogRunBuild(current(), store.BacklogBuildArtifact{
		BinaryDigest: digest("6"), ImageRef: digest("7"), ImageDigest: digest("7"), LogDigest: digest("8"),
	})
	if err != nil {
		t.Fatal(err)
	}
	guarded(store.FactBacklogRunImageBuilt, built)
	backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunFinished, store.BacklogRunResultRecord{
		BacklogRunExecution: store.BacklogRunExecution{ID: run.ID, Stage: "runtime", Error: "fixture startup failure",
			BuiltImage: built.Artifact.ImageDigest, BinaryDigest: built.Artifact.BinaryDigest},
	})
	attempt := run.ID + "_runtime_fixture"
	guarded(store.FactBacklogRunRuntimeRetry, store.BacklogRuntimeRetryRecord{
		ID: run.ID, AttemptID: attempt, PreviousFinishedSeq: current().FinishedSeq,
	})

	var reads atomic.Int32
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1.0/workflows/dapr/"+attempt {
			t.Errorf("启动重试应查询准确的工作流实例：%s %s", r.Method, r.URL.Path)
		}
		if reads.Add(1) == 1 {
			writeJSON(w, http.StatusNotFound, map[string]string{"errorCode": "ERR_INSTANCE_ID_NOT_FOUND"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"instanceID": attempt, "runtimeStatus": "FAILED"})
	}))
	t.Cleanup(sidecar.Close)
	s.Dapr = dapr.New(sidecar.URL)
	before := mustFacts(t, s, run.UnitID)
	missing := readBacklogRecoveryFixture(t, s, path)
	if missing.Status != "queued" || missing.Recovery == nil || missing.Recovery.Reason != "dispatch-missing" ||
		missing.Recovery.Step != "runtime" || !reflect.DeepEqual(mustFacts(t, s, run.UnitID), before) {
		t.Fatalf("缺失的启动重试应保留原排队事实：%+v", missing)
	}
	for range 2 {
		view := readBacklogRecoveryFixture(t, s, path)
		if view.Status != "failed" || view.Recovery != nil || view.Result == nil || view.Result.Stage != "runtime" ||
			view.Result.BuiltImage != built.Artifact.ImageDigest || view.Result.BinaryDigest != built.Artifact.BinaryDigest {
			t.Fatalf("启动重试终态未保留锁定镜像：%+v", view)
		}
	}
	after := mustFacts(t, s, run.UnitID)
	if len(after) != len(before)+1 || after[len(after)-1].OpID != attempt+"/finish" || reads.Load() != 2 {
		t.Fatalf("启动重试应使用同一工作流对账一次：facts=%d reads=%d", len(after)-len(before), reads.Load())
	}
}
