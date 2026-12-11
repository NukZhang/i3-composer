package domain

import (
	"regexp"
	"strings"
)

// TestScopeScaffold 表示测试的证据范围仅限技术脚手架。
const TestScopeScaffold = "scaffold"

// ScaffoldNotice 也写入生成制品，用于识别旧账本中的模板占位。
const ScaffoldNotice = "模板占位，非本单元口径"

var (
	// 兼容 AT-/AC-/TC- 三类标准验收/测试用例前缀（参见 #IL20DL）。
	checkHeader = regexp.MustCompile(`^(?:(?:#{1,6}|[-*+])[ \t]+)?((?:AT|AC|TC)-[A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)(?:[ \t：:]+|$)(.*)$`)
	checkParts  = regexp.MustCompile(`(?i)^(.*?)\bGiven\b[ :：]*(.*?)\bWhen\b[ :：]*(.*?)\bThen\b[ :：]*(.*)$`)
	checkIDOnly = regexp.MustCompile(`^((?:AT|AC|TC)-[A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)$`)
	tableSep    = regexp.MustCompile(`^\|?(?:\s*:?-{3,}:?\s*\|)+\s*:?-{3,}:?\s*\|?$`)
	htmlBR      = regexp.MustCompile(`(?i)<br\s*/?>`)
	scaffoldAT  = regexp.MustCompile(`(?m)^[ \t]*>[ \t]*` + ScaffoldNotice)
)

// DeliveryChecksFromAT 要求 AT 正文具备有效条目。脚手架可以提供格式完整的草案，
// 保留占位标识的正文即使另存或上传，也尚不能作为本次交付的验收标准。
func DeliveryChecksFromAT(md string) []Check {
	if scaffoldAT.MatchString(md) {
		return nil
	}
	return ChecksFromAT(md)
}

// ChecksFromAT 读取带编号的 Given/When/Then 段落，或标准 Markdown 验收用例表格
// （如「| 用例编号 | 优先级 | 测试场景 | 前置条件 | 操作步骤 | 预期结果 |」）。
// 任何一条缺项或重复时整份待补，避免把部分清单误当成完整验收；围栏中的示例不参与。
func ChecksFromAT(md string) []Check {
	var checks []Check
	var id string
	var lines []string
	seen := map[string]bool{}
	sawHeader := false
	finish := func() bool {
		if id == "" {
			return true
		}
		parts := checkParts.FindStringSubmatch(strings.Join(lines, " "))
		if parts == nil || seen[id] {
			return false
		}
		for i := 1; i < len(parts); i++ {
			parts[i] = strings.Trim(parts[i], " \t，,；;。")
		}
		if parts[2] == "" || parts[3] == "" || parts[4] == "" {
			return false
		}
		name := parts[1]
		if name == "" {
			name = id
		}
		checks = append(checks, Check{ID: id, N: name, G: parts[2], W: parts[3], T: parts[4], ST: CheckTodo})
		seen[id] = true
		id, lines = "", nil
		return true
	}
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
			if !finish() {
				return nil
			}
			fence = line[:3]
			continue
		}
		if header := checkHeader.FindStringSubmatch(line); header != nil {
			if !finish() {
				return nil
			}
			sawHeader = true
			id = header[1]
			lines = append(lines, header[2])
		} else if id != "" {
			if strings.HasPrefix(line, "#") || (line == "" && checkParts.MatchString(strings.Join(lines, " "))) {
				if !finish() {
					return nil
				}
			} else if line != "" {
				lines = append(lines, strings.TrimLeft(line, "-+* \t"))
			}
		}
	}
	if !finish() {
		return nil
	}
	if len(checks) > 0 || sawHeader {
		return checks
	}
	return checksFromATTable(md)
}

// checksFromATTable 从 Markdown 表格解析 AT/AC/TC 验收用例。
// 通过表头列名动态定位编号/场景/前置条件/操作步骤/预期结果，兼容 5 列、6 列及含类型/优先级/覆盖 AC 的多列标准测试用例表。
func checksFromATTable(md string) []Check {
	type cols struct {
		id, name, given, when, then int
	}
	parseRow := func(line string) []string {
		s := strings.TrimSpace(line)
		if !strings.HasPrefix(s, "|") || !strings.HasSuffix(s, "|") {
			return nil
		}
		s = strings.TrimPrefix(s, "|")
		s = strings.TrimSuffix(s, "|")
		parts := strings.Split(s, "|")
		for i := range parts {
			p := htmlBR.ReplaceAllString(parts[i], "；")
			p = strings.TrimSpace(p)
			p = strings.Trim(p, "*`")
			parts[i] = strings.TrimSpace(p)
		}
		return parts
	}
	detectCols := func(headers []string) (cols, bool) {
		c := cols{id: -1, name: -1, given: -1, when: -1, then: -1}
		for i, h := range headers {
			lh := strings.ToLower(h)
			switch {
			// 兼容「用例编号」「用例 ID」「用例ID」「TC ID」「Case ID」「ID」等常见表头，避免误匹配无关 ID 列。
			case c.id < 0 && (strings.Contains(h, "编号") || lh == "id" || strings.Contains(lh, "case id") || strings.Contains(lh, "tc id") || strings.Contains(lh, "tc-id") || (strings.Contains(h, "用例") && strings.Contains(lh, "id"))):
				c.id = i
			case c.name < 0 && (strings.Contains(h, "场景") || strings.Contains(h, "名称") || strings.Contains(h, "标题") || strings.Contains(lh, "name") || strings.Contains(lh, "title")):
				c.name = i
			case c.given < 0 && (strings.Contains(h, "前置") || strings.Contains(h, "前提") || strings.Contains(lh, "given")):
				c.given = i
			case c.when < 0 && (strings.Contains(h, "步骤") || strings.Contains(h, "操作") || strings.Contains(h, "方法") || strings.Contains(lh, "when") || strings.Contains(lh, "step")):
				c.when = i
			case c.then < 0 && (strings.Contains(h, "预期") || strings.Contains(h, "断言") || strings.Contains(h, "结果") || strings.Contains(lh, "then") || strings.Contains(lh, "expect")):
				c.then = i
			}
		}
		return c, c.id >= 0 && c.when >= 0 && c.then >= 0
	}

	rawLines := strings.Split(md, "\n")
	var checks []Check
	seen := map[string]bool{}
	fence := ""
	var cur *cols

	for i := 0; i < len(rawLines); i++ {
		line := strings.TrimSpace(rawLines[i])
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			cur = nil
			continue
		}
		if !strings.HasPrefix(line, "|") {
			cur = nil
			continue
		}
		if cur == nil {
			if i+1 < len(rawLines) && tableSep.MatchString(strings.TrimSpace(rawLines[i+1])) {
				if headers := parseRow(line); headers != nil {
					if c, ok := detectCols(headers); ok {
						cur = &c
						i++ // 跳过分隔行
					}
				}
			}
			continue
		}
		cells := parseRow(line)
		if len(cells) == 0 {
			cur = nil
			continue
		}
		get := func(idx int) string {
			if idx < 0 || idx >= len(cells) {
				return ""
			}
			return cells[idx]
		}
		idMatch := checkIDOnly.FindStringSubmatch(get(cur.id))
		if idMatch == nil {
			continue
		}
		id := idMatch[1]
		if seen[id] {
			return nil
		}
		w := get(cur.when)
		t := get(cur.then)
		if w == "" || t == "" {
			return nil
		}
		g := get(cur.given)
		if g == "" {
			g = "满足测试环境与账号基线"
		}
		name := get(cur.name)
		if name == "" {
			name = id
		}
		checks = append(checks, Check{ID: id, N: name, G: g, W: w, T: t, ST: CheckTodo})
		seen[id] = true
	}
	return checks
}
