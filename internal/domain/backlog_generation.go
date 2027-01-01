package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"io"
	"iter"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

type BacklogSource struct {
	UnitID       string      `json:"-"`
	StructuredAD *ADContract `json:"-"`
	ProtoSummary string      `json:"-"`
	Kind         string      `json:"kind"`
	Version      string      `json:"version"`
	Format       string      `json:"format"`
	Text         string      `json:"text"`
	Digest       string      `json:"digest"`
	SourceSeq    int         `json:"sourceSeq"`
}

type BacklogSourceRef struct {
	Kind      string `json:"kind"`
	Version   string `json:"version"`
	Digest    string `json:"digest"`
	SourceSeq int    `json:"sourceSeq"`
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
}

// BacklogInferredIDPrefix 标记 Agent 按内容推导出的 Story 编号：
// 原文没写编号，也找不到可以承接的编号，编号由内容摘要生成。
// 页面据此标「推导建议」，不把它当成原文明确要求（#158）。
const BacklogInferredIDPrefix = "US-AUTO-"

// StaleBacklogStory 只用于页面投影：这条 Story 在当前锁定输入上重新算不出来，
// 不是它在账本里的状态。账本里的草稿保持生成时的原样。
const StaleBacklogStory = "stale"

type BacklogStory struct {
	ClauseIDs      []string           `json:"clauseIds,omitempty"`
	ProtoPages     []string           `json:"protoPages,omitempty"`
	GenerationMode string             `json:"generationMode,omitempty"`
	Model          string             `json:"model,omitempty"`
	ADRefs         []string           `json:"adRefs,omitempty"`
	DataScope      []string           `json:"dataScope,omitempty"`
	ID             string             `json:"id"`
	Title          string             `json:"title"`
	Role           string             `json:"role"`
	Capability     string             `json:"capability"`
	Value          string             `json:"value"`
	Priority       string             `json:"priority"`
	Status         string             `json:"status"`
	Sources        []BacklogSourceRef `json:"sources"`
	AcceptanceIDs  []string           `json:"acceptanceIds"`
	DependsOn      []string           `json:"dependsOn"`
	// StaleReason 只在页面投影里出现：这条在锁定输入上算不出来时说明为什么。
	// 生成结果本身不写这个字段（omitempty）。
	StaleReason string `json:"staleReason,omitempty"`
}

type BacklogTask struct {
	ClauseIDs       []string           `json:"clauseIds,omitempty"`
	ProtoPages      []string           `json:"protoPages,omitempty"`
	ID              string             `json:"id"`
	StoryID         string             `json:"storyId"`
	IDDeclared      bool               `json:"idDeclared,omitempty"`
	Title           string             `json:"title"`
	Owner           string             `json:"owner"`
	Type            string             `json:"type,omitempty"`
	Output          string             `json:"output,omitempty"`
	ResponsibleType string             `json:"responsibleType,omitempty"`
	DependsOn       []string           `json:"dependsOn,omitempty"`
	Sources         []BacklogSourceRef `json:"sources"`
}

type BacklogTest struct {
	ClauseIDs    []string           `json:"clauseIds,omitempty"`
	ProtoPages   []string           `json:"protoPages,omitempty"`
	ID           string             `json:"id"`
	Title        string             `json:"title"`
	Given        string             `json:"given"`
	When         string             `json:"when"`
	Then         string             `json:"then"`
	Type         string             `json:"type,omitempty"`
	Data         string             `json:"data,omitempty"`
	Expected     string             `json:"expected,omitempty"`
	Manual       bool               `json:"manual,omitempty"`
	ManualReason string             `json:"manualReason,omitempty"`
	StoryIDs     []string           `json:"storyIds"`
	Sources      []BacklogSourceRef `json:"sources"`
}

type BacklogGap struct {
	StoryID string `json:"storyId"`
	TestID  string `json:"testId"`
	Reason  string `json:"reason"`
}

type BacklogPlan struct {
	GenerationMode string         `json:"generationMode,omitempty"`
	Model          string         `json:"model,omitempty"`
	Tokens         int            `json:"tokens,omitempty"`
	FallbackReason string         `json:"fallbackReason,omitempty"`
	Stories        []BacklogStory `json:"stories"`
	Tasks          []BacklogTask  `json:"tasks"`
	EmptyReason    string         `json:"emptyReason"`
}

type BacklogChecks struct {
	CheckTokens int           `json:"checkTokens,omitempty"`
	Tests       []BacklogTest `json:"tests"`
	Gaps        []BacklogGap  `json:"gaps"`
}

// unmappedStoryReason 是「这条 Story 没有任何完整且已关联的验收用例」缺口的固定原因。
const unmappedStoryReason = "Story 缺少完整且明确关联的验收测试"

// UnmappedStories 列出没有验收映射的 Story：确认 Backlog 前要据此拦下并点名，
// 不能让人对着「页面能打开」就把没有客观判据的 Story 放行。
func (c BacklogChecks) UnmappedStories() []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(storyID string) {
		if storyID != "" && !seen[storyID] {
			seen[storyID] = true
			out = append(out, storyID)
		}
	}
	// 兼容已生成但尚未记录此缺口的历史草稿。仍有其他有效用例的 Story 可以确认。
	covered := map[string]bool{}
	for _, test := range c.Tests {
		if test.Given == "" || test.When == "" || test.Then == "" || test.missingManualReason() {
			continue
		}
		for _, storyID := range test.StoryIDs {
			covered[storyID] = true
		}
	}
	for _, gap := range c.Gaps {
		if gap.Reason == unmappedStoryReason && !covered[gap.StoryID] {
			add(gap.StoryID)
		}
	}
	for _, test := range c.Tests {
		if !test.missingManualReason() {
			continue
		}
		for _, storyID := range test.StoryIDs {
			if !covered[storyID] {
				add(storyID)
			}
		}
	}
	return out
}

func (t BacklogTest) missingManualReason() bool {
	return t.Manual && backlogReason(t.ManualReason) == ""
}

func (c BacklogChecks) HasMissingManualReasons() bool {
	return slices.ContainsFunc(c.Tests, BacklogTest.missingManualReason)
}

func (c BacklogChecks) RecoverBacklogManualReasons(sources []BacklogSource) BacklogChecks {
	if !c.HasMissingManualReasons() {
		return c
	}
	at, err := backlogSourceOf(sources, string(AT))
	if err != nil {
		return c
	}
	blocks, err := backlogBlocks(at, "AC", "AT")
	if err != nil {
		return c
	}
	type lockedTest struct {
		ref    BacklogSourceRef
		reason string
	}
	locked := make(map[string]lockedTest, len(blocks))
	for _, block := range blocks {
		test, _, last := parseBacklogTest(block)
		if test.Manual && !test.missingManualReason() {
			locked[test.ID] = lockedTest{at.ref(block.start, last), test.ManualReason}
		}
	}
	// 旧版曾丢弃部分原文原因。只从同一快照、同一个 AT 段落补读，已落账的草稿保留原样。
	c.Tests = slices.Clone(c.Tests)
	for i, test := range c.Tests {
		if test.missingManualReason() {
			c.Tests[i].ManualReason = ""
			if match, ok := locked[test.ID]; ok && slices.Contains(test.Sources, match.ref) {
				c.Tests[i].ManualReason = match.reason
			}
		}
	}
	return c
}

type BacklogDraft struct {
	BacklogPlan
	BacklogChecks
	// Conflicts 是待确认项（#159）：与缺口不同，它记的是「同一件事两套说法」。
	// 生成结果里留着它，是为了草稿本身能回答「当时卡在哪些口径上」。
	Conflicts []BacklogConflict `json:"conflicts,omitempty"`
}

const (
	backlogSourceLimit = 2 << 20
	backlogHTMLLimit   = 20 << 20
	backlogOutputLimit = 512 << 10
	backlogBlockLimit  = 256
	backlogRowLimit    = 1024
)

// GenerateBacklogPlan 以锁定的 PRD 确立工作，其他来源只补充原文编号的佐证。调用方负责选定范围及版本。
func GenerateBacklogPlan(sources []BacklogSource) (BacklogPlan, error) {
	prd, err := backlogSourceOf(sources, string(PRD))
	if err != nil {
		return BacklogPlan{}, err
	}
	entries, err := backlogStories(prd)
	if err != nil {
		return BacklogPlan{}, err
	}
	plan := BacklogPlan{Stories: []BacklogStory{}, Tasks: []BacklogTask{}}
	known := make(map[string]bool, len(entries))
	for _, entry := range entries {
		known[entry.story.ID] = !entry.inferredID
	}
	anchors, err := backlogSupportingRefs(sources, entries)
	if err != nil {
		return BacklogPlan{}, err
	}
	for _, entry := range entries {
		story := entry.story
		story.Sources = append(story.Sources, anchors[story.ID]...)
		story.DependsOn = slices.DeleteFunc(story.DependsOn, func(id string) bool {
			return id == story.ID || !known[id]
		})
		plan.Stories = append(plan.Stories, story)
		plan.Tasks = append(plan.Tasks, entry.tasks...)
		if len(plan.Tasks) > backlogRowLimit {
			return BacklogPlan{}, fmt.Errorf("Backlog Task 数量超过 %d", backlogRowLimit)
		}
	}
	supportingTrace(sources, anchors, plan.Stories)
	byID := make(map[string]*BacklogStory, len(plan.Stories))
	for i := range plan.Stories {
		byID[plan.Stories[i].ID] = &plan.Stories[i]
	}
	for i := range plan.Tasks {
		task := &plan.Tasks[i]
		story := byID[task.StoryID]
		task.ClauseIDs, task.ProtoPages = story.ClauseIDs, story.ProtoPages
	}
	assignBacklogTaskDisplayIDs(plan.Tasks)
	if len(plan.Stories) == 0 {
		plan.EmptyReason = "PRD 中缺少写明角色、能力和价值的当前范围 Story"
	}
	if err := limitBacklogOutput(plan, 0); err != nil {
		return BacklogPlan{}, err
	}
	return plan, nil
}

// GenerateBacklogChecks 要求测试步骤来自 AT，关联来自 AT 的 Story 声明或同一批 PRD 的验收引用。
func GenerateBacklogChecks(sources []BacklogSource, plan BacklogPlan) (BacklogChecks, error) {
	at, err := backlogSourceOf(sources, string(AT))
	if err != nil {
		return BacklogChecks{}, err
	}
	prd, err := backlogSourceOf(sources, string(PRD))
	if err != nil {
		return BacklogChecks{}, err
	}
	blocks, err := backlogBlocks(at, "AC", "AT")
	if err != nil {
		return BacklogChecks{}, err
	}
	entries, err := backlogStories(prd)
	if err != nil {
		return BacklogChecks{}, err
	}
	if len(plan.Stories) > backlogBlockLimit {
		return BacklogChecks{}, fmt.Errorf("Backlog Story 数量超过 %d", backlogBlockLimit)
	}
	planned := make(map[string]bool, len(plan.Stories))
	for _, story := range plan.Stories {
		if planned[story.ID] {
			return BacklogChecks{}, fmt.Errorf("Backlog 计划中的 Story %s 重复", story.ID)
		}
		planned[story.ID] = true
		for _, ref := range story.Sources {
			if prd.Kind != "" && ref.Kind == prd.Kind && ref != prd.ref(ref.StartLine, ref.EndLine) {
				return BacklogChecks{}, fmt.Errorf("Backlog Story %s 的 PRD 来源与当前锁定版本不符", story.ID)
			}
		}
	}
	type acceptanceLink struct {
		storyID string
		ref     BacklogSourceRef
	}
	reverse := map[string][]acceptanceLink{}
	inferredIDs := map[string]bool{}
	for _, entry := range entries {
		if planned[entry.story.ID] {
			inferredIDs[entry.story.ID] = entry.inferredID
			for _, link := range entry.acceptance {
				reverse[link.id] = append(reverse[link.id], acceptanceLink{entry.story.ID, prd.ref(link.line, link.line)})
			}
		}
	}

	checks := BacklogChecks{Tests: []BacklogTest{}, Gaps: []BacklogGap{}}
	covered := map[string]bool{}
	seen := map[string]bool{}
	acceptanceBytes := 0
	for _, block := range blocks {
		test, storyIDs, last := parseBacklogTest(block)
		seen[test.ID] = true
		linked := map[string]bool{}
		for _, id := range storyIDs {
			if planned[id] && !inferredIDs[id] {
				linked[id] = true
			} else {
				reason := "AT 引用的 Story 不在当前 Backlog 范围"
				if inferredIDs[id] {
					reason = "Story 原文无编号，需在 PRD 中明确引用验收编号"
				}
				checks.Gaps = append(checks.Gaps, BacklogGap{id, test.ID, reason})
				if len(checks.Gaps) > backlogRowLimit {
					return BacklogChecks{}, fmt.Errorf("Backlog 验收缺口超过 %d 条", backlogRowLimit)
				}
			}
		}
		var traceLast int
		test.ClauseIDs, test.ProtoPages, traceLast = blockTrace(block)
		test.Sources = []BacklogSourceRef{at.ref(block.start, max(last, traceLast))}
		for _, link := range reverse[test.ID] {
			linked[link.storyID] = true
			test.Sources = append(test.Sources, link.ref)
		}
		for _, story := range plan.Stories {
			if linked[story.ID] {
				test.StoryIDs = append(test.StoryIDs, story.ID)
			}
		}
		if len(test.StoryIDs) == 0 && len(storyIDs) == 0 {
			checks.Gaps = append(checks.Gaps, BacklogGap{TestID: test.ID, Reason: "缺少明确的 Story 关联"})
		}
		if test.Given == "" || test.When == "" || test.Then == "" {
			gapStories := test.StoryIDs
			if len(gapStories) == 0 {
				gapStories = []string{""}
			}
			for _, id := range gapStories {
				checks.Gaps = append(checks.Gaps, BacklogGap{id, test.ID, "Given、When、Then 缺项或重复"})
			}
		} else {
			// 完整用例可以留待人工关联，覆盖情况仍只按已关联的 Story 计算。
			checks.Tests = append(checks.Tests, test)
			acceptanceBytes += len(test.StoryIDs) * (len(test.ID) + 3)
			if !test.missingManualReason() {
				for _, id := range test.StoryIDs {
					covered[id] = true
				}
			}
		}
		if len(checks.Gaps) > backlogRowLimit {
			return BacklogChecks{}, fmt.Errorf("Backlog 验收缺口超过 %d 条", backlogRowLimit)
		}
	}
	for _, entry := range entries {
		if planned[entry.story.ID] {
			for _, link := range entry.acceptance {
				if !seen[link.id] {
					checks.Gaps = append(checks.Gaps, BacklogGap{entry.story.ID, link.id, "PRD 引用的验收编号在当前 AT 中缺失"})
					if len(checks.Gaps) > backlogRowLimit {
						return BacklogChecks{}, fmt.Errorf("Backlog 验收缺口超过 %d 条", backlogRowLimit)
					}
				}
			}
		}
	}
	for _, story := range plan.Stories {
		if !covered[story.ID] {
			checks.Gaps = append(checks.Gaps, BacklogGap{StoryID: story.ID, Reason: unmappedStoryReason})
		}
	}
	if len(checks.Gaps) > backlogRowLimit {
		return BacklogChecks{}, fmt.Errorf("Backlog 验收缺口超过 %d 条", backlogRowLimit)
	}
	if err := limitBacklogOutput(checks, acceptanceBytes); err != nil {
		return BacklogChecks{}, err
	}
	return checks, nil
}

func AssembleBacklogDraft(plan BacklogPlan, checks BacklogChecks) BacklogDraft {
	plan.Tokens += checks.CheckTokens
	checks.CheckTokens = 0
	byStory := map[string][]string{}
	for _, test := range checks.Tests {
		for _, id := range test.StoryIDs {
			if !slices.Contains(byStory[id], test.ID) {
				byStory[id] = append(byStory[id], test.ID)
			}
		}
	}
	// 计划可以被两阶段调用方复用，组装时不能把测试关联写回输入。
	plan.Stories = slices.Clone(plan.Stories)
	for i := range plan.Stories {
		plan.Stories[i].AcceptanceIDs = append([]string{}, byStory[plan.Stories[i].ID]...)
	}
	return BacklogDraft{BacklogPlan: plan, BacklogChecks: checks}
}

func (s BacklogSource) ref(first, last int) BacklogSourceRef {
	return BacklogSourceRef{s.Kind, s.Version, s.Digest, s.SourceSeq, first, last}
}

func backlogSourceOf(sources []BacklogSource, kind string) (BacklogSource, error) {
	var selected BacklogSource
	for _, source := range sources {
		if source.Kind != kind {
			continue
		}
		if selected.Kind != "" {
			return BacklogSource{}, fmt.Errorf("Backlog %s 有多个锁定来源", kind)
		}
		limit := backlogSourceLimit
		format := strings.ToLower(strings.TrimSpace(source.Format))
		if kind == string(Proto) && (format == "html" || format == "text/html") {
			format, limit = "html", backlogHTMLLimit
		}
		if len(source.Text) > limit {
			return BacklogSource{}, fmt.Errorf("Backlog %s 正文超过 %d 字节", kind, limit)
		}
		if source.SourceSeq <= 0 || strings.TrimSpace(source.Version) == "" || source.Digest != specSHA(source.Text) {
			return BacklogSource{}, fmt.Errorf("Backlog %s 的版本、落账序号或正文 SHA-256 无效", kind)
		}
		switch {
		case format == "md" || format == "markdown" || format == "text/markdown":
		case kind == string(Proto) && format == "html":
		default:
			return BacklogSource{}, fmt.Errorf("Backlog %s 需要 Markdown 正文", kind)
		}
		if !utf8.ValidString(source.Text) || strings.ContainsFunc(source.Text, func(r rune) bool {
			return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
		}) {
			return BacklogSource{}, fmt.Errorf("Backlog %s 需要有效的 UTF-8 Markdown", kind)
		}
		selected = source
		selected.Format = format
	}
	return selected, nil
}

func limitBacklogOutput(output any, assemblyBytes int) error {
	data, err := json.Marshal(output)
	if err != nil {
		return err
	}
	if len(data)+assemblyBytes > backlogOutputLimit {
		return fmt.Errorf("Backlog 结构化结果超过 %d 字节", backlogOutputLimit)
	}
	return nil
}

type backlogLine struct {
	number  int
	text    string
	depth   int
	bullet  bool
	indent  bool
	section string
}

type backlogBlock struct {
	id, title     string
	start         int
	lines         []backlogLine
	narrative     []string
	narrativeLine int
}

const backlogIDPattern = `(?:US|AC|AT)-[a-z0-9]+(?:-[a-z0-9]+)*`

var (
	backlogHeading    = regexp.MustCompile(`^(#{1,6})[ \t]+(.*)$`)
	backlogHeadingEnd = regexp.MustCompile(`[ \t]+#+$`)
	backlogListMarker = regexp.MustCompile(`^(?:[-+*]|[0-9]+[.)])[ \t]+`)
	backlogBlockID    = regexp.MustCompile(`(?i)^[\x60*]{0,2}(` + backlogIDPattern + `)[\x60*]{0,2}(?:[ \t:：—–]+(.*)|$)$`)
	backlogExactID    = regexp.MustCompile(`(?i)^` + backlogIDPattern + `$`)
	backlogStoryID    = regexp.MustCompile(`(?i)US-[a-z0-9]+(?:-[a-z0-9]+)*`)
	backlogRawTag     = regexp.MustCompile(`(?i)^<(script|style|pre|textarea|template)(?:[ \t>]|$)`)
	backlogField      = regexp.MustCompile(`^\*{0,2}([^:：*]+?)\*{0,2}\s*[:：]\*{0,2}\s*(.*)$`)
	backlogStoryCN    = regexp.MustCompile(`^作为\s*(.+?)[，,]?\s*我希望\s*(.+?)[，,]?\s*以便\s*(.+)$`)
	backlogStoryEN    = regexp.MustCompile(`(?i)^as\s+(?:(?:a|an|the)\s+)?(.+?)[,]?\s+i (?:want|would like)(?: to)?\s+(.+?)[,]?\s+so(?: that)?\s+(.+)$`)
	backlogStep       = regexp.MustCompile(`(?i)^\*{0,2}(given|when|then)\*{0,2}(?:[：:]\*{0,2}\s*|\s+|$)(.*)$`)
	backlogInlineTest = regexp.MustCompile(`(?i)^Given[ :：]+(.+?)\s+When[ :：]+(.+?)\s+Then[ :：]+(.+)$`)
)

func backlogMarkdownLines(text string) iter.Seq[backlogLine] {
	return func(yield func(backlogLine) bool) {
		var ignored backlogMarkdown
		excluded, number := 0, 0
		for raw := range strings.SplitSeq(strings.TrimPrefix(text, "\ufeff"), "\n") {
			number++
			line := backlogLine{number: number, indent: strings.HasPrefix(raw, "    ") || strings.HasPrefix(raw, "\t")}
			line.text = ignored.content(strings.TrimSpace(raw))
			if line.text == "" {
				continue
			}
			if heading := backlogHeading.FindStringSubmatch(line.text); heading != nil && !line.indent {
				line.depth = len(heading[1])
				if excluded != 0 && line.depth > excluded {
					continue
				}
				excluded = 0
				line.text = backlogHeadingEnd.ReplaceAllString(heading[2], "")
				switch strings.ToLower(strings.Trim(line.text, " *:：")) {
				case "out of scope", "non-goals", "examples", "范围外", "不在范围", "非目标", "示例":
					excluded = line.depth
					// 先关闭前一条工作项，范围恢复后正文属于新的章节。
					line.text = ""
				}
			}
			if excluded == 0 || line.depth == excluded {
				if marker := backlogListMarker.FindStringIndex(line.text); marker != nil {
					line.bullet, line.text = true, line.text[marker[1]:]
				}
				if !yield(line) {
					return
				}
			}
		}
	}
}

// BacklogDuplicateIDError 让执行侧能指出重复位置，避免把原文编号和消息直接展示给用户。
type BacklogDuplicateIDError struct {
	Kind string
	ID   string
	Line int
}

func (e *BacklogDuplicateIDError) Error() string {
	return fmt.Sprintf("Backlog %s 编号 %s 重复（第 %d 行）", e.Kind, e.ID, e.Line)
}

func backlogBlocks(source BacklogSource, kinds ...string) ([]backlogBlock, error) {
	var blocks []backlogBlock
	seen := map[string]bool{}
	var current *backlogBlock
	depth, section := 0, ""
	add := func(block backlogBlock) error {
		if len(blocks) == backlogBlockLimit {
			return fmt.Errorf("Backlog %s 块数量超过 %d", source.Kind, backlogBlockLimit)
		}
		blocks = append(blocks, block)
		current = &blocks[len(blocks)-1]
		section = ""
		return nil
	}
	for line := range backlogMarkdownLines(source.Text) {
		if line.indent && (current == nil || !line.bullet) {
			continue
		}
		match := backlogBlockID.FindStringSubmatch(line.text)
		if match != nil && (line.depth > 0 || section == "" || !line.bullet) {
			id := strings.ToUpper(match[1])
			current, section = nil, ""
			if !slices.Contains(kinds, id[:2]) {
				continue
			}
			if seen[id] {
				return nil, &BacklogDuplicateIDError{Kind: source.Kind, ID: id, Line: line.number}
			}
			seen[id], depth = true, line.depth
			if err := add(backlogBlock{id: id, title: strings.TrimSpace(match[2]), start: line.number}); err != nil {
				return nil, err
			}
			continue
		}
		if line.depth > 0 {
			section = ""
			if current != nil && line.depth > depth && source.Kind == string(PRD) {
				switch strings.ToLower(strings.Trim(line.text, " *:：")) {
				case "tasks", "任务":
					section = "task"
				case "acceptance", "acceptance criteria", "验收", "验收标准":
					section = "acceptance"
				}
			}
			if section == "" {
				current = nil
			}
			continue
		}
		if source.Kind == string(PRD) && section == "" {
			if narrative := backlogNarrative(line.text); narrative != nil {
				if current == nil || current.narrative != nil {
					depth = 0
					if err := add(backlogBlock{start: line.number}); err != nil {
						return nil, err
					}
				}
				current.narrative, current.narrativeLine = narrative, line.number
			}
		}
		if current != nil {
			if line.bullet {
				line.section = section
			}
			current.lines = append(current.lines, line)
		}
	}
	return blocks, nil
}

type backlogMarkdown struct {
	fence   byte
	width   int
	comment bool
	rawTag  string
}

func (m *backlogMarkdown) content(line string) string {
	if m.rawTag != "" {
		if strings.Contains(strings.ToLower(line), "</"+m.rawTag+">") {
			m.rawTag = ""
		}
		return ""
	}
	if !m.comment && len(line) >= 3 && (line[0] == '`' || line[0] == '~') {
		run := len(line) - len(strings.TrimLeft(line, string(line[0])))
		if m.fence == 0 && run >= 3 {
			m.fence, m.width = line[0], run
			return ""
		}
		if m.fence == line[0] && run >= m.width && strings.TrimSpace(line[run:]) == "" {
			m.fence = 0
			return ""
		}
	}
	if m.fence != 0 || strings.HasPrefix(line, ">") {
		return ""
	}
	if !m.comment {
		if tag := backlogRawTag.FindStringSubmatch(line); tag != nil {
			name := strings.ToLower(tag[1])
			if !strings.Contains(strings.ToLower(line), "</"+name+">") {
				m.rawTag = name
			}
			return ""
		}
		if !strings.Contains(line, "<!--") {
			return line
		}
	}
	// 注释里的示例即使有完整编号也不构成证据，且不能改变原文行号。
	var visible strings.Builder
	for line != "" {
		if m.comment {
			_, after, closed := strings.Cut(line, "-->")
			m.comment, line = !closed, after
		} else {
			before, after, opened := strings.Cut(line, "<!--")
			visible.WriteString(before)
			if opened {
				visible.WriteByte(' ')
			}
			m.comment, line = opened, after
		}
	}
	return strings.TrimSpace(visible.String())
}

type backlogLink struct {
	id   string
	line int
}

type backlogStoryEntry struct {
	story      BacklogStory
	tasks      []BacklogTask
	acceptance []backlogLink
	inferredID bool
}

func backlogStories(prd BacklogSource) ([]backlogStoryEntry, error) {
	blocks, err := backlogBlocks(prd, "US")
	if err != nil {
		return nil, err
	}
	used := map[string]bool{}
	for _, block := range blocks {
		if block.id != "" {
			used[block.id] = true
		}
	}
	var entries []backlogStoryEntry
	for _, block := range blocks {
		if block.narrative == nil {
			continue
		}
		inferred := block.id == ""
		if inferred {
			// 内容不变时，移动段落或换版本不会改号。先为原文编号保留位置。
			digest := specSHA(strings.Join(block.narrative, "\x00"))
			base := BacklogInferredIDPrefix + strings.ToUpper(digest[len("sha256:"):len("sha256:")+16])
			block.id = base
			for n := 2; used[block.id]; n++ {
				block.id = fmt.Sprintf("%s-%d", base, n)
			}
			used[block.id] = true
		}
		entry := parseBacklogStory(prd, block)
		entry.inferredID = inferred
		entries = append(entries, entry)
	}
	return entries, nil
}

func backlogNarrative(line string) []string {
	if key, value := backlogLabel(line); key == "story" || key == "用户故事" {
		line = value
	}
	text := strings.Trim(line, "*")
	match := backlogStoryCN.FindStringSubmatch(text)
	if match == nil {
		match = backlogStoryEN.FindStringSubmatch(text)
	}
	if match == nil {
		return nil
	}
	parts := match[1:]
	for i, part := range parts {
		parts[i] = backlogText(part)
		if parts[i] == "" {
			return nil
		}
	}
	return parts
}

func parseBacklogStory(prd BacklogSource, block backlogBlock) backlogStoryEntry {
	story := BacklogStory{
		ID: block.id, Title: block.title, Status: StDraft,
		Role: block.narrative[0], Capability: block.narrative[1], Value: block.narrative[2],
		DependsOn: []string{}, AcceptanceIDs: []string{},
	}
	entry := backlogStoryEntry{}
	var traceLast int
	story.ClauseIDs, story.ProtoPages, traceLast = blockTrace(block)
	last := block.narrativeLine
	taskLine := 0
	taskOwnerDeclared := false
	seenDependencies, seenAcceptance := map[string]bool{}, map[string]bool{}
	for _, line := range block.lines {
		key, value := backlogLabel(line.text)
		// 无前缀的 Tasks 列表项也允许方括号字段，方括号内的冒号不表示行级标签。
		if line.section != "" && (key == "" || (line.section == "task" && strings.ContainsRune(key, '['))) {
			key, value = line.section, line.text
		}
		switch key {
		case "task", "任务":
			task, ownerDeclared := parseBacklogTask(value)
			if backlogText(task.Title) != "" {
				task.StoryID, task.Sources = story.ID, []BacklogSourceRef{prd.ref(line.number, line.number)}
				entry.tasks = append(entry.tasks, task)
				taskLine, taskOwnerDeclared = line.number, ownerDeclared
				continue
			}
		case "owner", "负责人":
			if taskLine != 0 && line.number == taskLine+1 && value != "" {
				task := &entry.tasks[len(entry.tasks)-1]
				task.Sources[0].EndLine = line.number
				if taskOwnerDeclared && !strings.EqualFold(task.Owner, value) {
					// 原文指定了不同的负责人，无法据此授权提交。
					task.Owner = ""
				} else {
					task.Owner = value
				}
			}
		case "priority", "优先级":
			if value != "" {
				story.Priority, last = value, max(last, line.number)
			}
		case "depends on", "depends-on", "dependson", "依赖":
			if ids := backlogIDs(value, seenDependencies, "US"); len(ids) > 0 {
				story.DependsOn = append(story.DependsOn, ids...)
				last = max(last, line.number)
			}
		case "acceptance", "acceptance criteria", "ac", "验收", "验收标准":
			for _, id := range backlogIDs(value, seenAcceptance, "AC", "AT") {
				entry.acceptance = append(entry.acceptance, backlogLink{id, line.number})
				last = max(last, line.number)
			}
		}
		taskLine = 0
	}
	if story.Title == "" {
		story.Title = story.Capability
	}
	story.Sources = []BacklogSourceRef{prd.ref(block.start, last)}
	// 旧草稿按完整行号核对引用，延长原引用会使历史 Story 被误判失效。
	if traceLast > last {
		story.Sources = append(story.Sources, prd.ref(last+1, traceLast))
	}
	entry.story = story
	return entry
}

var (
	backlogTaskTag      = regexp.MustCompile(`(?i)\[(id|type|output|depends-on|responsible|owner)[ \t]*[:：]([^\[\]]*)\]`)
	backlogStableTaskID = regexp.MustCompile(`^[A-Z0-9]+(?:-[A-Z0-9]+)*$`)
)

func parseBacklogTask(text string) (BacklogTask, bool) {
	fields := map[string]string{}
	var dependencies []string
	end := len(text)
	// 仅末尾连续的显式字段属于元数据，旧标题中的普通方括号仍是原文。
	for _, match := range slices.Backward(backlogTaskTag.FindAllStringSubmatchIndex(text, -1)) {
		if strings.TrimSpace(text[match[1]:end]) != "" ||
			(match[0] > 0 && !strings.ContainsRune(" \t", rune(text[match[0]-1]))) {
			break
		}
		key := strings.ToLower(text[match[2]:match[3]])
		value := strings.TrimSpace(text[match[4]:match[5]])
		if key == "id" {
			value = strings.ToUpper(value)
		}
		if key == "depends-on" {
			dependencies = append(dependencies, value)
		} else {
			previous, exists := fields[key]
			if exists && previous != value {
				// 有冲突的字段无法充当可靠声明，尤其不能据此授权。
				value = ""
			}
			fields[key] = value
		}
		end = match[0]
	}

	task := BacklogTask{Title: strings.TrimSpace(text[:end]), Type: fields["type"], Output: fields["output"], Owner: fields["owner"]}
	declaredID, declared := fields["id"]
	task.IDDeclared = declared
	if backlogStableTaskID.MatchString(declaredID) {
		task.ID = declaredID
	}
	switch responsible := strings.ToLower(fields["responsible"]); responsible {
	case BacklogTaskManual, BacklogTaskAgent:
		task.ResponsibleType = responsible
	}
	seen := map[string]bool{}
	for _, declaration := range slices.Backward(dependencies) {
		tokens := strings.FieldsFunc(declaration, func(r rune) bool {
			return unicode.IsSpace(r) || strings.ContainsRune(",，、;；", r)
		})
		if len(tokens) == 0 {
			// 显式空依赖是缺失的引用，不能当成从未声明依赖。
			tokens = []string{""}
		}
		for _, token := range tokens {
			// 未识别或不存在的引用也要交给依赖校验，忽略它们会提前放行。
			id := strings.ToUpper(strings.Trim(token, "`*"))
			if !seen[id] {
				task.DependsOn = append(task.DependsOn, id)
				seen[id] = true
			}
		}
	}
	_, ownerDeclared := fields["owner"]
	return task, ownerDeclared
}

func assignBacklogTaskDisplayIDs(tasks []BacklogTask) {
	used := map[string]bool{}
	positions := map[string]int{}
	for i := range tasks {
		task := &tasks[i]
		positions[task.StoryID]++
		if task.IDDeclared {
			used[task.ID] = true
		} else {
			task.ID = fmt.Sprintf("%s-T%d", task.StoryID, positions[task.StoryID])
		}
	}
	for i := range tasks {
		task := &tasks[i]
		if task.IDDeclared || !used[task.ID] {
			continue
		}
		// 只移动与显式编号冲突的展示号，并从已有行号之后取号，保住其余旧式编号。
		for used[task.ID] {
			positions[task.StoryID]++
			task.ID = fmt.Sprintf("%s-T%d", task.StoryID, positions[task.StoryID])
		}
		used[task.ID] = true
	}
}

func parseBacklogTest(block backlogBlock) (BacklogTest, []string, int) {
	test := BacklogTest{ID: block.id, Title: block.title, StoryIDs: []string{}}
	if test.Title == "" {
		test.Title = test.ID
	}
	var ids []string
	seenIDs := map[string]bool{}
	last := block.start
	steps := map[string]string{}
	set := func(key, value string) {
		// 重复步骤含义不确定，不能择一充当验证依据。
		if _, exists := steps[key]; exists {
			steps[key] = ""
		} else {
			steps[key] = backlogText(value)
		}
	}
	for _, line := range block.lines {
		key, value := backlogLabel(line.text)
		switch key {
		case "story", "stories", "story id", "story ids", "storyid", "storyids", "用户故事", "关联故事":
			if refs := backlogIDs(value, seenIDs, "US"); len(refs) > 0 {
				ids = append(ids, refs...)
				last = line.number
			}
		default:
			if match := backlogInlineTest.FindStringSubmatch(line.text); match != nil {
				set("given", match[1])
				set("when", match[2])
				set("then", match[3])
				last = line.number
				continue
			}
			if key == "类型" || key == "test type" || key == "type" {
				test.Type = backlogText(value)
				last = line.number
				continue
			}
			if key == "数据" || key == "数据需求" || key == "data" || key == "data needs" {
				test.Data = backlogText(value)
				last = line.number
				continue
			}
			if key == "预期" || key == "预期结果" || key == "结果" || key == "expected" || key == "expected result" {
				test.Expected = backlogText(value)
				last = line.number
				continue
			}
			if key == "自动化" || key == "自动" || key == "auto" || key == "automated" || key == "人工" || key == "manual" {
				test.Manual, test.ManualReason = backlogManualFlag(key, value)
				last = line.number
				continue
			}
			if match := backlogStep.FindStringSubmatch(line.text); match != nil {
				set(strings.ToLower(match[1]), match[2])
				last = line.number
			}
		}
	}
	test.Given, test.When, test.Then = steps["given"], steps["when"], steps["then"]
	return test, ids, last
}

func backlogLabel(text string) (string, string) {
	if match := backlogField.FindStringSubmatch(text); match != nil {
		return strings.ToLower(strings.TrimSpace(match[1])), strings.TrimSpace(match[2])
	}
	return "", ""
}

func backlogIDs(text string, seen map[string]bool, kinds ...string) []string {
	var ids []string
	for _, token := range strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",，、;；", r)
	}) {
		id := strings.ToUpper(strings.Trim(token, "`*"))
		if !seen[id] && backlogExactID.MatchString(id) && slices.Contains(kinds, id[:2]) {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

func backlogText(text string) string {
	text = strings.Trim(strings.TrimSuffix(strings.TrimSpace(text), "."), " \t,，;；。")
	switch strings.ToLower(text) {
	case "tbd", "todo", "待补", "待定", "...", "…":
		return ""
	}
	return text
}

// backlogManualFlag 将是非标记和真实的人工原因分别保存。
func backlogManualFlag(key, value string) (bool, string) {
	value = backlogText(value)
	marker, explanation := value, ""
	if i := strings.IndexAny(value, "（("); i >= 0 && (strings.HasSuffix(value, ")") || strings.HasSuffix(value, "）")) {
		_, opening := utf8.DecodeRuneInString(value[i:])
		_, closing := utf8.DecodeLastRuneInString(value)
		marker, explanation = value[:i], value[i+opening:len(value)-closing]
	}
	manualKey := key == "人工" || key == "manual"
	switch strings.ToLower(strings.Trim(marker, " \t。.！!：:")) {
	case "是", "yes", "true", "":
		if manualKey {
			return true, backlogReason(explanation)
		}
		return false, ""
	case "否", "no", "false", "不是", "不能", "无法":
		if !manualKey {
			return true, backlogReason(explanation)
		}
		return false, ""
	case "人工", "manual", "手工", "必需", "必须":
		return true, backlogReason(explanation)
	case "自动", "auto", "automated":
		return false, ""
	}
	if manualKey {
		return true, backlogReason(value)
	}
	lower := strings.ToLower(value)
	for _, token := range []string{"人工", "manual", "真人", "手测", "手工"} {
		if strings.Contains(lower, token) {
			return true, backlogReason(value)
		}
	}
	return false, ""
}

func backlogReason(text string) string {
	text = strings.TrimSpace(text)
	switch strings.ToLower(strings.Trim(text, " \t\r\n。.!！-—（）()")) {
	case "", "tbd", "todo", "n/a", "待补充", "待填写", "待定":
		return ""
	default:
		return text
	}
}

func backlogSupportingRefs(sources []BacklogSource, entries []backlogStoryEntry) (map[string][]BacklogSourceRef, error) {
	known := map[string]bool{}
	for _, entry := range entries {
		if !entry.inferredID {
			known[entry.story.ID] = true
		}
	}
	refs := map[string][]BacklogSourceRef{}
	if len(known) == 0 {
		return refs, nil
	}
	for _, kind := range []string{"brd", string(AD), string(Proto)} {
		source, err := backlogSourceOf(sources, kind)
		if err != nil {
			return nil, err
		}
		if source.Kind == "" {
			continue
		}
		seen := map[string]bool{}
		add := func(id string, first, last int) {
			if known[id] && !seen[id] {
				refs[id] = append(refs[id], source.ref(first, last))
				seen[id] = true
			}
		}
		if source.Format == "html" {
			if err := scanBacklogHTML(source.Text, add); err != nil {
				return nil, err
			}
			continue
		}
		for line := range backlogMarkdownLines(source.Text) {
			if !line.indent {
				scanBacklogStoryIDs(line.text, line.number, add)
			}
		}
	}
	return refs, nil
}

func scanBacklogStoryIDs(text string, line int, add func(string, int, int)) {
	isIDByte := func(b byte) bool {
		return b == '-' || b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
	}
	for _, span := range backlogStoryID.FindAllStringIndex(text, -1) {
		start, end := span[0], span[1]
		if (start == 0 || !isIDByte(text[start-1])) && (end == len(text) || !isIDByte(text[end])) {
			add(strings.ToUpper(text[start:end]), line, line)
		}
	}
}

func scanBacklogHTML(text string, add func(string, int, int)) error {
	// 按原始 token 计行，实体展开和 HTML 错误恢复都不能改变证据行号。
	z := html.NewTokenizer(strings.NewReader(text))
	line, hidden := 1, ""
	for {
		token := z.Next()
		raw := z.Raw()
		first := line
		line += bytes.Count(raw, []byte{'\n'})
		switch token {
		case html.ErrorToken:
			if errors.Is(z.Err(), io.EOF) {
				return nil
			}
			return fmt.Errorf("Backlog 原型无法读取：%w", z.Err())
		case html.EndTagToken:
			if hidden != "" && z.Token().Data == hidden {
				hidden = ""
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			if hidden != "" {
				continue
			}
			tag := z.Token()
			switch tag.Data {
			case "head", "script", "style", "pre", "code", "textarea", "template":
				if token == html.StartTagToken {
					hidden = tag.Data
				}
				continue
			}
			for _, attr := range tag.Attr {
				id := strings.ToUpper(strings.TrimSpace(attr.Val))
				switch attr.Key {
				case "href":
					if !strings.HasPrefix(id, "#") {
						continue
					}
					id = strings.TrimPrefix(id, "#")
				case "id", "data-story", "data-story-id":
				default:
					continue
				}
				if backlogExactID.MatchString(id) {
					add(id, first, line)
				}
			}
		case html.TextToken:
			if hidden == "" {
				for physical := range strings.SplitSeq(string(raw), "\n") {
					scanBacklogStoryIDs(stdhtml.UnescapeString(physical), first, add)
					first++
				}
			}
		}
	}
}
