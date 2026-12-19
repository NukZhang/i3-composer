package bff

import (
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// AD 三轮评测的案例登记与跨轮比较（Gitee #IL48ZS T13）。
//
// 这一组守六件事，每条都对应一个「写错了会让盲测变成自欺」的入口：
//   - 登记：摘要、封存摘要、是否用过都由服务端按内容算，请求体自报不采信；
//   - 盲测 + 已用过被拒（EVAL_CASE_BLIND_TUNED）；
//   - 封存缺关键路径或拒绝/异常被拒（EVAL_CASE_SEAL_MISSING）；
//   - 断言 ID 重复被拒（EVAL_CASE_ASSERTION_DUPLICATE）；
//   - 评测带未登记案例被拒（EVAL_CASE_NOT_REGISTERED），没有 caseId 的旧请求照旧放行；
//   - 模型 / Skill 升级后评测被要求按回归重跑（EVAL_CASE_REGRESSION_REQUIRED），
//     回归指向不存在或不属于该案例的记录被拒（EVAL_CASE_REGRESSION_UNKNOWN）。
//
// 全部走真实 HTTP（harness 的 httptest 服务），不是直接调处理函数。

// registerEvalCase 登记一个案例（默认带一段 BRD 正文，避免依赖项目 BRD）。
func registerEvalCase(t *testing.T, h *harness, unit, id, kind, source string) map[string]any {
	t.Helper()
	return registerEvalCaseBody(t, h, unit, map[string]any{
		"id": id, "name": id, "kind": kind, "source": source,
		"brdVersion": "v1.0", "brdText": "# 需求\n- " + id + " 的业务需求",
	})
}

// registerEvalCaseBody 按给定请求体登记，返回响应体（失败直接终止用例）。
func registerEvalCaseBody(t *testing.T, h *harness, unit string, body map[string]any) map[string]any {
	t.Helper()
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-eval-cases?pbc="+unit, body, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("登记案例：%d %v", resp.StatusCode, out)
	}
	return out
}

// evalCaseViewOf 读案例视图。
func evalCaseViewOf(t *testing.T, h *harness, unit string, role Role) map[string]any {
	t.Helper()
	resp, out := h.do(t, http.MethodGet, "/api/artifacts/ad-eval-cases?pbc="+unit, nil, role)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读案例视图：%d %v", resp.StatusCode, out)
	}
	return out
}

// blindAssertions 是一组够盲测用的封存断言：一条关键路径 + 一条拒绝。
func blindAssertions() []map[string]any {
	return []map[string]any{
		{"id": "SA-01", "kind": "critical_path", "statement": "新订单提交后进入待审核", "expectation": "状态由草稿变为待审核"},
		{"id": "SA-02", "kind": "rejection", "statement": "重复提交同一订单", "expectation": "第二次提交被拒，返回重复受理原因"},
	}
}

// TestADEvalCaseRegisterComputesServerSide 守登记：摘要是服务端按正文算的，自报值不采信。
func TestADEvalCaseRegisterComputesServerSide(t *testing.T) {
	h, unit := evalUnitFixture(t)
	body := map[string]any{
		"id": "case-002", "name": "脱敏业务 BRD", "kind": "business_brd", "source": "某医院提供",
		"brdVersion": "v2.0", "brdText": "# 需求\n- 分诊与叫号",
		// 自报的摘要与「已用过」：服务端一律按内容与账本算。
		"brdDigest": "sha256:forged", "tuned": false, "model": "self-reported-model",
	}
	out := registerEvalCaseBody(t, h, unit, body)
	want := domain.ADBRDDigest("# 需求\n- 分诊与叫号")
	if out["brdDigest"] != want {
		t.Fatalf("BRD 摘要必须由服务端按正文算：%v（期望 %s）", out["brdDigest"], want)
	}
	view := evalCaseViewOf(t, h, unit, RolePA)
	cases, _ := view["cases"].([]any)
	var found map[string]any
	for _, raw := range cases {
		item, _ := raw.(map[string]any)
		c, _ := item["case"].(map[string]any)
		if c["id"] == "case-002" {
			found = item
			break
		}
	}
	if found == nil {
		t.Fatalf("登记后视图里应出现 case-002：%v", view["cases"])
	}
	c, _ := found["case"].(map[string]any)
	if c["model"] == "self-reported-model" {
		t.Fatalf("环境证据不得来自请求体：%v", c)
	}
	if c["brdDigest"] != want {
		t.Fatalf("视图里的摘要应为服务端算的值：%v", c)
	}
}

// TestADEvalCaseBlindTunedRejected 守「已用于调教的案例不能充当盲测」。
//
// 两步：先证明「盲测 + 封存完整」能登记；再把同一份 BRD 用于评测（BRD 摘要进入
// 评测绑定），于是它「已经用过」，再登记成 blind 必须被拒。
func TestADEvalCaseBlindTunedRejected(t *testing.T) {
	h, unit := evalUnitFixture(t)
	// 1) 盲测案例登记成功。
	text := "# 新行业需求\n- 设备巡检申报"
	out := registerEvalCaseBody(t, h, unit, map[string]any{
		"id": "case-blind", "name": "新行业盲测", "kind": "blind", "source": "独立评审人",
		"brdVersion": "v1.0", "brdText": text, "assertions": blindAssertions(),
	})
	if out["blind"] != true {
		t.Fatalf("封存完整且未用过的盲测案例应算盲测：%v", out)
	}

	// 2) 领域层同样判：盲测 + 已用过 → EVAL_CASE_BLIND_TUNED。
	tuned := domain.NewADEvalCase(domain.ADEvalCaseInput{
		ID: "case-blind", Kind: domain.ADEvalCaseKindBlind, BRDText: text,
		Assertions: []domain.ADSealedAssertion{
			{ID: "SA-01", Kind: domain.ADEvalAssertionCriticalPath, Statement: "a", Expectation: "b"},
			{ID: "SA-02", Kind: domain.ADEvalAssertionRejection, Statement: "c", Expectation: "d"},
		},
		Tuned: true, TunedReason: "评测记录 EV-foo-1 用的就是这份 BRD",
	})
	if !hasEvalCode(domain.ValidateADEvalCase(tuned), domain.CodeEvalCaseBlindTuned) {
		t.Fatalf("盲测 + 已用过必须报 %s：%+v", domain.CodeEvalCaseBlindTuned, domain.ValidateADEvalCase(tuned))
	}
}

// TestADEvalCaseSealIncompleteRejected 守「盲测缺关键路径或缺拒绝/异常断言被拒」。
func TestADEvalCaseSealIncompleteRejected(t *testing.T) {
	h, unit := evalUnitFixture(t)
	// 只有关键路径：缺拒绝/异常。
	_, out := h.do(t, http.MethodPost, "/api/artifacts/ad-eval-cases?pbc="+unit, map[string]any{
		"id": "case-half", "kind": "blind", "brdText": "# 需求\n- 缺负向断言",
		"assertions": []map[string]any{
			{"id": "SA-01", "kind": "critical_path", "statement": "主流程", "expectation": "成功"},
		},
	}, RolePA)
	if !strings.Contains(errString(out), domain.CodeEvalCaseSealMissing) {
		t.Fatalf("缺拒绝/异常断言应被拒并点名 %s：%v", domain.CodeEvalCaseSealMissing, out)
	}
	// 只有拒绝、没有关键路径：同样被拒。
	_, out = h.do(t, http.MethodPost, "/api/artifacts/ad-eval-cases?pbc="+unit, map[string]any{
		"id": "case-half2", "kind": "blind", "brdText": "# 需求\n- 缺关键路径",
		"assertions": []map[string]any{
			{"id": "SA-01", "kind": "exception", "statement": "异常", "expectation": "回滚"},
		},
	}, RolePA)
	if !strings.Contains(errString(out), domain.CodeEvalCaseSealMissing) {
		t.Fatalf("缺关键路径断言应被拒并点名 %s：%v", domain.CodeEvalCaseSealMissing, out)
	}
	// 非盲测案例不要求封存：业务 BRD 案例没有断言也能登记。
	registerEvalCase(t, h, unit, "case-brd", "business_brd", "脱敏 BRD")
}

// TestADEvalCaseAssertionDuplicateRejected 守断言 ID 重复被拒。
func TestADEvalCaseAssertionDuplicateRejected(t *testing.T) {
	h, unit := evalUnitFixture(t)
	_, out := h.do(t, http.MethodPost, "/api/artifacts/ad-eval-cases?pbc="+unit, map[string]any{
		"id": "case-dup", "kind": "blind", "brdText": "# 需求\n- 断言重号",
		"assertions": []map[string]any{
			{"id": "SA-01", "kind": "critical_path", "statement": "主流程", "expectation": "成功"},
			{"id": "SA-01", "kind": "rejection", "statement": "重复提交", "expectation": "被拒"},
		},
	}, RolePA)
	if !strings.Contains(errString(out), domain.CodeEvalCaseAssertionDuplicate) {
		t.Fatalf("断言 ID 重复应被拒并点名 %s：%v", domain.CodeEvalCaseAssertionDuplicate, out)
	}
}

// TestADEvaluationCaseGatesHTTP 守评测写入的三条案例校验（真实 HTTP）。
func TestADEvaluationCaseGatesHTTP(t *testing.T) {
	h, unit := evalUnitFixture(t)

	// 1) 未登记的案例：400 并点名。
	view := evalViewOf(t, h, unit, RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, map[string]any{
		"caseId": "case-nope", "expected": view["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(errString(out), domain.CodeEvalCaseNotRegistered) {
		t.Fatalf("未登记案例应 400 并点名 %s：%d %v", domain.CodeEvalCaseNotRegistered, resp.StatusCode, out)
	}

	// 2) 没有 caseId 的旧请求照旧放行（T11 兼容），记录上显式「不算盲测」。
	view = evalViewOf(t, h, unit, RolePA)
	resp, out = h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, map[string]any{
		"expected": view["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("没有 caseId 的旧请求应放行：%d %v", resp.StatusCode, out)
	}
	if s, _ := out["case"].(string); !strings.Contains(s, "不算盲测") {
		t.Fatalf("没有 caseId 时要显式说不算盲测：%v", out["case"])
	}

	// 3) 升级模型后，带登记案例的评测被要求回归；补 regressionOf 后放行。
	//
	// 先按登记时的环境跑一轮（model-a），这是「基线记录」；再让设计运行记成 model-b，
	// 于是后续评测与案例登记对不上，必须按回归重跑并指向那条基线。
	seedDesignRunWithModel(t, h, unit, "model-a", "skill-1", "spec-1")
	reg := domain.NewADEvalCase(domain.ADEvalCaseInput{
		ID: "case-model", Kind: domain.ADEvalCaseKindBusinessBRD, BRDText: "# 需求\n- 模型升级",
		Model: "model-a", SkillVersion: "skill-1", SpecVersion: "spec-1",
	})
	if _, err := h.st.Append(t.Context(), unit, "ad.eval.case.registered", "PA", reg); err != nil {
		t.Fatal(err)
	}
	view = evalViewOf(t, h, unit, RolePA)
	resp, out = h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, map[string]any{
		"caseId": "case-model", "round": 1, "expected": view["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("基线评测（环境与登记一致）应放行：%d %v", resp.StatusCode, out)
	}
	seedDesignRunWithModel(t, h, unit, "model-b", "skill-1", "spec-1")
	view = evalViewOf(t, h, unit, RolePA)
	resp, out = h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, map[string]any{
		"caseId": "case-model", "expected": view["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(errString(out), domain.CodeEvalCaseRegressionRequired) {
		t.Fatalf("模型升级后应要求回归并点名 %s：%d %v", domain.CodeEvalCaseRegressionRequired, resp.StatusCode, out)
	}
	// 回归指向不存在的记录：同样被拒（不能把「回归」当成免费通行证）。
	resp, out = h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, map[string]any{
		"caseId": "case-model", "regressionOf": "EV-nope-9", "expected": view["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(errString(out), domain.CodeEvalCaseRegressionUnknown) {
		t.Fatalf("回归指向不存在的记录应 400 并点名 %s：%d %v", domain.CodeEvalCaseRegressionUnknown, resp.StatusCode, out)
	}
	// 指向真实存在的同案例旧记录：放行。
	oldID := evalFirstRecordID(t, h, unit, "case-model")
	resp, out = h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, map[string]any{
		"caseId": "case-model", "regressionOf": oldID, "round": 2,
		"expected": view["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("回归指向真实旧记录应放行：%d %v", resp.StatusCode, out)
	}
	if out["round"] != float64(2) || out["regressionOf"] != oldID {
		t.Fatalf("回执要带回轮次与回归指向：%v", out)
	}
}

// TestADEvalCaseRoundTraceHTTP 守轮次表：登记 → 首轮评测 → 修正后再评 → 升级回归。
func TestADEvalCaseRoundTraceHTTP(t *testing.T) {
	h, unit := evalUnitFixture(t)
	registerEvalCase(t, h, unit, "case-round", "design_reference", "参考原型")

	// 首轮：先落一条不通过的（去掉决策记录会让 ADR-02 失败）。
	saveV2Structure(t, h, unit, evalDesignNoDecisions())
	view := evalViewOf(t, h, unit, RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, map[string]any{
		"caseId": "case-round", "round": 1, "expected": view["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("首轮评测：%d %v", resp.StatusCode, out)
	}
	firstScore, _ := out["total"].(float64)

	// 修正后：补上四类决策再评一次（返工，不是回归）。
	saveV2Structure(t, h, unit, evalDesign())
	authorizeAD(t, h, unit)
	view = evalViewOf(t, h, unit, RolePA)
	resp, out = h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, map[string]any{
		"caseId": "case-round", "round": 2, "expected": view["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("修正后评测：%d %v", resp.StatusCode, out)
	}
	revisedScore, _ := out["total"].(float64)

	// 升级回归：模型换了，指向首轮记录重跑。
	seedDesignRunWithModel(t, h, unit, "model-b", "", "")
	view = evalViewOf(t, h, unit, RolePA)
	rows, _ := view["history"].([]any)
	firstID, _ := rows[0].(map[string]any)["id"].(string)
	resp, out = h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, map[string]any{
		"caseId": "case-round", "round": 3, "regressionOf": firstID,
		"expected": view["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("升级回归评测：%d %v", resp.StatusCode, out)
	}

	// 读案例视图：轮次表要给出首轮 / 修正后 / 返工次数 / 回归轮次；澄清判不了。
	cv := evalCaseViewOf(t, h, unit, RolePA)
	item := evalCaseItemOf(t, cv, "case-round")
	trace, _ := item["trace"].(map[string]any)
	if fs, _ := trace["firstScore"].(float64); fs != firstScore {
		t.Fatalf("首轮得分应为 %.2f，实际 %v", firstScore, trace["firstScore"])
	}
	revised, _ := trace["revised"].([]any)
	if len(revised) != 1 {
		t.Fatalf("修正后得分应有一条（返工一次）：%v", revised)
	}
	if r, _ := revised[0].(map[string]any); r["score"] != revisedScore {
		t.Fatalf("修正后得分应为 %.2f，实际 %v", revisedScore, r["score"])
	}
	if rework, _ := trace["rework"].(float64); rework != 1 {
		t.Fatalf("返工次数应为 1：%v", trace["rework"])
	}
	if trace["regression"] != true {
		t.Fatalf("应标出升级回归：%v", trace)
	}
	if rounds, _ := trace["regressionRounds"].([]any); len(rounds) != 1 || rounds[0] != float64(3) {
		t.Fatalf("回归轮次应为第 3 轮：%v", trace["regressionRounds"])
	}
	if known, ok := trace["clarificationsKnown"].(bool); !ok || known {
		t.Fatalf("澄清次数应判不了（known=false），不补零：%v", trace["clarificationsKnown"])
	}
	if s, _ := trace["summary"].(string); !strings.Contains(s, "澄清判不了") {
		t.Fatalf("摘要要说清澄清判不了：%v", trace["summary"])
	}
	// 句子：属于哪个案例、不是盲测、第几轮、是不是回归。
	if s, _ := item["sentence"].(string); !strings.Contains(s, "case-round") || !strings.Contains(s, "不是盲测") {
		t.Fatalf("案例句要写清案例与盲测口径：%v", item["sentence"])
	}
}

// TestADEvalCaseLegacyEvaluationUnregistered 守「历史评测的 CaseID 没有登记」也看得到。
func TestADEvalCaseLegacyEvaluationUnregistered(t *testing.T) {
	h, unit := evalUnitFixture(t)
	// 没有 caseId 的旧请求先落一条（它不产生案例 ID）。
	view := evalViewOf(t, h, unit, RolePA)
	if code, out := postEvaluation(t, h, unit, view["etag"].(string), evalJudgmentsPass(), RolePA); code != http.StatusCreated {
		t.Fatalf("落旧评测：%d %v", code, out)
	}
	// 直接把一条「带自由文本 CaseID」的评测追加进账本（模拟 T11 历史）。
	traced := eulLegacyEvaluation(unit, "case-legacy", "EV-"+unit+"-9")
	if _, err := h.st.Append(t.Context(), unit, "ad.evaluation.recorded", "PA", traced); err != nil {
		t.Fatal(err)
	}
	cv := evalCaseViewOf(t, h, unit, RolePA)
	unreg, _ := cv["unregistered"].([]any)
	found := false
	for _, raw := range unreg {
		if raw == "case-legacy" {
			found = true
		}
	}
	if !found {
		t.Fatalf("未登记的案例 ID 应单独列出：%v", cv["unregistered"])
	}
	rounds, _ := cv["rounds"].([]any)
	if len(rounds) != 1 {
		t.Fatalf("未登记案例也要给轮次表：%v", cv["rounds"])
	}
	tr, _ := rounds[0].(map[string]any)
	if fs, _ := tr["firstScore"].(float64); fs != 88.5 {
		t.Fatalf("未登记案例的首轮分数应来自记录（88.50），不能补零：%v", tr["firstScore"])
	}
	if s, _ := tr["summary"].(string); !strings.Contains(s, "88.50 分") {
		t.Fatalf("摘要要写出真实首轮分数：%v", s)
	}
}

// ---------- 小工具 ----------

// hasEvalCode 判断诊断里有没有某个 code。
func hasEvalCode(issues []domain.DesignIssue, code string) bool {
	for _, i := range issues {
		if i.Code == code {
			return true
		}
	}
	return false
}

// errString 取错误响应里的 error 文本。
func errString(out map[string]any) string {
	s, _ := out["error"].(string)
	return s
}

// evalFirstRecordID 取某个案例最先一条评测记录的 ID。
func evalFirstRecordID(t *testing.T, h *harness, unit, caseID string) string {
	t.Helper()
	view := evalViewOf(t, h, unit, RolePA)
	rows, _ := view["history"].([]any)
	for _, raw := range rows {
		r, _ := raw.(map[string]any)
		if r["caseId"] == caseID {
			id, _ := r["id"].(string)
			return id
		}
	}
	t.Fatalf("案例 %s 没有评测记录", caseID)
	return ""
}

// evalCaseItemOf 从案例视图里取某个案例的展示行。
func evalCaseItemOf(t *testing.T, view map[string]any, id string) map[string]any {
	t.Helper()
	cases, _ := view["cases"].([]any)
	for _, raw := range cases {
		item, _ := raw.(map[string]any)
		c, _ := item["case"].(map[string]any)
		if c["id"] == id {
			return item
		}
	}
	t.Fatalf("案例视图里没有 %s：%v", id, view["cases"])
	return nil
}

// seedDesignRunWithModel 落一条带模型名的设计运行（评测的环境证据从这里读）。
func seedDesignRunWithModel(t *testing.T, h *harness, unit, model, skill, spec string) {
	t.Helper()
	proj, err := h.bff.adUnitProject(t.Context(), unit)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(proj) == "" {
		t.Fatalf("单元 %s 没有所属项目", unit)
	}
	if _, err := h.st.Append(t.Context(), "projects", "ad.design.run.started", "x-architect",
		domain.ADDesignRun{
			RunID: "run-" + model + "-" + unit, ProjectID: proj, Scope: domain.ADDesignScopePBC + unit,
			SpecVersion: spec, SchemaVersion: domain.ADContractSchemaVersion,
			AgentID: "x-architect", Model: model, SkillVersion: skill,
			Stage: domain.ADDesignStageA, State: domain.ADDesignStateRunning,
		}); err != nil {
		t.Fatal(err)
	}
}

// eulLegacyEvaluation 造一条「T11 时代」的评测记录：有自由文本 CaseID，没有轮次与案例类别。
func eulLegacyEvaluation(unit, caseID, id string) domain.ADEvaluation {
	return domain.ADEvaluation{
		Unit: unit, CaseID: caseID, ID: id, Total: 88.5, TotalRaw: 88.5,
		Items:      []domain.ADEvaluationItem{},
		Dimensions: []domain.ADEvaluationDimensionResult{},
		At:         "12-18 10:00",
	}
}

// brdUnitFixture 造一个「单元挂在项目下、项目有一份 BRD」的夹具。
//
// 与 evalUnitFixture 的区别：那个夹具的单元没有所属项目，评测绑定的 BRD 摘要为空，
// 正好是「判不了评的是哪份输入」的场景；这里用来验证「绑定与案例摘要一致」的放行路径。
func brdUnitFixture(t *testing.T, brdText string) (*harness, string) {
	t.Helper()
	h := newHarness(t)
	seedProject(t, h.st, "p-brd", "BRD 项目")
	seedUnitIn(t, h.st, "evalbrd", "p-brd")
	seedV2AD(t, h, "evalbrd")
	saveV2Structure(t, h, "evalbrd", evalDesign())
	if strings.TrimSpace(brdText) != "" {
		resp, out := h.do(t, http.MethodPost, "/api/brd?proj=p-brd", map[string]string{"text": brdText}, RoleBA)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("保存项目 BRD：%d %v", resp.StatusCode, out)
		}
	}
	return h, "evalbrd"
}

// TestADEvalCaseBlindBRDSameInput 守「盲测必须绑定与案例同一份 BRD」。
//
// 三条真实路径（Gitee #IL48ZS T13 复核）：
//   - 绑定为空（单元没有项目 BRD）：400 EVAL_CASE_BRD_MISMATCH，不能把「不知道评的是哪份 BRD」记成盲测；
//   - 绑定为另一份 BRD：400 EVAL_CASE_BRD_MISMATCH；
//   - 绑定与案例封存摘要一致：201，记录上 caseKind=blind；
//   - 非盲测案例绑定不一致：照旧 201（不误伤参考原型与脱敏业务 BRD）。
func TestADEvalCaseBlindBRDSameInput(t *testing.T) {
	// 1) 绑定为空：单元没有所属项目，评测绑定里没有 BRD 摘要。
	h, unit := evalUnitFixture(t)
	registerEvalCaseBody(t, h, unit, map[string]any{
		"id": "blind-empty", "name": "盲测（无项目 BRD）", "kind": "blind", "source": "复核",
		"brdText": "# 盲测输入\n- 冷链温控", "assertions": blindAssertions(),
	})
	view := evalViewOf(t, h, unit, RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, map[string]any{
		"caseId": "blind-empty", "expected": view["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(errString(out), domain.CodeEvalCaseBRDMismatch) {
		t.Fatalf("绑定为空时盲测评测应 400 并点名 %s：%d %v", domain.CodeEvalCaseBRDMismatch, resp.StatusCode, out)
	}

	// 2) 绑定为另一份 BRD：项目 BRD 与案例正文不同。
	h2, unit2 := brdUnitFixture(t, "# 项目 BRD\n- 物业收费")
	registerEvalCaseBody(t, h2, unit2, map[string]any{
		"id": "blind-other", "name": "盲测（另一份 BRD）", "kind": "blind", "source": "复核",
		"brdText": "# 盲测输入\n- 冷链温控", "assertions": blindAssertions(),
	})
	view2 := evalViewOf(t, h2, unit2, RolePA)
	resp, out = h2.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit2, map[string]any{
		"caseId": "blind-other", "expected": view2["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(errString(out), domain.CodeEvalCaseBRDMismatch) {
		t.Fatalf("绑定另一份 BRD 时盲测评测应 400 并点名 %s：%d %v", domain.CodeEvalCaseBRDMismatch, resp.StatusCode, out)
	}

	// 3) 绑定与案例摘要一致：201，记录盖章 blind。
	h3, unit3 := brdUnitFixture(t, "# 盲测输入\n- 冷链温控")
	registerEvalCaseBody(t, h3, unit3, map[string]any{
		"id": "blind-match", "name": "盲测（同一份 BRD）", "kind": "blind", "source": "复核",
		"brdText": "# 盲测输入\n- 冷链温控", "assertions": blindAssertions(),
	})
	view3 := evalViewOf(t, h3, unit3, RolePA)
	resp, out = h3.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit3, map[string]any{
		"caseId": "blind-match", "expected": view3["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("绑定与案例摘要一致时应放行：%d %v", resp.StatusCode, out)
	}
	if out["caseKind"] != domain.ADEvalCaseKindBlind {
		t.Fatalf("记录上要盖 blind：%v", out["caseKind"])
	}
	if s, _ := out["case"].(string); !strings.Contains(s, "盲测") {
		t.Fatalf("回执要说清这一轮算盲测：%v", out["case"])
	}

	// 4) 非盲测案例绑定不一致：照旧放行（参考原型 / 脱敏业务 BRD 本来就是别的输入）。
	registerEvalCase(t, h3, unit3, "ref-other", "design_reference", "参考原型")
	view3 = evalViewOf(t, h3, unit3, RolePA)
	resp, out = h3.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit3, map[string]any{
		"caseId": "ref-other", "expected": view3["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("非盲测案例不该被 BRD 同一性拦住：%d %v", resp.StatusCode, out)
	}
}

// TestADEvalCaseBlindTunedAfterMatchingEval 守「同一份 BRD 评过之后不能再登记成盲测」。
//
// 这是复核给出的三条真实路径：项目 BRD 与案例正文相同 → 登记成功 → 用它评测（绑定
// 摘要等于案例摘要）→ 再登记同一正文，400 EVAL_CASE_BLIND_TUNED。反过来说明第 1 条
// 的 known 口径：第一次登记时账本里没有任何匹配摘要，但比对跑过了，是「还没用过」。
func TestADEvalCaseBlindTunedAfterMatchingEval(t *testing.T) {
	h, unit := brdUnitFixture(t, "# 盲测 B")
	body := map[string]any{
		"id": "blind-B", "name": "盲测 B", "kind": "blind", "source": "复核",
		"brdText": "# 盲测 B", "assertions": blindAssertions(),
	}
	out := registerEvalCaseBody(t, h, unit, body)
	if out["blind"] != true || out["tuned"] != false {
		t.Fatalf("第一次登记：封存完整、没用过，应算盲测：%v", out)
	}

	view := evalViewOf(t, h, unit, RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-evaluation?pbc="+unit, map[string]any{
		"caseId": "blind-B", "expected": view["etag"], "judgments": evalJudgmentsPass(),
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("绑定同一份 BRD 的盲测评测应放行：%d %v", resp.StatusCode, out)
	}

	_, again := h.do(t, http.MethodPost, "/api/artifacts/ad-eval-cases?pbc="+unit, body, RolePA)
	if !strings.Contains(errString(again), domain.CodeEvalCaseBlindTuned) {
		t.Fatalf("同一份 BRD 评过之后再登记成盲测应被拒并点名 %s：%v", domain.CodeEvalCaseBlindTuned, again)
	}
}
