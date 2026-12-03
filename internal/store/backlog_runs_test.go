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
