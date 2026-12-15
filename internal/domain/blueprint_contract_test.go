package domain

import (
	"strings"
	"testing"
)

// AD 抽取预填（Gitee #IL2RJ5）。
//
// 三条口径必须守住：
//   - 抽到的条目标「抽自 AD / 未确认」，不能冒充人手确认过的契约；
//   - 抽不到时输出「判不了」，不是空成功；
//   - 人工登记过的单元不再用 AD 顶填——人已经对这些条目做过决定。

const adSample = "# 收费缴费 · 技术设计\n\n" +
	"## 3. 接口\n" +
	"| 方法 | 路径 | 说明 |\n" +
	"|---|---|---|\n" +
	"| GET | `/api/fees` | 列表 |\n" +
	"| POST | `/api/fees/generate` | 批量生成 |\n" +
	"\n" +
	"## 5. 事件\n" +
	"发布事件主题 `fee.bill.created`，供账单单元订阅。\n"

func TestExtractADContractReadsTableAndTopic(t *testing.T) {
	apis, events := ExtractADContract(adSample, "1.0.1")
	if len(apis) != 2 {
		t.Fatalf("应抽出两条接口，实际 %+v", apis)
	}
	if apis[0].Method != "GET" || apis[0].Path != "/api/fees" || apis[1].Path != "/api/fees/generate" {
		t.Fatalf("接口抽取结果不符：%+v", apis)
	}
	for _, a := range apis {
		if a.Source != SourceADExtract || a.Confirmed || a.ADVersion != "1.0.1" {
			t.Fatalf("抽自 AD 的条目必须标未确认并带版本：%+v", a)
		}
	}
	if len(events) != 1 || events[0].Topic != "fee.bill.created" || events[0].Direction != "pub" {
		t.Fatalf("事件抽取结果不符：%+v", events)
	}
	if events[0].Confirmed || events[0].Source != SourceADExtract {
		t.Fatalf("事件同样要标未确认：%+v", events[0])
	}
}

func TestExtractADContractDoesNotMistakeBackticksForTopics(t *testing.T) {
	// 反引号里带点但不讲事件的行不该被当成事件主题。
	md := "# AD\n依赖 `go.mod` 与 `i3.auth`，健康检查 `GET /healthz`。\n"
	apis, events := ExtractADContract(md, "1.0.1")
	if len(events) != 0 {
		t.Fatalf("普通反引号不应被认成事件主题：%+v", events)
	}
	if len(apis) != 1 || apis[0].Path != "/healthz" {
		t.Fatalf("内联写法里的接口应被抽出：%+v", apis)
	}
}

func TestComposeBlueprintContractUnknownWhenNothingExtractable(t *testing.T) {
	cases := []struct {
		name string
		in   BlueprintContractInput
		want string
	}{
		{"没有 AD 也没登记", BlueprintContractInput{}, "单元还没有 AD 版本"},
		{"AD 里没有接口声明", BlueprintContractInput{ADText: "# AD\n单库设计，无外部依赖。\n", ADVersion: "1.0.1"}, "没有可识别"},
		{"登记为空表", BlueprintContractInput{HasManual: true}, "人工登记的接口/事件为空"},
	}
	for _, tc := range cases {
		got := ComposeBlueprintContract(tc.in)
		if !got.Unknown {
			t.Fatalf("%s：应判不了，实际 %+v", tc.name, got)
		}
		if !strings.Contains(got.Missing, tc.want) || !strings.Contains(got.Missing, "判不了") {
			t.Fatalf("%s：缺证据说明应含 %q 与「判不了」，实际 %q", tc.name, tc.want, got.Missing)
		}
	}
}

func TestComposeBlueprintContractPrefersManualRegistration(t *testing.T) {
	// 登记过就只认登记：AD 里有的 API 不能偷偷补进来。
	got := ComposeBlueprintContract(BlueprintContractInput{
		ManualAPIs: []BlueprintAPI{{Name: "登记一条", Method: "get", Path: "/api/custom"}},
		HasManual:  true, ADText: adSample, ADVersion: "1.0.1",
	})
	if len(got.APIs) != 1 || got.APIs[0].Path != "/api/custom" || got.APIs[0].Method != "GET" {
		t.Fatalf("登记过时应只认登记，实际 %+v", got.APIs)
	}
	if !got.APIs[0].Confirmed || got.APIs[0].Source != SourceManualRegister {
		t.Fatalf("人工登记的条目应标已确认：%+v", got.APIs[0])
	}
	// 登记一条接口 + AD 有事件：按约定不混用，事件也不补。
	if len(got.Events) != 0 {
		t.Fatalf("登记过时不应拿 AD 补事件：%+v", got.Events)
	}
}

func TestComposeBlueprintContractIgnoresClientClaimedSource(t *testing.T) {
	// 请求体自带 source/confirmed 一律不采信：页面不能把自己说成已确认。
	got := ComposeBlueprintContract(BlueprintContractInput{
		ManualAPIs: []BlueprintAPI{{Name: "x", Method: "POST", Path: "/x", Source: SourceADExtract, Confirmed: false}},
		HasManual:  true,
	})
	if got.APIs[0].Source != SourceManualRegister || !got.APIs[0].Confirmed {
		t.Fatalf("来源与确认状态应由服务端标注：%+v", got.APIs[0])
	}
}
