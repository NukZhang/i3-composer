package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

// 代码生成的契约闸与追溯链（Gitee #IL2RJB）。
//
// 这一组盯三件事：
//   - 契约不合格时逐条点名，且每条都带「为什么不能生成」；
//   - 跨单元依赖指向未登记单元时拒绝，读不到登记时只提示不拦（缺证据不判绿）；
//   - 追溯链记的是契约所在那一版 AD 与确认人，不塞进 DF（那会让引用闭合闸误判）。

func codegenContract() ADContract {
	return ADContract{
		Confirmed: true, ConfirmedBy: "PO", ConfirmedAt: "12-16 10:00", ExtractedFrom: "1.0.4",
		APIs: []ADAPI{{
			Method: "POST", Path: "/api/fees/generate", Request: "account", Response: "id",
			Errors: []ADApiError{{Code: "409", Meaning: "幂等冲突"}},
		}},
		Events:   []ADEvent{{Topic: "fee.bill.created", Direction: "pub", Payload: "id, amount"}},
		Entities: []ADEntity{{Name: "账单", Fields: []ADField{{Name: "id", Type: "bigint"}}}},
		Dependencies: []ADDependency{
			{Unit: "notice", Kind: ADDepEvent, Ref: "notice.sent"},
		},
	}
}

func TestValidateADContractForCodegenAcceptsCompleteContract(t *testing.T) {
	c := NormalizeADContract(codegenContract())
	if issues := ValidateADContractForCodegen("fee", c, map[string]bool{"notice": true}, true); len(issues) != 0 {
		t.Fatalf("完整的契约不该有任何结论：%+v", issues)
	}
}

func TestValidateADContractForCodegenNamesEachProblem(t *testing.T) {
	c := ADContract{
		APIs: []ADAPI{
			// 错误码在同一接口里重复。
			{Method: "POST", Path: "/api/fees", Request: "account", Response: "id",
				Errors: []ADApiError{{Code: "409", Meaning: "幂等冲突"}, {Code: "409", Meaning: "幂等冲突"}}},
			// 入参出参都没写：生成不出 DTO。
			{Method: "GET", Path: "/api/fees/list"},
			// 路径非法：确认阶段就该拦，生成阶段也一样。
			{Method: "GET", Path: "api/fees/stats", Response: "n"},
		},
		// 事件没写方向。
		Events: []ADEvent{{Topic: "fee.bill.created"}},
		// 实体有名字没字段。
		Entities: []ADEntity{{Name: "账单"}},
		// 依赖指向未登记单元。
		Dependencies: []ADDependency{{Unit: "ghost", Kind: ADDepAPI, Ref: "GET /api/ghost"}},
	}
	issues := ValidateADContractForCodegen("fee", NormalizeADContract(c), map[string]bool{"notice": true}, true)
	blocking := CodegenBlockingADIssues(issues)
	want := []string{
		"错误码 409 重复出现",
		"入参与出参都没写",
		"必须以 / 开头",
		"事件 fee.bill.created 没写方向",
		"实体 账单 没有字段",
		"单元登记里没有这个单元",
	}
	for _, w := range want {
		found := false
		for _, i := range blocking {
			if strings.Contains(i.Text, w) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("应点名 %q，实际：%+v", w, blocking)
		}
	}
	// 逐条点名：每一条都是阻断，且带位置。
	for _, i := range blocking {
		if !i.Block || i.Where == "" {
			t.Errorf("生成闸的结论必须阻断且写清位置：%+v", i)
		}
	}
}

func TestValidateADContractForCodegenRejectsConflictingErrorMeanings(t *testing.T) {
	c := ADContract{
		APIs: []ADAPI{
			{Method: "GET", Path: "/api/fees", Response: "id", Errors: []ADApiError{{Code: "404", Meaning: "不存在"}}},
			{Method: "POST", Path: "/api/fees", Response: "id", Errors: []ADApiError{{Code: "404", Meaning: "已删除"}}},
		},
		Entities: []ADEntity{{Name: "账单", Fields: []ADField{{Name: "id"}}}},
	}
	blocking := CodegenBlockingADIssues(ValidateADContractForCodegen("fee", c, nil, true))
	if len(blocking) == 0 || !strings.Contains(blocking[0].Text, "含义不一致") {
		t.Fatalf("同一个错误码两套含义必须拦下：%+v", blocking)
	}
}

func TestValidateADContractForCodegenUnknownRegistryOnlyWarns(t *testing.T) {
	c := NormalizeADContract(codegenContract())
	issues := ValidateADContractForCodegen("fee", c, nil, false)
	if len(CodegenBlockingADIssues(issues)) != 0 {
		t.Fatalf("读不到登记时不能把「判不了」当成违规：%+v", issues)
	}
	if len(issues) == 0 || !strings.Contains(issues[0].Text, "判不了") {
		t.Fatalf("应留下一条「判不了」的提示：%+v", issues)
	}
}

func TestContractRefChainsCodeToContractAndAD(t *testing.T) {
	c := NormalizeADContract(codegenContract())
	ref := ContractRefOf("fee", &c, "1.0.4")
	if ref == nil || ref.V != "1.0.4" || ref.By != "PO" || ref.T != AD {
		t.Fatalf("追溯引用应指向契约所在那一版 AD 与确认人：%+v", ref)
	}
	chain := ref.Chain()
	for _, want := range []string{"1.0.4", "PO", "12-16 10:00"} {
		if !strings.Contains(chain, want) {
			t.Fatalf("追溯链应含 %q：%s", want, chain)
		}
	}
	// 契约没写来源版本时用调用方手上的当前 AD 版本兜底，而不是编一个。
	noOrigin := NormalizeADContract(codegenContract())
	noOrigin.ExtractedFrom = ""
	if got := ContractRefOf("fee", &noOrigin, "1.0.7"); got == nil || got.V != "1.0.7" {
		t.Fatalf("缺 ExtractedFrom 时应回落到当前 AD 版本：%+v", got)
	}
	if ContractRefOf("fee", nil, "1.0.7") != nil {
		t.Fatal("没有契约就没有追溯引用")
	}
	// 追溯引用不进 DF：引用闭合闸要求每个 Ref 都在制品树里。
	refs := DeriveRefs(Code, func(Artifact) string { return "1.0.1" })
	for _, r := range refs {
		if r.T == AD {
			t.Fatalf("代码的 DF 里不该出现 AD：%+v", refs)
		}
	}
}

// 老版本重放不变：没有 contract 字段的旧载荷解出来是 nil，
// 有新字段的版本写回去也只是多一个可省略字段，哈希链上游存的字节不动。
func TestContractRefKeepsOldVersionReplayCompatible(t *testing.T) {
	old := []byte(`{"t":"code","v":"1.0.1","at":"11-20 17:20","by":"x-fe","source":"生成","df":[{"t":"at","v":"1.0.1"}],"st":"accepted"}`)
	var v Version
	if err := json.Unmarshal(old, &v); err != nil {
		t.Fatal(err)
	}
	if v.Contract != nil {
		t.Fatalf("老版本没有 contract 字段，解出来必须是 nil：%+v", v.Contract)
	}
	// 没有契约引用的版本重新编码时不写这个字段：老账本的形状保持原样。
	b, err := json.Marshal(Version{T: Code, V: "1.0.1", At: "11-20 17:20", By: "x-fe", Source: "生成", St: StAccepted,
		DF: []Ref{{T: AT, V: "1.0.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "contract") {
		t.Fatalf("没有契约时不该写出 contract 字段：%s", b)
	}
	// 有契约时才写，且只写引用，不把整份契约（可能很大）塞进代码版本。
	withRef, err := json.Marshal(Version{T: Code, V: "1.0.2", Contract: &ContractRef{T: AD, V: "1.0.4", By: "PO"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(withRef), `"contract":{"t":"ad","v":"1.0.4"`) {
		t.Fatalf("契约引用要落成一条精简引用：%s", withRef)
	}
}

// 生成闸必须把统一入口的结论原样带出来（PR !232 复核缺陷一）。
//
// 一条「阻止授权」的待确认问题 severity 是 confirm（确认这一步只提示），但它拦
// codegen 闸。旧签名把 Block 翻成「severity==block」，于是在真正的生成路径上
// 它变成 Block=false，被 pipeline 的 CodegenBlockingADIssues 过滤掉——
// 「没有答案前不能授权构建」这句话又没人守了。
func TestCodegenGateKeepsAuthorizeBlockingOpenQuestion(t *testing.T) {
	c := NormalizeADContract(codegenContract())
	c.OpenQuestions = []ADOpenQuestion{{ID: "OQ-001", Question: "退费由谁审批？", BlocksAuthorization: true}}

	registered := map[string]bool{"notice": true}
	direct := GateBlockingIssues(ADGateCodegen, ValidateADDesignForGate(ADGateCodegen, "fee", c, registered, true))
	viaLegacy := CodegenBlockingADIssues(ValidateADContractForCodegen("fee", c, registered, true))
	if len(direct) != 1 || len(viaLegacy) != 1 {
		t.Fatalf("两个入口的阻断条数必须一致（各 1 条），实际 %d / %d：direct=%+v viaLegacy=%+v",
			len(direct), len(viaLegacy), direct, viaLegacy)
	}
	if !strings.Contains(viaLegacy[0].Text, "阻止授权") || !strings.Contains(viaLegacy[0].Where, CodeOpenQuestionBlocks) {
		t.Fatalf("旧签名要带出阻断原因与稳定 code：%+v", viaLegacy[0])
	}
	// severity 仍是 confirm：没被改写成 block。
	var severity string
	for _, i := range ValidateADDesignForGate(ADGateCodegen, "fee", c, registered, true) {
		if i.Code == CodeOpenQuestionBlocks {
			severity = i.Severity
		}
	}
	if severity != ADSeverityConfirm {
		t.Fatalf("severity 必须保持 confirm：%q", severity)
	}

	// 反向：不标阻止授权时不拦，旧签名也不该凭空造一条阻断。
	ok := NormalizeADContract(codegenContract())
	ok.OpenQuestions = []ADOpenQuestion{{ID: "OQ-001", Question: "退费由谁审批？"}}
	if got := CodegenBlockingADIssues(ValidateADContractForCodegen("fee", ok, registered, true)); len(got) != 0 {
		t.Fatalf("没标阻止授权时不应拦生成：%+v", got)
	}
}

// 非阻断项必须保留 Block=false：旧签名返回表白纸黑字写着「读不到登记只提示」。
func TestCodegenGateKeepsWarnItemsUnblocked(t *testing.T) {
	c := NormalizeADContract(codegenContract())
	issues := ValidateADContractForCodegen("fee", c, nil, false)
	blocking := CodegenBlockingADIssues(issues)
	if len(blocking) != 0 {
		t.Fatalf("读不到登记只提示，不拦：%+v", blocking)
	}
	found := false
	for _, i := range issues {
		if strings.Contains(i.Where, CodeDependencyRegistryUnknown) {
			found = true
			if i.Block {
				t.Fatalf("「判不了」不能标成阻断：%+v", i)
			}
		}
	}
	if !found {
		t.Fatalf("应给出 DEPENDENCY_REGISTRY_UNKNOWN：%+v", issues)
	}
}

func TestContractRefCloneDeepCopiesAllFields(t *testing.T) {
	var nilRef *ContractRef
	if nilRef.Clone() != nil {
		t.Fatal("nil ContractRef.Clone() 应返回 nil")
	}
	orig := &ContractRef{
		T:       AD,
		V:       "1.0.4",
		Unit:    "pbc-demo",
		By:      "PA",
		At:      "01-01 07:31",
		GrantID: "ADG-pbc-demo-2",
		Digest:  "sha256:ff551398",
		Scope:   []string{"api", "event"},
		Legacy:  true,
	}
	cp := orig.Clone()
	if cp == orig {
		t.Fatal("Clone 应返回新指针")
	}
	if cp.T != orig.T || cp.V != orig.V || cp.Unit != orig.Unit || cp.By != orig.By || cp.At != orig.At ||
		cp.GrantID != orig.GrantID || cp.Digest != orig.Digest || cp.Legacy != orig.Legacy ||
		len(cp.Scope) != 2 || cp.Scope[0] != "api" || cp.Scope[1] != "event" {
		t.Fatalf("Clone 字段不一致：got=%+v want=%+v", cp, orig)
	}
	cp.Scope[0] = "mutated"
	if orig.Scope[0] != "api" {
		t.Fatalf("修改克隆 Scope 不应影响原对象：%v", orig.Scope)
	}
}
