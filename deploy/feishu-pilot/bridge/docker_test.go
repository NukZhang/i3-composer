package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

const (
	fixtureDecision = "il1byt-pilot-review"
	fixtureReject   = "il1byt-pilot-reject"
	fixtureReason   = "IL1BYT 单项目试点合成验收"
	fixtureCardID   = "om_isolated_pilot"
	fixtureRejectID = "om_isolated_reject"
)

// 仅隔离管理员夹具能接触 BFF 与代理授权目录，桥接验证进程不挂载这些文件。
func TestDockerAuthority(t *testing.T) {
	phase := os.Getenv("PILOT_AUTHORITY_PHASE")
	if phase == "" {
		t.Skip("requires private disposable Compose")
	}
	const base = "http://app:8080"
	const secrets = "/run/proxy-fixture"
	if phase == "revoke" {
		if err := os.Remove(filepath.Join(secrets, "grant.json")); err != nil {
			t.Fatal(err)
		}
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	s := sampleScope()
	key, err := os.ReadFile("/run/fixture/ingress-key")
	if err != nil {
		t.Fatal("fixture key unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/role", strings.NewReader(`{"role":"PA"}`))
	if err != nil {
		t.Fatal("could not create fixture request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal("fixture BFF unavailable")
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || len(resp.Cookies()) != 1 || resp.Cookies()[0].Name != "i3_sess" {
		t.Fatal("fixture BFF did not issue signed role cookie")
	}
	if phase == "decisions" {
		for _, id := range []string{fixtureDecision, fixtureReject} {
			body, err := json.Marshal(map[string]any{
				"id": id, "level": "L2", "question": "批准这次隔离飞书试点验收？",
				"evidence": []map[string]string{{"id": "il1byt-pilot-fixture", "kind": "check", "digest": "sha256:" + strings.Repeat("1", 64)}},
			})
			if err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/dispatches/"+canonicalSession(s).Dispatch+"/decisions", strings.NewReader(string(body)))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-I3-Session-Key", strings.TrimSpace(string(key)))
			req.Header.Set("X-I3-Session-Principal", s.Principal)
			req.Header.Set("X-I3-Session-Role", s.Role)
			req.AddCookie(resp.Cookies()[0])
			result, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			result.Body.Close()
			if result.StatusCode != http.StatusCreated {
				t.Fatalf("合成验收决策未登记：status=%d", result.StatusCode)
			}
		}
		return
	}
	now := time.Now()
	if phase == "preflight" {
		for _, reason := range []string{"valid", "invalid-signature", "different-ingress", "unassigned-principal"} {
			checkScope, cookie, ingress := s, resp.Cookies()[0].Value, strings.TrimSpace(string(key))
			want := http.StatusForbidden
			switch reason {
			case "valid":
				want = http.StatusNoContent
			case "invalid-signature":
				cookie = "UEE." + strings.Repeat("a", 64)
			case "different-ingress":
				ingress = strings.Repeat("a", 32)
			case "unassigned-principal":
				checkScope.Principal = "unassigned-fixture-subject"
			}
			dir := t.TempDir()
			raw, err := json.Marshal(grant{Scope: checkScope, Issued: now.Add(-time.Second), Expires: now.Add(time.Minute), Cookie: cookie})
			if err != nil || os.WriteFile(filepath.Join(dir, "grant.json"), raw, 0600) != nil {
				t.Fatal("preflight fixture grant unavailable")
			}
			req := httptest.NewRequest(http.MethodGet, "/preflight", nil).WithContext(ctx)
			req.Header.Set(scopeHeader, checkScope.digest())
			result := httptest.NewRecorder()
			newPilotProxy(base, dir, checkScope, ingress).ServeHTTP(result, req)
			if result.Code != want || result.Body.Len() != 0 {
				t.Fatalf("%s preflight returned %d", reason, result.Code)
			}
		}
		return
	}
	if phase != "issue" {
		t.Fatal("unsupported authority phase")
	}
	raw, err := json.Marshal(grant{Scope: s, Issued: now.Add(-time.Second), Expires: now.Add(3 * time.Minute), Cookie: resp.Cookies()[0].Value})
	if err != nil {
		t.Fatal("fixture grant invalid")
	}
	tmp := filepath.Join(secrets, "grant.fixture")
	if err := os.WriteFile(tmp, raw, 0600); err != nil {
		t.Fatal("fixture grant could not be saved")
	}
	if err := os.Chown(tmp, 65532, 65532); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(secrets, "grant.json")); err != nil {
		t.Fatal(err)
	}
}

func TestDockerPilot(t *testing.T) {
	phase := os.Getenv("PILOT_SMOKE_PHASE")
	if phase == "" {
		t.Skip("requires private disposable Compose")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	s := sampleScope()
	const dir = "/evidence"
	current, err := openState(dir, s)
	if err != nil {
		t.Fatal(err)
	}
	p := &pilot{bff: newBackend("http://proxy:8081", s), dir: dir, state: current}
	d := install(p)
	input := func(eventType, app, tenant string, event any) any {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{"schema": "2.0", "header": map[string]string{
			"event_type": eventType, "event_id": "fixture", "app_id": app, "tenant_key": tenant,
		}, "event": event})
		result, err := d.Do(ctx, payload)
		if err != nil {
			t.Fatal("SDK 合成分发未确认", err)
		}
		return result
	}
	message := func(app, tenant, user, chat, chatType, id, text string) {
		body, _ := json.Marshal(map[string]string{"text": text})
		input("im.message.receive_v1", app, tenant, map[string]any{
			"sender": map[string]any{"sender_type": "user", "sender_id": map[string]string{"open_id": user}},
			"message": map[string]string{"message_id": id, "chat_type": chatType,
				"chat_id": chat, "message_type": "text", "content": string(body)},
		})
	}
	action := func(user, messageID, decisionID, resolution, reason string) string {
		t.Helper()
		var nonce string
		for _, receipt := range p.state.Retired {
			if receipt.Card != nil && receipt.Card.DecisionID == decisionID && receipt.Card.MessageID == messageID {
				nonce = receipt.Card.Nonce
				break
			}
		}
		if nonce == "" {
			nonce = "unbound-fixture"
		}
		out := input("card.action.trigger", s.AppID, s.Tenant, map[string]any{
			"operator": map[string]string{"open_id": user}, "host": "im_message",
			"context": map[string]string{"open_chat_id": s.ChatID, "open_message_id": messageID},
			"action": map[string]any{"value": map[string]string{"nonce": nonce, "decision_id": decisionID, "resolution": resolution},
				"form_value": map[string]string{"reason": reason}},
		})
		if card, ok := out.(*callback.CardActionTriggerResponse); ok && card != nil && card.Toast != nil {
			return card.Toast.Content
		}
		return ""
	}
	switch phase {
	case "prepare":
		message("cli_foreign", s.Tenant, s.OpenID, s.ChatID, "p2p", "denied", "/start")
		message(s.AppID, "foreign", s.OpenID, s.ChatID, "p2p", "denied", "/start")
		message(s.AppID, s.Tenant, "ou_foreign", s.ChatID, "p2p", "denied", "/start")
		message(s.AppID, s.Tenant, s.OpenID, "oc_foreign", "p2p", "denied", "/start")
		message(s.AppID, s.Tenant, s.OpenID, s.ChatID, "group", "denied", "/start")
		if p.state.Session.valid() {
			t.Fatal("未获准的 SDK 事件创建了会话")
		}
		message(s.AppID, s.Tenant, s.OpenID, s.ChatID, "p2p", "start", "/start")
		message(s.AppID, s.Tenant, s.OpenID, s.ChatID, "p2p", "text", "本机 Docker 合成验收输入")
		message(s.AppID, s.Tenant, s.OpenID, s.ChatID, "p2p", "text", "本机 Docker 合成验收输入")
		message(s.AppID, s.Tenant, s.OpenID, s.ChatID, "p2p", "text", "同一消息标识的改值重试")
		message(s.AppID, s.Tenant, s.OpenID, s.ChatID, "p2p", "empty-decision", "/decision")
		for _, item := range p.state.Queue {
			if item.Kind == "interactive" {
				t.Fatal("没有原生决策时不应生成卡片")
			}
		}
		if p.state.Session != canonicalSession(s) {
			t.Fatal("BFF 会话与代理绑定不一致")
		}
		if err := os.WriteFile(filepath.Join(dir, "session-id"), []byte(p.state.Session.ID), 0644); err != nil {
			t.Fatal(err)
		}
	case "offer":
		askCard := func(id string) { message(s.AppID, s.Tenant, s.OpenID, s.ChatID, "p2p", id, "/decision") }
		askCard("first-card")
		unknown, later, reclaimed, reply, conflict := 0, 0, 0, 0, 0
		for i := 0; i < 45 && (reply == 0 || reclaimed == 0 || later == 0); i++ {
			err := p.sendNext(ctx, func(_ context.Context, item delivery) (string, error) {
				if item.Kind == "interactive" {
					if item.Card.DecisionID == fixtureReject {
						later++
						return fixtureRejectID, nil
					}
					if unknown == 0 {
						unknown++
						return "", errors.New("fixture: delivery unknown")
					}
					reclaimed++
					return fixtureCardID, nil
				}
				if strings.Contains(string(item.Content), "本机 Docker 合成模型回复") {
					reply++
				}
				if strings.Contains(string(item.Content), "消息未入账：该消息标识已用于其他输入") {
					conflict++
				}
				return fixtureCardID, nil
			})
			if err != nil {
				if unknown != 1 || later != 0 || p.state.Retired[stable(s.digest(), "decision-request", "first-card")].Status != "unknown" {
					t.Fatal(err)
				}
				p.state, err = openState(dir, s)
				if err != nil {
					t.Fatal(err)
				}
				askCard("first-card") // 同一飞书事件的重试不会另发。
				askCard("later-card") // 先发尚未得到卡片的第二个 L2。
				askCard("reclaim-card")
			}
			time.Sleep(100 * time.Millisecond)
		}
		if reply != 1 || unknown != 1 || later != 1 || reclaimed != 1 || conflict != 1 {
			t.Fatal("模型回复或卡片输出不满足合成验收")
		}
	case "resolve":
		if action("ou_foreign", fixtureCardID, fixtureDecision, "approved", fixtureReason) != "" ||
			action(s.OpenID, "om_other", fixtureDecision, "approved", fixtureReason) != "" ||
			action(s.OpenID, fixtureCardID, "another-decision", "approved", fixtureReason) != "" {
			t.Fatal("跨主体、卡片或决策的操作被受理")
		}
		if action(s.OpenID, fixtureCardID, fixtureDecision, "approved", "") != "请填写不超过 500 字的拍板理由" ||
			action(s.OpenID, fixtureCardID, fixtureDecision, "approved", fixtureReason) != "结论已落账" ||
			action(s.OpenID, fixtureCardID, fixtureDecision, "approved", fixtureReason) != "已记录同一结论" ||
			action(s.OpenID, fixtureCardID, fixtureDecision, "rejected", fixtureReason) != rejectedDecision ||
			action(s.OpenID, fixtureRejectID, fixtureReject, "rejected", fixtureReason) != "结论已落账" ||
			action(s.OpenID, fixtureRejectID, fixtureReject, "rejected", fixtureReason) != "已记录同一结论" {
			t.Fatal("卡片重放回执与账本结论不一致")
		}
		if err := p.poll(ctx); err != nil {
			t.Fatal(err)
		}
		var approved, rejected bool
		for _, item := range p.state.Queue {
			approved = approved || strings.Contains(string(item.Content), fixtureDecision+" · L2 · 批准")
			rejected = rejected || strings.Contains(string(item.Content), fixtureReject+" · L2 · 驳回")
		}
		if !approved || !rejected {
			t.Fatal("两条原生结论未投影到飞书摘要")
		}
	case "revoked":
		if action(s.OpenID, fixtureCardID, fixtureDecision, "approved", fixtureReason) != "" {
			t.Fatal("撤销授权后仍处理卡片")
		}
	case "restart":
		if action(s.OpenID, fixtureCardID, fixtureDecision, "approved", fixtureReason) != "已记录同一结论" ||
			action(s.OpenID, fixtureRejectID, fixtureReject, "rejected", fixtureReason) != "已记录同一结论" {
			t.Fatal("重启后批准和驳回的同值复点应读回同一结论")
		}
		var unknownID string
		if err := p.sendNext(ctx, func(_ context.Context, item delivery) (string, error) {
			unknownID = item.ID
			return "", errors.New("fixture: delivery unknown")
		}); err == nil || unknownID == "" {
			t.Fatal("结论投递应进入待核状态")
		}
		reopened, err := openState(dir, s)
		if err != nil {
			t.Fatal(err)
		}
		p.state = reopened
		if err := p.sendNext(ctx, func(_ context.Context, item delivery) (string, error) {
			if item.ID == unknownID {
				t.Fatal("送达未知的消息在重启后自动重投")
			}
			return "om_followup", nil
		}); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("unsupported fixture phase")
	}
}
