package domain

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

type BacklogRunContract struct {
	Spec    ServiceSpec               `json:"spec"`
	Stories []BacklogRunStoryContract `json:"stories"`
}

type BacklogRunStoryContract struct {
	StoryID string   `json:"storyId"`
	Actions []string `json:"actions"`
}

type BacklogRunContractGap struct {
	StoryID string `json:"storyId,omitempty"`
	TestID  string `json:"testId,omitempty"`
	Detail  string `json:"detail"`
}

// ResolveBacklogRunContract 在锁定 AD 中读取一个标记为 backlog-run-contract 的 Markdown 围栏，
// 围栏正文是 BacklogRunContract JSON 对象。spec.scenarios 按锁定 AT 的 AC 编号填写
// action、expectedStatus、input，以及查询所需的 lookupExisting。登记或查询已登记记录时，
// 空样例须显式写为 {}。stories 按 Story 编号列出 Go 服务实现的 register 或 lookup。
// AD 未列场景时，只有 AT 有明确的 JSON 数据与 HTTP 期望，且关联 Story 只声明一个登记操作，才合成登记场景。
// 场景标题和 Given/When/Then 从锁定草稿复制。AD 缺少可用契约时，DA 可为本轮范围补交完整对象。
func ResolveBacklogRunContract(draft BacklogDraft, includedStoryIDs []string, lockedAD string, supplied *BacklogRunContract) (BacklogRunContract, []BacklogRunContractGap) {
	var gaps []BacklogRunContractGap
	stories := make(map[string]bool, len(draft.Stories))
	for _, story := range draft.Stories {
		stories[story.ID] = false
	}
	for _, id := range includedStoryIDs {
		switch included, known := stories[id]; {
		case id == "" || !known:
			gaps = append(gaps, BacklogRunContractGap{StoryID: id, Detail: "请使用锁定 Backlog 中的 Story 编号"})
		case included:
			gaps = append(gaps, BacklogRunContractGap{StoryID: id, Detail: "本轮 Story 编号重复，请只选择一次"})
		default:
			stories[id] = true
		}
	}
	if len(gaps) != 0 {
		return BacklogRunContract{}, gaps
	}
	if len(includedStoryIDs) == 0 {
		return BacklogRunContract{}, []BacklogRunContractGap{{Detail: "请至少选择一条 Story"}}
	}

	tests := make(map[string]BacklogTest, len(draft.Tests))
	var automatic []BacklogTest
	for _, test := range draft.Tests {
		storyID := runContractStory(test, stories)
		if previous, duplicate := tests[test.ID]; duplicate {
			if storyID == "" {
				storyID = runContractStory(previous, stories)
			}
			if storyID != "" {
				gaps = append(gaps, BacklogRunContractGap{storyID, test.ID, "锁定 AT 的编号重复，请先修订 Backlog"})
			}
			continue
		}
		tests[test.ID] = test
		if storyID != "" && !test.Manual {
			if !specScenarioID.MatchString(test.ID) {
				gaps = append(gaps, BacklogRunContractGap{storyID, test.ID, "Go 执行器要求自动验收编号采用 AC- 加 1 至 6 位数字，请先修订锁定 Backlog"})
			}
			automatic = append(automatic, test)
		}
	}
	if len(gaps) != 0 {
		return BacklogRunContract{}, gaps
	}
	fromAD, err := readBacklogRunContract(lockedAD)
	if err == nil {
		deriveBacklogRunScenarios(&fromAD, stories, automatic)
		resolved, adGaps := checkBacklogRunContract(fromAD, includedStoryIDs, stories, tests, automatic, true)
		if len(adGaps) == 0 || supplied == nil {
			return resolved, adGaps
		}
	}
	if supplied != nil {
		return checkBacklogRunContract(*supplied, includedStoryIDs, stories, tests, automatic, false)
	}
	for _, test := range automatic {
		gaps = append(gaps, BacklogRunContractGap{runContractStory(test, stories), test.ID,
			err.Error() + "；请在锁定 AD 中提供明确执行数据，或由 DA 补交本轮契约"})
	}
	if len(automatic) == 0 {
		for _, id := range includedStoryIDs {
			gaps = append(gaps, BacklogRunContractGap{StoryID: id, Detail: err.Error() + "；请由 DA 补齐服务模型与 Story 操作映射"})
		}
	}
	return BacklogRunContract{}, gaps
}

func deriveBacklogRunScenarios(contract *BacklogRunContract, selected map[string]bool, tests []BacklogTest) {
	for _, test := range tests {
		if slices.ContainsFunc(contract.Spec.Scenarios, func(scenario SpecScenario) bool { return scenario.ID == test.ID }) {
			continue
		}
		onlyRegister := true
		for _, id := range test.StoryIDs {
			if !selected[id] {
				continue
			}
			i := slices.IndexFunc(contract.Stories, func(mapping BacklogRunStoryContract) bool { return mapping.StoryID == id })
			if i < 0 || !slices.Equal(contract.Stories[i].Actions, []string{"register"}) {
				onlyRegister = false
				break
			}
		}
		status, ok := lockedBacklogHTTPStatus(test.Expected)
		if !onlyRegister || !ok || (status != 201 && status != 400) {
			continue
		}
		var input map[string]string
		if err := json.Unmarshal([]byte(test.Data), &input); err != nil || input == nil {
			continue
		}
		contract.Spec.Scenarios = append(contract.Spec.Scenarios, SpecScenario{
			ID: test.ID, Action: "register", ExpectedStatus: status, Input: input,
		})
	}
}

func checkBacklogRunContract(contract BacklogRunContract, includedStoryIDs []string, stories map[string]bool, tests map[string]BacklogTest, automatic []BacklogTest, fromAD bool) (BacklogRunContract, []BacklogRunContractGap) {
	var gaps []BacklogRunContractGap
	out := BacklogRunContract{Spec: ServiceSpec{Entity: contract.Spec.Entity, Fields: slices.Clone(contract.Spec.Fields)}}
	fieldGaps := backlogRunSpecGaps(out.Spec, "", "")
	gaps = append(gaps, fieldGaps...)
	for i := range out.Spec.Fields {
		field := &out.Spec.Fields[i]
		field.Values = slices.Clone(field.Values)
		if field.Required != nil {
			required := *field.Required
			field.Required = &required
		}
	}

	actionsByStory := make(map[string][]string, len(includedStoryIDs))
	for _, mapping := range contract.Stories {
		id := mapping.StoryID
		included, known := stories[id]
		switch {
		case !known:
			gaps = append(gaps, BacklogRunContractGap{StoryID: id, Detail: "stories 引用了锁定 Backlog 中不存在的 Story"})
		case !included:
			if !fromAD {
				gaps = append(gaps, BacklogRunContractGap{StoryID: id, Detail: "请从补交契约中移除本轮未选入的 Story"})
			}
		default:
			if _, duplicate := actionsByStory[id]; duplicate {
				gaps = append(gaps, BacklogRunContractGap{StoryID: id, Detail: "stories 中存在重复映射，请保留一条"})
				continue
			}
			actionsByStory[id] = mapping.Actions
			if len(mapping.Actions) == 0 {
				gaps = append(gaps, BacklogRunContractGap{StoryID: id, Detail: "请填写 Go 服务实现的操作（register 或 lookup）"})
			}
			for i, action := range mapping.Actions {
				switch {
				case action != "register" && action != "lookup":
					gaps = append(gaps, BacklogRunContractGap{StoryID: id, Detail: fmt.Sprintf("操作 %q 未实现，请使用 register 或 lookup", action)})
				case slices.Contains(mapping.Actions[:i], action):
					gaps = append(gaps, BacklogRunContractGap{StoryID: id, Detail: fmt.Sprintf("操作 %q 重复，请只声明一次", action)})
				}
			}
			out.Stories = append(out.Stories, BacklogRunStoryContract{StoryID: id, Actions: slices.Clone(mapping.Actions)})
		}
	}
	for _, id := range includedStoryIDs {
		if _, ok := actionsByStory[id]; !ok {
			gaps = append(gaps, BacklogRunContractGap{StoryID: id, Detail: "请在 stories 中补齐本轮 Story 的操作映射"})
		}
	}

	seen := make(map[string]bool, len(automatic))
	for _, scenario := range contract.Spec.Scenarios {
		test, known := tests[scenario.ID]
		storyID := runContractStory(test, stories)
		id := scenario.ID
		switch {
		case !known:
			gaps = append(gaps, BacklogRunContractGap{TestID: id, Detail: "场景编号不在锁定 AT 中，请核对 AC 编号"})
			continue
		case test.Manual || storyID == "":
			if storyID == "" {
				first := slices.IndexFunc(test.StoryIDs, func(id string) bool {
					_, known := stories[id]
					return known
				})
				if first == -1 {
					gaps = append(gaps, BacklogRunContractGap{TestID: id, Detail: "锁定 AT 未关联任何 Story，请修订 Backlog 或从契约中移除此场景"})
					continue
				}
				storyID = test.StoryIDs[first]
			}
			if !fromAD {
				gaps = append(gaps, BacklogRunContractGap{storyID, id, "请从补交契约的 scenarios 中移除本轮范围外或人工验收的用例"})
			}
			continue
		case seen[id]:
			gaps = append(gaps, BacklogRunContractGap{storyID, id, "同一自动 AC 只能声明一个可执行场景"})
			continue
		}
		seen[id] = true

		for _, linkedID := range test.StoryIDs {
			if stories[linkedID] && !slices.Contains(actionsByStory[linkedID], scenario.Action) {
				gaps = append(gaps, BacklogRunContractGap{linkedID, id, fmt.Sprintf("请为此 Story 映射此场景的受支持操作 %q", scenario.Action)})
			}
		}
		if scenario.Action == "register" && scenario.LookupExisting != nil {
			gaps = append(gaps, BacklogRunContractGap{storyID, id, "lookupExisting 只用于查询场景，请从登记场景移除"})
		}
		if scenario.Action == "register" || (scenario.Action == "lookup" && scenario.LookupExisting != nil && *scenario.LookupExisting) {
			if scenario.Input == nil {
				gaps = append(gaps, BacklogRunContractGap{storyID, id, "请提供明确的 input 对象；确实无字段时写 {}"})
			}
		}
		if scenario.LookupExisting != nil {
			existing := *scenario.LookupExisting
			scenario.LookupExisting = &existing
		}
		if status, ok := lockedBacklogHTTPStatus(test.Expected); ok && scenario.ExpectedStatus != status {
			gaps = append(gaps, BacklogRunContractGap{storyID, id, fmt.Sprintf("契约预期 HTTP %d 与锁定 AT 中的 HTTP %d 不一致", scenario.ExpectedStatus, status)})
		}
		var lockedInput map[string]string
		if json.Unmarshal([]byte(test.Data), &lockedInput) == nil && lockedInput != nil &&
			(scenario.Input == nil || !maps.Equal(lockedInput, scenario.Input)) {
			gaps = append(gaps, BacklogRunContractGap{storyID, id, "契约输入与锁定 AT 的数据不一致，请使用原输入"})
		}
		scenario.Input = maps.Clone(scenario.Input)
		// 文案属于锁定 AT，补录只能提供 Go 执行器所需的结构化输入。
		scenario.Title, scenario.Given, scenario.When, scenario.Then = test.Title, test.Given, test.When, test.Then
		if scenario.Title == "" {
			scenario.Title = test.ID
		}
		if len(fieldGaps) == 0 {
			spec := out.Spec
			spec.Scenarios = []SpecScenario{scenario}
			gaps = append(gaps, backlogRunSpecGaps(spec, storyID, id)...)
		}
		out.Spec.Scenarios = append(out.Spec.Scenarios, scenario)
	}
	for _, test := range automatic {
		if !seen[test.ID] {
			gaps = append(gaps, BacklogRunContractGap{runContractStory(test, stories), test.ID, "请在 scenarios 中补齐本轮自动 AC 的可执行场景"})
		}
	}
	if len(gaps) != 0 {
		return BacklogRunContract{}, gaps
	}
	// 单场景核对用于定位缺口，汇总后仍遵守 ServiceSpec 的数量上限。
	if _, err := out.Spec.Questions(); err != nil {
		return BacklogRunContract{}, []BacklogRunContractGap{{Detail: err.Error()}}
	}
	return out, nil
}

func lockedBacklogHTTPStatus(expected string) (int, bool) {
	value, ok := strings.CutPrefix(strings.TrimSpace(expected), "HTTP ")
	if !ok || len(value) != 3 {
		return 0, false
	}
	status, err := strconv.Atoi(value)
	return status, err == nil && status >= 100 && status <= 599
}

func runContractStory(test BacklogTest, stories map[string]bool) string {
	for _, id := range test.StoryIDs {
		if stories[id] {
			return id
		}
	}
	return ""
}

func backlogRunSpecGaps(spec ServiceSpec, storyID, testID string) []BacklogRunContractGap {
	questions, err := spec.Questions()
	if err != nil {
		return []BacklogRunContractGap{{storyID, testID, err.Error()}}
	}
	var gaps []BacklogRunContractGap
	for _, question := range questions {
		// 分母来自锁定 AT，本轮不为 ServiceSpec 通用的四种状态补造用例。
		if question.Key != "scenarios" && !strings.HasPrefix(question.Key, "scenarios.coverage.") {
			gaps = append(gaps, BacklogRunContractGap{storyID, testID, question.Prompt})
		}
	}
	return gaps
}

func readBacklogRunContract(ad string) (BacklogRunContract, error) {
	const tag = "backlog-run-contract"
	var markdown backlogMarkdown
	var body strings.Builder
	found, capturing := false, false
	for raw := range strings.SplitSeq(strings.TrimPrefix(ad, "\ufeff"), "\n") {
		line := strings.TrimLeft(raw, " ")
		if len(raw)-len(line) >= 4 || strings.HasPrefix(line, "\t") {
			if capturing {
				body.WriteString(raw + "\n")
			}
			continue
		}
		line = strings.TrimSpace(line)
		inFence := markdown.fence != 0
		markdown.content(line)
		switch {
		case capturing && markdown.fence == 0:
			capturing = false
		case capturing:
			body.WriteString(raw + "\n")
		case !inFence && markdown.fence != 0:
			info := strings.Fields(line[markdown.width:])
			if len(info) == 0 || info[0] != tag {
				continue
			}
			if len(info) != 1 {
				return BacklogRunContract{}, fmt.Errorf("AD 围栏标签须为 %s", tag)
			}
			if found {
				return BacklogRunContract{}, fmt.Errorf("锁定 AD 中有多个 %s 围栏，请保留一个", tag)
			}
			found, capturing = true, true
		}
	}
	if !found {
		return BacklogRunContract{}, fmt.Errorf("锁定 AD 缺少 %s JSON 围栏", tag)
	}
	if capturing {
		return BacklogRunContract{}, fmt.Errorf("AD 的 %s 围栏缺少结束行", tag)
	}

	// 先校验单一 JSON 对象，再拒绝 JSON 解码器默认接受的重复键和空样例值。
	raw := strings.TrimSpace(body.String())
	var contract BacklogRunContract
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if !strings.HasPrefix(raw, "{") || !json.Valid([]byte(raw)) {
		return BacklogRunContract{}, fmt.Errorf("AD 的 %s 围栏须包含一个有效 JSON 对象", tag)
	}
	if err := decoder.Decode(&contract); err != nil {
		return BacklogRunContract{}, fmt.Errorf("AD 的 %s JSON 字段无效：%w", tag, err)
	}
	if err := checkBacklogRunJSON(json.NewDecoder(strings.NewReader(raw)), false); err != nil {
		return BacklogRunContract{}, fmt.Errorf("AD 的 %s JSON 字段无效：%w", tag, err)
	}
	return contract, nil
}

func checkBacklogRunJSON(decoder *json.Decoder, input bool) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('{'):
		keys := map[string]bool{}
		for decoder.More() {
			// 已成功按结构解码，JSON 对象此处只会返回字符串键。
			name, _ := decoder.Token()
			key := strings.ToLower(name.(string))
			if keys[key] {
				return fmt.Errorf("字段 %q 重复，请保留一个值", name)
			}
			keys[key] = true
			if input {
				// 解码到 map[string]string 时，JSON null 会悄悄变成空字符串。
				value, err := decoder.Token()
				if err != nil {
					return err
				}
				if value == nil {
					return fmt.Errorf("input 的字段 %q 必须提供字符串值", name)
				}
				continue
			}
			if err := checkBacklogRunJSON(decoder, key == "input"); err != nil {
				return fmt.Errorf("%s：%w", name, err)
			}
		}
	case json.Delim('['):
		for decoder.More() {
			if err := checkBacklogRunJSON(decoder, false); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = decoder.Token()
	return err
}
