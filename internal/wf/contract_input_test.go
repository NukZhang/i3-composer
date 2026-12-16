package wf

import (
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 生成输入要带出 AD 版本（Gitee #IL2RJB）：追溯链的中间一环靠它接上。
//
// 契约的 ExtractedFrom 可能早于「当前 AD」——那是抽取时的那一版；
// 追溯链要记的是「代码依据的那一份契约」，所以引用取 ExtractedFrom，
// 而输入里同时给出当前 AD 版本，回退与页面核对都用得上。
func TestGenerationInputCarriesADVersion(t *testing.T) {
	md := "## 接口\n| 方法 | 路径 | 说明 |\n|---|---|---|\n| GET | `/api/x` | 列表 |\n"
	c, _ := domain.ExtractADStructure(md, "1.0.2")
	c.Confirmed, c.ConfirmedBy, c.ConfirmedAt = true, "PO", "12-16 10:00"
	view := &store.View{
		PBC: "x", Versions: map[domain.Artifact][]domain.Version{
			domain.AD: {{T: domain.AD, V: "1.0.2", MD: md, Structured: &c}},
		},
		Items: map[string]*store.Item{},
	}
	in := generationInput(UnitInfo{ID: "x", Kind: "pbc"}, Input{ItemID: "US-01", PBC: "x"}, view)
	if in.ADVersion != "1.0.2" {
		t.Fatalf("生成输入要带 AD 版本，实际 %q", in.ADVersion)
	}
	ref := domain.ContractRefOf("x", in.ADContract, in.ADVersion)
	if ref == nil || ref.V != "1.0.2" || ref.By != "PO" {
		t.Fatalf("追溯引用应指到契约所在那一版 AD 与确认人：%+v", ref)
	}
	// 回退路径（没有已确认契约）时引用为空，不编一个版本。
	view.Versions[domain.AD] = []domain.Version{{T: domain.AD, V: "1.0.3", MD: md}}
	in = generationInput(UnitInfo{ID: "x", Kind: "pbc"}, Input{ItemID: "US-01", PBC: "x"}, view)
	if in.ADContract != nil || domain.ContractRefOf("x", in.ADContract, in.ADVersion) != nil {
		t.Fatalf("没有已确认契约时不该有追溯引用：%+v", in.ADContract)
	}
}
