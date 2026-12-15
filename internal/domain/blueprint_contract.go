package domain

import (
	"regexp"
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

var (
	// 表格行或正文里「方法 + 路径」：方法后跟反引号路径或裸路径。
	adMethodRe = regexp.MustCompile(`(?i)\b(GET|POST|PUT|PATCH|DELETE|HEAD)\b\s+` + "`?" + `(/[^` + "`" + `\s|)]*)`)
	// 路径后面可能跟着反引号的收尾，统一剥掉。
	adPathTrimRe = regexp.MustCompile("[`|),;:：]+$")
	// 表格行里的方法单元格：| GET | `/x` | 说明 |
	adTableRe = regexp.MustCompile("(?i)^\\s*\\|\\s*(GET|POST|PUT|PATCH|DELETE|HEAD)\\s*\\|\\s*`?(/[^`|\\s]*)`?\\s*\\|([^|]*)\\|")
	// 事件主题：至少带一个点的小写标识（tag.created、fee.bill.updated）。
	adTopicRe = regexp.MustCompile("`([a-z][a-z0-9_-]*(?:\\.[a-z0-9_-]+)+)`")
)

// ExtractADContract 从 AD 的 Markdown 里读出接口与事件声明。
//
// 这是预填，不是权威：抽取结果一律 Confirmed=false、Source=抽自 AD，
// 并在条目上写明版本，方便人回查原文确认或删掉。
//
// 识别范围刻意保守——只认「HTTP 方法 + / 开头的路径」和「反引号里带点的主题」，
// 宁缺毋滥：把一句普通描述误认成接口，比抽不到更糟，因为后者至少还会说判不了。
func ExtractADContract(md, adVersion string) ([]BlueprintAPI, []BlueprintEvent) {
	apis := []BlueprintAPI{}
	events := []BlueprintEvent{}
	seenAPI := map[string]bool{}
	seenEvent := map[string]bool{}
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if m := adTableRe.FindStringSubmatch(trimmed); m != nil {
			method := strings.ToUpper(m[1])
			path := adPathTrimRe.ReplaceAllString(strings.TrimSpace(m[2]), "")
			desc := strings.TrimSpace(m[3])
			if path != "" {
				name := desc
				if name == "" {
					name = method + " " + path
				}
				api := BlueprintAPI{
					Name: name, Method: method, Path: path,
					Source: SourceADExtract, ADVersion: adVersion,
				}
				if !seenAPI[apiKey(api)] {
					seenAPI[apiKey(api)] = true
					apis = append(apis, api)
				}
			}
			continue
		}
		if m := adMethodRe.FindStringSubmatch(trimmed); m != nil {
			method := strings.ToUpper(m[1])
			path := adPathTrimRe.ReplaceAllString(strings.TrimSpace(m[2]), "")
			if path != "" {
				api := BlueprintAPI{
					Name: strings.TrimSpace(trimmed), Method: method, Path: path,
					Source: SourceADExtract, ADVersion: adVersion,
				}
				if !seenAPI[apiKey(api)] {
					seenAPI[apiKey(api)] = true
					apis = append(apis, api)
				}
			}
		}
		if e, ok := eventFromADLine(trimmed, adVersion); ok {
			if !seenEvent[eventKey(e)] {
				seenEvent[eventKey(e)] = true
				events = append(events, e)
			}
		}
	}
	sort.SliceStable(apis, func(i, j int) bool { return apiKey(apis[i]) < apiKey(apis[j]) })
	sort.SliceStable(events, func(i, j int) bool { return eventKey(events[i]) < eventKey(events[j]) })
	return apis, events
}

// eventFromADLine 只在该行明确在讲事件时才抽主题。
//
// 为什么加这层门槛：AD 里到处是反引号（go.mod、i3/auth），
// 不加门槛会把它们当成事件主题。
func eventFromADLine(line, adVersion string) (BlueprintEvent, bool) {
	lower := strings.ToLower(line)
	signal := strings.Contains(line, "事件") || strings.Contains(line, "主题") ||
		strings.Contains(lower, "topic") || strings.Contains(lower, "pubsub") ||
		strings.Contains(lower, "pub/sub") || strings.Contains(lower, "pub-sub")
	if !signal {
		return BlueprintEvent{}, false
	}
	m := adTopicRe.FindStringSubmatch(line)
	if m == nil {
		return BlueprintEvent{}, false
	}
	topic := m[1]
	// 方向按「这句话先说哪个动作」判：一句 AD 常常写成
	// 「发布 topic X，供账单订阅」——先说的是发布方，把它判成订阅方就反了。
	direction := "pub"
	pubAt := firstIndex(lower, "发布", "publish", "produce", "emit")
	subAt := firstIndex(lower, "订阅", "subscribe", "consume", "消费")
	if subAt >= 0 && (pubAt < 0 || subAt < pubAt) {
		direction = "sub"
	}
	name := topic
	return BlueprintEvent{
		Name: name, Topic: topic, Direction: direction,
		Source: SourceADExtract, ADVersion: adVersion,
	}, true
}
