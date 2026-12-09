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
	ID       string   `json:"id"`
	Kind     string   `json:"kind"` // Story | Task
	Parent   string   `json:"parent,omitempty"`
	Title    string   `json:"title"`
	PT       int      `json:"pt"`
	Owner    string   `json:"owner,omitempty"`
	Done     bool     `json:"done,omitempty"`
	Accept   []string `json:"accept,omitempty"`
	Data     []string `json:"data,omitempty"`
	AcceptBy string   `json:"acceptBy,omitempty"`
	ComplyBy string   `json:"complyBy,omitempty"`
	Line     int      `json:"line"`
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
	reBacklogHeading = regexp.MustCompile(`^#{2,3}\s+(.+)$`)
	reStoryHeader    = regexp.MustCompile(`(?i)^((?:US|ST)-[A-Za-z0-9_-]{1,28})\s+(.+)$`)
	reTaskLine       = regexp.MustCompile(`(?i)^[-*]\s*(?:\[([ xX])\]\s*)?((?:T|TASK)-[A-Za-z0-9_-]{1,28})\s+(.+)$`)
	reTrailingOwner  = regexp.MustCompile(`@([A-Za-z0-9_-]{1,32})\s*$`)
	reTrailingPoints = regexp.MustCompile(`(?i)\[(\d+)\s*(?:pt|点)?\]\s*$`)
	reAcceptLine     = regexp.MustCompile(`^[-*]?\s*验收口径[：:]\s*(.+)$`)
	reDataLine       = regexp.MustCompile(`^[-*]?\s*数据范围[：:]\s*(.+)$`)
	reAcceptByLine   = regexp.MustCompile(`^[-*]?\s*验收人[：:]\s*(.+)$`)
	reComplyByLine   = regexp.MustCompile(`^[-*]?\s*合规(?:背责)?人[：:]\s*(.+)$`)
)

// ParseBacklogMarkdown 按标准约定解析本地 backlog.md。
//
// 支持：
//   - Story：`## US-01 标题 [5pt] @x-fe`（`ST-` 前缀、`###` 标题、`[5点]` 同样兼容）
//   - 子 Task：`- [ ] T-011 标题 [3pt] @x-fe`（勾选 `[x]` 记为已完成，不写复选框也识别）
//   - 人负责任务：`## 人负责的任务` / `## 独立任务` / `## 人工任务` 下的 Task 不挂在 Story 下
//   - 验收口径：Story 下的 `验收口径：...` / `- 验收口径：...` 写入该 Story 的准入验收口径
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
	inHumanSection := false
	inOpenSection := false

	for idx, raw := range lines {
		lineNo := idx + 1
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}

		if hm := reBacklogHeading.FindStringSubmatch(line); hm != nil {
			heading := strings.TrimSpace(hm[1])
			if strings.Contains(heading, "人负责") || strings.Contains(heading, "独立任务") || strings.Contains(heading, "人工任务") {
				currentStoryIdx = -1
				inHumanSection = true
				inOpenSection = false
				continue
			}
			if strings.Contains(heading, "待确认") || strings.Contains(heading, "开放问题") {
				currentStoryIdx = -1
				inHumanSection = false
				inOpenSection = true
				continue
			}
			if sm := reStoryHeader.FindStringSubmatch(heading); sm != nil {
				inHumanSection = false
				inOpenSection = false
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
				continue
			}
			// 其他二级/三级章节结束当前 Story 挂载上下文，避免误把说明文字归到上一条 Story。
			currentStoryIdx = -1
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

		if currentStoryIdx >= 0 {
			if am := reAcceptLine.FindStringSubmatch(line); am != nil {
				if text := strings.TrimSpace(am[1]); text != "" {
					report.Items[currentStoryIdx].Accept = append(report.Items[currentStoryIdx].Accept, text)
				}
				continue
			}
			if dm := reDataLine.FindStringSubmatch(line); dm != nil {
				report.Items[currentStoryIdx].Data = append(report.Items[currentStoryIdx].Data, splitDataScope(dm[1])...)
				continue
			}
			if ab := reAcceptByLine.FindStringSubmatch(line); ab != nil {
				if who := strings.TrimSpace(ab[1]); who != "" {
					report.Items[currentStoryIdx].AcceptBy = who
				}
				continue
			}
			if cb := reComplyByLine.FindStringSubmatch(line); cb != nil {
				if who := strings.TrimSpace(cb[1]); who != "" {
					report.Items[currentStoryIdx].ComplyBy = who
				}
				continue
			}
		}

		if tm := reTaskLine.FindStringSubmatch(line); tm != nil {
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
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}
