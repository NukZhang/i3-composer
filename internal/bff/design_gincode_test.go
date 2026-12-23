package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// TestDesignRunGinCodeOmittedBeforeStageD 验证 P1-1：
// 运行停留在 Stage B/C（尚未完成 Stage D）时，GET /api/projects/{id}/design/runs/{runID}
// 不得误报 gincode.status="block"；完成 Stage D 后正常返回准确 GinCode 评估结果。
func TestDesignRunGinCodeOmittedBeforeStageD(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	for _, ledger := range []string{store.ADDesignLedger, "units"} {
		if err := h.st.Ensure(ctx, ledger); err != nil {
			t.Fatal(err)
		}
	}
	proj := "p-gc-stage"
	runID := "adrun-gc-stage"
	if _, err := h.st.Append(ctx, "units", store.FactWorkspaceCreated, "PA", map[string]any{
		"id": "w-gc", "name": "GinCode", "visibility": "shared",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, "units", store.FactProjectCreated, "PA", map[string]any{
		"id": proj, "ws": "w-gc", "name": "GinCode",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.AppendOp(ctx, store.ADDesignLedger, runID+"/started", store.FactADDesignRunStarted, "x-architect", domain.ADDesignRun{
		RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem, BRDVersion: "1.0",
		SpecVersion: domain.ADDesignSpecVersion, SchemaVersion: domain.ADContractSchemaVersion,
		AgentID: "x-architect", Model: "mock", Stage: domain.ADDesignStageA, State: domain.ADDesignStateRunning,
	}); err != nil {
		t.Fatal(err)
	}
	// Stage B 完成（有 PBC，但尚未进入 Stage D，尚无组件/表/接口）
	stageBDesign := domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		Requirements:  []domain.ADRequirement{{ID: "REQ-001", Title: "提交验收"}},
		Domains:       []domain.ADDomain{{ID: "DOM-001", Name: "交付"}},
		PBCs:          []domain.ADPBC{{ID: "PBC-001", Name: "验收服务", Responsibility: "完工验收"}},
	}
	if _, err := h.st.AppendOp(ctx, store.ADDesignLedger, runID+"/stage/B", store.FactADDesignStageFinished, "x-architect", domain.ADDesignStageFact{
		RunID: runID, ProjectID: proj, Stage: domain.ADDesignStageB, State: "finished", Design: &stageBDesign,
	}); err != nil {
		t.Fatal(err)
	}

	resp, out := h.do(t, http.MethodGet, "/api/projects/"+proj+"/design/runs/"+runID, nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取运行详情失败：%d %v", resp.StatusCode, out)
	}
	if out["gincode"] != nil {
		t.Fatalf("Stage B/C 运行中不应输出 gincode（避免误报 block），实际：%v", out["gincode"])
	}

	// Stage D 完成后，designRun 应返回准确 gincode（且状态为 pass）
	stageDDesign := stageBDesign
	stageDDesign.Aggregates = []domain.ADAggregate{{
		ID: "AGG-001", Name: "验收单", Root: "验收单", PBCID: "PBC-001",
		Invariants: []domain.ADInvariant{{ID: "INV-001", Statement: "须审核"}},
	}}
	stageDDesign.Components = []domain.ADComponent{{ID: "CMP-001", Name: "验收服务", Type: "service", OwnerPBCID: "PBC-001"}}
	stageDDesign.Datastores = []domain.ADDatastore{{ID: "DST-001", Name: "db", Kind: "postgres", OwnerPBCID: "PBC-001"}}
	stageDDesign.Tables = []domain.ADTable{{ID: "TBL-001", Name: "acceptance", AggregateID: "AGG-001", PBCID: "PBC-001"}}
	stageDDesign.APIs = []domain.ADAPI{{ID: "API-001", Method: "POST", Path: "/api/v1/acc", Direction: domain.ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001", ProviderComponentID: "CMP-001"}}
	stageDDesign.Events = []domain.ADEvent{{ID: "EVT-001", Topic: "acc.done", Direction: "pub", ProducerPBCID: "PBC-001"}}
	stageDDesign.SystemSequences = []domain.ADSystemSequence{{ID: "SSEQ-001", Name: "主流程"}}
	if _, err := h.st.AppendOp(ctx, store.ADDesignLedger, runID+"/stage/D", store.FactADDesignStageFinished, "x-architect", domain.ADDesignStageFact{
		RunID: runID, ProjectID: proj, Stage: domain.ADDesignStageD, State: "finished", Design: &stageDDesign,
	}); err != nil {
		t.Fatal(err)
	}

	resp2, out2 := h.do(t, http.MethodGet, "/api/projects/"+proj+"/design/runs/"+runID, nil, RolePA)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("Stage D 完成后读取运行详情失败：%d %v", resp2.StatusCode, out2)
	}
	gc, ok := out2["gincode"].(map[string]any)
	if !ok || gc["status"] != "pass" {
		t.Fatalf("Stage D 完成后应返回 gincode.status=pass，实际：%v", out2["gincode"])
	}
}

// TestDesignStageMissingRequiredBlocksRelaxedOnCorrection 验证 P2-2：
// D2 定点修正轮若仅诊断 events，不因模型未重复输出 apis 而触发格式重问；
// 但首次生成（Attempt=0）仍严格要求非空 apis。
func TestDesignStageMissingRequiredBlocksRelaxedOnCorrection(t *testing.T) {
	onlyEvents := json.RawMessage(`{"events":[{"id":"EVT-001","topic":"a.b","direction":"pub"}]}`)
	if miss := designStageMissingRequiredBlocksForInput(onlyEvents, domain.ADStageInput{
		Stage: domain.ADDesignStageD, SubStage: domain.ADDesignStageD2, Attempt: 0,
	}); len(miss) == 0 || miss[0] != "apis" {
		t.Fatalf("D2 首次生成缺 apis 必须拦截，实际 %v", miss)
	}
	if miss := designStageMissingRequiredBlocksForInput(onlyEvents, domain.ADStageInput{
		Stage: domain.ADDesignStageD, SubStage: domain.ADDesignStageD2, Attempt: 1,
		Issues: []domain.DesignIssue{{Code: "EVENT_NO_PRODUCER", Path: "events[0]", Severity: domain.ADSeverityBlock}},
	}); len(miss) != 0 {
		t.Fatalf("D2 修正轮仅修复 events 时不应强校验 apis，实际 %v", miss)
	}
	if miss := designStageMissingRequiredBlocksForInput(onlyEvents, domain.ADStageInput{
		Stage: domain.ADDesignStageD, SubStage: domain.ADDesignStageD2, Attempt: 1,
		Issues: []domain.DesignIssue{{Code: domain.CodeAPIErrorMeaningConflict, Path: "apis[0].errors[0]", Severity: domain.ADSeverityBlock}},
	}); len(miss) == 0 || miss[0] != "apis" {
		t.Fatalf("D2 修正轮诊断命中 apis 时仍应校验 apis 非空，实际 %v", miss)
	}
}
