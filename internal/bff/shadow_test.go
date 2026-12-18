package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本组用例核对 ISS-17 的验收：五项指标各自能算出来、新旧两版能并排对照、
// 没有改善或没有数据时放量被拒、影子结果不进交付结论。
// 判据只看账本事实与响应码：「拒绝」必须同时满足「状态码对」与「账本没多一条事实」。

const shadowTestAgent = "x-shadow"

// shadowAgent 造一个已构建、可执行的 Agent 定义，供发布与放量使用。
func shadowAgent(id string) domain.Agent {
	a := domain.Agent{ID: id, Name: "影子验收岗", Ver: "1.0.0", Model: "m", Prompt: "p",
		Flow: qcFlow(), Tools: []string{"session.read"},
		Stages: []string{"done", "done", "done", "done", "done"}, Eval: [2]int{10, 10}}
	a.EnsureDigest()
	return a
}

// publishShadowAgent 走生产同一条写入路径落「定义 + 构建 + 评测 + 发布」，并放量到 10%。
// 首发档不要求对照数据（见 shadowRolloutGate 的取舍说明）。
func publishShadowAgent(t *testing.T, s *Server, id string) {
	t.Helper()
	a := shadowAgent(id)
	if _, err := s.Log.Append(t.Context(), agentsLog, store.FactAgentDefined, "PA", a); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), agentsLog, store.FactAgentBuilt, "DA", map[string]any{
		"agentId": a.ID, "ver": a.Ver, "digest": a.Digest,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), agentsLog, store.FactAgentEvalRun, "x-qa", map[string]any{
		"agentId": a.ID, "run": domain.EvalRun{ID: "exp-1", Ver: a.Ver, Pass: 10, Total: 10, Digest: a.Digest},
	}); err != nil {
		t.Fatal(err)
	}
	reply := signedRequest(t, s, http.MethodPost, "/api/agents/"+id+"/publish", RoleSA, nil)
	if reply.Code != http.StatusAccepted {
		t.Fatalf("发布应 202：%d %s", reply.Code, reply.Body)
	}
	// 发布即第一档 10%：这一步不经过对照闸（还没有影子样本可对照）。
}

// recordShadow 直接走账本写入一次影子执行，绕开接口层构造样本。
func recordShadow(t *testing.T, s *Server, run store.ShadowRun) store.Fact {
	t.Helper()
	run.AgentID = shadowTestAgent
	fact, err := s.Log.RecordShadowRun(t.Context(), run, "DA")
	if err != nil {
		t.Fatal(err)
	}
	return fact
}

// shadowSample 是一条带完整起止时间的影子执行样本。
// 通过必须带证据：没有证据的「通过」在投影里会被收敛成 Unknown，那是对的另一条规则。
func shadowSample(id, task, variant, outcome string, startMS, endMS int64) store.ShadowRun {
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	run := store.ShadowRun{
		ID: id, TaskID: task, Variant: variant, Outcome: outcome,
		StartedAt:  base.Add(time.Duration(startMS) * time.Millisecond).Format(time.RFC3339Nano),
		FinishedAt: base.Add(time.Duration(endMS) * time.Millisecond).Format(time.RFC3339Nano),
	}
	if outcome == domain.ShadowPassed {
		run.Evidence = "artifact:" + id
	}
	return run
}

// seedShadowImprovement 落一组「候选版明显更好」的影子样本：
// 基线一条任务首次失败、一次返工、一次 Unknown、耗时 2000ms；
// 候选版同一条任务首次通过、无返工、无 Unknown、耗时 1000ms。
func seedShadowImprovement(t *testing.T, s *Server) {
	t.Helper()
	recordShadow(t, s, shadowSample("base-1", "task-1", domain.ShadowBaseline, domain.ShadowFailed, 0, 900))
	recordShadow(t, s, shadowSample("base-2", "task-1", domain.ShadowBaseline, domain.ShadowUnknown, 900, 2000))
	recordShadow(t, s, shadowSample("cand-1", "task-1", domain.ShadowCandidate, domain.ShadowPassed, 0, 1000))
}

func shadowComparisonOf(t *testing.T, s *Server, id string) shadowComparisonView {
	t.Helper()
	reply := signedRequest(t, s, http.MethodGet, "/api/agents/"+id+"/shadow-comparison", RoleBA, nil)
	if reply.Code != http.StatusOK {
		t.Fatalf("对照读取失败：%d %s", reply.Code, reply.Body)
	}
	var view shadowComparisonView
	if err := json.Unmarshal(reply.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

// TestShadowComparisonComputesFiveMetrics 核对五项指标各自都能从账本算出来。
func TestShadowComparisonComputesFiveMetrics(t *testing.T) {
	s := newHarness(t).bff
	publishShadowAgent(t, s, shadowTestAgent)
	seedShadowImprovement(t, s)
	view := shadowComparisonOf(t, s, shadowTestAgent)

	// 一次通过率：只看每个任务的第一条结论。基线首条失败 → 0/1；候选首条通过 → 1/1。
	if view.Baseline.FirstPass.Passed != 0 || view.Baseline.FirstPass.Total != 1 ||
		view.Candidate.FirstPass.Passed != 1 || view.Candidate.FirstPass.Total != 1 {
		t.Fatalf("一次通过率口径：%+v / %+v", view.Baseline.FirstPass, view.Candidate.FirstPass)
	}
	// 返工：基线第二条是返工，候选没有。
	if view.Baseline.Rework.Count != 1 || view.Candidate.Rework.Count != 0 {
		t.Fatalf("返工次数：%d / %d", view.Baseline.Rework.Count, view.Candidate.Rework.Count)
	}
	// Unknown 单独计数，不混进失败：基线一条 Unknown、候选零条。
	if view.Baseline.Unknown.Count != 1 || view.Candidate.Unknown.Count != 0 {
		t.Fatalf("Unknown 次数：%d / %d", view.Baseline.Unknown.Count, view.Candidate.Unknown.Count)
	}
	// 交付耗时：基线 0→2000ms，候选 0→1000ms。
	if view.Baseline.Duration.Count != 1 || view.Candidate.Duration.Count != 1 ||
		view.Baseline.Duration.AverageMS == nil || *view.Baseline.Duration.AverageMS != 2000 ||
		view.Candidate.Duration.AverageMS == nil || *view.Candidate.Duration.AverageMS != 1000 {
		t.Fatalf("交付耗时：%+v / %+v", view.Baseline.Duration, view.Candidate.Duration)
	}
	// 人工干预：这组样本没有拍板，两侧都是 0——它不因为「没数据」被算成改善。
	if view.Baseline.Interventions.Count != 0 || view.Candidate.Interventions.Count != 0 {
		t.Fatalf("人工干预次数应为 0：%d / %d", view.Baseline.Interventions.Count, view.Candidate.Interventions.Count)
	}
	if view.Verdict.Verdict != domain.ShadowImproved {
		t.Fatalf("候选版明显更好却不是 improved：%+v", view.Verdict)
	}
}

// TestShadowCountsHumanInterventionsFromDecisions 核对人工干预来自 L2 拍板，且只算真人结论。
func TestShadowCountsHumanInterventionsFromDecisions(t *testing.T) {
	s := newHarness(t).bff
	publishShadowAgent(t, s, shadowTestAgent)
	const sessionID = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	binding := domain.CoordinatorSessionBinding("p1", sessionID)
	created := store.SessionCreated{ID: sessionID, AgentID: domain.SuperAgentID,
		DraftVersion: artifacts.DigestOf([]byte("draft")), OwnerDigest: artifacts.DigestOf([]byte("owner"))}
	if _, err := s.Log.Append(t.Context(), store.SessionLedger(sessionID), store.FactSessionBound, "BA", binding,
		store.AppendCondition{AfterSeq: 0, Before: []store.PendingFact{
			{Type: store.FactSessionCreated, Payload: created},
		}}); err != nil {
		t.Fatal(err)
	}
	evidence := []domain.DecisionEvidence{{Kind: "diff", ID: "diff-1", Digest: artifacts.DigestOf([]byte("diff"))}}
	if _, err := s.Log.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "能不能放量", Evidence: evidence,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.ResolveDecision(t.Context(), sessionID, "D-1", domain.DecisionApproved, "SA", "差异已核对", ""); err != nil {
		t.Fatal(err)
	}
	run := shadowSample("base-1", "task-1", domain.ShadowBaseline, domain.ShadowFailed, 0, 1000)
	run.SessionID = sessionID
	recordShadow(t, s, run)
	recordShadow(t, s, shadowSample("cand-1", "task-1", domain.ShadowCandidate, domain.ShadowPassed, 0, 1000))

	view := shadowComparisonOf(t, s, shadowTestAgent)
	if view.Baseline.Interventions.Count != 1 || view.Candidate.Interventions.Count != 0 {
		t.Fatalf("人工干预次数应从 L2 拍板数出来：%+v / %+v", view.Baseline.Interventions, view.Candidate.Interventions)
	}
	if len(view.Baseline.Interventions.Samples) != 1 ||
		!strings.Contains(view.Baseline.Interventions.Samples[0].Href, "/api/dispatches/"+binding.DispatchID+"/decisions") {
		t.Fatalf("人工干预样本必须能定位到那条拍板：%+v", view.Baseline.Interventions.Samples)
	}
}

// TestShadowPassedWithoutEvidenceBecomesUnknown 核对「缺证据不得判绿」：
// 声称通过但没给证据，落账与读回都是 Unknown。
func TestShadowPassedWithoutEvidenceBecomesUnknown(t *testing.T) {
	s := newHarness(t).bff
	publishShadowAgent(t, s, shadowTestAgent)
	reply := signedRequest(t, s, http.MethodPost, "/api/agents/"+shadowTestAgent+"/shadow-runs", RoleDA, map[string]any{
		"id": "cand-1", "taskId": "task-1", "variant": domain.ShadowCandidate, "outcome": domain.ShadowPassed,
	})
	if reply.Code != http.StatusCreated {
		t.Fatalf("缺证据的通过应落账为 Unknown：%d %s", reply.Code, reply.Body)
	}
	var body struct{ Outcome, Variant string }
	if err := json.Unmarshal(reply.Body.Bytes(), &body); err != nil || body.Outcome != domain.ShadowUnknown {
		t.Fatalf("缺证据仍记成了通过：%s", reply.Body)
	}
	view := shadowComparisonOf(t, s, shadowTestAgent)
	if view.Candidate.Unknown.Count != 1 || view.Candidate.FirstPass.Passed != 0 {
		t.Fatalf("Unknown 必须单独计数且不算通过：%+v", view.Candidate)
	}
}

// TestShadowResultsDoNotEnterDeliveryConclusions 核对影子结果只进对照，不影响交付结论。
func TestShadowResultsDoNotEnterDeliveryConclusions(t *testing.T) {
	h := newHarness(t)
	s := h.bff
	publishShadowAgent(t, s, shadowTestAgent)
	before := signedRequest(t, s, http.MethodGet, "/api/delivery-metrics", RoleBA, nil)
	agentsBefore := len(mustFacts(t, s, agentsLog))
	seedShadowImprovement(t, s)
	after := signedRequest(t, s, http.MethodGet, "/api/delivery-metrics", RoleBA, nil)
	if before.Code != http.StatusOK || after.Code != http.StatusOK || before.Body.String() != after.Body.String() {
		t.Fatalf("影子执行改写了交付指标：%d %s → %d %s", before.Code, before.Body, after.Code, after.Body)
	}
	// 影子账本是私有账本：通用事实入口读不到，agents 账本也没有多出一条。
	if reply := signedRequest(t, s, http.MethodGet, "/api/facts?pbc="+store.ShadowLedger(shadowTestAgent), RoleSA, nil); reply.Code != http.StatusForbidden {
		t.Fatalf("通用入口读到了影子账本：%d %s", reply.Code, reply.Body)
	}
	if got := len(mustFacts(t, s, agentsLog)); got != agentsBefore {
		t.Fatalf("影子执行写进了 agents 账本：%d → %d", agentsBefore, got)
	}
	if got := len(mustFacts(t, s, store.ShadowLedger(shadowTestAgent))); got != 3 {
		t.Fatalf("影子执行应只落在 @shadow 账本：%d 条", got)
	}
}

// TestShadowRolloutRejectedWithoutImprovement 核对「指标无改善时不允许放量」。
func TestShadowRolloutRejectedWithoutImprovement(t *testing.T) {
	s := newHarness(t).bff
	publishShadowAgent(t, s, shadowTestAgent)
	// 两版一样：首次都通过、都没有返工/Unknown、耗时相同。
	recordShadow(t, s, shadowSample("base-1", "task-1", domain.ShadowBaseline, domain.ShadowPassed, 0, 1000))
	recordShadow(t, s, shadowSample("cand-1", "task-1", domain.ShadowCandidate, domain.ShadowPassed, 0, 1000))
	before := len(mustFacts(t, s, agentsLog))
	reply := signedRequest(t, s, http.MethodPost, "/api/agents/"+shadowTestAgent+"/rollout", RoleDA, map[string]int{"pct": 50})
	if reply.Code != http.StatusBadRequest || !strings.Contains(reply.Body.String(), "没有一项达到显著改善") {
		t.Fatalf("无改善应拒绝放量：%d %s", reply.Code, reply.Body)
	}
	if got := len(mustFacts(t, s, agentsLog)); got != before {
		t.Fatalf("被拒的放量改了账本：%d → %d", before, got)
	}
}

// TestShadowRolloutRejectedWithoutData 核对「没有数据不放量」：两侧都没有样本时判不了，拒绝。
func TestShadowRolloutRejectedWithoutData(t *testing.T) {
	s := newHarness(t).bff
	publishShadowAgent(t, s, shadowTestAgent)
	before := len(mustFacts(t, s, agentsLog))
	reply := signedRequest(t, s, http.MethodPost, "/api/agents/"+shadowTestAgent+"/rollout", RoleDA, map[string]int{"pct": 50})
	if reply.Code != http.StatusBadRequest || !strings.Contains(reply.Body.String(), "判不了改善") {
		t.Fatalf("无数据应拒绝放量：%d %s", reply.Code, reply.Body)
	}
	if got := len(mustFacts(t, s, agentsLog)); got != before {
		t.Fatalf("被拒的放量改了账本：%d → %d", before, got)
	}
	// 缺耗时同样判不了：只有结论没有起止时间的样本不能算改善。
	recordShadow(t, s, store.ShadowRun{ID: "base-1", TaskID: "task-1", Variant: domain.ShadowBaseline, Outcome: domain.ShadowFailed})
	recordShadow(t, s, store.ShadowRun{ID: "cand-1", TaskID: "task-1", Variant: domain.ShadowCandidate, Outcome: domain.ShadowPassed})
	reply = signedRequest(t, s, http.MethodPost, "/api/agents/"+shadowTestAgent+"/rollout", RoleDA, map[string]int{"pct": 50})
	if reply.Code != http.StatusBadRequest || !strings.Contains(reply.Body.String(), "交付耗时判不了") {
		t.Fatalf("缺耗时应拒绝放量：%d %s", reply.Code, reply.Body)
	}
}

// TestShadowRolloutAcceptedWithImprovement 核对「有改善时放量通过」。
func TestShadowRolloutAcceptedWithImprovement(t *testing.T) {
	s := newHarness(t).bff
	publishShadowAgent(t, s, shadowTestAgent)
	seedShadowImprovement(t, s)
	reply := signedRequest(t, s, http.MethodPost, "/api/agents/"+shadowTestAgent+"/rollout", RoleDA, map[string]int{"pct": 50})
	if reply.Code != http.StatusAccepted {
		t.Fatalf("有改善应放量：%d %s", reply.Code, reply.Body)
	}
	var body struct{ Pct int }
	if err := json.Unmarshal(reply.Body.Bytes(), &body); err != nil || body.Pct != 50 {
		t.Fatalf("放量回执：%s", reply.Body)
	}
}

// TestShadowRolloutGateKeepsFirstStepFree 核对首发 10% 不要求对照数据：
// 它是灰度起点，此时还没有影子样本；要求「有改善」等于永远放不出第一档。
func TestShadowRolloutGateKeepsFirstStepFree(t *testing.T) {
	s := newHarness(t).bff
	a := shadowAgent(shadowTestAgent)
	if _, err := s.Log.Append(t.Context(), agentsLog, store.FactAgentDefined, "PA", a); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), agentsLog, store.FactAgentBuilt, "DA", map[string]any{
		"agentId": a.ID, "ver": a.Ver, "digest": a.Digest,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), agentsLog, store.FactAgentEvalRun, "x-qa", map[string]any{
		"agentId": a.ID, "run": domain.EvalRun{ID: "exp-1", Ver: a.Ver, Pass: 10, Total: 10, Digest: a.Digest},
	}); err != nil {
		t.Fatal(err)
	}
	// 不带候选版本时放量本来就该拒绝，而且拒绝原因不是对照闸：首发档位本身不判改善。
	reply := signedRequest(t, s, http.MethodPost, "/api/agents/"+shadowTestAgent+"/rollout", RoleDA, map[string]int{"pct": 10})
	if reply.Code != http.StatusBadRequest || strings.Contains(reply.Body.String(), "判不了改善") {
		t.Fatalf("首发 10%% 不应被对照闸拦住：%d %s", reply.Code, reply.Body)
	}
}
