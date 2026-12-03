package domain

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// 待确认项（US-017，issue #159）。
//
// 输入里的缺口（BacklogGap）回答的是「这条 Story 有没有可核对的验收」；
// 待确认项回答的是另一件更早的事：PRD 与 AT 对同一条规则写了两套口径，
// 或者同一侧自己前后不一致。这类问题不处理，Agent 只能两者挑一个写进草稿，
// 而挑中的那个会一路走到代码里——所以它是阻塞的，发起执行时也要拦住。
//
// 判据刻意保守：只把「同一要解析成同一个值、值却不相等」算冲突；
// 只在说法上不同（同义词、语序）不报冲突，记一条建议项，不拦执行。
// 宁可少报，也不把同义改写当成冲突让人一条条点掉。

// 待确认项的状态。
const (
	BacklogConflictOpen   = "open"
	BacklogConflictClosed = "closed"
)

// 待确认项的类别：冲突拦执行，建议不拦。
const (
	BacklogConflictTypeConflict = "conflict"
	BacklogConflictTypeHint     = "hint"
)

// BacklogConflictParty 是冲突的一方：哪一类输入、哪一版、第几行、原文。
// 原文与定位都留下，答复的人不必回头翻「当时的输入长什么样」。
type BacklogConflictParty struct {
	Kind    string `json:"kind"`
	Version string `json:"version"`
	Digest  string `json:"digest"`
	Line    int    `json:"line"`
	Text    string `json:"text"`
	Value   string `json:"value,omitempty"`
}

// BacklogConflict 是一条待确认项。
//
// 普通缺口（缺 AT、缺 Given/When/Then）不进这里：它们是「缺」，不是「两套说法」，
// 已经在 BacklogGap 里列过，重复列会让同一件事在页面上出现两次。
type BacklogConflict struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	// Rule 是判据的名字（如「冻结期限」），同一规则的两侧对照才可比。
	Rule string `json:"rule"`
	// StoryIDs 是受影响的 Story：改了答案，这些 Story 的草稿要重出。
	StoryIDs []string             `json:"storyIds"`
	StoryRef []BacklogSourceRef   `json:"storyRefs"`
	PRD      BacklogConflictParty `json:"prd"`
	AT       BacklogConflictParty `json:"at"`
	// Blocking 为真时，未答复就发起执行会被拦下。
	Blocking bool   `json:"blocking"`
	Status   string `json:"status"`
	Reason   string `json:"reason"`
}

// BacklogAnswer 是集中答复落账的内容：谁、什么时候、答了什么。
// 原上传文件不改写——答案是另一条事实，草稿按「锁定输入 + 答案」重出，
// 输入版本线保持用户上传时的原样，审计时两边的先后关系仍然清楚。
type BacklogAnswer struct {
	By   string `json:"by"`
	At   string `json:"at"`
	Text string `json:"text"`
}

// backlogConflictLimit 与缺口共用行数上限的量级：待确认项是人一条条答的，
// 超过这个数说明输入本身该重写了。
const backlogConflictLimit = 256

// backlogConflictAnswerLimit 是答复正文的长度上限：它是一段裁决说明，不是文档。
const backlogConflictAnswerLimit = 4000

// backlogRulePattern 抓「标签：值」形式的口径。标签是判据名，值是会被写进实现的那个数。
var backlogRulePattern = regexp.MustCompile(`^([\p{Han}A-Za-z][\p{Han}A-Za-z0-9 _-]{0,23})[：:]\s*(\S.*)$`)

// backlogConflictID 由「规则 + 两侧原文 + 受影响 Story」算出：同一处冲突在重新生成时
// 编号不变，已经答复过的那条能继续对上号；口径改了就自然成为另一条。
func backlogConflictID(rule, prdText, atText string, storyIDs []string) string {
	key := rule + "\x00" + prdText + "\x00" + atText + "\x00" + strings.Join(storyIDs, ",")
	digest := specSHA(key)
	return "CF-" + strings.ToUpper(digest[len("sha256:"):len("sha256:")+8])
}

// DetectBacklogConflicts 在锁定的 PRD 与 AT 之间找同一条规则的两套口径。
//
// 只按「Story 段落内的口径行」与「该 Story 关联的验收用例里的口径行」对照：
// 不相干的段落之间偶然同名的标签不算冲突，否则会把整份文档搅成噪声。
func DetectBacklogConflicts(sources []BacklogSource, plan BacklogPlan, checks BacklogChecks) ([]BacklogConflict, error) {
	prd, ok := backlogSourceByKind(sources, string(PRD))
	if !ok {
		return nil, fmt.Errorf("待确认项需要 PRD")
	}
	at, ok := backlogSourceByKind(sources, string(AT))
	if !ok {
		return nil, fmt.Errorf("待确认项需要 AT")
	}
	blocks, err := backlogBlocks(prd, "US")
	if err != nil {
		return nil, err
	}
	atBlocks, err := backlogBlocks(at, "AC", "AT")
	if err != nil {
		return nil, err
	}
	planned := map[string]bool{}
	for _, story := range plan.Stories {
		planned[story.ID] = true
	}
	// 验收用例到 Story 的关联以计划为准：生成详情与 Test List 用的是同一份草稿。
	byStory := map[string][]int{}
	for i, test := range checks.Tests {
		for _, id := range test.StoryIDs {
			if planned[id] {
				byStory[id] = append(byStory[id], i)
			}
		}
	}
	out := []BacklogConflict{}
	seen := map[string]bool{}
	for _, block := range blocks {
		storyID := block.id
		if storyID == "" || !planned[storyID] {
			continue
		}
		prdRules := ruleset{}
		for _, line := range block.lines {
			if rule, value, ok := backlogRule(line.text); ok && !prdRules.has(rule) {
				prdRules = append(prdRules, ruleValue{rule, value, line.number, strings.TrimSpace(line.text)})
			}
		}
		if len(prdRules) == 0 {
			continue
		}
		for _, index := range byStory[storyID] {
			// 用例在 AT 里找不到对应段落时没有原文可比，跳过而不是猜。
			atIndex := acBlockIndex(atBlocks, checks.Tests[index].ID)
			if atIndex < 0 {
				continue
			}
			for _, line := range atBlocks[atIndex].lines {
				rule, value, ok := backlogRule(line.text)
				if !ok {
					continue
				}
				left, found := prdRules.find(rule)
				if !found {
					continue
				}
				if left.value == value {
					continue
				}
				// 只有明确是同义改写（全角/半角、空白与标点差异）才放过；
				// 其余写法的不同都算两套口径——「7 天」与「7 个工作日」不是一回事。
				if SameRuleSynonym(left.value, value) {
					continue
				}
				conflict := BacklogConflict{
					Type: BacklogConflictTypeConflict, Rule: rule,
					StoryIDs: []string{storyID}, Blocking: true, Status: BacklogConflictOpen,
					Reason: fmt.Sprintf("PRD 与 AT 对「%s」给出不同口径：PRD 是「%s」，AT 是「%s」", rule, left.value, value),
					PRD:    BacklogConflictParty{Kind: string(PRD), Version: prd.Version, Digest: prd.Digest, Line: left.line, Text: left.text, Value: left.value},
					AT:     BacklogConflictParty{Kind: string(AT), Version: at.Version, Digest: at.Digest, Line: line.number, Text: strings.TrimSpace(line.text), Value: value},
				}
				conflict.ID = backlogConflictID(rule, conflict.PRD.Text, conflict.AT.Text, conflict.StoryIDs)
				if seen[conflict.ID] {
					continue
				}
				seen[conflict.ID] = true
				out = append(out, conflict)
				if len(out) > backlogConflictLimit {
					return nil, fmt.Errorf("待确认项超过 %d 条", backlogConflictLimit)
				}
			}
		}
	}
	// 同一规则在 PRD 自己内部写了两个值也要拦：Agent 无论挑哪个都在猜。
	for _, block := range blocks {
		storyID := block.id
		if storyID == "" || !planned[storyID] {
			continue
		}
		values := ruleset{}
		for _, line := range block.lines {
			rule, value, ok := backlogRule(line.text)
			if !ok {
				continue
			}
			first, found := values.find(rule)
			if !found {
				values = append(values, ruleValue{rule, value, line.number, strings.TrimSpace(line.text)})
				continue
			}
			if first.value == value || SameRuleSynonym(first.value, value) {
				continue
			}
			conflict := BacklogConflict{
				Type: BacklogConflictTypeConflict, Rule: rule,
				StoryIDs: []string{storyID}, Blocking: true, Status: BacklogConflictOpen,
				Reason: fmt.Sprintf("PRD 对「%s」写了两个口径：「%s」与「%s」", rule, first.value, value),
				PRD:    BacklogConflictParty{Kind: string(PRD), Version: prd.Version, Digest: prd.Digest, Line: line.number, Text: strings.TrimSpace(line.text), Value: value},
				AT:     BacklogConflictParty{Kind: string(PRD), Version: prd.Version, Digest: prd.Digest, Line: first.line, Text: first.text, Value: first.value},
			}
			conflict.ID = backlogConflictID(rule, first.text, conflict.PRD.Text, conflict.StoryIDs)
			if seen[conflict.ID] {
				continue
			}
			seen[conflict.ID] = true
			out = append(out, conflict)
		}
	}
	return out, nil
}

func backlogSourceByKind(sources []BacklogSource, kind string) (BacklogSource, bool) {
	i := slices.IndexFunc(sources, func(source BacklogSource) bool { return source.Kind == kind })
	if i < 0 {
		return BacklogSource{}, false
	}
	return sources[i], true
}

func acBlockIndex(blocks []backlogBlock, id string) int {
	if id == "" {
		return -1
	}
	for i, block := range blocks {
		if block.id == id {
			return i
		}
	}
	return -1
}

type ruleValue struct {
	rule  string
	value string
	line  int
	text  string
}

type ruleset []ruleValue

func (r ruleset) find(rule string) (ruleValue, bool) {
	for _, entry := range r {
		if entry.rule == rule {
			return entry, true
		}
	}
	return ruleValue{}, false
}

func (r ruleset) has(rule string) bool {
	_, ok := r.find(rule)
	return ok
}

// backlogRule 从一行里取「判据：值」。过短的值（如「见附录」）不参与比对：
// 占位说法没给出可比的口径，硬比会造出没有意义的冲突。
func backlogRule(line string) (string, string, bool) {
	text := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-*•"))
	match := backlogRulePattern.FindStringSubmatch(text)
	if match == nil {
		return "", "", false
	}
	rule, value := strings.TrimSpace(match[1]), strings.TrimSpace(match[2])
	if rule == "" || value == "" || !backlogComparableValue(value) {
		return "", "", false
	}
	// Story 段落里自己的标签（Task、Owner 等）不是规则口径。
	switch lowerRule(rule) {
	case "task", "任务", "owner", "负责人", "acceptance", "验收", "story", "用户故事",
		"depends", "depends on", "依赖", "output", "交付", "type", "类型", "priority", "优先级":
		return "", "", false
	}
	return rule, value, true
}

func lowerRule(rule string) string { return strings.ToLower(strings.TrimSpace(rule)) }

// backlogComparableValue 只认带数字或用「天/小时/秒/次/元/%」等计量单位的值：
// 那些才是「会改变业务结果」的口径。纯说明文字不参与比对。
var backlogComparableValue = func(value string) bool {
	trimmed := strings.Trim(strings.TrimSpace(value), "。.;；")
	if len([]rune(trimmed)) > 40 {
		return false
	}
	for _, r := range trimmed {
		if r >= '0' && r <= '9' {
			return true
		}
	}
	for _, unit := range []string{"天", "日", "小时", "分钟", "秒", "周", "月", "次", "元", "%"} {
		if strings.Contains(trimmed, unit) {
			return true
		}
	}
	return false
}

// sameRuleSynonym 是刻意留白的口子：同义改写不该报冲突。
// 目前只认「两侧去空白与常见标点后完全相同」与全角/半角数字的写法差异，
// 其余一律报冲突——宁可以后按真实反馈收窄。
func SameRuleSynonym(left, right string) bool {
	norm := func(s string) string {
		s = strings.TrimSpace(s)
		s = strings.NewReplacer("　", "", " ", "", "，", ",", "。", ".", "：", ":").Replace(s)
		return s
	}
	return norm(strings.ToUpper(foldWidth(left))) == norm(strings.ToUpper(foldWidth(right)))
}

// foldWidth 把全角数字与字母折成半角：中文文档里两种写法指的是同一个值。
func foldWidth(s string) string {
	var out strings.Builder
	for _, r := range s {
		switch {
		case r == '\u3000':
			out.WriteRune(' ')
		case r >= '\uff01' && r <= '\uff5e':
			out.WriteRune(r - 0xfee0)
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

// ApplyBacklogAnswers 把答复叠到草稿上：答复之后这一条不再是待确认项。
//
// 不重写输入、不改写草稿里的其他内容——生成结果本身就是确定性函数，
// 重出草稿的是调用方（用同一份锁定输入再算一次），这里只负责状态。
func ApplyBacklogAnswers(conflicts []BacklogConflict, answers map[string]BacklogAnswer) []BacklogConflict {
	out := make([]BacklogConflict, 0, len(conflicts))
	for _, conflict := range conflicts {
		if answer, ok := answers[conflict.ID]; ok && strings.TrimSpace(answer.Text) != "" {
			conflict.Status = BacklogConflictClosed
			conflict.Reason += fmt.Sprintf("\n已答复（%s %s）：%s", answer.By, answer.At, strings.TrimSpace(answer.Text))
		}
		out = append(out, conflict)
	}
	return out
}

// BlockingBacklogConflicts 列出还没答复、且会改变业务结果的待确认项。
// 发起执行时按它拦：留一条没答复的冲突去编码，等于让 Agent 自己挑一个口径。
func BlockingBacklogConflicts(conflicts []BacklogConflict) []string {
	out := []string{}
	for _, conflict := range conflicts {
		if conflict.Blocking && conflict.Status != BacklogConflictClosed {
			out = append(out, conflict.ID)
		}
	}
	return out
}

// NormalizeBacklogAnswer 校验一条答复：空答复等于没答，不落账。
func NormalizeBacklogAnswer(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("答复不能为空：写一句你会怎么裁决这条口径")
	}
	if n := len([]rune(text)); n > backlogConflictAnswerLimit {
		return "", fmt.Errorf("答复不能超过 %d 字", backlogConflictAnswerLimit)
	}
	return text, nil
}
