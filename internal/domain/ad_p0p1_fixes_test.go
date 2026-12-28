package domain

import (
	"strings"
	"testing"
)

func TestOverviewEventConsumerResolutionAndRegisteredExternalActor(t *testing.T) {
	// 单元 1（物联接入域 PBC-001）发布三条事件：
	//   - evt1：由项目内兄弟 PBC（写 PBC ID "PBC-002"）消费 -> 应生成跨 PBC EventFlow
	//   - evt2：由项目内兄弟 PBC（写绑定单元名/PBC 名 "能碳管理域"）消费 -> 应生成跨 PBC EventFlow
	//   - evt3：由已登记外部参与方 ACT-018 消费 -> 合法外部通知，绝不误报 EVENT_CONSUMER_UNKNOWN
	//   - evt4：由真正不存在的 GHOST-999 消费 -> 仍必须报 EVENT_CONSUMER_UNKNOWN
	//   - evt5：由 PBC-001 发布、PBC-002 单元声明订阅（consumers 留空由单 PBC 单元默认） -> 应生成跨 PBC EventFlow
	iotDesign := StampADSchemaVersion(ADContract{
		StageScope: ADStageScopePBCDetail,
		Actors: []ADActor{
			{ID: "ACT-018", Name: "外部消息推送平台", Kind: "system"},
		},
		PBCs: []ADPBC{{ID: "PBC-001", Name: "物联接入域", Responsibility: "设备协议接入与遥测采集"}},
		Events: []ADEvent{
			{ID: "EVT-001", Topic: "iot.alarm.raised", Direction: "pub", ProducerPBCID: "PBC-001", Consumers: []string{"PBC-002"}, Payload: "alarmId"},
			{ID: "EVT-002", Topic: "iot.meter.reported", Direction: "pub", ProducerPBCID: "PBC-001", Consumers: []string{"能碳管理域"}, Payload: "meterId"},
			{ID: "EVT-003", Topic: "iot.device.offline", Direction: "pub", ProducerPBCID: "PBC-001", Consumers: []string{"ACT-018"}, Payload: "deviceId"},
			{ID: "EVT-004", Topic: "iot.unknown.test", Direction: "pub", ProducerPBCID: "PBC-001", Consumers: []string{"GHOST-999"}, Payload: "x"},
			{ID: "EVT-005", Topic: "iot.telemetry.synced", Direction: "pub", ProducerPBCID: "PBC-001", Payload: "pointId"},
		},
	})
	alarmDesign := StampADSchemaVersion(ADContract{
		StageScope: ADStageScopePBCDetail,
		PBCs:       []ADPBC{{ID: "PBC-002", Name: "告警工单域", Responsibility: "告警收敛与派单"}},
		Events: []ADEvent{
			// 双向重复声明 iot.alarm.raised 应去重为 1 条事件流；单 PBC 单元订阅 iot.telemetry.synced 不填 consumers 也应连线
			{ID: "EVT-101", Topic: "iot.alarm.raised", Direction: "sub", ProducerPBCID: "PBC-001", Consumers: []string{"PBC-002"}},
			{ID: "EVT-102", Topic: "iot.telemetry.synced", Direction: "sub", ProducerPBCID: "PBC-001"},
		},
	})
	carbonDesign := StampADSchemaVersion(ADContract{
		StageScope: ADStageScopePBCDetail,
		PBCs:       []ADPBC{{ID: "PBC-004", Name: "能碳管理域", Responsibility: "能耗计量与碳排核算"}},
	})

	inputs := []ADProjectUnitInput{
		{Unit: "pbc-iot", UnitName: "物联接入域", Source: ADProjectSourceDraft, View: overviewView(t, "pbc-iot", iotDesign)},
		{Unit: "pbc-alarm", UnitName: "告警工单域", Source: ADProjectSourceDraft, View: overviewView(t, "pbc-alarm", alarmDesign)},
		{Unit: "pbc-carbon", UnitName: "能碳管理域", Source: ADProjectSourceDraft, View: overviewView(t, "pbc-carbon", carbonDesign)},
	}
	ov := BuildADProjectOverview(inputs)

	// 1) 跨 PBC 异步事件流应准确汇总出 3 条且双向去重
	flowTopics := map[string]string{}
	for _, f := range ov.EventFlows {
		flowTopics[f.Topic] = f.ProducerID + "->" + f.ConsumerKey
	}
	if len(ov.EventFlows) != 3 {
		t.Fatalf("预期 3 条跨 PBC 异步事件流，实得 %d：%+v", len(ov.EventFlows), ov.EventFlows)
	}
	if flowTopics["iot.alarm.raised"] != "PBC-001->pbc-alarm#PBC-002" {
		t.Fatalf("iot.alarm.raised 应连到 pbc-alarm#PBC-002，实得 %q", flowTopics["iot.alarm.raised"])
	}
	if flowTopics["iot.meter.reported"] != "PBC-001->pbc-carbon#PBC-004" {
		t.Fatalf("iot.meter.reported 按名称应连到 pbc-carbon#PBC-004，实得 %q", flowTopics["iot.meter.reported"])
	}
	if flowTopics["iot.telemetry.synced"] != "PBC-001->pbc-alarm#PBC-002" {
		t.Fatalf("iot.telemetry.synced 订阅侧默认本单元应连到 pbc-alarm#PBC-002，实得 %q", flowTopics["iot.telemetry.synced"])
	}

	// 2) ACT-018 不得误报 EVENT_CONSUMER_UNKNOWN；GHOST-999 仍必须报 EVENT_CONSUMER_UNKNOWN
	var unknownDiags []ADOverviewDiagnostic
	for _, d := range ov.Diagnostics {
		if d.Code == "EVENT_CONSUMER_UNKNOWN" {
			unknownDiags = append(unknownDiags, d)
		}
	}
	if len(unknownDiags) != 1 || !strings.Contains(unknownDiags[0].Text, "GHOST-999") {
		t.Fatalf("仅 GHOST-999 应报 EVENT_CONSUMER_UNKNOWN，ACT-018 不应误报，实得 %+v", unknownDiags)
	}
}

func TestPBCDetailStageD2PromptAndValidationAllowSiblingPBCConsumers(t *testing.T) {
	base := StampADSchemaVersion(ADContract{
		StageScope: ADStageScopePBCDetail,
		PBCs:       []ADPBC{{ID: "PBC-001", Name: "物联接入域", Responsibility: "设备接入"}},
		Actors:     []ADActor{{ID: "ACT-018", Name: "外部短信网关", Kind: "system"}},
		Components: []ADComponent{{ID: "CMP-001", Name: "接入服务", OwnerPBCID: "PBC-001"}},
		Events: []ADEvent{
			{ID: "EVT-001", Topic: "iot.alarm.raised", Direction: "pub", ProducerPBCID: "PBC-001", ProducerComponentID: "CMP-001", Consumers: []string{"PBC-002"}},
		},
		EventSpecs: []ADEventSpec{
			{ID: "ESPC-001", Topic: "iot.alarm.raised", Direction: "pub", ProducerPBCID: "PBC-001", OwnerComponentID: "CMP-001", ConsumerPBCIDs: []string{"PBC-002"}},
		},
	})

	// 1) 单 PBC 详细设计下引用兄弟 PBC-002 作为事件消费方不得触发 REF_TARGET_MISSING
	for _, iss := range ValidateADDesignModel(base) {
		if iss.Code == CodeRefTargetMissing && strings.Contains(iss.Text, "PBC-002") {
			t.Fatalf("pbc_detail 事件消费方引用兄弟 PBC-002 不应触发 REF_TARGET_MISSING：%+v", iss)
		}
	}

	// 2) Stage D2 Prompt 必须注入全部兄弟 PBC 清单与消费方规则
	pctx := &ADPBCDesignContext{
		UnitID: "pbc-iot", UnitName: "物联接入域", PBCID: "PBC-001", PBCName: "物联接入域",
		SiblingPBCs: []ADPBCReference{
			{ID: "PBC-002", Name: "告警工单域", Responsibility: "告警收敛与派单"},
			{ID: "PBC-004", Name: "能碳管理域", Responsibility: "能耗与碳排核算"},
		},
	}
	sys, user, ok := ADDesignPrompt(ADStageInput{
		Run:        ADDesignRun{RunID: "run-d2", Scope: "pbc:pbc-iot", Mode: ADDesignModePBCDetail, BRDVersion: "1.0"},
		Stage:      ADDesignStageD,
		SubStage:   ADDesignStageD2,
		Base:       base,
		PBCContext: pctx,
	})
	if !ok {
		t.Fatal("Stage D2 应生成模型 Prompt")
	}
	for _, want := range []string{"本项目全部兄弟 PBC 清单", "PBC-002 告警工单域", "PBC-004 能碳管理域", "ACT-xxx"} {
		if !strings.Contains(user, want) && !strings.Contains(sys, want) {
			t.Fatalf("Stage D2 Prompt 应包含 %q", want)
		}
	}
}

func TestPBCDetailStageEFiltersRequirementsByTargetPBC(t *testing.T) {
	makePBC4Contract := func(coverReq30 bool) ADContract {
		reqIDs := []string{}
		if coverReq30 {
			reqIDs = []string{"REQ-030"}
		}
		return StampADSchemaVersion(ADContract{
			StageScope: ADStageScopePBCDetail,
			PBCs:       []ADPBC{{ID: "PBC-004", Name: "能碳管理域", Responsibility: "园区能耗计量与碳排核算"}},
			Requirements: []ADRequirement{
				{ID: "REQ-011", Title: "物联设备协议接入", PBCID: "PBC-001"},
				{ID: "REQ-030", Title: "园区碳排放核算", PBCID: "PBC-004"},
			},
			BusinessRules: []ADBusinessRule{
				{ID: "RUL-011", Statement: "设备上线必须通过鉴权", RequirementIDs: []string{"REQ-011"}},
				{ID: "RUL-030", Statement: "碳排因子按月生效", RequirementIDs: []string{"REQ-030"}},
			},
			Aggregates: []ADAggregate{{
				ID: "AGG-001", Name: "碳核算单", Root: "碳核算单", PBCID: "PBC-004",
				Entities: []ADAggregateEntity{{ID: "ENT-001", Name: "碳核算单"}},
			}},
			Tables: []ADTable{{ID: "TBL-001", Name: "carbon_ledger", AggregateID: "AGG-001", PBCID: "PBC-004"}},
			UseCases: []ADUseCase{
				{ID: "UC-001", Name: "月度碳排核算", RequirementIDs: reqIDs},
			},
			AcceptanceScenarios: []ADAcceptanceScenario{
				{
					ID: "AT-001", Name: "生成月度碳排报表", UseCaseID: "UC-001", RequirementIDs: reqIDs,
					Given: "已同步电表用量", When: "触发月度核算", Then: "产出碳排台账并冻结",
				},
			},
		})
	}

	// 1) 覆盖本 PBC 需求 REQ-030，未覆盖他域 REQ-011：0 条 AT_REQUIREMENT_UNCOVERED、0 条 AT_CRITICAL_REQUIREMENT_UNCOVERED
	covered := makePBC4Contract(true)
	issuesCovered := ValidateADDesignStage(ADDesignStageE, covered)
	for _, iss := range issuesCovered {
		if iss.Code == CodeRequirementUncovered || iss.Code == CodeATCriticalRequirementUncovered {
			t.Fatalf("覆盖本 PBC 的 REQ-030 后绝不应因他域 REQ-011 报错或告警：%+v", iss)
		}
	}

	// 2) 漏掉本 PBC 的 REQ-030：必须对 REQ-030 报阻断 AT_REQUIREMENT_UNCOVERED，仍绝不因 REQ-011 报错
	uncovered := makePBC4Contract(false)
	issuesUncovered := ValidateADDesignStage(ADDesignStageE, uncovered)
	foundReq30Block := false
	for _, iss := range issuesUncovered {
		if strings.Contains(iss.Text, "REQ-011") {
			t.Fatalf("阶段 E 绝不应拿其他 PBC 需求 REQ-011 报错：%+v", iss)
		}
		if iss.Code == CodeRequirementUncovered && iss.Severity == ADSeverityBlock && strings.Contains(iss.Text, "REQ-030") {
			foundReq30Block = true
		}
	}
	if !foundReq30Block {
		t.Fatalf("漏覆盖本 PBC 的 REQ-030 必须触发 block 级 AT_REQUIREMENT_UNCOVERED，实得 %+v", issuesUncovered)
	}

	// 3) Stage E Prompt 仅聚焦本 PBC 需求 REQ-030，剔除他域 REQ-011
	_, userPrompt, ok := ADDesignPrompt(ADStageInput{
		Run:   ADDesignRun{RunID: "run-e", Scope: "pbc:pbc-carbon", Mode: ADDesignModePBCDetail, BRDVersion: "1.0"},
		Stage: ADDesignStageE,
		Base:  covered,
	})
	if !ok {
		t.Fatal("Stage E 应生成模型 Prompt")
	}
	if !strings.Contains(userPrompt, "REQ-030") {
		t.Fatalf("Stage E Prompt 必须包含本 PBC 需求 REQ-030")
	}
	if strings.Contains(userPrompt, "REQ-011") {
		t.Fatalf("Stage E Prompt 不应包含其他 PBC 需求 REQ-011")
	}

	// 4) ScopeADContractToPBC 能基于宏观多 PBC 契约的章节/能力归属自动推导 REQ-011 -> PBC-001、REQ-030 -> PBC-004
	macro := StampADSchemaVersion(ADContract{
		PBCs: []ADPBC{
			{ID: "PBC-001", Name: "物联接入域", Responsibility: "设备协议接入"},
			{ID: "PBC-004", Name: "能碳管理域", Responsibility: "能耗计量与碳排核算"},
		},
		Requirements: []ADRequirement{
			{ID: "REQ-011", Title: "网关协议解析", ADMeta: ADMeta{Source: &ADSourceLoc{Section: "3.1 物联接入域"}}},
			{ID: "REQ-030", Title: "碳排因子计算", ADMeta: ADMeta{Source: &ADSourceLoc{Section: "3.4 能碳管理域"}}},
		},
	})
	scoped4, ok := ScopeADContractToPBC(macro, "PBC-004")
	if !ok {
		t.Fatal("ScopeADContractToPBC 应成功裁剪 PBC-004")
	}
	gotPBC := map[string]string{}
	for _, r := range scoped4.Requirements {
		gotPBC[r.ID] = r.PBCID
	}
	if gotPBC["REQ-011"] != "PBC-001" || gotPBC["REQ-030"] != "PBC-004" {
		t.Fatalf("ScopeADContractToPBC 应准确归属需求 PBCID，实得 %+v", gotPBC)
	}
}
