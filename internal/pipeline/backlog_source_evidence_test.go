package pipeline

import (
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// ISS-06：源码检查报告要把真正跑过的命令回传出来，一条对一步，
// 而且与 steps 同序——页面靠它回答「跑了哪些命令」。
func TestCheckBacklogSourceReportRecordsCommands(t *testing.T) {
	p := &Pipeline{}
	const module = "module example.com/source\n\ngo 1.22\n"
	files := map[string]string{"go.mod": module, domain.GoServiceEntry: "package main\nfunc main() {}\n"}

	steps, report := p.CheckBacklogSourceReport(t.Context(), "evidence", files)
	if len(steps) != 3 || len(report.Commands) != 3 {
		t.Fatalf("三步检查应各有一条命令：steps=%+v commands=%+v", steps, report.Commands)
	}
	for i, want := range []string{"list", "vet", "build"} {
		if steps[i].Command != want || steps[i].Error != "" {
			t.Fatalf("第 %d 步应为通过的 %s：%+v", i, want, steps[i])
		}
		if report.Commands[i].Stage != want {
			t.Fatalf("第 %d 条命令的阶段 = %q，期望 %q", i, report.Commands[i].Stage, want)
		}
		if !strings.Contains(report.Commands[i].Command, "go") ||
			!strings.Contains(report.Commands[i].Command, want) {
			t.Fatalf("命令串没有带上真实子命令：%q", report.Commands[i].Command)
		}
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
