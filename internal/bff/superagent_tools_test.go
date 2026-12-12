package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type openAIWireReq struct {
	Model    string           `json:"model"`
	Tools    []map[string]any `json:"tools"`
	Messages []map[string]any `json:"messages"`
}

func newScriptedToolModel(t *testing.T, fn func(step int32, req openAIWireReq) string) *agentexec.ChatModel {
	t.Helper()
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openAIWireReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		resp := fn(step.Add(1), req)
		if resp == "" {
			http.Error(w, "unexpected call", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, resp)
	}))
	t.Cleanup(srv.Close)
	m, err := agentexec.NewChatModel(srv.URL, "test-key", "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func seedUnitAndItem(t *testing.T, s *Server, projectID, unitID, unitName string) {
	t.Helper()
	appendTestProject(t, s, projectID, "测试项目-"+projectID, false)
	if _, err := s.Log.AppendShared(t.Context(), unitsLog, store.FactUnitCreated, "seed", store.Unit{
		ID: unitID, Name: unitName, Proj: projectID, Kind: "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	// 写入初始工作项 US-01 与初始 PRD。
	if _, err := s.Log.Append(t.Context(), unitID, store.FactItemCreated, "BA", store.ItemCreated{
		Item: store.Item{
			ID: "US-01", Title: "初始需求", PT: 3, St: "todo", Owner: "—", Kind: "Story",
			PBC: unitID, Type: "feature", Mode: "fast", Env: "test", Run: "idea", By: "BA",
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSuperAgentToolLoopReadWriteAndSSE(t *testing.T) {
	var sawPromptWithPageCtx atomic.Bool
	var sawToolCount atomic.Int32

	model := newScriptedToolModel(t, func(step int32, req openAIWireReq) string {
		if step == 1 {
			sawToolCount.Store(int32(len(req.Tools)))
			if len(req.Messages) > 0 {
				sys := fmt.Sprint(req.Messages[0]["content"])
				if strings.Contains(sys, "页面选中交付单元：fee") && strings.Contains(sys, "页面选中工作项：US-01") && strings.Contains(sys, "当前操作角色：PA") {
					sawPromptWithPageCtx.Store(true)
				}
			}
			// 第一步：并行调用只读工具核查现状。
			return `{"id":"s1","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[
				{"id":"c1","type":"function","function":{"name":"list_projects","arguments":"{}"}},
				{"id":"c2","type":"function","function":{"name":"get_unit_state","arguments":"{\"unitId\":\"fee\"}"}},
				{"id":"c3","type":"function","function":{"name":"list_items","arguments":"{\"unitId\":\"fee\"}"}}
			]}}]}`
		}
		if step == 2 {
			// 第二步：执行低风险写工具（建单 + 存 PRD 草稿 + 加批注 + 导航卡片）。
			return `{"id":"s2","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[
				{"id":"c4","type":"function","function":{"name":"create_backlog_item","arguments":"{\"unitId\":\"fee\",\"title\":\"账单导出 Excel\",\"description\":\"支持按月份批量导出账单\"}"}},
				{"id":"c5","type":"function","function":{"name":"save_artifact_draft","arguments":"{\"unitId\":\"fee\",\"kind\":\"PRD\",\"content\":\"# 账单导出 PRD\\n支持 Excel 导出\",\"summary\":\"Super Agent 起草导出 PRD\"}"}},
				{"id":"c6","type":"function","function":{"name":"add_item_note","arguments":"{\"unitId\":\"fee\",\"itemId\":\"US-01\",\"text\":\"已与导出需求对齐范围\"}"}},
				{"id":"c7","type":"function","function":{"name":"navigate_workbench","arguments":"{\"view\":\"item\",\"unitId\":\"fee\",\"itemId\":\"US-01\",\"label\":\"打开 US-01\"}"}}
			]}}]}`
		}
		return `{"id":"s3","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已为你查询项目与单元现状，创建了「账单导出 Excel」工作项并保存了 PRD 草稿。"}}]}`
	})

	s, _, _ := newNativeSessionHarness(t, model)
	seedUnitAndItem(t, s, "p1", "fee", "收费计费")

	sseCh := make(chan string, 128)
	s.mu.Lock()
	s.subs[sseCh] = struct{}{}
	s.mu.Unlock()
	t.Cleanup(func() {
		s.mu.Lock()
		delete(s.subs, sseCh)
		s.mu.Unlock()
	})
	startSessionPilot(t, s)

	res := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{}`, RolePA)
	requireSessionResponse(t, res, http.StatusCreated)
	var sess domain.Session
	_ = json.Unmarshal(res.Body.Bytes(), &sess)

	msgBody := `{"text":"帮我查下当前单元并新建一个账单导出工作项和 PRD 草稿","pageContext":{"view":"item","projectId":"p1","unitId":"fee","itemId":"US-01"}}`
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages", msgBody, RolePA), http.StatusAccepted)

	// 等待会话落完回复（created + bound + posted + started + 7 evidence + appended = 12）。
	sessionPilotWaitFacts(t, s.Log, sess.ID, 12)

	if sawToolCount.Load() != 17 {
		t.Fatalf("应向模型暴露 17 项业务工具，实际 %d", sawToolCount.Load())
	}
	if !sawPromptWithPageCtx.Load() {
		t.Fatal("系统提示词未正确注入 pageContext 与当前操作角色")
	}

	// 核对单元账本真实落账：新工作项 + PRD 草稿 + 批注。
	unitFacts, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project("fee", unitFacts)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Items) != 2 {
		t.Fatalf("应新增一条工作项至 2 条，实际 %d", len(v.Items))
	}
	if len(v.Versions[domain.PRD]) == 0 || !strings.Contains(v.Versions[domain.PRD][0].MD, "账单导出 PRD") {
		t.Fatalf("PRD 草稿未真实写入账本：%+v", v.Versions[domain.PRD])
	}
	if len(v.Items["US-01"].Notes) == 0 || !strings.Contains(v.Items["US-01"].Notes[0].Text, "对齐范围") {
		t.Fatalf("工作项批注未真实写入账本：%+v", v.Items["US-01"].Notes)
	}

	// 核对 GET /api/sessions/{id}/events 包含 tool / artifact / navigation 完整结构字段。
	evRes := nativeSessionRequest(s, http.MethodGet, "/api/sessions/"+sess.ID+"/events", "", RolePA)
	requireSessionResponse(t, evRes, http.StatusOK)
	var evPage struct {
		Events []sessionEventPageRow `json:"events"`
	}
	if err := json.Unmarshal(evRes.Body.Bytes(), &evPage); err != nil {
		t.Fatal(err)
	}
	var sawTool, sawArtifact, sawNav bool
	for _, ev := range evPage.Events {
		switch ev.Type {
		case "tool":
			if ev.ToolName == "create_backlog_item" && ev.Status == "ok" && ev.NavTarget != nil && ev.NavTarget.View == "item" && ev.Summary != "" {
				sawTool = true
			}
		case "artifact":
			if ev.Kind == "artifact" && ev.ToolName == "save_artifact_draft" && ev.Status == "ok" && ev.NavTarget != nil && ev.NavTarget.Artifact == "prd" {
				sawArtifact = true
			}
		case "navigation":
			if ev.Kind == "navigation" && ev.NavTarget != nil && ev.NavTarget.ItemID == "US-01" && ev.NavTarget.Label == "打开 US-01" {
				sawNav = true
			}
		}
	}
	if !sawTool || !sawArtifact || !sawNav {
		t.Fatalf("事件流缺少结构化证据：tool=%v artifact=%v nav=%v body=%s", sawTool, sawArtifact, sawNav, evRes.Body.String())
	}

	// 核对 SSE 收到单元写变更与会话证据广播。
	var sawUnitSSE, sawSessionEvidenceSSE bool
	for {
		select {
		case raw := <-sseCh:
			if strings.Contains(raw, `"pbc":"fee"`) {
				sawUnitSSE = true
			}
			if strings.Contains(raw, `"type":"session.evidence.recorded"`) {
				sawSessionEvidenceSSE = true
			}
		default:
			goto doneSSE
		}
	}
doneSSE:
	if !sawUnitSSE || !sawSessionEvidenceSSE {
		t.Fatalf("写操作后 SSE 推送不完整：unitSSE=%v sessionEvidenceSSE=%v", sawUnitSSE, sawSessionEvidenceSSE)
	}
}

func TestSuperAgentReadToolsAndUpdateItemInputs(t *testing.T) {
	model := newScriptedToolModel(t, func(step int32, _ openAIWireReq) string {
		switch step {
		case 1:
			return `{"id":"r1","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[
				{"id":"u1","type":"function","function":{"name":"save_artifact_draft","arguments":"{\"unitId\":\"fee\",\"kind\":\"BRD\",\"content\":\"# 项目 BRD\\n核心范围：收费\"}"}},
				{"id":"u2","type":"function","function":{"name":"update_item_inputs","arguments":"{\"unitId\":\"fee\",\"itemId\":\"US-01\",\"title\":\"收费对账单\",\"acceptance\":\"当点击对账则展示差额\",\"description\":\"补齐对账说明\"}"}}
			]}}]}`
		case 2:
			return `{"id":"r2","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[
				{"id":"u3","type":"function","function":{"name":"get_project_overview","arguments":"{\"projectId\":\"p1\"}"}},
				{"id":"u4","type":"function","function":{"name":"get_artifact_content","arguments":"{\"unitId\":\"fee\",\"kind\":\"BRD\"}"}},
				{"id":"u5","type":"function","function":{"name":"get_item_detail","arguments":"{\"unitId\":\"fee\",\"itemId\":\"US-01\"}"}}
			]}}]}`
		default:
			return `{"id":"r3","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已更新 BRD 与 US-01 信息并完成核验。"}}]}`
		}
	})

	s, _, _ := newNativeSessionHarness(t, model)
	seedUnitAndItem(t, s, "p1", "fee", "收费计费")
	startSessionPilot(t, s)

	res := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{}`, RoleBA)
	requireSessionResponse(t, res, http.StatusCreated)
	var sess domain.Session
	_ = json.Unmarshal(res.Body.Bytes(), &sess)

	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"text":"更新 BRD 和 US-01 并回读确认"}`, RoleBA), http.StatusAccepted)
	sessionPilotWaitFacts(t, s.Log, sess.ID, 10)

	unitFacts, _ := s.Log.Load(t.Context(), "fee")
	v, _ := store.Project("fee", unitFacts)
	it := v.Items["US-01"]
	if it.Title != "收费对账单" || len(it.Accept) == 0 || it.Accept[0] != "当点击对账则展示差额" {
		t.Fatalf("update_item_inputs 未生效：%+v", it)
	}
}

func TestSuperAgentProposeL2DecisionAndResolveExecutionClosure(t *testing.T) {
	model := newScriptedToolModel(t, func(step int32, _ openAIWireReq) string {
		if step == 1 {
			return `{"id":"d1","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[
				{"id":"p1","type":"function","function":{"name":"propose_decide_check","arguments":"{\"unitId\":\"fee\",\"itemId\":\"CK-1\",\"verdict\":\"pass\",\"note\":\"接口与界面均已核对\"}"}},
				{"id":"p2","type":"function","function":{"name":"propose_tag_unit","arguments":"{\"unitId\":\"fee\",\"version\":\"v0.1.0\",\"note\":\"验收通过后打 tag\"}"}},
				{"id":"p3","type":"function","function":{"name":"propose_start_item_run","arguments":"{\"unitId\":\"fee\",\"itemId\":\"US-01\",\"reason\":\"开始执行\"}"}}
			]}}]}`
		}
		return `{"id":"d2","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已发起 3 张 L2 拍板确认卡，请批准后执行。"}}]}`
	})

	s, _, _ := newNativeSessionHarness(t, model)
	seedUnitAndItem(t, s, "p1", "fee", "收费计费")

	// 为单元 fee 准备一条完整可验收、可打 tag 的基线提交（满足四道闸与 Check 定义）。
	files := map[string]string{
		"go.mod":  "module example.com/fee\n\ngo 1.24\n",
		"main.go": "package main\nfunc main() {}\n",
	}
	digest := artifacts.DigestOf([]byte("fee-binary-v1"))
	tree := domain.Tree{
		domain.PRD: "v1.0", domain.Proto: "v1.0", domain.AD: "v1.0",
		domain.AT: "v1.0", domain.Backlog: "v1.0", domain.Code: "v1.0",
	}
	treeSHA := domain.TreeSHA(tree)
	for _, art := range []domain.Artifact{domain.PRD, domain.Proto, domain.AD, domain.AT, domain.Backlog} {
		if _, err := s.Log.Append(t.Context(), "fee", store.FactArtifactAccepted, "PA", domain.Version{
			T: art, V: "v1.0", St: domain.StAccepted, Source: domain.SourceManual, MD: "# " + string(art),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactArtifactAccepted, "DA", domain.Version{
		T: domain.Code, V: "v1.0", St: domain.StAccepted, Files: files,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactCommitCreated, "DA", domain.Commit{
		No: "c1", Tree: tree, TreeSHA: treeSHA, Digest: digest,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactBuildSucceeded, "DA", map[string]any{
		"commit": "c1", "digest": digest, "treeSha": treeSHA, "binary": true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactTestRun, "DA", map[string]any{
		"commit": "c1", "pass": 3, "total": 3, "scope": "business",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactCheckDefined, "PA", map[string]any{
		"commit": "c1",
		"checks": []domain.Check{{ID: "CK-1", N: "收费主页正常渲染", G: "打开收费页", W: "加载数据", T: "展示账单列表", ST: domain.CheckTodo, Commit: "c1"}},
	}); err != nil {
		t.Fatal(err)
	}

	startSessionPilot(t, s)

	res := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{}`, RoleBA)
	requireSessionResponse(t, res, http.StatusCreated)
	var sess domain.Session
	_ = json.Unmarshal(res.Body.Bytes(), &sess)

	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"text":"请依次提请验收、打 tag 和启动执行"}`, RoleBA), http.StatusAccepted)
	// created + bound + posted + started + 3*decision.requested + 3*tool evidence + appended = 11
	sessionPilotWaitFacts(t, s.Log, sess.ID, 11)

	// 通过新路由 GET /api/sessions/{id}/decisions 读取挂起决策。
	decRes := nativeSessionRequest(s, http.MethodGet, "/api/sessions/"+sess.ID+"/decisions", "", RoleDA)
	requireSessionResponse(t, decRes, http.StatusOK)
	var decList struct {
		Decisions []decisionView `json:"decisions"`
	}
	if err := json.Unmarshal(decRes.Body.Bytes(), &decList); err != nil {
		t.Fatal(err)
	}
	byKind := map[string]decisionView{}
	for _, d := range decList.Decisions {
		byKind[d.ActionKind] = d
	}
	if len(byKind) != 3 {
		t.Fatalf("应生成 3 张 L2 拍板卡，实际 %d：%s", len(byKind), decRes.Body.String())
	}

	// 1. 驳回 start_item_run：只记驳回，不执行动作、无 executionResult。
	rejRes := nativeSessionRequest(s, http.MethodPost,
		"/api/sessions/"+sess.ID+"/decisions/"+byKind["start_item_run"].ID+"/resolve",
		`{"decision":"reject","note":"先不启动"}`, RoleDA)
	requireSessionResponse(t, rejRes, http.StatusOK)
	if strings.Contains(rejRes.Body.String(), `"executionResult"`) {
		t.Fatalf("驳回决策不应触发执行：%s", rejRes.Body.String())
	}

	// 2. 批准 decide_check：应真实落 FactCheckDecided，并返回 executionResult.ok=true。
	appCheckRes := nativeSessionRequest(s, http.MethodPost,
		"/api/sessions/"+sess.ID+"/decisions/"+byKind["decide_check"].ID+"/resolve",
		`{"decision":"approve","note":"核对通过"}`, RolePA)
	requireSessionResponse(t, appCheckRes, http.StatusOK)
	var checkOut struct {
		ExecutionResult *decisionExecutionResult `json:"executionResult"`
	}
	if err := json.Unmarshal(appCheckRes.Body.Bytes(), &checkOut); err != nil || checkOut.ExecutionResult == nil || !checkOut.ExecutionResult.OK {
		t.Fatalf("批准 decide_check 未真实执行成功：%s", appCheckRes.Body.String())
	}
	feeFacts, _ := s.Log.Load(t.Context(), "fee")
	feeView, _ := store.Project("fee", feeFacts)
	if len(feeView.Checks) != 1 || feeView.Checks[0].ST != domain.CheckPass {
		t.Fatalf("验收结论未真实落账：%+v", feeView.Checks)
	}

	// 3. 批准 tag_unit（在验收通过后）：应真实落 FactTagCreated 并返回 tag 名！
	appTagRes := nativeSessionRequest(s, http.MethodPost,
		"/api/sessions/"+sess.ID+"/decisions/"+byKind["tag_unit"].ID+"/resolve",
		`{"decision":"approve","note":"批准打 tag 进池"}`, RoleSA)
	requireSessionResponse(t, appTagRes, http.StatusOK)
	var tagOut struct {
		ExecutionResult *decisionExecutionResult `json:"executionResult"`
	}
	if err := json.Unmarshal(appTagRes.Body.Bytes(), &tagOut); err != nil || tagOut.ExecutionResult == nil || !tagOut.ExecutionResult.OK {
		t.Fatalf("批准 tag_unit 未真实打 tag：%s", appTagRes.Body.String())
	}
	feeFacts, _ = s.Log.Load(t.Context(), "fee")
	feeView, _ = store.Project("fee", feeFacts)
	if len(feeView.Tags) != 1 {
		t.Fatalf("tag.created 未真实落账：%+v", feeView.Tags)
	}

	// 4. 核对事件流中包含 decision_result 证据及决策的 actionKind/actionPayload。
	evRes := nativeSessionRequest(s, http.MethodGet, "/api/sessions/"+sess.ID+"/events", "", RoleBA)
	requireSessionResponse(t, evRes, http.StatusOK)
	if !strings.Contains(evRes.Body.String(), `"type":"decision_result"`) ||
		!strings.Contains(evRes.Body.String(), `"actionKind":"tag_unit"`) {
		t.Fatalf("事件流缺少 decision_result 或 actionKind：%s", evRes.Body.String())
	}
}

func TestSuperAgentToolErrorGracefulHandling(t *testing.T) {
	model := newScriptedToolModel(t, func(step int32, req openAIWireReq) string {
		if step == 1 {
			return `{"id":"e1","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[
				{"id":"bad1","type":"function","function":{"name":"get_unit_state","arguments":"{\"unitId\":\"does-not-exist\"}"}}
			]}}]}`
		}
		last := req.Messages[len(req.Messages)-1]
		if !strings.Contains(fmt.Sprint(last["content"]), "不存在") {
			return ""
		}
		return `{"id":"e2","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"交付单元 does-not-exist 不存在，请从项目列表中选择有效单元。"}}]}`
	})

	s, _, _ := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "测试项目", false)
	startSessionPilot(t, s)

	res := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{}`, RoleBA)
	requireSessionResponse(t, res, http.StatusCreated)
	var sess domain.Session
	_ = json.Unmarshal(res.Body.Bytes(), &sess)

	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"text":"查 does-not-exist 单元"}`, RoleBA), http.StatusAccepted)
	sessionPilotWaitFacts(t, s.Log, sess.ID, 6)

	evRes := nativeSessionRequest(s, http.MethodGet, "/api/sessions/"+sess.ID+"/events", "", RoleBA)
	requireSessionResponse(t, evRes, http.StatusOK)
	if !strings.Contains(evRes.Body.String(), `"status":"error"`) || !strings.Contains(evRes.Body.String(), "does-not-exist 不存在") {
		t.Fatalf("工具失败未记录错误证据或未优雅回复：%s", evRes.Body.String())
	}
}

func TestSuperAgentGetUnitStateIncludesHeadAndTags(t *testing.T) {
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string { return "" })
	s, _, _ := newNativeSessionHarness(t, model)
	seedUnitAndItem(t, s, "p3a3d", "pbc02-project-review", "项目评审服务")

	// 追加多条提交（按时间顺序 1.0.5 -> 1.0.6 -> 1.0.7）与单元级 Tag（v1.0.0..v1.0.2），
	// 模拟真实工作台 HEAD 未打 tag 但历史提交已有多个已发布 Tag 的常见状态。
	commits := []struct {
		no  string
		tag string
	}{
		{no: "1.0.5", tag: "v1.0.0"},
		{no: "1.0.6", tag: "v1.0.1"},
		{no: "1.0.7", tag: ""},
	}
	for _, c := range commits {
		if _, err := s.Log.Append(t.Context(), "pbc02-project-review", store.FactCommitCreated, "DA", domain.Commit{
			No: c.no,
		}); err != nil {
			t.Fatal(err)
		}
		if c.tag != "" {
			if _, err := s.Log.Append(t.Context(), "pbc02-project-review", store.FactTagCreated, "SA", map[string]any{
				"commit": c.no, "tag": c.tag,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := s.Log.Append(t.Context(), "pbc02-project-review", store.FactTagCreated, "SA", map[string]any{
		"commit": "1.0.6", "tag": "v1.0.2",
	}); err != nil {
		t.Fatal(err)
	}

	outcome, err := s.toolGetUnitState(t.Context(), RoleBA, `{"unitId":"pbc02-project-review"}`)
	if err != nil {
		t.Fatalf("toolGetUnitState failed: %v", err)
	}
	raw, err := json.Marshal(outcome.Payload)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		UnitID      string   `json:"unitId"`
		Head        string   `json:"head"`
		HeadTag     string   `json:"headTag"`
		LatestTag   string   `json:"latestTag"`
		Tags        []string `json:"tags"`
		CommitCount int      `json:"commitCount"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Head != "1.0.7" {
		t.Fatalf("get_unit_state 应返回最新 HEAD 1.0.7，实际 %q (raw=%s)", payload.Head, string(raw))
	}
	if payload.LatestTag != "v1.0.2" {
		t.Fatalf("get_unit_state 应返回 latestTag=v1.0.2，实际 %q (raw=%s)", payload.LatestTag, string(raw))
	}
	if len(payload.Tags) != 3 || payload.Tags[0] != "v1.0.0" || payload.Tags[1] != "v1.0.1" || payload.Tags[2] != "v1.0.2" {
		t.Fatalf("get_unit_state 应返回完整单元级 tags，实际 %v", payload.Tags)
	}
	if payload.CommitCount != 3 {
		t.Fatalf("get_unit_state commitCount 应为 3，实际 %d", payload.CommitCount)
	}
}

func TestSuperAgentNavigateWorkbenchNormalizesItemView(t *testing.T) {
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string { return "" })
	s, _, _ := newNativeSessionHarness(t, model)
	seedUnitAndItem(t, s, "p1", "fee", "收费计费")

	cases := []struct {
		name     string
		args     string
		wantView string
	}{
		{name: "build+itemId->item", args: `{"view":"build","unitId":"fee","itemId":"US-01"}`, wantView: "item"},
		{name: "unit+itemId->item", args: `{"view":"unit","unitId":"fee","itemId":"US-01"}`, wantView: "item"},
		{name: "backlog+itemId->item", args: `{"view":"backlog","unitId":"fee","itemId":"US-01"}`, wantView: "item"},
		{name: "empty+itemId->item", args: `{"view":"","unitId":"fee","itemId":"US-01"}`, wantView: "item"},
		{name: "explicit verify preserved", args: `{"view":"verify","unitId":"fee","itemId":"US-01"}`, wantView: "verify"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := s.toolNavigateWorkbench(t.Context(), tc.args)
			if err != nil {
				t.Fatalf("toolNavigateWorkbench failed: %v", err)
			}
			if out.NavTarget == nil || out.NavTarget.View != tc.wantView {
				t.Fatalf("got navTarget=%+v, want view=%q", out.NavTarget, tc.wantView)
			}
			if out.NavTarget.ProjectID != "p1" || out.NavTarget.ItemID != "US-01" {
				t.Fatalf("navTarget 应补全 projectId 并保留 itemId：%+v", out.NavTarget)
			}
		})
	}
}

func TestSuperAgentListUnitDetailStatusConsistencyAndFilter(t *testing.T) {
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string { return "" })
	s, _, _ := newNativeSessionHarness(t, model)
	seedUnitAndItem(t, s, "p1", "fee", "收费计费")

	// 追加多条不同状态的工作项（含故意乱序的 US-10 / US-02 / US-11 / US-12 及子任务 T-101），
	// 验证：1) linkItemTag 同步置 st=done；2) 子任务随父 Story 同步为 tagged/done；
	// 3) list_items / get_unit_state / get_item_detail 三者口径 100% 一致；
	// 4) status 过滤严格按归一化 phase/run，不把 failed/waiting 混入 done。
	extraItems := []store.Item{
		{
			ID: "US-10", Title: "已打 tag 的用户故事", PT: 5, St: "todo", Owner: "DA", Kind: "Story",
			PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "idea", Version: "1.0.3",
			Steps: store.StepPlan("test"), By: "BA",
		},
		{
			ID: "T-101", Title: "US-10 子任务", PT: 2, St: "todo", Owner: "DA", Kind: "Task", Parent: "US-10",
			PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "idea", By: "PA",
		},
		{
			ID: "US-11", Title: "执行失败但历史 st=done 的故事", PT: 3, St: "done", Owner: "DA", Kind: "Story",
			PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "failed", Failed: "单测断言失败",
			Steps: store.StepPlan("test"), By: "BA",
		},
		{
			ID: "US-12", Title: "等待打 tag 的故事", PT: 3, St: "done", Owner: "SA", Kind: "Story",
			PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "waiting", Version: "1.0.4",
			Steps: store.StepPlan("test"), By: "BA",
		},
		{
			ID: "US-02", Title: "待领取故事二", PT: 2, St: "todo", Owner: "—", Kind: "Story",
			PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "idea", By: "BA",
		},
	}
	for _, it := range extraItems {
		if _, err := s.Log.Append(t.Context(), "fee", store.FactItemCreated, "BA", store.ItemCreated{Item: it}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactCommitCreated, "DA", domain.Commit{No: "1.0.3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactTagCreated, "SA", map[string]any{
		"commit": "1.0.3", "tag": "v1.0.3",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. 全量 list_items：校验自然编号序（Story 优先）与 NavTarget.View="build"。
	listOut, err := s.toolListItems(t.Context(), RoleBA, `{"unitId":"fee"}`)
	if err != nil {
		t.Fatalf("toolListItems failed: %v", err)
	}
	if listOut.NavTarget == nil || listOut.NavTarget.View != "build" {
		t.Fatalf("list_items NavTarget.View 应为 build，实际 %+v", listOut.NavTarget)
	}
	rawList, _ := json.Marshal(listOut.Payload)
	var listPayload struct {
		Count int                     `json:"count"`
		Items []superAgentItemSummary `json:"items"`
	}
	if err := json.Unmarshal(rawList, &listPayload); err != nil {
		t.Fatal(err)
	}
	wantOrder := []string{"US-01", "US-02", "US-10", "US-11", "US-12", "T-101"}
	if len(listPayload.Items) != len(wantOrder) {
		t.Fatalf("期望 6 条工作项，实际 %d: %s", len(listPayload.Items), string(rawList))
	}
	listByID := map[string]superAgentItemSummary{}
	for i, wantID := range wantOrder {
		if listPayload.Items[i].ID != wantID {
			t.Fatalf("第 %d 项排序期望 %s，实际 %s（全序：%v）", i, wantID, listPayload.Items[i].ID, listPayload.Items)
		}
		listByID[listPayload.Items[i].ID] = listPayload.Items[i]
	}

	// 2. get_unit_state：校验 items 与 list_items 完全一致，且 itemSummary 准确。
	stateOut, err := s.toolGetUnitState(t.Context(), RoleBA, `{"unitId":"fee"}`)
	if err != nil {
		t.Fatalf("toolGetUnitState failed: %v", err)
	}
	rawState, _ := json.Marshal(stateOut.Payload)
	var statePayload struct {
		ItemSummary superAgentItemCounts    `json:"itemSummary"`
		Items       []superAgentItemSummary `json:"items"`
	}
	if err := json.Unmarshal(rawState, &statePayload); err != nil {
		t.Fatal(err)
	}
	if statePayload.ItemSummary != (superAgentItemCounts{Total: 6, Todo: 3, Doing: 0, Stuck: 1, Done: 2, Tagged: 2}) {
		t.Fatalf("itemSummary 不符合预期：%+v", statePayload.ItemSummary)
	}
	stateByID := map[string]superAgentItemSummary{}
	for _, it := range statePayload.Items {
		stateByID[it.ID] = it
	}

	// 3. 逐条比对 list_items / get_unit_state / get_item_detail 三者口径 100% 一致。
	for _, id := range wantOrder {
		li := listByID[id]
		si := stateByID[id]
		if li.Run != si.Run || li.St != si.St || li.Phase != si.Phase || li.PhaseText != si.PhaseText ||
			li.Node != si.Node || li.Reason != si.Reason || li.Tag != si.Tag || li.Version != si.Version ||
			li.AdmitPass != si.AdmitPass {
			t.Fatalf("%s 在 list_items 与 get_unit_state 不一致：list=%+v state=%+v", id, li, si)
		}

		detOut, err := s.toolGetItemDetail(t.Context(), RoleBA, fmt.Sprintf(`{"unitId":"fee","itemId":%q}`, id))
		if err != nil {
			t.Fatalf("toolGetItemDetail(%s) failed: %v", id, err)
		}
		rawDet, _ := json.Marshal(detOut.Payload)
		var detPayload struct {
			Item struct {
				Run     string `json:"run"`
				St      string `json:"st"`
				Tag     string `json:"tag"`
				Version string `json:"version"`
			} `json:"item"`
			Status struct {
				Phase     domain.ItemPhase `json:"phase"`
				PhaseText string           `json:"phaseText"`
				Node      string           `json:"node"`
				Reason    string           `json:"reason"`
			} `json:"status"`
		}
		if err := json.Unmarshal(rawDet, &detPayload); err != nil {
			t.Fatal(err)
		}
		if li.Run != detPayload.Item.Run || li.St != detPayload.Item.St || li.Tag != detPayload.Item.Tag ||
			li.Version != detPayload.Item.Version || li.Phase != detPayload.Status.Phase ||
			li.PhaseText != detPayload.Status.PhaseText || li.Node != detPayload.Status.Node ||
			li.Reason != detPayload.Status.Reason {
			t.Fatalf("%s 在 list_items 与 get_item_detail 不一致：list=%+v detailItem=%+v detailStatus=%+v",
				id, li, detPayload.Item, detPayload.Status)
		}
	}

	if listByID["US-10"].Run != "tagged" || listByID["US-10"].St != "done" || listByID["US-10"].Tag != "v1.0.3" || listByID["US-10"].Phase != domain.ItemPhaseDone {
		t.Fatalf("US-10 应为 tagged/done/v1.0.3：%+v", listByID["US-10"])
	}
	if listByID["T-101"].Run != "tagged" || listByID["T-101"].St != "done" || listByID["T-101"].Tag != "v1.0.3" || listByID["T-101"].Phase != domain.ItemPhaseDone {
		t.Fatalf("子任务 T-101 应随父 Story 同步为 tagged/done/v1.0.3：%+v", listByID["T-101"])
	}

	// 4. 校验各类 status 过滤。
	filterIDs := func(status string) []string {
		out, err := s.toolListItems(t.Context(), RoleBA, fmt.Sprintf(`{"unitId":"fee","status":%q}`, status))
		if err != nil {
			t.Fatalf("toolListItems(status=%q) failed: %v", status, err)
		}
		raw, _ := json.Marshal(out.Payload)
		var p struct {
			Items []superAgentItemSummary `json:"items"`
		}
		_ = json.Unmarshal(raw, &p)
		ids := make([]string, 0, len(p.Items))
		for _, it := range p.Items {
			ids = append(ids, it.ID)
		}
		return ids
	}

	todoIDs := filterIDs("todo")
	for _, forbidden := range []string{"US-10", "T-101", "US-11"} {
		for _, got := range todoIDs {
			if got == forbidden {
				t.Fatalf("status=todo 不应包含 %s，实际 %v", forbidden, todoIDs)
			}
		}
	}

	doneIDs := filterIDs("done")
	if strings.Join(doneIDs, ",") != "US-10,T-101" {
		t.Fatalf("status=done 应只包含 US-10,T-101（绝不含 failed/waiting），实际 %v", doneIDs)
	}
	if got := filterIDs("stuck"); strings.Join(got, ",") != "US-11" {
		t.Fatalf("status=stuck 期望 [US-11]，实际 %v", got)
	}
	if got := filterIDs("failed"); strings.Join(got, ",") != "US-11" {
		t.Fatalf("status=failed 期望 [US-11]，实际 %v", got)
	}
	if got := filterIDs("waiting"); strings.Join(got, ",") != "US-12" {
		t.Fatalf("status=waiting 期望 [US-12]，实际 %v", got)
	}
	if got := filterIDs("tagged"); strings.Join(got, ",") != "US-10,T-101" {
		t.Fatalf("status=tagged 期望 [US-10 T-101]，实际 %v", got)
	}
}

func TestSuperAgentGetUnitStateCompactUnder20LongDocItems(t *testing.T) {
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string { return "" })
	s, _, _ := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "大单元测试项目", false)
	if _, err := s.Log.AppendShared(t.Context(), unitsLog, store.FactUnitCreated, "seed", store.Unit{
		ID: "bigunit", Name: "大型交付单元", Proj: "p1", Kind: "pbc",
	}); err != nil {
		t.Fatal(err)
	}

	longSpec := "# spec.md\n" + strings.Repeat("需求规格正文段落与接口约束说明。", 120)
	longReview := "# review.md\n" + strings.Repeat("代码评审结论与详细核对清单记录。", 120)
	for i := 1; i <= 20; i++ {
		id := fmt.Sprintf("US-%02d", i)
		if _, err := s.Log.Append(t.Context(), "bigunit", store.FactItemCreated, "BA", store.ItemCreated{
			Item: store.Item{
				ID: id, Title: fmt.Sprintf("核心业务故事 %02d", i), PT: 3, St: "todo", Owner: "BA",
				Kind: "Story", PBC: "bigunit", Type: "feature", Mode: "fast", Env: "test", Run: "idea",
				Steps: store.StepPlan("test"), By: "BA",
			},
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.appendItemNote(t.Context(), "bigunit", "BA", store.ItemNote{
			ID: id, Kind: "ai", Action: "ai_specify", Text: longSpec, By: "spec-kit",
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.appendItemNote(t.Context(), "bigunit", "DA", store.ItemNote{
			ID: id, Kind: "ai", Action: "ai_review", Text: longReview, By: "code-reviewer",
		}); err != nil {
			t.Fatal(err)
		}
	}

	out, err := s.toolGetUnitState(t.Context(), RoleBA, `{"unitId":"bigunit"}`)
	if err != nil {
		t.Fatalf("toolGetUnitState failed: %v", err)
	}
	raw, err := json.Marshal(out.Payload)
	if err != nil {
		t.Fatal(err)
	}
	const maxCompactBytes = 12 << 10
	if len(raw) >= maxCompactBytes {
		t.Fatalf("20 条带长文档工作项下 get_unit_state JSON 应小于 12 KiB，实际 %d 字节", len(raw))
	}
	if strings.Contains(string(raw), "spec.md") || strings.Contains(string(raw), "review.md") || strings.Contains(string(raw), `"notes"`) || strings.Contains(string(raw), `"steps"`) {
		t.Fatalf("get_unit_state 不应透传 notes/steps 长正文：%s", string(raw[:min(len(raw), 500)]))
	}

	var payload struct {
		ItemSummary superAgentItemCounts    `json:"itemSummary"`
		Items       []superAgentItemSummary `json:"items"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ItemSummary.Total != 20 || payload.ItemSummary.Todo != 20 || len(payload.Items) != 20 {
		t.Fatalf("itemSummary 或 items 数量异常：summary=%+v len=%d", payload.ItemSummary, len(payload.Items))
	}
	if payload.Items[0].ID != "US-01" || payload.Items[8].ID != "US-09" || payload.Items[9].ID != "US-10" || payload.Items[19].ID != "US-20" {
		t.Fatalf("20 条工作项未按自然编号序排列：first=%s [8]=%s [9]=%s last=%s",
			payload.Items[0].ID, payload.Items[8].ID, payload.Items[9].ID, payload.Items[19].ID)
	}
}

func TestSuperAgentUpdateItemInputsFullAdmissionAndConsistency(t *testing.T) {
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string { return "" })
	s, _, _ := newNativeSessionHarness(t, model)
	seedUnitAndItem(t, s, "p1", "fee", "收费计费")

	// 确认工具 Schema 已暴露 data / acceptBy / complyBy 参数。
	var updateTool *agentexec.ToolDef
	for _, td := range superAgentToolDefs() {
		if td.Name == "update_item_inputs" {
			cp := td
			updateTool = &cp
			break
		}
	}
	if updateTool == nil {
		t.Fatal("缺少 update_item_inputs 工具定义")
	}
	props, _ := updateTool.Parameters["properties"].(map[string]any)
	for _, key := range []string{"acceptance", "data", "acceptBy", "complyBy"} {
		if _, ok := props[key]; !ok {
			t.Fatalf("update_item_inputs Schema 缺少字段 %q", key)
		}
	}

	sseCh := make(chan string, 32)
	s.mu.Lock()
	s.subs[sseCh] = struct{}{}
	s.mu.Unlock()
	t.Cleanup(func() {
		s.mu.Lock()
		delete(s.subs, sseCh)
		s.mu.Unlock()
	})

	// 补录前 US-01 准入未通过。
	beforeList, err := s.toolListItems(t.Context(), RoleBA, `{"unitId":"fee"}`)
	if err != nil {
		t.Fatal(err)
	}
	rawBefore, _ := json.Marshal(beforeList.Payload)
	var beforePayload struct {
		Items []superAgentItemSummary `json:"items"`
	}
	_ = json.Unmarshal(rawBefore, &beforePayload)
	if len(beforePayload.Items) != 1 || beforePayload.Items[0].AdmitPass || len(beforePayload.Items[0].AdmitMissing) != 3 {
		t.Fatalf("补录前 US-01 应缺少 3 项硬准入：%+v", beforePayload.Items)
	}

	// 一次传入 acceptance + 字符串形态 data（含逗号/分号/换行）+ acceptBy + complyBy，应一次性把准入补绿。
	updateOut, err := s.toolUpdateItemInputs(t.Context(), RoleBA, `{
		"unitId": "fee",
		"itemId": "US-01",
		"acceptance": "当用户发起对账时，则系统返回差异明细列表",
		"data": "fee.bill.amount, fee.bill.status；fee.ledger.id\nfee.account.no",
		"acceptBy": "BA 业务",
		"complyBy": "SA 系统"
	}`)
	if err != nil {
		t.Fatalf("toolUpdateItemInputs failed: %v", err)
	}
	if updateOut.NotifyUnit != "fee" {
		t.Fatalf("update_item_inputs 应设置 NotifyUnit=fee，实际 %q", updateOut.NotifyUnit)
	}
	rawUpd, _ := json.Marshal(updateOut.Payload)
	var updPayload struct {
		OK           bool     `json:"ok"`
		AdmitPass    bool     `json:"admitPass"`
		AdmitMissing []string `json:"admitMissing"`
	}
	if err := json.Unmarshal(rawUpd, &updPayload); err != nil {
		t.Fatal(err)
	}
	if !updPayload.OK || !updPayload.AdmitPass || len(updPayload.AdmitMissing) != 0 {
		t.Fatalf("全量补录后 admitPass 应立即变为 true 且无缺项，实际 %s", string(rawUpd))
	}

	// 校验 SSE 已触发推送。
	sawSSE := false
	for {
		select {
		case raw := <-sseCh:
			if strings.Contains(raw, `"pbc":"fee"`) {
				sawSSE = true
			}
		default:
			goto checkedSSE
		}
	}
checkedSSE:
	if !sawSSE {
		t.Fatal("update_item_inputs 写后未触发 SSE 刷新事件")
	}

	// 回读 get_item_detail 与 list_items，确认四类准入字段与 STEP 0 准入通过状态完全一致。
	detOut, err := s.toolGetItemDetail(t.Context(), RoleBA, `{"unitId":"fee","itemId":"US-01"}`)
	if err != nil {
		t.Fatal(err)
	}
	rawDet, _ := json.Marshal(detOut.Payload)
	var detPayload struct {
		Guidance struct {
			CurrentInputs struct {
				Accept   []string `json:"accept"`
				Data     []string `json:"data"`
				AcceptBy string   `json:"acceptBy"`
				ComplyBy string   `json:"complyBy"`
			} `json:"currentInputs"`
			Pipeline []struct {
				Key    string `json:"key"`
				Status string `json:"status"`
			} `json:"pipeline"`
		} `json:"guidance"`
	}
	if err := json.Unmarshal(rawDet, &detPayload); err != nil {
		t.Fatal(err)
	}
	admitStepDone := false
	for _, step := range detPayload.Guidance.Pipeline {
		if step.Key == "admit" && step.Status == "done" {
			admitStepDone = true
		}
	}
	ci := detPayload.Guidance.CurrentInputs
	if len(ci.Accept) != 1 || len(ci.Data) != 4 ||
		ci.AcceptBy != "BA 业务" || ci.ComplyBy != "SA 系统" || !admitStepDone {
		t.Fatalf("get_item_detail 回读不一致：%s", string(rawDet))
	}

	afterList, err := s.toolListItems(t.Context(), RoleBA, `{"unitId":"fee"}`)
	if err != nil {
		t.Fatal(err)
	}
	rawAfter, _ := json.Marshal(afterList.Payload)
	var afterPayload struct {
		Items []superAgentItemSummary `json:"items"`
	}
	_ = json.Unmarshal(rawAfter, &afterPayload)
	if len(afterPayload.Items) != 1 || !afterPayload.Items[0].AdmitPass || len(afterPayload.Items[0].AdmitMissing) != 0 {
		t.Fatalf("补录后 list_items 应显示 admitPass=true 且无缺项：%+v", afterPayload.Items)
	}

	// 额外验证 accept 别名与 data 数组形态同样可用。
	if _, err := s.Log.Append(t.Context(), "fee", store.FactItemCreated, "BA", store.ItemCreated{
		Item: store.Item{
			ID: "US-02", Title: "数组参数补录校验", PT: 2, St: "todo", Owner: "—", Kind: "Story",
			PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "idea", By: "BA",
		},
	}); err != nil {
		t.Fatal(err)
	}
	arrOut, err := s.toolUpdateItemInputs(t.Context(), RoleBA, `{
		"unitId": "fee",
		"itemId": "US-02",
		"accept": ["Given 已有账单 When 点击导出 Then 下载 CSV 文件"],
		"data": ["fee.bill.id", "fee.bill.amount"],
		"acceptBy": "BA 业务",
		"complyBy": "SA 系统"
	}`)
	if err != nil {
		t.Fatalf("toolUpdateItemInputs(array) failed: %v", err)
	}
	rawArr, _ := json.Marshal(arrOut.Payload)
	var arrPayload struct {
		AdmitPass bool `json:"admitPass"`
	}
	_ = json.Unmarshal(rawArr, &arrPayload)
	if !arrPayload.AdmitPass {
		t.Fatalf("数组参数补录后 admitPass 应为 true：%s", string(rawArr))
	}
}

func TestSuperAgentStoryDAGAnalyzeAndStartBatchL2Closure(t *testing.T) {
	var sawAnalyzeResult atomic.Bool
	model := newScriptedToolModel(t, func(step int32, req openAIWireReq) string {
		switch step {
		case 1:
			return `{"id":"dag1","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[
				{"id":"t1","type":"function","function":{"name":"analyze_story_dependencies","arguments":"{\"unit\":\"fee\"}"}}
			]}}]}`
		case 2:
			for _, msg := range req.Messages {
				if msg["role"] == "tool" {
					content := fmt.Sprint(msg["content"])
					if strings.Contains(content, `"readyIds":["US-14","US-15"]`) &&
						strings.Contains(content, `"softConflicts"`) &&
						strings.Contains(content, `"mergeMode":"auto"`) {
						sawAnalyzeResult.Store(true)
					}
				}
			}
			return `{"id":"dag2","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[
				{"id":"t2","type":"function","function":{"name":"start_story_batch","arguments":"{\"unit\":\"fee\",\"storyIds\":[\"US-14\",\"US-15\",\"US-16\"],\"maxParallel\":3,\"mergeMode\":\"auto\",\"reason\":\"无依赖项并行加速交付\"}"}}
			]}}]}`
		default:
			return `{"id":"dag3","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已完成依赖分析并提交批量并行启动 L2 确认卡，请批准后启动。"}}]}`
		}
	})

	s, _, _ := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "收费项目", false)
	if _, err := s.Log.AppendShared(t.Context(), unitsLog, store.FactUnitCreated, "seed", store.Unit{
		ID: "fee", Name: "收费计费", Proj: "p1", Kind: "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	for _, it := range []store.Item{
		{ID: "US-14", Title: "账单明细接口", PT: 3, St: "todo", Owner: "—", Kind: "Story", PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "idea", Data: []string{"fee.bill"}},
		{ID: "US-15", Title: "账单汇总统计", PT: 3, St: "todo", Owner: "—", Kind: "Story", PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "idea", Data: []string{"fee.bill"}},
		{ID: "US-16", Title: "账单对账核销", PT: 5, St: "todo", Owner: "—", Kind: "Story", PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "idea", DependsOn: []string{"US-14"}},
	} {
		if _, err := s.Log.Append(t.Context(), "fee", store.FactItemCreated, "BA", store.ItemCreated{Item: it}); err != nil {
			t.Fatal(err)
		}
	}

	var startedOrder []string
	s.ConfigureStoryDAGHooks(nil, func(_ context.Context, req StoryStartRequest) error {
		startedOrder = append(startedOrder, req.StoryID)
		return nil
	})
	startSessionPilot(t, s)

	res := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{}`, RolePA)
	requireSessionResponse(t, res, http.StatusCreated)
	var sess domain.Session
	_ = json.Unmarshal(res.Body.Bytes(), &sess)

	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"text":"请先分析 fee 单元的 Story 依赖关系，再提请批量并行启动"}`, RolePA), http.StatusAccepted)
	// created + bound + posted + started + evidence(analyze) + decision.requested + evidence(start_story_batch) + appended = 8
	sessionPilotWaitFacts(t, s.Log, sess.ID, 8)

	if !sawAnalyzeResult.Load() {
		t.Fatal("analyze_story_dependencies 未返回预期的 readyIds / softConflicts / mergeMode")
	}
	if len(startedOrder) != 0 {
		t.Fatalf("L2 确认卡批准前不得提前启动 Story，实际 startedOrder=%v", startedOrder)
	}

	// 读取挂起的 L2 决策确认卡。
	decRes := nativeSessionRequest(s, http.MethodGet, "/api/sessions/"+sess.ID+"/decisions", "", RoleDA)
	requireSessionResponse(t, decRes, http.StatusOK)
	var decList struct {
		Decisions []decisionView `json:"decisions"`
	}
	if err := json.Unmarshal(decRes.Body.Bytes(), &decList); err != nil {
		t.Fatal(err)
	}
	var batchDec decisionView
	for _, d := range decList.Decisions {
		if d.ActionKind == "start_story_batch" {
			batchDec = d
			break
		}
	}
	if batchDec.ID == "" {
		t.Fatalf("未生成 start_story_batch L2 决策确认卡：%s", decRes.Body.String())
	}

	// 批准 L2 确认卡：自动触发批量 DAG 调度并回传 batchId / startedIds / queuedIds。
	appRes := nativeSessionRequest(s, http.MethodPost,
		"/api/sessions/"+sess.ID+"/decisions/"+batchDec.ID+"/resolve",
		`{"decision":"approve","note":"批准按 DAG 并行启动"}`, RoleDA)
	requireSessionResponse(t, appRes, http.StatusOK)

	var resolved struct {
		ExecutionResult *decisionExecutionResult `json:"executionResult"`
	}
	if err := json.Unmarshal(appRes.Body.Bytes(), &resolved); err != nil || resolved.ExecutionResult == nil || !resolved.ExecutionResult.OK {
		t.Fatalf("批准 start_story_batch 执行失败：%s", appRes.Body.String())
	}
	batchID, _ := resolved.ExecutionResult.Data["batchId"].(string)
	if !strings.HasPrefix(batchID, "BATCH-") {
		t.Fatalf("executionResult.data 缺少合法 batchId：%v", resolved.ExecutionResult.Data)
	}
	rawStarted, _ := resolved.ExecutionResult.Data["startedIds"].([]any)
	rawQueued, _ := resolved.ExecutionResult.Data["queuedIds"].([]any)
	if len(rawStarted) != 2 || rawStarted[0] != "US-14" || rawStarted[1] != "US-15" {
		t.Fatalf("startedIds 不符：%v", rawStarted)
	}
	if len(rawQueued) != 1 || rawQueued[0] != "US-16" {
		t.Fatalf("queuedIds 不符：%v", rawQueued)
	}

	// 核对会话事件流中落盘的 decision_result 证据包含 batchId / startedIds / queuedIds。
	evRes := nativeSessionRequest(s, http.MethodGet, "/api/sessions/"+sess.ID+"/events", "", RoleDA)
	requireSessionResponse(t, evRes, http.StatusOK)
	var evPage struct {
		Events []sessionEventPageRow `json:"events"`
	}
	_ = json.Unmarshal(evRes.Body.Bytes(), &evPage)
	foundDecisionResult := false
	for _, ev := range evPage.Events {
		if ev.Type == "decision_result" && ev.ToolName == "start_story_batch" && ev.Status == "ok" {
			if strings.Contains(ev.Summary, batchID) &&
				strings.Contains(ev.Summary, "US-14") &&
				strings.Contains(ev.Summary, "US-15") &&
				strings.Contains(ev.Summary, "US-16") {
				foundDecisionResult = true
				break
			}
		}
	}
	if !foundDecisionResult {
		t.Fatalf("事件流缺少携带 batchId/startedIds/queuedIds 的 decision_result：%s", evRes.Body.String())
	}

	// 额外验证：环依赖单元调用 start_story_batch 直接返回错误，不生成无效确认卡。
	if _, err := s.Log.Append(t.Context(), "fee", store.FactItemCreated, "BA", store.ItemCreated{
		Item: store.Item{ID: "US-C1", Title: "环A", Kind: "Story", PBC: "fee", St: "todo", Run: "idea", DependsOn: []string{"US-C2"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactItemCreated, "BA", store.ItemCreated{
		Item: store.Item{ID: "US-C2", Title: "环B", Kind: "Story", PBC: "fee", St: "todo", Run: "idea", DependsOn: []string{"US-C1"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.toolProposeStartStoryBatch(t.Context(), domain.ProjectSessionRun{SessionID: sess.ID, ProjectID: "p1"}, RolePA,
		`{"unit":"fee","storyIds":["US-C1","US-C2"]}`); err == nil || !strings.Contains(err.Error(), "环依赖") {
		t.Fatalf("环依赖提案应直接拒绝，实际 err=%v", err)
	}
}
