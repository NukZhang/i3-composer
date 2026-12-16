package store

import (
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// AD 结构化区块的重放（Gitee #IL2RJA）。
//
// 两条硬约束在这里验：
//   - 老账本（没有结构化字段）重放行为一点不变；
//   - 带结构的版本重放后结构还在，且 Markdown 正文没被丢掉。

func adStructureVersion(v string, structured *domain.ADContract) domain.Version {
	return domain.Version{
		T: domain.AD, V: v, St: domain.StDraft, Source: domain.SourceManual,
		MD: "# 技术设计\n\n`GET /api/x`\n", Structured: structured,
	}
}

func TestProjectKeepsADStructureAcrossReplay(t *testing.T) {
	c := domain.ADContract{
		Confirmed: true, ConfirmedBy: "PO", ConfirmedAt: "12-16 10:00", ExtractedFrom: "1.0.1",
		APIs: []domain.ADAPI{{Method: "GET", Path: "/api/x", Response: "id"}},
	}
	facts := []Fact{
		factOf(t, 1, FactArtifactDrafted, adStructureVersion("1.0.1", nil)),
		factOf(t, 2, FactArtifactDrafted, adStructureVersion("1.0.2", &c)),
	}
	v, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	vs := v.Versions[domain.AD]
	if len(vs) != 2 {
		t.Fatalf("应有两版 AD：%+v", vs)
	}
	// 老版本：重放行为不变，没有结构就是 nil。
	if vs[0].Structured != nil {
		t.Fatalf("老版本不该凭空多出结构：%+v", vs[0].Structured)
	}
	if vs[1].Structured == nil || !vs[1].Structured.Confirmed || vs[1].Structured.ConfirmedBy != "PO" {
		t.Fatalf("结构化区块应原样重放：%+v", vs[1].Structured)
	}
	if vs[1].MD == "" {
		t.Fatal("Markdown 正文必须与结构并存")
	}
	if len(vs[1].Structured.APIs) != 1 || vs[1].Structured.APIs[0].Path != "/api/x" {
		t.Fatalf("结构内容不符：%+v", vs[1].Structured.APIs)
	}
	// 重放两次结果一致：投影是纯函数。
	again, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := domain.RenderADContract(*again.Versions[domain.AD][1].Structured),
		domain.RenderADContract(*vs[1].Structured); got != want {
		t.Fatalf("两次重放的结构不一致：\n%s\n%s", got, want)
	}
}

func TestProjectSupersededDraftKeepsItsOwnStructure(t *testing.T) {
	// 新草稿取代旧草稿时，旧草稿被标 superseded——但它当时的结构不能被抹掉：
	// 历史版本读接口要能读出「那一版确认的是什么」。
	first := domain.ADContract{Confirmed: false, ExtractedFrom: "1.0.1"}
	second := domain.ADContract{Confirmed: true, ConfirmedBy: "PO", ExtractedFrom: "1.0.1"}
	facts := []Fact{
		factOf(t, 1, FactArtifactDrafted, adStructureVersion("1.0.1", &first)),
		factOf(t, 2, FactArtifactDrafted, adStructureVersion("1.0.2", &second)),
	}
	v, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	vs := v.Versions[domain.AD]
	if vs[0].St != domain.StSuperseded {
		t.Fatalf("旧草稿应被标为 superseded：%+v", vs[0].St)
	}
	if vs[0].Structured == nil || vs[0].Structured.Confirmed {
		t.Fatalf("旧版自己的结构要留着，且仍是未确认：%+v", vs[0].Structured)
	}
	if vs[1].Structured == nil || !vs[1].Structured.Confirmed {
		t.Fatalf("新版结构不符：%+v", vs[1].Structured)
	}
}
