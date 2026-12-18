package store

import (
	"encoding/json"
	"os"
	"testing"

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
