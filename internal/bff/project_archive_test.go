package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

func archiveRequest(t *testing.T, handler http.Handler, role Role, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if role != "" {
		cookie := httptest.NewRecorder()
		NewSessions([]byte("test-key")).Issue(cookie, role)
		req.AddCookie(cookie.Result().Cookies()[0])
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

type projectsResponse struct {
	Projects []store.ProjectRow `json:"projects"`
	Catalog  store.Catalog      `json:"catalog"`
}

func readProjects(t *testing.T, handler http.Handler, role Role, query string) projectsResponse {
	t.Helper()
	rec := archiveRequest(t, handler, role, http.MethodGet, "/api/projects"+query, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/projects%s = %d %s", query, rec.Code, rec.Body.String())
	}
	var out projectsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func projectByID(list []store.ProjectRow, id string) (store.ProjectRow, bool) {
	for _, p := range list {
		if p.ID == id {
			return p, true
		}
	}
	return store.ProjectRow{}, false
}

func TestArchiveProjectHidesRestoresAndRejectsNonPA(t *testing.T) {
	h := newHarness(t)
	handler := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler()
	created := postTestProject(handler, RolePA, "arch-1", `{"name":"归档验收"}`)
	if created.Code != http.StatusCreated || created.ID == "" {
		t.Fatalf("create: %+v", created)
	}
	id := created.ID

	if rec := archiveRequest(t, handler, RolePA, http.MethodPost, "/api/projects/"+id+"/archive", `{"reason":"演示"}`); rec.Code != http.StatusOK {
		t.Fatalf("archive = %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := projectByID(readProjects(t, handler, RolePA, "").Projects, id); ok {
		t.Fatal("archived project must be hidden from the default list")
	}
	archived, ok := projectByID(readProjects(t, handler, RolePA, "?archived=1").Projects, id)
	if !ok || !archived.Archived || archived.ArchivedAt == "" || archived.ArchivedBy != "PA" {
		t.Fatalf("archived project missing from ?archived=1: %+v ok=%v", archived, ok)
	}

	// 非 PA 不能归档/恢复。
	if rec := archiveRequest(t, handler, RoleBA, http.MethodPost, "/api/projects/"+id+"/restore", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("BA restore = %d", rec.Code)
	}

	if rec := archiveRequest(t, handler, RolePA, http.MethodPost, "/api/projects/"+id+"/restore", ""); rec.Code != http.StatusOK {
		t.Fatalf("restore = %d %s", rec.Code, rec.Body.String())
	}
	if restored, ok := projectByID(readProjects(t, handler, RolePA, "").Projects, id); !ok || restored.Archived {
		t.Fatalf("restored project should be visible: %+v ok=%v", restored, ok)
	}

	facts, err := h.st.Load(t.Context(), projectsLog)
	if err != nil {
		t.Fatal(err)
	}
	var archivedFacts, restoredFacts int
	for _, f := range facts {
		switch f.Type {
		case store.FactProjectArchived:
			archivedFacts++
		case store.FactProjectRestored:
			restoredFacts++
		}
	}
	if archivedFacts != 1 || restoredFacts != 1 {
		t.Fatalf("archive/restore facts = %d/%d, want 1/1", archivedFacts, restoredFacts)
	}
}

func TestArchiveIsIdempotent(t *testing.T) {
	h := newHarness(t)
	handler := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler()
	created := postTestProject(handler, RolePA, "arch-2", `{"name":"幂等验收"}`)
	id := created.ID
	for i := 0; i < 3; i++ {
		if rec := archiveRequest(t, handler, RolePA, http.MethodPost, "/api/projects/"+id+"/archive", ""); rec.Code != http.StatusOK {
			t.Fatalf("archive #%d = %d", i, rec.Code)
		}
	}
	facts, err := h.st.Load(t.Context(), projectsLog)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range facts {
		if f.Type == store.FactProjectArchived {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("idempotent archive appended %d facts, want 1", n)
	}
}

func TestPurgeDemoArchivesSeedProjectsAndUnits(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	handler := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler()

	// 种子写入的演示空间 / 项目 / 单元（actor=seed）。
	if _, err := h.st.Append(ctx, projectsLog, store.FactWorkspaceCreated, "seed", map[string]any{"id": "w1", "name": "悦府物业"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, projectsLog, store.FactProjectCreated, "seed", map[string]any{"id": "p1", "ws": "w1", "name": "演示项目", "owner": "x"}); err != nil {
		t.Fatal(err)
	}
	if err := h.st.Ensure(ctx, unitsLog); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unitsLog, store.FactUnitCreated, "seed", map[string]any{"id": "demo-pbc", "name": "演示单元", "kind": "pbc", "proj": "p1"}); err != nil {
		t.Fatal(err)
	}
	// 用户自己建的项目不该被清理。
	own := postTestProject(handler, RolePA, "own-1", `{"name":"我的项目"}`)
	if own.Code != http.StatusCreated {
		t.Fatalf("create own: %+v", own)
	}

	// 非 PA 不能清理。
	if rec := archiveRequest(t, handler, RoleBA, http.MethodPost, "/api/demo/purge", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("BA purge = %d", rec.Code)
	}

	rec := archiveRequest(t, handler, RolePA, http.MethodPost, "/api/demo/purge", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("purge = %d %s", rec.Code, rec.Body.String())
	}
	projList := readProjects(t, handler, RolePA, "").Projects
	if _, ok := projectByID(projList, "p1"); ok {
		t.Fatal("seed project must be archived by purge")
	}
	if _, ok := projectByID(projList, own.ID); !ok {
		t.Fatal("user project must survive purge")
	}

	unitFacts, err := h.st.Load(ctx, unitsLog)
	if err != nil {
		t.Fatal(err)
	}
	uv, err := store.ProjectUnits(unitFacts)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := uv.Removed["demo-pbc"]; !ok {
		t.Fatal("seed unit should be removed by purge")
	}

	facts, err := h.st.Load(ctx, projectsLog)
	if err != nil {
		t.Fatal(err)
	}
	purged := false
	for _, f := range facts {
		if f.Type == store.FactDemoPurged {
			purged = true
		}
	}
	if !purged {
		t.Fatal("purge should leave a demo.purged audit fact")
	}
}

func TestCatalogIsConfigurable(t *testing.T) {
	h := newHarness(t)
	handler := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler()

	// 关闭演示候选：空目录。
	t.Setenv("I3_DEMO_CATALOG", "0")
	if got := readProjects(t, handler, RolePA, ""); len(got.Catalog.Projects) != 0 || len(got.Catalog.Spaces) != 0 {
		t.Fatalf("demo catalog disabled should be empty: %+v", got.Catalog)
	}

	// 外部配置文件优先。
	dir := t.TempDir()
	path := filepath.Join(dir, "catalog.json")
	if err := os.WriteFile(path, []byte(`{"projects":[{"id":"x1","name":"外部候选","ws":"空间","owner":"甲","members":2,"note":"来自配置"}],"spaces":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("I3_CATALOG_FILE", path)
	got := readProjects(t, handler, RolePA, "")
	if len(got.Catalog.Projects) != 1 || got.Catalog.Projects[0].Name != "外部候选" {
		t.Fatalf("catalog file not applied: %+v", got.Catalog)
	}
}
