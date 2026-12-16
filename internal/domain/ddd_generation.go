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
// 返回的每条都是「不能生成」的具体原因（Block 恒为 true，便于与 ADIssue 同一套展示）；
// 没有阻断时返回空表。registryKnown=false 表示读不到单元登记（比如没有账本），
// 这时跨单元依赖判不了：只给提示，不拦生成（宪法 II：缺证据不判绿，也不当违规）。
func ValidateADContractForCodegen(unit string, c ADContract, registered map[string]bool, registryKnown bool) []ADIssue {
	out := []ADIssue{}
	add := func(where, text string) { out = append(out, ADIssue{Block: true, Where: where, Text: text}) }

	// 先复用确认阶段的口径：路径非法、方法不认识、重复登记、自依赖等。
	for _, i := range BlockingADIssues(ValidateADContract(unit, c)) {
		out = append(out, i)
	}

	// 实体写了名字却没有字段：推导不出领域结构，这是「缺字段」里最直接的一种。
	// 整个契约一个实体都没有不算缺字段（已有契约的单元可能只声明接口），
	// 这时生成一个空的领域包并在 README 里写明「契约没给数据模型」。
	for _, ent := range c.Entities {
		name := strings.TrimSpace(ent.Name)
		if name == "" {
			continue
		}
		if len(ent.Fields) == 0 {
			add("数据模型", "实体 "+name+" 没有字段，生成不出领域层结构")
		}
	}

	// 错误码：同一个接口里重复、或同一个码在不同接口里含义相左，都不能生成常量表——
	// 常量是唯一的，两套含义会互相覆盖。
	errMeaning := map[string]string{}
	errWhere := map[string]string{}
	for _, a := range c.APIs {
		key := strings.ToUpper(strings.TrimSpace(a.Method)) + " " + strings.TrimSpace(a.Path)
		seen := map[string]bool{}
		for _, e := range a.Errors {
			code := strings.TrimSpace(e.Code)
			if code == "" {
				continue
			}
			if seen[code] {
				add("接口", "接口 "+key+" 的错误码 "+code+" 重复出现，无法生成错误码常量")
				continue
			}
			seen[code] = true
			meaning := strings.TrimSpace(e.Meaning)
			if prev, ok := errMeaning[code]; ok && prev != meaning {
				add("接口", fmt.Sprintf("错误码 %s 在 %s 与 %s 里含义不一致（%q / %q）", code, errWhere[code], key, prev, meaning))
				continue
			}
			errMeaning[code] = meaning
			errWhere[code] = key
		}
	}

	for _, e := range c.Events {
		topic := strings.TrimSpace(e.Topic)
		if topic == "" {
			continue
		}
		if strings.TrimSpace(e.Direction) == "" {
			add("事件", "事件 "+topic+" 没写方向（pub / sub），生成不出发布还是订阅骨架")
		}
	}

	if len(c.APIs) > 0 {
		for _, a := range c.APIs {
			key := strings.ToUpper(strings.TrimSpace(a.Method)) + " " + strings.TrimSpace(a.Path)
			if strings.TrimSpace(a.Method) == "" || strings.TrimSpace(a.Path) == "" {
				continue
			}
			if strings.TrimSpace(a.Request) == "" && strings.TrimSpace(a.Response) == "" {
				add("接口", "接口 "+key+" 的入参与出参都没写，生成不出 DTO 骨架")
			}
		}
	}

	for _, d := range c.Dependencies {
		target := strings.TrimSpace(d.Unit)
		if target == "" || target == strings.TrimSpace(unit) {
			continue // 空目标与自依赖已由 ValidateADContract 判过
		}
		if !registryKnown {
			out = append(out, ADIssue{Where: "依赖",
				Text: "依赖 " + target + "：读不到单元登记，是否登记判不了（生成继续，但契约里这条依赖没有被核过）"})
			continue
		}
		if !registered[target] {
			add("依赖", "依赖 "+target+"：单元登记里没有这个单元，跨单元只能依赖已登记单元")
		}
	}
	return out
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
