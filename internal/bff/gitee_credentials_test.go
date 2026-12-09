package bff

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

const giteeCredentialRoute = "/api/integrations/git-credentials"

func saveGiteeFixtureCredential(t *testing.T, handler http.Handler, id, token string) *httptest.ResponseRecorder {
	t.Helper()
	body := fmt.Sprintf(`{"id":%q,"provider":"gitee","token":%q}`, id, token)
	return archiveRequest(t, handler, RoleSA, http.MethodPost, giteeCredentialRoute, body)
}

func createGiteeFixtureCredential(t *testing.T, handler http.Handler, token string) string {
	t.Helper()
	created := saveGiteeFixtureCredential(t, handler, "", token)
	var cred credentialResponse
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &cred) != nil || cred.ID == "" {
		t.Fatal("未创建合成 Gitee 凭据")
	}
	return cred.ID
}

func observeGiteeFixtureCredential(t *testing.T) func() (string, int) {
	t.Helper()
	var bearer string
	var calls int
	old := gitCredHTTPClient
	gitCredHTTPClient = &http.Client{Transport: giteeFixtureTransport(func(r *http.Request) (*http.Response, error) {
		bearer = r.Header.Get("Authorization")
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":81}`))}, nil
	})}
	t.Cleanup(func() { gitCredHTTPClient = old })
	return func() (string, int) { return bearer, calls }
}

func assertGiteeFixtureCredential(t *testing.T, handler http.Handler, id, token string, observed func() (string, int)) {
	t.Helper()
	_, before := observed()
	rec := archiveRequest(t, handler, RoleSA, http.MethodPost, giteeCredentialRoute+"/"+id+"/test", "")
	bearer, calls := observed()
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) || bearer != "Bearer "+token || calls != before+1 {
		t.Fatalf("应继续使用账本已确认的合成凭据，连接检查状态 %d，返回 %s", rec.Code, rec.Body.String())
	}
}

func newGiteeCredentialHandler(t *testing.T, serve func(http.ResponseWriter, *http.Request, http.Handler)) http.Handler {
	t.Helper()
	setSecretKey(t)
	fake := newFake()
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, fake)
	}))
	t.Cleanup(sidecar.Close)
	client := dapr.New(sidecar.URL)
	return NewServer(store.New(client, "fake"), client, NewSessions([]byte("test-key")), "dapr").Handler()
}

func TestGiteeCredentialRevokeWinsOverPausedRotation(t *testing.T) {
	started, resume := make(chan struct{}), make(chan struct{})
	var pause atomic.Bool
	handler := newGiteeCredentialHandler(t, func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1.0/state/fake/gitcred-") && pause.Swap(false) {
			close(started)
			select {
			case <-resume:
			case <-r.Context().Done():
				return
			}
		}
		next.ServeHTTP(w, r)
	})
	created := archiveRequest(t, handler, RoleSA, http.MethodPost, giteeCredentialRoute, `{"provider":"gitee","token":"same-initial-ends"}`)
	var cred credentialResponse
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &cred) != nil || cred.ID == "" {
		t.Fatal("未创建合成 Gitee 凭据")
	}
	pause.Store(true)
	saved := make(chan int, 1)
	go func() {
		body := fmt.Sprintf(`{"id":%q,"provider":"gitee","token":"same-pending-ends"}`, cred.ID)
		saved <- archiveRequest(t, handler, RoleSA, http.MethodPost, giteeCredentialRoute, body).Code
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(resume)
		t.Fatal("轮换未到达密文存储")
	}
	revoked := archiveRequest(t, handler, RoleSA, http.MethodDelete, giteeCredentialRoute+"/"+cred.ID, "")
	close(resume)
	if revoked.Code != http.StatusOK || !strings.Contains(revoked.Body.String(), `"revoked":true`) {
		t.Fatalf("吊销返回 %d %s", revoked.Code, revoked.Body.String())
	}
	rotateStatus := <-saved
	list := archiveRequest(t, handler, RoleSA, http.MethodGet, giteeCredentialRoute, "")
	if rotateStatus != http.StatusConflict || list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"revoked":true`) {
		t.Fatalf("已吊销凭据不能被延后轮换复活，轮换返回 %d，列表 %s", rotateStatus, list.Body.String())
	}
}

func TestGiteeCredentialUnrecordedRotationPreservesConfirmedToken(t *testing.T) {
	var arm, outstanding atomic.Bool
	handler := newGiteeCredentialHandler(t, func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1.0/state/fake" && arm.Load() {
			body, _ := io.ReadAll(r.Body)
			if outstanding.Load() && strings.Contains(string(body), `"key":"log:integrations:head"`) {
				http.Error(w, "fixture ledger write failure", http.StatusUnprocessableEntity)
				return
			}
			r.Body = io.NopCloser(strings.NewReader(string(body)))
			next.ServeHTTP(w, r)
			if strings.Contains(string(body), `"key":"gitcred-`) {
				outstanding.Store(true)
			}
			return
		}
		next.ServeHTTP(w, r)
	})
	const initial, pending = "same-initial-ends", "same-pending-ends"
	observed := observeGiteeFixtureCredential(t)
	id := createGiteeFixtureCredential(t, handler, initial)
	arm.Store(true)
	failed := saveGiteeFixtureCredential(t, handler, id, pending)
	arm.Store(false)
	if failed.Code != 500 || !outstanding.Load() {
		t.Fatalf("夹具需在保存新密文后阻断事实写入，实得 %d", failed.Code)
	}
	assertGiteeFixtureCredential(t, handler, id, initial, observed)
	if retried := saveGiteeFixtureCredential(t, handler, id, pending); retried.Code != http.StatusOK {
		t.Fatalf("可重新提交轮换：%d %s", retried.Code, retried.Body.String())
	}
	assertGiteeFixtureCredential(t, handler, id, pending, observed)
}

func TestGiteeCredentialConcurrentChangesPreserveConfirmedToken(t *testing.T) {
	const initial, late, winner = "same-initial-ends", "same-delayed-ends", "same-winner-ends"
	for _, tc := range []struct {
		name      string
		otherID   bool
		confirmed string
	}{{"两次轮换", false, winner}, {"无关账本变动", true, initial}} {
		t.Run(tc.name, func(t *testing.T) {
			started, resume := make(chan struct{}), make(chan struct{})
			var pause atomic.Bool
			handler := newGiteeCredentialHandler(t, func(w http.ResponseWriter, r *http.Request, next http.Handler) {
				readsSecret := r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1.0/state/fake/gitcred-")
				writesState := r.Method == http.MethodPost && r.URL.Path == "/v1.0/state/fake"
				if (readsSecret || writesState) && pause.Swap(false) {
					close(started)
					select {
					case <-resume:
					case <-r.Context().Done():
						return
					}
				}
				next.ServeHTTP(w, r)
			})
			observed := observeGiteeFixtureCredential(t)
			id := createGiteeFixtureCredential(t, handler, initial)
			pause.Store(true)
			done := make(chan int, 1)
			go func() { done <- saveGiteeFixtureCredential(t, handler, id, late).Code }()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				close(resume)
				t.Fatal("轮换没有到达密文写入")
			}
			activeID, status := id, http.StatusOK
			if tc.otherID {
				activeID, status = "", http.StatusCreated
			}
			other := saveGiteeFixtureCredential(t, handler, activeID, winner)
			close(resume)
			conflict := <-done
			if other.Code != status || conflict != http.StatusConflict {
				t.Fatalf("先落账返回 %d，迟到轮换返回 %d", other.Code, conflict)
			}
			assertGiteeFixtureCredential(t, handler, id, tc.confirmed, observed)
			if tc.otherID {
				if retry := saveGiteeFixtureCredential(t, handler, id, late); retry.Code != http.StatusOK {
					t.Fatalf("无关账本变动后重新轮换返回 %d", retry.Code)
				}
				assertGiteeFixtureCredential(t, handler, id, late, observed)
			}
		})
	}
}

func TestGiteeCredentialReadsConfirmedLegacyRevisionFromSingleKey(t *testing.T) {
	const legacyToken, migrated = "synthetic-legacy-versioned", "synthetic-migrated"
	h := newHarness(t)
	id := h.addCredential(t, "gitee", "", legacyToken)
	ctx, client := t.Context(), h.st.Client()
	key := "gitcred-" + id
	raw, etag, err := client.GetState(ctx, "fake", key)
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]json.RawMessage
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	// 送审旧版把修订放在原键，用这个持久化形状验证向后兼容。
	record["revision"] = json.RawMessage(`"legacy-revision"`)
	if _, err := client.SetState(ctx, "fake", key, record, etag); err != nil {
		t.Fatal(err)
	}
	backlogFact(t, h.st, integrationsLog, store.FactGitCredentialRotated, map[string]string{
		"id": id, "provider": "gitee", "revision": "legacy-revision",
	})

	handler := h.bff.Handler()
	observed := observeGiteeFixtureCredential(t)
	assertGiteeFixtureCredential(t, handler, id, legacyToken, observed)
	if saved := saveGiteeFixtureCredential(t, handler, id, migrated); saved.Code != http.StatusOK {
		t.Fatalf("旧凭据轮换返回 %d", saved.Code)
	}
	assertGiteeFixtureCredential(t, handler, id, migrated, observed)

	// 新修订丢失时，即使旧键还有密文也不能用错版本。
	backlogFact(t, h.st, integrationsLog, store.FactGitCredentialRotated, map[string]string{
		"id": id, "provider": "gitee", "revision": "missing-revision",
	})
	_, before := observed()
	checked := archiveRequest(t, handler, RoleSA, http.MethodPost, giteeCredentialRoute+"/"+id+"/test", "")
	_, calls := observed()
	if checked.Code != http.StatusOK || !strings.Contains(checked.Body.String(), `"ok":false`) || calls != before {
		t.Fatalf("账本选定的密文缺失时应拒绝连接检查，状态 %d，夹具请求数 %d", checked.Code, calls-before)
	}
}

func TestGiteeCredentialReplaysLegacyRecordsWithTerminalRevocation(t *testing.T) {
	h := newHarness(t)
	id := h.addCredential(t, "gitee", "", "synthetic-legacy-token")
	handler := h.bff.Handler()
	old := gitCredHTTPClient
	gitCredHTTPClient = &http.Client{Transport: giteeFixtureTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":81}`))}, nil
	})}
	t.Cleanup(func() { gitCredHTTPClient = old })
	testPath := giteeCredentialRoute + "/" + id + "/test"
	if rec := archiveRequest(t, handler, RoleSA, http.MethodPost, testPath, ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("旧密文与事实可以读取，实得 %d %s", rec.Code, rec.Body.String())
	}
	backlogFact(t, h.st, integrationsLog, store.FactGitCredentialRevoked, map[string]string{"id": id, "provider": "gitee"})
	backlogFact(t, h.st, integrationsLog, store.FactGitCredentialRotated, map[string]string{"id": id, "provider": "gitee"})
	if rec := archiveRequest(t, handler, RoleSA, http.MethodPost, testPath, ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "已吊销") {
		t.Fatalf("迟到的旧事实不能恢复访问，实得 %d %s", rec.Code, rec.Body.String())
	}
}
