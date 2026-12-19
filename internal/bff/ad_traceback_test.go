package bff

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// AD 构建后反查的 HTTP 面与交付闸（Gitee #IL48ZS T12）。
//
// 这一组守四件事，每条对应一个「页面或脚本可以糊弄过去」的入口：
//   - GET 现算矩阵：维度、行、计数、路由都由服务端给，判不了的维度写清原因；
//   - POST 只收案例与备注：请求体自报的 passed / 计数一律不采信，服务端重算；
//   - 未签名会话 403，CAS 冲突 409（code=AD_TRACEBACK_CONFLICT）；
//   - 真实链路：v2 单元没有反查记录时打 tag 被拦（点名 AD_TRACEBACK_REQUIRED）
//     → 落一条通过的反查 → 打 tag 放行 → 再改一版 AD → 反查失效（点名
//     AD_TRACEBACK_STALE，且 EVAL_STALE_AD 在原因里）。

// tracebackUnitFixture 准备一个登记过的单元 + 一版 v2 结构 + 已构建的代码。
//
// 代码直接取自 DDD 生成器：反查要对的正是「契约逐条变成代码」的那份产物，
// 手写一份会和生成器漂移，测出来的是夹具而不是生成器。
func tracebackUnitFixture(t *testing.T) (*harness, string) {
	t.Helper()
	h := newHarness(t)
	registerUnit(t, h.st, "traceb")
	seedV2AD(t, h, "traceb")
	// PRD / 原型先落齐：确认结构化契约会按当时的最新上游算引用，上游为空会让
	// 提交树的引用闭合闸永远判不过（与反查无关，但会挡住打 tag 的用例）。
	seedTracebackUpstream(t, h, "traceb", nil)
	design := tracebackDesign()
	saveV2Structure(t, h, "traceb", design)
	authorizeAD(t, h, "traceb")
	// AT / Backlog 要在 AD 确认之后落：它们引用的是确认后的那一版 AD。
	seedTracebackUpstream(t, h, "traceb", []domain.Artifact{domain.AT, domain.Backlog})
	seedTracebackHead(t, h, "traceb", design)
	return h, "traceb"
}

// seedTracebackUpstream 把给定制品各落一版 1.0.1；kinds 为 nil 时落 PRD 与原型。
//
// 引用按当时账上的最新版本推（DeriveRefs）：AD 在确认后会换成新版本号，
// AT / Backlog 必须在确认之后落才不会引用到旧 AD。
func seedTracebackUpstream(t *testing.T, h *harness, unit string, kinds []domain.Artifact) {
	t.Helper()
	if kinds == nil {
		kinds = []domain.Artifact{domain.PRD, domain.Proto}
	}
	// 每落一版都重读一次投影：引用要指向「刚落下的」上游版本，不是批量前的快照。
	for _, t2 := range kinds {
		view, err := h.st.Load(t.Context(), unit)
		if err != nil {
			t.Fatal(err)
		}
		proj, err := store.Project(unit, view)
		if err != nil {
			t.Fatal(err)
		}
		v := domain.Version{T: t2, V: "1.0.1", At: "12-19 09:00", By: "x-fe", Source: "生成", St: domain.StAccepted,
			MD: "# " + string(t2), DF: domain.DeriveRefs(t2, func(a domain.Artifact) string { return domain.Latest(proj.Versions, a) })}
		if _, err := h.st.Append(t.Context(), unit, store.FactArtifactDrafted, v.By, v); err != nil {
			t.Fatal(err)
		}
	}
}

// tracebackDesign 是一份 v2 设计，形状与 adV2Design 一致但把可直接比对的条目写全：
// 接口、事件（带消费方）、表、状态机、依赖。
func tracebackDesign() map[string]any {
	d := evalDesign()
	d["entities"] = []map[string]any{{
		"id": "ENT-T1", "name": "Acceptance", "aggregateId": "AGG-001",
		"fields": []map[string]any{{"name": "id", "type": "bigint"}, {"name": "state", "type": "text"}},
	}}
	events := d["events"].([]map[string]any)
	events[0]["consumers"] = []string{"PBC-002"}
	// 同一主题再来一条订阅条目：契约声明了订阅，代码就必须接上消费。
	// 这是「缺失事件消费」注入用例的判据来源。
	d["events"] = append(events, map[string]any{
		"id": "EVT-002", "topic": "accept.submitted", "direction": "sub", "payload": "id",
		"producerPbcId": "PBC-001", "consumers": []string{"PBC-001"},
	})
	// 状态机与事务边界：聚合同时带不变量与命令（契约声明了同事务成立）。
	d["dependencies"] = []map[string]any{{"unit": "fee", "kind": "api", "ref": "POST /api/fee"}}
	return d
}

// renderTracebackCode 用生成器把已确认契约变成代码树（与 pipeline 同一入口）。
func renderTracebackCode(t *testing.T, design map[string]any) map[string]string {
	t.Helper()
	c := contractOfDesign(t, design)
	files := codegen.DDDGoFiles(codegen.Spec{UnitID: "traceb", UnitName: "验收", ADContract: &c})
	if len(files) == 0 {
		t.Fatal("生成器没有产出代码：夹具的契约不成立")
	}
	// 跨单元接线：生成器的 Go 骨架是单模块，按架构规则跨单元只经 API / 事件，
	// 不会 import 别的单元；夹具按契约声明的依赖补一个客户端，让「依赖」维可判
	// （否则它永远判不了，就验不出那一维的判定）。补丁只在测试夹具里。
	for _, dep := range c.Dependencies {
		unit := strings.TrimSpace(dep.Unit)
		if unit == "" {
			continue
		}
		files["app/"+unit+"_client.go"] = "package app\n\nimport \"" + "i3/" + unit + "/api" + "\"\n\n// call" + unit + " 走契约声明的依赖。\nfunc call" + unit + "() { _ = api.Endpoint }\n"
	}
	// 生成器的 Go 骨架用内存仓储、不带事务与迁移；夹具补一份最小的持久化层，
	// 让「事务」「迁移」两维可判（否则它们永远判不了，就验不出那两维的判定）。
	// 这份补丁只存在于测试夹具里，不改生成器产物。
	files["infrastructure/postgres/tx.go"] = `package postgres

// InTx 在一个事务里执行 f：契约声明了同事务成立的聚合，代码要有一处事务边界。
func InTx(ctx context.Context, f func() error) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	if err := f(); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}
	return tx.Commit(ctx)
}
`
	return files
}

// tracebackContractOf 把设计 JSON 走一遍与落账相同的解码（服务端怎么读，这里就怎么读）。
func tracebackContractOf(t *testing.T, design map[string]any) *domain.ADContract {
	t.Helper()
	b, err := json.Marshal(design)
	if err != nil {
		t.Fatal(err)
	}
	var c domain.ADContract
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return &c
}

// seedTracebackHead 落一版代码、一次构建、一次针对这一版的测试与验收清单。
func seedTracebackHead(t *testing.T, h *harness, unit string, design map[string]any) map[string]string {
	t.Helper()
	files := renderTracebackCode(t, design)
	seedTracebackHeadWith(t, h, unit, files)
	return files
}

// seedTracebackHeadWith 用给定的代码树落提交、构建、测试与验收清单（注入用例用）。
func seedTracebackHeadWith(t *testing.T, h *harness, unit string, files map[string]string) {
	t.Helper()
	ctx := t.Context()
	const commit = "1.0.1"
	// 提交树的 AD 指向「当前最新那一版」：权利与反查都按最新 AD 读，
	// 树里若是早先的 1.0.1，就会读到一个没有结构的版本。
	view, err := h.st.Load(ctx, unit)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := store.Project(unit, view)
	if err != nil {
		t.Fatal(err)
	}
	adVersion := domain.Latest(proj.Versions, domain.AD)
	if adVersion == "" {
		t.Fatal("夹具没有 AD 版本")
	}
	if _, err := h.st.Append(ctx, unit, store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: commit, At: "12-19 09:00", By: "x-fe", Source: "生成", St: domain.StAccepted,
		DF: []domain.Ref{{T: domain.AT, V: "1.0.1"}, {T: domain.Backlog, V: "1.0.1"}}, Files: files,
	}); err != nil {
		t.Fatal(err)
	}
	tree := domain.Tree{}
	for _, t2 := range domain.Order {
		tree[t2] = "1.0.1"
	}
	tree[domain.Code] = commit
	tree[domain.AD] = adVersion
	c := domain.Commit{No: commit, Tree: tree, By: "张昆", At: "12-19 09:00", Type: "new",
		TreeSHA: domain.TreeSHA(tree), Digest: "sha256:traceb"}
	if _, err := h.st.Append(ctx, unit, store.FactCommitCreated, "i3-pipeline", c); err != nil {
		t.Fatal(err)
	}
	// 测试结果与验收清单都针对这一版提交：反查要判「运行断言验没验」。
	if _, err := h.st.Append(ctx, unit, store.FactTestRun, "x-qa", map[string]any{
		"commit": commit, "pass": 2, "total": 2, "passed": []string{"AT-001", "AT-002"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unit, store.FactCheckDefined, "x-qa", map[string]any{
		"commit": commit,
		"items": []domain.Check{
			{ID: "AC-1", N: "提交可用", ST: domain.CheckPass, Commit: commit},
			{ID: "AT-001", N: "重复提交被拒绝", ST: domain.CheckPass, Commit: commit},
			{ID: "AT-002", N: "查看结果", ST: domain.CheckPass, Commit: commit},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unit, store.FactBuildSucceeded, "i3-pipeline", map[string]any{
		"commit": commit, "digest": "sha256:traceb", "binary": true,
	}); err != nil {
		t.Fatal(err)
	}
}

// tracebackViewOf 读反查视图。
func tracebackViewOf(t *testing.T, h *harness, unit string, role Role) map[string]any {
	t.Helper()
	resp, out := h.do(t, http.MethodGet, "/api/artifacts/ad-traceback?pbc="+unit, nil, role)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读反查视图：%d %v", resp.StatusCode, out)
	}
	return out
}

// tracebackDimOf 从视图里取一维。
func tracebackDimOf(t *testing.T, view map[string]any, key string) map[string]any {
	t.Helper()
	dims, _ := view["dimensions"].([]any)
	for _, raw := range dims {
		d, _ := raw.(map[string]any)
		if d["key"] == key {
			return d
		}
	}
	t.Fatalf("视图里没有维度 %s：%v", key, dims)
	return nil
}

// TestADTracebackViewReadsServerSideMatrix 守 GET：矩阵、维度、计数都在服务端算。
func TestADTracebackViewReadsServerSideMatrix(t *testing.T) {
	h, unit := tracebackUnitFixture(t)
	view := tracebackViewOf(t, h, unit, RoleBA)
	if view["unit"] != unit || view["version"] == "" {
		t.Fatalf("视图要带单元与版本：%v", view)
	}
	if view["codeVersion"] != "1.0.1" || view["commitNo"] != "1.0.1" || view["testCommit"] != "1.0.1" {
		t.Fatalf("视图要固定「反查的是哪一版代码」：%v", view)
	}
	dims, _ := view["dimensions"].([]any)
	if len(dims) != len(domain.ADTracebackDimensions()) {
		t.Fatalf("十个维度都要给：%d", len(dims))
	}
	rows, _ := view["rows"].([]any)
	if len(rows) == 0 {
		t.Fatalf("矩阵不能为空：%v", view)
	}
	counts, _ := view["counts"].(map[string]any)
	if counts == nil {
		t.Fatalf("计数缺失：%v", view)
	}
	// 权限维度永远判不了，且必须写清原因——这是「判不了就写判不了」的那一格。
	perm := tracebackDimOf(t, view, domain.ADTraceDimPermission)
	if perm["status"] != domain.ADTracebackUnknown || perm["reason"] == "" {
		t.Fatalf("权限维度应判不了并写清原因：%v", perm)
	}
	// 路由维度要从生成物里真的抽到那条接口。
	route := tracebackDimOf(t, view, domain.ADTraceDimRoute)
	missing, _ := route["missing"].([]any)
	if len(missing) != 0 {
		t.Fatalf("生成物应当对得上契约路由：%v", route)
	}
	// 摘要只给不造：AD / AT 摘要非空，且与落账的那一份一致。
	binding, _ := view["binding"].(map[string]any)
	if binding["adDigest"] == "" || binding["atDigest"] == "" {
		t.Fatalf("绑定摘要缺失：%v", binding)
	}
}

// TestADTracebackPostRecomputesAndRecords 守 POST：自报值不采信，结论服务端重算。
func TestADTracebackPostRecomputesAndRecords(t *testing.T) {
	h, unit := tracebackUnitFixture(t)
	view := tracebackViewOf(t, h, unit, RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit, map[string]any{
		"caseId": "case-001", "note": "第一轮",
		// 自报的结论必须被忽略：请求体里写 passed=true、counts 全 0，落账的仍是服务端算的。
		"passed": true, "counts": map[string]any{"ok": 99},
		"expected": view["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("落反查记录：%d %v", resp.StatusCode, out)
	}
	if out["id"] != "TB-"+unit+"-1" {
		t.Fatalf("记录 ID 要可复算：%v", out["id"])
	}
	// 读回账本：记录里的 passed / 计数是服务端算的。
	rec, err := h.st.ADTracebackFacts(t.Context(), unit)
	if err != nil || rec.Latest == nil {
		t.Fatalf("反查记录没有落账：%v", err)
	}
	if got, ok := out["passed"].(bool); !ok || got != rec.Latest.Passed {
		t.Fatalf("POST 返回的结论要与账本一致：%v vs %+v", out, rec.Latest.Passed)
	}
	if rec.Latest.CaseID != "case-001" || rec.Latest.Note != "第一轮" {
		t.Fatalf("案例与备注要落账：%+v", rec.Latest)
	}
	again := tracebackViewOf(t, h, unit, RoleBA)
	if again["etag"] == view["etag"] {
		t.Fatalf("落账后 ETag 应变化（反查写次数进 ETag）：%v", again["etag"])
	}
}

// TestADTracebackWriteGuards 未签名 403、缺案例 400、CAS 冲突 409。
func TestADTracebackWriteGuards(t *testing.T) {
	h, unit := tracebackUnitFixture(t)
	view := tracebackViewOf(t, h, unit, RolePA)

	// 未签名会话：不能落交付证据。
	resp, _ := h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit,
		map[string]any{"caseId": "c"}, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未签名会话应 403，实际 %d", resp.StatusCode)
	}
	// 缺案例 ID：不落账。
	resp, _ = h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit,
		map[string]any{"expected": view["etag"]}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("缺案例应 400，实际 %d", resp.StatusCode)
	}
	// 过期的前置条件：409 并点名 AD_TRACEBACK_CONFLICT。
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit,
		map[string]any{"caseId": "c", "expected": "1.0.1@stale#0#0"}, RolePA)
	if resp.StatusCode != http.StatusConflict || out["code"] != "AD_TRACEBACK_CONFLICT" {
		t.Fatalf("过期前置条件应 409 并点名：%d %v", resp.StatusCode, out)
	}
}

// TestADTracebackTagGateLifecycle 是端到端的真实链路（T12 交付闸）：
//
//	没有反查记录 → 打 tag 被拦（点名 AD_TRACEBACK_REQUIRED）
//	→ 落一条通过的反查 → 打 tag 放行
//	→ 再确认一版内容不同的 AD → 反查失效，打 tag 又被拦（点名 AD_TRACEBACK_STALE）。
func TestADTracebackTagGateLifecycle(t *testing.T) {
	h, unit := tracebackUnitFixture(t)
	tagURL := "/api/units/" + unit + "/tag"

	resp, out := h.do(t, http.MethodPost, tagURL, nil, RoleSA)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(fmtOf(out["error"]), domain.CodeADTracebackRequired) {
		t.Fatalf("没有反查记录时应拦打 tag 并点名：%d %v", resp.StatusCode, out)
	}

	// 落一条反查：矩阵是现算的，落账的结论就是这次算出来的。
	view := tracebackViewOf(t, h, unit, RolePA)
	resp, rec := h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit, map[string]any{
		"caseId": "case-001", "expected": view["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("落反查记录：%d %v", resp.StatusCode, rec)
	}
	if rec["passed"] != true {
		t.Fatalf("这一版生成物应当反查通过：%v", rec["reasons"])
	}

	resp, out = h.do(t, http.MethodPost, tagURL, nil, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("反查通过后应能打 tag：%d %v", resp.StatusCode, out)
	}

	// 打 tag 之后的失效链路（AD 改了 → 反查失效）由 TestADTracebackStaleAfterDesignChange
	// 单独覆盖：HEAD 已经打过 tag，同一提交不能再打一次。
}

// TestADTracebackInjectedMissingConsumerIsBlocked 是 T12 原文要求的第一次注入：
//
// 删掉生成代码里的事件订阅接线 → 反查把主题判成 missing → 打 tag 被拦
// （AD_TRACEBACK_BLOCKED，且行里点名 accept.submitted）→ 改回接线后复验通过。
func TestADTracebackInjectedMissingConsumerIsBlocked(t *testing.T) {
	h, unit := tracebackUnitFixture(t)
	// 先把「没注入」的这一版反查结果记下来：改回之后要复验的是同一份代码树。
	healthy := renderTracebackCode(t, tracebackDesign())
	injected := map[string]string{}
	for p, body := range healthy {
		injected[p] = body
	}
	events := injected["interfaces/events/events.go"]
	if !strings.Contains(events, "bus.Subscribe(") {
		t.Fatalf("生成器没有产出订阅接线，注入用例的前提不成立：%s", events)
	}
	// 删掉 Wire 里的那行订阅接线：只删调用点，主题常量与接口定义都留着——
	// 注入的是「消费接线缺失」，不是「这一版代码没有事件层」（后者会判不了）。
	var kept []string
	for _, line := range strings.Split(events, "\n") {
		if strings.Contains(line, "_ = bus.Subscribe(") {
			continue
		}
		kept = append(kept, line)
	}
	trimmed := strings.Join(kept, "\n")
	if trimmed == events {
		t.Fatalf("删订阅接线失败：%s", events)
	}
	injected["interfaces/events/events.go"] = trimmed
	// 用一个新提交装这份注入过的代码：反查比的是 HEAD 的代码树。
	injectedFiles := seedInjectedHead(t, h, unit, injected)

	view := tracebackViewOf(t, h, unit, RolePA)
	d := tracebackDimOf(t, view, domain.ADTraceDimEvent)
	if d["status"] != domain.ADTracebackMissing || !jsonListHas(d["missing"], "accept.submitted") {
		t.Fatalf("删掉订阅接线后事件维度应判 missing：%v", d)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit, map[string]any{
		"caseId": "inject-missing-consumer", "expected": view["etag"],
	}, RolePA); resp.StatusCode != http.StatusCreated || out["passed"] != false {
		t.Fatalf("注入后的反查不得通过：%d %v", resp.StatusCode, out)
	}
	resp, out := h.do(t, http.MethodPost, "/api/units/"+unit+"/tag", nil, RoleSA)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(fmtOf(out["error"]), domain.CodeADTracebackBlocked) ||
		!strings.Contains(fmtOf(out["error"]), "accept.submitted") {
		t.Fatalf("缺失事件消费必须拦住打 tag 并点名主题：%d %v", resp.StatusCode, out)
	}
	_ = injectedFiles

	// 改回接线：再落一版代码与提交，反查应通过、打 tag 放行。
	seedInjectedHead(t, h, unit, healthy)
	view = tracebackViewOf(t, h, unit, RolePA)
	if d := tracebackDimOf(t, view, domain.ADTraceDimEvent); d["status"] != domain.ADTracebackOK {
		t.Fatalf("改回接线后事件维度应 ok：%v", d)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit, map[string]any{
		"caseId": "restored", "expected": view["etag"],
	}, RolePA); resp.StatusCode != http.StatusCreated || out["passed"] != true {
		t.Fatalf("改回后反查应通过：%d %v", resp.StatusCode, out)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/units/"+unit+"/tag", nil, RoleSA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("改回后应能打 tag：%d %v", resp.StatusCode, out)
	}
}

// TestADTracebackInjectedExtraTableIsBlocked 是 T12 原文要求的第二次注入：
//
// 在代码里加一张契约没有的建表语句（越界写库）→ 反查判 extra → 打 tag 被拦
// （AD_TRACEBACK_BLOCKED，点名表名）→ 删掉那张表后复验通过。
func TestADTracebackInjectedExtraTableIsBlocked(t *testing.T) {
	h, unit := tracebackUnitFixture(t)
	healthy := renderTracebackCode(t, tracebackDesign())
	// 生成器的 Go 骨架不带迁移；这里给它一份「本该有」的迁移目录，再注入越界表——
	// 否则整维判不了（迁移层不存在），注入就成了在验「判不了」而不是「多余」。
	withMigrations := map[string]string{}
	for p, body := range healthy {
		withMigrations[p] = body
	}
	withMigrations["db/migration/V001__init.sql"] = "CREATE TABLE IF NOT EXISTS acceptance (\n  id BIGINT PRIMARY KEY,\n  state VARCHAR(32) NOT NULL\n);\n"
	seedInjectedHead(t, h, unit, withMigrations)
	view := tracebackViewOf(t, h, unit, RolePA)
	if d := tracebackDimOf(t, view, domain.ADTraceDimMigration); d["status"] != domain.ADTracebackOK {
		t.Fatalf("干净迁移应判 ok：%v", d)
	}

	injected := map[string]string{}
	for p, body := range withMigrations {
		injected[p] = body
	}
	injected["db/migration/V002__extra.sql"] = "CREATE TABLE IF NOT EXISTS audit_extra (\n  id BIGINT PRIMARY KEY\n);\n"
	seedInjectedHead(t, h, unit, injected)
	view = tracebackViewOf(t, h, unit, RolePA)
	d := tracebackDimOf(t, view, domain.ADTraceDimMigration)
	if d["status"] != domain.ADTracebackExtra || !jsonListHas(d["extra"], "audit_extra") {
		t.Fatalf("越界建表应判 extra：%v", d)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit, map[string]any{
		"caseId": "inject-extra-table", "expected": view["etag"],
	}, RolePA); resp.StatusCode != http.StatusCreated || out["passed"] != false {
		t.Fatalf("注入越界建表后反查不得通过：%d %v", resp.StatusCode, out)
	}
	resp, out := h.do(t, http.MethodPost, "/api/units/"+unit+"/tag", nil, RoleSA)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(fmtOf(out["error"]), domain.CodeADTracebackBlocked) ||
		!strings.Contains(fmtOf(out["error"]), "audit_extra") {
		t.Fatalf("越界写库必须拦住打 tag 并点名表：%d %v", resp.StatusCode, out)
	}

	// 撤掉注入的那张表：复验通过。
	seedInjectedHead(t, h, unit, withMigrations)
	view = tracebackViewOf(t, h, unit, RolePA)
	if d := tracebackDimOf(t, view, domain.ADTraceDimMigration); d["status"] != domain.ADTracebackOK {
		t.Fatalf("撤掉越界表后迁移维度应 ok：%v", d)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit, map[string]any{
		"caseId": "restored", "expected": view["etag"],
	}, RolePA); resp.StatusCode != http.StatusCreated || out["passed"] != true {
		t.Fatalf("撤掉后反查应通过：%d %v", resp.StatusCode, out)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/units/"+unit+"/tag", nil, RoleSA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("撤掉后应能打 tag：%d %v", resp.StatusCode, out)
	}
}

// seedInjectedHead 用给定代码树落一版新的提交（含构建、测试与验收清单）。
//
// 新提交号由已有提交数推出来：反查与打 tag 都只认 HEAD 这一版的证据，
// 所以每次注入都要落一整套（代码 → 构建 → 测试 → 清单），不能只改代码。
func seedInjectedHead(t *testing.T, h *harness, unit string, files map[string]string) string {
	t.Helper()
	ctx := t.Context()
	view, err := h.st.Load(ctx, unit)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := store.Project(unit, view)
	if err != nil {
		t.Fatal(err)
	}
	no, err := domain.NextVersion("1.0." + itoaForTest(len(proj.Commits)+1))
	if err != nil {
		t.Fatal(err)
	}
	adVersion := domain.Latest(proj.Versions, domain.AD)
	codeVersion := no
	if _, err := h.st.Append(ctx, unit, store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: codeVersion, At: "12-19 09:30", By: "x-fe", Source: "生成", St: domain.StAccepted,
		DF: []domain.Ref{{T: domain.AT, V: "1.0.1"}, {T: domain.Backlog, V: "1.0.1"}}, Files: files,
	}); err != nil {
		t.Fatal(err)
	}
	tree := domain.Tree{}
	for _, t2 := range domain.Order {
		tree[t2] = "1.0.1"
	}
	tree[domain.AD] = adVersion
	tree[domain.Code] = codeVersion
	c := domain.Commit{No: no, Tree: tree, By: "张昆", At: "12-19 09:30", Type: "repair",
		TreeSHA: domain.TreeSHA(tree), Digest: "sha256:" + no}
	if _, err := h.st.Append(ctx, unit, store.FactCommitCreated, "i3-pipeline", c); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unit, store.FactTestRun, "x-qa", map[string]any{
		"commit": no, "pass": 2, "total": 2, "passed": []string{"AT-001", "AT-002"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unit, store.FactCheckDefined, "x-qa", map[string]any{
		"commit": no,
		"items": []domain.Check{
			{ID: "AC-1", N: "提交可用", ST: domain.CheckPass, Commit: no},
			{ID: "AT-001", N: "重复提交被拒绝", ST: domain.CheckPass, Commit: no},
			{ID: "AT-002", N: "查看结果", ST: domain.CheckPass, Commit: no},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(ctx, unit, store.FactBuildSucceeded, "i3-pipeline", map[string]any{
		"commit": no, "digest": "sha256:" + no, "binary": true,
	}); err != nil {
		t.Fatal(err)
	}
	return no
}

func itoaForTest(n int) string {
	return strconv.Itoa(n)
}

func jsonListHas(v any, want string) bool {
	list, _ := v.([]any)
	for _, raw := range list {
		if s, _ := raw.(string); s == want {
			return true
		}
	}
	return false
}

// TestADTracebackStaleAfterDesignChange 单独守失效：AD 改了、反查记录还在旧摘要上。
func TestADTracebackStaleAfterDesignChange(t *testing.T) {
	h, unit := tracebackUnitFixture(t)
	view := tracebackViewOf(t, h, unit, RolePA)
	if resp, rec := h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit, map[string]any{
		"caseId": "case-001", "expected": view["etag"],
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("落反查记录：%d %v", resp.StatusCode, rec)
	}
	changed := tracebackDesign()
	reqs := changed["requirements"].([]map[string]any)
	reqs[0]["title"] = "提交完工申请（含分包）"
	saveV2Structure(t, h, unit, changed)
	after := tracebackViewOf(t, h, unit, RolePA)
	gate, _ := after["gate"].(map[string]any)
	if gate["passed"] == true || gate["code"] != domain.CodeADTracebackStale {
		t.Fatalf("AD 改动后反查必须失效并点名：%v", gate)
	}
	block, _ := gate["block"].(map[string]any)
	if !strings.Contains(fmtOf(block["text"]), domain.CodeEvaluationStaleAD) {
		t.Fatalf("失效原因要复用评测的 EVAL_STALE_AD：%v", block)
	}
}

// TestADTracebackNotApplicableForLegacy 旧五块契约：404 并说清不适用，不返假矩阵。
func TestADTracebackNotApplicableForLegacy(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "legacy")
	// 旧五块契约：AD 只有正文，抽出的是 schemaVersion=1 的旧结构。
	if _, err := h.st.Append(t.Context(), "legacy", store.FactArtifactDrafted, "x-ba", domain.Version{
		T: domain.AD, V: "1.0.1", At: "12-19 09:00", By: "x-ba", Source: "生成", St: domain.StAccepted,
		MD: adStructureMD,
	}); err != nil {
		t.Fatal(err)
	}
	resp, out := h.do(t, http.MethodGet, "/api/artifacts/ad-traceback?pbc=legacy", nil, RoleBA)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(fmtOf(out["error"]), "旧五块") {
		t.Fatalf("旧契约应 404 并说清：%d %v", resp.StatusCode, out)
	}
}

// TestADTracebackGateViewMatchesDomain 守「同一判据只有一处」：视图里的闸结论
// 与领域层对同一份记录算出来的结论一致（界面不是第二个判定）。
func TestADTracebackGateViewMatchesDomain(t *testing.T) {
	h, unit := tracebackUnitFixture(t)
	before := tracebackViewOf(t, h, unit, RoleBA)
	if g, _ := before["gate"].(map[string]any); g["code"] != domain.CodeADTracebackRequired {
		t.Fatalf("没有记录时应要求反查：%v", g)
	}
	if resp, rec := h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit, map[string]any{
		"caseId": "case-001", "expected": before["etag"],
	}, RolePA); resp.StatusCode != http.StatusCreated || rec["passed"] != true {
		t.Fatalf("落反查记录：%d %v", resp.StatusCode, rec)
	}
	view := tracebackViewOf(t, h, unit, RoleBA)
	gate, _ := view["gate"].(map[string]any)
	if gate["applicable"] != true || gate["passed"] != true {
		t.Fatalf("v2 单元这一版生成物应通过反查闸：%v", gate)
	}
	recs, err := h.st.ADTracebackFacts(t.Context(), unit)
	if err != nil {
		t.Fatal(err)
	}
	c := tracebackContractOf(t, tracebackDesign())
	cur := domain.ADTracebackCurrent{
		Binding:     domain.ADEvaluationBinding{ADVersion: "1.0.1", ADDigest: view["binding"].(map[string]any)["adDigest"].(string)},
		CodeVersion: "1.0.1", CommitNo: "1.0.1",
	}
	// 视图里的 binding 带 AT / BRD 摘要；领域层比对时用同一条记录的绑定，结论必须一致。
	trace := domain.BuildADTraceback(domain.ADTracebackInput{
		Unit: unit, Contract: c, Code: renderTracebackCode(t, tracebackDesign()), CodeVersion: "1.0.1", CommitNo: "1.0.1",
		Test:    &domain.ADTracebackTest{Commit: "1.0.1", Pass: 2, Total: 2, Passed: []string{"AT-001", "AT-002"}},
		Binding: recs.Latest.Binding,
	})
	if !trace.Passed {
		t.Fatalf("同一份输入在领域层也应通过：%+v", trace.Reasons)
	}
	// 用落账记录的完整绑定做基准：视图的闸与领域层的闸必须同结论。
	cur.Binding = recs.Latest.Binding
	if block := domain.ADTracebackGate(recs.Latest, c, cur); block != nil {
		t.Fatalf("同一份记录与基准在领域层应放行：%+v", block)
	}
}

func fmtOf(v any) string {
	s, _ := v.(string)
	return s
}

// TestADTracebackIgnoresCommentedAndTestOnlyWiring 是 T12 复核缺陷的 HTTP 层复现：
//
// 抽取层曾经不剥注释、也不区分测试文件，于是「注释掉的接线」被当成接上了、
// 一句注释里的建表被判成越界写库、只在测试里接过也算通过。这一组走真实 HTTP
// 与真实账本，逐条核对交付闸不再被这三种写法骗过去：
//  1. 注释掉唯一订阅 → 事件缺 consumer，打 tag 被拦；
//  2. 注释里的建表 → 不算多余表，打 tag 放行；
//  3. 生产接线删掉、只在 events_test.go 里 Subscribe → 事件缺 consumer，打 tag 被拦。
func TestADTracebackIgnoresCommentedAndTestOnlyWiring(t *testing.T) {
	h, unit := tracebackUnitFixture(t)
	healthy := renderTracebackCode(t, tracebackDesign())
	// 先补一份「本该有」的迁移，再在它上面做注释注入；否则迁移维整维判不了。
	withMigrations := map[string]string{}
	for p, body := range healthy {
		withMigrations[p] = body
	}
	withMigrations["db/migration/V001__init.sql"] = "CREATE TABLE IF NOT EXISTS acceptance (\n  id BIGINT PRIMARY KEY,\n  state VARCHAR(32) NOT NULL\n);\n"

	events := withMigrations["interfaces/events/events.go"]
	if !strings.Contains(events, "_ = bus.Subscribe(") {
		t.Fatalf("生成器没有产出订阅接线，用例前提不成立：%s", events)
	}

	// 1. 把唯一一行订阅接线注释掉（保留行本身，只是前面加 //）。
	commented := map[string]string{}
	for p, body := range withMigrations {
		commented[p] = body
	}
	var lines []string
	for _, line := range strings.Split(events, "\n") {
		if strings.Contains(line, "_ = bus.Subscribe(") {
			line = "// " + line
		}
		lines = append(lines, line)
	}
	commented["interfaces/events/events.go"] = strings.Join(lines, "\n")
	// 2. 同时把一条越界建表写进 SQL 注释里：它不能被判成越界写库。
	commented["db/migration/V002__extra.sql"] = "-- CREATE TABLE IF NOT EXISTS audit_extra (\n--   id BIGINT PRIMARY KEY\n-- );\n"
	seedInjectedHead(t, h, unit, commented)

	view := tracebackViewOf(t, h, unit, RolePA)
	if d := tracebackDimOf(t, view, domain.ADTraceDimEvent); d["status"] != domain.ADTracebackMissing ||
		!jsonListHas(d["missing"], "accept.submitted") {
		t.Fatalf("注释掉的订阅不能算接上：%v", d)
	}
	if d := tracebackDimOf(t, view, domain.ADTraceDimMigration); jsonListHas(d["extra"], "audit_extra") {
		t.Fatalf("注释里的建表不能判成越界写库：%v", d)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit, map[string]any{
		"caseId": "inject-commented-wiring", "expected": view["etag"],
	}, RolePA); resp.StatusCode != http.StatusCreated || out["passed"] != false {
		t.Fatalf("注释掉接线后反查不得通过：%d %v", resp.StatusCode, out)
	}
	resp, out := h.do(t, http.MethodPost, "/api/units/"+unit+"/tag", nil, RoleSA)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(fmtOf(out["error"]), domain.CodeADTracebackBlocked) ||
		!strings.Contains(fmtOf(out["error"]), "accept.submitted") {
		t.Fatalf("注释掉的订阅必须拦住打 tag 并点名主题：%d %v", resp.StatusCode, out)
	}

	// 3. 只把注释去掉、事件接线恢复，同时删掉生产事件的接线文件、只在测试里订阅：
	//    测试里接过不算生产接上，仍要判缺 consumer。
	testOnly := map[string]string{}
	for p, body := range withMigrations {
		testOnly[p] = body
	}
	delete(testOnly, "interfaces/events/events.go")
	testOnly["interfaces/events/events_test.go"] = `package events

import "testing"

func TestWireInTest(t *testing.T) {
	bus := NewBus()
	_ = bus.Subscribe("accept.submitted", func(any) error { return nil })
	_ = bus.Publish("accept.submitted", nil)
}
`
	seedInjectedHead(t, h, unit, testOnly)
	view = tracebackViewOf(t, h, unit, RolePA)
	if d := tracebackDimOf(t, view, domain.ADTraceDimEvent); d["status"] != domain.ADTracebackMissing ||
		!jsonListHas(d["missing"], "accept.submitted") {
		t.Fatalf("只在测试里订阅不能算生产接线：%v", d)
	}
	// 这一版的测试里确实有 Subscribe：它最容易把「测试里接过」当成「生产接上了」，
	// 所以这里落一条记录，让闸比的是这一版的结论（否则会先报上一版记录的失效）。
	if resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit, map[string]any{
		"caseId": "test-only-wiring", "expected": view["etag"],
	}, RolePA); resp.StatusCode != http.StatusCreated || out["passed"] != false {
		t.Fatalf("只有测试接线时反查不得通过：%d %v", resp.StatusCode, out)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/units/"+unit+"/tag", nil, RoleSA); resp.StatusCode != http.StatusBadRequest ||
		!strings.Contains(fmtOf(out["error"]), domain.CodeADTracebackBlocked) ||
		!strings.Contains(fmtOf(out["error"]), "accept.submitted") {
		t.Fatalf("只有测试接线时必须拦住打 tag 并点名主题：%d %v", resp.StatusCode, out)
	}

	// 恢复成干净的一版：反查通过、打 tag 放行。
	seedInjectedHead(t, h, unit, withMigrations)
	view = tracebackViewOf(t, h, unit, RolePA)
	if d := tracebackDimOf(t, view, domain.ADTraceDimEvent); d["status"] != domain.ADTracebackOK {
		t.Fatalf("恢复接线后事件维度应 ok：%v", d)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-traceback?pbc="+unit, map[string]any{
		"caseId": "restored", "expected": view["etag"],
	}, RolePA); resp.StatusCode != http.StatusCreated || out["passed"] != true {
		t.Fatalf("恢复后反查应通过：%d %v", resp.StatusCode, out)
	}
	if resp, out := h.do(t, http.MethodPost, "/api/units/"+unit+"/tag", nil, RoleSA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("恢复后应能打 tag：%d %v", resp.StatusCode, out)
	}
}
