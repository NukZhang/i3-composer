package domain

import (
	"fmt"
	"sort"
	"strings"
)

// 代码生成的契约闸与追溯链（Gitee #IL2RJB）。
//
// 本文件只做判断，不生成任何字节：契约能不能拿来生成、生成出来的链怎么记，
// 都在这里定口径；真正的模板在 internal/codegen。
//
// 与 #IL2RJA 的分工：那边管「这份结构能不能被确认」（ValidateADContract，
// 阻断项只问自相矛盾），这边管「已确认的结构能不能拿来生成代码」——多出两条
// 更严的判据：生成的落点必须齐（入参出参、实体字段、事件方向），跨单元依赖
// 必须指向已登记单元。两边都阻断时，生成直接拒绝并逐条点名。

// ValidateADContractForCodegen 是生成阶段的契约闸。
//
// 返回统一入口（闸=codegen）全部诊断，Block 取「它是否拦 codegen 闸」，而不是
// severity 是否等于 block。两者不是一回事：阻止授权的待确认问题 severity 是
// confirm（确认这一步只提示），但它拦授权与生成——按 severity 翻译会把这类问题
// 在生成路径上悄悄放过去，正是 T5 要收的口子。
// 因此返回表里既有阻断项也有提示项（例如读不到单元登记的「判不了」），
// 调用方按 CodegenBlockingADIssues 取阻断。
// registryKnown=false 表示读不到单元登记（比如没有账本），这时跨单元依赖判不了：
// 只给提示，不拦生成（宪法 II：缺证据不判绿，也不当违规）。
//
// 实现自 T5 起委托给统一入口 ValidateADDesignForGate：规则只在 ad_design_gates.go
// 写一份，确认闸、权威判定与生成闸看的是同一套规则，只是筛选范围不同。
// 函数签名保持不变，internal/pipeline 的调用处不受影响。
func ValidateADContractForCodegen(unit string, c ADContract, registered map[string]bool, registryKnown bool) []ADIssue {
	gated := ValidateADDesignForGate(ADGateCodegen, unit, c, registered, registryKnown)
	out := make([]ADIssue, 0, len(gated))
	for _, i := range gated {
		out = append(out, ADIssue{
			Block: adIssueBlocksGate(i, ADGateCodegen),
			Where: adIssueWhere(i),
			Text:  adIssueText(i),
		})
	}
	return out
}

// adIssueBlocksGate 判一条设计诊断是否拦某道闸。
//
// 只认 Blocks：severity 回答「问题多严重」，Blocks 回答「这一步放不放行」。
// Blocks 为空（不是按闸产出的诊断源）时按 severity 兜底，否则任何来源的诊断
// 在这层都会变成「不拦」。
func adIssueBlocksGate(i DesignIssue, gate ADGate) bool {
	for _, g := range i.Blocks {
		if g == string(gate) {
			return true
		}
	}
	if len(i.Blocks) == 0 {
		return i.Severity == ADSeverityBlock
	}
	return false
}

// adIssueWhere 把设计诊断的对象路径换成生成闸的「位置」：带稳定 code 与对象下标，
// 既能让报错点名到具体对象，也便于测试按 code/path 断言而不是按文案。
func adIssueWhere(i DesignIssue) string {
	return i.Code + " @ " + i.Path
}

// adIssueText 是给生成闸的人读文本：诊断原文，必要时补上提示。
func adIssueText(i DesignIssue) string {
	if strings.TrimSpace(i.Hint) == "" {
		return i.Text
	}
	return i.Text + "（" + i.Hint + "）"
}

// CodegenBlockingADIssues 取生成闸的阻断项，顺序稳定（便于逐条点名与单测）。
func CodegenBlockingADIssues(issues []ADIssue) []ADIssue {
	out := make([]ADIssue, 0, len(issues))
	for _, i := range issues {
		if i.Block {
			out = append(out, i)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Where != out[j].Where {
			return out[i].Where < out[j].Where
		}
		return out[i].Text < out[j].Text
	})
	return out
}

// ContractRef 是「这一版代码依据哪一版 AD 的已确认契约生成」的追溯引用（Gitee #IL2RJB）。
//
// 为什么不复用 Version.DF：DF 是「引用闭合」闸的判据（CheckCommit / Stale 要求
// 每个 Ref 的 T 都在制品树里、且与树一致）。契约不是 tree 里的制品——它随 AD
// 同版本落账（Version.Structured）——塞进 DF 会让每个代码版本被判成「引用未闭合」。
// 所以单独一个字段：老账本没有它就是 omitempty，重放与旧闸眼里的字节都不变。
type ContractRef struct {
	// T 恒为 ad：契约不是独立制品，它依附在某一版 AD 上。
	T    Artifact `json:"t"`
	V    string   `json:"v"` // AD 版本号（契约所在那一版）
	Unit string   `json:"unit,omitempty"`
	// By / At 是确认人与确认时间：追溯链到人，而不是只有版本号。
	By string `json:"by,omitempty"`
	At string `json:"at,omitempty"`
}

// Chain 是「代码 ← 契约 ← AD」的一条可读链（页面直接显示这句话）。
func (r ContractRef) Chain() string {
	if strings.TrimSpace(r.V) == "" {
		return "判不了：代码版本没有记下它依据的契约版本"
	}
	by := r.By
	if by == "" {
		by = "—"
	}
	at := r.At
	if at == "" {
		at = "—"
	}
	return fmt.Sprintf("契约 AD %s（%s 于 %s 确认）← AD %s", r.V, by, at, r.V)
}

// ContractRefOf 从一份已确认契约推导追溯引用。
//
// 契约的版本取 ExtractedFrom（抽取自哪一版 AD）；确认人/时间取结构里的值。
// adVersion 是兜底：契约没写 ExtractedFrom（例如手工确认时没带）时用调用方手上的
// 当前 AD 版本——这仍然是事实，不是猜。
func ContractRefOf(unit string, c *ADContract, adVersion string) *ContractRef {
	if c == nil {
		return nil
	}
	v := strings.TrimSpace(c.ExtractedFrom)
	if v == "" {
		v = strings.TrimSpace(adVersion)
	}
	if v == "" {
		return nil
	}
	return &ContractRef{T: AD, V: v, Unit: unit, By: c.ConfirmedBy, At: c.ConfirmedAt}
}
