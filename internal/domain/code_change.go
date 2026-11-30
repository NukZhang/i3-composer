package domain

import (
	"maps"
	"slices"
)

const (
	CodeIncrement = "increment"
	CodeManual    = "manual"
	CodeRepair    = "repair"
)

type CodeChange struct {
	Mode  string   `json:"mode"`
	Code  string   `json:"code,omitempty"`
	Draft string   `json:"draft,omitempty"`
	Paths []string `json:"paths,omitempty"`
}

func FileChanges(before, after map[string]string) []string {
	changed := make(map[string]bool)
	for name, source := range before {
		if other, ok := after[name]; !ok || other != source {
			changed[name] = true
		}
	}
	for name, source := range after {
		if other, ok := before[name]; !ok || other != source {
			changed[name] = true
		}
	}
	return slices.Sorted(maps.Keys(changed))
}
