package domain

import (
	"strings"
)

// 本文件是 US-002「项目概览」的判断层（#140）。
//
// 和别的判断一样是纯函数：入参即全部输入（BRD 有无、各单元制品版本线、HEAD/tag、
// 是否已发布），不读时钟、不读环境、不碰 IO。BFF 只负责把各账本的投影装配进来。
//
// 为什么放 domain 而不是 bff：概览回答的是「哪几类制品齐了、下一步该做什么」，
// 这是产品语义，不是接线细节；放这里才能被测、被复用，也不至于散进 handler。

// OverviewArtifacts 是项目概览展示的五类制品（PRD → 原型 → AD → AT → Backlog）。
//
// 注意不含 Code：代码不是「上传/生成的制品」，是交付提交里的树，构建页单独看待。
// 顺序沿用 domain.Order 的依赖序，缺项按此顺序点名，才符合「先补上游」的直觉。
var OverviewArtifacts = []Artifact{PRD, Proto, AD, AT, Backlog}

// 制品状态：accepted 表示有已确认版本（就绪），draft 表示只有草稿，missing 表示还没影。
const (
	ArtifactReady   = "accepted"
	ArtifactDraft   = "draft"
	ArtifactMissing = "missing"
)

// ArtifactState 是概览里单个制品的当前状态。
type ArtifactState struct {
	T     Artifact `json:"t"`
	V     string   `json:"v,omitempty"` // 选中的版本号；空 = 还没有任何版本
	St    string   `json:"st"`          // accepted | draft | missing
	Ready bool     `json:"ready"`       // 有 accepted 版本即为就绪
}

// UnitOverview 是某个交付单元在概览里的摘要。
type UnitOverview struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Kind      string          `json:"kind"`
	Head      string          `json:"head,omitempty"` // 最新提交号；空 = 还没发起过交付
	Tag       string          `json:"tag,omitempty"`  // HEAD 上的 tag；空 = 还没进发布池
	Artifacts []ArtifactState `json:"artifacts"`
	Missing   []Artifact      `json:"missing"`           // 五类里还没就绪的，按依赖序
	Backlog   string          `json:"backlog,omitempty"` // 当前 Backlog 版本号（就绪时才填）
	LastRun   string          `json:"lastRun,omitempty"` // 最近一次执行的粗状态
}

// NextStep 是概览给出的「唯一下一步主操作」。action 是稳定标识，label/why 给人看。
type NextStep struct {
	Action string `json:"action"` // create_brd | confirm_brd | create_unit | fill_artifacts | start_delivery | tag | release | done
	Label  string `json:"label"`
	Why    string `json:"why"`
	Unit   string `json:"unit,omitempty"` // 涉及具体单元时填其 id
}

// ArtifactReadiness 把一条制品版本线折成五类制品的当前状态。
//
// 选版本的规则：优先最近一个 accepted（就绪）；否则最近一个非 superseded（草稿）。
// 「最近」按追加顺序取最后一条——投影是按事实顺序 apply 的，切片天然是时间序，
// 这里不引入额外的版本号比较，避免和 NextTag 的 semver 规则分叉。
func ArtifactReadiness(versions map[Artifact][]Version) []ArtifactState {
	out := make([]ArtifactState, 0, len(OverviewArtifacts))
	for _, t := range OverviewArtifacts {
		st := ArtifactState{T: t, St: ArtifactMissing}
		if v, ok := pickLatestVersion(versions[t]); ok {
			st.V = v.V
			st.Ready = v.St == StAccepted
			if st.Ready {
				st.St = ArtifactReady
			} else {
				st.St = ArtifactDraft
			}
		}
		out = append(out, st)
	}
	return out
}

// MissingArtifacts 从制品状态里挑出还没就绪的，保持依赖序。
func MissingArtifacts(states []ArtifactState) []Artifact {
	var out []Artifact
	for _, s := range states {
		if !s.Ready {
			out = append(out, s.T)
		}
	}
	return out
}

// pickLatestVersion 取最近一个 accepted；没有就退到最近一个非 superseded。
func pickLatestVersion(versions []Version) (Version, bool) {
	var lastAccepted, lastAny Version
	var hasAccepted, hasAny bool
	for _, v := range versions {
		if v.St == StSuperseded {
			continue
		}
		lastAny, hasAny = v, true
		if v.St == StAccepted {
			lastAccepted, hasAccepted = v, true
		}
	}
	if hasAccepted {
		return lastAccepted, true
	}
	return lastAny, hasAny
}

// NextStep 按固定优先级算出项目当前唯一该做的那件事。
//
// 顺序体现「先有入口、再拆单元、先补上游、再交付、再固化、再发布」：
// 空项目先建 BRD；没单元先建单元；有缺项按依赖序点名；制品齐了发起交付；
// 有 HEAD 未打 tag 先打 tag；都 tag 了进发布编排；全都发布了就是已交付。
// 同一输入永远同一结论，BFF 不另做判断。
func ComputeNextStep(hasBRD, confirmedBRD bool, units []UnitOverview, hasRelease bool) NextStep {
	if !hasBRD {
		return NextStep{Action: "create_brd", Label: "新建 BRD", Why: "项目还没有 BRD——先有 BRD，才有可拆的交付单元"}
	}
	if !confirmedBRD {
		return NextStep{Action: "confirm_brd", Label: "提交确认 BRD", Why: "请确认已保存的 BRD，作为交付单元的需求输入"}
	}
	if len(units) == 0 {
		return NextStep{Action: "create_unit", Label: "新建交付单元", Why: "有 BRD 但还没有交付单元，先建一个单元承接交付"}
	}
	for _, u := range units {
		if len(u.Missing) > 0 {
			return NextStep{
				Action: "fill_artifacts",
				Label:  "补齐" + ArtifactCN(u.Missing[0]),
				Why:    u.Name + " 还缺 " + joinArtifacts(u.Missing) + "，按依赖序先补上游",
				Unit:   u.ID,
			}
		}
	}
	for _, u := range units {
		if u.Head == "" {
			return NextStep{Action: "start_delivery", Label: "发起交付", Why: u.Name + " 的制品已就绪，还没有一次交付提交", Unit: u.ID}
		}
	}
	for _, u := range units {
		if u.Tag == "" {
			return NextStep{Action: "tag", Label: "打 tag 固化", Why: u.Name + " 已有可交付的 HEAD（" + u.Head + "），打 tag 后才能进发布编排", Unit: u.ID}
		}
	}
	if !hasRelease {
		return NextStep{Action: "release", Label: "发布编排", Why: "单元都已打 tag，下一步是把它们编进一个发布批次"}
	}
	return NextStep{Action: "done", Label: "已交付", Why: "单元都已打 tag 并发布；可在需求池发起新一轮"}
}

// ArtifactCN 给制品类型一个中文名，用于提示文案。
func ArtifactCN(a Artifact) string {
	switch a {
	case PRD:
		return "PRD"
	case BRDRef:
		// BRD 不是交付制品，但 AI 草稿的 DF 里会引用它（Gitee #IL2RJF），
		// 提示文案要能把它和单元制品分开念。
		return "BRD"
	case Proto:
		return "原型"
	case AD:
		return "AD"
	case AT:
		return "AT"
	case Backlog:
		return "Backlog"
	case Code:
		return "代码"
	}
	return string(a)
}

func joinArtifacts(a []Artifact) string {
	names := make([]string, 0, len(a))
	for _, x := range a {
		names = append(names, ArtifactCN(x))
	}
	return strings.Join(names, "、")
}
