package domain

import (
	"sort"
	"strings"
)

// 蓝图的接口/事件元数据（Gitee #IL2RJ5）。
//
// 两个来源分得很清楚：
//   - 手工登记：人填的，算确认过（Confirmed=true）；
//   - 抽自 AD：从单元最新一版 AD 的 Markdown 里读出来的，一律 Confirmed=false，
//     页面上标「未确认 / 抽自 AD」。抽取只是预填，不是契约本身——
//     模型生成的 AD 里可能有过期接口，人没确认过就不能拿它当代码生成的依据。
//
// 抽取认不出任何东西时，不许返回一个「空成功」：那会让人以为「这个单元没有
// 对外接口」。正确的结果是 Unknown=true + Missing 说明缺什么证据（宪法 II）。

// 来源标注。页面原样显示这两个词，不另翻译。
const (
	SourceManualRegister = "手工登记"
	SourceADExtract      = "抽自 AD"
	// SourceADStructure 是「人已确认的结构化 AD」（Gitee #IL2RJA）。
	// 它不是抽取预填：契约由人确认过、校验过，所以条目按已确认对待。
	SourceADStructure = "AD 结构化（已确认）"
)

// BlueprintAPI 是一个单元对外提供的 HTTP 接口。
type BlueprintAPI struct {
	Name     string `json:"name"`
	Method   string `json:"method"`
	Path     string `json:"path"`
	Request  string `json:"request,omitempty"`
	Response string `json:"response,omitempty"`
	Source   string `json:"source"`
	// ADVersion 是这个条目抽自哪一版 AD（手工登记时为空）。
	ADVersion string `json:"adVersion,omitempty"`
	Confirmed bool   `json:"confirmed"`
}

// BlueprintEvent 是一个单元对外发布或订阅的事件。
//
// Direction 只认 pub / sub 两个值（发布方还是订阅方），别的写法在落账前收敛。
type BlueprintEvent struct {
	Name      string `json:"name"`
	Topic     string `json:"topic"`
	Direction string `json:"direction"`
	Payload   string `json:"payload,omitempty"`
	Source    string `json:"source"`
	ADVersion string `json:"adVersion,omitempty"`
	Confirmed bool   `json:"confirmed"`
}

// BlueprintContract 是一个单元的接口/事件汇总，带着「判得了判不了」的结论。
type BlueprintContract struct {
	APIs    []BlueprintAPI   `json:"apis"`
	Events  []BlueprintEvent `json:"events"`
	Unknown bool             `json:"unknown"`
	// Missing 在 Unknown 时说清缺的是什么证据；判得了时为空。
	Missing string `json:"missing,omitempty"`
}

// BlueprintContractInput 是组装契约的全部输入。
//
// HasManual 表示这个单元在账本上已经有过一次人工登记（哪怕登记的是空表）。
// 两种来源不混着用：登记过就只认登记——人已经对这些条目做过决定，
// 再拿 AD 抽取「补上」几条，等于让人确认过的东西被机器悄悄改掉；
// 没登记过才用 AD 预填，并且每一条都标「未确认」。
type BlueprintContractInput struct {
	ManualAPIs   []BlueprintAPI
	ManualEvents []BlueprintEvent
	HasManual    bool
	ADText       string
	ADVersion    string
	// ADStructure 是已确认的结构化 AD 契约（Gitee #IL2RJA）。非空时优先于 ADText：
	// 人确认过的结构比散文里抽出来的摘要更接近契约本身。
	ADStructure *ADContract
}

// ComposeBlueprintContract 把手工登记与 AD 抽取合成页面上那份契约。
//
// 来源与确认状态由这里统一标注，不采信请求体里自带的 source / confirmed：
// 页面不能把自己说成「已确认」。
func ComposeBlueprintContract(in BlueprintContractInput) BlueprintContract {
	out := BlueprintContract{APIs: []BlueprintAPI{}, Events: []BlueprintEvent{}}

	if in.HasManual {
		for _, a := range in.ManualAPIs {
			a.Name = strings.TrimSpace(a.Name)
			a.Method = strings.ToUpper(strings.TrimSpace(a.Method))
			a.Path = strings.TrimSpace(a.Path)
			if a.Name == "" || a.Path == "" {
				continue
			}
			a.Source, a.Confirmed, a.ADVersion = SourceManualRegister, true, ""
			out.APIs = append(out.APIs, a)
		}
		for _, e := range in.ManualEvents {
			e.Name = strings.TrimSpace(e.Name)
			e.Topic = strings.TrimSpace(e.Topic)
			e.Direction = NormalizeEventDirection(e.Direction)
			if e.Name == "" || e.Topic == "" {
				continue
			}
			e.Source, e.Confirmed, e.ADVersion = SourceManualRegister, true, ""
			out.Events = append(out.Events, e)
		}
		sort.SliceStable(out.APIs, func(i, j int) bool { return apiKey(out.APIs[i]) < apiKey(out.APIs[j]) })
		sort.SliceStable(out.Events, func(i, j int) bool { return eventKey(out.Events[i]) < eventKey(out.Events[j]) })
		if len(out.APIs) > 0 || len(out.Events) > 0 {
			return out
		}
		out.Unknown = true
		out.Missing = "人工登记的接口/事件为空（接口要同时有名称与路径，事件要同时有名称与主题），AD 预填按约定只用于未登记的单元——判不了"
		return out
	}

	if in.ADStructure != nil {
		// 已确认的结构化契约直接降维成摘要，不再从正文抽一遍。
		// 零条目也是人确认过的结论（「这个单元没有对外接口」），照实返回空表；
		// 与正文不一致的地方会以 Conflicts 出现在 AD 页，由人去改，而不是这里静默补。
		return blueprintContractFromStructure(*in.ADStructure, in.ADVersion)
	}

	if strings.TrimSpace(in.ADText) == "" {
		out.Unknown = true
		out.Missing = "单元还没有 AD 版本，也没有人工登记接口/事件——判不了"
		return out
	}
	apis, events := ExtractADContract(in.ADText, in.ADVersion)
	out.APIs, out.Events = apis, events
	if len(apis) > 0 || len(events) > 0 {
		return out
	}
	out.Unknown = true
	out.Missing = "AD（" + in.ADVersion + "）里没有可识别的「HTTP 方法 + 路径」或「事件主题」声明——判不了"
	return out
}

// blueprintContractFromStructure 把已确认的结构化契约降维成蓝图摘要。
//
// 降维而不是另抽一遍：结构化契约里的接口/事件就是蓝图要的那两条摘要，
// 再从正文抽一次只会得到两份可能不一致的答案。
//
// 零条目是合法结论：人确认过「这个单元没有对外接口」，蓝图照实显示空表，
// 不回头去猜正文。
func blueprintContractFromStructure(c ADContract, adVersion string) BlueprintContract {
	out := BlueprintContract{APIs: []BlueprintAPI{}, Events: []BlueprintEvent{}}
	for _, a := range c.APIs {
		if strings.TrimSpace(a.Path) == "" {
			continue
		}
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = a.Method + " " + a.Path
		}
		out.APIs = append(out.APIs, BlueprintAPI{
			Name: name, Method: strings.ToUpper(strings.TrimSpace(a.Method)), Path: strings.TrimSpace(a.Path),
			Request: a.Request, Response: a.Response,
			Source: SourceADStructure, ADVersion: adVersion, Confirmed: true,
		})
	}
	for _, e := range c.Events {
		if strings.TrimSpace(e.Topic) == "" {
			continue
		}
		name := strings.TrimSpace(e.Name)
		if name == "" {
			name = e.Topic
		}
		out.Events = append(out.Events, BlueprintEvent{
			Name: name, Topic: strings.TrimSpace(e.Topic),
			Direction: NormalizeEventDirection(e.Direction), Payload: e.Payload,
			Source: SourceADStructure, ADVersion: adVersion, Confirmed: true,
		})
	}
	sort.SliceStable(out.APIs, func(i, j int) bool { return apiKey(out.APIs[i]) < apiKey(out.APIs[j]) })
	sort.SliceStable(out.Events, func(i, j int) bool { return eventKey(out.Events[i]) < eventKey(out.Events[j]) })
	return out
}

func apiKey(a BlueprintAPI) string { return a.Method + " " + a.Path }

// firstIndex 返回若干关键词里最先出现那一个的位置；都没出现返回 -1。
func firstIndex(s string, words ...string) int {
	best := -1
	for _, w := range words {
		if i := strings.Index(s, w); i >= 0 && (best < 0 || i < best) {
			best = i
		}
	}
	return best
}
func eventKey(e BlueprintEvent) string {
	return e.Direction + " " + strings.ToLower(e.Topic)
}

// NormalizeEventDirection 把各种写法收敛成 pub / sub。
func NormalizeEventDirection(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "sub", "subscribe", "订阅":
		return "sub"
	default:
		return "pub"
	}
}
