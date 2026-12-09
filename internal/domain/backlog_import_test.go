package domain

import (
	"strings"
	"testing"
)

func TestParseBacklogMarkdownStandard(t *testing.T) {
	md := `# 智慧监管平台 · Backlog

## US-01 国企资产台账总览 [5pt] @x-fe
- 验收口径：当监管人员按集团筛选资产时，则应返回汇总指标与穿透明细。
- 数据范围：fg_01_invest, fg_02_version
- 验收人：BA 业务
- 合规背责人：SA 系统
- [ ] T-011 资产总览统计接口 [3pt] @x-fe
- [x] T-012 股权穿透树组件 [2pt] @x-ui

## 人负责的任务（不挂在 Story 下）
- [ ] T-101 确认数据脱敏分级清单 [2pt] @BA

## 待确认事项
- 大额资金异动阈值：暂定 500 万
`
	rep := ParseBacklogMarkdown(md)
	if len(rep.Errors) != 0 {
		t.Fatalf("期望无阻断错误，实际：%v", rep.Errors)
	}
	if rep.Stories != 1 || rep.Tasks != 2 || rep.LooseTasks != 1 || rep.TotalPT != 12 {
		t.Fatalf("统计不符：%+v", rep)
	}
	if len(rep.Items) != 4 {
		t.Fatalf("工作项条数=%d，期望 4", len(rep.Items))
	}
	if rep.Items[0].ID != "US-01" || rep.Items[0].Owner != "x-fe" || len(rep.Items[0].Accept) != 1 ||
		len(rep.Items[0].Data) != 2 || rep.Items[0].Data[0] != "fg_01_invest" ||
		rep.Items[0].AcceptBy != "BA 业务" || rep.Items[0].ComplyBy != "SA 系统" {
		t.Fatalf("Story 解析错误：%+v", rep.Items[0])
	}
	if rep.Items[1].Parent != "US-01" || rep.Items[1].Done {
		t.Fatalf("T-011 解析错误：%+v", rep.Items[1])
	}
	if rep.Items[2].Parent != "US-01" || !rep.Items[2].Done {
		t.Fatalf("T-012 勾选态解析错误：%+v", rep.Items[2])
	}
	if rep.Items[3].ID != "T-101" || rep.Items[3].Parent != "" || rep.Items[3].Owner != "BA" {
		t.Fatalf("人负责任务解析错误：%+v", rep.Items[3])
	}
	if len(rep.OpenQuestions) != 1 {
		t.Fatalf("待确认事项=%v，期望 1 条", rep.OpenQuestions)
	}
}

func TestParseBacklogMarkdownDuplicateAndEmpty(t *testing.T) {
	empty := ParseBacklogMarkdown("   \n\t ")
	if len(empty.Errors) == 0 {
		t.Fatalf("空内容应返回阻断错误")
	}

	dup := ParseBacklogMarkdown(`## US-01 重复演示 [3pt] @x-fe
- [ ] T-011 第一条 [1pt] @x-fe
- [ ] t-011 大小写重复 [2pt] @x-ui
`)
	if len(dup.Errors) != 1 || !strings.Contains(dup.Errors[0], "T-011") || !strings.Contains(dup.Errors[0], "重复") {
		t.Fatalf("重复编号应阻断并点名行号，实际：%v", dup.Errors)
	}
}

func TestParseBacklogMarkdownWarnings(t *testing.T) {
	md := `## US-02 缺省元数据
- [ ] T-021 未指定负责人
`
	rep := ParseBacklogMarkdown(md)
	if len(rep.Errors) != 0 {
		t.Fatalf("不应有阻断错误：%v", rep.Errors)
	}
	joined := strings.Join(rep.Warnings, "\n")
	for _, want := range []string{"未标注估算点数", "未指定负责人", "验收口径"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("缺少期望提醒 %q，实际：%s", want, joined)
		}
	}
}
