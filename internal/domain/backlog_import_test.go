package domain

import (
	"reflect"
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

func TestParseBacklogMarkdownRichFormattingAndSubheadings(t *testing.T) {
	md := `# 项目视图与评审管理 · Backlog

## US-10：项目视图与评审筛选 [5pt] @x-fe
- **验收标准**：
  - 当进入项目视图，则应展示全部未归档项目及评审计数
  - 当按状态筛选评审单，则仅返回匹配状态的记录
- **涉及库表**：` + "`project_view`, `review_record`" + `
- **验收人**：**BA 业务**
- **合规人**：SA 系统

### 任务拆解
- [ ] T-101：项目视图聚合查询接口 [3pt] @x-fe
- [x] T-102: 评审筛选栏组件 [2pt] @x-ui

## US-11: 评审详情与驳回留痕 [3pt] @x-fe
### 验收准则
- AC-11-01：当审核人驳回评审，则落失败事实且不撤销原 tag
### 数据范围
- review_decision
- review_comment
#### 子任务
- [ ] T-111 驳回接口与事实落账 [3pt] @x-fe

## US-12 - 批量导出评审清单 [2pt] @x-qa
- **AC**：当点击导出，则返回带 UTF-8 BOM 的 CSV 文件
- **库表范围**：
  - review_record
  - export_job
- **验收人**：产品负责人
- **合规背责人**：安全架构师

` + "```markdown" + `
## US-99 围栏里的示例不应解析 [1pt]
- [ ] T-999 示例任务 [1pt]
` + "```" + `

## 架构补充说明
- 普通说明条目不应挂入 US-12 的验收口径
`
	rep := ParseBacklogMarkdown(md)
	if len(rep.Errors) != 0 {
		t.Fatalf("期望无阻断错误，实际：%v", rep.Errors)
	}
	if rep.Stories != 3 || rep.Tasks != 3 || rep.LooseTasks != 0 {
		t.Fatalf("Story/Task 计数不符：%+v", rep)
	}
	byID := map[string]ParsedBacklogItem{}
	for _, it := range rep.Items {
		byID[it.ID] = it
	}
	us10 := byID["US-10"]
	if us10.Title != "项目视图与评审筛选" || len(us10.Accept) != 2 || len(us10.Data) != 2 ||
		us10.Data[0] != "project_view" || us10.Data[1] != "review_record" ||
		us10.AcceptBy != "BA 业务" || us10.ComplyBy != "SA 系统" {
		t.Fatalf("US-10 解析丢字段：%+v", us10)
	}
	if byID["T-101"].Parent != "US-10" || byID["T-101"].Title != "项目视图聚合查询接口" ||
		byID["T-102"].Parent != "US-10" || !byID["T-102"].Done {
		t.Fatalf("US-10 子任务在 ### 任务拆解 后应保持挂接：T-101=%+v T-102=%+v", byID["T-101"], byID["T-102"])
	}
	us11 := byID["US-11"]
	if us11.Title != "评审详情与驳回留痕" || len(us11.Accept) != 1 || len(us11.Data) != 2 ||
		byID["T-111"].Parent != "US-11" {
		t.Fatalf("US-11 子标题块解析错误：us11=%+v t111=%+v", us11, byID["T-111"])
	}
	us12 := byID["US-12"]
	if us12.Title != "批量导出评审清单" || len(us12.Accept) != 1 || len(us12.Data) != 2 ||
		us12.AcceptBy != "产品负责人" || us12.ComplyBy != "安全架构师" {
		t.Fatalf("US-12 解析错误：%+v", us12)
	}
	if _, ok := byID["US-99"]; ok {
		t.Fatalf("代码围栏中的示例 Story 不应被解析")
	}
}

func TestParseBacklogMarkdownDependsOn(t *testing.T) {
	md := `# 并行调度 Backlog

## US-01 基础账本模型 [3pt] @x-fe
- 验收口径：当初始化账本时，则应落库成功
- 依赖：无

## US-02 权限校验 [3pt] @x-fe
- **前置依赖**：us-01, US-01、US-02
- 验收口径：当无权限访问时，则返回 403

## US-03 报表汇总 [5pt] @x-fe
- 前置: [US-P2-01-01] [US-P2-01-02]；US-01
- 验收口径：当按月汇总时，则返回统计指标

## US-04 导出任务 [2pt] @x-fe
DependsOn: US-01 US-02, ST-09
- 验收口径：当导出任务完成时，则可下载 CSV

## US-05 审批通知 [2pt] @x-fe
- **Depends on:** ` + "`US-03`" + `（需先有汇总口径）、US-04
- 验收口径：当审批通过时，则发送通知

## US-06 多行与子标题依赖 [3pt] @x-fe
- **依赖**：
  - US-01
  - [US-02]（先完成权限）
- [ ] T-061 通知模板配置 [1pt] @x-ui
- 验收口径：当多行声明依赖时，则保留后续任务挂接

## US-07 子标题依赖块 [2pt] @x-fe
### 前置依赖
- US-05
- US-06
### 验收标准
- 当进入子标题依赖块时，则正确提取编号
`
	rep := ParseBacklogMarkdown(md)
	if len(rep.Errors) != 0 {
		t.Fatalf("期望无阻断错误，实际：%v", rep.Errors)
	}
	if rep.Stories != 7 || rep.Tasks != 1 {
		t.Fatalf("统计不符：stories=%d tasks=%d", rep.Stories, rep.Tasks)
	}

	byID := map[string]ParsedBacklogItem{}
	for _, it := range rep.Items {
		byID[it.ID] = it
	}

	cases := map[string][]string{
		"US-01": nil,
		"US-02": {"US-01"},
		"US-03": {"US-P2-01-01", "US-P2-01-02", "US-01"},
		"US-04": {"US-01", "US-02", "ST-09"},
		"US-05": {"US-03", "US-04"},
		"US-06": {"US-01", "US-02"},
		"US-07": {"US-05", "US-06"},
	}
	for id, want := range cases {
		got := byID[id].DependsOn
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s DependsOn=%v，期望 %v", id, got, want)
		}
	}
	if byID["T-061"].Parent != "US-06" {
		t.Fatalf("多行依赖块后的子任务应仍挂接在 US-06 下，实际：%+v", byID["T-061"])
	}
	if len(byID["US-07"].Accept) != 1 {
		t.Fatalf("US-07 验收标准应正常解析，实际：%v", byID["US-07"].Accept)
	}
}
