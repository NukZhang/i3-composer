package wf_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

type splitTestModel struct {
	calls     []string
	failD2    bool
	d1Payload json.RawMessage
	d2Payload json.RawMessage
}

func (m *splitTestModel) SupportsStageDSplit() bool { return true }

func (m *splitTestModel) Complete(_ context.Context, in domain.ADStageInput) (domain.ADStageOutput, error) {
	label := in.Stage
	if in.SubStage != "" {
		label = in.SubStage
	}
	m.calls = append(m.calls, label)
	switch label {
	case domain.ADDesignStageD1:
		return domain.ADStageOutput{Design: m.d1Payload, Model: "split-mock", Tokens: 100, Attempts: 1}, nil
	case domain.ADDesignStageD2:
		if m.failD2 {
			m.failD2 = false
			return domain.ADStageOutput{}, &domain.ADStageModelFailure{Attempts: 1, Tokens: 50, Err: errors.New("模拟 D2 瞬时超时")}
		}
		return domain.ADStageOutput{Design: m.d2Payload, Model: "split-mock", Tokens: 120, Attempts: 1}, nil
	default:
		return domain.ADStageOutput{}, errors.New("unexpected stage " + label)
	}
}

func TestDesignStageDSplitAndResumeReusesD1(t *testing.T) {
	ctx := context.Background()
	log := designStore(t)
	proj := "p-split"
	brdText := "# 验收需求\n\n## 业务角色\n- 承包商：提交\n\n## 业务需求\n- REQ-001 承包商提交完工申请\n\n## 业务场景\n- 承包商提交完工申请\n\n## 业务规则\n- RUL-001 完工申请须审核\n"
	for _, name := range []string{store.ADDesignLedger, "units"} {
		if err := log.Ensure(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := log.Append(ctx, "units", store.FactBRDSaved, "BA", map[string]any{"proj": proj, "v": "0.1", "text": brdText}); err != nil {
		t.Fatal(err)
	}

	runID := "adrun-split-1"
	// 先写入 A/B/C 完成的基线快照。
	base := domain.ADContract{
		SchemaVersion:   domain.ADContractSchemaVersion,
		Requirements:    []domain.ADRequirement{{ID: "REQ-001", Title: "提交完工申请"}},
		Actors:          []domain.ADActor{{ID: "ACT-001", Name: "承包商", Kind: "person"}},
		Scenarios:       []domain.ADScenario{{ID: "SCN-001", Name: "提交", ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"}}},
		BusinessRules:   []domain.ADBusinessRule{{ID: "RUL-001", Statement: "须审核"}},
		Domains:         []domain.ADDomain{{ID: "DOM-001", Name: "交付"}},
		Subdomains:      []domain.ADSubdomain{{ID: "SUB-001", Name: "验收", Kind: "core", DomainID: "DOM-001"}},
		BoundedContexts: []domain.ADBoundedContext{{ID: "CTX-001", Name: "验收上下文", SubdomainID: "SUB-001"}},
		PBCs:            []domain.ADPBC{{ID: "PBC-001", Name: "验收服务", Responsibility: "验收", ContextID: "CTX-001"}},
		Concepts:        []domain.ADConcept{{ID: "CON-001", Name: "验收单", Color: domain.ADConceptMomentInterval, DomainID: "DOM-001", ContextID: "CTX-001"}},
		Aggregates: []domain.ADAggregate{{
			ID: "AGG-001", Name: "验收单", Root: "验收单", PBCID: "PBC-001",
			Entities:   []domain.ADAggregateEntity{{ID: "ENT-001", Name: "验收单"}},
			Invariants: []domain.ADInvariant{{ID: "INV-001", Statement: "须审核", RuleIDs: []string{"RUL-001"}}},
		}},
	}
	if _, err := log.AppendOp(ctx, store.ADDesignLedger, runID+"/started", store.FactADDesignRunStarted, "x-architect", domain.ADDesignRun{
		RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem,
		BRDVersion: "0.1", BRDDigest: domain.ADBRDDigest(brdText),
		SpecVersion: domain.ADDesignSpecVersion, SchemaVersion: domain.ADContractSchemaVersion,
		AgentID: "x-architect", Model: "split-mock", Stage: domain.ADDesignStageA, State: domain.ADDesignStateRunning,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.AppendOp(ctx, store.ADDesignLedger, runID+"/stage/C", store.FactADDesignStageFinished, "x-architect", domain.ADDesignStageFact{
		RunID: runID, ProjectID: proj, Stage: domain.ADDesignStageC, State: "finished", Design: &base,
	}); err != nil {
		t.Fatal(err)
	}

	m := &splitTestModel{
		failD2: true,
		d1Payload: json.RawMessage(`{
			"components":[{"id":"CMP-001","name":"验收服务","type":"service","ownerPbcId":"PBC-001"}],
			"datastores":[{"id":"DST-001","name":"验收库","kind":"postgres","ownerPbcId":"PBC-001"}],
			"middleware":[],
			"deployments":[{"id":"DEP-001","name":"验收部署","kind":"service","pbcId":"PBC-001","componentIds":["CMP-001"]}],
			"tables":[{"id":"TBL-001","name":"acceptance","aggregateId":"AGG-001","pbcId":"PBC-001","columns":[{"id":"COL-001","name":"id","type":"bigint","primaryKey":true}],"indexes":[{"id":"IDX-001","name":"idx_id","columns":["id"]}],"constraints":[{"id":"CONS-001","name":"pk_acc","kind":"primary","columns":["id"]}]}],
			"indexes":[],
			"constraints":[],
			"migrations":[{"id":"MIG-001","name":"001_init","tableIds":["TBL-001"]}]
		}`),
		d2Payload: json.RawMessage(`{
			"apis":[{"id":"API-001","name":"提交验收","method":"POST","path":"/api/v1/acceptances","direction":"north_south","providerPbcId":"PBC-001","providerComponentId":"CMP-001","consumers":["ACT-001"],"request":"applyId","response":"acceptanceId"}],
			"apiSpecs":[{"id":"ASPC-001","apiId":"POST /api/v1/acceptances","direction":"north_south","ownerPbcId":"PBC-001","ownerComponentId":"CMP-001","consumerPbcIds":["ACT-001"]}],
			"events":[{"id":"EVT-001","topic":"acceptance.submitted","direction":"pub","producerPbcId":"PBC-001","payload":"acceptanceId"}],
			"eventSpecs":[{"id":"ESPC-001","topic":"acceptance.submitted","direction":"pub","producerPbcId":"PBC-001","ownerComponentId":"CMP-001","idempotencyKey":"eventId","retryPolicy":"exp-backoff-3","orderingKey":"acceptanceId","dlqTopic":"acceptance.dlq"}],
			"systemSequences":[{"id":"SSEQ-001","name":"提交验收","scenarioId":"SCN-001","messages":[{"id":"MSG-001","from":"ACT-001","to":"CMP-001","kind":"sync","ref":"POST /api/v1/acceptances"}]}],
			"pbcSequences":[{"id":"PSEQ-001","name":"域内落库","pbcId":"PBC-001","scenarioId":"SCN-001","messages":[{"id":"MSG-002","from":"CMP-001","to":"DST-001","kind":"sync","ref":"POST /api/v1/acceptances"}]}]
		}`),
	}
	acts := &wf.Activities{D: wf.Deps{Log: log, DesignModel: m}}

	// 第 1 次执行 Stage D：D1 成功，D2 模拟超时 -> blocked，但 D1 检查点已随失败事实落账。
	res1, err := acts.DesignStageD(ctx, wf.DesignStageInput{
		DesignRunInput: wf.DesignRunInput{RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
		Stage:          domain.ADDesignStageD,
		OpID:           runID + "/stage/D",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res1.State != wf.DesignStageBlocked {
		t.Fatalf("期望首次 D 因 D2 超时停在 blocked，实际 %+v", res1)
	}
	if len(m.calls) != 2 || m.calls[0] != "D1" || m.calls[1] != "D2" {
		t.Fatalf("首次应依次调用 D1 -> D2，实际 %v", m.calls)
	}

	// 第 2 次从 Stage D 续跑（resumeFrom=D）：必须跳过 D1，直接调用 D2 并收敛 done！
	res2, err := acts.DesignStageD(ctx, wf.DesignStageInput{
		DesignRunInput: wf.DesignRunInput{RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1", ResumeFrom: domain.ADDesignStageD},
		Stage:          domain.ADDesignStageD,
		OpID:           runID + "_retry_1/stage/D",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.State != wf.DesignStageDone {
		t.Fatalf("续跑应完成 Stage D，实际 %+v", res2)
	}
	if len(m.calls) != 3 || m.calls[2] != "D2" {
		t.Fatalf("续跑必须复用 D1 检查点仅调用 D2，实际调用序列 %v", m.calls)
	}

	facts, _ := log.Load(ctx, store.ADDesignLedger)
	runs, _ := store.ProjectADDesignRuns(facts, proj)
	rv := runs.ADDesignRunOf(runID)
	if rv == nil || rv.Design == nil || len(rv.Design.Components) != 1 || len(rv.Design.Tables) != 1 || len(rv.Design.APIs) != 1 || len(rv.Design.EventSpecs) != 1 {
		t.Fatalf("合并后快照不完整：%+v", rv)
	}
	if rv.Design.EventSpecs[0].DLQTopic != "acceptance.dlq" {
		t.Fatalf("eventSpecs 可靠性字段应完整落盘：%+v", rv.Design.EventSpecs[0])
	}
	lastStage := rv.Stages[len(rv.Stages)-1]
	if len(lastStage.SubStages) != 2 || !lastStage.SubStages[0].Reused || lastStage.SubStages[1].SubStage != "D2" {
		t.Fatalf("阶段完成事实应记录 D1(reused)+D2 子步骤遥测：%+v", lastStage.SubStages)
	}
}
