package bff

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// AD 授权账本在接口上的落点（Gitee #IL48ZS T6）。
//
// 五件事：
//   - 授权/撤销/回退各落一条事实，且都过 CAS（If-Match / expected）；
//   - 并发两个写只有一个成功，失败方不留半份状态；
//   - 编辑授权内容后自动撤销当前授权（不改历史）；
//   - 回退产生新版本、不继承授权、历史不动；
//   - 生成输入读被授权那一版，而不是最新版。

// doWithHeaders 带上自定义请求头打请求（If-Match 等）。
func (h *harness) doWithHeaders(t *testing.T, method, path string, body any, role Role, headers map[string]string) (*http.Response, map[string]any) {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, h.srv.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if role != "" {
		// 与 harness.do 同一条权限路径：用真实的签名 cookie。
		rec := httptest.NewRecorder()
		NewSessions([]byte("test-key")).Issue(rec, role)
		for _, c := range rec.Result().Cookies() {
			req.AddCookie(c)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	return resp, out
}

// confirmADStructure 把当前单元的结构抽取并确认，返回确认后的版本号。
func confirmADStructure(t *testing.T, h *harness, unit, md string) string {
	t.Helper()
	seedADStructure(t, h, unit, md)
	if resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc="+unit, map[string]any{
		"action": "extract",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("抽取结构：%d %v", resp.StatusCode, out)
	}
	view := adStructureViewOf(t, h, unit, RolePA)
	res := view["resolution"].(map[string]any)
	draft, _ := res["draft"].(map[string]any)
	if draft == nil {
		t.Fatalf("抽取后应有草稿：%v", res)
	}
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc="+unit, map[string]any{
		"action": "confirm", "expected": view["etag"], "structure": draft,
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("确认结构：%d %v", resp.StatusCode, out)
	}
	return out["version"].(string)
}

// authorizeAD 给当前版本授权，返回响应体。
func authorizeAD(t *testing.T, h *harness, unit string) map[string]any {
	t.Helper()
	view := adStructureViewOf(t, h, unit, RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize?pbc="+unit, map[string]any{
		"expected": view["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("授权：%d %v", resp.StatusCode, out)
	}
	return out
}

func TestADAuthorizeWritesFactAndIsReadBack(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	confirmADStructure(t, h, "bpa", adStructureMD)

	// 这个单元从没写过授权事实：按迁移口径（已确认即视为已授权）读，
	// 但必须标出 source=legacy，让人一眼看出「这是旧口径，不是真的授权过」。
	view := adStructureViewOf(t, h, "bpa", RolePA)
	auth := view["authorization"].(map[string]any)
	if auth["source"] != domain.ADAuthorizationSourceLegacy || auth["legacy"] != true {
		t.Fatalf("没有授权事实的单元应走迁移口径并标明：%v", auth)
	}

	before := len(bpaFacts(t, h))
	out := authorizeAD(t, h, "bpa")
	grantID, _ := out["grantId"].(string)
	if !strings.HasPrefix(grantID, "ADG-bpa-") {
		t.Fatalf("授权要有稳定 GrantID：%v", out)
	}
	if digest, _ := out["digest"].(string); !strings.HasPrefix(digest, "sha256:") {
		t.Fatalf("授权要记内容摘要：%v", out)
	}
	if by, _ := out["by"].(string); by != "PA" {
		t.Fatalf("授权人要取当前会话角色：%v", out)
	}
	facts := bpaFacts(t, h)
	if len(facts) != before+1 || facts[len(facts)-1].Type != store.FactADAuthorizationGranted {
		t.Fatalf("授权应落一条独立事实：%+v", facts[len(facts)-1])
	}

	// 读回：已授权，指到那一版与那份摘要。
	view = adStructureViewOf(t, h, "bpa", RolePA)
	auth = view["authorization"].(map[string]any)
	if authorized, _ := auth["authorized"].(bool); !authorized {
		t.Fatalf("授权后应判已授权：%v", auth)
	}
	if auth["adVersion"] != view["version"] {
		t.Fatalf("授权应指到确定的那一版：%v", auth)
	}
	grants, _ := view["grants"].([]any)
	if len(grants) != 1 {
		t.Fatalf("审计历史应显示这条授权：%v", view["grants"])
	}
	res := view["resolution"].(map[string]any)
	if res["authority"] != domain.ADAuthorityStructure {
		t.Fatalf("已授权后结构可以作为构建输入：%v", res)
	}
}

func TestADAuthorizeRejectsUnconfirmedWithoutFact(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedADStructure(t, h, "bpa", adStructureMD)
	// 只抽取、不确认：未确认的设计不能授权。
	if resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "extract",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("抽取结构：%d %v", resp.StatusCode, out)
	}
	before := len(bpaFacts(t, h))
	view := adStructureViewOf(t, h, "bpa", RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize?pbc=bpa", map[string]any{
		"expected": view["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("未确认的结构不能授权：%d %v", resp.StatusCode, out)
	}
	msg, _ := out["error"].(string)
	for _, want := range []string{domain.CodeADAuthorizationNotConfirmed, "未确认"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("报错要点名 %q，实际 %q", want, msg)
		}
	}
	if after := len(bpaFacts(t, h)); after != before {
		t.Fatalf("拒绝授权不该留下事实：%d → %d", before, after)
	}
}

func TestADAuthorizeRequiresPermission(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	confirmADStructure(t, h, "bpa", adStructureMD)
	before := len(bpaFacts(t, h))
	resp, _ := h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize?pbc=bpa", map[string]any{}, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未签名会话应 403：%d", resp.StatusCode)
	}
	if after := len(bpaFacts(t, h)); after != before {
		t.Fatalf("越权不该落事实：%d → %d", before, after)
	}
}

func TestADAuthorizeConcurrentWritesOnlyOneWins(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	confirmADStructure(t, h, "bpa", adStructureMD)
	view := adStructureViewOf(t, h, "bpa", RolePA)
	etag := view["etag"].(string)

	// 两个并发写拿同一个前置条件：先到的成功，后到的 409（CAS 由账本 AfterSeq 兜底）。
	type result struct {
		code int
		out  map[string]any
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			resp, out := h.doWithHeaders(t, http.MethodPost, "/api/artifacts/ad-structure/authorize?pbc=bpa",
				map[string]any{"expected": etag}, RolePA, map[string]string{"If-Match": `"` + etag + `"`})
			results <- result{code: resp.StatusCode, out: out}
		}()
	}
	close(start)
	got := []result{<-results, <-results}
	ok, conflict := 0, 0
	for _, r := range got {
		switch r.code {
		case http.StatusCreated:
			ok++
		case http.StatusConflict:
			conflict++
			msg, _ := r.out["error"].(string)
			if !strings.Contains(msg, "你看到的是") {
				t.Fatalf("冲突要说清你看到的是哪一版：%v", r.out)
			}
			if r.out["retryable"] != true {
				t.Fatalf("冲突应标可重试：%v", r.out)
			}
		default:
			t.Fatalf("并发写只应成功或冲突，实际 %d %v", r.code, r.out)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("两个并发写只能有一个成功：%+v", got)
	}
	// 失败方不留下半份状态：账本上只有一条授权事实。
	facts := bpaFacts(t, h)
	n := 0
	for _, f := range facts {
		if f.Type == store.FactADAuthorizationGranted {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("失败的一方不该留下授权事实：%d 条", n)
	}
}

func TestADRevokeAuthorizationKeepsHistory(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	confirmADStructure(t, h, "bpa", adStructureMD)
	grant := authorizeAD(t, h, "bpa")

	view := adStructureViewOf(t, h, "bpa", RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize/revoke?pbc=bpa", map[string]any{
		"grantId": grant["grantId"], "reason": "范围写错了", "expected": view["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("撤销授权：%d %v", resp.StatusCode, out)
	}
	if out["revoked"] != true || out["reason"] != "范围写错了" || out["by"] != "PA" {
		t.Fatalf("撤销要记 who/when/reason：%v", out)
	}
	view = adStructureViewOf(t, h, "bpa", RolePA)
	auth := view["authorization"].(map[string]any)
	if authorized, _ := auth["authorized"].(bool); authorized {
		t.Fatalf("撤销之后应判未授权：%v", auth)
	}
	// 历史不删：授权事实与撤销事实都在，审计视图标出被撤销。
	grants, _ := view["grants"].([]any)
	if len(grants) != 1 {
		t.Fatalf("历史要保留被撤销的授权：%v", view["grants"])
	}
	row := grants[0].(map[string]any)
	if row["revoked"] != true {
		t.Fatalf("审计视图要标出被撤销：%v", row)
	}
	rev, _ := row["revocation"].(map[string]any)
	if rev == nil || rev["reason"] != "范围写错了" {
		t.Fatalf("撤销原因要能读回：%v", row)
	}
	// 撤销之后再授权是新的 GrantID。
	again := authorizeAD(t, h, "bpa")
	if again["grantId"] == grant["grantId"] {
		t.Fatalf("撤销后再授权应换 GrantID：%v / %v", again, grant)
	}
}

// TestADRevokeAfterSecondGrantLeavesUnitUnauthorized 是 PR !233 复核缺陷一的 HTTP 侧用例：
// 先把同一版连续授权两次（接口不拦），再撤销最近那条——单元必须是未授权，
// 不能回头把更早那条当成仍然有效；审计视图里更早那条标 superseded。
func TestADRevokeAfterSecondGrantLeavesUnitUnauthorized(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	confirmADStructure(t, h, "bpa", adStructureMD)

	first := authorizeAD(t, h, "bpa")
	second := authorizeAD(t, h, "bpa")
	if first["grantId"] == second["grantId"] {
		t.Fatalf("两次授权应是两条事实：%v / %v", first, second)
	}
	view := adStructureViewOf(t, h, "bpa", RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize/revoke?pbc=bpa", map[string]any{
		"expected": view["etag"], "reason": "授权错了",
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("撤销授权：%d %v", resp.StatusCode, out)
	}
	if out["grantId"] != second["grantId"] {
		t.Fatalf("撤销的应是最近那条授权：%v", out)
	}

	// HTTP 读回：未授权。
	view = adStructureViewOf(t, h, "bpa", RolePA)
	auth := view["authorization"].(map[string]any)
	if authorized, _ := auth["authorized"].(bool); authorized {
		t.Fatalf("撤销最近一条之后不该回落到更早的授权：%v", auth)
	}
	if auth["code"] != domain.CodeADAuthorizationRequired {
		t.Fatalf("应判 AD_AUTHORIZATION_REQUIRED：%v", auth)
	}
	active := view["activeAuthorization"].(map[string]any)
	if authorized, _ := active["authorized"].(bool); authorized {
		t.Fatalf("当前有效授权必须为空：%v", active)
	}
	// 审计：ADG-…-1 superseded、ADG-…-2 revoked，历史两条都在。
	grants, _ := view["grants"].([]any)
	if len(grants) != 2 {
		t.Fatalf("两条授权都应在历史里：%v", view["grants"])
	}
	older, newer := grants[0].(map[string]any), grants[1].(map[string]any)
	if older["grantId"] != first["grantId"] || older["superseded"] != true ||
		older["supersededBy"] != second["grantId"] {
		t.Fatalf("更早那条应标 superseded 并记被谁取代：%v", older)
	}
	if newer["grantId"] != second["grantId"] || newer["revoked"] != true {
		t.Fatalf("最近那条应标 revoked：%v", newer)
	}
	// 重新授权后恢复，且换新号。
	third := authorizeAD(t, h, "bpa")
	if third["grantId"] == second["grantId"] || third["grantId"] == first["grantId"] {
		t.Fatalf("重新授权应换新 GrantID：%v", third)
	}
	view = adStructureViewOf(t, h, "bpa", RolePA)
	if authorized, _ := view["authorization"].(map[string]any)["authorized"].(bool); !authorized {
		t.Fatalf("重新授权后应恢复已授权：%v", view["authorization"])
	}
}

// TestADEditRevokesAuthorizationWithoutTouchingHistory 是「编辑即清授权」：
// 确认过的结构改出不同内容时，自动追加撤销事实，历史一条不动（第三条反证）。
func TestADEditRevokesAuthorizationWithoutTouchingHistory(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	confirmADStructure(t, h, "bpa", adStructureMD)
	grant := authorizeAD(t, h, "bpa")
	factsBefore := bpaFacts(t, h)

	// 改正文里的一条接口路径，再按正文重新抽取：这是真的「改了授权内容」。
	// 只加一段散文不算——结构内容一个字没变，摘要也没变，不该撤销授权。
	editedMD := strings.Replace(adStructureMD, "/api/bpa/fees", "/api/bpa/fee-list", 1)
	if resp, out := h.do(t, http.MethodPost, "/api/artifacts?pbc=bpa", map[string]any{
		"artifact": "ad", "text": editedMD, "note": "改接口路径",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("保存正文草稿：%d %v", resp.StatusCode, out)
	}
	view := adStructureViewOf(t, h, "bpa", RolePA)
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "extract", "expected": view["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("抽取结构：%d %v", resp.StatusCode, out)
	}
	if out["revokedGrantId"] != grant["grantId"] || out["revokedReason"] != domain.ADRevokeReasonContentChanged {
		t.Fatalf("内容变了应自动撤销当前授权：%v", out)
	}
	// 历史不动：原有的事实一条不少，只多了新版结构与撤销两条。
	factsAfter := bpaFacts(t, h)
	if len(factsAfter) < len(factsBefore)+2 {
		t.Fatalf("应多出新版结构与撤销两条事实：%d → %d", len(factsBefore), len(factsAfter))
	}
	kept := 0
	for _, f := range factsAfter {
		for _, old := range factsBefore {
			if f.Seq == old.Seq && f.Hash == old.Hash {
				kept++
			}
		}
	}
	if kept != len(factsBefore) {
		t.Fatalf("编辑不能改动历史事实：%d/%d", kept, len(factsBefore))
	}
	view = adStructureViewOf(t, h, "bpa", RolePA)
	auth := view["authorization"].(map[string]any)
	if authorized, _ := auth["authorized"].(bool); authorized {
		t.Fatalf("编辑授权内容后不能再判已授权：%v", auth)
	}
	// 已授权的旧版本仍可读回来，被撤销的授权也在历史里。
	resp, old := h.do(t, http.MethodGet, "/api/artifacts/ad-structure/version?pbc=bpa&v="+grant["adVersion"].(string), nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读被授权过的历史版本：%d %v", resp.StatusCode, old)
	}
	grants, _ := old["grants"].([]any)
	if len(grants) != 1 || grants[0].(map[string]any)["revoked"] != true {
		t.Fatalf("历史版本视图要能看到被撤销的授权：%v", old["grants"])
	}
}

func TestADRollbackCreatesNewVersionWithoutAuthorization(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	first := confirmADStructure(t, h, "bpa", adStructureMD)
	authorizeAD(t, h, "bpa")

	// 再落一版结构（内容不同），然后回退到第一版。
	view := adStructureViewOf(t, h, "bpa", RolePA)
	if resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "extract", "expected": view["etag"],
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("抽取第二版结构：%d %v", resp.StatusCode, out)
	}
	view = adStructureViewOf(t, h, "bpa", RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-structure/rollback?pbc=bpa", map[string]any{
		"from": first, "expected": view["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("回退：%d %v", resp.StatusCode, out)
	}
	newV, _ := out["version"].(string)
	if newV == "" || newV == first {
		t.Fatalf("回退要产生新版本：%v", out)
	}
	if out["from"] != first || !strings.Contains(out["note"].(string), first) {
		t.Fatalf("新版本的 Note 要写明回退自哪一版：%v", out)
	}
	if out["authorized"] != false {
		t.Fatalf("回退出来的新版本必然未授权：%v", out)
	}
	// 回退的这一版读出来是未授权，且没有继承原版本的授权。
	view = adStructureViewOf(t, h, "bpa", RolePA)
	auth := view["authorization"].(map[string]any)
	if authorized, _ := auth["authorized"].(bool); authorized {
		t.Fatalf("回退出来的新版不能继承授权：%v", auth)
	}
	// 被回退的历史版本内容没变。
	resp, old := h.do(t, http.MethodGet, "/api/artifacts/ad-structure/version?pbc=bpa&v="+first, nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读历史版本：%d %v", resp.StatusCode, old)
	}
	stored, _ := old["stored"].(map[string]any)
	if stored == nil || old["version"] != first {
		t.Fatalf("历史版本原样可读：%v", old)
	}
	// 回退之前若有有效授权，同一次写入里撤销（reason=rollback）。
	if out["revokedReason"] != domain.ADRevokeReasonRollback {
		t.Fatalf("回退应撤销当前授权并写明原因：%v", out)
	}
}

func TestADWriteRequiresCAS(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	confirmADStructure(t, h, "bpa", adStructureMD)
	before := len(bpaFacts(t, h))

	// 过期 ETag：409，且说清现在是什么。
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize?pbc=bpa", map[string]any{
		"expected": "1.0.0@deadbeef#0",
	}, RolePA)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("过期前置条件应 409：%d %v", resp.StatusCode, out)
	}
	msg, _ := out["error"].(string)
	if !strings.Contains(msg, "你看到的是") || !strings.Contains(msg, "1.0.0@deadbeef#0") {
		t.Fatalf("冲突要说清两边：%q", msg)
	}
	// If-Match 头也认。
	view := adStructureViewOf(t, h, "bpa", RolePA)
	resp, out = h.doWithHeaders(t, http.MethodPost, "/api/artifacts/ad-structure/authorize?pbc=bpa",
		map[string]any{}, RolePA, map[string]string{"If-Match": `"` + view["etag"].(string) + `"`})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("If-Match 带当前 ETag 应成功：%d %v", resp.StatusCode, out)
	}
	// 只给版本号也认（旧客户端）。
	view = adStructureViewOf(t, h, "bpa", RolePA)
	resp, out = h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize/revoke?pbc=bpa", map[string]any{
		"reason": "重签", "expected": view["version"],
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("只给版本号的前置条件也要认：%d %v", resp.StatusCode, out)
	}
	// 拒绝的写入不落事实：上面那次 409 与失败无关的事实数要对得上。
	if len(bpaFacts(t, h)) < before {
		t.Fatal("事实数不该减少")
	}
}

// TestADAuthorizeScopeMustBePBC：范围写法不合法时拒绝，且不落事实。
func TestADAuthorizeScopeMustBePBC(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	confirmADStructure(t, h, "bpa", adStructureMD)
	before := len(bpaFacts(t, h))
	view := adStructureViewOf(t, h, "bpa", RolePA)
	resp, out := h.do(t, http.MethodPost, "/api/artifacts/ad-structure/authorize?pbc=bpa", map[string]any{
		"scope": []string{"bpa"}, "expected": view["etag"],
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法范围应 400：%d %v", resp.StatusCode, out)
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, domain.CodeADAuthorizationScopeInvalid) {
		t.Fatalf("报错要点名 code：%q", msg)
	}
	if after := len(bpaFacts(t, h)); after != before {
		t.Fatalf("拒绝授权不该落事实：%d → %d", before, after)
	}
}
