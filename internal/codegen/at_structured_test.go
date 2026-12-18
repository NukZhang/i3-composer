package codegen

import (
	"os"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 结构化 AT 的渲染优先与模板兜底（Gitee #IL48ZS T7）。
//
// 三条边界：
//   - 没有结构化 AT 的单元，AT 制品必须与改动前逐字节一致（golden）；
//   - 有已确认契约且带验收场景时，AT 用确定性渲染，编号直接来自契约；
//   - 清单（pipeline.Acceptances）与 AT 正文说的是同一件事——这里验的是
//     生成侧那一半：ATText 与 Docs 里的 AT 是同一串字节。

// atStructuredContract 是一份带验收场景的契约（已确认由调用方保证）。
func atStructuredContract() domain.ADContract {
	return domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		ExtractedFrom: "1.0.3",
		Requirements:  []domain.ADRequirement{{ID: "REQ-001", Title: "承包商提交完工申请"}},
		Actors:        []domain.ADActor{{ID: "ACT-001", Name: "承包商"}},
		UseCases: []domain.ADUseCase{
			{ID: "UC-001", Name: "提交并验收", ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"}},
		},
		ActivityFlows: []domain.ADActivityFlow{{ID: "AF-001", Name: "提交与验收", UseCaseID: "UC-001",
			Steps: []string{"承包商提交", "系统记录"}}},
		AcceptanceScenarios: []domain.ADAcceptanceScenario{
			{ID: "AT-001", Name: "提交成功", Given: "已完工", When: "提交", Then: "生成验收单",
				UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"}},
			{ID: "AT-002", Name: "重复提交", Given: "已提交一次", When: "再次提交", Then: "只入账一次",
				UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"}},
		},
	}
}

// legacyATSpecs 是改动前抓到 golden 的五种模板路径。
func legacyATSpecs() map[string]Spec {
	return map[string]Spec{
		"scaffold_title": {UnitID: "fee", UnitName: "收费缴费", Kind: "pbc", Title: "批量生成缴费单", Change: "feature", At: "11-24 10:00"},
		"scaffold_accept": {UnitID: "fee", UnitName: "收费缴费", Kind: "pbc", Title: "批量生成缴费单", Change: "feature", At: "11-24 10:00",
			Accept: []string{"当提交批量生成时则返回生成条数", "当金额为空时则返回 400"}},
		"scaffold_agent": {UnitID: "eval", UnitName: "评测", Kind: "agent", Title: "接入评测", Change: "new", At: "11-24 10:00"},
		"demo_billing":   {UnitID: "fee", UnitName: "收费缴费", Kind: "pbc", Title: "批量生成缴费单", Change: "feature", At: "11-24 10:00", DemoBilling: true},
		"material":       {UnitID: "inbound", UnitName: "材料入库", Kind: "pbc", Profile: domain.ProfileMaterialInbound, Title: "入库", Change: "new", At: "11-24 10:00"},
	}
}

// TestLegacyATBytesAreUnchangedWithoutStructuredDesign 是旧路径不回退的硬红线：
// 没有任何结构化 AT 的单元，AT 制品与改动前逐字节一致。
//
// golden 是改动前用同一组 Spec 跑 Docs 抓下来的输出，不是用新代码自己生成的。
func TestLegacyATBytesAreUnchangedWithoutStructuredDesign(t *testing.T) {
	for name, spec := range legacyATSpecs() {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile("testdata/legacy_at_" + name + ".md")
			if err != nil {
				t.Fatalf("读取 golden 失败：%v", err)
			}
			got := Docs(spec)[domain.AT]
			if got != string(raw) {
				t.Fatalf("旧路径的 AT 字节变了：\n前：%s\n后：%s", raw, got)
			}
			// ATText 与 Docs 必须是同一串字节：清单与文档说的才会是同一件事。
			if spec.ATText() != got {
				t.Fatalf("ATText 与 Docs[AT] 不一致：\n%s\n---\n%s", spec.ATText(), got)
			}
		})
	}
}

// TestStructuredDesignRendersATAndFeedsTheSameChecklist：有结构化设计时，
// AT 用设计渲染，清单从同一份正文解析出来且数量与场景数一致、状态全是 todo。
func TestStructuredDesignRendersATAndFeedsTheSameChecklist(t *testing.T) {
	c := atStructuredContract()
	spec := legacyATSpecs()["demo_billing"]
	spec.ADContract = &c

	at := Docs(spec)[domain.AT]
	if !strings.Contains(at, "由结构化设计渲染") {
		t.Fatalf("AT 应写明来自结构化设计：\n%s", at)
	}
	if spec.ATText() != at {
		t.Fatal("ATText 与 Docs[AT] 必须是同一份正文")
	}
	checks := domain.ChecksFromAT(spec.ATText())
	if len(checks) != len(c.AcceptanceScenarios) {
		t.Fatalf("清单条数应等于验收场景数 %d，实际 %d", len(c.AcceptanceScenarios), len(checks))
	}
	for _, ck := range checks {
		if ck.ST != domain.CheckTodo {
			t.Fatalf("清单条目只能是待验状态：%+v", ck)
		}
	}
	if checks[0].ID != c.AcceptanceScenarios[0].ID {
		t.Fatalf("清单编号必须来自契约：%s", checks[0].ID)
	}
	// 模板路径里的 AC-1 不能残留：设计优先时整份 AT 都换成设计口径。
	if strings.Contains(at, "### AC-1 ") {
		t.Fatalf("设计优先时不该再出现模板条目：\n%s", at)
	}
}

// TestConfirmedContractWithoutScenariosFallsBackToTemplate：有契约但没验收场景时
// 不能声称「结构化渲染」——回退到原模板，行为与旧路径一致。
func TestConfirmedContractWithoutScenariosFallsBackToTemplate(t *testing.T) {
	c := domain.ADContract{SchemaVersion: domain.ADContractSchemaVersion, Requirements: []domain.ADRequirement{{ID: "REQ-001"}}}
	spec := legacyATSpecs()["material"]
	spec.ADContract = &c
	if got, want := Docs(spec)[domain.AT], Docs(legacyATSpecs()["material"])[domain.AT]; got != want {
		t.Fatalf("没有验收场景时应回退模板，字节必须一致：\n%s\n---\n%s", got, want)
	}
}
