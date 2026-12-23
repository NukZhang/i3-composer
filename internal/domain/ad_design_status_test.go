package domain

import (
	"strings"
	"testing"
)

// 分阶段设计运行状态摘要与 PBC 裁剪（Gitee #IL4IIE）的纯函数单测。

func TestBuildADDesignRunSummaryStatesAndSuggestions(t *testing.T) {
	empty := BuildADDesignRunSummary(ADDesignRunStatusInput{CurrentBRDVersion: "v0.1"})
	if empty.Status != ADDesignStatusNotStarted || empty.StatusText != "未开始" {
		t.Fatalf("无运行应为未开始：%+v", empty)
	}
	if empty.ErrorSummary != "" || !strings.Contains(empty.Suggestion, "发起") {
		t.Fatalf("未开始不应有错误摘要且应提示发起：%+v", empty)
	}

	reusedDone := BuildADDesignRunSummary(ADDesignRunStatusInput{
		RunID: "adrun-b", ProjectID: "p2", Scope: "system", State: ADDesignStateDone, Stage: ADDesignStageF,
		InputFingerprint: "sha256:abc", ReusedFromRunID: "adrun-a",
		Detail: "命中输入指纹，确定性复用自 adrun-a（0 次模型调用）",
	})
	if !reusedDone.DeterministicReuse || reusedDone.ErrorSummary != "" {
		t.Fatalf("确定性复用完成时不应展示错误摘要：%+v", reusedDone)
	}

	blocked := BuildADDesignRunSummary(ADDesignRunStatusInput{
		RunID: "adrun-1", ProjectID: "p1", Scope: "system",
		State: ADDesignStateBlocked, Stage: ADDesignStageB,
		BRDVersion: "v0.1", BRDDigest: ADBRDDigest("brd"),
		CurrentBRDVersion: "v0.1", CurrentBRDDigest: ADBRDDigest("brd"),
		Issues: []DesignIssue{{
			Code: "DESIGN_MODEL_FAILED", Path: "model", Severity: ADSeverityBlock,
			Text: "阶段 B 调用模型失败：HTTP 524 Authorization: Bearer super-secret-token api_key=sk-1234567890abcdef",
		}},
		Stages: []ADDesignStageStatusInput{
			{Stage: ADDesignStageA, State: "finished", At: "12-20 10:00", Detail: ""},
			{Stage: ADDesignStageB, State: "failed", At: "12-20 10:01", Detail: "调用模型失败",
				Issues: []DesignIssue{{Code: "DESIGN_MODEL_FAILED", Severity: ADSeverityBlock, Text: "HTTP 524 api_key=sk-1234567890abcdef"}}},
		},
	})
	if blocked.Status != ADDesignStateBlocked || blocked.StatusText != "阻塞" {
		t.Fatalf("应为阻塞：%+v", blocked)
	}
	if !strings.Contains(blocked.ErrorSummary, "DESIGN_MODEL_FAILED") || !strings.Contains(blocked.ErrorSummary, "HTTP 524") {
		t.Fatalf("错误摘要应保留 code 与 HTTP 524：%q", blocked.ErrorSummary)
	}
	for _, bad := range []string{"super-secret-token", "sk-1234567890abcdef"} {
		if strings.Contains(blocked.ErrorSummary, bad) || strings.Contains(blocked.Suggestion, bad) {
			t.Fatalf("摘要不得暴露密钥 %q：%q / %q", bad, blocked.ErrorSummary, blocked.Suggestion)
		}
		if blocked.Stages != nil {
			for _, st := range blocked.Stages {
				for _, is := range st.Issues {
					if strings.Contains(is.Text, bad) {
						t.Fatalf("阶段诊断不得暴露密钥 %q：%q", bad, is.Text)
					}
				}
			}
		}
	}
	if !strings.Contains(blocked.Suggestion, "从阶段 B 继续") || !strings.Contains(blocked.Suggestion, "复用已完成阶段") {
		t.Fatalf("阻塞建议应说明从 B 继续并复用已完成阶段：%q", blocked.Suggestion)
	}
	if len(blocked.Stages) != 2 || blocked.Stages[0].Label != "BRD 归一" {
		t.Fatalf("阶段详情应带标签：%+v", blocked.Stages)
	}

	changed := BuildADDesignRunSummary(ADDesignRunStatusInput{
		RunID: "adrun-1", State: ADDesignStateBlocked, Stage: ADDesignStageB,
		BRDVersion: "v0.1", BRDDigest: "sha256:aaaa", CurrentBRDVersion: "v0.2", CurrentBRDDigest: "sha256:bbbb",
	})
	if !changed.BRDChanged || !strings.Contains(changed.BRDChangeText, "v0.2") || !strings.Contains(changed.BRDChangeText, "重新校验") {
		t.Fatalf("BRD 变更应显式提示：%+v", changed)
	}
	if !strings.Contains(changed.Suggestion, "BRD 已变更") {
		t.Fatalf("BRD 变更后建议应提示重新发起：%q", changed.Suggestion)
	}

	done := BuildADDesignRunSummary(ADDesignRunStatusInput{
		RunID: "adrun-1", State: ADDesignStateDone, Stage: ADDesignStageF,
		BRDVersion: "v0.1", BRDDigest: "sha256:aaaa",
		CurrentBRDVersion: "v0.1", CurrentBRDDigest: "sha256:aaaa", HasDesign: true,
	})
	if done.StatusText != "完成" || !done.DesignAvailable || !strings.Contains(done.Suggestion, "绑定") {
		t.Fatalf("完成态应提示预览与显式绑定：%+v", done)
	}
}

func TestADDesignRunActionsFor(t *testing.T) {
	notStarted := BuildADDesignRunSummary(ADDesignRunStatusInput{})
	a := ADDesignRunActionsFor(notStarted, true, true, true, "v0.1")
	if !a.CanStart || a.CanResume || a.CanCancel || a.StartBRDVersion != "v0.1" {
		t.Fatalf("未开始且有权限应有发起入口：%+v", a)
	}
	if a2 := ADDesignRunActionsFor(notStarted, false, true, true, "v0.1"); a2.CanStart || a2.Reason["start"] == "" {
		t.Fatalf("无权限不能发起且要写原因：%+v", a2)
	}
	if a3 := ADDesignRunActionsFor(notStarted, true, false, true, "v0.1"); a3.CanStart || !strings.Contains(a3.Reason["start"], "模型") {
		t.Fatalf("无模型网关不能发起：%+v", a3)
	}
	if a4 := ADDesignRunActionsFor(notStarted, true, true, false, "v0.1"); a4.CanStart || !strings.Contains(a4.Reason["start"], "x-architect") {
		t.Fatalf("架构师停用不能发起：%+v", a4)
	}

	blocked := BuildADDesignRunSummary(ADDesignRunStatusInput{
		RunID: "r1", State: ADDesignStateBlocked, Stage: "B", BRDVersion: "v0.1", BRDDigest: "sha256:a",
		CurrentBRDVersion: "v0.1", CurrentBRDDigest: "sha256:a",
	})
	rb := ADDesignRunActionsFor(blocked, true, true, true, "v0.1")
	if rb.CanResume != true || rb.ResumeStage != "B" || rb.CanStart {
		t.Fatalf("阻塞应只提供从 B 续跑：%+v", rb)
	}
	blockedChanged := BuildADDesignRunSummary(ADDesignRunStatusInput{
		RunID: "r1", State: ADDesignStateBlocked, Stage: "B", BRDVersion: "v0.1", BRDDigest: "sha256:a",
		CurrentBRDVersion: "v0.2", CurrentBRDDigest: "sha256:b",
	})
	rc := ADDesignRunActionsFor(blockedChanged, true, true, true, "v0.2")
	if rc.CanResume || !rc.CanStart || !strings.Contains(rc.Reason["resume"], "BRD 已变更") {
		t.Fatalf("BRD 变更后不应直接续跑旧运行，应允许按新版本发起：%+v", rc)
	}

	running := BuildADDesignRunSummary(ADDesignRunStatusInput{RunID: "r1", State: ADDesignStateRunning, Stage: "B"})
	rr := ADDesignRunActionsFor(running, true, true, true, "v0.1")
	if rr.CanStart || rr.CanResume || !rr.CanCancel {
		t.Fatalf("运行中只允许取消：%+v", rr)
	}
}

func scopeFixture(t *testing.T) ADContract {
	t.Helper()
	return ADContract{
		SchemaVersion:   2,
		Requirements:    []ADRequirement{{ID: "REQ-001", Title: "提交", Text: "客户提交申请"}},
		Actors:          []ADActor{{ID: "ACT-001", Name: "客户"}},
		Scenarios:       []ADScenario{{ID: "SCN-001", Name: "提交", ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"}}},
		Domains:         []ADDomain{{ID: "DOM-001", Name: "业务"}},
		Subdomains:      []ADSubdomain{{ID: "SUB-001", Name: "核心", DomainID: "DOM-001"}},
		BoundedContexts: []ADBoundedContext{{ID: "CTX-001", Name: "上下文", SubdomainID: "SUB-001"}},
		PBCs: []ADPBC{
			{ID: "PBC-001", Name: "受理", ContextID: "CTX-001", DependsOnPBCIDs: []string{"PBC-002"}},
			{ID: "PBC-002", Name: "结算", ContextID: "CTX-001"},
		},
		Components: []ADComponent{
			{ID: "CMP-001", Name: "受理服务", OwnerPBCID: "PBC-001"},
			{ID: "CMP-002", Name: "结算服务", OwnerPBCID: "PBC-002"},
		},
		Aggregates: []ADAggregate{
			{ID: "AGG-001", Name: "申请", Root: "申请", PBCID: "PBC-001", Entities: []ADAggregateEntity{{ID: "ENT-001", Name: "申请"}}},
			{ID: "AGG-002", Name: "账单", Root: "账单", PBCID: "PBC-002"},
		},
		Tables: []ADTable{
			{ID: "TBL-001", Name: "apply", AggregateID: "AGG-001", PBCID: "PBC-001"},
			{ID: "TBL-002", Name: "bill", AggregateID: "AGG-002", PBCID: "PBC-002"},
		},
		Migrations:  []ADMigration{{ID: "MIG-001", TableIDs: []string{"TBL-001", "TBL-002"}}},
		Datastores:  []ADDatastore{{ID: "DST-001", Name: "受理库", OwnerPBCID: "PBC-001"}},
		Middleware:  []ADMiddleware{{ID: "MW-001", Name: "总线", OwnerPBCID: "PBC-001"}},
		Deployments: []ADDeployment{{ID: "DEP-001", PBCID: "PBC-001", ComponentIDs: []string{"CMP-001", "CMP-002"}}},
		APIs: []ADAPI{
			{ID: "API-001", Name: "提交", Method: "POST", Path: "/apply", Direction: "north_south",
				ProviderPBCID: "PBC-001", ProviderComponentID: "CMP-001", Consumers: []string{"ACT-001", "PBC-002"}},
			{ID: "API-002", Name: "结算", Method: "POST", Path: "/settle", Direction: "east_west",
				ProviderPBCID: "PBC-002", ProviderComponentID: "CMP-002", Consumers: []string{"PBC-001"}},
		},
		APISpecs: []ADAPISpec{
			{ID: "ASPC-001", APIID: "POST /apply", Direction: "north_south", OwnerPBCID: "PBC-001", OwnerComponentID: "CMP-001", ConsumerPBCIDs: []string{"PBC-002"}},
			{ID: "ASPC-002", APIID: "POST /settle", Direction: "east_west", OwnerPBCID: "PBC-002", OwnerComponentID: "CMP-002", ConsumerPBCIDs: []string{"PBC-001"}},
		},
		Events: []ADEvent{
			{ID: "EVT-001", Topic: "apply.submitted", Direction: "pub", ProducerPBCID: "PBC-001", ProducerComponentID: "CMP-001", Consumers: []string{"PBC-002"}},
			{ID: "EVT-002", Topic: "bill.paid", Direction: "pub", ProducerPBCID: "PBC-002", ProducerComponentID: "CMP-002"},
		},
		EventSpecs: []ADEventSpec{
			{ID: "ESPC-001", Topic: "apply.submitted", Direction: "pub", ProducerPBCID: "PBC-001", OwnerComponentID: "CMP-001", ConsumerPBCIDs: []string{"PBC-002"}},
			{ID: "ESPC-002", Topic: "bill.paid", Direction: "pub", ProducerPBCID: "PBC-002", OwnerComponentID: "CMP-002"},
		},
		SystemSequences: []ADSystemSequence{{
			ID: "SSEQ-001", Name: "提交", ScenarioID: "SCN-001",
			Messages: []ADSequenceMessage{
				{ID: "MSG-001", From: "ACT-001", To: "CMP-001", Kind: "sync", Ref: "POST /apply"},
				{ID: "MSG-002", From: "CMP-001", To: "CMP-002", Kind: "sync", Ref: "POST /settle"},
			},
		}},
		PBCSequences: []ADPBCSequence{
			{ID: "PSEQ-001", Name: "域内提交", PBCID: "PBC-001", ScenarioID: "SCN-001",
				Messages: []ADSequenceMessage{{ID: "MSG-003", From: "CMP-001", To: "DST-001", Kind: "sync", Ref: "POST /apply"}}},
			{ID: "PSEQ-002", Name: "域内结算", PBCID: "PBC-002", ScenarioID: "SCN-001",
				Messages: []ADSequenceMessage{{ID: "MSG-004", From: "CMP-002", To: "DST-001", Kind: "sync"}}},
		},
		UseCases:            []ADUseCase{{ID: "UC-001", Name: "提交", ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"}}},
		AcceptanceScenarios: []ADAcceptanceScenario{{ID: "AT-001", Name: "提交成功", UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"}}},
		TraceLinks: []ADTraceLink{
			{FromType: "requirement", FromID: "REQ-001", ToType: "acceptanceScenario", ToID: "AT-001"},
			{FromType: "acceptanceScenario", FromID: "AT-001", ToType: "aggregate", ToID: "AGG-001"},
			{FromType: "acceptanceScenario", FromID: "AT-001", ToType: "aggregate", ToID: "AGG-002"},
		},
		Decisions: []ADDecision{
			{ID: "ADR-001", Kind: ADDecisionKindPBCBoundary, Title: "边界", Status: ADDecisionStatusAccepted, Affects: []string{"PBC-001"}},
			{ID: "ADR-002", Kind: ADDecisionKindPBCBoundary, Title: "结算边界", Status: ADDecisionStatusAccepted, Affects: []string{"PBC-002"}},
		},
		OpenQuestions: []ADOpenQuestion{
			{ID: "OQ-001", Question: "跨 PBC 结算口径待确认", Refs: []string{"PBC-001", "PBC-002", "AGG-002"}},
		},
	}
}

func TestScopeADContractToPBCKeepsTraceAndAvoidsDanglingRefs(t *testing.T) {
	c := scopeFixture(t)
	scoped, ok := ScopeADContractToPBC(c, "PBC-001")
	if !ok {
		t.Fatal("应能裁剪 PBC-001")
	}
	if len(scoped.PBCs) != 1 || scoped.PBCs[0].ID != "PBC-001" {
		t.Fatalf("只保留选中的 PBC：%+v", scoped.PBCs)
	}
	if len(scoped.Components) != 1 || scoped.Components[0].ID != "CMP-001" {
		t.Fatalf("只保留本 PBC 服务：%+v", scoped.Components)
	}
	if len(scoped.Aggregates) != 1 || len(scoped.Tables) != 1 {
		t.Fatalf("只保留本 PBC 聚合与表：%+v / %+v", scoped.Aggregates, scoped.Tables)
	}
	if len(scoped.APIs) != 1 || scoped.APIs[0].ID != "API-001" {
		t.Fatalf("只保留本 PBC 提供的接口：%+v", scoped.APIs)
	}
	// 消费方 PBC-002 被裁掉：只留已知主体，不制造悬空引用。
	for _, id := range scoped.APIs[0].Consumers {
		if id == "PBC-002" {
			t.Fatalf("跨 PBC 消费方应被裁剪：%+v", scoped.APIs[0].Consumers)
		}
	}
	if len(scoped.Events) != 1 || scoped.Events[0].ID != "EVT-001" {
		t.Fatalf("只保留本 PBC 发布的事件：%+v", scoped.Events)
	}
	if len(scoped.PBCSequences) != 1 || scoped.PBCSequences[0].PBCID != "PBC-001" {
		t.Fatalf("只保留本 PBC 域内时序：%+v", scoped.PBCSequences)
	}
	for _, seq := range scoped.SystemSequences {
		for _, m := range seq.Messages {
			if m.To == "CMP-002" || m.From == "CMP-002" {
				t.Fatalf("跨 PBC 端点消息应裁剪：%+v", scoped.SystemSequences)
			}
		}
	}
	if len(scoped.TraceLinks) != 2 {
		t.Fatalf("只保留两端都在作用域内的追溯边：%+v", scoped.TraceLinks)
	}
	if len(scoped.Decisions) != 1 || scoped.Decisions[0].ID != "ADR-001" {
		t.Fatalf("只保留命中本作用域的决策：%+v", scoped.Decisions)
	}
	if len(scoped.OpenQuestions) != 1 || len(scoped.OpenQuestions[0].Refs) != 1 || scoped.OpenQuestions[0].Refs[0] != "PBC-001" {
		t.Fatalf("待确认问题的跨 PBC refs 应裁剪到当前作用域：%+v", scoped.OpenQuestions)
	}
	// 业务事实与来源元数据原样保留（追溯 ID 不改写）。
	if len(scoped.Requirements) != 1 || scoped.Requirements[0].ID != "REQ-001" ||
		len(scoped.Actors) != 1 || len(scoped.Scenarios) != 1 ||
		scoped.Scenarios[0].ID != "SCN-001" {
		t.Fatalf("业务事实应原样保留：%+v", scoped)
	}
	// 裁剪后的契约不应有阻断项（特别检查引用完整性）。
	if blocking := BlockingDesignIssues(ValidateADDesignModel(scoped)); len(blocking) > 0 {
		t.Fatalf("裁剪后不应制造悬空引用：%+v", blocking)
	}
	if _, ok := ScopeADContractToPBC(c, "PBC-404"); ok {
		t.Fatal("不存在的 PBC 必须返回 false，不能编造")
	}

	// 跨 PBC 依赖沉淀：PBC-001 消费 PBC-002 的 POST /settle，PBC-002 消费 PBC-001 的
	// POST /apply 与事件 apply.submitted；独立绑定成两个单元后，整体 AD 聚合仍能还原
	// 跨 PBC 调用、事件流向与唯一端节点（PBC ID 不冒充顶层端节点），且同一次运行的概念不翻倍。
	scoped2, ok := ScopeADContractToPBC(c, "PBC-002")
	if !ok {
		t.Fatal("应能裁剪 PBC-002")
	}
	if len(scoped.Dependencies) != 1 || scoped.Dependencies[0] != (ADDependency{Unit: "PBC-002", Kind: ADDepAPI, Ref: "POST /settle"}) {
		t.Fatalf("PBC-001 应沉淀对 PBC-002 的 API 依赖：%+v", scoped.Dependencies)
	}
	if len(scoped2.Dependencies) != 2 {
		t.Fatalf("PBC-002 应沉淀对 PBC-001 的 API 与事件依赖：%+v", scoped2.Dependencies)
	}
	scoped.ExtractedFrom = "design-run:adrun-scope/PBC-001"
	scoped2.ExtractedFrom = "design-run:adrun-scope/PBC-002"
	scoped.BoundedContexts = append(scoped.BoundedContexts, ADBoundedContext{ID: "CTX-002", Name: "结算上下文", SubdomainID: "SUB-001"})
	scoped2.BoundedContexts = append(scoped2.BoundedContexts, ADBoundedContext{ID: "CTX-002", Name: "结算上下文", SubdomainID: "SUB-001"})
	scoped2.PBCs[0].ContextID = "CTX-002"
	scoped.Concepts = []ADConcept{
		{ID: "CON-001", Name: "申请", Color: ADConceptMomentInterval, ContextID: "CTX-001"},
		{ID: "CON-002", Name: "结算单", Color: "", ContextID: "CTX-002"},
	}
	scoped2.Concepts = []ADConcept{
		{ID: "CON-001", Name: "申请", Color: ADConceptMomentInterval, ContextID: "CTX-001"},
		{ID: "CON-002", Name: "结算单", Color: ADConceptMomentInterval, ContextID: "CTX-002"},
	}
	v1, ok1 := BuildADDesignWorkbenchView("u-pbc1", Version{T: AD, V: "1.0.1", Structured: &scoped}, nil, nil, nil, nil)
	v2, ok2 := BuildADDesignWorkbenchView("u-pbc2", Version{T: AD, V: "1.0.1", Structured: &scoped2}, nil, nil, nil, nil)
	if !ok1 || !ok2 {
		t.Fatalf("构建绑定单元视图失败：%v %v", ok1, ok2)
	}
	ov := BuildADProjectOverview([]ADProjectUnitInput{
		{Unit: "u-pbc1", UnitName: "受理", View: v1, Source: ADProjectSourceDraft, Version: "1.0.1"},
		{Unit: "u-pbc2", UnitName: "结算", View: v2, Source: ADProjectSourceDraft, Version: "1.0.1"},
	})
	if len(ov.Concepts) != 2 {
		t.Fatalf("共享运行的概念应去重为 2 条，实际 %d：%+v", len(ov.Concepts), ov.Concepts)
	}
	if ov.Concepts[1].ID != "CON-002" || ov.Concepts[1].Unit != "u-pbc2" || ov.Concepts[1].UnitName != "结算" || ov.Concepts[1].Color != ADConceptMomentInterval {
		t.Fatalf("CTX-002 的概念应归属结算单元 u-pbc2 并采用其四色标记，实际：%+v", ov.Concepts[1])
	}
	if len(ov.Endpoints) != 1 || ov.Endpoints[0] != "客户" {
		t.Fatalf("顶层端节点只应保留真实角色，不含 PBC ID：%+v", ov.Endpoints)
	}
	if len(ov.EventFlows) != 1 || ov.EventFlows[0].Topic != "apply.submitted" ||
		ov.EventFlows[0].ProducerKey != "u-pbc1#PBC-001" || ov.EventFlows[0].ConsumerKey != "u-pbc2#PBC-002" {
		t.Fatalf("绑定后跨单元事件流应保留：%+v", ov.EventFlows)
	}
	hasSettle := false
	for _, d := range ov.Dependencies {
		if d.Kind == "api" && d.FromKey == "u-pbc1#PBC-001" && d.ToKey == "u-pbc2#PBC-002" && d.Path == "/settle" {
			hasSettle = true
		}
	}
	if !hasSettle {
		t.Fatalf("绑定后跨单元东西向 API 依赖应保留：%+v", ov.Dependencies)
	}
}
