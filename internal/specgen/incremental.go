package specgen

import (
	"fmt"
	"maps"
	"strings"
)

// MergeGenerated 只合并现有执行器能从规格推导的规则和场景文件。
// 同一文件上的人工改动需要人决定怎么合并，旧模板用来识别重叠。
func MergeGenerated(current, previous, desired map[string]string) (map[string]string, error) {
	result := maps.Clone(current)
	var conflicts []string
	for _, name := range []string{"internal/domain/schema.go", scenarioFile, nodeSchemaFile, nodeScenarioFile} {
		before, hadBefore := previous[name]
		next, hasNext := desired[name]
		if before == next && hadBefore == hasNext {
			continue
		}
		actual, hasActual := current[name]
		switch {
		case actual == next && hasActual == hasNext:
			continue
		case actual != before || hasActual != hadBefore:
			conflicts = append(conflicts, name)
		case hasNext:
			result[name] = next
		default:
			delete(result, name)
		}
	}
	if len(conflicts) > 0 {
		return nil, fmt.Errorf("规则与人工修改有重叠：%s。请在代码页合并后，用该草稿确认实现", strings.Join(conflicts, "、"))
	}
	return result, nil
}
