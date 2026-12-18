package bff

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本组用例核对 Gitee #IL4912：流水线终态（item.verified / item.blocked）落链之后，
// 绑定了该单元所属项目的会话会被唤醒——账本上多一条 queued 系统消息，队列能领走跑完一轮。
//
// 接线点用的是既有的 item.changed 订阅（/api/events/item.changed），所以这里直接打
// 这个 HTTP 入口，不另造一条路径。判据只看账本事实与投影字段（Kind / SourceID / speaker），
// 不按正文措辞断言最终状态。

// itemRunWakeFixture 造一份「真会话 + 真单元 + 真终态事实」的环境。
type itemRunWakeFixture struct {
	server  *Server
	session domain.Session
	unitID  string
	itemID  string
}

func newItemRunWakeFixture(t *testing.T, model *agentexec.ChatModel) itemRunWakeFixture {
	t.Helper()
	s, _, _ := newNativeSessionHarness(t, model)
	appendTestProject(t, s, "p1", "终态播报项目", false)
	if _, err := s.Log.AppendShared(t.Context(), unitsLog, store.FactUnitCreated, "seed", store.Unit{
		ID: "fee", Name: "费用报销", Proj: "p1", Kind: "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactItemCreated, "BA", store.ItemCreated{Item: store.Item{
		ID: "US-01", Title: "报销单提交", PT: 3, St: "todo", Owner: "—", Kind: "Story",
		PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "running", By: "BA",
	}}); err != nil {
		t.Fatal(err)
	}
	res := nativeSessionRequest(s, http.MethodPost, "/api/projects/p1/goals", `{"title":"终态播报"}`, RoleBA)
	requireSessionResponse(t, res, http.StatusCreated)
	var session domain.Session
	if err := json.Unmarshal(res.Body.Bytes(), &session); err != nil || session.Binding == nil || session.Binding.ProjectID != "p1" {
		t.Fatalf("会话创建失败：%s %v", res.Body.String(), err)
	}
	// 兜底会话的 LastActor：播报的续跑角色取「最近一位真人发言」，先由人发一句。
	// 这一轮不启动队列，消息停在 queued，投影已经记下 LastActor=BA。
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+session.ID+"/messages",
		`{"text":"开始做 US-01 的交付"}`, RoleBA), http.StatusAccepted)
	return itemRunWakeFixture{server: s, session: session, unitID: "fee", itemID: "US-01"}
}

// postItemChanged 走既有的 /api/events/item.changed 入口投一条终态事件，与 Dapr 投递同一条路径。
func (f itemRunWakeFixture) postItemChanged(t *testing.T, data map[string]any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"id": "evt-1", "source": "i3-composer", "type": "com.dapr.event.sent", "data": data,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/events/item.changed", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	cookie := httptest.NewRecorder()
	f.server.Sess.Issue(cookie, RoleBA)
	r.AddCookie(cookie.Result().Cookies()[0])
	out := httptest.NewRecorder()
	f.server.Handler().ServeHTTP(out, r)
	var decoded map[string]any
	_ = json.Unmarshal(out.Body.Bytes(), &decoded)
	return out, decoded
}

func (f itemRunWakeFixture) verified(t *testing.T) {
	t.Helper()
	if _, err := f.server.Log.Append(t.Context(), f.unitID, store.FactItemVerified, "i3-pipeline", map[string]string{
		"id": f.itemID, "version": "1.0.1",
	}); err != nil {
		t.Fatal(err)
	}
}

func (f itemRunWakeFixture) view(t *testing.T) store.SessionView {
	t.Helper()
	view, err := f.server.loadAgentSession(t.Context(), f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

// TestItemRunVerifiedWakesBoundSession 覆盖验收第 1 条：verified 落链 → 绑定的会话出现
// 系统消息、队列领走并跑完一轮；正文说清「跑完了、结果如何、下一步做什么」。
func TestItemRunVerifiedWakesBoundSession(t *testing.T) {
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string {
		return `{"id":"r1","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已读到流水线终态，接着记录验收。"}}]}`
	})
	f := newItemRunWakeFixture(t, model)
	f.verified(t)

	resp, out := f.postItemChanged(t, map[string]any{"pbc": f.unitID, "item": f.itemID, "kind": "verified", "commit": "1.0.1"})
	if resp.Code != http.StatusOK {
		t.Fatalf("终态事件应 200，实际 %d %v", resp.Code, out)
	}

	// 1. 账本上多一条 queued 系统消息，来源与人的消息分得开。
	view := f.view(t)
	cue := lastItemRunCue(view)
	if cue == nil || cue.State != "queued" || cue.Actor != store.SessionSystemActor {
		t.Fatalf("绑定的会话应出现一条 queued 的流水线终态播报：%+v", cue)
	}
	if cue.Kind != store.SessionSystemItemRunVerified || cue.ItemID != f.itemID || cue.SourceID == "" ||
		cue.DecisionID != "" || cue.TurnRole != "BA" {
		t.Fatalf("播报字段不符：%+v", cue)
	}
	// 事件流里 speaker=system：页面走弱化样式，不显示成「你」说的。
	var sawSystem bool
	for _, event := range view.Events {
		if event.MessageID == cue.ID && event.Kind == "text" && event.Speaker == "system" && event.State == "queued" {
			sawSystem = true
		}
	}
	if !sawSystem {
		t.Fatalf("事件流里的播报应记为 text/system：%+v", view.Events)
	}

	// 2. 队列领走它并跑完一轮。
	startSessionPilot(t, f.server)
	waitSessionMessageState(t, f.server, f.session.ID, cue.ID, "completed")

	// 3. 正文说清结果与下一步。
	text, err := f.server.sessionMessageText(cue.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "流水线已跑完") || !strings.Contains(text, "等打 tag") || !strings.Contains(text, "记录验收") {
		t.Fatalf("播报正文没说清结果与下一步：%s", text)
	}
}

// TestItemRunBlockedWakesWithRawReason 覆盖验收第 2 条：失败事实 → 系统消息带失败原因原文。
func TestItemRunBlockedWakesWithRawReason(t *testing.T) {
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string {
		return `{"id":"r1","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已解释失败原因。"}}]}`
	})
	f := newItemRunWakeFixture(t, model)
	s := f.server
	reason := "测试未通过：TestReimburse 断言金额不一致"
	if _, err := s.Log.Append(t.Context(), f.unitID, store.FactItemBlocked, "i3-pipeline", map[string]string{
		"id": f.itemID, "reason": reason, "by": "i3-pipeline",
	}); err != nil {
		t.Fatal(err)
	}
	resp, out := f.postItemChanged(t, map[string]any{"pbc": f.unitID, "item": f.itemID, "kind": "blocked", "reason": reason})
	if resp.Code != http.StatusOK {
		t.Fatalf("失败事件应 200，实际 %d %v", resp.Code, out)
	}
	cue := lastItemRunCue(f.view(t))
	if cue == nil || cue.Kind != store.SessionSystemItemRunBlocked || cue.State != "queued" {
		t.Fatalf("失败也应有播报：%+v", cue)
	}
	text, err := s.sessionMessageText(cue.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, reason) {
		t.Fatalf("失败播报应带原因原文：%s", text)
	}
}

// TestItemRunWakeIsIdempotent 覆盖验收第 3 条：同一 item.verified 重复落链（Workflow 重放 → 事件重投）
// 只播报一次。
func TestItemRunWakeIsIdempotent(t *testing.T) {
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string {
		return `{"id":"r1","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已读。"}}]}`
	})
	f := newItemRunWakeFixture(t, model)
	f.verified(t)
	data := map[string]any{"pbc": f.unitID, "item": f.itemID, "kind": "verified"}
	for range 3 {
		if resp, out := f.postItemChanged(t, data); resp.Code != http.StatusOK {
			t.Fatalf("重投应 200，实际 %d %v", resp.Code, out)
		}
	}
	if got := countItemRunCues(f.view(t)); got != 1 {
		t.Fatalf("同一条终态事实应只播报一次，实际 %d 条", got)
	}
	if resp, out := f.postItemChanged(t, data); resp.Code != http.StatusOK {
		t.Fatalf("重复投递不该让 sidecar 一直重投，实际 %d %v", resp.Code, out)
	}
}

// TestItemRunWakeSkipsUnboundSession 覆盖验收第 4 条：没有绑定项目的自由会话不被唤醒。
func TestItemRunWakeSkipsUnboundSession(t *testing.T) {
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string {
		return `{"id":"r1","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已读。"}}]}`
	})
	f := newItemRunWakeFixture(t, model)
	s := f.server
	free := nativeSessionRequest(s, http.MethodPost, "/api/sessions", `{"title":"自由会话"}`, RoleBA)
	requireSessionResponse(t, free, http.StatusCreated)
	var freeSession domain.Session
	if err := json.Unmarshal(free.Body.Bytes(), &freeSession); err != nil || freeSession.Binding != nil {
		t.Fatalf("自由会话创建失败：%s", free.Body.String())
	}
	requireSessionResponse(t, nativeSessionRequest(s, http.MethodPost, "/api/sessions/"+freeSession.ID+"/messages",
		`{"text":"随便聊聊"}`, RoleBA), http.StatusAccepted)

	f.verified(t)
	if resp, out := f.postItemChanged(t, map[string]any{"pbc": f.unitID, "item": f.itemID, "kind": "verified"}); resp.Code != http.StatusOK {
		t.Fatalf("终态事件应 200，实际 %d %v", resp.Code, out)
	}
	freeView, err := s.loadAgentSession(t.Context(), freeSession.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := countItemRunCues(freeView); got != 0 {
		t.Fatalf("没有绑定项目的会话不该被唤醒，实际 %d 条播报", got)
	}
	if got := countItemRunCues(f.view(t)); got != 1 {
		t.Fatalf("绑定了项目的会话应当被唤醒，实际 %d 条播报", got)
	}
}

// TestItemRunWakeStopsRepeatingWithinOneTurn 覆盖验收第 5 条：续跑轮里若又跑完工作项，
// 播报有明确上界（同一条工作项在没有任何人的输入时最多播报 store.MaxItemRunWakesPerItem 次）。
func TestItemRunWakeStopsRepeatingWithinOneTurn(t *testing.T) {
	model := newScriptedToolModel(t, func(int32, openAIWireReq) string {
		return `{"id":"r1","model":"deepseek-v4.1-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已读。"}}]}`
	})
	f := newItemRunWakeFixture(t, model)
	s := f.server
	// 模拟「续跑轮里又跑完一次」：每一轮都落一条新的 item.blocked，事件逐条投递。
	for i := 0; i < store.MaxItemRunWakesPerItem+3; i++ {
		if _, err := s.Log.Append(t.Context(), f.unitID, store.FactItemBlocked, "i3-pipeline", map[string]string{
			"id": f.itemID, "reason": "第 " + string(rune('A'+i)) + " 次失败", "by": "i3-pipeline",
		}); err != nil {
			t.Fatal(err)
		}
		if resp, out := f.postItemChanged(t, map[string]any{"pbc": f.unitID, "item": f.itemID, "kind": "blocked"}); resp.Code != http.StatusOK {
			t.Fatalf("第 %d 条失败事件应 200，实际 %d %v", i+1, resp.Code, out)
		}
	}
	if got := countItemRunCues(f.view(t)); got != store.MaxItemRunWakesPerItem {
		t.Fatalf("连续播报应停在上界 %d 条，实际 %d 条", store.MaxItemRunWakesPerItem, got)
	}
}

// lastItemRunCue 取账本里最后一条流水线终态播报。
func lastItemRunCue(view store.SessionView) *store.SessionMessageRecord {
	var last *store.SessionMessageRecord
	for i := range view.Messages {
		message := &view.Messages[i]
		if message.IsSystem() && isItemRunKind(message.Kind) {
			last = message
		}
	}
	return last
}

func countItemRunCues(view store.SessionView) int {
	count := 0
	for _, message := range view.Messages {
		if message.IsSystem() && isItemRunKind(message.Kind) {
			count++
		}
	}
	return count
}

func isItemRunKind(kind string) bool {
	return kind == store.SessionSystemItemRunVerified || kind == store.SessionSystemItemRunBlocked
}
