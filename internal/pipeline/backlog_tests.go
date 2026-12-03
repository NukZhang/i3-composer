package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/store"
)

const maxBacklogTestLog = 256 << 10

// TestBacklogSource 从 Go 的实际事件收集测试结果并保存可回读的日志。
func (p *Pipeline) TestBacklogSource(ctx context.Context, runID string, files map[string]string) (store.BacklogTestReport, error) {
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
	source, err := prepareBacklogSource(runID, files)
	if err != nil {
		report.Error = err.Error()
		return report, nil
	}
	defer os.RemoveAll(source.temp)
	var output backlogTestLog
	command := backlogGoCommand(ctx, source.dir, source.env, "test", "-json", "-count=1", "-mod=readonly", "./...")
	command.Stdout, command.Stderr = &output, &output
	if err := command.Start(); err != nil {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		report.Error = "无法启动 Go 自动测试：" + err.Error()
		return report, nil
	}
	report.ExecutedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := command.Wait(); err != nil {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		report.Error = "Go 自动测试未完整通过，请查看执行日志"
	}
	report.LogTruncated = output.clipped
	report.Cases = output.finish()
	digest, _, err := p.Store.Put(output.content.Bytes())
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
	content    bytes.Buffer
	clipped    bool
	line       int
	consumed   int
	pending    []byte
	ignoreLine bool
	index      map[[2]string]int
	cases      []backlogGoTestCase
}

type backlogGoTestCase struct {
	row  store.BacklogTestCase
	rank int
}

func (log *backlogTestLog) Write(chunk []byte) (int, error) {
	total := len(chunk)
	size := min(total, maxBacklogTestLog-log.content.Len())
	_, _ = log.content.Write(chunk[:size])
	log.clipped = log.clipped || size < total
	for len(chunk) != 0 {
		end := bytes.IndexByte(chunk, '\n')
		if end < 0 {
			log.writeSegment(chunk)
			break
		}
		log.writeSegment(chunk[:end])
		log.consumed++
		log.finishLine()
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

func (log *backlogTestLog) finishLine() {
	log.line++
	if !log.ignoreLine && len(log.pending) > 0 {
		log.readEvent(log.pending)
	}
	log.pending, log.ignoreLine = log.pending[:0], false
}

func (log *backlogTestLog) finish() []store.BacklogTestCase {
	if len(log.pending) != 0 || log.ignoreLine {
		log.finishLine()
	}
	cases := make([]store.BacklogTestCase, 0, len(log.cases))
	for _, test := range log.cases {
		cases = append(cases, test.row)
	}
	return cases
}

var goAssertionLine = regexp.MustCompile(`^[^:]+\.go:[0-9]+:`)

func (log *backlogTestLog) readEvent(data []byte) {
	var event struct {
		Action  string
		Package string
		Test    string
		Output  string
	}
	if json.Unmarshal(data, &event) != nil || event.Package == "" || event.Test == "" {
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
			row: store.BacklogTestCase{Name: event.Test, Package: event.Package, Status: "incomplete", LogLine: log.retainedLine()},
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
			test.rank = rank
			test.row.Actual = strings.ToValidUTF8(message[:min(len(message), 600)], "…")
			test.row.LogLine = log.retainedLine()
		}
	}
}

func (log *backlogTestLog) retainedLine() int {
	if log.consumed <= maxBacklogTestLog {
		return log.line
	}
	return 0
}
