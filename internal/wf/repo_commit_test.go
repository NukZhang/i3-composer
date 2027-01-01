package wf_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// stubExec 只用来让 autoCommitRepo 认为「有真实执行侧」；本测试不跑真实构建。
type stubExec struct{}

func (stubExec) Doc(context.Context, wf.GenerationInput, domain.Artifact) (string, error) {
	return "", nil
}
func (stubExec) Code(context.Context, wf.GenerationInput) (map[string]string, error) {
	return nil, nil
}
func (stubExec) Acceptances(context.Context, wf.UnitInfo, string, string) []domain.Check { return nil }
func (stubExec) Test(context.Context, string, string, domain.UnitKind, map[string]string, ...*domain.ExecutionPlan) (wf.TestOut, error) {
	return wf.TestOut{}, nil
}
func (stubExec) Build(context.Context, string, string, domain.UnitKind, map[string]string, ...*domain.ExecutionPlan) (wf.BuildOut, error) {
	return wf.BuildOut{}, nil
}
func (stubExec) Deploy(context.Context, string, string, string, string, bool, ...*domain.ExecutionPlan) (wf.DeployResult, error) {
	return wf.DeployResult{}, nil
}

func TestVerifiedSkipsRepoForLegacyBindingWithoutAutoPR(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")

	// 假 GitLab 仓库：记录提交次数。
	var commits atomic.Int32
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/projects/group/demo/repository/commits") {
			if r.Header.Get("PRIVATE-TOKEN") != "glpat" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			commits.Add(1)
			_, _ = w.Write([]byte(`{"id":"sha9"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer repo.Close()

	// 单元归属项目 p1；项目绑定 GitLab 仓库并引用凭据 gc1。
	if err := log.Ensure(ctx, "units"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "units", store.FactUnitCreated, "PA", map[string]any{"id": "svc", "name": "服务", "kind": "pbc", "proj": "p1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "projects", store.FactProjectCreated, "PA", map[string]any{
		"id": "p1", "name": "项目",
		"repo": map[string]any{"provider": "gitlab", "repo": "group/demo", "branch": "main", "credentialId": "gc1"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "integrations", store.FactGitCredentialAdded, "SA", map[string]any{
		"id": "gc1", "provider": "gitlab", "mask": "****", "by": "SA", "at": "12-02 10:00",
	}); err != nil {
		t.Fatal(err)
	}
	key := []byte(strings.Repeat("k", 32))
	t.Setenv("I3_SECRET_KEY", base64.StdEncoding.EncodeToString(key))
	if err := gitcred.New(log.Client(), log.StateStore(), key).Save(ctx, "gc1", "gitlab", repo.URL, "glpat"); err != nil {
		t.Fatal(err)
	}

	// 制造一条「构建完成、测试全过」的本账提交。
	code := domain.Version{T: domain.Code, V: "1.0.1", St: domain.StDraft, Source: "生成",
		Files: map[string]string{"main.go": "package main"}}
	if _, err := log.Append(ctx, "svc", store.FactArtifactDrafted, "x", code); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "svc", store.FactCommitCreated, "x", store.CommitCreated{Commit: domain.Commit{
		No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.1"}, Digest: "sha256:deadbeef", Msg: "交付代码",
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "svc", store.FactTestRun, "x", map[string]any{
		"id": "US-01", "commit": "1.0.1", "pass": 1, "total": 1,
	}); err != nil {
		t.Fatal(err)
	}

	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: stubExec{}, RepoClient: repo.Client()}}
	in := wf.Input{ItemID: "US-01", PBC: "svc", Title: "服务", Type: "feature", Mode: "fast",
		Unit: &wf.UnitInfo{ID: "svc", Name: "服务", Kind: "pbc", Proj: "p1"}}
	step := wf.StepInput{Input: in, Step: 5, OpID: "t/5"}
	out, err := acts.Verified(ctx, step)
	if err != nil || !out.OK {
		t.Fatalf("verified = %+v %v", out, err)
	}
	if commits.Load() != 0 {
		t.Fatalf("旧绑定未启用 AutoPR，仓库提交数 = %d", commits.Load())
	}
	facts, err := log.Load(ctx, "svc")
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]any
	for _, f := range facts {
		if f.Type == store.FactRepoCommitted {
			_ = json.Unmarshal(f.Payload, &recorded)
		}
	}
	if recorded != nil {
		t.Fatalf("未写仓库就没有提交事实：%+v", recorded)
	}

	// 重放：不再重复提交。
	if _, err := acts.Verified(ctx, step); err != nil {
		t.Fatal(err)
	}
	if commits.Load() != 0 {
		t.Fatalf("replay should not re-commit, got %d", commits.Load())
	}
}

func TestVerifiedSkipsRepoWhenNotBound(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")
	if _, err := log.Append(ctx, "svc", store.FactArtifactDrafted, "x", domain.Version{
		T: domain.Code, V: "1.0.1", St: domain.StDraft, Files: map[string]string{"main.go": "package main"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "svc", store.FactCommitCreated, "x", store.CommitCreated{Commit: domain.Commit{
		No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.1"}, Digest: "sha256:x", Msg: "m",
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "svc", store.FactTestRun, "x", map[string]any{"id": "US-01", "commit": "1.0.1", "pass": 1, "total": 1}); err != nil {
		t.Fatal(err)
	}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: stubExec{}}}
	in := wf.Input{ItemID: "US-01", PBC: "svc", Type: "feature", Mode: "fast",
		Unit: &wf.UnitInfo{ID: "svc", Kind: "pbc", Proj: ""}}
	if out, err := acts.Verified(ctx, wf.StepInput{Input: in, Step: 5, OpID: "t/5"}); err != nil || !out.OK {
		t.Fatalf("verified without repo = %+v %v", out, err)
	}
}

// 自动评审开启时，交付提交必须落在 i3/<unit>/<commit> 这个交付分支上，
// 并从绑定分支起头——否则评审没有可比较的差异（GitHub 会回 422 No commits between）。
func TestAutoCommitRepoTargetsDeliveryBranch(t *testing.T) {
	t.Run("项目仓", func(t *testing.T) { testDeliveryBranch(t, false) })
	t.Run("独立仓覆盖项目仓", func(t *testing.T) { testDeliveryBranch(t, true) })
}

func testDeliveryBranch(t *testing.T, independent bool) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")

	type commitCall struct {
		branch   string
		start    string
		delivery bool
	}
	var calls []commitCall
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.Contains(r.URL.EscapedPath(), "/projects/group%2Fdemo/repository/commits") {
			var body struct {
				Branch      string `json:"branch"`
				StartBranch string `json:"start_branch"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			calls = append(calls, commitCall{branch: body.Branch, start: body.StartBranch})
			_, _ = w.Write([]byte(`{"id":"sha9"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer repo.Close()

	if err := log.Ensure(ctx, "units"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "units", store.FactUnitCreated, "PA", map[string]any{"id": "svc", "name": "服务", "kind": "pbc", "proj": "p1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "projects", store.FactProjectCreated, "PA", map[string]any{
		"id": "p1", "name": "项目",
		"repo": map[string]any{"provider": "gitlab", "repo": "group/demo", "branch": "main", "autoPr": true, "credentialId": "gc1"},
	}); err != nil {
		t.Fatal(err)
	}
	if independent {
		for _, fact := range []struct {
			ledger, typ string
			data        any
		}{
			{"projects", store.FactProjectRepoBound, map[string]any{"id": "p1", "repo": store.RepoBinding{Provider: "gitlab", Repo: "group/legacy", CredentialID: "legacy"}}},
			{"units", store.FactUnitRepoBound, map[string]any{"id": "svc", "repo": store.UnitRepoBinding{Provider: "gitlab", Repo: "group/demo", Branch: "main", AutoPR: true, CredentialID: "gc1"}}},
		} {
			if _, err := log.Append(ctx, fact.ledger, fact.typ, "PA", fact.data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := log.Append(ctx, "integrations", store.FactGitCredentialAdded, "SA", map[string]any{
		"id": "gc1", "provider": "gitlab", "mask": "****",
	}); err != nil {
		t.Fatal(err)
	}
	key := []byte(strings.Repeat("k", 32))
	t.Setenv("I3_SECRET_KEY", base64.StdEncoding.EncodeToString(key))
	if err := gitcred.New(log.Client(), log.StateStore(), key).Save(ctx, "gc1", "gitlab", repo.URL, "glpat"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "svc", store.FactArtifactDrafted, "x", domain.Version{
		T: domain.Code, V: "1.0.1", St: domain.StDraft, Files: map[string]string{"main.go": "package main"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "svc", store.FactCommitCreated, "x", store.CommitCreated{Commit: domain.Commit{
		No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.1"}, Digest: "sha256:x", Msg: "交付代码",
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "svc", store.FactTestRun, "x", map[string]any{"id": "US-01", "commit": "1.0.1", "pass": 1, "total": 1}); err != nil {
		t.Fatal(err)
	}

	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: stubExec{}, RepoClient: repo.Client()}}
	in := wf.Input{ItemID: "US-01", PBC: "svc", Title: "服务", Type: "feature", Mode: "fast",
		Unit: &wf.UnitInfo{ID: "svc", Name: "服务", Kind: "pbc", Proj: "p1"}}
	if out, err := acts.Verified(ctx, wf.StepInput{Input: in, Step: 5, OpID: "t/5"}); err != nil || !out.OK {
		t.Fatalf("verified = %+v %v", out, err)
	}
	if len(calls) != 1 {
		t.Fatalf("commit calls = %d, want 1", len(calls))
	}
	if calls[0].branch != "i3/svc/1.0.1" {
		t.Fatalf("AutoPR should commit to the delivery branch, got %q", calls[0].branch)
	}
	// GitLab 的 start_branch 让首次交付直接在目标分支上分叉。
	if calls[0].start != "main" {
		t.Fatalf("delivery branch should start from the bound branch, got %q", calls[0].start)
	}

	facts, _ := log.Load(ctx, "svc")
	var recorded map[string]any
	for _, f := range facts {
		if f.Type == store.FactRepoCommitted {
			_ = json.Unmarshal(f.Payload, &recorded)
		}
	}
	if recorded == nil || recorded["delivery"] != true || recorded["base"] != "main" {
		t.Fatalf("delivery fact should record the branch and its base: %+v", recorded)
	}
}

func TestVerifiedAutoSyncsUnitToDefaultGitLab(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")

	var created bool
	committed := map[string]string{}
	gl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "gl-default" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		esc := r.URL.EscapedPath()
		switch {
		case r.Method == http.MethodGet && esc == "/api/v4/groups/i3-products":
			_, _ = w.Write([]byte(`{"id":7,"full_path":"i3-products"}`))
		case r.Method == http.MethodGet && esc == "/api/v4/projects/i3-products%2Fsvc":
			if !created {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"id":77,"path":"svc","path_with_namespace":"i3-products/svc","web_url":"http://gl/i3-products/svc","default_branch":"main"}`))
		case r.Method == http.MethodPost && esc == "/api/v4/projects":
			created = true
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":77,"path":"svc","path_with_namespace":"i3-products/svc","web_url":"http://gl/i3-products/svc","default_branch":"main"}`))
		case r.Method == http.MethodGet && esc == "/api/v4/projects/i3-products%2Fsvc/repository/tree":
			_, _ = w.Write([]byte(`[{"path":"README.md","type":"blob"}]`))
		case r.Method == http.MethodPost && esc == "/api/v4/projects/i3-products%2Fsvc/repository/commits":
			var body struct {
				Actions []struct {
					Action  string `json:"action"`
					Path    string `json:"file_path"`
					Content string `json:"content"`
				} `json:"actions"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			for _, a := range body.Actions {
				committed[a.Path] = a.Action
			}
			_, _ = w.Write([]byte(`{"id":"sha-default-1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gl.Close()

	_ = log.Ensure(ctx, "units")
	_, _ = log.Append(ctx, "projects", store.FactProjectCreated, "PA", map[string]any{"id": "p1", "name": "本地项目"})
	_, _ = log.Append(ctx, "units", store.FactUnitCreated, "PA", map[string]any{"id": "svc", "name": "核心服务", "kind": "pbc", "proj": "p1"})
	_, _ = log.Append(ctx, "svc", store.FactArtifactDrafted, "x", domain.Version{T: domain.PRD, V: "1.0.1", MD: "# PRD"})
	_, _ = log.Append(ctx, "svc", store.FactArtifactDrafted, "x", domain.Version{
		T: domain.Code, V: "1.0.1", Files: map[string]string{"main.go": "package main"},
	})
	_, _ = log.Append(ctx, "svc", store.FactCommitCreated, "x", store.CommitCreated{Commit: domain.Commit{
		No: "1.0.1", Tree: domain.Tree{domain.PRD: "1.0.1", domain.Code: "1.0.1"}, Digest: "sha256:x", Msg: "完成构建",
	}})
	_, _ = log.Append(ctx, "svc", store.FactTestRun, "x", map[string]any{"id": "US-01", "commit": "1.0.1", "pass": 1, "total": 1})

	acts := &wf.Activities{D: wf.Deps{
		Log:        log,
		Exec:       stubExec{},
		RepoClient: gl.Client(),
		DefaultGitLab: &scm.DefaultGitLab{
			BaseURL: gl.URL, Group: "i3-products", Token: "gl-default", Branch: "main", Visibility: "private",
		},
	}}
	in := wf.Input{ItemID: "US-01", PBC: "svc", Title: "核心服务", Type: "feature", Mode: "fast",
		Unit: &wf.UnitInfo{ID: "svc", Name: "核心服务", Kind: "pbc", Proj: "p1"}}
	if out, err := acts.Verified(ctx, wf.StepInput{Input: in, Step: 5, OpID: "t/5"}); err != nil || !out.OK {
		t.Fatalf("verified = %+v %v", out, err)
	}
	if !created {
		t.Fatal("expected default GitLab repo to be created")
	}
	if committed["README.md"] != "update" || committed["docs/prd.md"] != "create" || committed["main.go"] != "create" {
		t.Fatalf("unexpected commit actions: %+v", committed)
	}
}

func TestVerifiedSkipsDefaultGitLabDirectPushDuringActiveDAGWorktreeBatch(t *testing.T) {
	for _, tc := range []struct {
		name               string
		skipInputFlag      bool
		shouldSkipCallback bool
	}{
		{name: "via Input.SkipDirectMainSync", skipInputFlag: true},
		{name: "via Deps.ShouldSkipDirectMainSync callback", shouldSkipCallback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := httptest.NewServer(newFakeState())
			defer ds.Close()
			ctx := t.Context()
			log := store.New(dapr.New(ds.URL), "fake")

			var commitCalls atomic.Int32
			gl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && strings.Contains(r.URL.EscapedPath(), "/repository/commits") {
					commitCalls.Add(1)
				}
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer gl.Close()

			_ = log.Ensure(ctx, "units")
			_, _ = log.Append(ctx, "projects", store.FactProjectCreated, "PA", map[string]any{"id": "p1", "name": "本地项目"})
			_, _ = log.Append(ctx, "units", store.FactUnitCreated, "PA", map[string]any{"id": "svc", "name": "核心服务", "kind": "pbc", "proj": "p1"})
			_, _ = log.Append(ctx, "svc", store.FactArtifactDrafted, "x", domain.Version{
				T: domain.Code, V: "1.0.1", Files: map[string]string{"main.go": "package main"},
			})
			_, _ = log.Append(ctx, "svc", store.FactCommitCreated, "x", store.CommitCreated{Commit: domain.Commit{
				No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.1"}, Digest: "sha256:x", Msg: "完成构建",
			}})
			_, _ = log.Append(ctx, "svc", store.FactTestRun, "x", map[string]any{"id": "US-15", "commit": "1.0.1", "pass": 1, "total": 1})

			deps := wf.Deps{
				Log:        log,
				Exec:       stubExec{},
				RepoClient: gl.Client(),
				DefaultGitLab: &scm.DefaultGitLab{
					BaseURL: gl.URL, Group: "i3-products", Token: "gl-default", Branch: "main", Visibility: "private",
				},
			}
			if tc.shouldSkipCallback {
				deps.ShouldSkipDirectMainSync = func(unitID, storyID string) bool {
					return unitID == "svc" && storyID == "US-15"
				}
			}
			acts := &wf.Activities{D: deps}
			in := wf.Input{
				ItemID:             "US-15",
				PBC:                "svc",
				Title:              "核心服务",
				Type:               "feature",
				Mode:               "fast",
				SkipDirectMainSync: tc.skipInputFlag,
				Unit:               &wf.UnitInfo{ID: "svc", Name: "核心服务", Kind: "pbc", Proj: "p1"},
			}
			if out, err := acts.Verified(ctx, wf.StepInput{Input: in, Step: 5, OpID: "dag/5"}); err != nil || !out.OK {
				t.Fatalf("DAG 批次中的 Verified 应顺利收口，实际 out=%+v err=%v", out, err)
			}
			if commitCalls.Load() != 0 {
				t.Fatalf("DAG Worktree 批次中的 Story 不得直推默认 GitLab main，实际 commits=%d", commitCalls.Load())
			}
		})
	}
}
