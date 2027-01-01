package domain

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

type CustomBlockViolation struct {
	BlockID string `json:"blockId"`
	Reason  string `json:"reason"`
}

var customAnchor = regexp.MustCompile(`^[ \t]*(//[ \t]*===|--[ \t]*===|<!--)[ \t]*HUMAN-CUSTOM-(START|END):([^\s]+?)[ \t]*(===|-->)[ \t]*\r?$`)

// 保留锚点本身、缩进和块内换行，不能通过换行归一化掩盖字节变化。
func customBlocks(text string) (map[string]string, []CustomBlockViolation) {
	blocks := map[string]string{}
	var violations []CustomBlockViolation
	var active, style string
	start, pos := 0, 0
	for line := range strings.SplitAfterSeq(text, "\n") {
		offset := pos
		pos += len(line)
		m := customAnchor.FindStringSubmatch(strings.TrimSuffix(line, "\n"))
		if m == nil {
			continue
		}
		id := m[3]
		if (m[1] == "<!--") != (m[4] == "-->") {
			violations = append(violations, CustomBlockViolation{id, "unclosed"})
			continue
		}
		if m[2] == "START" {
			if _, ok := blocks[id]; ok || active == id {
				violations = append(violations, CustomBlockViolation{id, "duplicate_id"})
			}
			if active != "" {
				violations = append(violations, CustomBlockViolation{active, "unclosed"})
			}
			active, style, start = id, m[1], offset
		} else if active != id || style != m[1] {
			violations = append(violations, CustomBlockViolation{id, "unclosed"})
		} else {
			blocks[id] = strings.TrimSuffix(text[start:pos], "\n")
			active = ""
		}
	}
	if active != "" {
		violations = append(violations, CustomBlockViolation{active, "unclosed"})
	}
	return blocks, violations
}

func VerifyCustomBlocksPreserved(oldContent, newContent string) []CustomBlockViolation {
	old, v := customBlocks(oldContent)
	next, w := customBlocks(newContent)
	v = append(v, w...)
	for _, id := range slices.Sorted(maps.Keys(old)) {
		if body, ok := next[id]; !ok {
			v = append(v, CustomBlockViolation{id, "missing"})
		} else if old[id] != body {
			v = append(v, CustomBlockViolation{id, "modified"})
		}
	}
	return v
}
