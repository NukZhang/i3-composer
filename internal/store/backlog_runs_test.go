package store

import "testing"

func TestBacklogSourceReportRequiresCurrentWorkspace(t *testing.T) {
	run := BacklogRun{Status: "running", Workspace: &BacklogRunWorkspace{Digest: "current"}}
	passing := []BacklogSourceCheck{{Command: "list"}, {Command: "vet"}, {Command: "build"}}
	apply := func(digest string, steps []BacklogSourceCheck) {
		t.Helper()
		fact := factOf(t, 1, FactBacklogSourceCheck, BacklogSourceReportRecord{
			ID: "run", BacklogSourceReport: BacklogSourceReport{WorkspaceDigest: digest, Steps: steps},
		})
		if err := run.apply(fact); err != nil {
			t.Fatal(err)
		}
	}
	apply("old", passing)
	if run.SourceCheck != nil {
		t.Fatal("旧工作区的检查结果不能给当前版本放行")
	}
	apply("current", []BacklogSourceCheck{{Command: "list"}, {Command: "vet", Error: "main.go:3"}})
	apply("current", passing)
	if run.SourceCheck == nil || run.SourceCheck.WorkspaceDigest != "current" || run.SourceCheck.Passed() {
		t.Fatalf("当前版本的第一份检查失败结果应保留，收到 %+v", run.SourceCheck)
	}
}

func TestBacklogContractAdmissionRequiresRegistryProof(t *testing.T) {
	const unit, project = "fee", "p1"
	reservation := factOf(t, 1, FactBacklogRunRequested, BacklogRunReservation{
		BacklogRunRequest: BacklogRunRequest{ID: "run", UnitID: unit, ProjectID: project},
	})
	reservation.Hash = "reservation"
	proof := func(seq int, target Fact) Fact {
		return factOf(t, seq, FactBacklogRunGuard, AppendProof{Ledger: unit, Seq: target.Seq, Hash: target.Hash})
	}
	registry := []Fact{proof(1, reservation)}
	event := factOf(t, 2, FactBacklogRunAdmitted, BacklogRunContractRecord{ID: "run"})
	event.Hash = "contract-admission"
	status := func(registry []Fact, event Fact) string {
		t.Helper()
		runs, err := ProjectBacklogRuns(project, unit, "units", registry, []Fact{reservation, event})
		if err != nil || len(runs) != 1 {
			t.Fatalf("执行投影失败：%+v %v", runs, err)
		}
		return runs[0].Status
	}
	if got := status(registry, event); got != "clarification" {
		t.Fatalf("没有凭据的确认不得进入排队：%q", got)
	}
	if got := status(append(registry, proof(2, event)), event); got != "queued" {
		t.Fatalf("有完整凭据的确认应进入排队：%q", got)
	}
	event.Type = FactBacklogRunContract
	if got := status(registry, event); got != "queued" {
		t.Fatalf("旧版不带凭据的契约确认须保持可重放：%q", got)
	}
}
