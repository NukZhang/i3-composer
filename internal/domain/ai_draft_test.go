package domain

import (
	"strings"
	"testing"
)

// 单元级 AI 生成草稿的纯判断（Gitee #IL2RJF）：
//   - 质量阈值是具体数字，不达标的理由要能直接显示；
//   - 「过期」只看 DF 与上游现状，读时算，不产生任何事实。

func TestAIDraftProblemsRejectsEmptyAndRefusal(t *testing.T) {
	if p := AIDraftProblems("   \n", PRD); len(p) == 0 || !strings.Contains(p[0], "输出为空") {
		t.Fatalf("空输出必须被拒：%v", p)
	}
	for _, head := range []string{"抱歉，我无法生成这份文档。", "无法生成 PRD。", "对不起，缺少足够信息。", "I'm sorry, I cannot do that."} {
		body := head + "\n\n## 1. 范围\n内容\n## 2. 流程\n内容\n## 3. 规则\n内容\n" + strings.Repeat("正", 400)
		p := AIDraftProblems(body, PRD)
		if len(p) == 0 || !strings.Contains(strings.Join(p, "；"), "拒答") {
			t.Fatalf("拒答开头必须被识别（%q）：%v", head, p)
		}
	}
	// 正文中间出现「抱歉」是正常行文，不能因为一句话判整篇拒答。
	okBody := "## 1. 范围\n" + strings.Repeat("正", 200) + "\n## 2. 流程\n" + strings.Repeat("正", 200) +
		"\n## 3. 规则\n错误文案写「抱歉，系统繁忙」\n" + strings.Repeat("正", 200)
	if p := AIDraftProblems(okBody, PRD); len(p) > 0 {
		t.Fatalf("正文中间出现「抱歉」不应判成拒答：%v", p)
	}
}

func TestAIDraftProblemsThresholds(t *testing.T) {
	// 阈值写死在常量里，这里钉住具体数字，防止有人悄悄调低。
	if AIDraftMinHeadings != 3 || AIDraftMinBodyRunes != 300 || AIDraftMinAChecks != 1 || AIDraftMinContracts != 1 {
		t.Fatalf("阈值被改动：headings=%d body=%d ac=%d contracts=%d",
			AIDraftMinHeadings, AIDraftMinBodyRunes, AIDraftMinAChecks, AIDraftMinContracts)
	}
	// 标题够、正文不够：只报正文。
	short := "## 1\n" + strings.Repeat("短", 50) + "\n## 2\n内容\n## 3\n内容\n"
	if p := AIDraftProblems(short, PRD); len(p) != 1 || !strings.Contains(p[0], "正文只有") {
		t.Fatalf("应只报正文量不足：%v", p)
	}
	// 只写了两个标题。
	body := "## 1\n" + strings.Repeat("正", 350) + "\n## 2\n" + strings.Repeat("正", 50)
	if p := AIDraftProblems(body, PRD); len(p) != 1 || !strings.Contains(p[0], "二级标题") {
		t.Fatalf("应只报标题数不足：%v", p)
	}
	// 占位话术。
	placeholder := "## 1\n" + strings.Repeat("正", 200) + "\n## 2\n此处省略\n## 3\n" + strings.Repeat("正", 200)
	if p := AIDraftProblems(placeholder, PRD); len(p) == 0 || !strings.Contains(p[0], "占位") {
		t.Fatalf("占位话术必须被拒：%v", p)
	}
	// TODO 按整词认：正文里的 Todos 不算占位。
	word := "## 1\n" + strings.Repeat("正", 200) + "\n## 2\nTodos 是接口名\n## 3\n" + strings.Repeat("正", 200)
	if p := AIDraftProblems(word, PRD); len(p) > 0 {
		t.Fatalf("Todos 不应被当成占位：%v", p)
	}
}

func TestAIDraftProblemsATNeedsChecks(t *testing.T) {
	body := "## 1. 范围\n" + strings.Repeat("正", 200) + "\n## 2. 用例\n" + strings.Repeat("正", 200) + "\n## 3. 边界\n" + strings.Repeat("正", 100)
	if p := AIDraftProblems(body, AT); len(p) != 1 || !strings.Contains(p[0], "AT-/AC-") {
		t.Fatalf("AT 抽不出用例必须被拒：%v", p)
	}
	good := body + "\n### AT-01 查询账单\n- Given 已登录\n- When 进入账单页\n- Then 看到金额\n"
	if p := AIDraftProblems(good, AT); len(p) > 0 {
		t.Fatalf("带 AT-01 的正文应通过：%v", p)
	}
}

func TestAIDraftProblemsADNeedsContracts(t *testing.T) {
	body := "## 1. 背景\n" + strings.Repeat("正", 200) + "\n## 2. 设计\n" + strings.Repeat("正", 200) + "\n## 3. 边界\n" + strings.Repeat("正", 100)
	if p := AIDraftProblems(body, AD); len(p) != 1 || !strings.Contains(p[0], "组件 / 接口 / 事件 / 数据模型") {
		t.Fatalf("AD 抽不出契约必须被拒：%v", p)
	}
	good := body + "\n## 组件设计\n\n| 名称 | 类型 | 职责 | 端口 |\n| --- | --- | --- | --- |\n| fee-web | 前端 | 账单页 | 0 |\n"
	if p := AIDraftProblems(good, AD); len(p) > 0 {
		t.Fatalf("带组件表的 AD 应通过：%v", p)
	}
}

func TestUnwrapMarkdownFence(t *testing.T) {
	wrapped := "```markdown\n## 1. 范围\n正文\n```"
	if got := UnwrapMarkdownFence(wrapped); got != "## 1. 范围\n正文" {
		t.Fatalf("外层围栏应剥掉：%q", got)
	}
	// 正文内部有代码块：不是「整篇被包住」，原样返回。
	inner := "## 1. 范围\n```go\nfunc main(){}\n```\n结尾"
	if got := UnwrapMarkdownFence(inner); got != inner {
		t.Fatalf("内部代码块不应被当成外层围栏：%q", got)
	}
}

func TestStaleAIInputs(t *testing.T) {
	df := []Ref{{T: BRDRef, V: "v0.3"}, {T: PRD, V: "1.0.2"}}
	// 上游都没变：不过期。
	if got := StaleAIInputs(df, func(a Artifact) (string, bool) {
		return map[Artifact]string{BRDRef: "v0.3", PRD: "1.0.2"}[a], true
	}); len(got) != 0 {
		t.Fatalf("同版本不应过期：%+v", got)
	}
	// BRD 出了新的确认版：过期，并说清当前是哪一版。
	got := StaleAIInputs(df, func(a Artifact) (string, bool) {
		return map[Artifact]string{BRDRef: "v0.4", PRD: "1.0.2"}[a], true
	})
	if len(got) != 1 || got[0].T != BRDRef || got[0].V != "v0.3" || got[0].Current != "v0.4" {
		t.Fatalf("BRD 换版应判过期：%+v", got)
	}
	// 上游现在一个确认版都没有：也是过期，Current 留空（页面说「当前（没有已确认版本）」）。
	got = StaleAIInputs(df, func(a Artifact) (string, bool) { return "", false })
	if len(got) != 2 || got[0].Current != "" {
		t.Fatalf("没有可用上游应判过期：%+v", got)
	}
}
