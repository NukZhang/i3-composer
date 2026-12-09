package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/logsafe"
	"github.com/zhangkun/i3-composer/internal/store"
)

const maxBacklogTestLog = logsafe.TestLogLimit

const lostGoTestEvent = "Go 测试事件超过单条解析上限，已丢失整条事件"

type backlogTestExecution struct {
	startedAt time.Time
	exitCode  int
	sandbox   string
	// command 是这个 runner 真正交给执行环境的命令行。
	// 容器沙箱记容器里那条固定命令，本机夹具记实际拼出来的 go test 命令：
	// 两边都只记「跑了什么」，不记壳层包装。
	command string
}

type backlogTestRunner func(context.Context, string, map[string]string, io.Writer) (backlogTestExecution, error)

// TestBacklogSource 从 Go 的实际事件收集测试结果并保存可回读的日志。
func (p *Pipeline) TestBacklogSource(ctx context.Context, runID string, files map[string]string) (store.BacklogTestReport, error) {
	return p.testBacklogSource(ctx, runID, files, runBacklogTestSandbox)
}

func (p *Pipeline) testBacklogSource(ctx context.Context, runID string, files map[string]string, run backlogTestRunner) (store.BacklogTestReport, error) {
	var report store.BacklogTestReport
	if p.Store == nil {
		return report, fmt.Errorf("未配置测试日志制品仓库")
	}
	testFiles := map[string]string{}
	for name, content := range files {
		if strings.HasSuffix(name, "_test.go") {
			testFiles[name] = content
		}
	}
	if len(testFiles) == 0 {
		report.Error = "工作区没有 Go 测试源码"
		return report, nil
	}
	encoded, err := json.Marshal(testFiles)
	if err != nil {
		return report, err
	}
	report.TestCodeDigest = artifacts.DigestOf(encoded)
	var output backlogTestLog
	execution, err := run(ctx, runID, files, &output)
	if ctx.Err() != nil {
		return report, ctx.Err()
	}
	switch {
	case err != nil:
		report.Error = backlogSandboxReportError(err)
	case execution.exitCode != 0:
		report.Error = "Go 自动测试未完整通过，请查看执行日志"
	}
	if execution.startedAt.IsZero() {
		return report, nil
	}
	report.Cases = output.finish()
	if detail := output.evidenceError(report.Cases); detail != "" {
		if report.Error != "" {
			report.Error += "。"
		}
		report.Error += detail
	}
	// 容器启动只证明可保存诊断。源码准备或编译失败时，还没有用例执行证据。
	if len(report.Cases) > 0 {
		report.ExecutedAt = execution.startedAt.Format(time.RFC3339Nano)
	} else if report.Error == "" {
		report.Error = "未收到 Go 测试用例执行事件，请查看执行日志"
	}
	report.LogTruncated = output.clipped || errors.Is(err, errBacklogSandboxOutputLimit)
	// 命令串来自 runner 回填的 execution，不是在这里另拼一份（ISS-06）。
	report.TestCommand = execution.command
	if execution.command != "" {
		report.TestCommandOutcome = "passed"
		if execution.exitCode != 0 {
			report.TestCommandOutcome = "failed"
		}
	} else if output.goStarted {
		// Go 事件可证明命令已启动，但无法代替丢失的退出回执。
		report.TestCommand = backlogTestSandboxCommand
	}
	digest, _, err := p.Store.PutVerified(output.content.Bytes())
	if err != nil {
		return report, fmt.Errorf("保存测试日志：%w", err)
	}
	if _, err := p.Store.Get(digest); err != nil {
		return report, fmt.Errorf("校验测试日志：%w", err)
	}
	report.LogDigest = digest
	return report, nil
}

type backlogTestLog struct {
	content         bytes.Buffer
	redactor        logsafe.Redactor
	clipped         bool
	eventLost       bool
	goStarted       bool
	line            int
	consumed        int
	pending         []byte
	ignoreLine      bool
	skipDiagnostics bool
	index           map[[2]string]int
	cases           []backlogGoTestCase
}

type backlogGoTestCase struct {
	row  store.BacklogTestCase
	rank int
}

func (log *backlogTestLog) Write(chunk []byte) (int, error) {
	total := len(chunk)
	for len(chunk) != 0 {
		end := bytes.IndexByte(chunk, '\n')
		if end < 0 {
			log.writeSegment(chunk)
			break
		}
		log.writeSegment(chunk[:end])
		log.consumed++
		log.finishLine(true)
		chunk = chunk[end+1:]
	}
	return total, nil
}

func (log *backlogTestLog) writeSegment(segment []byte) {
	log.consumed += len(segment)
	// 单条异常长的输出只放弃这条事件，继续识别后面的测试终态。
	if log.ignoreLine || len(log.pending)+len(segment) > maxBacklogTestLog {
		log.ignoreLine = true
		return
	}
	log.pending = append(log.pending, segment...)
}

func (log *backlogTestLog) finishLine(newline bool) {
	log.line++
	if log.ignoreLine {
		// 超大事件可能包含未读到的私钥起始。仍统计后续终态，但不再提取诊断。
		log.clipped, log.skipDiagnostics, log.eventLost = true, true, true
	} else {
		raw := string(log.pending)
		scrubbed := ""
		if !log.skipDiagnostics {
			scrubbed = log.redactor.Text(raw)
		}
		size := len(scrubbed)
		if newline {
			size++
		}
		line := 0
		// 同时约束原始输入与脱敏后大小。完整保留前缀事件，避免最后一行是不可解析的 JSON。
		if !log.clipped && log.consumed <= maxBacklogTestLog && size <= maxBacklogTestLog-log.content.Len() {
			log.content.WriteString(scrubbed)
			if newline {
				log.content.WriteByte('\n')
			}
			line = log.line
		} else {
			log.clipped = true
		}
		if raw != "" {
			log.readEvent(log.pending, raw, scrubbed, line)
		}
	}
	log.pending, log.ignoreLine = log.pending[:0], false
}

func (log *backlogTestLog) finish() []store.BacklogTestCase {
	if len(log.pending) != 0 || log.ignoreLine {
		log.finishLine(false)
	}
	cases := make([]store.BacklogTestCase, 0, len(log.cases))
	for _, test := range log.cases {
		cases = append(cases, test.row)
	}
	return cases
}

func (log *backlogTestLog) evidenceError(cases []store.BacklogTestCase) string {
	if log.eventLost {
		return lostGoTestEvent
	}
	for _, test := range cases {
		if test.Status == "incomplete" {
			return "有 Go 测试用例缺少终态，请查看执行日志"
		}
	}
	return ""
}

var goAssertionLine = regexp.MustCompile(`^[^:]+\.go:[0-9]+:`)

func (log *backlogTestLog) readEvent(data []byte, raw, scrubbed string, line int) {
	var event struct {
		Action  string
		Package string
		Test    string
		Output  string
	}
	if json.Unmarshal(data, &event) != nil || event.Package == "" {
		return
	}
	switch event.Action {
	case "start", "run", "pause", "cont", "pass", "bench", "fail", "output", "skip":
	default:
		return
	}
	log.goStarted = true
	if event.Test == "" {
		return
	}
	key := [2]string{event.Package, event.Test}
	if log.index == nil {
		log.index = make(map[[2]string]int)
	}
	i, exists := log.index[key]
	if !exists {
		i = len(log.cases)
		log.index[key] = i
		log.cases = append(log.cases, backlogGoTestCase{
			row: store.BacklogTestCase{Name: logsafe.Text(event.Test), Package: logsafe.Text(event.Package), Status: "incomplete", LogLine: line},
		})
	}
	test := &log.cases[i]
	switch event.Action {
	case "pass":
		test.row.Status = "passed"
	case "fail":
		test.row.Status = "failed"
	case "skip":
		test.row.Status = "notRun"
	case "output":
		if log.skipDiagnostics {
			return
		}
		message := strings.TrimSpace(event.Output)
		if message == "" || strings.HasPrefix(message, "===") || strings.HasPrefix(message, "---") {
			return
		}
		rank := 1
		if goAssertionLine.MatchString(message) {
			rank = 2
		}
		if rank == 2 && strings.Contains(message, "返回") && strings.Contains(message, "预期") {
			rank = 3
		}
		if rank > test.rank {
			if scrubbed != raw {
				var safe struct{ Output string }
				if json.Unmarshal([]byte(scrubbed), &safe) != nil {
					return
				}
				message = strings.TrimSpace(safe.Output)
			}
			test.rank = rank
			test.row.Actual = strings.ToValidUTF8(message[:min(len(message), 600)], "…")
			test.row.LogLine = line
		}
	}
}
