package pipeline

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
)

func TestReadBacklogGoTestEventsKeepsOutcomesAndLogPosition(t *testing.T) {
	log := `{"Action":"run","Package":"service/httpapi","Test":"TestSpecAC001"}
{"Action":"output","Package":"service/httpapi","Test":"TestSpecAC001","Output":"存储组件输出\n"}
{"Action":"output","Package":"service/httpapi","Test":"TestSpecAC001","Output":"    scenarios_test.go:21: POST /records 返回 201，预期 400\n"}
{"Action":"fail","Package":"service/httpapi","Test":"TestSpecAC001"}
{"Action":"run","Package":"service/httpapi","Test":"TestSpecAC002"}
{"Action":"skip","Package":"service/httpapi","Test":"TestSpecAC002"}
{"Action":"run","Package":"service/httpapi","Test":"TestHealth"}
{"Action":"pass","Package":"service/httpapi","Test":"TestHealth"}
{"Action":"fail","Package":"service/httpapi"}`
	var output backlogTestLog
	_, _ = output.Write([]byte(log))
	cases := output.finish()
	if len(cases) != 3 || cases[0].Status != "failed" || cases[1].Status != "notRun" || cases[2].Status != "passed" ||
		cases[0].LogLine != 3 || !strings.Contains(cases[0].Actual, "返回 201，预期 400") {
		t.Fatalf("测试报告应保留真实结果及诊断行，实际 %+v", cases)
	}
}

func TestBacklogGoTestEventsContinueAfterRetainedLogLimit(t *testing.T) {
	var output backlogTestLog
	_, _ = output.Write([]byte("{\"Action\":\"run\",\"Package\":\"service\",\"Test\":\"TestMissingVerdict\"}\n"))
	_, _ = output.Write([]byte(strings.Repeat("x", maxBacklogTestLog) + "\n"))
	_, _ = output.Write([]byte("{\"Action\":\"fail\",\"Package\":\"service\",\"Test\":\"TestFailed\"}\n{\"Action\":\"pa"))
	_, _ = output.Write([]byte("ss\",\"Package\":\"service\",\"Test\":\"TestPassed\"}\n"))
	cases := output.finish()
	if !output.clipped || output.content.Len() > maxBacklogTestLog || len(cases) != 3 ||
		cases[0].Status != "incomplete" || cases[1].Status != "failed" || cases[2].Status != "passed" || cases[1].LogLine != 0 {
		t.Fatalf("日志超限后仍应读取实际终态并标记未完成项：%+v", cases)
	}
}

func TestBacklogTestSourceScrubsStoredLogAndCaseDiagnostic(t *testing.T) {
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	const email = "fixture@example.invalid"
	const password = "synthetic-password-fixture"
	const url = "https://synthetic-url-user:synthetic-url-password@example.invalid/repo"
	const cookie = "unlisted=synthetic-cookie; arbitrary=synthetic-second"
	report, err := p.TestBacklogSource(t.Context(), "redaction", map[string]string{
		"go.mod": "module example.invalid/redaction\n\ngo 1.22\n",
		"check_test.go": `package redaction
import "testing"
func TestDiagnostic(t *testing.T) {
	t.Fatalf("返回 400，预期 201: payload={%q:%q} user=<%s> target=%s\nSet-Cookie: %s",
		"password", "` + password + `", "` + email + `", "` + url + `", "` + cookie + `")
}
`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Cases) != 1 || report.Cases[0].Status != "failed" || report.Cases[0].LogLine < 1 ||
		!strings.Contains(report.Cases[0].Actual, "返回 400，预期 201") {
		t.Fatal("expected one failed case with the original HTTP diagnostic and log position")
	}
	data, err := p.Store.Get(report.LogDigest)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	for _, line := range lines {
		if !json.Valid([]byte(line)) {
			t.Fatal("stored Go events must remain JSON lines")
		}
	}
	var event struct{ Output string }
	if err := json.Unmarshal([]byte(lines[report.Cases[0].LogLine-1]), &event); err != nil ||
		strings.TrimSpace(event.Output) != report.Cases[0].Actual {
		t.Fatal("case diagnostic and stored evidence must refer to the same scrubbed event")
	}
	for _, value := range []string{email, password, "synthetic-url-user", "synthetic-url-password", "synthetic-cookie", "synthetic-second"} {
		if strings.Contains(string(data), value) || strings.Contains(report.Cases[0].Actual, value) {
			t.Error("a synthetic sensitive value leaked into the stored log or projected case")
		}
	}
	if !strings.Contains(string(data), "https://example.invalid/repo") {
		t.Error("redaction must preserve the URL destination")
	}
}

func TestBacklogGoTestLogRedactionAtByteLimit(t *testing.T) {
	const detail = `{"Action":"output","Package":"service","Test":"TestBoundary","Output":"Authorization: Bearer synthetic-boundary-secret"}`
	for _, tc := range []struct {
		name, stream string
		clipped      bool
		logLine      int
	}{
		{"exact limit", strings.Repeat(".", maxBacklogTestLog-len(detail)-2) + "\n" + detail + "\n", false, 2},
		{"crosses limit", strings.Repeat(".", maxBacklogTestLog-110) + "\n" + detail + "\n", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output backlogTestLog
			for _, chunk := range []string{tc.stream[:maxBacklogTestLog-3], tc.stream[maxBacklogTestLog-3:]} {
				_, _ = output.Write([]byte(chunk))
			}
			cases := output.finish()
			if output.clipped != tc.clipped || output.content.Len() > maxBacklogTestLog ||
				len(cases) != 1 || cases[0].LogLine != tc.logLine {
				t.Fatal("truncation and log line references must follow the retention limit")
			}
			if strings.Contains(output.content.String(), "synthetic-") || strings.Contains(cases[0].Actual, "synthetic-") {
				t.Error("log limit leaked a synthetic authorization value")
			}
			if tc.clipped && strings.Contains(output.content.String(), "{") {
				t.Error("a partial JSON event must not be stored")
			}
		})
	}
}

func TestBacklogGoTestLogScrubsPEMAcrossEvents(t *testing.T) {
	var output backlogTestLog
	lines := []string{
		`{"Action":"output","Output":"-----BEGIN PRIVATE KEY-----\n"}`,
		`{"Action":"output","Package":"service","Test":"TestKey","Output":"synthetic-pem-body\n"}`,
		`{"Action":"output","Output":"-----END PRIVATE KEY-----\n"}`,
		`{"Action":"pass","Package":"service","Test":"TestKey"}`,
	}
	_, _ = output.Write([]byte(strings.Join(lines, "\n")))
	cases := output.finish()
	if len(cases) != 1 || cases[0].Status != "passed" || cases[0].LogLine != 2 {
		t.Fatal("PEM redaction changed the test verdict or evidence line")
	}
	if strings.Contains(output.content.String(), "synthetic-pem-body") || strings.Contains(cases[0].Actual, "synthetic-pem-body") {
		t.Error("private key body leaked across events")
	}
	for _, line := range strings.Split(output.content.String(), "\n") {
		if !json.Valid([]byte(line)) {
			t.Error("PEM redaction broke JSON event framing")
		}
	}
}

func TestBacklogGoTestLogScrubsCaseLabelsWithoutMergingCases(t *testing.T) {
	var output backlogTestLog
	firstToken, secondToken := "ghp_"+strings.Repeat("x", 36), "ghp_"+strings.Repeat("y", 36)
	const email = "fixture@example.invalid"
	_, _ = output.Write([]byte(`{"Action":"pass","Package":"` + email + `","Test":"TestCase/` + firstToken + `"}` + "\n" +
		`{"Action":"fail","Package":"` + email + `","Test":"TestCase/` + secondToken + `"}` + "\n"))
	cases := output.finish()
	if len(cases) != 2 || cases[0].Status != "passed" || cases[1].Status != "failed" ||
		cases[0].LogLine != 1 || cases[1].LogLine != 2 {
		t.Fatal("distinct raw labels must still identify two verdicts and their original lines")
	}
	for _, row := range cases {
		if strings.Contains(row.Package, email) || strings.Contains(row.Name, "ghp_") {
			t.Error("a synthetic value leaked in a case label")
		}
	}
	if strings.Contains(output.content.String(), email) || strings.Contains(output.content.String(), "ghp_") {
		t.Error("a synthetic value leaked in a stored event label")
	}
}
