package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 本组用例逐条核对 ISS-10 的四类验收与「L2 正常拍板」。
// 判据只看账本事实与投影，不看接口返回值——账本才是唯一权威。

// seedBoundSession 造一个已绑定派发的会话：ProjectSession 要求前两条事实是
// session.created 与 session.bound，顺序不能颠倒，所以这里照生产写入路径落链。
func seedBoundSession(t *testing.T, projectID string) (*Store, string, string) {
	t.Helper()
	s := newStore(t)
	sessionID := strings.Repeat("A", 26)
	binding := domain.CoordinatorSessionBinding(projectID, sessionID)
	created := SessionCreated{ID: sessionID, AgentID: "superagent",
		DraftVersion: "sha256:" + strings.Repeat("a", 64),
		OwnerDigest:  "sha256:" + strings.Repeat("b", 64)}
	if _, err := s.Append(t.Context(), SessionLedger(sessionID), FactSessionBound, "BA", binding,
		AppendCondition{AfterSeq: 0, Before: []PendingFact{{Type: FactSessionCreated, Payload: created}}}); err != nil {
		t.Fatal(err)
	}
	return s, sessionID, binding.DispatchID
}

func evidenceFixture(id string) []domain.DecisionEvidence {
	return []domain.DecisionEvidence{{Kind: "diff", ID: id, Digest: "sha256:" + strings.Repeat("c", 64)}}
}

func sessionDecisionView(t *testing.T, s *Store, sessionID string) SessionView {
	t.Helper()
	facts, err := s.Load(t.Context(), SessionLedger(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	view, err := ProjectSession(sessionID, facts)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

// findDecision 每次重新重放一遍账本再取决策：断言拿到的一定是当前账本的样子，
// 不是上一次读取留在内存里的旧值。
func findDecision(t *testing.T, s *Store, sessionID, id string) *domain.DecisionRecord {
	t.Helper()
	view := sessionDecisionView(t, s, sessionID)
	record := view.FindDecision(id)
	if record == nil {
		t.Fatalf("账本里没有决策 %s", id)
	}
	return record
}

// TestDecisionL2WithoutEvidenceIsRejectedBeforeAppend 核对「无证据的拍板请求发不出」：
// 拒绝发生在追加之前，账本长度与拒绝前一致。
func TestDecisionL2WithoutEvidenceIsRejectedBeforeAppend(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	before := len(mustLoad(t, s, sessionID))
	for _, tt := range []struct {
		req  domain.DecisionRequest
		want error
	}{
		// 完全没有证据：缺证据。
		{domain.DecisionRequest{ID: "D-1", Level: domain.DecisionLevelApprove, Question: "能不能打 tag"}, ErrDecisionEvidenceRequired},
		// 有条目但摘要不合法，也算没有证据：无法核对的引用不是证据。它按「请求不合法」拒绝，
		// 但仍然在追加之前——状态码不同，账本结果相同。
		{domain.DecisionRequest{ID: "D-2", Level: domain.DecisionLevelApprove, Question: "能不能上生产",
			Evidence: []domain.DecisionEvidence{{Kind: "diff", ID: "diff-1", Digest: "不是摘要"}}}, ErrDecisionInvalid},
	} {
		_, err := s.RequestDecision(t.Context(), sessionID, "PA", tt.req)
		if !errors.Is(err, tt.want) {
			t.Fatalf("%s：预期 %v，实际 %v", tt.req.ID, tt.want, err)
		}
	}
	if got := len(mustLoad(t, s, sessionID)); got != before {
		t.Fatalf("被拒的 L2 请求落进了账本：%d → %d", before, got)
	}
	// 反证：同样的问题带上合法证据就能发出去，说明拒绝的原因是证据而不是问题本身。
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-3", Level: domain.DecisionLevelApprove, Question: "能不能打 tag", Evidence: evidenceFixture("diff-1"),
	}); err != nil {
		t.Fatalf("带证据的 L2 应能发出：%v", err)
	}
}

func mustLoad(t *testing.T, s *Store, sessionID string) []Fact {
	t.Helper()
	facts, err := s.Load(t.Context(), SessionLedger(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

// TestDecisionL2TimeoutKeepsWaiting 核对「L2 超时保持等待」：
// 给了时限、时间早已过去，到期处置一条事实都不落，状态仍是 waiting。
func TestDecisionL2TimeoutKeepsWaiting(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "能不能上生产",
		Evidence: evidenceFixture("run-1"), TimeoutMinutes: 1,
	}); err != nil {
		t.Fatal(err)
	}
	before := len(mustLoad(t, s, sessionID))
	// 一周之后仍然不能自动继续：时限对 L2 只是提醒。
	if n, err := s.ExpireDecisions(t.Context(), sessionID, time.Now().UTC().Add(7*24*time.Hour)); err != nil || n != 0 {
		t.Fatalf("L2 超时产生了到期事实：n=%d err=%v", n, err)
	}
	if got := len(mustLoad(t, s, sessionID)); got != before {
		t.Fatalf("L2 超时改写了账本：%d → %d", before, got)
	}
	record := findDecision(t, s, sessionID, "D-1")
	if record == nil || record.State != domain.DecisionWaiting || record.Resolution != "" || record.By != "" {
		t.Fatalf("L2 超时后应保持等待，实际 %+v", record)
	}
	// Due 对 L2 永远为假：即使请求方给了时限，也不存在「该到期了」这一时刻。
	if record.Due(time.Now().UTC().Add(7 * 24 * time.Hour)) {
		t.Fatal("L2 不该被判为到期")
	}
}

// TestDecisionByComesFromServerSession 核对「by 只取服务端会话」：
// 结论的执行者等于落链时的 actor，投影不接受别的来源。
func TestDecisionByComesFromServerSession(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "能不能打 tag", Evidence: evidenceFixture("diff-1"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveDecision(t.Context(), sessionID, "D-1", domain.DecisionApproved, "SA", "证据齐了", ""); err != nil {
		t.Fatal(err)
	}
	record := findDecision(t, s, sessionID, "D-1")
	if record == nil || record.By != "SA" || record.State != domain.DecisionResolved || record.Resolution != domain.DecisionApproved {
		t.Fatalf("结论执行者或状态不符：%+v", record)
	}
	facts := mustLoad(t, s, sessionID)
	last := facts[len(facts)-1]
	if last.Type != FactDecisionResolved || last.Actor != "SA" {
		t.Fatalf("resolved 事实的 actor 才是 by 的来源：%+v", last)
	}
}

// TestDecisionSuperAgentCannotResolve 核对「SuperAgent 无 resolve 权限」。
// 两个入口都要挡：store 的 actor 判据（可被任何调用方触发）与投影的事实有效性。
func TestDecisionSuperAgentCannotResolve(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "能不能上生产", Evidence: evidenceFixture("run-1"),
	}); err != nil {
		t.Fatal(err)
	}
	before := len(mustLoad(t, s, sessionID))
	_, err := s.ResolveDecision(t.Context(), sessionID, "D-1", domain.DecisionApproved, "superagent", "我说了算", "")
	if !errors.Is(err, ErrDecisionResolveForbidden) {
		t.Fatalf("SuperAgent 拍板应被拒，实际 %v", err)
	}
	view := sessionDecisionView(t, s, sessionID)
	if got := len(mustLoad(t, s, sessionID)); got != before {
		t.Fatalf("越权拍板留下了事实：%d → %d", before, got)
	}
	if record := view.FindDecision("D-1"); record.State != domain.DecisionWaiting {
		t.Fatalf("越权拍板改动了投影状态：%+v", record)
	}

	// 手写一条 superagent 的 decision.resolved 进账本：重放必须识别成无效事实，
	// 而不是读成一个通过的结论（判不了就说判不了）。
	if _, err := s.Append(t.Context(), SessionLedger(sessionID), FactDecisionResolved, "superagent",
		decisionResolvePayload{ID: "D-1", Resolution: domain.DecisionApproved, Reason: "代填"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ProjectSession(sessionID, mustLoad(t, s, sessionID)); err == nil {
		t.Fatal("投影接受了 Agent 写下的拍板事实")
	}
}

// TestDecisionL0AndL1Semantics 核对 L0 / L1：
// L0 出生即已决、不产生待办；L1 只告知、不阻塞，到期如实记成「继续」。
func TestDecisionL0AndL1Semantics(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	if _, err := s.RequestDecision(t.Context(), sessionID, "i3-pipeline", domain.DecisionRequest{
		ID: "D-L0", Level: domain.DecisionLevelAuto, Question: "编译与测试是否全绿",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-L1", Level: domain.DecisionLevelInform, Question: "已生成草稿", TimeoutMinutes: 5,
	}); err != nil {
		t.Fatal(err)
	}
	view := sessionDecisionView(t, s, sessionID)
	l0, l1 := view.FindDecision("D-L0"), view.FindDecision("D-L1")
	if l0.State != domain.DecisionResolved || l0.Resolution != domain.DecisionResolutionAuto || !l0.Auto {
		t.Fatalf("L0 应出生即已决：%+v", l0)
	}
	if l0.Blocking() || l0.Informing() {
		t.Fatalf("L0 不该出现在任何待办：%+v", l0)
	}
	if l1.State != domain.DecisionWaiting || !l1.Informing() || l1.Blocking() {
		t.Fatalf("L1 应只告知、不阻塞：%+v", l1)
	}
	// L1 可以到期继续，但结论是「继续」，不是「通过」。
	expiredAt := time.Now().UTC().Add(10 * time.Minute)
	if n, err := s.ExpireDecisions(t.Context(), sessionID, expiredAt); err != nil || n != 1 {
		t.Fatalf("L1 到期处置：n=%d err=%v", n, err)
	}
	l1 = findDecision(t, s, sessionID, "D-L1")
	if l1.State != domain.DecisionExpired || l1.Resolution != domain.DecisionResolutionContinued ||
		l1.ExpiredPolicy != domain.DecisionExpiryPolicyAutoContinue || l1.By != "" {
		t.Fatalf("L1 到期应记成「继续」且不是人下的结论：%+v", l1)
	}
	if l0 = findDecision(t, s, sessionID, "D-L0"); l0.State != domain.DecisionResolved {
		t.Fatal("到期处置改动了 L0")
	}
}

// TestDecisionL2ResolvesNormally 核对「L2 正常拍板通过」：等待 → 通过，结论带人与理由。
func TestDecisionL2ResolvesNormally(t *testing.T) {
	s, sessionID, dispatch := seedBoundSession(t, "p1")
	f, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "能不能打 tag",
		Evidence: evidenceFixture("diff-1"),
	})
	if err != nil || f.Seq == 0 {
		t.Fatalf("L2 请求未落链：%v", err)
	}
	if record := findDecision(t, s, sessionID, "D-1"); record.DispatchID != dispatch || !record.Blocking() {
		t.Fatalf("等待中的 L2 应挡住动作且挂在当前派发：%+v", record)
	}
	if _, err := s.ResolveDecision(t.Context(), sessionID, "D-1", domain.DecisionApproved, "BA", "差异已核对", ""); err != nil {
		t.Fatal(err)
	}
	record := findDecision(t, s, sessionID, "D-1")
	want := domain.DecisionRecord{
		Seq: record.Seq, ID: "D-1", DispatchID: dispatch, Level: domain.DecisionLevelApprove,
		Question: "能不能打 tag", Evidence: evidenceFixture("diff-1"), State: domain.DecisionResolved,
		RequestedAt: record.RequestedAt, RequestedBy: "PA", Resolution: domain.DecisionApproved,
		Reason: "差异已核对", By: "BA", ResolvedAt: record.ResolvedAt,
	}
	if !reflect.DeepEqual(record, &want) {
		t.Fatalf("拍板结论不符：\n got %+v\nwant %+v", record, &want)
	}
	// 同一决策不能被拍板两次：第二次拒绝且不留事实。
	before := len(mustLoad(t, s, sessionID))
	if _, err := s.ResolveDecision(t.Context(), sessionID, "D-1", domain.DecisionRejected, "PA", "改主意了", ""); !errors.Is(err, ErrDecisionClosed) {
		t.Fatalf("已决的决策应拒绝再次拍板，实际 %v", err)
	}
	if got := len(mustLoad(t, s, sessionID)); got != before {
		t.Fatal("重复拍板落进了账本")
	}
}

// TestDecisionOptionsRoundTripAndLegacyReplay 核对多选项卡（Gitee #IL41ZX）在账本层的样子：
//   - 有选项的请求落链后，投影读出选项，选中的 key 记进结论；
//   - 老账本（不含 options 的旧事实）重放结果不变，重新序列化也不会多出 options / optionKey。
func TestDecisionOptionsRoundTripAndLegacyReplay(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	options := []domain.DecisionOption{
		{Key: "sit", Label: "SIT"},
		{Key: "prod", Label: "生产", Description: "正式环境"},
	}
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-OPT", Level: domain.DecisionLevelApprove, Question: "发布到哪个环境",
		Evidence: evidenceFixture("run-1"), Options: options,
	}); err != nil {
		t.Fatal(err)
	}
	record := findDecision(t, s, sessionID, "D-OPT")
	if len(record.Options) != 2 || record.Options[1].Key != "prod" || record.Options[1].Description != "正式环境" {
		t.Fatalf("选项未按原样重放：%+v", record.Options)
	}
	// 有选项却不选：拒绝且不落事实。
	before := len(mustLoad(t, s, sessionID))
	if _, err := s.ResolveDecision(t.Context(), sessionID, "D-OPT", domain.DecisionApproved, "PA", "我批准了", ""); !errors.Is(err, ErrDecisionOptionInvalid) {
		t.Fatalf("有选项却不选应被拒，实际 %v", err)
	}
	if got := len(mustLoad(t, s, sessionID)); got != before {
		t.Fatalf("被拒的拍板落进了账本：%d → %d", before, got)
	}
	// 选不存在的键：同样拒绝。
	if _, err := s.ResolveDecision(t.Context(), sessionID, "D-OPT", domain.DecisionApproved, "PA", "我选了", "uat"); !errors.Is(err, ErrDecisionOptionInvalid) {
		t.Fatalf("选不存在的键应被拒，实际 %v", err)
	}
	if got := len(mustLoad(t, s, sessionID)); got != before {
		t.Fatalf("被拒的拍板落进了账本：%d → %d", before, got)
	}
	// 选中合法 key：落链并在投影里留下 optionKey。
	if _, err := s.ResolveDecision(t.Context(), sessionID, "D-OPT", domain.DecisionApproved, "PA", "发生产", "prod"); err != nil {
		t.Fatal(err)
	}
	record = findDecision(t, s, sessionID, "D-OPT")
	if record.OptionKey != "prod" || record.OptionLabel() != "生产" || record.Resolution != domain.DecisionApproved {
		t.Fatalf("结论未记下选中的选项：%+v", record)
	}

	// 老账本：直接往账本里追加一条旧版 decision.requested（载荷里没有 options），
	// 重放后不能凭空多出选项，重新序列化也不能多出 options / optionKey——
	// 升级不改写旧事实的字节表示（宪法 II）。
	view := sessionDecisionView(t, s, sessionID)
	legacyPayload := map[string]any{
		"id": "D-OLD", "dispatchId": view.sessionDispatchID(), "level": "L2",
		"question": "能不能打 tag",
		"evidence": []map[string]string{{"kind": "diff", "id": "diff-1", "digest": "sha256:" + strings.Repeat("c", 64)}},
	}
	if _, err := s.Append(t.Context(), SessionLedger(sessionID), FactDecisionRequested, "PA", legacyPayload); err != nil {
		t.Fatal(err)
	}
	legacy := findDecision(t, s, sessionID, "D-OLD")
	if legacy.HasOptions() || legacy.OptionKey != "" {
		t.Fatalf("老账本不应读出选项：%+v", legacy)
	}
	encoded, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "options") || strings.Contains(string(encoded), "optionKey") {
		t.Fatalf("老账本重新序列化多出了选项字段：%s", encoded)
	}
}
