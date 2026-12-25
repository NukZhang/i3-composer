// Package domain 是 L3 的「判断」层：纯函数，不读时钟、不读环境、不碰 IO。
//
// 对应原型 i3-composer v2.1 的内核约束：
//   - 事实日志唯一权威  → 本包不产生事实，只对给定快照给出判断
//   - 判断是纯函数      → 入参即全部输入，同样输入必然同样输出
//   - 投影可重建        → 所有判断都基于 (版本线, 提交线)，两者都能从日志重放
package domain

import (
	"fmt"
	"slices"
)

// Artifact 是制品类型。顺序即依赖顺序，不能在别处另行定义一份。
type Artifact string

const (
	PRD     Artifact = "prd"
	Proto   Artifact = "proto"
	AD      Artifact = "ad"
	AT      Artifact = "at"
	Backlog Artifact = "backlog"
	Code    Artifact = "code"
)

// Order 是制品的固定解析顺序（PRD → 原型 → AD → AT → Backlog → 代码）。
var Order = []Artifact{PRD, Proto, AD, AT, Backlog, Code}

// PlanArtifacts 是「方案」页展示的制品（原型单独一页，代码在构建页）。
var PlanArtifacts = []Artifact{PRD, AD, AT, Backlog}

func (a Artifact) Valid() bool {
	for _, x := range Order {
		if x == a {
			return true
		}
	}
	return false
}

func (a Artifact) String() string { return string(a) }

// Version 状态。superseded 表示被同制品更新版本取代的草稿。
const (
	StDraft      = "draft"
	StAccepted   = "accepted"
	StSuperseded = "superseded"
)

const SourceManual = "手动编辑"
const SourceManualUpload = "手动上传"
const SourceManualImport = "手动导入"
const SourceSpecGenerated = "规格生成"
const SourceDSHGenerated = "DSH · 规格生成"
const SourceAIRework = "AI 研发整改"

// SourceAIDraft 是单元级 PRD / AD / AT 由 AI 生成草稿的来源（Gitee #IL2RJF）。
//
// 为什么不复用 SourceSpecGenerated：那是工作项级 Spec Kit 的产出（spec.md / plan.md
// 随规格交付落成制品），走的是另一条链路；混用之后，页面和准入都分不清
// 「这一版是照着 Story 规格生成的」还是「这一版是照着已确认 BRD 生成的」。
//
// 这个来源永远伴随 St=draft：AI 只出草稿，确认仍由人走既有确认路径。
// 它不是人工来源（IsManualSource 对它返回 false）：机器写的验收口径不能
// 当成「人确认过的正文」，否则准入就是自己给自己发合格证。
const SourceAIDraft = "AI 生成"

// BRD 从外部连接器拉取的来源（Gitee #IL2RJ7）。
//
// 分两个词而不是合成一个：WorkBuddy 是本单唯一指定要接的系统，来源就写它；
// 其余通用 HTTP 连接器不冒充 WorkBuddy，标「连接器拉取」。两者都不是人工来源，
// IsManualSource 对它们返回 false——机器拉回来的东西不能当成「人确认过的正文」。
const (
	SourceWorkBuddy     = "WorkBuddy"
	SourceConnectorPull = "连接器拉取"
)

// IsManualSource 判定制品版本是否来自人工维护（在线编辑、文件上传或 Backlog 导入）。
// 流水线生成与收敛、以及入口准入共用这一判据，避免上传或导入的制品被当作机器模板占位覆盖。
//
// AI 生成草稿（SourceAIDraft）不在其中：它由模型写字、由人确认后才生效。
// 把它算成人工来源，准入就会把模型写的验收口径当成人的断言（#IL2RJF）。
func IsManualSource(source string) bool {
	return source == SourceManual || source == SourceManualUpload || source == SourceManualImport
}

// Ref 是一条「衍生自」引用：本制品这一版是基于上游哪个版本生成的。
type Ref struct {
	T Artifact `json:"t"`
	V string   `json:"v"`
}

// ArtifactExternal 记录交付单元制品来自外部工具/连接器的出处（用于 MCP 提交幂等与溯源）。
// 仅在外部通道写入时附带；老账本无该字段时反序列化为 nil，重放字节完全兼容。
type ArtifactExternal struct {
	Source  string `json:"source,omitempty"`
	ID      string `json:"id"`
	Version string `json:"version"`
	ReadAt  string `json:"readAt,omitempty"`
}

// Version 是一个制品版本。V 形如 1.0.3。
// At 由调用方传入（本包不读时钟），保证纯函数。
type Version struct {
	T      Artifact `json:"t"`
	V      string   `json:"v"`
	At     string   `json:"at"`
	By     string   `json:"by"`
	Source string   `json:"source"` // 手动 | 生成 | 重算
	DF     []Ref    `json:"df"`
	St     string   `json:"st"`
	Note   string   `json:"note"`
	// Digest 仅代码制品在构建后被回写，用于「镜像与树一致」闸。
	Digest string `json:"digest,omitempty"`
	// 原型 HTML 留在制品库，版本线以同一本账的原件序号引用它。
	PrototypeImportSeq int `json:"prototypeImportSeq,omitempty"`
	// MD / Files 是制品内容：文档类存 md，代码类存文件树。
	// 它们随版本一起进日志，所以「保存草稿」是一件真实的事，不是前端内存。
	MD    string            `json:"md,omitempty"`
	Files map[string]string `json:"files,omitempty"`
	// File 是这一版正文的来源文件名（手动上传或外部导入可选附带）。没有它的版本是编辑出来的。
	File string `json:"file,omitempty"`
	// External 是这一版来自外部通道（如 WorkBuddy MCP）的文档出处与幂等键。
	External *ArtifactExternal `json:"external,omitempty"`
	// Base/Changed 只用于人工修改：基线是保存时读到的版本（提交或上一版草稿），
	// 差异是相对基线变化过的文件路径（按路径排序）。它们回答「这次改了什么」，
	// 而不是拿「从哪一版派生」（DF）冒充改动范围（#IL0GEU）。
	Base    string   `json:"base,omitempty"`
	Changed []string `json:"changed,omitempty"`
	// Structured 是 AD 的结构化契约（Gitee #IL2RJA）。
	//
	// 为什么与 Markdown 同版本落账、而不是另开一条事实：结构化区块描述的是
	// 「这一版 AD 声明了什么」，它和 MD 正文是同一次编辑的两面——分两条事实
	// 就会出现「MD 是 1.0.3、结构是 1.0.1」这种对不上的组合，重放时无法判定
	// 以谁为准。字段放在版本里，老版本没有它就是 omitempty，重放不受影响。
	//
	// 只有 AD 会有它；其它制品的版本即使带上了也不参与任何判定。
	Structured *ADContract `json:"structured,omitempty"`
	// Contract 是代码版本的追溯引用：这一版代码依据哪一版 AD 的**已确认契约**生成（Gitee #IL2RJB）。
	//
	// 为什么不并进 DF：DF 是「引用闭合」闸的判据（CheckCommit / Stale 要求每个 Ref
	// 都在制品树里且与树一致），契约不是树里的制品——它随 AD 同版本落账。塞进 DF
	// 会让每个代码版本被判成「引用未闭合」。单独一个字段，老账本没有它就是
	// omitempty，重放与旧闸眼里的字节都不变。
	//
	// 只有代码制品会有它；契约缺失（回退 AD 正文）时为空，回退原因写在交付说明里。
	Contract *ContractRef `json:"contract,omitempty"`
}

// Tree 是一棵制品树的快照：制品 → 版本号。
type Tree map[Artifact]string

// Latest 从版本线里取最新版本号；没有则返回空串。
func Latest(versions map[Artifact][]Version, t Artifact) string {
	ver, _ := LatestVersion(versions, t)
	return ver.V
}

// LatestVersion 按落账顺序取最新条目。旧账本可能已有并发产生的同号版本。
func LatestVersion(versions map[Artifact][]Version, t Artifact) (Version, bool) {
	vs := versions[t]
	if len(vs) == 0 {
		return Version{}, false
	}
	return vs[len(vs)-1], true
}

// Find 按版本号查找。历史同号条目中优先取未被取代的记录，
// 已接受的早期记录仍可作为旧提交的引用。
func Find(versions map[Artifact][]Version, t Artifact, v string) (Version, bool) {
	var superseded Version
	found := false
	for _, x := range versions[t] {
		if x.V != v {
			continue
		}
		if x.St != StSuperseded {
			return x, true
		}
		superseded, found = x, true
	}
	return superseded, found
}

// DeriveRefs 是原型 dfRule 的纯函数版本，也是「引用闭合」闸的判定依据。
//
// 每一步都只允许引用上游的「最新」版本：这样 stale 检测才是可判定的。
func DeriveRefs(t Artifact, latest func(Artifact) string) []Ref {
	ref := func(x Artifact) Ref { return Ref{T: x, V: latest(x)} }
	switch t {
	case PRD:
		return nil
	case Proto:
		return []Ref{ref(PRD)}
	case AD:
		return []Ref{ref(PRD), ref(Proto)}
	case AT:
		return []Ref{ref(PRD), ref(AD)}
	case Code:
		return []Ref{ref(AT), ref(Backlog)}
	default: // backlog
		return []Ref{ref(AT)}
	}
}

// StaleItem 表示最新版本需要重接引用或重编草稿版本号。
type StaleItem struct {
	T  Artifact `json:"t"`
	V  string   `json:"v"`
	On []Ref    `json:"on"`
}

// Stale 按 Order 返回待收敛制品。旧账本中的同号草稿需要晋版后再入树。
func Stale(versions map[Artifact][]Version) []StaleItem {
	out := make([]StaleItem, 0, len(Order))
	for _, t := range Order {
		cur, ok := LatestVersion(versions, t)
		if !ok {
			continue
		}
		var bad []Ref
		for _, d := range cur.DF {
			if up := Latest(versions, d.T); up != "" && up != d.V {
				bad = append(bad, d)
			}
		}
		line := versions[t]
		duplicate := cur.St == StDraft && slices.ContainsFunc(line[:len(line)-1], func(v Version) bool {
			return v.V == cur.V
		})
		if len(bad) > 0 || duplicate {
			out = append(out, StaleItem{T: t, V: cur.V, On: bad})
		}
	}
	return out
}

// Drafts 返回各制品当前的草稿（每个制品最多一条）。
func Drafts(versions map[Artifact][]Version) []Version {
	out := make([]Version, 0, len(Order))
	for _, t := range Order {
		cur, ok := LatestVersion(versions, t)
		if ok && cur.St == StDraft {
			out = append(out, cur)
		}
	}
	return out
}

// NextVersion 在给定版本号上加一个补丁位：1.0.2 → 1.0.3。
func NextVersion(cur string) (string, error) {
	if cur == "" {
		return "1.0.1", nil
	}
	var major, minor, patch int
	if _, err := fmt.Sscanf(cur, "%d.%d.%d", &major, &minor, &patch); err != nil {
		return "", fmt.Errorf("版本号格式非法 %q：只接受 major.minor.patch", cur)
	}
	return fmt.Sprintf("%d.%d.%d", major, minor, patch+1), nil
}
