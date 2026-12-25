package domain

import (
	"strings"
	"testing"
)

func TestPRDStandardTemplatePassesCheck(t *testing.T) {
	md := PRDStandardTemplateMarkdown("设备与物联域")
	if !strings.Contains(md, "# 设备与物联域 · 产品需求说明书（PRD）") {
		t.Fatalf("标准 PRD 模板未嵌入单元名称：%q", md[:min(len(md), 80)])
	}
	rep := AnalyzePRDTemplate(md, "device-prd.md")
	if !rep.Ready || !rep.Complete || len(rep.Issues) != 0 {
		t.Fatalf("标准 PRD 模板自身必须零告警通过：ready=%v complete=%v issues=%+v", rep.Ready, rep.Complete, rep.Issues)
	}
	if rep.Counts.H2Sections != 5 || rep.Counts.MatchedSection != 5 || !rep.HasAssertableGWT {
		t.Fatalf("标准 PRD 模板统计异常：%+v hasGWT=%v", rep.Counts, rep.HasAssertableGWT)
	}
}

func TestAnalyzePRDTemplateIssues(t *testing.T) {
	t.Run("scaffold placeholder blocks", func(t *testing.T) {
		md := "# PRD\n\n> " + ScaffoldNotice + "\n\n## 1. 业务目标与范围\n说明。"
		rep := AnalyzePRDTemplate(md, "bad.md")
		if rep.Ready || rep.Complete {
			t.Fatalf("含脚手架占位标识的 PRD 应 ready=false：%+v", rep)
		}
		if !hasIssueCode(rep.Issues, CodePRDScaffoldPlaceholder) {
			t.Fatalf("应报告 %s，实际 issues=%+v", CodePRDScaffoldPlaceholder, rep.Issues)
		}
	})

	t.Run("thin prd warns on sections, length, placeholder, acceptance", func(t *testing.T) {
		md := "# PRD\n\n## 1. 概述\n这里是待补充的简要说明，TODO 后续完善。"
		rep := AnalyzePRDTemplate(md, "")
		if !rep.Ready || rep.Complete {
			t.Fatalf("精简 PRD 应允许保存草稿(ready=true)但 complete=false：%+v", rep)
		}
		for _, code := range []string{
			CodePRDPlaceholderFound,
			CodePRDFewSections,
			CodePRDTooShort,
			CodePRDMissingRequiredSection,
			CodePRDNoAssertableAcceptance,
		} {
			if !hasIssueCode(rep.Issues, code) {
				t.Errorf("缺少诊断码 %s，实际 issues=%+v", code, rep.Issues)
			}
		}
	})
}

func TestATStandardTemplatePassesCheck(t *testing.T) {
	md := ATStandardTemplateMarkdown("设备与物联域")
	rep := AnalyzeATTemplate(md, "device-at.md")
	if !rep.Ready || !rep.Complete || len(rep.Issues) != 0 {
		t.Fatalf("标准 AT 模板自身必须零告警通过：ready=%v complete=%v issues=%+v", rep.Ready, rep.Complete, rep.Issues)
	}
	if rep.Format != ATFormatGWTParagraphs || rep.Counts.Checks != 4 || len(rep.CheckIDs) != 4 {
		t.Fatalf("标准 AT 模板统计异常：format=%q counts=%+v ids=%v", rep.Format, rep.Counts, rep.CheckIDs)
	}
}

func TestAnalyzeATTemplateMarkdownTablePasses(t *testing.T) {
	md := `# 设备域验收标准

## 1. 验收范围
覆盖设备台账增删改查、权限隔离与重复提交幂等保护，确保关键业务口径与运行态行为完全一致。测试账号与初始化环境基线已提前就绪，支持在沙箱与测试环境独立复现全部用例并形成可审计证据。

## 2. 验收用例
| 用例编号 | 测试场景 | 前置条件 | 操作步骤 | 预期结果 |
| --- | --- | --- | --- | --- |
| TC-DEV-01 | 新增设备台账 | 管理员已登录 | 填写设备编码与空间节点后提交 | 返回新建成功并生成唯一设备编号，列表中立即展示最新记录 |
| TC-DEV-02 | 重复提交幂等 | 已存在相同设备编码 | 再次使用相同编码提交创建 | 系统拦截重复创建并返回已存在提示，台账总数保持不变 |

## 3. 非功能与边界
跨租户查询必须严格返回无权访问并确保不泄露任何其他租户字段信息，接口查询延迟控制在两秒以内并记录完整审计日志供后续追查复核。
`
	rep := AnalyzeATTemplate(md, "table-at.md")
	if !rep.Ready || !rep.Complete || len(rep.Issues) != 0 {
		t.Fatalf("标准表格 AT 应零告警通过：ready=%v complete=%v issues=%+v", rep.Ready, rep.Complete, rep.Issues)
	}
	if rep.Format != ATFormatMarkdownTable || rep.Counts.Checks != 2 {
		t.Fatalf("应识别为表格格式且 2 条用例：format=%q counts=%+v", rep.Format, rep.Counts)
	}
}

func TestAnalyzeATTemplateDiagnosesThreeTraps(t *testing.T) {
	t.Run("duplicate id in GWT paragraphs", func(t *testing.T) {
		md := `## 1. 验收用例
### AT-01 首次创建
- Given：已登录
- When：提交单据
- Then：创建成功

### AT-01 重复编号用例
- Given：已登录
- When：再次提交
- Then：幂等拦截
`
		rep := AnalyzeATTemplate(md, "")
		if rep.Ready || rep.Counts.Checks != 0 {
			t.Fatalf("重复编号应被阻断且识别 0 条：%+v", rep)
		}
		if !hasIssueCode(rep.Issues, CodeATDuplicateID) {
			t.Fatalf("应精准报告 %s，实际 issues=%+v", CodeATDuplicateID, rep.Issues)
		}
	})

	t.Run("missing Then in GWT paragraph", func(t *testing.T) {
		md := `## 1. 验收用例
### AT-01 缺预期结果
- Given：已登录
- When：点击提交按钮
`
		rep := AnalyzeATTemplate(md, "")
		if rep.Ready || !hasIssueCode(rep.Issues, CodeATIncompleteGWT) {
			t.Fatalf("缺 Then 应精准报告 %s，实际 %+v", CodeATIncompleteGWT, rep)
		}
		if !strings.Contains(rep.Issues[0].Text, "Then") {
			t.Fatalf("诊断文案应点名缺少 Then，实际 %q", rep.Issues[0].Text)
		}
	})

	t.Run("orphan AT header blocks markdown table fallback", func(t *testing.T) {
		md := `# AT

## 1. 摘要目录
- AT-01 概览说明（目录条目，未写前置与预期三要素）

## 2. 验收用例表
| 用例编号 | 测试场景 | 前置条件 | 操作步骤 | 预期结果 |
| --- | --- | --- | --- | --- |
| AT-01 | 正常下单 | 已登录 | 点击提交 | 生成订单号 |
`
		rep := AnalyzeATTemplate(md, "")
		if rep.Ready || rep.Counts.Checks != 0 {
			t.Fatalf("孤立 AT- 行阻断表格回落时应 ready=false 且 checks=0：%+v", rep)
		}
		if !hasIssueCode(rep.Issues, CodeATHeaderTableConflict) {
			t.Fatalf("应精准报告 %s，实际 issues=%+v", CodeATHeaderTableConflict, rep.Issues)
		}
	})

	t.Run("table missing expected result", func(t *testing.T) {
		md := `## 1. 验收用例
| 用例编号 | 操作步骤 | 预期结果 |
| --- | --- | --- |
| AT-01 | 点击提交 | |
`
		rep := AnalyzeATTemplate(md, "")
		if rep.Ready || !hasIssueCode(rep.Issues, CodeATTableInvalid) {
			t.Fatalf("表格缺预期结果应报告 %s，实际 %+v", CodeATTableInvalid, rep)
		}
	})

	t.Run("scaffold placeholder blocks", func(t *testing.T) {
		md := "# AT\n\n> " + ScaffoldNotice + "\n\n### AT-01 占位\n- Given：A\n- When：B\n- Then：C"
		rep := AnalyzeATTemplate(md, "")
		if rep.Ready || rep.Counts.Checks != 0 || !hasIssueCode(rep.Issues, CodeATScaffoldPlaceholder) {
			t.Fatalf("脚手架占位 AT 应阻断并报告 %s：%+v", CodeATScaffoldPlaceholder, rep)
		}
	})

	t.Run("no checks, placeholder, and thin structure", func(t *testing.T) {
		md := "# AT 摘要\n\n## 1. 范围\n只有文字说明，TODO 后续补全用例。\n"
		rep := AnalyzeATTemplate(md, "empty-at.md")
		if rep.Ready || rep.Complete || rep.Counts.Checks != 0 {
			t.Fatalf("无用例 AT 应 ready=false 且 checks=0：%+v", rep)
		}
		for _, want := range []struct {
			code string
			path string
		}{
			{CodeATNoChecks, "cases"},
			{CodeATPlaceholderFound, "text"},
			{CodeATStructureThin, "structure"},
		} {
			matched := false
			for _, iss := range rep.Issues {
				if iss.Code == want.code && iss.Path == want.path {
					matched = true
					break
				}
			}
			if !matched {
				t.Errorf("缺少负向诊断 code=%s path=%s，实际 issues=%+v", want.code, want.path, rep.Issues)
			}
		}
	})
}
