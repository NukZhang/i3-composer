package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
)

func TestProjectRepoBindTestAndCommit(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	handler := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler()

	// 假 GitLab：读取项目与提交。
	var committedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "glpat" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/group/proj":
			_, _ = w.Write([]byte(`{"id":1,"path_with_namespace":"group/proj","default_branch":"main"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/group/proj/repository/branches/main":
			_, _ = w.Write([]byte(`{"commit":{"id":"initial-sha"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/group/proj/repository/tree":
			_, _ = w.Write([]byte(`[{"path":"README.md","type":"blob"}]`))
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/projects/group/proj/repository/commits"):
			var body struct {
				Actions []struct {
					Path string `json:"file_path"`
				} `json:"actions"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body.Actions) > 0 {
				committedPath = body.Actions[0].Path
			}
			_, _ = w.Write([]byte(`{"id":"sha-123"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	old := scmHTTPClient
	scmHTTPClient = srv.Client()
	defer func() { scmHTTPClient = old }()

	// 先建一把 GitLab 凭据。
	rec := archiveRequest(t, handler, RoleSA, http.MethodPost, "/api/integrations/git-credentials",
		`{"provider":"gitlab","baseUrl":"`+srv.URL+`","token":"glpat"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("credential = %d %s", rec.Code, rec.Body.String())
	}
	var cred credentialResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &cred)

	// 新建项目时直接绑定仓库。
	body := `{"name":"绑定仓库项目","repo":{"provider":"gitlab","repo":"group/proj","branch":"main","subdir":"svc","credentialId":"` + cred.ID + `"}}`
	created := postTestProject(handler, RolePA, "repo-bind-1", body)
	if created.Code != http.StatusCreated {
		t.Fatalf("create with repo = %d %+v", created.Code, created)
	}
	pv := readProjects(t, handler, RolePA, "")
	var repo *struct {
		Provider     string `json:"provider"`
		Repo         string `json:"repo"`
		Branch       string `json:"branch"`
		Subdir       string `json:"subdir"`
		CredentialID string `json:"credentialId"`
	}
	for _, p := range pv.Projects {
		if p.ID == created.ID {
			raw, _ := json.Marshal(p.Repo)
			_ = json.Unmarshal(raw, &repo)
		}
	}
	if repo == nil || repo.Repo != "group/proj" || repo.Branch != "main" || repo.Subdir != "svc" {
		t.Fatalf("bound repo missing: %+v", repo)
	}

	// 绑定需要签名会话。
	if rec := archiveRequest(t, handler, "", http.MethodPost, "/api/projects/"+created.ID+"/repo",
		`{"provider":"gitlab","repo":"x/y","credentialId":"`+cred.ID+`"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("匿名绑定 = %d", rec.Code)
	}

	// 连通性测试。
	rec = archiveRequest(t, handler, RolePA, http.MethodPost, "/api/projects/"+created.ID+"/repo/test", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("repo test = %d %s", rec.Code, rec.Body.String())
	}

	// 提交一组文件，子目录要拼到路径前。
	rec = archiveRequest(t, handler, RolePA, http.MethodPost, "/api/projects/"+created.ID+"/repo/commit",
		`{"message":"提交生成代码","files":{"main.go":"package main"}}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"commit":"sha-123"`) {
		t.Fatalf("commit = %d %s", rec.Code, rec.Body.String())
	}
	if committedPath != "svc/main.go" {
		t.Fatalf("committed path = %q, want svc/main.go", committedPath)
	}

	// 解绑。
	rec = archiveRequest(t, handler, RolePA, http.MethodDelete, "/api/projects/"+created.ID+"/repo", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unbind = %d", rec.Code)
	}
	pv = readProjects(t, handler, RolePA, "")
	for _, p := range pv.Projects {
		if p.ID == created.ID && p.Repo != nil {
			t.Fatalf("repo should be unbound: %+v", p.Repo)
		}
	}
}

func TestBindRepoValidatesCredential(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	handler := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler()
	created := postTestProject(handler, RolePA, "repo-bind-2", `{"name":"无凭据项目"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %+v", created)
	}
	// 不存在的凭据。
	if rec := archiveRequest(t, handler, RolePA, http.MethodPost, "/api/projects/"+created.ID+"/repo",
		`{"provider":"github","repo":"o/r","credentialId":"missing"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing credential = %d %s", rec.Code, rec.Body.String())
	}
	// 提供方不一致。
	rec := archiveRequest(t, handler, RoleSA, http.MethodPost, "/api/integrations/git-credentials",
		`{"provider":"github","token":"ghp"}`)
	var cred credentialResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &cred)
	if rec := archiveRequest(t, handler, RolePA, http.MethodPost, "/api/projects/"+created.ID+"/repo",
		`{"provider":"gitlab","repo":"g/p","credentialId":"`+cred.ID+`"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("provider mismatch = %d %s", rec.Code, rec.Body.String())
	}
}
