package store

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
)

// v2 设计模型在账本重放上的兼容（Gitee #IL48ZS T1）。
//
// 三条硬约束：
//   - 老账本（没有 v2 字段）重放后结构还是当年那份，不多出任何 v2 块；
//   - v2 契约重放后各块原样还在（含 schemaVersion）；
//   - 重放是纯函数：两次重放的渲染字节相同。

func readStoreTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("读取 golden 失败：%v", err)
	}
	return b
}

func TestProjectOldADStructureReplayUnchanged(t *testing.T) {
	// golden 是改动前抓下来的旧契约 JSON（只有 v1 五块）。
	var legacy domain.ADContract
	if err := json.Unmarshal(readStoreTestdata(t, "ad_contract_v1.json"), &legacy); err != nil {
		t.Fatal(err)
	}
	facts := []Fact{
		factOf(t, 1, FactArtifactDrafted, adStructureVersion("1.0.1", &legacy)),
	}
	v, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	got := v.Versions[domain.AD][0].Structured
	if got == nil {
		t.Fatal("旧结构必须留在重放结果里")
	}
	raw, err := json.Marshal(*got)
	if err != nil {
		t.Fatal(err)
	}
	want := readStoreTestdata(t, "ad_contract_v1.json")
	if string(raw) != string(want) {
		t.Fatalf("旧结构重放后字节变了：\n前：%s\n后：%s", want, raw)
	}
	if domain.EffectiveADSchemaVersion(*got) != domain.ADContractSchemaVersionLegacy {
		t.Fatal("旧结构重放后仍按 v1 语义")
	}
	for _, name := range []string{"pbcs", "aggregates", "requirements", "tables"} {
		found := false
		for _, missing := range domain.ADDesignCoverageOf(*got).Missing {
			if missing == name {
				found = true
			}
		}
		if !found {
			t.Fatalf("旧结构重放后不该多出 %s", name)
		}
	}
}

func TestProjectV2DesignModelReplaysVerbatim(t *testing.T) {
	c := domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		PBCs:          []domain.ADPBC{{ID: "PBC-001", Name: "验收", Responsibility: "负责验收"}},
		Aggregates: []domain.ADAggregate{{
			ID: "AGG-001", Name: "验收单", Root: "验收单", PBCID: "PBC-001",
			Entities: []domain.ADAggregateEntity{{ID: "ENT-001", Name: "验收单"}},
		}},
		Requirements: []domain.ADRequirement{{
			ID: "REQ-001", Title: "承包商提交完工申请",
			ADMeta: domain.ADMeta{Provenance: domain.ADProvenanceSourceFact,
				Source: &domain.ADSourceLoc{File: "brd.md", Section: "3"}},
		}},
	}
	facts := []Fact{factOf(t, 1, FactArtifactDrafted, adStructureVersion("1.0.2", &c))}
	v, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	got := v.Versions[domain.AD][0].Structured
	if got == nil || got.SchemaVersion != domain.ADContractSchemaVersion {
		t.Fatalf("v2 契约重放后应带版本号：%+v", got)
	}
	if len(got.PBCs) != 1 || got.PBCs[0].ID != "PBC-001" ||
		len(got.Aggregates) != 1 || got.Aggregates[0].Root != "验收单" {
		t.Fatalf("v2 各块应原样重放：%+v", got)
	}
	if got.Requirements[0].Provenance != domain.ADProvenanceSourceFact ||
		got.Requirements[0].Source == nil || got.Requirements[0].Source.Section != "3" {
		t.Fatalf("来源与认知状态也要原样重放：%+v", got.Requirements[0])
	}
	// 两次重放一致。
	again, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	if domain.RenderADContract(*again.Versions[domain.AD][0].Structured) !=
		domain.RenderADContract(*got) {
		t.Fatal("两次重放的 v2 契约应一致")
	}
}

// 阶段快照读取（Gitee #IL48ZS T5）：按 runID 给出「每个已完成阶段结束时的快照 + Seq」。
//
// 三条口径：只认 finished（failed 的半成品不进差异预览）；同一阶段多次完成取最后一次；
// 阶段顺序按 A–F 而不是账本顺序（续跑会让两者不一致）。
func TestADDesignStageSnapshotsUsesFinishedAndStageOrder(t *testing.T) {
	ctx := t.Context()
	mem := newMem()
	sidecar := httptest.NewServer(mem)
	t.Cleanup(sidecar.Close)
	log := New(dapr.New(sidecar.URL), "mem")
	if err := log.Ensure(ctx, ADDesignLedger); err != nil {
		t.Fatal(err)
	}
	seed := func(fact string, payload any) {
		t.Helper()
		if _, err := log.Append(ctx, ADDesignLedger, fact, "x-architect", payload); err != nil {
			t.Fatal(err)
		}
	}
	seed(FactADDesignRunStarted, domain.ADDesignRun{RunID: "run-snap", ProjectID: "p1"})
	// 账本顺序故意乱：先落 C 再落 B，且 C 失败过一次后再完成。
	b := domain.ADContract{SchemaVersion: 2, PBCs: []domain.ADPBC{{ID: "PBC-001", Name: "验收"}}}
	c1 := domain.ADContract{SchemaVersion: 2, PBCs: []domain.ADPBC{{ID: "PBC-001", Name: "验收"}},
		Aggregates: []domain.ADAggregate{{ID: "AGG-001", Name: "验收单", Root: "验收单"}}}
	seed(FactADDesignStageFinished, domain.ADDesignStageFact{
		RunID: "run-snap", ProjectID: "p1", Stage: "C", State: "finished", Design: &c1})
	seed(FactADDesignStageFailed, domain.ADDesignStageFact{
		RunID: "run-snap", ProjectID: "p1", Stage: "B", State: "failed",
		Design: &domain.ADContract{SchemaVersion: 2}})
	seed(FactADDesignStageFinished, domain.ADDesignStageFact{
		RunID: "run-snap", ProjectID: "p1", Stage: "B", State: "finished", Design: &b})

	facts, err := log.Load(ctx, ADDesignLedger)
	if err != nil {
		t.Fatal(err)
	}
	snaps, err := ADDesignStageSnapshots(facts, "run-snap")
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps.Stages) != 2 || snaps.Stages[0].Stage != "B" || snaps.Stages[1].Stage != "C" {
		t.Fatalf("应按 A–F 顺序给出已完成阶段且不含 failed：%+v", snaps.Stages)
	}
	if snaps.Stages[0].Design == nil || len(snaps.Stages[0].Design.PBCs) != 1 {
		t.Fatalf("快照要带该阶段结束时的设计：%+v", snaps.Stages[0])
	}
	// 每条快照带账本 Seq；这里账本顺序与阶段顺序故意相反（C 先落），
	// 所以 C 的 Seq 更小——顺序按阶段走，Seq 如实带出。
	for _, s := range snaps.Stages {
		if s.Seq == 0 || s.At == "" {
			t.Fatalf("每条快照要带账本 Seq 与时间：%+v", snaps.Stages)
		}
	}
	if snaps.Stages[1].Seq >= snaps.Stages[0].Seq {
		t.Fatalf("C 先落账，它的 Seq 应更小（排序按阶段、不按账本）：%+v", snaps.Stages)
	}
	if _, ok := snaps.StageSnapshot("A"); ok {
		t.Fatal("没有完成过的阶段不应给出快照")
	}
	// 不存在的运行：报错而不是空视图（空视图会被读成「运行在、但一个阶段都没完成」）。
	if _, err := ADDesignStageSnapshots(facts, "run-ghost"); err == nil {
		t.Fatal("不存在的运行应报错")
	}
}

// 项目过滤真的生效（PR !232 复核缺陷二，P4 遗留）。
//
// 旧实现 keep 写成「自己和自己比」，永远为真：一份属于 p1 的运行，
// ProjectADDesignRuns(facts, "p2") 也能读到，等于项目隔离从未成立。
func TestProjectADDesignRunsFiltersByProject(t *testing.T) {
	ctx := t.Context()
	mem := newMem()
	sidecar := httptest.NewServer(mem)
	t.Cleanup(sidecar.Close)
	log := New(dapr.New(sidecar.URL), "mem")
	if err := log.Ensure(ctx, ADDesignLedger); err != nil {
		t.Fatal(err)
	}
	seed := func(fact string, payload any) {
		t.Helper()
		if _, err := log.Append(ctx, ADDesignLedger, fact, "x-architect", payload); err != nil {
			t.Fatal(err)
		}
	}
	seed(FactADDesignRunStarted, domain.ADDesignRun{RunID: "run-p1", ProjectID: "p1"})
	seed(FactADDesignStageFinished, domain.ADDesignStageFact{
		RunID: "run-p1", ProjectID: "p1", Stage: "A", State: "finished",
		Design: &domain.ADContract{SchemaVersion: 2}})
	seed(FactADDesignRunStarted, domain.ADDesignRun{RunID: "run-p2", ProjectID: "p2"})

	facts, err := log.Load(ctx, ADDesignLedger)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		proj string
		want []string
	}{
		{"p1", []string{"run-p1"}},
		{"p2", []string{"run-p2"}},
		// 别的项目读不到任何一条：不能因为「读得到这条事实」就当成属于自己。
		{"p3", nil},
		// 空项目表示不过滤（诊断用）。
		{"", []string{"run-p1", "run-p2"}},
	} {
		view, err := ProjectADDesignRuns(facts, tc.proj)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range view.Runs {
			got = append(got, r.Run.RunID)
		}
		if len(got) != len(tc.want) {
			t.Fatalf("项目 %q 应读到 %v，实际 %v", tc.proj, tc.want, got)
		}
		for i := range tc.want {
			if got[i] != tc.want[i] {
				t.Fatalf("项目 %q 应读到 %v，实际 %v", tc.proj, tc.want, got)
			}
		}
	}
	// 单次运行读取也按项目走：ADDesignRunOf 只在该项目的视图里找得到。
	p3, err := ProjectADDesignRuns(facts, "p3")
	if err != nil {
		t.Fatal(err)
	}
	if p3.ADDesignRunOf("run-p1") != nil {
		t.Fatal("别的项目的运行不该出现在本项目视图里")
	}
}

// 决策记录（T10）的账本兼容：旧契约重放字节不变，带 decisions 的 v2 契约往返原样。
//
// 两条硬约束：
//   - 加 decisions 块（omitempty）不能改动旧账本的字节：golden 已有断言，这里再补一条
//     「marshal 后不含 decisions 键」的显式检查，防止 omitempty 被误删；
//   - 带 decisions 的契约重放后决策原样还在，且字段顺序不影响重放结论。
func TestDecisionsDoNotChangeOldLedgerBytes(t *testing.T) {
	var legacy domain.ADContract
	if err := json.Unmarshal(readStoreTestdata(t, "ad_contract_v1.json"), &legacy); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "decisions") {
		t.Fatalf("旧契约不该出现 decisions 键：%s", raw)
	}
	if string(raw) != string(readStoreTestdata(t, "ad_contract_v1.json")) {
		t.Fatalf("旧契约往返字节变了：%s", raw)
	}
}

func TestDecisionContractReplaysVerbatim(t *testing.T) {
	c := domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		PBCs:          []domain.ADPBC{{ID: "PBC-001", Name: "验收", Responsibility: "负责验收"}},
		Decisions: []domain.ADDecision{{
			ID: "ADR-001", Kind: domain.ADDecisionKindPBCBoundary, Title: "验收独立成 PBC",
			Status: domain.ADDecisionStatusAccepted, RequirementIDs: []string{"REQ-001"},
			Options: []domain.ADDecisionOption{
				{ID: "ADO-001", Name: "并入", Pros: []string{"少一个服务"}, Cons: []string{"权限混"}},
				{ID: "ADO-002", Name: "独立", Pros: []string{"边界清晰"}, Cons: []string{"多一个服务"}},
			},
			Choice: "独立", Rationale: "角色分离要求边界独立",
			Affects: []string{"PBC-001"},
		}},
		Requirements: []domain.ADRequirement{{ID: "REQ-001", Title: "提交完工申请"}},
	}
	facts := []Fact{factOf(t, 1, FactArtifactDrafted, adStructureVersion("1.0.3", &c))}
	v, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	got := v.Versions[domain.AD][0].Structured
	if got == nil || len(got.Decisions) != 1 {
		t.Fatalf("决策必须原样重放：%+v", got)
	}
	d := got.Decisions[0]
	if d.ID != "ADR-001" || d.Kind != "pbc_boundary" || d.Choice != "独立" ||
		len(d.Options) != 2 || d.Options[0].Pros[0] != "少一个服务" {
		t.Fatalf("决策字段不能在重放里丢：%+v", d)
	}
	again, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(again), `"decisions"`) {
		t.Fatalf("重放后应带 decisions 块：%s", again)
	}
}

func TestUnitADDesignBindingReturnsLatestInFactOrder(t *testing.T) {
	facts := []Fact{
		factOf(t, 1, FactADDesignPBCBound, ADDesignBinding{
			ProjectID: "p1", RunID: "adrun-z-old", PBCID: "PBC-001", PBCName: "旧名", UnitID: "u1", UnitName: "单元1",
		}),
		factOf(t, 2, FactADDesignPBCBound, ADDesignBinding{
			ProjectID: "p2", RunID: "adrun-other", PBCID: "PBC-999", UnitID: "u1",
		}),
		factOf(t, 3, FactADDesignPBCBound, ADDesignBinding{
			ProjectID: "p1", RunID: "adrun-a-new", PBCID: "PBC-002", PBCName: "新名", UnitID: "u1", UnitName: "单元1",
		}),
	}
	got, ok := UnitADDesignBinding(facts, "p1", "u1")
	if !ok {
		t.Fatal("应查到 u1 在 p1 下的绑定")
	}
	if got.RunID != "adrun-a-new" || got.PBCID != "PBC-002" || got.PBCName != "新名" {
		t.Fatalf("应按账本事实顺序返回最后一条绑定（忽略 runId 字典序），实得 %+v", got)
	}
	if _, ok := UnitADDesignBinding(facts, "p1", "u-missing"); ok {
		t.Fatal("未绑定单元不应命中")
	}
}
