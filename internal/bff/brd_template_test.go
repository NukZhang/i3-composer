package bff

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestBRDTemplateDownloadAndCheckEndpoints(t *testing.T) {
	h := newHarness(t)

	// 1. 下载标准模板 Markdown 附件。
	req := httptest.NewRequest(http.MethodGet, "/api/brd/template?projectName=智慧园区", nil)
	rec := httptest.NewRecorder()
	h.bff.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/brd/template 应返回 200，实得 %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/markdown") {
		t.Fatalf("Content-Type 应为 text/markdown，实得 %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, domain.BRDStandardTemplateFilename) {
		t.Fatalf("Content-Disposition 应包含文件名 %s，实得 %q", domain.BRDStandardTemplateFilename, cd)
	}
	tplBody := rec.Body.String()
	if !strings.Contains(tplBody, "智慧园区") || !strings.Contains(tplBody, "## 4. PBC 边界") {
		t.Fatalf("模板正文缺少项目名或标准章节：%s", tplBody)
	}

	// 2. format=json 返回结构化定义。
	resp, out := h.do(t, http.MethodGet, "/api/brd/template?format=json&projectName=智慧园区", nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("format=json 应返回 200：%d %v", resp.StatusCode, out)
	}
	if out["version"] != domain.BRDStandardTemplateVersion {
		t.Fatalf("模板版本不符：%v", out["version"])
	}
	sections, _ := out["sections"].([]any)
	if len(sections) != 7 {
		t.Fatalf("标准模板应返回 7 个章节定义，实得 %d", len(sections))
	}

	// 3. POST /api/brd/check 检查缺失模板内容 -> 明确提醒。
	resp, chk := h.do(t, http.MethodPost, "/api/brd/check", map[string]any{
		"text": "# 精简 BRD\n\n## 1. 业务需求\n\n- 支持生成月度账单。\n",
		"file": "short.md",
	}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/brd/check 应返回 200：%d %v", resp.StatusCode, chk)
	}
	if chk["ready"] != false {
		t.Fatalf("缺失必需章节时 ready 应为 false：%v", chk)
	}
	missReq, _ := chk["missingRequired"].([]any)
	missRec, _ := chk["missingRecommended"].([]any)
	if len(missReq) < 2 || len(missRec) < 2 {
		t.Fatalf("应明确列出缺失必需与推荐章节：%v", chk)
	}

	// 4. 标准模板正文传入 /api/brd/check -> ready=true, complete=true, pbcLocked=true。
	resp, chkOK := h.do(t, http.MethodPost, "/api/brd/check", map[string]any{
		"text": tplBody,
		"file": domain.BRDStandardTemplateFilename,
	}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("检查标准模板失败：%d %v", resp.StatusCode, chkOK)
	}
	if chkOK["ready"] != true || chkOK["complete"] != true || chkOK["pbcLocked"] != true {
		t.Fatalf("标准模板应零告警通过并识别锁定 PBC：%v", chkOK)
	}

	// 5. 保存 BRD 后 GET /api/brd 自动附带 templateCheck。
	proj := newBRDProject(t, h, "模板解析项目")
	resp, _ = h.do(t, http.MethodPost, "/api/brd?proj="+proj, map[string]any{
		"text": tplBody, "note": "写入标准模板",
	}, RoleBA)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("保存 BRD 失败：%d", resp.StatusCode)
	}
	reqGet := httptest.NewRequest(http.MethodGet, "/api/brd?proj="+proj, nil)
	recGet := httptest.NewRecorder()
	h.bff.Handler().ServeHTTP(recGet, reqGet)
	raw, _ := io.ReadAll(recGet.Body)
	var brdResp struct {
		TemplateCheck *domain.BRDTemplateReport `json:"templateCheck"`
	}
	if err := json.Unmarshal(raw, &brdResp); err != nil {
		t.Fatalf("解码 GET /api/brd 失败：%v", err)
	}
	if brdResp.TemplateCheck == nil || !brdResp.TemplateCheck.Complete || !brdResp.TemplateCheck.PBCLocked {
		t.Fatalf("GET /api/brd 应附带完整 templateCheck：%+v", brdResp.TemplateCheck)
	}
}
