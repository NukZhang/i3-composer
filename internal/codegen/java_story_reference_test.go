package codegen

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestJavaListIntegerIDsKeepExactText(t *testing.T) {
	p, err := ParseJavaListPlan(`{"cases":[{"ids":[17,"0017",9007199254740993]}]}`)
	if err != nil || len(p.Cases) != 1 || !slices.Equal(p.Cases[0].IDs, []string{"17", "0017", "9007199254740993"}) {
		t.Fatalf("整数写法不得改变主键文本：%+v，%v", p.Cases, err)
	}
	for _, input := range []string{`1.0`, `1e3`, `true`, `null`} {
		if _, err := ParseJavaListPlan(`{"cases":[{"ids":[` + input + `]}]}`); err == nil {
			t.Errorf("应拒绝非整数主键 %s", input)
		}
	}
}

func TestJavaListAllScopeRecognizes所有(t *testing.T) {
	src := JavaListSources{
		Story: "US-12",
		PRD:   "R-01 可以登录。R-02 和 R-03 是有权读取清单的角色。",
		AD:    "POST /api/auth/login、GET /api/auth/me 使用 HMAC Bearer。",
		Accept: []string{
			"R-02 和 R-03 可以读取所有项目清单。",
		},
		AT: "| 阶段验收 | R-01 登录并确认本人身份，拒绝读取业务数据。 |",
	}
	got, signed, err := JavaListPhaseRules(src)
	if err != nil || !signed || len(got) != 3 || got["R-01"] != "deny" || got["R-02"] != "all" || got["R-03"] != "all" {
		t.Fatalf("阶段权限识别错误：%+v，%v", got, err)
	}
}

func TestJavaListReferencesRequireExactSourceAndAssertion(t *testing.T) {
	src := JavaListSources{
		Story:  "US-12",
		Accept: []string{"R-02 可以读取所有清单，R-01 能确认本人身份。"},
		PRD:    "R-01 可以登录。R-02 可以读取所有清单。",
		AD:     "POST /api/auth/login、GET /api/auth/me 使用 HMAC Bearer。",
		Backlog: "## US-12 [US-REQ-12] 查看清单\n- 验收口径：R-02 可以读取所有清单。\n" +
			"## US-13 其他故事\n- 验收口径：R-01 可以读取所有清单。",
		AT: `## US-REQ-12 阶段验收
| 用例 | 会话角色 | 操作 | 预期 |
| --- | --- | --- | --- |
| TC-01 | R-02 | 登录并读取清单。 | HTTP 200，只返回 ` + "`001`" + `。 |
| TC-02 | R-02 | 空库中读取清单。 | HTTP 200，空清单。 |
| TC-03 | 匿名 | 读取清单。 | HTTP 401，不返回业务数据。 |
| TC-04 | R-01 | 阶段一登录并确认本人身份。 | HTTP 403，拒绝读取清单。 |

## US-13 其他故事
| TC-05 | R-02 | 读取清单。 | HTTP 200，只返回 ` + "`009`" + `。 |`,
	}
	e, err := JavaListEvidenceForStory(src)
	if err != nil || len(e.Roles) != 2 || len(e.Cases) != 4 || !e.FrozenCases {
		t.Fatalf("冻结目录不完整：角色=%d，用例=%d，完整=%t，%v", len(e.Roles), len(e.Cases), e.FrozenCases, err)
	}
	p, err := e.ResolveModelPlan(JavaListPlan{})
	if err != nil || !strings.Contains(src.AT, p.Cases[0].Evidence) || !slices.Equal(p.Cases[0].IDs, []string{"001"}) {
		t.Fatalf("原文或文本主键没有保留：%v", err)
	}
	if err := ValidateJavaListPlanEvidence(src, p); err != nil {
		t.Fatal(err)
	}
	explicit := p
	explicit.RoleEvidence = maps.Clone(p.RoleEvidence)
	explicit.RoleEvidence["R-02"] = "R2"
	explicit.Cases = slices.Clone(p.Cases)
	explicit.Cases[0].Evidence = "A1"
	if _, err := e.ResolveModelPlan(explicit); err != nil {
		t.Fatalf("模型可选择目录编号：%v", err)
	}
	if err := ValidateJavaListPlanEvidence(src, explicit); err == nil {
		t.Fatal("执行侧必须看到已还原的原文")
	}
	for _, test := range []struct {
		name string
		edit func(*JavaListPlan)
	}{
		{"过短角色引文", func(p *JavaListPlan) { p.RoleEvidence["R-02"] = "全量" }},
		{"跨角色引文", func(p *JavaListPlan) { p.RoleEvidence["R-02"] = p.RoleEvidence["R-01"] }},
		{"扩大角色权限", func(p *JavaListPlan) { p.Roles["R-01"] = "all" }},
		{"伪造原文", func(p *JavaListPlan) { p.Cases[0].Evidence = "已登录读取所有项目数据" }},
		{"跨 Story 引文", func(p *JavaListPlan) {
			p.Cases[0].Evidence = "| TC-05 | R-02 | 读取清单。 | HTTP 200，只返回 `009`。 |"
		}},
		{"错项引文", func(p *JavaListPlan) { p.Cases[0].Evidence = p.Cases[1].Evidence }},
		{"丢失前导零", func(p *JavaListPlan) { p.Cases[0].IDs = []string{"1"} }},
		{"无权角色的正例", func(p *JavaListPlan) { p.Cases[0].Role = "R-01" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			bad := p
			bad.Roles = maps.Clone(p.Roles)
			bad.RoleEvidence = maps.Clone(p.RoleEvidence)
			bad.Cases = slices.Clone(p.Cases)
			test.edit(&bad)
			if err := ValidateJavaListPlanEvidence(src, bad); err == nil {
				t.Fatal("错误的权限或证据进入交付")
			}
		})
	}
}

func TestJavaListUnsignedAllNeverOverridesOwnerScope(t *testing.T) {
	role, rule := javaListUnsignedClaim("角色 MEMBER 只能读取 owned_by 为本人账号的所有清单")
	if role != "MEMBER" || rule != "owned_by" {
		t.Fatalf("本人的所有记录仍须使用账号范围，解析为 %q/%q", role, rule)
	}
}
