package bff

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestIssueSyncKeepsSourceIdentityAcrossRepoBindings(t *testing.T) {
	h := newHarness(t)
	h.st = store.New(dapr.New(h.ds.URL), "fake", "issue-identity/")
	h.bff.Log = h.st
	t.Setenv("I3_SECRET_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))

	const originalURL = "https://gitlab.example.com/group/original/-/issues/11"
	const replacementURL = "https://gitlab.example.com/group/replacement/-/issues/11"
	const githubURL = "https://github.example.com/group/replacement/issues/11"
	var originalClosed, replacementClosed atomic.Bool
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/group/replacement/issues" {
			_ = json.NewEncoder(w).Encode([]map[string]any{{"number": 11, "title": "GitHub", "state": "open", "updated_at": "r1", "html_url": githubURL}})
			return
		}
		var title, link string
		var closed bool
		switch r.URL.Path {
		case "/api/v4/projects/group/original", "/api/v4/projects/group/replacement", "/repos/group/replacement":
			_, _ = w.Write([]byte(`{"default_branch":"main"}`))
			return
		case "/api/v4/projects/group/original/repository/branches/main", "/api/v4/projects/group/replacement/repository/branches/main":
			_, _ = w.Write([]byte(`{"commit":{"id":"synthetic-head"}}`))
			return
		case "/repos/group/replacement/git/ref/heads/main":
			_, _ = w.Write([]byte(`{"object":{"sha":"synthetic-head"}}`))
			return
		case "/api/v4/projects/group/original/repository/tree", "/api/v4/projects/group/replacement/repository/tree":
			_, _ = w.Write([]byte(`[]`))
			return
		case "/repos/group/replacement/git/trees/synthetic-head":
			_, _ = w.Write([]byte(`{"tree":[]}`))
			return
		case "/api/v4/projects/group/original/issues":
			title, link, closed = "原仓库", originalURL, originalClosed.Load()
		case "/api/v4/projects/group/replacement/issues":
			title, link, closed = "新仓库", replacementURL, replacementClosed.Load()
		default:
			http.NotFound(w, r)
			return
		}
		state := "opened"
		if closed {
			state = "closed"
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{"iid": 11, "title": title, "state": state, "updated_at": "r1", "web_url": link}})
	}))
	t.Cleanup(platform.Close)

	ctx := t.Context()
	if _, err := h.st.AppendShared(ctx, unitsLog, store.FactUnitCreated, "PA", map[string]any{
		"id": "fee", "name": "收费", "kind": "pbc", "proj": "p1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "PA", map[string]any{"id": "p1", "name": "项目"}); err != nil {
		t.Fatal(err)
	}
	// 旧事实和 OpID 都按历史格式写入，修复后的同步要能直接重放和命中。
	if _, err := h.st.AppendOp(ctx, "fee", "issues/sync/fee/11/r1", store.FactItemCreated, "BA", store.Item{
		ID: "US-01", Title: "原仓库", Kind: "Story", PBC: "fee", Run: "published",
		Source: &store.ItemSource{Kind: "issue", Provider: "gitlab", Repo: "group/original", Number: "11",
			Title: "原仓库", URL: originalURL, Revision: "r1", State: "open", Type: "feature", TypeFrom: "default"},
	}); err != nil {
		t.Fatal(err)
	}

	request := func(method, path string, in any, role Role, status int) map[string]any {
		t.Helper()
		resp, body := h.do(t, method, path, in, role)
		if resp.StatusCode != status {
			t.Fatalf("%s %s = %d，期望 %d：%v", method, path, resp.StatusCode, status, body)
		}
		return body
	}
	credential := func(provider string) any {
		t.Helper()
		return request(http.MethodPost, "/api/integrations/git-credentials", map[string]any{
			"provider": provider, "baseUrl": platform.URL, "token": "test-only",
		}, RoleSA, http.StatusCreated)["id"]
	}
	gitlab, github := credential("gitlab"), credential("github")
	bind := func(provider, repo string, cred any) {
		t.Helper()
		request(http.MethodPost, "/api/projects/p1/repo", map[string]any{
			"provider": provider, "repo": repo, "credentialId": cred,
		}, RolePA, http.StatusOK)
	}
	const syncPath = "/api/projects/p1/issues/sync"
	input := map[string]string{"unit": "fee"}
	syncAndCheck := func(wantID, wantURL string, created, updated, unchanged float64) {
		t.Helper()
		body := request(http.MethodPost, syncPath, input, RoleBA, http.StatusOK)
		if body["created"] != created || body["updated"] != updated || body["unchanged"] != unchanged {
			t.Fatalf("同步计数与来源变更不符：%v", body)
		}
		items, _ := body["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("本轮应只报告一条 Issue：%v", body)
		}
		item := items[0].(map[string]any)
		if item["id"] != wantID || item["number"] != "11" || item["url"] != wantURL {
			t.Fatalf("同步返回了其他工作项：%v", item)
		}
	}
	checkLedger := func(wantFacts int, originalState, replacementState string) {
		t.Helper()
		facts := mustRepoFacts(t, h.st, "fee")
		v, err := store.Project("fee", facts)
		if err != nil {
			t.Fatal(err)
		}
		if len(facts) != wantFacts || len(v.Items) != 3 {
			t.Fatalf("需要 %d 条事实与 3 个工作项，实际为 %d 条事实与 %d 个工作项", wantFacts, len(facts), len(v.Items))
		}
		for _, want := range []struct{ id, provider, repo, url, state string }{
			{"US-01", "gitlab", "group/original", originalURL, originalState},
			{"US-02", "gitlab", "group/replacement", replacementURL, replacementState},
			{"US-03", "github", "group/replacement", githubURL, "open"},
		} {
			it := v.Items[want.id]
			if it == nil || it.Source == nil {
				t.Fatalf("缺少 %s 的来源：%+v", want.id, it)
			}
			src := it.Source
			if src.Provider != want.provider || src.Repo != want.repo || src.Number != "11" || src.URL != want.url || src.State != want.state {
				t.Fatalf("%s 来源串项：%+v，期望 %+v", want.id, src, want)
			}
		}
		if facts[0].OpID != "issues/sync/fee/11/r1" || v.Items["US-01"].Run != "published" {
			t.Fatal("旧事实和原工作项的交付历史应保持可读")
		}
	}

	bind("gitlab", "group/original", gitlab)
	syncAndCheck("US-01", originalURL, 0, 1, 0)
	syncAndCheck("US-01", originalURL, 0, 0, 1)
	originalClosed.Store(true)
	syncAndCheck("US-01", originalURL, 0, 1, 0)
	bind("gitlab", "group/replacement", gitlab)
	syncAndCheck("US-02", replacementURL, 1, 0, 0)
	syncAndCheck("US-02", replacementURL, 0, 0, 1)
	replacementClosed.Store(true)
	syncAndCheck("US-02", replacementURL, 0, 1, 0)
	bind("github", "group/replacement", github)
	syncAndCheck("US-03", githubURL, 1, 0, 0)
	checkLedger(6, "closed", "closed")

	request(http.MethodDelete, "/api/projects/p1/repo", nil, RolePA, http.StatusOK)
	request(http.MethodPost, syncPath, input, RoleBA, http.StatusBadRequest)
	checkLedger(6, "closed", "closed")
	bind("gitlab", "group/original", gitlab)
	originalClosed.Store(false)
	syncAndCheck("US-01", originalURL, 0, 1, 0)
	syncAndCheck("US-01", originalURL, 0, 0, 1)
	checkLedger(7, "open", "closed")
}
