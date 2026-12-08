package bff

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestAgentInvokePublishedRollout(t *testing.T) {
	const key = "isolated-test-service-credential"
	t.Setenv("I3_AGENT_INVOKE_TOKEN_SHA256", fmt.Sprintf("%x", sha256.Sum256([]byte(key))))
	h := newHarness(t)
	const agentID = "invoke-agent"
	root := "/api/agents/" + agentID
	flow := func(owner string) *domain.Flow {
		return &domain.Flow{
			Nodes: []domain.FlowNode{
				{ID: "start", N: "接收会话", T: domain.NodeStart},
				{ID: "review", N: "分派", T: domain.NodeHITL, Cfg: map[string]any{"who": owner, "timeout": "1 小时"}},
				{ID: "done", N: "结束", T: domain.NodeEnd},
			},
			Edges: [][3]string{{"start", "review", ""}, {"review", "done", ""}},
		}
	}
	a := domain.Agent{ID: agentID, Ver: "1.0.0", Prompt: "访客质检",
		Tools: []string{"session.read"}, Stages: make([]string, 5),
		Eval: [2]int{20, 20}, Flow: flow("旧版")}
	a.EnsureDigest()
	a.BuiltDigest = a.Digest
	if _, err := h.st.Append(t.Context(), "agents", store.FactAgentDefined, "seed", a); err != nil {
		t.Fatal(err)
	}
	control := func(action string, role Role, body any, status int) map[string]any {
		t.Helper()
		response, result := h.do(t, http.MethodPost, root+action, body, role)
		if response.StatusCode != status {
			t.Fatalf("%s 返回 %d，预期 %d：%v", action, response.StatusCode, status, result)
		}
		return result
	}
	invoke := func(token, session string) (int, map[string]any) {
		t.Helper()
		requestBody, _ := json.Marshal(map[string]any{"sessionId": session, "input": map[string]any{"customerText": "访客测试"}})
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, h.srv.URL+root+"/invoke", bytes.NewReader(requestBody))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response, err := h.srv.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var body map[string]any
		if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
			t.Fatalf("invoke 返回 %d：%v", response.StatusCode, err)
		}
		return response.StatusCode, body
	}
	assertRoute := func(session string, status int, route, owner string) map[string]any {
		t.Helper()
		gotStatus, body := invoke(key, session)
		if gotStatus != status || body["route"] != route || body["decisionSeq"] == nil {
			t.Fatalf("会话 %q 返回 %d %+v，预期 %d %s", session, gotStatus, body, status, route)
		}
		if owner != "" {
			output, _ := body["output"].(map[string]any)
			if output["who"] != owner {
				t.Fatalf("会话 %q 实际执行 %v，预期 %s", session, output, owner)
			}
		} else if body["output"] != nil {
			t.Fatalf("会话 %q 未被路由却返回执行结果：%v", session, body)
		}
		return body
	}
	if status, out := invoke("", "会话-1"); status != http.StatusForbidden {
		t.Fatalf("无服务凭据返回 %d %v", status, out)
	}
	first := control("/publish", RoleSA, nil, http.StatusAccepted)
	var low, mid, high string
	for i := 0; i < 40 && (low == "" || mid == "" || high == ""); i++ {
		session := fmt.Sprintf("会话-%02d", i)
		status, body := invoke(key, session)
		bucket, ok := body["bucket"].(float64)
		if !ok {
			t.Fatalf("首发分流返回 %d %v", status, body)
		}
		switch {
		case bucket < 10:
			low = session
			if status != http.StatusOK || body["version"] != first["ver"] || body["digest"] != first["digest"] {
				t.Fatalf("首发命中证据不符：%v", body)
			}
		case bucket < 50:
			mid = session
		default:
			high = session
		}
	}
	if low == "" || mid == "" || high == "" {
		t.Fatal("固定测试会话没有覆盖三个档位")
	}
	lowRoute := assertRoute(low, 200, "canary", "旧版")
	missed := assertRoute(mid, 409, "unrouted", "")
	if missed["code"] != "AGENT_NOT_IN_ROLLOUT" {
		t.Fatalf("缺少调用方兜底协议：%v", missed)
	}
	again := assertRoute(low, 200, "canary", "旧版")
	if lowRoute["bucket"] != again["bucket"] {
		t.Fatalf("同一会话分桶变化：%v %v", lowRoute, again)
	}
	control("/rollback", RoleDA, nil, http.StatusAccepted)
	if retired := assertRoute(low, 409, "unrouted", ""); retired["code"] != "AGENT_NOT_PUBLISHED" {
		t.Fatalf("首发回滚后仍可调用：%v", retired)
	}
	control("/publish", RoleSA, nil, http.StatusAccepted)
	// ISS-17 放量闸：没有影子对照数据时扩量被拒（判不了不是可以放）。
	if response, body := h.do(t, http.MethodPost, root+"/rollout", map[string]int{"pct": 50}, RoleDA); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("没有对照数据时放量应被拒：%d %v", response.StatusCode, body)
	}
	// 落一份「候选版明显更好」的影子对照，放量闸据此放行。
	for _, run := range []struct{ id, variant, outcome string }{
		{"base-1", "baseline", "failed"},
		{"cand-1", "candidate", "passed"},
	} {
		if _, err := h.st.RecordShadowRun(t.Context(), store.ShadowRun{
			ID: run.id, AgentID: agentID, TaskID: "task-1", Variant: run.variant, Outcome: run.outcome,
			Evidence:  "artifact:" + run.id,
			StartedAt: "2026-12-08T10:00:00Z", FinishedAt: "2026-12-08T10:00:01Z",
		}, "DA"); err != nil {
			t.Fatal(err)
		}
	}
	control("/rollout", RoleDA, map[string]int{"pct": 50}, http.StatusAccepted)
	control("/publish", RoleSA, nil, http.StatusAccepted)
	assertRoute(low, 200, "canary", "旧版")
	assertRoute(mid, 200, "canary", "旧版")
	assertRoute(high, 409, "unrouted", "")
	control("/rollout", RoleDA, map[string]int{"pct": 100}, http.StatusAccepted)
	assertRoute(high, 200, "canary", "旧版")

	response, body := h.do(t, http.MethodPut, root+"/flow", map[string]any{"flow": flow("新版")}, RoleDA)
	if response.StatusCode != 200 {
		t.Fatalf("保存编排 %d %v", response.StatusCode, body)
	}
	assertRoute(high, 200, "canary", "旧版")
	second := control("/build", RoleDA, nil, http.StatusCreated)
	control("/eval", RoleDA, map[string]any{"pass": 20, "total": 20, "ver": second["ver"]}, http.StatusCreated)
	control("/publish", RoleSA, nil, http.StatusAccepted)
	assertRoute(low, 200, "canary", "新版")
	old := assertRoute(high, 200, "previous", "旧版")
	if old["digest"] != first["digest"] {
		t.Fatalf("旧版本摘要未冻结：%v", old)
	}
	control("/rollback", RoleDA, nil, http.StatusAccepted)
	assertRoute(low, 200, "previous", "旧版")
	assertRoute(high, 200, "previous", "旧版")

	if response, body := h.do(t, http.MethodGet, "/api/facts?pbc=@agent-invocations", nil, RoleSA); response.StatusCode != 403 {
		t.Fatalf("工作台角色可读取调用审计：%d %v", response.StatusCode, body)
	}
	audit, err := h.st.Load(t.Context(), "@agent-invocations")
	if err != nil || len(audit) < 10 {
		t.Fatalf("缺少分流事实：%d %v", len(audit), err)
	}
	var audited map[string]any
	if err := json.Unmarshal(audit[int(missed["decisionSeq"].(float64))-1].Payload, &audited); err != nil {
		t.Fatal(err)
	}
	if audited["route"] != "unrouted" || audited["code"] != "AGENT_NOT_IN_ROLLOUT" || audited["publishSeq"] == nil ||
		bytes.Contains(audit[int(missed["decisionSeq"].(float64))-1].Payload, []byte(mid)) {
		t.Fatalf("未命中事实缺少放量证据或含原始会话：%v", audited)
	}
}

func TestAgentInvocationDoesNotBroadcastAuditTraffic(t *testing.T) {
	s := NewServer(nil, nil, nil, "")
	updates := make(chan string, 2)
	s.subs[updates] = struct{}{}
	s.NotifyChange("@agent-invocations")
	s.NotifyChange("agents")
	if got := <-updates; !bytes.Contains([]byte(got), []byte(`"pbc":"agents"`)) || len(updates) != 0 {
		t.Fatalf("工作台收到业务调用的审计通知：%s", got)
	}
}

func TestAgentInvocationLedgerIsOutsideUnitIDNamespace(t *testing.T) {
	if unitIDRe.MatchString(agentInvocationsLog) {
		t.Fatal("Agent 调用账本与交付单元共享同一个 ID 命名空间")
	}
}
