package domain

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// BRD 业务事实抽取（Gitee #IL48ZS T2）。
//
// 这一组盯五件事：
//   - 稳定：同一份输入两次解析，序列化后逐字节相同，ID 逐字相同；
//   - 可定位：每条 source_fact 的章节与行号区间都指得到原文，删掉校验会红；
//   - 不造：空材料、空章节、缺角色、冲突都产出可预期的空结果 + 问题，不补事实；
//   - 干净：HTML、表格、嵌套列表、长行、CRLF、BOM 都不把符号带进正文；
//   - 接得上：产出填进 ADContract 后走 T1 的 ValidateADDesignModel 没有阻断。

const brdSample = `# 园区供热改造 · 业务需求说明书

## 1. 业务背景

园区现有 12 栋楼采用燃气锅炉供热，冬季投诉集中在早晚两个时段。

## 2. 参与方

- 运行主管：负责换热站运行与验收
- 承包商：负责施工与提交完工申请
- 平台管理员：维护账号与权限

## 3. 业务场景

### 3.1 提交完工申请

承包商提交完工申请，运行主管验收。验收通过后系统生成结算单。

### 3.2 查看供热曲线

运行主管查看当日供热曲线，异常时派发工单。

## 4. 业务规则

- 完工申请被驳回后，承包商可再次提交，同一申请最多驳回三次。
- 供暖季（11 月 15 日至次年 3 月 15 日）不得停炉检修。

## 5. 业务需求

- REQ 级：换热站每 5 分钟上报一次供回水温度。
- 支持按楼栋查询历史供热曲线，保留 3 年。
- 系统应支持异常告警推送至运行主管的手机。

## 6. 待确认

- 结算周期是按月还是按供暖季？
`

// TestParseBRDFactsStableAcrossRuns 是硬规则一：同一份 BRD 重复解析得到同一组 ID。
func TestParseBRDFactsStableAcrossRuns(t *testing.T) {
	a, issuesA := ParseBRDFacts(brdSample, BRDParseOptions{File: "brd.md"})
	b, issuesB := ParseBRDFacts(brdSample, BRDParseOptions{File: "brd.md"})
	ja, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	jb, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if string(ja) != string(jb) {
		t.Fatalf("同一输入两次解析结果不同：\n%s\n%s", ja, jb)
	}
	x, _ := json.Marshal(issuesA)
	y, _ := json.Marshal(issuesB)
	if string(x) != string(y) {
		t.Fatalf("同一输入两次诊断不同：\n%s\n%s", x, y)
	}

	// ID 必须按出现顺序从 001 起、连续、不重复。
	for _, ids := range [][]string{
		reqIDs(a.Requirements), actorIDs(a.Actors), scnIDs(a.Scenarios),
		ruleIDs(a.BusinessRules), oqIDs(a.OpenQuestions),
	} {
		for i, id := range ids {
			if want := adIDForTest(i + 1); !strings.HasSuffix(id, want) {
				t.Fatalf("第 %d 个 ID 是 %q，期望序号 %s（按出现顺序、从 001 起）", i+1, id, want)
			}
		}
	}
}

// adIDForTest 给出某个序号的 ID 后缀（三位补零），与 ADStableID 的规则一致。
func adIDForTest(seq int) string { return fmt.Sprintf("-%03d", seq) }

func reqIDs(xs []ADRequirement) []string {
	out := []string{}
	for _, x := range xs {
		out = append(out, x.ID)
	}
	return out
}
func actorIDs(xs []ADActor) []string {
	out := []string{}
	for _, x := range xs {
		out = append(out, x.ID)
	}
	return out
}
func scnIDs(xs []ADScenario) []string {
	out := []string{}
	for _, x := range xs {
		out = append(out, x.ID)
	}
	return out
}
func ruleIDs(xs []ADBusinessRule) []string {
	out := []string{}
	for _, x := range xs {
		out = append(out, x.ID)
	}
	return out
}
func oqIDs(xs []ADOpenQuestion) []string {
	out := []string{}
	for _, x := range xs {
		out = append(out, x.ID)
	}
	return out
}

// TestParseBRDFactsExtractsBusinessFacts 是正例：章节分类、来源定位、角色与实体分开。
func TestParseBRDFactsExtractsBusinessFacts(t *testing.T) {
	facts, issues := ParseBRDFacts(brdSample, BRDParseOptions{File: "brd.md"})

	if len(facts.Requirements) != 3 {
		t.Fatalf("需求章节 3 条应抽成 3 条需求，实得 %d：%+v", len(facts.Requirements), facts.Requirements)
	}
	if len(facts.Actors) != 3 {
		t.Fatalf("参与方 3 条应抽成 3 个角色，实得 %d：%+v", len(facts.Actors), facts.Actors)
	}
	if len(facts.Scenarios) == 0 {
		t.Fatalf("场景章节应抽出场景：%+v", facts.Scenarios)
	}
	if len(facts.BusinessRules) != 2 {
		t.Fatalf("业务规则 2 条应抽出 2 条规则，实得 %d：%+v", len(facts.BusinessRules), facts.BusinessRules)
	}
	if len(facts.OpenQuestions) == 0 {
		t.Fatal("材料里「结算周期」未定，应产出待确认问题")
	}

	// 来源：文件、章节、行号区间、引文齐全，且引文确实在起始行。
	for _, r := range facts.Requirements {
		if r.Source == nil {
			t.Fatalf("%s 缺来源", r.ID)
		}
		if r.Source.File != "brd.md" {
			t.Fatalf("%s 来源文件没带上：%+v", r.ID, r.Source)
		}
		if r.Source.Section != "5. 业务需求" {
			t.Fatalf("%s 来源章节应为「5. 业务需求」，实为 %q", r.ID, r.Source.Section)
		}
		if r.Source.LineStart < 1 || r.Source.LineEnd < r.Source.LineStart {
			t.Fatalf("%s 来源行号区间非法：%+v", r.ID, r.Source)
		}
		if r.Provenance != ADProvenanceSourceFact {
			t.Fatalf("%s 应标 source_fact，实为 %q", r.ID, r.Provenance)
		}
	}

	// 角色与实体分开：「订单」「设备」这类实体词不该当角色。
	for _, a := range facts.Actors {
		if brdLooksLikeEntity(a.Name) {
			t.Fatalf("业务实体被当成了角色：%q", a.Name)
		}
	}
	names := map[string]bool{}
	for _, a := range facts.Actors {
		names[a.Name] = true
	}
	for _, want := range []string{"运行主管", "承包商", "平台管理员"} {
		if !names[want] {
			t.Fatalf("角色 %s 没识别出来：%v", want, names)
		}
	}

	// 场景要回指角色：提交完工申请由承包商发起，验收是运行主管。
	for _, s := range facts.Scenarios {
		if strings.Contains(s.Name, "提交完工申请") && len(s.ActorIDs) == 0 {
			t.Fatalf("场景「%s」应回指到已登记的参与者：%+v", s.Name, s)
		}
	}

	// 脱敏提示：这份样例有手机号。
	if len(facts.Stats.Redaction) != 0 {
		t.Fatalf("样例里的手机号说法「手机」不是号码，不该触发脱敏：%+v", facts.Stats.Redaction)
	}
	for _, i := range issues {
		if i.Code == CodeBRDActorUnresolved {
			t.Fatalf("样例里的动作句执行者都登记了，不该报 ACTOR_UNRESOLVED：%+v", i)
		}
	}
}

// TestParseBRDFactsTitleOnly 是「只有标题、没有正文」：不崩、不造、说清楚。
func TestParseBRDFactsTitleOnly(t *testing.T) {
	facts, issues := ParseBRDFacts("# 只有标题的 BRD\n", BRDParseOptions{})
	if len(facts.Requirements) != 0 || len(facts.Actors) != 0 || len(facts.Scenarios) != 0 {
		t.Fatalf("只有标题时不该产出任何事实：%+v", facts)
	}
	if len(facts.OpenQuestions) == 0 {
		t.Fatal("没有需求时应产出待确认问题")
	}
	if !hasIssue(issues, CodeBRDNoRequirements) {
		t.Fatalf("应报告「没有可识别的需求」：%+v", issues)
	}
	if hasIssue(issues, CodeBRDSourceNotFound) {
		t.Fatalf("空材料不该报来源不存在：%+v", issues)
	}
}

// TestParseBRDFactsEmptyDocument 是空字符串：与只有标题同样可预期。
func TestParseBRDFactsEmptyDocument(t *testing.T) {
	facts, issues := ParseBRDFacts("", BRDParseOptions{})
	if len(facts.Requirements) != 0 {
		t.Fatalf("空文档不该产出需求：%+v", facts.Requirements)
	}
	if !hasIssue(issues, CodeBRDNoRequirements) {
		t.Fatalf("空文档应说明没有可识别的需求：%+v", issues)
	}
}

// TestParseBRDFactsEmptySection 是「章节标题在、内容空」：不产出需求，指认空章节。
func TestParseBRDFactsEmptySection(t *testing.T) {
	md := "# BRD\n\n## 3. 业务需求\n\n## 4. 业务规则\n\n- 同一申请最多驳回三次。\n"
	facts, issues := ParseBRDFacts(md, BRDParseOptions{})
	if len(facts.Requirements) != 0 {
		t.Fatalf("空的需求章节不该产出需求：%+v", facts.Requirements)
	}
	if len(facts.BusinessRules) != 1 {
		t.Fatalf("非空章节仍要正常抽取：%+v", facts.BusinessRules)
	}
	if !hasIssue(issues, CodeBRDEmptySection) {
		t.Fatalf("应指出空章节：%+v", issues)
	}
	for _, i := range issues {
		if i.Code == CodeBRDEmptySection && !strings.Contains(i.Text, "3. 业务需求") {
			t.Fatalf("空章节诊断要点名是哪一节：%+v", i)
		}
	}
}

// TestParseBRDFactsConflictKeepsBoth 是「同一需求两处、措辞冲突」：两条都留 + 待确认。
func TestParseBRDFactsConflictKeepsBoth(t *testing.T) {
	md := `# BRD

## 2. 业务需求

- 同一申请最多驳回三次，超过后由承包商重新提交。

## 6. 业务需求（补充）

- 同一申请最多驳回三次，超过后直接关闭申请。
`
	facts, issues := ParseBRDFacts(md, BRDParseOptions{})
	if len(facts.Requirements) < 2 {
		t.Fatalf("冲突的两处都要保留：%+v", facts.Requirements)
	}
	if !hasIssue(issues, CodeBRDRequirementConflict) {
		t.Fatalf("措辞冲突应报出来：%+v", issues)
	}
	found := false
	for _, q := range facts.OpenQuestions {
		if q.Provenance == ADProvenanceOpenQuestion && len(q.Refs) >= 2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("冲突应产出一条指向两者的待确认问题：%+v", facts.OpenQuestions)
	}
}

// TestParseBRDFactsAcceptanceWithoutActor 是「提到需验收但没写谁验收」：只提待确认，不猜角色。
func TestParseBRDFactsAcceptanceWithoutActor(t *testing.T) {
	md := `# BRD

## 2. 参与方

- 承包商：负责施工

## 4. 业务需求

- 完工后需验收，通过后进入结算。
`
	facts, issues := ParseBRDFacts(md, BRDParseOptions{})
	if !hasIssue(issues, CodeBRDAcceptanceActorMissing) {
		t.Fatalf("没写谁验收应报待确认：%+v", issues)
	}
	for _, a := range facts.Actors {
		if strings.Contains(a.Name, "验收") || strings.Contains(a.Name, "主管") {
			t.Fatalf("不能猜一个验收角色出来：%+v", facts.Actors)
		}
	}
	ok := false
	for _, q := range facts.OpenQuestions {
		if strings.Contains(q.Question, "验收") {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("应产出「谁有验收权」的待确认问题：%+v", facts.OpenQuestions)
	}
}

// TestParseBRDFactsCleanMarkup 是 HTML/表格/嵌套列表/长行：正文干净、标题不带符号。
func TestParseBRDFactsCleanMarkup(t *testing.T) {
	md := "# BRD\n\n## 3. 业务需求\n\n" +
		"| 编号 | 需求 | 优先级 |\n|---|---|---|\n| R1 | 支持<b>批量</b>生成账单 | 高 |\n\n" +
		"- 支持按账期生成账单\n  - 账期可配置（月/季）\n  - 账单生成后 <br> 通知业主\n" +
		"- 见[计费说明](https://example.com/a_b)与**加粗**要求\n" +
		"- " + strings.Repeat("超长行内容", 200) + "\n"
	facts, issues := ParseBRDFacts(md, BRDParseOptions{})
	if hasIssue(issues, CodeBRDNoRequirements) {
		t.Fatalf("这份材料有需求，不该报没有需求：%+v", issues)
	}
	for _, r := range facts.Requirements {
		if strings.ContainsAny(r.Title, "|*#`") {
			t.Fatalf("标题带进了 Markdown 符号：%q", r.Title)
		}
		if strings.Contains(r.Text, "<") || strings.Contains(r.Text, "**") ||
			strings.Contains(r.Text, "](http") {
			t.Fatalf("正文没清洗干净：%q", r.Text)
		}
	}
	// 嵌套列表并进上一条，不单独成需求。
	joined := ""
	for _, r := range facts.Requirements {
		joined += r.Text + "\n"
	}
	if !strings.Contains(joined, "账期可配置") {
		t.Fatalf("嵌套列表应并进上一条需求：%q", joined)
	}
	// 表格行应带上表头语义，且不带竖线。
	foundTable := false
	for _, r := range facts.Requirements {
		if strings.Contains(r.Text, "批量") && strings.Contains(r.Text, "：") {
			foundTable = true
		}
		if strings.Contains(r.Text, "|") {
			t.Fatalf("表格竖线不该进正文：%q", r.Text)
		}
	}
	if !foundTable {
		t.Fatalf("表格数据行应抽成一条需求并保留表头：%+v", facts.Requirements)
	}
}

// TestParseBRDFactsCRLFAndBOM 是换行与 BOM：标题仍按 1 级识别，正文不带 \r。
func TestParseBRDFactsCRLFAndBOM(t *testing.T) {
	md := "\ufeff# BRD\r\n\r\n## 1. 业务需求\r\n\r\n- 支持按楼栋查询供热曲线。\r\n"
	facts, issues := ParseBRDFacts(md, BRDParseOptions{})
	if len(facts.Requirements) != 1 {
		t.Fatalf("CRLF + BOM 的材料应正常抽出 1 条需求：%+v（issues: %+v）", facts.Requirements, issues)
	}
	r := facts.Requirements[0]
	if strings.Contains(r.Text, "\r") || strings.Contains(r.Title, "\r") {
		t.Fatalf("正文里残留 \\r：%q", r.Text)
	}
	if strings.Contains(r.Text, "\ufeff") {
		t.Fatalf("正文里残留 BOM：%q", r.Text)
	}
	if r.Source.Section != "1. 业务需求" {
		t.Fatalf("章节标题应去掉 \\r 与 BOM，实为 %q", r.Source.Section)
	}
}

// TestValidateBRDSourcesCatchesDanglingSource 是硬规则二：来源指不到就阻断。
func TestValidateBRDSourcesCatchesDanglingSource(t *testing.T) {
	md := "# BRD\n\n## 2. 业务需求\n\n- 支持批量生成账单。\n"
	facts, _ := ParseBRDFacts(md, BRDParseOptions{})
	if got := BlockingDesignIssues(ValidateBRDSources(md, facts)); len(got) != 0 {
		t.Fatalf("解析器自己产出的来源必须全部可定位：%+v", got)
	}

	cases := []struct {
		name string
		mut  func(*BRDFacts)
	}{
		{"章节不存在", func(f *BRDFacts) { f.Requirements[0].Source.Section = "9. 不存在的章节" }},
		{"行号越界", func(f *BRDFacts) { f.Requirements[0].Source.LineStart = 99; f.Requirements[0].Source.LineEnd = 100 }},
		{"区间反转", func(f *BRDFacts) { f.Requirements[0].Source.LineStart = 5; f.Requirements[0].Source.LineEnd = 4 }},
		{"引文对不上", func(f *BRDFacts) { f.Requirements[0].Source.Quote = "这句话原文里没有" }},
		{"来源整个缺失", func(f *BRDFacts) { f.Requirements[0].Source = nil }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bad := facts
			bad.Requirements = append([]ADRequirement(nil), facts.Requirements...)
			src := *facts.Requirements[0].Source
			bad.Requirements[0].Source = &src
			c.mut(&bad)
			issues := ValidateBRDSources(md, bad)
			if !hasIssue(issues, CodeBRDSourceNotFound) {
				t.Fatalf("%s 应判 BRD_SOURCE_NOT_FOUND：%+v", c.name, issues)
			}
			if len(BlockingDesignIssues(issues)) == 0 {
				t.Fatalf("%s 必须是 block：%+v", c.name, issues)
			}
		})
	}
}

// TestParseBRDFactsActorUnresolved 是角色完整性：动作句里的执行者没登记就报。
func TestParseBRDFactsActorUnresolved(t *testing.T) {
	md := `# BRD

## 2. 参与方

- 承包商：负责施工
- 运行主管：负责验收

## 3. 业务场景

### 3.1 完工验收

承包商提交完工申请，运行主管验收，监理签署确认。
`
	facts, issues := ParseBRDFacts(md, BRDParseOptions{})
	if !hasIssue(issues, CodeBRDActorUnresolved) {
		t.Fatalf("「监理」没在角色章节登记，应报 ACTOR_UNRESOLVED：%+v（actors=%+v）", issues, facts.Actors)
	}
	for _, i := range issues {
		if i.Code == CodeBRDActorUnresolved && strings.Contains(i.Text, "运行主管") {
			t.Fatalf("运行主管已登记，不该被报：%+v", i)
		}
	}
}

// TestBRDActorMentionsPatterns 把文档里「覆盖/不覆盖」的句式清单钉成断言。
//
// 这张表与 docs/brd-fact-extraction.md §3.1 一一对应：文档说覆盖的句式必须命中，
// 文档说没覆盖的必须老实不命中（不报一个错角色出来）。
func TestBRDActorMentionsPatterns(t *testing.T) {
	covered := map[string][]string{
		"承包商提交完工申请":        {"承包商"},
		"承包商提交完工申请，运行主管验收": {"承包商", "运行主管"},
		"完工后由运行主管验收":       {"运行主管"},
		"换热站运行主管查看曲线":      {"换热站运行主管"},
		"平台管理员维护账号":        {"平台管理员"},
		"监理签署确认":           {"监理"},
	}
	for text, want := range covered {
		got := brdActorMentions(text)
		if len(got) != len(want) {
			t.Fatalf("%q 应命中 %v，实得 %v", text, want, got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%q 应命中 %v，实得 %v", text, want, got)
			}
		}
	}
	notCovered := []string{
		"承包商重新提交申请",   // 主语与动作之间插了副词
		"其提交申请",       // 代词主语
		"张三提交申请",      // 人名不在词表里
		"由系统自动审核",     // 系统行为不是人的动作
		"完工申请被运行主管驳回", // 被动句
		"采购申请需审批",     // 「申请」是名词，「采购」不是动词句主语
		"订单生成结算单",     // 业务实体 + 系统动作
	}
	for _, text := range notCovered {
		if got := brdActorMentions(text); len(got) != 0 {
			t.Fatalf("%q 不在覆盖范围，不该命中任何角色，实得 %v", text, got)
		}
	}
}

// TestParseBRDFactsEntityIsNotActor 是反例：业务实体当主语时不报未登记角色。
func TestParseBRDFactsEntityIsNotActor(t *testing.T) {
	md := `# BRD

## 2. 参与方

- 运行主管：负责换热站运行

## 3. 业务场景

### 3.1 查看曲线

运行主管查看供热曲线。设备上报温度数据，订单生成结算单。
`
	_, issues := ParseBRDFacts(md, BRDParseOptions{})
	for _, i := range issues {
		if i.Code == CodeBRDActorUnresolved {
			t.Fatalf("「设备」「订单」是业务实体，不该报未登记角色：%+v", i)
		}
	}
}

// TestParseBRDFactsRedactsSensitive 是敏感信息最小化：完整形式的号码被遮住并留提示。
func TestParseBRDFactsRedactsSensitive(t *testing.T) {
	md := `# BRD

## 4. 业务需求

- 业主手机号 13812345678 需在账单里可见后四位。
- 联系邮箱 zhangsan@example.com 仅用于通知。
- 银行卡 6222021234567890123 不得在页面展示。
`
	facts, issues := ParseBRDFacts(md, BRDParseOptions{})
	if len(facts.Requirements) != 3 {
		t.Fatalf("应抽出 3 条需求：%+v", facts.Requirements)
	}
	all := ""
	for _, r := range facts.Requirements {
		all += r.Text + "\n"
	}
	for _, raw := range []string{"13812345678", "zhangsan@example.com", "6222021234567890123"} {
		if strings.Contains(all, raw) {
			t.Fatalf("敏感原文没被脱敏：%q\n%s", raw, all)
		}
	}
	if !strings.Contains(all, "138****5678") {
		t.Fatalf("手机号应保留结构（138****5678）：%s", all)
	}
	if !hasIssue(issues, CodeBRDSensitiveRedacted) {
		t.Fatalf("脱敏后应留一条 warn 说明：%+v", issues)
	}
	// 计数里只有类别与条数，不能存脱敏前的值。
	js, _ := json.Marshal(facts.Stats.Redaction)
	if strings.Contains(string(js), "13812345678") {
		t.Fatalf("脱敏报告里不该出现原值：%s", js)
	}

	// 关掉脱敏时原文保留：这是显式选择，默认不开。
	raw, _ := ParseBRDFacts(md, BRDParseOptions{KeepSensitivePatterns: true})
	joined := ""
	for _, r := range raw.Requirements {
		joined += r.Text
	}
	if !strings.Contains(joined, "13812345678") {
		t.Fatal("KeepSensitivePatterns=true 时应保留原文")
	}
}

// TestParseBRDFactsRedactionKeepsSourceQuoteConsistent 是脱敏与来源的一致性：
// Source.Quote 也走脱敏，否则引文会把原文的号码带出来。
func TestParseBRDFactsRedactionKeepsSourceQuoteConsistent(t *testing.T) {
	md := "# BRD\n\n## 4. 业务需求\n\n- 业主张三手机 13812345678 可接收通知。\n"
	facts, _ := ParseBRDFacts(md, BRDParseOptions{})
	if len(facts.Requirements) != 1 {
		t.Fatalf("应抽出 1 条需求：%+v", facts.Requirements)
	}
	if q := facts.Requirements[0].Source.Quote; strings.Contains(q, "13812345678") {
		t.Fatalf("来源引文没脱敏：%q", q)
	}
	// 校验用同一套脱敏规则比，所以引用仍然对得上原文。
	if got := BlockingDesignIssues(ValidateBRDSources(md, facts)); len(got) != 0 {
		t.Fatalf("脱敏后的引文仍应能对上原文：%+v", got)
	}
}

// TestBRDFactsADContractPassesDesignValidation 是与 P1 的接线：
// 产出填进 ADContract 后走 T1 校验没有阻断，且只填业务事实五块。
func TestBRDFactsADContractPassesDesignValidation(t *testing.T) {
	facts, _ := ParseBRDFacts(brdSample, BRDParseOptions{File: "brd.md"})
	c := BRDFactsADContract(facts)

	if EffectiveADSchemaVersion(c) != ADContractSchemaVersion {
		t.Fatalf("写了 v2 各块就该标 schemaVersion=2，实为 %d", c.SchemaVersion)
	}
	if len(c.Requirements) != len(facts.Requirements) || len(c.Actors) != len(facts.Actors) {
		t.Fatal("业务事实应原样进契约")
	}
	for name, n := range map[string]int{
		"pbcs": len(c.PBCs), "aggregates": len(c.Aggregates), "tables": len(c.Tables),
		"domains": len(c.Domains), "concepts": len(c.Concepts), "apiSpecs": len(c.APISpecs),
		"systemSequences": len(c.SystemSequences), "useCases": len(c.UseCases),
	} {
		if n != 0 {
			t.Fatalf("本阶段不该产出 %s（%d 条）", name, n)
		}
	}
	if got := BlockingDesignIssues(ValidateADDesignModel(c)); len(got) != 0 {
		t.Fatalf("BRD 事实填进契约后不该有阻断：%+v", got)
	}
	if got := ValidateBRDFactsDesign(facts); len(got) != 0 {
		t.Fatalf("解析器自己不该制造结构问题：%+v", got)
	}
}

// TestParseBRDFactsDeterministicJSON 是「两次运行序列化逐字节相同」的加强版：
// 去掉 File 选项时也一样（File 只影响来源字段，不影响 ID 分配）。
func TestParseBRDFactsDeterministicJSON(t *testing.T) {
	a, _ := ParseBRDFacts(brdSample, BRDParseOptions{})
	b, _ := ParseBRDFacts(brdSample, BRDParseOptions{})
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Fatalf("确定性破了：\n%s\n%s", ja, jb)
	}
	c := BRDFactsADContract(a)
	ja, _ = json.Marshal(c)
	jb, _ = json.Marshal(BRDFactsADContract(b))
	if string(ja) != string(jb) {
		t.Fatalf("接进契约后确定性破了：\n%s\n%s", ja, jb)
	}
}

// hasIssue 是这一组测试共用的诊断查找。
func hasIssue(issues []DesignIssue, code string) bool {
	for _, i := range issues {
		if i.Code == code {
			return true
		}
	}
	return false
}

// TestParseBRDFactsMedicalBRDAStage 盯住 IL4IIE P0：医美 BRD 的 A 阶段产出。
// §4「用户与业务角色」8 个角色；§5「用户业务旅程」10 个有序场景（带来源行），
// 旅程步骤不能被认成角色；不改词表、不硬编码医美行业词。
func TestParseBRDFactsMedicalBRDAStage(t *testing.T) {
	md, err := os.ReadFile("../../docs/proposals/2026-12-multi-agent/ad-workbench/brd.md")
	if err != nil {
		t.Fatalf("读医美 BRD 样例失败：%v", err)
	}
	facts, issues := ParseBRDFacts(string(md), BRDParseOptions{File: "v0.1"})
	if len(facts.Actors) != 8 {
		t.Fatalf("应识别 8 个业务角色，实得 %d：%+v", len(facts.Actors), facts.Actors)
	}
	wantActors := []string{"客户", "市场与内容人员", "售前管家", "门店人员",
		"会员与客服人员", "供应链与机构人员", "平台运营人员", "财务人员"}
	for i, want := range wantActors {
		if facts.Actors[i].Name != want {
			t.Fatalf("第 %d 个角色应为 %q，实为 %q", i+1, want, facts.Actors[i].Name)
		}
		if facts.Actors[i].Source == nil || facts.Actors[i].Source.Section != "4. 用户与业务角色" {
			t.Fatalf("角色 %s 来源应落在 §4：%+v", want, facts.Actors[i].Source)
		}
	}
	if len(facts.Scenarios) != 10 {
		t.Fatalf("应识别 10 个业务旅程场景，实得 %d：%+v", len(facts.Scenarios), facts.Scenarios)
	}
	wantScenarios := []string{"认知", "种草", "留资", "售前承接", "预约",
		"到店面诊", "履约治疗", "术后随访", "复购会员", "口碑裂变"}
	prevLine := 0
	for i, want := range wantScenarios {
		sc := facts.Scenarios[i]
		if sc.Name != want {
			t.Fatalf("第 %d 个场景名应为 %q，实为 %q", i+1, want, sc.Name)
		}
		if sc.Source == nil || sc.Source.Section != "5. 用户业务旅程" {
			t.Fatalf("场景 %s 来源章节应为 §5：%+v", want, sc.Source)
		}
		if sc.Source.LineStart <= prevLine || sc.Source.Quote == "" {
			t.Fatalf("场景 %s 来源行应递增且带引文：%+v（上一行 %d）", want, sc.Source, prevLine)
		}
		prevLine = sc.Source.LineStart
		if sc.Goal == "" || !strings.Contains(sc.Goal, want) {
			t.Fatalf("场景 %s 的 goal 应保留原文：%q", want, sc.Goal)
		}
	}
	// 旅程步骤不能出现在角色登记里（含任何一条都算误认）。
	for _, a := range facts.Actors {
		for _, w := range append(wantActors, wantScenarios...) {
			if a.Name == w && a.Name != "客户" {
				if a.Name == w && brdTestHasString(wantScenarios, w) {
					t.Fatalf("业务旅程步骤 %q 被误认成角色", a.Name)
				}
			}
		}
	}
	if got := BlockingDesignIssues(ValidateBRDSources(string(md), facts)); len(got) != 0 {
		t.Fatalf("A 阶段来源必须全部可定位：%+v", got)
	}
	for _, i := range issues {
		if i.Code == CodeBRDSourceNotFound && i.Severity == ADSeverityBlock {
			t.Fatalf("不该有来源阻断：%+v", i)
		}
	}
}

func brdTestHasString(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

// TestParseBRDFactsJourneySectionVariations：标题、编号与顺序变化都不能让旅程被认成角色。
func TestParseBRDFactsJourneySectionVariations(t *testing.T) {
	cases := []struct {
		name    string
		heading string
		items   []string
		want    []string
	}{
		{
			name:    "用户业务旅程+有序编号",
			heading: "## 5. 用户业务旅程",
			items:   []string{"1. 探访问询：留下需求。", "2. 方案确认：确认服务范围。", "3. 交付验收：完成交付。"},
			want:    []string{"探访问询", "方案确认", "交付验收"},
		},
		{
			name:    "标题改为业务步骤+中文顿号编号",
			heading: "## 步骤 用户流程",
			items:   []string{"1、提交申请：说明诉求。", "2、受理分派：确定负责人。", "3、结果反馈：通知申请人。"},
			want:    []string{"提交申请", "受理分派", "结果反馈"},
		},
		{
			name:    "中文括号编号与顺序变化",
			heading: "## 业务旅程",
			items:   []string{"（1）结果反馈：通知申请人。", "（2）提交申请：说明诉求。", "（3）受理分派：确定负责人。"},
			want:    []string{"结果反馈", "提交申请", "受理分派"},
		},
		{
			name:    "无编号列表",
			heading: "## 用户操作步骤",
			items:   []string{"- 登记：录入基础信息。", "- 审核：核验材料。", "- 归档：保存结果。"},
			want:    []string{"登记", "审核", "归档"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			md := "# 某行业系统 BRD\n\n## 4. 用户与业务角色\n\n- 经办人员：办理业务\n- 复核人员：复核业务\n\n" +
				tc.heading + "\n\n" + strings.Join(tc.items, "\n") + "\n"
			facts, _ := ParseBRDFacts(md, BRDParseOptions{})
			if len(facts.Actors) != 2 {
				t.Fatalf("只有角色章节的 2 条是角色，旅程步骤不能进 actors：%+v", facts.Actors)
			}
			if len(facts.Scenarios) != len(tc.want) {
				t.Fatalf("应有 %d 个场景，实得 %d：%+v", len(tc.want), len(facts.Scenarios), facts.Scenarios)
			}
			for i, name := range tc.want {
				if facts.Scenarios[i].Name != name {
					t.Fatalf("第 %d 个场景顺序/名称应为 %q，实为 %q", i+1, name, facts.Scenarios[i].Name)
				}
				if facts.Scenarios[i].Source == nil || facts.Scenarios[i].Source.LineStart == 0 {
					t.Fatalf("场景 %q 缺来源行：%+v", name, facts.Scenarios[i].Source)
				}
			}
		})
	}
}

// TestParseBRDFactsExternalSystemsSeparate：外部系统单列，不混进业务角色。
func TestParseBRDFactsExternalSystemsSeparate(t *testing.T) {
	md := `# 某配送平台 BRD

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
	facts, issues := ParseBRDFacts(md, BRDParseOptions{})
	if len(facts.Actors) != 1 || facts.Actors[0].Name != "站点调度员" {
		t.Fatalf("业务角色只来自角色章节：%+v", facts.Actors)
	}
	if len(facts.ExternalSystems) != 2 {
		t.Fatalf("外部系统应单列 2 条：%+v", facts.ExternalSystems)
	}
	if facts.ExternalSystems[0].Name != "支付网关" || facts.ExternalSystems[1].Name != "地图服务" {
		t.Fatalf("外部系统名应取冒号前主体：%+v", facts.ExternalSystems)
	}
	for _, ext := range facts.ExternalSystems {
		if ext.Kind != "system" {
			t.Fatalf("外部系统 Kind 应为 system：%+v", ext)
		}
	}
	if len(facts.Scenarios) != 2 {
		t.Fatalf("旅程应产出 2 个场景：%+v", facts.Scenarios)
	}
	contract := BRDFactsADContract(facts)
	seenSystem := false
	for _, a := range contract.Actors {
		if a.Name == "支付网关" && a.Kind == "system" {
			seenSystem = true
		}
	}
	if !seenSystem {
		t.Fatalf("进契约时外部系统应以 Kind=system 保留，并继续与业务角色区分：%+v", contract.Actors)
	}
	for _, i := range issues {
		if i.Code == CodeBRDSourceNotFound || i.Code == CodeBRDSectionUnknown {
			t.Fatalf("外部系统章节不该报未知或来源问题：%+v", i)
		}
	}
}

// TestParseBRDFactsAmbiguousRoleOpenQuestion：角色不确定时给待确认问题，不生造权限主体。
func TestParseBRDFactsAmbiguousRoleOpenQuestion(t *testing.T) {
	md := `# 某平台 BRD

## 2. 用户与角色

- 客户：提交申请
- 订单：提交订单
- 客户、运营：共同处理申请
- 这条说明很长而且没有给出明确的角色名称只是描述业务背景与协作方式

## 3. 业务需求

- 客户查看申请进度。
`
	facts, issues := ParseBRDFacts(md, BRDParseOptions{})
	if len(facts.Actors) != 1 || facts.Actors[0].Name != "客户" {
		t.Fatalf("只有「客户」是明确的单一角色，其余不确定条目不能生造成角色：%+v", facts.Actors)
	}
	if !hasIssue(issues, CodeBRDRoleAmbiguous) {
		t.Fatalf("角色不确定应报 BRD_ROLE_AMBIGUOUS：%+v", issues)
	}
	questions := strings.Join(oqTexts(facts), "\n")
	for _, want := range []string{"订单", "客户、运营", "这条说明"} {
		if !strings.Contains(questions, want) {
			t.Fatalf("待确认问题应点名不确定条目 %q：%s", want, questions)
		}
	}
}

func oqTexts(f BRDFacts) []string {
	out := make([]string, 0, len(f.OpenQuestions))
	for _, q := range f.OpenQuestions {
		out = append(out, q.Question)
	}
	return out
}
