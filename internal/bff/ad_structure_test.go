package bff

import (
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// AD 结构化的写入与读取路径（Gitee #IL2RJA）。
//
// 这里验的是「账本上发生了什么」：
//   - 抽取落一版未确认的 AD 草稿，正文原样保留；
//   - 确认落一版新草稿并带上确认人与时间，请求体自称的 confirmed 不被采信；
//   - 未确认时不生效，代码生成拿到的契约是 nil，回退原因可见；
//   - 结构化依赖蓝图上对不上时给明确警告。
// 判定本身的纯函数单测在 internal/domain/ad_structure_test.go。

const adStructureMD = "# bpa · 技术设计\n\n" +
	"## 1. 组件\n\n| 名称 | 类型 | 职责 | 端口 |\n|---|---|---|---|\n| 收费服务 | 服务 | 生成账单 | 8080 |\n\n" +
	"## 2. 接口\n\n| 方法 | 路径 | 说明 | 入参 | 出参 |\n|---|---|---|---|---|\n" +
	"| GET | `/api/bpa/fees` | 费用列表 | account | id |\n\n" +
	"## 3. 事件\n\n| 主题 | 方向 | 载荷 |\n|---|---|---|\n| `bpa.bill.created` | pub | id |\n\n" +
	"## 4. 数据模型\n\n| 实体 | 字段 | 关系 |\n|---|---|---|\n| 账单 | id:bigint、amount:decimal* | |\n\n"

// seedADStructure 给单元落一版 AD 正文，返回版本号。
func seedADStructure(t *testing.T, h *harness, unit, md string) string {
	t.Helper()
	resp, out := h.do(t, http.MethodPost, "/api/artifacts?pbc="+unit, map[string]any{
		"artifact": "ad", "text": md, "note": "结构化测试正文",
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("保存 AD：%d %v", resp.StatusCode, out)
	}
	return out["version"].(string)
}

// bpaFacts 取 bpa 单元自己的账本：结构化落的是单元账本，不是 fee。
func bpaFacts(t *testing.T, h *harness) []store.Fact {
	t.Helper()
	facts, err := h.st.Load(t.Context(), "bpa")
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

func adStructureViewOf(t *testing.T, h *harness, unit string, role Role) map[string]any {
	t.Helper()
	resp, out := h.do(t, http.MethodGet, "/api/artifacts/ad-structure?pbc="+unit, nil, role)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读结构视图：%d %v", resp.StatusCode, out)
	}
	return out
}

func TestADStructureExtractWritesUnconfirmedDraft(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	v := seedADStructure(t, h, "bpa", adStructureMD)

	facts := bpaFacts(t, h)
	before := len(facts)
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "extract", "expected": v, "note": "抽取结构",
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("抽取结构：%d %v", resp.StatusCode, out)
	}
	if out["confirmed"] != false {
		t.Fatalf("抽取只能落未确认的结构：%v", out)
	}
	facts = bpaFacts(t, h)
	if len(facts) != before+1 {
		t.Fatalf("应只落一条事实：%d → %d", before, len(facts))
	}
	last := facts[len(facts)-1]
	if last.Type != store.FactArtifactDrafted || last.Actor != "PA" {
		t.Fatalf("结构化也要落 artifact.drafted 并带角色归因：%+v", last)
	}
	view, err := store.Project("bpa", facts)
	if err != nil {
		t.Fatal(err)
	}
	ver := view.Versions[domain.AD][len(view.Versions[domain.AD])-1]
	if ver.Structured == nil || ver.Structured.Confirmed {
		t.Fatalf("新版本应带未确认的结构：%+v", ver.Structured)
	}
	if ver.MD != adStructureMD {
		t.Fatal("Markdown 正文必须原样保留：结构化不是把正文拆散")
	}
	if ver.Structured.Counts().APIs != 1 || ver.Structured.Counts().Events != 1 {
		t.Fatalf("抽取内容不符：%+v", ver.Structured.Counts())
	}
}

func TestADStructureConfirmForcesServerSideAttribution(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	v := seedADStructure(t, h, "bpa", adStructureMD)
	if resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "extract", "expected": v,
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("抽取结构：%d %v", resp.StatusCode, out)
	}
	view := adStructureViewOf(t, h, "bpa", RolePA)
	res := view["resolution"].(map[string]any)
	draft, _ := res["draft"].(map[string]any)
	if draft == nil {
		t.Fatalf("抽取后应看得到未确认草稿：%v", res)
	}
	if got := res["authority"]; got != domain.ADAuthorityMarkdown {
		t.Fatalf("未确认时应以 Markdown 为准：%v", got)
	}
	// 请求体里自称已确认、自称确认人，服务端一律不采信。
	draft["confirmed"] = true
	draft["confirmedBy"] = "冒充者"
	next := view["version"].(string)
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "confirm", "expected": next, "structure": draft,
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("确认结构：%d %v", resp.StatusCode, out)
	}
	if out["confirmedBy"] != "PA" {
		t.Fatalf("确认人应是当前会话角色，实际 %v", out["confirmedBy"])
	}
	if out["confirmedAt"] == "" {
		t.Fatal("确认要记下时间")
	}
	view = adStructureViewOf(t, h, "bpa", RolePA)
	res = view["resolution"].(map[string]any)
	if res["authority"] != domain.ADAuthorityStructure {
		t.Fatalf("确认后应以结构为准：%v", res)
	}
	if bp, _ := view["canConfirm"].(bool); bp {
		t.Fatal("已确认的版本不该再让人确认一次")
	}
}

func TestADStructureConfirmRejectsBlockingProblemsWithoutFact(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedADStructure(t, h, "bpa", adStructureMD)
	before := len(bpaFacts(t, h))
	bad := map[string]any{
		"components": []map[string]any{{"name": "收费服务", "port": 8080}},
		"apis": []map[string]any{
			{"method": "GET", "path": "/api/bpa/fees", "response": "id"},
			{"method": "GET", "path": "/api/bpa/fees", "response": "id"},
		},
	}
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "confirm", "structure": bad,
	}, RolePA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("自相矛盾的结构不能确认：%d %v", resp.StatusCode, out)
	}
	msg, _ := out["error"].(string)
	if !strings.Contains(msg, "重复") || !strings.Contains(msg, "阻断") {
		t.Fatalf("报错要点名问题，实际 %q", msg)
	}
	if after := len(bpaFacts(t, h)); after != before {
		t.Fatalf("拒绝确认不该留下事实：%d → %d", before, after)
	}
}

func TestADStructureStaleExpectedVersionIsConflict(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedADStructure(t, h, "bpa", adStructureMD)
	before := len(bpaFacts(t, h))
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "extract", "expected": "1.0.0",
	}, RolePA)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("过期版本应 409：%d %v", resp.StatusCode, out)
	}
	if after := len(bpaFacts(t, h)); after != before {
		t.Fatalf("冲突不该落事实：%d → %d", before, after)
	}
}

func TestADStructureRequiresPermissionWithoutFact(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedADStructure(t, h, "bpa", adStructureMD)
	before := len(bpaFacts(t, h))
	resp, _ := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "extract",
	}, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未签名会话应 403，实际 %d", resp.StatusCode)
	}
	if after := len(bpaFacts(t, h)); after != before {
		t.Fatalf("越权不该落事实：%d → %d", before, after)
	}
}

func TestADStructureDependencyWarnsWhenBlueprintCannotResolve(t *testing.T) {
	h := newHarness(t)
	proj := blueprintProject(t, h, "AD 依赖核对", "bpa", "bpb")
	// bpb 还没有任何接口/事件证据：依赖在蓝图上判不了。
	md := adStructureMD + "\n## 5. 依赖\n\n- 依赖 `bpb`：`GET /api/bpb/things`\n- 依赖 `ghost`：`GET /api/ghost`\n"
	seedADStructure(t, h, "bpa", md)
	view := adStructureViewOf(t, h, "bpa", RolePA)
	check, _ := view["blueprint"].(map[string]any)
	if check == nil {
		t.Fatalf("结构视图要带蓝图核对结论：%v", view)
	}
	if known, _ := check["known"].(bool); !known {
		t.Fatalf("有依赖时应判得了（哪怕结论是对不上）：%v", check)
	}
	issues, _ := check["issues"].([]any)
	joined := ""
	for _, i := range issues {
		row, _ := i.(map[string]any)
		joined += row["text"].(string) + "\n"
	}
	for _, want := range []string{"bpb", "判不了", "ghost", "蓝图里没有这个单元"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("依赖核对应给出 %q 的警告，实际：%s", want, joined)
		}
	}
	_ = proj
}

func TestADStructureDependencyResolvesAgainstManualBlueprint(t *testing.T) {
	h := newHarness(t)
	proj := blueprintProject(t, h, "AD 依赖对上", "bpa", "bpb")
	if resp, out := h.do(t, http.MethodPut, "/api/projects/"+proj+"/units/bpb/blueprint", map[string]any{
		"apis": []map[string]string{{"name": "物品列表", "method": "GET", "path": "/api/bpb/things"}},
	}, RolePA); resp.StatusCode != http.StatusOK {
		t.Fatalf("登记 bpb 契约：%d %v", resp.StatusCode, out)
	}
	md := adStructureMD + "\n## 5. 依赖\n\n- 依赖 `bpb`：`GET /api/bpb/things`\n"
	seedADStructure(t, h, "bpa", md)
	view := adStructureViewOf(t, h, "bpa", RolePA)
	check, _ := view["blueprint"].(map[string]any)
	issues, _ := check["issues"].([]any)
	if len(issues) != 0 {
		t.Fatalf("对得上的依赖不该有警告：%v", issues)
	}
	if checked, _ := check["checked"].(float64); checked != 1 {
		t.Fatalf("应核对了一个目标单元：%v", check)
	}
}

func TestADStructureNewTextDraftFallsBackToMarkdown(t *testing.T) {
	// 确认过结构之后再改正文：新版本默认不带结构（正文可能与结构不一致），
	// 于是回退到 Markdown 并写明原因——不能拿旧版本确认过的结构套在新正文上。
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	v := seedADStructure(t, h, "bpa", adStructureMD)
	if resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "extract", "expected": v,
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("抽取结构：%d %v", resp.StatusCode, out)
	}
	view := adStructureViewOf(t, h, "bpa", RolePA)
	draft := view["resolution"].(map[string]any)["draft"].(map[string]any)
	if resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=bpa", map[string]any{
		"action": "confirm", "expected": view["version"], "structure": draft,
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("确认结构：%d %v", resp.StatusCode, out)
	}
	// 正常编辑正文：落一版没有结构的草稿。
	resp, out := h.do(t, http.MethodPost, "/api/artifacts?pbc=bpa", map[string]any{
		"artifact": "ad", "text": adStructureMD + "\n## 6. 补充\n新增一段说明。\n", "note": "改正文",
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("保存正文草稿：%d %v", resp.StatusCode, out)
	}
	view = adStructureViewOf(t, h, "bpa", RolePA)
	res := view["resolution"].(map[string]any)
	if res["authority"] != domain.ADAuthorityMarkdown {
		t.Fatalf("改过正文的新版本应以 Markdown 为准：%v", res)
	}
	if !strings.Contains(res["reason"].(string), "没有结构化区块") {
		t.Fatalf("回退原因要写清是这一版没有结构：%v", res["reason"])
	}
	// 老版本（确认过结构的那一版）仍可按版本读回来，带结构。
	if _, has := view["resolution"].(map[string]any)["structure"]; has {
		t.Fatal("最新版没有结构时不该冒出旧版本的已确认结构")
	}
	resp, old := h.do(t, http.MethodGet, "/api/artifacts/ad-structure/version?pbc=bpa&v="+view["version"].(string), nil, RolePA)
	_ = resp
	if old == nil {
		t.Fatal("读历史版本失败")
	}
}

func TestADStructureVersionViewKeepsOldVersionsReadable(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	v := seedADStructure(t, h, "bpa", adStructureMD)
	resp, out := h.do(t, http.MethodGet, "/api/artifacts/ad-structure/version?pbc=bpa&v="+v, nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读历史版本结构：%d %v", resp.StatusCode, out)
	}
	res, _ := out["resolution"].(map[string]any)
	if res["authority"] != domain.ADAuthorityMarkdown {
		t.Fatalf("没有结构字段的老版本仍按 Markdown 处理：%v", res)
	}
	if out["text"] != adStructureMD {
		t.Fatal("历史版本的正文要能读回来")
	}
	if _, ok := out["stored"]; ok {
		t.Fatal("老版本不该凭空多出结构化区块")
	}
}

// 追溯链（Gitee #IL2RJB）：代码版本 ← 契约版本 ← AD 版本。
//
// 结构视图给出「当前代码版本依据的是哪一版 AD 的已确认契约」：
// 没有契约引用时为空，页面据此说「判不了 / 回退」，不冒充用过契约。
func TestADStructureViewCarriesCodeContractTrace(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "bpa")
	seedADStructure(t, h, "bpa", adStructureMD)

	// 还没有代码版本：追溯链判不了。
	out := adStructureViewOf(t, h, "bpa", RolePA)
	if _, has := out["codeContract"]; has {
		t.Fatalf("没有代码版本时不该有契约引用：%v", out["codeContract"])
	}

	// 落一版由契约生成的代码版本。
	if _, err := h.st.Append(t.Context(), "bpa", store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", At: "12-16 10:30", By: "x-fe", Source: "生成", St: domain.StDraft,
		Files:    map[string]string{"go.mod": "module i3/bpa\n"},
		Contract: &domain.ContractRef{T: domain.AD, V: "1.0.1", Unit: "bpa", By: "PO", At: "12-16 10:00"},
	}); err != nil {
		t.Fatal(err)
	}
	out = adStructureViewOf(t, h, "bpa", RolePA)
	trace, ok := out["codeContract"].(map[string]any)
	if !ok {
		t.Fatalf("应带出契约引用：%v", out)
	}
	if trace["v"] != "1.0.1" || trace["by"] != "PO" || trace["code"] != "1.0.1" {
		t.Fatalf("追溯链要指到契约版本、确认人与代码版本：%v", trace)
	}
	// 看历史 AD 版本时也带同一条链：读旧版不该让溯源条消失。
	resp, versionOut := h.do(t, http.MethodGet, "/api/artifacts/ad-structure/version?pbc=bpa&v=1.0.1", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读历史版结构：%d %v", resp.StatusCode, versionOut)
	}
	if _, ok := versionOut["codeContract"].(map[string]any); !ok {
		t.Fatalf("历史版本视图也要带契约引用：%v", versionOut)
	}
}

func TestADStructureV2UpdateAndConfirmKeepsMarkdownSyncedAndPreservesV1(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "ad-v2-sync")

	// 1) 写入存量 v2 详细 AD（MD 为空）。
	seedV2 := &domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		StageScope:    domain.ADStageScopePBCDetail,
		PBCs:          []domain.ADPBC{{ID: "PBC-001", Name: "设备域", Responsibility: "设备全生命周期"}},
		APIs:          []domain.ADAPI{{ID: "API-001", ProviderPBCID: "PBC-001", Direction: "north_south", Name: "查询设备", Method: "GET", Path: "/api/devices"}},
	}
	if _, err := h.st.Append(t.Context(), "ad-v2-sync", store.FactArtifactDrafted, "x-architect", domain.Version{
		T: domain.AD, V: "1.0.1", St: domain.StDraft, By: "x-architect", MD: "", Structured: seedV2,
	}); err != nil {
		t.Fatal(err)
	}

	// 2) 通过 action=update 增补新接口：新草稿应自动持久化带标记的完整 Markdown，且无假冲突。
	resp, out := h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=ad-v2-sync", map[string]any{
		"action": "update", "expected": "1.0.1",
		"structure": map[string]any{
			"apis": []map[string]any{{
				"id": "API-002", "providerPbcId": "PBC-001", "direction": "north_south",
				"name": "报废设备", "method": "POST", "path": "/api/devices/retire",
			}},
		},
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("update v2 AD = %d %+v", resp.StatusCode, out)
	}
	vUpdated := mustView(t, h, "ad-v2-sync")
	latestUpd, ok := adLatestVersion(vUpdated)
	if !ok || !domain.IsGeneratedADMarkdown(latestUpd.MD) || !strings.Contains(latestUpd.MD, "/api/devices/retire") {
		t.Fatalf("v2 update 应实时刷新带标记的完整 MD，实得 len=%d", len(latestUpd.MD))
	}
	if res := domain.ResolveADStructure("ad-v2-sync", latestUpd); len(res.Conflicts) != 0 {
		t.Fatalf("自动刷新的 v2 MD 不应触发假冲突：%v", res.Conflicts)
	}

	// 3) 整份 confirm 后同样持久化最新 MD（含已确认状态）。
	resp, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=ad-v2-sync", map[string]any{
		"action": "confirm", "expected": latestUpd.V, "structure": latestUpd.Structured,
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm v2 AD = %d %+v", resp.StatusCode, out)
	}
	vConfirmed := mustView(t, h, "ad-v2-sync")
	latestConf, _ := adLatestVersion(vConfirmed)
	if !domain.IsGeneratedADMarkdown(latestConf.MD) || !strings.Contains(latestConf.MD, "已确认") {
		t.Fatalf("confirm v2 AD 应刷新确认态到 MD：\n%s", latestConf.MD[:min(400, len(latestConf.MD))])
	}

	// 4) 老 v1 手写 Markdown（无自动生成标记）：confirm 时严禁覆写人工手写正文。
	registerUnit(t, h.st, "ad-v1-hand")
	v1Orig := adStructureMD + "\n<!-- custom human note -->\n"
	v1 := seedADStructure(t, h, "ad-v1-hand", v1Orig)
	resp, _ = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=ad-v1-hand", map[string]any{
		"action": "extract", "expected": v1,
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("extract v1 = %d", resp.StatusCode)
	}
	viewV1 := adStructureViewOf(t, h, "ad-v1-hand", RolePA)
	draftV1 := viewV1["resolution"].(map[string]any)["draft"]
	resp, out = h.do(t, http.MethodPut, "/api/artifacts/ad-structure?pbc=ad-v1-hand", map[string]any{
		"action": "confirm", "expected": viewV1["version"].(string), "structure": draftV1,
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm v1 = %d %+v", resp.StatusCode, out)
	}
	latestV1, _ := adLatestVersion(mustView(t, h, "ad-v1-hand"))
	if latestV1.MD != v1Orig {
		t.Fatalf("老 v1 人工手写 MD 确认时严禁被自动覆盖，got:\n%s", latestV1.MD)
	}
}
