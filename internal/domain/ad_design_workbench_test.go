package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

// 工作台设计视图的纯函数（Gitee #IL48ZS 阶段 P8）。
//
// 三类断言：
//   - 取哪份契约：结构 → 草稿 → 正文预填；三份都没有时 ok=false；
//   - 分组只按字段与引用：接口方向、事件方向、资源归属；
//   - 判不了要说出来：coverage.missing、traceAvailable、validation.gates。
//
// 规则（哪些块算空、哪些问题拦哪道闸）在别的文件与别的用例里守着；这里只验
// 「摆法」——把同一份结论摆到页面的格子里不丢条目、不替人补判断。

// wbDesign 是一份最小的 v2 契约：两个 PBC、各一个服务、一条聚合、一张表（靠
// aggregateId 归到 PBC-001）、一个有主的数据存储。
func wbDesign() ADContract {
	return ADContract{
		SchemaVersion: ADContractSchemaVersion,
		Requirements: []ADRequirement{
			{ID: "REQ-001", Title: "提交"}, {ID: "REQ-002", Title: "查看"},
		},
		PBCs: []ADPBC{
			{ID: "PBC-001", Name: "验收", Responsibility: "负责验收"},
			{ID: "PBC-002", Name: "通知", Responsibility: "负责通知"},
		},
		Components: []ADComponent{
			{ID: "CMP-001", Name: "验收服务", OwnerPBCID: "PBC-001"},
			{ID: "CMP-002", Name: "通知服务", OwnerPBCID: "PBC-002"},
		},
		Aggregates: []ADAggregate{{
			ID: "AGG-001", Name: "验收单", Root: "验收单", PBCID: "PBC-001",
			DomainServices: []ADDomainService{{ID: "DSV-001", Name: "验收判定"}},
			Commands:       []ADCommand{{ID: "CMD-001", Name: "提交验收"}},
		}},
		Tables: []ADTable{{
			ID: "TBL-001", Name: "acceptance", AggregateID: "AGG-001",
			Columns: []ADColumn{{ID: "COL-001", Name: "id", Type: "bigint", PrimaryKey: true}},
		}},
		Datastores: []ADDatastore{{ID: "DST-001", Name: "验收库", OwnerPBCID: "PBC-001"}},
	}
}

func TestADDesignWorkbenchViewNotBuiltWithoutContract(t *testing.T) {
	v := Version{T: AD, V: "1.0.1", MD: "# 纯散文\n\n没有可识别的东西。\n"}
	if _, ok := BuildADDesignWorkbenchView("fee", v, []Version{v}, nil, nil, nil); ok {
		t.Fatal("没有可展示的结构时应 ok=false，不能返一份空视图")
	}
}

func TestADDesignWorkbenchViewSourceOrder(t *testing.T) {
	c := cleanDesign()
	c.Confirmed = true
	confirmed := Version{T: AD, V: "1.0.2", Structured: &c}
	draft := cleanDesign()
	draft.Confirmed = false
	unconfirmed := Version{T: AD, V: "1.0.1", Structured: &draft}
	// 已确认且过闸 → 以结构为来源。
	view, ok := BuildADDesignWorkbenchView("fee", confirmed, []Version{confirmed}, nil, nil, nil)
	if !ok || view.Source != ADDesignSourceStructure {
		t.Fatalf("已确认结构应作为来源：%v ok=%v", view.Source, ok)
	}
	// 只有未确认草稿 → 以草稿为来源，且 confirmed=false。
	view, ok = BuildADDesignWorkbenchView("fee", unconfirmed, []Version{unconfirmed}, nil, nil, nil)
	if !ok || view.Source != ADDesignSourceDraft || view.Confirmed {
		t.Fatalf("未确认草稿应作为来源：%v ok=%v confirmed=%v", view.Source, ok, view.Confirmed)
	}
}

func TestADDesignAPIGroupingKeepsUnknownDirectionSeparate(t *testing.T) {
	apis := []ADAPI{
		{ID: "API-001", Method: "POST", Path: "/a", Direction: ADAPIDirectionNorthSouth},
		{ID: "API-002", Method: "POST", Path: "/b", Direction: ADAPIDirectionEastWest},
		{ID: "API-003", Method: "GET", Path: "/c"},
		{ID: "API-004", Method: "GET", Path: "/d", Direction: "north"},
	}
	g := adDesignAPIGroups(apis)
	if len(g.NorthSouth) != 1 || g.NorthSouth[0].ID != "API-001" {
		t.Fatalf("只认 north_south：%v", g.NorthSouth)
	}
	if len(g.EastWest) != 1 || g.EastWest[0].ID != "API-002" {
		t.Fatalf("只认 east_west：%v", g.EastWest)
	}
	// 空方向与认不出的方向都进「未标方向」：不替人猜。
	if len(g.Unlabeled) != 2 {
		t.Fatalf("空方向与认不出的方向都不该被归类：%v", g.Unlabeled)
	}
}

func TestADDesignEventGroupingKeepsEmptyDirectionSeparate(t *testing.T) {
	events := []ADEvent{
		{Topic: "a.created", Direction: "pub"},
		{Topic: "b.created", Direction: "sub"},
		{Topic: "c.created"},
	}
	g := adDesignEventGroups(events)
	if len(g.Published) != 1 || len(g.Subscribed) != 1 || len(g.Unlabeled) != 1 {
		t.Fatalf("空方向不该被收敛成发布：%+v", g)
	}
}

func TestADDesignUnownedListsOwnerlessResources(t *testing.T) {
	c := wbDesign()
	// 一个写错归属的库：指向契约里不存在的 PBC，同样算无主。
	c.Datastores = []ADDatastore{
		{ID: "DST-001", Name: "验收库", OwnerPBCID: "PBC-001"},
		{ID: "DST-002", Name: "神秘库", OwnerPBCID: "PBC-999"},
		{ID: "DST-003", Name: "无主库"},
	}
	c.Middleware = []ADMiddleware{{ID: "MW-001", Name: "总线", OwnerPBCID: "PBC-001"}}
	un := adDesignUnowned(c)
	if len(un.Datastores) != 2 || len(un.Middleware) != 0 {
		t.Fatalf("无主资源要单独列出（含指向不存在 PBC 的）：%+v", un)
	}
	groups := adDesignPBCGroups(c)
	if len(groups) != 2 {
		t.Fatalf("应有两个 PBC 分组：%+v", groups)
	}
	if len(groups[0].Datastores) != 1 || groups[0].Datastores[0].ID != "DST-001" {
		t.Fatalf("有主资源应归到 PBC-001：%+v", groups[0].Datastores)
	}
}

func TestADDesignTableFollowsAggregateOwner(t *testing.T) {
	c := wbDesign()
	c.Tables = []ADTable{
		// 没写 pbcId：按引用的聚合归属。
		{ID: "TBL-001", Name: "acceptance", AggregateID: "AGG-001"},
		// 自己写了 pbcId：以自己为准。
		{ID: "TBL-002", Name: "notice", PBCID: "PBC-002"},
		// 两处都没有：归不了。
		{ID: "TBL-003", Name: "orphan"},
	}
	groups := adDesignPBCGroups(c)
	byID := map[string]ADPBCGroup{}
	for _, g := range groups {
		byID[g.PBC.ID] = g
	}
	if len(byID["PBC-001"].Tables) != 1 || byID["PBC-001"].Tables[0].ID != "TBL-001" {
		t.Fatalf("靠聚合归属的表应进 PBC-001：%+v", byID["PBC-001"].Tables)
	}
	if len(byID["PBC-002"].Tables) != 1 || byID["PBC-002"].Tables[0].ID != "TBL-002" {
		t.Fatalf("自己写了归属的表应进 PBC-002：%+v", byID["PBC-002"].Tables)
	}
}

func TestADDesignValidationGatesCountBlockingOnly(t *testing.T) {
	// 一份只产生提示级问题的契约：组件没归属只是提示（PBC_NO_RESPONSIBILITY 之外的
	// 缺字段都走旧五块提示），所以草稿闸不该有阻断。
	c := ADContract{SchemaVersion: ADContractSchemaVersion,
		PBCs: []ADPBC{{ID: "PBC-001", Name: "验收", Responsibility: "负责验收"}}}
	v := adDesignValidation("fee", &c, nil)
	if len(v.Gates) != 4 {
		t.Fatalf("应给出四道闸的阻断数：%v", v.Gates)
	}
	if v.Gates[string(ADGateDraft)] != 0 {
		t.Fatalf("草稿闸不拦（只记录）：%v", v.Gates)
	}
	// 一份缺稳定 ID 的 PBC：结构层阻断，确认与授权闸都要数出来，草稿闸仍然为 0。
	bad := ADContract{SchemaVersion: ADContractSchemaVersion,
		PBCs: []ADPBC{{Name: "验收", Responsibility: "负责验收"}}}
	bv := adDesignValidation("fee", &bad, nil)
	if bv.Gates[string(ADGateDraft)] != 0 {
		t.Fatalf("草稿闸只记录不拦：%v", bv.Gates)
	}
	if bv.Gates[string(ADGateConfirm)] == 0 || bv.Gates[string(ADGateAuthorize)] == 0 {
		t.Fatalf("缺职责的 PBC 应拦确认与授权：%v", bv.Gates)
	}
	if len(bv.AuthorizeBlocking) == 0 {
		t.Fatalf("授权阻断项要单独给出：%+v", bv)
	}
	for _, i := range bv.AuthorizeBlocking {
		if len(i.Blocks) == 0 {
			t.Fatalf("按闸产出的诊断必须带 blocks：%+v", i)
		}
	}
	if v.AuthorizeBlocking == nil {
		t.Fatalf("授权阻断项应是空切片而不是 null")
	}
}

func TestADTraceRowsExposeGaps(t *testing.T) {
	c := wbDesign()
	// REQ-002 没有任何用例/场景/资源：它的行应标出三段缺口。
	c.UseCases = []ADUseCase{{ID: "UC-001", RequirementIDs: []string{"REQ-001"}}}
	c.AcceptanceScenarios = []ADAcceptanceScenario{{ID: "AT-001", UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"}}}
	c.TraceLinks = []ADTraceLink{
		{FromType: "acceptanceScenario", FromID: "AT-001", ToType: "aggregate", ToID: "AGG-001"},
	}
	rows := ATTraceRows(c)
	if len(rows) != 2 {
		t.Fatalf("两条需求应各有一行：%+v", rows)
	}
	if len(rows[0].Gaps) != 0 {
		t.Fatalf("REQ-001 四段都在，不该有缺口：%+v", rows[0])
	}
	if strings.Join(rows[1].Gaps, ",") != "useCases,scenarios,resources" {
		t.Fatalf("REQ-002 三段都缺：%+v", rows[1])
	}
	// 空需求时表判不了，行是空切片而不是 nil。
	empty := ATTraceRows(ADContract{})
	if empty == nil || len(empty) != 0 {
		t.Fatalf("没有需求时应是空切片：%+v", empty)
	}
}

func TestMergeADStructureMergesFieldsAndRejectsUnknownBlock(t *testing.T) {
	base := wbDesign()
	patch := json.RawMessage(`{"pbcs":[{"id":"PBC-001","name":"验收（改名）"}],
		"datastores":[{"id":"DST-009","name":"新增库","ownerPbcId":"PBC-001"}]}`)
	merged, issues := MergeADStructure(base, patch)
	if len(issues) != 0 {
		t.Fatalf("合法补丁不该有诊断：%+v", issues)
	}
	if len(merged.PBCs) != 2 || merged.PBCs[0].Name != "验收（改名）" {
		t.Fatalf("按 ID 合并，没提到的保留：%+v", merged.PBCs)
	}
	// 只给了 name：responsibility 必须还是原值（整条替换会把它清空）。
	if merged.PBCs[0].Responsibility != "负责验收" {
		t.Fatalf("patch 没写的字段要保留原值：%+v", merged.PBCs[0])
	}
	if len(merged.Datastores) != 2 || merged.Datastores[1].ID != "DST-009" {
		t.Fatalf("新增对象累加：%+v", merged.Datastores)
	}
	// 没给聚合块：聚合原样保留（编辑一块不改别的块）。
	if len(merged.Aggregates) != 1 {
		t.Fatalf("没提到的块要原样保留：%+v", merged.Aggregates)
	}
	// 空数组是显式清空。
	cleared, _ := MergeADStructure(base, json.RawMessage(`{"datastores":[]}`))
	if len(cleared.Datastores) != 0 {
		t.Fatalf("空数组应清空这一块：%+v", cleared.Datastores)
	}
	// null 是清空该字段。
	nulled, _ := MergeADStructure(base, json.RawMessage(`{"pbcs":[{"id":"PBC-001","responsibility":null}]}`))
	if nulled.PBCs[0].Responsibility != "" || nulled.PBCs[0].Name != "验收" {
		t.Fatalf("null 清该字段、其余保留：%+v", nulled.PBCs[0])
	}
	// 不认识的块名整体拒绝，不半改。
	rejected, issues := MergeADStructure(base, json.RawMessage(`{"pbcs":[{"id":"PBC-001","name":"x"}],"pbcx":[]}`))
	if len(issues) == 0 || issues[0].Code != CodePatchBlockUnknown {
		t.Fatalf("写错块名要报稳定 code：%+v", issues)
	}
	if rejected.PBCs[0].Name != "验收" {
		t.Fatalf("被拒的补丁不能部分生效：%+v", rejected.PBCs)
	}
	// 元数据不从补丁采信：confirmed 由服务端按动作决定。
	stamped, _ := MergeADStructure(base, json.RawMessage(`{"confirmed":true,"confirmedBy":"冒充"}`))
	if stamped.Confirmed || stamped.ConfirmedBy != "" {
		t.Fatalf("补丁不能自称已确认：%+v", stamped.Confirmed)
	}
	// 复合字段按子对象 ID 逐条合并，不走整体替换：只给列名时，同一列的
	// type / primaryKey 必须保留（整条替换会清空它们，已确认对象于是从「被改动」
	// 变成「被撤销确认」，保护判定就放行了）。
	nested, issues := MergeADStructure(base, json.RawMessage(
		`{"tables":[{"id":"TBL-001","columns":[{"id":"COL-001","name":"id"}]}]}`))
	if len(issues) != 0 {
		t.Fatalf("嵌套局部补丁不该有诊断：%+v", issues)
	}
	col := nested.Tables[0].Columns[0]
	if col.Type != "bigint" || !col.PrimaryKey {
		t.Fatalf("patch 没写的子对象字段要保留：%+v", col)
	}
	// 子数组给 [] 仍是显式清空。
	nested, _ = MergeADStructure(base, json.RawMessage(`{"tables":[{"id":"TBL-001","columns":[]}]}`))
	if len(nested.Tables[0].Columns) != 0 {
		t.Fatalf("子数组给 [] 应清空这一组：%+v", nested.Tables[0].Columns)
	}
	// 形状不是「带 ID 的对象数组」时退回整体替换：实体的 fields 没有 ID。
	nested, _ = MergeADStructure(base, json.RawMessage(
		`{"aggregates":[{"id":"AGG-001","entities":[{"id":"ENT-009","name":"明细","fields":[{"name":"x"}]}]}]}`))
	if ents := nested.Aggregates[0].Entities; len(ents) != 1 || len(ents[0].Fields) != 1 {
		t.Fatalf("实体的 fields 不是对象数组形状，追加时原样带上：%+v", ents)
	}
	// 同一数组里混一条没有 ID 的子对象：有 ID 的那条仍逐条合并，不能整条退回替换。
	nested, issues = MergeADStructure(base, json.RawMessage(
		`{"tables":[{"id":"TBL-001","columns":[{"id":"COL-001","name":"id"},{"name":"新列"}]}]}`))
	if len(issues) != 0 {
		t.Fatalf("混合数组补丁不该有诊断：%+v", issues)
	}
	cols := nested.Tables[0].Columns
	if len(cols) != 2 {
		t.Fatalf("有 ID 的合并、没 ID 的追加：%+v", cols)
	}
	if cols[0].Type != "bigint" || !cols[0].PrimaryKey {
		t.Fatalf("命中的子对象要保留没写的字段：%+v", cols[0])
	}
	// Gitee #IL4HNO：新增子对象没带 ID 时由补丁层补一个稳定 ID，后续可被引用与编辑。
	if cols[1].Name != "新列" || cols[1].ID == "" {
		t.Fatalf("没 ID 的子对象按追加处理并补稳定 ID：%+v", cols[1])
	}
	// 无 ID 子对象也不能自称已确认：盖章照样剥掉并回 warn。
	nested, issues = MergeADStructure(base, json.RawMessage(
		`{"aggregates":[{"id":"AGG-001","entities":[{"name":"新实体","decisionStatus":"confirmed"}]}]}`))
	if len(issues) == 0 || issues[0].Code != CodePatchStampIgnored {
		t.Fatalf("无 ID 子对象的盖章也要剥并回报：%+v", issues)
	}
	if ents := nested.Aggregates[0].Entities; len(ents) != 1 || ents[0].DecisionStatus != "" {
		t.Fatalf("无 ID 子对象不能自称已确认：%+v", ents)
	}
}
