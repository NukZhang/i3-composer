package domain

import (
	"strings"
	"testing"
	"time"
)

func decisionEvidenceOK() DecisionEvidence {
	return DecisionEvidence{Kind: "diff", ID: "diff-1", Digest: "sha256:" + strings.Repeat("a", 64)}
}

// TestDecisionLevelRules 核对分级判定：谁要证据、谁能到期继续、谁挡动作。
// 这三条是 L0/L1/L2 的骨架，改判它们等于改分级本身。
func TestDecisionLevelRules(t *testing.T) {
	for _, tt := range []struct {
		level    string
		evidence bool
		auto     bool
		blocking bool
		valid    bool
	}{
		{DecisionLevelAuto, false, false, false, true},
		{DecisionLevelInform, false, true, false, true},
		{DecisionLevelApprove, true, false, true, true},
		{"L3", false, false, false, false},
		{"", false, false, false, false},
	} {
		if ValidLevel(tt.level) != tt.valid {
			t.Fatalf("%q 的有效性不符：%v", tt.level, tt.valid)
		}
		if RequiresEvidence(tt.level) != tt.evidence || AutoContinues(tt.level) != tt.auto ||
			BlocksWork(tt.level) != tt.blocking {
			t.Fatalf("%q 的分级判据不符：evidence=%v auto=%v blocking=%v",
				tt.level, RequiresEvidence(tt.level), AutoContinues(tt.level), BlocksWork(tt.level))
		}
	}
}

// TestDecisionRequestValidate 核对写入前的判据：L2 无证据发不出去。
func TestDecisionRequestValidate(t *testing.T) {
	for _, tt := range []struct {
		name string
		req  DecisionRequest
		ok   bool
	}{
		{"L2 无证据", DecisionRequest{ID: "D-1", Level: DecisionLevelApprove, Question: "能不能打 tag"}, false},
		{"L2 证据摘要不合法", DecisionRequest{ID: "D-1", Level: DecisionLevelApprove, Question: "能不能上生产",
			Evidence: []DecisionEvidence{{Kind: "diff", ID: "diff-1", Digest: "不是摘要"}}}, false},
		{"L2 证据种类不在名单", DecisionRequest{ID: "D-1", Level: DecisionLevelApprove, Question: "能不能上生产",
			Evidence: []DecisionEvidence{{Kind: "guess", ID: "diff-1", Digest: strings.Repeat("a", 64)}}}, false},
		{"L2 带证据", DecisionRequest{ID: "D-1", Level: DecisionLevelApprove, Question: "能不能打 tag",
			Evidence: []DecisionEvidence{decisionEvidenceOK()}}, true},
		{"L0 不需要证据", DecisionRequest{ID: "D-0", Level: DecisionLevelAuto, Question: "测试是否全绿"}, true},
		{"L1 不需要证据", DecisionRequest{ID: "D-1", Level: DecisionLevelInform, Question: "已生成草稿"}, true},
		{"问题为空", DecisionRequest{ID: "D-1", Level: DecisionLevelAuto, Question: "  "}, false},
		{"级别不对", DecisionRequest{ID: "D-1", Level: "auto", Question: "测试是否全绿"}, false},
		{"标识不合法", DecisionRequest{ID: "D 1", Level: DecisionLevelAuto, Question: "测试"}, false},
		{"时限越界", DecisionRequest{ID: "D-1", Level: DecisionLevelInform, Question: "告知", TimeoutMinutes: 2000}, false},
	} {
		if err := tt.req.Validate(); (err == nil) != tt.ok {
			t.Fatalf("%s：预期 ok=%v，实际 %v", tt.name, tt.ok, err)
		}
	}
}

// TestDecisionAcceptResolve 核对 resolve 的判据：只有 L2 + 真人 + 明确结论 + 理由。
// 「SuperAgent 无 resolve 权限」在 domain 这一层就是 HumanDecisionActor 的判据。
func TestDecisionAcceptResolve(t *testing.T) {
	l2 := DecisionRecord{Level: DecisionLevelApprove, State: DecisionWaiting}
	for _, tt := range []struct {
		name  string
		rec   DecisionRecord
		res   string
		actor string
		want  bool
	}{
		{"L2 + PA 通过", l2, DecisionApproved, "PA", true},
		{"L2 + DA 驳回", l2, DecisionRejected, "DA", true},
		{"SuperAgent 拍板", l2, DecisionApproved, "superagent", false},
		{"管道执行器拍板", l2, DecisionApproved, "i3-pipeline", false},
		{"角色名拼错", l2, DecisionApproved, "pa", false},
		{"结论取值不对", l2, "auto", "PA", false},
		{"没有理由", l2, DecisionApproved, "PA", false},
		{"L0 不接受拍板", DecisionRecord{Level: DecisionLevelAuto, State: DecisionWaiting}, DecisionApproved, "PA", false},
		{"L1 不接受拍板", DecisionRecord{Level: DecisionLevelInform, State: DecisionWaiting}, DecisionApproved, "PA", false},
	} {
		reason := "差异已核对"
		if tt.name == "没有理由" {
			reason = "  "
		}
		rec := tt.rec
		err := rec.AcceptResolve(tt.res, tt.actor, reason)
		if (err == nil) != tt.want {
			t.Fatalf("%s：预期 %v，实际 %v", tt.name, tt.want, err)
		}
	}
}

// TestDecisionAcceptExpire 核对到期处置：只有 L1 + auto_continue + 平台 actor。
func TestDecisionAcceptExpire(t *testing.T) {
	for _, tt := range []struct {
		name   string
		rec    DecisionRecord
		policy string
		actor  string
		want   bool
	}{
		{"L1 到期继续", DecisionRecord{Level: DecisionLevelInform, State: DecisionWaiting}, DecisionExpiryPolicyAutoContinue, "i3-clock", true},
		{"L2 到期继续（必须拒）", DecisionRecord{Level: DecisionLevelApprove, State: DecisionWaiting}, DecisionExpiryPolicyAutoContinue, "i3-clock", false},
		{"L0 到期继续", DecisionRecord{Level: DecisionLevelAuto, State: DecisionWaiting}, DecisionExpiryPolicyAutoContinue, "i3-clock", false},
		{"策略不对", DecisionRecord{Level: DecisionLevelInform, State: DecisionWaiting}, "auto_approve", "i3-clock", false},
		{"以人名义记继续", DecisionRecord{Level: DecisionLevelInform, State: DecisionWaiting}, DecisionExpiryPolicyAutoContinue, "PA", false},
	} {
		rec := tt.rec
		err := rec.AcceptExpire(tt.policy, tt.actor)
		if (err == nil) != tt.want {
			t.Fatalf("%s：预期 %v，实际 %v", tt.name, tt.want, err)
		}
	}
}

// TestDecisionDue 核对到期判定：L2 永不 Due，L1 过了时限才算到期。
func TestDecisionDue(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name string
		rec  DecisionRecord
		now  time.Time
		want bool
	}{
		{"L2 过期也不到期", DecisionRecord{Level: DecisionLevelApprove, State: DecisionWaiting,
			RequestedAt: at.Format(time.RFC3339), TimeoutMinutes: 1}, at.Add(48 * time.Hour), false},
		{"L1 未到时限", DecisionRecord{Level: DecisionLevelInform, State: DecisionWaiting,
			RequestedAt: at.Format(time.RFC3339), TimeoutMinutes: 30}, at.Add(10 * time.Minute), false},
		{"L1 过了时限", DecisionRecord{Level: DecisionLevelInform, State: DecisionWaiting,
			RequestedAt: at.Format(time.RFC3339), TimeoutMinutes: 30}, at.Add(40 * time.Minute), true},
		{"L1 没给时限", DecisionRecord{Level: DecisionLevelInform, State: DecisionWaiting,
			RequestedAt: at.Format(time.RFC3339)}, at.Add(24 * time.Hour), false},
		{"已决不再到期", DecisionRecord{Level: DecisionLevelInform, State: DecisionResolved,
			RequestedAt: at.Format(time.RFC3339), TimeoutMinutes: 30}, at.Add(40 * time.Minute), false},
	} {
		if got := tt.rec.Due(tt.now); got != tt.want {
			t.Fatalf("%s：预期 %v，实际 %v", tt.name, tt.want, got)
		}
	}
}
