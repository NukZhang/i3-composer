package pipeline

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestDeliveryGoTestFailsClosedWithoutSandbox(t *testing.T) {
	t.Setenv("BACKLOG_TEST_GO_IMAGE", "")
	t.Setenv(backlogTestDockerSocket, "")
	t.Setenv("BACKLOG_RUN_DOCKER_SOCKET", "")
	p := newTestPipeline(t)
	for _, missing := range []string{"BACKLOG_TEST_GO_IMAGE", "BACKLOG_RUN_DOCKER_SOCKET"} {
		out, err := p.Test(t.Context(), "delivery", "1.0.1", domain.KindPBC, backlogTestFixture)
		if err == nil || !strings.Contains(err.Error(), missing) || out.Total != 0 ||
			out.Pass != 0 || out.Sandbox != "" || len(out.Passed) != 0 {
			t.Fatalf("missing %s must block the ordinary Go entry point: %+v, %v", missing, out, err)
		}
		t.Setenv("BACKLOG_TEST_GO_IMAGE", "trusted-go:local")
	}
}

func TestDeliveryGoTestKeepsCaseOutcomesAndDiagnostics(t *testing.T) {
	files := map[string]string{
		"go.mod": backlogTestFixture["go.mod"],
		"a_test.go": `package sandbox
import "testing"
func TestGood(t *testing.T) {}
func TestBad(t *testing.T) { t.Fatal("fixture assertion failed") }
func TestSkipped(t *testing.T) { t.Skip("not counted") }
`,
	}
	out, err := testDeliveryGo(t.Context(), "delivery-fixture", files, runBacklogTestOnHost)
	if err == nil || out.Pass != 1 || out.Total != 2 || !slices.Equal(out.Passed, []string{"TestGood"}) ||
		!slices.Equal(out.Failures, []string{"TestBad"}) || !strings.Contains(out.Output, "fixture assertion failed") ||
		out.Sandbox != "" {
		t.Fatalf("expected two executed cases, a retained diagnostic and no sandbox claim: %+v, %v", out, err)
	}
}

func TestGoTestEvidenceDistinguishesRetentionAndLostEvents(t *testing.T) {
	const pass = "{\"Action\":\"pass\",\"Package\":\"service\",\"Test\":\"TestGood\"}\n"
	const run = "{\"Action\":\"run\",\"Package\":\"service\",\"Test\":\"TestOther\"}\n"
	const skip = "{\"Action\":\"skip\",\"Package\":\"service\",\"Test\":\"TestOther\"}\n"
	const packageOutput = "{\"Action\":\"output\",\"Package\":\"service\",\"Output\":\"diagnostic\\n\"}\n"
	largeEvent := `{"Action":"fail","Package":"service","Test":"Test` + strings.Repeat("x", maxBacklogTestLog) + "\"}\n"
	for _, tc := range []struct {
		name, stream, wantError, wantOutput, otherStatus string
		logTruncated                                     bool
	}{
		{name: "only stored log is truncated", stream: strings.Repeat(packageOutput, maxBacklogTestLog/len(packageOutput)+1) + pass,
			wantOutput: "测试日志超过保留范围", logTruncated: true},
		{name: "whole event cannot be read", stream: largeEvent + pass,
			wantError: "测试事件", wantOutput: "整条事件", logTruncated: true},
		{name: "started case has no terminal", stream: run + pass,
			wantError: "缺少终态", otherStatus: "incomplete"},
		{name: "explicit skip is terminal", stream: run + skip + pass, otherStatus: "notRun"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := func(_ context.Context, _ string, _ map[string]string, output io.Writer) (backlogTestExecution, error) {
				_, err := io.WriteString(output, tc.stream)
				return backlogTestExecution{startedAt: time.Now()}, err
			}
			out, err := testDeliveryGo(t.Context(), "evidence", backlogTestFixture, runner)
			if (tc.wantError == "" && err != nil) || (tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError))) ||
				out.Pass != 1 || out.Total != 1 || !strings.Contains(out.Output, tc.wantOutput) {
				t.Errorf("ordinary Go evidence: %+v, %v", out, err)
			}
			p := &Pipeline{Store: artifacts.New(t.TempDir())}
			report, err := p.testBacklogSource(t.Context(), "evidence", backlogTestFixture, runner)
			if err != nil || (tc.wantError == "" && report.Error != "") ||
				(tc.wantError != "" && !strings.Contains(report.Error, tc.wantError)) ||
				report.LogDigest == "" || report.LogTruncated != tc.logTruncated {
				t.Errorf("Backlog Go evidence: %+v, %v", report, err)
			}
			if tc.otherStatus != "" && (len(report.Cases) != 2 || report.Cases[0].Status != tc.otherStatus) {
				t.Errorf("Backlog must preserve case status %s: %+v", tc.otherStatus, report.Cases)
			}
		})
	}
}

func TestDeliveryGoSandboxRealDocker(t *testing.T) {
	if os.Getenv("I3_BACKLOG_TEST_DOCKER") != "1" {
		t.Skip("enable only with a dedicated Docker engine and a locally preinstalled Go image")
	}
	t.Setenv("I3_SANDBOX_TEST_SECRET", "sandbox-host-canary")
	p := newTestPipeline(t)
	pbc, commit := "delivery-fixture-"+rand.Text(), "1.0.1"
	out, err := p.Test(t.Context(), pbc, commit, domain.KindPBC, goSandboxIsolationFiles())
	if err != nil || out.Pass != 1 || out.Total != 1 || !slices.Equal(out.Passed, []string{"TestOnlyInContainer"}) ||
		!backlogDockerID.MatchString(out.Sandbox) {
		t.Fatalf("ordinary Go entry point must record an isolated execution: %+v, %v", out, err)
	}
	assertDockerTestSandboxRemoved(t, pbc+"\x00"+commit)
}

func TestDeliveryGoTestRetainsBuildErrorDespiteLargePassOutput(t *testing.T) {
	var stream strings.Builder
	// 先模拟子包编译失败（Go 1.24 build-output / build-fail + 下游 FailedBuild 级联失败）
	stream.WriteString(`{"Action":"build-output","ImportPath":"pbc02-project-review/internal/auth","Output":"# pbc02-project-review/internal/auth\n"}` + "\n")
	stream.WriteString(`{"Action":"build-output","ImportPath":"pbc02-project-review/internal/auth","Output":"internal/auth/auth.go:42:12: undefined: MissingHelper\n"}` + "\n")
	stream.WriteString(`{"Action":"build-fail","ImportPath":"pbc02-project-review/internal/auth"}` + "\n")
	stream.WriteString(`{"Action":"output","Package":"pbc02-project-review","Output":"FAIL\tpbc02-project-review [build failed]\n"}` + "\n")
	stream.WriteString(`{"Action":"fail","Package":"pbc02-project-review","FailedBuild":"pbc02-project-review/internal/auth"}` + "\n")
	// 随后其他并发子包输出超过 6000 字节的通过用例日志，验证不会顶掉编译错误。
	for i := 1; i <= 40; i++ {
		name := fmt.Sprintf("TestHealthyCase%02d", i)
		fmt.Fprintf(&stream, `{"Action":"run","Package":"pbc02-project-review/internal/ok","Test":%q}`+"\n", name)
		fmt.Fprintf(&stream, `{"Action":"output","Package":"pbc02-project-review/internal/ok","Test":%q,"Output":"=== RUN   %s\n%s\n--- PASS: %s (0.01s)\n"}`+"\n",
			name, name, strings.Repeat("verbose pass log line ", 8), name)
		fmt.Fprintf(&stream, `{"Action":"pass","Package":"pbc02-project-review/internal/ok","Test":%q}`+"\n", name)
	}
	stream.WriteString(`{"Action":"output","Package":"pbc02-project-review/internal/ok","Output":"ok  \tpbc02-project-review/internal/ok\t0.123s\n"}` + "\n")

	runner := func(_ context.Context, _ string, _ map[string]string, output io.Writer) (backlogTestExecution, error) {
		_, err := io.WriteString(output, stream.String())
		return backlogTestExecution{startedAt: time.Now(), exitCode: 1}, err
	}
	out, err := testDeliveryGo(t.Context(), "build-err-retained", backlogTestFixture, runner)
	if err == nil {
		t.Fatalf("编译失败应返回错误，实际 out=%+v", out)
	}
	for _, want := range []string{
		"=== 编译错误（根因包：pbc02-project-review/internal/auth）===",
		"internal/auth/auth.go:42:12: undefined: MissingHelper",
	} {
		if !strings.Contains(out.Output, want) {
			t.Fatalf("out.Output 缺少编译诊断 %q，实际：\n%s", want, out.Output)
		}
	}
	if strings.Contains(out.Output, "verbose pass log line") || strings.Contains(out.Output, "--- PASS:") {
		t.Fatalf("out.Output 不应混入通过用例噪声，实际：\n%s", out.Output)
	}
}

func TestDeliveryGoTestRetainsFailedTestAssertionAndStderrLines(t *testing.T) {
	var stream strings.Builder
	// 模拟非 JSON stderr 诊断 + 失败单测断言 + 大量后续通过用例输出。
	stream.WriteString("internal/store/store.go:19:5: warning from stderr\n")
	stream.WriteString(`{"Action":"run","Package":"pbc02/internal/server","Test":"TestFilterStatus"}` + "\n")
	stream.WriteString(`{"Action":"output","Package":"pbc02/internal/server","Test":"TestFilterStatus","Output":"=== RUN   TestFilterStatus\n"}` + "\n")
	stream.WriteString(`{"Action":"output","Package":"pbc02/internal/server","Test":"TestFilterStatus","Output":"    server_test.go:88: expected status 200, got 400\n"}` + "\n")
	stream.WriteString(`{"Action":"output","Package":"pbc02/internal/server","Test":"TestFilterStatus","Output":"--- FAIL: TestFilterStatus (0.01s)\n"}` + "\n")
	stream.WriteString(`{"Action":"fail","Package":"pbc02/internal/server","Test":"TestFilterStatus"}` + "\n")
	for i := 1; i <= 40; i++ {
		name := fmt.Sprintf("TestOtherPass%02d", i)
		fmt.Fprintf(&stream, `{"Action":"run","Package":"pbc02/internal/server","Test":%q}`+"\n", name)
		fmt.Fprintf(&stream, `{"Action":"output","Package":"pbc02/internal/server","Test":%q,"Output":"%s\n"}`+"\n", name, strings.Repeat("ok-noise-", 20))
		fmt.Fprintf(&stream, `{"Action":"pass","Package":"pbc02/internal/server","Test":%q}`+"\n", name)
	}

	runner := func(_ context.Context, _ string, _ map[string]string, output io.Writer) (backlogTestExecution, error) {
		_, err := io.WriteString(output, stream.String())
		return backlogTestExecution{startedAt: time.Now(), exitCode: 1}, err
	}
	out, err := testDeliveryGo(t.Context(), "fail-assertion-retained", backlogTestFixture, runner)
	if err == nil {
		t.Fatalf("测试失败应返回错误，实际 out=%+v", out)
	}
	for _, want := range []string{
		"internal/store/store.go:19:5: warning from stderr",
		"=== 失败单测诊断 ===",
		"server_test.go:88: expected status 200, got 400",
		"--- FAIL: TestFilterStatus",
	} {
		if !strings.Contains(out.Output, want) {
			t.Fatalf("out.Output 缺少失败诊断 %q，实际：\n%s", want, out.Output)
		}
	}
	if strings.Contains(out.Output, "ok-noise-") {
		t.Fatalf("out.Output 不应保留通过用例输出，实际：\n%s", out.Output)
	}
}

func TestLineBufferedWritersPreventStdoutStderrInterleaving(t *testing.T) {
	var dst bytes.Buffer
	stdout := newLineBufferedWriter(&dst)
	stderr := newLineBufferedWriter(&dst)

	// 交错写入半行 stdout JSON 与 stderr 编译错误，验证落盘后每行均保持完整不拼接。
	_, _ = stdout.Write([]byte(`{"Action":"pass","Package":"svc",`))
	_, _ = stderr.Write([]byte("internal/auth/auth.go:12:3: undefined: X\n"))
	_, _ = stdout.Write([]byte(`"Test":"TestOK"}` + "\n"))
	_, _ = stderr.Write([]byte("trailing-no-newline-err"))
	_, _ = stdout.Write([]byte(`{"Action":"fail","Package":"svc"}`))
	if err := flushSeparatedLineWriters(&dst, stdout, stderr); err != nil {
		t.Fatalf("flush 失败：%v", err)
	}

	lines := strings.Split(strings.TrimSpace(dst.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("期望 4 条独立完整行，实际 %d 行：%q", len(lines), dst.String())
	}
	if !json.Valid([]byte(lines[1])) || !json.Valid([]byte(lines[2])) {
		t.Fatalf("stdout JSON 行被 stderr 半行破坏：%q", lines)
	}
	if lines[0] != "internal/auth/auth.go:12:3: undefined: X" || lines[3] != "trailing-no-newline-err" {
		t.Fatalf("stderr 诊断行异常：%q", lines)
	}
}
