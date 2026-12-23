package wf_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 分阶段设计编排的夹具模型（Gitee #IL48ZS T3）。
//
// 它只证明编排、校验闸、失败恢复与定点修正的形状正确，不证明模型生成质量：
// 本机没有真实模型凭据，生成质量属于评测阶段（T11）的事。这一点在测试报告里
// 也要写清楚，不拿夹具输出冒充「设计可用」。

// fixtureModel 按阶段给固定产出，并记录每次调用。
type fixtureModel struct {
	mu    sync.Mutex
	calls []domain.ADStageInput
	// byStage 是每个阶段第 k 次调用（从 0 起）的回答；k 超出时用最后一个。
	byStage map[string][]func(in domain.ADStageInput) (domain.ADStageOutput, error)
	// reply 是可直接用的固定 JSON（按阶段）。
	reply map[string]string
}

func newFixtureModel() *fixtureModel {
	return &fixtureModel{byStage: map[string][]func(domain.ADStageInput) (domain.ADStageOutput, error){}, reply: map[string]string{}}
}

func (m *fixtureModel) Complete(_ context.Context, in domain.ADStageInput) (domain.ADStageOutput, error) {
	m.mu.Lock()
	m.calls = append(m.calls, in)
	seq := m.byStage[in.Stage]
	idx := 0
	for _, c := range m.calls {
		if c.Stage == in.Stage {
			idx++
		}
	}
	idx--
	m.mu.Unlock()
	if len(seq) > 0 {
		if idx >= len(seq) {
			idx = len(seq) - 1
		}
		return seq[idx](in)
	}
	if raw, ok := m.reply[in.Stage]; ok {
		return domain.ADStageOutput{Design: json.RawMessage(raw), Model: "fixture-model", Tokens: 100}, nil
	}
	return domain.ADStageOutput{}, fmt.Errorf("夹具没有为阶段 %s 准备回答（测试不该调用它）", in.Stage)
}

func (m *fixtureModel) ModelName() string { return "fixture-model" }

func (m *fixtureModel) count(stage string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, c := range m.calls {
		if c.Stage == stage {
			n++
		}
	}
	return n
}

func (m *fixtureModel) last(stage string) (domain.ADStageInput, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.calls) - 1; i >= 0; i-- {
		if m.calls[i].Stage == stage {
			return m.calls[i], true
		}
	}
	return domain.ADStageInput{}, false
}

// 各阶段的「正常」产出。每个块都写成能通过该阶段确定性校验的最小形状。
const (
	fixtureB = `{
  "domains": [{"id": "DOM-001", "name": "园区运维"}],
  "subdomains": [{"id": "SUB-001", "name": "完工验收", "kind": "core", "domainId": "DOM-001"}],
  "boundedContexts": [{"id": "CTX-001", "name": "验收上下文", "subdomainId": "SUB-001"}],
  "contextMappings": [{"id": "MAP-001", "fromContextId": "CTX-001", "toContextId": "CTX-001", "kind": "acl"}],
  "pbcs": [{"id": "PBC-001", "name": "验收", "responsibility": "负责完工验收", "contextId": "CTX-001"}],
  "concepts": [{"id": "CON-001", "name": "完工申请", "color": "moment_interval", "domainId": "DOM-001", "contextId": "CTX-001"}],
  "conceptRelations": [{"id": "CREL-001", "fromConceptId": "CON-001", "toConceptId": "CON-001", "kind": "包含"}]
}`
	fixtureC = `{
  "aggregates": [{
    "id": "AGG-001", "name": "完工申请", "root": "完工申请", "pbcId": "PBC-001", "contextId": "CTX-001",
    "entities": [{"id": "ENT-001", "name": "完工申请"}],
    "commands": [{"id": "CMD-01", "name": "提交", "ruleIds": ["RUL-001"]}],
    "invariants": [{"id": "INV-001", "statement": "同一申请只能验收一次", "ruleIds": ["RUL-001"]}],
    "stateMachine": [{"id": "ST-001", "from": "待验收", "to": "已验收", "ruleId": "RUL-001"}],
    "domainEvents": [{"id": "DEV-001", "name": "完工验收通过", "topic": "acceptance.passed"}]
  }]
}`
	fixtureD = `{
  "components": [{"id": "CMP-001", "name": "验收服务", "type": "service", "ownerPbcId": "PBC-001"}],
  "datastores": [{"id": "DST-001", "name": "验收库", "kind": "postgres", "ownerPbcId": "PBC-001"}],
  "middleware": [{"id": "MW-001", "name": "事件总线", "kind": "kafka", "ownerPbcId": "PBC-001"}],
  "deployments": [{"id": "DEP-001", "name": "验收部署", "kind": "service", "pbcId": "PBC-001", "componentIds": ["CMP-001"]}],
  "apis": [{"id": "API-01", "name": "提交完工申请", "method": "POST", "path": "/acceptances", "direction": "north_south",
    "request": "完工申请内容与附件清单", "response": "验收单号与当前状态",
    "providerPbcId": "PBC-001", "providerComponentId": "CMP-001", "schema": "acceptance/v1"}],
  "events": [{"id": "EVT-001", "name": "验收通过", "topic": "acceptance.passed", "direction": "pub", "producerPbcId": "PBC-001"}],
  "apiSpecs": [{"id": "ASPC-001", "apiId": "POST /acceptances", "direction": "north_south", "ownerPbcId": "PBC-001", "version": "v1"}],
  "eventSpecs": [{"id": "ESPC-001", "topic": "acceptance.passed", "direction": "pub", "producerPbcId": "PBC-001", "version": "v1"}],
  "tables": [{"id": "TBL-001", "name": "acceptance", "aggregateId": "AGG-001", "pbcId": "PBC-001",
    "columns": [{"id": "COL-001", "name": "id", "type": "uuid", "primaryKey": true}]}],
  "systemSequences": [{"id": "SSEQ-001", "name": "提交并验收", "scenarioId": "SCN-001",
    "messages": [{"id": "MSG-001", "from": "ACT-001", "to": "PBC-001", "kind": "sync", "ref": "POST /acceptances"}]}]
}`
	// E 阶段要求每条需求都有覆盖：夹具把两条需求都连上用例与断言。
	fixtureE = `{
  "useCases": [{"id": "UC-001", "name": "提交完工申请", "actorIds": ["ACT-001"], "requirementIds": ["REQ-001", "REQ-002"]}],
  "activityFlows": [{"id": "AF-001", "name": "提交与验收", "useCaseId": "UC-001", "steps": ["承包商提交", "运行主管验收", "驳回后再次提交"]}],
  "acceptanceScenarios": [{"id": "AT-01", "name": "提交后验收通过", "given": "申请处于待验收", "when": "运行主管验收", "then": "状态变为已验收",
    "useCaseId": "UC-001", "requirementIds": ["REQ-001"]},
   {"id": "AT-02", "name": "驳回后再次提交", "given": "申请已被驳回", "when": "承包商再次提交", "then": "状态回到待验收",
    "useCaseId": "UC-001", "requirementIds": ["REQ-002"]}],
  "traceLinks": [{"fromType": "requirement", "fromId": "REQ-001", "toType": "acceptanceScenario", "toId": "AT-01"},
    {"fromType": "requirement", "fromId": "REQ-002", "toType": "acceptanceScenario", "toId": "AT-02"}]
}`
	fixtureF = `{
  "openQuestions": [{"id": "OQ-001", "question": "验收超时如何提醒？"}],
  "traceLinks": [{"fromType": "requirement", "fromId": "REQ-001", "toType": "useCase", "toId": "UC-001"}],
  "decisions": [
    {"id": "ADR-001", "kind": "pbc_boundary", "title": "验收独立成 PBC", "status": "accepted",
     "requirementIds": ["REQ-001"], "options": [{"id": "ADO-001", "name": "并入其他 PBC", "pros": ["少一个部署"], "cons": ["边界不清"]},
     {"id": "ADO-002", "name": "独立验收 PBC", "pros": ["职责清晰"], "cons": ["多一个部署"]}],
     "choice": "独立验收 PBC", "rationale": "验收职责与提交方分离", "consequences": ["独立部署与数据边界"],
     "affects": ["PBC-001"]},
    {"id": "ADR-002", "kind": "aggregate_consistency", "title": "验收单状态与结论同事务", "status": "accepted",
     "requirementIds": ["REQ-001"], "options": [{"id": "ADO-003", "name": "拆开存储", "pros": ["表小"], "cons": ["可能不一致"]},
     {"id": "ADO-004", "name": "同聚合同事务", "pros": ["不变量成立"], "cons": ["聚合稍大"]}],
     "choice": "同聚合同事务", "rationale": "只能验收一次", "consequences": ["单一写入口"],
     "affects": ["AGG-001", "TBL-001"]},
    {"id": "ADR-003", "kind": "data_ownership", "title": "验收库只归验收 PBC", "status": "accepted",
     "requirementIds": ["REQ-001"], "options": [{"id": "ADO-005", "name": "共享库", "pros": ["查询方便"], "cons": ["跨 PBC 写库"]},
     {"id": "ADO-006", "name": "独立库", "pros": ["数据边界清晰"], "cons": ["跨域要走接口"]}],
     "choice": "独立库", "rationale": "数据所有权与 PBC 边界一致", "consequences": ["跨域只走接口或事件"],
     "affects": ["PBC-001", "DST-001", "TBL-001"]}
  ]
}`
)

// designBRD 是一份能被确定性解析器抽出需求、角色与场景的 BRD。
const designBRD = `# 园区运维需求

## 背景

本系统支撑园区供热运维。

## 业务需求

- 承包商提交完工申请，运行主管验收
- 验收不通过时承包商可再次提交

## 角色

- 承包商：负责提交完工申请
- 运行主管：负责验收

## 业务场景

- 承包商提交完工申请后由运行主管验收

## 业务规则

- 同一完工申请只能验收一次，驳回后可再次提交
`

// newDesignFixture 准备一本干净账：项目 + BRD + 设计 Activity。
func newDesignFixture(t *testing.T) (*store.Store, *wf.Activities, *fixtureModel, string) {
	t.Helper()
	log := designStore(t)
	ctx := t.Context()
	for _, name := range []string{store.ADDesignLedger, "units"} {
		if err := log.Ensure(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := log.Append(ctx, store.ADDesignLedger, store.FactProjectCreated, "PA",
		map[string]any{"id": "p1", "ws": "w1", "name": "园区运维"}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "units", store.FactBRDSaved, "BA",
		map[string]any{"proj": "p1", "v": "0.1", "text": designBRD}); err != nil {
		t.Fatal(err)
	}
	m := newFixtureModel()
	m.reply["B"] = fixtureB
	m.reply["C"] = fixtureC
	m.reply["D"] = fixtureD
	m.reply["E"] = fixtureE
	m.reply["F"] = fixtureF
	acts := &wf.Activities{D: wf.Deps{Log: log, DesignModel: m}}
	return log, acts, m, store.ADDesignLedger
}

// runAllStages 依次执行 A–F，返回每一步的结果。
func runAllStages(t *testing.T, acts *wf.Activities, runID, instance string, from string) []wf.DesignStageResult {
	t.Helper()
	var out []wf.DesignStageResult
	for _, stage := range domain.ADDesignStagesFrom(from) {
		res, err := runStage(t, acts, runID, instance, stage)
		if err != nil {
			t.Fatalf("阶段 %s 返回错误：%v", stage, err)
		}
		out = append(out, res)
		if res.State != wf.DesignStageDone {
			break
		}
	}
	return out
}

func runStage(t *testing.T, acts *wf.Activities, runID, instance, stage string) (wf.DesignStageResult, error) {
	t.Helper()
	call := map[string]func(context.Context, wf.DesignStageInput) (wf.DesignStageResult, error){
		"A": acts.DesignStageA, "B": acts.DesignStageB, "C": acts.DesignStageC,
		"D": acts.DesignStageD, "E": acts.DesignStageE, "F": acts.DesignStageF,
	}[stage]
	if call == nil {
		t.Fatalf("未知阶段 %s", stage)
	}
	return call(t.Context(), wf.DesignStageInput{
		DesignRunInput: wf.DesignRunInput{RunID: runID, ProjectID: "p1", Scope: "system", BRDVersion: "0.1"},
		Stage:          stage, OpID: instance + "/stage/" + stage,
	})
}

func designRuns(t *testing.T, log *store.Store, runID string) *store.ADDesignRunView {
	t.Helper()
	facts, err := log.Load(t.Context(), store.ADDesignLedger)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.ProjectADDesignRuns(facts, "p1")
	if err != nil {
		t.Fatal(err)
	}
	run := v.ADDesignRunOf(runID)
	if run == nil {
		t.Fatalf("账本里找不到运行 %s", runID)
	}
	return run
}

func factTypes(t *testing.T, log *store.Store) []string {
	t.Helper()
	facts, err := log.Load(t.Context(), store.ADDesignLedger)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(facts))
	for _, f := range facts {
		if strings.HasPrefix(f.Type, "ad.design.") {
			out = append(out, f.Type)
		}
	}
	return out
}

// 1. A 阶段不调模型：夹具断言 A 阶段 Complete 调用次数为 0。
func TestDesignStageADoesNotCallModel(t *testing.T) {
	_, acts, m, _ := newDesignFixture(t)
	if res, err := runStage(t, acts, "run-a", "inst-a", "A"); err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("A 阶段应完成：%+v %v", res, err)
	}
	if n := m.count("A"); n != 0 {
		t.Fatalf("A 阶段不应调用模型，实际 %d 次", n)
	}
	if total := len(m.calls); total != 0 {
		t.Fatalf("跑完 A 阶段时不应有任何模型调用，实际 %d 次（%v）", total, m.calls)
	}
}

// 2. 完整 A→F 走通，落账顺序正确，最终状态 done。
func TestDesignRunCompletesAtoF(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	results := runAllStages(t, acts, "run-full", "inst-full", "A")
	if len(results) != 6 {
		t.Fatalf("应跑完 6 个阶段，实际 %d：%+v", len(results), results)
	}
	for _, r := range results {
		if r.State != wf.DesignStageDone {
			t.Fatalf("阶段 %s 应完成，实际 %+v", r.Stage, r)
		}
	}
	run := designRuns(t, log, "run-full")
	if run.State != domain.ADDesignStateDone {
		t.Fatalf("最终状态应为 done，实际 %s（%s）", run.State, run.Detail)
	}
	if run.Design == nil || len(run.Design.PBCs) == 0 || len(run.Design.AcceptanceScenarios) == 0 {
		t.Fatalf("最终快照应包含各阶段产物：%+v", run.Design)
	}
	// 阶段完成事实的顺序就是 A–F。
	var finished []string
	for _, s := range run.Stages {
		if s.State == "finished" {
			finished = append(finished, s.Stage)
		}
	}
	if strings.Join(finished, "") != "ABCDEF" {
		t.Fatalf("阶段完成顺序应为 A→F，实际 %v", finished)
	}
	// B–F 各调一次模型，A 一次都没有。
	for _, st := range []string{"A", "B", "C", "D", "E", "F"} {
		want := 1
		if st == "A" {
			want = 0
		}
		if n := m.count(st); n != want {
			t.Fatalf("阶段 %s 模型调用次数应为 %d，实际 %d", st, want, n)
		}
	}
}

//  3. 每阶段的确定性校验真的拦得住：B–E 各构造一个阻断输出，断言进入修正、
//     修正超限后 blocked，且不进入下一阶段。
func TestDesignStageGatesBlockBtoE(t *testing.T) {
	cases := []struct {
		stage string
		// bad 是模型反复给出的阻断输出。
		bad string
		// next 是「不该被执行」的下一阶段。
		next string
	}{
		{"B", `{"domains":[{"id":"DOM-001","name":"园区运维"}],"subdomains":[],"boundedContexts":[],"pbcs":[]}`, "C"},
		{"C", `{"aggregates":[{"id":"AGG-001","name":"完工申请","root":"完工申请","entities":[{"id":"ENT-001","name":"完工申请"}],
			"invariants":[{"id":"INV-001","statement":"只能验收一次"}]}]}`, "D"},
		{"D", `{"apis":[{"id":"API-01","method":"POST","path":"/acceptances"}],"tables":[]}`, "E"},
		{"E", `{"useCases":[],"acceptanceScenarios":[]}`, "F"},
	}
	for _, tc := range cases {
		t.Run(tc.stage, func(t *testing.T) {
			log, acts, m, _ := newDesignFixture(t)
			runID := "run-block-" + tc.stage
			// 先跑到本阶段之前：B 之前只有 A，C 之前是 A→B，依此类推。
			runUntil(t, acts, runID, "inst-"+tc.stage, prevStageOf(tc.stage))
			m.reply[tc.stage] = tc.bad
			res, err := runStage(t, acts, runID, "inst-"+tc.stage, tc.stage)
			if err != nil {
				t.Fatal(err)
			}
			if res.State != wf.DesignStageBlocked {
				t.Fatalf("%s 阶段应 blocked，实际 %+v", tc.stage, res)
			}
			if n := m.count(tc.stage); n != 1+domain.ADDesignMaxFixRounds {
				t.Fatalf("%s 阶段应调用 1 次生成 + %d 轮修正，实际 %d 次", tc.stage, domain.ADDesignMaxFixRounds, n)
			}
			if n := m.count(tc.next); n != 0 {
				t.Fatalf("被拦住的 %s 之后不应执行 %s，实际调用 %d 次", tc.stage, tc.next, n)
			}
			run := designRuns(t, log, runID)
			if run.State != domain.ADDesignStateBlocked || run.Stage != tc.stage {
				t.Fatalf("运行应停在 blocked/%s，实际 %s/%s", tc.stage, run.State, run.Stage)
			}
			if len(run.Issues) == 0 {
				t.Fatal("blocked 必须留下诊断")
			}
			if run.Design == nil {
				t.Fatal("blocked 必须保留已完成阶段的产物")
			}
			// 失败阶段自身也落一条 failed 事实，带上诊断。
			var failed *store.ADDesignStageRecord
			for i := range run.Stages {
				if run.Stages[i].Stage == tc.stage && run.Stages[i].State == "failed" {
					failed = &run.Stages[i]
				}
			}
			if failed == nil || len(failed.Issues) == 0 {
				t.Fatalf("失败阶段应落诊断：%+v", run.Stages)
			}
		})
	}
}

// runUntil 从 A 顺序跑到 end（含），每一步都必须是 done。
func runUntil(t *testing.T, acts *wf.Activities, runID, instance, end string) {
	t.Helper()
	for _, stage := range domain.ADDesignStagesFrom("A") {
		res, err := runStage(t, acts, runID, instance, stage)
		if err != nil {
			t.Fatalf("阶段 %s 返回错误：%v", stage, err)
		}
		if res.State != wf.DesignStageDone {
			t.Fatalf("前置阶段 %s 应完成，实际 %+v", stage, res)
		}
		if stage == end {
			return
		}
	}
}

func prevStageOf(stage string) string {
	switch stage {
	case "B":
		return "A"
	case "C":
		return "B"
	case "D":
		return "C"
	case "E":
		return "D"
	}
	return ""
}

// 4. 修正只改指定对象：夹具记录收到的修正请求，断言请求里只有 issue 指向的对象。
func TestDesignCorrectionTargetsOnlyIssues(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	runID := "run-fix"
	// B 阶段第一次给出缺上下文的 PBC；修正轮给出正确产出。
	m.byStage["B"] = []func(domain.ADStageInput) (domain.ADStageOutput, error){
		func(domain.ADStageInput) (domain.ADStageOutput, error) {
			return domain.ADStageOutput{Design: json.RawMessage(`{
				"domains":[{"id":"DOM-001","name":"园区运维"}],
				"subdomains":[{"id":"SUB-001","name":"完工验收","kind":"core","domainId":"DOM-001"}],
				"boundedContexts":[{"id":"CTX-001","name":"验收上下文","subdomainId":"SUB-001"}],
				"pbcs":[{"id":"PBC-001","name":"验收","responsibility":"负责验收","contextId":"CTX-001"},
				        {"id":"PBC-002","name":"结算","responsibility":"负责结算"}]}`),
				Model: "fixture-model", Tokens: 10}, nil
		},
		func(in domain.ADStageInput) (domain.ADStageOutput, error) {
			// 修正轮：只应看到 PBC-002 与它的问题。
			return domain.ADStageOutput{Design: json.RawMessage(`{
				"domains":[{"id":"DOM-001","name":"园区运维"}],
				"subdomains":[{"id":"SUB-001","name":"完工验收","kind":"core","domainId":"DOM-001"}],
				"boundedContexts":[{"id":"CTX-001","name":"验收上下文","subdomainId":"SUB-001"}],
				"pbcs":[{"id":"PBC-001","name":"验收","responsibility":"负责验收","contextId":"CTX-001"},
				        {"id":"PBC-002","name":"结算","responsibility":"负责结算","contextId":"CTX-001"}]}`),
				Model: "fixture-model", Tokens: 10}, nil
		},
	}
	res, err := runStage(t, acts, runID, "inst-fix", "A")
	if err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("A 阶段应完成：%+v %v", res, err)
	}
	res, err = runStage(t, acts, runID, "inst-fix", "B")
	if err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("B 阶段经一轮修正应完成：%+v %v", res, err)
	}
	last, ok := m.last("B")
	if !ok {
		t.Fatal("B 阶段应有模型调用")
	}
	if last.Attempt != 1 {
		t.Fatalf("修正轮应标记 Attempt=1，实际 %d", last.Attempt)
	}
	if len(last.Targets) != 1 || last.Targets[0] != "PBC-002" {
		t.Fatalf("修正目标只应是 PBC-002，实际 %v", last.Targets)
	}
	if len(last.Issues) != 1 || last.Issues[0].Code != domain.CodePBCContextMissing {
		t.Fatalf("修正请求只应带那条诊断，实际 %+v", last.Issues)
	}
	// 账本里也要留下「这一轮改了什么」的证据。
	run := designRuns(t, log, runID)
	var corrected *store.ADDesignStageRecord
	for i := range run.Stages {
		if run.Stages[i].State == "corrected" {
			corrected = &run.Stages[i]
		}
	}
	if corrected == nil || len(corrected.TargetIDs) != 1 || corrected.TargetIDs[0] != "PBC-002" {
		t.Fatalf("修正轮必须落账目标对象：%+v", run.Stages)
	}
}

// 5. 换版作废：A 阶段后改 BRD 版本，后续阶段落账前拒绝并作废，不覆盖。
func TestDesignVoidsOnBRDChange(t *testing.T) {
	log, acts, _, _ := newDesignFixture(t)
	runID := "run-void"
	if res, err := runStage(t, acts, runID, "inst-void", "A"); err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("A 阶段应完成：%+v %v", res, err)
	}
	// 人改稿并保存成新版本。
	if _, err := log.Append(t.Context(), "units", store.FactBRDSaved, "BA",
		map[string]any{"proj": "p1", "v": "0.2", "text": designBRD + "\n- 新增：驳回后可再次提交\n"}); err != nil {
		t.Fatal(err)
	}
	res, err := runStage(t, acts, runID, "inst-void", "B")
	if err != nil {
		t.Fatal(err)
	}
	if res.State != wf.DesignStageVoided {
		t.Fatalf("换版后应作废，实际 %+v", res)
	}
	run := designRuns(t, log, runID)
	if !run.Voided {
		t.Fatal("运行记录必须标 voided")
	}
	if run.State != domain.ADDesignStateFailed {
		t.Fatalf("作废的运行应为 failed，实际 %s", run.State)
	}
	if run.StageDone("B") {
		t.Fatal("作废的运行不应留下 B 阶段完成记录")
	}
	// 新稿没有被覆盖：新版本仍然是账本上最新的一版。
	brdFacts, err := log.Load(t.Context(), "units")
	if err != nil {
		t.Fatal(err)
	}
	bv, err := store.ProjectBRD(brdFacts, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if bv.V != "0.2" {
		t.Fatalf("新稿应保持为最新版，实际 %s", bv.V)
	}
}

// 6. 取消：取消后状态 canceled，没有半份设计落账。
func TestDesignCancelStopsStages(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	runID := "run-cancel"
	if res, err := runStage(t, acts, runID, "inst-cancel", "A"); err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("A 阶段应完成：%+v %v", res, err)
	}
	before := len(factTypes(t, log))
	if _, err := log.AppendOp(t.Context(), store.ADDesignLedger, runID+"/canceled",
		store.FactADDesignRunCanceled, "PA", domain.ADDesignCancel{
			RunID: runID, ProjectID: "p1", Stage: "B", By: "PA", Reason: "需求方改了范围",
		}); err != nil {
		t.Fatal(err)
	}
	res, err := runStage(t, acts, runID, "inst-cancel", "B")
	if err != nil {
		t.Fatal(err)
	}
	if res.State != wf.DesignStageCanceled {
		t.Fatalf("取消后阶段应回 canceled，实际 %+v", res)
	}
	if n := m.count("B"); n != 0 {
		t.Fatalf("取消后不应再调模型，实际 %d 次", n)
	}
	// 取消本身是唯一新增的事实：没有半份设计落账。
	after := factTypes(t, log)
	if len(after) != before+1 {
		t.Fatalf("取消后不应再落阶段事实，前后 %d → %d：%v", before, len(after), after)
	}
	run := designRuns(t, log, runID)
	if run.State != domain.ADDesignStateCanceled {
		t.Fatalf("运行应为 canceled，实际 %s", run.State)
	}
	if len(run.Design.PBCs) != 0 {
		t.Fatalf("取消的运行不应带出半份设计：%+v", run.Design.PBCs)
	}
}

// 7. 恢复：从 blocked 的 C 阶段重试能继续到 D。
func TestDesignResumesFromBlockedStage(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	runID := "run-resume"
	runUntil(t, acts, runID, "inst-resume-1", "B")
	// 让 C 阶段失败：聚合没有 PBC 归属。
	m.byStage["C"] = []func(domain.ADStageInput) (domain.ADStageOutput, error){
		func(domain.ADStageInput) (domain.ADStageOutput, error) {
			return domain.ADStageOutput{Design: json.RawMessage(`{"aggregates":[{"id":"AGG-001","name":"完工申请","root":"完工申请","entities":[{"id":"ENT-001","name":"完工申请"}]}]}`), Model: "fixture-model"}, nil
		},
	}
	if res, err := runStage(t, acts, runID, "inst-resume-1", "C"); err != nil || res.State != wf.DesignStageBlocked {
		t.Fatalf("C 阶段应 blocked：%+v %v", res, err)
	}
	// 人修好后从 C 重试（新实例，新 OpID），应继续到 D。
	m.byStage["C"] = nil
	m.reply["C"] = fixtureC
	prev := runAllStages(t, acts, runID, "inst-resume-2", "C")
	if len(prev) != 4 {
		t.Fatalf("从 C 恢复应跑 C–F 共 4 步，实际 %+v", prev)
	}
	for _, r := range prev {
		if r.State != wf.DesignStageDone {
			t.Fatalf("恢复后阶段应完成：%+v", r)
		}
	}
	run := designRuns(t, log, runID)
	if run.State != domain.ADDesignStateDone {
		t.Fatalf("恢复后应跑到 done，实际 %s（%s）", run.State, run.Detail)
	}
	// A/B 没有被重跑：模型调用次数仍然是 1。
	if n := m.count("B"); n != 1 {
		t.Fatalf("恢复不应重跑 B 阶段，实际调用 %d 次", n)
	}
}

// 不是 blocked 那个阶段就不能直接跑：防止用恢复入口跳过校验闸。
func TestDesignResumeMustMatchBlockedStage(t *testing.T) {
	_, acts, m, _ := newDesignFixture(t)
	runID := "run-resume-guard"
	m.byStage["B"] = []func(domain.ADStageInput) (domain.ADStageOutput, error){
		func(domain.ADStageInput) (domain.ADStageOutput, error) {
			return domain.ADStageOutput{Design: json.RawMessage(`{}`), Model: "fixture-model"}, nil
		},
	}
	runUntil(t, acts, runID, "inst-guard", "A")
	if res, err := runStage(t, acts, runID, "inst-guard", "B"); err != nil || res.State != wf.DesignStageBlocked {
		t.Fatalf("B 应 blocked：%+v %v", res, err)
	}
	res, err := runStage(t, acts, runID, "inst-guard-2", "D")
	if err != nil {
		t.Fatal(err)
	}
	if res.State != wf.DesignStageBlocked || !strings.Contains(res.Detail, "阶段 B") {
		t.Fatalf("跳阶段应被拒绝并点名停下的阶段：%+v", res)
	}
	if n := m.count("D"); n != 0 {
		t.Fatalf("跳阶段不应调模型，实际 %d 次", n)
	}
}

// 续跑实例号由账本推出：失败一次后重试序号为 1，没有失败时为 0。
func TestDesignRetryAttemptsComeFromLedger(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	runID := "run-retry-num"
	runUntil(t, acts, runID, "inst-num", "B")
	m.byStage["C"] = []func(domain.ADStageInput) (domain.ADStageOutput, error){
		func(domain.ADStageInput) (domain.ADStageOutput, error) {
			return domain.ADStageOutput{Design: json.RawMessage(`{}`), Model: "fixture-model"}, nil
		},
	}
	if res, err := runStage(t, acts, runID, "inst-num", "C"); err != nil || res.State != wf.DesignStageBlocked {
		t.Fatalf("C 应 blocked：%+v %v", res, err)
	}
	facts, err := log.Load(t.Context(), store.ADDesignLedger)
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.ProjectADDesignRuns(facts, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if n := view.RetryAttempts(runID); n != 1 {
		t.Fatalf("失败一次后重试序号应为 1，实际 %d", n)
	}
	if n := view.RetryAttempts("run-not-exist"); n != 0 {
		t.Fatalf("没有失败的运行重试序号应为 0，实际 %d", n)
	}
}

// 8. 幂等：同一阶段 Activity 重放两次，账本不重复。
func TestDesignStageReplayIsIdempotent(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	runID := "run-idem"
	for _, stage := range []string{"A", "B"} {
		if res, err := runStage(t, acts, runID, "inst-idem", stage); err != nil || res.State != wf.DesignStageDone {
			t.Fatalf("阶段 %s 应完成：%+v %v", stage, res, err)
		}
	}
	before := factTypes(t, log)
	callsBefore := m.count("B")
	// 重放同一阶段的同一 OpID。
	for _, stage := range []string{"A", "B"} {
		if res, err := runStage(t, acts, runID, "inst-idem", stage); err != nil || res.State != wf.DesignStageDone {
			t.Fatalf("重放阶段 %s 应直接回报完成：%+v %v", stage, res, err)
		}
	}
	after := factTypes(t, log)
	if len(after) != len(before) {
		t.Fatalf("重放同一阶段不应多落事实：\n前 %v\n后 %v", before, after)
	}
	if n := m.count("B"); n != callsBefore {
		t.Fatalf("重放同一阶段不应重复调模型：%d → %d", callsBefore, n)
	}
}

// 未配置设计模型时：阶段 B–F 落 blocked 并说明原因，不假装跑过。
func TestDesignStageWithoutModelBlocks(t *testing.T) {
	log, _, _, _ := newDesignFixture(t)
	acts := &wf.Activities{D: wf.Deps{Log: log}}
	if res, err := runStage(t, acts, "run-nomodel", "inst-nomodel", "A"); err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("A 阶段不依赖模型，应完成：%+v %v", res, err)
	}
	res, err := runStage(t, acts, "run-nomodel", "inst-nomodel", "B")
	if err != nil {
		t.Fatal(err)
	}
	if res.State != wf.DesignStageBlocked || !strings.Contains(res.Detail, "未配置设计模型") {
		t.Fatalf("没有模型时应 blocked 并说明原因：%+v", res)
	}
	run := designRuns(t, log, "run-nomodel")
	found := false
	for _, i := range run.Issues {
		if i.Code == "DESIGN_MODEL_UNAVAILABLE" {
			found = true
		}
	}
	if !found {
		t.Fatalf("诊断里应写明设计模型不可用：%+v", run.Issues)
	}
}

// 运行记录必须固定「哪版 BRD、摘要、规范、schema、Agent、模型」。
func TestDesignRunPinsBudgetAndConfig(t *testing.T) {
	log, acts, _, _ := newDesignFixture(t)
	if res, err := runStage(t, acts, "run-pin", "inst-pin", "A"); err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("A 阶段应完成：%+v %v", res, err)
	}
	if _, err := runStage(t, acts, "run-pin", "inst-pin", "B"); err != nil {
		t.Fatal(err)
	}
	run := designRuns(t, log, "run-pin")
	r := run.Run
	if r.BRDVersion != "0.1" || r.BRDDigest == "" || r.SpecVersion != domain.ADDesignSpecVersion ||
		r.SchemaVersion != domain.ADContractSchemaVersion || r.AgentID != "x-architect" {
		t.Fatalf("运行记录必须固定输入与规范版本：%+v", r)
	}
	// 阶段事实也要固定模板版本与输出 Schema。
	var b *store.ADDesignStageRecord
	for i := range run.Stages {
		if run.Stages[i].Stage == "B" && run.Stages[i].State == "finished" {
			b = &run.Stages[i]
		}
	}
	if b == nil || b.PromptVersion != domain.ADStagePromptVersionB || b.SchemaID != domain.ADStageSchemaBOut {
		t.Fatalf("B 阶段事实必须带模板版本与输出 Schema：%+v", b)
	}
	if b.Model != "fixture-model" {
		t.Fatalf("阶段事实必须记模型名，实际 %q", b.Model)
	}
}

// var _ 编译期断言：夹具实现满足端口，且 DesignModel 是 wf.Deps 的字段。
var _ domain.ADDesignModel = (*fixtureModel)(nil)

// 阶段入参必须自带幂等键与归属：OpID 决定幂等，RunID 决定这笔事实属于哪次运行。
// 两者都不允许由阶段内部生成——那样重放时就会各算各的。
func TestDesignStageInputCarriesIdentity(t *testing.T) {
	in := wf.DesignStageInput{DesignRunInput: wf.DesignRunInput{RunID: "r", ProjectID: "p"}, Stage: "C", OpID: "x"}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"opId"`, `"runId"`, `"projectId"`, `"stage"`} {
		if !strings.Contains(string(raw), k) {
			t.Fatalf("阶段入参必须带 %s：%s", k, raw)
		}
	}
}

// 阶段事实记录模型调用次数与累计 tokens：格式重问与定点修正消耗都算进去，失败路径也记录。
func TestDesignStageRecordsModelAttemptsAndCumulativeTokens(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	runID := "run-attempts"
	m.byStage["B"] = []func(domain.ADStageInput) (domain.ADStageOutput, error){
		func(domain.ADStageInput) (domain.ADStageOutput, error) {
			return domain.ADStageOutput{Design: json.RawMessage(`{
				"domains":[{"id":"DOM-001","name":"园区运维"}],
				"subdomains":[{"id":"SUB-001","name":"完工验收","kind":"core","domainId":"DOM-001"}],
				"boundedContexts":[{"id":"CTX-001","name":"验收上下文","subdomainId":"SUB-001"}],
				"pbcs":[{"id":"PBC-001","name":"验收","responsibility":"负责验收","contextId":"CTX-001"},
				        {"id":"PBC-002","name":"结算","responsibility":"负责结算"}]}`),
				Model: "fixture-model", Tokens: 30, Attempts: 2}, nil
		},
		func(domain.ADStageInput) (domain.ADStageOutput, error) {
			return domain.ADStageOutput{Design: json.RawMessage(`{
				"domains":[{"id":"DOM-001","name":"园区运维"}],
				"subdomains":[{"id":"SUB-001","name":"完工验收","kind":"core","domainId":"DOM-001"}],
				"boundedContexts":[{"id":"CTX-001","name":"验收上下文","subdomainId":"SUB-001"}],
				"pbcs":[{"id":"PBC-001","name":"验收","responsibility":"负责验收","contextId":"CTX-001"},
				        {"id":"PBC-002","name":"结算","responsibility":"负责结算","contextId":"CTX-001"}]}`),
				Model: "fixture-model", Tokens: 40, Attempts: 1}, nil
		},
	}
	if res, err := runStage(t, acts, runID, "inst-attempts", "A"); err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("A 阶段应完成：%+v %v", res, err)
	}
	res, err := runStage(t, acts, runID, "inst-attempts", "B")
	if err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("B 阶段经一轮修正应完成：%+v %v", res, err)
	}
	run := designRuns(t, log, runID)
	var b *store.ADDesignStageRecord
	for i := range run.Stages {
		if run.Stages[i].Stage == "B" && run.Stages[i].State == "finished" {
			b = &run.Stages[i]
		}
	}
	if b == nil {
		t.Fatalf("缺少 B 阶段完成事实：%+v", run.Stages)
	}
	if b.Corrections != 1 || b.ModelAttempts != 3 || b.Tokens != 70 {
		t.Fatalf("阶段事实应记录累计尝试与 tokens：%+v", b)
	}
}

// 模型失败（如连续非 JSON 达上限）也要把尝试次数与累计 tokens 写进失败阶段事实与诊断。
func TestDesignStageFailureRecordsModelAttemptsAndTokens(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	runID := "run-attempts-fail"
	m.byStage["B"] = []func(domain.ADStageInput) (domain.ADStageOutput, error){
		func(domain.ADStageInput) (domain.ADStageOutput, error) {
			return domain.ADStageOutput{}, &domain.ADStageModelFailure{
				Attempts: 3, Tokens: 15,
				Err: fmt.Errorf("模型回答连续 3 次不是合法 JSON（累计 tokens=15）"),
			}
		},
	}
	if res, err := runStage(t, acts, runID, "inst-attempts-fail", "A"); err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("A 阶段应完成：%+v %v", res, err)
	}
	res, err := runStage(t, acts, runID, "inst-attempts-fail", "B")
	if err != nil {
		t.Fatal(err)
	}
	if res.State != wf.DesignStageBlocked {
		t.Fatalf("模型失败应 blocked：%+v", res)
	}
	run := designRuns(t, log, runID)
	var failed *store.ADDesignStageRecord
	for i := range run.Stages {
		if run.Stages[i].Stage == "B" && run.Stages[i].State == "failed" {
			failed = &run.Stages[i]
		}
	}
	if failed == nil || failed.ModelAttempts != 3 || failed.Tokens != 15 {
		t.Fatalf("失败阶段事实应记录尝试次数与累计 tokens：%+v", failed)
	}
	if !strings.Contains(res.Detail, "调用模型失败") {
		t.Fatalf("失败说明应保留：%+v", res)
	}
}

// TestDesignResumesAfterBlockedStageBForBoundedFailure：B 阶段受控失败（如 HTTP 524）后
// 从 B 续跑：A 的产物被复用、不重复完成 A，最终 done（Gitee #IL4IIE）。
func TestDesignResumesAfterBlockedStageBForBoundedFailure(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	runID := "wf-run-b-block"
	m.byStage["B"] = []func(in domain.ADStageInput) (domain.ADStageOutput, error){
		func(domain.ADStageInput) (domain.ADStageOutput, error) {
			return domain.ADStageOutput{}, fmt.Errorf("上游响应 HTTP 524")
		},
		func(domain.ADStageInput) (domain.ADStageOutput, error) {
			return domain.ADStageOutput{Design: json.RawMessage(fixtureB), Model: "fixture-model", Tokens: 100}, nil
		},
	}
	// 首次：A 完成，B 调用模型失败 → blocked/B。
	if res, err := runStage(t, acts, runID, "inst-first", "A"); err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("A 应完成：%+v %v", res, err)
	}
	if res, err := runStage(t, acts, runID, "inst-first", "B"); err != nil || res.State != wf.DesignStageBlocked {
		t.Fatalf("B 失败应 blocked：%+v %v", res, err)
	}
	run := designRuns(t, log, runID)
	if run.State != domain.ADDesignStateBlocked || run.Stage != "B" {
		t.Fatalf("运行应停在 blocked/B：%s/%s", run.State, run.Stage)
	}
	if run.Design == nil || len(run.Design.Requirements) == 0 {
		t.Fatalf("失败的 B 应保留已完成的 A 快照：%+v", run.Design)
	}
	var failedCode string
	for _, is := range run.Issues {
		if is.Code == "DESIGN_MODEL_FAILED" {
			failedCode = is.Code
		}
	}
	if failedCode == "" {
		t.Fatalf("B 失败应写 DESIGN_MODEL_FAILED 诊断：%+v", run.Issues)
	}

	// 续跑：只从 B 开始，A 不再调度；最终 done。
	done, calls := runDesignWorkflow(t, acts, "inst_first_retry_1", wf.DesignRunInput{
		RunID: runID, ProjectID: "p1", Scope: "system", BRDVersion: "0.1", ResumeFrom: "B",
	})
	want := []string{wf.ActDesignStageB, wf.ActDesignStageC, wf.ActDesignStageD,
		wf.ActDesignStageE, wf.ActDesignStageF}
	if strings.Join(calls, ",") != strings.Join(want, ",") {
		t.Fatalf("续跑应只从 B 调度到 F，实际 %v", calls)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(done.GetResult().GetValue()), &out); err != nil {
		t.Fatal(err)
	}
	if out["state"] != domain.ADDesignStateDone {
		t.Fatalf("续跑后应 done：%v", out)
	}
	if run := designRuns(t, log, runID); run.State != domain.ADDesignStateDone || run.Stage != "F" {
		t.Fatalf("账本应变为 done/F：%s/%s", run.State, run.Stage)
	}
	if n := m.count("A"); n != 0 {
		t.Fatalf("续跑不得重跑 A：模型 A 调用 %d", n)
	}
	// A 的完成事实只有一条（复用，不重复生成）。
	facts, err := log.Load(t.Context(), store.ADDesignLedger)
	if err != nil {
		t.Fatal(err)
	}
	finishedA := 0
	for _, f := range facts {
		if f.Type != store.FactADDesignStageFinished {
			continue
		}
		var p domain.ADDesignStageFact
		if err := json.Unmarshal(f.Payload, &p); err == nil && p.RunID == runID && p.Stage == domain.ADDesignStageA {
			finishedA++
		}
	}
	if finishedA != 1 {
		t.Fatalf("A 阶段完成事实应只有 1 条，实际 %d", finishedA)
	}
}

// TestDesignStageAMergesExternalSystemsIntoActors 盯设计阶段产物（不是只测解析函数）：
// A 跑完后落账的契约里，外部系统以 Kind=system 出现在 Actors 中，与业务角色区分。
func TestDesignStageAMergesExternalSystemsIntoActors(t *testing.T) {
	log := designStore(t)
	ctx := t.Context()
	for _, name := range []string{store.ADDesignLedger, "units"} {
		if err := log.Ensure(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := log.Append(ctx, store.ADDesignLedger, store.FactProjectCreated, "PA",
		map[string]any{"id": "p-ext", "ws": "w1", "name": "外部系统项目"}); err != nil {
		t.Fatal(err)
	}
	const md = `# 某配送平台 BRD

## 2. 参与者

- 站点调度员：安排配送

## 3. 外部系统

- 支付网关：处理在线支付与退款
- 地图服务（第三方）：提供地址解析

## 4. 业务旅程

1. 下单：填写地址并支付。
2. 配送：调度员安排骑手送达。

## 5. 业务需求

- 调度员查看待配送订单。
`
	if _, err := log.Append(ctx, "units", store.FactBRDSaved, "BA",
		map[string]any{"proj": "p-ext", "v": "0.1", "text": md}); err != nil {
		t.Fatal(err)
	}
	acts := &wf.Activities{D: wf.Deps{Log: log}}
	if res, err := acts.DesignStageA(ctx, wf.DesignStageInput{
		DesignRunInput: wf.DesignRunInput{RunID: "run-ext", ProjectID: "p-ext", Scope: "system", BRDVersion: "0.1"},
		Stage:          "A", OpID: "inst-ext/stage/A",
	}); err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("A 阶段应完成：%+v %v", res, err)
	}
	facts, err := log.Load(ctx, store.ADDesignLedger)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := store.ProjectADDesignRuns(facts, "p-ext")
	if err != nil {
		t.Fatal(err)
	}
	run := runs.ADDesignRunOf("run-ext")
	if run == nil || run.Design == nil {
		t.Fatalf("A 阶段完成后应有契约快照：%+v", run)
	}
	byName := map[string]domain.ADActor{}
	for _, a := range run.Design.Actors {
		byName[a.Name] = a
	}
	if role, ok := byName["站点调度员"]; !ok || role.Kind != "" {
		t.Fatalf("业务角色应保留且不带 system 类型：%+v", run.Design.Actors)
	}
	for _, name := range []string{"支付网关", "地图服务"} {
		ext, ok := byName[name]
		if !ok {
			t.Fatalf("A 阶段契约 Actors 应包含外部系统 %q：%+v", name, run.Design.Actors)
		}
		if ext.Kind != "system" {
			t.Fatalf("外部系统 %q 应以 Kind=system 登记：%+v", name, ext)
		}
		if ext.ID == "" || ext.Source == nil || ext.Source.Section != "3. 外部系统" {
			t.Fatalf("外部系统 %q 应保留稳定 ID 与来源：%+v", name, ext)
		}
	}
	if len(run.Design.Scenarios) != 2 {
		t.Fatalf("旅程场景应产出 2 条：%+v", run.Design.Scenarios)
	}
	// 外部系统不能被误当成业务角色写进 Kind 为空的角色列表里。
	if len(run.Design.Actors) != 3 {
		t.Fatalf("Actors 应为 1 个业务角色 + 2 个外部系统：%+v", run.Design.Actors)
	}
}
