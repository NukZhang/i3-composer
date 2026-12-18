package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// 设计差异预览（Gitee #IL48ZS T5）。
//
// 这组用例钉四件事：
//   - 三类差异（新增 / 删除 / 修改）按块与稳定 ID 对齐；
//   - 修改只报字段名与截断到 120 字符的前后值，不整段搬正文；
//   - 同一对输入永远同一输出（含顺序），不读时钟、不读环境；
//   - 子对象（聚合下的命令、表下的列）随父对象展开，父对象自身没变时不冒充「修改」。

// diffEntryOf 取某个块里某个键的差异条目。
func diffEntryOf(d ADDesignDiff, block, key string) (ADObjectDiff, bool) {
	for _, e := range d.ByBlock[block] {
		if e.Key == key {
			return e, true
		}
	}
	return ADObjectDiff{}, false
}

func TestDiffADDesignAddRemoveModify(t *testing.T) {
	before := cleanDesign()
	after := cleanDesign()
	// 修改：PBC-001 的职责。
	after.PBCs[0].Responsibility = "负责验收与结算"
	// 删除：PBC-002 不在 after 里（before 里补一条）。
	before.PBCs = append(before.PBCs, ADPBC{ID: "PBC-002", Name: "结算", Responsibility: "结算"})
	// 新增：after 里多一个聚合。
	after.Aggregates = append(after.Aggregates, ADAggregate{
		ID: "AGG-002", Name: "结算单", Root: "结算单", PBCID: "PBC-001", ContextID: "CTX-001",
		Entities: []ADAggregateEntity{{ID: "ENT-002", Name: "结算单"}},
	})

	d := DiffADDesign(before, after)
	if d.Empty() {
		t.Fatal("有改动时不能判成没有差异")
	}
	mod, ok := diffEntryOf(d, "pbcs", "id:PBC-001")
	if !ok || mod.Kind != ADDiffModified {
		t.Fatalf("PBC-001 应判修改：%+v", d.ByBlock["pbcs"])
	}
	if len(mod.Changes) != 1 || mod.Changes[0].Field != "responsibility" {
		t.Fatalf("修改只报字段名与前后值：%+v", mod.Changes)
	}
	if mod.Changes[0].Before != "负责验收" || mod.Changes[0].After != "负责验收与结算" {
		t.Fatalf("前后值不符：%+v", mod.Changes[0])
	}
	if del, ok := diffEntryOf(d, "pbcs", "id:PBC-002"); !ok || del.Kind != ADDiffRemoved {
		t.Fatalf("PBC-002 应判删除：%+v", d.ByBlock["pbcs"])
	}
	if add, ok := diffEntryOf(d, "aggregates", "id:AGG-002"); !ok || add.Kind != ADDiffAdded {
		t.Fatalf("AGG-002 应判新增：%+v", d.ByBlock["aggregates"])
	}
	// 汇总数与条目对得上。
	if d.Added != 1 || d.Removed != 1 || d.Modified != 1 {
		t.Fatalf("汇总数不符：%+v", d)
	}
	if !strings.Contains(d.Summary(), "新增 1") {
		t.Fatalf("一句话汇总要能读：%s", d.Summary())
	}
}

// TestDiffADDesignTruncatesLongValues：业务正文不整段搬。
func TestDiffADDesignTruncatesLongValues(t *testing.T) {
	long := strings.Repeat("超长业务正文", 60) // 360 字
	before := ADContract{Requirements: []ADRequirement{{ID: "REQ-001", Text: "短"}}}
	after := ADContract{Requirements: []ADRequirement{{ID: "REQ-001", Text: long}}}
	d := DiffADDesign(before, after)
	e, ok := diffEntryOf(d, "requirements", "id:REQ-001")
	if !ok || len(e.Changes) != 1 || e.Changes[0].Field != "text" {
		t.Fatalf("应报 text 字段改动：%+v", e)
	}
	if got := []rune(e.Changes[0].After); len(got) > ADDiffValueLimit+1 {
		t.Fatalf("新值应截断到 %d 字符（含省略号），实际 %d", ADDiffValueLimit, len(got))
	}
	if !strings.HasSuffix(e.Changes[0].After, "…") {
		t.Fatal("截断要带省略号，别让人以为正文就这么短")
	}
}

// TestDiffADDesignChildren：子对象随父展开，父自身没变时不冒充 modified。
func TestDiffADDesignChildren(t *testing.T) {
	before := cleanDesign()
	after := cleanDesign()
	// 删掉聚合下的一条命令：父聚合字段没变。
	after.Aggregates[0].Commands = nil
	// 表里加一列。
	after.Tables[0].Columns = append(after.Tables[0].Columns,
		ADColumn{ID: "COL-003", Name: "created_at", Type: "timestamptz"})

	d := DiffADDesign(before, after)
	agg, ok := diffEntryOf(d, "aggregates", "id:AGG-001")
	if !ok {
		t.Fatalf("聚合的子对象有变化，应出现在差异里：%+v", d.ByBlock["aggregates"])
	}
	if agg.Kind != ADDiffUnchanged {
		t.Fatalf("父对象自身没变时不能标成 modified：%+v", agg)
	}
	if len(agg.Children) != 1 || agg.Children[0].Kind != ADDiffRemoved || agg.Children[0].ID != "CMD-001" {
		t.Fatalf("子对象应报删除 CMD-001：%+v", agg.Children)
	}
	tbl, ok := diffEntryOf(d, "tables", "id:TBL-001")
	if !ok || tbl.Kind != ADDiffUnchanged || len(tbl.Children) != 1 || tbl.Children[0].Kind != ADDiffAdded {
		t.Fatalf("表的新增列应挂在父条目上：%+v", tbl)
	}
}

// TestDiffADDesignIsDeterministic：同一对输入同一输出。
func TestDiffADDesignIsDeterministic(t *testing.T) {
	before := brokenDesign()
	after := cleanDesign()
	a, err := json.Marshal(DiffADDesign(before, after))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(DiffADDesign(before, after))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("同一对输入两次结果不同：\n%s\n%s", a, b)
	}
	// 顺序稳定：块名升序。
	d := DiffADDesign(before, after)
	for i := 1; i < len(d.Blocks); i++ {
		if d.Blocks[i-1] >= d.Blocks[i] {
			t.Fatalf("块名应按字典序给出：%v", d.Blocks)
		}
	}
}

// TestDiffADDesignSameIsEmpty：同一份设计没有差异。
func TestDiffADDesignSameIsEmpty(t *testing.T) {
	c := cleanDesign()
	d := DiffADDesign(c, c)
	if !d.Empty() || len(d.Blocks) != 0 {
		t.Fatalf("同一份设计不该有差异：%+v", d)
	}
	if d.Summary() != "两份设计没有差异" {
		t.Fatalf("空差异的文案不符：%s", d.Summary())
	}
}

// TestDiffADDesignIgnoresMetaOnly：只换元数据（decisionStatus / version）不算内容改动。
func TestDiffADDesignIgnoresMetaOnly(t *testing.T) {
	before := cleanDesign()
	after := cleanDesign()
	after.PBCs[0].DecisionStatus = ADDecisionConfirmed
	after.PBCs[0].Version = "1.0.9"
	if d := DiffADDesign(before, after); !d.Empty() {
		t.Fatalf("元数据变化不属于设计内容差异：%+v", d.ByBlock)
	}
}

// TestDiffADDesignCoversIDOnlyBlocks：v2 的组件与实体没有 ADMeta，但它们同样是
// 可按 ID 对齐的对象。删掉一个组件却不显示在差异里，预览就失去了意义。
func TestDiffADDesignCoversIDOnlyBlocks(t *testing.T) {
	before := cleanDesign()
	after := cleanDesign()
	before.Components = append(before.Components, ADComponent{ID: "CMP-002", Name: "收费前端", Type: "页面"})
	before.Entities = []ADEntity{{Name: "验收单", ID: "ENT-001", Fields: []ADField{{Name: "id", Type: "bigint"}}}}
	after.Entities = []ADEntity{{Name: "验收单", ID: "ENT-001", Fields: []ADField{
		{Name: "id", Type: "bigint"}, {Name: "note", Type: "text"}}}}
	// Entities 是 v1 结构、有 ID 字段但不带 ADMeta；确认保护不管它，差异要管。

	d := DiffADDesign(before, after)
	if e, ok := diffEntryOf(d, "components", "id:CMP-002"); !ok || e.Kind != ADDiffRemoved {
		t.Fatalf("被删的组件要出现在差异里：%+v", d.ByBlock["components"])
	}
	if e, ok := diffEntryOf(d, "entities", "id:ENT-001"); !ok || e.Kind != ADDiffModified {
		t.Fatalf("实体加字段应判修改：%+v", d.ByBlock["entities"])
	}
}
