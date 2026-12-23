package domain

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// 负向用例矩阵与自守卫（Gitee #IL48ZS T5）。
//
// 两件事：
//   - 补上此前没有负向用例的 code：SEQUENCE_REF_UNKNOWN（17 个结构 code 里唯一漏的）、
//     阶段闸的 STAGE_UNKNOWN 与 CONCEPT_ORPHAN（11 个阶段 code 里漏的两个），
//     以及 BRD 解析器里几条只有正例的码；
//   - 自守卫：扫描 internal/domain 里所有「稳定 issue code」常量，逐个在 *_test.go 里
//     找引用。以后加一条规则不写用例，这条测试直接红。
//
// 断言一律用 code + path，不用文案：文案会改，code 与对象路径是页面和测试的契约。

// negCase 是一条「这份输入必须被判出这个 code 与这个路径」的用例。
type negCase struct {
	name   string
	code   string
	path   string
	issues []DesignIssue
}

func assertNegativeCases(t *testing.T, cases []negCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var hit []DesignIssue
			for _, i := range c.issues {
				if i.Code == c.code {
					hit = append(hit, i)
				}
			}
			if len(hit) == 0 {
				t.Fatalf("应判出 %s，实际诊断：%+v", c.code, c.issues)
			}
			found := false
			for _, i := range hit {
				if i.Path == c.path {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s 的对象路径应为 %s，实际：%+v", c.code, c.path, hit)
			}
		})
	}
}

// TestSequenceRefUnknownHasNegativeCase 补齐 SEQUENCE_REF_UNKNOWN：
// 时序消息引用的接口键或事件主题对不上任何契约条目时，必须给 warn 并定位到 .ref。
func TestSequenceRefUnknownHasNegativeCase(t *testing.T) {
	c := cleanDesign()
	// 一条引用了不存在接口键的消息：判 warn，不阻断（时序引用写错是提示级的）。
	c.SystemSequences[0].Messages = append(c.SystemSequences[0].Messages,
		ADSequenceMessage{ID: "MSG-009", From: "ACT-001", To: "CMP-001", Kind: "sync", Ref: "GET /api/ghost"})
	assertNegativeCases(t, []negCase{{
		name: "时序引用对不上接口或事件", code: CodeSequenceRefUnknown,
		path: "systemSequences[0].messages[1].ref",
		issues: func() []DesignIssue {
			got := ValidateADDesignModel(c)
			if len(BlockingDesignIssues(got)) != 0 {
				t.Fatalf("引用写错不该阻断：%+v", got)
			}
			return got
		}(),
	}})

	// 反向：ref 写成已登记的接口键或事件主题时不报。
	ok := cleanDesign()
	ok.PBCSequences[0].Messages[0].Ref = "accept.submitted"
	for _, i := range ValidateADDesignModel(ok) {
		if i.Code == CodeSequenceRefUnknown {
			t.Fatalf("对得上的引用不该报：%+v", i)
		}
	}
}

// TestStageAndConceptCodesHaveNegativeCases 补齐阶段闸里漏的两条。
func TestStageAndConceptCodesHaveNegativeCases(t *testing.T) {
	assertNegativeCases(t, []negCase{
		{
			name: "未知阶段", code: CodeStageUnknown, path: "stage",
			issues: ValidateADDesignStage("G", cleanDesign()),
		},
		{
			name: "孤立概念", code: CodeConceptOrphan, path: "concepts[2]",
			issues: func() []DesignIssue {
				c := cleanDesign()
				c.Concepts = append(c.Concepts, ADConcept{ID: "CON-009", Name: "结算周期"})
				return ValidateADDesignStage(ADDesignStageB, c)
			}(),
		},
		{
			name: "主数据同步外部系统误标为南北向", code: CodeAPIDirectionMismatch, path: "apis[0].direction",
			issues: func() []DesignIssue {
				c := cleanDesign()
				c.Actors = append(c.Actors, ADActor{ID: "ACT-011", Name: "SAP PM 主数据系统", Kind: "system"})
				c.APIs[0] = ADAPI{
					ID: "API-001", Name: "同步设备主数据", Method: "POST", Path: "/api/v1/devices/sync",
					Direction: ADAPIDirectionNorthSouth, ProviderPBCID: "PBC-001", ProviderComponentID: "CMP-001",
					Request: "设备主数据批次", Response: "同步结果", Consumers: []string{"ACT-011"},
				}
				c.APISpecs[0] = ADAPISpec{
					ID: "ASPC-001", APIID: "POST /api/v1/devices/sync", Direction: ADAPIDirectionNorthSouth,
					OwnerPBCID: "PBC-001", OwnerComponentID: "CMP-001", ConsumerPBCIDs: []string{"ACT-011"},
				}
				return ValidateADDesignStage(ADDesignStageD, c)
			}(),
		},
		{
			name: "多聚合 PBC 南北向接口明显不足", code: CodeAPINorthSouthCoverageLow, path: "pbcs[0]",
			issues: func() []DesignIssue {
				c := cleanDesign()
				c.Aggregates = append(c.Aggregates,
					ADAggregate{ID: "AGG-002", Name: "设备台账", Root: "设备", PBCID: "PBC-001", Entities: []ADAggregateEntity{{ID: "ENT-002", Name: "设备"}}},
					ADAggregate{ID: "AGG-003", Name: "运行告警", Root: "告警", PBCID: "PBC-001", Entities: []ADAggregateEntity{{ID: "ENT-003", Name: "告警"}}},
				)
				// cleanDesign() 只有 1 条 north_south 接口，面对 3 个聚合必须触发 API_NORTH_SOUTH_COVERAGE_LOW。
				return ValidateADDesignStage(ADDesignStageD, c)
			}(),
		},
	})
}

// TestBRDCodesHaveNegativeCases 补 BRD 解析器里只有正例的几条。
func TestBRDCodesHaveNegativeCases(t *testing.T) {
	_, noScenarios := ParseBRDFacts("# 需求\n\n## 业务需求\n\n- 支持按账期生成账单\n", BRDParseOptions{})
	_, dup := ParseBRDFacts("# BRD\n\n## 业务需求\n\n- 支持按账期生成账单\n- 支持按账期生成账单\n", BRDParseOptions{})
	_, unknownSection := ParseBRDFacts("# BRD\n\n## 业务需求\n\n- 支持按账期生成账单\n\n## 未来设想\n\n- 做个大屏\n", BRDParseOptions{})
	_, emptyDoc := ParseBRDFacts("", BRDParseOptions{})
	assertNegativeCases(t, []negCase{
		{name: "没有业务场景", code: CodeBRDNoScenarios, path: "scenarios", issues: noScenarios},
		{name: "需求逐字重复", code: CodeBRDRequirementDuplicate, path: "requirements[1]", issues: dup},
		{name: "章节认不出类别", code: CodeBRDSectionUnknown, path: "sections[2]", issues: unknownSection},
		{name: "材料为空", code: CodeBRDDocumentEmpty, path: "document", issues: emptyDoc},
	})
}

// TestGateContractBlockedHasNegativeCase：旧五块阻断在统一入口上带稳定 code 与分类位置。
func TestGateContractBlockedHasNegativeCase(t *testing.T) {
	c := ADContract{APIs: []ADAPI{
		{Method: "GET", Path: "/api/fees", Response: "ok"},
		{Method: "GET", Path: "/api/fees", Response: "ok"},
	}}
	assertNegativeCases(t, []negCase{{
		name: "旧五块接口重复", code: CodeContractBlocked, path: "legacy/接口",
		issues: ValidateADDesignForGate(ADGateConfirm, "fee", c, nil, false),
	}})
}

// TestEveryIssueCodeHasNegativeCase 是自守卫：内部规则的每个稳定 code 都要有用例引用。
//
// 扫描口径：internal/domain 下非测试文件里「大写下划线值」的 Code* 常量。为什么不收
// 小写值：code_change.go 的 increment / manual / repair 是变更模式取值，不是诊断码，
// 页面不按它们展示问题；把它们塞进诊断矩阵只会让守卫看起来覆盖了、其实没覆盖。
func TestEveryIssueCodeHasNegativeCase(t *testing.T) {
	codes := adIssueCodeConstants(t)
	if len(codes) < 30 {
		t.Fatalf("扫到的 code 常量太少（%d），守卫本身可能写错了", len(codes))
	}
	testRefs := adTestFileText(t)
	missing := []string{}
	for _, name := range SortedKeys(codes) {
		if !strings.Contains(testRefs, name) {
			missing = append(missing, name+"（"+codes[name]+"）")
		}
	}
	if len(missing) > 0 {
		t.Fatalf("以下 issue code 没有任何用例：%s\n规则加了就要写负向用例（断言 code 与 path，不是断言文案）",
			strings.Join(missing, "、"))
	}
}

// adIssueCodeConstants 扫出 internal/domain 里的稳定 issue code 常量（名字 → 值）。
func adIssueCodeConstants(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			decl, ok := n.(*ast.GenDecl)
			if !ok || decl.Tok != token.CONST {
				return true
			}
			for _, spec := range decl.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, id := range vs.Names {
					if !strings.HasPrefix(id.Name, "Code") || i >= len(vs.Values) {
						continue
					}
					lit, ok := vs.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					val, err := strconv.Unquote(lit.Value)
					if err != nil || !adIssueCodeValue(val) {
						continue
					}
					out[id.Name] = val
				}
			}
			return true
		})
	}
	return out
}

// adIssueCodeValue 判一个常量值像不像 issue code：全大写字母、数字与下划线。
func adIssueCodeValue(v string) bool {
	if v == "" {
		return false
	}
	for _, r := range v {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

// adTestFileText 把所有 *_test.go 拼成一份文本，供「有没有被引用」的检查用。
func adTestFileText(t *testing.T) string {
	t.Helper()
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, name := range files {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("读 %s 失败：%v", name, err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	return b.String()
}

// TestIssueCodeMatrix 是负向用例矩阵：17 个结构 code + 阶段闸 code，
// 每条都断言 code 与 path（不是文案）。
//
// 为什么用一张表而不是散在各自用例里：这张表就是「规则清单」。加一条规则时，
// 自守卫（TestEveryIssueCodeHasNegativeCase）会要求它在这里（或别处）被引用，
// 而这里强制带上对象路径——「判出来了但不知道判的是谁」不算覆盖。
func TestIssueCodeMatrix(t *testing.T) {
	structure := func() []DesignIssue {
		// 一份把结构层每个 code 都踩一遍的契约（沿用 brokenDesign，补上时序与 schemaVersion）。
		c := brokenDesign()
		c.SchemaVersion = ADContractSchemaVersion
		c.SystemSequences = []ADSystemSequence{{
			ID: "SSEQ-001", Name: "提交", ScenarioID: "SCN-001",
			Messages: []ADSequenceMessage{{ID: "MSG-001", From: "ACT-001", To: "CMP-001", Kind: "sync",
				Ref: "GET /api/ghost"}},
		}}
		return ValidateADDesignModel(c)
	}()

	stageB := func() []DesignIssue {
		c := cleanDesign()
		c.Subdomains = append(c.Subdomains, ADSubdomain{ID: "SUB-009", Name: "结算", Kind: "supporting"})
		c.PBCs = append(c.PBCs, ADPBC{ID: "PBC-009", Name: "结算", Responsibility: "结算"})
		c.Concepts = append(c.Concepts, ADConcept{ID: "CON-009", Name: "结算周期"})
		c.Subdomains = append(c.Subdomains, ADSubdomain{ID: "SUB-010", Name: "Redis 缓存", DomainID: "DOM-001"})
		return ValidateADDesignStage(ADDesignStageB, c)
	}()

	stageC := func() []DesignIssue {
		c := cleanDesign()
		c.PBCs = append(c.PBCs, ADPBC{ID: "PBC-009", Name: "结算", Responsibility: "结算", ContextID: "CTX-001"})
		c.Aggregates = append(c.Aggregates, ADAggregate{
			ID: "AGG-009", Name: "结算单", Root: "结算单",
			Entities:     []ADAggregateEntity{{ID: "ENT-009", Name: "结算单"}},
			Invariants:   []ADInvariant{{ID: "INV-009", Statement: "结算只能做一次"}},
			StateMachine: []ADStateTransition{{ID: "ST-009", From: "待结算", To: "已结算"}},
		})
		return ValidateADDesignStage(ADDesignStageC, c)
	}()

	stageD := func() []DesignIssue {
		c := cleanDesign()
		c.APIs = append(c.APIs, ADAPI{ID: "API-009", Method: "GET", Path: "/api/settle", Response: "id"})
		c.Tables = append(c.Tables,
			ADTable{ID: "TBL-009", Name: "settle", AggregateID: "AGG-001", PBCID: "PBC-002"},
			ADTable{
				ID: "TBL-010", Name: "acceptance_item", AggregateID: "AGG-001", PBCID: "PBC-001",
				Columns: []ADColumn{
					{ID: "COL-010", Name: "id", Type: "uuid", PrimaryKey: true},
					{ID: "COL-011", Name: "acceptance_id", Type: "uuid"},
				},
			},
		)
		return ValidateADDesignStage(ADDesignStageD, c)
	}()

	stageE := func() []DesignIssue {
		c := cleanDesign()
		c.Requirements = append(c.Requirements, ADRequirement{ID: "REQ-009", Title: "结算"})
		return ValidateADDesignStage(ADDesignStageE, c)
	}()

	cases := []negCase{
		// ---- 结构层 17 个 ----
		{name: "超版本", code: CodeSchemaVersionUnsupported, path: "schemaVersion",
			issues: ValidateADDesignModel(ADContract{SchemaVersion: ADContractSchemaVersion + 1})},
		{name: "缺 ID", code: CodeIDMissing, path: "components[0]", issues: structure},
		{name: "重复 ID", code: CodeIDDuplicate, path: "pbcs[1]",
			issues: ValidateADDesignModel(ADContract{SchemaVersion: 2,
				PBCs: []ADPBC{{ID: "PBC-001"}, {ID: "PBC-001"}}})},
		{name: "ID 格式非法", code: CodeIDMalformed, path: "requirements[0]",
			issues: ValidateADDesignModel(ADContract{Requirements: []ADRequirement{{ID: "req-1"}}})},
		{name: "引用悬空", code: CodeRefTargetMissing, path: "apiSpecs[1].apiId", issues: structure},
		{name: "资源无主", code: CodePBCResourceNoOwner, path: "datastores[0]", issues: structure},
		{name: "接口方向冲突", code: CodeAPIDirectionConflict, path: "apiSpecs[0]", issues: structure},
		{name: "事件无生产者", code: CodeEventNoProducer, path: "eventSpecs[0]", issues: structure},
		{name: "聚合缺根", code: CodeAggregateRootMissing, path: "aggregates[0]", issues: structure},
		{name: "聚合根对不上", code: CodeAggregateRootUnknown, path: "aggregates[1].root", issues: structure},
		{name: "聚合身份重复", code: CodeAggregateIdentityDuplicate, path: "aggregates[1].identity",
			issues: ValidateADDesignModel(ADContract{SchemaVersion: 2, Aggregates: []ADAggregate{
				{ID: "AGG-001", Name: "订单", Root: "订单", PBCID: "PBC-001", Identity: "order"},
				{ID: "AGG-002", Name: "订单副本", Root: "订单副本", PBCID: "PBC-001", Identity: "order"},
			}})},
		{name: "表缺聚合", code: CodeTableAggregateMissing, path: "tables[0]", issues: structure},
		{name: "关系缺端点", code: CodeRelationEndpointMissing, path: "contextMappings[0]", issues: structure},
		{name: "PBC 没职责", code: CodePBCNoResponsibility, path: "pbcs[1]", issues: structure},
		{name: "四色不认识", code: CodeConceptColorUnknown, path: "concepts[1].color", issues: structure},
		{name: "索引列不存在", code: CodeIndexColumnUnknown, path: "tables[0].indexes[0]", issues: structure},
		{name: "时序引用对不上", code: CodeSequenceRefUnknown, path: "systemSequences[0].messages[0].ref", issues: structure},
		{name: "阻止授权的待确认问题", code: CodeOpenQuestionBlocks, path: "openQuestions[0]", issues: structure},

		// ---- 阶段闸 ----
		{name: "未知阶段", code: CodeStageUnknown, path: "stage",
			issues: ValidateADDesignStage("G", cleanDesign())},
		{name: "必产块为空", code: CodeStageRequiredBlockEmpty, path: "pbcs",
			issues: ValidateADDesignStage(ADDesignStageB, ADContract{SchemaVersion: 2,
				Requirements: []ADRequirement{{ID: "REQ-001"}}})},
		{name: "前序块被抹掉", code: CodeStageCarriedBlockMissing, path: "requirements",
			issues: ValidateADDesignStage(ADDesignStageB, ADContract{SchemaVersion: 2,
				Domains:         []ADDomain{{ID: "DOM-001", Name: "园区运维"}},
				Subdomains:      []ADSubdomain{{ID: "SUB-001", Name: "验收", DomainID: "DOM-001"}},
				BoundedContexts: []ADBoundedContext{{ID: "CTX-001", Name: "验收", SubdomainID: "SUB-001"}},
				PBCs:            []ADPBC{{ID: "PBC-001", Name: "验收", Responsibility: "验收", ContextID: "CTX-001"}}})},
		{name: "子域没归属领域", code: CodeSubdomainDomainMissing, path: "subdomains[1]", issues: stageB},
		{name: "PBC 没归属上下文", code: CodePBCContextMissing, path: "pbcs[1]", issues: stageB},
		{name: "孤立概念", code: CodeConceptOrphan, path: "concepts[2]", issues: stageB},
		{name: "阶段 B 概念缺四色语义", code: CodeConceptColorMissing, path: "concepts[2].color", issues: stageB},
		{name: "技术组件当领域", code: CodeDomainTechnicalComponent, path: "subdomains[2].name", issues: stageB},
		{name: "聚合没归属 PBC", code: CodeAggregatePBCMissing, path: "aggregates[1]", issues: stageC},
		{name: "PBC 没有聚合", code: CodePBCAggregateMissing, path: "pbcs[1]", issues: stageC},
		{name: "不变量没规则来源", code: CodeInvariantRuleEmpty, path: "aggregates[1].invariants[0]", issues: stageC},
		{name: "状态迁移没规则来源", code: CodeStateTransitionRuleEmpty, path: "aggregates[1].stateMachine[0]", issues: stageC},
		{name: "接口没方向", code: CodeAPIDirectionMissing, path: "apis[1].direction", issues: stageD},
		{name: "表与聚合不同域", code: CodeTablePBCMismatch, path: "tables[1]", issues: stageD},
		{name: "同 PBC 关联表缺外键与基数", code: CodeTableFKMissing, path: "tables[2].constraints", issues: stageD},
		{name: "需求没覆盖", code: CodeRequirementUncovered, path: "requirements[1]", issues: stageE},

		// ---- 编辑补丁（Gitee #IL48ZS P8） ----
		// 块名写错等于什么都没改：必须当场判出、带回错误的块名路径。
		{name: "补丁块名不认识", code: CodePatchBlockUnknown, path: "structure.pbcx",
			issues: func() []DesignIssue {
				_, issues := MergeADStructure(cleanDesign(), []byte(`{"pbcx":[]}`))
				return issues
			}()},
		// 块名对、形状错：反序列化失败会被静默跳过，接口就回 201 说保存成功了。
		{name: "补丁块形状对不上", code: CodePatchShapeInvalid, path: "structure.pbcs",
			issues: func() []DesignIssue {
				_, issues := MergeADStructure(cleanDesign(), []byte(`{"pbcs":["PBC-001"]}`))
				return issues
			}()},
		// patch 想改确认盖章：忽略并说清，不能让它悄悄改掉确认状态。
		{name: "补丁改确认盖章", code: CodePatchStampIgnored, path: "structure.pbcs[0].decisionStatus",
			issues: func() []DesignIssue {
				_, issues := MergeADStructure(cleanDesign(),
					[]byte(`{"pbcs":[{"id":"PBC-001","decisionStatus":"open"}]}`))
				return issues
			}()},
	}
	assertNegativeCases(t, cases)
}
