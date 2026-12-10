package bff

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestManualReviewOfPreparedDeliveryRecoversLostResponse(t *testing.T) {
	h := newHarness(t)
	t.Setenv("I3_SECRET_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	const prefix = "/api/v4/projects/group%2Fdemo"
	const base = "release"
	const head = "i3/svc/1.0.1"
	const tag = "v1.0.0"
	const code = "package demo\n"
	var mu sync.Mutex
	var prepared, wrongCode, lostReply, denied bool
	var creates, reads, lookups int
	var opened, unrelated map[string]any
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		fakeReply := func(value any) { _ = json.NewEncoder(w).Encode(value) }
		if r.Method == http.MethodGet {
			reads++
		}
		switch r.Method + " " + r.URL.EscapedPath() {
		case "GET " + prefix:
			fakeReply(map[string]string{"default_branch": base})
		case "GET " + prefix + "/repository/commits":
			branch := r.URL.Query().Get("ref_name")
			switch {
			case branch == base:
				fakeReply([]map[string]string{{"id": "base-sha"}})
			case branch == head && prepared:
				fakeReply([]map[string]string{{"id": "source-sha"}})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		case "GET " + prefix + "/repository/files/app%2Fmain.go/raw":
			if r.URL.Query().Get("ref") != "source-sha" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if wrongCode {
				_, _ = w.Write([]byte("package different\n"))
				return
			}
			_, _ = w.Write([]byte(code))
		case "GET " + prefix + "/merge_requests":
			lookups++
			if lostReply {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			rows := make([]map[string]any, 0, 2)
			if opened != nil {
				rows = append(rows, opened)
			}
			if unrelated != nil {
				rows = append(rows, unrelated)
			}
			fakeReply(rows)
		case "GET " + prefix + "/merge_requests/17":
			fakeReply(opened)
		case "POST " + prefix + "/merge_requests":
			creates++
			if denied {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte("fixture permission denied"))
				return
			}
			opened = map[string]any{"iid": 17, "web_url": "https://gitlab.example.test/group/demo/-/merge_requests/17",
				"state": "opened", "project_id": 7, "source_project_id": 7, "target_project_id": 7}
			_ = json.NewDecoder(r.Body).Decode(&opened)
			unrelated = map[string]any{"iid": 18, "web_url": "https://gitlab.example.test/group/demo/-/merge_requests/18",
				"state": "opened", "project_id": 7, "source_project_id": 8, "target_project_id": 7,
				"source_branch": head, "target_branch": base, "description": opened["description"]}
			lostReply = true
			w.WriteHeader(http.StatusGatewayTimeout)
			_, _ = w.Write([]byte("平台已经接单，响应丢失"))
		default:
			t.Errorf("unexpected GitLab request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer repo.Close()
	old := scmHTTPClient
	scmHTTPClient = repo.Client()
	t.Cleanup(func() { scmHTTPClient = old })
	ctx := t.Context()
	appendFact := func(log, typ string, payload any) {
		t.Helper()
		if _, err := h.st.Append(ctx, log, typ, "fixture", payload); err != nil {
			t.Fatal(err)
		}
	}
	appendFact(unitsLog, store.FactUnitCreated, store.Unit{ID: "svc", Name: "服务", Kind: "pbc", Proj: "p1"})
	appendFact(projectsLog, store.FactProjectCreated, map[string]any{
		"id": "p1", "name": "关闭自动评审",
		"repo": map[string]any{"provider": "gitlab", "repo": "group/demo", "subdir": "app", "credentialId": "gc1"},
	})
	appendFact(integrationsLog, store.FactGitCredentialAdded, map[string]any{"id": "gc1", "provider": "gitlab", "mask": "****"})
	creds, err := h.bff.gitCredentialStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := creds.Save(ctx, "gc1", "gitlab", repo.URL, "fake-token"); err != nil {
		t.Fatal(err)
	}
	appendFact("svc", store.FactArtifactDrafted, domain.Version{T: domain.Code, V: "1.0.1", St: domain.StAccepted,
		Files: map[string]string{"main.go": code}})
	appendFact("svc", store.FactCommitCreated, store.CommitCreated{Commit: domain.Commit{
		No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.1"}, Digest: "sha256:fixture",
	}})
	appendFact("svc", store.FactRepoCommitted, map[string]any{
		"unit": "svc", "commit": "1.0.1", "provider": "gitlab", "repo": "group/demo", "branch": "main", "repoCommit": "legacy-sha",
	})
	appendFact("svc", store.FactTagCreated, map[string]any{"tag": tag, "commit": "1.0.1", "digest": "sha256:fixture"})

	call := func(role Role, tag string, want int, message string) map[string]any {
		t.Helper()
		resp, body := h.do(t, http.MethodPost, "/api/units/svc/review", map[string]string{"tag": tag}, role)
		if resp.StatusCode != want || (message != "" && !strings.Contains(fmt.Sprint(body["error"]), message)) {
			t.Fatalf("review(%s, %s) = %d %v, want %d %q", role, tag, resp.StatusCode, body, want, message)
		}
		return body
	}
	status := func(state, reason string) {
		t.Helper()
		resp, body := h.do(t, http.MethodGet, "/api/units/svc/review", nil, RoleSA)
		prep, _ := body["preparation"].(map[string]any)
		if resp.StatusCode != http.StatusOK || body["tag"] != tag || body["commit"] != "1.0.1" ||
			prep["state"] != state || prep["head"] != head || prep["base"] != base || prep["subdir"] != "app" ||
			prep["codeVersion"] != "1.0.1" || (reason != "" && !strings.Contains(fmt.Sprint(prep["reason"]), reason)) {
			t.Fatalf("review status = %d %v, want %s %q", resp.StatusCode, body, state, reason)
		}
	}
	unauthorized, _ := h.do(t, http.MethodGet, "/api/units/svc/review", nil, "")
	mu.Lock()
	readCount := reads
	mu.Unlock()
	if unauthorized.StatusCode != http.StatusForbidden || readCount != 0 {
		t.Fatalf("unsigned review GET = %d, provider reads = %d", unauthorized.StatusCode, readCount)
	}
	call("", tag, http.StatusForbidden, "")
	call(RoleSA, "expired", http.StatusBadRequest, "当前 HEAD")
	status("blocked", "不存在")
	call(RoleSA, tag, http.StatusBadRequest, head)
	mu.Lock()
	prepared, wrongCode = true, true
	mu.Unlock()
	status("blocked", "app/main.go")
	call(RoleSA, tag, http.StatusBadRequest, "main.go")
	mu.Lock()
	wrongCode = false
	mu.Unlock()
	status("ready", "")
	mu.Lock()
	denied = true
	lookupsBefore := lookups
	mu.Unlock()
	call(RoleSA, tag, http.StatusBadGateway, "permission denied")
	beforeRetry, err := h.st.Load(ctx, "svc")
	if err != nil || len(beforeRetry) != 5 || beforeRetry[4].Type != store.FactReviewFailed {
		t.Fatalf("GitLab permission rejection should preserve the failed fact: %v %v", beforeRetry, err)
	}
	mu.Lock()
	lookupsAfter := lookups
	denied = false
	mu.Unlock()
	if lookupsAfter != lookupsBefore+2 {
		t.Fatalf("GitLab should look up the MR before and after the failed POST, got %d lookups", lookupsAfter-lookupsBefore)
	}
	call(RoleSA, tag, http.StatusBadGateway, "响应丢失")
	status("unknown", "HTTP 503")
	call(RoleSA, tag, http.StatusBadGateway, "核对")
	mu.Lock()
	lostReply, prepared = false, false
	mu.Unlock()
	status("existing", "")
	for range 2 {
		body := call(RoleSA, tag, http.StatusCreated, "")
		got, _ := body["review"].(map[string]any)
		if got["number"] != "17" || got["head"] != head || got["base"] != base {
			t.Fatalf("wrong review: %v", body)
		}
	}
	_, recorded := h.do(t, http.MethodGet, "/api/units/svc/review", nil, RoleSA)
	rv, _ := recorded["review"].(map[string]any)
	if recorded["preparation"] != nil || rv["tag"] != tag || rv["number"] != "17" {
		t.Fatalf("review status after recording = %v", recorded)
	}
	mu.Lock()
	if creates != 2 {
		t.Errorf("GitLab MR POST count = %d, want 2", creates)
	}
	mu.Unlock()
	facts, err := h.st.Load(ctx, "svc")
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int)
	for _, fact := range facts {
		counts[fact.Type]++
	}
	for _, typ := range []string{store.FactRepoCommitted, store.FactTagCreated, store.FactReviewFailed, store.FactReviewOpened} {
		if counts[typ] != 1 {
			t.Errorf("%s = %d, want 1", typ, counts[typ])
		}
	}
}
