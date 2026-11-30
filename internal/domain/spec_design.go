package domain

import (
	"encoding/json"
	"fmt"
	"strings"
)

func (d SpecDocuments) CompleteDesign() bool {
	return d.Spec != "" && d.Plan != "" && d.DataModel != "" && d.Contracts != "" && d.Tasks != ""
}

func (s *SpecDelivery) prepareDesign() {
	s.Docs.DataModel = s.Spec.dataModelMarkdown()
	s.Docs.Contracts = s.Spec.contractMarkdown()
	s.Trace, s.Docs.Tasks = s.Spec.ImplementationTasks(s.Architecture)
}

func (s ServiceSpec) dataModelMarkdown() string {
	var out strings.Builder
	fmt.Fprintf(&out, "# 数据模型\n\n实体：%s\n\n", oneLine(s.Entity))
	out.WriteString("- id：服务分配的登记编号，查询使用该编号。\n")
	out.WriteString("- fields：登记字段集合，值为字符串。未声明字段会被拒绝。\n")
	for _, field := range s.Fields {
		required := "选填"
		if field.Required != nil && *field.Required {
			required = "必填，去除首尾空白后不能为空"
		}
		kind := "文本"
		if field.Kind == "enum" {
			values, _ := json.Marshal(field.Values)
			kind = "枚举 " + string(values)
		}
		fmt.Fprintf(&out, "  - %s（%s）：%s，%s。\n", field.Name, oneLine(field.Label), kind, required)
	}
	out.WriteString("\n本方案登记一个实体，无跨实体关联。登记结果按编号持久化到当前单元和环境的文件目录。查询保留已登记的原值。\n")
	return out.String()
}

func (s ServiceSpec) contractMarkdown() string {
	var out strings.Builder
	out.WriteString("# HTTP 接口契约\n\n")
	out.WriteString("## POST /records\n\n")
	out.WriteString("请求体为 JSON 对象。键为下列字段标识，值为字符串。必填项和枚举取值见数据模型。\n\n")
	for _, field := range s.Fields {
		fmt.Fprintf(&out, "- %s（%s）\n", field.Name, oneLine(field.Label))
	}
	out.WriteString("\n- 201：返回包含 id 和 fields 的登记记录。\n- 400：请求格式不正确或字段违反规则，返回含 error 的 JSON。\n")
	out.WriteString("\n## GET /records/{id}\n\n- 200：返回包含 id 和 fields 的已登记记录。\n- 404：编号不存在，返回含 error 的 JSON。\n")
	out.WriteString("\n## GET /healthz\n\n- 200：返回 ok 为 true。\n")
	out.WriteString("\n登记或查询的存储操作失败时返回 500 和含 error 的 JSON。\n")
	return out.String()
}

// ImplementationTasks 与场景追踪共用编号。旧的已批准轮次可继续用同一规则补任务。
func (s ServiceSpec) ImplementationTasks(architecture string) ([]SpecTrace, string) {
	handler, tests := "internal/httpapi/handler.go", "internal/httpapi/scenarios_test.go"
	if architecture == NodeLayeredV1 {
		handler, tests = "src/httpapi/handler.ts", "test/scenarios.test.ts"
	}
	var tasks strings.Builder
	tasks.WriteString("# 实施任务\n\n")
	tasks.WriteString("- 先按数据模型实现字段规则和文件存储，再按接口契约连接 HTTP 入口。\n")
	fmt.Fprintf(&tasks, "- 场景验证文件：%s。测试通过后再构建可执行制品。\n", tests)
	trace := make([]SpecTrace, 0, len(s.Scenarios))
	for i, scenario := range s.Scenarios {
		link := SpecTrace{ID: scenario.ID, Task: fmt.Sprintf("T-%02d", i+1),
			Implementation: handler, Test: SpecTestName(scenario.ID)}
		fmt.Fprintf(&tasks, "\n- %s · %s · %s\n  - 实现：%s。验证：%s。预期 HTTP %d。\n",
			link.Task, link.ID, oneLine(scenario.Title), link.Implementation, link.Test, scenario.ExpectedStatus)
		trace = append(trace, link)
	}
	return trace, tasks.String()
}

func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
