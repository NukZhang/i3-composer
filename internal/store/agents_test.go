package store

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 交付单元构成一旦落账就不许改：同一 id 再落 unit.created 只在校验意义上覆盖。
func TestProjectUnitsKeepsOrderAndKind(t *testing.T) {
	facts := []Fact{
		{Type: FactUnitCreated, Payload: []byte(`{"id":"fee","name":"收费","code":"PBC-FEE","kind":"pbc"}`)},
		{Type: FactUnitCreated, Payload: []byte(`{"id":"dun","name":"催缴","code":"X","kind":"hybrid","agentId":"x-dun"}`)},
	}
	v, err := ProjectUnits(facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Units) != 2 || v.Units[0].ID != "fee" || v.Units[1].Kind != "hybrid" {
		t.Fatalf("单元投影不对：%+v", v.Units)
	}
	if v.Units[1].AgentID != "x-dun" {
		t.Fatalf("组合单元必须带 agentId：%+v", v.Units[1])
	}
}

func TestProjectUnitsRejectsMissingID(t *testing.T) {
	_, err := ProjectUnits([]Fact{{Type: FactUnitCreated, Payload: []byte(`{"kind":"pbc"}`)}})
	if err == nil {
		t.Fatal("缺 id 必须报错")
	}
}

func TestProjectUnitsAllowsReregisteringRemovedID(t *testing.T) {
	facts := []Fact{
		{Seq: 1, Type: FactUnitCreated, Payload: []byte(`{"id":"fee","name":"旧登记","kind":"pbc"}`)},
		{Seq: 2, Type: FactUnitCreated, Payload: []byte(`{"id":"dun","name":"催缴","kind":"pbc"}`)},
		{Seq: 3, Type: FactUnitRemoved, Payload: []byte(`{"id":"fee"}`)},
		{Seq: 4, Type: FactUnitCreated, Payload: []byte(`{"id":"fee","name":"新登记","kind":"pbc"}`)},
		{Seq: 5, Type: FactUnitRemoved, Payload: []byte(`{"id":"fee","createdSeq":1}`)},
	}
	v, err := ProjectUnits(facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Units) != 2 || v.Units[0].ID != "dun" || v.Units[1].ID != "fee" || v.Units[1].Name != "新登记" {
		t.Fatalf("重登后的单元应重新出现在登记顺序末尾：%+v", v.Units)
	}
	if !v.Units[1].Reregistered || v.Units[1].RegistrySeq != 4 || len(v.Removed) != 0 {
		t.Fatalf("过时的作废事实不能撤销新登记：%+v", v)
	}
}

func agentFacts(pass, total int) []Fact {
	a := domain.Agent{
		ID: "x-fe", Name: "X-全栈", Ver: "1.0.0", Model: "m",
		Stages: []string{"done", "done", "done", "done", "todo"},
		Tools:  []string{"repo.read"},
		Prompt: "p",
		Eval:   [2]int{8, 10},
	}
	return []Fact{
		{Type: FactAgentDefined, Payload: mustJSON(a)},
		{Type: FactAgentEvalRun, Payload: mustJSON(map[string]any{
			"agentId": "x-fe",
			"run":     domain.EvalRun{ID: "exp-1", Ver: "1.0.1", Pass: pass, Total: total},
		})},
	}
}

func TestProjectAgentsEvalRunMovesRateAndKeepsNewestFirst(t *testing.T) {
	v, err := ProjectAgents(agentFacts(9, 10))
	if err != nil {
		t.Fatal(err)
	}
	a := v.Agents["x-fe"]
	if a == nil {
		t.Fatal("agent 未投影出来")
	}
	if a.Eval != [2]int{9, 10} {
		t.Fatalf("评测结果应覆盖定义里的值，实际 %v", a.Eval)
	}
	if a.Ver != "1.0.1" {
		t.Fatalf("运行版本应回写，实际 %q", a.Ver)
	}
	if len(a.Runs) != 1 || a.Runs[0].ID != "exp-1" {
		t.Fatalf("运行历史不对：%+v", a.Runs)
	}
}

// 基线只有一条：设新的就是换掉旧的。
func TestProjectAgentsBaselineIsExclusive(t *testing.T) {
	facts := agentFacts(9, 10)
	facts = append(facts,
		Fact{Type: FactAgentEvalRun, Payload: mustJSON(map[string]any{
			"agentId": "x-fe", "run": domain.EvalRun{ID: "exp-2", Ver: "1.0.2", Pass: 10, Total: 10},
		})},
		Fact{Type: FactAgentBaseline, Payload: mustJSON(map[string]any{"agentId": "x-fe", "runId": "exp-1"})},
		Fact{Type: FactAgentBaseline, Payload: mustJSON(map[string]any{"agentId": "x-fe", "runId": "exp-2"})},
	)
	v, err := ProjectAgents(facts)
	if err != nil {
		t.Fatal(err)
	}
	bases := 0
	for _, r := range v.Agents["x-fe"].Runs {
		if r.Base {
			bases++
			if r.ID != "exp-2" {
				t.Fatalf("基线应是最新设的那条，实际 %s", r.ID)
			}
		}
	}
	if bases != 1 {
		t.Fatalf("基线必须恰好一条，实际 %d", bases)
	}
}

func TestProjectAgentsPublishStartsAtTenPercent(t *testing.T) {
	facts := agentFacts(10, 10)
	facts = append(facts, Fact{Type: FactAgentPublish, Payload: mustJSON(map[string]any{
		"agentId": "x-fe", "ver": "1.0.1", "digest": "sha256:abc",
	})})
	v, err := ProjectAgents(facts)
	if err != nil {
		t.Fatal(err)
	}
	a := v.Agents["x-fe"]
	if !a.Published || a.Rollout != 10 {
		t.Fatalf("发布后应进入 10%% 档，实际 published=%v rollout=%d", a.Published, a.Rollout)
	}
}

func TestProjectAgentsRollbackZeroesTraffic(t *testing.T) {
	facts := agentFacts(10, 10)
	facts = append(facts,
		Fact{Type: FactAgentPublish, Payload: mustJSON(map[string]any{"agentId": "x-fe", "ver": "1.0.1"})},
		Fact{Type: FactAgentRollout, Payload: mustJSON(map[string]any{"agentId": "x-fe", "pct": 50})},
		Fact{Type: FactAgentRollback, Payload: mustJSON(map[string]any{"agentId": "x-fe", "to": "1.0.0"})},
	)
	v, err := ProjectAgents(facts)
	if err != nil {
		t.Fatal(err)
	}
	a := v.Agents["x-fe"]
	if a.Rollout != 0 || a.RollbackTo != "1.0.0" {
		t.Fatalf("回滚后流量应归零，实际 rollout=%d to=%q", a.Rollout, a.RollbackTo)
	}
}

func TestAgentTrafficReplaysLegacyRollbackToPublishedSnapshot(t *testing.T) {
	a := domain.Agent{ID: "x-ops", Ver: "1.0.0", Flow: &domain.Flow{
		Nodes: []domain.FlowNode{{ID: "start", T: domain.NodeStart}, {ID: "end", T: domain.NodeEnd}},
		Edges: [][3]string{{"start", "end", ""}},
	}}
	a.BuiltDigest = domain.AgentDigest(a)
	facts := []Fact{
		{Seq: 1, Type: FactAgentDefined, Payload: mustJSON(a)},
		{Seq: 2, Type: FactAgentPublish, Payload: mustJSON(map[string]any{"agentId": a.ID, "ver": a.Ver, "digest": a.BuiltDigest})},
		{Seq: 3, Type: FactAgentBuilt, Payload: mustJSON(map[string]any{"agentId": a.ID, "ver": "1.0.1", "digest": "新草稿摘要"})},
		{Seq: 4, Type: FactAgentRollback, Payload: mustJSON(map[string]any{"agentId": a.ID, "to": a.Ver})},
	}
	v, err := ProjectAgents(facts)
	if err != nil {
		t.Fatal(err)
	}
	got := v.Traffic[a.ID]
	if got.Candidate != nil || got.Previous == nil || !got.Previous.Runnable ||
		got.Previous.Digest != a.BuiltDigest || got.Previous.PublishSeq != 2 || got.PolicySeq != 4 {
		t.Fatalf("历史回滚没有恢复原发布定义：%+v", got)
	}
}

func TestProjectAgentsIgnoresIllegalRollout(t *testing.T) {
	facts := agentFacts(10, 10)
	facts = append(facts,
		Fact{Type: FactAgentPublish, Payload: mustJSON(map[string]any{"agentId": "x-fe", "ver": "1.0.1"})},
		Fact{Type: FactAgentRollout, Payload: mustJSON(map[string]any{"agentId": "x-fe", "pct": 37})},
	)
	v, err := ProjectAgents(facts)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.Agents["x-fe"].Rollout; got != 10 {
		t.Fatalf("非 10/50/100 的档位不得生效，实际 %d", got)
	}
}

func TestProjectBRDNewDraftSupersedesOld(t *testing.T) {
	facts := []Fact{
		{Type: FactBRDSaved, Payload: []byte(`{"v":"v1.0","at":"a","by":"BA","st":"accepted","text":"# x"}`)},
		{Type: FactBRDSaved, Payload: []byte(`{"v":"v1.1","at":"b","by":"BA","st":"draft","text":"# y","note":"补 §3"}`)},
		{Type: FactBRDSaved, Payload: []byte(`{"v":"v1.2","at":"c","by":"BA","st":"draft","text":"# z"}`)},
	}
	v, err := ProjectBRD(facts, "")
	if err != nil {
		t.Fatal(err)
	}
	if v.V != "v1.2" || v.Text != "# z" {
		t.Fatalf("最新版不对：%+v", v)
	}
	if v.Vers[1].St != "superseded" {
		t.Fatalf("旧草稿应被取代，实际 %q", v.Vers[1].St)
	}
	if v.Vers[0].St != "accepted" {
		t.Fatalf("已接受的版本不许被改，实际 %q", v.Vers[0].St)
	}
	if v.ConfirmedVersion != "v1.0" || v.Confirmed() != &v.Vers[0] {
		t.Fatalf("旧账本的已接受版本仍是确认输入：%+v", v)
	}
	if v.Words != 3 {
		t.Fatalf("字数统计不对：%d", v.Words)
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// #33：TrialRun 只记最后一次试跑，而最后一次可能是被白名单拦掉的一轮（query 空、loaded 0）。
// lastLoadedTrial 必须钉在「最近一次真的载入了知识」的那一轮，不随后来的空装配滚掉。
func TestProjectAgentsLastLoadedTrialSurvivesEmptyTrial(t *testing.T) {
	loaded := domain.Trial{
		In: "你们这个热玛吉能维持多久",
		Assemblies: []domain.ContextAssembly{{
			Node:   "n3",
			Query:  "你们这个热玛吉能维持多久",
			Loaded: []domain.LoadedChunk{{Doc: "产品口径字典/热玛吉", Ver: "2026.11.1", Score: 3}},
		}},
	}
	// 第二轮：工具被白名单拦掉，kb 没拿到输入。
	empty := domain.Trial{
		In:         "你们这个热玛吉能维持多久",
		Assemblies: []domain.ContextAssembly{{Node: "n3", Query: "", Loaded: nil}},
	}
	facts := agentFacts(9, 10)
	facts = append(facts,
		Fact{Type: FactAgentTrial, Payload: mustJSON(map[string]any{"agentId": "x-fe", "trial": loaded, "at": "01:00", "by": "DA"})},
		Fact{Type: FactAgentTrial, Payload: mustJSON(map[string]any{"agentId": "x-fe", "trial": empty, "at": "02:00", "by": "DA"})},
	)
	v, err := ProjectAgents(facts)
	if err != nil {
		t.Fatal(err)
	}
	a := v.Agents["x-fe"]
	if a == nil {
		t.Fatal("agent 未投影出来")
	}
	if a.TrialAt != "02:00" {
		t.Fatalf("TrialRun 仍应是最新一轮，实际 at=%q", a.TrialAt)
	}
	if a.LastLoadedTrial == nil || a.LastLoadedAt != "01:00" {
		t.Fatalf("lastLoadedTrial 应停在真召回的那一轮（01:00），实际 %+v at=%q", a.LastLoadedTrial, a.LastLoadedAt)
	}
	if len(a.LastLoadedTrial.Assemblies) != 1 || a.LastLoadedTrial.Assemblies[0].Query == "" {
		t.Fatalf("lastLoadedTrial 必须带着当轮装配：%+v", a.LastLoadedTrial.Assemblies)
	}
}

// TestTrialPreciseTimeOrdersSameMinute：同一分钟内连跑两轮（先真召回、后被白名单拦掉），
// 分钟粒度的 at 分不出先后；trial.atExact 必须能把「最近一次检索」钉在真召回的那一轮（#47）。
func TestTrialPreciseTimeOrdersSameMinute(t *testing.T) {
	loaded := &domain.Trial{In: "x", Assemblies: []domain.ContextAssembly{
		{Node: "n3", Query: "退款时效", Loaded: []domain.LoadedChunk{{Doc: "a.md", Score: 9}}, Budget: domain.BudgetInfo{Total: 1}},
	}}
	empty := &domain.Trial{In: "x", Assemblies: []domain.ContextAssembly{{Node: "n3", Query: "", Budget: domain.BudgetInfo{Total: 1}}}}
	loaded.AtExact = "2026-11-27T08:35:01.000000001Z"
	empty.AtExact = "2026-11-27T08:35:30.000000002Z"
	facts := agentFacts(9, 10)
	facts = append(facts,
		Fact{Type: FactAgentTrial, Payload: mustJSON(map[string]any{"agentId": "x-fe", "trial": loaded, "at": "08:35", "by": "DA"})},
		Fact{Type: FactAgentTrial, Payload: mustJSON(map[string]any{"agentId": "x-fe", "trial": empty, "at": "08:35", "by": "DA"})},
	)
	v, err := ProjectAgents(facts)
	if err != nil {
		t.Fatal(err)
	}
	a := v.Agents["x-fe"]
	if a.TrialRunAt != empty.AtExact {
		t.Fatalf("TrialRunAt 应是最后一轮的精确时间，实际 %q", a.TrialRunAt)
	}
	if a.LastLoadedTrial == nil || a.LastLoadedTrial.AtExact != loaded.AtExact {
		t.Fatalf("lastLoadedTrial 应停在真召回的那一轮，实际 %+v", a.LastLoadedTrial)
	}
	// 被拦的一轮（08:35:30）之后没有新的召回：不能反着说「已重新载入」。
	if v.LoadedSinceTrial(a, empty.AtExact, "08:35") {
		t.Fatal("被拦一轮之后没有真召回，LoadedSinceTrial 不应为真")
	}
	// 真召回一轮（08:35:01）之后有新的召回（就是它自己之后的那轮不算，这里反向验证）：
	if !v.LoadedSinceTrial(a, loaded.AtExact, "08:35") {
		t.Fatal("真召回一轮落地后最近一次召回就是它自己，LoadedSinceTrial 应为真")
	}
}

// TestTrialWithEmptyQueryDoesNotPinLastLoaded：query 非空、却被白名单挡到一篇没进（note 归因
// 「没读到输入」）的一轮不算「最近一次检索」；真·没召回（query 有、note「没召回」）是真检索过。
func TestTrialWithEmptyQueryDoesNotPinLastLoaded(t *testing.T) {
	loaded := &domain.Trial{Assemblies: []domain.ContextAssembly{
		{Node: "n3", Query: "退款时效", Loaded: []domain.LoadedChunk{{Doc: "a.md", Score: 9}}},
	}}
	blocked := &domain.Trial{Assemblies: []domain.ContextAssembly{{
		Node: "n3", Query: "退款时效", Note: "没读到输入：这一轮 kb 节点拿到的 query 是空的，不是知识库没召回",
	}}}
	missed := &domain.Trial{Assemblies: []domain.ContextAssembly{{
		Node: "n3", Query: "退款时效", Note: "没召回：query 读到了，但没有一篇文档命中阈值，该进知识库补文档或调阈值",
	}}}
	facts := agentFacts(9, 10)
	facts = append(facts,
		Fact{Type: FactAgentTrial, Payload: mustJSON(map[string]any{"agentId": "x-fe", "trial": loaded, "at": "08:00"})},
		Fact{Type: FactAgentTrial, Payload: mustJSON(map[string]any{"agentId": "x-fe", "trial": blocked, "at": "08:01"})},
	)
	v, _ := ProjectAgents(facts)
	if a := v.Agents["x-fe"]; a.LastLoadedTrial == nil || a.LastLoadedAt != "08:00" {
		t.Fatalf("被挡的一轮不应改写 lastLoadedTrial，实际 at=%q", a.LastLoadedAt)
	}
	facts = append(facts, Fact{Type: FactAgentTrial, Payload: mustJSON(map[string]any{"agentId": "x-fe", "trial": missed, "at": "08:02"})})
	v, _ = ProjectAgents(facts)
	if a := v.Agents["x-fe"]; a.LastLoadedAt != "08:02" {
		t.Fatalf("真·没召回的一轮是查过了的，应更新 lastLoadedTrial，实际 at=%q", a.LastLoadedAt)
	}
}

// agents 日志多实例共用：最近一轮可能是别人跑的那一轮。TrialRuns 按轮列出并带 runId，
// 断言才能找回自己那一轮，而不是假定 TrialRun 就是自己的（#61）。
func TestTrialRunsListNewestFirstWithRunID(t *testing.T) {
	loaded := domain.Trial{In: "a", AtExact: "2026-11-27T08:48:12.100Z"}
	empty := domain.Trial{In: "b", AtExact: "2026-11-27T08:48:20.500Z"}
	// runId 为空的老事实排最前：投影按事实顺序追加，这一条最新，回滚时它先于其他轮落地。
	facts := agentFacts(9, 10)
	facts = append(facts,
		Fact{Type: FactAgentTrial, Payload: mustJSON(map[string]any{
			"agentId": "x-fe", "trial": loaded, "at": "11-27 08:47", "by": "SA"})},
		Fact{Type: FactAgentTrial, Payload: mustJSON(map[string]any{
			"agentId": "x-fe", "trial": loaded, "at": "11-27 08:48", "by": "DA", "runId": "v26-4b"})},
		Fact{Type: FactAgentTrial, Payload: mustJSON(map[string]any{
			"agentId": "x-fe", "trial": empty, "at": "11-27 08:48", "by": "DA", "runId": "exec-5"})},
	)
	v, err := ProjectAgents(facts)
	if err != nil {
		t.Fatal(err)
	}
	a := v.Agents["x-fe"]
	got := make([]string, 0, len(a.TrialRuns))
	for _, r := range a.TrialRuns {
		got = append(got, r.RunID)
	}
	// 没带 runId 的那轮（外部提交/老账本）照样列出来，runId 为空。
	if len(got) != 3 || got[0] != "exec-5" || got[1] != "v26-4b" || got[2] != "" {
		t.Fatalf("TrialRuns 应新的在前并带 runId，实际 %v", got)
	}
	// 人看的那个时间按本机时区渲染（账本里存的是精确 UTC），断言必须同样换算，
	// 否则这条用例只在 UTC 机器上过（分支上写死 08:48:12，在 CST 必挂）。
	wantAt, err := time.Parse(time.RFC3339Nano, "2026-11-27T08:48:12.100Z")
	if err != nil {
		t.Fatal(err)
	}
	if want := wantAt.Local().Format("01-02 15:04:05"); a.TrialRuns[1].At != want || a.TrialRuns[1].AtExact != "2026-11-27T08:48:12.100Z" {
		t.Fatalf("每轮要带落地时间（人看的带秒 + 精确），期望 %q，实际 %+v", want, a.TrialRuns[1])
	}
	if a.TrialRuns[1].Trial == nil || a.TrialRuns[1].Trial.In != "a" {
		t.Fatalf("每轮要带结论本身，实际 %+v", a.TrialRuns[1].Trial)
	}
}

func TestAgentTrafficCanReplayRollbackBeyondTwoPublications(t *testing.T) {
	var facts []Fact
	var firstDigest string
	for _, version := range []string{"1.0.0", "1.0.1", "1.0.2"} {
		a := domain.Agent{ID: "agent", Ver: version, Prompt: version, Flow: &domain.Flow{
			Nodes: []domain.FlowNode{{ID: "start", T: domain.NodeStart}, {ID: "end", T: domain.NodeEnd}},
			Edges: [][3]string{{"start", "end", ""}},
		}}
		a.BuiltDigest = domain.AgentDigest(a)
		if firstDigest == "" {
			firstDigest = a.BuiltDigest
		}
		facts = append(facts,
			Fact{Seq: len(facts) + 1, Type: FactAgentDefined, Payload: mustJSON(a)},
			Fact{Seq: len(facts) + 2, Type: FactAgentPublish,
				Payload: mustJSON(map[string]any{"agentId": a.ID, "ver": version, "digest": a.BuiltDigest})},
		)
	}
	facts = append(facts, Fact{Seq: 7, Type: FactAgentRollback,
		Payload: mustJSON(map[string]any{"agentId": "agent", "to": "1.0.0"})})
	view, err := ProjectAgents(facts)
	if err != nil {
		t.Fatal(err)
	}
	got := view.Traffic["agent"].Previous
	if got == nil || got.Digest != firstDigest || got.PublishSeq != 2 {
		t.Fatalf("历史回滚未恢复目标版本：%+v", got)
	}
}

func TestProjectAgentsFoldsWorkerConfigUpdatesAndFallsBackToDefault(t *testing.T) {
	facts := []Fact{
		{
			Seq: 1, At: "2026-12-12T10:00:00Z", Type: FactWorkerConfigUpdated, Actor: "SA",
			Payload: mustJSON(domain.WorkerConfig{
				AgentID:           "x-reviewer",
				ModelOverride:     "deepseek-r1",
				SystemPromptExtra: "严查持久化红线",
				MaxConcurrency:    2,
				Enabled:           true,
				ReviewStrictness:  "strict",
			}),
		},
		{
			Seq: 2, At: "2026-12-12T10:05:00Z", Type: FactWorkerConfigUpdated, Actor: "DA",
			Payload: mustJSON(domain.WorkerConfig{
				AgentID:           "x-reviewer",
				ModelOverride:     "qwen-max",
				SystemPromptExtra: "补充检查乐观锁",
				MaxConcurrency:    5,
				Enabled:           false,
				ReviewStrictness:  "relaxed",
			}),
		},
		// 非法配置事实不应破坏整本账的重放。
		{
			Seq: 3, At: "2026-12-12T10:06:00Z", Type: FactWorkerConfigUpdated, Actor: "DA",
			Payload: mustJSON(domain.WorkerConfig{
				AgentID:        "x-reviewer",
				MaxConcurrency: 99,
			}),
		},
	}

	view, err := ProjectAgents(facts)
	if err != nil {
		t.Fatalf("ProjectAgents 失败：%v", err)
	}
	rev := view.WorkerConfigOf("x-reviewer")
	if rev.ModelOverride != "qwen-max" || rev.SystemPromptExtra != "补充检查乐观锁" ||
		rev.MaxConcurrency != 5 || rev.Enabled || rev.ReviewStrictness != "relaxed" ||
		rev.UpdatedBy != "DA" || rev.UpdatedAt != "2026-12-12T10:05:00Z" {
		t.Fatalf("x-reviewer 配置折叠不对：%+v", rev)
	}

	// 未落配置事实的员工回落默认值。
	fe := view.WorkerConfigOf("x-fe")
	if !fe.Enabled || fe.MaxConcurrency != 3 || fe.MaxReworkRounds != 3 {
		t.Fatalf("x-fe 默认配置回落不对：%+v", fe)
	}
}

func TestProjectAgentsWorkerRunHistoryTruncationAndStats(t *testing.T) {
	baseTime := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	const totalRuns = 235
	facts := make([]Fact, 0, totalRuns+3)

	wantSuccess := 0
	wantFailed := 0
	wantTokens := 0
	for i := 1; i <= totalRuns; i++ {
		ok := i%4 != 0
		tok := i * 10
		if ok {
			wantSuccess++
		} else {
			wantFailed++
		}
		wantTokens += tok
		finishedAt := baseTime.Add(time.Duration(i) * time.Second).Format(time.RFC3339)
		facts = append(facts, Fact{
			Seq:   i,
			At:    finishedAt,
			Type:  FactWorkerRunRecorded,
			Actor: "x-fe",
			Payload: mustJSON(domain.WorkerRunRecord{
				RunID:      fmt.Sprintf("run-%03d", i),
				AgentID:    "x-fe",
				Unit:       "fee",
				StoryID:    fmt.Sprintf("US-%02d", (i%32)+1),
				Stage:      "Plan 方案规划",
				Detail:     fmt.Sprintf("任务 %d", i),
				Model:      "deepseek-v3",
				Success:    ok,
				Tokens:     tok,
				DurationMs: 1200,
				StartedAt:  baseTime.Add(time.Duration(i-1) * time.Second).Format(time.RFC3339),
				FinishedAt: finishedAt,
				Source:     domain.WorkerRunSourceLedger,
			}),
		})
	}
	// 重复 runId 与未知员工 ID 应被幂等忽略，不破坏重放也不重复累计。
	facts = append(facts,
		Fact{
			Seq:   totalRuns + 1,
			At:    baseTime.Add(500 * time.Second).Format(time.RFC3339),
			Type:  FactWorkerRunRecorded,
			Actor: "x-fe",
			Payload: mustJSON(domain.WorkerRunRecord{
				RunID:      "run-001",
				AgentID:    "x-fe",
				Success:    true,
				Tokens:     99999,
				FinishedAt: baseTime.Add(500 * time.Second).Format(time.RFC3339),
			}),
		},
		Fact{
			Seq:   totalRuns + 2,
			At:    baseTime.Add(501 * time.Second).Format(time.RFC3339),
			Type:  FactWorkerRunRecorded,
			Actor: "unknown-bot",
			Payload: mustJSON(domain.WorkerRunRecord{
				RunID:      "run-unknown",
				AgentID:    "unknown-bot",
				Success:    true,
				Tokens:     500,
				FinishedAt: baseTime.Add(501 * time.Second).Format(time.RFC3339),
			}),
		},
	)

	view, err := ProjectAgents(facts)
	if err != nil {
		t.Fatalf("ProjectAgents 失败：%v", err)
	}
	hist := view.WorkerHistory["x-fe"]
	if len(hist) != WorkerRunHistoryLimit {
		t.Fatalf("WorkerHistory 应截断至 %d 条，实际 %d", WorkerRunHistoryLimit, len(hist))
	}
	if hist[0].RunID != "run-235" || hist[len(hist)-1].RunID != "run-036" {
		t.Fatalf("WorkerHistory 应按时间倒序保留最新 200 条：first=%s last=%s", hist[0].RunID, hist[len(hist)-1].RunID)
	}
	st := view.WorkerPersistedStats["x-fe"]
	wantLastAt := baseTime.Add(time.Duration(totalRuns) * time.Second).Format(time.RFC3339)
	if st.TotalRuns != totalRuns || st.SuccessRuns != wantSuccess || st.FailedRuns != wantFailed ||
		st.TotalTokens != wantTokens || st.LastRunAt != wantLastAt {
		t.Fatalf("全量统计不应因 200 条截断而丢数：got=%+v want={Total:%d Success:%d Failed:%d Tokens:%d Last:%s}",
			st, totalRuns, wantSuccess, wantFailed, wantTokens, wantLastAt)
	}
	if len(view.WorkerRunIndex["x-fe"]) != totalRuns {
		t.Fatalf("WorkerRunIndex 应保留全部 %d 条指纹，实际 %d", totalRuns, len(view.WorkerRunIndex["x-fe"]))
	}
	if _, exists := view.WorkerHistory["unknown-bot"]; exists {
		t.Fatal("未知员工不应进入 WorkerHistory")
	}
}

func TestProjectAgentsLegacyLedgerWithoutWorkerRunRecorded(t *testing.T) {
	view, err := ProjectAgents(agentFacts(9, 10))
	if err != nil {
		t.Fatalf("老账本不含 worker.run.recorded 时应零报错兼容：%v", err)
	}
	if len(view.WorkerHistory) != 0 || len(view.WorkerPersistedStats) != 0 {
		t.Fatalf("老账本不应凭空产生执行记录：hist=%+v stats=%+v", view.WorkerHistory, view.WorkerPersistedStats)
	}
}

// BRD 评审投影（Gitee #IL2RJ8）：评审事实挂在 BRD 版本线上，按版本索引，
// 同版本重评只保留最近一次；失效是读时按「评审的 v ≠ 当前最新版」判定，
// 账本里那条事实一个字不改。
func TestProjectBRDReplaysReviewsPerVersion(t *testing.T) {
	facts := []Fact{
		{Seq: 1, Type: FactBRDSaved, Payload: []byte(`{"proj":"p1","v":"v0.1","at":"a","by":"BA","st":"draft","text":"# 一"}`)},
		{Seq: 2, Type: FactBRDReviewed, Actor: "BA", At: "01:02", Payload: []byte(`{"proj":"p1","v":"v0.1","verdict":"suggest","at":"01:02",
			"items":[{"category":"terminology","locator":"## 3","basis":"混用","advice":"统一"}],
			"model":"m1","scope":"document+repo","knowledgeBase":false,"knowledgeNote":"未接知识库，未做跨系统比对"}`)},
	}
	v, err := ProjectBRD(facts, "p1")
	if err != nil {
		t.Fatal(err)
	}
	r := v.ReviewOf("v0.1")
	if r == nil || r.Verdict != BRDVerdictSuggest || len(r.Items) != 1 || r.Model != "m1" || r.Seq != 2 {
		t.Fatalf("评审应挂到对应版本：%+v", r)
	}
	if r.KnowledgeBase || r.Scope != "document+repo" {
		t.Fatalf("知识库未接入的标注必须保留：%+v", r)
	}
	if review, stale := v.ReviewState(); review != r || stale {
		t.Fatalf("当前版本的评审不应失效：%+v stale=%v", review, stale)
	}

	// 新版本落账后旧评审仍在原版本上，只是 ReviewState 变成「需重评」。
	facts = append(facts,
		Fact{Seq: 3, Type: FactBRDSaved, Payload: []byte(`{"proj":"p1","v":"v0.2","at":"b","by":"BA","st":"draft","text":"# 二"}`)},
	)
	v, err = ProjectBRD(facts, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if v.ReviewOf("v0.1") == nil || v.ReviewOf("v0.2") != nil {
		t.Fatalf("旧评审不得搬到新版本上：%+v", v.Reviews)
	}
	if review, stale := v.ReviewState(); review == nil || !stale || review.V != "v0.1" {
		t.Fatalf("出新版本后旧评审应为「需重评」：%+v stale=%v", review, stale)
	}

	// 同版本重评：后一条覆盖前一条（不是堆两条结论），但各自版本互不干扰。
	facts = append(facts,
		Fact{Seq: 4, Type: FactBRDReviewed, Actor: "PA", At: "02:03", Payload: []byte(`{"proj":"p1","v":"v0.1","verdict":"block","at":"02:03","items":[],"scope":"document+repo"}`)},
		Fact{Seq: 5, Type: FactBRDReviewed, Actor: "PA", At: "02:04", Payload: []byte(`{"proj":"p1","v":"v0.2","verdict":"pass","at":"02:04","items":[],"scope":"document+repo"}`)},
	)
	v, err = ProjectBRD(facts, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if got := v.ReviewOf("v0.1"); got.Verdict != BRDVerdictBlock || got.Seq != 4 {
		t.Fatalf("同版本重评应以后一条为准：%+v", got)
	}
	if review, stale := v.ReviewState(); review == nil || stale || review.V != "v0.2" || review.Verdict != BRDVerdictPass {
		t.Fatalf("新版评审完成后不应再失效：%+v stale=%v", review, stale)
	}

	// 其他项目的评审不串到本项目。
	other, err := ProjectBRD(append(facts,
		Fact{Seq: 6, Type: FactBRDReviewed, Payload: []byte(`{"proj":"p2","v":"v0.1","verdict":"block","at":"03:00"}`)}), "p1")
	if err != nil {
		t.Fatal(err)
	}
	if got := other.ReviewOf("v0.1"); got.Verdict != BRDVerdictBlock || got.Seq != 4 {
		t.Fatalf("别的项目的评审不能覆盖本项目：%+v", got)
	}
}

// 老账本（无评审、确认 payload 无 reason）重放不变：确认照旧生效、理由为空。
func TestProjectBRDLegacyConfirmWithoutReason(t *testing.T) {
	facts := []Fact{
		{Seq: 1, Type: FactBRDSaved, Payload: []byte(`{"v":"v0.1","at":"a","by":"BA","st":"draft","text":"# x"}`)},
		{Seq: 2, Type: FactBRDConfirmed, Actor: "BA", At: "b", Payload: []byte(`{"v":"v0.1","draftSeq":1}`)},
	}
	v, err := ProjectBRD(facts, "")
	if err != nil {
		t.Fatalf("老账本必须能重放：%v", err)
	}
	if v.ConfirmedVersion != "v0.1" || v.ReviewOf("v0.1") != nil {
		t.Fatalf("老账本确认与评审状态不对：%+v", v)
	}
	if got := v.Version("v0.1").ConfirmReason; got != "" {
		t.Fatalf("老确认事实不应凭空多出理由：%q", got)
	}
	// 带 reason 的确认事实仍按原规则生效，并把理由投影出来。
	facts[1].Payload = []byte(`{"v":"v0.1","draftSeq":1,"reason":"阻断项已确认"}`)
	v, err = ProjectBRD(facts, "")
	if err != nil || v.Version("v0.1").ConfirmReason != "阻断项已确认" {
		t.Fatalf("新确认事实的理由应进投影：%+v %v", v, err)
	}
}
