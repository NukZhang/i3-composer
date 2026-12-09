package pipeline

import (
	"context"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestCheckBacklogSourceReportRecordsCommands(t *testing.T) {
	p := &Pipeline{}
	const module = "module example.com/source\n\ngo 1.22\n"
	files := map[string]string{"go.mod": module, domain.GoServiceEntry: "package main\nfunc main() {}\n"}

	steps, report := p.CheckBacklogSourceReport(t.Context(), "evidence", files)
	if len(steps) != 3 || len(report.Commands) != 4 {
		t.Fatalf("应保留三步、四条已启动命令：steps=%+v commands=%+v", steps, report.Commands)
	}
	for i, want := range []string{"list", "vet", "build"} {
		if steps[i].Command != want || steps[i].Error != "" {
			t.Fatalf("第 %d 步应为通过的 %s：%+v", i, want, steps[i])
		}
		if report.Commands[i].Stage != want || report.Commands[i].Outcome != "passed" {
			t.Fatalf("第 %d 条命令的阶段 = %q，期望 %q", i, report.Commands[i].Stage, want)
		}
		if !strings.Contains(report.Commands[i].Command, "go") {
			t.Fatalf("命令串没有带上真实子命令：%q", report.Commands[i].Command)
		}
	}
	if !strings.Contains(report.Commands[2].Command, "go list") || !strings.Contains(report.Commands[3].Command, "go build") ||
		report.Commands[3].Stage != "build" || report.Commands[3].Outcome != "passed" {
		t.Fatalf("编译阶段应保留入口查找和编译：%+v", report.Commands[2:])
	}
	// 报告本身仍按三步判通过；命令清单不参与 Passed。
	if got := (store.BacklogSourceReport{Steps: steps}); !got.Passed() {
		t.Fatalf("三步齐全时报告应判通过：%+v", steps)
	}
	// 编译命令里的本机临时目录不能被写进账本证据。
	for _, command := range report.Commands {
		if strings.Contains(command.Command, "/var/") || strings.Contains(command.Command, "/tmp/") {
			t.Fatalf("命令串泄漏了本机路径：%q", command.Command)
		}
	}
}

func TestBacklogSourceEvidenceDistinguishesFailuresAndSkippedCommands(t *testing.T) {
	pipe := &Pipeline{}
	files := map[string]string{"go.mod": "module example.com/source\n\ngo 1.22\n", domain.GoServiceEntry: `package main
import "fmt"
func main() { fmt.Printf("%d", "fixture") }
`}
	steps, report := pipe.CheckBacklogSourceReport(t.Context(), "failed-vet", files)
	if len(steps) != 2 || !strings.Contains(steps[1].Error, "Printf") || len(report.Commands) != 2 ||
		report.Commands[1].Stage != "vet" || report.Commands[1].Outcome != "failed" {
		t.Fatalf("已启动的失败 vet 应保留，编译应跳过：steps=%+v commands=%+v", steps, report.Commands)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	steps, report = pipe.CheckBacklogSourceReport(ctx, "not-started", files)
	if len(steps) != 1 || steps[0].Error == "" || len(report.Commands) != 0 {
		t.Fatalf("未启动时不能记录任何执行命令：steps=%+v commands=%+v", steps, report.Commands)
	}
}
