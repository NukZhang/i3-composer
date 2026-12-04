package bff

import (
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/logsafe"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 旧账本和内容寻址制品不改写。只在读取边界清理旧的诊断，保留内部投影供门禁核对。
func backlogRunForView(run store.BacklogRun) store.BacklogRun {
	if run.Result != nil {
		result := *run.Result
		result.Error = logsafe.Text(result.Error)
		run.Result = &result
	}
	if run.SourceCheck != nil {
		report := *run.SourceCheck
		report.Steps = slices.Clone(report.Steps)
		for i := range report.Steps {
			report.Steps[i].Error = logsafe.Text(report.Steps[i].Error)
		}
		run.SourceCheck = &report
	}
	if run.TestReport != nil {
		report := *run.TestReport
		report.Error = logsafe.Text(report.Error)
		report.Cases = slices.Clone(report.Cases)
		for i := range report.Cases {
			row := &report.Cases[i]
			row.Package = logsafe.Text(row.Package)
			row.Name = logsafe.Text(row.Name)
			row.Actual = logsafe.Text(row.Actual)
		}
		run.TestReport = &report
	}
	return run
}

func redactBacklogFactSummary(kind string, payload map[string]any) {
	if strings.HasPrefix(kind, "backlog.") {
		// 意见正文走带会话和项目归属校验的审计读取。
		delete(payload, "opinion")
	}
	switch kind {
	case store.FactBacklogRunFinished, store.FactBacklogSourceCheck, store.FactBacklogTestReport:
		if value, ok := payload["error"].(string); ok {
			payload["error"] = logsafe.Text(value)
		}
	}
}
