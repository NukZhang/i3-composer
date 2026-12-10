package bff

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestGiteeProjectCommitPinsRetryAndRecordsVerifiedSuccess(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	const project, branch = "fixture", "i3/task/1"
	const base = "1111111111111111111111111111111111111111"
	const next = "2222222222222222222222222222222222222222"
	const candidate = "3333333333333333333333333333333333333333"
	id := h.addCredential(t, "gitee", "", "synthetic-test-token")
	binding := store.RepoBinding{Provider: "gitee", Repo: "team/repo", CredentialID: id, Subdir: "app"}
	backlogFact(t, h.st, projectsLog, store.FactProjectCreated, map[string]any{"id": project, "name": "Fixture", "repo": binding})
	baseline := store.RepoBaseline{Proj: project, Provider: "gitee", Repo: binding.Repo, Branch: "master", State: "read", Commit: base, Head: base}
	backlogFact(t, h.st, projectsLog, store.FactRepoBaseline, baseline)

	if err := h.bff.ConfigureGiteeWrite(`{"project":"fixture","repo":"team/repo","repoId":42,"branch":"i3/task/1","credentialId":"` + id + `"}`); err != nil {
		t.Fatal(err)
	}
	calls := 0
	h.bff.giteeWrite.commit = func(_ context.Context, _ *http.Client, req scm.CommitRequest) (string, error) {
		if req.Repo != binding.Repo || req.Branch != branch || req.ForkFrom != "master" ||
			req.GiteeRepoID != 42 || req.Files["app/a.txt"] != "contents" {
			t.Error("提交范围发生变化")
		}
		if req.Message == "拒绝" {
			return "", scm.ErrGiteeCommitPermission
		}
		calls++
		if calls == 1 {
			if req.BaseSHA != base || req.CommitDate == "" {
				t.Error("首次请求缺少准确的已记录基线")
			}
			if err := req.ClaimPush(t.Context(), candidate); err != nil {
				return "", err
			}
			return "", scm.ErrGiteeCommitUnknown
		}
		if calls == 3 {
			if req.BaseSHA != next || req.AttemptSHA != "" || req.CommitDate == "" {
				t.Error("使用新键的相同操作应采用新基线")
			}
			return "", scm.ErrGiteeCommitConflict
		}
		if req.BaseSHA != base || req.AttemptSHA != candidate {
			t.Error("重试应复用最初的父提交与候选 SHA")
		}
		return candidate, nil
	}
	handler := h.bff.Handler()
	path := "/api/projects/" + project + "/repo/commit"
	body := `{"branch":"i3/task/1","message":"提交变更","files":{"a.txt":"contents"}}`
	request := func(handler http.Handler, role Role, key, body string) *httptest.ResponseRecorder {
		return archiveRequest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("Idempotency-Key", key)
			handler.ServeHTTP(w, r)
		}), role, http.MethodPost, path, body)
	}
	assertFacts := func(succeeded int) {
		t.Helper()
		facts, err := h.st.Load(t.Context(), projectsLog)
		if err != nil {
			t.Fatal(err)
		}
		var done int
		for _, fact := range facts {
			switch fact.Type {
			case store.FactRepoCommitted:
				done++
				if !strings.Contains(string(fact.Payload), candidate) || strings.Contains(string(fact.Payload), "contents") {
					t.Fatal("提交回执应有 SHA，且只保存摘要")
				}
			}
		}
		if done != succeeded {
			t.Fatalf("成功事实 = %d，预期 %d", done, succeeded)
		}
	}
	beforeDenial, err := h.st.Load(t.Context(), projectsLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		role Role
		body string
		code int
	}{
		{"", body, 403},
		{RoleSA, strings.Replace(body, branch, "master", 1), 403},
		{RoleSA, strings.Replace(body, "a.txt", "../secrets", 1), 400},
		{RoleSA, strings.Replace(body, "提交变更", "拒绝", 1), 403},
	} {
		resp := request(handler, tc.role, "test-retry", tc.body)
		if resp.Code != tc.code {
			t.Fatalf("未授权请求 = %d，预期 %d", resp.Code, tc.code)
		}
	}
	afterDenial, err := h.st.Load(t.Context(), projectsLog)
	if err != nil || len(afterDenial) != len(beforeDenial) {
		t.Fatal("权限拒绝不应追加任何项目业务事实")
	}
	assertFacts(0)
	if resp := request(handler, RoleSA, "", body); resp.Code != 400 {
		t.Fatalf("缺少幂等键 = %d", resp.Code)
	}
	if resp := request(handler, RoleSA, "test-retry", body); resp.Code != 502 {
		t.Fatalf("第一次结果未知 = %d %s", resp.Code, resp.Body.String())
	}
	assertFacts(0)
	baseline.Commit, baseline.Head = next, next
	backlogFact(t, h.st, projectsLog, store.FactRepoBaseline, baseline)
	if resp := request(handler, RolePA, "test-retry", body); resp.Code != 200 || !strings.Contains(resp.Body.String(), candidate) {
		t.Fatalf("回读提交 = %d %s", resp.Code, resp.Body.String())
	}
	if resp := request(handler, RolePA, "test-new", body); resp.Code != 409 {
		t.Fatalf("基线变化后的新意图 = %d", resp.Code)
	}
	for range 65 {
		backlogFact(t, h.st, projectsLog, store.FactRepoBaseline, baseline)
	}
	verifyOnly := func(_ context.Context, _ *http.Client, req scm.CommitRequest) (string, error) {
		if req.VerifiedSHA != candidate || req.AttemptSHA != candidate || req.BaseSHA != base {
			t.Error("旧成功回执应被全量重放，并保持只读")
		}
		if req.Message != "提交变更" {
			t.Error("幂等键被用于其他请求")
		}
		return candidate, nil
	}
	h.bff.giteeWrite.commit = verifyOnly
	peer := NewServer(store.New(h.st.Client(), h.st.StateStore(), h.st.Prefix()), h.bff.Dapr, h.bff.Sess, h.bff.Comp)
	peer.giteeWrite = h.bff.giteeWrite
	var parallel sync.WaitGroup
	for _, server := range []*Server{h.bff, peer} {
		parallel.Go(func() {
			if resp := request(server.Handler(), RolePA, "test-retry", body); resp.Code != 200 {
				t.Errorf("两实例旧回执回读 = %d", resp.Code)
			}
		})
	}
	parallel.Wait()
	assertFacts(1)
	h.bff.giteeWrite.commit = func(_ context.Context, _ *http.Client, req scm.CommitRequest) (string, error) {
		if req.VerifiedSHA != candidate {
			t.Error("分支删除后仍应只回查已成功 SHA")
		}
		return "", scm.ErrGiteeCommitConflict
	}
	for _, server := range []*Server{h.bff, peer} {
		parallel.Go(func() {
			if resp := request(server.Handler(), RolePA, "test-retry", body); resp.Code != 409 {
				t.Errorf("分支删除后只读重试 = %d", resp.Code)
			}
		})
	}
	parallel.Wait()
	assertFacts(1)
	prepared := make(chan struct{}, 2)
	release := make(chan struct{})
	var sends atomic.Int32
	h.bff.giteeWrite.commit = func(ctx context.Context, _ *http.Client, req scm.CommitRequest) (string, error) {
		prepared <- struct{}{}
		<-release
		if err := req.ClaimPush(ctx, candidate); err != nil {
			return "", err
		}
		sends.Add(1)
		return "", scm.ErrGiteeCommitUnknown
	}
	for _, server := range []*Server{h.bff, peer} {
		parallel.Go(func() {
			if resp := request(server.Handler(), RolePA, "test-parallel-claim", body); resp.Code != 502 {
				t.Errorf("并发写入权夹具 = %d", resp.Code)
			}
		})
	}
	<-prepared
	<-prepared
	close(release)
	parallel.Wait()
	if sends.Load() != 1 {
		t.Errorf("两个实例中只有一个能取得外部写入权，实际 %d", sends.Load())
	}
	assertFacts(1)
	if resp := archiveRequest(t, handler, RoleSA, http.MethodDelete, "/api/integrations/git-credentials/"+id, ""); resp.Code != 200 {
		t.Fatalf("吊销凭据 = %d", resp.Code)
	}
	if resp := request(handler, RolePA, "test-retry", body); resp.Code != 400 || calls != 3 {
		t.Fatalf("已吊销的凭据不能回读或重推，状态 = %d，平台调用 = %d", resp.Code, calls)
	}
	if got := giteeCommitHTTPStatus(errors.New("fixture")); got != 502 {
		t.Errorf("未知错误状态 = %d", got)
	}
}
