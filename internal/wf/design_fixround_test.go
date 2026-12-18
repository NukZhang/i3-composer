package wf_test

import (
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 有界修正的轮数与诊断口径（Gitee #IL48ZS T5）。
//
// 这一组只回答两个问题：
//   - 修正轮数严格等于 1 + ADDesignMaxFixRounds，绝不出现第 3 轮；
//   - 超限停在 blocked，留下的 Issues 是「最后一轮」的诊断，不是第一轮的。
//
// 为什么「最后一轮」值得单独测：失败诊断是给人修设计用的。若保留首轮诊断，
// 人按它改完再重试，会发现「说的还是老问题」——那等于这张失败单永远指不到真正
// 卡住的地方。

// fixRoundsBadB 是 B 阶段第一轮的阻断输出：两个 PBC 都没写上下文，且子域没归属领域。
const fixRoundsBadB = `{
  "domains": [{"id": "DOM-001", "name": "园区运维"}],
  "subdomains": [{"id": "SUB-001", "name": "完工验收", "kind": "core"}],
  "boundedContexts": [{"id": "CTX-001", "name": "验收上下文"}],
  "pbcs": [{"id": "PBC-001", "name": "验收", "responsibility": "负责验收"},
           {"id": "PBC-002", "name": "结算", "responsibility": "负责结算"}]
}`

// fixRoundsBadCMix 是 C 阶段第一轮的阻断输出：聚合没有 PBC 归属，不变量没有规则来源。
const fixRoundsBadCMix = `{
  "aggregates": [{
    "id": "AGG-001", "name": "完工申请", "root": "完工申请",
    "entities": [{"id": "ENT-001", "name": "完工申请"}],
    "invariants": [{"id": "INV-001", "statement": "同一申请只能验收一次"}]
  }]
}`

// 修正轮数严格等于 1 + ADDesignMaxFixRounds：第 3 轮不存在。
func TestDesignFixRoundsAreBoundedExactly(t *testing.T) {
	_, acts, m, _ := newDesignFixture(t)
	runID := "run-rounds"
	runUntil(t, acts, runID, "inst-rounds", "A")
	m.reply["B"] = fixRoundsBadB
	res, err := runStage(t, acts, runID, "inst-rounds", "B")
	if err != nil {
		t.Fatal(err)
	}
	if res.State != wf.DesignStageBlocked {
		t.Fatalf("B 阶段应 blocked：%+v", res)
	}
	want := 1 + domain.ADDesignMaxFixRounds
	if n := m.count("B"); n != want {
		t.Fatalf("B 阶段应调用 1 次生成 + %d 轮修正 = %d 次，实际 %d 次（出现了第 %d 轮就说明没有上界）",
			domain.ADDesignMaxFixRounds, want, n, n)
	}
	if domain.ADDesignMaxFixRounds != 2 {
		t.Fatalf("上限常量应为 2，实际 %d", domain.ADDesignMaxFixRounds)
	}
	// 修正轮的 Attempt 依次是 1、2：没有 3。
	var attempts []int
	m.mu.Lock()
	for _, c := range m.calls {
		if c.Stage == "B" {
			attempts = append(attempts, c.Attempt)
		}
	}
	m.mu.Unlock()
	wantAttempts := []int{0, 1, 2}
	if len(attempts) != len(wantAttempts) {
		t.Fatalf("调用序列应为 %v，实际 %v", wantAttempts, attempts)
	}
	for i, a := range wantAttempts {
		if attempts[i] != a {
			t.Fatalf("第 %d 次调用的 Attempt 应为 %d，实际 %d（全序列 %v）", i+1, a, attempts[i], attempts)
		}
	}
}

// 超限之后的 Issues 是最后一轮的诊断：首轮的问题被修掉、新的问题才是失败原因。
func TestDesignBlockedKeepsLastRoundIssues(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	runID := "run-last-round"
	runUntil(t, acts, runID, "inst-last", "A")
	// 第 1 次：聚合缺 PBC，且不变量缺规则来源。
	// 第 1 轮修正：补上 PBC，但仍然缺规则来源（问题收敛了一半）。
	// 第 2 轮修正：换成一个全新的问题（状态迁移缺规则），首轮的 PBC 问题已不存在。
	m.byStage["C"] = []func(domain.ADStageInput) (domain.ADStageOutput, error){
		fixed(fixRoundsBadCMix),
		fixed(`{"aggregates":[{"id":"AGG-001","name":"完工申请","root":"完工申请","pbcId":"PBC-001",
			"entities":[{"id":"ENT-001","name":"完工申请"}],
			"invariants":[{"id":"INV-001","statement":"同一申请只能验收一次"}]}]}`),
		fixed(`{"aggregates":[{"id":"AGG-001","name":"完工申请","root":"完工申请","pbcId":"PBC-001",
			"entities":[{"id":"ENT-001","name":"完工申请"}],
			"invariants":[{"id":"INV-001","statement":"同一申请只能验收一次","ruleIds":["RUL-001"]}],
			"stateMachine":[{"id":"ST-001","from":"待验收","to":"已验收"}]}]}`),
	}
	res, err := runStage(t, acts, runID, "inst-last", "C")
	if err != nil {
		t.Fatal(err)
	}
	if res.State != wf.DesignStageBlocked {
		t.Fatalf("C 阶段应 blocked：%+v", res)
	}
	if n := m.count("C"); n != 1+domain.ADDesignMaxFixRounds {
		t.Fatalf("C 阶段应调用 %d 次，实际 %d 次", 1+domain.ADDesignMaxFixRounds, n)
	}
	run := designRuns(t, log, runID)
	codes := map[string]int{}
	for _, i := range run.Issues {
		codes[i.Code]++
	}
	// 最后一轮只剩状态迁移缺规则：前两轮的两个问题都不该留在失败单上。
	if codes[domain.CodeStateTransitionRuleEmpty] == 0 {
		t.Fatalf("失败诊断应是最后一轮的问题（%s）：%+v", domain.CodeStateTransitionRuleEmpty, run.Issues)
	}
	if codes[domain.CodeAggregatePBCMissing] != 0 {
		t.Fatalf("首轮已修掉的 %s 不该留在失败单上：%+v", domain.CodeAggregatePBCMissing, run.Issues)
	}
	if codes[domain.CodeInvariantRuleEmpty] != 0 {
		t.Fatalf("上一轮已修掉的 %s 不该留在失败单上：%+v", domain.CodeInvariantRuleEmpty, run.Issues)
	}
	// 失败阶段的记录同样带最后一轮诊断。
	var failed *struct {
		issues []domain.DesignIssue
	}
	for _, s := range run.Stages {
		if s.Stage == "C" && s.State == "failed" {
			failed = &struct{ issues []domain.DesignIssue }{issues: s.Issues}
		}
	}
	if failed == nil || len(failed.issues) == 0 {
		t.Fatalf("失败阶段要落诊断：%+v", run.Stages)
	}
	for _, i := range failed.issues {
		if i.Code == domain.CodeAggregatePBCMissing || i.Code == domain.CodeInvariantRuleEmpty {
			t.Fatalf("阶段失败事实也要记最后一轮诊断：%+v", failed.issues)
		}
	}
	// 停在 blocked 且点名阶段 C：不往前推。
	if run.Stage != "C" || run.State != domain.ADDesignStateBlocked {
		t.Fatalf("运行应停在 blocked/C，实际 %s/%s", run.State, run.Stage)
	}
	if !strings.Contains(run.Detail, "2 轮") {
		t.Fatalf("失败原因要写清做了几轮修正：%q", run.Detail)
	}
}

// fixed 是一个总是返回同一份 JSON 的夹具回答。
func fixed(raw string) func(domain.ADStageInput) (domain.ADStageOutput, error) {
	return func(domain.ADStageInput) (domain.ADStageOutput, error) {
		return domain.ADStageOutput{Design: []byte(raw), Model: "fixture-model", Tokens: 10}, nil
	}
}
