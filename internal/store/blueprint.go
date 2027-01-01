package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 蓝图（Gitee #IL2RJ5）：单元之间的依赖边与每个单元的接口/事件元数据。
//
// 它们落在 units 账本上（与单元登记同一条线）：依赖关系是项目级资产，
// 不是某个单元自己的流水。单元被作废时它的事实一条不动——重放时按
// 登记现状过滤，历史仍可查。
//
// 两条事实都只追加、都可从零重建投影：
//   - blueprint.edge        一次登记依赖边的全量快照（谁调谁、经哪个接口/事件）；
//   - blueprint.unit.meta   一个单元接口/事件的人工登记全量快照。
//
// 为什么存全量而不是增量：页面上的「依赖」是一张图，增删一条边都要重新判环。
// 存全量让重放只需要取每个单元最后一次登记，投影简单且不可能出现
// 「删掉的边还在」这种增量合并错误。
const (
	FactBlueprintEdge     = "blueprint.edge"
	FactBlueprintUnitMeta = "blueprint.unit.meta"
)

// blueprintLedger 是蓝图事实所在的账本名（与单元登记同一条）。
const blueprintLedger = UnitsLog

// BlueprintEdgeFact 是一条依赖边的落账内容。
//
// Via 是这层依赖经过的接口名或事件主题：发布提示与代码生成都要知道
// 「调的是哪个契约」，只写 A 依赖 B 回答不了这个问题。
type BlueprintEdgeFact struct {
	From string `json:"from"`
	To   string `json:"to"`
	Via  string `json:"via,omitempty"`
	// Proj 让同一本账上的多个项目各自重放自己的蓝图。
	Proj string `json:"proj,omitempty"`
	By   string `json:"by,omitempty"`
	At   string `json:"at,omitempty"`
	Seq  int    `json:"-"`
}

// BlueprintMetaFact 是一个单元接口/事件登记的全量快照。
//
// 空表是合法登记：人明确说「这个单元没有对外接口」，重放时它比「没登记过」
// 更具体——页面据此显示「已登记 0 条」，而不是回头去猜 AD。
type BlueprintMetaFact struct {
	Unit   string                  `json:"unit"`
	Proj   string                  `json:"proj,omitempty"`
	APIs   []domain.BlueprintAPI   `json:"apis"`
	Events []domain.BlueprintEvent `json:"events"`
	By     string                  `json:"by,omitempty"`
	At     string                  `json:"at,omitempty"`
	Seq    int                     `json:"-"`
}

// BlueprintEdgeSet 是某个项目最后一次登记的依赖边全量。
type BlueprintEdgeSet struct {
	Proj  string              `json:"proj,omitempty"`
	Edges []BlueprintEdgeFact `json:"edges"`
	By    string              `json:"by,omitempty"`
	At    string              `json:"at,omitempty"`
	Seq   int                 `json:"-"`
}

// BlueprintView 是蓝图事实的投影。
type BlueprintView struct {
	Seq int `json:"seq"`
	// Edges 是当前生效的依赖边（按 From/To/Via 排序，顺序可复现）。
	Edges []BlueprintEdgeFact `json:"edges"`
	// EdgeSet 是最后一次登记本身（含操作人与时间）；没有登记过时为 nil。
	EdgeSet *BlueprintEdgeSet `json:"edgeSet,omitempty"`
	// Meta 是每个单元最后一次接口/事件登记，key 是单元 id。
	Meta map[string]BlueprintMetaFact `json:"meta"`
}

// BlueprintFacts 从 units 账本里挑出蓝图事实。调用方据此再按项目过滤。
func BlueprintFacts(facts []Fact) []Fact {
	out := make([]Fact, 0, len(facts))
	for _, f := range facts {
		switch f.Type {
		case FactBlueprintEdge, FactBlueprintUnitMeta:
			out = append(out, f)
		}
	}
	return out
}

// ProjectBlueprint 重放某个项目的蓝图（依赖边全量 + 各单元接口/事件登记）。
//
// proj 为空按 DefaultProject 处理，与单元登记的老账本口径一致。
// 载荷解不开就是账本损坏，与其它投影一样直接报错（哈希链保证载荷本来不该坏）；
// 端点为空或重复的条目在归一化时丢掉——那不是损坏，是登记内容写错了。
func ProjectBlueprint(facts []Fact, proj string) (*BlueprintView, error) {
	if proj == "" {
		proj = DefaultProject
	}
	v := &BlueprintView{Seq: len(facts), Edges: []BlueprintEdgeFact{}, Meta: map[string]BlueprintMetaFact{}}
	for _, f := range facts {
		switch f.Type {
		case FactBlueprintEdge:
			var set BlueprintEdgeSet
			if err := json.Unmarshal(f.Payload, &set); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			// 早期/跨项目的事实可能没写 proj：按默认项目收，升级不丢图。
			owner := set.Proj
			if owner == "" {
				owner = DefaultProject
			}
			if owner != proj {
				continue
			}
			normalized := BlueprintEdgeSet{Edges: []BlueprintEdgeFact{}, By: set.By, At: set.At, Seq: f.Seq}
			if normalized.By == "" {
				normalized.By = f.Actor
			}
			if normalized.At == "" {
				normalized.At = f.At
			}
			seen := map[string]bool{}
			for _, e := range set.Edges {
				e.From, e.To, e.Via = strings.TrimSpace(e.From), strings.TrimSpace(e.To), strings.TrimSpace(e.Via)
				if e.From == "" || e.To == "" {
					continue
				}
				key := e.From + "\x00" + e.To + "\x00" + e.Via
				if seen[key] {
					continue
				}
				seen[key] = true
				e.Proj, e.By, e.At, e.Seq = proj, normalized.By, normalized.At, f.Seq
				normalized.Edges = append(normalized.Edges, e)
			}
			sort.SliceStable(normalized.Edges, func(i, j int) bool {
				a, b := normalized.Edges[i], normalized.Edges[j]
				if a.From != b.From {
					return a.From < b.From
				}
				if a.To != b.To {
					return a.To < b.To
				}
				return a.Via < b.Via
			})
			setCopy := normalized
			v.EdgeSet = &setCopy
			v.Edges = normalized.Edges

		case FactBlueprintUnitMeta:
			var meta BlueprintMetaFact
			if err := json.Unmarshal(f.Payload, &meta); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			unit := strings.TrimSpace(meta.Unit)
			if unit == "" {
				continue
			}
			owner := meta.Proj
			if owner == "" {
				owner = DefaultProject
			}
			if owner != proj {
				continue
			}
			if meta.By == "" {
				meta.By = f.Actor
			}
			if meta.At == "" {
				meta.At = f.At
			}
			meta.Unit, meta.Proj, meta.Seq = unit, proj, f.Seq
			if meta.APIs == nil {
				meta.APIs = []domain.BlueprintAPI{}
			}
			if meta.Events == nil {
				meta.Events = []domain.BlueprintEvent{}
			}
			v.Meta[unit] = meta

		case FactUnitPurged:
			var p struct {
				ID   string `json:"id"`
				Proj string `json:"proj"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			uid := strings.TrimSpace(p.ID)
			if uid == "" {
				continue
			}
			if strings.TrimSpace(p.Proj) != "" && strings.TrimSpace(p.Proj) != proj {
				continue
			}
			delete(v.Meta, uid)
			if len(v.Edges) > 0 {
				kept := make([]BlueprintEdgeFact, 0, len(v.Edges))
				for _, e := range v.Edges {
					if e.From == uid || e.To == uid {
						continue
					}
					kept = append(kept, e)
				}
				v.Edges = kept
				if v.EdgeSet != nil {
					setCopy := *v.EdgeSet
					setCopy.Edges = kept
					v.EdgeSet = &setCopy
				}
			}

		case FactProjectDeleted:
			var p struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if strings.TrimSpace(p.ID) == proj {
				v.Edges = []BlueprintEdgeFact{}
				v.EdgeSet = nil
				v.Meta = map[string]BlueprintMetaFact{}
			}
		}
	}
	return v, nil
}

// BlueprintUnitMeta 取某个单元当前生效的接口/事件登记；没有登记过时 ok=false。
func (v *BlueprintView) BlueprintUnitMeta(unit string) (BlueprintMetaFact, bool) {
	if v == nil {
		return BlueprintMetaFact{}, false
	}
	meta, ok := v.Meta[unit]
	return meta, ok
}
