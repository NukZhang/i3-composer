package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/mcp"
	"github.com/zhangkun/i3-composer/internal/store"
)

func seedMCPUnit(t *testing.T, h *harness, proj, id, name, code, kind string) {
	t.Helper()
	if kind == "" {
		kind = "pbc"
	}
	u := store.Unit{ID: id, Name: name, Code: code, Kind: kind, Proj: proj}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", u); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), id, store.FactUnitCreated, "PA", map[string]any{"name": name, "kind": kind}); err != nil {
		t.Fatal(err)
	}
}

func issuePlatformMCPToken(t *testing.T, h *harness, label string) (id, token string) {
	t.Helper()
	resp, out := h.do(t, http.MethodPost, "/api/integrations/mcp/tokens", map[string]string{
		"scope": "all",
		"label": label,
	}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("生成全项目令牌应 201，实际 %d %v", resp.StatusCode, out)
	}
	return out["id"].(string), out["token"].(string)
}

func TestMCPUnitPRDAndATEndToEndFlow(t *testing.T) {
	h := newHarness(t)
	h.bff.PublicURL = "https://i3.example.com"

	seedProjects(t, h, "p-a", "p-empty", "p-sole", "p-arch")
	seedMCPUnit(t, h, "p-a", "dev-pbc", "设备与物联域", "PBC-DEV", "pbc")
	seedMCPUnit(t, h, "p-a", "sec-pbc", "安全与运维域", "PBC-SEC", "pbc")
	seedMCPUnit(t, h, "p-sole", "sole-pbc", "收费中心", "PBC-FEE", "pbc")

	// 归档项目 p-arch
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectArchived, "PA",
		map[string]any{"id": "p-arch", "by": "PA", "at": "12-25 08:00"}); err != nil {
		t.Fatal(err)
	}

	tokenID, token := issuePlatformMCPToken(t, h, "张三 · MacBook")
	c := mcpClient{t: t, h: h, token: token}

	// 1) list_units 列出 p-a 下 2 个单元
	_, out := c.call(mcp.ToolListUnits, map[string]any{"project": "MCP 验收 p-a"})
	raw, isErr := toolText(t, out)
	if isErr {
		t.Fatalf("list_units 失败：%s", raw)
	}
	var unitList struct {
		ProjectID string            `json:"projectId"`
		Total     int               `json:"total"`
		Units     []mcp.UnitSummary `json:"units"`
	}
	if err := json.Unmarshal([]byte(raw), &unitList); err != nil {
		t.Fatal(err)
	}
	if unitList.ProjectID != "p-a" || unitList.Total != 2 || len(unitList.Units) != 2 {
		t.Fatalf("list_units 结果异常：%+v", unitList)
	}

	// 2) 单单元项目 p-sole 首次不指定 unit → UNIT_SELECTION_REQUIRED + soleUnit=true
	_, out = c.call(mcp.ToolSubmitArtifactDraft, map[string]any{
		"project": "MCP 验收 p-sole", "artifact": "prd", "text": domain.PRDStandardTemplateMarkdown("收费中心"),
	})
	raw, isErr = toolText(t, out)
	if !isErr || !strings.Contains(raw, mcp.ErrCodeUnitSelectionRequired) || !strings.Contains(raw, `"soleUnit": true`) {
		t.Fatalf("单单元首次未指定应返回 UNIT_SELECTION_REQUIRED + soleUnit=true：%s", raw)
	}

	// 3) 0 单元项目 p-empty → NO_UNITS_AVAILABLE
	_, out = c.call(mcp.ToolSubmitArtifactDraft, map[string]any{
		"project": "MCP 验收 p-empty", "artifact": "prd", "text": "# PRD\n内容",
	})
	raw, isErr = toolText(t, out)
	if !isErr || !strings.Contains(raw, mcp.ErrCodeNoUnitsAvailable) {
		t.Fatalf("0 单元项目应返回 NO_UNITS_AVAILABLE：%s", raw)
	}

	// 4) 已归档项目 p-arch → PROJECT_ARCHIVED
	_, out = c.call(mcp.ToolListUnits, map[string]any{"project": "p-arch"})
	raw, isErr = toolText(t, out)
	if !isErr || !strings.Contains(raw, mcp.ErrCodeProjectArchived) {
		t.Fatalf("已归档项目应返回 PROJECT_ARCHIVED：%s", raw)
	}

	// 5) 显式提交 PRD 草稿到 p-a / 设备与物联域（带幂等键与文件名）
	prdMD := domain.PRDStandardTemplateMarkdown("设备与物联域")
	_, out = c.call(mcp.ToolSubmitArtifactDraft, map[string]any{
		"project":         "MCP 验收 p-a",
		"unit":            "设备与物联域",
		"artifact":        "prd",
		"text":            prdMD,
		"file":            "device-prd.md",
		"note":            "首次导入设备域 PRD",
		"externalId":      "wb-dev-prd",
		"externalVersion": "1.0.0",
	})
	raw, isErr = toolText(t, out)
	if isErr {
		t.Fatalf("submit_artifact_draft(prd) 失败：%s", raw)
	}
	var receipt mcp.ArtifactDraftResult
	if err := json.Unmarshal([]byte(raw), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.V != "1.0.1" || receipt.Unchanged || receipt.Status != domain.StDraft ||
		receipt.ProjectName != "MCP 验收 p-a" || receipt.UnitName != "设备与物联域" ||
		receipt.ArtifactLabel != "PRD" || receipt.Source != domain.SourceWorkBuddy ||
		receipt.ArtifactPageURL != "https://i3.example.com/?view=plan&project=p-a&unit=dev-pbc&artifact=prd" {
		t.Fatalf("PRD 提交回执异常：%+v", receipt)
	}
	if receipt.TemplateCheck == nil || !receipt.TemplateCheck.Ready || !receipt.TemplateCheck.Complete {
		t.Fatalf("标准 PRD 体检应 ready+complete：%+v", receipt.TemplateCheck)
	}

	// 6) 相同 externalId + externalVersion 重试 → 幂等 unchanged=true，不新增账本事实
	beforeCount := len(ledgerFacts(t, h, "dev-pbc"))
	_, out = c.call(mcp.ToolSubmitArtifactDraft, map[string]any{
		"artifact":        "prd",
		"text":            prdMD,
		"externalId":      "wb-dev-prd",
		"externalVersion": "1.0.0",
	})
	raw, isErr = toolText(t, out)
	if isErr {
		t.Fatalf("幂等重试失败：%s", raw)
	}
	var dupReceipt mcp.ArtifactDraftResult
	if err := json.Unmarshal([]byte(raw), &dupReceipt); err != nil {
		t.Fatal(err)
	}
	if !dupReceipt.Unchanged || dupReceipt.V != "1.0.1" || !dupReceipt.UsedLastProject || !dupReceipt.UsedLastUnit {
		t.Fatalf("幂等重试应沿用并 unchanged=true：%+v", dupReceipt)
	}
	if afterCount := len(ledgerFacts(t, h, "dev-pbc")); afterCount != beforeCount {
		t.Fatalf("幂等重试不应新增账本事实：before=%d after=%d", beforeCount, afterCount)
	}

	// 7) 留空 project + unit 续推 AT → 自动沿用 p-a 与 dev-pbc
	atMD := domain.ATStandardTemplateMarkdown("设备与物联域")
	_, out = c.call(mcp.ToolSubmitArtifactDraft, map[string]any{
		"artifact":        "at",
		"text":            atMD,
		"externalId":      "wb-dev-at",
		"externalVersion": "1.0.0",
	})
	raw, isErr = toolText(t, out)
	if isErr {
		t.Fatalf("自动沿用提交 AT 失败：%s", raw)
	}
	var atReceipt mcp.ArtifactDraftResult
	if err := json.Unmarshal([]byte(raw), &atReceipt); err != nil {
		t.Fatal(err)
	}
	if atReceipt.V != "1.0.1" || !atReceipt.UsedLastProject || !atReceipt.UsedLastUnit ||
		atReceipt.Artifact != "at" || atReceipt.TemplateCheck == nil || atReceipt.TemplateCheck.Counts.Checks != 4 {
		t.Fatalf("AT 提交回执异常：%+v", atReceipt)
	}
	if atReceipt.UpstreamHint == "" {
		t.Fatalf("单元尚未有已接受 PRD/AD 时应给出友好 upstreamHint")
	}

	// 8) 只读读取 list_artifact_versions & get_artifact_version（跨到 p-sole 读不篡改偏好）
	_, out = c.call(mcp.ToolListArtifactVersions, map[string]any{
		"project": "p-sole", "unit": "收费中心", "artifact": "prd",
	})
	if raw, isErr := toolText(t, out); isErr || !strings.Contains(raw, `"unitId": "sole-pbc"`) {
		t.Fatalf("list_artifact_versions 失败：%v %s", isErr, raw)
	}
	_, out = c.call(mcp.ToolGetArtifactVersion, map[string]any{
		"artifact": "at", "version": "1.0.1",
	})
	gotAT, isErr := toolText(t, out)
	if isErr || gotAT != atMD {
		t.Fatalf("get_artifact_version 读回 AT 正文不一致：isErr=%v len=%d", isErr, len(gotAT))
	}

	// 9) GET /api/integrations/mcp 核对「最近推送」元数据（未被只读查询改到 p-sole）
	resp, mcpView := h.do(t, http.MethodGet, "/api/integrations/mcp", nil, RoleSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/integrations/mcp 失败：%d %v", resp.StatusCode, mcpView)
	}
	rows := mcpView["tokens"].([]any)
	var foundRow map[string]any
	for _, r := range rows {
		m := r.(map[string]any)
		if m["id"] == tokenID {
			foundRow = m
			break
		}
	}
	if foundRow == nil || foundRow["lastProject"] != "p-a" || foundRow["lastUnit"] != "dev-pbc" ||
		foundRow["lastUnitName"] != "设备与物联域" || foundRow["lastUnitValid"] != true || foundRow["lastArtifact"] != "at" {
		t.Fatalf("配置页令牌行最近推送元数据不符：%+v", foundRow)
	}

	// 10) 大正文（>512 KiB）通过 MDBase64 落账并完整读回
	bigMD := "# 大规格 PRD\n\n## 1. 业务目标与范围\n" + strings.Repeat("这是超大规格测试正文段落。", 20000)
	if len(bigMD) <= 512<<10 || len(bigMD) > artifactUploadLimit {
		t.Fatalf("构造大正文尺寸不符合测试区间：%d", len(bigMD))
	}
	_, out = c.call(mcp.ToolSubmitArtifactDraft, map[string]any{
		"artifact": "prd", "text": bigMD, "note": "大正文测试",
	})
	raw, isErr = toolText(t, out)
	if isErr {
		t.Fatalf("大正文 PRD 提交失败：%s", raw)
	}
	var bigReceipt mcp.ArtifactDraftResult
	_ = json.Unmarshal([]byte(raw), &bigReceipt)
	if bigReceipt.V != "1.0.2" {
		t.Fatalf("大正文 PRD 版本应递增为 1.0.2，实际 %q", bigReceipt.V)
	}
	_, out = c.call(mcp.ToolGetArtifactVersion, map[string]any{"artifact": "prd", "version": "1.0.2"})
	gotBig, isErr := toolText(t, out)
	if isErr || gotBig != bigMD {
		t.Fatalf("大正文 MDBase64 读回不一致：isErr=%v gotLen=%d wantLen=%d", isErr, len(gotBig), len(bigMD))
	}

	// 11) 作废 dev-pbc → 留空续推应返回 LAST_UNIT_UNAVAILABLE，显式指定应返回 UNIT_REMOVED
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactUnitRemoved, "PA",
		map[string]any{"id": "dev-pbc"}); err != nil {
		t.Fatal(err)
	}
	_, out = c.call(mcp.ToolListArtifactVersions, map[string]any{"artifact": "prd"})
	raw, isErr = toolText(t, out)
	if !isErr || !strings.Contains(raw, mcp.ErrCodeLastUnitUnavailable) {
		t.Fatalf("作废记忆单元后留空调用应返回 LAST_UNIT_UNAVAILABLE：%s", raw)
	}
	_, out = c.call(mcp.ToolListArtifactVersions, map[string]any{"unit": "设备与物联域", "artifact": "prd"})
	raw, isErr = toolText(t, out)
	if !isErr || !strings.Contains(raw, mcp.ErrCodeUnitRemoved) {
		t.Fatalf("显式指定已作废单元应返回 UNIT_REMOVED：%s", raw)
	}

	// 12) get_artifact_template & check_artifact_template 只读零落账
	factsBefore := len(ledgerFacts(t, h, "sec-pbc"))
	_, out = c.call(mcp.ToolGetArtifactTemplate, map[string]any{"artifact": "at", "unitName": "安全与运维域"})
	raw, isErr = toolText(t, out)
	if isErr || !strings.Contains(raw, "at-template-v1") || !strings.Contains(raw, "安全与运维域") {
		t.Fatalf("get_artifact_template(at) 失败：%v %s", isErr, raw)
	}
	_, out = c.call(mcp.ToolCheckArtifactTemplate, map[string]any{
		"artifact": "at",
		"text":     "### AT-01 缺预期\n- Given：已登录\n- When：点击提交\n",
	})
	raw, isErr = toolText(t, out)
	if isErr || !strings.Contains(raw, domain.CodeATIncompleteGWT) {
		t.Fatalf("check_artifact_template(at) 应诊断 %s：%v %s", domain.CodeATIncompleteGWT, isErr, raw)
	}
	if len(ledgerFacts(t, h, "sec-pbc")) != factsBefore {
		t.Fatalf("只读模板与体检工具不应落账")
	}

	// 13) 账本中不得泄露明文令牌
	assertTokenNotStored(t, ledgerFacts(t, h, "dev-pbc"), token)
	assertTokenNotStored(t, ledgerFacts(t, h, integrationsLog), token)
}

func TestMCPLegacySingleProjectTokenUnitIsolation(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-leg-1", "p-leg-2")
	seedMCPUnit(t, h, "p-leg-1", "u-leg-1", "账单域", "PBC-BILL", "pbc")
	seedMCPUnit(t, h, "p-leg-2", "u-leg-2", "工单域", "PBC-WO", "pbc")

	_, token, _ := issueMCPToken(t, h, "p-leg-1")
	c := mcpClient{t: t, h: h, token: token}

	// 跨项目 list_units 必须 403
	resp, _ := c.call(mcp.ToolListUnits, map[string]any{"project": "p-leg-2"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("单项目令牌跨项目 list_units 应返回 403，实际 %d", resp.StatusCode)
	}
	// 本项目提交 PRD 后再无参提交 AT 应自动沿用 u-leg-1
	_, out := c.call(mcp.ToolSubmitArtifactDraft, map[string]any{
		"unit": "账单域", "artifact": "prd", "text": domain.PRDStandardTemplateMarkdown("账单域"),
	})
	if raw, isErr := toolText(t, out); isErr {
		t.Fatalf("单项目令牌提交 PRD 失败：%s", raw)
	}
	_, out = c.call(mcp.ToolSubmitArtifactDraft, map[string]any{
		"artifact": "at", "text": domain.ATStandardTemplateMarkdown("账单域"),
	})
	raw, isErr := toolText(t, out)
	if isErr || !strings.Contains(raw, `"usedLastUnit": true`) || !strings.Contains(raw, `"unitId": "u-leg-1"`) {
		t.Fatalf("单项目令牌应在本项目内沿用 lastUnit：%v %s", isErr, raw)
	}
}
