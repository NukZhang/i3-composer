package bff

import (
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

	if sawToolCount.Load() != 15 {
		t.Fatalf("应向模型暴露 15 项业务工具，实际 %d", sawToolCount.Load())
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
