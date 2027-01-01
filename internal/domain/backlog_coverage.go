package domain

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

const clauseIDPattern = `(?:AST|RUN|WKO|ECM)-[0-9]{2,3}|IOT-[A-Z][0-9]{2,3}|G-[0-9]{2}|REQ-[0-9]{3,4}`

var (
	clauseID      = regexp.MustCompile(`^(?:` + clauseIDPattern + `)$`)
	clausePattern = regexp.MustCompile(`(?i)\b(` + clauseIDPattern + `)\b((?:/[A-Z]?[0-9]{2,4}\b)*)`)
	clauseRange   = regexp.MustCompile(`(?i)^[~-](?:([A-Z]+)-)?([A-Z]?)([0-9]{2,4})\b`)
	pagePattern   = regexp.MustCompile(`(?i)\b(?:P|PAGE-)([0-9]{2})\b`)
	pageKey       = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]{0,127}$`)
)

// ExtractGinSpaceClauses 保留首次出现顺序，简写必须与首项同域、同位宽。
func ExtractGinSpaceClauses(text string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, m := range clausePattern.FindAllStringSubmatchIndex(text, -1) {
		id := strings.ToUpper(text[m[2]:m[3]])
		add(id)
		prefix, num, _ := strings.Cut(id, "-")
		letter := ""
		if prefix == "IOT" {
			letter, num = num[:1], num[1:]
		}
		for tail := range strings.SplitSeq(text[m[4]:m[5]], "/") {
			tail = strings.ToUpper(tail)
			if tail == "" {
				continue
			}
			if tail[0] >= 'A' {
				if prefix != "IOT" {
					continue
				}
				letter, tail = tail[:1], tail[1:]
			}
			if len(tail) == len(num) {
				add(prefix + "-" + letter + tail)
			}
		}
		if m[5] != m[3] {
			continue
		}
		end := clauseRange.FindStringSubmatch(text[m[1]:])
		if end == nil || len(end[3]) != len(num) || (end[1] != "" && !strings.EqualFold(end[1], prefix)) || (end[2] != "" && !strings.EqualFold(end[2], letter)) {
			continue
		}
		first, _ := strconv.Atoi(num)
		last, _ := strconv.Atoi(end[3])
		if last-first >= 32 {
			continue
		}
		for n := first + 1; n <= last; n++ {
			add(fmt.Sprintf("%s-%s%0*d", prefix, letter, len(num), n))
		}
	}
	return out
}

type ProtoPageMeta struct {
	Code  string `json:"code"`
	Title string `json:"title,omitempty"`
	Route string `json:"route,omitempty"`
}

func pageCode(s string) string {
	s = strings.TrimSpace(s)
	if m := pagePattern.FindStringSubmatch(s); m != nil && m[0] == s {
		return "P" + m[1]
	}
	return strings.ToUpper(s)
}

func ExtractProtoPagesFromHTML(raw string) []ProtoPageMeta {
	pages, _ := prototypeTrace(raw)
	return pages
}

// 同一页可能同时出现在导航与正文。仅沿所属节点收集 Story，避免单行 HTML 把整本原型挂给一条 Story。
func prototypeTrace(raw string) ([]ProtoPageMeta, map[string][]string) {
	root, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return nil, nil
	}
	var pages []ProtoPageMeta
	byStory := map[string][]string{}
	index := map[string]int{}
	var visit func(*html.Node, string)
	visit = func(n *html.Node, current string) {
		switch n.Data {
		case "script", "style", "template", "code", "pre", "textarea":
			if n.Type == html.ElementNode {
				return
			}
		}
		if n.Type == html.ElementNode {
			attrs := map[string]string{}
			for _, a := range n.Attr {
				attrs[a.Key] = strings.TrimSpace(a.Val)
			}
			code := attrs["data-page"]
			if code == "" {
				code = attrs["data-page-id"]
			}
			if code == "" && strings.HasPrefix(attrs["id"], "page-") {
				code = strings.TrimPrefix(attrs["id"], "page-")
			}
			route := attrs["data-route"]
			if strings.ContainsAny(route, "?@") || strings.Contains(route, "://") {
				route = ""
			}
			if code == "" {
				code = strings.TrimLeft(route, "#/")
			}
			title := attrs["title"]
			if title == "" {
				title = attrs["aria-label"]
			}
			heading := n.Data == "title" || n.Data == "h1" || n.Data == "h2" || n.Data == "h3" || n.Data == "h4" || n.Data == "h5" || n.Data == "h6"
			if title == "" && (heading || code != "") {
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					if child.Type == html.TextNode && (heading || n.Data == "button" || n.Data == "a") {
						title = strings.TrimSpace(child.Data)
					}
					if child.Type == html.ElementNode && (child.Data == "h1" || child.Data == "h2" || child.Data == "h3" || child.Data == "span") && child.FirstChild != nil && child.FirstChild.Type == html.TextNode {
						title = strings.TrimSpace(child.FirstChild.Data)
					}
					if title != "" {
						break
					}
				}
			}
			if code == "" {
				code = pagePattern.FindString(title)
			}
			if pageKey.MatchString(code) {
				current = pageCode(code)
				i, ok := index[current]
				if !ok {
					i = len(pages)
					index[current] = i
					pages = append(pages, ProtoPageMeta{Code: current})
				}
				if pages[i].Title == "" {
					pages[i].Title = title
				}
				if pages[i].Route == "" {
					pages[i].Route = route
				}
			}
			if current != "" {
				for _, key := range []string{"data-story", "data-story-id", "id", "href"} {
					id := strings.ToUpper(strings.TrimPrefix(attrs[key], "#"))
					if backlogExactID.MatchString(id) {
						byStory[id] = append(byStory[id], current)
					}
				}
			}
		} else if n.Type == html.TextNode && current != "" {
			scanBacklogStoryIDs(n.Data, 0, func(id string, _, _ int) { byStory[id] = append(byStory[id], current) })
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child, current)
		}
	}
	visit(root, "")
	return pages, byStory
}

type ClauseCoverageItem struct {
	ID               string   `json:"id"`
	Domain           string   `json:"domain"`
	Status           string   `json:"status"`
	CoveredByStories []string `json:"coveredByStories,omitempty"`
	CoveredByTests   []string `json:"coveredByTests,omitempty"`
}
type ProtoPageCoverageItem struct {
	ProtoPageMeta
	Status           string   `json:"status"`
	CoveredByStories []string `json:"coveredByStories,omitempty"`
	CoveredByTests   []string `json:"coveredByTests,omitempty"`
}
type CoverageSummary struct {
	Known           bool     `json:"known"`
	Status          string   `json:"status"`
	UnknownReason   string   `json:"unknownReason,omitempty"`
	Total           int      `json:"total"`
	Covered         int      `json:"covered"`
	Uncovered       []string `json:"uncovered"`
	Orphan          []string `json:"orphan,omitempty"`
	CoveragePercent *float64 `json:"coveragePercent"`
}
type BacklogCoverageReport struct {
	Clauses struct {
		CoverageSummary
		Items []ClauseCoverageItem `json:"items"`
	} `json:"clauses"`
	ProtoPages struct {
		CoverageSummary
		Pages []ProtoPageCoverageItem `json:"pages"`
		Items []ProtoPageCoverageItem `json:"items"`
	} `json:"protoPages"`
}

type traceHits struct{ stories, tests []string }
type traceIndex map[string]*traceHits

func (idx traceIndex) add(keys []string, id string, test bool) {
	for _, key := range keys {
		hit := idx[key]
		if hit == nil {
			hit = &traceHits{}
			idx[key] = hit
		}
		ids := &hit.stories
		if test {
			ids = &hit.tests
		}
		if !slices.Contains(*ids, id) {
			*ids = append(*ids, id)
		}
	}
}

func (idx traceIndex) evaluate(expected map[string]bool, reason string, emit func(string, string, traceHits)) CoverageSummary {
	summary := CoverageSummary{Total: len(expected), Known: len(expected) > 0, Uncovered: []string{}}
	for id := range idx {
		if _, ok := expected[id]; !ok {
			expected[id] = false
		}
	}
	for _, id := range slices.Sorted(maps.Keys(expected)) {
		status := "covered"
		hits := idx[id]
		switch {
		case !summary.Known:
			status = "unknown"
		case !expected[id]:
			status = "orphan"
			summary.Orphan = append(summary.Orphan, id)
		case hits == nil:
			status = "uncovered"
			summary.Uncovered = append(summary.Uncovered, id)
			hits = &traceHits{}
		default:
			summary.Covered++
		}
		emit(id, status, *hits)
	}
	if !summary.Known {
		summary.Status = "unknown"
		summary.UnknownReason = reason
		return summary
	}
	summary.Status = "covered"
	if len(summary.Uncovered) > 0 {
		summary.Status = "uncovered"
	}
	percent := float64(summary.Covered) * 100 / float64(summary.Total)
	summary.CoveragePercent = &percent
	return summary
}

// BRD 是项目级原件。以锁定单元章节、PRD 中的 Story 编号和全局红线判定归属，分母不随草稿修订漂移。
func scopedBRDClauses(src BacklogSource, stories map[string]bool) []string {
	var ids []string
	var unit *regexp.Regexp
	if src.UnitID != "" {
		unit = regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(src.UnitID) + `\b`)
	}
	section := 0
	for line := range strings.SplitSeq(src.Text, "\n") {
		line = strings.TrimSpace(line)
		matches := unit != nil && unit.MatchString(line)
		if level := len(line) - len(strings.TrimLeft(line, "#")); level > 0 {
			if level <= section {
				section = 0
			}
			if matches {
				section = level
			}
		}
		scanBacklogStoryIDs(line, 0, func(id string, _, _ int) { matches = matches || stories[id] })
		for _, id := range ExtractGinSpaceClauses(line) {
			if section > 0 || matches || strings.HasPrefix(id, "G-") {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func EvaluateBacklogCoverage(sources []BacklogSource, draft BacklogDraft) BacklogCoverageReport {
	var report BacklogCoverageReport
	clauses, pages := map[string]bool{}, map[string]bool{}
	meta := map[string]ProtoPageMeta{}
	stories := map[string]bool{}
	for _, s := range sources {
		if s.Kind == string(PRD) {
			scanBacklogStoryIDs(s.Text, 0, func(id string, _, _ int) { stories[id] = true })
		}
	}
	for _, s := range sources {
		var ids []string
		switch s.Kind {
		case string(PRD), string(AD):
			ids = ExtractGinSpaceClauses(s.Text)
		case "brd":
			ids = scopedBRDClauses(s, stories)
		case string(Proto):
			if s.Format == "html" || s.Format == "text/html" || s.Format == "" {
				for _, p := range ExtractProtoPagesFromHTML(s.Text) {
					pages[p.Code] = true
					meta[p.Code] = p
				}
			}
		}
		for _, id := range ids {
			clauses[id] = true
		}
	}
	c, p := traceIndex{}, traceIndex{}
	for _, s := range draft.Stories {
		c.add(s.ClauseIDs, s.ID, false)
		p.add(s.ProtoPages, s.ID, false)
	}
	for _, t := range draft.Tests {
		c.add(t.ClauseIDs, t.ID, true)
		p.add(t.ProtoPages, t.ID, true)
	}
	report.Clauses.Items = []ClauseCoverageItem{}
	report.Clauses.CoverageSummary = c.evaluate(clauses, "判不了：锁定输入没有可识别的本单元条款", func(id, status string, h traceHits) {
		prefix, _, _ := strings.Cut(id, "-")
		report.Clauses.Items = append(report.Clauses.Items, ClauseCoverageItem{id, prefix, status, h.stories, h.tests})
	})
	report.ProtoPages.Pages = []ProtoPageCoverageItem{}
	report.ProtoPages.CoverageSummary = p.evaluate(pages, "判不了：锁定原型没有可识别的页码", func(id, status string, h traceHits) {
		page := meta[id]
		page.Code = id
		report.ProtoPages.Pages = append(report.ProtoPages.Pages, ProtoPageCoverageItem{page, status, h.stories, h.tests})
	})
	// 兼容接口概述的 items 和契约样例的 pages。
	report.ProtoPages.Items = report.ProtoPages.Pages
	return report
}

func uniqueTrace(values []string) []string {
	seen := map[string]bool{}
	var result []string
	for _, v := range values {
		if !seen[v] {
			seen[v] = true
			result = append(result, v)
		}
	}
	return result
}

func textTrace(text string) ([]string, []string) {
	var pages []string
	for _, m := range pagePattern.FindAllStringSubmatch(text, -1) {
		pages = append(pages, "P"+m[1])
	}
	if key, value := backlogLabel(text); key == "页面" || key == "原型页" || key == "页码" {
		for _, v := range strings.FieldsFunc(value, func(r rune) bool { return strings.ContainsRune("、,，/ ;；", r) }) {
			if pageKey.MatchString(v) {
				pages = append(pages, pageCode(v))
			}
		}
	}
	return ExtractGinSpaceClauses(text), uniqueTrace(pages)
}

func blockTrace(block backlogBlock) ([]string, []string, int) {
	ids, pages := textTrace(block.title)
	last := block.start
	for _, line := range block.lines {
		c, p := textTrace(line.text)
		if len(c)+len(p) > 0 {
			last = line.number
		}
		ids = append(ids, c...)
		pages = append(pages, p...)
	}
	return uniqueTrace(ids), uniqueTrace(pages), last
}

func supportingTrace(sources []BacklogSource, anchors map[string][]BacklogSourceRef, stories []BacklogStory) {
	for _, src := range sources {
		if src.Kind != "brd" && src.Kind != string(AD) && src.Kind != string(Proto) {
			continue
		}
		if src.Kind == string(Proto) && (src.Format == "html" || src.Format == "text/html") {
			_, links := prototypeTrace(src.Text)
			for i := range stories {
				s := &stories[i]
				s.ProtoPages = uniqueTrace(append(s.ProtoPages, links[s.ID]...))
			}
			continue
		}
		lines := strings.Split(src.Text, "\n")
		for i := range stories {
			s := &stories[i]
			for _, ref := range anchors[s.ID] {
				if ref.Kind == src.Kind {
					c, p := textTrace(lines[ref.StartLine-1])
					s.ClauseIDs = uniqueTrace(append(s.ClauseIDs, c...))
					s.ProtoPages = uniqueTrace(append(s.ProtoPages, p...))
				}
			}
		}
	}
}

// NormalizeBacklogTrace 保留 nil（未提交）与 []（清空）的差异。只让编号落账，不接受任意正文。
func NormalizeBacklogTrace(values *[]string, pages bool) (*[]string, error) {
	if values == nil {
		return nil, nil
	}
	if len(*values) > backlogEditFieldsLimit {
		return nil, fmt.Errorf("追溯编号过多")
	}
	out := []string{}
	for _, raw := range *values {
		v := strings.ToUpper(strings.TrimSpace(raw))
		if v == "" {
			continue
		}
		if pages {
			if !pageKey.MatchString(v) {
				return nil, fmt.Errorf("原型页码格式无效")
			}
			out = append(out, pageCode(v))
		} else {
			if !clauseID.MatchString(v) {
				return nil, fmt.Errorf("条款编号格式无效")
			}
			out = append(out, v)
		}
	}
	out = uniqueTrace(out)
	if out == nil {
		out = []string{}
	}
	return &out, nil
}

// normalizeModelTrace 仅用于规整模型输出的追溯编号：
// 展开并保留可识别的 GinSpace 条款编号与原型页码，忽略模型顺手写入的非跟踪编号（如 NF-01/R-01/EC-01）
// 或页码后的中文标题，避免因辅助编号格式差异导致整次 AI Backlog 生成失败；
// 人工编辑接口继续使用严格的 NormalizeBacklogTrace。
func normalizeModelTrace(clauses, pages *[]string) error {
	if clauses != nil {
		extracted := ExtractGinSpaceClauses(strings.Join(*clauses, " "))
		if extracted == nil {
			extracted = []string{}
		}
		if len(extracted) > backlogEditFieldsLimit {
			extracted = extracted[:backlogEditFieldsLimit]
		}
		*clauses = extracted
	}
	if pages != nil {
		out := []string{}
		for _, raw := range *pages {
			v := strings.TrimSpace(raw)
			if v == "" {
				continue
			}
			// 剥离模型可能附带的中文页名说明（例如 "p6-1 计量管理" 或 "P01（首页）"）。
			if idx := strings.IndexAny(v, " \t(（:：—–"); idx > 0 {
				v = strings.TrimSpace(v[:idx])
			}
			if m := pagePattern.FindStringSubmatch(v); m != nil && m[0] == v {
				out = append(out, "P"+m[1])
				continue
			}
			if pageKey.MatchString(v) {
				out = append(out, pageCode(v))
			}
		}
		out = uniqueTrace(out)
		if out == nil {
			out = []string{}
		}
		if len(out) > backlogEditFieldsLimit {
			out = out[:backlogEditFieldsLimit]
		}
		*pages = out
	}
	return nil
}
