package bff

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// uploadFile 对上传接口打一次真 multipart 请求：走的是和生产同一条读取路径，
// 不是把正文塞进 JSON 再在 handler 里分支。
func (h *harness) uploadFile(t *testing.T, path, name string, data []byte, role Role) (*http.Response, map[string]any) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, h.srv.URL+path, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	NewSessions([]byte("test-key")).Issue(rec, role)
	for _, c := range rec.Result().Cookies() {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	return resp, out
}

// versionRows 按版本线顺序取回元数据；wantV 非空时同时取回那一版正文。
func (h *harness) versionRows(t *testing.T, pbc, artifact, wantV string) []map[string]any {
	t.Helper()
	path := "/api/artifacts/versions?pbc=" + pbc + "&artifact=" + artifact
	if wantV != "" {
		path += "&v=" + wantV
	}
	resp, out := h.do(t, http.MethodGet, path, nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读版本线应 200，实际 %d %v", resp.StatusCode, out)
	}
	raw, _ := out["versions"].([]any)
	rows := make([]map[string]any, 0, len(raw))
	for _, x := range raw {
		row, _ := x.(map[string]any)
		rows = append(rows, row)
	}
	return rows
}

// draftedFacts 数一下某个单元落了多少条 artifact.drafted：上传与保存草稿应是同一条事实。
func draftedFacts(t *testing.T, st *store.Store, pbc string) int {
	t.Helper()
	facts, err := st.Load(t.Context(), pbc)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	for _, f := range facts {
		if f.Type == store.FactArtifactDrafted {
			n++
		}
	}
	return n
}

// prdMD 是一份「像真 PRD」的正文，且用 CRLF 写：上传应把行尾统一成 LF。
func prdMD() string {
	return strings.Join([]string{
		"# 访客通行 PRD",
		"",
		"## 1. 背景",
		"访客到园区门口要等人来开闸。",
		"",
		"## 4. 关键规则",
		"- 凭证一次有效，过期 30 分钟作废。",
	}, "\r\n")
}

func TestUploadPRDCreatesVersionWithAttribution(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")

	resp, out := h.uploadFile(t, "/api/artifacts/upload?pbc=fee&artifact=prd&proj=p1", "访客通行.md", []byte(prdMD()), RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("上传 PRD 应 201，实际 %d %v", resp.StatusCode, out)
	}
	if out["version"] != "1.0.1" || out["source"] != "手动上传" || out["file"] != "访客通行.md" {
		t.Fatalf("响应里应带版本、来源、文件名：%v", out)
	}

	// 判据是账本，不是响应：版本线里要有这一版，正文与归属都在。
	rows := h.versionRows(t, "fee", "prd", "1.0.1")
	if len(rows) != 1 {
		t.Fatalf("PRD 版本线应有 1 版，实际 %d", len(rows))
	}
	row := rows[0]
	if row["v"] != "1.0.1" || row["source"] != "手动上传" || row["st"] != domain.StDraft || row["by"] != "PA" {
		t.Fatalf("版本归属不对：%v", row)
	}
	md, _ := row["md"].(string)
	// CRLF 统一成 LF、开头不能带 BOM：同一份内容在任何系统上落出的正文一致。
	if strings.Contains(md, "\r") {
		t.Fatalf("正文里的 CRLF 应统一成 LF：%q", md)
	}
	if !strings.HasPrefix(md, "# 访客通行 PRD\n") {
		t.Fatalf("正文开头不对：%q", md)
	}
	if row["file"] != "访客通行.md" {
		t.Fatalf("应记下来源文件名，实际 %v", row["file"])
	}

	// 再有编辑保存时，新草稿接着这版往后编：上传版本是版本线的一环，不是旁路。
	// 保存同由 PA 走（上传与保存同一条权限）。
	_, saved := h.do(t, http.MethodPost, "/api/artifacts?pbc=fee", map[string]any{
		"artifact": "prd", "text": md + "\n## 5. 验收口径\n编号可查。",
	}, RolePA)
	if saved["version"] != "1.0.2" {
		t.Fatalf("保存草稿应接在上传版本之后，实际 %v", saved)
	}

	// 版本列表：不带 v 只给元数据，带 v 才给正文。
	list := h.versionRows(t, "fee", "prd", "")
	if len(list) != 2 {
		t.Fatalf("版本列表应有 2 版，实际 %d", len(list))
	}
	for _, x := range list {
		if _, has := x["md"]; has {
			t.Fatalf("列表不该带正文：%v", x)
		}
	}
}

func TestUploadRejectsWithNamedReason(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")

	cases := []struct {
		name string
		path string
		file string
		data []byte
		role Role
		code int
		want string
	}{
		{"不是 md", "/api/artifacts/upload?pbc=fee&artifact=prd", "prd.docx", []byte("x"), RolePA, 400, "只接受 .md"},
		{"空文件", "/api/artifacts/upload?pbc=fee&artifact=prd", "prd.md", nil, RolePA, 400, "是空的"},
		{"只有空白", "/api/artifacts/upload?pbc=fee&artifact=prd", "prd.md", []byte(" \n\n"), RolePA, 400, "只有空白"},
		{"改了扩展名的图片", "/api/artifacts/upload?pbc=fee&artifact=prd", "prd.md", []byte{0x89, 'P', 'N', 'G', '\r', '\n'}, RolePA, 400, "不是 UTF-8 文本"},
		// AD 归 PA 管：用 PA 上传，才能走到「内容类型不对」这一步而不是先 403。
		{"改了扩展名的 HTML", "/api/artifacts/upload?pbc=fee&artifact=ad", "ad.md", []byte("<!DOCTYPE html>\n<html lang=\"zh\"></html>\n"), RolePA, 400, "不是可读的 markdown"},
		{"原型不走这条", "/api/artifacts/upload?pbc=fee&artifact=proto", "p.md", []byte("# x"), RolePA, 400, "只能是"},
		{"Backlog 不走这条", "/api/artifacts/upload?pbc=fee&artifact=backlog", "b.md", []byte("# x"), RoleBA, 400, "只能是"},
		{"没指定单元", "/api/artifacts/upload?artifact=prd", "prd.md", []byte("# x"), RolePA, 400, "需要 ?pbc="},
		{"没登记的单元", "/api/artifacts/upload?pbc=nope&artifact=prd", "prd.md", []byte("# x"), RolePA, 404, "不存在"},
		{"PRD 不是 DA 的活", "/api/artifacts/upload?pbc=fee&artifact=prd", "prd.md", []byte("# x"), RoleDA, 403, ""},
		{"PRD 也不是 BA 的活：归 PA 上传和保存", "/api/artifacts/upload?pbc=fee&artifact=prd", "prd.md", []byte("# x"), RoleBA, 403, ""},
		{"AD 不是 BA 的活", "/api/artifacts/upload?pbc=fee&artifact=ad", "ad.md", []byte("# x"), RoleBA, 403, ""},
	}
	for _, tc := range cases {
		resp, out := h.uploadFile(t, tc.path, tc.file, tc.data, tc.role)
		if resp.StatusCode != tc.code {
			t.Fatalf("%s：应 %d，实际 %d %v", tc.name, tc.code, resp.StatusCode, out)
		}
		msg, _ := out["error"].(string)
		if !strings.Contains(msg, tc.want) {
			t.Fatalf("%s：拒绝原因应点名「%s」，实际 %q", tc.name, tc.want, msg)
		}
	}

	// 被拒的请求不得留下事实（宪法 V）：版本线与草稿数都还是空的。
	for _, art := range []string{"prd", "ad", "proto", "backlog"} {
		if rows := h.versionRows(t, "fee", art, ""); len(rows) != 0 {
			t.Fatalf("%s 被拒后不该有版本，实际 %v", art, rows)
		}
	}
	if n := draftedFacts(t, h.st, "fee"); n != 0 {
		t.Fatalf("被拒后不该落 artifact.drafted，实际 %d 条", n)
	}
}

func TestUploadStripsBOMAndKeepsControlCharactersOut(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")

	resp, out := h.uploadFile(t, "/api/artifacts/upload?pbc=fee&artifact=at", "at.md", []byte(utf8BOM+"AT-01 访客凭证一次有效\n"), RoleBA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("带 BOM 的 md 应能上传，实际 %d %v", resp.StatusCode, out)
	}
	rows := h.versionRows(t, "fee", "at", "1.0.1")
	if md, _ := rows[0]["md"].(string); strings.HasPrefix(md, utf8BOM) {
		t.Fatalf("BOM 应被剥掉：%q", md)
	}

	// 二进制控制字符（这里是 NUL）不是可读 markdown：拒绝，且说清是哪个字符。
	resp, out = h.uploadFile(t, "/api/artifacts/upload?pbc=fee&artifact=at", "at.md", []byte("AT-01\x00\x02"), RoleBA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("含控制字符应 400，实际 %d", resp.StatusCode)
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, "控制字符") {
		t.Fatalf("拒绝原因应点名控制字符，实际 %q", msg)
	}
	if n := draftedFacts(t, h.st, "fee"); n != 1 {
		t.Fatalf("被拒的那次不该落事实，应仍只有 1 条，实际 %d", n)
	}
}

// 上传与保存草稿是同一条事实：不是两种版本。这条测试钉住这个取舍，
// 免得有人为了「区分来源」另开一条事实类型，把版本线劈成两半。
func TestUploadLandsSameFactAsSaveDraft(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")
	if _, out := h.uploadFile(t, "/api/artifacts/upload?pbc=fee&artifact=ad", "ad.md", []byte("# AD\n分层：接口 / 领域 / 存储\n"), RolePA); out["version"] != "1.0.1" {
		t.Fatalf("上传失败：%v", out)
	}
	if n := draftedFacts(t, h.st, "fee"); n != 1 {
		t.Fatalf("上传应落且只落一条 artifact.drafted，实际 %d 条", n)
	}
	// 同一制品再上传一次：版本线往后走，不是覆盖。
	if _, out := h.uploadFile(t, "/api/artifacts/upload?pbc=fee&artifact=ad", "ad-v2.md", []byte("# AD\n加了缓存层\n"), RolePA); out["version"] != "1.0.2" {
		t.Fatalf("第二次上传应得 1.0.2，实际 %v", out)
	}
	if rows := h.versionRows(t, "fee", "ad", ""); len(rows) != 2 || rows[0]["file"] != "ad.md" || rows[1]["file"] != "ad-v2.md" {
		t.Fatalf("两次上传应各成一版且带各自文件名：%v", rows)
	}
}

func TestArtifactVersionsRejectsUnknownVersionAndUnit(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")
	if _, out := h.uploadFile(t, "/api/artifacts/upload?pbc=fee&artifact=prd", "prd.md", []byte("# PRD\n"), RolePA); out["version"] != "1.0.1" {
		t.Fatalf("上传失败：%v", out)
	}

	resp, out := h.do(t, http.MethodGet, "/api/artifacts/versions?pbc=fee&artifact=prd&v=9.9.9", nil, RolePA)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("不存在的版本应 404，实际 %d %v", resp.StatusCode, out)
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, "PRD 没有版本 9.9.9") {
		t.Fatalf("404 应点名缺哪一版，实际 %q", msg)
	}

	resp, _ = h.do(t, http.MethodGet, "/api/artifacts/versions?pbc=nope&artifact=prd", nil, RolePA)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("没登记的单元应 404，实际 %d", resp.StatusCode)
	}

	resp, _ = h.do(t, http.MethodGet, "/api/artifacts/versions?pbc=fee&artifact=nope", nil, RoleBA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("未知制品应 400，实际 %d", resp.StatusCode)
	}

	// 版本线是只读投影：GET 不落事实。
	if n := draftedFacts(t, h.st, "fee"); n != 1 {
		t.Fatalf("读版本线不该写账本，实际 %d 条", n)
	}
}
