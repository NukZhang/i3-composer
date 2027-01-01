package bff

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProvisionUnitDefaultGitLabDetachesCallerCancel(t *testing.T) {
	type traceKey struct{}

	var (
		mu             sync.Mutex
		createdByUnit  = map[string]bool{}
		commitCount    int
		sawTraceValues []any
		sawDeadlines   []bool
		sawCtxErrs     []error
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
		case r.Method == http.MethodGet && strings.HasPrefix(esc, "/api/v4/projects/i3-products%2F") && !strings.Contains(esc, "/repository/"):
			slug := strings.TrimPrefix(esc, "/api/v4/projects/i3-products%2F")
			if !createdByUnit[slug] {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"id":101,"name":"` + slug + `","path":"` + slug + `","path_with_namespace":"i3-products/` + slug + `","web_url":"http://gitlab.local/i3-products/` + slug + `","default_branch":"main"}`))
		case r.Method == http.MethodPost && esc == "/api/v4/projects":
			var body struct {
				Path string `json:"path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			createdByUnit[body.Path] = true
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":101,"name":"` + body.Path + `","path":"` + body.Path + `","path_with_namespace":"i3-products/` + body.Path + `","web_url":"http://gitlab.local/i3-products/` + body.Path + `","default_branch":"main"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(esc, "/repository/tree"):
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodPost && strings.HasSuffix(esc, "/repository/commits"):
			commitCount++
			_, _ = w.Write([]byte(`{"id":"sha-detached-` + strings.Repeat("b", commitCount) + `"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gl.Close()

	// 准备两次建仓场景：1) 请求在远端建仓进行中取消；2) 请求在进入建仓前已取消。
	var (
		cancelMu    sync.Mutex
		activeAbort context.CancelFunc
	)
	baseTransport := gl.Client().Transport
	origClient := scmHTTPClient
	scmHTTPClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cancelMu.Lock()
			abort := activeAbort
			activeAbort = nil
			cancelMu.Unlock()
			// 在第一次远端 GitLab 调用触发时主动取消上游请求上下文，模拟浏览器导航/刷新中断。
			if abort != nil {
				abort()
			}
			_, hasDeadline := req.Context().Deadline()
			mu.Lock()
			sawTraceValues = append(sawTraceValues, req.Context().Value(traceKey{}))
			sawDeadlines = append(sawDeadlines, hasDeadline)
			sawCtxErrs = append(sawCtxErrs, req.Context().Err())
			mu.Unlock()
			return baseTransport.RoundTrip(req)
		}),
	}
	t.Cleanup(func() { scmHTTPClient = origClient })

	h := newHarness(t)
	h.bff.SetDefaultGitLab(&scm.DefaultGitLab{
		BaseURL:    gl.URL,
		Group:      "i3-products",
		Token:      "gl-full-token",
		Branch:     "main",
		Visibility: "private",
	})

	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-ctx", "name": "上下文脱离验证项目",
	}); err != nil {
		t.Fatal(err)
	}

	// 场景 1：远端 GitLab 建仓途中取消上游 ctx，建仓与首提交仍应完整成功。
	unit1 := store.Unit{ID: "ctx-mid-cancel", Name: "途中取消单元", Kind: "pbc", Proj: "p-ctx"}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", unit1); err != nil {
		t.Fatal(err)
	}
	callerCtx1, cancel1 := context.WithCancel(context.WithValue(t.Context(), traceKey{}, "trace-mid-cancel"))
	defer cancel1()
	cancelMu.Lock()
	activeAbort = cancel1
	cancelMu.Unlock()

	res1, err := h.bff.provisionUnitDefaultGitLab(callerCtx1, unit1, "PA")
	if err != nil {
		t.Fatalf("expected provisioning to survive mid-flight caller cancel, got err: %v", err)
	}
	if callerCtx1.Err() != context.Canceled {
		t.Fatalf("expected callerCtx1 to be canceled during test, got %v", callerCtx1.Err())
	}
	if res1 == nil || !res1.OK || res1.Repo == nil || res1.Repo.Repo != "i3-products/ctx-mid-cancel" {
		t.Fatalf("unexpected sync result after mid-flight caller cancel: %+v", res1)
	}

	// 场景 2：进入 provisionUnitDefaultGitLab 前上游 ctx 已取消，也应完成建仓与首提交。
	unit2 := store.Unit{ID: "ctx-pre-cancel", Name: "预先取消单元", Kind: "pbc", Proj: "p-ctx"}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", unit2); err != nil {
		t.Fatal(err)
	}
	callerCtx2, cancel2 := context.WithCancel(context.WithValue(t.Context(), traceKey{}, "trace-pre-cancel"))
	cancel2()

	res2, err := h.bff.provisionUnitDefaultGitLab(callerCtx2, unit2, "PA")
	if err != nil {
		t.Fatalf("expected provisioning to survive already-canceled caller ctx, got err: %v", err)
	}
	if res2 == nil || !res2.OK || res2.Repo == nil || res2.Repo.Repo != "i3-products/ctx-pre-cancel" {
		t.Fatalf("unexpected sync result with pre-canceled caller ctx: %+v", res2)
	}

	// 验证单元账本与登记表均已落账（不受上游取消影响）。
	for _, uid := range []string{"ctx-mid-cancel", "ctx-pre-cancel"} {
		u, err := h.bff.registeredUnit(t.Context(), uid)
		if err != nil {
			t.Fatalf("registeredUnit(%s): %v", uid, err)
		}
		if u.Repo == nil || u.Repo.Repo != "i3-products/"+uid || !u.Repo.Managed {
			t.Fatalf("expected persisted managed repo binding for %s, got %+v", uid, u.Repo)
		}
		facts, err := h.st.Load(t.Context(), uid)
		if err != nil {
			t.Fatalf("load facts(%s): %v", uid, err)
		}
		view, err := store.Project(uid, facts)
		if err != nil {
			t.Fatalf("project(%s): %v", uid, err)
		}
		if view.LastRepoSync == nil || view.LastRepoSync.Repo != "i3-products/"+uid {
			t.Fatalf("expected persisted FactRepoCommitted for %s, got %+v", uid, view.LastRepoSync)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if commitCount != 2 {
		t.Fatalf("expected 2 initial GitLab commits, got %d", commitCount)
	}
	if len(sawCtxErrs) == 0 {
		t.Fatal("expected GitLab HTTP calls to be observed")
	}
	for i, ctxErr := range sawCtxErrs {
		if ctxErr != nil {
			t.Fatalf("GitLab request #%d saw canceled/errored context: %v", i, ctxErr)
		}
		if !sawDeadlines[i] {
			t.Fatalf("GitLab request #%d expected independent timeout deadline", i)
		}
		if sawTraceValues[i] != "trace-mid-cancel" && sawTraceValues[i] != "trace-pre-cancel" {
			t.Fatalf("GitLab request #%d lost caller context value: %v", i, sawTraceValues[i])
		}
	}
}

func TestProvisionUnitDefaultGitLabRespectsTimeout(t *testing.T) {
	release := make(chan struct{})
	gl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer gl.Close()
	defer close(release)

	origClient := scmHTTPClient
	scmHTTPClient = gl.Client()
	t.Cleanup(func() { scmHTTPClient = origClient })

	origTimeout := unitDefaultGitLabProvisionTimeout
	unitDefaultGitLabProvisionTimeout = 80 * time.Millisecond
	t.Cleanup(func() { unitDefaultGitLabProvisionTimeout = origTimeout })

	h := newHarness(t)
	h.bff.SetDefaultGitLab(&scm.DefaultGitLab{
		BaseURL:    gl.URL,
		Group:      "i3-products",
		Token:      "gl-full-token",
		Branch:     "main",
		Visibility: "private",
	})

	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-timeout", "name": "超时验证项目",
	}); err != nil {
		t.Fatal(err)
	}
	unit := store.Unit{ID: "ctx-timeout-svc", Name: "超时单元", Kind: "pbc", Proj: "p-timeout"}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", unit); err != nil {
		t.Fatal(err)
	}

	callerCtx, cancelCaller := context.WithCancel(t.Context())
	cancelCaller()

	start := time.Now()
	res, err := h.bff.provisionUnitDefaultGitLab(callerCtx, unit, "PA")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected timeout error from stalled GitLab server, got res=%+v", res)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("expected provisioning timeout to fire promptly, took %v", elapsed)
	}
}

func TestUnitRepoFilesStructuredADFallbackGzipAndAutoSync(t *testing.T) {
	var (
		mu          sync.Mutex
		filesByRepo = map[string]map[string]string{}
		commitCount int
	)
	gl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("PRIVATE-TOKEN") != "gl-sync-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		esc := r.URL.EscapedPath()
		switch {
		case r.Method == http.MethodGet && esc == "/api/v4/groups/i3-products":
			_, _ = w.Write([]byte(`{"id":9,"full_path":"i3-products"}`))
		case r.Method == http.MethodGet && esc == "/api/v4/projects/i3-products%2Fiot-svc":
			if filesByRepo["i3-products/iot-svc"] == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"id":202,"name":"物联接入域","path":"iot-svc","path_with_namespace":"i3-products/iot-svc","web_url":"http://gitlab.local/i3-products/iot-svc","default_branch":"main"}`))
		case r.Method == http.MethodPost && esc == "/api/v4/projects":
			filesByRepo["i3-products/iot-svc"] = map[string]string{"README.md": "init"}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":202,"name":"物联接入域","path":"iot-svc","path_with_namespace":"i3-products/iot-svc","web_url":"http://gitlab.local/i3-products/iot-svc","default_branch":"main"}`))
		case r.Method == http.MethodGet && esc == "/api/v4/projects/i3-products%2Fiot-svc/repository/tree":
			entries := make([]map[string]string, 0)
			for p := range filesByRepo["i3-products/iot-svc"] {
				entries = append(entries, map[string]string{"path": p, "type": "blob"})
			}
			_ = json.NewEncoder(w).Encode(entries)
		case r.Method == http.MethodPost && esc == "/api/v4/projects/i3-products%2Fiot-svc/repository/commits":
			var body struct {
				Actions []struct {
					Action  string `json:"action"`
					Path    string `json:"file_path"`
					Content string `json:"content"`
				} `json:"actions"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			repoFiles := filesByRepo["i3-products/iot-svc"]
			for _, a := range body.Actions {
				repoFiles[a.Path] = a.Content
			}
			commitCount++
			_, _ = w.Write([]byte(`{"id":"sha-sync-` + strings.Repeat("b", commitCount) + `"}`))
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
		Token:      "gl-sync-token",
		Branch:     "main",
		Visibility: "private",
	})
	type syncEvent struct {
		unitID string
		synced bool
		err    error
	}
	syncDone := make(chan syncEvent, 4)
	origHook := onDefaultGitLabDocSyncDone
	onDefaultGitLabDocSyncDone = func(unitID, _ string, synced bool, err error) {
		syncDone <- syncEvent{unitID: unitID, synced: synced, err: err}
	}
	t.Cleanup(func() { onDefaultGitLabDocSyncDone = origHook })

	// 1) 创建项目、宏观 AD 运行快照、交付单元及结构化详细 AD（存量 MD 为空）。
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]any{
		"id": "p-iot", "name": "智慧园区平台",
	}); err != nil {
		t.Fatal(err)
	}
	macroContract := domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		StageScope:    domain.ADStageScopeMacroSkeleton,
		PBCs:          []domain.ADPBC{{ID: "PBC-001", Name: "物联接入域", Responsibility: "设备接入与遥测"}},
	}
	if _, err := h.st.Append(t.Context(), store.ADDesignLedger, store.FactADDesignRunStarted, "PA", domain.ADDesignRun{
		RunID: "adrun-macro-iot", ProjectID: "p-iot", Scope: domain.ADDesignScopeSystem,
		Mode: domain.ADDesignModeMacro, BRDVersion: "v1.0", Model: "claude-sonnet",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), store.ADDesignLedger, store.FactADDesignStageFinished, "x-architect", domain.ADDesignStageFact{
		RunID: "adrun-macro-iot", ProjectID: "p-iot", Stage: domain.ADDesignStageB, Design: &macroContract,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), store.ADDesignLedger, store.FactADDesignRunFinished, "x-architect", domain.ADDesignRunResult{
		RunID: "adrun-macro-iot", ProjectID: "p-iot", State: domain.ADDesignStateDone, Stage: domain.ADDesignStageB,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "iot-svc", Name: "物联接入域", Code: "PBC-IOT", Kind: "pbc", Proj: "p-iot",
	}); err != nil {
		t.Fatal(err)
	}
	detailContract := &domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		StageScope:    domain.ADStageScopePBCDetail,
		PBCs:          macroContract.PBCs,
		Tables: []domain.ADTable{{
			ID: "TBL-001", PBCID: "PBC-001", Name: "iot_telemetry_rule",
			Columns: []domain.ADColumn{{Name: "id", Type: "BIGINT", PrimaryKey: true}},
		}},
		APIs: []domain.ADAPI{{
			ID: "API-001", ProviderPBCID: "PBC-001", Direction: "north_south", Name: "上报遥测", Method: "POST", Path: "/api/iot/telemetry",
		}},
	}
	if _, err := h.st.Append(t.Context(), "iot-svc", store.FactArtifactDrafted, "x-architect", domain.Version{
		T: domain.AD, V: "1.0.2", St: domain.StDraft, By: "x-architect", MD: "", Structured: detailContract,
	}); err != nil {
		t.Fatal(err)
	}

	// 2) 验证 GET /api/units/iot-svc/repo/files（含 Accept-Encoding: gzip）返回 docs/ad.md、docs/ad-contract.json、docs/project-ad.md。
	req, err := http.NewRequest(http.MethodGet, h.srv.URL+"/api/units/iot-svc/repo/files", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	NewSessions([]byte("test-key")).Issue(rec, RoleBA)
	for _, ck := range rec.Result().Cookies() {
		req.AddCookie(ck)
	}
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	rawResp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer rawResp.Body.Close()
	if rawResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /repo/files status = %d", rawResp.StatusCode)
	}
	if rawResp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip response for /repo/files, got %q", rawResp.Header.Get("Content-Encoding"))
	}
	gzr, err := gzip.NewReader(rawResp.Body)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, err := io.ReadAll(gzr)
	_ = gzr.Close()
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(bodyBytes, &out); err != nil {
		t.Fatal(err)
	}
	repoFiles, _ := out["repoFiles"].(map[string]any)
	fileMeta, _ := out["fileMeta"].(map[string]any)
	for _, want := range []string{"docs/ad.md", "docs/ad-contract.json", "docs/project-ad.md", "README.md"} {
		if s, _ := repoFiles[want].(string); strings.TrimSpace(s) == "" {
			t.Fatalf("missing repoFiles[%q] in /repo/files response", want)
		}
	}
	if meta, _ := fileMeta["docs/ad-contract.json"].(map[string]any); meta == nil || meta["target"] != "plan/ad" {
		t.Fatalf("unexpected fileMeta[docs/ad-contract.json] = %+v", meta)
	}
	if meta, _ := fileMeta["docs/project-ad.md"].(map[string]any); meta == nil || meta["target"] != "ad-overview" {
		t.Fatalf("unexpected fileMeta[docs/project-ad.md] = %+v", meta)
	}

	// 3) 验证 GET /api/artifacts/versions?pbc=iot-svc&artifact=ad&v=1.0.2 返回非空 words 且 md 与 docs/ad.md 逐字节一致。
	vResp, vOut := h.do(t, http.MethodGet, "/api/artifacts/versions?pbc=iot-svc&artifact=ad&v=1.0.2", nil, RoleBA)
	if vResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/artifacts/versions = %d %+v", vResp.StatusCode, vOut)
	}
	versions, _ := vOut["versions"].([]any)
	if len(versions) != 1 {
		t.Fatalf("expected 1 version row, got %+v", versions)
	}
	vRow, _ := versions[0].(map[string]any)
	if gotMD, _ := vRow["md"].(string); gotMD != repoFiles["docs/ad.md"] {
		t.Fatalf("artifactVersions md should match repoFiles[docs/ad.md] byte-for-byte (len %d vs %d)", len(gotMD), len(repoFiles["docs/ad.md"].(string)))
	}
	if words, _ := vRow["words"].(float64); words <= 0 {
		t.Fatalf("expected positive words count for structured AD, got %v", words)
	}

	// 4) 触发默认托管 GitLab 自动同步：应自动建仓并写入 docs/ad.md、docs/ad-contract.json、docs/project-ad.md。
	h.bff.TriggerDefaultGitLabDocSync("iot-svc", "x-architect", "docs(ad): test sync")
	select {
	case ev := <-syncDone:
		if !ev.synced || ev.err != nil {
			t.Fatalf("expected synced=true err=nil, got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for TriggerDefaultGitLabDocSync")
	}
	mu.Lock()
	synced := filesByRepo["i3-products/iot-svc"]
	commitsAfterLocal := commitCount
	mu.Unlock()
	for _, want := range []string{"docs/ad.md", "docs/ad-contract.json", "docs/project-ad.md"} {
		if strings.TrimSpace(synced[want]) == "" {
			t.Fatalf("auto-synced GitLab repo missing %q", want)
		}
	}

	// 5) 绑定外部项目仓库后，严禁自动直推：TriggerDefaultGitLabDocSync 必须静默跳过，不产生新的提交。
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectRepoBound, "PA", map[string]any{
		"id":   "p-iot",
		"repo": store.RepoBinding{Provider: "github", Repo: "org/external-iot", Branch: "main"},
	}); err != nil {
		t.Fatal(err)
	}
	h.bff.TriggerDefaultGitLabDocSync("iot-svc", "PA", "should-skip-external")
	select {
	case ev := <-syncDone:
		if ev.synced {
			t.Fatalf("TriggerDefaultGitLabDocSync must skip when project has external repo bound: %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for skipped sync hook")
	}
	mu.Lock()
	if commitCount != commitsAfterLocal {
		t.Fatalf("external bound project must not trigger auto-sync commits (%d -> %d)", commitsAfterLocal, commitCount)
	}
	mu.Unlock()
}
