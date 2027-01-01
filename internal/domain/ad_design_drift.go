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

// BuildPBCProtoSummaryFromHTML 从上传的静态 HTML 原型中提取精简但高价值的界面语义摘要
// （页面标题、导航与页签、表格展示列、表单输入项、筛选条件与下拉选项、状态标签、主要操作按钮），
// 剥离 <script>/<style>/<svg>/<noscript> 噪音并严格控制字符数避免撑爆模型上下文（#IL5UIB）。
func BuildPBCProtoSummaryFromHTML(fileName string, raw []byte, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 3500
	}
	doc, err := html.Parse(strings.NewReader(string(raw)))
	if err != nil {
		return fmt.Sprintf("原型文件：%s（HTML 解析失败，仅记录文件名）", strings.TrimSpace(fileName))
	}
	var title string
	headings := []string{}
	navTabs := []string{}
	columns := []string{}
	inputs := []string{}
	filters := []string{}
	statuses := []string{}
	buttons := []string{}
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
		if n.Type == html.ElementNode {
			switch strings.ToLower(n.Data) {
			case "script", "style", "svg", "noscript":
				return ""
			}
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
	hasClassToken := func(cls string, needles ...string) bool {
		low := strings.ToLower(cls)
		for _, k := range needles {
			if strings.Contains(low, k) {
				return true
			}
		}
		return false
	}
	var walk func(*html.Node, bool)
	walk = func(n *html.Node, inNav bool) {
		if n == nil {
			return
		}
		nextNav := inNav
		if n.Type == html.ElementNode {
			tag := strings.ToLower(n.Data)
			cls := attrVal(n, "class")
			role := strings.ToLower(attrVal(n, "role"))
			switch tag {
			case "script", "style", "svg", "noscript":
				return
			case "title":
				if title == "" {
					title = strings.Join(strings.Fields(textContent(n)), " ")
				}
			case "nav":
				nextNav = true
			case "h1", "h2", "h3", "h4":
				addUniq(&headings, "h", textContent(n), 24)
			case "th":
				addUniq(&columns, "th", textContent(n), 32)
			case "label":
				addUniq(&inputs, "in", textContent(n), 32)
			case "select":
				lbl := firstNonEmptyStr(attrVal(n, "aria-label"), attrVal(n, "title"), attrVal(n, "name"))
				opts := []string{}
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.ElementNode && strings.EqualFold(c.Data, "option") {
						ot := strings.Join(strings.Fields(textContent(c)), " ")
						if ot != "" && len(opts) < 8 {
							opts = append(opts, ot)
						}
					}
				}
				if lbl != "" || len(opts) > 0 {
					entry := lbl
					if len(opts) > 0 {
						if entry != "" {
							entry += "(" + strings.Join(opts, "/") + ")"
						} else {
							entry = strings.Join(opts, "/")
						}
					}
					addUniq(&filters, "flt", entry, 20)
				}
			case "input", "textarea":
				typ := strings.ToLower(attrVal(n, "type"))
				if typ == "submit" || typ == "button" {
					addUniq(&buttons, "btn", firstNonEmptyStr(attrVal(n, "value"), attrVal(n, "aria-label")), 28)
					break
				}
				lbl := firstNonEmptyStr(attrVal(n, "placeholder"), attrVal(n, "aria-label"), attrVal(n, "title"), attrVal(n, "name"))
				if lbl != "" {
					if typ == "search" || hasClassToken(cls, "search", "filter", "query") {
						addUniq(&filters, "flt", lbl, 20)
					} else {
						addUniq(&inputs, "in", lbl, 32)
					}
				}
			case "button":
				if role == "tab" || hasClassToken(cls, "tab", "nav-item", "menu-item") || inNav {
					addUniq(&navTabs, "nav", textContent(n), 24)
				} else {
					addUniq(&buttons, "btn", textContent(n), 28)
				}
			case "a":
				if role == "tab" || hasClassToken(cls, "tab", "nav", "menu") || inNav {
					addUniq(&navTabs, "nav", textContent(n), 24)
				} else if role == "button" || hasClassToken(cls, "btn", "action") {
					addUniq(&buttons, "btn", textContent(n), 28)
				}
			case "span", "div", "li":
				if role == "tab" || hasClassToken(cls, "tab-item", "nav-item", "menu-item") {
					addUniq(&navTabs, "nav", textContent(n), 24)
				} else if role == "button" {
					addUniq(&buttons, "btn", textContent(n), 28)
				} else if attrVal(n, "data-status") != "" || hasClassToken(cls, "status", "badge", "tag", "pill", "state") {
					txt := strings.Join(strings.Fields(textContent(n)), " ")
					if txt != "" && utf8.RuneCountInString(txt) <= 16 {
						addUniq(&statuses, "st", txt, 24)
					}
				}
			}
			if role == "tablist" || hasClassToken(cls, "tabs", "tablist", "sidebar", "nav-list") {
				nextNav = true
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, nextNav)
		}
	}
	walk(doc, false)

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
	if len(navTabs) > 0 {
		fmt.Fprintf(&b, "- 导航与页签：%s\n", strings.Join(navTabs, " / "))
	}
	if len(headings) > 0 {
		fmt.Fprintf(&b, "- 页面与分区标题：%s\n", strings.Join(headings, " / "))
	}
	if len(columns) > 0 {
		fmt.Fprintf(&b, "- 表格列/展示字段：%s\n", strings.Join(columns, "、"))
	}
	if len(inputs) > 0 {
		fmt.Fprintf(&b, "- 表单字段与输入项：%s\n", strings.Join(inputs, "、"))
	}
	if len(filters) > 0 {
		fmt.Fprintf(&b, "- 筛选条件与选项：%s\n", strings.Join(filters, "、"))
	}
	if len(statuses) > 0 {
		fmt.Fprintf(&b, "- 状态标签：%s\n", strings.Join(statuses, "、"))
	}
	if len(buttons) > 0 {
		fmt.Fprintf(&b, "- 主要操作按钮：%s\n", strings.Join(buttons, "、"))
	}
	semantic := ParsePrototypeSemantic(fileName, raw)
	fmt.Fprintf(&b, "- 主题令牌：浅色 %d、深色 %d，页面数：%d，零 CDN：%t\n", len(semantic.Themes.Light), len(semantic.Themes.Dark), len(semantic.Pages), semantic.ZeroCDNPassed)
	for _, page := range semantic.Pages {
		var keys []string
		for _, m := range page.MetricFields {
			keys = append(keys, m.Key)
		}
		fmt.Fprintf(&b, "- %s %s 抽屉栈：%d，G-05 监测指标：%s\n", page.PageID, page.Route, page.DrawerDepth, strings.Join(keys, "、"))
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
