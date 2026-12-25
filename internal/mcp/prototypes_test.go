package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestPrototypeToolsRoutingAndValidation(t *testing.T) {
	svc := &fakeService{
		projects: []ProjectSummary{
			{ID: "p1", Name: "智慧园区", BRDPageURL: "/?view=brd&project=p1"},
			{ID: "p2", Name: "医疗平台", BRDPageURL: "/?view=brd&project=p2"},
		},
		unitsByProj: map[string][]UnitSummary{
			"p1": {
				{
					ID: "pbc-01", Name: "设备与物联域", Code: "PBC-01", Kind: "pbc",
					PRDPageURL: "/?view=plan&project=p1&unit=pbc-01&artifact=prd",
					ATPageURL:  "/?view=plan&project=p1&unit=pbc-01&artifact=at",
					ADPageURL:  "/?view=plan&project=p1&unit=pbc-01&artifact=ad",
					ProtoPageURL: "/?view=proto&project=p1&unit=pbc-01",
				},
				{
					ID: "pbc-02", Name: "能碳管理域", Code: "PBC-02", Kind: "pbc",
					ADPageURL:    "/?view=plan&project=p1&unit=pbc-02&artifact=ad",
					ProtoPageURL: "/?view=proto&project=p1&unit=pbc-02",
				},
			},
		},
		protoListResult: PrototypeListResult{
			Prototypes: []PrototypeItemSummary{
				{Seq: 3, FileName: "meter.html", Title: "计量管理", MediaType: "text/html", Size: 512, Delivered: true, Version: "1.0.1", Status: "draft"},
			},
			LatestDeliveryVersion: "1.0.1",
			LatestSeq:             3,
		},
	}
	s := newServer(svc)
	allScope := Scope{Mode: ScopeAll}
	callTool := func(t *testing.T, s *Server, name string, args map[string]any, sc Scope) (any, map[string]any) {
		t.Helper()
		return call(t, s, 1, MethodToolsCall, map[string]any{"name": name, "arguments": args}, sc)
	}
	toolCallContent := func(t *testing.T, out map[string]any) (string, bool) {
		t.Helper()
		res, ok := out["result"].(map[string]any)
		if !ok {
			t.Fatalf("期望 JSON-RPC result，实际 %+v", out)
		}
		isErr, _ := res["isError"].(bool)
		content := res["content"].([]any)
		return content[0].(map[string]any)["text"].(string), isErr
	}

	// 1. list_prototypes 首次不指定项目 → PROJECT_SELECTION_REQUIRED（零改偏好）
	_, out := callTool(t, s, ToolListPrototypes, map[string]any{}, allScope)
	text, isErr := toolCallContent(t, out)
	if !isErr || !strings.Contains(text, ErrCodeProjectSelectionRequired) {
		t.Fatalf("未指定项目应引导选择：%v %s", isErr, text)
	}

	// 2. list_prototypes 指定项目不指定单元 → UNIT_SELECTION_REQUIRED
	_, out = callTool(t, s, ToolListPrototypes, map[string]any{"project": "智慧园区"}, allScope)
	text, isErr = toolCallContent(t, out)
	if !isErr || !strings.Contains(text, ErrCodeUnitSelectionRequired) {
		t.Fatalf("未指定单元应引导选择：%v %s", isErr, text)
	}

	// 3. list_prototypes 显式指定项目和单元 → 成功返回原型清单与链接，且只读不更新偏好
	_, out = callTool(t, s, ToolListPrototypes, map[string]any{"project": "智慧园区", "unit": "设备与物联域"}, allScope)
	text, isErr = toolCallContent(t, out)
	if isErr {
		t.Fatalf("list_prototypes 失败：%s", text)
	}
	var listRes PrototypeListResult
	if err := json.Unmarshal([]byte(text), &listRes); err != nil {
		t.Fatal(err)
	}
	if listRes.Total != 1 || listRes.ProtoPageURL != "/?view=proto&project=p1&unit=pbc-01" || listRes.DetailADPageURL != "/?view=plan&project=p1&unit=pbc-01&artifact=ad" {
		t.Fatalf("list_prototypes 回执异常：%+v", listRes)
	}
	if svc.recordUnitCalls != 0 || svc.recordLastCalls != 0 {
		t.Fatalf("list_prototypes 只读工具不得修改偏好：%d / %d", svc.recordUnitCalls, svc.recordLastCalls)
	}

	// 4. submit_prototype 缺少 fileName / 缺少内容 / 同时传 html 与 contentBase64 → -32602
	_, out = callTool(t, s, ToolSubmitPrototype, map[string]any{"project": "智慧园区", "unit": "PBC-01", "html": "<html></html>"}, allScope)
	if code := errCode(t, out); code != CodeInvalidParams {
		t.Fatalf("缺 fileName 应返回 -32602，实际 %d", code)
	}
	_, out = callTool(t, s, ToolSubmitPrototype, map[string]any{"project": "智慧园区", "unit": "PBC-01", "fileName": "a.html"}, allScope)
	if code := errCode(t, out); code != CodeInvalidParams {
		t.Fatalf("缺内容应返回 -32602，实际 %d", code)
	}
	_, out = callTool(t, s, ToolSubmitPrototype, map[string]any{
		"project": "智慧园区", "unit": "PBC-01", "fileName": "a.html",
		"html": "<html></html>", "contentBase64": "PGh0bWw+PC9odG1sPg==",
	}, allScope)
	if code := errCode(t, out); code != CodeInvalidParams {
		t.Fatalf("同时传 html 与 contentBase64 应返回 -32602，实际 %d", code)
	}

	// 5. submit_prototype 默认 deliver=true，回执含 protoPageUrl / detailAdPageUrl / nextStep，并记录 lastArtifact="proto"
	_, out = callTool(t, s, ToolSubmitPrototype, map[string]any{
		"project":  "智慧园区",
		"unit":     "PBC-01",
		"fileName": "dashboard.html",
		"label":    "监控总览",
		"html":     "<!doctype html><html><body><h1>监控总览</h1></body></html>",
	}, allScope)
	text, isErr = toolCallContent(t, out)
	if isErr {
		t.Fatalf("submit_prototype 失败：%s", text)
	}
	var subRes PrototypeSubmitResult
	if err := json.Unmarshal([]byte(text), &subRes); err != nil {
		t.Fatal(err)
	}
	if !svc.gotProto.Deliver || svc.gotProto.Title != "监控总览" {
		t.Fatalf("默认应 deliver=true 且支持 label 别名：%+v", svc.gotProto)
	}
	if !subRes.Delivered || subRes.Version != "1.0.1" || subRes.ProjectAutoResolved || subRes.UnitAutoResolved {
		t.Fatalf("submit_prototype 回执字段不对：%+v", subRes)
	}
	if subRes.ProtoPageURL != "/?view=proto&project=p1&unit=pbc-01" || subRes.DetailADPageURL != "/?view=plan&project=p1&unit=pbc-01&artifact=ad" || subRes.NextStep == "" {
		t.Fatalf("回执缺少页面链接或 nextStep：%+v", subRes)
	}
	if svc.recordedUnitProj != "p1" || svc.recordedUnitID != "pbc-01" || svc.recordedUnitArtifact != "proto" || !svc.recordedUpdateProj {
		t.Fatalf("应记录 LastUnitsByProject 且 lastArtifact=proto：proj=%s unit=%s art=%s upd=%v",
			svc.recordedUnitProj, svc.recordedUnitID, svc.recordedUnitArtifact, svc.recordedUpdateProj)
	}

	// 6. 沿用上次项目与单元：projectAutoResolved=true, unitAutoResolved=true, deliver=false
	reusedScope := Scope{
		Mode:                   ScopeAll,
		LastProject:            "p1",
		LastProjectName:        "智慧园区",
		LastUnitsByProject:     map[string]string{"p1": "pbc-01"},
		LastUnitNamesByProject: map[string]string{"p1": "设备与物联域"},
	}
	_, out = callTool(t, s, ToolSubmitPrototype, map[string]any{
		"fileName": "draft.html",
		"content":  "<!doctype html><html><body>草稿</body></html>",
		"deliver":  false,
	}, reusedScope)
	text, isErr = toolCallContent(t, out)
	if isErr {
		t.Fatalf("沿用路由 submit_prototype 失败：%s", text)
	}
	var sub2 PrototypeSubmitResult
	_ = json.Unmarshal([]byte(text), &sub2)
	if !sub2.ProjectAutoResolved || !sub2.UnitAutoResolved || !sub2.UsedLastProject || !sub2.UsedLastUnit || sub2.Delivered {
		t.Fatalf("沿用路由与 deliver=false 回执不对：%+v", sub2)
	}

	// 7. 单项目令牌跨项目调用 list_prototypes / submit_prototype 必须返回 403
	singleScope := Scope{Mode: ScopeProject, Project: "p1", ProjectName: "智慧园区"}
	rec, out := call(t, s, 91, MethodToolsCall, map[string]any{
		"name":      ToolListPrototypes,
		"arguments": map[string]any{"project": "p2", "unit": "pbc-01"},
	}, singleScope)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("单项目令牌跨项目 list_prototypes 应 403，实际 %d %+v", rec.Code, out)
	}
	rec, out = call(t, s, 92, MethodToolsCall, map[string]any{
		"name":      ToolSubmitPrototype,
		"arguments": map[string]any{"project": "p2", "unit": "pbc-01", "fileName": "x.html", "html": "<html></html>"},
	}, singleScope)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("单项目令牌跨项目 submit_prototype 应 403，实际 %d %+v", rec.Code, out)
	}
}
