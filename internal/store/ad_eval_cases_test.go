package store

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// AD 评测案例登记的重放（Gitee #IL48ZS T13）。
//
// 四条断言盖住「只追加 + 旧账本不变 + 最新一版 + 单元核对」：
//   - 重新登记同一 ID 是追加一条，旧登记仍可读，LatestByID 取最后一条；
//   - Writes / Version 按登记事实数算；
//   - 旧账本没有 ad.eval.case.registered：View 的 JSON 字节不变，案例视图为空登记；
//   - 载荷里的单元与本账对不上时如实报错。

func casePayload(id, kind string) domain.ADEvalCase {
	return domain.NewADEvalCase(domain.ADEvalCaseInput{
		Unit: "fee", ID: id, Name: id, Kind: kind, Source: "单测",
		BRDVersion: "v1.0", BRDText: "# 需求\n- " + id,
		Assertions: []domain.ADSealedAssertion{
			{ID: "SA-01", Kind: domain.ADEvalAssertionCriticalPath, Statement: "主流程", Expectation: "成功"},
			{ID: "SA-02", Kind: domain.ADEvalAssertionRejection, Statement: "重复提交", Expectation: "被拒"},
		},
	})
}

func TestProjectADEvalCasesReplay(t *testing.T) {
	first := casePayload("case-1", domain.ADEvalCaseKindBlind)
	facts := []Fact{factOf(t, 1, FactADEvalCaseRegistered, first)}
	view, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	cv := view.ADEvalCases()
	if len(cv.Records) != 1 || cv.Latest == nil || cv.Latest.ID != "case-1" {
		t.Fatalf("案例应原样重放：%+v", cv)
	}
	if cv.Writes() != 1 || cv.Version("case-1") != 1 {
		t.Fatalf("写次数与版本应按登记事实数算：writes=%d version=%d", cv.Writes(), cv.Version("case-1"))
	}

	// 重新登记同一 ID：追加一条，旧记录不删。
	second := casePayload("case-1", domain.ADEvalCaseKindBusinessBRD)
	second.Tuned = true
	facts = append(facts, factOf(t, 2, FactADEvalCaseRegistered, second))
	view, err = Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	cv = view.ADEvalCases()
	if len(cv.Records) != 2 {
		t.Fatalf("重新登记不能覆盖旧记录：%d", len(cv.Records))
	}
	if cv.LatestByID("case-1") == nil || cv.LatestByID("case-1").Kind != domain.ADEvalCaseKindBusinessBRD {
		t.Fatalf("LatestByID 应取最后一条：%+v", cv.LatestByID("case-1"))
	}
	if cv.Version("case-1") != 2 {
		t.Fatalf("同一 ID 登记两次版本应为 2：%d", cv.Version("case-1"))
	}
	if cv.LatestByID("case-none") != nil {
		t.Fatal("没有登记的 ID 应返回 nil")
	}
}

func TestProjectADEvalCasesLegacyLedgerUnchanged(t *testing.T) {
	v := authTestVersion("1.0.1", domain.ADContract{APIs: []domain.ADAPI{{Method: "GET", Path: "/api/x", Response: "id"}}})
	oldView, err := Project("fee", []Fact{factOf(t, 1, FactArtifactDrafted, v)})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(oldView)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"adCases", "adCase", "evalCases"} {
		if strings.Contains(string(raw), `"`+key+`"`) {
			t.Fatalf("旧账本的 View JSON 多出了 %s：%s", key, raw)
		}
	}
	cv := oldView.ADEvalCases()
	if cv == nil || len(cv.Records) != 0 || cv.Latest != nil || cv.Writes() != 0 {
		t.Fatalf("旧账本的案例视图应为空登记：%+v", cv)
	}
	if empty := (&View{}).ADEvalCases(); empty == nil || empty.Records == nil {
		t.Fatalf("没有投影时要给可读的空视图：%+v", empty)
	}
}

func TestProjectADEvalCasesRejectsUnitMismatch(t *testing.T) {
	rec := casePayload("case-x", domain.ADEvalCaseKindBusinessBRD)
	rec.Unit = "bar"
	if _, err := Project("fee", []Fact{factOf(t, 1, FactADEvalCaseRegistered, rec)}); err == nil {
		t.Fatal("载荷单元与本账对不上时应报错，不能归到 fee 名下")
	}
	rec.Unit = ""
	view, err := Project("fee", []Fact{factOf(t, 1, FactADEvalCaseRegistered, rec)})
	if err != nil {
		t.Fatal(err)
	}
	if got := view.ADEvalCases().Latest; got == nil || got.Unit != "fee" {
		t.Fatalf("空单元应按本账补：%+v", got)
	}
}
