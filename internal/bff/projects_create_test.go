package bff

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

type projectCreateResult struct {
	ID    string
	Name  string
	Field string
	Error string
	Code  int `json:"-"`
}

func postTestProject(handler http.Handler, role Role, key, body string) projectCreateResult {
	req := httptest.NewRequest(http.MethodPost, "/api/projects", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if role != "" {
		cookie := httptest.NewRecorder()
		NewSessions([]byte("test-key")).Issue(cookie, role)
		req.AddCookie(cookie.Result().Cookies()[0])
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	result := projectCreateResult{Code: rec.Code}
	_ = json.Unmarshal(rec.Body.Bytes(), &result)
	return result
}

func TestCreateProjectValidatesNameAndUsesSession(t *testing.T) {
	h := newHarness(t)
	handler := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler()
	for _, role := range []Role{"", RoleBA} {
		got := postTestProject(handler, role, "one", `{"name":"合格项目","role":"PA"}`)
		if got.Code != http.StatusForbidden {
			t.Fatalf("role %q: %+v", role, got)
		}
	}
	for _, name := range []string{"", " \t　", strings.Repeat("界", 41)} {
		body, _ := json.Marshal(map[string]string{"name": name})
		got := postTestProject(handler, RolePA, "one", string(body))
		if got.Code != http.StatusBadRequest || got.Field != "name" || got.Error == "" {
			t.Errorf("name %q: %+v", name, got)
		}
	}
	facts, err := h.st.Load(t.Context(), projectsLog)
	if err != nil || len(facts) != 0 {
		t.Fatalf("invalid request must not append facts: %v %v", facts, err)
	}
}

func TestCreateProjectIdempotencyAcrossHandlers(t *testing.T) {
	h := newHarness(t)
	client := dapr.New(h.ds.URL)
	handlers := []http.Handler{
		NewServer(h.st, client, NewSessions([]byte("test-key")), "dapr").Handler(),
		NewServer(store.New(client, "fake"), client, NewSessions([]byte("test-key")), "dapr").Handler(),
	}
	const body = `{"name":"重复提交验收","start":"brd","owner":"伪造创建者"}`
	const key = "test-create-138"
	created := make([]projectCreateResult, 6)
	var requests sync.WaitGroup
	for i := range created {
		requests.Add(1)
		go func() {
			defer requests.Done()
			created[i] = postTestProject(handlers[i%len(handlers)], RolePA, key, body)
		}()
	}
	requests.Wait()
	id := created[0].ID
	for _, got := range created {
		if got.Code != http.StatusCreated || id == "" || got.ID != id || got.Name != "重复提交验收" {
			t.Fatalf("want same successful result, got %+v", created)
		}
	}
	if got := postTestProject(handlers[0], RolePA, key, `{"name":"改了内容","start":"brd"}`); got.Code != http.StatusConflict {
		t.Fatalf("same key with changed payload: %+v", got)
	}
	if got := postTestProject(handlers[1], RolePA, key, body); got.ID != id || got.Code != http.StatusCreated {
		t.Fatalf("replayed request: %+v", got)
	}
	facts, err := h.st.Load(t.Context(), projectsLog)
	if err != nil || len(facts) != 1 || facts[0].Type != store.FactProjectCreated || facts[0].Actor != "PA" {
		t.Fatalf("project facts: %+v %v", facts, err)
	}
	projects, err := store.ProjectProjects(facts)
	if err != nil || len(projects.Projects) != 1 || projects.Projects[0].Owner != "PA" || projects.Projects[0].ID != id {
		t.Fatalf("project projection: %+v %v", projects, err)
	}
	units, err := h.st.Load(t.Context(), unitsLog)
	if err != nil {
		t.Fatal(err)
	}
	brd, err := store.ProjectBRD(units, id)
	if err != nil || len(brd.Vers) != 1 || brd.V != "v0.1" {
		t.Fatalf("BRD should start once: %+v %v", brd, err)
	}
	distinct := postTestProject(handlers[0], RolePA, key+"-separate", body)
	legacy := postTestProject(handlers[0], RolePA, "", `{"name":"重复提交验收"}`)
	if distinct.Code != http.StatusCreated || legacy.Code != http.StatusCreated ||
		distinct.ID == id || legacy.ID == id || distinct.ID == legacy.ID {
		t.Fatalf("different logical creates should have unique IDs: %+v %+v primary=%s", distinct, legacy, id)
	}
}

func TestCreateProjectReplaysOlderLedgerOperation(t *testing.T) {
	h := newHarness(t)
	handler := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler()
	const key = "earlier-138"
	const body = `{"name":"早先的请求"}`
	first := postTestProject(handler, RolePA, key, body)
	if first.Code != http.StatusCreated || first.ID == "" {
		t.Fatalf("first create: %+v", first)
	}
	for i := range 65 {
		if _, err := h.st.Append(t.Context(), projectsLog, store.FactWorkspaceCreated, "PA",
			map[string]any{"id": "workspace", "name": "工作空间", "order": i}); err != nil {
			t.Fatal(err)
		}
	}
	retry := postTestProject(handler, RolePA, key, body)
	if retry.Code != http.StatusCreated || retry.ID != first.ID {
		t.Fatalf("late retry: first %+v, retry %+v", first, retry)
	}
	facts, err := h.st.Load(t.Context(), projectsLog)
	if err != nil || len(facts) != 66 {
		t.Fatalf("expected one project and 65 intervening facts: count=%d err=%v", len(facts), err)
	}
}

func TestCreateProjectPreservesLedgerWithNonUTF8Key(t *testing.T) {
	h := newHarness(t)
	handler := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler()
	const body = `{"name":"同一请求的原始字节"}`
	first := postTestProject(handler, RolePA, "\xff", body)
	replayed := postTestProject(handler, RolePA, "\xff", body)
	if first.Code != http.StatusCreated || first.ID == "" || replayed != first {
		t.Fatalf("initial and replayed responses: %+v %+v", first, replayed)
	}
	facts, err := h.st.Load(t.Context(), projectsLog)
	if err != nil || len(facts) != 1 {
		t.Fatalf("expected one fact with a readable hash chain: %v %v", facts, err)
	}
}

func TestBRDInitializationKeepsConcurrentManualFirstDraft(t *testing.T) {
	fake := newFake()
	pending := make(chan struct{})
	release := make(chan struct{})
	daprServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1.0/state/") {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			if bytes.Contains(body, []byte(`"note":"新建 BRD：空白模板"`)) {
				close(pending)
				<-release
			}
		}
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(daprServer.Close)
	var unblock sync.Once
	defer unblock.Do(func() { close(release) })

	ctx := t.Context()
	client := dapr.New(daprServer.URL)
	log := store.New(client, "fake")
	server := NewServer(log, client, NewSessions([]byte("test-key")), "dapr")
	if err := log.Ensure(ctx, unitsLog); err != nil {
		t.Fatal(err)
	}
	const project = "p-first-draft"
	if _, err := log.Append(ctx, projectsLog, store.FactProjectCreated, "PA", projectCreation{ID: project, Name: "验收项目", Owner: "PA"}); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 1)
	go func() {
		_, err := server.startBRDFor(ctx, project, "验收项目", "PA")
		errs <- err
	}()
	select {
	case <-pending:
	case err := <-errs:
		t.Fatalf("template did not reach the ledger: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	req := httptest.NewRequest(http.MethodPost, "/api/brd?proj="+project, strings.NewReader(`{"text":"人工先保存的正文"}`))
	session := httptest.NewRecorder()
	server.Sess.Issue(session, RoleBA)
	req.AddCookie(session.Result().Cookies()[0])
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("manual draft: %d %s", rec.Code, rec.Body.String())
	}
	unblock.Do(func() { close(release) })
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	brd, err := server.loadBRD(ctx, project)
	if err != nil || len(brd.Vers) != 1 || brd.V != "v0.1" || brd.Text != "人工先保存的正文" {
		t.Fatalf("expected only the manual first draft: %+v %v", brd, err)
	}
}
