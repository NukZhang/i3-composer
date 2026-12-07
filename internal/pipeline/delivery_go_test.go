package pipeline

import (
	"context"
	"crypto/rand"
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
