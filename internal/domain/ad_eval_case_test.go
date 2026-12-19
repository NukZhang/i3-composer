package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

// AD 三轮评测的案例登记与轮次表（Gitee #IL48ZS T13）。
//
// 这一组守六件事：
//   - 盲测案例的封存必须覆盖关键路径与拒绝/异常；
//   - 已用于调教的案例不能登记成盲测（EVAL_CASE_BLIND_TUNED）；
//   - 断言 ID 重复被拒（EVAL_CASE_ASSERTION_DUPLICATE）；
//   - 升级模型 / Skill / 规则要触发回归（ADEvalCaseRegressionRequired）；
//   - 轮次表在首轮 / 修正后 / 回归三种形态下正确，澄清判不了不补零；
//   - 盲测判定只有一处（ADEvalBlindCountsAsBlind），页面与报告共用。

// tfCase 造一条案例登记。kind 默认 business_brd，避免每条用例都关心类别。
func tfCase(id, kind string, assertions []ADSealedAssertion) ADEvalCase {
	if kind == "" {
		kind = ADEvalCaseKindBusinessBRD
	}
	return NewADEvalCase(ADEvalCaseInput{
		ID: id, Name: id, Kind: kind, Source: "单测",
		BRDVersion: "v1.0", BRDText: "# 需求\n- " + id, Assertions: assertions,
	})
}

// tfSeal 是一组够用的封存断言：一条关键路径 + 一条拒绝。
func tfSeal() []ADSealedAssertion {
	return []ADSealedAssertion{
		{ID: "SA-01", Kind: ADEvalAssertionCriticalPath, Statement: "提交后进入待审核", Expectation: "状态变为待审核"},
		{ID: "SA-02", Kind: ADEvalAssertionRejection, Statement: "重复提交同一单据", Expectation: "第二次被拒"},
	}
}

func tfCodes(issues []DesignIssue) []string {
	out := make([]string, 0, len(issues))
	for _, i := range issues {
		out = append(out, i.Code)
	}
	return out
}

func tfHas(issues []DesignIssue, code string) bool {
	for _, i := range issues {
		if i.Code == code {
			return true
		}
	}
	return false
}

// TestADEvalCaseBlindTunedRejected 守「已用于调教的案例不能充当盲测」。
func TestADEvalCaseBlindTunedRejected(t *testing.T) {
	c := tfCase("case-1", ADEvalCaseKindBlind, tfSeal())
	c.Tuned = true
	c.TunedReason = "已用于调校提示词"
	issues := ValidateADEvalCase(c)
	if !tfHas(issues, CodeEvalCaseBlindTuned) {
		t.Fatalf("盲测 + 已用过必须报 %s：%v", CodeEvalCaseBlindTuned, tfCodes(issues))
	}
	if ADEvalBlindCountsAsBlind(c) {
		t.Fatal("已用过的盲测案例不能算盲测")
	}
	// 同一份案例记成 business_brd 就不是盲测，Tuned 也不再是问题。
	c.Kind = ADEvalCaseKindBusinessBRD
	if tfHas(ValidateADEvalCase(c), CodeEvalCaseBlindTuned) {
		t.Fatal("非盲测案例即使已用过也不该报盲测问题")
	}
}

// TestADEvalCaseSealMissingRejected 守「盲测缺关键路径或缺拒绝/异常被拒」。
func TestADEvalCaseSealMissingRejected(t *testing.T) {
	onlyCritical := tfCase("case-2", ADEvalCaseKindBlind, []ADSealedAssertion{
		{ID: "SA-01", Kind: ADEvalAssertionCriticalPath, Statement: "主流程", Expectation: "成功"},
	})
	if !tfHas(ValidateADEvalCase(onlyCritical), CodeEvalCaseSealMissing) {
		t.Fatalf("缺拒绝/异常断言应报 %s", CodeEvalCaseSealMissing)
	}
	onlyNegative := tfCase("case-3", ADEvalCaseKindBlind, []ADSealedAssertion{
		{ID: "SA-02", Kind: ADEvalAssertionException, Statement: "异常", Expectation: "回滚"},
	})
	if !tfHas(ValidateADEvalCase(onlyNegative), CodeEvalCaseSealMissing) {
		t.Fatalf("缺关键路径应报 %s", CodeEvalCaseSealMissing)
	}
	noSeal := tfCase("case-4", ADEvalCaseKindBlind, nil)
	if !tfHas(ValidateADEvalCase(noSeal), CodeEvalCaseSealMissing) {
		t.Fatalf("没有封存断言应报 %s", CodeEvalCaseSealMissing)
	}
	// 完整的盲测通过校验，并判定为盲测。
	ok := tfCase("case-5", ADEvalCaseKindBlind, tfSeal())
	if issues := ValidateADEvalCase(ok); len(issues) != 0 {
		t.Fatalf("完整的盲测不该有诊断：%v", tfCodes(issues))
	}
	if !ADEvalBlindCountsAsBlind(ok) {
		t.Fatal("封存完整的盲测应算盲测")
	}
	// 非盲测不要求封存。
	if issues := ValidateADEvalCase(tfCase("case-6", ADEvalCaseKindBusinessBRD, nil)); len(issues) != 0 {
		t.Fatalf("业务 BRD 案例不要求封存：%v", tfCodes(issues))
	}
}

// TestADEvalCaseAssertionDuplicateRejected 守断言 ID 重复。
func TestADEvalCaseAssertionDuplicateRejected(t *testing.T) {
	c := tfCase("case-7", ADEvalCaseKindBlind, []ADSealedAssertion{
		{ID: "SA-01", Kind: ADEvalAssertionCriticalPath, Statement: "主流程", Expectation: "成功"},
		{ID: "SA-01", Kind: ADEvalAssertionRejection, Statement: "重复提交", Expectation: "被拒"},
	})
	if !tfHas(ValidateADEvalCase(c), CodeEvalCaseAssertionDuplicate) {
		t.Fatalf("断言 ID 重复应报 %s：%v", CodeEvalCaseAssertionDuplicate, tfCodes(ValidateADEvalCase(c)))
	}
	// 断言 ID 为空、类别不认识、判据或期望缺失：各自报各自的 code。
	broken := tfCase("case-8", ADEvalCaseKindBlind, []ADSealedAssertion{
		{ID: "", Kind: ADEvalAssertionCriticalPath, Statement: "主流程", Expectation: "成功"},
		{ID: "SA-02", Kind: "not_a_kind", Statement: "", Expectation: ""},
	})
	got := ValidateADEvalCase(broken)
	for _, want := range []string{CodeEvalCaseAssertionIDMissing, CodeEvalCaseAssertionKindBad, CodeEvalCaseAssertionIncomplete} {
		if !tfHas(got, want) {
			t.Fatalf("应报 %s：%v", want, tfCodes(got))
		}
	}
}

// TestADEvalCaseSealDigestStable 守封存摘要：顺序无关、改内容必变。
func TestADEvalCaseSealDigestStable(t *testing.T) {
	a := tfSeal()
	b := []ADSealedAssertion{a[1], a[0]}
	if ADEvalSealDigest(a) != ADEvalSealDigest(b) {
		t.Fatal("断言顺序不该改变封存摘要")
	}
	b[0].Expectation = "第二次被接受"
	if ADEvalSealDigest(a) == ADEvalSealDigest(b) {
		t.Fatal("改一条断言的期望结果必须改变封存摘要")
	}
	// 空白压缩不改变摘要：同一句话多一个换行不算改过。
	c := tfSeal()
	c[0].Statement = "提交后进入待审核\n"
	if ADEvalSealDigest(a) != ADEvalSealDigest(c) {
		t.Fatal("首尾空白与换行不该改变封存摘要")
	}
}

// TestADEvalCaseRegressionRequired 守「模型 / Skill / 规则升级要重跑」。
func TestADEvalCaseRegressionRequired(t *testing.T) {
	base := tfCase("case-r", ADEvalCaseKindBusinessBRD, nil)
	base.Model, base.SkillVersion, base.SpecVersion = "model-a", "skill-1", "spec-1"
	cur := base

	// 环境一致：不用重跑。
	if need, why := ADEvalCaseRegressionRequired(cur, "model-a", "skill-1", "spec-1", base); need {
		t.Fatalf("环境没变不该要求回归：%s", why)
	}
	// 三种升级各自触发，原因点名是哪一项。
	for _, tc := range []struct{ model, skill, spec, want string }{
		{"model-b", "skill-1", "spec-1", "模型"},
		{"model-a", "skill-2", "spec-1", "Skill"},
		{"model-a", "skill-1", "spec-2", "规则"},
	} {
		need, why := ADEvalCaseRegressionRequired(cur, tc.model, tc.skill, tc.spec, base)
		if !need || !strings.Contains(why, tc.want) {
			t.Fatalf("%s 升级应要求回归并点名，实际 need=%v why=%q", tc.want, need, why)
		}
	}
	// 读不到可比证据：不阻断，但也不说成「没升级」。
	blind := ADEvalCase{ID: "case-unknown"}
	need, why := ADEvalCaseRegressionRequired(blind, "", "", "", ADEvalCase{})
	if need || !strings.Contains(why, "判不了") {
		t.Fatalf("读不到环境证据时应写明判不了：need=%v why=%q", need, why)
	}
	// BRD 换版用 ADBRDDigest（不另写比较）：正文变了必须重跑。
	changed := cur
	changed.BRDDigest = ADBRDDigest("# 另一份需求")
	need, why = ADEvalCaseRegressionRequired(changed, "model-a", "skill-1", "spec-1", base)
	if !need || !strings.Contains(why, "BRD") {
		t.Fatalf("BRD 换版应要求重跑：need=%v why=%q", need, why)
	}
}

// TestADEvaluationRoundTraceShapes 守轮次表在首轮 / 修正后 / 回归三种形态下正确。
func TestADEvaluationRoundTraceShapes(t *testing.T) {
	mk := func(id string, round int, total float64, passed bool, regressionOf, kind string, tuned bool) ADEvaluation {
		return ADEvaluation{
			CaseID: "case-t", ID: id, Round: round, Total: total, TotalRaw: total, Passed: passed,
			RegressionOf: regressionOf, CaseKind: kind, CaseTuned: tuned, At: "12-19 10:00",
			Items: []ADEvaluationItem{
				{CheckID: "ADR-02", Verdict: ADEvaluationFail},
				{CheckID: "COV-01", Verdict: ADEvaluationPass},
			},
		}
	}
	t.Run("首轮", func(t *testing.T) {
		tr := BuildADEvaluationRoundTrace([]ADEvaluation{
			mk("EV-1", 1, 88.5, false, "", ADEvalCaseKindBusinessBRD, false),
		}, "case-t")
		if len(tr.Rounds) != 1 || tr.FirstScore != 88.5 || !tr.FirstScoreKnown {
			t.Fatalf("首轮要给出得分：%+v", tr)
		}
		if tr.Rework != 0 || tr.Regression {
			t.Fatalf("首轮不算返工也不是回归：%+v", tr)
		}
		if tr.Blind != ADEvalBlindNo {
			t.Fatalf("business_brd 不是盲测：%s", tr.Blind)
		}
		if len(tr.Defects) != 1 || tr.Defects[0] != "ADR-02" {
			t.Fatalf("缺陷应点名 ADR-02：%v", tr.Defects)
		}
	})
	t.Run("修正后", func(t *testing.T) {
		tr := BuildADEvaluationRoundTrace([]ADEvaluation{
			mk("EV-1", 1, 88.5, false, "", ADEvalCaseKindBusinessBRD, false),
			mk("EV-2", 2, 93.0, true, "", ADEvalCaseKindBusinessBRD, false),
		}, "case-t")
		if tr.FirstScore != 88.5 || tr.LatestScore != 93.0 {
			t.Fatalf("首轮与最新分应分别给出：%+v", tr)
		}
		if len(tr.Revised) != 1 || tr.Revised[0].Score != 93.0 || tr.Rework != 1 {
			t.Fatalf("修正后应记一条返工得分：%+v", tr)
		}
		if tr.Regression {
			t.Fatal("修正后不是升级回归")
		}
	})
	t.Run("回归", func(t *testing.T) {
		tr := BuildADEvaluationRoundTrace([]ADEvaluation{
			mk("EV-1", 1, 88.5, false, "", ADEvalCaseKindBusinessBRD, false),
			mk("EV-2", 2, 93.0, true, "", ADEvalCaseKindBusinessBRD, false),
			mk("EV-3", 3, 94.0, true, "EV-1", ADEvalCaseKindBusinessBRD, false),
		}, "case-t")
		if !tr.Regression || len(tr.RegressionRounds) != 1 || tr.RegressionRounds[0] != 3 {
			t.Fatalf("回归轮次要标出来：%+v", tr)
		}
		if tr.Rework != 1 {
			t.Fatalf("回归不算返工：%d", tr.Rework)
		}
		if len(tr.Revised) != 1 {
			t.Fatalf("回归不计入「修正后得分」：%+v", tr.Revised)
		}
		if tr.Rounds[2].RegressionOf != "EV-1" {
			t.Fatalf("回归行要带回指向：%+v", tr.Rounds[2])
		}
	})
	t.Run("盲测与澄清判不了", func(t *testing.T) {
		tr := BuildADEvaluationRoundTrace([]ADEvaluation{
			mk("EV-1", 1, 90, true, "", ADEvalCaseKindBlind, false),
		}, "case-t")
		if tr.Blind != ADEvalBlindYes {
			t.Fatalf("blind 且没用过应算盲测：%s（%s）", tr.Blind, tr.BlindNote)
		}
		if tr.ClarificationsKnown || tr.Clarifications != 0 {
			t.Fatalf("澄清次数判不了，不补零：%+v", tr)
		}
		var hasClarify bool
		for _, u := range tr.Unknown {
			if u == "clarifications" {
				hasClarify = true
			}
		}
		if !hasClarify || !strings.Contains(tr.Summary, "澄清判不了") {
			t.Fatalf("判不了的字段要逐项列出并写进摘要：%v / %s", tr.Unknown, tr.Summary)
		}
		// 旧记录没有案例类别：盲测判不了，不默认成「不是盲测」。
		legacy := mk("EV-0", 0, 88, false, "", "", false)
		tr = BuildADEvaluationRoundTrace([]ADEvaluation{legacy}, "case-t")
		if tr.Blind != ADEvalBlindUnknown {
			t.Fatalf("没有案例类别的旧记录应判不了盲测：%s", tr.Blind)
		}
		if tr.Rounds[0].RoundKnown {
			t.Fatal("旧记录没有轮次，RoundKnown 应为 false")
		}
	})
	t.Run("空案例", func(t *testing.T) {
		tr := BuildADEvaluationRoundTrace(nil, "")
		if tr.CaseID != "" || !strings.Contains(tr.Summary, "判不了") {
			t.Fatalf("没有案例 ID 时判不了：%+v", tr)
		}
		tr = BuildADEvaluationRoundTrace(nil, "case-none")
		if len(tr.Rounds) != 0 || tr.FirstScoreKnown {
			t.Fatalf("没有记录时不该编一个首轮分：%+v", tr)
		}
	})
}

// TestADEvalCaseSentence 守「属于哪个案例、是不是盲测、是不是回归」那一句话。
func TestADEvalCaseSentence(t *testing.T) {
	rec := &ADEvaluation{CaseID: "case-1", CaseKind: ADEvalCaseKindBlind, Round: 2, RegressionOf: "EV-1"}
	s := ADEvalCaseSentence(rec, nil)
	for _, want := range []string{"case-1", "盲测", "第 2 轮", "升级回归", "EV-1"} {
		if !strings.Contains(s, want) {
			t.Fatalf("句子缺 %q：%s", want, s)
		}
	}
	// 没有案例 ID：显式说不算盲测。
	if s := ADEvalCaseSentence(&ADEvaluation{}, nil); !strings.Contains(s, "不算盲测") {
		t.Fatalf("没有 caseId 要说清不算盲测：%s", s)
	}
	// 盲测但已用过：不是盲测。
	tuned := &ADEvaluation{CaseID: "case-2", CaseKind: ADEvalCaseKindBlind, CaseTuned: true}
	if s := ADEvalCaseSentence(tuned, nil); !strings.Contains(s, "不是盲测") {
		t.Fatalf("已用过的盲测案例要写成不是盲测：%s", s)
	}
}

// TestADEvalCaseUseIssues 守「拿这份登记去落评测」的五条判据（页面、BFF 与报告共用）。
func TestADEvalCaseUseIssues(t *testing.T) {
	registered := tfCase("case-u", ADEvalCaseKindBusinessBRD, nil)
	registered.Model, registered.SkillVersion, registered.SpecVersion = "model-a", "skill-1", "spec-1"
	records := []ADEvaluation{{ID: "EV-fee-1", CaseID: "case-u", CaseKind: ADEvalCaseKindBusinessBRD}}

	// 未登记：点名 EVAL_CASE_NOT_REGISTERED，路径是 caseId。
	issues := ADEvalCaseUseIssues(nil, records, "model-a", "skill-1", "spec-1", "", "")
	assertNegativeCases(t, []negCase{{name: "案例未登记", code: CodeEvalCaseNotRegistered, path: "caseId", issues: issues}})

	// 登记齐全、环境一致：放行。
	if issues := ADEvalCaseUseIssues(&registered, records, "model-a", "skill-1", "spec-1", "", ""); len(issues) != 0 {
		t.Fatalf("环境一致时不该有诊断：%v", tfCodes(issues))
	}

	// 盲测 + 已用过：EVAL_CASE_BLIND_TUNED。绑定除了「用过」以外要成立（摘要相等），
	// 否则先撞上的会是 BRD 同一性，测不到这一条。
	tuned := tfCase("case-u2", ADEvalCaseKindBlind, tfSeal())
	tuned.Tuned = true
	assertNegativeCases(t, []negCase{{name: "盲测已被用过", code: CodeEvalCaseBlindTuned, path: "tuned",
		issues: ADEvalCaseUseIssues(&tuned, records, "", "", "", tuned.BRDDigest, "")}})

	// 盲测必须与评测绑定同一份 BRD：判不了（绑定为空）、绑定为别的 BRD，都是 BRD_MISMATCH。
	blind := tfCase("case-u3", ADEvalCaseKindBlind, tfSeal())
	if issues := ADEvalCaseUseIssues(&blind, records, "", "", "", blind.BRDDigest, ""); len(issues) != 0 {
		t.Fatalf("绑定与案例摘要一致时应放行：%v", tfCodes(issues))
	}
	assertNegativeCases(t, []negCase{{name: "盲测绑定为空", code: CodeEvalCaseBRDMismatch, path: "brdDigest",
		issues: ADEvalCaseUseIssues(&blind, records, "", "", "", "", "")}})
	assertNegativeCases(t, []negCase{{name: "盲测绑定另一份 BRD", code: CodeEvalCaseBRDMismatch, path: "brdDigest",
		issues: ADEvalCaseUseIssues(&blind, records, "", "", "", ADBRDDigest("# 另一份 BRD"), "")}})
	// 非盲测案例不要求 BRD 相等：参考原型与脱敏业务 BRD 本来就是别的输入。
	if issues := ADEvalCaseUseIssues(&registered, records, "model-a", "skill-1", "spec-1", ADBRDDigest("# 别的输入"), ""); len(issues) != 0 {
		t.Fatalf("非盲测案例不该被 BRD 同一性拦住：%v", tfCodes(issues))
	}

	// 回归指向不存在 / 不属于同一案例：EVAL_CASE_REGRESSION_UNKNOWN。
	assertNegativeCases(t, []negCase{{name: "回归指错", code: CodeEvalCaseRegressionUnknown, path: "regressionOf",
		issues: ADEvalCaseUseIssues(&registered, records, "model-a", "skill-1", "spec-1", "", "EV-fee-9")}})
	assertNegativeCases(t, []negCase{{name: "回归指向别的案例", code: CodeEvalCaseRegressionUnknown, path: "regressionOf",
		issues: ADEvalCaseUseIssues(&registered, records, "model-a", "skill-1", "spec-1", "", "EV-other-1")}})
	if issues := ADEvalCaseUseIssues(&registered, records, "model-a", "skill-1", "spec-1", "", "EV-fee-1"); len(issues) != 0 {
		t.Fatalf("回归指向同案例的真实记录应放行：%v", tfCodes(issues))
	}

	// 环境升级但没声明回归：EVAL_CASE_REGRESSION_REQUIRED。
	assertNegativeCases(t, []negCase{{name: "模型升级", code: CodeEvalCaseRegressionRequired, path: "env",
		issues: ADEvalCaseUseIssues(&registered, records, "model-b", "skill-1", "spec-1", "", "")}})
	assertNegativeCases(t, []negCase{{name: "Skill 升级", code: CodeEvalCaseRegressionRequired, path: "env",
		issues: ADEvalCaseUseIssues(&registered, records, "model-a", "skill-2", "spec-1", "", "")}})
	assertNegativeCases(t, []negCase{{name: "规则升级", code: CodeEvalCaseRegressionRequired, path: "env",
		issues: ADEvalCaseUseIssues(&registered, records, "model-a", "skill-1", "spec-2", "", "")}})
}

// TestADEvalCaseRegisterRejectsBadInput 守登记本身的格式判据（ID / 类别 / BRD 摘要）。
func TestADEvalCaseRegisterRejectsBadInput(t *testing.T) {
	noID := tfCase("", ADEvalCaseKindBusinessBRD, nil)
	assertNegativeCases(t, []negCase{{name: "缺案例 ID", code: CodeEvalCaseIDMissing, path: "id",
		issues: ValidateADEvalCase(noID)}})

	badKind := tfCase("case-k", "unknown_kind", nil)
	assertNegativeCases(t, []negCase{{name: "类别不认识", code: CodeEvalCaseKindInvalid, path: "kind",
		issues: ValidateADEvalCase(badKind)}})

	// 没有 BRD 正文时 NewADEvalCase 算出的摘要仍是一个合法 sha256（空串的摘要），
	// 所以「缺 BRD」只能由调用方在正文为空时判定；这里守的是手工构造的空摘要。
	noBRD := ADEvalCase{ID: "case-b", Kind: ADEvalCaseKindBusinessBRD}
	assertNegativeCases(t, []negCase{{name: "缺 BRD 摘要", code: CodeEvalCaseBRDMissing, path: "brdDigest",
		issues: ValidateADEvalCase(noBRD)}})
}

// TestADEvaluationLegacyBytesUnchanged 守旧账本重放字节不变。
//
// 跨轮字段全部 omitempty：一条 T11 时代的记录按旧字段构造，序列化后不能出现
// round / regressionOf / caseKind / caseTuned / caseVersion 这些键。
func TestADEvaluationLegacyBytesUnchanged(t *testing.T) {
	rec := ADEvaluation{Unit: "fee", CaseID: "case-001", ID: "EV-fee-1", Total: 88.5, TotalRaw: 88.5}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, key := range []string{"round", "regressionOf", "caseKind", "caseTuned", "caseVersion"} {
		if strings.Contains(text, `"`+key+`"`) {
			t.Fatalf("旧记录不该出现 %s：%s", key, text)
		}
	}
}
