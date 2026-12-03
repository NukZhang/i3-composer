package pipeline

import (
	"strings"
	"testing"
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
	if !output.clipped || output.content.Len() != maxBacklogTestLog || len(cases) != 3 ||
		cases[0].Status != "incomplete" || cases[1].Status != "failed" || cases[2].Status != "passed" || cases[1].LogLine != 0 {
		t.Fatalf("日志超限后仍应读取实际终态并标记未完成项：%+v", cases)
	}
}
