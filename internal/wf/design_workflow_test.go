package wf_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dapr/durabletask-go/api/protos"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 分阶段设计的 Workflow 编排（Gitee #IL48ZS T3）。
//
// 用内存 Task Hub 直接驱动真实的 durabletask-go worker 与 wf.Design：
// 验证阶段调度顺序、遇到 blocked 就停、以及 Workflow 只做编排（模型调用都发生在
// Activity 里——夹具模型的调用记录与 Activity 调度记录一一对应）。

func runDesignWorkflow(t *testing.T, acts *wf.Activities, instance string, in wf.DesignRunInput) (*protos.CompleteWorkflowAction, []string) {
	t.Helper()
	return runWorkflowNamed(t, acts, instance, wf.DesignWorkflowName(wf.NameDelivery), in)
}

func TestDesignWorkflowRunsAtoF(t *testing.T) {
	_, acts, m, _ := newDesignFixture(t)
	done, calls := runDesignWorkflow(t, acts, "wf-full", wf.DesignRunInput{
		RunID: "wf-run-full", ProjectID: "p1", Scope: "system", BRDVersion: "0.1",
	})
	want := []string{wf.ActDesignStageA, wf.ActDesignStageB, wf.ActDesignStageC,
		wf.ActDesignStageD, wf.ActDesignStageE, wf.ActDesignStageF}
	if strings.Join(calls, ",") != strings.Join(want, ",") {
		t.Fatalf("阶段应按 A→F 调度，实际 %v", calls)
	}
	// A 阶段不调模型：模型调用只有 B–F 五次。
	if n := m.count("A"); n != 0 {
		t.Fatalf("A 阶段不应调用模型，实际 %d 次", n)
	}
	if len(m.calls) != 5 {
		t.Fatalf("B–F 各调一次模型，实际 %d 次", len(m.calls))
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(done.GetResult().GetValue()), &out); err != nil {
		t.Fatalf("工作流结果不是 JSON：%v", err)
	}
	if out["state"] != domain.ADDesignStateDone {
		t.Fatalf("最终状态应为 done，实际 %v", out)
	}
}

// 阶段校验不过就停：C 失败后不再调度 D。
func TestDesignWorkflowStopsOnBlockedStage(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	m.reply["C"] = `{"aggregates":[{"id":"AGG-001","name":"完工申请","root":"完工申请","entities":[{"id":"ENT-001","name":"完工申请"}]}]}`
	done, calls := runDesignWorkflow(t, acts, "wf-block", wf.DesignRunInput{
		RunID: "wf-run-block", ProjectID: "p1", Scope: "system", BRDVersion: "0.1",
	})
	want := []string{wf.ActDesignStageA, wf.ActDesignStageB, wf.ActDesignStageC}
	if strings.Join(calls, ",") != strings.Join(want, ",") {
		t.Fatalf("C 失败后不应继续调度：%v", calls)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(done.GetResult().GetValue()), &out); err != nil {
		t.Fatal(err)
	}
	if out["state"] != wf.DesignStageBlocked || out["stage"] != "C" {
		t.Fatalf("结果应为 blocked/C，实际 %v", out)
	}
	run := designRuns(t, log, "wf-run-block")
	if run.State != domain.ADDesignStateBlocked {
		t.Fatalf("账本应为 blocked，实际 %s", run.State)
	}
}

// 取消之后从 Workflow 重新调度也不推进：取消优先于阶段。
func TestDesignWorkflowHonorsCancel(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	// 先起运行时快照（A 阶段），再由人取消；取消事实先落账，再终止实例。
	if res, err := runStage(t, acts, "wf-run-cancel", "wf-cancel-pre", "A"); err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("A 阶段应完成：%+v %v", res, err)
	}
	if _, err := log.AppendOp(t.Context(), store.ADDesignLedger, "wf-run-cancel/canceled",
		store.FactADDesignRunCanceled, "PA", domain.ADDesignCancel{
			RunID: "wf-run-cancel", ProjectID: "p1", By: "PA",
		}); err != nil {
		t.Fatal(err)
	}
	done, calls := runDesignWorkflow(t, acts, "wf-cancel", wf.DesignRunInput{
		RunID: "wf-run-cancel", ProjectID: "p1", Scope: "system", BRDVersion: "0.1",
	})
	if len(calls) != 1 || calls[0] != wf.ActDesignStageA {
		t.Fatalf("取消后第一个阶段就应停，实际 %v", calls)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(done.GetResult().GetValue()), &out); err != nil {
		t.Fatal(err)
	}
	if out["state"] != wf.DesignStageCanceled {
		t.Fatalf("结果应为 canceled，实际 %v", out)
	}
	if len(m.calls) != 0 {
		t.Fatalf("取消后不应调模型，实际 %d 次", len(m.calls))
	}
}

// 续跑走完整条 Workflow：blocked 的运行带 resumeFrom 起一个新实例，
// Activity 必须越过「运行已结束」的判据从停下的阶段继续跑完，最终 done。
//
// 这条盯的是 PR !230 复核发现的缺陷：HTTP 面曾经无论带不带 resumeFrom 都 200，
// blocked 的运行永远重启不了。这里直接驱动真实的 Design 工作流，确认能续到 done。
func TestDesignWorkflowResumesBlockedRunToDone(t *testing.T) {
	log, acts, m, _ := newDesignFixture(t)
	runID := "wf-run-resume"
	// 先跑 A→B，再让 C 失败并收口成 blocked（与 Activity 跑失败后的账本形状一致）。
	runUntil(t, acts, runID, "inst-first", "B")
	m.reply["C"] = `{"aggregates":[{"id":"AGG-001","name":"完工申请","root":"完工申请","entities":[{"id":"ENT-001","name":"完工申请"}]}]}`
	if res, err := runStage(t, acts, runID, "inst-first", "C"); err != nil || res.State != wf.DesignStageBlocked {
		t.Fatalf("C 阶段应 blocked：%+v %v", res, err)
	}
	if run := designRuns(t, log, runID); run.State != domain.ADDesignStateBlocked || run.Stage != "C" {
		t.Fatalf("运行应停在 blocked/C，实际 %s/%s", run.State, run.Stage)
	}

	// 人修好后带 resumeFrom=C 续跑：新实例号（与首次不同），工作流从 C 跑到 F。
	m.reply["C"] = fixtureC
	done, calls := runDesignWorkflow(t, acts, "inst_first_retry_1", wf.DesignRunInput{
		RunID: runID, ProjectID: "p1", Scope: "system", BRDVersion: "0.1", ResumeFrom: "C",
	})
	want := []string{wf.ActDesignStageC, wf.ActDesignStageD, wf.ActDesignStageE, wf.ActDesignStageF}
	if strings.Join(calls, ",") != strings.Join(want, ",") {
		t.Fatalf("续跑应只从 C 调度到 F，实际 %v", calls)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(done.GetResult().GetValue()), &out); err != nil {
		t.Fatal(err)
	}
	if out["state"] != domain.ADDesignStateDone {
		t.Fatalf("续跑后最终状态应为 done，实际 %v", out)
	}
	if run := designRuns(t, log, runID); run.State != domain.ADDesignStateDone || run.Stage != "F" {
		t.Fatalf("账本应变为 done/F，实际 %s/%s（%s）", run.State, run.Stage, run.Detail)
	}
	// A/B 没有被重跑。
	if n := m.count("B"); n != 1 {
		t.Fatalf("续跑不应重跑 B 阶段，实际调用 %d 次", n)
	}
}
