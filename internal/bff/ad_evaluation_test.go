package bff

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// AD 设计独立评测的 HTTP 面（Gitee #IL48ZS T11）。
//
// 这一组守四件事，每条对应一个「页面或脚本可以糊弄过去」的入口：
//   - GET 读八维视图、固定核对项、失效状态与「能不能构建」；
//   - POST 只收评审判断：分数、摘要、独立性、席位从服务端读；
//   - 未签名会话 403；架构师自评 400；
//   - 真实链路：未评测时生成被拦（点名 code）→ 补一条通过的评测后放行 →
//     再改一版 AD 使评测失效 → 又被拦且点名 EVAL_STALE_AD。

// evalUnitFixture 准备一个登记过的单元 + 一版 v2 结构（走 confirm 入口，让服务端盖章）。
//
// 同时登记评测案例 case-001（Gitee #IL48ZS T13）：T13 起带 caseId 的评测要求案例
// 已登记，T11 的这些用例本来就带 caseId，所以夹具替它们把登记补齐。
func evalUnitFixture(t *testing.T) (*harness, string) {
	t.Helper()
	h := newHarness(t)
	registerUnit(t, h.st, "evalbpa")
	seedV2AD(t, h, "evalbpa")
	saveV2Structure(t, h, "evalbpa", evalDesign())
	registerEvalCase(t, h, "evalbpa", "case-001", "design_reference", "医美设计工作台")
	return h, "evalbpa"
}

// evalDesign 是 adV2Design 的一份「可满分」变体：把未标方向的接口补上方向。
//
// 为什么另造一份而不是改 adV2Design：那一份是工作台分组用的夹具，「未标方向单独成组」
// 正是它的断言对象。评测链路的夹具需要程序项全过，所以在这里补方向，不动原夹具。
func evalDesign() map[string]any {
	d := adV2Design()
	apis, _ := d["apis"].([]map[string]any)
	for _, a := range apis {
		if a["id"] == "API-002" {
			a["direction"] = "north_south"
		}
	}
	specs, _ := d["apiSpecs"].([]map[string]any)
	for _, a := range specs {
		if a["id"] == "ASPC-002" {
			a["direction"] = "north_south"
		}
	}
	// 第二条需求（查看结果）也要有验收场景与用例覆盖，否则 E 阶段判它没覆盖。
	d["useCases"] = append(d["useCases"].([]map[string]any), map[string]any{
		"id": "UC-002", "name": "查看结果", "actorIds": []string{"ACT-002"}, "requirementIds": []string{"REQ-002"},
	})
	d["acceptanceScenarios"] = append(d["acceptanceScenarios"].([]map[string]any), map[string]any{
		"id": "AT-002", "name": "查看结果", "given": "已验收", "when": "运行主管查看",
		"then": "返回验收结论，只读一次同一结论", "useCaseId": "UC-002", "requirementIds": []string{"REQ-002"},
	})
	d["traceLinks"] = append(d["traceLinks"].([]map[string]any),
		map[string]any{"fromType": "requirement", "fromId": "REQ-002", "toType": "useCase", "toId": "UC-002"},
		map[string]any{"fromType": "useCase", "fromId": "UC-002", "toType": "acceptanceScenario", "toId": "AT-002"},
		map[string]any{"fromType": "acceptanceScenario", "fromId": "AT-002", "toType": "aggregate", "toId": "AGG-001"},
		map[string]any{"fromType": "acceptanceScenario", "fromId": "AT-002", "toType": "table", "toId": "TBL-001"},
		map[string]any{"fromType": "acceptanceScenario", "fromId": "AT-002", "toType": "api", "toId": "API-002"},
	)
	d["decisions"] = evalDecisions()
	return d
}

// evalDesignNoDecisions 是 evalDesign 去掉决策记录的那一份（T11 复核的反向夹具）。
//
// 用法：「ADR 完整性真的在计分」这条用例先拿它证明「一条决策都没有的设计不通过」，
// 再补上 evalDecisions() 证明同一份判断下通过。它不参与其它用例，避免把「干净夹具」
// 的语义搞混。
func evalDesignNoDecisions() map[string]any {
	d := evalDesign()
	delete(d, "decisions")
	return d
}

// evalDecisions 是四类关键决策（各覆盖一个真实对象，取舍记录写全）。
//
// 为什么写全 options / choice / rationale：ADR-01 读 ValidateADDecisions，accepted 的
// 决策缺候选方案或理由会判 DECISION_INCOMPLETE；夹具要么写全，要么那一条就是 fail。
func evalDecisions() []map[string]any {
	return []map[string]any{
		{"id": "ADR-001", "kind": "pbc_boundary", "title": "验收独立成 PBC", "status": "accepted",
			"requirementIds": []string{"REQ-001"}, "affects": []string{"PBC-001"},
			"options": []map[string]any{{"id": "ADO-001-1", "name": "并入通知"}, {"id": "ADO-001-2", "name": "独立成 PBC"}},
			"choice":  "ADO-001-2", "rationale": "回指 REQ-001：提交与通知的变更节奏不同", "consequences": []string{"多一个部署单元"}},
		{"id": "ADR-002", "kind": "pbc_boundary", "title": "通知独立成 PBC", "status": "accepted",
			"requirementIds": []string{"REQ-001"}, "affects": []string{"PBC-002"},
			"options": []map[string]any{{"id": "ADO-002-1", "name": "并入验收"}, {"id": "ADO-002-2", "name": "独立成 PBC"}},
			"choice":  "ADO-002-2", "rationale": "回指 REQ-001：通知要独立扩缩容", "consequences": []string{"通过事件解耦"}},
		{"id": "ADR-003", "kind": "aggregate_consistency", "title": "验收单与状态同聚合", "status": "accepted",
			"requirementIds": []string{"REQ-001"}, "affects": []string{"AGG-001"},
			"options": []map[string]any{{"id": "ADO-003-1", "name": "拆两个聚合"}, {"id": "ADO-003-2", "name": "同聚合"}},
			"choice":  "ADO-003-2", "rationale": "回指 RUL-001：状态与单据必须同事务一致", "consequences": []string{"聚合偏大"}},
		{"id": "ADR-004", "kind": "data_ownership", "title": "验收库只归验收 PBC", "status": "accepted",
			"requirementIds": []string{"REQ-001"}, "affects": []string{"PBC-001", "DST-001", "TBL-001"},
			"options": []map[string]any{{"id": "ADO-004-1", "name": "共享库"}, {"id": "ADO-004-2", "name": "独享库"}},
			"choice":  "ADO-004-2", "rationale": "回指 REQ-002：结论只由验收侧写", "consequences": []string{"通知侧只读副本"}},
	}
}

// evalViewOf 读评测视图。
func evalViewOf(t *testing.T, h *harness, unit string, role Role) map[string]any {
	t.Helper()
	resp, out := h.do(t, http.MethodGet, "/api/artifacts/ad-evaluation?pbc="+unit, nil, role)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读评测视图：%d %v", resp.StatusCode, out)
	}
	return out
}

// evalJudgmentsPass 给全部 review 项填「通过」（程序项不吃判断）。
func evalJudgmentsPass() []map[string]any {
	out := []map[string]any{}
	for _, c := range domain.ADEvaluationChecks() {
		if c.Mode != domain.ADEvaluationModeReview {
			continue
		}
		out = append(out, map[string]any{"checkId": c.ID, "verdict": "pass", "reason": "评审通过"})
	}
	return out
}

// postEvaluation 落一条评测记录。
func postEvaluation(t *testing.T, h *harness, unit, etag string, judgments []map[string]any, role Role) (int, map[string]any) {
	t.Helper()
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, map[string]any{
		"caseId": "case-001", "note": "第一轮", "expected": etag, "judgments": judgments,
	}, role)
	return resp.StatusCode, out
}

// TestADEvaluationViewReadsServerSideConclusions 守 GET：八维、固定清单、结论都在服务端。
func TestADEvaluationViewReadsServerSideConclusions(t *testing.T) {
	h, unit := evalUnitFixture(t)
	out := evalViewOf(t, h, unit, RolePA)

	if out["available"] != true {
		t.Fatalf("有 v2 结构时视图应可评测：%v", out)
	}
	dims, _ := out["dimensions"].([]any)
	if len(dims) != 8 {
		t.Fatalf("应给八个维度：%v", out["dimensions"])
	}
	checks, _ := out["checks"].([]any)
	if len(checks) != len(domain.ADEvaluationChecks()) {
		t.Fatalf("核对项清单应来自服务端注册表：%d 条", len(checks))
	}
	gate, _ := out["gate"].(map[string]any)
	if gate["applicable"] != true || gate["passed"] != false {
		t.Fatalf("没有评测时 gate 应判不可构建：%v", gate)
	}
	if !strings.Contains(out["summary"].(string), "不可构建") {
		t.Fatalf("摘要要说清不可构建：%v", out["summary"])
	}
	if out["canReview"] != true {
		t.Fatalf("已签名会话应能落记录：%v", out["reviewBlocked"])
	}
	// 未给结论的 review 项要逐项点名（页面高亮用）。
	unjudged, _ := out["unjudged"].([]any)
	if len(unjudged) != lenOutReviewChecks() {
		t.Fatalf("未给结论的 review 项应逐项点名：%v", unjudged)
	}
}

// lenOutReviewChecks 数是 review 项。
func lenOutReviewChecks() int {
	n := 0
	for _, c := range domain.ADEvaluationChecks() {
		if c.Mode == domain.ADEvaluationModeReview {
			n++
		}
	}
	return n
}

// TestADEvaluationPostIgnoresSelfReportedValues 守 POST 不接受自报分数/摘要/独立性。
func TestADEvaluationPostIgnoresSelfReportedValues(t *testing.T) {
	h, unit := evalUnitFixture(t)
	view := evalViewOf(t, h, unit, RolePA)
	// 请求体塞满自报值：服务端一个都不读。
	body := map[string]any{
		"caseId": "case-001", "expected": view["etag"],
		"judgments": evalJudgmentsPass(),
		// 自报一个明显不是服务端会算出来的值：如果被采信，返回的分数就会是 12。
		"total": 12, "passed": false, "reviewer": map[string]any{"name": "x-architect", "signed": true},
		"binding": map[string]any{"adDigest": "sha256:forged"},
	}
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, body, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("正常请求应落记录：%d %v", resp.StatusCode, out)
	}
	if total, _ := out["total"].(float64); total == 12 {
		t.Fatalf("请求体自报的分数不得被采信：%v", out)
	}
	// 回读：记录里的评审人是会话角色，不是请求体里的 x-architect。
	view = evalViewOf(t, h, unit, RolePA)
	rec, _ := view["record"].(map[string]any)
	reviewer, _ := rec["reviewer"].(map[string]any)
	if reviewer["seat"] != "PA" || reviewer["signed"] != true {
		t.Fatalf("评审人必须来自会话：%v", reviewer)
	}
	if rec["id"] != "EV-evalbpa-1" {
		t.Fatalf("第一条评测 ID 应为 EV-evalbpa-1：%v", rec["id"])
	}
}

// TestADEvaluationRequiresSignedSession 守权限：未签名 403，架构师自评 400。
func TestADEvaluationRequiresSignedSession(t *testing.T) {
	h, unit := evalUnitFixture(t)
	// GET：未签名拿不到（与其它写入口同一动作权限）。
	resp, _ := h.do(t, http.MethodGet, "/api/artifacts/ad-evaluation?pbc="+unit, nil, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未签名会话读评测应 403，实际 %d", resp.StatusCode)
	}
	// POST：未签名 403。
	view := evalViewOf(t, h, unit, RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, map[string]any{
		"caseId": "case-001", "expected": view["etag"], "judgments": evalJudgmentsPass(),
	}, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未签名会话落评测应 403，实际 %d %v", resp.StatusCode, out)
	}
	// 防线二：设计运行归口是 x-architect 时，任何以它名义的评审记录都要拒。
	// 这里直接测领域函数（BFF 的评审人姓名来自会话、目前为空；席位是角色，
	// 这条路径在领域层被守卫，见 TestADEvaluationReviewerIndependence）。
	if issues := domain.ValidateADEvaluationReviewer(
		domain.ADEvaluationReviewer{Name: "x-architect", Seat: "SA", Signed: true}, "x-architect"); len(issues) == 0 {
		t.Fatal("x-architect 不能自评放行")
	}
}

// TestADEvaluationDecisionsHTTP 守 T11 复核的两条：ADR 缺口参与计分并拦构建，
// 问题对象给稳定 ID。走真实 HTTP（GET/POST + GenArtifacts），不是纯函数。
//
// 三步：
//  1. 一条决策都没有的 v2 设计：评测不通过、点名 ADR-02、生成被拦（错误里带
//     AD_EVALUATION_*）；
//  2. 补四类决策（affects 指向真实对象）后重评：通过、可构建、genOnce 放行；
//  3. 读回逐项结论：ADR-02 的证据原样转述覆盖诊断的 code，问题对象是稳定 ID。
func TestADEvaluationDecisionsHTTP(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "evalbpa")
	seedV2AD(t, h, "evalbpa")
	registerEvalCase(t, h, "evalbpa", "case-001", "design_reference", "医美设计工作台")
	unit := "evalbpa"
	saveV2Structure(t, h, unit, evalDesignNoDecisions())
	acts := &wf.Activities{D: wf.Deps{Log: h.st, Exec: &stubDocExec{}}}

	view := evalViewOf(t, h, unit, RolePA)
	code, out := postEvaluation(t, h, unit, view["etag"].(string), evalJudgmentsPass(), RolePA)
	if code != http.StatusCreated {
		t.Fatalf("落评测：%d %v", code, out)
	}
	if passed, _ := out["passed"].(bool); passed {
		t.Fatalf("没有决策记录的设计不得通过评测：%v", out)
	}
	reasons, _ := out["reasons"].([]any)
	if !jsonHasPrefix(reasons, domain.CodeEvaluationBlockingItems) {
		t.Fatalf("不通过的原因要点名阻断：%v", reasons)
	}
	res := genOnce(t, acts, unit)
	if res.OK || !strings.Contains(res.Detail, "AD_EVALUATION_") {
		t.Fatalf("评测不通过时生成必须被拦并点名 AD_EVALUATION_*：%+v", res)
	}

	// 2) 补四类决策后重评。
	saveV2Structure(t, h, unit, evalDesign())
	authorizeAD(t, h, unit)
	view = evalViewOf(t, h, unit, RolePA)
	code, out = postEvaluation(t, h, unit, view["etag"].(string), evalJudgmentsPass(), RolePA)
	if code != http.StatusCreated {
		t.Fatalf("重评：%d %v", code, out)
	}
	if passed, _ := out["passed"].(bool); !passed {
		t.Fatalf("补四类决策后应通过：%v", out)
	}
	if total, _ := out["total"].(float64); total < 90 {
		t.Fatalf("通过时总分应 ≥ 90：%v", total)
	}
	view = evalViewOf(t, h, unit, RolePA)
	gate, _ := view["gate"].(map[string]any)
	if gate["passed"] != true {
		t.Fatalf("有通过且未失效的评测后应可构建：%v", gate)
	}
	if res := genOnce(t, acts, unit); !res.OK {
		t.Fatalf("评测通过后应放行：%+v", res)
	}

	// 3) 逐项结论：补决策后 ADR-02 通过；更早那条失败记录仍可读，ADR-02 在其中 fail、
	//    证据原样转述覆盖诊断、问题对象是真实稳定 ID——评测历史只追加、不改写。
	item := evalRecordItem(t, view, "ADR-02")
	if item["verdict"] != "pass" {
		t.Fatalf("四类决策都写了，ADR-02 应通过：%v", item)
	}
	old := evalRecordItem(t, map[string]any{"record": evalHistoryRecord(t, h, unit, 0)}, "ADR-02")
	if old["verdict"] != "fail" || old["blocking"] != true {
		t.Fatalf("更早那条评测里 ADR-02 必须留在 fail 且阻断：%v", old)
	}
	evidence, _ := old["evidence"].([]any)
	if !jsonContainsSubstring(evidence, domain.CodeDecisionPBCBoundaryMissing+" @ pbcs[0]") {
		t.Fatalf("证据要原样转述覆盖判据的 code 与路径：%v", evidence)
	}
	objects, _ := old["objects"].([]any)
	if len(objects) == 0 || !jsonAnyEquals(objects, "PBC-001") {
		t.Fatalf("问题对象要给稳定 ID（PBC-001），实际 %v", objects)
	}
	// 不通过的理由里要点名 ADR-02：页面横幅与回执都靠它说清「缺的是决策记录」。
	// 这里读的是那条记录的 blocking 清单（item.blocking 只是布尔标记，不是清单）。
	blocking := evalRecordBlocking(t, evalHistoryRecord(t, h, unit, 0))
	if !jsonBlockingHas(blocking, "ADR-02") {
		t.Fatalf("阻断清单要点名 ADR-02：%v", blocking)
	}
	for _, raw := range objects {
		if o, _ := raw.(string); !strings.Contains(o, "-") {
			t.Fatalf("问题对象必须是稳定 ID 或定位，不能是类别名：%v", objects)
		}
	}
}

// TestADEvaluationObjectsHTTP 守「问题对象」列在真实 HTTP 里给出稳定 ID。
//
// 让索引引用一列表里没有的列（INDEX_COLUMN_UNKNOWN，提示级）：PHY-02 必须 fail，
// 且问题对象是 IDX-001——不是空，也不是 tables[0].indexes[0] 这样的路径。
// 为什么不用「表没关联聚合」：那是阻断级诊断，确认结构时就会被拦下，走不到评测。
func TestADEvaluationObjectsHTTP(t *testing.T) {
	h, unit := evalUnitFixture(t)
	d := evalDesign()
	tables := d["tables"].([]map[string]any)
	tables[0]["indexes"] = []map[string]any{{"id": "IDX-001", "name": "idx_state", "columns": []string{"state_v2"}}}
	saveV2Structure(t, h, unit, d)
	view := evalViewOf(t, h, unit, RolePA)
	code, out := postEvaluation(t, h, unit, view["etag"].(string), evalJudgmentsPass(), RolePA)
	if code != http.StatusCreated {
		t.Fatalf("落评测：%d %v", code, out)
	}
	view = evalViewOf(t, h, unit, RolePA)
	item := evalRecordItem(t, view, "PHY-02")
	if item["verdict"] != "fail" {
		t.Fatalf("索引引用不存在的列应判 PHY-02 fail：%v", item)
	}
	objects, _ := item["objects"].([]any)
	if len(objects) == 0 || objects[0] != "IDX-001" {
		t.Fatalf("问题对象要给稳定 ID（IDX-001），实际 %v", objects)
	}
}

// evalRecordItem 从视图里取最新一条评测的某个核对项。
func evalRecordItem(t *testing.T, view map[string]any, checkID string) map[string]any {
	t.Helper()
	rec, _ := view["record"].(map[string]any)
	items, _ := rec["items"].([]any)
	for _, raw := range items {
		it, _ := raw.(map[string]any)
		if it["checkId"] == checkID {
			return it
		}
	}
	t.Fatalf("记录里没有核对项 %s", checkID)
	return nil
}

// evalHistoryRecord 读某一版历史评测（按账本顺序的下标），用于对照更早那一条。
func evalHistoryRecord(t *testing.T, h *harness, unit string, idx int) map[string]any {
	t.Helper()
	view := evalViewOf(t, h, unit, RolePA)
	hist, _ := view["history"].([]any)
	if idx < 0 || idx >= len(hist) {
		t.Fatalf("历史只有 %d 条，取不到第 %d 条", len(hist), idx)
	}
	rec, _ := hist[idx].(map[string]any)
	return rec
}

// evalRecordBlocking 取一条记录的阻断清单。
func evalRecordBlocking(t *testing.T, rec map[string]any) []any {
	t.Helper()
	out, _ := rec["blocking"].([]any)
	return out
}

// jsonBlockingHas 判阻断清单里有没有某个核对项。
func jsonBlockingHas(blocking []any, checkID string) bool {
	for _, raw := range blocking {
		b, _ := raw.(map[string]any)
		if b["checkId"] == checkID {
			return true
		}
	}
	return false
}

// jsonAnyEquals 判字符串数组里有没有某个值。
func jsonAnyEquals(in []any, want string) bool {
	for _, raw := range in {
		if s, _ := raw.(string); s == want {
			return true
		}
	}
	return false
}

// jsonContainsSubstring 判字符串数组里有没有包含某片段的一项。
func jsonContainsSubstring(in []any, needle string) bool {
	for _, raw := range in {
		if s, _ := raw.(string); strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

// jsonHasPrefix 判字符串数组里有没有以某前缀开头的一项（原因形如「CODE：…」）。
func jsonHasPrefix(in []any, prefix string) bool {
	for _, raw := range in {
		if s, _ := raw.(string); strings.HasPrefix(s, prefix+"：") {
			return true
		}
	}
	return false
}

// TestADEvaluationHTTPGateLifecycle 是端到端的真实链路：
//
//	未评测 → 生成被拦（点名 AD_EVALUATION_REQUIRED）
//	→ 补一条 90+ 零阻断的评测 → 放行
//	→ 再改一版 AD 内容使评测失效 → 又被拦且点名 EVAL_STALE_AD。
//
// 这里的「生成」走 workfl 入口的 GenArtifacts（与 HTTP 写全链路同一本账）。
func TestADEvaluationHTTPGateLifecycle(t *testing.T) {
	h, unit := evalUnitFixture(t)
	acts := &wf.Activities{D: wf.Deps{Log: h.st, Exec: &stubDocExec{}}}

	// 1) 未评测：拦。
	res := genOnce(t, acts, unit)
	if res.OK || !strings.Contains(res.Detail, domain.CodeADEvaluationRequired) {
		t.Fatalf("未评测时生成必须被拦：%+v", res)
	}

	// 2) 落一条评测。为了让它是「通过」的，review 项全部 pass；程序项由服务端自己跑
	//    （adV2Design 的接口都标了方向、实体有字段，程序项应当全过或只差少量提示项）。
	view := evalViewOf(t, h, unit, RolePA)
	code, out := postEvaluation(t, h, unit, view["etag"].(string), evalJudgmentsPass(), RolePA)
	if code != http.StatusCreated {
		t.Fatalf("落评测：%d %v", code, out)
	}
	passed, _ := out["passed"].(bool)
	total, _ := out["total"].(float64)
	if !passed || total < 90 || out["blocking"] != float64(0) || len(out["unverified"].([]any)) != 0 {
		t.Fatalf("这条评测应当通过且零阻断：%v", out)
	}
	// 3) 放行。
	res = genOnce(t, acts, unit)
	if !res.OK {
		t.Fatalf("有通过且未失效的评测时应放行：%+v", res)
	}

	// 4) 确认一版内容不同的 AD（改了一条需求的标题）：评测绑定的是旧摘要 → 失效。
	//
	// 为什么走「确认」而不是「编辑」：编辑会同时清掉授权（content-changed），生成会先被
	// 授权闸拦下，就证明不了「评测失效」这一条。确认一版新结构、重新过授权闸，才是
	// 「授权仍然成立、但评测对不上」的真实路径。
	changed := evalDesign()
	reqs := changed["requirements"].([]map[string]any)
	reqs[0]["title"] = "提交完工申请（含分包）"
	saveV2Structure(t, h, unit, changed)
	// 确认新内容会触发「内容变更自动撤销授权」（迁移口径的撤销指向 ADG-<unit>-legacy），
	// 所以这里必须重新授权——否则生成会先被授权闸拦下，证明不了评测失效这一条。
	authorizeAD(t, h, unit)

	after := evalViewOf(t, h, unit, RolePA)
	gate, _ := after["gate"].(map[string]any)
	if gate["passed"] == true {
		t.Fatalf("AD 改动后评测必须失效：%v", gate)
	}
	stale, _ := gate["stale"].([]any)
	if len(stale) == 0 {
		t.Fatalf("失效原因要逐份点名：%v", gate)
	}
	first, _ := stale[0].(map[string]any)
	if first["code"] != domain.CodeEvaluationStaleAD {
		t.Fatalf("应点名 EVAL_STALE_AD：%v", stale)
	}
	// 5) 再生成：又被拦，且点名失效。
	res = genOnce(t, acts, unit)
	if res.OK || !strings.Contains(res.Detail, domain.CodeADEvaluationStale) {
		t.Fatalf("评测失效后生成必须被拦并点名 AD_EVALUATION_STALE：%+v", res)
	}
}

// genOnce 跑一次 GenArtifacts（用 registered 单元，执行器只产出文档）。
func genOnce(t *testing.T, acts *wf.Activities, unit string) wf.StepResult {
	t.Helper()
	u := wf.UnitInfo{ID: unit, Name: unit, Kind: "pbc"}
	res, err := acts.GenArtifacts(t.Context(), wf.StepInput{
		Input: wf.Input{ItemID: "US-01", PBC: unit, Title: "提交验收", Type: "new", Unit: &u},
		Step:  0, OpID: "op/eval-" + unit,
	})
	if err != nil {
		t.Fatalf("GenArtifacts：%v", err)
	}
	return res
}

// stubDocExec 只产出文档，不产出代码（评测闸在生成任何制品之前就已判过）。
type stubDocExec struct{}

func (stubDocExec) Doc(_ context.Context, in wf.GenerationInput, t domain.Artifact) (string, error) {
	return "# " + string(t) + "\n", nil
}

func (stubDocExec) Code(_ context.Context, in wf.GenerationInput) (map[string]string, error) {
	return map[string]string{"main.go": "package main\n"}, nil
}

func (stubDocExec) Acceptances(_ context.Context, u wf.UnitInfo, title, change string) []domain.Check {
	return nil
}

func (stubDocExec) Test(_ context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, plan ...*domain.ExecutionPlan) (wf.TestOut, error) {
	return wf.TestOut{}, nil
}

func (stubDocExec) Build(_ context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, plan ...*domain.ExecutionPlan) (wf.BuildOut, error) {
	return wf.BuildOut{}, nil
}

func (stubDocExec) Deploy(_ context.Context, pbc, env, commit, digest string, binary bool, plan ...*domain.ExecutionPlan) (wf.DeployResult, error) {
	return wf.DeployResult{}, nil
}
