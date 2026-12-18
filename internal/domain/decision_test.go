package domain

import (
	"encoding/json"
	"errors"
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
		err := rec.AcceptResolve(tt.res, tt.actor, reason, "")
		if (err == nil) != tt.want {
			t.Fatalf("%s：预期 %v，实际 %v", tt.name, tt.want, err)
		}
	}
}

// TestDecisionAcceptResolveOptions 核对带选项的拍板判据（Gitee #IL41ZX）。
//
// 规则定死在一条上，不两头都行：有 Options 的卡，批准必须带卡上真实存在的 key；
// 驳回不带 key；无 Options 的老卡，带 key 一律拒绝。拒绝给的是 ErrDecisionOption，
// 让 BFF 能映射成 400 而不是越权 403。
func TestDecisionAcceptResolveOptions(t *testing.T) {
	envs := []DecisionOption{{Key: "sit", Label: "SIT"}, {Key: "prod", Label: "生产"}}
	withOptions := DecisionRecord{Level: DecisionLevelApprove, State: DecisionWaiting, Options: envs}
	legacy := DecisionRecord{Level: DecisionLevelApprove, State: DecisionWaiting}
	const reason = "已核对"
	for _, tt := range []struct {
		name   string
		rec    DecisionRecord
		res    string
		option string
		want   error // nil 表示应通过
	}{
		{"有选项 + 命中", withOptions, DecisionApproved, "prod", nil},
		{"有选项 + 没选", withOptions, DecisionApproved, "", ErrDecisionOption},
		{"有选项 + 不存在的键", withOptions, DecisionApproved, "uat", ErrDecisionOption},
		{"有选项 + 驳回不带键", withOptions, DecisionRejected, "", nil},
		{"有选项 + 驳回却带键", withOptions, DecisionRejected, "prod", ErrDecisionOption},
		{"无选项 + 不带键", legacy, DecisionApproved, "", nil},
		{"无选项 + 带键", legacy, DecisionApproved, "prod", ErrDecisionOption},
	} {
		err := tt.rec.AcceptResolve(tt.res, "PA", reason, tt.option)
		if tt.want == nil {
			if err != nil {
				t.Fatalf("%s：应通过，实际 %v", tt.name, err)
			}
			continue
		}
		if !errors.Is(err, tt.want) {
			t.Fatalf("%s：预期 %v，实际 %v", tt.name, tt.want, err)
		}
	}
}

// TestDecisionOptionsValidation 核对选项本身的判据：空 key、重复 key、超量都拒绝，
// 不静默去重——执行分支按 key 分派，少一个选项就是少一条能走的路。
func TestDecisionOptionsValidation(t *testing.T) {
	ok := func(options ...DecisionOption) DecisionRequest {
		return DecisionRequest{ID: "D-1", Level: DecisionLevelApprove, Question: "发布到哪个环境", Evidence: []DecisionEvidence{decisionEvidenceOK()}, Options: options}
	}
	for _, tt := range []struct {
		name string
		req  DecisionRequest
		ok   bool
	}{
		{"两项合法", ok(DecisionOption{Key: "sit", Label: "SIT"}, DecisionOption{Key: "prod", Label: "生产"}), true},
		{"没有选项仍然合法", ok(), true},
		{"空 key", ok(DecisionOption{Key: " ", Label: "SIT"}), false},
		{"key 含空格", ok(DecisionOption{Key: "s it", Label: "SIT"}), false},
		{"重复 key", ok(DecisionOption{Key: "sit", Label: "SIT"}, DecisionOption{Key: "sit", Label: "SIT 再来一次"}), false},
		{"标签为空", ok(DecisionOption{Key: "sit", Label: "  "}), false},
	} {
		if err := tt.req.Validate(); (err == nil) != tt.ok {
			t.Fatalf("%s：预期 ok=%v，实际 %v", tt.name, tt.ok, err)
		}
	}
}

// TestDecisionRecordLegacyJSONKeepsBytes 钉住「老账本字节不变」：
// 不含 options 的旧决策 JSON 反序列化再序列化，不能多出 options / optionKey 字段。
// 这是宪法 II 的硬要求：升级后重放旧事实，读出来的字节表示必须与旧版一致。
func TestDecisionRecordLegacyJSONKeepsBytes(t *testing.T) {
	legacy := `{"seq":7,"id":"D-1","dispatchId":"super-x","level":"L2","question":"能不能打 tag",` +
		`"state":"waiting","requestedAt":"2026-12-01T10:00:00Z","requestedBy":"PA"}`
	var record DecisionRecord
	if err := json.Unmarshal([]byte(legacy), &record); err != nil {
		t.Fatal(err)
	}
	if record.HasOptions() || record.OptionKey != "" {
		t.Fatalf("老账本不应读出选项：%+v", record)
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "options") || strings.Contains(string(encoded), "optionKey") {
		t.Fatalf("老账本重新序列化多出了选项字段：%s", encoded)
	}
	if string(encoded) != legacy {
		t.Fatalf("老账本重新序列化后字节变了：\n got %s\nwant %s", encoded, legacy)
	}
}

// TestDecisionAutoContinueClosed 钉住 #IL46CL 的续跑判据：只有「自动结论 + 出自系统派生轮」
// 才关闭续跑。人拍板永远可以续——人能点，链路天然有界；把「提出于续跑轮」当成一律拒绝，
// 会把 PRD → AD → AT 这类连续决策链断在第二跳（实地断点 B2）。
func TestDecisionAutoContinueClosed(t *testing.T) {
	for _, tt := range []struct {
		name string
		rec  DecisionRecord
		want bool
	}{
		{"人拍板、提出于人工轮", DecisionRecord{Level: DecisionLevelApprove, State: DecisionResolved}, false},
		{"人拍板、提出于续跑轮", DecisionRecord{Level: DecisionLevelApprove, State: DecisionResolved, AutoContinue: true}, false},
		{"L1 到期、提出于人工轮", DecisionRecord{Level: DecisionLevelInform, State: DecisionExpired, Auto: true}, false},
		{"L1 到期、提出于续跑轮", DecisionRecord{Level: DecisionLevelInform, State: DecisionExpired, Auto: true, AutoContinue: true}, true},
		{"L0 自动、提出于续跑轮", DecisionRecord{Level: DecisionLevelAuto, State: DecisionResolved, Auto: true, AutoContinue: true}, true},
	} {
		if got := tt.rec.AutoContinueClosed(); got != tt.want {
			t.Fatalf("%s：预期 %v，实际 %v", tt.name, tt.want, got)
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
