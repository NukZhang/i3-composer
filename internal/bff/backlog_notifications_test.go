package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestBacklogCompletionNotificationsUseFirstScopedTerminalFact(t *testing.T) {
	s, _, _, _ := prototypeReviewFixture(t)
	registry := mustFacts(t, s, unitsLog)
	units, err := store.ProjectUnits(registry)
	if err != nil {
		t.Fatal(err)
	}
	var unit store.Unit
	for _, u := range units.Units {
		if u.ID == "fee" {
			unit = u
		}
	}
	if unit.ID == "" {
		t.Fatal("测试单元未登记")
	}
	start := func(id, project string, guarded bool) {
		t.Helper()
		reservation := store.BacklogRunReservation{
			BacklogRunRequest: store.BacklogRunRequest{
				ID: id, ProjectID: project, UnitID: unit.ID, RegistrySeq: unit.RegistrySeq,
				GenerationID: "generation-1", ConfirmationSeq: 12, SnapshotSeq: 9, Environment: "test",
				AutomaticTestIDs: []string{"AC-001"}, ManualTestIDs: []string{"AC-002"},
			},
			Contract: &domain.BacklogRunContract{},
		}
		if guarded {
			_, err := s.Log.Append(t.Context(), unit.ID, store.FactBacklogRunRequested, "PA", reservation, store.AppendCondition{
				AfterSeq: len(mustFacts(t, s, unit.ID)),
				Guard: &store.AppendGuard{
					Ledger: unitsLog, AfterSeq: len(mustFacts(t, s, unitsLog)), ProofType: store.FactBacklogRunGuard,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
		} else {
			backlogFact(t, s.Log, unit.ID, store.FactBacklogRunRequested, reservation)
		}
		backlogFact(t, s.Log, unit.ID, store.FactBacklogRunStarted, map[string]string{"id": id})
	}
	finish := func(id, stage, detail string) {
		t.Helper()
		result := store.BacklogRunResultRecord{BacklogRunExecution: store.BacklogRunExecution{ID: id, Stage: stage, Error: detail}}
		if detail == "" {
			result.Commit, result.BinaryDigest, result.ImageDigest = "commit-fact", "binary-fact", "image-fact"
			result.PreviewReady, result.ContainerID, result.PreviewTarget = true, "container-fact", "http://127.0.0.1:7000"
			result.PassedTestIDs = []string{"AC-001"}
		}
		backlogFact(t, s.Log, unit.ID, store.FactBacklogRunFinished, result)
	}
	start("success-1", unit.Proj, true)
	backlogFact(t, s.Log, unit.ID, store.FactBacklogRunWorkspace, store.BacklogRunWorkspaceRecord{
		ID: "success-1", BacklogRunWorkspace: store.BacklogRunWorkspace{Digest: "workspace-fact", Generator: "go-backlog-workspace/v2"},
	})
	backlogFact(t, s.Log, unit.ID, store.FactBacklogSourceCheck, store.BacklogSourceReportRecord{
		ID: "success-1", BacklogSourceReport: store.BacklogSourceReport{WorkspaceDigest: "workspace-fact",
			Steps: []store.BacklogSourceCheck{{Command: "list"}, {Command: "vet"}, {Command: "build"}}},
	})
	backlogFact(t, s.Log, unit.ID, store.FactBacklogTestReport, store.BacklogTestReportRecord{
		ID: "success-1", BacklogTestReport: store.BacklogTestReport{
			GenerationID: "generation-1", ConfirmationSeq: 12, WorkspaceDigest: "workspace-fact",
			ExecutedAt: "2026-12-03T05:37:00Z", TestCodeDigest: "test-source-fact", LogDigest: "test-log-fact",
			Passed: 1, Manual: 1, Cases: []store.BacklogTestCase{{TestID: "AC-001", Status: "passed"}},
		},
	})
	finish("success-1", "ready", "")
	finish("success-1", "tests", "重放不应覆盖原结果")
	start("legacy-1", unit.Proj, true)
	finish("legacy-1", "ready", "")
	start("failed-1", unit.Proj, true)
	finish("failed-1", "tests", "执行日志正文不进入通知列表")
	start("not-admitted", unit.Proj, false)
	finish("not-admitted", "ready", "")
	start("other-project", "other-project", true)
	finish("other-project", "ready", "")
	// 同项目更新登记仍沿用原账本及其回执。
	originalSeq := unit.RegistrySeq
	backlogFact(t, s.Log, unitsLog, store.FactUnitCreated, unit)
	updated, err := store.ProjectUnits(mustFacts(t, s, unitsLog))
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range updated.Units {
		if u.ID == unit.ID && u.RegistrySeq == originalSeq {
			t.Fatal("测试需要不同的登记版本")
		}
	}

	reply := signedRequest(t, s, http.MethodGet, "/api/notifications", RoleBA, nil)
	if reply.Code != http.StatusOK {
		t.Fatalf("通知列表失败：%d %s", reply.Code, reply.Body)
	}
	var body struct {
		Notifications []struct {
			ID, Href, Text, Type string
			Receipt              map[string]any
		}
	}
	if err := json.Unmarshal(reply.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, note := range body.Notifications {
		if note.Type != store.FactBacklogRunFinished {
			continue
		}
		id, _ := note.Receipt["runId"].(string)
		if note.ID == "" || seen[id] || !strings.Contains(note.Href, "backlogRun="+id) {
			t.Fatalf("同一执行只能产生一条可定位回执：%+v", note)
		}
		seen[id] = true
		switch id {
		case "success-1":
			manual, _ := note.Receipt["manual"].(map[string]any)
			tests, _ := note.Receipt["tests"].(map[string]any)
			preview, _ := note.Receipt["previewURL"].(string)
			if note.Receipt["status"] != "passed" || note.Receipt["workspaceDigest"] != "workspace-fact" ||
				note.Receipt["containerId"] != "container-fact" || !strings.HasPrefix(preview, "/api/") ||
				manual["pending"] != float64(1) || tests["passed"] != float64(1) {
				t.Fatalf("成功回执应带版本、实例、测试和待人工项：%+v", note)
			}
		case "legacy-1":
			if note.Receipt["tests"] != nil || note.Receipt["recordedAcceptancePassed"] != float64(1) {
				t.Fatalf("历史回执区分已记录验收项与缺失的完整统计：%+v", note)
			}
		case "failed-1":
			if note.Receipt["status"] != "failed" || note.Receipt["failureStage"] != "自动测试" || note.Receipt["previewURL"] != nil {
				t.Fatalf("失败回执应定位真实节点，不开放预览：%+v", note)
			}
		default:
			t.Fatalf("通知包含未经确认或其他项目的执行：%+v", note)
		}
	}
	if len(seen) != 3 || strings.Contains(reply.Body.String(), "127.0.0.1:7000") ||
		strings.Contains(reply.Body.String(), "执行日志正文不进入通知列表") {
		t.Fatalf("回执必须来自本项目有效终态，并限于证据摘要：%s", reply.Body)
	}
}
