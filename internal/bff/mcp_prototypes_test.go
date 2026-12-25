package bff

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/mcp"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

func makeSamplePNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 47, G: 107, B: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMCPPrototypeEndToEndDeliveryRenderAndADSemanticDrift(t *testing.T) {
	h := newHarness(t)
	h.bff.PublicURL = "https://i3.example.com"
	h.bff.Pipe = &pipeline.Pipeline{Store: artifacts.New(t.TempDir())}

	seedProjects(t, h, "p-proto")
	seedMCPUnit(t, h, "p-proto", "pbc-energy", "能碳管理域", "PBC-03", "pbc")
	seedMCPUnit(t, h, "p-proto", "pbc-device", "设备与物联域", "PBC-01", "pbc")

	tokenID, token := issuePlatformMCPToken(t, h, "原型验收令牌")
	c := mcpClient{t: t, h: h, token: token}

	// 1. 初始 list_prototypes 应为空，且只读不更新偏好。
	_, out := c.call(mcp.ToolListPrototypes, map[string]any{"project": "MCP 验收 p-proto", "unit": "能碳管理域"})
	raw, isErr := toolText(t, out)
	if isErr {
		t.Fatalf("list_prototypes 失败：%s", raw)
	}
	var emptyList mcp.PrototypeListResult
	if err := json.Unmarshal([]byte(raw), &emptyList); err != nil {
		t.Fatal(err)
	}
	if emptyList.Total != 0 || emptyList.ProtoPageURL != "https://i3.example.com/?view=proto&project=p-proto&unit=pbc-energy" {
		t.Fatalf("空原型列表结果异常：%+v", emptyList)
	}

	// 2. submit_prototype 提交真实 HTML 原型（默认 deliver=true）。
	htmlV1 := `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>p6-1 计量管理</title></head>` +
		`<body><h1>计量管理</h1><table><thead><tr><th>计量点</th><th>能源品种</th><th>本期读数</th></tr></thead></table>` +
		`<button>新增计量点</button><button>异常与补录</button></body></html>`
	_, out = c.call(mcp.ToolSubmitPrototype, map[string]any{
		"project":        "MCP 验收 p-proto",
		"unit":           "能碳管理域",
		"fileName":       "p6-1.html",
		"title":          "计量管理",
		"html":           htmlV1,
		"summary":        "首次导入能碳计量管理交互原型",
		"idempotencyKey": "wb-p6-1-v1",
	})
	raw, isErr = toolText(t, out)
	if isErr {
		t.Fatalf("submit_prototype 失败：%s", raw)
	}
	var r1 mcp.PrototypeSubmitResult
	if err := json.Unmarshal([]byte(raw), &r1); err != nil {
		t.Fatal(err)
	}
	if !r1.Delivered || r1.Version != "1.0.1" || r1.Idempotent || r1.Source != domain.SourceWorkBuddy {
		t.Fatalf("首次交付 HTML 原型回执不对：%+v", r1)
	}
	if r1.ProtoPageURL != "https://i3.example.com/?view=proto&project=p-proto&unit=pbc-energy" {
		t.Fatalf("protoPageUrl 不对：%q", r1.ProtoPageURL)
	}
	if r1.DetailADPageURL != "https://i3.example.com/?view=plan&project=p-proto&unit=pbc-energy&artifact=ad" {
		t.Fatalf("detailAdPageUrl 不对：%q", r1.DetailADPageURL)
	}
	if r1.NextStep == "" || !strings.Contains(r1.Message, "能碳管理域") {
		t.Fatalf("回执缺少 nextStep 或单元名：%+v", r1)
	}

	// 3. 验证 PrototypeView 原生渲染接口（原件读与交互预览读均 200 且含原 HTML 内容）。
	mux := h.bff.Handler()
	roleResp, _ := h.do(t, http.MethodPost, "/api/role", map[string]string{"role": string(RolePA)}, "")
	req := httptest.NewRequest(http.MethodGet, "/api/prototype-imports/"+strconv.Itoa(r1.Seq)+"/native?pbc=pbc-energy", nil)
	for _, ck := range roleResp.Cookies() {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "计量管理") {
		t.Fatalf("PrototypeView 交互预览读取失败：status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 4. 验证 PBC 详细 AD 原型语义提取与 pbcDesign 状态立即识别到 MCP 原型（不再显示未上传）。
	uv, err := h.bff.loadCurrent(t.Context(), "pbc-energy")
	if err != nil {
		t.Fatal(err)
	}
	u := store.Unit{ID: "pbc-energy", Name: "能碳管理域", Code: "PBC-03", Kind: "pbc", Proj: "p-proto"}
	snap, err := h.bff.collectPBCUpstreamSnapshot(t.Context(), "p-proto", u, uv, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if snap.ProtoVersion != "1.0.1" || snap.ProtoDigest == "" {
		t.Fatalf("collectPBCUpstreamSnapshot 未识别 MCP 交付原型：ver=%q digest=%q", snap.ProtoVersion, snap.ProtoDigest)
	}
	if !strings.Contains(snap.ProtoSummary, "计量管理") || !strings.Contains(snap.ProtoSummary, "新增计量点") {
		t.Fatalf("extractPrototypeSummary 未提取出 HTML 原型语义：%s", snap.ProtoSummary)
	}

	// 写一版记录了 proto 1.0.1 的详细 AD 草稿，然后通过 MCP 提交新版 HTML 原型 → 必须触发 protoStale=true。
	detailAD := domain.ADContract{
		StageScope: domain.ADStageScopePBCDetail,
		SourceVersions: &domain.ADSourceVersions{
			Proto:       snap.ProtoVersion,
			ProtoDigest: snap.ProtoDigest,
		},
		PBCs: []domain.ADPBC{{ID: "PBC-03", Name: "能碳管理域"}},
	}
	if _, err := h.st.Append(t.Context(), "pbc-energy", store.FactArtifactDrafted, "x-architect", domain.Version{
		T: domain.AD, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual, Structured: &detailAD,
	}); err != nil {
		t.Fatal(err)
	}

	// 5. 幂等验证：重复提交同一 idempotencyKey（即使省略 project/unit 走自动沿用路由）不造重复。
	_, out = c.call(mcp.ToolSubmitPrototype, map[string]any{
		"fileName":       "p6-1.html",
		"html":           htmlV1,
		"idempotencyKey": "wb-p6-1-v1",
	})
	raw, isErr = toolText(t, out)
	if isErr {
		t.Fatalf("幂等重提失败：%s", raw)
	}
	var rDup mcp.PrototypeSubmitResult
	_ = json.Unmarshal([]byte(raw), &rDup)
	if !rDup.Idempotent || !rDup.Unchanged || rDup.Version != "1.0.1" || rDup.Seq != r1.Seq || !rDup.ProjectAutoResolved || !rDup.UnitAutoResolved {
		t.Fatalf("幂等键命中回执异常：%+v", rDup)
	}

	// 6. 无 idempotencyKey 但完全相同 fileName + 内容重复提交 → 同样幂等不造重复。
	_, out = c.call(mcp.ToolSubmitPrototype, map[string]any{
		"fileName": "p6-1.html",
		"html":     htmlV1,
	})
	raw, isErr = toolText(t, out)
	if isErr {
		t.Fatalf("同文件同内容幂等重提失败：%s", raw)
	}
	var rSameContent mcp.PrototypeSubmitResult
	_ = json.Unmarshal([]byte(raw), &rSameContent)
	if !rSameContent.Idempotent || rSameContent.Seq != r1.Seq {
		t.Fatalf("同文件同内容应幂等复用原 seq=%d，实得 %+v", r1.Seq, rSameContent)
	}

	// 7. 提交新内容 HTML（1.0.2）→ 立即触发 upstreamDrift.protoStale=true。
	htmlV2 := `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>p6-1 计量管理 v2</title></head>` +
		`<body><h1>计量管理 v2</h1><button>批量复核</button><button>导出 CSV</button></body></html>`
	_, out = c.call(mcp.ToolSubmitPrototype, map[string]any{
		"fileName": "p6-1.html",
		"html":     htmlV2,
		"summary":  "新增批量复核与导出 CSV 按钮",
	})
	raw, isErr = toolText(t, out)
	if isErr {
		t.Fatalf("提交 v2 原型失败：%s", raw)
	}
	var r2 mcp.PrototypeSubmitResult
	_ = json.Unmarshal([]byte(raw), &r2)
	if !r2.Delivered || r2.Version != "1.0.2" || r2.Idempotent {
		t.Fatalf("提交新 HTML 应递增至 1.0.2：%+v", r2)
	}
	viewAfter := adDesignViewOf(t, h, "pbc-energy", RolePA)
	drift, _ := viewAfter["upstreamDrift"].(map[string]any)
	if drift == nil || drift["stale"] != true || drift["protoStale"] != true {
		t.Fatalf("MCP 提交新版原型后必须检出 upstreamDrift.protoStale=true，实际 %v", drift)
	}

	// 8. 提交 Base64 PNG 与 deliver=false 的 HTML 暂存导入。
	pngB64 := base64.StdEncoding.EncodeToString(makeSamplePNGBytes(t))
	_, out = c.call(mcp.ToolSubmitPrototype, map[string]any{
		"fileName":      "overview.png",
		"contentBase64": pngB64,
		"summary":       "页面视觉稿截图",
	})
	raw, isErr = toolText(t, out)
	if isErr {
		t.Fatalf("Base64 PNG 提交失败：%s", raw)
	}
	var rPng mcp.PrototypeSubmitResult
	_ = json.Unmarshal([]byte(raw), &rPng)
	if rPng.Delivered || rPng.MediaType != "image/png" || rPng.Width != 16 || rPng.Height != 16 {
		t.Fatalf("PNG 导入回执不对：%+v", rPng)
	}

	_, out = c.call(mcp.ToolSubmitPrototype, map[string]any{
		"fileName": "scratch-draft.htm",
		"content":  "<!doctype html><html><body><h2>未交付草稿</h2></body></html>",
		"deliver":  false,
	})
	raw, isErr = toolText(t, out)
	if isErr {
		t.Fatalf("deliver=false 提交失败：%s", raw)
	}
	var rDraft mcp.PrototypeSubmitResult
	_ = json.Unmarshal([]byte(raw), &rDraft)
	if rDraft.Delivered || rDraft.Version != "" || rDraft.Status != "imported" || rDraft.MediaType != "text/html" {
		t.Fatalf("deliver=false 应仅暂存导入：%+v", rDraft)
	}

	// 9. list_prototypes 应列出全部 4 条原型记录（2 交付 + 1 PNG + 1 暂存 HTML）与 2 个交付版本。
	_, out = c.call(mcp.ToolListPrototypes, map[string]any{})
	raw, isErr = toolText(t, out)
	if isErr {
		t.Fatalf("list_prototypes 复查失败：%s", raw)
	}
	var listRes mcp.PrototypeListResult
	_ = json.Unmarshal([]byte(raw), &listRes)
	if listRes.Total != 4 || listRes.LatestDeliveryVersion != "1.0.2" || len(listRes.Versions) != 2 {
		t.Fatalf("list_prototypes 汇总不对：%+v", listRes)
	}

	// 10. 验证配置页 GET /api/integrations/mcp 反映 lastArtifact="proto" 与最近单元。
	resp, tokensOut := h.do(t, http.MethodGet, "/api/integrations/mcp", nil, RoleSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/integrations/mcp 失败：%d %v", resp.StatusCode, tokensOut)
	}
	foundToken := false
	for _, item := range tokensOut["tokens"].([]any) {
		row := item.(map[string]any)
		if row["id"] == tokenID {
			foundToken = true
			if row["lastArtifact"] != "proto" || row["lastUnit"] != "pbc-energy" || row["lastUnitName"] != "能碳管理域" {
				t.Fatalf("令牌最近推送未记录 proto 偏好：%v", row)
			}
		}
	}
	if !foundToken {
		t.Fatalf("令牌列表未找到 %s", tokenID)
	}
}

func TestMCPPrototypeSecurityRejections(t *testing.T) {
	h := newHarness(t)
	h.bff.Pipe = &pipeline.Pipeline{Store: artifacts.New(t.TempDir())}
	seedProjects(t, h, "p-sec", "p-other")
	seedMCPUnit(t, h, "p-sec", "u-sec", "安全测试域", "PBC-SEC", "pbc")

	_, token := issuePlatformMCPToken(t, h, "安全边界令牌")
	c := mcpClient{t: t, h: h, token: token}

	badCases := []struct {
		name string
		args map[string]any
		want string
	}{
		{
			name: "路径穿越双点",
			args: map[string]any{"project": "p-sec", "unit": "u-sec", "fileName": "../evil.html", "html": "<html></html>"},
			want: "路径分隔符",
		},
		{
			name: "路径斜杠",
			args: map[string]any{"project": "p-sec", "unit": "u-sec", "fileName": "sub/page.html", "html": "<html></html>"},
			want: "路径分隔符",
		},
		{
			name: "反斜杠",
			args: map[string]any{"project": "p-sec", "unit": "u-sec", "fileName": `sub\page.html`, "html": "<html></html>"},
			want: "路径分隔符",
		},
		{
			name: "隐藏文件点号开头",
			args: map[string]any{"project": "p-sec", "unit": "u-sec", "fileName": ".env.html", "html": "<html></html>"},
			want: "点号开头",
		},
		{
			name: "不支持扩展名exe",
			args: map[string]any{"project": "p-sec", "unit": "u-sec", "fileName": "payload.exe", "contentBase64": "TVqQ"},
			want: "不受支持",
		},
		{
			name: "不支持独立SVG",
			args: map[string]any{"project": "p-sec", "unit": "u-sec", "fileName": "chart.svg", "content": "<svg></svg>"},
			want: "不受支持",
		},
		{
			name: "假HTML含纯文本",
			args: map[string]any{"project": "p-sec", "unit": "u-sec", "fileName": "plain.html", "html": "just plain text without tags"},
			want: "UTF-8 HTML",
		},
		{
			name: "mimeType与扩展名冲突",
			args: map[string]any{"project": "p-sec", "unit": "u-sec", "fileName": "a.html", "mimeType": "image/png", "html": "<html><body>hi</body></html>"},
			want: "不一致",
		},
		{
			name: "非法Base64",
			args: map[string]any{"project": "p-sec", "unit": "u-sec", "fileName": "a.png", "contentBase64": "%%%not-base64%%%"},
			want: "Base64",
		},
		{
			name: "超大HTML超5MiB",
			args: map[string]any{"project": "p-sec", "unit": "u-sec", "fileName": "huge.html", "html": "<html><body>" + strings.Repeat("a", 5*1024*1024+100) + "</body></html>"},
			want: "5 MiB",
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, out := c.call(mcp.ToolSubmitPrototype, tc.args)
			raw, isErr := toolText(t, out)
			if !isErr || !strings.Contains(raw, tc.want) {
				t.Fatalf("用例 %s 应报错含 %q，实际 isErr=%v text=%s", tc.name, tc.want, isErr, raw)
			}
		})
	}

	// 确认所有被拒请求均零落账。
	v, err := h.bff.loadCurrent(t.Context(), "u-sec")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.ProtoImports) != 0 || len(v.Versions[domain.Proto]) != 0 {
		t.Fatalf("被拒请求不得落账：imports=%d vers=%d", len(v.ProtoImports), len(v.Versions[domain.Proto]))
	}

	// 单项目令牌跨项目访问 submit_prototype 必须 403。
	resp, out := h.do(t, http.MethodPost, "/api/integrations/mcp/tokens", map[string]string{"project": "p-sec"}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("签发单项目令牌失败：%d %v", resp.StatusCode, out)
	}
	singleClient := mcpClient{t: t, h: h, token: out["token"].(string)}
	httpResp, _ := singleClient.call(mcp.ToolSubmitPrototype, map[string]any{
		"project": "p-other", "unit": "u-sec", "fileName": "a.html", "html": "<html><body>x</body></html>",
	})
	if httpResp.StatusCode != http.StatusForbidden {
		t.Fatalf("单项目令牌跨项目 submit_prototype 应 403，实际 %d", httpResp.StatusCode)
	}
}
