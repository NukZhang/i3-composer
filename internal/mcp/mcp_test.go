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
	projects          []ProjectSummary
	archived          []ProjectSummary
	listProjectsErr   error
	recordedLastID    string
	recordedLastName  string
	recordLastCalls   int
	versions          []VersionSummary
	text              VersionText
	listErr           error
	getErr            error
	submit            func(in DraftInput) (DraftResult, error)
	got               DraftInput
	templateDoc       TemplateDoc
	templateErr       error
	gotProjName       string
	checkReport       any
	checkErr          error
	gotCheckTxt       string
	gotCheckFil       string
	disableDefaultPrj bool

	unitsByProj          map[string][]UnitSummary
	removedUnitsByProj   map[string][]UnitSummary
	listUnitsErr         error
	recordedUnitProj     string
	recordedUnitID       string
	recordedUnitName     string
	recordedUnitArtifact string
	recordedUpdateProj   bool
	recordUnitCalls      int
	artVersions          []ArtifactVersionSummary
	artAcceptedVer       string
	artText              VersionText
	artListErr           error
	artGetErr            error
	artSubmit            func(in ArtifactDraftInput) (ArtifactDraftResult, error)
	gotArt               ArtifactDraftInput
	artTemplateDoc       TemplateDoc
	artTemplateErr       error
	artCheckReport       any
	artCheckErr          error

	protoListResult  PrototypeListResult
	protoListErr     error
	protoSubmit      func(in PrototypeSubmitInput) (PrototypeSubmitResult, error)
	gotProto         PrototypeSubmitInput
	protoSubmitCalls int
}

func (f *fakeService) ListProjects(context.Context, string) ([]ProjectSummary, error) {
	if f.listProjectsErr != nil {
		return nil, f.listProjectsErr
	}
	if f.projects != nil || f.disableDefaultPrj {
		return f.projects, nil
	}
	return []ProjectSummary{{ID: "p1", Name: "默认测试项目", BRDPageURL: "/?view=brd&project=p1"}}, nil
}

func (f *fakeService) LookupProject(_ context.Context, idOrName string) (ProjectLookup, error) {
	idOrName = strings.TrimSpace(idOrName)
	for _, p := range f.archived {
		if p.ID == idOrName || compactProjectLabel(normalizeProjectLabel(p.Name)) == compactProjectLabel(normalizeProjectLabel(idOrName)) || projectNameMatches(idOrName, p.Name) {
			return ProjectLookup{Found: true, Archived: true, Project: p}, nil
		}
	}
	list, _ := f.ListProjects(context.Background(), "")
	for _, p := range list {
		if p.ID == idOrName {
			return ProjectLookup{Found: true, Archived: false, Project: p}, nil
		}
	}
	return ProjectLookup{}, nil
}

func (f *fakeService) RecordLastProject(_ context.Context, projectID, projectName string) error {
	f.recordedLastID = projectID
	f.recordedLastName = projectName
	f.recordLastCalls++
	return nil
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

func (f *fakeService) ListUnits(_ context.Context, project string) ([]UnitSummary, error) {
	if f.listUnitsErr != nil {
		return nil, f.listUnitsErr
	}
	if f.unitsByProj != nil {
		return f.unitsByProj[project], nil
	}
	return nil, nil
}

func (f *fakeService) LookupUnit(_ context.Context, project, idCodeOrName string) (UnitLookup, error) {
	idCodeOrName = strings.TrimSpace(idCodeOrName)
	for _, u := range f.removedUnitsByProj[project] {
		if u.ID == idCodeOrName || strings.EqualFold(u.Code, idCodeOrName) ||
			compactProjectLabel(normalizeProjectLabel(u.Name)) == compactProjectLabel(normalizeProjectLabel(idCodeOrName)) ||
			UnitNameMatches(idCodeOrName, u.Name) {
			return UnitLookup{Found: true, Removed: true, Unit: u}, nil
		}
	}
	for _, u := range f.unitsByProj[project] {
		if u.ID == idCodeOrName {
			return UnitLookup{Found: true, Removed: false, Unit: u}, nil
		}
	}
	return UnitLookup{}, nil
}

func (f *fakeService) RecordLastUnit(_ context.Context, projectID, projectName, unitID, unitName, artifact string, updateProject bool) error {
	f.recordedUnitProj = projectID
	f.recordedLastName = projectName
	f.recordedUnitID = unitID
	f.recordedUnitName = unitName
	f.recordedUnitArtifact = artifact
	f.recordedUpdateProj = updateProject
	f.recordUnitCalls++
	return nil
}

func (f *fakeService) ListArtifactVersions(_ context.Context, _, _, _ string) ([]ArtifactVersionSummary, string, error) {
	return f.artVersions, f.artAcceptedVer, f.artListErr
}

func (f *fakeService) GetArtifactVersion(_ context.Context, _, _, _, _ string) (VersionText, error) {
	return f.artText, f.artGetErr
}

func (f *fakeService) SubmitArtifactDraft(_ context.Context, project, unit, artifact string, in ArtifactDraftInput) (ArtifactDraftResult, error) {
	in.Project, in.Unit, in.Artifact = project, unit, artifact
	f.gotArt = in
	if f.artSubmit != nil {
		return f.artSubmit(in)
	}
	return ArtifactDraftResult{
		Project: project, Unit: unit, Artifact: artifact,
		V: "1.0.1", Status: "draft", Source: "WorkBuddy",
	}, nil
}

func (f *fakeService) GetArtifactTemplate(_ context.Context, artifact, unitName string) (TemplateDoc, error) {
	if f.artTemplateErr != nil {
		return TemplateDoc{}, f.artTemplateErr
	}
	if f.artTemplateDoc.Version != "" {
		return f.artTemplateDoc, nil
	}
	return TemplateDoc{
		Artifact: artifact,
		Version:  artifact + "-template-v1",
		Filename: "i3-" + artifact + "-template.md",
		Markdown: "# " + unitName + " · " + strings.ToUpper(artifact),
	}, nil
}

func (f *fakeService) CheckArtifactTemplate(_ context.Context, artifact, text, file string) (any, error) {
	f.gotCheckTxt = text
	f.gotCheckFil = file
	if f.artCheckErr != nil {
		return nil, f.artCheckErr
	}
	if f.artCheckReport != nil {
		return f.artCheckReport, nil
	}
	return map[string]any{"artifact": artifact, "ready": true, "complete": true}, nil
}

func (f *fakeService) ListPrototypes(_ context.Context, project, unit string) (PrototypeListResult, error) {
	if f.protoListErr != nil {
		return PrototypeListResult{}, f.protoListErr
	}
	res := f.protoListResult
	res.Project = project
	res.ProjectID = project
	res.Unit = unit
	res.UnitID = unit
	return res, nil
}

func (f *fakeService) SubmitPrototype(_ context.Context, project, unit string, in PrototypeSubmitInput) (PrototypeSubmitResult, error) {
	in.Project, in.Unit = project, unit
	f.gotProto = in
	f.protoSubmitCalls++
	if f.protoSubmit != nil {
		return f.protoSubmit(in)
	}
	ver := ""
	status := "imported"
	if in.Deliver {
		ver = "1.0.1"
		status = "draft"
	}
	return PrototypeSubmitResult{
		Project: project, Unit: unit, Seq: 1, FileName: in.FileName, Title: in.Title,
		MediaType: "text/html", Size: 128, Digest: "sha256:fake",
		Version: ver, Status: status, Delivered: in.Deliver, Source: "WorkBuddy",
	}, nil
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
	for _, want := range []string{
		ToolListProjects, ToolListBRDVersions, ToolGetBRDVersion, ToolSubmitBRDDraft, ToolGetBRDTemplate, ToolCheckBRDTemplate,
		ToolListUnits, ToolListArtifactVersions, ToolGetArtifactVersion, ToolSubmitArtifactDraft, ToolGetArtifactTemplate, ToolCheckArtifactTemplate,
		ToolListPrototypes, ToolSubmitPrototype,
	} {
		if !names[want] {
			t.Fatalf("tools/list 缺 %s：%v", want, names)
		}
	}
	if len(tools) != 14 {
		t.Fatalf("应有 14 个工具，实际 %d", len(tools))
	}
	if names["create_project"] || names["create_unit"] {
		t.Fatal("MCP 严禁暴露 create_project 或 create_unit")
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

func TestAdversarialProjectNameMatchingAndLooksLikeID(t *testing.T) {
	// P1-3：looksLikeProjectID 覆盖 newID("p") 全字母 hex、数字 ID、显式前缀 ID，且不误伤英文项目名简称。
	for _, idLike := range []string{"p1", "p9999", "p7e69", "pface", "pfeed", "pcafe", "pbeef", "pdead", "p-mcp-b", "p_zero_1"} {
		if !looksLikeProjectID(normalizeProjectLabel(idLike)) {
			t.Fatalf("应识别 %q 为项目 ID 形态", idLike)
		}
	}
	for _, notID := range []string{"Portal-2026", "park-v2", "pay-2026", "GinSpace", "p"} {
		if looksLikeProjectID(normalizeProjectLabel(notID)) {
			t.Fatalf("不应把正常名称 %q 误判为项目 ID", notID)
		}
	}

	// P1-1 & P1-2 & P1-3：覆盖盲审全部 27+ 组正反向对抗用例。
	const ginActual = "GinSpace（锦域）园区版-WorkBuddy接入"
	cases := []struct {
		name   string
		input  string
		actual string
		want   bool
	}{
		// 必须通过
		{"完整名精确匹配", ginActual, ginActual, true},
		{"带书名号与半角括号", "《GinSpace(锦域)园区版-WorkBuddy接入》", ginActual, true},
		{"去尾部接入后缀主干", "GinSpace（锦域）园区版", ginActual, true},
		{"去括号别名与尾缀简称", "GinSpace 园区版", ginActual, true},
		{"英文项目简称不被误判ID", "Portal-2026", "Portal-2026 园区版", true},
		{"短中文完整精确匹配", "智慧园区管理平台", "智慧园区管理平台", true},
		// 必须拒绝（共享品牌/公共后缀/通用词/跨词边界/倒序/重复词/兄弟项目/全字母hex ID）
		{"共享品牌前缀 GinSpace", "GinSpace", ginActual, false},
		{"共享后缀 WorkBuddy", "WorkBuddy", ginActual, false},
		{"共享后缀 WorkBuddy接入", "WorkBuddy接入", ginActual, false},
		{"跳过区分词拼后缀", "GinSpace WorkBuddy", ginActual, false},
		{"仅品牌+别名不含版本", "GinSpace（锦域）", ginActual, false},
		{"通用后缀 管理平台", "管理平台", "智慧园区管理平台", false},
		{"跳跃通用双词 智慧 平台", "智慧 平台", "智慧园区管理平台", false},
		{"跨词边界子串 space锦域园", "space锦域园", ginActual, false},
		{"倒序词串", "接入 园区版 GinSpace", ginActual, false},
		{"重复短词 园区×4", "园区 园区 园区 园区", ginActual, false},
		{"重复单字 版×8", "版 版 版 版 版 版 版 版", ginActual, false},
		{"重复字母 a×8", "a a a a a a a a", ginActual, false},
		{"重复词 平台×2", "平台 平台", "智慧园区管理平台", false},
		{"兄弟项目 供热版全称", "GinSpace（锦域）供热版", ginActual, false},
		{"兄弟项目 供热版简称", "GinSpace 供热版", ginActual, false},
		{"全字母 hex ID pface", "pface", "DeepFace Studio", false},
		{"全字母 hex ID pfeed", "pfeed", "AppFeed", false},
		{"全字母 hex ID pcafe", "pcafe", "ShopCafe", false},
		{"全字母 hex ID pbeef", "pbeef", "TopBeef Market", false},
		{"单字或短词", "园区", ginActual, false},
		{"空书名号", "《》", ginActual, false},
	}
	for _, tc := range cases {
		if got := projectNameMatches(tc.input, tc.actual); got != tc.want {
			t.Fatalf("[%s] projectNameMatches(%q, %q) = %v, want %v", tc.name, tc.input, tc.actual, got, tc.want)
		}
	}
}

func TestUnboundScopeConflictAndMCPExternalPriority(t *testing.T) {
	// P2-1：无绑定范围（scope.Project==""）且 project 与 projectName 冲突时必须返回 -32602，不静默丢弃。
	svc := &fakeService{
		versions: []VersionSummary{
			{V: "v0.1", St: "superseded", Words: 40, External: &ExternalRef{Source: "mcp", ID: "mcp-doc-1", Version: "1.0.2"}},
			{V: "v0.2", St: "draft", Words: 90, External: &ExternalRef{Source: "cx01", ID: "feishu-doc-99", Version: "rev-88"}},
		},
	}
	s := newServer(svc)
	_, out := call(t, s, 1, MethodToolsCall, map[string]any{
		"name":      ToolListBRDVersions,
		"arguments": map[string]any{"project": "p1", "projectName": "p2"},
	}, Scope{})
	if code := errCode(t, out); code != CodeInvalidParams {
		t.Fatalf("无绑定范围下 project 与 projectName 冲突应返回 -32602，实际 %d (%v)", code, out)
	}

	// P2-2：list_brd_versions 提取 latestExternal* 时优先取 source=="mcp"，不被其它连接器（如 cx01）误导。
	rec, out := call(t, s, 2, MethodToolsCall, map[string]any{
		"name":      ToolListBRDVersions,
		"arguments": map[string]any{},
	}, Scope{TokenID: "mt01", Project: "p1", ProjectName: "测试项目"})
	if rec.Code != http.StatusOK || out["error"] != nil {
		t.Fatalf("list 应成功：%d %v", rec.Code, out)
	}
	txt := out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var listResp map[string]any
	if err := json.Unmarshal([]byte(txt), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp["latestExternalId"] != "mcp-doc-1" || listResp["latestExternalVersion"] != "1.0.2" {
		t.Fatalf("应优先选取 mcp 外部版本而非 cx01，实际：%v", listResp)
	}

	// 仅存在非 mcp 连接器外部记录时，latestExternal* 应留空不误导。
	svc.versions = []VersionSummary{
		{V: "v0.1", St: "draft", Words: 90, External: &ExternalRef{Source: "cx01", ID: "feishu-doc-99", Version: "rev-88"}},
	}
	_, out = call(t, s, 3, MethodToolsCall, map[string]any{
		"name":      ToolListBRDVersions,
		"arguments": map[string]any{},
	}, Scope{TokenID: "mt01", Project: "p1", ProjectName: "测试项目"})
	txt = out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var listOnlyOther map[string]any
	if err := json.Unmarshal([]byte(txt), &listOnlyOther); err != nil {
		t.Fatal(err)
	}
	if _, hasID := listOnlyOther["latestExternalId"]; hasID {
		t.Fatalf("仅存在非 mcp 来源时不应返回 latestExternalId：%v", listOnlyOther)
	}
}

func TestPlatformTokenRoutingAndListProjects(t *testing.T) {
	svc := &fakeService{
		projects: []ProjectSummary{
			{ID: "p-a", Name: "GinSpace（锦域）园区版", WorkspaceName: "智慧园区", LatestBRDVersion: "v0.2", BRDPageURL: "https://i3.example.com/?view=brd&project=p-a"},
			{ID: "p-b", Name: "供应链协同平台", WorkspaceName: "企业服务", BRDPageURL: "https://i3.example.com/?view=brd&project=p-b"},
			{ID: "p-dup1", Name: "智慧园区管理平台", WorkspaceName: "华东区", BRDPageURL: "https://i3.example.com/?view=brd&project=p-dup1"},
			{ID: "p-dup2", Name: "智慧园区管理平台", WorkspaceName: "华南区", BRDPageURL: "https://i3.example.com/?view=brd&project=p-dup2"},
		},
		archived: []ProjectSummary{
			{ID: "p-arch", Name: "已归档老项目"},
		},
		versions: []VersionSummary{{V: "v0.1", St: "draft", Words: 20}},
		text:     VersionText{V: "v0.1", St: "draft", Text: "# 正文"},
	}
	s := newServer(svc)
	allScope := Scope{TokenID: "mt-all", Mode: ScopeAll}

	// 1) list_projects：全项目令牌可见全部 4 个，支持 query 筛选；有 lastProject 时置顶。
	rec, out := call(t, s, 1, MethodToolsCall, map[string]any{
		"name": ToolListProjects, "arguments": map[string]any{},
	}, Scope{TokenID: "mt-all", Mode: ScopeAll, LastProject: "p-b"})
	if rec.Code != http.StatusOK || out["error"] != nil {
		t.Fatalf("list_projects 应成功：%d %v", rec.Code, out)
	}
	txt := out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var lp struct {
		TokenScope       string           `json:"tokenScope"`
		LastProject      string           `json:"lastProject"`
		LastProjectValid bool             `json:"lastProjectValid"`
		Total            int              `json:"total"`
		Projects         []ProjectSummary `json:"projects"`
	}
	if err := json.Unmarshal([]byte(txt), &lp); err != nil {
		t.Fatal(err)
	}
	if lp.TokenScope != ScopeAll || lp.Total != 4 || !lp.LastProjectValid || lp.Projects[0].ID != "p-b" || !lp.Projects[0].IsLastProject {
		t.Fatalf("list_projects 置顶或元数据不对：%+v", lp)
	}

	// query 筛选。
	_, out = call(t, s, 2, MethodToolsCall, map[string]any{
		"name": ToolListProjects, "arguments": map[string]any{"query": "供应链"},
	}, allScope)
	txt = out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var lpQ struct {
		Total    int              `json:"total"`
		Matched  int              `json:"matched"`
		Projects []ProjectSummary `json:"projects"`
	}
	if err := json.Unmarshal([]byte(txt), &lpQ); err != nil {
		t.Fatal(err)
	}
	if lpQ.Total != 4 || lpQ.Matched != 1 || lpQ.Projects[0].ID != "p-b" {
		t.Fatalf("list_projects query 筛选不对：%+v", lpQ)
	}

	// 存量单项目令牌调用 list_projects：只返回绑定项目，绝不泄漏其他项目。
	_, out = call(t, s, 3, MethodToolsCall, map[string]any{
		"name": ToolListProjects, "arguments": map[string]any{},
	}, Scope{TokenID: "mt-leg", Mode: ScopeProject, Project: "p-a", ProjectName: "GinSpace（锦域）园区版"})
	txt = out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if strings.Contains(txt, "供应链协同平台") || !strings.Contains(txt, "p-a") {
		t.Fatalf("单项目令牌 list_projects 泄漏了其他项目：%s", txt)
	}

	// 2) 首次无参推送 → PROJECT_SELECTION_REQUIRED + 已有项目列表，且不落账。
	svc.got = DraftInput{}
	_, out = call(t, s, 4, MethodToolsCall, map[string]any{
		"name": ToolSubmitBRDDraft, "arguments": map[string]any{"text": "# 初稿"},
	}, allScope)
	res := out["result"].(map[string]any)
	if res["isError"] != true {
		t.Fatalf("首次无参应返回引导错误：%v", res)
	}
	txt = res["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(txt, ErrCodeProjectSelectionRequired) || !strings.Contains(txt, "供应链协同平台") || svc.got.Text != "" {
		t.Fatalf("首次无参引导应含项目列表且不调用提交：%s", txt)
	}

	// 3) 显式简称推送成功 → 必显项目名称、routedFrom=explicit、触发 RecordLastProject。
	svc.recordLastCalls = 0
	_, out = call(t, s, 5, MethodToolsCall, map[string]any{
		"name": ToolSubmitBRDDraft, "arguments": map[string]any{"project": "GinSpace 园区版", "text": "# 园区 BRD"},
	}, allScope)
	txt = out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var dr DraftResult
	if err := json.Unmarshal([]byte(txt), &dr); err != nil {
		t.Fatal(err)
	}
	if dr.Project != "p-a" || dr.ProjectName != "GinSpace（锦域）园区版" || dr.RoutedFrom != RouteExplicit || dr.UsedLastProject {
		t.Fatalf("显式推送回执不对：%+v", dr)
	}
	if !strings.Contains(dr.Message, "GinSpace（锦域）园区版") || svc.recordedLastID != "p-a" || svc.recordLastCalls != 1 {
		t.Fatalf("回执须含项目名且更新 lastProject：msg=%q last=%s calls=%d", dr.Message, svc.recordedLastID, svc.recordLastCalls)
	}

	// 4) 后续无参推送（A 方案）→ 自动沿用 lastProject，回执标 usedLastProject=true 且醒目显项目名。
	withLast := Scope{TokenID: "mt-all", Mode: ScopeAll, LastProject: "p-a", LastProjectName: "GinSpace（锦域）园区版"}
	_, out = call(t, s, 6, MethodToolsCall, map[string]any{
		"name": ToolSubmitBRDDraft, "arguments": map[string]any{"text": "# 二稿"},
	}, withLast)
	txt = out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if err := json.Unmarshal([]byte(txt), &dr); err != nil {
		t.Fatal(err)
	}
	if dr.Project != "p-a" || dr.RoutedFrom != RouteLastProject || !dr.UsedLastProject || !strings.Contains(dr.Message, "沿用上次推送的项目「GinSpace（锦域）园区版」") {
		t.Fatalf("沿用 lastProject 回执不对：%+v", dr)
	}

	// 5) 只读调用其他项目（list_brd_versions / get_brd_version）绝不修改 lastProject。
	callsBeforeRead := svc.recordLastCalls
	_, out = call(t, s, 7, MethodToolsCall, map[string]any{
		"name": ToolListBRDVersions, "arguments": map[string]any{"project": "供应链协同平台"},
	}, withLast)
	if out["result"].(map[string]any)["isError"] == true {
		t.Fatalf("只读 list_brd_versions 应成功：%v", out)
	}
	_, out = call(t, s, 8, MethodToolsCall, map[string]any{
		"name": ToolGetBRDVersion, "arguments": map[string]any{"project": "供应链协同平台", "version": "v0.1"},
	}, withLast)
	if out["result"].(map[string]any)["isError"] == true {
		t.Fatalf("只读 get_brd_version 应成功：%v", out)
	}
	if svc.recordLastCalls != callsBeforeRead {
		t.Fatalf("只读工具不得修改 lastProject：before=%d after=%d", callsBeforeRead, svc.recordLastCalls)
	}

	// 6) 多命中歧义 → AMBIGUOUS_PROJECT，零落写。
	svc.got = DraftInput{}
	_, out = call(t, s, 9, MethodToolsCall, map[string]any{
		"name": ToolSubmitBRDDraft, "arguments": map[string]any{"project": "智慧园区管理平台", "text": "# 歧义"},
	}, withLast)
	txt = out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if out["result"].(map[string]any)["isError"] != true || !strings.Contains(txt, ErrCodeAmbiguousProject) || !strings.Contains(txt, "华东区") || !strings.Contains(txt, "华南区") || svc.got.Text != "" {
		t.Fatalf("多命中应返回 AMBIGUOUS_PROJECT 且零落写：%s", txt)
	}

	// 7) 0 命中（含全字母 hex ID pface）→ PROJECT_NOT_FOUND，严禁自动新建项目。
	_, out = call(t, s, 10, MethodToolsCall, map[string]any{
		"name": ToolSubmitBRDDraft, "arguments": map[string]any{"project": "pface", "text": "# 不存在"},
	}, withLast)
	txt = out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if out["result"].(map[string]any)["isError"] != true || !strings.Contains(txt, ErrCodeProjectNotFound) || !strings.Contains(txt, "不支持自动新建项目") {
		t.Fatalf("不存在项目应返回 PROJECT_NOT_FOUND：%s", txt)
	}

	// 8) 显式指定已归档项目 → PROJECT_ARCHIVED。
	_, out = call(t, s, 11, MethodToolsCall, map[string]any{
		"name": ToolSubmitBRDDraft, "arguments": map[string]any{"project": "p-arch", "text": "# 归档"},
	}, withLast)
	txt = out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if out["result"].(map[string]any)["isError"] != true || !strings.Contains(txt, ErrCodeProjectArchived) {
		t.Fatalf("已归档项目应返回 PROJECT_ARCHIVED：%s", txt)
	}

	// 9) lastProject 已归档/失效时无参推送 → LAST_PROJECT_UNAVAILABLE，绝不盲推。
	svc.got = DraftInput{}
	staleLast := Scope{TokenID: "mt-all", Mode: ScopeAll, LastProject: "p-arch", LastProjectName: "已归档老项目"}
	_, out = call(t, s, 12, MethodToolsCall, map[string]any{
		"name": ToolSubmitBRDDraft, "arguments": map[string]any{"text": "# 失效沿用"},
	}, staleLast)
	txt = out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if out["result"].(map[string]any)["isError"] != true || !strings.Contains(txt, ErrCodeLastProjectUnavailable) || !strings.Contains(txt, "已归档老项目") || svc.got.Text != "" {
		t.Fatalf("失效 lastProject 应返回 LAST_PROJECT_UNAVAILABLE 且零落写：%s", txt)
	}

	// 10) project 与 projectName 指向不同项目 → -32602。
	_, out = call(t, s, 13, MethodToolsCall, map[string]any{
		"name": ToolSubmitBRDDraft, "arguments": map[string]any{"project": "p-a", "projectName": "供应链协同平台", "text": "# 冲突"},
	}, withLast)
	if code := errCode(t, out); code != CodeInvalidParams {
		t.Fatalf("project 与 projectName 指向不同项目应返回 -32602，实际 %d (%v)", code, out)
	}

	// 11) 未来 AllowedProjects 白名单拦截 → 403 / -32002。
	wlScope := Scope{TokenID: "mt-wl", Mode: ScopeAll, AllowedProjects: []string{"p-a"}}
	rec, out = call(t, s, 14, MethodToolsCall, map[string]any{
		"name": ToolSubmitBRDDraft, "arguments": map[string]any{"project": "p-b", "text": "# 越白名单"},
	}, wlScope)
	if rec.Code != http.StatusForbidden || errCode(t, out) != CodeForbidden {
		t.Fatalf("白名单外项目应返回 403 / -32002，实际 %d %v", rec.Code, out)
	}

	// 12) 无活跃项目时首次无参 → NO_PROJECTS_AVAILABLE。
	emptySvc := &fakeService{disableDefaultPrj: true}
	emptySrv := newServer(emptySvc)
	_, out = call(t, emptySrv, 15, MethodToolsCall, map[string]any{
		"name": ToolSubmitBRDDraft, "arguments": map[string]any{"text": "# 空平台"},
	}, allScope)
	txt = out["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if out["result"].(map[string]any)["isError"] != true || !strings.Contains(txt, ErrCodeNoProjectsAvailable) {
		t.Fatalf("无活跃项目应返回 NO_PROJECTS_AVAILABLE：%s", txt)
	}
}