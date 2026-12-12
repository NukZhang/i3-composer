package domain

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ParsedBacklogItem 是从本地 backlog.md 解析出的一条工作项。
//
// 纯函数解析不依赖账本状态，便于导入前预览、提交时后端复验与单测覆盖。
type ParsedBacklogItem struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"` // Story | Task
	Parent    string   `json:"parent,omitempty"`
	Title     string   `json:"title"`
	PT        int      `json:"pt"`
	Owner     string   `json:"owner,omitempty"`
	Done      bool     `json:"done,omitempty"`
	Accept    []string `json:"accept,omitempty"`
	Data      []string `json:"data,omitempty"`
	DependsOn []string `json:"dependsOn,omitempty"`
	AcceptBy  string   `json:"acceptBy,omitempty"`
	ComplyBy  string   `json:"complyBy,omitempty"`
	Line      int      `json:"line"`
}

// BacklogImportReport 是解析一份 backlog.md 得到的完整结果与校验诊断。
type BacklogImportReport struct {
	Items         []ParsedBacklogItem `json:"items"`
	Errors        []string            `json:"errors,omitempty"`
	Warnings      []string            `json:"warnings,omitempty"`
	OpenQuestions []string            `json:"openQuestions,omitempty"`
	Stories       int                 `json:"stories"`
	Tasks         int                 `json:"tasks"`
	LooseTasks    int                 `json:"looseTasks"`
	TotalPT       int                 `json:"totalPt"`
	Lines         int                 `json:"lines"`
}

var (
	reBacklogHeading = regexp.MustCompile(`^(#{2,4})\s+(.+)$`)
	reStoryHeader    = regexp.MustCompile(`(?i)^((?:US|ST)-[A-Za-z0-9]+(?:[_-][A-Za-z0-9]+)*)(?:\s*[:：—–-]\s*|\s+)(.+)$`)
	reTaskLine       = regexp.MustCompile(`(?i)^[-*]\s*(?:\[([ xX])\]\s*)?((?:T|TASK)-[A-Za-z0-9]+(?:[_-][A-Za-z0-9]+)*)(?:\s*[:：—–-]\s*|\s+)(.+)$`)
	reTrailingOwner  = regexp.MustCompile(`@([A-Za-z0-9_-]{1,32})\s*$`)
	reTrailingPoints = regexp.MustCompile(`(?i)\[(\d+)\s*(?:pt|点)?\]\s*$`)
	reStoryFieldLine = regexp.MustCompile(`(?i)^[-*]?\s*(?:\*{1,2}|_{1,2})?\s*(验收口径|验收标准|验收条件|验收准则|AC|数据范围|涉及库表|库表范围|前置依赖|依赖|前置|depends\s*on|dependson|depends_on|验收人|合规(?:背责)?人)\s*(?:\*{1,2}|_{1,2})?\s*[：:]\s*(?:\*{1,2}|_{1,2})?\s*(.*)$`)
	reDependsItemID  = regexp.MustCompile(`(?i)\b(?:US|ST|STORY|TASK|T|EPIC|FEAT|REQ|ITEM)-[A-Za-z0-9]+(?:[_-][A-Za-z0-9]+)*\b`)
	reFallbackDepID  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*\d[A-Za-z0-9_-]*$`)
	reNumberedACLine = regexp.MustCompile(`(?i)^[-*]\s*(?:\*{1,2}|_{1,2})?\s*((?:AC|AT|TC)-[A-Za-z0-9]+(?:[_-][A-Za-z0-9]+)*)\s*(?:\*{1,2}|_{1,2})?\s*[：:\s]+(.+)$`)
	reListItemLine   = regexp.MustCompile(`^(?:[-*+]\s+|\d+[.)、]\s+)(.+)$`)
)

// ParseBacklogMarkdown 按标准约定解析本地 backlog.md。
//
// 支持：
//   - Story：`## US-01 标题 [5pt] @x-fe`（兼容 `ST-`、`###`/`####`、`[5点]`，以及 `US-10：标题`/`US-10: 标题`/`US-10 - 标题`）
//   - 子 Task：`- [ ] T-011 标题 [3pt] @x-fe`（勾选 `[x]` 记为已完成，不写复选框、编号后带冒号同样识别）
//   - 人负责任务：`## 人负责的任务` / `## 独立任务` / `## 人工任务` 下的 Task 不挂在 Story 下
//   - 准入与依赖字段：兼容加粗/强调标签、同义词（验收口径/验收标准/验收条件/验收准则/AC、数据范围/涉及库表/库表范围、依赖/前置依赖/前置/DependsOn/Depends on、验收人、合规(背责)人）、多行列表块及 Story 内 `###`/`####` 子标题
//   - 待确认事项：`## 待确认事项` / `## 开放问题` 下的列表条目计入提醒
//
// 重复编号与空内容属于阻断错误，保证导入不会把两项工作覆盖成同一编号。
func ParseBacklogMarkdown(md string) BacklogImportReport {
	normalized := strings.ReplaceAll(strings.TrimPrefix(md, "\ufeff"), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	report := BacklogImportReport{
		Items: []ParsedBacklogItem{},
		Lines: len(lines),
	}

	if strings.TrimSpace(normalized) == "" {
		report.Errors = append(report.Errors, "backlog.md 内容为空，无法导入")
		return report
	}

	seen := make(map[string]int)
	currentStoryIdx := -1
	currentStoryLevel := 0
	sectionField := "" // 由 Story 下属 ###/#### 子标题开启的块（accept | data | dependsOn | tasks）
	inlineField := ""  // 由 `- 验收标准：` / `- 数据范围：` / `- 依赖：` 空值行开启的多行列表块（accept | data | dependsOn）
	inHumanSection := false
	inOpenSection := false
	fence := ""

	for idx, raw := range lines {
		lineNo := idx + 1
		line := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			inlineField = ""
			continue
		}
		if line == "" {
			inlineField = ""
			continue
		}

		if hm := reBacklogHeading.FindStringSubmatch(line); hm != nil {
			level := len(hm[1])
			heading := cleanHeadingText(hm[2])
			inlineField = ""
			if strings.Contains(heading, "人负责") || strings.Contains(heading, "独立任务") || strings.Contains(heading, "人工任务") {
				currentStoryIdx = -1
				currentStoryLevel = 0
				sectionField = ""
				inHumanSection = true
				inOpenSection = false
				continue
			}
			if strings.Contains(heading, "待确认") || strings.Contains(heading, "开放问题") {
				currentStoryIdx = -1
				currentStoryLevel = 0
				sectionField = ""
				inHumanSection = false
				inOpenSection = true
				continue
			}
			if sm := reStoryHeader.FindStringSubmatch(heading); sm != nil {
				inHumanSection = false
				inOpenSection = false
				sectionField = ""
				id := strings.ToUpper(sm[1])
				title, pt, owner := splitItemMeta(sm[2])
				if title == "" {
					report.Errors = append(report.Errors, fmt.Sprintf("第 %d 行：Story %s 缺少标题", lineNo, id))
					continue
				}
				if first, dup := seen[id]; dup {
					report.Errors = append(report.Errors, fmt.Sprintf("第 %d 行：工作项编号 %s 重复（首次出现在第 %d 行）", lineNo, id, first))
					continue
				}
				seen[id] = lineNo
				if pt == 0 {
					report.Warnings = append(report.Warnings, fmt.Sprintf("第 %d 行：Story %s 未标注估算点数（如 [5pt]）", lineNo, id))
				}
				report.Items = append(report.Items, ParsedBacklogItem{
					ID:    id,
					Kind:  "Story",
					Title: trimTitleRunes(title, 120),
					PT:    pt,
					Owner: owner,
					Line:  lineNo,
				})
				currentStoryIdx = len(report.Items) - 1
				currentStoryLevel = level
				continue
			}
			// Story 下属更低一级子标题（如 ## US-10 下的 ### 验收标准 / ### 数据范围 / ### 任务拆解）
			// 保持当前 Story 上下文不断裂，避免把子标题后的验收口径与子 Task 丢弃或拆散。
			if currentStoryIdx >= 0 && level > currentStoryLevel {
				sectionField = classifyStorySubheading(heading)
				continue
			}
			// 同级或更高级的其他章节结束当前 Story 挂载上下文，避免误把说明文字归到上一条 Story。
			currentStoryIdx = -1
			currentStoryLevel = 0
			sectionField = ""
			inHumanSection = false
			inOpenSection = false
			continue
		}

		if inOpenSection {
			if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
				if q := strings.TrimSpace(line[2:]); q != "" {
					report.OpenQuestions = append(report.OpenQuestions, q)
				}
			}
			continue
		}

		// Task 行优先于 Story 多行字段块识别，防止紧跟在验收口径后的 `- [ ] T-xxx` 被误吞为验收标准。
		if tm := reTaskLine.FindStringSubmatch(line); tm != nil {
			inlineField = ""
			done := strings.EqualFold(tm[1], "x")
			id := strings.ToUpper(tm[2])
			title, pt, owner := splitItemMeta(tm[3])
			if title == "" {
				report.Errors = append(report.Errors, fmt.Sprintf("第 %d 行：Task %s 缺少标题", lineNo, id))
				continue
			}
			if first, dup := seen[id]; dup {
				report.Errors = append(report.Errors, fmt.Sprintf("第 %d 行：工作项编号 %s 重复（首次出现在第 %d 行）", lineNo, id, first))
				continue
			}
			seen[id] = lineNo
			if owner == "" {
				report.Warnings = append(report.Warnings, fmt.Sprintf("第 %d 行：Task %s 未指定负责人（导入后记为待认领）", lineNo, id))
			}
			parent := ""
			if !inHumanSection && currentStoryIdx >= 0 {
				parent = report.Items[currentStoryIdx].ID
			}
			report.Items = append(report.Items, ParsedBacklogItem{
				ID:     id,
				Kind:   "Task",
				Parent: parent,
				Title:  trimTitleRunes(title, 120),
				PT:     pt,
				Owner:  owner,
				Done:   done,
				Line:   lineNo,
			})
			continue
		}

		if currentStoryIdx >= 0 {
			if fm := reStoryFieldLine.FindStringSubmatch(line); fm != nil {
				field := classifyStoryFieldLabel(fm[1])
				val := strings.TrimSpace(fm[2])
				switch field {
				case "accept":
					if val != "" {
						report.Items[currentStoryIdx].Accept = append(report.Items[currentStoryIdx].Accept, val)
						inlineField = ""
					} else {
						inlineField = "accept"
					}
				case "data":
					if val != "" {
						report.Items[currentStoryIdx].Data = append(report.Items[currentStoryIdx].Data, splitDataScope(val)...)
						inlineField = ""
					} else {
						inlineField = "data"
					}
				case "dependsOn":
					if val != "" {
						it := &report.Items[currentStoryIdx]
						it.DependsOn = appendParsedDependsOn(it.ID, it.DependsOn, val)
						inlineField = ""
					} else {
						inlineField = "dependsOn"
					}
				case "acceptBy":
					inlineField = ""
					if who := cleanScalarFieldValue(val); who != "" {
						report.Items[currentStoryIdx].AcceptBy = who
					}
				case "complyBy":
					inlineField = ""
					if who := cleanScalarFieldValue(val); who != "" {
						report.Items[currentStoryIdx].ComplyBy = who
					}
				}
				continue
			}

			if acm := reNumberedACLine.FindStringSubmatch(line); acm != nil {
				acText := strings.TrimSpace(acm[2])
				if acText != "" {
					report.Items[currentStoryIdx].Accept = append(report.Items[currentStoryIdx].Accept, strings.ToUpper(acm[1])+"："+acText)
				}
				continue
			}

			activeField := inlineField
			if activeField == "" {
				activeField = sectionField
			}
			if activeField == "accept" || activeField == "data" || activeField == "dependsOn" {
				if bm := reListItemLine.FindStringSubmatch(line); bm != nil {
					itemText := strings.TrimSpace(bm[1])
					if itemText != "" {
						switch activeField {
						case "accept":
							report.Items[currentStoryIdx].Accept = append(report.Items[currentStoryIdx].Accept, itemText)
						case "data":
							report.Items[currentStoryIdx].Data = append(report.Items[currentStoryIdx].Data, splitDataScope(itemText)...)
						case "dependsOn":
							it := &report.Items[currentStoryIdx]
							it.DependsOn = appendParsedDependsOn(it.ID, it.DependsOn, itemText)
						}
					}
					continue
				}
				// 非列表行退出 inlineField，但保留子标题 sectionField 对普通正文行的兼容。
				inlineField = ""
				if sectionField == "accept" && !strings.HasPrefix(line, ">") && !strings.HasPrefix(line, "|") {
					report.Items[currentStoryIdx].Accept = append(report.Items[currentStoryIdx].Accept, line)
					continue
				}
				if sectionField == "data" && !strings.HasPrefix(line, ">") && !strings.HasPrefix(line, "|") {
					report.Items[currentStoryIdx].Data = append(report.Items[currentStoryIdx].Data, splitDataScope(line)...)
					continue
				}
				if sectionField == "dependsOn" && !strings.HasPrefix(line, ">") && !strings.HasPrefix(line, "|") {
					it := &report.Items[currentStoryIdx]
					it.DependsOn = appendParsedDependsOn(it.ID, it.DependsOn, line)
					continue
				}
			}
		}
	}

	if len(report.Items) == 0 && len(report.Errors) == 0 {
		report.Warnings = append(report.Warnings, "未识别到 US-xx / T-xxx 工作项条目，将仅保存为 Backlog 文档草稿")
	}

	for _, it := range report.Items {
		report.TotalPT += it.PT
		if it.Kind == "Story" {
			report.Stories++
			if len(it.Accept) == 0 {
				report.Warnings = append(report.Warnings, fmt.Sprintf("第 %d 行：Story %s 尚未填写「验收口径」（发起交付前准入需要补齐）", it.Line, it.ID))
			}
		} else if it.Parent != "" {
			report.Tasks++
		} else {
			report.LooseTasks++
		}
	}

	if len(report.OpenQuestions) > 0 {
		report.Warnings = append(report.Warnings, fmt.Sprintf("文档包含 %d 条待确认事项，建议在发起交付前由 BA 裁决", len(report.OpenQuestions)))
	}

	return report
}

func cleanHeadingText(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	return strings.TrimSpace(s)
}

func classifyStorySubheading(heading string) string {
	lower := strings.ToLower(strings.TrimSpace(heading))
	switch {
	case strings.Contains(heading, "验收口径") || strings.Contains(heading, "验收标准") ||
		strings.Contains(heading, "验收条件") || strings.Contains(heading, "验收准则") ||
		strings.Contains(lower, "acceptance") || lower == "ac":
		return "accept"
	case strings.Contains(heading, "数据范围") || strings.Contains(heading, "涉及库表") ||
		strings.Contains(heading, "库表范围") || strings.Contains(heading, "数据表"):
		return "data"
	case heading == "依赖" || strings.Contains(heading, "前置依赖") || strings.Contains(heading, "依赖关系") ||
		strings.Contains(heading, "故事依赖") || strings.Contains(lower, "depends"):
		return "dependsOn"
	case strings.Contains(heading, "任务") || strings.Contains(heading, "拆解") || strings.Contains(lower, "task"):
		return "tasks"
	default:
		return ""
	}
}

func classifyStoryFieldLabel(label string) string {
	l := strings.ToLower(strings.Join(strings.Fields(label), " "))
	switch l {
	case "验收口径", "验收标准", "验收条件", "验收准则", "ac":
		return "accept"
	case "数据范围", "涉及库表", "库表范围":
		return "data"
	case "依赖", "前置依赖", "前置", "dependson", "depends on", "depends_on":
		return "dependsOn"
	case "验收人":
		return "acceptBy"
	case "合规人", "合规背责人":
		return "complyBy"
	default:
		return ""
	}
}

func cleanScalarFieldValue(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, "*_`")
	return strings.TrimSpace(s)
}

// splitItemMeta 从条目尾部分离 @owner 与 [Npt]，允许两者任意顺序出现。
func splitItemMeta(raw string) (title string, pt int, owner string) {
	rest := strings.TrimSpace(raw)
	for range 2 {
		if om := reTrailingOwner.FindStringSubmatchIndex(rest); om != nil && owner == "" {
			owner = strings.TrimSpace(rest[om[2]:om[3]])
			rest = strings.TrimSpace(rest[:om[0]])
			continue
		}
		if pm := reTrailingPoints.FindStringSubmatchIndex(rest); pm != nil && pt == 0 {
			if n, err := strconv.Atoi(rest[pm[2]:pm[3]]); err == nil && n >= 0 {
				pt = n
			}
			rest = strings.TrimSpace(rest[:pm[0]])
			continue
		}
		break
	}
	return rest, pt, owner
}

func trimTitleRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max])
}

func splitDataScope(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '；'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(strings.Trim(strings.TrimSpace(p), "`*_")); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// appendParsedDependsOn 从依赖行提取工作项编号并规范化合入现有列表：
// 统一大写、保序去重并过滤自引用，兼容逗号/顿号/分号/空格与方括号包裹格式。
func appendParsedDependsOn(selfID string, cur []string, raw string) []string {
	parsed := parseDependsOn(raw)
	if len(parsed) == 0 {
		return cur
	}
	seen := make(map[string]struct{}, len(cur)+len(parsed))
	for _, existing := range cur {
		seen[strings.ToUpper(strings.TrimSpace(existing))] = struct{}{}
	}
	for _, dep := range parsed {
		if selfID != "" && strings.EqualFold(dep, selfID) {
			continue
		}
		if _, dup := seen[dep]; dup {
			continue
		}
		seen[dep] = struct{}{}
		cur = append(cur, dep)
	}
	return cur
}

// parseDependsOn 解析单行依赖文本，支持标准编号（如 US-01、[US-P2-01-01]、ST-02、T-011）及无依赖占位词。
func parseDependsOn(raw string) []string {
	trimmed := strings.TrimSpace(strings.Trim(strings.TrimSpace(raw), "`*_"))
	if trimmed == "" {
		return nil
	}
	switch strings.ToLower(trimmed) {
	case "无", "暂无", "没有", "无依赖", "无前置依赖", "空", "none", "nil", "null", "n/a", "na", "-", "--", "—":
		return nil
	}

	if matches := reDependsItemID.FindAllString(raw, -1); len(matches) > 0 {
		out := make([]string, 0, len(matches))
		for _, m := range matches {
			out = append(out, strings.ToUpper(m))
		}
		return out
	}

	// 兜底解析非标准前缀但带数字的工作项编号（如 S-01、P1-02），避免误吞纯中文/英文说明。
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '；' || r == ' ' || r == '\t'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		tok := strings.TrimSpace(strings.Trim(strings.TrimSpace(p), "[]()（）【】「」`*_"))
		if tok != "" && reFallbackDepID.MatchString(tok) {
			out = append(out, strings.ToUpper(tok))
		}
	}
	return out
}
