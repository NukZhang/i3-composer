package wf

import (
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 回退原因要能从发送给生成侧的输入里读出来（#IL2RJA）：未确认时 ADContract 为 nil，
// ADStructure 里写明为什么回退到 Markdown。
func TestGenerationInputCarriesFallbackReason(t *testing.T) {
	md := "## 接口\n| 方法 | 路径 | 说明 |\n|---|---|---|\n| GET | `/api/x` | 列表 |\n"
	unconfirmed, _ := domain.ExtractADStructure(md, "1.0.2")
	view := &store.View{
		PBC: "x", Versions: map[domain.Artifact][]domain.Version{
			domain.AD: {{T: domain.AD, V: "1.0.2", MD: md, St: domain.StDraft, Structured: &unconfirmed}},
		},
		Items: map[string]*store.Item{"US-01": {ID: "US-01", Accept: []string{"当查询时则列出记录"}}},
	}
	in := generationInput(UnitInfo{ID: "x", Kind: "pbc"}, Input{ItemID: "US-01", PBC: "x"}, view)
	if in.ADContract != nil {
		t.Fatal("未确认的结构不能被代码生成采用")
	}
	if in.ADStructure == nil || !strings.Contains(in.ADStructure.Reason, "未确认") {
		t.Fatalf("回退原因要随输入给出来：%+v", in.ADStructure)
	}
	if in.ADText == "" {
		t.Fatal("回退后仍要带上 Markdown 正文")
	}

	// 人确认后才带契约。
	confirmed := unconfirmed
	confirmed.Confirmed, confirmed.ConfirmedBy = true, "PO"
	view.Versions[domain.AD] = []domain.Version{
		{T: domain.AD, V: "1.0.3", MD: md, St: domain.StDraft, Structured: &confirmed},
	}
	in = generationInput(UnitInfo{ID: "x", Kind: "pbc"}, Input{ItemID: "US-01", PBC: "x"}, view)
	if in.ADContract == nil || len(in.ADContract.APIs) != 1 {
		t.Fatalf("确认后应采用结构：%+v", in.ADContract)
	}
	if in.ADStructure == nil || in.ADStructure.Authority != domain.ADAuthorityStructure {
		t.Fatalf("确认后应以结构为准：%+v", in.ADStructure)
	}
}
