package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func decodeToolJSON(t *testing.T, out map[string]any) (map[string]any, bool) {
	t.Helper()
	res, ok := out["result"].(map[string]any)
	if !ok {
		t.Fatalf("期望 JSON-RPC result，实际 %+v", out)
	}
	isErr, _ := res["isError"].(bool)
	content := res["content"].([]any)
	text := content[0].(map[string]any)["text"].(string)
	var m map[string]any
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		t.Fatalf("工具返回不是合法 JSON：%v\n原文：%s", err, text)
	}
	return m, isErr
}

func TestUnitTwoLevelRoutingMatrix(t *testing.T) {
	svc := &fakeService{
		projects: []ProjectSummary{
			{ID: "p1", Name: "智慧园区平台", BRDPageURL: "/?view=brd&project=p1"},
			{ID: "p2", Name: "空单元项目", BRDPageURL: "/?view=brd&project=p2"},
			{ID: "p3", Name: "单单元项目", BRDPageURL: "/?view=brd&project=p3"},
		},
		unitsByProj: map[string][]UnitSummary{
			"p1": {
				{
					ID: "pbc-00112233", Name: "设备与物联域", Code: "PBC-DEV", Kind: "pbc", KindLabel: "PBC",
					PRDPageURL: "/?view=plan&project=p1&unit=pbc-00112233&artifact=prd",
					ATPageURL:  "/?view=plan&project=p1&unit=pbc-00112233&artifact=at",
				},
				{
					ID: "pbc-44556677", Name: "设备与安全域", Code: "PBC-SEC", Kind: "pbc", KindLabel: "PBC",
					PRDPageURL: "/?view=plan&project=p1&unit=pbc-44556677&artifact=prd",
					ATPageURL:  "/?view=plan&project=p1&unit=pbc-44556677&artifact=at",
				},
				{
					ID: "agent-ops", Name: "巡检助手", Code: "AGT-OPS", Kind: "agent", KindLabel: "Agent",
				},
			},
			"p2": {},
			"p3": {
				{
					ID: "sole-pbc", Name: "收费中心", Code: "PBC-FEE", Kind: "pbc", KindLabel: "PBC",
					PRDPageURL: "/?view=plan&project=p3&unit=sole-pbc&artifact=prd",
					ATPageURL:  "/?view=plan&project=p3&unit=sole-pbc&artifact=at",
				},
			},
		},
		removedUnitsByProj: map[string][]UnitSummary{
			"p1": {{ID: "old-unit", Name: "已作废工单域", Code: "PBC-OLD", Kind: "pbc"}},
		},
	}
	srv := newServer(svc)

	t.Run("first call without project returns PROJECT_SELECTION_REQUIRED even if unit given", func(t *testing.T) {
		_, out := call(t, srv, 1, MethodToolsCall, map[string]any{
			"name": ToolSubmitArtifactDraft,
			"arguments": map[string]any{
				"unit": "设备与物联域", "artifact": "prd", "text": "# PRD\n内容",
			},
		}, Scope{Mode: ScopeAll, TokenID: "mt01"})
		body, isErr := decodeToolJSON(t, out)
		if !isErr || body["code"] != ErrCodeProjectSelectionRequired {
			t.Fatalf("首次缺项目应先选项目，不能跨平台盲搜 unit：isErr=%v body=%+v", isErr, body)
		}
		if svc.recordUnitCalls != 0 {
			t.Fatalf("失败引导不应写偏好")
		}
	})

	t.Run("no units available returns NO_UNITS_AVAILABLE", func(t *testing.T) {
		_, out := call(t, srv, 2, MethodToolsCall, map[string]any{
			"name": ToolSubmitArtifactDraft,
			"arguments": map[string]any{
				"project": "空单元项目", "artifact": "prd", "text": "# PRD\n内容",
			},
		}, Scope{Mode: ScopeAll, TokenID: "mt01"})
		body, isErr := decodeToolJSON(t, out)
		if !isErr || body["code"] != ErrCodeNoUnitsAvailable {
			t.Fatalf("0 单元应返回 NO_UNITS_AVAILABLE：isErr=%v body=%+v", isErr, body)
		}
	})

	t.Run("single unit first call still requires confirmation with soleUnit=true (scenario 10b)", func(t *testing.T) {
		_, out := call(t, srv, 3, MethodToolsCall, map[string]any{
			"name": ToolSubmitArtifactDraft,
			"arguments": map[string]any{
				"project": "单单元项目", "artifact": "prd", "text": "# PRD\n内容",
			},
		}, Scope{Mode: ScopeAll, TokenID: "mt01"})
		body, isErr := decodeToolJSON(t, out)
		if !isErr || body["code"] != ErrCodeUnitSelectionRequired || body["soleUnit"] != true {
			t.Fatalf("单单元首次未指定应返回 UNIT_SELECTION_REQUIRED + soleUnit=true：isErr=%v body=%+v", isErr, body)
		}
	})

	t.Run("explicit project + unit submits draft and prints full receipt + updates prefs", func(t *testing.T) {
		svc.recordUnitCalls = 0
		_, out := call(t, srv, 4, MethodToolsCall, map[string]any{
			"name": ToolSubmitArtifactDraft,
			"arguments": map[string]any{
				"project": "智慧园区平台", "unit": "PBC-DEV", "artifact": "prd", "text": "# PRD\n内容",
			},
		}, Scope{Mode: ScopeAll, TokenID: "mt01"})
		body, isErr := decodeToolJSON(t, out)
		if isErr {
			t.Fatalf("显式提交应成功，实际 %+v", body)
		}
		if body["projectName"] != "智慧园区平台" || body["unitName"] != "设备与物联域" ||
			body["artifactLabel"] != "PRD" || body["version"] != "1.0.1" ||
			body["artifactPageUrl"] != "/?view=plan&project=p1&unit=pbc-00112233&artifact=prd" {
			t.Fatalf("回执字段不全：%+v", body)
		}
		msg := body["message"].(string)
		if !strings.Contains(msg, "智慧园区平台") || !strings.Contains(msg, "设备与物联域") || !strings.Contains(msg, "PRD") {
			t.Fatalf("回执消息未醒目展示项目名+单元名+制品类型：%q", msg)
		}
		if svc.recordUnitCalls != 1 || svc.recordedUnitProj != "p1" || svc.recordedUnitID != "pbc-00112233" || !svc.recordedUpdateProj {
			t.Fatalf("成功后未正确记录偏好：calls=%d proj=%q unit=%q updProj=%v", svc.recordUnitCalls, svc.recordedUnitProj, svc.recordedUnitID, svc.recordedUpdateProj)
		}
	})

	t.Run("subsequent empty project + unit reuses lastProject & lastUnit", func(t *testing.T) {
		svc.recordUnitCalls = 0
		scope := Scope{
			Mode:                   ScopeAll,
			TokenID:                "mt01",
			LastProject:            "p1",
			LastProjectName:        "智慧园区平台",
			LastUnitsByProject:     map[string]string{"p1": "pbc-00112233"},
			LastUnitNamesByProject: map[string]string{"p1": "设备与物联域"},
		}
		_, out := call(t, srv, 5, MethodToolsCall, map[string]any{
			"name": ToolSubmitArtifactDraft,
			"arguments": map[string]any{
				"artifact": "at", "text": "### AT-01\n- Given：a\n- When：b\n- Then：c",
			},
		}, scope)
		body, isErr := decodeToolJSON(t, out)
		if isErr {
			t.Fatalf("自动沿用上次项目与单元应成功：%v", body)
		}
		if body["usedLastProject"] != true || body["usedLastUnit"] != true || body["unitRoutedFrom"] != UnitRouteLastUnit {
			t.Fatalf("沿用标记错误：%+v", body)
		}
		if !strings.Contains(body["message"].(string), "自动沿用上次项目与单元") {
			t.Fatalf("回执应提示自动沿用：%q", body["message"])
		}
	})

	t.Run("read-only tools never mutate lastProject or lastUnit", func(t *testing.T) {
		svc.recordUnitCalls = 0
		svc.recordLastCalls = 0
		scope := Scope{
			Mode:               ScopeAll,
			TokenID:            "mt01",
			LastProject:        "p1",
			LastUnitsByProject: map[string]string{"p1": "pbc-00112233"},
		}
		for _, tc := range []map[string]any{
			{"name": ToolListUnits, "arguments": map[string]any{"project": "单单元项目"}},
			{"name": ToolListArtifactVersions, "arguments": map[string]any{"project": "单单元项目", "unit": "收费中心", "artifact": "prd"}},
			{"name": ToolGetArtifactVersion, "arguments": map[string]any{"project": "单单元项目", "unit": "收费中心", "artifact": "prd", "version": "1.0.1"}},
			{"name": ToolGetArtifactTemplate, "arguments": map[string]any{"artifact": "at"}},
			{"name": ToolCheckArtifactTemplate, "arguments": map[string]any{"artifact": "prd", "text": "# PRD\n内容"}},
		} {
			_, out := call(t, srv, 6, MethodToolsCall, tc, scope)
			if out["error"] != nil {
				t.Fatalf("只读工具 %s 不应报错：%+v", tc["name"], out)
			}
		}
		if svc.recordUnitCalls != 0 || svc.recordLastCalls != 0 {
			t.Fatalf("只读工具严禁修改偏好：unitCalls=%d projCalls=%d", svc.recordUnitCalls, svc.recordLastCalls)
		}
	})

	t.Run("removed lastUnit returns LAST_UNIT_UNAVAILABLE without blind fallback", func(t *testing.T) {
		scope := Scope{
			Mode:                   ScopeAll,
			TokenID:                "mt01",
			LastProject:            "p1",
			LastUnitsByProject:     map[string]string{"p1": "old-unit"},
			LastUnitNamesByProject: map[string]string{"p1": "已作废工单域"},
		}
		_, out := call(t, srv, 7, MethodToolsCall, map[string]any{
			"name":      ToolListArtifactVersions,
			"arguments": map[string]any{"artifact": "prd"},
		}, scope)
		body, isErr := decodeToolJSON(t, out)
		if !isErr || body["code"] != ErrCodeLastUnitUnavailable {
			t.Fatalf("已作废记忆单元应返回 LAST_UNIT_UNAVAILABLE：isErr=%v body=%+v", isErr, body)
		}
	})

	t.Run("explicit removed unit returns UNIT_REMOVED and missing unit returns UNIT_NOT_FOUND", func(t *testing.T) {
		scope := Scope{Mode: ScopeAll, TokenID: "mt01", LastProject: "p1"}
		_, out := call(t, srv, 8, MethodToolsCall, map[string]any{
			"name":      ToolListArtifactVersions,
			"arguments": map[string]any{"unit": "已作废工单域", "artifact": "prd"},
		}, scope)
		body, isErr := decodeToolJSON(t, out)
		if !isErr || body["code"] != ErrCodeUnitRemoved {
			t.Fatalf("显式指定已作废单元应返回 UNIT_REMOVED：%+v", body)
		}

		_, out2 := call(t, srv, 9, MethodToolsCall, map[string]any{
			"name":      ToolListArtifactVersions,
			"arguments": map[string]any{"unit": "pbc-deadbeef", "artifact": "prd"},
		}, scope)
		body2, isErr2 := decodeToolJSON(t, out2)
		if !isErr2 || body2["code"] != ErrCodeUnitNotFound {
			t.Fatalf("不存在单元 ID 应返回 UNIT_NOT_FOUND：%+v", body2)
		}
	})

	t.Run("ambiguous unit returns AMBIGUOUS_UNIT and conflicting unit/unitName returns -32602", func(t *testing.T) {
		svcAmb := &fakeService{
			projects: []ProjectSummary{{ID: "p1", Name: "智慧园区平台"}},
			unitsByProj: map[string][]UnitSummary{
				"p1": {
					{ID: "u1", Name: "Portal-2026 园区版", Code: "PBC-1", Kind: "pbc"},
					{ID: "u2", Name: "Portal-2026 商业版", Code: "PBC-2", Kind: "pbc"},
				},
			},
		}
		sAmb := newServer(svcAmb)
		scope := Scope{Mode: ScopeAll, TokenID: "mt01", LastProject: "p1"}
		_, out := call(t, sAmb, 10, MethodToolsCall, map[string]any{
			"name":      ToolListArtifactVersions,
			"arguments": map[string]any{"unit": "Portal-2026", "artifact": "prd"},
		}, scope)
		body, isErr := decodeToolJSON(t, out)
		if !isErr || body["code"] != ErrCodeAmbiguousUnit {
			t.Fatalf("歧义单元名应返回 AMBIGUOUS_UNIT：%+v", body)
		}

		_, out2 := call(t, sAmb, 11, MethodToolsCall, map[string]any{
			"name":      ToolListArtifactVersions,
			"arguments": map[string]any{"unit": "u1", "unitName": "Portal-2026 商业版", "artifact": "prd"},
		}, scope)
		errObj, _ := out2["error"].(map[string]any)
		if errObj == nil || int(errObj["code"].(float64)) != CodeInvalidParams {
			t.Fatalf("unit 与 unitName 冲突应返回 -32602：%+v", out2)
		}
	})

	t.Run("legacy project-scoped token enforces 403 cross-project and supports lastUnit inside bound project", func(t *testing.T) {
		scope := Scope{
			Mode:               ScopeProject,
			Project:            "p1",
			ProjectName:        "智慧园区平台",
			TokenID:            "mt-legacy",
			LastUnitsByProject: map[string]string{"p1": "pbc-00112233"},
		}
		rec, out := call(t, srv, 12, MethodToolsCall, map[string]any{
			"name":      ToolListUnits,
			"arguments": map[string]any{"project": "p3"},
		}, scope)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("单项目令牌跨项目 list_units 应 403，实际 %d body=%+v", rec.Code, out)
		}

		svc.recordUnitCalls = 0
		_, out2 := call(t, srv, 13, MethodToolsCall, map[string]any{
			"name":      ToolSubmitArtifactDraft,
			"arguments": map[string]any{"artifact": "prd", "text": "# PRD\n正文"},
		}, scope)
		body2, isErr2 := decodeToolJSON(t, out2)
		if isErr2 || body2["usedLastUnit"] != true || body2["unitId"] != "pbc-00112233" {
			t.Fatalf("单项目令牌应支持本项目内沿用 lastUnit：%+v", body2)
		}
		if svc.recordedUpdateProj {
			t.Fatalf("单项目令牌不应更新 LastProject")
		}
	})

	t.Run("invalid artifact or unpaired externalId returns -32602", func(t *testing.T) {
		scope := Scope{Mode: ScopeAll, TokenID: "mt01", LastProject: "p1"}
		_, out := call(t, srv, 14, MethodToolsCall, map[string]any{
			"name":      ToolSubmitArtifactDraft,
			"arguments": map[string]any{"artifact": "ad", "text": "# AD"},
		}, scope)
		if out["error"] == nil || int(out["error"].(map[string]any)["code"].(float64)) != CodeInvalidParams {
			t.Fatalf("不支持的 artifact=ad 应返回 -32602：%+v", out)
		}

		_, out2 := call(t, srv, 15, MethodToolsCall, map[string]any{
			"name":      ToolSubmitArtifactDraft,
			"arguments": map[string]any{"artifact": "prd", "text": "# PRD", "externalId": "doc-1"},
		}, scope)
		if out2["error"] == nil || int(out2["error"].(map[string]any)["code"].(float64)) != CodeInvalidParams {
			t.Fatalf("仅传 externalId 未传 externalVersion 应返回 -32602：%+v", out2)
		}
	})
}
