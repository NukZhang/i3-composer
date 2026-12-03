package domain

import (
	"errors"
	"fmt"
	"slices"
)

type BacklogExecutionScope struct {
	IncludedStoryIDs []string
	AutomaticTestIDs []string
	ManualTestIDs    []string
}

// ResolveBacklogExecutionScope 在核对范围与执行回放时用同一规则选择 Story 和验收用例。
func ResolveBacklogExecutionScope(draft BacklogDraft, excluded []string) (BacklogExecutionScope, error) {
	included := make(map[string]bool, len(draft.Stories))
	for _, story := range draft.Stories {
		included[story.ID] = true
	}
	for _, id := range excluded {
		selected, exists := included[id]
		if !exists {
			return BacklogExecutionScope{}, fmt.Errorf("确认版本中没有可排除的 Story %s", id)
		}
		if !selected {
			return BacklogExecutionScope{}, fmt.Errorf("重复排除 Story %s", id)
		}
		included[id] = false
	}
	if len(included) == len(excluded) {
		return BacklogExecutionScope{}, errors.New("本轮至少需要包含一条 Story")
	}
	scope := BacklogExecutionScope{AutomaticTestIDs: []string{}, ManualTestIDs: []string{}}
	for _, story := range draft.Stories {
		if !included[story.ID] {
			continue
		}
		for _, dep := range story.DependsOn {
			if !included[dep] {
				return BacklogExecutionScope{}, fmt.Errorf("Story %s 依赖 %s，请将依赖一并纳入", story.ID, dep)
			}
		}
		scope.IncludedStoryIDs = append(scope.IncludedStoryIDs, story.ID)
	}
	for _, test := range draft.Tests {
		if !slices.ContainsFunc(test.StoryIDs, func(id string) bool { return included[id] }) {
			continue
		}
		if test.Manual {
			scope.ManualTestIDs = append(scope.ManualTestIDs, test.ID)
		} else {
			scope.AutomaticTestIDs = append(scope.AutomaticTestIDs, test.ID)
		}
	}
	return scope, nil
}
