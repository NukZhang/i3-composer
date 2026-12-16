package domain

import (
	"fmt"
	"strings"
)

// 单元级 PRD / AD / AT 的 AI 生成草稿（Gitee #IL2RJF）。
//
// 这一层只放两件纯判断，不碰 IO、不读时钟：
//   - BRDRef：在「衍生自」（DF）里指代项目 BRD 版本的类型。BRD 不是交付制品
//     （不在 Order / PlanArtifacts 里，也没有提交树里的位置），但 AI 生成的
//     草稿必须留下「基于哪一版已确认 BRD」，否则「BRD 更新后草案过期」没有判据。
//   - StaleAIInputs：按 DF 与上游现状对照，给出哪几条输入已经换了版本。
//     结论只在读的时候算，账本里不写「过期」——历史不能被后来的事实改写。

// BRDRef 是 DF 引用里指代项目 BRD 版本的类型。
//
// 它与 Artifact 同类型是为了复用 domain.Ref（DF 本来就是 []Ref），
// 但它不是制品：Artifact.Valid() 对它返回 false，Order / DeriveRefs 都不会遍历到它。
const BRDRef Artifact = "brd"

// StaleAIInput 是一条「生成时锁定的上游版本」与现状的对照。
//
// Current 为空表示现在找不到可用的上游版本（例如那版之后又被取消确认、
// 或单元里已没有 accepted 的 PRD）：这也是过期，而且要说清是「现在没有」，
// 不能悄悄按「没变化」处理。
type StaleAIInput struct {
	T       Artifact `json:"t"`
	V       string   `json:"v"`
	Current string   `json:"current,omitempty"`
}

// StaleAIInputs 返回 DF 里已经过期的上游引用（保持 DF 顺序）。
//
// upstream 由调用方给出某个上游「现在」的版本：BRD 取已确认版本，
// PRD / AD 取最新 accepted 版本。本包不碰 IO，所以判定可复算。
func StaleAIInputs(df []Ref, upstream func(Artifact) (string, bool)) []StaleAIInput {
	var out []StaleAIInput
	for _, d := range df {
		if d.V == "" {
			continue
		}
		current, ok := upstream(d.T)
		if ok && current == d.V {
			continue
		}
		out = append(out, StaleAIInput{T: d.T, V: d.V, Current: current})
	}
	return out
}

// AI 草稿质量判定用的常量（Gitee #IL2RJF）。
//
// 阈值写在这里而不是散在 BFF 里：页面、文档与单测引用同一组数字，
// 改一个数就同时改了判定与说明。口径是「能被人接着改」的最低门槛，
// 不是「写得好」的评分：
//   - AIDraftMinHeadings：至少 3 个二级标题（`## `）。只有一两节的输出
//     通常是模型把要求复述了一遍，撑不起一份可编辑的方案；
//   - AIDraftMinBodyRunes：去掉标题行与空白后至少 300 字。低于这个量级的正文
//     基本是提纲，人拿到手还要从零写；
//   - AIDraftMinAChecks：AT 至少要能被 ChecksFromAT 识别出 1 条 AT-/AC- 用例，
//     否则这份 AT 进不了验收台，等于没生成；
//   - AIDraftMinContracts：AD 抽出的组件 / 接口 / 事件 / 数据模型合计至少 1 项。
//     四项全空说明正文只是泛泛而谈，AD 结构化那一页会显示「判不了」。
const (
	AIDraftMinHeadings  = 3
	AIDraftMinBodyRunes = 300
	AIDraftMinAChecks   = 1
	AIDraftMinContracts = 1
)

// AIDraftRefusalMarkers 是模型「没做这件事」的开头话术。
//
// 只认句首（去掉空白与前导标点后）：正文中间出现「抱歉」是正常行文
// （例如错误提示文案），不能因为一句话就判整篇是拒答。
var AIDraftRefusalMarkers = []string{
	"抱歉", "对不起", "很抱歉", "无法生成", "无法为您", "我不能", "我无法",
	"sorry", "i'm sorry", "i cannot", "i can't", "as an ai",
}

// AIDraftPlaceholderMarkers 是「模型写了但没写内容」的占位话术。
//
// 中文按子串认（这些词在正常行文里不会出现）；英文按整词认，
// 否则「todos」「TBD-ish」之类的正文会被误判。
var AIDraftPlaceholderMarkers = []string{
	"此处省略", "以下省略", "（略）", "(略)", "待补充", ScaffoldNotice,
}

// AIDraftProblems 判定一份模型输出是否达到生成草稿的门槛，返回不达标项。
//
// 空切片表示达标。判定顺序有意义：先说「什么都没拿到」，再说「拿到的不是文档」，
// 最后才说结构与内容量——一口气列 5 条只会让人不知道先修哪一条。
//
// 它只做判断，不落账：调用方拿到非空结果时就把真实原因回给页面，账本里不留版本。
func AIDraftProblems(text string, t Artifact) []string {
	body := strings.TrimSpace(text)
	if body == "" {
		return []string{"模型输出为空"}
	}
	head := strings.ToLower(strings.TrimLeft(body, " \t\r\n#>*-"))
	for _, marker := range AIDraftRefusalMarkers {
		if strings.HasPrefix(head, marker) {
			return []string{"模型没有生成文档，而是拒答（开头是「" + truncateRunesForDomain(body, 40) + "」）"}
		}
	}
	for _, marker := range AIDraftPlaceholderMarkers {
		if strings.Contains(strings.ToLower(body), strings.ToLower(marker)) {
			return []string{"输出含占位话术「" + marker + "」，不是可交付的正文"}
		}
	}
	for _, word := range []string{"todo", "tbd"} {
		if containsWord(strings.ToLower(body), word) {
			return []string{"输出含占位话术「" + strings.ToUpper(word) + "」，不是可交付的正文"}
		}
	}
	var problems []string
	if n := countMarkdownH2(body); n < AIDraftMinHeadings {
		problems = append(problems, fmt.Sprintf("只有 %d 个二级标题，至少 %d 个", n, AIDraftMinHeadings))
	}
	if n := countBodyRunes(body); n < AIDraftMinBodyRunes {
		problems = append(problems, fmt.Sprintf("正文只有 %d 字，至少 %d 字", n, AIDraftMinBodyRunes))
	}
	switch t {
	case AT:
		if n := len(ChecksFromAT(body)); n < AIDraftMinAChecks {
			problems = append(problems, fmt.Sprintf("抽不出 AT-/AC- 验收用例（识别到 %d 条，至少 %d 条）", n, AIDraftMinAChecks))
		}
	case AD:
		c, _ := ExtractADStructure(body, "")
		n := len(c.Components) + len(c.APIs) + len(c.Events) + len(c.Entities)
		if n < AIDraftMinContracts {
			problems = append(problems, fmt.Sprintf("抽不出组件 / 接口 / 事件 / 数据模型（合计 %d 项，至少 %d 项）", n, AIDraftMinContracts))
		}
	}
	return problems
}

// countMarkdownH2 数二级标题（`## xxx`）的个数；围栏代码块里的 `##` 不算。
func countMarkdownH2(md string) int {
	n := 0
	fence := ""
	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			continue
		}
		if strings.HasPrefix(line, "## ") || line == "##" {
			n++
		}
	}
	return n
}

// countBodyRunes 数正文的非空白字符数：标题行不算，它们只描述结构。
func countBodyRunes(md string) int {
	n := 0
	fence := ""
	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
				continue
			}
		} else if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		n += len([]rune(strings.Join(strings.Fields(line), "")))
	}
	return n
}

func truncateRunesForDomain(s string, max int) string {
	rs := []rune(strings.TrimSpace(s))
	if len(rs) <= max {
		return string(rs)
	}
	return string(rs[:max]) + "…"
}

// containsWord 判整词出现：前后都不能是字母数字。
//
// 用它而不是子串匹配，是因为 TODO / TBD 这类词很容易出现在正文中间的
// 模型名、字段名或链接里；按子串判会把正常内容判成占位。
func containsWord(text, word string) bool {
	for i := 0; ; {
		j := strings.Index(text[i:], word)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(word)
		leftOK := start == 0 || !isWordByte(text[start-1])
		rightOK := end == len(text) || !isWordByte(text[end])
		if leftOK && rightOK {
			return true
		}
		i = start + 1
	}
}

func isWordByte(b byte) bool {
	return b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// UnwrapMarkdownFence 去掉「整篇被一个代码围栏包住」的外层围栏。
//
// 模型常把整份 markdown 塞进 ```markdown … ```；落账要的是正文本身，
// 保留围栏会让版本线里的正文变成一段代码。只在首行围栏与末行围栏成对时剥掉，
// 正文内部的代码块不受影响。
func UnwrapMarkdownFence(text string) string {
	trimmed := strings.TrimSpace(text)
	lines := strings.Split(trimmed, "\n")
	if len(lines) < 3 {
		return trimmed
	}
	first := strings.TrimSpace(lines[0])
	if !strings.HasPrefix(first, "```") && !strings.HasPrefix(first, "~~~") {
		return trimmed
	}
	last := strings.TrimSpace(lines[len(lines)-1])
	if last != "```" && last != "~~~" {
		return trimmed
	}
	inner := strings.Join(lines[1:len(lines)-1], "\n")
	// 内部还出现同种围栏的收尾，说明外层不是唯一一对：原样返回，不猜。
	if strings.Contains(inner, last) {
		return trimmed
	}
	return strings.TrimSpace(inner)
}
