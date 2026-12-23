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

type scriptedSplitModel struct {
	calls []domain.ADStageInput
	reply func(callIdx int, in domain.ADStageInput) (domain.ADStageOutput, error)
}

func (m *scriptedSplitModel) SupportsStageDSplit() bool { return true }

func (m *scriptedSplitModel) Complete(_ context.Context, in domain.ADStageInput) (domain.ADStageOutput, error) {
	idx := len(m.calls)
	m.calls = append(m.calls, in)
	return m.reply(idx, in)
}

func seedSplitRunBase(t *testing.T, log *store.Store, proj, runID string, base domain.ADContract) {
	t.Helper()
	ctx := context.Background()
	brdText := "# 验收需求\n\n## 业务角色\n- 承包商：提交\n\n## 业务需求\n- REQ-001 承包商提交完工申请\n\n## 业务场景\n- 承包商提交完工申请\n\n## 业务规则\n- RUL-001 完工申请须审核\n"
	for _, name := range []string{store.ADDesignLedger, "units"} {
		if err := log.Ensure(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := log.Append(ctx, "units", store.FactBRDSaved, "BA", map[string]any{"proj": proj, "v": "0.1", "text": brdText}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.AppendOp(ctx, store.ADDesignLedger, runID+"/started", store.FactADDesignRunStarted, "x-architect", domain.ADDesignRun{
		RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem,
		BRDVersion: "0.1", BRDDigest: domain.ADBRDDigest(brdText),
		SpecVersion: domain.ADDesignSpecVersion, SchemaVersion: domain.ADContractSchemaVersion,
		AgentID: "x-architect", Model: "scripted-mock", Stage: domain.ADDesignStageA, State: domain.ADDesignStateRunning,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.AppendOp(ctx, store.ADDesignLedger, runID+"/stage/C", store.FactADDesignStageFinished, "x-architect", domain.ADDesignStageFact{
		RunID: runID, ProjectID: proj, Stage: domain.ADDesignStageC, State: "finished", Design: &base,
	}); err != nil {
		t.Fatal(err)
	}
}

func minimalSplitBaseContract() domain.ADContract {
	return domain.ADContract{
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
}

// TestDesignStageDD2FailureDoesNotPolluteD1CheckpointOnResume 复现盲审 P0-2 路径 A：
// D1 成功、D2 含坏 events/pbcSequences 失败后，resumeFrom=D 产出省略可选块的干净 D2 必须成功收敛。
func TestDesignStageDD2FailureDoesNotPolluteD1CheckpointOnResume(t *testing.T) {
	ctx := context.Background()
	log := designStore(t)
	proj, runID := "p-p02a", "adrun-p02a"
	seedSplitRunBase(t, log, proj, runID, minimalSplitBaseContract())

	cleanD1 := json.RawMessage(`{
		"components":[{"id":"CMP-001","name":"验收服务","type":"service","ownerPbcId":"PBC-001"}],
		"datastores":[{"id":"DST-001","name":"验收库","kind":"postgres","ownerPbcId":"PBC-001"}],
		"middleware":[],
		"deployments":[{"id":"DEP-001","name":"验收部署","kind":"service","pbcId":"PBC-001","componentIds":["CMP-001"]}],
		"tables":[{"id":"TBL-001","name":"acceptance","aggregateId":"AGG-001","pbcId":"PBC-001","columns":[{"id":"COL-001","name":"id","type":"bigint","primaryKey":true}],"indexes":[{"id":"IDX-001","name":"idx_id","columns":["id"]}],"constraints":[{"id":"CONS-001","name":"pk_acc","kind":"primary","columns":["id"]}]}],
		"indexes":[],"constraints":[],"migrations":[{"id":"MIG-001","name":"001_init","tableIds":["TBL-001"]}]
	}`)
	dirtyD2 := json.RawMessage(`{
		"apis":[{"id":"API-001","name":"提交验收","method":"POST","path":"/api/v1/acceptances","direction":"north_south","providerPbcId":"PBC-001","providerComponentId":"CMP-001","consumers":["ACT-001"],"request":"applyId","response":"acceptanceId"}],
		"apiSpecs":[{"id":"ASPC-001","apiId":"POST /api/v1/acceptances","direction":"north_south","ownerPbcId":"PBC-001","ownerComponentId":"CMP-001","consumerPbcIds":["ACT-001"]}],
		"events":[{"id":"EVT-BAD","topic":"ghost.orphan","direction":"sub","consumers":["PBC-001"]}],
		"systemSequences":[{"id":"SSEQ-001","name":"提交验收","scenarioId":"SCN-001","messages":[{"id":"MSG-001","from":"ACT-001","to":"CMP-001","kind":"sync","ref":"POST /api/v1/acceptances"}]}],
		"pbcSequences":[{"id":"PSEQ-BAD","name":"坏时序","pbcId":"PBC-404","scenarioId":"SCN-001","messages":[{"id":"MSG-BAD","from":"GHOST","to":"CMP-001","kind":"sync","ref":"POST /bad"}]}]
	}`)
	// 续跑时返回干净且故意省略可选块 events/pbcSequences 的 D2 JSON。
	cleanD2OmitOptional := json.RawMessage(`{
		"apis":[{"id":"API-001","name":"提交验收","method":"POST","path":"/api/v1/acceptances","direction":"north_south","providerPbcId":"PBC-001","providerComponentId":"CMP-001","consumers":["ACT-001"],"request":"applyId","response":"acceptanceId"}],
		"apiSpecs":[{"id":"ASPC-001","apiId":"POST /api/v1/acceptances","direction":"north_south","ownerPbcId":"PBC-001","ownerComponentId":"CMP-001","consumerPbcIds":["ACT-001"]}],
		"systemSequences":[{"id":"SSEQ-001","name":"提交验收","scenarioId":"SCN-001","messages":[{"id":"MSG-001","from":"ACT-001","to":"CMP-001","kind":"sync","ref":"POST /api/v1/acceptances"}]}]
	}`)

	resuming := false
	m := &scriptedSplitModel{
		reply: func(_ int, in domain.ADStageInput) (domain.ADStageOutput, error) {
			if in.SubStage == domain.ADDesignStageD1 {
				return domain.ADStageOutput{Design: cleanD1, Model: "mock", Tokens: 50, Attempts: 1}, nil
			}
			if !resuming {
				return domain.ADStageOutput{Design: dirtyD2, Model: "mock", Tokens: 60, Attempts: 1}, nil
			}
			return domain.ADStageOutput{Design: cleanD2OmitOptional, Model: "mock", Tokens: 60, Attempts: 1}, nil
		},
	}
	acts := &wf.Activities{D: wf.Deps{Log: log, DesignModel: m}}

	res1, err := acts.DesignStageD(ctx, wf.DesignStageInput{
		DesignRunInput: wf.DesignRunInput{RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
		Stage:          domain.ADDesignStageD, OpID: runID + "/stage/D",
	})
	if err != nil || res1.State != wf.DesignStageBlocked {
		t.Fatalf("首次含脏 D2 应停在 blocked：res=%+v err=%v", res1, err)
	}

	// 检查投影中的 StageD1Design 已被彻底净化，不含任何 D2 脏块。
	facts, _ := log.Load(ctx, store.ADDesignLedger)
	runs, _ := store.ProjectADDesignRuns(facts, proj)
	rv := runs.ADDesignRunOf(runID)
	if rv == nil || rv.StageD1Design == nil || len(rv.StageD1Design.Events) != 0 || len(rv.StageD1Design.PBCSequences) != 0 {
		t.Fatalf("StageD1Design 必须净化掉 D2 脏块：%+v", rv.StageD1Design)
	}

	resuming = true
	res2, err := acts.DesignStageD(ctx, wf.DesignStageInput{
		DesignRunInput: wf.DesignRunInput{RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1", ResumeFrom: domain.ADDesignStageD},
		Stage:          domain.ADDesignStageD, OpID: runID + "_resume/stage/D",
	})
	if err != nil || res2.State != wf.DesignStageDone {
		t.Fatalf("resumeFrom=D 干净续跑必须成功通过，不得受旧脏块污染：res=%+v err=%v", res2, err)
	}
}

// TestDesignStageDStaleCheckpointInvalidatedByNewerStageC 复现盲审 P0-2 路径 B：
// Stage D 失败后若追加新版 Stage C（新增 AGG-002），必须失效旧 D1 检查点并保留 AGG-002。
func TestDesignStageDStaleCheckpointInvalidatedByNewerStageC(t *testing.T) {
	ctx := context.Background()
	log := designStore(t)
	proj, runID := "p-p02b", "adrun-p02b"
	base1 := minimalSplitBaseContract()
	seedSplitRunBase(t, log, proj, runID, base1)

	cleanD1 := json.RawMessage(`{
		"components":[{"id":"CMP-001","name":"验收服务","type":"service","ownerPbcId":"PBC-001"}],
		"datastores":[{"id":"DST-001","name":"验收库","kind":"postgres","ownerPbcId":"PBC-001"}],
		"middleware":[],
		"deployments":[{"id":"DEP-001","name":"验收部署","kind":"service","pbcId":"PBC-001","componentIds":["CMP-001"]}],
		"tables":[{"id":"TBL-001","name":"acceptance","aggregateId":"AGG-001","pbcId":"PBC-001","columns":[{"id":"COL-001","name":"id","type":"bigint","primaryKey":true}],"indexes":[{"id":"IDX-001","name":"idx_id","columns":["id"]}],"constraints":[{"id":"CONS-001","name":"pk_acc","kind":"primary","columns":["id"]}]}],
		"indexes":[],"constraints":[],"migrations":[{"id":"MIG-001","name":"001_init","tableIds":["TBL-001"]}]
	}`)
	cleanD2 := json.RawMessage(`{
		"apis":[
			{"id":"API-001","name":"提交验收","method":"POST","path":"/api/v1/acceptances","direction":"north_south","providerPbcId":"PBC-001","providerComponentId":"CMP-001","consumers":["ACT-001"],"request":"applyId","response":"acceptanceId"},
			{"id":"API-002","name":"查询复核单","method":"GET","path":"/api/v1/reviews","direction":"north_south","providerPbcId":"PBC-001","providerComponentId":"CMP-001","consumers":["ACT-001"],"request":"id","response":"review"}
		],
		"apiSpecs":[
			{"id":"ASPC-001","apiId":"POST /api/v1/acceptances","direction":"north_south","ownerPbcId":"PBC-001","ownerComponentId":"CMP-001","consumerPbcIds":["ACT-001"]},
			{"id":"ASPC-002","apiId":"GET /api/v1/reviews","direction":"north_south","ownerPbcId":"PBC-001","ownerComponentId":"CMP-001","consumerPbcIds":["ACT-001"]}
		],
		"systemSequences":[{"id":"SSEQ-001","name":"提交验收","scenarioId":"SCN-001","messages":[{"id":"MSG-001","from":"ACT-001","to":"CMP-001","kind":"sync","ref":"POST /api/v1/acceptances"}]}]
	}`)

	failD2 := true
	m := &scriptedSplitModel{
		reply: func(_ int, in domain.ADStageInput) (domain.ADStageOutput, error) {
			if in.SubStage == domain.ADDesignStageD1 {
				return domain.ADStageOutput{Design: cleanD1, Model: "mock", Tokens: 50, Attempts: 1}, nil
			}
			if failD2 {
				failD2 = false
				return domain.ADStageOutput{}, errors.New("模拟首次 D2 失败")
			}
			return domain.ADStageOutput{Design: cleanD2, Model: "mock", Tokens: 60, Attempts: 1}, nil
		},
	}
	acts := &wf.Activities{D: wf.Deps{Log: log, DesignModel: m}}
	if res, err := acts.DesignStageD(ctx, wf.DesignStageInput{
		DesignRunInput: wf.DesignRunInput{RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
		Stage:          domain.ADDesignStageD, OpID: runID + "/stage/D",
	}); err != nil || res.State != wf.DesignStageBlocked {
		t.Fatalf("首次 D 应停在 blocked：%v %+v", err, res)
	}

	// 追加新版 Stage C 完成事实，新增 AGG-002。
	base2 := base1
	base2.Aggregates = append(append([]domain.ADAggregate{}, base1.Aggregates...), domain.ADAggregate{
		ID: "AGG-002", Name: "复核单", Root: "复核单", PBCID: "PBC-001",
		Entities:   []domain.ADAggregateEntity{{ID: "ENT-002", Name: "复核单"}},
		Invariants: []domain.ADInvariant{{ID: "INV-002", Statement: "须审核", RuleIDs: []string{"RUL-001"}}},
	})
	if _, err := log.AppendOp(ctx, store.ADDesignLedger, runID+"/stage/C_v2", store.FactADDesignStageFinished, "x-architect", domain.ADDesignStageFact{
		RunID: runID, ProjectID: proj, Stage: domain.ADDesignStageC, State: "finished", Design: &base2,
	}); err != nil {
		t.Fatal(err)
	}
	facts, _ := log.Load(ctx, store.ADDesignLedger)
	runs, _ := store.ProjectADDesignRuns(facts, proj)
	if rv := runs.ADDesignRunOf(runID); rv.StageD1Design != nil {
		t.Fatalf("新 Stage C 完成后必须清空旧 StageD1Design，实际仍残留")
	}

	// 再次运行 Stage D：必须重跑 D1 且保留新版 AGG-002！
	callsBefore := len(m.calls)
	res2, err := acts.DesignStageD(ctx, wf.DesignStageInput{
		DesignRunInput: wf.DesignRunInput{RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
		Stage:          domain.ADDesignStageD, OpID: runID + "/stage/D_v2",
	})
	if err != nil || res2.State != wf.DesignStageDone {
		t.Fatalf("新版 Stage C 后重跑 Stage D 应成功：%v %+v", err, res2)
	}
	if len(m.calls)-callsBefore != 2 || m.calls[callsBefore].SubStage != domain.ADDesignStageD1 {
		t.Fatalf("旧检查点失效后必须重新执行 D1 -> D2，实际新增调用 %d 次", len(m.calls)-callsBefore)
	}
	facts, _ = log.Load(ctx, store.ADDesignLedger)
	runs, _ = store.ProjectADDesignRuns(facts, proj)
	if rv := runs.ADDesignRunOf(runID); rv == nil || rv.Design == nil || len(rv.Design.Aggregates) != 2 {
		t.Fatalf("重跑 Stage D 不得抹除新版 Stage C 新增的 AGG-002，实际聚合数=%d", len(rv.Design.Aggregates))
	}
}

// TestDesignStageDRespectsMaxFixRoundsAndRoutesSubStageTelemetry 验证 P2-1：
// D1 修正 + 统一修正总轮次严格不超过 ADDesignMaxFixRounds(=2)，且遥测记在真实路由的子步骤下。
func TestDesignStageDRespectsMaxFixRoundsAndRoutesSubStageTelemetry(t *testing.T) {
	ctx := context.Background()
	log := designStore(t)
	proj, runID := "p-p21", "adrun-p21"
	seedSplitRunBase(t, log, proj, runID, minimalSplitBaseContract())

	// D1 首次故意缺 ownerPbcId 触发 1 轮 D1 修正，第二次 D1 修正干净；
	// 随后 D2 持续产出带错误码冲突的接口，验证统一修正最多再跑 1 轮（总计 2 <= ADDesignMaxFixRounds）。
	badD1 := json.RawMessage(`{
		"components":[{"id":"CMP-001","name":"验收服务","type":"service"}],
		"datastores":[{"id":"DST-001","name":"验收库","kind":"postgres","ownerPbcId":"PBC-001"}],
		"deployments":[{"id":"DEP-001","name":"验收部署","kind":"service","pbcId":"PBC-001","componentIds":["CMP-001"]}],
		"tables":[{"id":"TBL-001","name":"acceptance","aggregateId":"AGG-001","pbcId":"PBC-001","columns":[{"id":"COL-001","name":"id","type":"bigint","primaryKey":true}],"indexes":[{"id":"IDX-001","name":"idx_id","columns":["id"]}],"constraints":[{"id":"CONS-001","name":"pk_acc","kind":"primary","columns":["id"]}]}],
		"migrations":[{"id":"MIG-001","name":"001_init","tableIds":["TBL-001"]}]
	}`)
	goodD1 := json.RawMessage(`{
		"components":[{"id":"CMP-001","name":"验收服务","type":"service","ownerPbcId":"PBC-001"}],
		"datastores":[{"id":"DST-001","name":"验收库","kind":"postgres","ownerPbcId":"PBC-001"}],
		"deployments":[{"id":"DEP-001","name":"验收部署","kind":"service","pbcId":"PBC-001","componentIds":["CMP-001"]}],
		"tables":[{"id":"TBL-001","name":"acceptance","aggregateId":"AGG-001","pbcId":"PBC-001","columns":[{"id":"COL-001","name":"id","type":"bigint","primaryKey":true}],"indexes":[{"id":"IDX-001","name":"idx_id","columns":["id"]}],"constraints":[{"id":"CONS-001","name":"pk_acc","kind":"primary","columns":["id"]}]}],
		"migrations":[{"id":"MIG-001","name":"001_init","tableIds":["TBL-001"]}]
	}`)
	badD2 := json.RawMessage(`{
		"apis":[
			{"id":"API-001","name":"提交","method":"POST","path":"/api/v1/a","direction":"north_south","providerPbcId":"PBC-001","providerComponentId":"CMP-001","consumers":["ACT-001"],"request":"x","response":"y","errors":[{"code":"E_DUP","meaning":"含义A"}]},
			{"id":"API-002","name":"复核","method":"POST","path":"/api/v1/b","direction":"north_south","providerPbcId":"PBC-001","providerComponentId":"CMP-001","consumers":["ACT-001"],"request":"x","response":"y","errors":[{"code":"E_DUP","meaning":"含义B"}]}
		],
		"apiSpecs":[
			{"id":"ASPC-001","apiId":"POST /api/v1/a","direction":"north_south","ownerPbcId":"PBC-001","ownerComponentId":"CMP-001","consumerPbcIds":["ACT-001"]},
			{"id":"ASPC-002","apiId":"POST /api/v1/b","direction":"north_south","ownerPbcId":"PBC-001","ownerComponentId":"CMP-001","consumerPbcIds":["ACT-001"]}
		],
		"systemSequences":[{"id":"SSEQ-001","name":"提交","scenarioId":"SCN-001","messages":[{"id":"MSG-001","from":"ACT-001","to":"CMP-001","kind":"sync","ref":"POST /api/v1/a"}]}]
	}`)

	d1Calls := 0
	m := &scriptedSplitModel{
		reply: func(_ int, in domain.ADStageInput) (domain.ADStageOutput, error) {
			if in.SubStage == domain.ADDesignStageD1 {
				d1Calls++
				if d1Calls == 1 {
					return domain.ADStageOutput{Design: badD1, Model: "mock-d1", Tokens: 30, Attempts: 1}, nil
				}
				return domain.ADStageOutput{Design: goodD1, Model: "mock-d1", Tokens: 40, Attempts: 1}, nil
			}
			return domain.ADStageOutput{Design: badD2, Model: "mock-d2", Tokens: 50, Attempts: 1}, nil
		},
	}
	acts := &wf.Activities{D: wf.Deps{Log: log, DesignModel: m}}
	res, err := acts.DesignStageD(ctx, wf.DesignStageInput{
		DesignRunInput: wf.DesignRunInput{RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
		Stage:          domain.ADDesignStageD, OpID: runID + "/stage/D",
	})
	if err != nil || res.State != wf.DesignStageBlocked {
		t.Fatalf("预期耗尽预算后停在 blocked：res=%+v err=%v", res, err)
	}
	// 总调用数应为：D1 首次(1) + D1 修正(1) + D2 首次(1) + 统一修正(1) = 4 次（总修正轮 = 2 == ADDesignMaxFixRounds）
	if len(m.calls) != 4 {
		t.Fatalf("总调用应为 4 次（总修正轮上限 2），实际 %d 次", len(m.calls))
	}
	facts, _ := log.Load(ctx, store.ADDesignLedger)
	runs, _ := store.ProjectADDesignRuns(facts, proj)
	rv := runs.ADDesignRunOf(runID)
	last := rv.Stages[len(rv.Stages)-1]
	totalCorr := 0
	for _, ss := range last.SubStages {
		totalCorr += ss.Corrections
	}
	if totalCorr != domain.ADDesignMaxFixRounds {
		t.Fatalf("Stage D 子步骤修正轮合计必须等于 ADDesignMaxFixRounds(%d)，实际 %d（%+v）",
			domain.ADDesignMaxFixRounds, totalCorr, last.SubStages)
	}
}
