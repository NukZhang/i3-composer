package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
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

func TestUnitRepoFilesReturnsEngineeringDocsWithoutSource(t *testing.T) {
	h := newHarness(t)
	blobStore := artifacts.New(t.TempDir())
	h.bff.Pipe = &pipeline.Pipeline{Store: blobStore}

	// 1) 创建项目、项目 BRD 与交付单元。
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-docs", "name": "投资监管平台",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactBRDSaved, "BA", map[string]any{
		"proj": "p-docs", "v": "1.0.1", "text": "# 投资监管平台 BRD\n\n业务目标与边界。", "at": "12-10 10:00",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "invest-svc", Name: "投资监测服务", Kind: "pbc", Proj: "p-docs",
	}); err != nil {
		t.Fatal(err)
	}

	// 2) 写入 PRD/AD/AT/Backlog/Proto 文档、上传 HTML 原型原件，以及业务源码文件。
	for _, draft := range []domain.Version{
		{T: domain.PRD, V: "1.0.1", St: domain.StDraft, MD: "# 投资监测 PRD"},
		{T: domain.AD, V: "1.0.1", St: domain.StDraft, MD: "# 投资监测 AD 架构"},
		{T: domain.AT, V: "1.0.1", St: domain.StDraft, MD: "# 投资监测 AT 验收"},
		{T: domain.Backlog, V: "1.0.1", St: domain.StDraft, MD: "# 投资监测 Backlog"},
		{T: domain.Proto, V: "1.0.1", St: domain.StDraft, MD: "# 投资监测原型说明"},
	} {
		if _, err := h.st.Append(t.Context(), "invest-svc", store.FactArtifactDrafted, "BA", draft); err != nil {
			t.Fatal(err)
		}
	}
	protoHTML := []byte("<!doctype html><html><body><h1>投资监管看板</h1></body></html>")
	protoDigest, protoSize, err := blobStore.Put(protoHTML)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "invest-svc", store.FactPrototypeImported, "PA", store.PrototypeImport{
		ProjectID: "p-docs",
		FileName:  "prototype.html",
		MediaType: "text/html",
		Size:      protoSize,
		Digest:    protoDigest,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "invest-svc", store.FactArtifactDrafted, "DA", domain.Version{
		T: domain.Code, V: "1.0.1", St: domain.StDraft,
		Files: map[string]string{
			"backend/pom.xml":     "<project/>",
			"frontend/index.html": "<h1>App</h1>",
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 3) GET /api/units/{id}/repo/files 返回 README.md、docs/*、prototype/* 且不含源码文件。
	resp, out := h.do(t, http.MethodGet, "/api/units/invest-svc/repo/files", nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/units/invest-svc/repo/files = %d %+v", resp.StatusCode, out)
	}
	if out["unit"] != "invest-svc" {
		t.Fatalf("unexpected unit: %+v", out["unit"])
	}
	repoFiles, _ := out["repoFiles"].(map[string]any)
	if repoFiles == nil {
		t.Fatalf("missing repoFiles in response: %+v", out)
	}
	wantDocs := map[string]string{
		"README.md":                "投资监测服务",
		"docs/brd.md":              "投资监管平台 BRD",
		"docs/prd.md":              "投资监测 PRD",
		"docs/ad.md":               "投资监测 AD 架构",
		"docs/at.md":               "投资监测 AT 验收",
		"docs/backlog.md":          "投资监测 Backlog",
		"prototype/proto.md":       "投资监测原型说明",
		"prototype/prototype.html": "投资监管看板",
	}
	for p, substr := range wantDocs {
		got, _ := repoFiles[p].(string)
		if !strings.Contains(got, substr) {
			t.Fatalf("repoFiles[%q] = %q, want substring %q", p, got, substr)
		}
	}
	for _, codePath := range []string{"backend/pom.xml", "frontend/index.html"} {
		if _, exists := repoFiles[codePath]; exists {
			t.Fatalf("repoFiles should not duplicate source file %q", codePath)
		}
	}

	fileMeta, _ := out["fileMeta"].(map[string]any)
	wantTargets := map[string]string{
		"docs/brd.md":              "brd",
		"docs/prd.md":              "plan/prd",
		"docs/ad.md":               "plan/ad",
		"docs/at.md":               "plan/at",
		"docs/backlog.md":          "build/backlog",
		"prototype/prototype.html": "proto",
	}
	for p, wantTarget := range wantTargets {
		meta, _ := fileMeta[p].(map[string]any)
		if meta == nil || meta["target"] != wantTarget {
			t.Fatalf("fileMeta[%q] = %+v, want target %q", p, meta, wantTarget)
		}
	}

	// 4) 若源码已自定义 README.md，则 /repo/files 不再重复返回 README.md，避免覆盖源码编辑态。
	if _, err := h.st.Append(t.Context(), "invest-svc", store.FactArtifactDrafted, "DA", domain.Version{
		T: domain.Code, V: "1.0.2", St: domain.StDraft,
		Files: map[string]string{
			"README.md":           "# 自定义源码 README",
			"backend/pom.xml":     "<project/>",
			"frontend/index.html": "<h1>App</h1>",
		},
	}); err != nil {
		t.Fatal(err)
	}
	resp, out2 := h.do(t, http.MethodGet, "/api/units/invest-svc/repo/files", nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/units/invest-svc/repo/files (custom README) = %d %+v", resp.StatusCode, out2)
	}
	repoFiles2, _ := out2["repoFiles"].(map[string]any)
	if _, exists := repoFiles2["README.md"]; exists {
		t.Fatalf("expected README.md omitted from repoFiles when present in code.Files, got %+v", repoFiles2["README.md"])
	}
	if _, exists := repoFiles2["docs/ad.md"]; !exists {
		t.Fatalf("expected docs/ad.md still present in repoFiles")
	}

	// 5) 不存在的单元应返回 404。
	resp404, _ := h.do(t, http.MethodGet, "/api/units/missing-unit/repo/files", nil, RoleBA)
	if resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for missing unit, got %d", resp404.StatusCode)
	}
}

func TestUnitRepoFilesIncludesItemSpecsAndMeta(t *testing.T) {
	h := newHarness(t)

	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-spec", "name": "国资监管平台",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "spec-svc", Name: "监管填报服务", Kind: "pbc", Proj: "p-spec",
	}); err != nil {
		t.Fatal(err)
	}
	md := strings.Join([]string{
		"# 监管填报服务 · Backlog",
		"## US-01 投资六表元数据建模 [8pt] @BA",
		"- 验收口径：当初始化表结构时，则幂等建表。",
		"- [ ] T-011 尚未启动子任务 [2pt] @DA",
	}, "\n")
	if resp, out := h.do(t, http.MethodPost, "/api/backlog/import?pbc=spec-svc", map[string]any{
		"file": "backlog.md", "text": md, "syncProjection": true,
	}, RoleBA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("导入 backlog 失败：%d %+v", resp.StatusCode, out)
	}

	notes := []store.ItemNote{
		{
			ID: "US-01", Kind: "ai", Action: "ai_specify", Stage: "specify",
			Text: "## 1. 业务目标\n支持投资六表建模。", Questions: []string{"是否允许持股比例小于 100%？"},
			Model: "deepseek-v4.1-flash", Tokens: 210, Ms: 890, By: "deepseek-v4.1-flash",
		},
		{
			ID: "US-01", Kind: "user", Action: "clarify_answer", Stage: "clarify",
			Text: "允许小于 100% 并给出提醒。", By: "BA",
		},
		{
			ID: "US-01", Kind: "ai", Action: "ai_plan", Stage: "plan",
			Text: "## 1. 技术方案\nSpring Boot 3 + JDBC 落库。",
			Model: "deepseek-v4.1-flash", Tokens: 330, Ms: 1120, By: "deepseek-v4.1-flash",
		},
		{
			ID: "US-01", Kind: "ai", Action: "ai_review", Stage: "review",
			Text: "## 1. 评审结论\n结论：通过。",
			Model: "deepseek-v4.1-flash", Tokens: 280, Ms: 940, By: "deepseek-v4.1-flash",
		},
	}
	for _, n := range notes {
		if _, err := h.st.Append(t.Context(), "spec-svc", store.FactItemNote, n.By, n); err != nil {
			t.Fatal(err)
		}
	}

	resp, out := h.do(t, http.MethodGet, "/api/units/spec-svc/repo/files", nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/units/spec-svc/repo/files = %d %+v", resp.StatusCode, out)
	}
	repoFiles, _ := out["repoFiles"].(map[string]any)
	fileMeta, _ := out["fileMeta"].(map[string]any)
	if repoFiles == nil || fileMeta == nil {
		t.Fatalf("missing repoFiles or fileMeta: %+v", out)
	}

	for _, p := range []string{
		"specs/US-01/spec.md",
		"specs/US-01/clarify.md",
		"specs/US-01/plan.md",
		"specs/US-01/review.md",
		"specs/US-01/audit.md",
	} {
		content, _ := repoFiles[p].(string)
		if content == "" {
			t.Fatalf("expected non-empty repoFiles[%q]", p)
		}
		meta, _ := fileMeta[p].(map[string]any)
		if meta == nil || meta["kind"] != "spec" || meta["target"] != "item/US-01" || meta["label"] != "Spec · US-01" {
			t.Fatalf("unexpected fileMeta[%q] = %+v", p, meta)
		}
	}
	if _, exists := repoFiles["specs/T-011/audit.md"]; exists {
		t.Fatal("untouched task T-011 must not appear in repoFiles")
	}
	readme, _ := repoFiles["README.md"].(string)
	if !strings.Contains(readme, "`specs/US-01/`") {
		t.Fatalf("README.md should index specs/US-01/, got:\n%s", readme)
	}
}
