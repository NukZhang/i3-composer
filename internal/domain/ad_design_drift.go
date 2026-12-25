package domain

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// 两段式 AD 的契约粒度常量（Gitee #IL5UIB）。
const (
	ADStageScopeMacroSkeleton = "macro_skeleton"
	ADStageScopePBCDetail     = "pbc_detail"
	ADStageScopeFull          = "full"
)

// IsMacroSkeleton 判一份 ADContract 是否为阶段一宏观战略骨架（尚未生成 C–F 详细设计）。
// 若用户在骨架上已经手写或生成了聚合/表/接口/组件，则不再视为纯空壳。
func (c ADContract) IsMacroSkeleton() bool {
	if strings.TrimSpace(c.StageScope) != ADStageScopeMacroSkeleton {
		return false
	}
	return len(c.Aggregates) == 0 && len(c.Tables) == 0 && len(c.APIs) == 0 && len(c.Components) == 0
}

// ADUpstreamDrift 描述当前 PBC 详细 AD 所依据的上游版本与当前最新上游之间的漂移结论（#IL5UIB）。
type ADUpstreamDrift struct {
	Stale        bool              `json:"stale"`
	Reasons      []string          `json:"reasons,omitempty"`
	Recorded     *ADSourceVersions `json:"recorded,omitempty"`
	Current      *ADSourceVersions `json:"current,omitempty"`
	PRDStale     bool              `json:"prdStale,omitempty"`
	ATStale      bool              `json:"atStale,omitempty"`
	ProtoStale   bool              `json:"protoStale,omitempty"`
	BRDStale     bool              `json:"brdStale,omitempty"`
	MacroADStale bool              `json:"macroAdStale,omitempty"`
}

// DetectADUpstreamDrift 比对当前 AD 记录的上游版本（SourceVersions + DF 兜底）与当前最新上游版本。
//
// 纯函数：不读时钟、不读账本。
// 宏观骨架（isMacroSkeleton=true）尚未生成详细 AD，不报「漂移」（由上游就绪条引导生成）。
func DetectADUpstreamDrift(isMacroSkeleton bool, recorded, current *ADSourceVersions, df []Ref) ADUpstreamDrift {
	out := ADUpstreamDrift{Recorded: recorded, Current: current}
	if isMacroSkeleton || current == nil {
		return out
	}
	rec := ADSourceVersions{}
	hasRecorded := false
	if recorded != nil {
		rec = *recorded
		hasRecorded = true
	}
	// 兼容旧版未记录 SourceVersions 的 AD：从 DF 补齐 prd / proto / at 版本参考。
	for _, r := range df {
		v := strings.TrimSpace(r.V)
		if v == "" {
			continue
		}
		switch r.T {
		case PRD:
			if rec.PRD == "" {
				rec.PRD = v
			}
		case AT:
			if rec.AT == "" {
				rec.AT = v
			}
		case Proto:
			if rec.Proto == "" {
				rec.Proto = v
			}
		}
	}
	if !hasRecorded && rec.PRD == "" && rec.AT == "" && rec.Proto == "" && rec.BRD == "" && rec.MacroRunID == "" {
		return out
	}

	curPRD := strings.TrimSpace(current.PRD)
	curPRDDigest := strings.TrimSpace(current.PRDDigest)
	if curPRD != "" {
		if hasRecorded && rec.PRD == "" {
			out.PRDStale = true
			out.Reasons = append(out.Reasons, fmt.Sprintf("已新增 PRD %s（当前详细 AD 生成时未包含 PRD）", curPRD))
		} else if rec.PRD != "" && (rec.PRD != curPRD || (rec.PRDDigest != "" && curPRDDigest != "" && rec.PRDDigest != curPRDDigest)) {
			out.PRDStale = true
			out.Reasons = append(out.Reasons, fmt.Sprintf("PRD 已更新至 %s（当前 AD 基于 %s 生成）", curPRD, rec.PRD))
		}
	}

	curAT := strings.TrimSpace(current.AT)
	curATDigest := strings.TrimSpace(current.ATDigest)
	if curAT != "" {
		if hasRecorded && rec.AT == "" {
			out.ATStale = true
			out.Reasons = append(out.Reasons, fmt.Sprintf("已新增 AT %s（当前详细 AD 生成时未包含 AT）", curAT))
		} else if rec.AT != "" && (rec.AT != curAT || (rec.ATDigest != "" && curATDigest != "" && rec.ATDigest != curATDigest)) {
			out.ATStale = true
			out.Reasons = append(out.Reasons, fmt.Sprintf("AT 已更新至 %s（当前 AD 基于 %s 生成）", curAT, rec.AT))
		}
	}

	curProto := strings.TrimSpace(current.Proto)
	curProtoDigest := strings.TrimSpace(current.ProtoDigest)
	if curProto != "" {
		if hasRecorded && rec.Proto == "" {
			out.ProtoStale = true
			out.Reasons = append(out.Reasons, fmt.Sprintf("已新增原型 %s（当前详细 AD 生成时未包含原型）", curProto))
		} else if rec.Proto != "" && (rec.Proto != curProto || (rec.ProtoDigest != "" && curProtoDigest != "" && rec.ProtoDigest != curProtoDigest)) {
			out.ProtoStale = true
			out.Reasons = append(out.Reasons, fmt.Sprintf("原型已更新至 %s（当前 AD 基于 %s 生成）", curProto, rec.Proto))
		}
	}

	curBRD := strings.TrimSpace(current.BRD)
	curBRDDigest := strings.TrimSpace(current.BRDDigest)
	if curBRD != "" && rec.BRD != "" && (rec.BRD != curBRD || (rec.BRDDigest != "" && curBRDDigest != "" && rec.BRDDigest != curBRDDigest)) {
		out.BRDStale = true
		out.Reasons = append(out.Reasons, fmt.Sprintf("项目 BRD 已更新至 %s（当前 AD 基于 %s 生成）", curBRD, rec.BRD))
	}

	curMacro := strings.TrimSpace(current.MacroRunID)
	if curMacro != "" && rec.MacroRunID != "" && rec.MacroRunID != curMacro {
		out.MacroADStale = true
		out.Reasons = append(out.Reasons, fmt.Sprintf("项目宏观 AD 已更新为 %s（当前 AD 基于 %s 生成）", curMacro, rec.MacroRunID))
	}

	out.Stale = len(out.Reasons) > 0
	return out
}

// BuildPBCProtoSummaryFromHTML 从上传的静态 HTML 原型中提取精简结构摘要（页面标题、标题层级、
// 按钮操作、表单字段与表格列名），并严格控制字符数避免撑爆阶段 D2 提示词上下文。
func BuildPBCProtoSummaryFromHTML(fileName string, raw []byte, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 3000
	}
	doc, err := html.Parse(strings.NewReader(string(raw)))
	if err != nil {
		return fmt.Sprintf("原型文件：%s（HTML 解析失败，仅记录文件名）", strings.TrimSpace(fileName))
	}
	var title string
	headings := []string{}
	buttons := []string{}
	inputs := []string{}
	columns := []string{}
	seen := map[string]bool{}
	addUniq := func(dst *[]string, kind, text string, limit int) {
		text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
		if text == "" || len(*dst) >= limit {
			return
		}
		if utf8.RuneCountInString(text) > 48 {
			text = string([]rune(text)[:48]) + "…"
		}
		key := kind + "|" + text
		if seen[key] {
			return
		}
		seen[key] = true
		*dst = append(*dst, text)
	}
	var textContent func(*html.Node) string
	textContent = func(n *html.Node) string {
		if n == nil {
			return ""
		}
		if n.Type == html.TextNode {
			return n.Data
		}
		if n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style") {
			return ""
		}
		var sb strings.Builder
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			sb.WriteString(" ")
			sb.WriteString(textContent(c))
		}
		return sb.String()
	}
	attrVal := func(n *html.Node, name string) string {
		for _, a := range n.Attr {
			if strings.EqualFold(a.Key, name) {
				return strings.TrimSpace(a.Val)
			}
		}
		return ""
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil {
			return
		}
		if n.Type == html.ElementNode {
			switch strings.ToLower(n.Data) {
			case "script", "style", "svg":
				return
			case "title":
				if title == "" {
					title = strings.Join(strings.Fields(textContent(n)), " ")
				}
			case "h1", "h2", "h3", "h4":
				addUniq(&headings, "h", textContent(n), 24)
			case "button":
				addUniq(&buttons, "btn", textContent(n), 24)
			case "a":
				if cls := strings.ToLower(attrVal(n, "class")); strings.Contains(cls, "btn") || strings.Contains(cls, "nav") || strings.Contains(cls, "tab") {
					addUniq(&buttons, "btn", textContent(n), 24)
				}
			case "th":
				addUniq(&columns, "th", textContent(n), 28)
			case "label":
				addUniq(&inputs, "in", textContent(n), 28)
			case "input", "select", "textarea":
				lbl := firstNonEmptyStr(attrVal(n, "placeholder"), attrVal(n, "aria-label"), attrVal(n, "name"))
				if lbl != "" {
					addUniq(&inputs, "in", lbl, 28)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	var b strings.Builder
	if strings.TrimSpace(fileName) != "" {
		fmt.Fprintf(&b, "原型文件：%s", strings.TrimSpace(fileName))
		if title != "" {
			fmt.Fprintf(&b, "（页面标题：%s）", title)
		}
		b.WriteString("\n")
	} else if title != "" {
		fmt.Fprintf(&b, "页面标题：%s\n", title)
	}
	if len(headings) > 0 {
		fmt.Fprintf(&b, "- 页面与分区标题：%s\n", strings.Join(headings, " / "))
	}
	if len(columns) > 0 {
		fmt.Fprintf(&b, "- 表格列/展示字段：%s\n", strings.Join(columns, "、"))
	}
	if len(inputs) > 0 {
		fmt.Fprintf(&b, "- 表单与筛选字段：%s\n", strings.Join(inputs, "、"))
	}
	if len(buttons) > 0 {
		fmt.Fprintf(&b, "- 主要操作与导航：%s\n", strings.Join(buttons, "、"))
	}
	res := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(res) > maxRunes {
		res = string([]rune(res)[:maxRunes]) + "…"
	}
	return res
}

func firstNonEmptyStr(vs ...string) string {
	for _, v := range vs {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
