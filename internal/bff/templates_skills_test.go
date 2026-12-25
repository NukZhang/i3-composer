package bff

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/mcp"
)

func TestDocsTemplatesMatchDomainAndPassCheck(t *testing.T) {
	cases := []struct {
		name     string
		file     string
		expected string
		check    func(t *testing.T, md string)
	}{
		{
			name:     "brd",
			file:     "i3-brd-template.md",
			expected: domain.BRDStandardTemplateMarkdown(""),
			check: func(t *testing.T, md string) {
				rep := domain.AnalyzeBRDTemplate(md, domain.BRDParseOptions{File: "i3-brd-template.md"})
				if !rep.Ready || !rep.Complete || !rep.PBCLocked || len(rep.Issues) != 0 {
					t.Fatalf("docs/templates/i3-brd-template.md 体检未零告警通过：ready=%v complete=%v pbcLocked=%v issues=%+v",
						rep.Ready, rep.Complete, rep.PBCLocked, rep.Issues)
				}
			},
		},
		{
			name:     "prd",
			file:     "i3-prd-template.md",
			expected: domain.PRDStandardTemplateMarkdown(""),
			check: func(t *testing.T, md string) {
				rep := domain.AnalyzePRDTemplate(md, "i3-prd-template.md")
				if !rep.Ready || !rep.Complete || len(rep.Issues) != 0 {
					t.Fatalf("docs/templates/i3-prd-template.md 体检未零告警通过：ready=%v complete=%v issues=%+v",
						rep.Ready, rep.Complete, rep.Issues)
				}
			},
		},
		{
			name:     "at",
			file:     "i3-at-template.md",
			expected: domain.ATStandardTemplateMarkdown(""),
			check: func(t *testing.T, md string) {
				rep := domain.AnalyzeATTemplate(md, "i3-at-template.md")
				if !rep.Ready || !rep.Complete || len(rep.Issues) != 0 || rep.Counts.Checks < 4 {
					t.Fatalf("docs/templates/i3-at-template.md 体检未零告警通过：ready=%v complete=%v checks=%d issues=%+v",
						rep.Ready, rep.Complete, rep.Counts.Checks, rep.Issues)
				}
			},
		},
	}

	dir := filepath.Join("..", "..", "docs", "templates")
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Fatalf("缺少 docs/templates/README.md: %v", err)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(dir, tc.file))
			if err != nil {
				t.Fatalf("读取 %s 失败: %v", tc.file, err)
			}
			got := string(raw)
			if got != tc.expected {
				t.Fatalf("docs/templates/%s 与后端模板常量发生漂移（len=%d vs %d）", tc.file, len(got), len(tc.expected))
			}
			tc.check(t, got)
		})
	}
}

func TestDownloadTemplatesEndpoint(t *testing.T) {
	h := newHarness(t)
	mux := h.bff.Handler()

	cases := []struct {
		kind     string
		filename string
		query    string
		wantSub  string
		exact    string
	}{
		{
			kind:     "brd",
			filename: "i3-brd-template.md",
			exact:    domain.BRDStandardTemplateMarkdown(""),
		},
		{
			kind:     "prd",
			filename: "i3-prd-template.md",
			exact:    domain.PRDStandardTemplateMarkdown(""),
		},
		{
			kind:     "at",
			filename: "i3-at-template.md",
			exact:    domain.ATStandardTemplateMarkdown(""),
		},
		{
			kind:     "brd",
			filename: "i3-brd-template.md",
			query:    "?projectName=智慧园区&download=1",
			wantSub:  "# 智慧园区 · 业务需求说明书（BRD 标准模板）",
		},
		{
			kind:     "prd",
			filename: "i3-prd-template.md",
			query:    "?unitName=设备与物联域",
			wantSub:  "# 设备与物联域 · 产品需求说明书（PRD）",
		},
		{
			kind:     "at",
			filename: "i3-at-template.md",
			query:    "?unitName=设备与物联域",
			wantSub:  "# 设备与物联域 · 验收标准（AT）",
		},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/api/templates/"+tc.kind+tc.query, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/templates/%s%s 应返回 200，实得 %d: %s", tc.kind, tc.query, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/markdown") {
			t.Fatalf("Content-Type 应为 text/markdown，实得 %q", ct)
		}
		if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, tc.filename) {
			t.Fatalf("Content-Disposition 应含 %s，实得 %q", tc.filename, cd)
		}
		if tc.exact != "" && rec.Body.String() != tc.exact {
			t.Fatalf("GET /api/templates/%s 返回正文与后端单一来源不一致", tc.kind)
		}
		if tc.wantSub != "" && !strings.Contains(rec.Body.String(), tc.wantSub) {
			t.Fatalf("GET /api/templates/%s%s 未包含 %q", tc.kind, tc.query, tc.wantSub)
		}
	}

	// 非法 kind 返回 400
	req := httptest.NewRequest(http.MethodGet, "/api/templates/unknown", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非法模板类型应返回 400，实得 %d", rec.Code)
	}
}

func TestMCPSkillsZipEndpoint(t *testing.T) {
	h := newHarness(t)
	mux := h.bff.Handler()

	req := httptest.NewRequest(http.MethodGet, "/api/integrations/mcp/skills.zip", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/integrations/mcp/skills.zip 应返回 200，实得 %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("Content-Type 应为 application/zip，实得 %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "i3-workbuddy-skills.zip") {
		t.Fatalf("Content-Disposition 应含 i3-workbuddy-skills.zip，实得 %q", cd)
	}

	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("响应体不是合法 zip: %v", err)
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, ".go") {
			t.Fatalf("zip 不应包含 Go 源码文件: %s", f.Name)
		}
		files[f.Name] = f
	}
	required := []string{
		"README.md",
		"WORKBUDDY_QUICKSTART.md",
		"install.sh",
		"i3-brd-composer/SKILL.md",
		"i3-brd-composer/assets/i3-brd-template.md",
		"i3-brd-composer/references/i3-brd-input-spec.md",
		"i3-brd-composer/references/parser-pitfalls.md",
		"i3-brd-composer/scripts/check_brd.py",
		"i3-prd-composer/SKILL.md",
		"i3-prd-composer/assets/i3-prd-template.md",
		"i3-prd-composer/references/prd-guide.md",
		"i3-prd-composer/scripts/check_prd.py",
		"i3-at-composer/SKILL.md",
		"i3-at-composer/assets/i3-at-template.md",
		"i3-at-composer/references/at-parser-pitfalls.md",
		"i3-at-composer/scripts/check_at.py",
		"i3-proto-composer/SKILL.md",
		"i3-proto-composer/scripts/check_proto.py",
		"i3-project-sync/SKILL.md",
		"i3-project-sync/scripts/scan_project_dir.py",
	}
	for _, name := range required {
		if _, ok := files[name]; !ok {
			t.Fatalf("skills.zip 缺少必需条目 %s", name)
		}
	}
	if files["install.sh"].Mode()&0o111 == 0 {
		t.Fatalf("install.sh 应具备可执行权限位，实得 mode=%o", files["install.sh"].Mode())
	}
	rc, err := files["WORKBUDDY_QUICKSTART.md"].Open()
	if err != nil {
		t.Fatalf("读取 zip 内 WORKBUDDY_QUICKSTART.md 失败: %v", err)
	}
	zipDoc, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("读取 zip 内指南正文失败: %v", err)
	}
	diskDoc, err := os.ReadFile(filepath.Join("..", "..", "docs", "WORKBUDDY_QUICKSTART.md"))
	if err != nil {
		t.Fatalf("读取仓库 docs/WORKBUDDY_QUICKSTART.md 失败: %v", err)
	}
	if !bytes.Equal(zipDoc, diskDoc) {
		t.Fatalf("skills.zip 内 WORKBUDDY_QUICKSTART.md 与仓库源文件发生漂移")
	}
}

func TestMCPQuickstartEndpoint(t *testing.T) {
	h := newHarness(t)
	mux := h.bff.Handler()

	diskBytes, err := os.ReadFile(filepath.Join("..", "..", "docs", "WORKBUDDY_QUICKSTART.md"))
	if err != nil {
		t.Fatalf("读取仓库 docs/WORKBUDDY_QUICKSTART.md 失败: %v", err)
	}
	wantBody := string(diskBytes)

	// 1. 默认在线查看模式（兼容 .md 路径）：不强制附件下载，内容与源文件字节完全一致。
	for _, path := range []string{"/api/integrations/mcp/quickstart", "/api/integrations/mcp/quickstart.md"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s 应返回 200，实得 %d: %s", path, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/markdown; charset=utf-8" {
			t.Fatalf("GET %s Content-Type 应为 text/markdown; charset=utf-8，实得 %q", path, ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("GET %s Cache-Control 应为 no-cache，实得 %q", path, cc)
		}
		if cd := rec.Header().Get("Content-Disposition"); strings.Contains(strings.ToLower(cd), "attachment") {
			t.Fatalf("GET %s 默认查看模式不应强制 attachment 下载，实得 %q", path, cd)
		}
		if rec.Body.String() != wantBody {
			t.Fatalf("GET %s 返回正文与 docs/WORKBUDDY_QUICKSTART.md 不一致（len=%d vs %d）", path, rec.Body.Len(), len(wantBody))
		}
	}

	// 2. 下载模式（?download=1）：返回标准 attachment 文件名响应头。
	for _, path := range []string{"/api/integrations/mcp/quickstart?download=1", "/api/integrations/mcp/quickstart.md?download=1"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s 应返回 200，实得 %d", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/markdown; charset=utf-8" {
			t.Fatalf("GET %s Content-Type 应为 text/markdown; charset=utf-8，实得 %q", path, ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("GET %s Cache-Control 应为 no-cache，实得 %q", path, cc)
		}
		wantCD := `attachment; filename="jincheng-workbuddy-quickstart.md"`
		if cd := rec.Header().Get("Content-Disposition"); cd != wantCD {
			t.Fatalf("GET %s Content-Disposition 应为 %q，实得 %q", path, wantCD, cd)
		}
		if rec.Body.String() != wantBody {
			t.Fatalf("GET %s 下载正文与 docs/WORKBUDDY_QUICKSTART.md 不一致", path)
		}
	}

	// 3. 核查关键章节、口径一致性及防原始语法/占位泄露。
	mustContain := []string{
		"# WorkBuddy × 锦程（i3 Composer）快速开始指南",
		"## 一、先看懂整体协作流程",
		"## 二、3 分钟一次性配置",
		"http://127.0.0.1:8080/mcp",
		"http://58.87.67.254:8080/mcp",
		"14 个工具",
		"## 三、5 个官方 Skill 分工速查",
		"i3-brd-composer",
		"v2.1.2",
		"i3-prd-composer",
		"v1.1.0",
		"i3-at-composer",
		"i3-proto-composer",
		"v1.0.1",
		"i3-project-sync",
		"v1.0.0",
		"## 四、实战对话例子（直接照着说）",
		"### 例子 1：",
		"### 例子 6：",
		"## 五、推送完成后在锦程页面做什么？",
		"## 六、常见问题排查（FAQ）",
	}
	for _, sub := range mustContain {
		if !strings.Contains(wantBody, sub) {
			t.Fatalf("docs/WORKBUDDY_QUICKSTART.md 缺少必需内容 %q", sub)
		}
	}
	mustNotContain := []string{
		"[!TIP]",
		"[!IMPORTANT]",
		"[!NOTE]",
		"[!WARNING]",
		"```mermaid",
		"flowchart LR",
		"TODO",
		"FIXME",
		"{{",
	}
	for _, bad := range mustNotContain {
		if strings.Contains(wantBody, bad) {
			t.Fatalf("docs/WORKBUDDY_QUICKSTART.md 不应包含裸告警/未渲染 Mermaid 或占位符 %q", bad)
		}
	}
}

func TestCheckATTemplateEndpoint(t *testing.T) {
	h := newHarness(t)

	// 1. 构造 23 条标准 GWT 用例，验证全部识别且 0 阻断
	var b strings.Builder
	b.WriteString("# 设备与物联域 · 验收标准（AT）\n\n## 1. 验收范围\n- 覆盖 23 条主流程与异常边界用例。\n\n## 2. 验收用例\n\n")
	for i := 1; i <= 23; i++ {
		fmt.Fprintf(&b, "### AT-%02d 场景 %d\n- Given：前置条件 %d 已就绪\n- When：执行操作步骤 %d\n- Then：返回预期断言结果 %d 且账本落盘\n\n", i, i, i, i, i)
	}
	b.WriteString("## 3. 非功能与边界\n- 所有越权请求返回 403 且数据保持不变。\n")

	resp, out := h.do(t, http.MethodPost, "/api/artifacts/at/check", map[string]any{
		"text": b.String(),
		"file": "device-at.md",
	}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/artifacts/at/check 应返回 200，实得 %d: %v", resp.StatusCode, out)
	}
	var okRep domain.ArtifactTemplateReport
	raw, _ := json.Marshal(out)
	if err := json.Unmarshal(raw, &okRep); err != nil {
		t.Fatalf("解析报告失败: %v", err)
	}
	if !okRep.Ready || okRep.Counts.Checks != 23 || okRep.Format != domain.ATFormatGWTParagraphs {
		t.Fatalf("23 条用例校验应通过：ready=%v checks=%d format=%q issues=%+v",
			okRep.Ready, okRep.Counts.Checks, okRep.Format, okRep.Issues)
	}

	// 2. 三大解析陷阱阻断定位
	traps := []struct {
		name     string
		md       string
		wantCode string
	}{
		{
			name: "重复编号",
			md: "### AT-01 正常\n- Given：已登录\n- When：提交\n- Then：成功\n\n" +
				"### AT-01 重复\n- Given：已登录\n- When：再次提交\n- Then：成功\n",
			wantCode: domain.CodeATDuplicateID,
		},
		{
			name:     "缺少Then",
			md:       "### AT-01 缺断言\n- Given：已登录\n- When：点击提交\n",
			wantCode: domain.CodeATIncompleteGWT,
		},
		{
			name: "孤立AT行阻断表格",
			md: "## 1. 目录\n- AT-01 概览说明\n\n## 2. 验收表\n" +
				"| 用例编号 | 操作步骤 | 预期结果 |\n|---|---|---|\n| AT-01 | 提交单据 | 生成单号 |\n",
			wantCode: domain.CodeATHeaderTableConflict,
		},
	}
	for _, tc := range traps {
		t.Run(tc.name, func(t *testing.T) {
			resp, out := h.do(t, http.MethodPost, "/api/artifacts/at/check", map[string]any{
				"text": tc.md,
			}, RoleBA)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("应返回 200 报告而非 HTTP 错误，实得 %d: %v", resp.StatusCode, out)
			}
			var rep domain.ArtifactTemplateReport
			raw, _ := json.Marshal(out)
			_ = json.Unmarshal(raw, &rep)
			if rep.Ready || rep.Counts.Checks != 0 {
				t.Fatalf("陷阱 %s 不应通过：ready=%v checks=%d", tc.name, rep.Ready, rep.Counts.Checks)
			}
			found := false
			for _, iss := range rep.Issues {
				if iss.Code == tc.wantCode && strings.HasPrefix(iss.Path, "line:") {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("陷阱 %s 应定位诊断码 %s 且带行号，实得 %+v", tc.name, tc.wantCode, rep.Issues)
			}
		})
	}
}

func TestMCPSubmitArtifactDraftIncludesDetailADPageURL(t *testing.T) {
	h := newHarness(t)
	h.bff.PublicURL = "https://i3.example.com"
	seedProjects(t, h, "p-adlink")
	seedMCPUnit(t, h, "p-adlink", "dev-pbc", "设备与物联域", "PBC-DEV", "pbc")

	_, token := issuePlatformMCPToken(t, h, "AD 链接单测")
	c := mcpClient{t: t, h: h, token: token}

	// initialize.instructions 应点明 detailAdPageUrl
	_, initResp := c.rpc(mcp.MethodInitialize, map[string]any{"protocolVersion": mcp.ProtocolVersion20250618})
	initResult := initResp["result"].(map[string]any)
	if !strings.Contains(initResult["instructions"].(string), "detailAdPageUrl") {
		t.Fatalf("initialize.instructions 应包含 detailAdPageUrl 提示")
	}

	// 1. 提交 PRD 草稿，核对 detailAdPageUrl 拼接了 PublicURL
	_, prdOut := c.call(mcp.ToolSubmitArtifactDraft, map[string]any{
		"project":         "p-adlink",
		"unit":            "dev-pbc",
		"artifact":        "prd",
		"text":            domain.PRDStandardTemplateMarkdown("设备与物联域"),
		"externalId":      "wb-prd-adlink",
		"externalVersion": "1.0.0",
	})
	rawPRD, isErr := toolText(t, prdOut)
	if isErr {
		t.Fatalf("提交 PRD 草稿不应报错：%s", rawPRD)
	}
	var prdReceipt mcp.ArtifactDraftResult
	if err := json.Unmarshal([]byte(rawPRD), &prdReceipt); err != nil {
		t.Fatalf("解析 PRD 回执失败: %v", err)
	}
	wantAD := "https://i3.example.com/?view=plan&project=p-adlink&unit=dev-pbc&artifact=ad"
	if prdReceipt.DetailADPageURL != wantAD {
		t.Fatalf("PRD detailAdPageUrl 应为 %q，实得 %q", wantAD, prdReceipt.DetailADPageURL)
	}
	if !strings.Contains(prdReceipt.Message, "PBC 详细 AD") {
		t.Fatalf("PRD 回执 message 应提示下一步 PBC 详细 AD，实得 %q", prdReceipt.Message)
	}

	// 2. 幂等重提也必须保留 detailAdPageUrl
	_, dupOut := c.call(mcp.ToolSubmitArtifactDraft, map[string]any{
		"project":         "p-adlink",
		"unit":            "dev-pbc",
		"artifact":        "prd",
		"text":            domain.PRDStandardTemplateMarkdown("设备与物联域"),
		"externalId":      "wb-prd-adlink",
		"externalVersion": "1.0.0",
	})
	rawDup, isErr := toolText(t, dupOut)
	if isErr {
		t.Fatalf("幂等重提 PRD 不应报错：%s", rawDup)
	}
	var dupReceipt mcp.ArtifactDraftResult
	_ = json.Unmarshal([]byte(rawDup), &dupReceipt)
	if !dupReceipt.Unchanged || dupReceipt.DetailADPageURL != wantAD {
		t.Fatalf("幂等重提应保留 detailAdPageUrl=%q，实得 unchanged=%v url=%q", wantAD, dupReceipt.Unchanged, dupReceipt.DetailADPageURL)
	}

	// 3. 清除 PublicURL 后，AT 提交应回落相对路径
	h.bff.PublicURL = ""
	_, atOut := c.call(mcp.ToolSubmitArtifactDraft, map[string]any{
		"project":         "p-adlink",
		"unit":            "dev-pbc",
		"artifact":        "at",
		"text":            domain.ATStandardTemplateMarkdown("设备与物联域"),
		"externalId":      "wb-at-adlink",
		"externalVersion": "1.0.0",
	})
	rawAT, isErr := toolText(t, atOut)
	if isErr {
		t.Fatalf("提交 AT 草稿不应报错：%s", rawAT)
	}
	var atReceipt mcp.ArtifactDraftResult
	_ = json.Unmarshal([]byte(rawAT), &atReceipt)
	wantRelAD := "/?view=plan&project=p-adlink&unit=dev-pbc&artifact=ad"
	if atReceipt.DetailADPageURL != wantRelAD {
		t.Fatalf("未配 PublicURL 时 AT detailAdPageUrl 应为相对路径 %q，实得 %q", wantRelAD, atReceipt.DetailADPageURL)
	}
}
