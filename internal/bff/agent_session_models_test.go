package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/store"
)

// 模型选择（Gitee #IL2D3K）：
//   - GET /api/models 只读白名单，未签名只回默认；
//   - 白名单外的模型回 422 MODEL_NOT_ALLOWED 且会话账本事实数不变；
//   - 白名单内的模型必须真的被执行器用上（上游收到的 model 名 = 覆盖值）；
//   - 转录与账本写当轮实际模型，RequestedModel 另记请求值。
func TestAgentModelsCatalogAndOverride(t *testing.T) {
	models, model := newSessionModelRecorder(t, "fixed-fixture-v1", func(_ *http.Request, messages []draftMessage) string {
		return "模型回复：" + messages[len(messages)-1].Content
	})
	s := newSessionDemoFixture(t, model)
	s.ConfigureModelCatalogFrom([]string{"fixed-fixture-v1", "fixture-override-v2"}, "env")
	appendTestProject(t, s, "demo-p1", "演示项目一", false)
	startSessionPilot(t, s)

	// 白名单：默认模型永远在名单里，来源来自部署环境。
	unsigned := sessionFixtureRequest(s, http.MethodGet, "/api/models", "", "", "", "", "")
	requireSessionResponse(t, unsigned, http.StatusOK)
	if !strings.Contains(unsigned.Body.String(), `"models":["fixed-fixture-v1"]`) ||
		strings.Contains(unsigned.Body.String(), "fixture-override-v2") {
		t.Fatalf("未签名会话不应拿到白名单：%s", unsigned.Body.String())
	}
	signed := sessionFixtureRequest(s, http.MethodGet, "/api/models", "", RoleBA, RoleBA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, signed, http.StatusOK)
	var catalog struct {
		Default string   `json:"default"`
		Models  []string `json:"models"`
		Source  string   `json:"source"`
	}
	if err := json.Unmarshal(signed.Body.Bytes(), &catalog); err != nil || catalog.Default != "fixed-fixture-v1" ||
		catalog.Source != "env" || len(catalog.Models) != 2 || catalog.Models[1] != "fixture-override-v2" {
		t.Fatalf("模型目录不符：%s %v", signed.Body.String(), err)
	}

	created := sessionFixtureRequest(s, http.MethodPost, "/api/projects/demo-p1/goals", `{"requestId":"model"}`,
		RoleBA, RoleBA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, created, http.StatusCreated)
	var sess struct{ ID string }
	_ = json.Unmarshal(created.Body.Bytes(), &sess)
	before := len(sessionPilotFacts(t, s.Log, sess.ID))

	// 白名单外：422 且不改账本。
	denied := sessionFixtureRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"messageId":"bad-model","text":"换个模型","model":"fixture-not-in-list"}`, RoleBA, RoleBA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, denied, http.StatusUnprocessableEntity)
	if !strings.Contains(denied.Body.String(), "MODEL_NOT_ALLOWED") {
		t.Fatalf("白名单外模型缺少稳定错误码：%s", denied.Body.String())
	}
	if after := len(sessionPilotFacts(t, s.Log, sess.ID)); after != before {
		t.Fatalf("被拒的模型请求改动了会话账本：%d → %d", before, after)
	}

	// 白名单内：执行器真的换模型，账本记请求值，转录记实际值。
	requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"messageId":"override","text":"用覆盖模型回答","model":"fixture-override-v2"}`,
		RoleBA, RoleBA, testSessionPrincipal, testSessionIngress), http.StatusAccepted)
	facts := sessionPilotWaitFacts(t, s.Log, sess.ID, before+3)
	var turn store.SessionTurn
	if err := json.Unmarshal(facts[len(facts)-1].Payload, &turn); err != nil {
		t.Fatal(err)
	}
	if turn.Model != "fixture-override-v2" || turn.RequestedModel != "fixture-override-v2" {
		t.Fatalf("账本未记录覆盖模型：%+v", turn)
	}
	select {
	case got := <-models:
		if got != "fixture-override-v2" {
			t.Fatalf("执行器实际使用 %q，预期覆盖模型", got)
		}
	default:
		t.Fatal("执行器没有调用模型")
	}

	transcript, err := s.sessionTranscript(turn.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if transcript.Model != "fixture-override-v2" || !strings.Contains(transcript.Input, "用覆盖模型回答") {
		t.Fatalf("转录未记录当轮实际模型：%+v", transcript)
	}

	// 会话绑定版本不因换模型而变化：同一会话继续用默认模型仍然 202（不是 409）。
	requireSessionResponse(t, sessionFixtureRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages",
		`{"messageId":"back-to-default","text":"回到默认模型"}`, RoleBA, RoleBA, testSessionPrincipal, testSessionIngress), http.StatusAccepted)
}

// 未配置白名单时 /api/models 只有默认模型，来源为 default，页面选择器退化为不可切换。
func TestAgentModelsCatalogDefaultsToSingleModel(t *testing.T) {
	model := newSessionDraftModel(t, func(*http.Request, []draftMessage) string { return "ok" })
	s := newSessionDemoFixture(t, model)
	got := sessionFixtureRequest(s, http.MethodGet, "/api/models", "", RoleBA, RoleBA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, got, http.StatusOK)
	var catalog struct {
		Default string   `json:"default"`
		Models  []string `json:"models"`
		Source  string   `json:"source"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &catalog); err != nil || catalog.Default != "fixed-fixture-v1" ||
		len(catalog.Models) != 1 || catalog.Source != "default" {
		t.Fatalf("默认模型目录不符：%s %v", got.Body.String(), err)
	}
	// 默认模型本身永远允许。
	if _, err := s.sessionRequestModel("fixed-fixture-v1"); err != nil {
		t.Fatalf("默认模型不应被拒：%v", err)
	}
}
