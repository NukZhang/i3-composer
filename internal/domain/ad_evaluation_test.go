package domain

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// AD 设计独立评测（Gitee #IL48ZS T11）。
//
// 这一组守六件事，每条都对应一个「写错了会悄悄放行」的入口：
//   - 八个维度权重固定、合计 100、key 稳定；
//   - 核对项注册表与 docs/ad-evaluation.md 的表格逐项一致（防文档漂移）；
//   - 三态与不适用：程序项不许判 na，unknown 不得分，na 必须带理由；
//   - 计分公式与分数边界（89.99 不过、90.00 过、100 分带阻断也不过）；
//   - 评审人独立性与签名；
//   - 失效判定逐份摘要点名，且不回头采用更早的记录。

// evalClean 造一份能被程序项判通过的干净契约：在 T1 的 cleanDesign 之上补四类关键决策。
//
// 为什么不能直接用 cleanDesign：T11 复核要求 ADR 完整性参与计分，一条决策都没有的
// 设计必须被 ADR-02 拦住；没有决策时 ADR-01 也没有可判的结构对象（记 unknown）。
func evalClean() ADContract { return evalWithDecisions(cleanDesign()) }

// evalAllReviewPass 给全部 review 项填「通过」。
func evalAllReviewPass() []ADEvaluationJudgment {
	out := []ADEvaluationJudgment{}
	for _, c := range ADEvaluationChecks() {
		if c.Mode == ADEvaluationModeReview {
			out = append(out, ADEvaluationJudgment{CheckID: c.ID, Verdict: ADEvaluationPass, Reason: "评审通过"})
		}
	}
	return out
}

// evalReviewer 是一个合法的独立评审人。
func evalReviewer() ADEvaluationReviewer {
	return ADEvaluationReviewer{Name: "李四", Seat: "SA", At: "12-18 11:00", Signed: true}
}

// evalWithDecisions 是 cleanDesign + 四类关键决策（各一条、affects 指向真实对象）。
//
// cleanDesign 只有 PBC-001、AGG-001、TBL-001、DST-001，且没有东西向接口，
// 所以四类各写一条就够覆盖；affects 一律指向真实存在的稳定 ID，ADR-01 才不会报
// DECISION_AFFECTS_UNKNOWN。
func evalWithDecisions(c ADContract) ADContract {
	c.Decisions = []ADDecision{
		decision("ADR-001", ADDecisionKindPBCBoundary, "验收独立成 PBC", "PBC-001"),
		decision("ADR-002", ADDecisionKindAggregateConsistency, "审核结论与状态同聚合", "AGG-001"),
		decision("ADR-003", ADDecisionKindSyncAsync, "提交走同步", "API-001"),
		decision("ADR-004", ADDecisionKindDataOwnership, "验收库只归验收 PBC", "PBC-001", "DST-001", "TBL-001"),
	}
	return c
}

// evalBindingOf 造一份绑定摘要。
func evalBindingOf(c ADContract) ADEvaluationBinding {
	return NewADEvaluationBinding(c, "1.0.2", "1.0.2", "1.0.1", "sha256:brd", nil)
}

// TestADEvaluationWeightsFixed 守权重表：合计 100、key 与顺序稳定。
//
// 评分精度 6 位小数（Gitee #IL48ZS P10-b）：Weight/Score/TotalRaw 在构造时量化到
// 6 位小数，账本读回才与写入值逐位相同。维度权重本身是整数，量化不改变它们。
func TestADEvaluationWeightsFixed(t *testing.T) {
	dims := ADEvaluationDimensions()
	want := []struct {
		key    string
		weight float64
	}{
		{"coverage", 20}, {"strategic", 15}, {"tactical", 15}, {"pbc_independence", 10},
		{"interface_event", 15}, {"physical", 10}, {"process", 10}, {"test_trace", 5},
	}
	if len(dims) != len(want) {
		t.Fatalf("维度数应为 %d，实际 %d", len(want), len(dims))
	}
	sum := 0.0
	for i, w := range want {
		if dims[i].Key != w.key || dims[i].Weight != w.weight {
			t.Fatalf("第 %d 维应为 %s/%v，实际 %s/%v", i, w.key, w.weight, dims[i].Key, dims[i].Weight)
		}
		sum += dims[i].Weight
	}
	if sum != 100 {
		t.Fatalf("权重合计必须 100，实际 %v", sum)
	}
	// 返回副本：调用方改不到登记表。
	dims[0].Weight = 999
	if ADEvaluationDimensions()[0].Weight != 20 {
		t.Fatal("ADEvaluationDimensions 必须返回副本，不能让调用方改到登记表")
	}
}

// TestADEvaluationCheckRegistryStable 守核对项注册表本身。
//
// 三条：ID 唯一、每条都有判据与证据来源、program 项必须挂一份已有判据来源
// （不挂来源就等于「自己写一套规则」，正是本阶段要防的事）。
func TestADEvaluationCheckRegistryStable(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range adEvaluationChecks {
		if strings.TrimSpace(c.ID) == "" || seen[c.ID] {
			t.Fatalf("核对项 ID 为空或重复：%q", c.ID)
		}
		seen[c.ID] = true
		if strings.TrimSpace(c.Statement) == "" || strings.TrimSpace(c.Evidence) == "" {
			t.Fatalf("核对项 %s 缺判据或证据来源", c.ID)
		}
		if c.Mode != ADEvaluationModeProgram && c.Mode != ADEvaluationModeReview {
			t.Fatalf("核对项 %s 的判定方式 %q 不认识", c.ID, c.Mode)
		}
		if c.Mode == ADEvaluationModeProgram && c.Source == "" && c.Unjudged == nil {
			t.Fatalf("程序项 %s 必须挂一份已有判据来源", c.ID)
		}
		if c.Dimension == "" {
			t.Fatalf("核对项 %s 没有所属维度", c.ID)
		}
	}
	// 每个维度至少一条 program 项与一条 review 项：前者保证「能算」，后者保证
	// 「判不了的有人签字」，两者缺一个都会让维度退化成可以糊弄过去。
	for _, d := range ADEvaluationDimensions() {
		prog, rev := 0, 0
		for _, c := range adEvaluationChecks {
			if c.Dimension != d.Key {
				continue
			}
			if c.Mode == ADEvaluationModeProgram {
				prog++
			} else {
				rev++
			}
		}
		if prog == 0 || rev == 0 {
			t.Fatalf("维度 %s 需要至少一条 program 与一条 review 核对项（实际 %d / %d）", d.Key, prog, rev)
		}
	}
}

// TestADEvaluationDocMatchesRegistry 防文档漂移：docs/ad-evaluation.md 的核对项表格
// 必须与代码注册表逐项一致（ID / 维度 / 判据 / 判定方式 / 证据来源五列）。
//
// 为什么这条值得单测：文档是评审人读的那份清单，代码是真正执行的清单。两处各写一份
// 之后，改了一条判据却只改一边，评审人会照着旧清单签字——而系统按新清单扣分。
func TestADEvaluationDocMatchesRegistry(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "ad-evaluation.md"))
	if err != nil {
		t.Fatalf("读 docs/ad-evaluation.md 失败：%v", err)
	}
	rows := parseEvaluationDocTable(string(raw))
	specs := ADEvaluationChecks()
	if len(rows) != len(specs) {
		t.Fatalf("文档表格有 %d 行，代码注册表有 %d 条：两处必须逐项一致", len(rows), len(specs))
	}
	for i, spec := range specs {
		row := rows[i]
		if row[0] != spec.ID {
			t.Fatalf("第 %d 行 ID 应为 %s，文档写的是 %s", i+1, spec.ID, row[0])
		}
		if row[1] != dimensionLabel(spec.Dimension) {
			t.Fatalf("核对项 %s 的维度应写 %s，文档写的是 %s", spec.ID, dimensionLabel(spec.Dimension), row[1])
		}
		if row[3] != spec.Mode {
			t.Fatalf("核对项 %s 的判定方式应写 %s，文档写的是 %s", spec.ID, spec.Mode, row[3])
		}
		if !strings.Contains(spec.Evidence, row[4]) && !strings.Contains(row[4], spec.Evidence) {
			t.Fatalf("核对项 %s 的证据来源与文档不一致：\n代码：%s\n文档：%s", spec.ID, spec.Evidence, row[4])
		}
	}
}

// dimensionLabel 取维度的中文名（文档表格的「维度」列写中文）。
func dimensionLabel(key string) string {
	for _, d := range ADEvaluationDimensions() {
		if d.Key == key {
			return d.Label
		}
	}
	return key
}

// parseEvaluationDocTable 从 docs/ad-evaluation.md 里解析核对项表格。
//
// 只认五列且第一列形如 XXX-01 的行：标题行与分隔行自动跳过，其它表格不受影响。
func parseEvaluationDocTable(doc string) [][5]string {
	out := [][5]string{}
	for _, line := range strings.Split(doc, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) != 5 {
			continue
		}
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if !isCheckID(cells[0]) {
			continue
		}
		out = append(out, [5]string{cells[0], cells[1], cells[2], cells[3], cells[4]})
	}
	return out
}

// isCheckID 判 ID 形如 COV-01（三段大写前缀 + 两位序号）。
func isCheckID(s string) bool {
	prefix, seq, ok := strings.Cut(s, "-")
	if !ok || len(seq) != 2 || prefix == "" {
		return false
	}
	for _, r := range prefix {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	for _, r := range seq {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// TestADEvaluationUnknownScoresZero 守「未核实不得分」。
//
// 同一份契约、同一组判断，只差一个 review 项从 pass 改成 unknown：
// 总分必须严格下降，而且 unknown 项出现在 Unverified 里、整条不通过。
func TestADEvaluationUnknownScoresZero(t *testing.T) {
	c := evalClean()
	b := evalBindingOf(c)
	ctx := ADEvaluationContext{RegistryKnown: true}
	pass := BuildADEvaluation("x", c, b, evalReviewer(), evalAllReviewPass(), ctx)
	if !pass.Passed {
		t.Fatalf("全部通过时应通过：%v", pass.Reasons)
	}
	unknown := []ADEvaluationJudgment{}
	for _, j := range evalAllReviewPass() {
		if j.CheckID == "COV-05" {
			j = ADEvaluationJudgment{CheckID: "COV-05", Verdict: ADEvaluationUnknown}
		}
		unknown = append(unknown, j)
	}
	rec := BuildADEvaluation("x", c, b, evalReviewer(), unknown, ctx)
	if rec.Passed {
		t.Fatal("有未核实项时不得通过")
	}
	if rec.Total >= pass.Total {
		t.Fatalf("未核实必须计 0 分：pass=%.2f unknown=%.2f", pass.Total, rec.Total)
	}
	if len(rec.Unverified) != 1 || rec.Unverified[0] != "COV-05" {
		t.Fatalf("未核实项应点名 COV-05：%v", rec.Unverified)
	}
	if !containsCode(rec.Reasons, CodeEvaluationUnknownItems) {
		t.Fatalf("不通过的原因要点名未核实：%v", rec.Reasons)
	}
}

// TestADEvaluationNAOnlyForReviewAndNeedsReason 守不适用规则。
func TestADEvaluationNAOnlyForReviewAndNeedsReason(t *testing.T) {
	// 不适用缺理由：拦。
	issues := ValidateADEvaluationJudgments([]ADEvaluationJudgment{
		{CheckID: "STR-03", Verdict: ADEvaluationNA},
	})
	if !hasCodePath(issues, CodeEvaluationNAReasonMissing, "judgments[0].reason") {
		t.Fatalf("review 项判不适用必须写理由：%+v", issues)
	}
	// 写了理由：放行。
	issues = ValidateADEvaluationJudgments([]ADEvaluationJudgment{
		{CheckID: "STR-03", Verdict: ADEvaluationNA, Reason: "这个单元没有独立子域，边界由 PBC 承担"},
	})
	if len(issues) != 0 {
		t.Fatalf("写了理由的不适用不该拦：%+v", issues)
	}
	// program 项提交判断：只提示、不采纳。
	issues = ValidateADEvaluationJudgments([]ADEvaluationJudgment{
		{CheckID: "COV-02", Verdict: ADEvaluationPass, Reason: "我觉得过了"},
	})
	if !hasCodePath(issues, CodeEvaluationProgramVerdictSubmitted, "judgments[0]") {
		t.Fatalf("对程序项提交判断要被明确忽略并提示：%+v", issues)
	}
	for _, i := range issues {
		if i.Severity == ADSeverityBlock {
			t.Fatalf("程序项被提交判断不该拦整个请求（只提示）：%+v", i)
		}
	}
	// 再确认一遍：BuildADEvaluation 里程序项不听评审判断。
	// 这里故意把契约改坏一处（接口没标方向）再给 API-01 提交「通过」：结论仍必须是 fail。
	c := evalClean()
	c.APIs[0].Direction = ""
	b := evalBindingOf(c)
	rec := BuildADEvaluation("x", c, b, evalReviewer(),
		[]ADEvaluationJudgment{{CheckID: "API-01", Verdict: ADEvaluationPass, Reason: "替程序项签个字"}},
		ADEvaluationContext{RegistryKnown: true})
	for _, it := range rec.Items {
		if it.CheckID == "API-01" {
			if it.Verdict != ADEvaluationFail || it.Judged {
				t.Fatalf("程序项结论必须由程序给出（接口没标方向应判 fail 且不是评审判断）：%+v", it)
			}
		}
	}
}

// hasCodePath 判诊断里有没有某条 code + path。
func hasCodePath(issues []DesignIssue, code, path string) bool {
	for _, i := range issues {
		if i.Code == code && i.Path == path {
			return true
		}
	}
	return false
}

// TestADEvaluationScoreBoundary 守分数边界与阻断优先。
//
// 89.99 不过、90.00 过；100 分带阻断也不过。判定一律用未取整的 TotalRaw：
// 展示的 90.00 可能是 89.995 四舍五入来的，那不叫过。
func TestADEvaluationScoreBoundary(t *testing.T) {
	base := BuildADEvaluation("x", evalClean(), evalBindingOf(evalClean()), evalReviewer(),
		evalAllReviewPass(), ADEvaluationContext{RegistryKnown: true})
	if !base.Passed {
		t.Fatalf("干净契约 + 全部判断应通过：%v", base.Reasons)
	}

	mk := func(total float64) ADEvaluation {
		rec := base
		rec.TotalRaw = total
		rec.Total = round2(total)
		rec.Reasons = nil
		rec.Blocking = nil
		rec.Unverified = nil
		return rec
	}
	if ok, _ := adEvaluationVerdict(mk(90.0), nil, ADEvaluationContext{DesignAgentID: "x-architect"}); !ok {
		t.Fatal("90.00 应通过")
	}
	if ok, why := adEvaluationVerdict(mk(89.99), nil, ADEvaluationContext{DesignAgentID: "x-architect"}); ok {
		t.Fatal("89.99 不得通过")
	} else if !containsCode(why, CodeEvaluationScoreBelow) {
		t.Fatalf("不通过的原因要点名分数不足：%v", why)
	}
	// 展示值 90.00 但原始值 89.995：不通过（不许四舍五入成刚好 90）。
	rounded := mk(89.995)
	if rounded.Total != 90 {
		t.Fatalf("89.995 的展示值应为 90.00，实际 %.2f", rounded.Total)
	}
	if ok, _ := adEvaluationVerdict(rounded, nil, ADEvaluationContext{DesignAgentID: "x-architect"}); ok {
		t.Fatal("展示 90.00 但原始值 89.995 不得通过")
	}
	// 100 分 + 阻断：照样不过。
	blocked := mk(100)
	blocked.Blocking = []ADEvaluationBlocking{{Code: "X", Path: "p", Text: "阻断"}}
	if ok, why := adEvaluationVerdict(blocked, nil, ADEvaluationContext{DesignAgentID: "x-architect"}); ok {
		t.Fatal("有阻断时 100 分也不得通过")
	} else if !containsCode(why, CodeEvaluationBlockingItems) {
		t.Fatalf("不通过的原因要点名阻断：%v", why)
	}
}

// round2 与线上展示口径一致：保留两位小数。
func round2(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }

// containsCode 判原因里有没有某个 code。
func containsCode(reasons []string, code string) bool {
	for _, r := range reasons {
		if strings.HasPrefix(r, code+"：") {
			return true
		}
	}
	return false
}

// TestADEvaluationDimensionExcludedWhenAllNA 守「整维 na 记 0 并标 excluded」。
//
// 直接喂 adEvaluationScore 一份「整维都 na」的项：现状里每个维度都至少有一条程序项，
// 程序项不许判 na，所以这条分支在真实契约上走不到；它仍要成立——将来某个维度改成
// 纯评审项时，判不了就是 0 分，不能靠别的维度补分。
func TestADEvaluationDimensionExcludedWhenAllNA(t *testing.T) {
	items := []ADEvaluationItem{}
	for _, spec := range adEvaluationChecks {
		v := ADEvaluationPass
		if spec.Dimension == "physical" {
			v = ADEvaluationNA
		}
		items = append(items, ADEvaluationItem{CheckID: spec.ID, Dimension: spec.Dimension, Mode: spec.Mode, Verdict: v})
	}
	dims, total := adEvaluationScore(items)
	var physical ADEvaluationDimensionResult
	for _, d := range dims {
		if d.Key == "physical" {
			physical = d
		}
	}
	if !physical.Excluded || physical.Score != 0 {
		t.Fatalf("整维 na 必须记 0 并标 excluded：%+v", physical)
	}
	if total != 90 {
		t.Fatalf("物理模型整维判不了时总分应是 90（其余维度满分），实际 %v", total)
	}
	// 恰好 90 是「刚好够线」，但评测还要零未知、零阻断、评审人独立——这条只验计分。
	rec := ADEvaluation{TotalRaw: total}
	rec.Total = round2(total)
	rec.Blocking = nil
	rec.Unverified = nil
	rec.Reviewer = evalReviewer()
	if ok, why := adEvaluationVerdict(rec, nil, ADEvaluationContext{DesignAgentID: "x-architect"}); !ok {
		t.Fatalf("90 分、零阻断、零未知、评审人合法时应通过：%v", why)
	}
}

// TestADEvaluationReviewerIndependence 守「架构师不可自评放行」与签名。
func TestADEvaluationReviewerIndependence(t *testing.T) {
	cases := []struct {
		name     string
		rv       ADEvaluationReviewer
		designer string
		want     string
	}{
		{"等于设计 Agent", ADEvaluationReviewer{Name: "x-architect", Seat: "SA", Signed: true}, "x-architect", CodeEvaluationReviewerNotIndependent},
		{"等于运行归口 Agent", ADEvaluationReviewer{Name: "x-architect", Seat: "SA", Signed: true}, "x-architect", CodeEvaluationReviewerNotIndependent},
		{"席位是架构师", ADEvaluationReviewer{Seat: "x-architect", Signed: true}, "x-architect", CodeEvaluationReviewerNotIndependent},
		{"未签名", ADEvaluationReviewer{Name: "李四", Seat: "SA"}, "x-architect", CodeEvaluationReviewerNotSigned},
		{"席位不合法", ADEvaluationReviewer{Name: "某 Agent", Seat: "x-fe", Signed: true}, "x-architect", CodeEvaluationReviewerSeatInvalid},
		{"没有评审人", ADEvaluationReviewer{Signed: true}, "x-architect", CodeEvaluationReviewerMissing},
	}
	for _, tc := range cases {
		issues := ValidateADEvaluationReviewer(tc.rv, tc.designer)
		if !containsIssueCode(issues, tc.want) {
			t.Fatalf("%s：应判出 %s，实际 %+v", tc.name, tc.want, issues)
		}
	}
	// 合法评审人：一条都不报。
	if issues := ValidateADEvaluationReviewer(ADEvaluationReviewer{Name: "李四", Seat: "SA", Signed: true}, "x-architect"); len(issues) != 0 {
		t.Fatalf("独立的人类席位不该被拦：%+v", issues)
	}
	// 独立性也会让整条评测不通过。
	rec := BuildADEvaluation("x", evalClean(), evalBindingOf(evalClean()),
		ADEvaluationReviewer{Name: "x-architect", Seat: "SA", Signed: true}, evalAllReviewPass(),
		ADEvaluationContext{RegistryKnown: true, DesignAgentID: "x-architect"})
	if rec.Passed {
		t.Fatal("架构师自评放行必须判不通过")
	}
}

// containsIssueCode 判诊断里有没有某条 code。
func containsIssueCode(issues []DesignIssue, code string) bool {
	for _, i := range issues {
		if i.Code == code {
			return true
		}
	}
	return false
}

// TestADEvaluationStalenessNamesChangedDigest 守失效判定逐份点名。
func TestADEvaluationStalenessNamesChangedDigest(t *testing.T) {
	c := evalClean()
	rec := BuildADEvaluation("x", c, evalBindingOf(c), evalReviewer(), evalAllReviewPass(),
		ADEvaluationContext{RegistryKnown: true})

	// 同一份输入：不失效。
	if stale := ADEvaluationStaleness(rec, evalBindingOf(c)); len(stale) != 0 {
		t.Fatalf("同一份输入不该失效：%+v", stale)
	}
	// AD 改一个字：EVAL_STALE_AD。
	changed := c
	changed.PBCs = append([]ADPBC{}, c.PBCs...)
	changed.PBCs[0].Responsibility = "负责验收与复核"
	stale := ADEvaluationStaleness(rec, evalBindingOf(changed))
	if len(stale) != 1 || stale[0].Code != CodeEvaluationStaleAD {
		t.Fatalf("AD 内容变化应点名 EVAL_STALE_AD：%+v", stale)
	}
	// AT / BRD 各改一份。
	b := evalBindingOf(c)
	b.ATDigest = "sha256:other"
	if stale := ADEvaluationStaleness(rec, b); len(stale) != 1 || stale[0].Code != CodeEvaluationStaleAT {
		t.Fatalf("AT 变化应点名 EVAL_STALE_AT：%+v", stale)
	}
	b = evalBindingOf(c)
	b.BRDDigest = "sha256:other"
	if stale := ADEvaluationStaleness(rec, b); len(stale) != 1 || stale[0].Code != CodeEvaluationStaleBRD {
		t.Fatalf("BRD 变化应点名 EVAL_STALE_BRD：%+v", stale)
	}
	// 授权：评测时没有授权，现在有了——不判失效（不是「变了」，是「当时不需要」）。
	withAuth := rec
	withAuth.Binding.AuthorizationDigest = "sha256:auth"
	withAuth.Binding.GrantID = "ADG-x-1"
	b = evalBindingOf(c)
	b.AuthorizationDigest = "sha256:auth-other"
	b.GrantID = "ADG-x-2"
	stale = ADEvaluationStaleness(withAuth, b)
	if len(stale) != 1 || stale[0].Code != CodeEvaluationStaleAuthorization {
		t.Fatalf("授权更换应点名 EVAL_STALE_AUTHORIZATION：%+v", stale)
	}
	// 读不到当前摘要（BRD 读不到）：判不了也失效，不判绿。
	b = evalBindingOf(c)
	b.BRDDigest = ""
	stale = ADEvaluationStaleness(rec, b)
	if len(stale) != 1 || stale[0].Code != CodeEvaluationStaleBRD || !strings.Contains(stale[0].Detail, "判不了") {
		t.Fatalf("读不到当前摘要时记「判不了」并失效：%+v", stale)
	}
}

// TestADEvaluationBuildGate 守构建前置的四条判定与「不回头采用旧记录」。
func TestADEvaluationBuildGate(t *testing.T) {
	c := evalClean()
	b := evalBindingOf(c)
	// 旧五块契约：不适用，放行。
	legacy := ADContract{APIs: []ADAPI{{Method: "GET", Path: "/api/x", Response: "id"}}}
	if gate := ADEvaluationBuildGate(&legacy, nil, b); !gate.Passed || gate.Applicable {
		t.Fatalf("旧五块契约不新增评测要求：%+v", gate)
	}
	// 没有结构：不适用。
	if gate := ADEvaluationBuildGate(nil, nil, b); !gate.Passed || gate.Applicable {
		t.Fatalf("没有结构时不适用：%+v", gate)
	}
	// 一条记录都没有：AD_EVALUATION_REQUIRED。
	gate := ADEvaluationBuildGate(&c, nil, b)
	if gate.Passed || gate.Block == nil || gate.Block.Code != CodeADEvaluationRequired {
		t.Fatalf("没有评测必须拦：%+v", gate)
	}
	// 通过的一条：放行。
	rec := BuildADEvaluation("x", c, b, evalReviewer(), evalAllReviewPass(), ADEvaluationContext{RegistryKnown: true})
	gate = ADEvaluationBuildGate(&c, []ADEvaluation{rec}, b)
	if !gate.Passed || gate.Record == nil || gate.Record.ID != rec.ID {
		t.Fatalf("通过且未失效的评测应放行：%+v", gate)
	}
	// 失效的一条：AD_EVALUATION_STALE，并点名 EVAL_STALE_AD。
	changed := c
	changed.PBCs = append([]ADPBC{}, c.PBCs...)
	changed.PBCs[0].Responsibility = "改了"
	gate = ADEvaluationBuildGate(&changed, []ADEvaluation{rec}, evalBindingOf(changed))
	if gate.Passed || gate.Block == nil || gate.Block.Code != CodeADEvaluationStale {
		t.Fatalf("评测失效必须拦并点名 AD_EVALUATION_STALE：%+v", gate)
	}
	if len(gate.Stale) == 0 || gate.Stale[0].Code != CodeEvaluationStaleAD {
		t.Fatalf("失效原因要逐份说明是哪一份变了：%+v", gate.Stale)
	}
	// 不通过的一条 + 更早一条通过的：最后一条不通过就拦，不回头找通过的。
	failed := rec
	failed.Passed = false
	failed.Reasons = []string{CodeEvaluationScoreBelow + "：总分 61.00 低于 90"}
	gate = ADEvaluationBuildGate(&c, []ADEvaluation{rec, failed}, b)
	if gate.Passed || gate.Block == nil || gate.Block.Code != CodeADEvaluationBlocked {
		t.Fatalf("最后一条不通过时不得回退到更早的通过记录：%+v", gate)
	}
}

// TestADEvaluationJudgmentValidation 守评审判断的请求校验（每个 code 一条负向用例）。
func TestADEvaluationJudgmentValidation(t *testing.T) {
	cases := []struct {
		name  string
		in    []ADEvaluationJudgment
		code  string
		path  string
		block bool
	}{
		{"不认识的核对项", []ADEvaluationJudgment{{CheckID: "COV-99", Verdict: ADEvaluationPass}}, CodeEvaluationCheckUnknown, "judgments[0].checkId", true},
		{"判定值非法", []ADEvaluationJudgment{{CheckID: "COV-05", Verdict: "ok"}}, CodeEvaluationVerdictInvalid, "judgments[0].verdict", true},
		{"不适用缺理由", []ADEvaluationJudgment{{CheckID: "COV-05", Verdict: ADEvaluationNA}}, CodeEvaluationNAReasonMissing, "judgments[0].reason", true},
		{"不通过缺原因", []ADEvaluationJudgment{{CheckID: "COV-05", Verdict: ADEvaluationFail, Evidence: []string{"doc"}}}, CodeEvaluationEvidenceMissing, "judgments[0].reason", true},
		{"不通过缺证据", []ADEvaluationJudgment{{CheckID: "COV-05", Verdict: ADEvaluationFail, Reason: "覆盖不完整"}}, CodeEvaluationEvidenceMissing, "judgments[0].evidence", true},
		{"程序项被提交判断", []ADEvaluationJudgment{{CheckID: "COV-02", Verdict: ADEvaluationPass}}, CodeEvaluationProgramVerdictSubmitted, "judgments[0]", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := ValidateADEvaluationJudgments(tc.in)
			if !hasCodePath(issues, tc.code, tc.path) {
				t.Fatalf("应判出 %s @ %s，实际 %+v", tc.code, tc.path, issues)
			}
			for _, i := range issues {
				if i.Code == tc.code && (i.Severity == ADSeverityBlock) != tc.block {
					t.Fatalf("%s 的严重度不对：%+v", tc.code, i)
				}
			}
		})
	}
}

// TestADEvaluationProgramItemsReadExistingJudgments 守「程序项只读既有判据」。
//
// 把契约改坏一处（例如接口没标方向），对应的 program 项必须 fail 且证据里出现
// 既有诊断的 code 与对象路径——评测不另写一套判据，而是原样转述。
func TestADEvaluationProgramItemsReadExistingJudgments(t *testing.T) {
	c := evalClean()
	c.APIs[0].Direction = ""
	rec := BuildADEvaluation("x", c, evalBindingOf(c), evalReviewer(), evalAllReviewPass(),
		ADEvaluationContext{RegistryKnown: true})
	for _, it := range rec.Items {
		if it.CheckID != "API-01" {
			continue
		}
		if it.Verdict != ADEvaluationFail || !it.Blocking {
			t.Fatalf("接口没标方向应判 API-01 失败且阻断：%+v", it)
		}
		if len(it.Evidence) == 0 || !strings.Contains(it.Evidence[0], CodeAPIDirectionMissing+" @ apis[0].direction") {
			t.Fatalf("证据要原样转述既有诊断的 code 与路径：%+v", it.Evidence)
		}
	}
	// 既有诊断里确实有这一条：评测没有凭空造一个结论。
	found := false
	for _, i := range ValidateADDesignStage(ADDesignStageD, c) {
		if i.Code == CodeAPIDirectionMissing && i.Path == "apis[0].direction" {
			found = true
		}
	}
	if !found {
		t.Fatal("API_DIRECTION_MISSING 应来自 ValidateADDesignStage(D)，评测不另写判据")
	}
	if rec.Passed {
		t.Fatal("有阻断的评测不得通过")
	}
}

// TestADEvaluationDeterministic 守确定性：同一输入两次算出逐字节相同的记录。
func TestADEvaluationDeterministic(t *testing.T) {
	c := evalClean()
	b := evalBindingOf(c)
	ctx := ADEvaluationContext{RegistryKnown: true}
	a := BuildADEvaluation("x", c, b, evalReviewer(), evalAllReviewPass(), ctx)
	bb := BuildADEvaluation("x", c, b, evalReviewer(), evalAllReviewPass(), ctx)
	ra := string(mustJSON(t, a))
	rb := string(mustJSON(t, bb))
	if ra != rb {
		t.Fatal("同一份输入两次评测必须得到逐字节相同的记录")
	}
}

// mustJSON 把记录序列化（确定性：结构体字段顺序固定）。
func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestADEvaluationDecisionsAreScored 守 ADR 参与计分（Gitee #IL48ZS T11 复核）。
//
// 三条：
//   - 一条决策都没有的 v2 设计必须被 ADR-02 判 fail 且阻断（探针 A/G 的反面）；
//   - 补上四类决策（affects 指向真实对象）后，同一份判断下必须通过；
//   - ADR-01 只看结构问题：写错类别/状态、取舍记录缺失都判 fail。
func TestADEvaluationDecisionsAreScored(t *testing.T) {
	review := evalAllReviewPass()
	ctx := ADEvaluationContext{RegistryKnown: true}

	bare := cleanDesign()
	bareRec := BuildADEvaluation("x", bare, evalBindingOf(bare), evalReviewer(), review, ctx)
	adr02 := evalItemOf(t, bareRec, "ADR-02")
	if adr02.Verdict != ADEvaluationFail || !adr02.Blocking {
		t.Fatalf("没有决策记录时 ADR-02 必须判 fail 且阻断：%+v", adr02)
	}
	if !strings.Contains(strings.Join(adr02.Evidence, "；"), CodeDecisionPBCBoundaryMissing+" @ pbcs[0]") {
		t.Fatalf("证据要原样转述覆盖判据的 code 与路径：%+v", adr02.Evidence)
	}
	if bareRec.Passed {
		t.Fatalf("ADR 全缺的设计不得通过：%+v", bareRec.Reasons)
	}
	if !hasBlockingCode(bareRec.Blocking, CodeDecisionPBCBoundaryMissing) {
		t.Fatalf("覆盖面缺口要进阻断清单：%+v", bareRec.Blocking)
	}

	full := evalClean()
	fullRec := BuildADEvaluation("x", full, evalBindingOf(full), evalReviewer(), review, ctx)
	if !fullRec.Passed {
		t.Fatalf("四类决策都写了应通过：%v", fullRec.Reasons)
	}
	for _, id := range []string{"ADR-01", "ADR-02", "ADR-03"} {
		if it := evalItemOf(t, fullRec, id); it.Verdict != ADEvaluationPass {
			t.Fatalf("%s 应通过：%+v", id, it)
		}
	}

	// ADR-01：写的决策本身有结构问题（类别不认识、已接受但没写取舍）。
	broken := evalClean()
	broken.Decisions[0].Kind = "not_a_kind"
	broken.Decisions[0].Options = nil
	broken.Decisions[0].Rationale = ""
	brokenRec := BuildADEvaluation("x", broken, evalBindingOf(broken), evalReviewer(), review, ctx)
	adr01 := evalItemOf(t, brokenRec, "ADR-01")
	if adr01.Verdict != ADEvaluationFail {
		t.Fatalf("决策写错类别或缺口取舍记录应判 ADR-01 fail：%+v", adr01)
	}
	if !strings.Contains(strings.Join(adr01.Evidence, "；"), CodeDecisionKindUnknown+" @ decisions[0].kind") {
		t.Fatalf("ADR-01 的证据要指到写的那个字段：%+v", adr01.Evidence)
	}
}

// evalItemOf 取一条核对项结果。
func evalItemOf(t *testing.T, rec ADEvaluation, checkID string) ADEvaluationItem {
	t.Helper()
	for _, it := range rec.Items {
		if it.CheckID == checkID {
			return it
		}
	}
	t.Fatalf("记录里没有核对项 %s", checkID)
	return ADEvaluationItem{}
}

// hasBlockingCode 判阻断清单里有没有某个诊断 code。
func hasBlockingCode(blocking []ADEvaluationBlocking, code string) bool {
	for _, b := range blocking {
		if b.Code == code {
			return true
		}
	}
	return false
}

// TestADEvaluationObjectsResolveToStableIDs 守「问题对象」列（Gitee #IL48ZS T11 复核）。
//
// 三条：
//   - 程序项 fail 时对象列给稳定 ID，不是空（PHY-01 的表没关联聚合 → TBL-001）；
//   - 诊断路径带子字段时收敛到对象（API-01 的 apis[0].direction → API-001）；
//   - 查不到 ID 的对象给定位而不是空（atWaivers[0] 没有稳定 ID；追溯边没有 ID）。
func TestADEvaluationObjectsResolveToStableIDs(t *testing.T) {
	ctx := ADEvaluationContext{RegistryKnown: true}
	c := evalClean()
	c.Tables[0].AggregateID = ""
	c.APIs[0].Direction = ""
	c.ATWaivers = append(c.ATWaivers, ATWaiver{Kind: ATRiskPermission})
	rec := BuildADEvaluation("x", c, evalBindingOf(c), evalReviewer(), evalAllReviewPass(), ctx)

	phy := evalItemOf(t, rec, "PHY-01")
	if phy.Verdict != ADEvaluationFail {
		t.Fatalf("表没关联聚合应判 PHY-01 fail：%+v", phy)
	}
	if !hasString(phy.Objects, "TBL-001") {
		t.Fatalf("问题对象要给稳定 ID（TBL-001），实际 %+v", phy.Objects)
	}
	api := evalItemOf(t, rec, "API-01")
	if !hasString(api.Objects, "API-001") {
		t.Fatalf("apis[0].direction 应收敛到 API-001，实际 %+v", api.Objects)
	}
	tst := evalItemOf(t, rec, "TST-02")
	if !hasString(tst.Objects, "atWaivers[0]") {
		t.Fatalf("没有稳定 ID 的对象要给定位（atWaivers[0]），不能给类别名：%+v", tst.Objects)
	}
	for _, o := range tst.Objects {
		if o == "permission" {
			t.Fatalf("类别名不是问题对象：%+v", tst.Objects)
		}
	}

	// 追溯边没有 ID：命中的诊断必须回定位。
	c2 := evalClean()
	c2.TraceLinks[0].ToID = "UC-999"
	rec2 := BuildADEvaluation("x", c2, evalBindingOf(c2), evalReviewer(), evalAllReviewPass(), ctx)
	pro := evalItemOf(t, rec2, "PRO-02")
	if pro.Verdict != ADEvaluationFail {
		t.Fatalf("追溯边指向不存在对象应判 PRO-02 fail：%+v", pro)
	}
	if len(pro.Objects) == 0 || !strings.HasPrefix(pro.Objects[0], "traceLinks[0]") {
		t.Fatalf("没有 ID 的追溯边要给定位：%+v", pro.Objects)
	}
}

// TestADEvaluationObjectPathsConvergeToLongestObject 守「路径收敛停在最长存在的对象前缀」
// （Gitee #IL48ZS T11 第二轮复核）。
//
// 上一轮按「块名[下标]」的形状一路收到尾，`decisions[0].affects[0]` 这类字符串数组
// 下标也被当成对象段，结果返回字段下标本身而不是负责的对象，与
// docs/ad-evaluation.md「问题对象怎么取」说的不一致。这里钉住三条路径的结果：
//   - decisions[0].affects[0] → ADR-001（affects 不是对象）；
//   - tables[0].columns[1].name → COL-002（列是对象）；
//   - apis[0].providerPbcId → API-001（标量字段不是对象）。
func TestADEvaluationObjectPathsConvergeToLongestObject(t *testing.T) {
	c := evalClean()
	cases := []struct {
		path string
		want string
	}{
		{"decisions[0].affects[0]", "ADR-001"},
		{"decisions[1].requirementIds[0]", "ADR-002"},
		{"tables[0].columns[1].name", "COL-002"},
		{"apis[0].providerPbcId", "API-001"},
		{"aggregates[0].commands[0]", "CMD-001"},
	}
	for _, tc := range cases {
		if got := pathObjectLocator(&c, tc.path); got != tc.want {
			t.Fatalf("路径 %s 应收敛到 %s，实际 %q", tc.path, tc.want, got)
		}
	}
	// 整条链上一个对象都不存在时退回连续对象形状段：不返回空。
	if got := pathObjectLocator(&c, "atWaivers[1].reason"); got != "atWaivers[1]" {
		t.Fatalf("没有对象可收敛时退回定位，实际 %q", got)
	}
}

// hasString 判切片里有没有某个值。
func hasString(in []string, want string) bool {
	for _, s := range in {
		if s == want {
			return true
		}
	}
	return false
}

// TestADEvaluationNumbersAreLedgerReversible 守「评测记录里的每个浮点数都能原样读回」。
//
// Gitee #IL48ZS P10-b：权重是「维度权重 / 有效项数」除出来的（10/3 = 3.3333333333333335），
// 账本背后的状态组件按 6 位小数重编码浮点数，全精度值读回会变，哈希链随即判成篡改，
// 整本单元账读不出来。构造时量化到 6 位小数之后，写入值与读回值逐位相同。
func TestADEvaluationNumbersAreLedgerReversible(t *testing.T) {
	// 与 internal/store 的自检同一个判据：量化后必须是不动点。
	reversible := func(v float64) bool {
		return math.Round(v*EvaluationPrecision)/EvaluationPrecision == v
	}
	rec := BuildADEvaluation("x", evalClean(), evalBindingOf(evalClean()), evalReviewer(),
		evalAllReviewPass(), ADEvaluationContext{RegistryKnown: true})
	values := map[string]float64{}
	for i, it := range rec.Items {
		values[fmt.Sprintf("items[%d].weight", i)] = it.Weight
		values[fmt.Sprintf("items[%d].score", i)] = it.Score
	}
	for i, d := range rec.Dimensions {
		values[fmt.Sprintf("dimensions[%d].weight", i)] = d.Weight
		values[fmt.Sprintf("dimensions[%d].score", i)] = d.Score
	}
	values["total"] = rec.Total
	values["totalRaw"] = rec.TotalRaw
	for path, v := range values {
		if !reversible(v) {
			t.Fatalf("%s=%v 在账本上不可逆（读回会变），必须在构造时量化到 6 位小数", path, v)
		}
	}
	// 量化不改变判定口径：展示值仍是 TotalRaw 的两位小数，通过结论照旧。
	if !rec.Passed {
		t.Fatalf("干净契约 + 全部判断应通过：%v", rec.Reasons)
	}
	if rec.Total != math.Round(rec.TotalRaw*100)/100 {
		t.Fatalf("展示值应是 TotalRaw 的两位小数：total=%v totalRaw=%v", rec.Total, rec.TotalRaw)
	}
	// 各项得分相加与总分一致（量化发生在加总之后，不改变合计口径）。
	sum := 0.0
	for _, d := range rec.Dimensions {
		sum += d.Score
	}
	if math.Abs(sum-rec.TotalRaw) > 1e-5 {
		t.Fatalf("维度得分合计应与 TotalRaw 一致：sum=%v totalRaw=%v", sum, rec.TotalRaw)
	}
}

// TestADEvaluationQuantizeMatchesStore 钉住领域层与 store 的量化算法一致。
//
// 两处各留一份实现（领域层不依赖 store），但它们必须是同一个算法：
// 这边算出 6 位小数，那边自检按同一个口径放行，中间不能有缝隙。
func TestADEvaluationQuantizeMatchesStore(t *testing.T) {
	for _, v := range []float64{
		10.0 / 3.0, 10.0 / 6.0, 20.0 / 3.0, 97.66666666666667,
		0.30000000000000004, 1234.5678901234, -0.0, 0, 1, 99.999999499,
	} {
		q := ledgerPrecision(v)
		if got := float64(math.Round(q*EvaluationPrecision)) / EvaluationPrecision; got != q {
			t.Fatalf("%v 量化后应是 6 位小数的不动点：q=%v 再量化=%v", v, q, got)
		}
		if math.Abs(q-v) > 1e-6 && math.Abs(v) < 1e15 {
			t.Fatalf("%v 量化后偏离超过 1e-6：%v", v, q)
		}
	}
}
