package domain

import (
	"strings"
	"testing"
)

// AD 构建后反查（Gitee #IL48ZS T12）的领域层用例。
//
// 每个维度两份用例：正例（对得上）与反例（缺失 / 多余 / 偏离至少一条）；
// 另外单独守三件事：
//   - 判不了（unknown）不得计入通过；
//   - 交付闸三个 code 各自的触发条件；
//   - 绑定失效复用的正是评测那套摘要判定（不另造一套）。

// tracebackContract 是一份小契约：一个需求、一条规则、一个聚合、一条接口、一个主题、一张表。
func tracebackContract() ADContract {
	return ADContract{
		SchemaVersion: ADContractSchemaVersion,
		Requirements:  []ADRequirement{{ID: "REQ-001", Title: "提交申请"}},
		Actors:        []ADActor{{ID: "ACT-001", Name: "承包商"}},
		BusinessRules: []ADBusinessRule{{ID: "RUL-001", Statement: "驳回后可重提", RequirementIDs: []string{"REQ-001"}}},
		UseCases:      []ADUseCase{{ID: "UC-001", Name: "提交申请", ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"}}},
		AcceptanceScenarios: []ADAcceptanceScenario{{
			ID: "AT-001", Name: "重复提交被拒绝", Given: "已提交", When: "再次提交", Then: "返回 409",
			UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"},
		}},
		Aggregates: []ADAggregate{{
			ID: "AGG-001", Name: "验收单", Root: "验收单", PBCID: "PBC-001",
			Commands:   []ADCommand{{ID: "CMD-001", Name: "提交", RuleIDs: []string{"RUL-001"}}},
			Invariants: []ADInvariant{{ID: "INV-001", Statement: "驳回后可重提", RuleIDs: []string{"RUL-001"}}},
			StateMachine: []ADStateTransition{
				{ID: "ST-001", From: "draft", To: "submitted", RuleID: "RUL-001"},
			},
		}},
		Entities: []ADEntity{{Name: "Acceptance", Fields: []ADField{{Name: "id"}, {Name: "state"}}}},
		APIs: []ADAPI{{
			ID: "API-001", Method: "POST", Path: "/api/accept", Request: "id, amount", Response: "ok",
			Errors: []ADApiError{{Code: "409", Meaning: "幂等冲突"}},
		}},
		// 同一主题的发布与订阅各一条：订阅条目要求代码里有 Subscribe 接线，
		// 这正是 T12 要求注入「缺失事件消费」时能拦住的那条判据。
		Events: []ADEvent{
			{ID: "EVT-001", Topic: "accept.submitted", Direction: "pub", Payload: "id", Consumers: []string{"PBC-002"}},
			{ID: "EVT-002", Topic: "accept.submitted", Direction: "sub", Consumers: []string{"PBC-001"}},
		},
		Tables: []ADTable{{
			ID: "TBL-001", Name: "acceptance", AggregateID: "AGG-001", PBCID: "PBC-001",
			Columns: []ADColumn{{Name: "id", PrimaryKey: true}, {Name: "state"}},
		}},
		Dependencies: []ADDependency{{Unit: "fee", Kind: ADDepAPI, Ref: "POST /api/fee"}},
		TraceLinks: []ADTraceLink{
			{FromType: "requirement", FromID: "REQ-001", ToType: "useCase", ToID: "UC-001"},
			{FromType: "useCase", FromID: "UC-001", ToType: "acceptanceScenario", ToID: "AT-001"},
			{FromType: "acceptanceScenario", FromID: "AT-001", ToType: "aggregate", ToID: "AGG-001"},
			{FromType: "acceptanceScenario", FromID: "AT-001", ToType: "table", ToID: "TBL-001"},
			{FromType: "acceptanceScenario", FromID: "AT-001", ToType: "api", ToID: "API-001"},
		},
	}
}

// tracebackCode 是一份能对上契约的 Go 代码树（生成物的形状）。
func tracebackCode() map[string]string {
	return map[string]string{
		"interfaces/httpapi/router.go": `package httpapi

import "net/http"

func NewRouter() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {})
	mux.HandleFunc("POST /api/accept", func(w http.ResponseWriter, _ *http.Request) {})
	return mux
}
`,
		"interfaces/httpapi/dto.go": `package httpapi

type PostAcceptRequest struct {
	ID     string ` + "`json:\"id\"`" + `
	Amount string ` + "`json:\"amount\"`" + `
}

type PostAcceptResponse struct {
	OK string ` + "`json:\"ok\"`" + `
}

type Acceptance struct {
	ID    string ` + "`json:\"id\"`" + `
	State string ` + "`json:\"state\"`" + `
}
`,
		"interfaces/httpapi/errors.go": `package httpapi

const (
	// 幂等冲突
	ErrCode409 = "409"
)
`,
		"interfaces/events/events.go": `package events

const TopicAcceptSubmitted = "accept.submitted"

func wire(bus *Bus) {
	_ = bus.Subscribe(TopicAcceptSubmitted, func(any) error { return nil })
	_ = bus.Publish(TopicAcceptSubmitted, nil)
}
`,
		"db/migration/V001__init.sql": `CREATE TABLE IF NOT EXISTS acceptance (
  id BIGINT PRIMARY KEY,
  state VARCHAR(32) NOT NULL
);
`,
		"domain/state.go": `package domain

const (
	ACCEPT_STATUS_DRAFT     = "draft"
	ACCEPT_STATUS_SUBMITTED = "submitted"
)
`,
		"app/gateway.go": `package app

import (
	"context"

	"i3/fee/domain"
)

func run(ctx context.Context) {
	tx, _ := db.Begin(ctx)
	defer tx.Rollback(ctx)
}
`,
	}
}

// tracebackInput 把契约、代码、测试与绑定拼成一份输入。
func tracebackInput(c ADContract, code map[string]string, test *ADTracebackTest) ADTracebackInput {
	return ADTracebackInput{
		Unit: "bpa", Contract: &c, Code: code, CodeVersion: "1.0.1", CommitNo: "1.0.1",
		Test:    test,
		Binding: ADEvaluationBinding{ADVersion: "1.0.1", ADDigest: "sha256:ad", ATDigest: "sha256:at", BRDDigest: "sha256:brd"},
		ID:      "TB-bpa-1", At: "12-19 10:00",
	}
}

func tracebackTest() *ADTracebackTest {
	return &ADTracebackTest{Commit: "1.0.1", Pass: 2, Total: 2, Passed: []string{"AT-001", "TestHealthz"}}
}

func tracebackDimOf(t ADTraceback, key string) ADTracebackDimension {
	for _, d := range t.Dimensions {
		if d.Key == key {
			return d
		}
	}
	return ADTracebackDimension{}
}

// TestADTracebackAllDimensionsPass 守正例：契约的每个对象都在代码里找得到。
func TestADTracebackAllDimensionsPass(t *testing.T) {
	t.Run("全部对得上时通过且每维 ok", func(t *testing.T) {
		tr := BuildADTraceback(tracebackInput(tracebackContract(), tracebackCode(), tracebackTest()))
		if !tr.Passed {
			t.Fatalf("全部对得上时应通过：%+v", tr.Reasons)
		}
		for _, d := range tr.Dimensions {
			if d.Key == ADTraceDimPermission {
				// 权限没有接口级声明：永远判不了，且必须在原因里写清。
				if d.Status != ADTracebackUnknown || d.Reason == "" {
					t.Fatalf("权限应判不了并写清原因：%+v", d)
				}
				continue
			}
			if d.Status != ADTracebackOK {
				t.Fatalf("维度 %s 应 ok，实际 %+v", d.Key, d)
			}
		}
		if tr.Counts.OK == 0 || tr.Counts.Unknown != 0 {
			t.Fatalf("行计数不对：%+v", tr.Counts)
		}
	})
}

// TestADTracebackRouteMissing 路由缺失：删掉注册行 → 缺失，回开发。
func TestADTracebackRouteMissing(t *testing.T) {
	code := tracebackCode()
	code["interfaces/httpapi/router.go"] = strings.ReplaceAll(code["interfaces/httpapi/router.go"],
		"\tmux.HandleFunc(\"POST /api/accept\", func(w http.ResponseWriter, _ *http.Request) {})\n", "")
	tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
	d := tracebackDimOf(tr, ADTraceDimRoute)
	if d.Status != ADTracebackMissing || len(d.Missing) != 1 || d.Missing[0] != "POST /api/accept" {
		t.Fatalf("应判路由缺失：%+v", d)
	}
	row := tracebackRowOf(t, tr, "REQ-001")
	if row.Status != ADTracebackMissing || row.Route != ADTracebackRouteDevelopment {
		t.Fatalf("缺接口的行要回开发：%+v", row)
	}
	if !tracebackHasCode(row.Issues, CodeTraceRowMissing) {
		t.Fatalf("行诊断要点名 %s：%+v", CodeTraceRowMissing, row.Issues)
	}
	if tr.Passed {
		t.Fatal("有缺失不得通过")
	}
}

// TestADTracebackRouteExtraAndDeviation 路由多余与偏离。
func TestADTracebackRouteExtraAndDeviation(t *testing.T) {
	t.Run("代码多注册一条契约没有的接口 → 多余，回设计", func(t *testing.T) {
		code := tracebackCode()
		code["interfaces/httpapi/router.go"] = strings.ReplaceAll(code["interfaces/httpapi/router.go"],
			"\treturn mux", "\tmux.HandleFunc(\"DELETE /api/accept\", func(w http.ResponseWriter, _ *http.Request) {})\n\treturn mux")
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimRoute)
		if d.Status != ADTracebackExtra || len(d.Extra) != 1 || d.Extra[0] != "DELETE /api/accept" {
			t.Fatalf("应判多余：%+v", d)
		}
		extra := tracebackExtraRowOf(t, tr, "DELETE /api/accept")
		if extra.Route != ADTracebackRouteDesign {
			t.Fatalf("多余要回设计：%+v", extra)
		}
		if !tracebackHasCode(extra.Issues, CodeTraceRowExtra) {
			t.Fatalf("多余行要点名 %s：%+v", CodeTraceRowExtra, extra.Issues)
		}
	})
	t.Run("路径相同、方法不同 → 偏离", func(t *testing.T) {
		code := tracebackCode()
		code["interfaces/httpapi/router.go"] = strings.ReplaceAll(code["interfaces/httpapi/router.go"],
			`"POST /api/accept"`, `"PUT /api/accept"`)
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimRoute)
		if d.Status != ADTracebackDeviated || len(d.Deviated) != 1 || d.Deviated[0] != "POST /api/accept" {
			t.Fatalf("应判偏离：%+v", d)
		}
		row := tracebackRowOf(t, tr, "REQ-001")
		if !tracebackHasCode(row.Issues, CodeTraceRowDeviated) || row.Route != ADTracebackRouteDevelopment {
			t.Fatalf("偏离行要点名 %s 并回开发：%+v", CodeTraceRowDeviated, row)
		}
	})
}

// TestADTracebackFields 字段维度：缺字段、多字段。
func TestADTracebackFields(t *testing.T) {
	t.Run("契约字段在 DTO 里缺 → 缺失", func(t *testing.T) {
		code := tracebackCode()
		code["interfaces/httpapi/dto.go"] = strings.ReplaceAll(code["interfaces/httpapi/dto.go"],
			"\tAmount string `json:\"amount\"`\n", "")
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimField)
		if d.Status != ADTracebackMissing || !containsStringForTest(d.Missing, "PostAccept.amount") {
			t.Fatalf("应判字段缺失：%+v", d)
		}
	})
	t.Run("代码多一个契约没声明的字段 → 多余", func(t *testing.T) {
		code := tracebackCode()
		code["interfaces/httpapi/dto.go"] = strings.ReplaceAll(code["interfaces/httpapi/dto.go"],
			"\tAmount string `json:\"amount\"`\n", "\tAmount string `json:\"amount\"`\n\tSecret string `json:\"secret\"`\n")
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimField)
		if d.Status != ADTracebackExtra || !containsStringForTest(d.Extra, "PostAccept.secret") {
			t.Fatalf("应判字段多余：%+v", d)
		}
	})
}

// TestADTracebackErrorCodes 错误码：缺码与含义偏离。
func TestADTracebackErrorCodes(t *testing.T) {
	t.Run("契约错误码在代码里没有 → 缺失", func(t *testing.T) {
		code := tracebackCode()
		code["interfaces/httpapi/errors.go"] = "package httpapi\n"
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimErrorCode)
		if d.Status != ADTracebackMissing || len(d.Missing) != 1 || d.Missing[0] != "409" {
			t.Fatalf("应判错误码缺失：%+v", d)
		}
	})
	t.Run("码在但含义对不上 → 偏离", func(t *testing.T) {
		code := tracebackCode()
		code["interfaces/httpapi/errors.go"] = `package httpapi

const (
	// 参数格式错误
	ErrCode409 = "409"
)
`
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimErrorCode)
		if d.Status != ADTracebackDeviated || len(d.Deviated) != 1 {
			t.Fatalf("应判错误码偏离：%+v", d)
		}
	})
}

// TestADTracebackEvents 发布与消费：按主题归并，缺一侧就判缺失。
func TestADTracebackEvents(t *testing.T) {
	t.Run("缺订阅接线 → 缺失（注入拦截的领域层复现）", func(t *testing.T) {
		code := tracebackCode()
		code["interfaces/events/events.go"] = strings.ReplaceAll(code["interfaces/events/events.go"],
			"\t_ = bus.Subscribe(TopicAcceptSubmitted, func(any) error { return nil })\n", "")
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimEvent)
		if d.Status != ADTracebackMissing || len(d.Missing) != 1 || d.Missing[0] != "accept.submitted" {
			t.Fatalf("应判事件缺失：%+v", d)
		}
		if tr.Passed {
			t.Fatal("缺消费不得通过")
		}
	})
	t.Run("同一主题同时声明 pub 与 sub → 归并成一条，不造多余", func(t *testing.T) {
		c := tracebackContract()
		c.Events = append(c.Events, ADEvent{ID: "EVT-002", Topic: "accept.submitted", Direction: "sub"})
		tr := BuildADTraceback(tracebackInput(c, tracebackCode(), tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimEvent)
		if d.Status != ADTracebackOK || d.Compared != 1 {
			t.Fatalf("同一主题应按一条比：%+v", d)
		}
	})
	t.Run("代码没有事件接线层 → 判不了，不判缺失", func(t *testing.T) {
		code := tracebackCode()
		delete(code, "interfaces/events/events.go")
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimEvent)
		if d.Status != ADTracebackUnknown || d.Reason == "" {
			t.Fatalf("应判不了并写清缺的是接线层：%+v", d)
		}
	})
}

// TestADTracebackMigration 表：契约没声明的建表 → 多余（越界写库）。
func TestADTracebackMigration(t *testing.T) {
	t.Run("代码建了契约没有的表 → 多余，回设计", func(t *testing.T) {
		code := tracebackCode()
		code["db/migration/V002__extra.sql"] = "CREATE TABLE IF NOT EXISTS audit_extra (\n  id BIGINT PRIMARY KEY\n);\n"
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimMigration)
		if d.Status != ADTracebackExtra || len(d.Extra) != 1 || d.Extra[0] != "audit_extra" {
			t.Fatalf("应判多余表：%+v", d)
		}
		row := tracebackExtraRowOf(t, tr, "audit_extra")
		if row.Route != ADTracebackRouteDesign {
			t.Fatalf("越界写库要回设计：%+v", row)
		}
	})
	t.Run("契约表缺建表语句 → 缺失（代码里另有一张表，说明有迁移层）", func(t *testing.T) {
		code := tracebackCode()
		code["db/migration/V001__init.sql"] = "CREATE TABLE IF NOT EXISTS other_table (\n  id BIGINT PRIMARY KEY\n);\n"
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimMigration)
		if d.Status != ADTracebackMissing || len(d.Missing) != 1 || d.Missing[0] != "acceptance" {
			t.Fatalf("应判表缺失：%+v", d)
		}
	})
	t.Run("表在但缺列 → 缺失", func(t *testing.T) {
		code := tracebackCode()
		code["db/migration/V001__init.sql"] = "CREATE TABLE IF NOT EXISTS acceptance (\n  id BIGINT PRIMARY KEY\n);\n"
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimMigration)
		if d.Status != ADTracebackMissing || !containsStringForTest(d.Missing, "acceptance.state") {
			t.Fatalf("应判缺列：%+v", d)
		}
	})
}

// TestADTracebackTransaction 事务：契约声明了边界而代码没有 → 缺失；契约没声明 → 判不了。
func TestADTracebackTransaction(t *testing.T) {
	t.Run("代码没有事务边界 → 缺失", func(t *testing.T) {
		code := tracebackCode()
		code["app/gateway.go"] = "package app\n\nfunc run() {}\n"
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimTransaction)
		if d.Status != ADTracebackMissing || len(d.Missing) != 1 || d.Missing[0] != "AGG-001" {
			t.Fatalf("应判事务缺失：%+v", d)
		}
	})
	t.Run("契约没有声明事务边界 → 判不了，不补", func(t *testing.T) {
		c := tracebackContract()
		c.Aggregates[0].Invariants = nil
		tr := BuildADTraceback(tracebackInput(c, tracebackCode(), tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimTransaction)
		if d.Status != ADTracebackUnknown || d.Reason == "" {
			t.Fatalf("应判不了并写清契约没声明：%+v", d)
		}
	})
}

// TestADTracebackDependencies 依赖：缺、多、没有接线层时判不了。
func TestADTracebackDependencies(t *testing.T) {
	t.Run("代码有跨单元接线、但契约依赖的单元没被引用 → 缺失", func(t *testing.T) {
		code := tracebackCode()
		// 这一版代码有跨单元引用（引用了另一个已声明依赖），所以「接线层」存在，
		// 缺的那一条是实打实的缺失，不是判不了。
		c := tracebackContract()
		c.Dependencies = append(c.Dependencies, ADDependency{Unit: "warehouse", Kind: ADDepAPI, Ref: "POST /api/warehouse"})
		code["app/gateway.go"] = "package app\n\nimport \"i3/warehouse/domain\"\n\nvar _ = domain.Thing\n"
		tr := BuildADTraceback(tracebackInput(c, code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimDependency)
		if d.Status != ADTracebackMissing || !containsStringForTest(d.Missing, "fee") {
			t.Fatalf("应判依赖缺失：%+v", d)
		}
	})
	t.Run("代码里一处跨单元引用都没有 → 判不了（这一版没有接线层）", func(t *testing.T) {
		code := tracebackCode()
		code["app/gateway.go"] = "package app\n\nfunc run() {}\n"
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimDependency)
		if d.Status != ADTracebackUnknown || d.Reason == "" || len(d.Missing) != 0 {
			t.Fatalf("没有接线层应判不了而不是判缺失：%+v", d)
		}
	})
	t.Run("代码引用了契约没声明的单元 → 多余", func(t *testing.T) {
		code := tracebackCode()
		code["app/extra.go"] = "package app\n\nimport \"i3/ghost/domain\"\n\nvar _ = domain.Thing\n"
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimDependency)
		if d.Status != ADTracebackExtra || !containsStringForTest(d.Extra, "ghost") {
			t.Fatalf("应判依赖多余：%+v", d)
		}
	})
}

// TestADTracebackState 状态：缺常量。
func TestADTracebackState(t *testing.T) {
	code := tracebackCode()
	code["domain/state.go"] = "package domain\n\nconst ACCEPT_STATUS_DRAFT = \"draft\"\n"
	tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
	d := tracebackDimOf(tr, ADTraceDimState)
	if d.Status != ADTracebackMissing || !containsStringForTest(d.Missing, "submitted") {
		t.Fatalf("应判状态缺失：%+v", d)
	}
}

// TestADTracebackAssertions 运行断言：没验 / 判不了各一条。
func TestADTracebackAssertions(t *testing.T) {
	t.Run("断言没有任何执行证据 → 未验证，回开发", func(t *testing.T) {
		test := &ADTracebackTest{Commit: "1.0.1", Pass: 1, Total: 1, Passed: []string{"TestOther"}}
		tr := BuildADTraceback(tracebackInput(tracebackContract(), tracebackCode(), test))
		d := tracebackDimOf(tr, ADTraceDimAssertion)
		if d.Status != ADTracebackUnverified || len(d.Unverified) != 1 || d.Unverified[0] != "AT-001" {
			t.Fatalf("应判未验证：%+v", d)
		}
		row := tracebackRowOf(t, tr, "REQ-001")
		if row.Status != ADTracebackUnverified || row.Route != ADTracebackRouteDevelopment {
			t.Fatalf("未验证要回开发：%+v", row)
		}
		if !tracebackHasCode(row.Issues, CodeTraceRowUnverified) {
			t.Fatalf("行诊断要点名 %s：%+v", CodeTraceRowUnverified, row.Issues)
		}
	})
	t.Run("断言失败 → 未验证", func(t *testing.T) {
		test := &ADTracebackTest{Commit: "1.0.1", Pass: 1, Total: 2, Failures: []string{"AT-001"}}
		tr := BuildADTraceback(tracebackInput(tracebackContract(), tracebackCode(), test))
		if d := tracebackDimOf(tr, ADTraceDimAssertion); d.Status != ADTracebackUnverified {
			t.Fatalf("失败应判未验证：%+v", d)
		}
	})
}

// TestADTracebackUnknownNeverPasses 守「unknown 不等于通过」：
// 读不到代码 / 读不到测试结果 / 测试不属于这一版，都不能通过。
func TestADTracebackUnknownNeverPasses(t *testing.T) {
	cases := []struct {
		name string
		in   ADTracebackInput
	}{
		{name: "读不到代码", in: tracebackInput(tracebackContract(), nil, tracebackTest())},
		{name: "读不到测试结果", in: tracebackInput(tracebackContract(), tracebackCode(), nil)},
		{name: "测试结果不属于这一版提交", in: func() ADTracebackInput {
			in := tracebackInput(tracebackContract(), tracebackCode(), tracebackTest())
			in.Test.Commit = "1.0.0"
			return in
		}()},
		{name: "读不到契约", in: func() ADTracebackInput {
			in := tracebackInput(tracebackContract(), tracebackCode(), tracebackTest())
			in.Contract = nil
			return in
		}()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := BuildADTraceback(tc.in)
			if tr.Passed {
				t.Fatalf("判不了不得通过：%+v", tr)
			}
			if tr.Counts.Unknown == 0 {
				t.Fatalf("应显式记 unknown：%+v", tr.Counts)
			}
			if len(tr.Reasons) == 0 {
				t.Fatal("不通过要写清原因")
			}
		})
	}
}

// TestADTracebackPermissionUnknown 权限永远判不了，且原因点名缺哪类证据。
func TestADTracebackPermissionUnknown(t *testing.T) {
	c := tracebackContract()
	c.Actors = nil
	c.APIs[0].Consumers = nil
	tr := BuildADTraceback(tracebackInput(c, tracebackCode(), tracebackTest()))
	d := tracebackDimOf(tr, ADTraceDimPermission)
	if d.Status != ADTracebackUnknown || !strings.Contains(d.Reason, "参与者") {
		t.Fatalf("没有参与者时应判不了并点名：%+v", d)
	}
}

// TestADTracebackGate 交付闸的三个 code。
func TestADTracebackGate(t *testing.T) {
	c := tracebackContract()
	cur := ADTracebackCurrent{
		Binding:     ADEvaluationBinding{ADVersion: "1.0.1", ADDigest: "sha256:ad", ATDigest: "sha256:at", BRDDigest: "sha256:brd"},
		CodeVersion: "1.0.1", CommitNo: "1.0.1",
	}
	good := BuildADTraceback(tracebackInput(c, tracebackCode(), tracebackTest()))

	t.Run("没有记录 → AD_TRACEBACK_REQUIRED", func(t *testing.T) {
		block := ADTracebackGate(nil, &c, cur)
		if block == nil || block.Code != CodeADTracebackRequired {
			t.Fatalf("应要求反查：%+v", block)
		}
	})
	t.Run("记录通过 → 放行", func(t *testing.T) {
		if block := ADTracebackGate(&good, &c, cur); block != nil {
			t.Fatalf("通过的反查应放行：%+v", block)
		}
	})
	t.Run("AD 摘要变了 → AD_TRACEBACK_STALE 并复用 EVAL_STALE_AD", func(t *testing.T) {
		changed := cur
		changed.Binding.ADDigest = "sha256:ad2"
		block := ADTracebackGate(&good, &c, changed)
		if block == nil || block.Code != CodeADTracebackStale || !strings.Contains(block.Text, CodeEvaluationStaleAD) {
			t.Fatalf("应判失效并点名 EVAL_STALE_AD：%+v", block)
		}
	})
	t.Run("代码版本变了 → AD_TRACEBACK_STALE 并点名 TRACEBACK_STALE_CODE", func(t *testing.T) {
		changed := cur
		changed.CodeVersion = "1.0.2"
		block := ADTracebackGate(&good, &c, changed)
		if block == nil || !strings.Contains(block.Text, CodeTracebackStaleCode) {
			t.Fatalf("代码变了要点名：%+v", block)
		}
	})
	t.Run("矩阵有缺失 → AD_TRACEBACK_BLOCKED", func(t *testing.T) {
		code := tracebackCode()
		code["db/migration/V002__extra.sql"] = "CREATE TABLE IF NOT EXISTS audit_extra (\n  id BIGINT PRIMARY KEY\n);\n"
		bad := BuildADTraceback(tracebackInput(c, code, tracebackTest()))
		block := ADTracebackGate(&bad, &c, cur)
		if block == nil || block.Code != CodeADTracebackBlocked {
			t.Fatalf("应判阻断：%+v", block)
		}
	})
	t.Run("旧五块契约不适用", func(t *testing.T) {
		legacy := ADContract{APIs: []ADAPI{{Method: "GET", Path: "/api/x", Response: "id"}}}
		if block := ADTracebackGate(nil, &legacy, cur); block != nil {
			t.Fatalf("旧契约不该要求反查：%+v", block)
		}
	})
}

// TestADTracebackRowRoutes 每行都能给出回设计 / 回开发之一。
func TestADTracebackRowRoutes(t *testing.T) {
	tr := BuildADTraceback(tracebackInput(tracebackContract(), tracebackCode(), tracebackTest()))
	for _, row := range tr.Rows {
		if row.Status == ADTracebackOK && row.Route != "" {
			t.Fatalf("ok 行不该带路由：%+v", row)
		}
		if row.Status != ADTracebackOK && row.Route == "" && row.Status != ADTracebackUnknown {
			t.Fatalf("问题行要指路：%+v", row)
		}
	}
}

// ---------- 辅助 ----------

func containsStringForTest(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func tracebackHasCode(issues []DesignIssue, code string) bool {
	for _, i := range issues {
		if i.Code == code {
			return true
		}
	}
	return false
}

func tracebackRowOf(t *testing.T, tr ADTraceback, reqID string) ADTracebackRow {
	t.Helper()
	for _, row := range tr.Rows {
		if row.RequirementID == reqID {
			return row
		}
	}
	t.Fatalf("矩阵里没有需求行 %s：%+v", reqID, tr.Rows)
	return ADTracebackRow{}
}

func tracebackExtraRowOf(t *testing.T, tr ADTraceback, obj string) ADTracebackRow {
	t.Helper()
	for _, row := range tr.Rows {
		if containsStringForTest(row.APIKeys, obj) || containsStringForTest(row.TableIDs, obj) ||
			containsStringForTest(row.EventTopics, obj) {
			if row.Status == ADTracebackExtra {
				return row
			}
		}
	}
	t.Fatalf("矩阵里没有多余行 %s：%+v", obj, tr.Rows)
	return ADTracebackRow{}
}

// TestADTracebackIgnoresComments 守「注释掉的注册不是注册」：
//
// 抽取前先剥注释，四种写法各一条（Go 行注释、Go 块注释、Java 注解注释、SQL 行注释），
// 外加「字符串字面量里的 // 不是注释」与「测试文件不算生产接线」两条反向保护。
// 交付闸比的是生产代码里真的挂上/真的接上的东西；一句注释就能让它判绿或判「越界写库」，
// 等于把核心判据做弱。
func TestADTracebackIgnoresComments(t *testing.T) {
	t.Run("Go 行注释掉的路由 → missing（不是 ok）", func(t *testing.T) {
		code := tracebackCode()
		code["interfaces/httpapi/router.go"] = `package httpapi

import "net/http"

func NewRouter() *http.ServeMux {
	mux := http.NewServeMux()
	// mux.HandleFunc("POST /api/accept", func(w http.ResponseWriter, _ *http.Request) {})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {})
	return mux
}
`
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimRoute)
		if d.Status != ADTracebackMissing || !containsStringForTest(d.Missing, "POST /api/accept") {
			t.Fatalf("注释掉的路由不能算接上：%+v", d)
		}
		if tr.Passed {
			t.Fatal("路由只在注释里时不得通过")
		}
	})
	t.Run("Go 块注释掉的路由 → missing", func(t *testing.T) {
		code := tracebackCode()
		code["interfaces/httpapi/router.go"] = `package httpapi

import "net/http"

func NewRouter() *http.ServeMux {
	mux := http.NewServeMux()
	/*
	mux.HandleFunc("POST /api/accept", func(w http.ResponseWriter, _ *http.Request) {})
	*/
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {})
	return mux
}
`
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		if d := tracebackDimOf(tr, ADTraceDimRoute); d.Status != ADTracebackMissing {
			t.Fatalf("/* */ 里的路由不能算接上：%+v", d)
		}
	})
	t.Run("Java 只剩注释的 @PostMapping → missing", func(t *testing.T) {
		code := tracebackCode()
		delete(code, "interfaces/httpapi/router.go")
		code["interfaces/httpapi/AcceptController.java"] = `package demo;

public class AcceptController {
	// @PostMapping("/api/accept")
	public String accept() { return "ok"; }
}
`
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimRoute)
		if d.Status != ADTracebackMissing || !containsStringForTest(d.Missing, "POST /api/accept") {
			t.Fatalf("注释掉的 Spring 映射不能算挂上：%+v", d)
		}
	})
	t.Run("注释掉唯一的订阅接线 → 事件缺 consumer，不是判不了", func(t *testing.T) {
		code := tracebackCode()
		code["interfaces/events/events.go"] = `package events

const TopicAcceptSubmitted = "accept.submitted"

func wire(bus *Bus) {
	// _ = bus.Subscribe(TopicAcceptSubmitted, func(any) error { return nil })
	_ = bus.Publish(TopicAcceptSubmitted, nil)
}
`
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimEvent)
		if d.Status != ADTracebackMissing || !containsStringForTest(d.Missing, "accept.submitted") {
			t.Fatalf("注释掉的订阅不能算接上：%+v", d)
		}
		if tr.Passed {
			t.Fatal("只有发布没有消费时不得通过")
		}
	})
	t.Run("SQL 行注释里的建表 → 不算多余表", func(t *testing.T) {
		code := tracebackCode()
		code["db/migration/V002__extra.sql"] = `-- CREATE TABLE IF NOT EXISTS audit_extra (
--   id BIGINT PRIMARY KEY
-- );
`
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimMigration)
		if containsStringForTest(d.Extra, "audit_extra") {
			t.Fatalf("注释里的建表不能判成越界写库：%+v", d)
		}
		for _, row := range tr.Rows {
			if containsStringForTest(row.TableIDs, "audit_extra") {
				t.Fatalf("注释里的表不该进入矩阵：%+v", row)
			}
		}
		// 同一条注释改成真建表：必须判多余。这一句是上一条的对照——证明上面
		// 不是「这条 SQL 根本没被读到」而是「注释被剥掉了」。
		code["db/migration/V002__extra.sql"] = "CREATE TABLE IF NOT EXISTS audit_extra (\n  id BIGINT PRIMARY KEY\n);\n"
		tr = BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		if d := tracebackDimOf(tr, ADTraceDimMigration); d.Status != ADTracebackExtra || !containsStringForTest(d.Extra, "audit_extra") {
			t.Fatalf("真建表必须判越界写库：%+v", d)
		}
	})
	t.Run("字符串字面量里的 // 不是注释（URL 照常保留）", func(t *testing.T) {
		code := tracebackCode()
		// 真实路由放在一行字符串常量之后：若把字符串里的 // 当注释，这一行后面的
		// 注册会被一并剥掉，路由就会误判成缺失。
		code["interfaces/httpapi/router.go"] = `package httpapi

import "net/http"

const docsURL = "http://example.com/api//accept"

func NewRouter() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/accept", func(w http.ResponseWriter, _ *http.Request) {})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {})
	return mux
}
`
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		if d := tracebackDimOf(tr, ADTraceDimRoute); d.Status != ADTracebackOK {
			t.Fatalf("URL 里的 // 不能当注释剥掉后面的注册：%+v", d)
		}
	})
}

// TestADTracebackIgnoresTestFiles 守「测试文件不算生产接线」：
//
// 生成的 Go 工程里 events 的测试本来就有 bus.Subscribe、router 的测试会真的发请求。
// 生产接线删掉、只剩测试里接过时，反查必须判缺 consumer / 缺路由，而不是通过。
func TestADTracebackIgnoresTestFiles(t *testing.T) {
	t.Run("生产接线删掉、只有 events_test.go 里有 Subscribe → 事件缺消费者，不通过", func(t *testing.T) {
		code := tracebackCode()
		delete(code, "interfaces/events/events.go")
		code["interfaces/events/events_test.go"] = `package events

import "testing"

func TestWire(t *testing.T) {
	bus := NewBus()
	_ = bus.Subscribe("accept.submitted", func(any) error { return nil })
	_ = bus.Publish("accept.submitted", nil)
}
`
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimEvent)
		if d.Status != ADTracebackMissing || !containsStringForTest(d.Missing, "accept.submitted") {
			t.Fatalf("测试里的订阅不能当生产接线，应判缺消费者：%+v", d)
		}
		if tr.Passed {
			t.Fatal("只有测试里接过时不得通过")
		}
	})
	t.Run("生产路由删掉、只有 router_test.go 里注册 → 路由缺失", func(t *testing.T) {
		code := tracebackCode()
		code["interfaces/httpapi/router.go"] = `package httpapi

import "net/http"

func NewRouter() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {})
	return mux
}
`
		code["interfaces/httpapi/router_test.go"] = `package httpapi

import "net/http"

func registerInTest(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/accept", func(w http.ResponseWriter, _ *http.Request) {})
}
`
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimRoute)
		if d.Status != ADTracebackMissing || !containsStringForTest(d.Missing, "POST /api/accept") {
			t.Fatalf("测试里注册的路由不能算挂上：%+v", d)
		}
	})
	t.Run("测试目录下的 SQL 不算迁移层", func(t *testing.T) {
		code := tracebackCode()
		delete(code, "db/migration/V001__init.sql")
		code["test/fixtures/schema.sql"] = "CREATE TABLE IF NOT EXISTS acceptance (\n  id BIGINT PRIMARY KEY,\n  state VARCHAR(32) NOT NULL\n);\n"
		tr := BuildADTraceback(tracebackInput(tracebackContract(), code, tracebackTest()))
		d := tracebackDimOf(tr, ADTraceDimMigration)
		if d.Status == ADTracebackOK || containsStringForTest(d.Extra, "acceptance") {
			t.Fatalf("测试夹具里的建表不能算生产迁移：%+v", d)
		}
	})
}
