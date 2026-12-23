package domain

import (
	"regexp"
	"strings"
	"unicode"
)

// BRD Markdown 的结构解析（Gitee #IL48ZS T2）。
//
// 这里只回答「这份材料分成哪些章节、每个章节里有哪些列表项/段落/表格行」，
// 不判断字数多少算需求。分出来之后再按章节类型决定算哪类事实（见 brd_facts.go）。
//
// 为什么不用现成的 Markdown 解析库：仓库没有引入第三方解析器的先例，
// 而 BRD 只需要标题、列表、段落、表格四样；自己写一份能把「哪些行被跳过、
// 为什么跳过」写清楚，比引一个带不确定行为的 AST 更容易解释给人听。

// brdHeadingRe 认 ATX 标题（# 到 ######）。行尾的 # 是可选的闭合写法。
var brdHeadingRe = regexp.MustCompile(`^(#{1,6})[ \t]+(.*?)[ \t]*#*[ \t]*$`)

// brdFenceRe 认代码围栏。围栏内的内容一律不产出事实：里面通常是示例代码、
// JSON 或日志，把它们当需求会直接造成编造。
var brdFenceRe = regexp.MustCompile("^[ \t]{0,3}(`{3,}|~{3,})")

// brdListRe 认无序列表（- * +）与常见中文有序列表（1. / 1) / 1、 / （1））。
// 只认行首带缩进的写法；「2024 年目标」这类正文不会被误判成列表项。
var brdListRe = regexp.MustCompile(`^([ \t]*)((?:[-*+])[ \t]+|\d{1,3}[.)][ \t]+|（\d{1,3}）[ \t]*|\d{1,3}、[ \t]*)(.*)$`)

// brdHRule 认分隔线（---、***、___ 及带空格写法）。
//
// 不用正则：Go 的 RE2 不支持反向引用，`(.)\1` 这种写法编译期就 panic。
// 手写判据也更直白：去掉空格后至少三个字符、且全同一个字符。
func brdHRule(s string) bool {
	s = strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	s = strings.ReplaceAll(s, "\t", "")
	if len(s) < 3 {
		return false
	}
	c := s[0]
	if c != '-' && c != '*' && c != '_' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] != c {
			return false
		}
	}
	return true
}

// brdHTMLTagRe 匹配行内 HTML 标签。BRD 里贴表格、换行标签很常见，
// 标签本身不是业务内容，必须去掉；标签里的文字保留。
var brdHTMLTagRe = regexp.MustCompile(`<[^>]*>`)

// brdLinkRe 认 Markdown 链接与图片：链接只留文字，图片整段丢掉。
var (
	brdImageRe = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	brdLinkRe  = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
)

// brdEmphasisRe 收掉加粗/斜体/行内代码的符号。放在链接处理之后，
// 避免把链接文字里的 * 留下来。
var brdEmphasisRe = regexp.MustCompile("(\\*\\*|__|\\*|_|~~|`)")

// brdEntityReplacer 处理最常见的 HTML 实体。只处理这几个：需求文档里
// &nbsp; 和 &amp; 出现的频率远高于其它，剩下的留原样比猜错好。
var brdEntityReplacer = strings.NewReplacer(
	"&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'",
)

// brdSection 是解析后的一个章节。
type brdSection struct {
	// Level 是标题级别（1-6）。
	Level int
	// Line 是标题所在行号（1 起）。
	Line int
	// Title 是清洗后的标题原文（保留序号前缀，来源定位要能回查）。
	Title string
	// Path 是从一级标题到本级的标题链，用于判断「没有自己类型的子章节」。
	Path []string
	// Kind 取 brdSection* 之一；brdSectionOther 表示没认出来。
	Kind string
	// Blocks 是本章节的直接内容（不含子章节）。
	Blocks []brdBlock
	// Children 是有没有子章节。
	Children bool
	// Top 表示这是文档标题（第一个一级标题），不当作普通章节报空。
	Top bool
	// Pending 表示标题本身就写着「待补/待定/待确认」。
	Pending bool
}

// brdBlock 是章节里一块可抽取的内容。
type brdBlock struct {
	// Kind 取 "list" / "para" / "table_row" 之一。
	Kind string
	// Indent 是列表项的缩进宽度（空格数，Tab 按 4 计）；段落与表格为 0。
	Indent int
	// Depth 是嵌套深度：同一章节里缩进最小的列表项为 0，更深的是 1。
	Depth int
	// LineStart / LineEnd 是这块内容在原文里的行号区间（1 起，含两端）。
	LineStart int
	LineEnd   int
	// Text 是清洗后的正文。
	Text string
	// Title 是表格行给的首列值；其余块为空，标题由正文推导。
	Title string
	// Headers / Cells 仅在 Kind=="table_row" 时保留原始表头与各列清洗值，
	// 供角色/外部系统/PBC 边界按表头精准定位对应列，避免把「类别」「序号」列误当主体名（#IL5685）。
	Headers []string
	Cells   []string
}

// brdDoc 是整份材料的解析结果。
type brdDoc struct {
	// Lines 是归一化后的原文行（去 BOM、CRLF 转 LF）。行号 = 下标 + 1。
	Lines []string
	// Sections 按出现顺序排列，包含文档标题。
	Sections []brdSection
	// headingLines 记录哪些下标是标题行，块解析遇到标题就停。
	headingLines map[int]bool
	// TopTitle 是文档标题所在行号（1 起），0 表示没有。
	TopTitle int
}

// brdSplitLines 把原文切成行：去掉 UTF-8 BOM、把 CRLF 与孤立 CR 统一成 LF。
//
// 为什么在入口就做：后面所有行号都基于这里的结果，若某处还留着 \r，
// 行号会一致但正文尾部会多一个不可见字符，比较标题时永远对不上。
func brdSplitLines(md string) []string {
	md = strings.TrimPrefix(md, "\ufeff")
	md = strings.ReplaceAll(md, "\r\n", "\n")
	md = strings.ReplaceAll(md, "\r", "\n")
	return strings.Split(md, "\n")
}

// brdCleanInline 清掉行内 Markdown 与 HTML 痕迹，供标题和正文共用。
//
// 顺序有讲究：先删图片（否则图片的 alt 文本会被当正文），再把链接收成文字，
// 最后才去强调符号——反过来的话链接地址里的 _ 与 * 会被当成语法清一半。
func brdCleanInline(s string) string {
	s = brdImageRe.ReplaceAllString(s, "")
	s = brdLinkRe.ReplaceAllString(s, "$1")
	s = brdHTMLTagRe.ReplaceAllString(s, "")
	s = brdEntityReplacer.Replace(s)
	s = brdEmphasisRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\u00a0", " ")
	return strings.Join(strings.Fields(s), " ")
}

// brdIndentWidth 数缩进宽度：Tab 按 4 个空格计。
func brdIndentWidth(s string) int {
	w := 0
	for _, r := range s {
		switch r {
		case ' ':
			w++
		case '\t':
			w += 4
		default:
			return w
		}
	}
	return w
}

// parseBRDDocument 解析整份材料。纯函数：同一份输入得到同一份结构。
func parseBRDDocument(md string) brdDoc {
	lines := brdSplitLines(md)
	doc := brdDoc{Lines: lines, headingLines: map[int]bool{}}

	type rawHeading struct {
		level, line int
		title       string
		path        []string
		// isFirst 表示这是文档的第一行标题且前面没有正文：文档标题，不算章节。
		isFirst bool
	}
	var raw []rawHeading
	var stack []rawHeading

	inFence := false
	fenceMark := ""
	// contentBeforeHeading 记录「当前这行标题之前有没有正文内容」。
	// 只在扫到标题时读一次，用来判断第一个一级标题是不是文档标题；
	// 不能改成「整份文档有没有正文」——那样后面任何一段内容都会把文档标题
	// 误判成普通章节，于是标题下的引言被当成一个认不出类别的章节报错。
	contentBeforeHeading := false

	for i, line := range lines {
		if m := brdFenceRe.FindStringSubmatch(line); m != nil {
			if !inFence {
				inFence, fenceMark = true, m[1]
			} else if strings.HasPrefix(m[1], fenceMark[:1]) && len(m[1]) >= len(fenceMark) {
				inFence = false
			}
			contentBeforeHeading = true
			continue
		}
		if inFence {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		m := brdHeadingRe.FindStringSubmatch(strings.TrimRight(line, " \t"))
		if m == nil {
			contentBeforeHeading = true
			continue
		}
		level := len(m[1])
		title := brdCleanInline(m[2])
		if title == "" {
			continue
		}
		// 标题入栈：比它深的旧标题全部出栈，形成父亲链。
		for len(stack) > 0 && stack[len(stack)-1].level >= level {
			stack = stack[:len(stack)-1]
		}
		path := make([]string, 0, len(stack)+1)
		for _, h := range stack {
			path = append(path, h.title)
		}
		path = append(path, title)
		h := rawHeading{level: level, line: i + 1, title: title, path: path, isFirst: len(raw) == 0 && !contentBeforeHeading}
		stack = append(stack, h)
		raw = append(raw, h)
		doc.headingLines[i] = true
	}

	for k := range raw {
		sec := brdSection{
			Level:   raw[k].level,
			Line:    raw[k].line,
			Title:   raw[k].title,
			Path:    raw[k].path,
			Pending: brdTitlePending(raw[k].title),
		}
		// 文档标题：第一个一级标题，且它之前没有任何正文内容。
		if k == 0 && raw[k].level == 1 && raw[k].isFirst {
			sec.Top = true
			doc.TopTitle = raw[k].line
		}
		// 子章节：紧邻且更深的标题在一级标题链上属于它。
		if k+1 < len(raw) && raw[k+1].level > raw[k].level && raw[k+1].title != raw[k].title {
			sec.Children = true
		}
		sec.Kind = brdClassifySection(sec.Title, raw[k].path)
		start := raw[k].line // 0-based 起点 = 标题行（下标）+1
		end := len(lines) - 1
		if k+1 < len(raw) {
			end = raw[k+1].line - 2
		}
		sec.Blocks = brdParseBlocks(lines, start, end, doc.headingLines)
		doc.Sections = append(doc.Sections, sec)
	}
	return doc
}

// brdClassifySection 判断章节类型。
//
// 关键词顺序就是判定优先级，从具体到宽泛：先认「待确认」这种状态词，
// 再认场景/需求这类强词，最后才是「范围/目标」这类容易和「非范围」「背景与目标」
// 混淆的弱词。认不出来的章节继承父章节的类型；父章节也认不出就留空，
// 由调用方报「这一节没认出类型」而不是猜一个。
func brdClassifySection(title string, path []string) string {
	kind := brdSectionKindOf(title)
	if kind != brdSectionOther {
		return kind
	}
	// 继承最近一个有类型的祖先。
	for i := len(path) - 2; i >= 0; i-- {
		if k := brdSectionKindOf(path[i]); k != brdSectionOther {
			return k
		}
	}
	return brdSectionOther
}

// brdSectionKindOf 只看标题本身。
func brdSectionKindOf(title string) string {
	t := strings.ToLower(brdCleanInline(title))
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(t, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("待确认", "待定", "待补充", "待补", "待澄清", "未决", "开放问题", "tbd"):
		return brdSectionOpenQuestion
	case has("pbc边界", "pbc 边界", "pbc划分", "pbc 划分", "既定pbc", "既定 pbc", "pbc清单", "pbc 清单", "pbc列表", "pbc 列表"):
		return brdSectionPBCBoundary
	case has("场景", "用例", "业务流程", "流程", "旅程", "操作步骤", "业务过程", "业务步骤", "步骤"):
		return brdSectionScenario
	case has("需求", "功能", "业务能力", "验收标准", "用户故事", "故事", "要求"):
		return brdSectionRequirement
	case has("外部系统", "第三方系统", "外部服务", "对接系统", "外部平台", "外部终端", "接入端"):
		return brdSectionExternal
	case has("角色", "参与方", "参与者", "干系人", "用户", "人员", "使用方", "岗位"):
		return brdSectionActor
	case has("规则", "约束", "限制", "合规", "政策", "制度", "校验"):
		return brdSectionRule
	case has("背景", "概述", "简介", "术语", "名词", "修订", "变更记录", "目录",
		"非范围", "不包含", "排除", "范围外", "附录", "参考", "文档信息"):
		return brdSectionIgnore
	case has("范围", "目标"):
		return brdSectionRequirement
	}
	return brdSectionOther
}

// brdTitlePending 判断标题本身是否已经说明内容待补。
func brdTitlePending(title string) bool {
	t := strings.ToLower(title)
	for _, w := range []string{"待确认", "待定", "待补充", "待补", "待澄清", "未决", "tbd"} {
		if strings.Contains(t, w) {
			return true
		}
	}
	return false
}

// brdParseBlocks 抽一个章节的直接内容（遇到任何标题行就停，嵌套章节归子章节）。
func brdParseBlocks(lines []string, start, end int, headingLines map[int]bool) []brdBlock {
	if start < 0 {
		start = 0
	}
	if end >= len(lines) {
		end = len(lines) - 1
	}
	var blocks []brdBlock
	var para []string
	paraStart := 0
	// paraEnd 是段落最后一行的下标。空行与标题会让段落收尾，但它们自身不是
	// 段落的一部分；用它们的下标收尾会把来源区间撑到空白行上。
	paraEnd := 0
	// last 是最后一次真正处理过的行下标。收尾的 flushPara 必须用它而不是 end：
	// 空章节（标题紧挨着下一个标题）时 end < start，用 end 会写出 start > end 的
	// 非法行号区间，随后被来源校验判成「指不到原文」。
	last := start - 1

	inFence, fenceMark := false, ""
	inComment := false
	var headers []string

	// flushPara 收一段段落；at 是段落最后一行在 lines 里的下标（0 起），
	// 写进事实的 LineEnd 要换成 1 起的行号（at+1），与 LineStart 同一口径。
	flushPara := func(at int) {
		if len(para) == 0 {
			return
		}
		text := brdCleanInline(strings.Join(para, " "))
		if text != "" && at+1 >= paraStart {
			blocks = append(blocks, brdBlock{Kind: "para", LineStart: paraStart, LineEnd: at + 1, Text: text})
		}
		para = nil
	}

	for i := start; i <= end && i < len(lines); i++ {
		last = i
		raw := strings.TrimRight(lines[i], " \t")
		if headingLines[i] {
			last = i - 1
			break
		}
		if m := brdFenceRe.FindStringSubmatch(raw); m != nil {
			if !inFence {
				inFence, fenceMark = true, m[1]
			} else if strings.HasPrefix(m[1], fenceMark[:1]) {
				inFence = false
			}
			flushPara(i)
			continue
		}
		if inFence {
			continue
		}
		if inComment {
			if idx := strings.Index(raw, "-->"); idx >= 0 {
				inComment = false
				raw = raw[idx+3:]
			} else {
				continue
			}
		}
		if idx := strings.Index(raw, "<!--"); idx >= 0 {
			head := raw[:idx]
			if strings.Contains(raw[idx:], "-->") {
				raw = head
			} else {
				inComment = true
				raw = head
			}
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			flushPara(paraEnd)
			headers = nil
			continue
		}
		if brdHRule(trimmed) {
			flushPara(paraEnd)
			headers = nil
			continue
		}
		// 表格：只把数据行当事实，表头与分隔行不当。
		if strings.HasPrefix(trimmed, "|") {
			cells := brdSplitTableRow(trimmed)
			if brdTableSeparator(cells) {
				continue
			}
			if i+1 <= end && i+1 < len(lines) {
				next := strings.TrimSpace(lines[i+1])
				if strings.HasPrefix(next, "|") && brdTableSeparator(brdSplitTableRow(next)) {
					headers = cells
					continue
				}
			}
			text, title := brdTableFact(headers, cells)
			if text != "" {
				blocks = append(blocks, brdBlock{
					Kind: "table_row", LineStart: i + 1, LineEnd: i + 1,
					Text: text, Title: title,
					Headers: append([]string(nil), headers...),
					Cells:   append([]string(nil), cells...),
				})
			}
			continue
		}
		headers = nil
		// 列表项。
		if m := brdListRe.FindStringSubmatch(raw); m != nil {
			flushPara(paraEnd)
			blocks = append(blocks, brdBlock{
				Kind: "list", Indent: brdIndentWidth(m[1]),
				LineStart: i + 1, LineEnd: i + 1,
				Text: brdCleanInline(m[3]),
			})
			continue
		}
		// 列表项的续行：缩进且上一块是列表项，拼回上一块，不单独成事实。
		if n := len(blocks); n > 0 && blocks[n-1].Kind == "list" &&
			strings.HasPrefix(raw, "  ") && brdIndentWidth(raw) > blocks[n-1].Indent {
			blocks[n-1].Text = strings.TrimSpace(blocks[n-1].Text + " " + brdCleanInline(strings.TrimSpace(raw)))
			blocks[n-1].LineEnd = i + 1
			continue
		}
		// 段落（含引用块，去掉行首 >）。
		if len(para) == 0 {
			paraStart = i + 1
		}
		paraEnd = i
		para = append(para, strings.TrimPrefix(trimmed, ">"))
	}
	if last >= start {
		flushPara(paraEnd)
	} else {
		para = nil
	}

	// 嵌套深度：同一章节里缩进最小的列表项算 0，更深的算 1（再深也一样，
	// 因为再深的内容都并进上一层事实，不需要区分 2 与 3）。
	minIndent := -1
	for _, b := range blocks {
		if b.Kind != "list" {
			continue
		}
		if minIndent < 0 || b.Indent < minIndent {
			minIndent = b.Indent
		}
	}
	if minIndent >= 0 {
		for i := range blocks {
			if blocks[i].Kind == "list" && blocks[i].Indent > minIndent {
				blocks[i].Depth = 1
			}
		}
	}
	return blocks
}

// brdSplitTableRow 按 | 切表格行，去掉首尾竖线与每个单元格的空白。
func brdSplitTableRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := strings.Split(line, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, brdCleanInline(p))
	}
	return out
}

// brdTableSeparator 判断一行是不是表格的分隔行（每格都是 --- 或 :---:）。
func brdTableSeparator(cells []string) bool {
	if len(cells) == 0 {
		return false
	}
	sep := regexp.MustCompile(`^:?-{2,}:?$`)
	for _, c := range cells {
		if !sep.MatchString(strings.TrimSpace(c)) {
			return false
		}
	}
	return true
}

// brdTableFact 把一行表格数据拼成正文：有表头时写成「表头：值」，
// 没有表头就只拼值。这样保留字段语义，又不会把 | 和 --- 带进正文。
func brdTableFact(headers, cells []string) (string, string) {
	items := make([]string, 0, len(cells))
	title := ""
	for i, c := range cells {
		if strings.TrimSpace(c) == "" {
			continue
		}
		if title == "" {
			title = c
		}
		if i < len(headers) && strings.TrimSpace(headers[i]) != "" {
			items = append(items, headers[i]+"："+c)
		} else {
			items = append(items, c)
		}
	}
	return strings.Join(items, "；"), title
}

// brdMergeNested 把嵌套列表项并进上一条顶层事实。
//
// 嵌套项通常是主条目的补充说明（验收口径、例外情况）。单独成一条需求会把
// 一条需求拆成几条碎片；丢掉又会漏掉约束。并进正文并把行号区间延伸过去，
// 来源定位仍然指得到原文。
func brdMergeNested(blocks []brdBlock) []brdBlock {
	out := make([]brdBlock, 0, len(blocks))
	for _, b := range blocks {
		if b.Depth > 0 && len(out) > 0 {
			last := &out[len(out)-1]
			if last.Kind != "table_row" {
				if last.Text != "" && b.Text != "" {
					last.Text += "；" + b.Text
				} else {
					last.Text += b.Text
				}
				if b.LineEnd > last.LineEnd {
					last.LineEnd = b.LineEnd
				}
				continue
			}
		}
		out = append(out, b)
	}
	return out
}

// brdSectionHasText 判断章节自己有没有写内容（不含子章节）。
func brdSectionHasText(s *brdSection) bool {
	for _, b := range s.Blocks {
		if strings.TrimSpace(b.Text) != "" {
			return true
		}
	}
	return false
}

// brdFirstClause 取第一句，作为事实标题的初稿。
func brdFirstClause(text string) string {
	cut := len(text)
	for i, r := range text {
		if unicode.IsSpace(r) {
			continue
		}
		switch r {
		case '。', '；', ';', '！', '!', '？', '?', '\n':
			cut = i
		}
		if cut != len(text) {
			break
		}
	}
	return strings.TrimSpace(text[:cut])
}
