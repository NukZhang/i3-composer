package domain

import (
	"slices"
	"strings"
	"testing"
)

func TestServiceSpecClarifiesMissingBusinessDecisions(t *testing.T) {
	spec := ServiceSpec{Entity: "访客通行申请",
		Fields:    []SpecField{{Name: "kind", Label: "通行类型", Kind: "enum"}},
		Scenarios: []SpecScenario{{ID: "AC-01", Title: "登记", Given: "已有访客", When: "提交申请", Action: "register"}},
	}
	questions, err := spec.Questions()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"fields.0.required", "fields.0.values", "scenarios.0.then", "scenarios.0.expectedStatus"} {
		if !slices.ContainsFunc(questions, func(q SpecQuestion) bool { return q.Key == key }) {
			t.Errorf("没有问 %s：%+v", key, questions)
		}
	}
}

func TestServiceSpecValidatesStableScenarioIDs(t *testing.T) {
	spec := ServiceSpec{Scenarios: []SpecScenario{{ID: "AC-01"}, {ID: "AC-01"}}}
	if _, err := spec.Questions(); err == nil {
		t.Fatal("重复的场景编号必须被拒绝")
	}
	if got := SpecTestName("AC-01"); got != "TestAC01" {
		t.Fatal(got)
	}
}

func TestSpecDocumentBindsExecutableCaseInput(t *testing.T) {
	spec := ServiceSpec{Entity: "访客", Fields: []SpecField{{Name: "kind", Kind: "text"}},
		Scenarios: []SpecScenario{{ID: "AC-01", Title: "登记一位访客", Given: "待登记", When: "登记", Then: "返回编号",
			Action: "register", Input: map[string]string{"kind": "访客"}, ExpectedStatus: 201}},
	}
	a, err := PrepareSpecDelivery(SpecDelivery{Spec: spec}, "访客登记", nil)
	if err != nil {
		t.Fatal(err)
	}
	spec.Scenarios[0].Input["kind"] = "承包商"
	b, err := PrepareSpecDelivery(SpecDelivery{Spec: spec}, "访客登记", nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.SpecSHA == b.SpecSHA || !strings.Contains(b.Docs.Spec, "承包商") || !strings.Contains(b.Docs.Spec, "201") {
		t.Fatalf("可执行输入应反映在规格正文和摘要中：%s", b.Docs.Spec)
	}
}

func TestServiceSpecClarifiesConflictingExample(t *testing.T) {
	required := true
	spec := ServiceSpec{Entity: "访客", Fields: []SpecField{
		{Name: "kind", Label: "通行类型", Kind: "enum", Required: &required, Values: []string{"访客"}},
	}, Scenarios: []SpecScenario{
		{ID: "AC-01", Title: "登记", Given: "来访", When: "登记", Then: "创建记录", Action: "register",
			Input: map[string]string{"kind": "未知"}, ExpectedStatus: 201},
	}}
	questions, err := spec.Questions()
	if err != nil || !slices.ContainsFunc(questions, func(q SpecQuestion) bool { return q.Key == "scenarios.0.input" }) {
		t.Fatalf("成功登记样例与规则冲突时应要求澄清：%+v %v", questions, err)
	}
}

func completeTestSpec() ServiceSpec {
	required, existing, missing := true, true, false
	return ServiceSpec{
		Entity: "访客通行申请",
		Fields: []SpecField{
			{Name: "name", Label: "访客姓名", Kind: "text", Required: &required},
		},
		Scenarios: []SpecScenario{
			{ID: "AC-01", Title: "登记成功", Given: "姓名已填", When: "登记", Then: "返回编号", Action: "register", Input: map[string]string{"name": "张三"}, ExpectedStatus: 201},
			{ID: "AC-02", Title: "缺姓名拒绝", Given: "姓名未填", When: "登记", Then: "返回错误", Action: "register", ExpectedStatus: 400},
			{ID: "AC-03", Title: "按编号查到", Given: "已登记", When: "按编号查询", Then: "返回记录", Action: "lookup", LookupExisting: &existing, Input: map[string]string{"name": "张三"}, ExpectedStatus: 200},
			{ID: "AC-04", Title: "查无记录", Given: "未登记", When: "按编号查询", Then: "返回 404", Action: "lookup", LookupExisting: &missing, ExpectedStatus: 404},
		},
	}
}

func TestPrepareSpecDeliverySupportsExpandedStorageOptions(t *testing.T) {
	spec := completeTestSpec()

	// 默认空 Storage 保持向后兼容为 file。
	defaultState, err := PrepareSpecDelivery(SpecDelivery{Spec: spec}, "访客登记", nil)
	if err != nil {
		t.Fatal(err)
	}
	if defaultState.Storage != SpecFileStorage || defaultState.Stage != SpecReview {
		t.Fatalf("空存储应默认回退 file 并进入待审：storage=%q stage=%q reason=%q", defaultState.Storage, defaultState.Stage, defaultState.Reason)
	}

	supported := []string{
		SpecFileStorage,
		SpecDaprStorage,
		SpecMySQLStorage,
		SpecPostgresStorage,
		SpecRedisStorage,
		SpecSQLiteStorage,
	}
	for _, storage := range supported {
		if !IsSupportedSpecStorage(storage) {
			t.Fatalf("IsSupportedSpecStorage(%q) 应返回 true", storage)
		}
		for _, stack := range []string{"", SpecGoExecutor, SpecTypeScriptExecutor} {
			got, err := PrepareSpecDelivery(SpecDelivery{Spec: spec, Storage: storage, Stack: stack}, "访客登记", nil)
			if err != nil {
				t.Fatalf("storage=%q stack=%q 返回错误: %v", storage, stack, err)
			}
			if got.Stage != SpecReview || got.Storage != storage || got.PlanSHA == "" {
				t.Fatalf("storage=%q stack=%q 应进入待审，实际 stage=%q storage=%q reason=%q", storage, stack, got.Stage, got.Storage, got.Reason)
			}
			if storage != SpecFileStorage && !strings.Contains(got.Docs.Plan, "Dapr State Store") {
				t.Fatalf("storage=%q stack=%q 技术方案应声明 Dapr State Store：%s", storage, stack, got.Docs.Plan)
			}
		}
	}

	for _, unsupported := range []string{"oracle", "mongodb", "unknown"} {
		if IsSupportedSpecStorage(unsupported) {
			t.Fatalf("IsSupportedSpecStorage(%q) 应返回 false", unsupported)
		}
		got, err := PrepareSpecDelivery(SpecDelivery{Spec: spec, Storage: unsupported}, "访客登记", nil)
		if err != nil {
			t.Fatalf("不支持存储 %q 不应返回系统错误: %v", unsupported, err)
		}
		if got.Stage != SpecReturned || got.Reason == "" {
			t.Fatalf("不支持存储 %q 应退回方案：stage=%q reason=%q", unsupported, got.Stage, got.Reason)
		}
	}
}
