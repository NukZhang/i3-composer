package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 对话附件的 HTTP 契约（Gitee #IL2D3O）：合法附件入账并投影、非文本 400、
// 单条与合计超限 413、旧账本（无附件字段）照常投影。
func TestAgentSessionAttachmentAcceptedAndProjected(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, messages []draftMessage) string {
		return "收到附件：" + messages[len(messages)-1].Content
	})
	s := newSessionDemoFixture(t, model)
	appendTestProject(t, s, "demo-p1", "演示项目一", false)
	startSessionPilot(t, s)

	created := sessionFixtureRequest(s, http.MethodPost, "/api/projects/demo-p1/goals", `{"requestId":"attach"}`,
		RoleBA, RoleBA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, created, http.StatusCreated)
	var sess struct {
		ID      string `json:"id"`
		Binding *struct {
			DispatchID string `json:"dispatchId"`
		} `json:"binding"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &sess); err != nil || sess.Binding == nil {
		t.Fatalf("创建 Goal 失败：%s %v", created.Body.String(), err)
	}

	const brd = "# BRD\n\n- 目标：接通附件\n- 验收：SuperAgent 能引用 BRD 内容\n"
	body, _ := json.Marshal(map[string]any{
		"messageId": "attach-1",
		"text":      "请按附件 BRD 起草 PRD",
		"attachments": []map[string]string{
			{"name": "BRD.md", "mime": "text/markdown", "text": brd},
			{"name": "limits.json", "mime": "application/json", "text": `{"max":8}`},
		},
	})
	posted := sessionFixtureRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages", string(body),
		RoleBA, RoleBA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, posted, http.StatusAccepted)

	facts := sessionPilotWaitFacts(t, s.Log, sess.ID, 5)
	var message store.SessionMessage
	if err := json.Unmarshal(facts[2].Payload, &message); err != nil {
		t.Fatal(err)
	}
	if len(message.Attachments) != 2 || message.Attachments[0].Name != "BRD.md" || message.Attachments[0].Kind != "markdown" ||
		!artifacts.ValidDigest(message.Attachments[0].Digest) || message.Attachments[0].Bytes != int64(len(brd)) ||
		message.Attachments[1].Kind != "json" {
		t.Fatalf("消息事实未记录附件引用：%+v", message.Attachments)
	}

	// 事件行给文件名、大小与回读用的 digest，不搬正文：只看人发出的那一条
	// （助手回复里含模型转述的正文）。
	events := sessionFixtureRequest(s, http.MethodGet, "/api/sessions/"+sess.ID+"/events", "",
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, events, http.StatusOK)
	var page struct {
		Events []sessionEventPageRow `json:"events"`
	}
	if err := json.Unmarshal(events.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	human, _ := json.Marshal(page.Events[0])
	if !strings.Contains(string(human), `"attachments":[{"name":"BRD.md","kind":"markdown"`) ||
		strings.Contains(string(human), "目标：接通附件") {
		t.Fatalf("事件行附件元数据不符或带出了正文：%s", human)
	}
	// 页面「查看」就是拿事件行里的 digest 去回读：缺了它按钮会静默失效。
	rowAtt := page.Events[0].Attachments
	if len(rowAtt) != 2 || !artifacts.ValidDigest(rowAtt[0].Digest) || rowAtt[0].Digest != message.Attachments[0].Digest ||
		rowAtt[0].Size != int64(len(brd)) || rowAtt[0].Label != humanBytes(int64(len(brd))) {
		t.Fatalf("事件行附件缺少可回读的 digest 或大小不符：%+v", rowAtt)
	}
	// 执行器拿到的输入按固定格式拼接：主消息之后逐份包 <附件 name= digest=>。
	if reply := page.Events[len(page.Events)-1].Data["text"]; !strings.Contains(reply,
		`<附件 name="BRD.md" digest="`+message.Attachments[0].Digest+`">`+"\n# BRD\n\n- 目标：接通附件") {
		t.Fatalf("执行器输入未按固定格式拼接附件：%s", reply)
	}

	// 附件正文可按**事件行下发的 digest** 回读，且只给会话所有者。
	digest := rowAtt[0].Digest
	content := sessionFixtureRequest(s, http.MethodGet,
		"/api/sessions/"+sess.ID+"/attachments/BRD.md?digest="+digest, "", RoleBA, RoleBA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, content, http.StatusOK)
	var read struct {
		Name string `json:"name"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(content.Body.Bytes(), &read); err != nil || read.Name != "BRD.md" || read.Text != brd {
		t.Fatalf("按事件行 digest 回读失败或正文不符：%s %v", content.Body.String(), err)
	}
	outsider := sessionFixtureRequest(s, http.MethodGet,
		"/api/sessions/"+sess.ID+"/attachments/BRD.md?digest="+digest, "", RoleBA, RoleBA, "another-author", testSessionIngress)
	requireSessionResponse(t, outsider, http.StatusForbidden)
}

func TestAgentSessionAttachmentRejectsNonTextAndOversize(t *testing.T) {
	model := newSessionDraftModel(t, func(_ *http.Request, _ []draftMessage) string { return "unused" })
	s := newSessionDemoFixture(t, model)
	appendTestProject(t, s, "demo-p1", "演示项目一", false)
	created := sessionFixtureRequest(s, http.MethodPost, "/api/projects/demo-p1/goals", `{"requestId":"attach-reject"}`,
		RoleBA, RoleBA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, created, http.StatusCreated)
	var sess struct{ ID string }
	_ = json.Unmarshal(created.Body.Bytes(), &sess)

	post := func(body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		return sessionFixtureRequest(s, http.MethodPost, "/api/sessions/"+sess.ID+"/messages", string(raw),
			RoleBA, RoleBA, testSessionPrincipal, testSessionIngress)
	}
	before := len(sessionPilotFacts(t, s.Log, sess.ID))

	cases := []struct {
		name   string
		attach []map[string]string
		status int
		reason string
	}{
		{"二进制类型", []map[string]string{{"name": "logo.png", "mime": "image/png", "text": "not an image"}},
			http.StatusBadRequest, "第 1 份附件"},
		{"HTML 类型", []map[string]string{{"name": "index.html", "mime": "text/html", "text": "<html></html>"}},
			http.StatusBadRequest, "第 1 份附件"},
		{"扩展名不符", []map[string]string{{"name": "BRD.exe", "mime": "text/markdown", "text": "# BRD"}},
			http.StatusBadRequest, "第 1 份附件"},
		{"控制字符", []map[string]string{{"name": "weird.txt", "mime": "text/plain", "text": "ok\x00bad"}},
			http.StatusBadRequest, "二进制控制字符"},
		{"单条超限", []map[string]string{{"name": "big.md", "mime": "text/markdown", "text": strings.Repeat("a", sessionAttachmentLimit+1)}},
			http.StatusRequestEntityTooLarge, "512 KiB"},
		{"数量超限", func() []map[string]string {
			out := make([]map[string]string, sessionAttachmentCountLimit+1)
			for i := range out {
				out[i] = map[string]string{"name": "a.md", "mime": "text/markdown", "text": "x"}
			}
			return out
		}(), http.StatusRequestEntityTooLarge, "最多 8 份"},
		{"合计超限", []map[string]string{
			{"name": "a.md", "mime": "text/markdown", "text": strings.Repeat("a", sessionAttachmentLimit)},
			{"name": "b.md", "mime": "text/markdown", "text": strings.Repeat("b", sessionAttachmentLimit)},
			{"name": "c.md", "mime": "text/markdown", "text": strings.Repeat("c", sessionAttachmentLimit)},
			{"name": "d.md", "mime": "text/markdown", "text": strings.Repeat("d", sessionAttachmentLimit)},
			{"name": "e.md", "mime": "text/markdown", "text": "超过 2 MiB 的第五份"},
		}, http.StatusRequestEntityTooLarge, "合计超过 2 MiB"},
	}
	for _, tt := range cases {
		// 每条用例用独立附件名（数量超限那条除外），并发/顺序执行都不共享消息标识。
		resp := post(map[string]any{"messageId": "rej-" + strings.Map(func(r rune) rune {
			if r < 'a' || r > 'z' {
				return -1
			}
			return r
		}, tt.name), "text": "带附件", "attachments": tt.attach})
		if resp.Code != tt.status {
			t.Fatalf("%s：HTTP %d，预期 %d：%s", tt.name, resp.Code, tt.status, resp.Body.String())
		}
		if !strings.Contains(resp.Body.String(), tt.reason) {
			t.Fatalf("%s：拒绝原因应具体到哪一条（%s），实际 %s", tt.name, tt.reason, resp.Body.String())
		}
	}
	// 被拒的请求不落任何事实，也不会执行模型。
	if after := len(sessionPilotFacts(t, s.Log, sess.ID)); after != before {
		t.Fatalf("被拒的附件消息改动了会话账本：%d → %d", before, after)
	}
}

// 旧账本：消息事实没有 attachments 字段照常投影，事件行不带附件。
func TestSessionProjectionToleratesLegacyMessageWithoutAttachments(t *testing.T) {
	const id = "AAAAAAAAAAAAAAAAAAAAAAAAAA"
	owner := artifacts.DigestOf([]byte("owner"))
	payload, _ := json.Marshal(store.SessionMessage{ID: "legacy-1", Mode: "queue",
		Ref: store.SessionTranscriptRef{Digest: artifacts.DigestOf([]byte("hello")), Bytes: 5}})
	view, err := store.ProjectSession(id, []store.Fact{
		{Seq: 1, At: "2026-12-12T00:00:00Z", Actor: "BA", Type: store.FactSessionCreated, Payload: mustJSON(t, store.SessionCreated{
			ID: id, AgentID: "superagent", DraftVersion: artifacts.DigestOf([]byte("draft")), OwnerDigest: owner,
		})},
		{Seq: 2, At: "2026-12-12T00:00:01Z", Actor: "BA", Type: store.FactSessionMessagePosted, Payload: payload},
	})
	if err != nil {
		t.Fatalf("旧账本投影失败：%v", err)
	}
	if len(view.Messages) != 1 || len(view.Messages[0].Attachments) != 0 || len(view.Events) != 1 || len(view.Events[0].Attachments) != 0 {
		t.Fatalf("旧账本附件投影不符：%+v", view)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
