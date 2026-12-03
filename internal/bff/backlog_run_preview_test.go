package bff

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestBacklogPreviewNeedsRuntimeFormEvidence(t *testing.T) {
	required := true
	contract := domain.BacklogRunContract{
		Spec: domain.ServiceSpec{Fields: []domain.SpecField{
			{Name: "reference", Label: "领料单号", Kind: "text", Required: &required},
		}},
		Stories: []domain.BacklogRunStoryContract{{StoryID: "US-001", Actions: []string{"register"}}},
	}
	html := `<main><form>
<h2>登记记录</h2>
<p><label>领料单号 <input name="field_reference" maxlength="2048"></label></p>
<button type="button">登记</button>
</form></main>`
	if forms, err := verifiedBacklogPreviewForms(html, contract); err != nil || !forms.Register || forms.Lookup || forms.ReadOnly {
		t.Fatalf("真实结构应能提供与本轮契约一致的安全交互表单：%+v %v", forms, err)
	}
	for _, mismatch := range []string{
		strings.Replace(html, "field_reference", "field_other", 1),
		strings.Replace(html, "<form>", `<form action="https://example.invalid">`, 1),
		html + html,
		"<main>健康检查通过</main>",
	} {
		if _, err := verifiedBacklogPreviewForms(mismatch, contract); err == nil {
			t.Fatalf("缺少实际控件、表单重复或字段不符时不应开放：%s", mismatch)
		}
	}
}

func TestBacklogPreviewReadinessRequiresAllLockedAutomaticTests(t *testing.T) {
	run := &store.BacklogRun{
		BacklogRunRequest: store.BacklogRunRequest{AutomaticTestIDs: []string{"AC-001"}},
		Status:            "passed",
		Contract:          &domain.BacklogRunContract{},
		Result:            &store.BacklogRunExecution{PreviewReady: true},
	}
	if backlogPreviewReady(run) {
		t.Fatal("不可用容器就绪事实替代漏跑的锁定自动项")
	}
	run.Result.PassedTestIDs = []string{"AC-001"}
	if !backlogPreviewReady(run) {
		t.Fatal("需要继续识别已有运行的自动项通过证据")
	}
	run.Workspace = &store.BacklogRunWorkspace{Digest: "early-code", Generator: "go-backlog-workspace/v1"}
	if !backlogPreviewReady(run) || !legacyBacklogPreview(run) {
		t.Fatal("历史 v1 工作区仍须能打开明确标明来源的预览")
	}
	run.TestReport = &store.BacklogTestReport{Failed: 1}
	if backlogPreviewReady(run) {
		t.Fatal("自动测试报告失败时不得开放预览")
	}

	run.Workspace = &store.BacklogRunWorkspace{Digest: "code", Generator: "go-backlog-workspace/v2"}
	run.GenerationID, run.ConfirmationSeq = "generation", 8
	run.TestReport = nil
	if backlogPreviewReady(run) {
		t.Fatal("支持报告协议的运行不能缺少版本绑定的报告")
	}
	run.TestReport = &store.BacklogTestReport{
		WorkspaceDigest: "old-code", GenerationID: run.GenerationID, ConfirmationSeq: run.ConfirmationSeq,
		ExecutedAt: "test-time", TestCodeDigest: "test-code", LogDigest: "log", Passed: 1,
		Cases: []store.BacklogTestCase{{TestID: "AC-001", Status: "passed"}},
	}
	if backlogPreviewReady(run) {
		t.Fatal("旧工作区的报告不得用于当前运行预览")
	}
	run.TestReport.WorkspaceDigest = run.Workspace.Digest
	if !backlogPreviewReady(run) {
		t.Fatal("完整的当前报告可以通过预览前置门禁")
	}
}

func TestBacklogPreviewFreshnessTracksNewCodeInSameEnvironment(t *testing.T) {
	unit := store.Unit{ID: "fee", Proj: "p1", RegistrySeq: 1}
	scope := backlogScope{unit: unit, registryLedger: unitsLog}
	add := func(kind string, payload any) store.Fact {
		t.Helper()
		content, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		f := store.Fact{Type: kind, Seq: len(scope.unitFacts) + 1, Hash: kind + string(content), Payload: content, PBC: unit.ID}
		scope.unitFacts = append(scope.unitFacts, f)
		return f
	}
	addRun := func(id, digest, environment string) store.BacklogRun {
		t.Helper()
		request := store.BacklogRunRequest{ID: id, UnitID: unit.ID, ProjectID: unit.Proj,
			RegistrySeq: unit.RegistrySeq, Environment: environment}
		reservation := add(store.FactBacklogRunRequested, store.BacklogRunReservation{
			BacklogRunRequest: request, Contract: &domain.BacklogRunContract{},
		})
		proof, err := json.Marshal(store.AppendProof{Seq: reservation.Seq, Hash: reservation.Hash})
		if err != nil {
			t.Fatal(err)
		}
		scope.registryFacts = append(scope.registryFacts, store.Fact{Type: store.FactBacklogRunGuard, Payload: proof})
		add(store.FactBacklogRunStarted, map[string]string{"id": id})
		workspace := store.BacklogRunWorkspace{Digest: digest, Generator: "go-backlog-workspace/v2"}
		add(store.FactBacklogRunWorkspace, store.BacklogRunWorkspaceRecord{ID: id, BacklogRunWorkspace: workspace})
		return store.BacklogRun{BacklogRunRequest: request, Workspace: &workspace}
	}
	old := addRun("original", "code-original", "test")
	addRun("another-environment", "new-code", "dev")
	if state, _ := (&Server{}).backlogPreviewFreshness(scope, &old); state == store.BacklogInputsChanged {
		t.Fatal("另一个环境的运行不应替换本环境预览")
	}
	addRun("newer", "new-code", "test")
	if state, reason := (&Server{}).backlogPreviewFreshness(scope, &old); state != store.BacklogInputsChanged || !strings.Contains(reason, "代码工作区") {
		t.Fatalf("同一环境的新代码版本必须标记旧预览过期：%s %s", state, reason)
	}
}
