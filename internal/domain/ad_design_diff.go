package domain

import (
	"fmt"
	"sort"
	"strings"
)

// 设计差异预览（Gitee #IL48ZS T5）。
//
// 纯函数：不读时钟、不读环境、不写账本。同一对输入永远得到同一份差异，顺序也稳定
// （块名、稳定键）。它回答的问题只有三个：新增了什么、删掉了什么、改了什么字段。
//
// 两条边界：
//   - 修改只报字段名与截断后的前后值：业务正文可能很长，差异预览不是把整段 JSON
//     搬到另一边；完整内容按对象路径回查快照。
//   - 对齐键与「已确认对象保护」同一处口径（adDesignObjects）：两边对「同一个对象」
//     的理解必须一致，否则会出现「确认保护说没变、差异预览说改了」这种自相矛盾。

// ADDiffKind 是一处差异的类别。
const (
	ADDiffAdded    = "added"
	ADDiffRemoved  = "removed"
	ADDiffModified = "modified"
)

// ADObjectDiff 是一个对象的新增 / 删除 / 修改。
type ADObjectDiff struct {
	// Kind 取 ADDiff* 之一。
	Kind string `json:"kind"`
	// Block 是顶层块名（JSON 字段名）；子对象只在上层条目里展开。
	Block string `json:"block"`
	// ID 是稳定 ID；无 ID 的对象（追溯边）为空。
	ID string `json:"id,omitempty"`
	// Key 是对齐键（id:XXX / trace:... / path:...），同一次比较里唯一。
	Key string `json:"key"`
	// Path 是对象在新快照里的路径；删除类给出旧快照里的路径。
	Path string `json:"path"`
	// Changes 只在 Kind=modified 时非空。
	Changes []ADFieldChange `json:"changes,omitempty"`
	// Children 是子对象的差异（聚合下的命令、表下的列等）。
	Children []ADObjectDiff `json:"children,omitempty"`
}

// ADDesignDiff 是两份设计之间的差异。
type ADDesignDiff struct {
	Blocks []string `json:"blocks,omitempty"`
	// ByBlock 按块名分组，顺序由 SortedKeys 保证。
	ByBlock map[string][]ADObjectDiff `json:"byBlock,omitempty"`
	// Added / Removed / Modified 是全量条目数（含子对象），供页面一句话汇总。
	Added    int `json:"added"`
	Removed  int `json:"removed"`
	Modified int `json:"modified"`
}

// Empty 判两份设计有没有差异。
func (d ADDesignDiff) Empty() bool {
	return d.Added == 0 && d.Removed == 0 && d.Modified == 0
}

// DiffADDesign 比较两份设计的差异。
//
// 按块 + 稳定键对齐：同一个键在两边都出现 → 比字段；只在 after 里 → 新增；
// 只在 before 里 → 删除。子对象递归同一条规则，父对象内容没变但子对象变了时，
// 父条目的 Kind 保持「没变」的语义——这里把子差异挂在父条目上、不把父标成 modified：
// 父对象自己的字段确实没变，把它标成改过会让「谁改了什么」失真。
func DiffADDesign(before, after ADContract) ADDesignDiff {
	out := ADDesignDiff{Blocks: []string{}, ByBlock: map[string][]ADObjectDiff{}}
	beforeIdx := adObjectIndex(&before)
	afterIdx := adObjectIndex(&after)

	blockSeen := map[string]bool{}
	for _, k := range SortedKeys(beforeIdx) {
		blockSeen[beforeIdx[k].Block] = true
	}
	for _, k := range SortedKeys(afterIdx) {
		blockSeen[afterIdx[k].Block] = true
	}

	// 父对象：层级为 0（路径里没有点）的对象单独出一条，子对象挂进父条目。
	top := func(o adDesignObject) bool { return !strings.Contains(o.Path, ".") }
	allKeys := map[string]bool{}
	for k := range beforeIdx {
		allKeys[k] = true
	}
	for k := range afterIdx {
		allKeys[k] = true
	}

	for _, block := range SortedKeys(blockSeen) {
		entries := []ADObjectDiff{}
		for _, k := range SortedKeys(filterKeys(allKeys, func(k string) bool {
			o, ok := afterIdx[k]
			if !ok {
				o, ok = beforeIdx[k]
			}
			return ok && o.Block == block && top(o)
		})) {
			b, hasB := beforeIdx[k]
			a, hasA := afterIdx[k]
			entry := adDiffEntry(b, hasB, a, hasA)
			entry.Children = adDiffChildren(block, k, beforeIdx, afterIdx)
			if entry.Kind == "" && len(entry.Children) == 0 {
				continue
			}
			if entry.Kind == "" {
				// 父对象自身没变，子对象有变化：不把父标成 modified，只带出子差异。
				entry.Kind = ADDiffUnchanged
			}
			entries = append(entries, entry)
		}
		if len(entries) == 0 {
			continue
		}
		sort.SliceStable(entries, func(i, j int) bool {
			if entries[i].Key != entries[j].Key {
				return entries[i].Key < entries[j].Key
			}
			return entries[i].Path < entries[j].Path
		})
		out.Blocks = append(out.Blocks, block)
		out.ByBlock[block] = entries
	}
	for _, block := range out.Blocks {
		for _, e := range out.ByBlock[block] {
			out.count(e)
		}
	}
	return out
}

// ADDiffUnchanged 是「父对象自身没变、子对象有变化」的占位类别。
//
// 页面按它决定「这一条只在下面展开子差异，不要给父对象标修改」。
const ADDiffUnchanged = "unchanged"

// count 累计条目数（含子对象）。
func (d *ADDesignDiff) count(e ADObjectDiff) {
	switch e.Kind {
	case ADDiffAdded:
		d.Added++
	case ADDiffRemoved:
		d.Removed++
	case ADDiffModified:
		d.Modified++
	}
	for _, c := range e.Children {
		d.count(c)
	}
}

// adDiffEntry 生成一个对象条目的差异（不含子对象）。
func adDiffEntry(b adDesignObject, hasB bool, a adDesignObject, hasA bool) ADObjectDiff {
	// 输出里的 Key 是稳定键本身（不带块名）：块名已经单独给了字段，
	// 拼进 Key 会让页面与 P6 的比较逻辑各自再拆一次。
	switch {
	case hasA && !hasB:
		return ADObjectDiff{Kind: ADDiffAdded, Block: a.Block, ID: a.ID, Key: a.Key, Path: a.Path}
	case hasB && !hasA:
		return ADObjectDiff{Kind: ADDiffRemoved, Block: b.Block, ID: b.ID, Key: b.Key, Path: b.Path}
	case hasB && hasA:
		if b.canon == a.canon {
			return ADObjectDiff{Block: a.Block, ID: a.ID, Key: a.Key, Path: a.Path}
		}
		return ADObjectDiff{
			Kind: ADDiffModified, Block: a.Block, ID: a.ID, Key: a.Key, Path: a.Path,
			Changes: adFieldChanges(b.fields, a.fields),
		}
	}
	return ADObjectDiff{}
}

// adDiffChildren 比较某个顶层对象下的子对象。
//
// 子对象按「父路径前缀 + 子块键」归到父条目：父对象被整体删除时，子对象不再单独
// 报（它们随父一起消失）；父对象新增时，子对象也不单独报（它们随父一起出现）。
func adDiffChildren(block, idxKey string, beforeIdx, afterIdx map[string]adDesignObject) []ADObjectDiff {
	_, hasBefore := beforeIdx[idxKey]
	afterParent, hasAfter := afterIdx[idxKey]
	if (hasBefore && !hasAfter) || (hasAfter && !hasBefore) {
		return nil
	}
	prefix := afterParent.Path + "."
	keys := map[string]bool{}
	sub := func(idx map[string]adDesignObject) map[string]adDesignObject {
		out := map[string]adDesignObject{}
		for k, o := range idx {
			if strings.HasPrefix(o.Path, prefix) && o.Block != block {
				out[k] = o
			}
		}
		return out
	}
	b, a := sub(beforeIdx), sub(afterIdx)
	for k := range b {
		keys[k] = true
	}
	for k := range a {
		keys[k] = true
	}
	out := []ADObjectDiff{}
	for _, k := range SortedKeys(keys) {
		bo, hasB := b[k]
		ao, hasA := a[k]
		entry := adDiffEntry(bo, hasB, ao, hasA)
		if entry.Kind == "" {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// filterKeys 过滤键集合（保持未排序，调用方再排序）。
func filterKeys(keys map[string]bool, keep func(string) bool) map[string]bool {
	out := map[string]bool{}
	for k := range keys {
		if keep(k) {
			out[k] = true
		}
	}
	return out
}

// ADDiffSummary 是一句话汇总：新增 / 删除 / 修改各几条。
func (d ADDesignDiff) Summary() string {
	if d.Empty() {
		return "两份设计没有差异"
	}
	return fmt.Sprintf("新增 %d · 删除 %d · 修改 %d", d.Added, d.Removed, d.Modified)
}
