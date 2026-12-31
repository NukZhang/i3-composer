package bff

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/mcp"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 锦程侧 MCP 服务（Gitee #IL367H）：鉴权、令牌生命周期、三个工具，以及对真实 HTTP 的链路。
//
// 全部用例都打 harness 那台 httptest 服务，走生产同一条路由、同一份签名会话与
// 同一本（fake Dapr 上的）事实日志——没有一条去连真实 WorkBuddy。
// 它们证明的是「协议、鉴权、落账形状正确」，不是「与 WorkBuddy 联调成功」。

const mcpTestPasswordNeverStored = "i3mcp_test_token_do_not_leak_2f7a"

type mcpClient struct {
	t     *testing.T
	h     *harness
	token string
}

// rpc 发一条 JSON-RPC 请求；scope 由令牌决定，测试里通过 token 字段给。
func (c mcpClient) rpc(method string, params any) (*http.Response, map[string]any) {
	c.t.Helper()
	req := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		req["params"] = params
	}
	b, _ := json.Marshal(req)
	return c.raw(b)
}

// notify 发一条通知：JSON-RPC 里「没有 id」就是通知，期望 204 且无响应体。
func (c mcpClient) notify(method string) (*http.Response, map[string]any) {
	c.t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	return c.raw(b)
}

func (c mcpClient) raw(body []byte) (*http.Response, map[string]any) {
	c.t.Helper()
	httpReq, err := http.NewRequest(http.MethodPost, c.h.srv.URL+"/mcp", bytes.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		c.t.Fatal(err)
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	return resp, out
}

func (c mcpClient) call(tool string, args map[string]any) (*http.Response, map[string]any) {
	c.t.Helper()
	return c.rpc("tools/call", map[string]any{"name": tool, "arguments": args})
}

// toolText 取 tools/call 的文本结果。
func toolText(t *testing.T, out map[string]any) (string, bool) {
	t.Helper()
	result, ok := out["result"].(map[string]any)
	if !ok {
		t.Fatalf("期望 tools/call 结果，实际 %v", out)
	}
	content := result["content"].([]any)[0].(map[string]any)
	return content["text"].(string), result["isError"] == true
}

// seedProjects 建一个非默认项目（默认项目 p1 允许直接保存 BRD，不需要登记）。
func seedProjects(t *testing.T, h *harness, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA",
			map[string]any{"id": id, "name": "MCP 验收 " + id}); err != nil {
			t.Fatal(err)
		}
	}
}

// issueMCPToken 走真实接口生成一把令牌（SA），返回明文。
func issueMCPToken(t *testing.T, h *harness, project string) (id, token, mask string) {
	t.Helper()
	resp, out := h.do(t, http.MethodPost, "/api/integrations/mcp/tokens", map[string]string{"project": project}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("生成令牌应 201，实际 %d %v", resp.StatusCode, out)
	}
	token, _ = out["token"].(string)
	id, _ = out["id"].(string)
	mask, _ = out["mask"].(string)
	if token == "" || id == "" || mask == "" {
		t.Fatalf("生成回执缺字段：%v", out)
	}
	if !strings.HasPrefix(token, "i3mcp_") {
		t.Fatalf("令牌应带可辨认前缀：%q", token)
	}
	return id, token, mask
}

func ledgerFacts(t *testing.T, h *harness, ledger string) []store.Fact {
	t.Helper()
	facts, err := h.st.Load(t.Context(), ledger)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

// assertTokenNotStored 逐条检查账本事实里没有令牌明文。
func assertTokenNotStored(t *testing.T, facts []store.Fact, token string) {
	t.Helper()
	for _, f := range facts {
		if strings.Contains(string(f.Payload), token) || strings.Contains(f.Actor, token) {
			t.Fatalf("账本事实 %s 落进了令牌明文：%s", f.Type, f.Payload)
		}
	}
}

func TestMCPHandshakeAndToolsListOverHTTP(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a")
	_, token, _ := issueMCPToken(t, h, "p-mcp-a")
	c := mcpClient{t: t, h: h, token: token}

	resp, out := c.rpc("initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "WorkBuddy"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initialize 应 200，实际 %d %v", resp.StatusCode, out)
	}
	result := out["result"].(map[string]any)
	if result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("协议版本不对：%v", result["protocolVersion"])
	}
	if result["serverInfo"].(map[string]any)["name"] != "ginloop" {
		t.Fatalf("serverInfo.name 应为 ginloop：%v", result["serverInfo"])
	}
	if _, ok := result["capabilities"].(map[string]any)["tools"]; !ok {
		t.Fatalf("capabilities 必须声明 tools：%v", result["capabilities"])
	}

	resp, out = c.notify("notifications/initialized")
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("通知应 204，实际 %d", resp.StatusCode)
	}

	_, out = c.rpc("tools/list", nil)
	tools := out["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 14 {
		t.Fatalf("应有 14 个工具，实际 %d", len(tools))
	}

	resp, out = c.rpc("ping", nil)
	if resp.StatusCode != http.StatusOK || out["result"] == nil {
		t.Fatalf("ping 应 200 + 空 result，实际 %d %v", resp.StatusCode, out)
	}

	// 未知方法 -32601；参数错 -32602。两者都是 HTTP 200 的 JSON-RPC 错误。
	_, out = c.rpc("resources/list", nil)
	if out["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("未知方法应 -32601：%v", out)
	}
	_, out = c.call(mcp.ToolGetBRDVersion, map[string]any{"project": "p-mcp-a"})
	if out["error"].(map[string]any)["code"].(float64) != -32602 {
		t.Fatalf("缺 version 应 -32602：%v", out)
	}
}

func TestMCPAuthFailuresAre401AndWriteNothing(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a", "p-mcp-b")
	id, token, _ := issueMCPToken(t, h, "p-mcp-a")

	unitsBefore := len(ledgerFacts(t, h, unitsLog))
	integrationsBefore := len(ledgerFacts(t, h, integrationsLog))

	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"submit_brd_draft","arguments":{"project":"p-mcp-a","text":"# 偷写"}}}`

	// 1) 没有令牌。
	c := mcpClient{t: t, h: h}
	resp, out := c.raw([]byte(body))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无令牌应 401，实际 %d", resp.StatusCode)
	}
	if out["error"] == nil {
		t.Fatalf("401 也应是 JSON-RPC 错误对象：%v", out)
	}
	if msg, _ := out["error"].(map[string]any)["message"].(string); !strings.Contains(msg, "~/.workbuddy/mcp.json") {
		t.Fatalf("无令牌 401 提示应指向 WorkBuddy 桌面端 ~/.workbuddy/mcp.json，实际：%q", msg)
	}

	// 2) 错令牌。
	c.token = token + "x"
	resp, _ = c.raw([]byte(body))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错令牌应 401，实际 %d", resp.StatusCode)
	}

	// 3) 吊销后立即失效。
	c.token = token
	resp, _ = c.raw([]byte(body))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("有效令牌应放行，实际 %d", resp.StatusCode)
	}
	if resp, out := h.do(t, http.MethodDelete, "/api/integrations/mcp/tokens/"+id+"?proj=p-mcp-a", nil, RoleSA); resp.StatusCode != http.StatusOK {
		t.Fatalf("吊销应 200，实际 %d %v", resp.StatusCode, out)
	}
	unitsAfterRevoke := len(ledgerFacts(t, h, unitsLog))
	resp, _ = c.raw([]byte(body))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("吊销后应 401，实际 %d", resp.StatusCode)
	}

	// 4) 跨项目 403：新令牌绑 p-mcp-a，却去写 p-mcp-b。
	_, token2, _ := issueMCPToken(t, h, "p-mcp-a")
	c.token = token2
	crossBody := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"submit_brd_draft","arguments":{"project":"p-mcp-b","text":"# 越权"}}}`
	resp, out = c.raw([]byte(crossBody))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("跨项目应 403，实际 %d %v", resp.StatusCode, out)
	}

	// 所有失败都不落 BRD 事实：吊销前那次放行写了一条，之后的失败一条都没加。
	unitsAfter := len(ledgerFacts(t, h, unitsLog))
	if unitsAfter != unitsAfterRevoke {
		t.Fatalf("鉴权失败不应落 BRD 事实：吊销后 %d，最后 %d", unitsAfterRevoke, unitsAfter)
	}
	if len(ledgerFacts(t, h, integrationsLog)) < integrationsBefore {
		t.Fatal("integrations 账本不应减少")
	}
	if len(ledgerFacts(t, h, unitsLog)) < unitsBefore {
		t.Fatal("units 账本不应减少")
	}
}

func TestMCPTokenStoresDigestOnly(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a")
	id, token, mask := issueMCPToken(t, h, "p-mcp-a")
	if mask != "i3mc****2f7a" && !strings.Contains(mask, "****") {
		t.Fatalf("掩码形状不对：%q", mask)
	}

	// 回执带明文一次；列表接口只有掩码。
	resp, out := h.do(t, http.MethodGet, "/api/integrations/mcp?proj=p-mcp-a", nil, RoleSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读列表应 200，实际 %d %v", resp.StatusCode, out)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), token) {
		t.Fatalf("列表接口回显了令牌明文：%s", raw)
	}
	tokens := out["tokens"].([]any)
	if len(tokens) != 1 || tokens[0].(map[string]any)["mask"] != mask {
		t.Fatalf("列表应有这一把令牌与掩码：%v", tokens)
	}

	// 账本里没有明文，也没有 32 字节摘要的 hex。
	assertTokenNotStored(t, ledgerFacts(t, h, integrationsLog), token)
	assertTokenNotStored(t, ledgerFacts(t, h, unitsLog), token)
	digest := mcpDigest(token)
	if strings.Contains(string(factsJSON(t, h, integrationsLog)), hexOf(digest)) {
		t.Fatal("账本不应落令牌摘要")
	}
	if id == "" {
		t.Fatal("令牌 id 不应为空")
	}
}

func hexOf(d [32]byte) string {
	const hexDigits = "0123456789abcdef"
	out := make([]byte, 0, 64)
	for _, b := range d {
		out = append(out, hexDigits[b>>4], hexDigits[b&0x0f])
	}
	return string(out)
}

func factsJSON(t *testing.T, h *harness, ledger string) []byte {
	t.Helper()
	raw, err := json.Marshal(ledgerFacts(t, h, ledger))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestMCPTokenRotationInvalidatesOldToken(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a")
	id, oldToken, _ := issueMCPToken(t, h, "p-mcp-a")

	resp, out := h.do(t, http.MethodPost, "/api/integrations/mcp/tokens",
		map[string]string{"project": "p-mcp-a", "tokenId": id}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("轮换应 201，实际 %d %v", resp.StatusCode, out)
	}
	newToken := out["token"].(string)
	if newToken == oldToken {
		t.Fatal("轮换必须换一个新值")
	}
	if out["id"] != id {
		t.Fatalf("轮换沿用同一个 id：%v", out)
	}

	old := mcpClient{t: t, h: h, token: oldToken}
	if resp, _ := old.rpc("ping", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("旧令牌轮换后应 401，实际 %d", resp.StatusCode)
	}
	fresh := mcpClient{t: t, h: h, token: newToken}
	if resp, _ := fresh.rpc("ping", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("新令牌应可用，实际 %d", resp.StatusCode)
	}

	// 已吊销的令牌不能轮换。
	if _, out := h.do(t, http.MethodDelete, "/api/integrations/mcp/tokens/"+id+"?proj=p-mcp-a", nil, RoleSA); out == nil {
		t.Fatal("吊销失败")
	}
	if resp, _ := h.do(t, http.MethodPost, "/api/integrations/mcp/tokens",
		map[string]string{"project": "p-mcp-a", "tokenId": id}, RoleSA); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("已吊销的令牌不能轮换，应 400，实际 %d", resp.StatusCode)
	}
}

func TestMCPTokenConfigPermissions(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a")
	before := len(ledgerFacts(t, h, integrationsLog))
	for _, role := range []Role{RolePA, RoleBA, RoleDA} {
		if resp, _ := h.do(t, http.MethodPost, "/api/integrations/mcp/tokens",
			map[string]string{"project": "p-mcp-a"}, role); resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s 生成令牌应 403，实际 %d", role, resp.StatusCode)
		}
	}
	if resp, _ := h.do(t, http.MethodPost, "/api/integrations/mcp/tokens",
		map[string]string{"project": "p-mcp-a"}, ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("匿名生成令牌应 403，实际 %d", resp.StatusCode)
	}
	if got := len(ledgerFacts(t, h, integrationsLog)); got != before {
		t.Fatalf("越权不应落账：%d → %d", before, got)
	}
	// 读列表：PA 可以（与连接器读列表同口径），BA/DA 不行。
	if resp, _ := h.do(t, http.MethodGet, "/api/integrations/mcp?proj=p-mcp-a", nil, RolePA); resp.StatusCode != http.StatusOK {
		t.Fatalf("PA 读列表应 200，实际 %d", resp.StatusCode)
	}
	if resp, _ := h.do(t, http.MethodGet, "/api/integrations/mcp?proj=p-mcp-a", nil, RoleBA); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("BA 读列表应 403，实际 %d", resp.StatusCode)
	}
}

func TestMCPListAndGetBRD(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a")
	_, token, _ := issueMCPToken(t, h, "p-mcp-a")
	c := mcpClient{t: t, h: h, token: token}

	if _, out := c.call(mcp.ToolSubmitBRDDraft, map[string]any{
		"project": "p-mcp-a", "text": "# 需求\n第一版正文",
	}); out["error"] != nil {
		t.Fatalf("提交应成功：%v", out)
	}

	text, isErr := toolText(t, resultOf(t, c, mcp.ToolListBRDVersions, map[string]any{"project": "p-mcp-a"}))
	if isErr {
		t.Fatalf("列表不应失败：%s", text)
	}
	var listed struct {
		Project  string              `json:"project"`
		Versions []mcp.VersionSummary `json:"versions"`
	}
	if err := json.Unmarshal([]byte(text), &listed); err != nil {
		t.Fatalf("列表不是 JSON 摘要：%v\n%s", err, text)
	}
	if len(listed.Versions) != 1 || listed.Versions[0].V != "v0.1" || listed.Versions[0].St != domain.StDraft {
		t.Fatalf("版本摘要不对：%+v", listed.Versions)
	}
	if listed.Versions[0].Source != domain.SourceWorkBuddy {
		t.Fatalf("来源应为 WorkBuddy：%+v", listed.Versions[0])
	}
	if listed.Versions[0].Words != len([]rune("# 需求\n第一版正文")) {
		t.Fatalf("字数不对：%d", listed.Versions[0].Words)
	}
	if strings.Contains(text, "第一版正文") {
		t.Fatalf("版本摘要不得带正文：%s", text)
	}

	text, isErr = toolText(t, resultOf(t, c, mcp.ToolGetBRDVersion, map[string]any{"project": "p-mcp-a", "version": "v0.1"}))
	if isErr || text != "# 需求\n第一版正文" {
		t.Fatalf("get 应原样返回正文，实际 isErr=%v %q", isErr, text)
	}

	// 版本不存在：工具失败 + 原因原文（不是 JSON-RPC 错误）。
	text, isErr = toolText(t, resultOf(t, c, mcp.ToolGetBRDVersion, map[string]any{"project": "p-mcp-a", "version": "v9.9"}))
	if !isErr || !strings.Contains(text, "v9.9") {
		t.Fatalf("不存在的版本应报错并点名：isErr=%v %q", isErr, text)
	}
}

// resultOf 发一次工具调用并断言它不是 JSON-RPC 错误，返回结果对象。
func resultOf(t *testing.T, c mcpClient, tool string, args map[string]any) map[string]any {
	t.Helper()
	_, out := c.call(tool, args)
	if out["result"] == nil {
		t.Fatalf("期望 tools/call 结果，实际 %v", out)
	}
	return out
}

func TestMCPGetBRDOverLimitFailsWithoutTruncation(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a")
	// 直接把一份超过 1 MiB 的正文落进账本：提交路径会拦下来，读取路径必须明确报错。
	big := strings.Repeat("需", brdTextLimit/3+1) // UTF-8 下每个汉字 3 字节
	if len(big) <= brdTextLimit {
		t.Fatalf("构造的正文不够大：%d", len(big))
	}
	if _, err := h.st.Append(t.Context(), unitsLog, store.FactBRDSaved, "PA", map[string]any{
		"proj": "p-mcp-a", "v": "v0.1", "at": "12-16 10:00", "by": "PA", "st": "draft",
		"textBase64": []byte(big), "note": "超限正文", "source": "手动编辑",
	}); err != nil {
		t.Fatal(err)
	}
	_, token, _ := issueMCPToken(t, h, "p-mcp-a")
	c := mcpClient{t: t, h: h, token: token}

	text, isErr := toolText(t, resultOf(t, c, mcp.ToolGetBRDVersion, map[string]any{"project": "p-mcp-a", "version": "v0.1"}))
	if !isErr {
		t.Fatal("超限正文应报错，不能悄悄截断")
	}
	if !strings.Contains(text, "上限") || strings.Contains(text, "需需需") {
		t.Fatalf("错误应说明超限且不返回正文：%q", text)
	}
}

func TestMCPSubmitDraftNotConfirmed(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a")
	_, token, _ := issueMCPToken(t, h, "p-mcp-a")
	c := mcpClient{t: t, h: h, token: token}

	_, out := c.call(mcp.ToolSubmitBRDDraft, map[string]any{
		"project": "p-mcp-a", "text": "# 仓库领料 · 需求说明书\n\n正文", "note": "WorkBuddy 初稿",
		"externalId": "wb-doc-7", "externalVersion": "3", "source": "",
	})
	text, isErr := toolText(t, out)
	if isErr {
		t.Fatalf("提交应成功：%s", text)
	}
	var receipt mcp.DraftResult
	if err := json.Unmarshal([]byte(text), &receipt); err != nil {
		t.Fatalf("回执不是 JSON：%v\n%s", err, text)
	}
	if receipt.V != "v0.1" || receipt.Unchanged || receipt.Source != domain.SourceWorkBuddy {
		t.Fatalf("回执不对：%+v", receipt)
	}
	if receipt.External == nil || receipt.External.ID != "wb-doc-7" || receipt.External.Version != "3" {
		t.Fatalf("外部出处没带回：%+v", receipt.External)
	}

	// 账本事实：st=draft、source=WorkBuddy、external 保留；没有 brd.confirmed。
	facts := ledgerFacts(t, h, unitsLog)
	var saved map[string]any
	for _, f := range facts {
		if f.Type == store.FactBRDConfirmed {
			t.Fatalf("submit_brd_draft 不得自动确认：%+v", f)
		}
		if f.Type == store.FactBRDSaved && f.Actor != "PA" {
			var p map[string]any
			_ = json.Unmarshal(f.Payload, &p)
			if p["proj"] == "p-mcp-a" {
				saved = p
				if !strings.Contains(f.Actor, domain.SourceWorkBuddy) {
					t.Fatalf("actor 应标出 WorkBuddy 与令牌 id：%q", f.Actor)
				}
			}
		}
	}
	if saved == nil {
		t.Fatal("没有落 brd.saved")
	}
	if saved["st"] != domain.StDraft || saved["source"] != domain.SourceWorkBuddy {
		t.Fatalf("草稿事实形状不对：%v", saved)
	}
	external := saved["external"].(map[string]any)
	if external["id"] != "wb-doc-7" || external["version"] != "3" || external["connectorId"] != "mcp" {
		t.Fatalf("外部出处没落进事实：%v", external)
	}

	// 页面投影也必须是 draft（确认状态仍为草稿）。
	_, brd := h.do(t, http.MethodGet, "/api/brd?proj=p-mcp-a", nil, RoleBA)
	if brd["st"] != domain.StDraft {
		t.Fatalf("BRD 投影状态应为 draft：%v", brd["st"])
	}
	if brd["confirmedVersion"] != nil {
		t.Fatalf("不应有确认版本：%v", brd["confirmedVersion"])
	}
}

func TestMCPSubmitIdempotentOnExternalVersion(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a")
	_, token, _ := issueMCPToken(t, h, "p-mcp-a")
	c := mcpClient{t: t, h: h, token: token}

	args := map[string]any{
		"project": "p-mcp-a", "text": "# 需求\n同一份", "externalId": "wb-doc-1", "externalVersion": "7",
	}
	_, out := c.call(mcp.ToolSubmitBRDDraft, args)
	first, _ := toolText(t, out)

	countDrafts := func() int {
		n := 0
		for _, f := range ledgerFacts(t, h, unitsLog) {
			if f.Type != store.FactBRDSaved {
				continue
			}
			var p map[string]any
			if json.Unmarshal(f.Payload, &p) == nil && p["proj"] == "p-mcp-a" {
				n++
			}
		}
		return n
	}
	if n := countDrafts(); n != 1 {
		t.Fatalf("第一次提交应只有一版，实际 %d", n)
	}

	_, out = c.call(mcp.ToolSubmitBRDDraft, args)
	second, _ := toolText(t, out)
	if n := countDrafts(); n != 1 {
		t.Fatalf("同一外部版本重复提交不应新增版本，实际 %d 版", n)
	}
	var receipt mcp.DraftResult
	if err := json.Unmarshal([]byte(second), &receipt); err != nil {
		t.Fatal(err)
	}
	if !receipt.Unchanged || receipt.V != "v0.1" {
		t.Fatalf("幂等回执应说「已是最新」并给已有版本号：%+v（第一次：%s）", receipt, first)
	}
	if !strings.Contains(receipt.Message, "已是最新") {
		t.Fatalf("回执文案应说明未新增：%q", receipt.Message)
	}

	// 外部版本变了：新增一版。
	args["externalVersion"] = "8"
	_, out = c.call(mcp.ToolSubmitBRDDraft, args)
	if text, isErr := toolText(t, out); isErr {
		t.Fatalf("新外部版本应成功：%s", text)
	}
	if n := countDrafts(); n != 2 {
		t.Fatalf("外部版本变新应新增一版，实际 %d", n)
	}

	// 没给外部 id：每次都照常新增（调用方自己负责不重复调）。
	plainArgs := map[string]any{"project": "p-mcp-a", "text": "# 需求\n无外部 id"}
	c.call(mcp.ToolSubmitBRDDraft, plainArgs)
	c.call(mcp.ToolSubmitBRDDraft, plainArgs)
	if n := countDrafts(); n != 4 {
		t.Fatalf("无外部出处时两次提交应各新增一版，累计 4，实际 %d", n)
	}
}

func TestMCPSubmitRejectsOversizeAndEmpty(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a")
	_, token, _ := issueMCPToken(t, h, "p-mcp-a")
	c := mcpClient{t: t, h: h, token: token}
	before := len(ledgerFacts(t, h, unitsLog))

	text, isErr := toolText(t, resultOf(t, c, mcp.ToolSubmitBRDDraft, map[string]any{
		"project": "p-mcp-a", "text": strings.Repeat("a", brdTextLimit+1),
	}))
	if !isErr || !strings.Contains(text, "1 MiB") {
		t.Fatalf("超 1 MiB 应明确报错：isErr=%v %q", isErr, text)
	}

	text, isErr = toolText(t, resultOf(t, c, mcp.ToolSubmitBRDDraft, map[string]any{
		"project": "p-mcp-a", "text": "   ",
	}))
	if !isErr || !strings.Contains(text, "不能为空") {
		t.Fatalf("空正文应报错：isErr=%v %q", isErr, text)
	}

	if got := len(ledgerFacts(t, h, unitsLog)); got != before {
		t.Fatalf("被拒的提交不应落账：%d → %d", before, got)
	}
}

func TestMCPToolUsesLedgerActorWithTokenID(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a")
	id, token, _ := issueMCPToken(t, h, "p-mcp-a")
	c := mcpClient{t: t, h: h, token: token}
	c.call(mcp.ToolSubmitBRDDraft, map[string]any{"project": "p-mcp-a", "text": "# 需求\n归因"})

	found := false
	for _, f := range ledgerFacts(t, h, unitsLog) {
		if f.Type == store.FactBRDSaved && strings.Contains(f.Actor, id) {
			found = true
		}
	}
	if !found {
		t.Fatalf("账本 actor 应带令牌 id %s，便于追溯是哪台客户机写的", id)
	}
	assertTokenNotStored(t, ledgerFacts(t, h, unitsLog), token)
}

// TestMCPEndToEndClientFlow 是任务要求的「真实链路」：
// 起一个 BFF 测试实例，用模拟 MCP 客户端走完 initialize → tools/list →
// tools/call submit_brd_draft → GET /api/brd 读到新草稿。
func TestMCPEndToEndClientFlow(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-e2e")
	id, token, mask := issueMCPToken(t, h, "p-mcp-e2e")
	c := mcpClient{t: t, h: h, token: token}

	// 1) initialize
	resp, out := c.rpc("initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "workbuddy-sim", "version": "0"},
	})
	if resp.StatusCode != http.StatusOK || out["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize 失败：%d %v", resp.StatusCode, out)
	}
	// 2) notifications/initialized
	if resp, _ := c.notify("notifications/initialized"); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("initialized 通知应 204，实际 %d", resp.StatusCode)
	}
	// 3) tools/list
	_, out = c.rpc("tools/list", nil)
	names := []string{}
	for _, tool := range out["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	wantTools := "list_projects,list_brd_versions,get_brd_version,submit_brd_draft,get_brd_template,check_brd_template," +
		"list_units,list_artifact_versions,get_artifact_version,submit_artifact_draft,get_artifact_template,check_artifact_template," +
		"list_prototypes,submit_prototype"
	if strings.Join(names, ",") != wantTools {
		t.Fatalf("工具清单不对：%v", names)
	}
	// 4) tools/call submit_brd_draft
	_, out = c.call(mcp.ToolSubmitBRDDraft, map[string]any{
		"project": "p-mcp-e2e", "text": "# 锦程 MCP 链路验收\n\n由模拟 WorkBuddy 写入。",
		"externalId": "wb-e2e-1", "externalVersion": "1",
	})
	text, isErr := toolText(t, out)
	if isErr {
		t.Fatalf("提交失败：%s", text)
	}
	var receipt mcp.DraftResult
	if err := json.Unmarshal([]byte(text), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.V != "v0.1" {
		t.Fatalf("应新增 v0.1，实际 %s", receipt.V)
	}
	// 5) GET /api/brd 读到新草稿（走工作台读接口，不是 MCP 自己）
	resp, brd := h.do(t, http.MethodGet, "/api/brd?proj=p-mcp-e2e", nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读 BRD 应 200，实际 %d", resp.StatusCode)
	}
	versions := brd["versions"].([]any)
	if len(versions) != 1 {
		t.Fatalf("应有 1 版，实际 %d", len(versions))
	}
	latest := versions[0].(map[string]any)
	if latest["v"] != "v0.1" || latest["st"] != domain.StDraft || latest["source"] != domain.SourceWorkBuddy {
		t.Fatalf("新草稿形状不对：%v", latest)
	}
	if latest["external"].(map[string]any)["id"] != "wb-e2e-1" {
		t.Fatalf("外部出处没落进投影：%v", latest["external"])
	}
	// 正文用专用接口读：版本线列表不带正文。
	resp, ver := h.do(t, http.MethodGet, "/api/projects/p-mcp-e2e/brd/versions/v0.1", nil, RoleBA)
	if resp.StatusCode != http.StatusOK || !strings.Contains(ver["text"].(string), "由模拟 WorkBuddy 写入") {
		t.Fatalf("专用版本接口应读到正文：%d %v", resp.StatusCode, ver)
	}
	// 明文只在生成那一刻出现：整条链路之后，账本与列表都只有掩码。
	assertTokenNotStored(t, ledgerFacts(t, h, integrationsLog), token)
	assertTokenNotStored(t, ledgerFacts(t, h, unitsLog), token)
	if strings.Contains(testJSON(t, brd), token) {
		t.Fatal("BRD 投影里出现了令牌明文")
	}
	t.Logf("链路：initialize → tools/list → tools/call submit_brd_draft → GET /api/brd 读到 %s（令牌 %s 掩码 %s）",
		receipt.V, id, mask)
}

func testJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMCPEndpointReflectsPublicURL(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a")

	// 未配 I3_PUBLIC_URL：endpoint 保持空串兼容旧字段，environments 返回本地/测试/生产（待定），
	// configExample 默认落到本地地址，不再输出占位域名。
	_, out := h.do(t, http.MethodGet, "/api/integrations/mcp?proj=p-mcp-a", nil, RoleSA)
	if out["endpoint"] != "" {
		t.Fatalf("未配 PublicURL 时端点应为空，实际 %v", out["endpoint"])
	}
	if out["publicUrlEnv"] != "I3_PUBLIC_URL" || out["mcpPath"] != "/mcp" {
		t.Fatalf("应点名环境变量与路径：%v", out)
	}
	envs, ok := out["environments"].([]any)
	if !ok || len(envs) != 3 {
		t.Fatalf("应返回 3 个环境预设，实际 %v", out["environments"])
	}
	envLocal := envs[0].(map[string]any)
	envTest := envs[1].(map[string]any)
	envProd := envs[2].(map[string]any)
	if envLocal["key"] != "local" || envLocal["endpoint"] != "http://127.0.0.1:8080/mcp" || envLocal["configured"] != true {
		t.Fatalf("本地环境预设不对：%v", envLocal)
	}
	if envTest["key"] != "test" || envTest["endpoint"] != "http://58.87.67.254:8080/mcp" || envTest["configured"] != true {
		t.Fatalf("测试环境预设不对：%v", envTest)
	}
	if envProd["key"] != "prod" || envProd["endpoint"] != "" || envProd["configured"] != false {
		t.Fatalf("未配生产地址时生产环境应为待定：%v", envProd)
	}

	cfgRaw, _ := out["configExample"].(string)
	var cfg map[string]any
	if err := json.Unmarshal([]byte(cfgRaw), &cfg); err != nil {
		t.Fatalf(".mcp.json 片段不是合法 JSON：%v\n%s", err, cfgRaw)
	}
	ginloopCfg := cfg["mcpServers"].(map[string]any)["ginloop"].(map[string]any)
	if ginloopCfg["url"] != "http://127.0.0.1:8080/mcp" {
		t.Fatalf("未配 PublicURL 时 configExample url 应默认本地地址，实际 %v", ginloopCfg["url"])
	}
	headers, ok := ginloopCfg["headers"].(map[string]any)
	if !ok {
		t.Fatalf("headers 必须是普通键值对象（WorkBuddy 5.12.3 运行时要求，不能是数组），实际 %T %v", ginloopCfg["headers"], ginloopCfg["headers"])
	}
	if headers["Authorization"] != "Bearer <MCP 访问令牌>" {
		t.Fatalf("headers.Authorization 占位符不对：%v", headers["Authorization"])
	}

	// I3_PUBLIC_URL 指向本地或测试地址时，生产环境仍保持待定。
	for _, nonProd := range []string{"http://127.0.0.1:8080", "http://localhost:8080", "http://58.87.67.254:8080"} {
		h.bff.PublicURL = nonProd
		_, nonProdOut := h.do(t, http.MethodGet, "/api/integrations/mcp", nil, RoleSA)
		prodRow := nonProdOut["environments"].([]any)[2].(map[string]any)
		if prodRow["configured"] != false || prodRow["endpoint"] != "" {
			t.Fatalf("PublicURL=%s 不应误填生产环境：%v", nonProd, prodRow)
		}
	}

	// 配了非本地/非测试对外地址：生产环境自动填充，且遵循当前 mcpPath；签发令牌时 configExample 含明文。
	h.bff.PublicURL = "https://i3.example.com/"
	_, out = h.do(t, http.MethodGet, "/api/integrations/mcp?proj=p-mcp-a", nil, RoleSA)
	if out["endpoint"] != "https://i3.example.com/mcp" {
		t.Fatalf("端点应按 PublicURL 拼，实际 %v", out["endpoint"])
	}
	prodFilled := out["environments"].([]any)[2].(map[string]any)
	if prodFilled["configured"] != true || prodFilled["baseUrl"] != "https://i3.example.com" || prodFilled["endpoint"] != "https://i3.example.com/mcp" {
		t.Fatalf("显式生产 PublicURL 应自动填充生产环境：%v", prodFilled)
	}
	resp, issued := h.do(t, http.MethodPost, "/api/integrations/mcp/tokens", map[string]string{"project": "p-mcp-a"}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("签发令牌应 201，实际 %d %v", resp.StatusCode, issued)
	}
	var issuedCfg map[string]any
	if err := json.Unmarshal([]byte(issued["configExample"].(string)), &issuedCfg); err != nil {
		t.Fatalf("签发回执 configExample 不是合法 JSON：%v", err)
	}
	issuedHeaders, ok := issuedCfg["mcpServers"].(map[string]any)["ginloop"].(map[string]any)["headers"].(map[string]any)
	if !ok {
		t.Fatalf("签发回执 headers 必须是对象，不能是数组：%v", issuedCfg)
	}
	if issuedHeaders["Authorization"] != "Bearer "+issued["token"].(string) {
		t.Fatalf("签发回执 headers.Authorization 应包含明文令牌")
	}

	// 自定义 mcpPath 时三套环境路径同步遵循。
	if err := h.bff.ConfigureMCP("/api/v1/mcp"); err != nil {
		t.Fatal(err)
	}
	_, customOut := h.do(t, http.MethodGet, "/api/integrations/mcp", nil, RoleSA)
	customEnvs := customOut["environments"].([]any)
	if customEnvs[0].(map[string]any)["endpoint"] != "http://127.0.0.1:8080/api/v1/mcp" ||
		customEnvs[1].(map[string]any)["endpoint"] != "http://58.87.67.254:8080/api/v1/mcp" ||
		customEnvs[2].(map[string]any)["endpoint"] != "https://i3.example.com/api/v1/mcp" {
		t.Fatalf("自定义 mcpPath 后三套环境端点应同步更新：%v", customEnvs)
	}
}

func TestNormalizeMCPPath(t *testing.T) {
	cases := map[string]string{
		"":             "/mcp",
		"/mcp":         "/mcp",
		"/mcp/":        "/mcp",
		"/api/v1/mcp/": "/api/v1/mcp",
	}
	for raw, want := range cases {
		got, err := NormalizeMCPPath(raw)
		if err != nil || got != want {
			t.Fatalf("%q 应规范成 %q，实际 %q（%v）", raw, want, got, err)
		}
	}
	for _, bad := range []string{"mcp", "/", "/mcp?x=1", "/mcp#a"} {
		if _, err := NormalizeMCPPath(bad); err == nil {
			t.Fatalf("%q 应被拒绝", bad)
		}
	}
}

func TestMCPTokenIssueRejectsUnknownProject(t *testing.T) {
	h := newHarness(t)
	if resp, _ := h.do(t, http.MethodPost, "/api/integrations/mcp/tokens",
		map[string]string{"project": "p-nope"}, RoleSA); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("不存在的项目应 404，实际 %d", resp.StatusCode)
	}
	// 轮换不存在的令牌：400。
	if resp, _ := h.do(t, http.MethodPost, "/api/integrations/mcp/tokens",
		map[string]string{"project": store.DefaultProject, "tokenId": "mtffffffffffff"}, RoleSA); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("轮换不存在的令牌应 400，实际 %d", resp.StatusCode)
	}
}

func TestMCPProjectTokensScopedListing(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a", "p-mcp-b")
	issueMCPToken(t, h, "p-mcp-a")
	issueMCPToken(t, h, "p-mcp-b")
	_, out := h.do(t, http.MethodGet, "/api/integrations/mcp?proj=p-mcp-a", nil, RoleSA)
	tokens := out["tokens"].([]any)
	if len(tokens) != 1 || tokens[0].(map[string]any)["proj"] != "p-mcp-a" {
		t.Fatalf("列表应按项目过滤：%v", tokens)
	}
	// 列表里不出现摘要字段。
	if strings.Contains(testJSON(t, out), "digest") {
		t.Fatal("列表不应出现摘要字段")
	}
}

func TestMCPGetAndCheckBRDTemplate(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-tpl")
	_, token, _ := issueMCPToken(t, h, "p-mcp-tpl")
	unitsBefore := len(ledgerFacts(t, h, unitsLog))
	integrationsBefore := len(ledgerFacts(t, h, integrationsLog))

	// 1) 未鉴权调用 get_brd_template / check_brd_template 均应 401（-32001）。
	anon := mcpClient{t: t, h: h}
	for _, tool := range []string{mcp.ToolGetBRDTemplate, mcp.ToolCheckBRDTemplate} {
		resp, out := anon.call(tool, map[string]any{"text": "# x"})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("无令牌调 %s 应 401，实际 %d %v", tool, resp.StatusCode, out)
		}
		if out["error"].(map[string]any)["code"].(float64) != mcp.CodeUnauthorized {
			t.Fatalf("无令牌调 %s 应返回 %d，实际 %v", tool, mcp.CodeUnauthorized, out)
		}
	}

	c := mcpClient{t: t, h: h, token: token}

	// 2) get_brd_template：默认项目名与指定项目名。
	txt, isErr := toolText(t, resultOf(t, c, mcp.ToolGetBRDTemplate, map[string]any{}))
	if isErr {
		t.Fatalf("get_brd_template 默认调用不应失败：%s", txt)
	}
	var doc mcp.TemplateDoc
	if err := json.Unmarshal([]byte(txt), &doc); err != nil {
		t.Fatalf("get_brd_template 回执不是 JSON：%v\n%s", err, txt)
	}
	if doc.Version != domain.BRDStandardTemplateVersion || doc.Filename != domain.BRDStandardTemplateFilename {
		t.Fatalf("模板版本或文件名不对：%+v", doc)
	}
	if len(doc.Sections) != 7 || !strings.Contains(doc.Markdown, "示例业务平台") {
		t.Fatalf("默认模板章节或正文不对：sections=%d", len(doc.Sections))
	}

	txtNamed, isErr := toolText(t, resultOf(t, c, mcp.ToolGetBRDTemplate, map[string]any{"projectName": "锦域园区平台"}))
	if isErr {
		t.Fatalf("get_brd_template 带项目名不应失败：%s", txtNamed)
	}
	var namedDoc mcp.TemplateDoc
	if err := json.Unmarshal([]byte(txtNamed), &namedDoc); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(namedDoc.Markdown, "# 锦域园区平台 · 业务需求说明书（BRD 标准模板）") {
		t.Fatalf("带 projectName 时标题应包含项目名：%s", namedDoc.Markdown[:120])
	}

	// 3) check_brd_template：标准模板应零告警、ready=true、complete=true、pbcLocked=true。
	chkOK, isErr := toolText(t, resultOf(t, c, mcp.ToolCheckBRDTemplate, map[string]any{
		"text": namedDoc.Markdown, "file": "ginspace.md",
	}))
	if isErr {
		t.Fatalf("标准模板检查不应报错：%s", chkOK)
	}
	var repOK domain.BRDTemplateReport
	if err := json.Unmarshal([]byte(chkOK), &repOK); err != nil {
		t.Fatalf("check_brd_template 回执不是 JSON：%v\n%s", err, chkOK)
	}
	if !repOK.Ready || !repOK.Complete || !repOK.PBCLocked || len(repOK.Issues) != 0 {
		t.Fatalf("标准模板应零告警通过：%+v", repOK)
	}

	// 4) check_brd_template：缺节 BRD 应返回明确 missingRequired 与 issues。
	chkBad, isErr := toolText(t, resultOf(t, c, mcp.ToolCheckBRDTemplate, map[string]any{
		"text": "# 缺节示例\n\n## 1. 背景\n仅有背景描述。\n",
	}))
	if isErr {
		t.Fatalf("缺节 BRD 应正常返回体检报告而不是工具异常：%s", chkBad)
	}
	var repBad domain.BRDTemplateReport
	if err := json.Unmarshal([]byte(chkBad), &repBad); err != nil {
		t.Fatal(err)
	}
	if repBad.Ready || len(repBad.MissingRequired) == 0 || len(repBad.Issues) == 0 {
		t.Fatalf("缺节 BRD 应标记未就绪并给出缺失项：%+v", repBad)
	}

	// 5) check_brd_template 缺 text → JSON-RPC -32602。
	_, outMissing := c.call(mcp.ToolCheckBRDTemplate, map[string]any{"file": "x.md"})
	if outMissing["error"].(map[string]any)["code"].(float64) != mcp.CodeInvalidParams {
		t.Fatalf("缺 text 应 -32602，实际 %v", outMissing)
	}

	// 6) check_brd_template 空正文 / 超 1 MiB / NUL 字节 → 工具错误 isError=true。
	for _, tc := range []struct {
		name string
		text string
		want string
	}{
		{"空正文", "   \n  ", "不能为空"},
		{"超 1 MiB", strings.Repeat("a", brdTextLimit+1), "1 MiB"},
		{"包含 NUL 字节", "# 标题\n正文\x00非法", "NUL"},
	} {
		errTxt, isToolErr := toolText(t, resultOf(t, c, mcp.ToolCheckBRDTemplate, map[string]any{"text": tc.text}))
		if !isToolErr || !strings.Contains(errTxt, tc.want) {
			t.Fatalf("%s 应返回 isError=true 且包含 %q，实际 isErr=%v %q", tc.name, tc.want, isToolErr, errTxt)
		}
	}

	// 7) 两个工具全程只读：不得写入任何账本事实。
	if got := len(ledgerFacts(t, h, unitsLog)); got != unitsBefore {
		t.Fatalf("只读模板/校验工具不得写 units 账本：%d → %d", unitsBefore, got)
	}
	if got := len(ledgerFacts(t, h, integrationsLog)); got != integrationsBefore {
		t.Fatalf("只读模板/校验工具不得写 integrations 账本：%d → %d", integrationsBefore, got)
	}
}

func TestMCPZeroIDAndVisibleProjectNameFlow(t *testing.T) {
	h := newHarness(t)
	h.bff.PublicURL = "http://127.0.0.1:8080"
	const projID = "p-zero-id"
	const projName = "GinSpace（锦域）园区版-WorkBuddy接入"
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA",
		map[string]any{"id": projID, "name": projName}); err != nil {
		t.Fatal(err)
	}
	_, token, _ := issueMCPToken(t, h, projID)
	c := mcpClient{t: t, h: h, token: token}

	// 1) 无参 list_brd_versions：自动识别绑定项目名称与页面直达链接。
	txt, isErr := toolText(t, resultOf(t, c, mcp.ToolListBRDVersions, map[string]any{}))
	if isErr {
		t.Fatalf("无参 list_brd_versions 应成功：%s", txt)
	}
	var list0 map[string]any
	if err := json.Unmarshal([]byte(txt), &list0); err != nil {
		t.Fatal(err)
	}
	if list0["projectId"] != projID || list0["projectName"] != projName {
		t.Fatalf("无参 list 应返回 projectId 与 projectName：%v", list0)
	}
	if list0["brdPageUrl"] != "http://127.0.0.1:8080/?view=brd&project="+projID {
		t.Fatalf("brdPageUrl 不对：%v", list0["brdPageUrl"])
	}

	// 2) 省略 project 提交标准模板 BRD：回执自带 projectName、templateCheck（零告警+锁定 PBC）与 brdPageUrl。
	stdMD := domain.BRDStandardTemplateMarkdown(projName)
	txt, isErr = toolText(t, resultOf(t, c, mcp.ToolSubmitBRDDraft, map[string]any{
		"text":            stdMD,
		"externalId":      "ginspace-park-brd",
		"externalVersion": "1.0.0",
	}))
	if isErr {
		t.Fatalf("省略 project 提交应成功：%s", txt)
	}
	var receipt mcp.DraftResult
	if err := json.Unmarshal([]byte(txt), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.Project != projID || receipt.ProjectName != projName || receipt.V != "v0.1" {
		t.Fatalf("提交回执项目信息不对：%+v", receipt)
	}
	if receipt.BRDPageURL != "http://127.0.0.1:8080/?view=brd&project="+projID {
		t.Fatalf("提交回执缺 brdPageUrl：%+v", receipt)
	}
	if receipt.TemplateCheck == nil || !receipt.TemplateCheck.Ready || !receipt.TemplateCheck.Complete ||
		!receipt.TemplateCheck.PBCLocked || receipt.TemplateCheck.IssueCount != 0 ||
		receipt.TemplateCheck.Counts.PBCBoundaries != 2 {
		t.Fatalf("提交回执应携带零告警 templateCheck 摘要：%+v", receipt.TemplateCheck)
	}

	// 3) 再次无参 list_brd_versions：应带回 latestVersion、latestExternalId、latestExternalVersion。
	txt, isErr = toolText(t, resultOf(t, c, mcp.ToolListBRDVersions, map[string]any{}))
	if isErr {
		t.Fatalf("再次 list 应成功：%s", txt)
	}
	var list1 map[string]any
	if err := json.Unmarshal([]byte(txt), &list1); err != nil {
		t.Fatal(err)
	}
	if list1["latestVersion"] != "v0.1" || list1["latestExternalId"] != "ginspace-park-brd" ||
		list1["latestExternalVersion"] != "1.0.0" {
		t.Fatalf("list 应返回最新外部版本信息便于自动递增：%v", list1)
	}

	// 4) 传页面可见项目名称（含合理简称）提交新版本与读取版本均应成功。
	txt, isErr = toolText(t, resultOf(t, c, mcp.ToolSubmitBRDDraft, map[string]any{
		"project":         "GinSpace 园区版",
		"text":            stdMD,
		"externalId":      "ginspace-park-brd",
		"externalVersion": "1.0.1",
	}))
	if isErr {
		t.Fatalf("按页面可见项目名提交应成功：%s", txt)
	}
	var receipt2 mcp.DraftResult
	if err := json.Unmarshal([]byte(txt), &receipt2); err != nil {
		t.Fatal(err)
	}
	if receipt2.V != "v0.2" || receipt2.Unchanged {
		t.Fatalf("新版本应为 v0.2：%+v", receipt2)
	}

	// 无参读取版本正文也应成功。
	gotText, isErr := toolText(t, resultOf(t, c, mcp.ToolGetBRDVersion, map[string]any{"version": "v0.2"}))
	if isErr || !strings.Contains(gotText, projName) {
		t.Fatalf("省略 project 读取版本应成功：isErr=%v", isErr)
	}

	// 5) 传不匹配的错误项目名称：返回 403，提示实际绑定项目名，且不写任何事实。
	unitsBefore := len(ledgerFacts(t, h, unitsLog))
	resp, out := c.call(mcp.ToolSubmitBRDDraft, map[string]any{
		"projectName": "不存在的测试项目",
		"text":        stdMD,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("不匹配项目名称应 403，实际 %d %v", resp.StatusCode, out)
	}
	errMsg := out["error"].(map[string]any)["message"].(string)
	if !strings.Contains(errMsg, projName) || !strings.Contains(errMsg, "不存在的测试项目") {
		t.Fatalf("403 提示应同时点名实际绑定项目名与误填名：%q", errMsg)
	}
	if got := len(ledgerFacts(t, h, unitsLog)); got != unitsBefore {
		t.Fatalf("项目名不匹配被拦截时不得落账：%d → %d", unitsBefore, got)
	}
}

func TestMCPAdversarialGuardsIdempotencyAndURLBoundary(t *testing.T) {
	h := newHarness(t)
	// 1) 真实 HTTP 对抗：绑定 DeepFace Studio (p7e69)，存在兄弟项目 pface（全字母 hex ID），
	//    传入 project="pface" 必须返回 403 且绝不落账。
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA",
		map[string]any{"id": "p7e69", "name": "DeepFace Studio"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA",
		map[string]any{"id": "pface", "name": "另一个人脸项目"}); err != nil {
		t.Fatal(err)
	}
	_, tokDeep, _ := issueMCPToken(t, h, "p7e69")
	cDeep := mcpClient{t: t, h: h, token: tokDeep}
	unitsBefore := len(ledgerFacts(t, h, unitsLog))
	resp, out := cDeep.call(mcp.ToolSubmitBRDDraft, map[string]any{
		"project": "pface", "text": "# 跨项目 hex ID 越权",
	})
	if resp.StatusCode != http.StatusForbidden || out["error"].(map[string]any)["code"].(float64) != mcp.CodeForbidden {
		t.Fatalf("全字母 hex 跨项目 ID pface 必须返回 403 / -32002，实际 %d %v", resp.StatusCode, out)
	}
	if len(ledgerFacts(t, h, unitsLog)) != unitsBefore {
		t.Fatal("pface 越权请求不得落账")
	}

	// 2) 英文简称 Portal-2026 不被误判为 ID，可合法匹配「Portal-2026 园区版」；
	//    且未配 I3_PUBLIC_URL 时 brdPageUrl 为相对路径，特殊字符项目 ID 须正确转义。
	const specialID = "p-adv&1=2 #x"
	const portalName = "Portal-2026 园区版"
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA",
		map[string]any{"id": specialID, "name": portalName}); err != nil {
		t.Fatal(err)
	}
	_, tokPortal, _ := issueMCPToken(t, h, specialID)
	cPortal := mcpClient{t: t, h: h, token: tokPortal}
	stdMD := domain.BRDStandardTemplateMarkdown(portalName)

	txt, isErr := toolText(t, resultOf(t, cPortal, mcp.ToolSubmitBRDDraft, map[string]any{
		"projectName": "Portal-2026", "text": stdMD,
		"externalId": "portal-brd", "externalVersion": "1.0.0",
	}))
	if isErr {
		t.Fatalf("Portal-2026 简称应匹配成功：%s", txt)
	}
	var r1 mcp.DraftResult
	if err := json.Unmarshal([]byte(txt), &r1); err != nil {
		t.Fatal(err)
	}
	wantURL := "/?view=brd&project=p-adv%261%3D2+%23x"
	if r1.BRDPageURL != wantURL {
		t.Fatalf("未配 I3_PUBLIC_URL 时 brdPageUrl 应为正确转义的相对路径 %q，实际 %q", wantURL, r1.BRDPageURL)
	}

	// 3) 幂等命中（unchanged: true）时回执同样须包含 projectName、templateCheck 与 brdPageUrl。
	txtDup, isErr := toolText(t, resultOf(t, cPortal, mcp.ToolSubmitBRDDraft, map[string]any{
		"text": stdMD, "externalId": "portal-brd", "externalVersion": "1.0.0",
	}))
	if isErr {
		t.Fatalf("幂等重复提交应成功返回已有版本：%s", txtDup)
	}
	var rDup mcp.DraftResult
	if err := json.Unmarshal([]byte(txtDup), &rDup); err != nil {
		t.Fatal(err)
	}
	if !rDup.Unchanged || rDup.V != "v0.1" || rDup.ProjectName != portalName || rDup.BRDPageURL != wantURL {
		t.Fatalf("幂等回执元数据不完整：%+v", rDup)
	}
	if rDup.TemplateCheck == nil || !rDup.TemplateCheck.Ready || !rDup.TemplateCheck.Complete ||
		!rDup.TemplateCheck.PBCLocked || rDup.TemplateCheck.IssueCount != 0 {
		t.Fatalf("幂等回执缺零告警 templateCheck：%+v", rDup.TemplateCheck)
	}

	// 4) 三工具一致性（list / get / submit）：共享前缀、公共后缀、重复词、冲突 project+projectName、跨项目 ID 全返回 403 且 0 落写。
	const ginID = "p7e70"
	const ginName = "GinSpace（锦域）园区版-WorkBuddy接入"
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA",
		map[string]any{"id": ginID, "name": ginName}); err != nil {
		t.Fatal(err)
	}
	_, tokGin, _ := issueMCPToken(t, h, ginID)
	cGin := mcpClient{t: t, h: h, token: tokGin}
	beforeGin := len(ledgerFacts(t, h, unitsLog))

	badArgsList := []map[string]any{
		{"projectName": "GinSpace"},
		{"projectName": "WorkBuddy"},
		{"projectName": "WorkBuddy接入"},
		{"projectName": "园区 园区 园区 园区"},
		{"projectName": "space锦域园"},
		{"projectName": "接入 园区版 GinSpace"},
		{"project": ginID, "projectName": "不存在的测试项目"},
		{"project": "pface", "projectName": ginName},
	}
	for _, baseArgs := range badArgsList {
		// list_brd_versions
		resp, out = cGin.call(mcp.ToolListBRDVersions, baseArgs)
		if resp.StatusCode != http.StatusForbidden || out["error"].(map[string]any)["code"].(float64) != mcp.CodeForbidden {
			t.Fatalf("list 非法入参 %v 应返回 403 / -32002，实际 %d %v", baseArgs, resp.StatusCode, out)
		}
		// get_brd_version
		getArgs := map[string]any{"version": "v0.1"}
		for k, v := range baseArgs {
			getArgs[k] = v
		}
		resp, out = cGin.call(mcp.ToolGetBRDVersion, getArgs)
		if resp.StatusCode != http.StatusForbidden || out["error"].(map[string]any)["code"].(float64) != mcp.CodeForbidden {
			t.Fatalf("get 非法入参 %v 应返回 403 / -32002，实际 %d %v", getArgs, resp.StatusCode, out)
		}
		// submit_brd_draft
		subArgs := map[string]any{"text": stdMD}
		for k, v := range baseArgs {
			subArgs[k] = v
		}
		resp, out = cGin.call(mcp.ToolSubmitBRDDraft, subArgs)
		if resp.StatusCode != http.StatusForbidden || out["error"].(map[string]any)["code"].(float64) != mcp.CodeForbidden {
			t.Fatalf("submit 非法入参 %v 应返回 403 / -32002，实际 %d %v", subArgs, resp.StatusCode, out)
		}
	}
	if len(ledgerFacts(t, h, unitsLog)) != beforeGin {
		t.Fatal("任何被拦截的对抗请求均不得写入 units 账本")
	}
}

func TestMCPPlatformTokenFullFlowAndBoundaries(t *testing.T) {
	h := newHarness(t)
	h.bff.PublicURL = "https://i3.example.com"

	// 准备两个工作空间与多个项目（含同名歧义项目）。
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactWorkspaceCreated, "PA",
		map[string]any{"id": "w-east", "name": "华东区"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), projectsLog, store.FactWorkspaceCreated, "PA",
		map[string]any{"id": "w-south", "name": "华南区"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []map[string]any{
		{"id": "p-alpha", "ws": "w-east", "name": "GinSpace（锦域）园区版"},
		{"id": "p-beta", "ws": "w-south", "name": "供应链协同平台"},
		{"id": "p-dup1", "ws": "w-east", "name": "智慧园区管理平台"},
		{"id": "p-dup2", "ws": "w-south", "name": "智慧园区管理平台"},
	} {
		if _, err := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", p); err != nil {
			t.Fatal(err)
		}
	}

	// 1) 签发平台级全项目令牌（不传 project，只传 label）+ 签发一把存量风格单项目令牌。
	resp, issued := h.do(t, http.MethodPost, "/api/integrations/mcp/tokens",
		map[string]any{"label": "张三 · WorkBuddy"}, RoleSA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("签发平台级令牌应 201，实际 %d %v", resp.StatusCode, issued)
	}
	if issued["scope"] != store.MCPTokenScopeAll || issued["proj"] != "" || issued["label"] != "张三 · WorkBuddy" {
		t.Fatalf("平台级令牌回执字段不对：%v", issued)
	}
	tokenID := issued["id"].(string)
	token := issued["token"].(string)

	legacyID, legacyTok, _ := issueMCPToken(t, h, "p-alpha")

	// 无 proj 读取全量令牌列表：应同时包含平台级与单项目旧令牌，且不泄漏明文与摘要。
	resp, listAll := h.do(t, http.MethodGet, "/api/integrations/mcp", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PA 无 proj 读列表应 200，实际 %d %v", resp.StatusCode, listAll)
	}
	if listAll["defaultScope"] != store.MCPTokenScopeAll {
		t.Fatalf("应声明 defaultScope=all：%v", listAll)
	}
	if len(listAll["tokens"].([]any)) != 2 {
		t.Fatalf("全量列表应有 2 把令牌：%v", listAll["tokens"])
	}
	listRaw := testJSON(t, listAll)
	if strings.Contains(listRaw, token) || strings.Contains(listRaw, legacyTok) || strings.Contains(listRaw, "digest") {
		t.Fatal("列表回执不得包含明文或摘要")
	}

	c := mcpClient{t: t, h: h, token: token}

	// 2) list_projects：平台级令牌可见全部 4 个活跃项目；存量单项目令牌仅见绑定项目。
	txt, isErr := toolText(t, resultOf(t, c, mcp.ToolListProjects, map[string]any{}))
	if isErr {
		t.Fatalf("list_projects 应成功：%s", txt)
	}
	if !strings.Contains(txt, "GinSpace（锦域）园区版") || !strings.Contains(txt, "供应链协同平台") {
		t.Fatalf("list_projects 缺少已有项目：%s", txt)
	}
	cLegacy := mcpClient{t: t, h: h, token: legacyTok}
	legTxt, legErr := toolText(t, resultOf(t, cLegacy, mcp.ToolListProjects, map[string]any{}))
	if legErr || !strings.Contains(legTxt, "p-alpha") || strings.Contains(legTxt, "p-beta") {
		t.Fatalf("单项目旧令牌 list_projects 只能见绑定项目：%s", legTxt)
	}

	// 3) 首次无参推送 → PROJECT_SELECTION_REQUIRED + 已有项目列表，且不落账。
	unitsBefore := len(ledgerFacts(t, h, unitsLog))
	txt, isErr = toolText(t, resultOf(t, c, mcp.ToolSubmitBRDDraft, map[string]any{"text": "# 初稿"}))
	if !isErr || !strings.Contains(txt, mcp.ErrCodeProjectSelectionRequired) || !strings.Contains(txt, "供应链协同平台") {
		t.Fatalf("首次无参推送应引导选择项目：isErr=%v %s", isErr, txt)
	}
	if len(ledgerFacts(t, h, unitsLog)) != unitsBefore {
		t.Fatal("首次未选项目被引导时不得落账")
	}

	// 4) 显式简称推送到项目 A → 成功落 v0.1，回执必显项目名称与 brdPageUrl，并记住 lastProject=p-alpha。
	txt, isErr = toolText(t, resultOf(t, c, mcp.ToolSubmitBRDDraft, map[string]any{
		"project": "GinSpace 园区版", "text": "# 园区需求 v1",
		"externalId": "doc-alpha", "externalVersion": "1",
	}))
	if isErr {
		t.Fatalf("显式指定项目 A 推送应成功：%s", txt)
	}
	var dr mcp.DraftResult
	if err := json.Unmarshal([]byte(txt), &dr); err != nil {
		t.Fatal(err)
	}
	if dr.Project != "p-alpha" || dr.ProjectName != "GinSpace（锦域）园区版" || dr.V != "v0.1" || dr.RoutedFrom != mcp.RouteExplicit || dr.UsedLastProject {
		t.Fatalf("项目 A 推送回执不对：%+v", dr)
	}
	if !strings.Contains(dr.Message, "GinSpace（锦域）园区版") || dr.BRDPageURL != "https://i3.example.com/?view=brd&project=p-alpha" {
		t.Fatalf("项目 A 回执缺项目名或链接：%+v", dr)
	}

	// 管理页列表应回显 lastProject 与 lastProjectName。
	_, listAfterPush := h.do(t, http.MethodGet, "/api/integrations/mcp", nil, RoleSA)
	var platRow map[string]any
	for _, item := range listAfterPush["tokens"].([]any) {
		m := item.(map[string]any)
		if m["id"] == tokenID {
			platRow = m
		}
	}
	if platRow["lastProject"] != "p-alpha" || platRow["lastProjectName"] != "GinSpace（锦域）园区版" || platRow["lastProjectValid"] != true {
		t.Fatalf("管理页应展示最近推送项目：%v", platRow)
	}

	// 5) 后续无参推送（A 方案）→ 自动沿用 p-alpha 落 v0.2。
	txt, isErr = toolText(t, resultOf(t, c, mcp.ToolSubmitBRDDraft, map[string]any{
		"text": "# 园区需求 v2", "externalId": "doc-alpha", "externalVersion": "2",
	}))
	if isErr {
		t.Fatalf("A 方案自动沿用推送应成功：%s", txt)
	}
	if err := json.Unmarshal([]byte(txt), &dr); err != nil {
		t.Fatal(err)
	}
	if dr.Project != "p-alpha" || dr.V != "v0.2" || dr.RoutedFrom != mcp.RouteLastProject || !dr.UsedLastProject ||
		!strings.Contains(dr.Message, "自动沿用上次推送的项目「GinSpace（锦域）园区版」") {
		t.Fatalf("A 方案回执不对：%+v", dr)
	}

	// 6) 只读查询项目 B（list_brd_versions）绝不修改 lastProject；之后无参推送仍落到项目 A v0.3。
	txt, isErr = toolText(t, resultOf(t, c, mcp.ToolListBRDVersions, map[string]any{"project": "供应链协同平台"}))
	if isErr || !strings.Contains(txt, "p-beta") {
		t.Fatalf("只读查项目 B 应成功：%s", txt)
	}
	txt, isErr = toolText(t, resultOf(t, c, mcp.ToolSubmitBRDDraft, map[string]any{"text": "# 园区需求 v3"}))
	if isErr {
		t.Fatalf("只读他项后无参推送应仍落项目 A：%s", txt)
	}
	if err := json.Unmarshal([]byte(txt), &dr); err != nil {
		t.Fatal(err)
	}
	if dr.Project != "p-alpha" || dr.V != "v0.3" || !dr.UsedLastProject {
		t.Fatalf("只读他项不应改写 lastProject：%+v", dr)
	}

	// 7) 显式切换到项目 B → 落 p-beta v0.1，此后无参推送自动沿用 p-beta v0.2。
	txt, isErr = toolText(t, resultOf(t, c, mcp.ToolSubmitBRDDraft, map[string]any{
		"projectName": "供应链协同平台", "text": "# 供应链需求 v1",
	}))
	if isErr {
		t.Fatalf("显式切项目 B 应成功：%s", txt)
	}
	if err := json.Unmarshal([]byte(txt), &dr); err != nil {
		t.Fatal(err)
	}
	if dr.Project != "p-beta" || dr.ProjectName != "供应链协同平台" || dr.V != "v0.1" {
		t.Fatalf("切项目 B 回执不对：%+v", dr)
	}
	txt, isErr = toolText(t, resultOf(t, c, mcp.ToolSubmitBRDDraft, map[string]any{"text": "# 供应链需求 v2"}))
	if isErr {
		t.Fatalf("切换后无参推送应沿用项目 B：%s", txt)
	}
	if err := json.Unmarshal([]byte(txt), &dr); err != nil {
		t.Fatal(err)
	}
	if dr.Project != "p-beta" || dr.V != "v0.2" || !dr.UsedLastProject {
		t.Fatalf("切换后应沿用 p-beta：%+v", dr)
	}

	// 8) 边界校验：不存在项目（含 hex ID）、歧义同名、冲突参数、归档项目。
	projsBefore := len(ledgerFacts(t, h, projectsLog))
	unitsBefore = len(ledgerFacts(t, h, unitsLog))

	for _, missing := range []string{"不存在的新项目", "pface"} {
		txt, isErr = toolText(t, resultOf(t, c, mcp.ToolSubmitBRDDraft, map[string]any{"project": missing, "text": "# x"}))
		if !isErr || !strings.Contains(txt, mcp.ErrCodeProjectNotFound) || !strings.Contains(txt, "不支持自动新建项目") {
			t.Fatalf("不存在项目 %q 应回 PROJECT_NOT_FOUND：%s", missing, txt)
		}
	}
	txt, isErr = toolText(t, resultOf(t, c, mcp.ToolSubmitBRDDraft, map[string]any{"project": "智慧园区管理平台", "text": "# x"}))
	if !isErr || !strings.Contains(txt, mcp.ErrCodeAmbiguousProject) {
		t.Fatalf("同名项目应回 AMBIGUOUS_PROJECT：%s", txt)
	}
	_, outConflict := c.call(mcp.ToolSubmitBRDDraft, map[string]any{
		"project": "p-alpha", "projectName": "供应链协同平台", "text": "# x",
	})
	if outConflict["error"].(map[string]any)["code"].(float64) != mcp.CodeInvalidParams {
		t.Fatalf("冲突 project+projectName 应回 -32602：%v", outConflict)
	}
	if len(ledgerFacts(t, h, projectsLog)) != projsBefore || len(ledgerFacts(t, h, unitsLog)) != unitsBefore {
		t.Fatal("拒绝的边界请求不得新建项目或写入 BRD")
	}

	// 9) 轮换平台级令牌（不传 project）→ 旧令牌 401、新令牌可用、且保留 label 与 lastProject=p-beta。
	resp, rotated := h.do(t, http.MethodPost, "/api/integrations/mcp/tokens",
		map[string]any{"tokenId": tokenID}, RoleSA)
	if resp.StatusCode != http.StatusCreated || rotated["scope"] != store.MCPTokenScopeAll || rotated["label"] != "张三 · WorkBuddy" {
		t.Fatalf("轮换平台令牌失败：%d %v", resp.StatusCode, rotated)
	}
	newTok := rotated["token"].(string)
	if rOld, _ := c.rpc("ping", nil); rOld.StatusCode != http.StatusUnauthorized {
		t.Fatalf("轮换后旧令牌应 401，实际 %d", rOld.StatusCode)
	}
	cNew := mcpClient{t: t, h: h, token: newTok}
	txt, isErr = toolText(t, resultOf(t, cNew, mcp.ToolSubmitBRDDraft, map[string]any{"text": "# 轮换后沿用项目 B"}))
	if isErr {
		t.Fatalf("轮换后新令牌应保留 lastProject：%s", txt)
	}
	if err := json.Unmarshal([]byte(txt), &dr); err != nil {
		t.Fatal(err)
	}
	if dr.Project != "p-beta" || dr.V != "v0.3" || !dr.UsedLastProject {
		t.Fatalf("轮换后应继续沿用 p-beta：%+v", dr)
	}

	// 10) 归档当前 lastProject（p-beta）→ 无参推送报 LAST_PROJECT_UNAVAILABLE，显式推 p-beta 报 PROJECT_ARCHIVED，绝不盲推。
	if resp, archOut := h.do(t, http.MethodPost, "/api/projects/p-beta/archive", map[string]any{"reason": "测试归档"}, RolePA); resp.StatusCode != http.StatusOK {
		t.Fatalf("归档项目 B 失败：%d %v", resp.StatusCode, archOut)
	}
	unitsBeforeArch := len(ledgerFacts(t, h, unitsLog))
	txt, isErr = toolText(t, resultOf(t, cNew, mcp.ToolSubmitBRDDraft, map[string]any{"text": "# 归档后无参"}))
	if !isErr || !strings.Contains(txt, mcp.ErrCodeLastProjectUnavailable) || !strings.Contains(txt, "供应链协同平台") {
		t.Fatalf("归档 lastProject 后无参推送应报 LAST_PROJECT_UNAVAILABLE：%s", txt)
	}
	txt, isErr = toolText(t, resultOf(t, cNew, mcp.ToolSubmitBRDDraft, map[string]any{"project": "p-beta", "text": "# 归档后显式"}))
	if !isErr || !strings.Contains(txt, mcp.ErrCodeProjectArchived) {
		t.Fatalf("显式推已归档项目应报 PROJECT_ARCHIVED：%s", txt)
	}
	if len(ledgerFacts(t, h, unitsLog)) != unitsBeforeArch {
		t.Fatal("归档项目拦截后不得落账")
	}

	// 11) 无 ?proj= 吊销平台令牌与存量单项目令牌：立即 401，且偏好键已清理。
	if resp, out := h.do(t, http.MethodDelete, "/api/integrations/mcp/tokens/"+tokenID, nil, RoleSA); resp.StatusCode != http.StatusOK {
		t.Fatalf("无 proj 吊销平台令牌应 200，实际 %d %v", resp.StatusCode, out)
	}
	if rRev, _ := cNew.rpc("ping", nil); rRev.StatusCode != http.StatusUnauthorized {
		t.Fatalf("吊销后应立即 401，实际 %d", rRev.StatusCode)
	}
	if pref, err := h.bff.loadMCPTokenPref(t.Context(), tokenID); err != nil || pref.LastProject != "" {
		t.Fatalf("吊销后应清理偏好键：pref=%+v err=%v", pref, err)
	}
	if resp, out := h.do(t, http.MethodDelete, "/api/integrations/mcp/tokens/"+legacyID, nil, RoleSA); resp.StatusCode != http.StatusOK {
		t.Fatalf("无 proj 吊销存量单项目令牌应 200，实际 %d %v", resp.StatusCode, out)
	}
}

func TestMCPLegacyIndexWithoutScopeBackwardCompat(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a", "p-mcp-b")

	// 手工构造旧版无 scope 字段的账本事实与旧版 Redis 索引载荷，验证零迁移升级兼容性。
	const legacyPlain = "i3mcp_legacy_compat_token_without_scope_001"
	const legacyID = "mtlegacy000001"
	digest := mcpDigest(legacyPlain)
	digestHex := hexOf(digest)

	if _, err := h.st.Client().SetState(t.Context(), h.st.StateStore(), h.bff.mcpDigestKey(digest),
		map[string]string{"id": legacyID, "proj": "p-mcp-a"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Client().SetState(t.Context(), h.st.StateStore(), h.bff.mcpPointerKey(legacyID),
		map[string]string{"digest": digestHex, "proj": "p-mcp-a"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), integrationsLog, store.FactMCPTokenIssued, "SA",
		map[string]string{"id": legacyID, "proj": "p-mcp-a", "mask": "i3mc****_001", "by": "SA", "at": "12-16 10:00"}); err != nil {
		t.Fatal(err)
	}

	c := mcpClient{t: t, h: h, token: legacyPlain}
	// 本项无参写入正常。
	txt, isErr := toolText(t, resultOf(t, c, mcp.ToolSubmitBRDDraft, map[string]any{"text": "# 存量兼容"}))
	if isErr || !strings.Contains(txt, "p-mcp-a") {
		t.Fatalf("存量单项目令牌本项写入应成功：isErr=%v %s", isErr, txt)
	}
	// 跨项目仍返回 403。
	resp, _ := c.call(mcp.ToolSubmitBRDDraft, map[string]any{"project": "p-mcp-b", "text": "# 越权"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("存量单项目令牌跨项目应 403，实际 %d", resp.StatusCode)
	}
	// list_projects 仅返回本项。
	lpTxt, isErr := toolText(t, resultOf(t, c, mcp.ToolListProjects, map[string]any{}))
	if isErr || !strings.Contains(lpTxt, "p-mcp-a") || strings.Contains(lpTxt, "p-mcp-b") {
		t.Fatalf("存量单项目令牌 list_projects 不应泄漏他项：%s", lpTxt)
	}
}

func TestMCPTokenIssueValidationErrors(t *testing.T) {
	h := newHarness(t)
	seedProjects(t, h, "p-mcp-a")
	cases := []struct {
		name string
		body map[string]any
	}{
		{"全项目同时传 project", map[string]any{"scope": "all", "project": "p-mcp-a"}},
		{"单项目缺 project", map[string]any{"scope": "project"}},
		{"非法 scope", map[string]any{"scope": "admin"}},
		{"备注超 40 字", map[string]any{"label": strings.Repeat("备", 41)}},
	}
	for _, tc := range cases {
		resp, out := h.do(t, http.MethodPost, "/api/integrations/mcp/tokens", tc.body, RoleSA)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("[%s] 应返回 400，实际 %d %v", tc.name, resp.StatusCode, out)
		}
	}
}

