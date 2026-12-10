package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestUnitDefaultGitLabProvisionOnCreateAndManualSync(t *testing.T) {
	var (
		mu          sync.Mutex
		createdRepo bool
		filesByRepo = map[string]map[string]string{}
		commitCount int
	)
	gl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("PRIVATE-TOKEN") != "gl-full-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		esc := r.URL.EscapedPath()
		switch {
		case r.Method == http.MethodGet && esc == "/api/v4/groups/i3-products":
			_, _ = w.Write([]byte(`{"id":7,"full_path":"i3-products"}`))
		case r.Method == http.MethodGet && esc == "/api/v4/projects/i3-products%2Forder-svc":
			if !createdRepo {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"id":101,"name":"订单服务 - order-svc","path":"order-svc","path_with_namespace":"i3-products/order-svc","web_url":"http://gitlab.local/i3-products/order-svc","default_branch":"main"}`))
		case r.Method == http.MethodPost && esc == "/api/v4/projects":
			createdRepo = true
			filesByRepo["i3-products/order-svc"] = map[string]string{"README.md": "init"}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":101,"name":"订单服务 - order-svc","path":"order-svc","path_with_namespace":"i3-products/order-svc","web_url":"http://gitlab.local/i3-products/order-svc","default_branch":"main"}`))
		case r.Method == http.MethodGet && esc == "/api/v4/projects/i3-products%2Forder-svc/repository/tree":
			entries := make([]map[string]string, 0)
			for p := range filesByRepo["i3-products/order-svc"] {
				entries = append(entries, map[string]string{"path": p, "type": "blob"})
			}
			_ = json.NewEncoder(w).Encode(entries)
		case r.Method == http.MethodPost && esc == "/api/v4/projects/i3-products%2Forder-svc/repository/commits":
			var body struct {
				Actions []struct {
					Action  string `json:"action"`
					Path    string `json:"file_path"`
					Content string `json:"content"`
				} `json:"actions"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			repoFiles := filesByRepo["i3-products/order-svc"]
			if repoFiles == nil {
				repoFiles = map[string]string{}
				filesByRepo["i3-products/order-svc"] = repoFiles
			}
			for _, a := range body.Actions {
				_, exists := repoFiles[a.Path]
				if a.Action == "update" && !exists {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"message":"A file with this name doesn't exist"}`))
					return
				}
				if a.Action == "create" && exists {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"message":"A file with this name already exists"}`))
					return
				}
				repoFiles[a.Path] = a.Content
			}
			commitCount++
			_, _ = w.Write([]byte(`{"id":"sha-gl-` + strings.Repeat("a", commitCount) + `"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gl.Close()

	origClient := scmHTTPClient
	scmHTTPClient = gl.Client()
	t.Cleanup(func() { scmHTTPClient = origClient })

	h := newHarness(t)
	h.bff.SetDefaultGitLab(&scm.DefaultGitLab{
		BaseURL:    gl.URL,
		Group:      "i3-products",
		Token:      "gl-full-token",
		Branch:     "main",
		Visibility: "private",
	})

	// 1) 创建无外部仓库的项目，再创建交付单元：应自动在 i3-products 下建仓并完成首次同步。
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-local", "name": "本地项目",
	}); err != nil {
		t.Fatal(err)
	}
	resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": "order-svc", "name": "订单服务", "kind": "pbc", "proj": "p-local",
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("createUnit = %d %v", resp.StatusCode, out)
	}
	repoMap, _ := out["repo"].(map[string]any)
	if repoMap == nil || repoMap["repo"] != "i3-products/order-svc" || repoMap["managed"] != true {
		t.Fatalf("expected auto-provisioned repo in createUnit response, got %+v", out)
	}

	// 2) 写入工程文档与源码草稿，再调手动同步接口：应一起推送到同一个 GitLab 仓库。
	if _, err := h.st.Append(t.Context(), "order-svc", store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.PRD, V: "1.0.1", St: domain.StDraft, MD: "# 订单服务 PRD",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "order-svc", store.FactArtifactDrafted, "DA", domain.Version{
		T: domain.Code, V: "1.0.1", St: domain.StDraft,
		Files: map[string]string{"backend/pom.xml": "<project/>", "frontend/index.html": "<h1>Order</h1>"},
	}); err != nil {
		t.Fatal(err)
	}

	resp, syncOut := h.do(t, http.MethodPost, "/api/units/order-svc/repo/sync", map[string]any{}, RoleDA)
	if resp.StatusCode != http.StatusOK || syncOut["ok"] != true {
		t.Fatalf("syncUnitRepo = %d %+v", resp.StatusCode, syncOut)
	}

	mu.Lock()
	gotFiles := filesByRepo["i3-products/order-svc"]
	mu.Unlock()
	for _, want := range []string{"README.md", "docs/prd.md", "backend/pom.xml", "frontend/index.html"} {
		if gotFiles[want] == "" {
			t.Fatalf("synced GitLab repo missing %q: %+v", want, gotFiles)
		}
	}

	// 3) GET /api/units/{id}/repo 返回托管信息与最近同步回执。
	resp, info := h.do(t, http.MethodGet, "/api/units/order-svc/repo", nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unitRepo = %d %+v", resp.StatusCode, info)
	}
	if lastSync, _ := info["lastSync"].(map[string]any); lastSync == nil || lastSync["repo"] != "i3-products/order-svc" {
		t.Fatalf("expected lastSync in GET /api/units/order-svc/repo, got %+v", info)
	}
}
