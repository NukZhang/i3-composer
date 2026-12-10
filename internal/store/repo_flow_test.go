package store

import (
	"encoding/json"
	"testing"
)

// 005 的三条重放规则，每条都由一条测试钉住。
//
// 为什么这三条：投影是「账本 → 结论」的唯一路径，凡是页面会显示的判断
// （项目读的是哪个提交、评审合没合、开成没开成）都从这里出来。
// 它们错了，上层再怎么写都会一致地错。

// 重放必须确定性：同一本账两次重放结果一致（宪法 I）。
func TestRepoBaselinesReplayIsDeterministic(t *testing.T) {
	facts := []Fact{}
	for _, seq := range []int{1, 2} {
		payload, _ := json.Marshal(RepoBaseline{
			Proj: "p1", Provider: "gitlab", Repo: "group/proj", Branch: "main",
			Commit: "abc" + string(rune('0'+seq)), State: "read", At: "2026-12-07 10:0" + string(rune('0'+seq)),
			Tree: &BaselineTree{Dirs: []string{"cmd/", "internal/"}, Files: 12, Sample: []string{"go.mod"}},
		})
		facts = append(facts, Fact{Seq: seq, Type: FactRepoBaseline, Payload: payload})
	}

	first, err := RepoBaselines(facts)
	if err != nil {
		t.Fatal(err)
	}
	second, err := RepoBaselines(facts)
	if err != nil {
		t.Fatal(err)
	}
	a, b := first["p1"], second["p1"]
	if a == nil || b == nil {
		t.Fatalf("baseline missing: %v / %v", a, b)
	}
	if a.Commit != b.Commit || a.Seq != b.Seq || a.At != b.At {
		t.Fatalf("replay not deterministic: %+v vs %+v", a, b)
	}
	// 同一个项目后到的结论是「当前」，但顺序由账本决定，不由重放次数决定。
	if a.Commit != "abc2" || a.Seq != 2 {
		t.Fatalf("latest baseline should win: commit=%q seq=%d", a.Commit, a.Seq)
	}
}

func TestRepoBaselinesSkipsFactsWithoutProject(t *testing.T) {
	payload, _ := json.Marshal(RepoBaseline{State: "empty", At: "2026-12-07 10:00"})
	out, err := RepoBaselines([]Fact{{Seq: 1, Type: FactRepoBaseline, Payload: payload}})
	if err != nil {
		t.Fatal(err)
	}
	// 缺项目 id 时不猜归属，直接跳过：宁可没有结论，也不把结论挂到错的項目上。
	if len(out) != 0 {
		t.Fatalf("baseline without id must be skipped: %+v", out)
	}
}

// 只有 failed、没有 opened 时，结论是「评审未开成」，不是「未评审」。
func TestReviewsFailedWithoutOpenReadsAsNotOpened(t *testing.T) {
	facts := []Fact{}
	payload, _ := json.Marshal(map[string]any{
		"unit": "fee", "tag": "v3.4.0", "commit": "1.0.3",
		"error": "分支保护：main 不允许直接推送", "at": "2026-12-07 10:00",
	})
	facts = append(facts, Fact{Seq: 1, Type: FactReviewFailed, Payload: payload})

	v, err := ProjectReviews("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	cur := v.CurrentReview()
	if cur == nil {
		t.Fatal("failed attempt should surface, not be silently dropped")
	}
	if cur.Number != "" {
		t.Fatalf("failed attempt must not invent a review number: %+v", cur)
	}
	if cur.Failed == "" || cur.Tag != "v3.4.0" {
		t.Fatalf("failure reason and tag must be kept: %+v", cur)
	}
}

// closed 且未合并不得被读成 merged（FR-014）。
func TestReviewsClosedUnmergedStaysClosed(t *testing.T) {
	facts := []Fact{}
	opened, _ := json.Marshal(map[string]any{
		"unit": "fee", "number": "17", "tag": "v3.4.0", "commit": "1.0.3",
		"provider": "gitlab", "repo": "group/proj", "url": "https://gitlab.example.com/group/proj/-/merge_requests/17",
		"head": "i3/fee/1.0.3", "base": "main", "at": "2026-12-07 10:00",
	})
	read, _ := json.Marshal(map[string]any{
		"unit": "fee", "number": "17", "state": "closed", "merged": false, "at": "2026-12-07 10:05",
	})
	facts = append(facts,
		Fact{Seq: 1, Type: FactReviewOpened, Payload: opened},
		Fact{Seq: 2, Type: FactReviewRead, Payload: read},
	)

	v, err := ProjectReviews("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	cur := v.CurrentReview()
	if cur == nil || cur.Number != "17" {
		t.Fatalf("opened review should be current: %+v", cur)
	}
	if cur.State != "closed" || cur.Merged {
		t.Fatalf("closed-unmerged must not become merged: %+v", cur)
	}
	if cur.URL == "" || cur.Head != "i3/fee/1.0.3" {
		t.Fatalf("opened details must survive a read: %+v", cur)
	}
}

func TestGiteeReviewReadKeepsLegacyReviewWithSameNumber(t *testing.T) {
	facts := []Fact{
		{Type: FactReviewOpened, Payload: json.RawMessage(`{"provider":"gitlab","repo":"group/service","number":"8","tag":"v1"}`)},
		{Type: FactReviewRead, Payload: json.RawMessage(`{"number":"8","state":"merged","merged":true}`)},
		{Type: FactReviewOpened, Payload: json.RawMessage(`{"provider":"gitee","repo":"group/service","repoId":42,"project":"demo","number":"8","tag":"v2","headSha":"fixed","state":"open"}`)},
		{Type: FactReviewRead, Payload: json.RawMessage(`{"repoId":42,"project":"demo","number":"8","tag":"v2","state":"closed","mergeable":false}`)},
	}
	v, err := ProjectReviews("service", facts)
	if err != nil || len(v.Refs) != 2 {
		t.Fatalf("review replay = %+v, %v", v, err)
	}
	if old := v.Refs[0]; old.Provider != "gitlab" || old.State != "merged" || !old.Merged {
		t.Fatalf("legacy review changed: %+v", old)
	}
	if cur := v.CurrentReview(); cur == nil || cur.Provider != "gitee" || cur.State != "closed" || cur.Merged ||
		cur.Mergeable == nil || *cur.Mergeable || cur.HeadSHA != "fixed" {
		t.Fatalf("wrong Gitee review: %+v", cur)
	}
}

// 已有评审之后再重开失败：当前结论仍是那条评审，但失败原因要带出来。
// 只看编号会让人以为重开成功，只看失败又丢了已有链接。
func TestReviewsFailedAfterOpenedKeepsNumber(t *testing.T) {
	facts := []Fact{}
	opened, _ := json.Marshal(map[string]any{
		"unit": "fee", "number": "17", "tag": "v3.4.0", "at": "2026-12-07 10:00",
	})
	failed, _ := json.Marshal(map[string]any{
		"unit": "fee", "tag": "v3.4.1", "error": "422 No commits between", "at": "2026-12-07 11:00",
	})
	facts = append(facts,
		Fact{Seq: 1, Type: FactReviewOpened, Payload: opened},
		Fact{Seq: 2, Type: FactReviewFailed, Payload: failed},
	)

	v, err := ProjectReviews("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	cur := v.CurrentReview()
	if cur == nil || cur.Number != "17" {
		t.Fatalf("opened review should stay current: %+v", cur)
	}
	if cur.Failed == "" || cur.FailedAt != "2026-12-07 11:00" {
		t.Fatalf("later failed attempt must attach to the current review: %+v", cur)
	}
}

// /api/projects 要一次带回现状结论，否则项目页要发两轮请求、时间点还会不一致。
func TestProjectProjectsCarriesBaseline(t *testing.T) {
	proj, _ := json.Marshal(map[string]any{"id": "p1", "name": "演示项目", "owner": "PA"})
	base, _ := json.Marshal(RepoBaseline{
		Proj: "p1", Provider: "gitlab", Repo: "group/proj", Branch: "main",
		Commit: "abc123", State: "read", At: "2026-12-07 10:00",
	})
	v, err := ProjectProjects([]Fact{
		{Seq: 1, Type: FactProjectCreated, Payload: proj},
		{Seq: 2, Type: FactRepoBaseline, Payload: base},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Projects) != 1 || v.Projects[0].Baseline == nil {
		t.Fatalf("baseline not attached: %+v", v.Projects)
	}
	if v.Projects[0].Baseline.Commit != "abc123" {
		t.Fatalf("wrong baseline: %+v", v.Projects[0].Baseline)
	}
}

// 评审事实在单元账本上，这里只做「按项目挂上去」这一步，不跨账本重放。
func TestAttachReviewsGroupsByProject(t *testing.T) {
	proj, _ := json.Marshal(map[string]any{"id": "p1", "name": "演示项目"})
	v, err := ProjectProjects([]Fact{{Seq: 1, Type: FactProjectCreated, Payload: proj}})
	if err != nil {
		t.Fatal(err)
	}
	v.AttachReviews(map[string][]UnitReviewRefs{
		"p1": {{Unit: "fee", Current: &ReviewRef{Unit: "fee", Number: "17", State: "merged", Merged: true}}},
		"px": {{Unit: "gate", Current: &ReviewRef{Unit: "gate", State: "open"}}},
	})
	if len(v.Projects) != 1 || len(v.Projects[0].Reviews) != 1 {
		t.Fatalf("reviews attached wrong: %+v", v.Projects)
	}
	if v.Projects[0].Reviews[0].Current == nil || !v.Projects[0].Reviews[0].Current.Merged {
		t.Fatalf("merged state lost: %+v", v.Projects[0].Reviews[0])
	}
}
