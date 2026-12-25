package domain

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// 结构化设计模型 v2 的数据模型与兼容层（Gitee #IL48ZS T1）。
//
// 这一组盯五件事：
//   - 旧账本逐字节兼容：不含新字段的旧结构反序列化再序列化，字节完全一样；
//   - 旧语义不变：旧 Structured 的 ResolveADStructure 结论与改动前一致（golden）；
//   - 稳定 ID：同一输入同一组 ID，重复/缺失/悬空都能判；
//   - 结构层校验：每个新增 code 都有正例并给出对象路径；
//   - schemaVersion：0 与 1 都按旧语义，2 正常读写，读取不自动升级。

// 读入一份改动前抓下来的旧契约 JSON（只有 v1 五块，无任何新字段）。
func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("读取 golden 失败：%v", err)
	}
	return b
}

// TestADContractV1JSONRoundTripIsByteIdentical 是旧账本兼容的硬红线：
// 旧契约 JSON 反序列化再序列化，必须逐字节相同。
//
// fixture 是改动前跑同一份数据抓下来的输出，不是用新代码自己生成的——
// 否则「往返相同」只能证明代码自洽，证明不了新字段没有挤进旧字节。
func TestADContractV1JSONRoundTripIsByteIdentical(t *testing.T) {
	raw := readTestdata(t, "ad_contract_v1.json")
	var c ADContract
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("旧契约应能反序列化：%v", err)
	}
	if c.SchemaVersion != 0 {
		t.Fatalf("旧契约没有 schemaVersion，读到 %d", c.SchemaVersion)
	}
	if EffectiveADSchemaVersion(c) != ADContractSchemaVersionLegacy {
		t.Fatalf("旧契约应按 v1 语义处理")
	}
	again, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(raw) {
		t.Fatalf("旧契约往返字节变了：\n前：%s\n后：%s", raw, again)
	}
	// Normalize 也要保持字节不变：它被确认、抽取、落账三条路径共用。
	norm, err := json.Marshal(NormalizeADContract(c))
	if err != nil {
		t.Fatal(err)
	}
	if string(norm) != string(raw) {
		t.Fatalf("Normalize 之后旧契约字节变了：\n前：%s\n后：%s", raw, norm)
	}
	// 渲染（代码生成的上下文与 digest）同样不能变。
	if render := RenderADContract(c); strings.Contains(render, "schemaVersion") ||
		strings.Contains(render, "pbcs") || strings.Contains(render, "requirements") {
		t.Fatalf("旧契约的渲染不该出现 v2 字段：%s", render)
	}
}

// TestADContractV1RoundTripWithVMetaLeavesNoTrace 覆盖另一种旧写法：
// 元素里带 v1 字段顺序或空 v2 值，往返后仍不产生任何 v2 键。
func TestADContractV1RoundTripWithVMetaLeavesNoTrace(t *testing.T) {
	raw := []byte(`{"components":[{"name":"服务","ownerPbcId":""}],"apis":[{"method":"GET","path":"/x","id":""}],"confirmed":false}`)
	var c ADContract
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schemaVersion", "ownerPbcId", `"id"`, "pbcs"} {
		if strings.Contains(string(out), key) {
			t.Fatalf("空的新字段不该出现在输出里（%s）：%s", key, out)
		}
	}
}

// TestResolveADStructureGoldenForV1Contract 是「旧重放结论不变」的回归断言。
//
// golden 是改动前对同一份 AD 版本算出的完整结论（含 issues / conflicts / counts），
// 逐字节比较：任何一个新校验、任何一处计数口径变化都会让它变红。
func TestResolveADStructureGoldenForV1Contract(t *testing.T) {
	raw := readTestdata(t, "ad_contract_v1.json")
	var c ADContract
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	res := ResolveADStructure("fee", Version{T: AD, V: "1.0.1", MD: adStructureSample, Structured: &c})
	got, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(string(readTestdata(t, "ad_resolution_v1.json")))
	if string(got) != want {
		t.Fatalf("旧契约的重放结论变了：\n前：%s\n后：%s", want, got)
	}
	// 旧契约跑 v2 结构校验不应凭空报错：它根本没有 v2 各块。
	if issues := ValidateADDesignModel(c); len(issues) != 0 {
		t.Fatalf("旧契约不该出现 v2 结构问题：%+v", issues)
	}
	// 显式写 schemaVersion=1 也一样：1 与 0 都是旧语义。
	explicit := c
	explicit.SchemaVersion = 1
	if issues := ValidateADDesignModel(explicit); len(issues) != 0 {
		t.Fatalf("schemaVersion=1 的契约不该出现 v2 结构问题：%+v", issues)
	}
	if EffectiveADSchemaVersion(explicit) != ADContractSchemaVersionLegacy {
		t.Fatal("schemaVersion=1 应按 v1")
	}
	// 已确认成因不变。
	if _, ok := ConfirmedADContract("fee", Version{T: AD, V: "1.0.1", Structured: &c}); !ok {
		t.Fatal("旧契约的确认结论不该变")
	}
}

// TestADSchemaVersionSemantics 覆盖版本号的读与写。
func TestADSchemaVersionSemantics(t *testing.T) {
	// 0（字段缺失）与 1 都是 v1 语义。
	if got := EffectiveADSchemaVersion(ADContract{}); got != ADContractSchemaVersionLegacy {
		t.Fatalf("schemaVersion 缺省应按 v1：%d", got)
	}
	if got := EffectiveADSchemaVersion(ADContract{SchemaVersion: 1}); got != ADContractSchemaVersionLegacy {
		t.Fatalf("schemaVersion=1 应按 v1：%d", got)
	}
	if got := EffectiveADSchemaVersion(ADContract{SchemaVersion: 2}); got != ADContractSchemaVersion {
		t.Fatalf("schemaVersion=2 应原样：%d", got)
	}

	// 写：没有 v2 内容时不升级，有 v2 内容才写 2。
	legacy := ADContract{APIs: []ADAPI{{Method: "GET", Path: "/x"}}}
	if got := ADSchemaVersionForWrite(legacy); got != 0 {
		t.Fatalf("只有旧五块时不该写版本号：%d", got)
	}
	v2 := ADContract{PBCs: []ADPBC{{ID: "PBC-001"}}}
	if got := StampADSchemaVersion(v2); got.SchemaVersion != ADContractSchemaVersion {
		t.Fatalf("有 v2 内容应写 2：%+v", got)
	}
	if v2.SchemaVersion != 0 {
		t.Fatal("Stamp 不能改输入（纯函数）")
	}

	// 读 v2 不丢字段：写 2 正常读回。
	round, err := json.Marshal(StampADSchemaVersion(v2))
	if err != nil {
		t.Fatal(err)
	}
	var back ADContract
	if err := json.Unmarshal(round, &back); err != nil {
		t.Fatal(err)
	}
	if back.SchemaVersion != ADContractSchemaVersion || len(back.PBCs) != 1 || back.PBCs[0].ID != "PBC-001" {
		t.Fatalf("v2 读写不符：%s", round)
	}
	if EffectiveADSchemaVersion(back) != ADContractSchemaVersion {
		t.Fatal("读回的 v2 应按 v2 处理")
	}
}

// TestADSchemaVersionUnsupported 判「比当前版本更高的契约」：读取器不能按 v2 猜字段。
func TestADSchemaVersionUnsupported(t *testing.T) {
	issues := ValidateADDesignModel(ADContract{SchemaVersion: ADContractSchemaVersion + 1})
	blocking := BlockingDesignIssues(issues)
	if len(blocking) != 1 || blocking[0].Code != CodeSchemaVersionUnsupported {
		t.Fatalf("更高版本应判一条阻断：%+v", issues)
	}
	if issues := ValidateADDesignModel(ADContract{SchemaVersion: ADContractSchemaVersion}); len(blockingDesignByCode(issues, CodeSchemaVersionUnsupported)) != 0 {
		t.Fatalf("受支持的版本不该报：%+v", issues)
	}
}

func blockingDesignByCode(issues []DesignIssue, code string) []DesignIssue {
	out := []DesignIssue{}
	for _, i := range issues {
		if i.Code == code {
			out = append(out, i)
		}
	}
	return out
}

// ---------- 稳定 ID ----------

func TestAssignADStableIDsIsDeterministic(t *testing.T) {
	build := func() ADContract {
		return ADContract{
			Requirements: []ADRequirement{{Title: "承包商提完工"}, {Title: "主管验收"}},
			Actors:       []ADActor{{Name: "承包商"}, {Name: "运行主管"}},
			PBCs:         []ADPBC{{Name: "验收"}, {Name: "计量"}},
			APIs:         []ADAPI{{Method: "POST", Path: "/api/accept"}, {Method: "GET", Path: "/api/accept"}},
			Events:       []ADEvent{{Topic: "accept.done", Direction: "pub"}},
			Aggregates: []ADAggregate{{
				Name: "验收单", Root: "验收单",
				Entities: []ADAggregateEntity{{Name: "验收单"}},
				Commands: []ADCommand{{Name: "提交"}},
			}},
			Tables: []ADTable{{Name: "acceptance", AggregateID: "AGG-001",
				Columns: []ADColumn{{Name: "id"}, {Name: "state"}}}},
		}
	}
	a, b := build(), build()
	if n := AssignADStableIDs(&a); n == 0 {
		t.Fatal("应补出稳定 ID")
	}
	AssignADStableIDs(&b)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("同一输入两次补 ID 必须一致：\n%+v\n%+v", a, b)
	}
	if a.Requirements[0].ID != "REQ-001" || a.Requirements[1].ID != "REQ-002" {
		t.Fatalf("需求 ID 序号不符：%+v", a.Requirements)
	}
	if a.Actors[0].ID != "ACT-001" || a.PBCs[1].ID != "PBC-002" {
		t.Fatalf("参与者/PBC ID 不符：%+v %+v", a.Actors, a.PBCs)
	}
	if a.APIs[0].ID != "API-001" || a.Events[0].ID != "EVT-001" {
		t.Fatalf("接口/事件 ID 不符：%+v %+v", a.APIs, a.Events)
	}
	if a.Aggregates[0].ID != "AGG-001" || a.Aggregates[0].Entities[0].ID != "ENT-001" {
		t.Fatalf("聚合/实体 ID 不符：%+v", a.Aggregates[0])
	}
	if a.Tables[0].ID != "TBL-001" || a.Tables[0].Columns[1].ID != "COL-002" {
		t.Fatalf("表/列 ID 不符：%+v", a.Tables[0])
	}
	// 补过之后不应再有缺 ID 的阻断。
	if got := blockingDesignByCode(ValidateADDesignModel(a), CodeIDMissing); len(got) != 0 {
		t.Fatalf("补 ID 后不该再报缺 ID：%+v", got)
	}
}

func TestAssignADStableIDsKeepsExistingAndSkipsCollisions(t *testing.T) {
	c := ADContract{Requirements: []ADRequirement{{ID: "REQ-002"}, {}, {}}}
	if n := AssignADStableIDs(&c); n != 2 {
		t.Fatalf("应只补两个：%d", n)
	}
	if c.Requirements[0].ID != "REQ-002" {
		t.Fatal("已有的 ID 不能覆盖")
	}
	if c.Requirements[1].ID != "REQ-001" || c.Requirements[2].ID != "REQ-003" {
		t.Fatalf("补号应跳过已占用：%+v", c.Requirements)
	}
}

func TestDesignValidationIDs(t *testing.T) {
	// 缺 ID
	c := ADContract{PBCs: []ADPBC{{Name: "验收"}}}
	issues := ValidateADDesignModel(c)
	if got := blockingDesignByCode(issues, CodeIDMissing); len(got) != 1 || got[0].Path != "pbcs[0]" {
		t.Fatalf("应判缺 ID 并给出对象路径：%+v", issues)
	}

	// 重复 ID（跨类型也算重复：ID 是全局引用键）
	dup := ADContract{
		PBCs:   []ADPBC{{ID: "PBC-001"}, {ID: "PBC-001"}},
		Actors: []ADActor{{ID: "PBC-001"}},
	}
	di := blockingDesignByCode(ValidateADDesignModel(dup), CodeIDDuplicate)
	if len(di) != 2 {
		t.Fatalf("两处重复应各报一条：%+v", di)
	}
	for _, i := range di {
		if !strings.Contains(i.Text, "PBC-001") {
			t.Fatalf("重复说明要写出 ID：%+v", i)
		}
	}

	// 格式非法
	bad := ADContract{Requirements: []ADRequirement{{ID: "req-1"}}}
	if got := blockingDesignByCode(ValidateADDesignModel(bad), CodeIDMalformed); len(got) != 1 {
		t.Fatalf("小写前缀与一位序号都应判非法：%+v", got)
	}
	if got := blockingDesignByCode(ValidateADDesignModel(ADContract{Requirements: []ADRequirement{{ID: "REQ-01"}}}), CodeIDMalformed); len(got) != 0 {
		t.Fatalf("两位序号在 issue 示例里出现过，应合法：%+v", got)
	}

	// 悬空引用
	dangling := ADContract{
		Scenarios: []ADScenario{{ID: "SCN-001", ActorIDs: []string{"ACT-009"}}},
	}
	ri := blockingDesignByCode(ValidateADDesignModel(dangling), CodeRefTargetMissing)
	if len(ri) != 1 || !strings.Contains(ri[0].Path, "scenarios[0].actorIds[0]") || ri[0].Refs[0] != "ACT-009" {
		t.Fatalf("应判悬空引用并带 refs：%+v", ri)
	}
}

// ---------- 结构层校验：每个 code 一条正例 ----------

// brokenDesign 是一份「每种阻断都踩一遍」的契约，用来逐条验证诊断。
func brokenDesign() ADContract {
	return ADContract{
		SchemaVersion: ADContractSchemaVersion,
		PBCs: []ADPBC{
			{ID: "PBC-001", Name: "验收", Responsibility: "负责验收"},
			{ID: "PBC-002", Name: "计量"}, // 没有职责：提示 PBC_NO_RESPONSIBILITY
		},
		Components: []ADComponent{{Name: "验收服务"}}, // 无 owner、无 ID
		BoundedContexts: []ADBoundedContext{
			{ID: "CTX-001", Name: "验收上下文"},
		},
		ContextMappings: []ADContextMapping{{ID: "MAP-001", FromContextID: "CTX-001"}}, // 缺终点
		Concepts: []ADConcept{
			{ID: "CON-001", Name: "验收单", Color: "role"},
			{ID: "CON-002", Name: "验收标准", Color: "purple"}, // 颜色不认识
		},
		ConceptRelations: []ADConceptRelation{{ID: "CREL-001", FromConceptID: "CON-001"}}, // 缺终点
		Aggregates: []ADAggregate{
			{ID: "AGG-001", Name: "验收单", PBCID: "PBC-001", Entities: []ADAggregateEntity{{Name: "验收单"}}}, // 无根
			{ID: "AGG-002", Name: "计量单", Root: "不存在的实体", PBCID: "PBC-002"},
		},
		APIs: []ADAPI{
			{ID: "API-001", Method: "POST", Path: "/api/accept", Direction: ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001"},
			{ID: "API-002", Method: "GET", Path: "/api/accept"},
		},
		APISpecs: []ADAPISpec{
			{ID: "ASPC-001", APIID: "POST /api/accept", Direction: ADAPIDirectionEastWest, OwnerPBCID: "PBC-002"},
			{ID: "ASPC-002", APIID: "PUT /api/ghost", OwnerPBCID: "PBC-001"},
			{ID: "ASPC-003"},
		},
		Events: []ADEvent{{ID: "EVT-001", Topic: "accept.done", Direction: "sub"}},
		EventSpecs: []ADEventSpec{
			{ID: "ESPC-001", Topic: "accept.done", Direction: "sub", ProducerPBCID: "PBC-001"},
		},
		Datastores: []ADDatastore{{ID: "DST-001", Name: "验收库"}},
		Middleware: []ADMiddleware{{ID: "MW-001", Name: "事件总线"}},
		Tables: []ADTable{{
			ID: "TBL-001", Name: "acceptance", PBCID: "PBC-001",
			Columns: []ADColumn{{ID: "COL-001", Name: "id"}},
			Indexes: []ADIndex{{ID: "IDX-001", Name: "idx_state", Columns: []string{"state"}}},
		}},
		TraceLinks:    []ADTraceLink{{FromType: "requirement", FromID: "REQ-001"}},
		OpenQuestions: []ADOpenQuestion{{ID: "OQ-001", Question: "谁有验收权？", BlocksAuthorization: true}},
	}
}

func TestDesignValidationCodesExceed(t *testing.T) {
	issues := ValidateADDesignModel(brokenDesign())
	byCode := map[string][]DesignIssue{}
	for _, i := range issues {
		byCode[i.Code] = append(byCode[i.Code], i)
	}
	want := map[string]string{
		CodeIDMissing:               "components[0]",
		CodePBCResourceNoOwner:      "components[0]",
		CodeAPIDirectionConflict:    "apiSpecs[0]",
		CodeEventNoProducer:         "eventSpecs[0]",
		CodeAggregateRootMissing:    "aggregates[0]",
		CodeTableAggregateMissing:   "tables[0]",
		CodeRelationEndpointMissing: "contextMappings[0]",
		CodeRefTargetMissing:        "apiSpecs[1].apiId",
	}
	for code, path := range want {
		got := byCode[code]
		if len(got) == 0 {
			t.Fatalf("应判出 %s，实际诊断：%+v", code, issues)
		}
		found := false
		for _, i := range got {
			if i.Path == path {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s 的对象路径应为 %s，实际：%+v", code, path, got)
		}
	}
	// 「资源无主」要在每类资源上分别判出来，不能只靠组件那一条兜住。
	ownerPaths := map[string]bool{}
	for _, i := range byCode[CodePBCResourceNoOwner] {
		ownerPaths[i.Path] = true
	}
	for _, path := range []string{"components[0]", "datastores[0]", "apiSpecs[2]", "middleware[0]"} {
		if !ownerPaths[path] {
			t.Fatalf("资源无主应判到 %s：%+v", path, byCode[CodePBCResourceNoOwner])
		}
	}

	// 每个 code 出现时都必须带严重度与说明，阻断项才有意义。
	for _, i := range issues {
		if i.Severity == "" || i.Text == "" || i.Code == "" {
			t.Fatalf("诊断缺少必要字段：%+v", i)
		}
	}
	// 非阻断的提示也要能判出来。
	for _, code := range []string{
		CodeAggregateRootUnknown, CodeConceptColorUnknown, CodeIndexColumnUnknown,
		CodeOpenQuestionBlocks, CodePBCNoResponsibility,
	} {
		if len(byCode[code]) == 0 {
			t.Fatalf("应判出提示 %s：%+v", code, issues)
		}
	}
}

// TestDesignValidationCleanDesignIsQuiet 是反例：结构干净的契约一条诊断都不能有。
func TestDesignValidationCleanDesignIsQuiet(t *testing.T) {
	c := cleanDesign()
	if issues := ValidateADDesignModel(c); len(issues) != 0 {
		t.Fatalf("干净结构不该报任何诊断：%+v", issues)
	}
	if got := BlockingDesignIssues(ValidateADDesignModel(c)); len(got) != 0 {
		t.Fatalf("干净结构不该有阻断：%+v", got)
	}
}

// cleanDesign 是一份自洽的 v2 契约：所有资源有主、有生产者、有聚合根、引用闭合。
func cleanDesign() ADContract {
	return ADContract{
		SchemaVersion: ADContractSchemaVersion,
		Requirements: []ADRequirement{{
			ID: "REQ-001", Title: "承包商提交完工申请",
			ADMeta: ADMeta{Provenance: ADProvenanceSourceFact,
				Source: &ADSourceLoc{File: "brd.md", Section: "3. 业务场景"}},
		}},
		Actors: []ADActor{{ID: "ACT-001", Name: "承包商"}, {ID: "ACT-002", Name: "运行主管"}},
		Scenarios: []ADScenario{{ID: "SCN-001", Name: "提交完工申请", ActorIDs: []string{"ACT-001"},
			RequirementIDs: []string{"REQ-001"}}},
		BusinessRules: []ADBusinessRule{{ID: "RUL-001", Statement: "驳回后可再次提交",
			RequirementIDs: []string{"REQ-001"}, ScenarioIDs: []string{"SCN-001"}}},
		Domains:         []ADDomain{{ID: "DOM-001", Name: "工程验收"}},
		Subdomains:      []ADSubdomain{{ID: "SUB-001", Name: "验收", Kind: "core", DomainID: "DOM-001"}},
		BoundedContexts: []ADBoundedContext{{ID: "CTX-001", Name: "验收上下文", SubdomainID: "SUB-001"}},
		ContextMappings: []ADContextMapping{{ID: "MAP-001", FromContextID: "CTX-001", ToContextID: "CTX-001",
			Kind: "acl"}},
		PBCs: []ADPBC{{ID: "PBC-001", Name: "验收", Responsibility: "负责验收", ContextID: "CTX-001",
			DeploymentID: "DEP-001"}},
		Concepts: []ADConcept{
			{ID: "CON-001", Name: "验收单", Color: ADConceptPartyPlaceThing, DomainID: "DOM-001", ContextID: "CTX-001"},
			{ID: "CON-002", Name: "验收结论", Color: ADConceptDescription, DomainID: "DOM-001", ContextID: "CTX-001"},
		},
		ConceptRelations: []ADConceptRelation{{ID: "CREL-001", FromConceptID: "CON-001", ToConceptID: "CON-002",
			Kind: "has"}},
		Aggregates: []ADAggregate{{
			ID: "AGG-001", Name: "验收单", Root: "验收单", PBCID: "PBC-001", ContextID: "CTX-001",
			Entities:     []ADAggregateEntity{{ID: "ENT-001", Name: "验收单"}},
			Commands:     []ADCommand{{ID: "CMD-001", Name: "提交验收", RuleIDs: []string{"RUL-001"}}},
			Invariants:   []ADInvariant{{ID: "INV-001", Statement: "驳回后必须可重提", RuleIDs: []string{"RUL-001"}}},
			StateMachine: []ADStateTransition{{ID: "ST-001", From: "draft", To: "submitted", RuleID: "RUL-001"}},
			DomainEvents: []ADDomainEvent{{ID: "DEV-001", Name: "验收已提交", Topic: "accept.submitted"}},
		}},
		Components: []ADComponent{{ID: "CMP-001", Name: "验收服务", OwnerPBCID: "PBC-001", Port: 8080}},
		Datastores: []ADDatastore{{ID: "DST-001", Name: "验收库", Kind: "postgres", OwnerPBCID: "PBC-001"}},
		Middleware: []ADMiddleware{{ID: "MW-001", Name: "事件总线", OwnerComponentID: "CMP-001"}},
		Deployments: []ADDeployment{{ID: "DEP-001", Name: "验收服务", Kind: ADDeploymentService,
			PBCID: "PBC-001", ComponentIDs: []string{"CMP-001"}}},
		APIs: []ADAPI{{
			ID: "API-001", Name: "提交验收", Method: "POST", Path: "/api/accept", Request: "id", Response: "ok",
			Direction: ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001", ProviderComponentID: "CMP-001",
		}},
		APISpecs: []ADAPISpec{{ID: "ASPC-001", APIID: "POST /api/accept", Direction: ADAPIDirectionNorthSouth,
			OwnerPBCID: "PBC-001", OwnerComponentID: "CMP-001"}},
		Events: []ADEvent{{ID: "EVT-001", Topic: "accept.submitted", Direction: "pub", Payload: "id",
			ProducerPBCID: "PBC-001"}},
		EventSpecs: []ADEventSpec{
			{ID: "ESPC-001", Topic: "accept.submitted", Direction: "pub", ProducerPBCID: "PBC-001",
				OwnerComponentID: "CMP-001"},
			{ID: "ESPC-002", Topic: "accept.submitted", Direction: "sub", ConsumerPBCIDs: []string{"PBC-001"}},
		},
		Tables: []ADTable{{
			ID: "TBL-001", Name: "acceptance", AggregateID: "AGG-001", PBCID: "PBC-001",
			Columns: []ADColumn{{ID: "COL-001", Name: "id", Type: "bigint", PrimaryKey: true},
				{ID: "COL-002", Name: "state", Type: "text"}},
			Indexes:     []ADIndex{{ID: "IDX-001", Name: "idx_state", Columns: []string{"state"}}},
			Constraints: []ADConstraint{{ID: "CONS-001", Name: "pk_acceptance", Kind: "primary"}},
		}},
		Migrations: []ADMigration{{ID: "MIG-001", Name: "001_init", TableIDs: []string{"TBL-001"}}},
		SystemSequences: []ADSystemSequence{{
			ID: "SSEQ-001", Name: "提交验收", ScenarioID: "SCN-001",
			Messages: []ADSequenceMessage{{ID: "MSG-001", From: "ACT-001", To: "CMP-001", Kind: "sync",
				Ref: "POST /api/accept"}},
		}},
		PBCSequences: []ADPBCSequence{{
			ID: "PSEQ-001", Name: "域内提交", PBCID: "PBC-001", ScenarioID: "SCN-001",
			Messages: []ADSequenceMessage{{ID: "MSG-002", From: "CMP-001", To: "DST-001", Kind: "sync"}},
		}},
		UseCases: []ADUseCase{{ID: "UC-001", Name: "提交验收", ActorIDs: []string{"ACT-001"},
			RequirementIDs: []string{"REQ-001"}}},
		ActivityFlows: []ADActivityFlow{{ID: "AF-001", Name: "提交活动", UseCaseID: "UC-001",
			Steps: []string{"承包商提交", "系统记录"}}},
		AcceptanceScenarios: []ADAcceptanceScenario{{ID: "AT-001", Name: "提交成功", Given: "已完工",
			When: "提交", Then: "生成验收单", UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"}}},
		TraceLinks: []ADTraceLink{
			{FromType: "requirement", FromID: "REQ-001", ToType: "useCase", ToID: "UC-001"},
			{FromType: "useCase", FromID: "UC-001", ToType: "acceptanceScenario", ToID: "AT-001"},
		},
	}
}

// TestCleanDesignRoundTripsAsV2 验「写 2 正常读写」：完整 v2 契约往返后语义不丢。
func TestCleanDesignRoundTripsAsV2(t *testing.T) {
	c := cleanDesign()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"schemaVersion":2`) {
		t.Fatalf("v2 契约必须带版本号：%s", raw)
	}
	var back ADContract
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(back)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(raw) {
		t.Fatalf("v2 契约往返不一致：\n%s\n%s", raw, again)
	}
	if !reflect.DeepEqual(ADDesignBlocksOf(back), ADDesignBlocksOf(c)) {
		t.Fatal("v2 各块往返后必须一致")
	}
	if EffectiveADSchemaVersion(back) != ADContractSchemaVersion {
		t.Fatal("读回应按 v2")
	}
}

// TestADDesignViewDoesNotInventBlocks 是适配器的核心断言：
// 旧契约映射出来的视图只有它写过的那几块，缺的块标「判不了」，不补造。
func TestADDesignViewDoesNotInventBlocks(t *testing.T) {
	var c ADContract
	if err := json.Unmarshal(readTestdata(t, "ad_contract_v1.json"), &c); err != nil {
		t.Fatal(err)
	}
	v := BuildADDesignView(c)
	if !v.Legacy || v.SchemaVersion != ADContractSchemaVersionLegacy {
		t.Fatalf("旧契约应标成 v1：%+v", v.Coverage)
	}
	if len(v.PBCs) != 0 || len(v.Aggregates) != 0 || len(v.Requirements) != 0 ||
		len(v.Tables) != 0 || len(v.UseCases) != 0 || len(v.APISpecs) != 0 {
		t.Fatalf("适配器不能凭空补造设计块：%+v", v.ADDesignBlocks)
	}
	if len(v.Components) != 1 || len(v.APIs) != 1 || len(v.Events) != 1 || len(v.Entities) != 1 {
		t.Fatalf("旧五块要原样带过来：%+v", v)
	}
	for _, name := range []string{"pbcs", "aggregates", "requirements", "tables", "traceLinks"} {
		if !containsString(v.Coverage.Missing, name) {
			t.Fatalf("缺的块 %s 应列进 Missing（表示判不了）", name)
		}
	}
	for _, b := range v.Coverage.Blocks {
		if b.Name == "components" || b.Name == "apis" || b.Name == "events" || b.Name == "entities" {
			continue
		}
		if b.Present {
			t.Fatalf("旧契约不该有 %s 的内容", b.Name)
		}
	}
}

// TestADDesignViewSchemaMatchesDocument 盯住「文档里的 schema 与 Go 结构体同步」。
//
// 手写 schema 最容易漂移：加了字段忘了写文档，页面与外部工具按旧 schema 读就会丢字段。
// 这里用反射把 ADContract 的全部 JSON 字段与 schema 的 properties 对齐，多一个少一个都红。
func TestADDesignViewSchemaMatchesDocument(t *testing.T) {
	props := adJSONFields(t, reflect.TypeOf(ADContract{}))
	schema := readADSchemaFile(t)
	declared := map[string]bool{}
	for name := range schema.Properties {
		declared[name] = true
	}
	for _, name := range props {
		if !declared[name] {
			t.Fatalf("结构体字段 %q 没有写进 schema（docs/ad-design-model-v2.schema.json）", name)
		}
	}
	for name := range declared {
		found := false
		for _, p := range props {
			if p == name {
				found = true
			}
		}
		if !found {
			t.Fatalf("schema 声明了 %q，但 ADContract 没有这个字段", name)
		}
	}

	// 同时核对全部 49 个对象型 $defs 与 Go 结构体字段一一同步，任何新增或遗漏字段都会立即报红，
	// 避免再次出现 Go 新增字段后 docs/ad-design-model-v2.schema.json 遗漏导致 validate_contract.py 失败。
	nested := map[string]reflect.Type{
		"acceptanceScenario": reflect.TypeOf(ADAcceptanceScenario{}),
		"activityFlow":       reflect.TypeOf(ADActivityFlow{}),
		"actor":              reflect.TypeOf(ADActor{}),
		"aggregate":          reflect.TypeOf(ADAggregate{}),
		"aggregateEntity":    reflect.TypeOf(ADAggregateEntity{}),
		"api":                reflect.TypeOf(ADAPI{}),
		"apiSpec":            reflect.TypeOf(ADAPISpec{}),
		"atWaiver":           reflect.TypeOf(ATWaiver{}),
		"boundedContext":     reflect.TypeOf(ADBoundedContext{}),
		"businessRule":       reflect.TypeOf(ADBusinessRule{}),
		"column":             reflect.TypeOf(ADColumn{}),
		"command":            reflect.TypeOf(ADCommand{}),
		"component":          reflect.TypeOf(ADComponent{}),
		"concept":            reflect.TypeOf(ADConcept{}),
		"conceptRelation":    reflect.TypeOf(ADConceptRelation{}),
		"constraint":         reflect.TypeOf(ADConstraint{}),
		"contextMapping":     reflect.TypeOf(ADContextMapping{}),
		"datastore":          reflect.TypeOf(ADDatastore{}),
		"decision":           reflect.TypeOf(ADDecision{}),
		"decisionOption":     reflect.TypeOf(ADDecisionOption{}),
		"dependency":         reflect.TypeOf(ADDependency{}),
		"deployment":         reflect.TypeOf(ADDeployment{}),
		"domain":             reflect.TypeOf(ADDomain{}),
		"domainEvent":        reflect.TypeOf(ADDomainEvent{}),
		"domainService":      reflect.TypeOf(ADDomainService{}),
		"entity":             reflect.TypeOf(ADEntity{}),
		"event":              reflect.TypeOf(ADEvent{}),
		"eventSpec":          reflect.TypeOf(ADEventSpec{}),
		"field":              reflect.TypeOf(ADField{}),
		"index":              reflect.TypeOf(ADIndex{}),
		"invariant":          reflect.TypeOf(ADInvariant{}),
		"meta":               reflect.TypeOf(ADMeta{}),
		"middleware":         reflect.TypeOf(ADMiddleware{}),
		"migration":          reflect.TypeOf(ADMigration{}),
		"openQuestion":       reflect.TypeOf(ADOpenQuestion{}),
		"pbc":                reflect.TypeOf(ADPBC{}),
		"pbcSequence":        reflect.TypeOf(ADPBCSequence{}),
		"relation":           reflect.TypeOf(ADRelation{}),
		"requirement":        reflect.TypeOf(ADRequirement{}),
		"scenario":           reflect.TypeOf(ADScenario{}),
		"sequenceMessage":    reflect.TypeOf(ADSequenceMessage{}),
		"sourceLoc":          reflect.TypeOf(ADSourceLoc{}),
		"sourceVersions":     reflect.TypeOf(ADSourceVersions{}),
		"stateTransition":    reflect.TypeOf(ADStateTransition{}),
		"subdomain":          reflect.TypeOf(ADSubdomain{}),
		"systemSequence":     reflect.TypeOf(ADSystemSequence{}),
		"table":              reflect.TypeOf(ADTable{}),
		"traceLink":          reflect.TypeOf(ADTraceLink{}),
		"useCase":            reflect.TypeOf(ADUseCase{}),
		"valueObject":        reflect.TypeOf(ADValueObject{}),
	}
	for defName, def := range schema.Defs {
		if len(def.Properties) == 0 {
			continue
		}
		if _, ok := nested[defName]; !ok {
			t.Fatalf("schema 新增了对象 $defs.%s，但未在 TestADDesignViewSchemaMatchesDocument 中登记 Go 结构体映射", defName)
		}
	}
	for defName, typ := range nested {
		def, ok := schema.Defs[defName]
		if !ok {
			t.Fatalf("schema 缺少 $defs.%s", defName)
		}
		for _, field := range adJSONFields(t, typ) {
			if _, ok := def.Properties[field]; !ok {
				t.Fatalf("结构体 %s 字段 %q 没有写进 schema $defs.%s（docs/ad-design-model-v2.schema.json）",
					typ.Name(), field, defName)
			}
		}
		for field := range def.Properties {
			found := false
			for _, f := range adJSONFields(t, typ) {
				if f == field {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("schema $defs.%s 声明了 %q，但结构体 %s 没有这个字段", defName, field, typ.Name())
			}
		}
	}
}

// adJSONFields 收集一个结构体（含匿名内嵌）的全部 JSON 字段名，跳过 json:"-"。
func adJSONFields(t *testing.T, typ reflect.Type) []string {
	t.Helper()
	out := []string{}
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if f.Anonymous && name == "" {
			out = append(out, adJSONFields(t, f.Type)...)
			continue
		}
		if name == "" {
			name = f.Name
		}
		out = append(out, name)
	}
	return out
}

func TestADTableCnNameBackwardCompatAndPatch(t *testing.T) {
	// 旧表未设置 CnName 时，序列化不应输出 cnName 字段，保持旧契约逐字节兼容。
	legacy := ADTable{ID: "TBL-001", Name: "space_node", AggregateID: "AGG-001", PBCID: "PBC-001"}
	rawLegacy, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy table: %v", err)
	}
	if strings.Contains(string(rawLegacy), "cnName") {
		t.Fatalf("空 CnName 不应写入 JSON：%s", string(rawLegacy))
	}

	// 通过 MergeADStructure 增量写入 cnName 应保留原有字段并落账。
	base := ADContract{
		SchemaVersion: ADContractSchemaVersion,
		Tables:        []ADTable{legacy},
	}
	patch := json.RawMessage(`{"tables":[{"id":"TBL-001","cnName":"空间节点"}]}`)
	merged, issues := MergeADStructure(base, patch)
	if len(BlockingDesignIssues(issues)) > 0 {
		t.Fatalf("unexpected blocking issues: %+v", issues)
	}
	if len(merged.Tables) != 1 || merged.Tables[0].CnName != "空间节点" || merged.Tables[0].Name != "space_node" {
		t.Fatalf("合并后应保留表名并写入 cnName，实际：%+v", merged.Tables)
	}
}

func TestADConceptRelationCnLabelBackwardCompatAndOverview(t *testing.T) {
	// 旧概念关系未设置 CnLabel 时，序列化不应输出 cnLabel 字段，保持旧契约兼容。
	legacy := ADConceptRelation{ID: "CREL-001", FromConceptID: "CON-001", ToConceptID: "CON-002", Kind: "contains"}
	rawLegacy, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy concept relation: %v", err)
	}
	if strings.Contains(string(rawLegacy), "cnLabel") {
		t.Fatalf("空 CnLabel 不应写入 JSON：%s", string(rawLegacy))
	}

	// 通过 MergeADStructure 增量写入 cnLabel 应保留原有英文 kind 与端点并落账。
	base := ADContract{
		SchemaVersion: ADContractSchemaVersion,
		Concepts: []ADConcept{
			{ID: "CON-001", Name: "楼层", Color: ADConceptPartyPlaceThing, ContextID: "CTX-001"},
			{ID: "CON-002", Name: "房间", Color: ADConceptPartyPlaceThing, ContextID: "CTX-001"},
		},
		ConceptRelations: []ADConceptRelation{legacy},
	}
	patch := json.RawMessage(`{"conceptRelations":[{"id":"CREL-001","cnLabel":"包含"}]}`)
	merged, issues := MergeADStructure(base, patch)
	if len(BlockingDesignIssues(issues)) > 0 {
		t.Fatalf("unexpected blocking issues: %+v", issues)
	}
	if len(merged.ConceptRelations) != 1 || merged.ConceptRelations[0].CnLabel != "包含" || merged.ConceptRelations[0].Kind != "contains" {
		t.Fatalf("合并后应保留 kind 并写入 cnLabel，实际：%+v", merged.ConceptRelations)
	}

	// 项目级概览视图应透传 CnLabel。
	view := overviewView(t, "u-space", merged)
	ov := BuildADProjectOverview([]ADProjectUnitInput{{Unit: "u-space", UnitName: "空间域", View: view, Source: ADProjectSourceStructure}})
	if len(ov.ConceptRelations) != 1 || ov.ConceptRelations[0].CnLabel != "包含" || ov.ConceptRelations[0].Kind != "contains" {
		t.Fatalf("概览视图应透传概念关系 cnLabel 与 kind，实际：%+v", ov.ConceptRelations)
	}
}
