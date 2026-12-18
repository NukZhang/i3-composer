package wf_test

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 分阶段架构设计运行的重放（Gitee #IL48ZS T3 / 本单阶段 P4）。
//
// 三条约束：
//   - 老账本（没有任何 ad.design.* 事实）重放后视图为空，且与改动前的字节完全一致；
//   - 新事实按 seq 顺序重放：阶段完成推当前阶段，失败停在 blocked 并保留已完成快照；
//   - 重放是纯函数：两次重放的序列化字节相同。

// designTestBRD 是一份能被确定性解析器抽出需求与角色的最小 BRD：
// A 阶段不调模型，靠它验「归一」这件事本身。
const designTestBRD = `# 园区运维需求

## 业务需求

- 承包商提交完工申请，运行主管验收

## 角色

- 承包商：负责提交完工申请
- 运行主管：负责验收
`

func designStore(t *testing.T) *store.Store {
	t.Helper()
	ds := httptest.NewServer(newFakeState())
	t.Cleanup(ds.Close)
	return store.New(dapr.New(ds.URL), "fake")
}

func TestProjectADDesignRunsEmptyOnOldLedger(t *testing.T) {
	facts := []store.Fact{
		factOf3(t, 1, store.FactProjectCreated, map[string]any{"id": "p1", "ws": "w1", "name": "演示项目"}),
		factOf3(t, 2, store.FactBRDSaved, map[string]any{"proj": "p1", "v": "0.1", "text": "# 需求\n- 提交完工申请"}),
	}
	v, err := store.ProjectADDesignRuns(facts, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Runs) != 0 {
		t.Fatalf("老账本不该有设计运行，实际 %d 条", len(v.Runs))
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"seq":2,"runs":[]}` {
		t.Fatalf("空视图的字节应稳定，实际 %s", raw)
	}
}

func TestProjectADDesignRunsStagesAndBlocked(t *testing.T) {
	facts := []store.Fact{
		factOf3(t, 1, store.FactADDesignRunStarted, map[string]any{
			"runId": "r1", "projectId": "p1", "scope": "system", "brdVersion": "0.1",
			"brdDigest": "sha256:abc", "specVersion": "ad-spec-2026-12-1", "schemaVersion": 2,
			"agentId": "x-architect", "model": "m1", "stage": "A", "state": "running",
		}),
		factOf3(t, 2, store.FactADDesignStageFinished, map[string]any{
			"runId": "r1", "projectId": "p1", "stage": "A", "state": "finished",
			"design": map[string]any{"schemaVersion": 2, "requirements": []any{map[string]any{"id": "REQ-001"}}},
		}),
		factOf3(t, 3, store.FactADDesignStageFailed, map[string]any{
			"runId": "r1", "projectId": "p1", "stage": "B", "state": "failed",
			"issues": []any{map[string]any{"code": "STAGE_REQUIRED_BLOCK_EMPTY", "path": "pbcs", "severity": "block", "text": "空"}},
			"detail": "阶段 B 有阻断项",
		}),
	}
	v, err := store.ProjectADDesignRuns(facts, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Runs) != 1 {
		t.Fatalf("应有一条运行，实际 %d", len(v.Runs))
	}
	r := &v.Runs[0]
	if r.State != "blocked" || r.Stage != "B" {
		t.Fatalf("B 阶段失败后应停在 blocked/B，实际 %s/%s", r.State, r.Stage)
	}
	if r.Design == nil || len(r.Design.Requirements) != 1 {
		t.Fatalf("失败阶段必须保留已完成阶段的产物，实际 %+v", r.Design)
	}
	if !r.StageDone("A") || !r.StageFailed("B") {
		t.Fatalf("阶段记录不对：%+v", r.Stages)
	}

	again, err := store.ProjectADDesignRuns(facts, "p1")
	if err != nil {
		t.Fatal(err)
	}
	a1, _ := json.Marshal(v)
	a2, _ := json.Marshal(again)
	if string(a1) != string(a2) {
		t.Fatal("同一份事实两次重放字节应相同")
	}
}

// 设计运行的输入快照必须能回答「哪版 BRD、摘要、规范、schema、模型」。
func TestADDesignRunPinsInputSnapshot(t *testing.T) {
	log := designStore(t)
	ctx := t.Context()
	if err := log.Ensure(ctx, store.ADDesignLedger); err != nil {
		t.Fatal(err)
	}
	if err := log.Ensure(ctx, "units"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "units", store.FactBRDSaved, "BA",
		map[string]any{"proj": "p1", "v": "0.1", "text": designTestBRD}); err != nil {
		t.Fatal(err)
	}
	acts := &wf.Activities{D: wf.Deps{Log: log}}
	res, err := acts.DesignStageA(ctx, wf.DesignStageInput{
		DesignRunInput: wf.DesignRunInput{RunID: "run-1", ProjectID: "p1", Scope: "system"},
		Stage:          "A", OpID: "run-1/stage/A",
	})
	if err != nil || res.State != wf.DesignStageDone {
		t.Fatalf("A 阶段应完成：%+v %v", res, err)
	}
	facts, err := log.Load(ctx, store.ADDesignLedger)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.ProjectADDesignRuns(facts, "p1")
	if err != nil {
		t.Fatal(err)
	}
	run := v.ADDesignRunOf("run-1")
	if run == nil {
		t.Fatal("运行必须落账")
	}
	if run.Run.BRDVersion != "0.1" || run.Run.BRDDigest == "" {
		t.Fatalf("运行必须固定 BRD 版本与摘要：%+v", run.Run)
	}
	if run.Run.SpecVersion == "" || run.Run.SchemaVersion == 0 || run.Run.AgentID != "x-architect" {
		t.Fatalf("运行必须固定规范版本、schema 版本与 Agent：%+v", run.Run)
	}
	// 技能版本与摘要也要固定（Gitee #IL48ZS T9）：只有规范版本回答不了
	// 「当时用的哪一版工作法」。摘要是内容哈希，改技能必然变。
	if run.Run.SkillVersion != domain.ArchitectSkillVersion || run.Run.SkillDigest != domain.ArchitectSkillDigest {
		t.Fatalf("运行必须固定技能版本与摘要：%+v", run.Run)
	}
	// 阶段事实同样带技能版本与摘要（它自证「这一阶段实际按哪版工作法跑」）。
	found := false
	for _, st := range run.Stages {
		if st.SkillDigest != "" {
			found = true
			if st.SkillDigest != domain.ArchitectSkillDigest {
				t.Fatalf("阶段事实的技能摘要不符：%+v", st)
			}
		}
	}
	if !found {
		t.Fatalf("阶段事实应带技能摘要：%+v", run.Stages)
	}
}

// factOf3 造一条不带哈希的事实：这两个用例只验投影，不验链。
func factOf3(t *testing.T, seq int, typ string, payload any) store.Fact {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return store.Fact{Seq: seq, Type: typ, Payload: raw, Actor: "test"}
}

// 老账本（没有 ad.design.* 事实）重放：设计运行视图为空，且不影响既有投影。
//
// 这条盯的是「新事实类型旧账本没有时投影为空」：ProjectProjects 不读设计运行，
// 老账本的重放结果与改动前字节一致。
func TestOldLedgerReplayUnchangedByDesignFacts(t *testing.T) {
	facts := []store.Fact{
		factOf3(t, 1, store.FactProjectCreated, map[string]any{"id": "p1", "ws": "w1", "name": "演示项目"}),
		factOf3(t, 2, store.FactBRDSaved, map[string]any{"proj": "p1", "v": "0.1", "text": "# 需求\n- 提交完工申请"}),
		factOf3(t, 3, store.FactUnitCreated, map[string]any{"id": "fee", "name": "收费", "kind": "pbc", "proj": "p1"}),
	}
	before, err := store.ProjectProjects(facts)
	if err != nil {
		t.Fatal(err)
	}
	rawBefore, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := store.ProjectADDesignRuns(facts, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(runs.Runs) != 0 {
		t.Fatalf("老账本不该有设计运行：%+v", runs.Runs)
	}
	after, err := store.ProjectProjects(facts)
	if err != nil {
		t.Fatal(err)
	}
	rawAfter, err := json.Marshal(after)
	if err != nil {
		t.Fatal(err)
	}
	if string(rawBefore) != string(rawAfter) {
		t.Fatalf("老账本的项目投影字节变了：\n前：%s\n后：%s", rawBefore, rawAfter)
	}
}
