package bff

import (
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 设计差异预览的 HTTP 面（Gitee #IL48ZS T5）。
//
// 只验接口行为：默认口径、显式点名、缺快照时的 400/404、签名会话可读。
// 差异本身（对齐、截断、稳定性）是纯函数单测的事，见 domain/ad_design_diff_test.go。

// seedDesignStage 给一次运行落一条阶段完成事实（含那时的快照）。
func seedDesignStage(t *testing.T, h *harness, proj, runID, stage string, design domain.ADContract) {
	t.Helper()
	if _, err := h.st.Append(t.Context(), store.ADDesignLedger, store.FactADDesignStageFinished, "x-architect",
		domain.ADDesignStageFact{
			RunID: runID, ProjectID: proj, Stage: stage, State: "finished",
			PromptVersion: domain.ADStagePromptVersionB, SchemaID: domain.ADStageSchemaBOut,
			Design: &design,
		}); err != nil {
		t.Fatal(err)
	}
}

// seedDesignRun 落一次运行的开始事实。
func seedDesignRun(t *testing.T, h *harness, proj, runID string) {
	t.Helper()
	if _, err := h.st.Append(t.Context(), store.ADDesignLedger, store.FactADDesignRunStarted, "x-architect",
		domain.ADDesignRun{
			RunID: runID, ProjectID: proj, Scope: domain.ADDesignScopeSystem,
			SpecVersion: domain.ADDesignSpecVersion, SchemaVersion: domain.ADContractSchemaVersion,
			AgentID: "x-architect", Stage: domain.ADDesignStageA, State: domain.ADDesignStateRunning,
		}); err != nil {
		t.Fatal(err)
	}
}

// diffStages 造两个阶段的快照：B 只有 PBC，C 在它之上加了聚合、改了 PBC 职责。
func diffStages() (domain.ADContract, domain.ADContract) {
	b := domain.ADContract{SchemaVersion: domain.ADContractSchemaVersion,
		PBCs: []domain.ADPBC{{ID: "PBC-001", Name: "验收", Responsibility: "负责验收"}},
	}
	c := domain.ADContract{SchemaVersion: domain.ADContractSchemaVersion,
		PBCs: []domain.ADPBC{{ID: "PBC-001", Name: "验收", Responsibility: "负责验收与结算"}},
		Aggregates: []domain.ADAggregate{{
			ID: "AGG-001", Name: "验收单", Root: "验收单", PBCID: "PBC-001",
			Entities: []domain.ADAggregateEntity{{ID: "ENT-001", Name: "验收单"}},
		}},
	}
	return b, c
}

func TestDesignRunDiffDefaultsToLastTwoStages(t *testing.T) {
	h := newHarness(t)
	proj := "p-diff"
	seedDesignRun(t, h, proj, "run-diff")
	b, c := diffStages()
	seedDesignStage(t, h, proj, "run-diff", "B", b)
	seedDesignStage(t, h, proj, "run-diff", "C", c)

	resp, out := h.do(t, http.MethodGet, "/api/projects/"+proj+"/design/runs/run-diff/diff", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读差异：%d %v", resp.StatusCode, out)
	}
	from, _ := out["from"].(map[string]any)
	to, _ := out["to"].(map[string]any)
	if from["stage"] != "B" || to["stage"] != "C" {
		t.Fatalf("默认应比「上一个完成阶段 → 最新完成阶段」：%v / %v", from, to)
	}
	diff, _ := out["diff"].(map[string]any)
	if diff == nil {
		t.Fatalf("响应要带差异：%v", out)
	}
	agg, _ := diff["byBlock"].(map[string]any)["aggregates"].([]any)
	if len(agg) != 1 {
		t.Fatalf("C 阶段新增的聚合应出现在差异里：%v", diff["byBlock"])
	}
	if out["summary"] == "" {
		t.Fatal("响应要带一句汇总")
	}
}

func TestDesignRunDiffRejectsUnknownStageAndMissingSnapshot(t *testing.T) {
	h := newHarness(t)
	proj := "p-diff2"
	seedDesignRun(t, h, proj, "run-diff2")
	b, c := diffStages()
	seedDesignStage(t, h, proj, "run-diff2", "B", b)
	seedDesignStage(t, h, proj, "run-diff2", "C", c)

	// 阶段名不在 A–F：400，点名合法范围。
	code, out := brdRawStatus(t, h, http.MethodGet,
		"/api/projects/"+proj+"/design/runs/run-diff2/diff?from=X&to=C", nil, RolePA)
	if code != http.StatusBadRequest {
		t.Fatalf("未知阶段应 400：%d %v", code, out)
	}
	// 阶段合法但这次运行没有它的快照：404，不拿相邻阶段顶上。
	code, out = brdRawStatus(t, h, http.MethodGet,
		"/api/projects/"+proj+"/design/runs/run-diff2/diff?from=C&to=E", nil, RolePA)
	if code != http.StatusNotFound {
		t.Fatalf("缺快照应 404：%d %v", code, out)
	}
	if msg, _ := out["error"].(string); msg == "" {
		t.Fatal("404 要说清是哪一阶段没有快照")
	}
	// 跨项目读：路径里的项目与运行所属项目不一致时读不到（404），
	// 与 runs 列表同一过滤口径，也不泄露「这个 runID 在别的项目里存在」。
	code, out = brdRawStatus(t, h, http.MethodGet,
		"/api/projects/other/design/runs/run-diff2/diff", nil, RolePA)
	if code != http.StatusNotFound {
		t.Fatalf("跨项目读 diff 应 404：%d %v", code, out)
	}
	// 运行不存在：404。
	code, _ = brdRawStatus(t, h, http.MethodGet,
		"/api/projects/"+proj+"/design/runs/run-ghost/diff", nil, RolePA)
	if code != http.StatusNotFound {
		t.Fatalf("不存在的运行应 404：%d", code)
	}
	// 未签名会话：403（与 runs 读取同一权限口径）。
	if resp, _ := h.do(t, http.MethodGet,
		"/api/projects/"+proj+"/design/runs/run-diff2/diff", nil, ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未签名会话应 403，实际 %d", resp.StatusCode)
	}
}

func TestDesignRunDiffSingleStageNeedsExplicitRange(t *testing.T) {
	h := newHarness(t)
	proj := "p-diff3"
	seedDesignRun(t, h, proj, "run-diff3")
	b, _ := diffStages()
	seedDesignStage(t, h, proj, "run-diff3", "A", b)

	// 只完成一个阶段：默认口径要两个，如实 400。
	code, out := brdRawStatus(t, h, http.MethodGet,
		"/api/projects/"+proj+"/design/runs/run-diff3/diff", nil, RolePA)
	if code != http.StatusBadRequest {
		t.Fatalf("只有一个阶段时默认口径应 400：%d %v", code, out)
	}
	// from 与 to 相同：没有可比较的差异，也是 400。
	code, _ = brdRawStatus(t, h, http.MethodGet,
		"/api/projects/"+proj+"/design/runs/run-diff3/diff?from=A&to=A", nil, RolePA)
	if code != http.StatusBadRequest {
		t.Fatalf("同阶段比较应 400：%d", code)
	}
}

// 阶段事实没有 design：如实报「判不了」，不崩、不拿空契约顶上。
//
// 空契约 diff 出来是「全删」，比报错更误导；而直接解引用会在 HTTP 上表现为
// 连接被断（EOF），连原因都看不到。
func TestDesignRunDiffWithoutSnapshotBodyReportsInsteadOfPanic(t *testing.T) {
	h := newHarness(t)
	proj := "p-diff4"
	seedDesignRun(t, h, proj, "run-diff4")
	// 两条 stage.finished，但都不带 design（模拟外部写入方漏写）。
	for _, stage := range []string{"A", "B"} {
		if _, err := h.st.Append(t.Context(), store.ADDesignLedger, store.FactADDesignStageFinished, "x-architect",
			domain.ADDesignStageFact{RunID: "run-diff4", ProjectID: proj, Stage: stage, State: "finished"}); err != nil {
			t.Fatal(err)
		}
	}
	code, out := brdRawStatus(t, h, http.MethodGet,
		"/api/projects/"+proj+"/design/runs/run-diff4/diff", nil, RolePA)
	if code != http.StatusNotFound {
		t.Fatalf("没有快照体应如实报错（404），实际 %d %v", code, out)
	}
	msg, _ := out["error"].(string)
	if !strings.Contains(msg, "没有设计体") || !strings.Contains(msg, "阶段") {
		t.Fatalf("正文要点名「没有设计体」并指到阶段：%q", msg)
	}
	// 显式点名阶段同样不崩。
	code, out = brdRawStatus(t, h, http.MethodGet,
		"/api/projects/"+proj+"/design/runs/run-diff4/diff?from=A&to=B", nil, RolePA)
	if code != http.StatusNotFound {
		t.Fatalf("显式点名同样如实报错：%d %v", code, out)
	}
}

// adLastConfirmedStructure 从 cur 往前找（PR !232 复核遗留：cur 曾完全没被使用）。
//
// 口径：取「不晚于 cur 的、最近一版已确认的结构」。cur 之后若有别的确认版本，
// 不能拿它来比对——那等于用后来的决定否定当时的人。
func TestADLastConfirmedStructureScopesToCurrentVersion(t *testing.T) {
	old := denvContract(t, "PBC-001", "旧职责")
	mid := denvContract(t, "PBC-001", "旧职责")
	late := denvContract(t, "PBC-001", "后来的职责")
	view := &store.View{Versions: map[domain.Artifact][]domain.Version{
		domain.AD: {
			{T: domain.AD, V: "1.0.1", Structured: &old},
			{T: domain.AD, V: "1.0.2", Structured: &mid},                 // cur：这里确认过
			{T: domain.AD, V: "1.0.3", Structured: &domain.ADContract{}}, // 抽取：未确认
			{T: domain.AD, V: "1.0.4", Structured: &late},                // 之后又确认了一版
		},
	}}
	got := adLastConfirmedStructure(view, "1.0.2")
	if got == nil || len(got.PBCs) != 1 {
		t.Fatalf("应从 cur 往前找到 1.0.2 那一版：%+v", got)
	}
	if got.PBCs[0].Responsibility != "旧职责" {
		t.Fatalf("不能拿 cur 之后的确认版本回头比对：%+v", got.PBCs[0])
	}
	// 取到的是最近一版：cur=1.0.4 时是 1.0.4 自己。
	if got := adLastConfirmedStructure(view, "1.0.4"); got == nil || got.PBCs[0].Responsibility != "后来的职责" {
		t.Fatalf("cur 自己已确认时取它自己：%+v", got)
	}
	// cur 之后没有确认版本（cur 就是最新）时退回最近一次确认。
	if got := adLastConfirmedStructure(view, ""); got == nil || got.PBCs[0].Responsibility != "后来的职责" {
		t.Fatalf("不点名 cur 时取最近一次已确认：%+v", got)
	}
	// 账本里没有 cur 这个版本号：判不了「之前」，按最近一次确认处理，不返回 nil 装成第一次。
	if got := adLastConfirmedStructure(view, "9.9.9"); got == nil {
		t.Fatal("版本号不在账本里时应退回最近一次确认，而不是当成第一次确认")
	}
	// 一次都没有：nil。
	empty := &store.View{Versions: map[domain.Artifact][]domain.Version{
		domain.AD: {{T: domain.AD, V: "1.0.1", Structured: &domain.ADContract{}}},
	}}
	if got := adLastConfirmedStructure(empty, "1.0.1"); got != nil {
		t.Fatalf("没有已确认版本时应返回 nil：%+v", got)
	}
}

// denvContract 造一份带 PBC 的单块已确认契约。
func denvContract(t *testing.T, pbcID, responsibility string) domain.ADContract {
	t.Helper()
	c := domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		Confirmed:     true, ConfirmedBy: "PO", ConfirmedAt: "12-16 10:00",
		PBCs: []domain.ADPBC{{ID: pbcID, Name: "验收", Responsibility: responsibility}},
	}
	return c
}
