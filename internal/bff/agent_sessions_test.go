package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

const testSessionIngress = "session-fixture-ingress-key-not-for-deployment"
const testSessionPrincipal = "author-1"

type draftMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func newSessionDraftModel(t *testing.T, complete func(*http.Request, []draftMessage) string) *agentexec.ChatModel {
	t.Helper()
	_, model := newSessionModelRecorder(t, "fixed-fixture-v1", complete)
	return model
}

// newSessionModelRecorder 造一个接受任意模型名的上游夹具，并按请求体给出每次调用的模型名。
// 模型白名单用例（Gitee #IL2D3K）要靠它核对「执行器实际用了覆盖模型」，而不是默认名。
func newSessionModelRecorder(t *testing.T, defaultModel string, complete func(*http.Request, []draftMessage) string) (<-chan string, *agentexec.ChatModel) {
	t.Helper()
	models := make(chan string, 32)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string         `json:"model"`
			Messages []draftMessage `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model == "" {
			http.Error(w, "bad model request", http.StatusBadRequest)
			return
		}
		select {
		case models <- req.Model:
		default:
		}
		reply := complete(r, req.Messages)
		if reply == "" {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprintf(w, `{"id":"model-request","model":%q,"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`, req.Model, reply)
	}))
	t.Cleanup(upstream.Close)
	model, err := agentexec.NewChatModel(upstream.URL, "model-fixture-key", defaultModel)
	if err != nil {
		t.Fatal(err)
	}
	return models, model
}

func configureSessionFixture(t *testing.T, server *Server, root, revision string, model *agentexec.ChatModel) {
	t.Helper()
	server.WorkerModel = model
	if err := server.ConfigureAgentSessions(strings.TrimPrefix(artifacts.DigestOf([]byte(testSessionIngress)), "sha256:"),
		root, revision, filepath.Join(filepath.Dir(root), "build")); err != nil {
		t.Fatal(err)
	}
}

func sessionFixtureRequest(s *Server, method, path, body string, cookieRole, ingressRole Role, principal, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(sessionKeyHeader, key)
	r.Header.Set(sessionRoleHeader, ingressRole.String())
	r.Header.Set(sessionPrincipalHeader, principal)
	if cookieRole != "" {
		cookie := httptest.NewRecorder()
		s.Sess.Issue(cookie, cookieRole)
		r.AddCookie(cookie.Result().Cookies()[0])
	}
	out := httptest.NewRecorder()
	s.Handler().ServeHTTP(out, r)
	return out
}

func sessionAuthor(s *Server, method, path, body string) *httptest.ResponseRecorder {
	return sessionFixtureRequest(s, method, path, body, RoleBA, RoleBA, testSessionPrincipal, testSessionIngress)
}

func requireSessionResponse(t *testing.T, response *httptest.ResponseRecorder, status int) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("HTTP %d，预期 %d：%s", response.Code, status, response.Body.String())
	}
}

func fixtureSessionID(t *testing.T, s *Server) string {
	t.Helper()
	response := sessionAuthor(s, http.MethodPost, "/api/sessions", "{}")
	requireSessionResponse(t, response, http.StatusCreated)
	var result struct{ ID string }
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || !sessionIDPattern.MatchString(result.ID) {
		t.Fatalf("会话 ID 无效：%v", err)
	}
	return result.ID
}

func TestAgentSessionRestoresHistoryAndHidesTranscript(t *testing.T) {
	h := newHarness(t)
	const marker = "session-private-marker"
	var calls atomic.Int32
	model := newSessionDraftModel(t, func(_ *http.Request, messages []draftMessage) string {
		switch calls.Add(1) {
		case 1:
			if len(messages) == 2 && messages[1].Content == marker {
				return "stored"
			}
		case 2:
			if len(messages) == 4 && messages[1] == (draftMessage{"user", marker}) &&
				messages[2] == (draftMessage{"assistant", "stored"}) &&
				messages[3] == (draftMessage{"user", "repeat the previous value"}) {
				return messages[1].Content
			}
		case 3:
			if len(messages) == 2 {
				return "empty conversation"
			}
		}
		return ""
	})
	root := filepath.Join(t.TempDir(), "transcripts")
	configureSessionFixture(t, h.bff, root, "draft-1", model)
	updates := make(chan string, 4)
	h.bff.mu.Lock()
	h.bff.subs[updates] = struct{}{}
	h.bff.mu.Unlock()
	id := fixtureSessionID(t, h.bff)
	path := "/api/sessions/" + id
	first := sessionAuthor(h.bff, http.MethodPost, path+"/turns", `{"turnId":"one","input":"`+marker+`"}`)
	requireSessionResponse(t, first, http.StatusOK)

	d := dapr.New(h.ds.URL)
	restarted := NewServer(store.New(d, "fake"), d, h.bff.Sess, "dapr")
	configureSessionFixture(t, restarted, root, "draft-1", model)
	second := sessionAuthor(restarted, http.MethodPost, path+"/turns", `{"turnId":"two","input":"repeat the previous value"}`)
	requireSessionResponse(t, second, http.StatusOK)
	if !strings.Contains(second.Body.String(), marker) {
		t.Fatal("重装配后执行器没有使用已提交的第一轮")
	}
	retry := sessionAuthor(restarted, http.MethodPost, path+"/turns", `{"turnId":"two","input":"repeat the previous value"}`)
	requireSessionResponse(t, retry, http.StatusOK)
	if retry.Body.String() != second.Body.String() || calls.Load() != 2 {
		t.Fatal("重试应返回原回执且不再调用模型")
	}
	requireSessionResponse(t, sessionAuthor(restarted, http.MethodPost, path+"/turns", `{"turnId":"two","input":"different"}`), http.StatusConflict)
	other := fixtureSessionID(t, restarted)
	isolated := sessionAuthor(restarted, http.MethodPost, "/api/sessions/"+other+"/turns",
		`{"turnId":"one","input":"repeat the previous value"}`)
	requireSessionResponse(t, isolated, http.StatusOK)
	if !strings.Contains(isolated.Body.String(), "empty conversation") {
		t.Fatal("第二个会话使用了其他人的已提交历史")
	}

	facts, err := restarted.Log.Load(t.Context(), store.SessionLedger(id))
	if err != nil || len(facts) != 3 {
		t.Fatalf("事实链长度错误：%d %v", len(facts), err)
	}
	for _, f := range facts {
		for _, text := range []string{marker, "repeat the previous value", testSessionPrincipal} {
			if strings.Contains(string(f.Payload), text) {
				t.Fatalf("事实泄露正文或主体：%s", f.Type)
			}
		}
	}
	meta := sessionAuthor(restarted, http.MethodGet, path, "")
	requireSessionResponse(t, meta, http.StatusOK)
	if strings.Contains(meta.Body.String(), marker) || strings.Contains(meta.Body.String(), "ownerDigest") ||
		!strings.Contains(meta.Body.String(), `"turnCount":2`) {
		t.Fatalf("会话摘要内容不对：%s", meta.Body.String())
	}
	records := sessionAuthor(restarted, http.MethodGet, path+"/turns", "")
	requireSessionResponse(t, records, http.StatusOK)
	if !strings.Contains(records.Body.String(), marker) || records.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("授权出口没有返回转录或缺少禁止缓存头")
	}
	requireSessionResponse(t, sessionAuthor(restarted, http.MethodGet, "/api/facts?pbc="+url.QueryEscape(store.SessionLedger(id)), ""), 403)
	if len(updates) != 0 {
		t.Fatal("会话事实出现在公开 SSE 订阅中")
	}

	view, err := store.ProjectSession(id, facts)
	if err != nil {
		t.Fatal(err)
	}
	ref := view.Turns[0].Ref.Digest
	blob := filepath.Join(root, "blobs", "sha256", strings.TrimPrefix(ref, "sha256:"))
	info, err := os.Stat(blob)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("私有转录文件权限不符：%v", err)
	}
	original, err := os.ReadFile(blob)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := append([]byte(nil), original...)
	corrupt[0] ^= 1
	for name, change := range map[string]func() error{
		"missing": func() error { return os.Remove(blob) },
		"changed": func() error { return os.WriteFile(blob, corrupt, 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			if err := change(); err != nil {
				t.Fatal(err)
			}
			for _, response := range []*httptest.ResponseRecorder{
				sessionAuthor(restarted, http.MethodGet, path+"/turns", ""),
				sessionAuthor(restarted, http.MethodPost, path+"/turns", `{"turnId":"three","input":"interrupted evidence"}`),
			} {
				requireSessionResponse(t, response, http.StatusServiceUnavailable)
				if !strings.Contains(response.Body.String(), `"unknown":true`) || strings.Contains(response.Body.String(), marker) {
					t.Fatalf("缺证据时应只返回 Unknown：%s", response.Body.String())
				}
			}
			if err := os.WriteFile(blob, original, 0o600); err != nil {
				t.Fatal(err)
			}
		})
	}
	if calls.Load() != 3 {
		t.Fatal("证据不完整时仍调用了模型")
	}
	configureSessionFixture(t, restarted, root, "draft-2", model)
	requireSessionResponse(t, sessionAuthor(restarted, http.MethodPost, path+"/turns", `{"turnId":"three","input":"stale version"}`), 409)
	requireSessionResponse(t, sessionAuthor(restarted, http.MethodGet, path+"/turns", ""), 200)
}

func TestAgentSessionRequiresTrustedIdentityBeforeWrites(t *testing.T) {
	h := newHarness(t)
	requireSessionResponse(t, sessionAuthor(h.bff, http.MethodPost, "/api/sessions", "{}"), 403)
	var calls atomic.Int32
	model := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string {
		calls.Add(1)
		return "reply"
	})
	root := filepath.Join(t.TempDir(), "transcripts")
	configureSessionFixture(t, h.bff, root, "draft-1", model)
	id := fixtureSessionID(t, h.bff)
	path := "/api/sessions/" + id + "/turns"
	body := `{"turnId":"one","input":"private input"}`
	for _, tt := range []struct {
		name                string
		cookie, ingressRole Role
		principal, key      string
	}{
		{"no cookie", "", RoleBA, testSessionPrincipal, testSessionIngress},
		{"no ingress key", RoleBA, RoleBA, testSessionPrincipal, ""},
		{"wrong ingress key", RoleBA, RoleBA, testSessionPrincipal, "pretend gateway"},
		{"no authenticated subject", RoleBA, RoleBA, "", testSessionIngress},
		{"self assigned elevated role", RoleBA, RoleDA, testSessionPrincipal, testSessionIngress},
		{"DA different principal", RoleDA, RoleDA, "another", testSessionIngress},
		{"SA different principal", RoleSA, RoleSA, "another", testSessionIngress},
		{"other author", RolePA, RolePA, "another", testSessionIngress},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out := sessionFixtureRequest(h.bff, http.MethodPost, path, body, tt.cookie, tt.ingressRole, tt.principal, tt.key)
			requireSessionResponse(t, out, http.StatusForbidden)
		})
	}
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Header.Set("Authorization", "Bearer "+testSessionIngress)
	out := httptest.NewRecorder()
	h.bff.Handler().ServeHTTP(out, r)
	requireSessionResponse(t, out, http.StatusForbidden)
	requireSessionResponse(t, sessionFixtureRequest(h.bff, http.MethodGet, path, "", RolePA, RolePA, "another", testSessionIngress), 403)
	for _, role := range []Role{RoleDA, RoleSA} {
		requireSessionResponse(t, sessionFixtureRequest(h.bff, http.MethodGet, path, "", role, role, "another", testSessionIngress), 403)
		requireSessionResponse(t, sessionFixtureRequest(h.bff, http.MethodGet, path, "", role, role, testSessionPrincipal, testSessionIngress), 200)
	}
	facts, err := h.st.Load(t.Context(), store.SessionLedger(id))
	if err != nil || len(facts) != 1 || calls.Load() != 0 {
		t.Fatalf("越权产生了账本写入或执行：facts=%d calls=%d err=%v", len(facts), calls.Load(), err)
	}
	refs, err := h.bff.agentSessions.transcripts.List()
	if err != nil || len(refs) != 0 {
		t.Fatalf("越权产生了转录制品：%v %v", refs, err)
	}
	requireSessionResponse(t, sessionFixtureRequest(h.bff, http.MethodPost, path, body,
		RolePA, RolePA, testSessionPrincipal, testSessionIngress), 200)
}

func TestAgentSessionConcurrentWritersAndOldRetry(t *testing.T) {
	h := newHarness(t)
	var calls atomic.Int32
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	model := newSessionDraftModel(t, func(r *http.Request, _ []draftMessage) string {
		if calls.Add(1) <= 2 {
			entered <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return ""
			}
		}
		return "ack"
	})
	root := filepath.Join(t.TempDir(), "transcripts")
	configureSessionFixture(t, h.bff, root, "draft-1", model)
	d := dapr.New(h.ds.URL)
	second := NewServer(store.New(d, "fake"), d, h.bff.Sess, "dapr")
	configureSessionFixture(t, second, root, "draft-1", model)
	id := fixtureSessionID(t, h.bff)
	path := "/api/sessions/" + id + "/turns"
	results := make(chan int, 2)
	for i, server := range []*Server{h.bff, second} {
		go func() {
			input := fmt.Sprintf(`{"turnId":"race-%d","input":"candidate"}`, i)
			results <- sessionAuthor(server, http.MethodPost, path, input).Code
		}()
	}
	for range 2 {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			close(release)
			t.Fatal("未能让两个 BFF 从同一快照执行")
		}
	}
	close(release)
	a, b := <-results, <-results
	if (a != 200 || b != 409) && (a != 409 || b != 200) {
		t.Fatalf("CAS 应当只有一个赢家：%d %d", a, b)
	}
	runs, err := h.st.Load(t.Context(), store.SessionLedger(id))
	if err != nil || len(runs) != 2 {
		t.Fatalf("CAS 输家误落账：%d %v", len(runs), err)
	}
	view, err := store.ProjectSession(id, runs)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 65 {
		input := fmt.Sprintf(`{"turnId":"after-%d","input":"short"}`, i)
		requireSessionResponse(t, sessionAuthor(h.bff, http.MethodPost, path, input), 200)
	}
	input := fmt.Sprintf(`{"turnId":%q,"input":"candidate"}`, view.Turns[0].ID)
	requireSessionResponse(t, sessionAuthor(second, http.MethodPost, path, input), 200)
	if got := calls.Load(); got != 67 {
		t.Fatalf("超出通用 AppendOp 窗口后重复执行：%d", got)
	}
}
