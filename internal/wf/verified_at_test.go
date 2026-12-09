package wf_test

import (
	"context"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

type verifiedATExecutor struct {
	stubExec
	checks []domain.Check
}

func (e verifiedATExecutor) Acceptances(context.Context, wf.UnitInfo, string, string) []domain.Check {
	return slices.Clone(e.checks)
}

func TestVerifiedBackfillsChecksFromLegacyMaterialAT(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")
	const unit, head, item = "legacy-material", "1.0.2", "US-01"
	md := codegen.Docs(codegen.Spec{Profile: domain.ProfileMaterialInbound})[domain.AT]
	appendFact := func(kind string, payload any) {
		t.Helper()
		if _, err := log.Append(ctx, unit, kind, "fixture", payload); err != nil {
			t.Fatal(err)
		}
	}
	appendFact(store.FactItemCreated, store.Item{ID: item, PBC: unit})
	appendFact(store.FactArtifactDrafted, domain.Version{T: domain.AT, V: "1.0.4", St: domain.StDraft, Source: "重算", MD: md})
	// 旧版普通 Commit 只固化了制品树，材料入库清单要等 Verified 才会出现。
	appendFact(store.FactCommitCreated, store.CommitCreated{
		Commit: domain.Commit{No: head, Tree: domain.Tree{domain.AT: "1.0.4"}},
	})
	appendFact(store.FactTestRun, store.TestResult{ItemID: item, Commit: head, Pass: 5, Total: 5})
	appendFact(store.FactBuildSucceeded, map[string]any{"commit": head, "digest": "sha256:fixture", "binary": true})
	appendFact(store.FactArtifactDrafted, domain.Version{T: domain.AT, V: "1.0.5", St: domain.StDraft,
		Source: domain.SourceManual, MD: "### AT-99 草稿\nGiven X When Y Then Z"})

	activities := &wf.Activities{D: wf.Deps{Log: log, Exec: verifiedATExecutor{checks: domain.ChecksFromAT(md)}}}
	step := wf.StepInput{Input: wf.Input{PBC: unit, ItemID: item, Unit: &wf.UnitInfo{
		ID: unit, Kind: "pbc", Profile: domain.ProfileMaterialInbound,
	}}, Step: 5, OpID: "legacy/verified"}
	verify := func() {
		t.Helper()
		result, err := activities.Verified(ctx, step)
		if err != nil || !result.OK || result.CommitNo != head {
			t.Fatalf("旧工作流应完成同一提交：%+v %v", result, err)
		}
	}
	project := func() (*store.View, []store.Fact) {
		t.Helper()
		facts, err := log.Load(ctx, unit)
		if err != nil {
			t.Fatal(err)
		}
		view, err := store.Project(unit, facts)
		if err != nil {
			t.Fatal(err)
		}
		return view, facts
	}

	verify()
	view, _ := project()
	want := domain.ChecksFromAT(md)
	if len(want) != 5 || view.CheckCommit != head || len(view.Checks) != len(want) {
		t.Fatalf("材料入库旧提交应绑定五条待验清单，实际绑定 %q，条目 %+v", view.CheckCommit, view.Checks)
	}
	for i, check := range want {
		check.Commit = head
		if view.Checks[i] != check {
			t.Errorf("应采用提交树中的 AT，实际 %+v，预期 %+v", view.Checks[i], check)
		}
	}
	if domain.CheckBlock(view.Checks, head) == "" {
		t.Fatal("补落待验清单后仍要逐项判定，才能通过打 tag 门禁")
	}

	for _, check := range view.Checks {
		appendFact(store.FactCheckDecided, map[string]string{"commit": head, "id": check.ID, "st": domain.CheckPass})
	}
	verify()
	step.OpID = "legacy/another-verify"
	verify()
	view, facts := project()
	if view.CheckCommit != head || domain.CheckBlock(view.Checks, head) != "" {
		t.Fatalf("重复验证应保留同一提交的通过结论：%+v", view.Checks)
	}
	count := 0
	for _, fact := range facts {
		if fact.Type == store.FactCheckDefined {
			count++
		}
	}
	if count != 1 {
		t.Errorf("重复验证应只有一条清单定义事实，实际 %d 条", count)
	}
}

func TestVerifiedATBoundaries(t *testing.T) {
	const head = "1.0.2"
	const valid = "### AT-01 入库\nGiven 计划有效 When 确认入库 Then 更新余量"
	passed := []domain.Check{{ID: "AT-02", ST: domain.CheckPass}}
	cases := []struct {
		name, kind, atVersion, source, md string
		spec                              *store.SpecCommit
		committed, previouslyDefined      []domain.Check
		wantID, wantStatus                string
		wantFacts                         int
	}{
		{name: "missing from commit", md: valid},
		{name: "missing body", atVersion: "1.0.4"},
		{name: "malformed AT", atVersion: "1.0.4", md: valid + "\n\n### AT-02 缺预期\nGiven X When Y"},
		{name: "placeholder", atVersion: "1.0.4", md: "> " + domain.ScaffoldNotice + "\n\n" + valid},
		{name: "spec AT source", atVersion: "1.0.4", source: domain.SourceSpecGenerated, md: valid},
		{name: "spec commit", atVersion: "1.0.4", source: domain.SourceManual, md: valid, spec: &store.SpecCommit{ItemID: "US-01"}},
		{name: "current commit already has checks", atVersion: "1.0.4", md: valid, committed: passed,
			wantID: "AT-02", wantStatus: domain.CheckPass},
		{name: "legacy standalone checks keep decisions", atVersion: "1.0.4", md: valid, previouslyDefined: passed,
			wantID: "AT-02", wantStatus: domain.CheckPass, wantFacts: 1},
		{name: "Agent uses its verification entry", kind: "agent", wantID: "AC-agent", wantStatus: domain.CheckTodo, wantFacts: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := httptest.NewServer(newFakeState())
			defer ds.Close()
			ctx := t.Context()
			log := store.New(dapr.New(ds.URL), "fake")
			const unit, item = "verify-at", "US-01"
			appendFact := func(kind string, payload any) {
				t.Helper()
				if _, err := log.Append(ctx, unit, kind, "fixture", payload); err != nil {
					t.Fatal(err)
				}
			}
			appendFact(store.FactItemCreated, store.Item{ID: item, PBC: unit})
			appendFact(store.FactArtifactDrafted, domain.Version{T: domain.AT, V: "1.0.4",
				St: domain.StDraft, Source: tc.source, MD: tc.md})
			appendFact(store.FactCommitCreated, store.CommitCreated{
				Commit: domain.Commit{No: head, Tree: domain.Tree{domain.AT: tc.atVersion}, Digest: "sha256:fixture"},
				Spec:   tc.spec, Checks: tc.committed,
			})
			appendFact(store.FactTestRun, store.TestResult{ItemID: item, Commit: head, Pass: 1, Total: 1})
			if len(tc.previouslyDefined) > 0 {
				appendFact(store.FactCheckDefined, map[string]any{"commit": head, "checks": tc.previouslyDefined})
			}
			exec := verifiedATExecutor{checks: []domain.Check{{ID: "AC-agent", ST: domain.CheckTodo}}}
			activities := &wf.Activities{D: wf.Deps{Log: log, Exec: exec}}
			step := wf.StepInput{Input: wf.Input{PBC: unit, ItemID: item, Unit: &wf.UnitInfo{ID: unit, Kind: tc.kind}},
				Step: 5, OpID: "verified"}
			for range 2 {
				result, err := activities.Verified(ctx, step)
				if err != nil || !result.OK || result.CommitNo != head {
					t.Fatalf("验证失败：%+v %v", result, err)
				}
			}
			facts, err := log.Load(ctx, unit)
			if err != nil {
				t.Fatal(err)
			}
			view, err := store.Project(unit, facts)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantID == "" {
				if len(view.Checks) != 0 || domain.CheckBlock(view.Checks, head) == "" {
					t.Fatalf("没有有效 AT 时清单门禁应继续阻断：%+v", view.Checks)
				}
			} else if len(view.Checks) != 1 || view.CheckCommit != head ||
				view.Checks[0].ID != tc.wantID || view.Checks[0].ST != tc.wantStatus {
				t.Fatalf("条目或判定应保留在同一提交上：%+v", view.Checks)
			}
			got := 0
			for _, fact := range facts {
				if fact.Type == store.FactCheckDefined {
					got++
				}
			}
			if got != tc.wantFacts {
				t.Errorf("清单定义事实数为 %d，预期 %d", got, tc.wantFacts)
			}
		})
	}
}
