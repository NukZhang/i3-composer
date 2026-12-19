package store

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// AD 反查事实的重放（Gitee #IL48ZS T12）。
//
// 四条断言盖住「只追加 + 旧账本不变 + 写次数 + 单元核对」：
//   - 重查是再追加一条：记录按账本顺序保留，Latest 取最后一条，不覆盖旧记录；
//   - 旧账本没有 ad.traceback.recorded：View 的 JSON 字节不变，反查视图为空历史；
//   - Writes() 数反查事实数（ETag 第五段靠它区分「反查前/后」）；
//   - 载荷里的单元与本账对不上时如实报错，不把记录归到错的单元名下。

func tracebackPayload(unit, id string, passed bool) domain.ADTraceback {
	return domain.ADTraceback{
		Unit: unit, ID: id, Passed: passed,
		CodeVersion: "1.0.1", CommitNo: "1.0.1", TestCommit: "1.0.1",
		Binding: domain.ADEvaluationBinding{
			ADVersion: "1.0.1", ADDigest: "sha256:ad", ATDigest: "sha256:at", BRDDigest: "sha256:brd",
		},
		Rows: []domain.ADTracebackRow{{
			RequirementID: "REQ-001", Status: domain.ADTracebackOK,
		}},
		Dimensions: []domain.ADTracebackDimension{},
		Counts:     domain.ADTracebackCounts{OK: 1},
		At:         "12-19 10:00",
	}
}

func TestProjectADTracebacksReplay(t *testing.T) {
	first := tracebackPayload("fee", "TB-fee-1", true)
	facts := []Fact{factOf(t, 1, FactADTracebackRecorded, first)}
	view, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	tb := view.ADTracebacks()
	if len(tb.Records) != 1 || tb.Latest == nil || tb.Latest.ID != "TB-fee-1" {
		t.Fatalf("反查应原样重放：%+v", tb)
	}
	if tb.Writes() != 1 {
		t.Fatalf("写次数应是反查事实数：%d", tb.Writes())
	}
	if tb.Latest.CodeVersion != "1.0.1" || tb.Latest.TestCommit != "1.0.1" {
		t.Fatalf("代码版本与测试提交要随记录重放：%+v", tb.Latest)
	}

	// 重查：再追加一条，旧记录不删、不改写。
	second := tracebackPayload("fee", "TB-fee-2", false)
	facts = append(facts, factOf(t, 2, FactADTracebackRecorded, second))
	view, err = Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	tb = view.ADTracebacks()
	if len(tb.Records) != 2 || tb.Records[0].ID != "TB-fee-1" || !tb.Records[0].Passed {
		t.Fatalf("旧记录要原样保留：%+v", tb.Records)
	}
	if tb.Latest == nil || tb.Latest.ID != "TB-fee-2" || tb.Latest.Passed {
		t.Fatalf("Latest 应取账本最后一条：%+v", tb.Latest)
	}
	if tb.Writes() != 2 {
		t.Fatalf("写次数应随追加增长：%d", tb.Writes())
	}

	// 重放是纯函数：同一组事实两次结果一致。
	again, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(tb)
	b, _ := json.Marshal(again.ADTracebacks())
	if string(a) != string(b) {
		t.Fatalf("重放不确定：\n%s\n%s", a, b)
	}
}

func TestProjectADTracebacksLegacyLedgerUnchanged(t *testing.T) {
	// 旧账本：只有一条制品草稿事实，没有反查。
	v := authTestVersion("1.0.1", domain.ADContract{APIs: []domain.ADAPI{{Method: "GET", Path: "/api/x", Response: "id"}}})
	oldView, err := Project("fee", []Fact{factOf(t, 1, FactArtifactDrafted, v)})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(oldView)
	if err != nil {
		t.Fatal(err)
	}
	// 反查投影是非导出字段，View 的 JSON 里不该出现它。
	for _, key := range []string{"adTraces", "adTrace", "tracebacks"} {
		if strings.Contains(string(raw), `"`+key+`"`) {
			t.Fatalf("旧账本的 View JSON 多出了 %s：%s", key, raw)
		}
	}
	tb := oldView.ADTracebacks()
	if tb == nil || len(tb.Records) != 0 || tb.Latest != nil || tb.Writes() != 0 {
		t.Fatalf("旧账本的反查视图应为空历史：%+v", tb)
	}
	if empty := (&View{}).ADTracebacks(); empty == nil || empty.Records == nil {
		t.Fatalf("没有投影时要给可读的空视图：%+v", empty)
	}
}

func TestProjectADTracebacksRejectsUnitMismatch(t *testing.T) {
	facts := []Fact{factOf(t, 1, FactADTracebackRecorded, tracebackPayload("bar", "TB-bar-1", true))}
	if _, err := Project("fee", facts); err == nil {
		t.Fatal("载荷单元与本账对不上时应报错，不能归到 fee 名下")
	}
	// 载荷没写单元时按本账补（旧载荷兼容）。
	rec := tracebackPayload("", "TB-fee-9", true)
	view, err := Project("fee", []Fact{factOf(t, 1, FactADTracebackRecorded, rec)})
	if err != nil {
		t.Fatal(err)
	}
	if got := view.ADTracebacks().Latest; got == nil || got.Unit != "fee" {
		t.Fatalf("空单元应按本账补：%+v", got)
	}
}
