package domain

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// 输出字段契约的自守卫（Gitee #IL48ZS 模型 CLI / T3 提示修复）。
//
// 盯住三件事：
//   - 集中定义的契约字段集合 == 实际结构体的 json tag 字段集合（含 ADMeta），
//     多一个、少一个或写错字段名都失败；
//   - 每阶段提示词里出现的块字段集合 == 该阶段允许块结构体的字段集合；
//   - 定点修正请求按 issue code / 路径附上相关字段契约，且只附带本阶段允许块。

type adContractSection struct {
	name   string
	fields []string
}

func parseADContractSections(t *testing.T, text string) ([]adContractSection, []adContractSection, []adContractSection) {
	t.Helper()
	start := strings.Index(text, "【输出字段契约开始】")
	end := strings.Index(text, "【输出字段契约结束】")
	if start < 0 || end <= start {
		t.Fatalf("提示缺少输出字段契约标记：%s", text)
	}
	body := text[start:end]
	var metaSecs, blockSecs, nestedSecs []adContractSection
	var cur *adContractSection
	flush := func() {
		if cur == nil {
			return
		}
		switch {
		case cur.name == "meta":
			metaSecs = append(metaSecs, *cur)
		case strings.HasPrefix(cur.name, "block:"):
			blockSecs = append(blockSecs, *cur)
		case strings.HasPrefix(cur.name, "object:"):
			nestedSecs = append(nestedSecs, *cur)
		}
	}
	for _, line := range strings.Split(body, "\n") {
		switch {
		case strings.HasPrefix(line, "通用元数据"):
			flush()
			cur = &adContractSection{name: "meta"}
		case strings.HasPrefix(line, "块 `"):
			flush()
			name := strings.SplitN(strings.TrimPrefix(line, "块 `"), "`", 2)[0]
			cur = &adContractSection{name: "block:" + name}
		case strings.HasPrefix(line, "嵌套对象 `"):
			flush()
			name := strings.SplitN(strings.TrimPrefix(line, "嵌套对象 `"), "`", 2)[0]
			cur = &adContractSection{name: "object:" + name}
		case strings.HasPrefix(line, "- `"):
			if cur == nil {
				t.Fatalf("字段行不在任何契约小节内：%q", line)
			}
			name := strings.SplitN(strings.TrimPrefix(line, "- `"), "`", 2)[0]
			cur.fields = append(cur.fields, name)
		}
	}
	flush()
	return metaSecs, blockSecs, nestedSecs
}

func fieldSetEqual(got, want []string) (missing, extra []string) {
	wantSet := map[string]bool{}
	for _, w := range want {
		wantSet[w] = true
	}
	gotSet := map[string]bool{}
	for _, g := range got {
		if !wantSet[g] {
			extra = append(extra, g)
		}
		gotSet[g] = true
	}
	for _, w := range want {
		if !gotSet[w] {
			missing = append(missing, w)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	return missing, extra
}

func docFieldNames(doc adContractObjectDoc) []string {
	out := make([]string, 0, len(doc.Fields))
	for _, f := range doc.Fields {
		out = append(out, f.Name)
	}
	return out
}

func metaFieldNames() []string {
	return docFieldNames(adContractObjects["meta"])
}

func TestADContractObjectDocsMatchStructJSONTags(t *testing.T) {
	for key, doc := range adContractObjects {
		typ := reflect.TypeOf(doc.Sample)
		if typ == nil || typ.Kind() != reflect.Struct {
			t.Fatalf("契约对象 %s 的 Sample 不是结构体", key)
		}
		if doc.GoName != typ.Name() {
			t.Fatalf("契约对象 %s 的 GoName=%q，实际类型 %q", key, doc.GoName, typ.Name())
		}
		want := adJSONFields(t, typ)
		got := docFieldNames(doc)
		if doc.Meta {
			got = append(got, metaFieldNames()...)
		}
		missing, extra := fieldSetEqual(got, want)
		if len(missing) > 0 || len(extra) > 0 {
			t.Fatalf("契约对象 %s 字段集合与 %s 的 json tag 不一致：缺 %v，多 %v", key, doc.GoName, missing, extra)
		}
		// 嵌套关系必须指向已登记对象，且字段必须存在。
		fieldSet := map[string]bool{}
		for _, name := range docFieldNames(doc) {
			fieldSet[name] = true
		}
		for _, ch := range doc.Children {
			if !fieldSet[ch.Field] {
				t.Fatalf("契约对象 %s 的嵌套字段 %q 不在自身字段里", key, ch.Field)
			}
			if _, ok := adContractObjects[ch.Object]; !ok {
				t.Fatalf("契约对象 %s 的子对象 %q 没有登记", key, ch.Object)
			}
		}
	}
	for block, bd := range adContractBlocks {
		if _, ok := adContractObjects[bd.Object]; !ok {
			t.Fatalf("块 %s 引用了未登记对象 %s", block, bd.Object)
		}
	}
}

func TestADStagePromptsListExactFieldsOfAllowedBlocks(t *testing.T) {
	contractType := reflect.TypeOf(ADContract{})
	blockTypes := map[string]reflect.Type{}
	for i := 0; i < contractType.NumField(); i++ {
		f := contractType.Field(i)
		tag := strings.Split(f.Tag.Get("json"), ",")[0]
		if tag == "" || f.Type.Kind() != reflect.Slice {
			continue
		}
		blockTypes[tag] = f.Type.Elem()
	}
	objectsByGoName := map[string]string{}
	for key, doc := range adContractObjects {
		objectsByGoName[doc.GoName] = key
	}
	for _, stage := range []string{"B", "C", "D", "E", "F"} {
		t.Run(stage, func(t *testing.T) {
			_, user, ok := ADDesignPrompt(ADStageInput{Stage: stage, Base: ADContract{SchemaVersion: 2}})
			if !ok {
				t.Fatalf("阶段 %s 应生成提示", stage)
			}
			metaSecs, blockSecs, nestedSecs := parseADContractSections(t, user)
			if len(metaSecs) != 1 {
				t.Fatalf("阶段 %s 应有一个通用元数据小节，实际 %d", stage, len(metaSecs))
			}
			metaWant := adJSONFields(t, reflect.TypeOf(ADMeta{}))
			if missing, extra := fieldSetEqual(metaSecs[0].fields, metaWant); len(missing) > 0 || len(extra) > 0 {
				t.Fatalf("阶段 %s 通用元数据字段不一致：缺 %v，多 %v", stage, missing, extra)
			}

			allowed := ADDesignStageAllowedBlocks(stage)
			wantBlocks := map[string]bool{}
			for _, b := range allowed {
				wantBlocks[b] = true
			}
			gotBlocks := map[string]adContractSection{}
			for _, sec := range blockSecs {
				name := strings.TrimPrefix(sec.name, "block:")
				gotBlocks[name] = sec
				if !wantBlocks[name] {
					t.Fatalf("阶段 %s 提示里出现不在允许块里的块 %q", stage, name)
				}
			}
			for _, block := range allowed {
				sec, ok := gotBlocks[block]
				if !ok {
					t.Fatalf("阶段 %s 提示缺少允许块 %s 的字段契约", stage, block)
				}
				bd, ok := adContractBlocks[block]
				if !ok {
					t.Fatalf("块 %s 没有字段契约定义", block)
				}
				doc := adContractObjects[bd.Object]
				elemType, ok := blockTypes[block]
				if !ok {
					t.Fatalf("ADContract 没有块 %s", block)
				}
				if elemType != reflect.TypeOf(doc.Sample) {
					t.Fatalf("块 %s 的契约类型 %T 与 ADContract.%s 元素类型 %s 不一致", block, doc.Sample, block, elemType)
				}
				want := adJSONFields(t, elemType)
				got := append([]string(nil), sec.fields...)
				if doc.Meta {
					got = append(got, metaFieldNames()...)
				}
				missing, extra := fieldSetEqual(got, want)
				if len(missing) > 0 || len(extra) > 0 {
					t.Fatalf("阶段 %s 块 %s 提示字段 != 结构体字段：缺 %v，多 %v", stage, block, missing, extra)
				}
			}

			// 嵌套对象字段集合同样要精确，且可达的子对象都要出现在提示里。
			gotNested := map[string]adContractSection{}
			for _, sec := range nestedSecs {
				name := strings.TrimPrefix(sec.name, "object:")
				gotNested[name] = sec
			}
			reachable := map[string]bool{"ADSourceLoc": true}
			var walk func(key string)
			walk = func(key string) {
				doc := adContractObjects[key]
				for _, ch := range doc.Children {
					child := adContractObjects[ch.Object]
					if reachable[child.GoName] {
						continue
					}
					reachable[child.GoName] = true
					walk(ch.Object)
				}
			}
			for _, block := range allowed {
				walk(adContractBlocks[block].Object)
			}
			for goName := range reachable {
				key, ok := objectsByGoName[goName]
				if !ok {
					t.Fatalf("嵌套对象 %s 没有登记", goName)
				}
				doc := adContractObjects[key]
				sec, ok := gotNested[goName]
				if !ok {
					t.Fatalf("阶段 %s 提示缺少嵌套对象 %s 的字段契约", stage, goName)
				}
				want := adJSONFields(t, reflect.TypeOf(doc.Sample))
				got := append([]string(nil), sec.fields...)
				if doc.Meta {
					got = append(got, metaFieldNames()...)
				}
				missing, extra := fieldSetEqual(got, want)
				if len(missing) > 0 || len(extra) > 0 {
					t.Fatalf("阶段 %s 嵌套对象 %s 提示字段 != 结构体字段：缺 %v，多 %v", stage, goName, missing, extra)
				}
			}
		})
	}
}

func contractFieldsText(req ADStageCorrectionRequest, block string) string {
	for _, c := range req.FieldContracts {
		if c.Block == block {
			var b strings.Builder
			for _, f := range c.Fields {
				b.WriteString(f)
				b.WriteString("\n")
			}
			for _, n := range c.Nested {
				b.WriteString(n)
				b.WriteString("\n")
			}
			return b.String()
		}
	}
	return ""
}

func TestADStageCorrectionRequestCarriesRelevantFieldContracts(t *testing.T) {
	baseJSON := ADContract{
		SchemaVersion: 2,
		PBCs:          []ADPBC{{ID: "PBC-001", Name: "验收"}},
	}
	cases := []struct {
		name   string
		stage  string
		issue  DesignIssue
		blocks []string
		wants  map[string][]string
	}{
		{
			name:   "PBC 缺上下文",
			stage:  "B",
			issue:  DesignIssue{Code: CodePBCContextMissing, Path: "pbcs[0]", Severity: ADSeverityBlock, Refs: []string{"PBC-001"}},
			blocks: []string{"pbcs", "boundedContexts"},
			wants: map[string][]string{
				"pbcs":            {"`contextId`", "`responsibility`", "boundedContextId"},
				"boundedContexts": {"`id`", "`subdomainId`"},
			},
		},
		{
			name:   "概念关系缺端点",
			stage:  "B",
			issue:  DesignIssue{Code: CodeRelationEndpointMissing, Path: "conceptRelations[0]", Severity: ADSeverityBlock},
			blocks: []string{"conceptRelations"},
			wants:  map[string][]string{"conceptRelations": {"`fromConceptId`", "`toConceptId`"}},
		},
		{
			name:   "上下文映射缺端点",
			stage:  "B",
			issue:  DesignIssue{Code: CodeRelationEndpointMissing, Path: "contextMappings[1]", Severity: ADSeverityBlock},
			blocks: []string{"contextMappings"},
			wants:  map[string][]string{"contextMappings": {"`fromContextId`", "`toContextId`"}},
		},
		{
			name:   "时序消息缺端点",
			stage:  "D",
			issue:  DesignIssue{Code: CodeRelationEndpointMissing, Path: "systemSequences[0].messages[1]", Severity: ADSeverityBlock},
			blocks: []string{"systemSequences"},
			wants:  map[string][]string{"systemSequences": {"`messages`", "messages[] `from`", "messages[] `to`"}},
		},
		{
			name:   "概念四色枚举非法",
			stage:  "B",
			issue:  DesignIssue{Code: CodeConceptColorUnknown, Path: "concepts[0].color", Severity: ADSeverityWarn},
			blocks: []string{"concepts"},
			wants:  map[string][]string{"concepts": {"`color`", "moment_interval"}},
		},
		{
			name:   "聚合缺 PBC 与根",
			stage:  "C",
			issue:  DesignIssue{Code: CodeAggregatePBCMissing, Path: "aggregates[0]", Severity: ADSeverityBlock},
			blocks: []string{"aggregates"},
			wants:  map[string][]string{"aggregates": {"`pbcId`", "`root`", "commands[] `ruleIds`", "stateMachine[] `ruleId`", "entities[] `fields`"}},
		},
		{
			name:   "接口缺方向",
			stage:  "D",
			issue:  DesignIssue{Code: CodeAPIDirectionMissing, Path: "apis[0].direction", Severity: ADSeverityBlock},
			blocks: []string{"apis"},
			wants:  map[string][]string{"apis": {"`direction`", "north_south", "east_west"}},
		},
		{
			name:   "表与聚合不同域",
			stage:  "D",
			issue:  DesignIssue{Code: CodeTablePBCMismatch, Path: "tables[0]", Severity: ADSeverityBlock},
			blocks: []string{"tables"},
			wants:  map[string][]string{"tables": {"`aggregateId`", "`pbcId`", "columns[] `primaryKey`"}},
		},
		{
			name:   "追溯缺端点",
			stage:  "E",
			issue:  DesignIssue{Code: CodeRelationEndpointMissing, Path: "traceLinks[0]", Severity: ADSeverityBlock},
			blocks: []string{"traceLinks"},
			wants:  map[string][]string{"traceLinks": {"`fromId`", "`toId`", "`fromType`", "`toType`"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := BuildADStageCorrectionRequest("run-1", tc.stage, 1, baseJSON, []DesignIssue{tc.issue})
			if len(req.FieldContracts) == 0 {
				t.Fatal("修正请求必须附带相关字段契约")
			}
			allowed := map[string]bool{}
			for _, b := range ADDesignStageAllowedBlocks(tc.stage) {
				allowed[b] = true
			}
			for _, c := range req.FieldContracts {
				if !allowed[c.Block] {
					t.Fatalf("修正请求附带了非本阶段允许块 %s 的契约", c.Block)
				}
			}
			for _, block := range tc.blocks {
				text := contractFieldsText(req, block)
				if text == "" {
					t.Fatalf("修正请求缺少块 %s 的字段契约：%+v", block, req.FieldContracts)
				}
				for _, want := range tc.wants[block] {
					if !strings.Contains(text, want) {
						t.Fatalf("块 %s 契约缺少 %q：\n%s", block, want, text)
					}
				}
			}
			// 提示词本身也要能看到本轮相关字段契约文本。
			_, user, ok := ADDesignPrompt(ADStageInput{
				Run: ADDesignRun{RunID: "run-1"}, Stage: tc.stage, Attempt: 1,
				Base: baseJSON, Issues: []DesignIssue{tc.issue},
			})
			if !ok || !strings.Contains(user, "相关字段契约") {
				t.Fatalf("修正轮提示应包含相关字段契约段落：%s", user)
			}
		})
	}
}
