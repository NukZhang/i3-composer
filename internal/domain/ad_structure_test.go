package domain

import (
	"strings"
	"testing"
)

// AD 结构化契约（Gitee #IL2RJA）。
//
// 这一组盯四件事：
//   - 抽取只是预填，任何情况下 Confirmed 都不能被抽成 true；
//   - 校验把「不能当契约」的问题判成阻断，把「写得不完整」判成提示；
//   - 以谁为准只有一个口径：已确认且无阻断 → 结构，否则 → Markdown 并写清原因；
//   - 结构化依赖在蓝图上对不上时给明确警告，而不是静默放过。

const adStructureSample = "# 收费缴费 · 技术设计\n\n" +
	"## 1. 组件\n\n" +
	"| 名称 | 类型 | 职责 | 端口 |\n" +
	"|---|---|---|---|\n" +
	"| 收费服务 | 服务 | 生成与查询账单 | 8080 |\n" +
	"| 收费前端 | 页面 | 业主人机界面 | |\n\n" +
	"## 2. 接口\n\n" +
	"| 方法 | 路径 | 说明 | 入参 | 出参 | 错误码 |\n" +
	"|---|---|---|---|---|---|\n" +
	"| GET | `/api/fees` | 列表 | account | id, amount | — |\n" +
	"| POST | `/api/fees/generate` | 批量生成 | account | id | 409 幂等冲突、404 户号不存在 |\n\n" +
	"## 3. 事件\n\n" +
	"| 主题 | 方向 | 载荷 |\n" +
	"|---|---|---|\n" +
	"| `fee.bill.created` | pub | id, amount |\n" +
	"| `fee.payment.done` | sub | id |\n\n" +
	"## 4. 数据模型\n\n" +
	"| 实体 | 字段 | 关系 |\n" +
	"|---|---|---|\n" +
	"| 账单 | id:bigint、amount:decimal* | 户号:1:n |\n" +
	"| 户号 | account:string* | 账单:1:n |\n\n" +
	"## 5. 依赖\n\n" +
	"- 依赖 `billing`：`GET /api/bills`\n" +
	"- 依赖 `notice` 经事件 `notice.sent`\n"

func TestExtractADStructureReadsAllFiveBlocks(t *testing.T) {
	c, _ := ExtractADStructure(adStructureSample, "1.0.4")
	if c.Confirmed {
		t.Fatal("抽取只能产出未确认的结构")
	}
	if c.ExtractedFrom != "1.0.4" {
		t.Fatalf("抽取结果要带出来自哪一版：%+v", c)
	}
	counts := c.Counts()
	if counts.Components != 2 || counts.APIs != 2 || counts.Events != 2 || counts.Entities != 2 || counts.Dependencies != 2 {
		t.Fatalf("五块计数不符：%+v", counts)
	}
	api := c.APIs[1]
	if api.Method != "POST" || api.Path != "/api/fees/generate" || api.Request != "account" || api.Response != "id" {
		t.Fatalf("接口的入参/出参应被抽出来：%+v", api)
	}
	if len(api.Errors) != 2 || api.Errors[0].Code != "409" || api.Errors[0].Meaning != "幂等冲突" {
		t.Fatalf("错误码应拆成码与含义：%+v", api.Errors)
	}
	if c.Events[1].Direction != "sub" || c.Events[1].Topic != "fee.payment.done" {
		t.Fatalf("事件方向与主题不符：%+v", c.Events[1])
	}
	bill := c.Entities[0]
	if len(bill.Fields) != 2 || !bill.Fields[1].Required || bill.Fields[1].Type != "decimal" {
		t.Fatalf("字段应带类型与必填标记：%+v", bill.Fields)
	}
	if len(bill.Relations) != 1 || bill.Relations[0].Target != "户号" || bill.Relations[0].Kind != "1:n" {
		t.Fatalf("关系应带目标与基数：%+v", bill.Relations)
	}
	if c.Components[0].Port != 8080 || c.Components[1].Port != 0 {
		t.Fatalf("组件端口抽取不符：%+v", c.Components)
	}
	if c.Dependencies[0].Unit != "billing" || c.Dependencies[0].Kind != ADDepAPI || c.Dependencies[0].Ref != "GET /api/bills" {
		t.Fatalf("接口依赖抽取不符：%+v", c.Dependencies)
	}
	if c.Dependencies[1].Unit != "notice" || c.Dependencies[1].Kind != ADDepEvent || c.Dependencies[1].Ref != "notice.sent" {
		t.Fatalf("事件依赖抽取不符：%+v", c.Dependencies)
	}
}

func TestExtractADStructureIsDeterministicAndBuildsBlueprintDigest(t *testing.T) {
	// 同一份正文抽两次必须一模一样：抽取结果进账本，顺序漂移会让同一内容算出两个版本。
	first, _ := ExtractADStructure(adStructureSample, "1.0.4")
	second, _ := ExtractADStructure(adStructureSample, "1.0.4")
	if RenderADContract(first) != RenderADContract(second) {
		t.Fatal("同一份正文的抽取结果必须稳定")
	}
	// 蓝图摘要（#IL2RJ5）由同一套规则降维而来，接口与事件数对得上。
	apis, events := ExtractADContract(adStructureSample, "1.0.4")
	if len(apis) != len(first.APIs) || len(events) != len(first.Events) {
		t.Fatalf("蓝图摘要应与结构化抽取一致：apis=%d events=%d", len(apis), len(events))
	}
	for _, a := range apis {
		if a.Confirmed || a.Source != SourceADExtract {
			t.Fatalf("蓝图摘要里的抽取条目仍要标未确认：%+v", a)
		}
	}
}

func TestValidateADContractBlocksMalformedStructure(t *testing.T) {
	cases := []struct {
		name string
		c    ADContract
		want string
	}{
		{"缺方法或路径", ADContract{APIs: []ADAPI{{Path: "/x"}}}, "缺少方法或路径"},
		{"路径非法", ADContract{APIs: []ADAPI{{Method: "GET", Path: "api/fees", Response: "ok"}}}, "必须以 / 开头"},
		{"重复接口", ADContract{APIs: []ADAPI{
			{Method: "GET", Path: "/api/fees", Response: "ok"},
			{Method: "get", Path: "/api/fees", Response: "ok"},
		}}, "重复登记"},
		{"自依赖", ADContract{Dependencies: []ADDependency{{Unit: "fee", Kind: ADDepAPI, Ref: "GET /api/fees"}}}, "指向本单元自己"},
		{"关系指向未登记实体", ADContract{Entities: []ADEntity{
			{Name: "账单", Relations: []ADRelation{{Target: "户号"}}},
		}}, "未登记的实体"},
		{"依赖类型不认识", ADContract{Dependencies: []ADDependency{{Unit: "billing", Kind: "rpc", Ref: "x"}}}, "只认 api 或 event"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := ValidateADContract("fee", tc.c)
			blocking := BlockingADIssues(issues)
			if len(blocking) == 0 {
				t.Fatalf("应判成阻断：%+v", issues)
			}
			if !strings.Contains(blocking[0].Text, tc.want) {
				t.Fatalf("阻断说明应含 %q，实际 %q", tc.want, blocking[0].Text)
			}
		})
	}
}

func TestValidateADContractOnlyWarnsOnIncomplete(t *testing.T) {
	// 写得不完整（缺职责、缺出参、缺载荷）是提示，不是阻断：人确认时不该被这些挡住。
	c := ADContract{
		Components: []ADComponent{{Name: "收费服务", Port: 8080}},
		APIs:       []ADAPI{{Method: "GET", Path: "/api/fees"}},
		Events:     []ADEvent{{Topic: "fee.bill.created", Direction: "pub"}},
	}
	issues := ValidateADContract("fee", c)
	if len(BlockingADIssues(issues)) != 0 {
		t.Fatalf("不完整不该阻断：%+v", issues)
	}
	if len(issues) < 3 {
		t.Fatalf("应分别提示缺类型/职责、缺出参、缺载荷：%+v", issues)
	}
}

func TestResolveADStructureFallsBackToMarkdownWhenUnconfirmed(t *testing.T) {
	preview, _ := ExtractADStructure(adStructureSample, "1.0.4")
	v := Version{T: AD, V: "1.0.4", MD: adStructureSample, Structured: &preview}
	res := ResolveADStructure("fee", v)
	if res.Authority != ADAuthorityMarkdown {
		t.Fatalf("未确认的结构不能生效：%+v", res)
	}
	if !strings.Contains(res.Reason, "未确认") {
		t.Fatalf("回退原因要写清是未确认：%q", res.Reason)
	}
	if res.Effective() == nil || res.Effective().Confirmed {
		t.Fatal("生效的是 Markdown 预填，且它必须是未确认的")
	}
	if res.Counts.APIs != 2 {
		t.Fatalf("以 Markdown 为准时计数取预填：%+v", res.Counts)
	}
}

func TestResolveADStructurePrefersConfirmedStructure(t *testing.T) {
	confirmed, _ := ExtractADStructure(adStructureSample, "1.0.4")
	confirmed.Confirmed, confirmed.ConfirmedBy, confirmed.ConfirmedAt = true, "PO", "12-16 10:00"
	// 正文里多了一条结构没收录的接口：两边不一致，但以结构为准。
	md := adStructureSample + "\n## 6. 其它\n调用 `DELETE /api/fees/{id}` 删单。\n"
	v := Version{T: AD, V: "1.0.4", MD: md, Structured: &confirmed}
	res := ResolveADStructure("fee", v)
	if res.Authority != ADAuthorityStructure || res.Structure == nil {
		t.Fatalf("已确认的结构应生效：%+v", res)
	}
	if res.Counts != res.Structure.Counts() {
		t.Fatalf("以结构为准时计数取结构：%+v", res.Counts)
	}
	found := false
	for _, c := range res.Conflicts {
		if c.Kind == "api" && strings.Contains(c.Ref, "DELETE /api/fees/{id}") && strings.Contains(c.Text, "只在 Markdown 里") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Markdown 与结构不一致要列出来：%+v", res.Conflicts)
	}
}

func TestResolveADStructureRefusesBlockedConfirmedStructure(t *testing.T) {
	// 已确认但自相矛盾：不能生效，回退 Markdown 并说清有几处阻断。
	c := ADContract{
		Confirmed: true, ConfirmedBy: "PO",
		APIs: []ADAPI{
			{Method: "GET", Path: "/api/fees", Response: "ok"},
			{Method: "GET", Path: "/api/fees", Response: "ok"},
		},
	}
	v := Version{T: AD, V: "1.0.5", MD: adStructureSample, Structured: &c}
	res := ResolveADStructure("fee", v)
	if res.Authority != ADAuthorityMarkdown {
		t.Fatalf("有阻断问题的结构不能生效：%+v", res)
	}
	if !strings.Contains(res.Reason, "阻断") {
		t.Fatalf("回退原因要写明阻断问题：%q", res.Reason)
	}
	if len(BlockingADIssues(res.Issues)) == 0 {
		t.Fatal("阻断项要随结论一起给出来")
	}
}

func TestResolveADStructureOldVersionWithoutStructure(t *testing.T) {
	// 老版本 AD（没有任何结构化字段）：重放行为不变，按 Markdown 预填。
	v := Version{T: AD, V: "1.0.1", MD: adStructureSample}
	res := ResolveADStructure("fee", v)
	if res.Authority != ADAuthorityMarkdown || res.Structure != nil {
		t.Fatalf("老版本应按 Markdown 处理：%+v", res)
	}
	if res.Draft != nil {
		t.Fatalf("老版本不该凭空出现草稿结构：%+v", res.Draft)
	}
	if res.Preview == nil || res.Preview.Confirmed {
		t.Fatal("预填仍要给出，且必须是未确认的")
	}
}

func TestConfirmedADContractRequiresConfirmAndValidation(t *testing.T) {
	unit := "fee"
	ok, _ := ExtractADStructure(adStructureSample, "1.0.4")
	// 未确认：不采用。
	if _, got := ConfirmedADContract(unit, Version{T: AD, V: "1.0.4", Structured: &ok}); got {
		t.Fatal("未确认的结构不能被采用")
	}
	ok.Confirmed = true
	if _, got := ConfirmedADContract(unit, Version{T: AD, V: "1.0.4", Structured: &ok}); !got {
		t.Fatal("已确认且校验通过的结构应被采用")
	}
	// 已确认但校验不过：不采用。
	bad := ok
	bad.Dependencies = append(bad.Dependencies, ADDependency{Unit: "fee", Kind: ADDepAPI, Ref: "GET /api/fees"})
	if _, got := ConfirmedADContract(unit, Version{T: AD, V: "1.0.4", Structured: &bad}); got {
		t.Fatal("自依赖的结构不能被采用")
	}
	// 没有结构字段：不采用，也不报错。
	if _, got := ConfirmedADContract(unit, Version{T: AD, V: "1.0.1", MD: adStructureSample}); got {
		t.Fatal("没有结构时应回退")
	}
}

func TestCheckADDependenciesWarnsWhenBlueprintCannotResolve(t *testing.T) {
	contracts := map[string]BlueprintContract{
		"billing": {APIs: []BlueprintAPI{
			{Name: "账单列表", Method: "GET", Path: "/api/bills", Source: SourceManualRegister, Confirmed: true},
		}},
		"notice": {Events: []BlueprintEvent{
			{Topic: "notice.sent", Direction: "sub", Source: SourceManualRegister, Confirmed: true},
		}},
		"silent": {Unknown: true, Missing: "单元还没有 AD 版本"},
	}
	units := map[string]bool{"billing": true, "notice": true, "silent": true}
	deps := []ADDependency{
		{Unit: "billing", Kind: ADDepAPI, Ref: "GET /api/bills"},   // 对得上
		{Unit: "billing", Kind: ADDepAPI, Ref: "GET /api/missing"}, // 接口对不上
		{Unit: "notice", Kind: ADDepEvent, Ref: "notice.sent"},     // 只登记为订阅方
		{Unit: "silent", Kind: ADDepAPI, Ref: "GET /api/x"},        // 目标判不了
		{Unit: "ghost", Kind: ADDepAPI, Ref: "GET /api/x"},         // 蓝图里没有
	}
	issues := CheckADDependencies("fee", deps, contracts, units)
	text := make([]string, 0, len(issues))
	for _, i := range issues {
		text = append(text, i.Text)
	}
	joined := strings.Join(text, "\n")
	for _, want := range []string{
		"没有登记 GET /api/missing",
		"只登记为订阅方",
		"判不了",
		"蓝图里没有这个单元",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("应给出 %q 的警告，实际：%s", want, joined)
		}
	}
	if strings.Contains(joined, "billing：蓝图里没有登记 GET /api/bills") {
		t.Fatalf("对得上的依赖不该报警告：%s", joined)
	}
	// 依赖区块里的清单行只当依赖读：`GET /api/bills` 是对别人的调用，不是本单元对外的接口。
	if len(issues) < 4 {
		t.Fatalf("四条对不上的依赖应各给一条警告：%+v", issues)
	}
	if len(issues) != 4 {
		t.Fatalf("应恰好四条警告（对得上的那条不报）：%+v", issues)
	}
	for _, i := range issues {
		if i.Block {
			t.Fatalf("跨单元核对是警告，不是阻断结构本身：%+v", i)
		}
	}
}

func TestBlueprintContractPrefersConfirmedStructureOverMarkdown(t *testing.T) {
	stored, _ := ExtractADStructure(adStructureSample, "1.0.4")
	stored.Confirmed = true
	got := ComposeBlueprintContract(BlueprintContractInput{
		ADStructure: &stored, ADText: "# 还是老写法\n`GET /api/legacy`\n", ADVersion: "1.0.4",
	})
	if len(got.APIs) != 2 {
		t.Fatalf("应只认已确认结构的接口：%+v", got.APIs)
	}
	for _, a := range got.APIs {
		if a.Source != SourceADStructure || !a.Confirmed {
			t.Fatalf("来自已确认结构的条目要标已确认：%+v", a)
		}
	}
	for _, a := range got.APIs {
		if a.Path == "/api/legacy" {
			t.Fatal("已确认结构生效时不该再从正文抽接口")
		}
	}
}
