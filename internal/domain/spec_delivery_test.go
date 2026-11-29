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
