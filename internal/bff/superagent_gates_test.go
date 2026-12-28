package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 四个「人的确认闸门」（Gitee #IL41ZO）的单测。
//
// 每个工具都钉三条：
//   - 正常路径：工具只产出 L2 卡（未批准前业务状态不变），批准后经既有 HTTP 入口真正落账；
//   - 越权：缺对应动作时连卡都挂不出来，账本里没有任何新事实；
//   - 前置不满足：返回可转述的具体原因（缺哪一版、哪一条没打 tag），不落任何事实。
//
// 另有两项串联：锁定输入后 generate_backlog 直接用同一份快照跑通；发布批准后真的产生批次。

// gateFixture 是一个带原生会话的项目夹具：会话绑定 p1，单元 fee 已登记。
func gateFixture(t *testing.T) (*Server, http.Handler, string) {
	t.Helper()
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string { return "" })
	s, _, _ := newNativeSessionHarness(t, model)
	seedUnitAndItem(t, s, "p1", "fee", "收费计费")
	startSessionPilot(t, s)
	res := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{"title":"闸门验收"}`, RolePA)
	requireSessionResponse(t, res, http.StatusCreated)
	var sess domain.Session
	if err := json.Unmarshal(res.Body.Bytes(), &sess); err != nil || sess.ID == "" || sess.Binding == nil {
		t.Fatalf("会话未绑定到项目：%v %+v", err, sess)
	}
	return s, s.Handler(), sess.ID
}

// resolveGate 走真实路由批准/驳回一张 L2 卡，返回执行结果。
func resolveGate(t *testing.T, s *Server, sessionID, decisionID string, role Role, approve bool) map[string]any {
	t.Helper()
	body := `{"decision":"reject","note":"先不批"}`
	if approve {
		body = `{"decision":"approve","note":"核对无误"}`
	}
	res := nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sessionID+"/decisions/"+decisionID+"/resolve", body, role)
	requireSessionResponse(t, res, http.StatusOK)
	var out map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// resolveGateWithOption 走真实路由批准一张带选项的卡，并把选中的 optionKey 一起送出去。
func resolveGateWithOption(t *testing.T, s *Server, sessionID, decisionID, optionKey string) map[string]any {
	t.Helper()
	body := `{"decision":"approve","note":"核对无误","optionKey":"` + optionKey + `"}`
	res := nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+sessionID+"/decisions/"+decisionID+"/resolve", body, RoleSA)
	requireSessionResponse(t, res, http.StatusOK)
	var out map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// gateDecisionID 从工具回执里取决策号；没有就失败（工具本该挂卡却回了一个普通结果）。
func gateDecisionID(t *testing.T, out superAgentToolOutcome) string {
	t.Helper()
	payload, ok := out.Payload.(map[string]any)
	if !ok {
		t.Fatalf("工具回执不是对象：%+v", out.Payload)
	}
	id, _ := payload["decisionId"].(string)
	if id == "" || payload["state"] != "waiting" {
		t.Fatalf("工具应挂起一张等待中的 L2 卡：%+v", payload)
	}
	return id
}

// sessionFactCount 数会话账本里的事实，用于核对「越权/前置失败不落卡」。
func sessionFactCount(t *testing.T, s *Server, sessionID string) int {
	t.Helper()
	return len(sessionPilotFacts(t, s.Log, sessionID))
}

// decisionRecordOf 重新重放会话账本，取一条决策的当前投影。
func decisionRecordOf(t *testing.T, s *Server, sessionID, decisionID string) *domain.DecisionRecord {
	t.Helper()
	view, err := s.loadAgentSession(t.Context(), sessionID)
	if err != nil {
		t.Fatal(err)
	}
	record := view.FindDecision(decisionID)
	if record == nil {
		t.Fatalf("会话里没有决策 %s", decisionID)
	}
	return record
}

func appendBRDDraft(t *testing.T, s *Server, proj, version, state, text string) {
	t.Helper()
	if _, err := s.sharedLog().Append(t.Context(), unitsLog, store.FactBRDSaved, "PA", map[string]any{
		"proj": proj, "v": version, "st": state, "text": text, "at": "12-18 10:00", "by": "PA",
	}); err != nil {
		t.Fatal(err)
	}
}

func appendArtifactVersion(t *testing.T, s *Server, unit string, ver domain.Version) {
	t.Helper()
	if _, err := s.Log.Append(t.Context(), unit, store.FactArtifactDrafted, "PA", ver); err != nil {
		t.Fatal(err)
	}
}

func brdConfirmed(t *testing.T, s *Server, proj string) *store.BRDVersion {
	t.Helper()
	brd, err := s.loadBRD(t.Context(), proj)
	if err != nil {
		t.Fatal(err)
	}
	return brd.Confirmed()
}

func unitView(t *testing.T, s *Server, unit string) *store.View {
	t.Helper()
	v, err := store.Project(unit, mustFacts(t, s, unit))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// ---------- confirm_brd ----------

func TestSuperAgentConfirmBRDApprovedLandsFact(t *testing.T) {
	s, _, sessID := gateFixture(t)
	appendBRDDraft(t, s, "p1", "v0.1", "draft", "# 需求\n点检执行。\n")
	req := domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1", Role: "PA"}

	out, err := s.toolConfirmBRD(t.Context(), req, `{"proj":"p1","version":"v0.1","reason":"与客户确认过范围"}`)
	if err != nil {
		t.Fatalf("确认 BRD 提案失败：%v", err)
	}
	decisionID := gateDecisionID(t, out)
	if out.NavTarget == nil || out.NavTarget.View != "brd" || out.NavTarget.ProjectID != "p1" {
		t.Fatalf("确认 BRD 应把用户领到项目 BRD 页：%+v", out.NavTarget)
	}
	// 未批准之前：账本里没有 brd.confirmed，BRD 仍未确认。
	if n := countFacts(t, s, unitsLog, store.FactBRDConfirmed); n != 0 {
		t.Fatalf("批准之前不得落确认事实：%d", n)
	}
	if brdConfirmed(t, s, "p1") != nil {
		t.Fatal("批准之前 BRD 不应变成已确认")
	}

	result := resolveGate(t, s, sessID, decisionID, RoleDA, true)
	exec, _ := result["executionResult"].(map[string]any)
	if exec == nil || exec["ok"] != true {
		t.Fatalf("批准后应真实执行：%+v", result)
	}
	if n := countFacts(t, s, unitsLog, store.FactBRDConfirmed); n != 1 {
		t.Fatalf("批准后应落一条 brd.confirmed：%d", n)
	}
	confirmed := brdConfirmed(t, s, "p1")
	if confirmed == nil || confirmed.V != "v0.1" {
		t.Fatalf("BRD v0.1 应成为当前确认版本：%+v", confirmed)
	}
}

func TestSuperAgentConfirmBRDRefusedWithoutActBrd(t *testing.T) {
	s, _, sessID := gateFixture(t)
	appendBRDDraft(t, s, "p1", "v0.1", "draft", "# 需求\n")

	beforeUnits := len(mustFacts(t, s, unitsLog))
	beforeSession := sessionFactCount(t, s, sessID)
	_, err := s.toolConfirmBRD(t.Context(), domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1"}, `{"proj":"p1","version":"v0.1"}`)
	if err == nil || !strings.Contains(err.Error(), "ActBrd") {
		t.Fatalf("没有 ActBrd 时应如实拒绝，实际 %v", err)
	}
	if len(mustFacts(t, s, unitsLog)) != beforeUnits || sessionFactCount(t, s, sessID) != beforeSession {
		t.Fatal("越权调用不得落任何事实（含决策卡）")
	}
}

func TestSuperAgentConfirmBRDRequiresNamedVersion(t *testing.T) {
	s, _, sessID := gateFixture(t)
	appendBRDDraft(t, s, "p1", "v0.1", "draft", "# 需求\n")
	appendBRDDraft(t, s, "p1", "v0.2", "draft", "# 需求 v0.2\n")
	req := domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1", Role: "PA"}

	before := sessionFactCount(t, s, sessID)
	if _, err := s.toolConfirmBRD(t.Context(), req, `{"proj":"p1"}`); err == nil ||
		!strings.Contains(err.Error(), "version") {
		t.Fatalf("不给版本应被拒并点名 version，实际 %v", err)
	}
	if _, err := s.toolConfirmBRD(t.Context(), req, `{"proj":"p1","version":"v0.1"}`); err == nil ||
		!strings.Contains(err.Error(), "最新") {
		t.Fatalf("不是最新草稿时应如实说明，实际 %v", err)
	}
	if _, err := s.toolConfirmBRD(t.Context(), req, `{"proj":"p1","version":"v9.9"}`); err == nil ||
		!strings.Contains(err.Error(), "不存在") {
		t.Fatalf("不存在的版本应被拒，实际 %v", err)
	}
	if sessionFactCount(t, s, sessID) != before {
		t.Fatal("被拒的提案不得挂卡")
	}
}

// ---------- accept_artifact ----------

func TestSuperAgentAcceptArtifactApprovedLandsFact(t *testing.T) {
	s, _, sessID := gateFixture(t)
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.PRD, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual, MD: "# PRD\n账单查询\n"})
	req := domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1", Role: "BA"}

	out, err := s.toolAcceptArtifact(t.Context(), req, `{"unitId":"fee","artifact":"PRD","version":"1.0.1"}`)
	if err != nil {
		t.Fatalf("接受 PRD 提案失败：%v", err)
	}
	decisionID := gateDecisionID(t, out)
	if out.NavTarget == nil || out.NavTarget.View != "plan" || out.NavTarget.UnitID != "fee" || out.NavTarget.Artifact != "prd" {
		t.Fatalf("接受制品应把用户领到方案页：%+v", out.NavTarget)
	}
	if n := countFacts(t, s, "fee", store.FactArtifactAccepted); n != 0 {
		t.Fatalf("批准之前不得落接受事实：%d", n)
	}
	if ver, ok := domain.LatestVersion(unitView(t, s, "fee").Versions, domain.PRD); !ok || ver.St != domain.StDraft {
		t.Fatalf("批准之前 PRD 应仍是草稿：%+v", ver)
	}

	result := resolveGate(t, s, sessID, decisionID, RoleBA, true)
	exec, _ := result["executionResult"].(map[string]any)
	if exec == nil || exec["ok"] != true {
		t.Fatalf("批准后应真实执行：%+v", result)
	}
	if n := countFacts(t, s, "fee", store.FactArtifactAccepted); n != 1 {
		t.Fatalf("批准后应落一条 artifact.accepted：%d", n)
	}
	ver, _ := domain.LatestVersion(unitView(t, s, "fee").Versions, domain.PRD)
	if ver.St != domain.StAccepted || ver.V != "1.0.1" {
		t.Fatalf("PRD 1.0.1 应成为当前接受版本：%+v", ver)
	}
}

// AI 草稿可以被接受为当前版，但来源仍是「AI 生成」：接受这件事不会把它变成人工口径。
func TestSuperAgentAcceptArtifactKeepsAISource(t *testing.T) {
	s, _, sessID := gateFixture(t)
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.PRD, V: "1.0.1", St: domain.StDraft, Source: domain.SourceAIDraft, MD: "# PRD\nAI 草稿\n"})
	req := domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1", Role: "PA"}

	out, err := s.toolAcceptArtifact(t.Context(), req, `{"unitId":"fee","artifact":"PRD","version":"1.0.1"}`)
	if err != nil {
		t.Fatalf("接受 AI 草稿提案失败：%v", err)
	}
	result := resolveGate(t, s, sessID, gateDecisionID(t, out), RolePA, true)
	exec, _ := result["executionResult"].(map[string]any)
	if exec == nil || exec["ok"] != true {
		t.Fatalf("批准后应真实执行：%+v", result)
	}
	ver, _ := domain.LatestVersion(unitView(t, s, "fee").Versions, domain.PRD)
	if ver.St != domain.StAccepted {
		t.Fatalf("AI 草稿应被接受为当前版：%+v", ver)
	}
	if ver.Source != domain.SourceAIDraft || domain.IsManualSource(ver.Source) {
		t.Fatalf("接受之后来源仍是 AI 生成，不得冒充人工口径：%+v", ver)
	}
	if !strings.Contains(ver.Note, "AI 生成") {
		t.Fatalf("接受说明应写明原本是 AI 草稿：%q", ver.Note)
	}
}

func TestSuperAgentAcceptArtifactRefusedWithoutAct(t *testing.T) {
	s, _, sessID := gateFixture(t)
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.PRD, V: "1.0.1", St: domain.StDraft, MD: "# PRD\n"})
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.AT, V: "1.0.1", St: domain.StDraft, MD: "# AT\n"})

	before := len(mustFacts(t, s, "fee"))
	beforeSession := sessionFactCount(t, s, sessID)
	for _, art := range []string{"PRD", "AT"} {
		_, err := s.toolAcceptArtifact(t.Context(), domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1"},
			`{"unitId":"fee","artifact":"`+art+`","version":"1.0.1"}`)
		if err == nil || !strings.Contains(err.Error(), "权限") {
			t.Fatalf("%s 越权时应如实拒绝，实际 %v", art, err)
		}
	}
	if len(mustFacts(t, s, "fee")) != before || sessionFactCount(t, s, sessID) != beforeSession {
		t.Fatal("越权调用不得落任何事实（含决策卡）")
	}
}

func TestSuperAgentAcceptArtifactBlockedByUpstream(t *testing.T) {
	s, _, sessID := gateFixture(t)
	// PRD 还是草稿：接受 AT 应被拒并点名缺已接受的 PRD（两段式 AD 不再要求先有已接受的 AD）。
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.PRD, V: "1.0.1", St: domain.StDraft, MD: "# PRD\n"})
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.AD, V: "1.0.1", St: domain.StDraft, MD: "# AD\n"})
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.AT, V: "1.0.1", St: domain.StDraft, MD: validATDraftMD})
	req := domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1", Role: "BA"}

	before := len(mustFacts(t, s, "fee"))
	beforeSession := sessionFactCount(t, s, sessID)
	_, err := s.toolAcceptArtifact(t.Context(), req, `{"unitId":"fee","artifact":"AT","version":"1.0.1"}`)
	if err == nil || !strings.Contains(err.Error(), "PRD") || strings.Contains(err.Error(), "已接受的 AD") {
		t.Fatalf("PRD 未接受时应点名缺 PRD 且不再要求 AD，实际 %v", err)
	}
	// 缺版本、版本已被取代、没有正文：各自说清原因。
	if _, err := s.toolAcceptArtifact(t.Context(), req, `{"unitId":"fee","artifact":"PRD"}`); err == nil ||
		!strings.Contains(err.Error(), "version") {
		t.Fatalf("不给版本应被拒并点名 version，实际 %v", err)
	}
	if _, err := s.toolAcceptArtifact(t.Context(), req, `{"unitId":"fee","artifact":"PRD","version":"9.9"}`); err == nil ||
		!strings.Contains(err.Error(), "没有版本") {
		t.Fatalf("不存在的版本应被拒，实际 %v", err)
	}
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.PRD, V: "1.0.2", St: domain.StDraft, MD: "# PRD v2\n"})
	if _, err := s.toolAcceptArtifact(t.Context(), req, `{"unitId":"fee","artifact":"PRD","version":"1.0.1"}`); err == nil ||
		!strings.Contains(err.Error(), "取代") {
		t.Fatalf("被新版本取代的草稿应被拒并点名当前最新版，实际 %v", err)
	}
	if len(mustFacts(t, s, "fee")) != before+1 || sessionFactCount(t, s, sessID) != beforeSession {
		t.Fatalf("被拒的提案不得挂卡或落账（账本只应有测试自己追加的一条新版本）")
	}
}

// ---------- lock_backlog_inputs ----------

func TestSuperAgentLockBacklogInputsApprovedLandsSnapshot(t *testing.T) {
	s, _, sessID := gateFixture(t)
	// 五类输入备齐（BRD 已确认 + 四类制品草稿）。
	backlogBRD(t, s.Log, "", "v0.1", "accepted", "# 项目需求\n")
	for _, kind := range []domain.Artifact{domain.PRD, domain.AD, domain.AT, domain.Proto} {
		backlogDraft(t, s.Log, "fee", kind, "1.0.1", "draft", "# "+string(kind)+"\n")
	}
	handler := s.Handler()

	pre := backlogPreflight(t, handler, "/api/projects/p1/units/fee/backlog-inputs")
	req := domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1", Role: "PA"}
	out, err := s.toolLockBacklogInputs(t.Context(), req, `{"unitId":"fee","token":"`+pre.Token+`"}`)
	if err != nil {
		t.Fatalf("锁定输入提案失败：%v", err)
	}
	decisionID := gateDecisionID(t, out)
	if out.NavTarget == nil || out.NavTarget.View != "build" || out.NavTarget.UnitID != "fee" {
		t.Fatalf("锁定输入应把用户领到 Backlog 页：%+v", out.NavTarget)
	}
	if n := countFacts(t, s, "fee", store.FactBacklogInputsLocked); n != 0 {
		t.Fatalf("批准之前不得锁定：%d", n)
	}

	result := resolveGate(t, s, sessID, decisionID, RolePA, true)
	exec, _ := result["executionResult"].(map[string]any)
	if exec == nil || exec["ok"] != true {
		t.Fatalf("批准后应真实执行：%+v", result)
	}
	if n := countFacts(t, s, "fee", store.FactBacklogInputsLocked); n != 1 {
		t.Fatalf("批准后应落一条 backlog.inputs.locked：%d", n)
	}
	snapshotSeq, _ := exec["data"].(map[string]any)["snapshotSeq"].(float64)
	if snapshotSeq <= 0 {
		t.Fatalf("回执应带 snapshotSeq：%+v", exec["data"])
	}

	// 串联：锁完之后 generate_backlog 直接用同一份快照发起生成。
	s.StartBacklog = func(context.Context, string, wf.BacklogGenerationInput) error { return nil }
	gen, err := s.toolGenerateBacklog(t.Context(), req, `{"unitId":"fee"}`)
	if err != nil {
		t.Fatalf("锁定之后应能直接发起生成：%v", err)
	}
	if payload := gen.Payload.(map[string]any); payload["snapshotSeq"] != int(snapshotSeq) {
		t.Fatalf("生成应使用刚锁定的快照：%+v", payload)
	}
	if n := countFacts(t, s, "fee", store.FactBacklogGenerationRequested); n != 1 {
		t.Fatalf("应落一条生成预约事实：%d", n)
	}
}

func TestSuperAgentLockBacklogInputsRefusedWithoutAct(t *testing.T) {
	s, _, sessID := gateFixture(t)
	backlogReadyDrafts(t, s.Log)

	before := len(mustFacts(t, s, "fee"))
	beforeSession := sessionFactCount(t, s, sessID)
	_, err := s.toolLockBacklogInputs(t.Context(), domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1"}, `{"unitId":"fee"}`)
	if err == nil || !strings.Contains(err.Error(), "ActBacklogLock") {
		t.Fatalf("没有 ActBacklogLock 时应如实拒绝，实际 %v", err)
	}
	if len(mustFacts(t, s, "fee")) != before || sessionFactCount(t, s, sessID) != beforeSession {
		t.Fatal("越权调用不得落任何事实（含决策卡）")
	}
}

func TestSuperAgentLockBacklogInputsBlockedByInputs(t *testing.T) {
	s, _, sessID := gateFixture(t)
	req := domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1", Role: "PA"}

	before := len(mustFacts(t, s, "fee"))
	beforeSession := sessionFactCount(t, s, sessID)
	_, err := s.toolLockBacklogInputs(t.Context(), req, `{"unitId":"fee"}`)
	if err == nil || !strings.Contains(err.Error(), "brd") {
		t.Fatalf("输入不齐时应点名缺哪一类，实际 %v", err)
	}
	// 输入齐了但 token 与当前不一致：不得拿旧凭据去锁。
	backlogReadyDrafts(t, s.Log)
	if _, err := s.toolLockBacklogInputs(t.Context(), req, `{"unitId":"fee","token":"sha256:`+strings.Repeat("0", 64)+`"}`); err == nil ||
		!strings.Contains(err.Error(), "变化") {
		t.Fatalf("token 不一致时应被拒并说明输入已变化，实际 %v", err)
	}
	if n := countFacts(t, s, "fee", store.FactBacklogInputsLocked); n != 0 {
		t.Fatalf("被拒的提案不得锁定：%d", n)
	}
	if sessionFactCount(t, s, sessID) != beforeSession || len(mustFacts(t, s, "fee")) != before+4 {
		t.Fatal("被拒的提案不得挂卡（账本只应多出测试自己追加的四类输入）")
	}
}

// ---------- propose_release ----------

// gateReleaseServer 装一台带执行侧的服务：批次真的会起本机进程。
func gateReleaseServer(t *testing.T, s *Server, ids ...string) (*artifacts.Store, *pipeline.Pipeline) {
	t.Helper()
	art := artifacts.New(t.TempDir())
	for _, id := range ids {
		seedDeployableUnit(t, s.Log, art, id, false)
	}
	pipe, err := pipeline.New(s.Log, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = art
	s.Pipe = pipe
	t.Cleanup(pipe.StopAll)
	return art, pipe
}

func TestSuperAgentProposeReleaseApprovedCreatesBatch(t *testing.T) {
	s, _, sessID := gateFixture(t)
	gateReleaseServer(t, s, "rel1")
	req := domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1", Role: "SA"}

	// 环境不再是工具参数（Gitee #IL41ZX）：工具只把四个环境摆成卡片选项。
	out, err := s.toolProposeRelease(t.Context(), req, `{"proj":"p1","units":["rel1"],"mode":"full"}`)
	if err != nil {
		t.Fatalf("发布提案失败：%v", err)
	}
	decisionID := gateDecisionID(t, out)
	if out.NavTarget == nil || out.NavTarget.View != "orch" || out.NavTarget.ProjectID != "p1" {
		t.Fatalf("发布提案应把用户领到发布编排页：%+v", out.NavTarget)
	}
	payload, _ := out.Payload.(map[string]any)
	options, _ := payload["options"].([]domain.DecisionOption)
	if len(options) != len(ReleaseEnvs) {
		t.Fatalf("发布卡应摆出 %d 个环境选项：%+v", len(ReleaseEnvs), payload)
	}
	if n := countFacts(t, s, releasesLog, store.FactReleaseBatch); n != 0 {
		t.Fatalf("批准之前不得产生批次：%d", n)
	}

	result := resolveGateWithOption(t, s, sessID, decisionID, "uat")
	exec, _ := result["executionResult"].(map[string]any)
	if exec == nil || exec["ok"] != true {
		t.Fatalf("批准后应真实执行：%+v", result)
	}
	if n := countFacts(t, s, releasesLog, store.FactReleaseBatch); n != 1 {
		t.Fatalf("批准后应产生一个批次：%d", n)
	}
	data, _ := exec["data"].(map[string]any)
	batchID, _ := data["id"].(string)
	if batchID == "" {
		t.Fatalf("回执应带批次号：%+v", data)
	}
	// 与发布编排页同一个投影：批次里锁着 rel1 的 tag 与 digest，环境是人在卡上选的那个。
	rv, err := s.loadReleases(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rv.Batches) != 1 || rv.Batches[0].ID != batchID || rv.Batches[0].Env != "UAT" ||
		len(rv.Batches[0].Units) != 1 || rv.Batches[0].Units[0].Tag != "v1.0.0" {
		t.Fatalf("批次投影与编排页不一致：%+v", rv.Batches)
	}
	// 结论里要留下「选了哪一项」：账本事后要能回答发的是哪个环境，不用去猜正文。
	record := decisionRecordOf(t, s, sessID, decisionID)
	if record.OptionKey != "uat" || record.Resolution != domain.DecisionApproved {
		t.Fatalf("结论应记下选中的环境：%+v", record)
	}
}

// TestSuperAgentProposeReleaseRejectsEnvArg 钉住「环境不由工具决定」：
// 传了 env 就明确拒绝并说明该由人选，而不是悄悄忽略或替人选。
func TestSuperAgentProposeReleaseRejectsEnvArg(t *testing.T) {
	s, _, sessID := gateFixture(t)
	gateReleaseServer(t, s, "rel1")
	beforeSession := sessionFactCount(t, s, sessID)
	_, err := s.toolProposeRelease(t.Context(), domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1", Role: "SA"},
		`{"proj":"p1","env":"UAT","units":["rel1"]}`)
	if err == nil || !strings.Contains(err.Error(), "不要传 env") {
		t.Fatalf("传 env 时应被拒并说明环境由人选，实际 %v", err)
	}
	if sessionFactCount(t, s, sessID) != beforeSession {
		t.Fatal("被拒的提案不得挂卡")
	}
}

// TestSuperAgentProposeReleaseOptionsPickBranch 钉住「选项决定走哪个分支」：
// 同一批单元、同一张卡结构，选哪一项就落哪个环境的批次。
// 这一条是「optionKey 真的进了执行分支」的证据，不只是「记了一个字段」。
//
// 只取 SIT / UAT：预发与生产在发布入口还要 Git 评审证据，那是发布闸门本身的事，
// 本用例要验的是「选项 → 环境」这一段。
func TestSuperAgentProposeReleaseOptionsPickBranch(t *testing.T) {
	for _, tt := range []struct {
		option string
		env    string
	}{
		{"sit", "SIT"},
		{"uat", "UAT"},
	} {
		t.Run(tt.option, func(t *testing.T) {
			s, _, sessID := gateFixture(t)
			gateReleaseServer(t, s, "rel1")
			req := domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1", Role: "SA"}
			out, err := s.toolProposeRelease(t.Context(), req, `{"proj":"p1","units":["rel1"],"mode":"full"}`)
			if err != nil {
				t.Fatalf("发布提案失败：%v", err)
			}
			decisionID := gateDecisionID(t, out)
			result := resolveGateWithOption(t, s, sessID, decisionID, tt.option)
			exec, _ := result["executionResult"].(map[string]any)
			if exec == nil || exec["ok"] != true {
				t.Fatalf("批准后应真实执行：%+v", result)
			}
			rv, err := s.loadReleases(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(rv.Batches) != 1 || rv.Batches[0].Env != tt.env {
				t.Fatalf("选 %s 应落一个 %s 批次：%+v", tt.option, tt.env, rv.Batches)
			}
		})
	}
}

// TestSuperAgentProposeReleaseOptionsUnknownKeyRejected 核对「卡上没有的选项一律拒绝」：
// 直接调 store 写一条带陌生 key 的结论会被拒，账本里不会多出 decision.resolved，
// 也不会有任何批次。
func TestSuperAgentProposeReleaseOptionsUnknownKeyRejected(t *testing.T) {
	s, _, sessID := gateFixture(t)
	gateReleaseServer(t, s, "rel1")
	out, err := s.toolProposeRelease(t.Context(), domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1", Role: "SA"},
		`{"proj":"p1","units":["rel1"],"mode":"full"}`)
	if err != nil {
		t.Fatal(err)
	}
	decisionID := gateDecisionID(t, out)
	before := sessionFactCount(t, s, sessID)
	if _, err := s.Log.ResolveDecision(t.Context(), sessID, decisionID, domain.DecisionApproved, "SA", "选了火星", "mars"); err == nil {
		t.Fatal("卡上没有的选项应被拒绝")
	}
	if sessionFactCount(t, s, sessID) != before {
		t.Fatal("被拒的拍板不得落任何事实")
	}
	if n := countFacts(t, s, releasesLog, store.FactReleaseBatch); n != 0 {
		t.Fatalf("被拒的拍板不得产生批次：%d", n)
	}
}

// TestSuperAgentProposeReleaseProdOptionMapsToProduction 核对「选 prod 就走生产」：
// 生产比 SIT/UAT 多一道 Git 评审闸门，夹具没有评审证据，所以这里期望的执行结果是
// 「被生产闸门挡下」——错误里点名的环境必须是「生产」，说明 optionKey 确实映射到了发布入口。
func TestSuperAgentProposeReleaseProdOptionMapsToProduction(t *testing.T) {
	s, _, sessID := gateFixture(t)
	gateReleaseServer(t, s, "rel1")
	out, err := s.toolProposeRelease(t.Context(), domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1", Role: "SA"},
		`{"proj":"p1","units":["rel1"],"mode":"full"}`)
	if err != nil {
		t.Fatal(err)
	}
	decisionID := gateDecisionID(t, out)
	result := resolveGateWithOption(t, s, sessID, decisionID, "prod")
	exec, _ := result["executionResult"].(map[string]any)
	summary, _ := exec["summary"].(string)
	if exec == nil || !strings.Contains(summary, "生产") {
		t.Fatalf("选 prod 应把环境映射成「生产」再走发布入口：%+v", result)
	}
	if n := countFacts(t, s, releasesLog, store.FactReleaseBatch); n != 0 {
		t.Fatalf("被闸门挡下不应产生批次：%d", n)
	}
}

func TestSuperAgentProposeReleaseRefusedWithoutActTag(t *testing.T) {
	s, _, sessID := gateFixture(t)
	gateReleaseServer(t, s, "rel1")

	before := len(mustFacts(t, s, releasesLog))
	beforeSession := sessionFactCount(t, s, sessID)
	_, err := s.toolProposeRelease(t.Context(), domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1"},
		`{"proj":"p1","units":["rel1"]}`)
	if err == nil || !strings.Contains(err.Error(), "ActTag") {
		t.Fatalf("没有 ActTag 时应如实拒绝，实际 %v", err)
	}
	if len(mustFacts(t, s, releasesLog)) != before || sessionFactCount(t, s, sessID) != beforeSession {
		t.Fatal("越权调用不得落任何事实（含决策卡与批次）")
	}
}

func TestSuperAgentProposeReleaseBlockedByPreconditions(t *testing.T) {
	s, _, sessID := gateFixture(t)
	gateReleaseServer(t, s, "rel1")
	// 再登记一个没打 tag 的单元：它不能进批次。
	if _, err := s.Log.Append(t.Context(), "rel2", store.FactCommitCreated, "i3-pipeline", domain.Commit{No: "1.0.1"}); err != nil {
		t.Fatal(err)
	}
	registerUnitInProject(t, s.Log, "rel2", "pbc", "p1")
	req := domain.ProjectSessionRun{SessionID: sessID, ProjectID: "p1", Role: "SA"}

	beforeSession := sessionFactCount(t, s, sessID)
	if _, err := s.toolProposeRelease(t.Context(), req, `{"proj":"p1","units":["rel2"]}`); err == nil ||
		!strings.Contains(err.Error(), "tag") {
		t.Fatalf("没打 tag 的单元应被拒并点名 tag，实际 %v", err)
	}
	if _, err := s.toolProposeRelease(t.Context(), req, `{"proj":"p1","units":[]}`); err == nil ||
		!strings.Contains(err.Error(), "units") {
		t.Fatalf("空单元清单应被拒，实际 %v", err)
	}
	if _, err := s.toolProposeRelease(t.Context(), req, `{"proj":"p1","units":["rel1"],"mode":"gray","canary":{"batches":[{"units":["rel1"]}]}}`); err == nil ||
		!strings.Contains(err.Error(), "两批") {
		t.Fatalf("单批灰度应被拒并说明至少要两批，实际 %v", err)
	}
	if sessionFactCount(t, s, sessID) != beforeSession {
		t.Fatal("被拒的提案不得挂卡")
	}
	if n := countFacts(t, s, releasesLog, store.FactReleaseBatch); n != 0 {
		t.Fatalf("被拒的提案不得产生批次：%d", n)
	}
}
