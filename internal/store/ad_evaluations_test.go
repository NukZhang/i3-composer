package store

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// AD 评测事实的重放（Gitee #IL48ZS T11）。
//
// 四条断言盖住「只追加 + 旧账本不变 + 写次数 + 单元核对」：
//   - 重评是再追加一条：记录按账本顺序保留，Latest 取最后一条，不覆盖旧记录；
//   - 旧账本没有 ad.evaluation.recorded：View 的 JSON 字节不变，评测视图为空历史；
//   - Writes() 数评测事实数（ETag 第四段靠它区分「评测前/后」）；
//   - 载荷里的单元与本账对不上时如实报错，不把记录归到错的单元名下。

func evalRecordPayload(t *testing.T, unit, id, total string) domain.ADEvaluation {
	t.Helper()
	f, err := strconv.ParseFloat(total, 64)
	if err != nil {
		t.Fatalf("构造总分失败：%v", err)
	}
	return domain.ADEvaluation{
		Unit:     unit,
		CaseID:   "case-" + id,
		ID:       id,
		Total:    f,
		TotalRaw: f,
		Passed:   f >= domain.ADEvaluationPassScore,
		Binding: domain.ADEvaluationBinding{
			ADVersion: "1.0." + strings.TrimPrefix(id, "EV-fee-"),
			ADDigest:  "ad-" + id,
		},
		Items:      []domain.ADEvaluationItem{},
		Dimensions: []domain.ADEvaluationDimensionResult{},
		At:         "12-18 10:00",
	}
}

func TestProjectADEvaluationsReplay(t *testing.T) {
	first := evalRecordPayload(t, "fee", "EV-fee-1", "88.50")
	facts := []Fact{
		factOf(t, 1, FactADEvaluationRecorded, first),
	}
	view, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	ev := view.ADEvaluations()
	if len(ev.Records) != 1 || ev.Latest == nil || ev.Latest.ID != "EV-fee-1" {
		t.Fatalf("评测应原样重放：%+v", ev)
	}
	if ev.Writes() != 1 {
		t.Fatalf("写次数应是评测事实数：%d", ev.Writes())
	}

	// 重评：再追加一条，旧记录不删、不改写。
	second := evalRecordPayload(t, "fee", "EV-fee-2", "92.00")
	facts = append(facts, factOf(t, 2, FactADEvaluationRecorded, second))
	view, err = Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	ev = view.ADEvaluations()
	if len(ev.Records) != 2 {
		t.Fatalf("重评不能覆盖旧记录：%+v", ev.Records)
	}
	if ev.Records[0].ID != "EV-fee-1" || ev.Records[0].Total != 88.5 {
		t.Fatalf("旧记录要原样保留：%+v", ev.Records[0])
	}
	if ev.Latest == nil || ev.Latest.ID != "EV-fee-2" || !ev.Latest.Passed {
		t.Fatalf("Latest 应取账本最后一条：%+v", ev.Latest)
	}
	if ev.Writes() != 2 {
		t.Fatalf("写次数应随追加增长：%d", ev.Writes())
	}

	// 重放是纯函数：同一组事实两次结果一致（除时间戳外字节相同）。
	again, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(ev)
	b, _ := json.Marshal(again.ADEvaluations())
	if string(a) != string(b) {
		t.Fatalf("重放不确定：\n%s\n%s", a, b)
	}
}

func TestProjectADEvaluationsLegacyLedgerUnchanged(t *testing.T) {
	// 旧账本：只有一条制品草稿事实，没有评测。
	v := authTestVersion("1.0.1", domain.ADContract{APIs: []domain.ADAPI{{Method: "GET", Path: "/api/x", Response: "id"}}})
	oldView, err := Project("fee", []Fact{factOf(t, 1, FactArtifactDrafted, v)})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(oldView)
	if err != nil {
		t.Fatal(err)
	}
	// 评测投影是非导出字段，View 的 JSON 里不该出现它。
	for _, key := range []string{"adEvals", "adEval", "evaluations"} {
		if strings.Contains(string(raw), `"`+key+`"`) {
			t.Fatalf("旧账本的 View JSON 多出了 %s：%s", key, raw)
		}
	}
	ev := oldView.ADEvaluations()
	if ev == nil || len(ev.Records) != 0 || ev.Latest != nil || ev.Writes() != 0 {
		t.Fatalf("旧账本的评测视图应为空历史：%+v", ev)
	}
	// 空视图调用 ADEvaluations 不能返回 nil（调用方直接读字段）。
	if empty := (&View{}).ADEvaluations(); empty == nil || empty.Records == nil {
		t.Fatalf("没有投影时要给可读的空视图：%+v", empty)
	}
}

func TestProjectADEvaluationsRejectsUnitMismatch(t *testing.T) {
	facts := []Fact{factOf(t, 1, FactADEvaluationRecorded, evalRecordPayload(t, "bar", "EV-bar-1", "92.00"))}
	if _, err := Project("fee", facts); err == nil {
		t.Fatal("载荷单元与本账对不上时应报错，不能归到 fee 名下")
	}
	// 载荷没写单元时按本账补（旧载荷兼容）。
	rec := evalRecordPayload(t, "", "EV-fee-9", "90.00")
	view, err := Project("fee", []Fact{factOf(t, 1, FactADEvaluationRecorded, rec)})
	if err != nil {
		t.Fatal(err)
	}
	if got := view.ADEvaluations().Latest; got == nil || got.Unit != "fee" {
		t.Fatalf("空单元应按本账补：%+v", got)
	}
}
