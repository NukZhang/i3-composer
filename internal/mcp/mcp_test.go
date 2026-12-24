package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 协议层单测：JSON-RPC 层不碰账本，这里钉握手、工具名片形状与错误码。
// 工具语义（落草稿、幂等、鉴权）在 internal/bff/mcp_test.go 里对真实 HTTP 验证。

type fakeService struct {
	versions    []VersionSummary
	text        VersionText
	listErr     error
	getErr      error
	submit      func(in DraftInput) (DraftResult, error)
	got         DraftInput
	templateDoc TemplateDoc
	templateErr error
	gotProjName string
	checkReport any
	checkErr    error
	gotCheckTxt string
	gotCheckFil string
}

func (f *fakeService) ListBRDVersions(context.Context, string) ([]VersionSummary, error) {
	return f.versions, f.listErr
}

func (f *fakeService) GetBRDVersion(context.Context, string, string) (VersionText, error) {
	return f.text, f.getErr
}

func (f *fakeService) SubmitBRDDraft(_ context.Context, project string, in DraftInput) (DraftResult, error) {
	in.Project = project
	f.got = in
	if f.submit != nil {
		return f.submit(in)
	}
	return DraftResult{Project: project, V: "v0.1", Source: "WorkBuddy", Message: "已新增草稿 v0.1"}, nil
}

func (f *fakeService) GetBRDTemplate(_ context.Context, projectName string) (TemplateDoc, error) {
	f.gotProjName = projectName
	if f.templateErr != nil {
		return TemplateDoc{}, f.templateErr
	}
	if f.templateDoc.Version == "" {
		return TemplateDoc{
			Version:  "brd-template-v1",
			Filename: "i3-brd-template.md",
			Markdown: "# 示例 · BRD",
			Sections: []TemplateSection{{Key: "actors", Heading: "## 2. 业务角色", Title: "业务角色", Required: true, Level: "required"}},
		}, nil
	}
	return f.templateDoc, nil
}

func (f *fakeService) CheckBRDTemplate(_ context.Context, text, file string) (any, error) {
	f.gotCheckTxt = text
	f.gotCheckFil = file
	if f.checkErr != nil {
		return nil, f.checkErr
	}
	if f.checkReport != nil {
		return f.checkReport, nil
	}
	return map[string]any{"ready": true, "complete": true, "pbcLocked": true}, nil
}

func newServer(svc Service) *Server { return &Server{Service: svc, Version: "9.9.9"} }

func post(t *testing.T, s *Server, body string, scope Scope) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handle(rec, req, scope)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func call(t *testing.T, s *Server, id int, method string, params any, scope Scope) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	b, _ := json.Marshal(req)
	return post(t, s, string(b), scope)
}

func errCode(t *testing.T, out map[string]any) int {
	t.Helper()
	errObj, ok := out["error"].(map[string]any)
	if !ok {
		t.Fatalf("期望 JSON-RPC 错误，实际 %v", out)
	}
	code, _ := errObj["code"].(float64)
	return int(code)
}

func TestInitializeHandshake(t *testing.T) {
	s := newServer(&fakeService{})
	// 客户端给受支持的版本：回它给的版本。
	rec, out := call(t, s, 1, MethodInitialize, map[string]any{
		"protocolVersion": ProtocolVersion20250326,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "WorkBuddy", "version": "1.0"},
	}, Scope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize 应 200，实际 %d", rec.Code)
	}
	result := out["result"].(map[string]any)
	if result["protocolVersion"] != ProtocolVersion20250326 {
		t.Fatalf("应回客户端给的、我们支持的版本，实际 %v", result["protocolVersion"])
	}
	caps := result["capabilities"].(map[string]any)
	if _, ok := caps["tools"]; !ok {
		t.Fatalf("capabilities 必须有 tools：%v", caps)
	}
	info := result["serverInfo"].(map[string]any)
	if info["name"] != "jincheng" || info["version"] != "9.9.9" {
		t.Fatalf("serverInfo 不对：%v", info)
	}
}

func TestInitializeNegotiatesUnsupportedVersionToHighest(t *testing.T) {
	s := newServer(&fakeService{})
	// 客户端给了我们不认识的版本：回我们支持的最高版本，而不是硬回它的。
	_, out := call(t, s, 1, MethodInitialize, map[string]any{"protocolVersion": "1999-01-01"}, Scope{})
	if got := out["result"].(map[string]any)["protocolVersion"]; got != ProtocolVersion20250618 {
		t.Fatalf("未知版本应回落最高支持版本，实际 %v", got)
	}
	// 没给版本同样回落最高。
	_, out = call(t, s, 2, MethodInitialize, map[string]any{}, Scope{})
	if got := out["result"].(map[string]any)["protocolVersion"]; got != ProtocolVersion20250618 {
		t.Fatalf("缺省版本应回落最高支持版本，实际 %v", got)
	}
}

func TestInitializedNotificationIs204(t *testing.T) {
	s := newServer(&fakeService{})
	rec, _ := post(t, s, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, Scope{})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("通知应 204，实际 %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("通知不应有响应体，实际 %q", rec.Body.String())
	}
}

func TestPing(t *testing.T) {
	s := newServer(&fakeService{})
	rec, out := call(t, s, 7, MethodPing, nil, Scope{})
	if rec.Code != http.StatusOK || out["result"] == nil {
		t.Fatalf("ping 应回空 result，实际 %d %v", rec.Code, out)
	}
	if out["id"].(float64) != 7 {
		t.Fatalf("响应 id 应与请求一致：%v", out)
	}
}

func TestToolsListShape(t *testing.T) {
	s := newServer(&fakeService{})
	_, out := call(t, s, 1, MethodToolsList, nil, Scope{})
	tools := out["result"].(map[string]any)["tools"].([]any)
	names := map[string]bool{}
	for _, item := range tools {
		tool := item.(map[string]any)
		name := tool["name"].(string)
		names[name] = true
		if tool["description"] == "" {
			t.Fatalf("%s 缺 description", name)
		}
		schema := tool["inputSchema"].(map[string]any)
		if schema["type"] != "object" || schema["properties"] == nil {
			t.Fatalf("%s 的 inputSchema 不是对象：%v", name, schema)
		}
		if _, ok := schema["required"].([]any); !ok {
			t.Fatalf("%s 的 inputSchema 缺 required", name)
		}
	}
	for _, want := range []string{ToolListBRDVersions, ToolGetBRDVersion, ToolSubmitBRDDraft, ToolGetBRDTemplate, ToolCheckBRDTemplate} {
		if !names[want] {
			t.Fatalf("tools/list 缺 %s：%v", want, names)
		}
	}
	if len(tools) != 5 {
		t.Fatalf("应有 5 个工具，实际 %d", len(tools))
	}
}

func TestSubmitToolSchemaHasExternalIdempotencyFields(t *testing.T) {
	var submit map[string]any
	for _, tool := range ToolDefinitions() {
		if tool["name"] == ToolSubmitBRDDraft {
			submit = tool
		}
	}
	props := submit["inputSchema"].(map[string]any)["properties"].(map[string]any)
	for _, field := range []string{"project", "text", "note", "externalId", "externalVersion", "source"} {
		if _, ok := props[field]; !ok {
			t.Fatalf("submit_brd_draft 缺入参 %s", field)
		}
	}
}

func TestUnknownMethodIs32601(t *testing.T) {
	s := newServer(&fakeService{})
	rec, out := call(t, s, 1, "resources/list", nil, Scope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("协议层错误仍是 HTTP 200，实际 %d", rec.Code)
	}
	if code := errCode(t, out); code != CodeMethodNotFound {
		t.Fatalf("未知方法应 -32601，实际 %d", code)
	}
	if !strings.Contains(out["error"].(map[string]any)["message"].(string), "resources/list") {
		t.Fatalf("错误信息应点名方法：%v", out["error"])
	}
}

func TestInvalidParams(t *testing.T) {
	s := newServer(&fakeService{})
	cases := []struct {
		name   string
		params any
	}{
		{"get 缺 version", map[string]any{"name": ToolGetBRDVersion, "arguments": map[string]any{"project": "p1"}}},
		{"submit 缺 text", map[string]any{"name": ToolSubmitBRDDraft, "arguments": map[string]any{"project": "p1"}}},
		{"check 缺 text", map[string]any{"name": ToolCheckBRDTemplate, "arguments": map[string]any{"file": "a.md"}}},
		{"list 缺 project 且令牌不绑项目", map[string]any{"name": ToolListBRDVersions, "arguments": map[string]any{}}},
		{"只给了 externalId", map[string]any{"name": ToolSubmitBRDDraft, "arguments": map[string]any{"project": "p1", "text": "# x", "externalId": "a"}}},
		{"arguments 不是对象", map[string]any{"name": ToolListBRDVersions, "arguments": "p1"}},
		{"tools/call 缺 name", map[string]any{"arguments": map[string]any{}}},
	}
	for _, c := range cases {
		_, out := call(t, s, 1, MethodToolsCall, c.params, Scope{})
		if code := errCode(t, out); code != CodeInvalidParams {
			t.Fatalf("%s 应 -32602，实际 %d（%v）", c.name, code, out["error"])
		}
	}
	// initialize 的 params 类型错也是 -32602。
	_, out := call(t, s, 1, MethodInitialize, "not-an-object", Scope{})
	if code := errCode(t, out); code != CodeInvalidParams {
		t.Fatalf("initialize 参数类型错应 -32602，实际 %d", code)
	}
}

func TestUnknownToolIsInvalidParams(t *testing.T) {
	s := newServer(&fakeService{})
	_, out := call(t, s, 1, MethodToolsCall, map[string]any{"name": "drop_database", "arguments": map[string]any{}}, Scope{})
	if code := errCode(t, out); code != CodeInvalidParams {
		t.Fatalf("未知工具应 -32602（MCP 口径），实际 %d", code)
	}
}

func TestToolErrorsAreResultsNotRPCErrors(t *testing.T) {
	// 版本不存在这类是「工具做不了」，不是「请求不合协议」：要能原样展示给人。
	s := newServer(&fakeService{getErr: errors.New("不存在：项目 p1 没有 BRD 版本 v9.9")})
	rec, out := call(t, s, 1, MethodToolsCall, map[string]any{
		"name": ToolGetBRDVersion, "arguments": map[string]any{"project": "p1", "version": "v9.9"},
	}, Scope{})
	if rec.Code != http.StatusOK || out["error"] != nil {
		t.Fatalf("工具失败应是 result，实际 %d %v", rec.Code, out)
	}
	result := out["result"].(map[string]any)
	if result["isError"] != true {
		t.Fatalf("工具失败须标 isError=true：%v", result)
	}
	content := result["content"].([]any)[0].(map[string]any)
	if content["type"] != "text" || !strings.Contains(content["text"].(string), "v9.9") {
		t.Fatalf("工具失败须带原因原文：%v", content)
	}
}

func TestScopeProject(t *testing.T) {
	svc := &fakeService{}
	s := newServer(svc)
	// 令牌绑项目：参数留空 = 用令牌的项目。
	_, out := call(t, s, 1, MethodToolsCall, map[string]any{
		"name": ToolListBRDVersions, "arguments": map[string]any{},
	}, Scope{TokenID: "mt01", Project: "p1"})
	if out["error"] != nil {
		t.Fatalf("留空 project 应用令牌的项目：%v", out)
	}
	// 参数与令牌不一致：403，而不是默默按令牌的项目去写。
	rec, out := call(t, s, 1, MethodToolsCall, map[string]any{
		"name": ToolSubmitBRDDraft, "arguments": map[string]any{"project": "p2", "text": "# x"},
	}, Scope{TokenID: "mt01", Project: "p1"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("跨项目应 403，实际 %d %v", rec.Code, out)
	}
	if code := errCode(t, out); code != CodeForbidden {
		t.Fatalf("跨项目错误码应为 %d，实际 %d", CodeForbidden, code)
	}
	if svc.got.Text != "" {
		t.Fatalf("跨项目不得调用服务：%+v", svc.got)
	}
}

func TestSubmitPassesExternalRef(t *testing.T) {
	svc := &fakeService{}
	s := newServer(svc)
	_, out := call(t, s, 1, MethodToolsCall, map[string]any{
		"name": ToolSubmitBRDDraft,
		"arguments": map[string]any{
			"project": "p1", "text": "# 需求\n正文", "note": "来自 WorkBuddy 的草稿",
			"externalId": "wb-doc-1", "externalVersion": "7", "source": "mcp",
		},
	}, Scope{})
	if out["error"] != nil {
		t.Fatalf("提交应成功：%v", out)
	}
	if svc.got.ExternalID != "wb-doc-1" || svc.got.ExternalVersion != "7" || svc.got.Note != "来自 WorkBuddy 的草稿" {
		t.Fatalf("入参没有原样交给服务：%+v", svc.got)
	}
	content := out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)
	if !strings.Contains(content["text"].(string), "v0.1") {
		t.Fatalf("回执应带新版本号：%v", content)
	}
}

func TestListReturnsSummaryOnly(t *testing.T) {
	s := newServer(&fakeService{versions: []VersionSummary{
		{V: "v0.1", St: "superseded", Words: 12},
		{V: "v0.2", St: "draft", Words: 88},
	}})
	_, out := call(t, s, 1, MethodToolsCall, map[string]any{
		"name": ToolListBRDVersions, "arguments": map[string]any{"project": "p1"},
	}, Scope{})
	text := out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if strings.Contains(text, "\"text\"") {
		t.Fatalf("版本摘要不得带正文：%s", text)
	}
	if !strings.Contains(text, "v0.2") || !strings.Contains(text, "88") {
		t.Fatalf("摘要应带版本号与字数：%s", text)
	}
}

func TestGetReturnsText(t *testing.T) {
	s := newServer(&fakeService{text: VersionText{V: "v0.1", St: "draft", Text: "# 需求\n正文"}})
	_, out := call(t, s, 1, MethodToolsCall, map[string]any{
		"name": ToolGetBRDVersion, "arguments": map[string]any{"project": "p1", "version": "v0.1"},
	}, Scope{})
	text := out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if text != "# 需求\n正文" {
		t.Fatalf("get 应原样返回正文，实际 %q", text)
	}
}

func TestTransportRejectsWrongContentTypeAndBatch(t *testing.T) {
	s := newServer(&fakeService{})
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	s.Handle(rec, req, Scope{})
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("非 JSON Content-Type 应 415，实际 %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`))
	req.Header.Set("Content-Type", "application/json")
	s.Handle(rec, req, Scope{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("批量请求应 400 并说清楚，实际 %d", rec.Code)
	}
}

func TestParseError(t *testing.T) {
	s := newServer(&fakeService{})
	rec, out := post(t, s, `{"jsonrpc":"2.0",`, Scope{})
	if rec.Code != http.StatusBadRequest || errCode(t, out) != CodeParseError {
		t.Fatalf("非法 JSON 应 -32700，实际 %d %v", rec.Code, out)
	}
}

func TestUninitializedServerIs503(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Server{}).Handle(rec, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader("{}")), Scope{})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("未装配服务应 503，实际 %d", rec.Code)
	}
}

func TestGetBRDTemplateAndCheckBRDTemplate(t *testing.T) {
	svc := &fakeService{}
	s := newServer(svc)

	// get_brd_template 可不传 projectName，也可传自定义 projectName。
	rec, out := call(t, s, 1, MethodToolsCall, map[string]any{
		"name":      ToolGetBRDTemplate,
		"arguments": map[string]any{"projectName": "  锦域园区  "},
	}, Scope{TokenID: "mt01", Project: "p1"})
	if rec.Code != http.StatusOK || out["error"] != nil {
		t.Fatalf("get_brd_template 应成功，实际 %d %v", rec.Code, out)
	}
	if svc.gotProjName != "锦域园区" {
		t.Fatalf("应去掉首尾空白后传入 projectName，实际 %q", svc.gotProjName)
	}
	tplText := out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(tplText, "brd-template-v1") || !strings.Contains(tplText, "i3-brd-template.md") {
		t.Fatalf("模板回执缺少版本或文件名：%s", tplText)
	}

	// check_brd_template 透传 text 与 file 并序列化报告。
	rec, out = call(t, s, 2, MethodToolsCall, map[string]any{
		"name":      ToolCheckBRDTemplate,
		"arguments": map[string]any{"text": "# 测试 BRD\n", "file": " demo.md "},
	}, Scope{TokenID: "mt01", Project: "p1"})
	if rec.Code != http.StatusOK || out["error"] != nil {
		t.Fatalf("check_brd_template 应成功，实际 %d %v", rec.Code, out)
	}
	if svc.gotCheckTxt != "# 测试 BRD\n" || svc.gotCheckFil != "demo.md" {
		t.Fatalf("check 入参透传不对：text=%q file=%q", svc.gotCheckTxt, svc.gotCheckFil)
	}
	chkText := out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(chkText, `"ready": true`) {
		t.Fatalf("check 回执应包含 ready：%s", chkText)
	}

	// 服务层校验失败（如空正文或超限）应作为工具结果 isError=true 返回。
	svc.checkErr = errors.New("请求不合法：BRD 不能为空")
	rec, out = call(t, s, 3, MethodToolsCall, map[string]any{
		"name":      ToolCheckBRDTemplate,
		"arguments": map[string]any{"text": ""},
	}, Scope{TokenID: "mt01", Project: "p1"})
	if rec.Code != http.StatusOK || out["error"] != nil {
		t.Fatalf("工具错误不应变成 JSON-RPC 错误：%d %v", rec.Code, out)
	}
	if out["result"].(map[string]any)["isError"] != true {
		t.Fatalf("应标记 isError=true：%v", out["result"])
	}
}

func TestZeroIDProjectNameMatchingAndListMetadata(t *testing.T) {
	svc := &fakeService{
		versions: []VersionSummary{
			{V: "v0.1", St: "superseded", Words: 50, External: &ExternalRef{Source: "mcp", ID: "ginspace-park", Version: "1.0.0"}},
			{V: "v0.2", St: "draft", Words: 120, External: &ExternalRef{Source: "mcp", ID: "ginspace-park", Version: "1.0.1"}},
		},
		text: VersionText{V: "v0.2", St: "draft", Text: "# GinSpace"},
	}
	s := newServer(svc)
	scope := Scope{
		TokenID:     "mt01",
		Project:     "p7e69",
		ProjectName: "GinSpace（锦域）园区版-WorkBuddy接入",
		BRDPageURL:  "http://127.0.0.1:8080/?view=brd&project=p7e69",
	}

	// 1) tools/list 中 project/projectName 不应出现在 required，方便客户零 ID 调用。
	for _, tool := range ToolDefinitions() {
		name := tool["name"].(string)
		if name == ToolListBRDVersions || name == ToolGetBRDVersion || name == ToolSubmitBRDDraft {
			schema := tool["inputSchema"].(map[string]any)
			props := schema["properties"].(map[string]any)
			if _, ok := props["projectName"]; !ok {
				t.Fatalf("%s 应声明可选字段 projectName", name)
			}
			for _, req := range schema["required"].([]string) {
				if req == "project" || req == "projectName" {
					t.Fatalf("%s 不应把 %s 设为必填", name, req)
				}
			}
		}
	}

	// 2) 无参 list_brd_versions：自动绑项目并返回 projectId / projectName / latest* / brdPageUrl。
	rec, out := call(t, s, 1, MethodToolsCall, map[string]any{
		"name": ToolListBRDVersions, "arguments": map[string]any{},
	}, scope)
	if rec.Code != http.StatusOK || out["error"] != nil {
		t.Fatalf("无参 list_brd_versions 应成功：%d %v", rec.Code, out)
	}
	listText := out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var listResp map[string]any
	if err := json.Unmarshal([]byte(listText), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp["projectId"] != "p7e69" || listResp["projectName"] != scope.ProjectName ||
		listResp["latestVersion"] != "v0.2" || listResp["latestExternalId"] != "ginspace-park" ||
		listResp["latestExternalVersion"] != "1.0.1" || listResp["brdPageUrl"] != scope.BRDPageURL {
		t.Fatalf("list_brd_versions 回执元数据不完整：%v", listResp)
	}

	// 3) 传页面可见项目名称（含书名号、空格或简称）均可自动解析到绑定项目 ID。
	for _, args := range []map[string]any{
		{"project": "GinSpace（锦域）园区版-WorkBuddy接入", "text": "# 1"},
		{"project": "《GinSpace(锦域)园区版-WorkBuddy接入》", "text": "# 2"},
		{"project": "  GinSpace 园区版  ", "text": "# 3"},
		{"projectName": "GinSpace（锦域）园区版", "text": "# 4"},
		{"text": "# 5"}, // 完全省略 project 与 projectName
	} {
		svc.got = DraftInput{}
		rec, out = call(t, s, 2, MethodToolsCall, map[string]any{
			"name": ToolSubmitBRDDraft, "arguments": args,
		}, scope)
		if rec.Code != http.StatusOK || out["error"] != nil {
			t.Fatalf("参数 %v 应自动解析成功，实际 %d %v", args, rec.Code, out)
		}
		if svc.got.Project != "p7e69" {
			t.Fatalf("参数 %v 应解析为 p7e69，实际 %q", args, svc.got.Project)
		}
		txt := out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
		if !strings.Contains(txt, scope.ProjectName) || !strings.Contains(txt, scope.BRDPageURL) {
			t.Fatalf("submit 回执应带回 projectName 与 brdPageUrl：%s", txt)
		}
	}

	// 4) 传不匹配的项目名或跨项目 ID：返回 403 + 明确人话告知实际绑定项目名，绝不落写。
	for _, badArgs := range []map[string]any{
		{"project": "不存在的测试项目", "text": "# x"},
		{"projectName": "GinSpace 平台版", "text": "# x"},
		{"project": "p9999", "text": "# x"},
		{"project": "园区", "text": "# x"},
	} {
		svc.got = DraftInput{}
		rec, out = call(t, s, 3, MethodToolsCall, map[string]any{
			"name": ToolSubmitBRDDraft, "arguments": badArgs,
		}, scope)
		if rec.Code != http.StatusForbidden || errCode(t, out) != CodeForbidden {
			t.Fatalf("不匹配项目 %v 应返回 403 / %d，实际 %d %v", badArgs, CodeForbidden, rec.Code, out)
		}
		msg := out["error"].(map[string]any)["message"].(string)
		if !strings.Contains(msg, scope.ProjectName) {
			t.Fatalf("拦截提示应包含当前实际绑定项目名 %q，实际：%q", scope.ProjectName, msg)
		}
		if svc.got.Text != "" {
			t.Fatalf("被拦截的请求不得调用服务层：%+v", svc.got)
		}
	}
}